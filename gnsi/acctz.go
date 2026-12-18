package gnsi

import (
	"context"
	"errors"
	"io"
	"net"
	"strings"
	"time"

	gpb "github.com/openconfig/gnmi/proto/gnmi"
	acpb "github.com/openconfig/gnsi/acctz"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/encoding/prototext"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/anypb"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/uubk/gnxi-kit/v2/auth"
)

const (
	// historySize is how many records the gateway keeps for collectors
	// that connect later.
	historySize = 10000
	// maxPayload bounds the payload of a record; a larger request is
	// recorded as its text, cut to this length.
	maxPayload = 64 << 10
	// ipProtoTCP is the IP protocol of a gRPC connection.
	ipProtoTCP = 6
)

// services tell the kind of service of a method by the package it starts
// with.
var services = map[string]acpb.GrpcService_GrpcServiceType{
	"/gnmi.": acpb.GrpcService_GRPC_SERVICE_TYPE_GNMI,
	"/gnoi.": acpb.GrpcService_GRPC_SERVICE_TYPE_GNOI,
	"/gnsi.": acpb.GrpcService_GRPC_SERVICE_TYPE_GNSI,
}

// authnTypes are the authentication types of the ways a caller is known. A
// bearer token has none of its own in gNSI.
var authnTypes = map[string]acpb.AuthnDetail_AuthnType{
	auth.MethodNone:        acpb.AuthnDetail_AUTHN_TYPE_NONE,
	auth.MethodCertificate: acpb.AuthnDetail_AUTHN_TYPE_TLSCERT,
	auth.MethodPassword:    acpb.AuthnDetail_AUTHN_TYPE_PASSWORD,
}

func newAccounting(now func() time.Time, size int) *Accounting {
	return &Accounting{now: now, size: size, started: now(), next: 1, changed: make(chan struct{})}
}

func (s *Server) Account(ctx context.Context, c auth.Call) {
	s.acct.add(record(ctx, c, s.acct.now()), false)
}

func serviceType(method string) acpb.GrpcService_GrpcServiceType {
	for prefix, t := range services {
		if strings.HasPrefix(method, prefix) {
			return t
		}
	}
	return acpb.GrpcService_GRPC_SERVICE_TYPE_UNSPECIFIED
}

// record is the record of a call, whose component is the call's target.
func record(ctx context.Context, c auth.Call, now time.Time) *acpb.RecordResponse {
	id := c.Identity
	st := status.Convert(c.Err)
	authn := &acpb.AuthnDetail{Type: authnTypes[id.Method], Status: acpb.AuthnDetail_AUTHN_STATUS_SUCCESS}
	authz := &acpb.AuthzDetail{Status: acpb.AuthzDetail_AUTHZ_STATUS_PERMIT}
	switch st.Code() {
	case codes.OK:
	case codes.PermissionDenied:
		authz = &acpb.AuthzDetail{Status: acpb.AuthzDetail_AUTHZ_STATUS_DENY, Detail: st.Message()}
	default:
		authn.Status, authn.Cause = acpb.AuthnDetail_AUTHN_STATUS_FAIL, st.Message()
		authz = nil
	}
	r := sessionRecord(ctx, id, authn)
	r.SessionInfo.IpProto = ipProtoTCP
	svc := &acpb.GrpcService{RpcName: c.Method, Authz: authz, ServiceType: serviceType(c.Method)}
	if m, ok := c.Request.(proto.Message); ok {
		setPayload(svc, m)
	}
	r.Timestamp = timestamppb.New(now)
	r.ComponentName = c.Target
	r.ServiceRequest = &acpb.RecordResponse_GrpcService{GrpcService: svc}
	return r
}

// setPayload puts m into svc: as a proto when it is small enough,
// otherwise as its text, cut.
func setPayload(svc *acpb.GrpcService, m proto.Message) {
	if r, ok := m.(*gpb.SetRequest); ok {
		paths := func(updates []*gpb.Update) []*gpb.Update {
			var out []*gpb.Update
			for _, u := range updates {
				out = append(out, &gpb.Update{Path: u.GetPath()})
			}
			return out
		}
		m = &gpb.SetRequest{Prefix: r.GetPrefix(), Delete: r.GetDelete(), Update: paths(r.GetUpdate()), Replace: paths(r.GetReplace()), UnionReplace: paths(r.GetUnionReplace())}
	}
	if proto.Size(m) <= maxPayload {
		if a, err := anypb.New(m); err == nil {
			svc.Payload = &acpb.GrpcService_ProtoVal{ProtoVal: a}
			return
		}
	}
	text := prototext.Format(m)
	if len(text) > maxPayload {
		text, svc.PayloadIstruncated = text[:maxPayload], true
	}
	svc.Payload = &acpb.GrpcService_StringVal{StringVal: text}
}

func hostPort(a net.Addr) (string, uint32) {
	if t, ok := a.(*net.TCPAddr); ok {
		return t.IP.String(), uint32(t.Port) //nolint:gosec // a port
	}
	if a == nil {
		return "", 0
	}
	return a.String(), 0
}

type acctz struct {
	acpb.UnimplementedAcctzServer
	a *Accounting
}

// RecordSubscribe takes the time of the first request; later requests are
// read and left unanswered.
func (z *acctz) RecordSubscribe(stream grpc.BidiStreamingServer[acpb.RecordRequest, acpb.RecordResponse]) error {
	req, err := stream.Recv()
	if errors.Is(err, io.EOF) {
		return nil
	}
	if err != nil {
		return err
	}
	// A collector that closes its side goes on receiving; the stream ends
	// with its context.
	go func() {
		for {
			if _, err := stream.Recv(); err != nil {
				return
			}
		}
	}()
	return z.a.subscribe(stream.Context(), req.GetTimestamp(), stream.Send)
}

type acctzStream struct {
	acpb.UnimplementedAcctzStreamServer
	a *Accounting
}

func (z *acctzStream) RecordSubscribe(req *acpb.RecordRequest, stream grpc.ServerStreamingServer[acpb.RecordResponse]) error {
	return z.a.subscribe(stream.Context(), req.GetTimestamp(), stream.Send)
}
