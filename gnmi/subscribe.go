package gnmi

import (
	"errors"
	"io"
	"slices"
	"time"

	gpb "github.com/openconfig/gnmi/proto/gnmi"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	data "github.com/uubk/gnxi-kit/v2/tree"
)

// minInterval is the shortest sample or heartbeat interval; it is also the
// sample interval of a subscription that names none.
const minInterval = time.Second

var errFirstList = status.Error(codes.InvalidArgument, "the first request of a subscription must be a subscription list")

// subscription is one path of a subscription list.
type subscription struct {
	// path as the client sent it.
	path *gpb.Path
	t    target
	// use is what the list is narrowed to.
	use models
	// sample marks a STREAM subscription in SAMPLE mode; the others send
	// on change.
	sample    bool
	every     time.Duration
	heartbeat time.Duration
	suppress  bool
	// nextSample and nextHeartbeat are when the next ones are due; zero
	// for none.
	nextSample, nextHeartbeat time.Time
	// last is the value a sample sent last, nil when the path held no data.
	last []byte
	sel  *selection
	sent map[string]sentValue
}

// Subscribe serves one subscription list. The first answer is the whole
// value at every subscribed path that holds data, in one notification,
// then sync_response. ONCE ends there; POLL sends the same again at every
// poll. A STREAM subscription in ON_CHANGE or TARGET_DEFINED mode sends a
// change as the updates and deletes of leaves between two snapshots below
// its path, in one notification; its heartbeat sends the whole value
// again. One in SAMPLE mode sends the whole value every sample interval,
// or a delete of the path once it holds no data. The empty path leaves out
// a state model without data; a STREAM reports its data, once there, as a
// change.
func (s *Server) Subscribe(stream gpb.GNMI_SubscribeServer) error {
	return s.subscribe(stream, false, nil)
}

// TelemetrySubscribe serves wildcard paths and PROTO. Open counts a validated
// subscription until its stream closes.
func (s *Server) TelemetrySubscribe(stream gpb.GNMI_SubscribeServer, open func(gpb.SubscriptionList_Mode) func()) error {
	return s.subscribe(stream, true, open)
}

func (s *Server) subscribe(stream gpb.GNMI_SubscribeServer, telemetry bool, open func(gpb.SubscriptionList_Mode) func()) error {
	req, err := stream.Recv()
	if errors.Is(err, io.EOF) {
		return nil
	}
	if err != nil {
		return err
	}
	list := req.GetSubscribe()
	if list == nil {
		return errFirstList
	}
	if err := checkEncoding(list.GetEncoding()); err != nil && !(telemetry && list.GetEncoding() == gpb.Encoding_PROTO) {
		return err
	}
	use, err := s.useModels(list.GetUseModels())
	if err != nil {
		return err
	}
	subs, err := s.subscriptions(list, use, telemetry)
	if err != nil {
		return err
	}
	sc := s.subscribed(subs, use)
	perModel := list.GetMode() == gpb.SubscriptionList_STREAM && list.GetEncoding() == gpb.Encoding_PROTO
	if perModel {
		for i, tr := range sc.trees {
			sc.optional[i] = tr.state
		}
	}
	v, err := s.view(sc)
	if err != nil {
		return err
	}
	if open != nil {
		defer open(list.GetMode())()
	}
	if list.GetMode() == gpb.SubscriptionList_STREAM {
		return s.stream(stream, list, subs, v)
	}
	if !list.GetUpdatesOnly() {
		if err := s.sendAll(stream, list, subs, v); err != nil {
			return err
		}
	}
	if err := sendSync(stream); err != nil {
		return err
	}
	if list.GetMode() == gpb.SubscriptionList_POLL {
		return s.poll(stream, list, subs, sc)
	}
	return nil
}

// subscriptions checks the subscriptions of list. A list without
// subscriptions subscribes to its prefix.
func (s *Server) subscriptions(list *gpb.SubscriptionList, use models, telemetry bool) ([]*subscription, error) {
	given := list.GetSubscription()
	if len(given) == 0 {
		given = []*gpb.Subscription{{Path: &gpb.Path{}}}
	}
	now := s.clock.Now()
	subs := make([]*subscription, 0, len(given))
	for _, g := range given {
		sub := &subscription{path: g.GetPath(), use: use}
		var err error
		if telemetry {
			sub.sel, err = s.selectTelemetry(list.GetPrefix(), g.GetPath(), use, true, true)
		} else {
			sub.t, err = s.resolveIn(use, list.GetPrefix(), g.GetPath())
		}
		if err != nil {
			return nil, err
		}
		if sub.path == nil {
			sub.path = &gpb.Path{}
		}
		if list.GetMode() == gpb.SubscriptionList_STREAM {
			if err := sub.setStream(g, now); err != nil {
				return nil, err
			}
		}
		subs = append(subs, sub)
	}
	return subs, nil
}

