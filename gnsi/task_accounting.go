package gnsi

import (
	"context"
	"net"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	gpb "github.com/openconfig/gnmi/proto/gnmi"
	apb "github.com/openconfig/gnsi/acctz"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/peer"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/anypb"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/uubk/gnxi-kit/v2/auth"
)

const (
	// accountingHistory is how many records Accounting keeps, of which at
	// most maxRefusals are of callers that did not authenticate: a flood
	// of them lets go of the oldest of them, not of other records.
	accountingHistory = 4096
	maxRefusals       = 512
	// taskPayloadLimit is the size of the largest request a record holds.
	taskPayloadLimit = 16 << 10
)

// Accounting is gNSI Acctz: a record of each call to the gRPC server,
// admitted or refused, and of each config line typed on a switch for one,
// which carries the task ID of its call. A record holds the request of a
// unary call: of a gNMI Get or Set its paths, with the values of secret
// list keys masked, and the values of a Set only where open says they hold
// no secret; none of gNSI, whose requests hold keys and passwords. It keeps the last accountingHistory records in memory.
type Accounting struct {
	size int
	now  func() time.Time
	lost time.Time
	// mask masks the secret list keys of a path below a prefix in place.
	mask    func(prefix, path *gpb.Path)
	open    func(prefix, path *gpb.Path) bool
	started time.Time
	tasks   atomic.Uint64
	mu      sync.Mutex
	// records are in the order of their sequence numbers, from 1 on, and
	// of their times: a record is not stamped before the one before it.
	records []logged
	next    uint64
	last    time.Time
	// refusals counts the records of unauthenticated callers kept.
	refusals int
	// changed is closed and replaced at each record.
	changed chan struct{}
}

// NewAccounting returns an Accounting with no record, whose records mask
// the secret list keys of a gNMI path below a prefix in place with mask,
// and hold the value a Set gives a path below a prefix where open, if not
// nil, tells that it holds no secret.
func NewAccounting(mask func(prefix, path *gpb.Path), open func(prefix, path *gpb.Path) bool) *Accounting {
	a := newAccounting(time.Now, accountingHistory)
	a.mask, a.open = mask, open
	return a
}

// logged is a record with its sequence number; refusal tells that it is of a
// caller that did not authenticate.
type logged struct {
	seq     uint64
	r       *apb.RecordResponse
	refusal bool
}

// Register registers Acctz and AcctzStream with srv.
func (a *Accounting) Register(srv grpc.ServiceRegistrar) {
	apb.RegisterAcctzServer(srv, &acctz{a: a})
	apb.RegisterAcctzStreamServer(srv, &acctzStream{a: a})
}

type taskKey struct{}