// setStream sets the mode and intervals of a STREAM subscription.
func (sub *subscription) setStream(g *gpb.Subscription, now time.Time) error {
	interval := func(name string, ns uint64) (time.Duration, error) {
		d := time.Duration(min(ns, uint64(1<<63-1)))
		if d != 0 && d < minInterval {
			return 0, status.Errorf(codes.InvalidArgument, "%s below %v is not supported", name, minInterval)
		}
		return d, nil
	}
	var err error
	if sub.heartbeat, err = interval("heartbeat_interval", g.GetHeartbeatInterval()); err != nil {
		return err
	}
	switch g.GetMode() {
	case gpb.SubscriptionMode_TARGET_DEFINED, gpb.SubscriptionMode_ON_CHANGE:
	case gpb.SubscriptionMode_SAMPLE:
		sub.sample = true
		if sub.every, err = interval("sample_interval", g.GetSampleInterval()); err != nil {
			return err
		}
		if sub.every == 0 {
			sub.every = minInterval
		}
		sub.suppress = g.GetSuppressRedundant()
		sub.nextSample = now.Add(sub.every)
	default:
		return status.Errorf(codes.InvalidArgument, "unknown subscription mode %d", g.GetMode())
	}
	if sub.heartbeat > 0 && !(sub.sel != nil && sub.sample) {
		sub.nextHeartbeat = now.Add(sub.heartbeat)
	}
	return nil
}

// covers reports whether the subscription reads the tree.
func (sub *subscription) covers(tr *tree) bool { return sub.t.covers(tr, sub.use) }

// subscribed returns the trees the subscriptions read, each once.
func (s *Server) subscribed(subs []*subscription, use models) scope {
	var sc scope
	for _, tr := range s.trees {
		covered, named := false, false
		for _, sub := range subs {
			if sub.sel != nil {
				if i := slices.Index(sub.sel.trees, tr); i >= 0 {
					covered = true
					named = named || !sub.sel.optional[i]
				}
				continue
			}
			if sub.t.covers(tr, use) {
				covered = true
				named = named || !sub.t.root()
			}
		}
		if covered {
			sc.add(tr, named)
		}
	}
	return sc
}

// whole returns the update that carries the whole value at the path of sub,
// nil when it holds no data.
func (sub *subscription) whole(v view, encoding gpb.Encoding) *gpb.Update {
	scoped := v
	if sub.t.root() && sub.t.origin != "" {
		scoped = view{}
		for i, tr := range v.trees {
			if sub.covers(tr) {
				scoped.trees, scoped.snaps = append(scoped.trees, tr), append(scoped.snaps, v.snaps[i])
			}
		}
	}
	raw, ok := scoped.value(sub.t, encoding == gpb.Encoding_JSON_IETF)
	if !ok {
		return nil
	}
	return &gpb.Update{Path: sub.path, Val: typedValue(raw, encoding)}
}

// rawJSON is the JSON in an update made for the encoding; nil without one.
func rawJSON(u *gpb.Update, enc gpb.Encoding) []byte {
	if enc == gpb.Encoding_JSON_IETF {
		return u.GetVal().GetJsonIetfVal()
	}
	return u.GetVal().GetJsonVal()
}

// sendAll sends the whole value at every subscribed path that holds data,
// in one notification; none when no path holds data.
func (s *Server) sendAll(stream gpb.GNMI_SubscribeServer, list *gpb.SubscriptionList, subs []*subscription, v view) error {
	n := &gpb.Notification{Prefix: list.GetPrefix(), Timestamp: v.time()}
	for _, sub := range subs {
		if sub.sel != nil {
			part := sub.sel.notification(v, list.GetEncoding())
			n.Prefix = part.Prefix
			n.Update = append(n.Update, part.Update...)
			if sub.sample {
				sub.samples(&gpb.Notification{}, part.Update, s.clock.Now())
			}
			continue
		}
		if u := sub.whole(v, list.GetEncoding()); u != nil {
			n.Update = append(n.Update, u)
			if sub.sample {
				sub.last = rawJSON(u, list.GetEncoding())
			}
		}
	}
	if len(n.Update) == 0 {
		return nil
	}
	return send(stream, n)
}

// poll sends everything again at every poll of the client.
// It ends when the stream's context does, as when its target is gone.
func (s *Server) poll(stream gpb.GNMI_SubscribeServer, list *gpb.SubscriptionList, subs []*subscription, sc scope) error {
	type received struct {
		req *gpb.SubscribeRequest
		err error
	}
	requests := make(chan received)
	go func() {
		for {
			req, err := stream.Recv()
			select {
			case requests <- received{req, err}:
			case <-stream.Context().Done():
				return
			}
			if err != nil {
				return
			}
		}
	}()
	for {
		var r received
		select {
		case <-stream.Context().Done():
			return nil
		case r = <-requests:
		}
		req, err := r.req, r.err
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
		if req.GetPoll() == nil {
			return status.Error(codes.InvalidArgument, "a POLL subscription takes only polls after its subscription list")
		}
		v, err := s.view(sc)
		if err != nil {
			return err
		}
		if err := s.sendAll(stream, list, subs, v); err != nil {
			return err
		}
		if err := sendSync(stream); err != nil {
			return err
		}
	}
}

func send(stream gpb.GNMI_SubscribeServer, n *gpb.Notification) error {
	return stream.Send(&gpb.SubscribeResponse{Response: &gpb.SubscribeResponse_Update{Update: n}})
}

func sendSync(stream gpb.GNMI_SubscribeServer) error {
	return stream.Send(&gpb.SubscribeResponse{Response: &gpb.SubscribeResponse_SyncResponse{SyncResponse: true}})
}

// relative returns the canonical path p of the tree tr as the client of a
// subscription sees it: without the elements its prefix already has, and
// with the origin of the subscribed path.
func relative(p data.Path, prefix *gpb.Path, origin string) *gpb.Path {
	out := &gpb.Path{Origin: origin}
	for _, e := range p.Elems()[len(prefix.GetElem()):] {
		out.Elem = append(out.Elem, &gpb.PathElem{Name: e.Name, Key: e.Keys})
	}
	return out
}