// Unary is the interceptor that records each unary call the gate admitted.
func (a *Accounting) Unary() grpc.UnaryServerInterceptor {
	return func(ctx context.Context, req any, info *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (any, error) {
		return handler(a.admitted(ctx, info.FullMethod, req), req)
	}
}

// Stream is the interceptor that records each stream the gate admitted:
// one the client sends one request on, as Ping, with that request, once
// the handler has it; one the client streams on without a payload.
func (a *Accounting) Stream() grpc.StreamServerInterceptor {
	return func(srv any, ss grpc.ServerStream, info *grpc.StreamServerInfo, handler grpc.StreamHandler) error {
		if info.IsClientStream {
			return handler(srv, &tasked{ServerStream: ss, ctx: a.admitted(ss.Context(), info.FullMethod, nil)})
		}
		t := &tasked{ServerStream: ss, ctx: ss.Context()}
		t.first = func(req any) { t.ctx = a.admitted(ss.Context(), info.FullMethod, req) }
		err := handler(srv, t)
		if t.first != nil {
			t.first(nil)
		}
		return err
	}
}

// tasked is a stream whose context holds its task ID. first, while set,
// records the call with the request the handler receives first.
type tasked struct {
	grpc.ServerStream
	ctx   context.Context
	first func(req any)
}

func (t *tasked) Context() context.Context { return t.ctx }

func (t *tasked) RecvMsg(m any) error {
	err := t.ServerStream.RecvMsg(m)
	if first := t.first; first != nil {
		t.first = nil
		if err != nil {
			m = nil
		}
		first(m)
	}
	return err
}

// admitted records a call the gate admitted and returns ctx with its task ID.
func (a *Accounting) admitted(ctx context.Context, rpc string, req any) context.Context {
	task := strconv.FormatUint(a.tasks.Add(1), 10)
	id, _ := auth.FromContext(ctx)
	svc := &apb.GrpcService{ServiceType: serviceType(rpc), RpcName: rpc,
		Authz: &apb.AuthzDetail{Status: apb.AuthzDetail_AUTHZ_STATUS_PERMIT}}
	if m, ok := req.(proto.Message); ok {
		a.setPayload(svc, m)
	}
	r := sessionRecord(ctx, id, &apb.AuthnDetail{Status: apb.AuthnDetail_AUTHN_STATUS_SUCCESS})
	r.ServiceRequest = &apb.RecordResponse_GrpcService{GrpcService: svc}
	r.TaskIds = []string{task}
	a.add(r, false)
	return context.WithValue(ctx, taskKey{}, task)
}

// Refused records a call the gate refused.
func (a *Accounting) Refused(ctx context.Context, f auth.Call) {
	authn := &apb.AuthnDetail{Status: apb.AuthnDetail_AUTHN_STATUS_SUCCESS}
	authz := &apb.AuthzDetail{Status: apb.AuthzDetail_AUTHZ_STATUS_DENY, Detail: status.Convert(f.Err).Message()}
	if status.Code(f.Err) == codes.Unauthenticated {
		authn = &apb.AuthnDetail{Status: apb.AuthnDetail_AUTHN_STATUS_FAIL, Cause: status.Convert(f.Err).Message()}
		authz = nil
	}
	r := sessionRecord(ctx, f.Identity, authn)
	r.ServiceRequest = &apb.RecordResponse_GrpcService{GrpcService: &apb.GrpcService{ServiceType: serviceType(f.Method), RpcName: f.Method, Authz: authz}}
	r.ComponentName = f.Target
	// A call refused for its switch was recorded as permitted on arrival,
	// under this task ID.
	if task, _ := ctx.Value(taskKey{}).(string); task != "" {
		r.TaskIds = []string{task}
	}
	a.add(r, status.Code(f.Err) == codes.Unauthenticated)
}

// Command records the config lines typed together on the switch target for
// the call of ctx, under its task ID: one record, whose command is the
// lines, one per line, cut at taskPayloadLimit bytes.
func (a *Accounting) Command(ctx context.Context, target string, lines []string) {
	id, _ := auth.FromContext(ctx)
	task, _ := ctx.Value(taskKey{}).(string)
	cmd := &apb.CommandService{ServiceType: apb.CommandService_CMD_SERVICE_TYPE_CLI,
		Cmd: strings.Join(lines, "\n"), Authz: &apb.AuthzDetail{Status: apb.AuthzDetail_AUTHZ_STATUS_PERMIT}}
	if len(cmd.Cmd) > taskPayloadLimit {
		cmd.Cmd, cmd.CmdIstruncated = strings.ToValidUTF8(cmd.Cmd[:taskPayloadLimit], ""), true
	}
	r := sessionRecord(ctx, id, &apb.AuthnDetail{Status: apb.AuthnDetail_AUTHN_STATUS_SUCCESS})
	r.ServiceRequest = &apb.RecordResponse_CmdService{CmdService: cmd}
	r.ComponentName = target
	if task != "" {
		r.TaskIds = []string{task}
	}
	a.add(r, false)
}

// record is a record of the connection of ctx, by id.
func sessionRecord(ctx context.Context, id auth.Identity, authn *apb.AuthnDetail) *apb.RecordResponse {
	authn.Type = authnTypes[id.Method]
	info := &apb.SessionInfo{Status: apb.SessionInfo_SESSION_STATUS_OPERATION, Authn: authn,
		User: &apb.UserDetail{Identity: id.Name}}
	if id.Role != 0 {
		info.User.Role = id.Role.String()
	}
	if p, ok := peer.FromContext(ctx); ok {
		info.RemoteAddress, info.RemotePort = hostPort(p.Addr)
		info.LocalAddress, info.LocalPort = hostPort(p.LocalAddr)
		if _, ok := p.Addr.(*net.TCPAddr); ok {
			info.IpProto = ipProtoTCP
		}
	}
	return &apb.RecordResponse{SessionInfo: info}
}

// setPayload puts req into svc: none for gNSI; of a gNMI Get or Set only
// its paths.
func (a *Accounting) setPayload(svc *apb.GrpcService, req proto.Message) {
	if svc.GetServiceType() == apb.GrpcService_GRPC_SERVICE_TYPE_GNSI {
		return
	}
	switch r := req.(type) {
	case *gpb.SetRequest:
		req = a.setPaths(r)
	case *gpb.GetRequest:
		get := &gpb.GetRequest{Prefix: proto.CloneOf(r.GetPrefix()), Type: r.GetType(), Encoding: r.GetEncoding(), UseModels: r.GetUseModels()}
		a.mask(get.Prefix, nil)
		for _, p := range r.GetPath() {
			get.Path = append(get.Path, a.masked(r.GetPrefix(), p))
		}
		req = get
	}
	if proto.Size(req) > taskPayloadLimit {
		svc.PayloadIstruncated = true
		return
	}
	v, err := anypb.New(req)
	if err != nil {
		svc.PayloadIstruncated = true
		return
	}
	svc.Payload = &apb.GrpcService_ProtoVal{ProtoVal: v}
}

// setPaths is a Set with the paths of set, and the values open tells hold
// no secret: no other value, deprecated field or extension, which may hold
// secrets.
func (a *Accounting) setPaths(set *gpb.SetRequest) *gpb.SetRequest {
	out := &gpb.SetRequest{Prefix: proto.CloneOf(set.GetPrefix())}
	a.mask(out.Prefix, nil)
	for _, p := range set.GetDelete() {
		out.Delete = append(out.Delete, a.masked(set.GetPrefix(), p))
	}
	paths := func(updates []*gpb.Update) []*gpb.Update {
		var out []*gpb.Update
		for _, u := range updates {
			kept := &gpb.Update{Path: a.masked(set.GetPrefix(), u.GetPath())}
			if a.open != nil && a.open(set.GetPrefix(), u.GetPath()) {
				kept.Val = proto.CloneOf(u.GetVal())
			}
			out = append(out, kept)
		}
		return out
	}
	out.Replace, out.Update, out.UnionReplace = paths(set.GetReplace()), paths(set.GetUpdate()), paths(set.GetUnionReplace())
	return out
}

// masked is a copy of path below prefix with its secret list keys masked.
func (a *Accounting) masked(prefix, path *gpb.Path) *gpb.Path {
	path = proto.CloneOf(path)
	a.mask(proto.CloneOf(prefix), path)
	return path
}

// add stamps r and keeps it, letting the oldest refusal go past
// maxRefusals and the oldest record past accountingHistory.
func (a *Accounting) add(r *apb.RecordResponse, refusal bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	// The wall clock may step back; the times of the records may not.
	now := a.now()
	if r.Timestamp != nil {
		now = r.Timestamp.AsTime()
	}
	if now.After(a.last) {
		a.last = now
	}
	r.Timestamp = timestamppb.New(a.last)
	drop := -1
	switch {
	case refusal && a.refusals == maxRefusals:
		drop = slices.IndexFunc(a.records, func(k logged) bool { return k.refusal })
	case len(a.records) == a.size:
		drop = 0
	}
	if drop >= 0 {
		a.lost = a.records[drop].r.GetTimestamp().AsTime()
		if a.records[drop].refusal {
			a.refusals--
		}
		a.records = slices.Delete(a.records, drop, drop+1)
	}
	a.records = append(a.records, logged{seq: a.next, r: r, refusal: refusal})
	a.next++
	if refusal {
		a.refusals++
	}
	close(a.changed)
	a.changed = make(chan struct{})
}

// subscribe sends the records after since, all for none or a zero time,
// then each new one until ctx is done. A record is marked when records
// before it that the client asked for were let go.
func (a *Accounting) subscribe(ctx context.Context, since *timestamppb.Timestamp, send func(*apb.RecordResponse) error) error {
	a.mu.Lock()
	i, truncated := 0, false
	if t := since.AsTime(); t.After(time.Unix(0, 0)) {
		i = sort.Search(len(a.records), func(i int) bool { return a.records[i].r.GetTimestamp().AsTime().After(t) })
		truncated = t.Before(a.started) || (a.lost.After(t) && i == 0)
	}
	// sent is the sequence number of the record before the next to send.
	sent := a.next - 1
	if i < len(a.records) {
		sent = a.records[i].seq - 1
	}
	a.mu.Unlock()
	for {
		a.mu.Lock()
		j := sort.Search(len(a.records), func(j int) bool { return a.records[j].seq > sent })
		batch := slices.Clone(a.records[j:])
		changed := a.changed
		a.mu.Unlock()
		for _, k := range batch {
			r := proto.CloneOf(k.r)
			r.HistoryIstruncated, truncated = truncated || k.seq != sent+1, false
			if err := send(r); err != nil {
				return err
			}
			sent = k.seq
		}
		if len(batch) == 0 {
			select {
			case <-ctx.Done():
				return status.FromContextError(ctx.Err()).Err()
			case <-changed:
			}
		}
	}
}
