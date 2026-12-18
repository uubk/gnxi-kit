package gnmi

import (
	"bytes"
	"context"

	gpb "github.com/openconfig/gnmi/proto/gnmi"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	data "github.com/uubk/gnxi-kit/v2/tree"
)

// Get answers each path with one notification that holds the whole value at
// the path. A request without paths asks for the prefix. The configuration
// is CONFIG data, the state models STATE and OPERATIONAL data. A path
// without data is NotFound, except the empty path, whose notification then
// has no update. The empty path leaves out a state model that has no data
// loaded; a path inside such a model is Unavailable.
func (s *Server) Get(_ context.Context, req *gpb.GetRequest) (*gpb.GetResponse, error) {
	return s.get(req, false)
}

// TelemetryGet accepts wildcard paths and PROTO. JSON uses ordered
// object members and RFC 7951 scalar values for both JSON encodings.
func (s *Server) TelemetryGet(_ context.Context, req *gpb.GetRequest) (*gpb.GetResponse, error) {
	return s.get(req, true)
}

func (s *Server) get(req *gpb.GetRequest, telemetry bool) (*gpb.GetResponse, error) {
	if err := checkEncoding(req.GetEncoding()); err != nil && !(telemetry && req.GetEncoding() == gpb.Encoding_PROTO) {
		return nil, err
	}
	use, err := s.useModels(req.GetUseModels())
	if err != nil {
		return nil, err
	}
	var config, state bool
	switch req.GetType() {
	case gpb.GetRequest_ALL:
		config, state = true, true
	case gpb.GetRequest_CONFIG:
		config = true
	case gpb.GetRequest_STATE, gpb.GetRequest_OPERATIONAL:
		state = true
	default:
		return nil, status.Errorf(codes.InvalidArgument, "unknown data type %d", req.GetType())
	}
	paths := req.GetPath()
	if len(paths) == 0 {
		paths = []*gpb.Path{{}}
	}
	resp := &gpb.GetResponse{}
	for _, p := range paths {
		if telemetry {
			n, err := s.readTelemetry(req.GetPrefix(), p, use, config, state, req.GetEncoding())
			if err != nil {
				return nil, err
			}
			resp.Notification = append(resp.Notification, n)
			continue
		}
		t, err := s.resolveIn(use, req.GetPrefix(), p)
		if err != nil {
			return nil, err
		}
		if !t.root() && (t.tree.state && !state || !t.tree.state && !config) {
			return nil, status.Error(codes.NotFound, "the path holds no data of the type asked for")
		}
		var sc scope
		for _, tr := range s.trees {
			if t.covers(tr, use) && (tr.state && state || !tr.state && config) {
				sc.add(tr, !t.root())
			}
		}
		view, err := s.view(sc)
		if err != nil {
			return nil, err
		}
		n := &gpb.Notification{Prefix: req.GetPrefix(), Timestamp: view.time()}
		raw, ok := view.value(t, req.GetEncoding() == gpb.Encoding_JSON_IETF)
		switch {
		case ok:
			n.Update = []*gpb.Update{{Path: p, Val: typedValue(raw, req.GetEncoding())}}
		case !t.root():
			return nil, status.Error(codes.NotFound, "the path holds no data")
		default:
			n.Timestamp = s.clock.Now().UnixNano()
		}
		resp.Notification = append(resp.Notification, n)
	}
	return resp, nil
}

// scope is the trees a request reads.
type scope struct {
	trees []*tree
	// optional marks the trees that are left out while they have no data:
	// the state models only the root covers. The configuration, and a
	// model a path names, have to have data.
	optional []bool
}

// add puts the tree into the scope; named says that a path names it.
func (sc *scope) add(tr *tree, named bool) {
	sc.trees = append(sc.trees, tr)
	sc.optional = append(sc.optional, tr.state && !named)
}

// view is the data of the trees of a scope at one moment.
type view struct {
	scope
	// snaps holds nil for an optional tree without data.
	snaps []*data.Snapshot
}

// view takes the current data of the scope; Unavailable when a tree that
// is not optional has none.
func (s *Server) view(sc scope) (view, error) {
	v := view{scope: sc}
	for i, t := range sc.trees {
		snap, _ := t.Source.Current()
		if snap == nil && !sc.optional[i] {
			if !t.state {
				return v, status.Errorf(codes.Unavailable, "no configuration is loaded: no data of %s is loaded", t.Module)
			}
			return v, status.Errorf(codes.Unavailable, "no data of %s is loaded", t.Module)
		}
		v.snaps = append(v.snaps, snap)
	}
	return v, nil
}

// held takes the current data of the scope, with nil for every tree that
// has none.
func (s *Server) held(sc scope) view {
	v := view{scope: sc}
	for _, t := range sc.trees {
		snap, _ := t.Source.Current()
		v.snaps = append(v.snaps, snap)
	}
	return v
}

// time is the time of the newest data in the view.
func (v view) time() int64 {
	var newest int64
	for _, snap := range v.snaps {
		if snap != nil {
			newest = max(newest, snap.Time.UnixNano())
		}
	}
	return newest
}

// snapshot returns the data of the tree, nil when the view has none.
func (v view) snapshot(t *tree) *data.Snapshot {
	for i, tr := range v.trees {
		if tr == t && i < len(v.snaps) {
			return v.snaps[i]
		}
	}
	return nil
}

// value renders what the target names; ok is false when it holds no data.
func (v view) value(t target, ietf bool) (raw []byte, ok bool) {
	if t.root() {
		var b bytes.Buffer
		for _, snap := range v.snaps {
			if snap == nil {
				continue
			}
			if b.Len() > 0 {
				b.WriteByte(',')
			}
			member := data.RootJSON(snap.Tree.WithoutSecrets(), ietf)
			b.Write(member[1 : len(member)-1])
		}
		if b.Len() == 0 {
			return nil, false
		}
		return append(append([]byte{'{'}, b.Bytes()...), '}'), true
	}
	snap := v.snapshot(t.tree)
	if snap == nil {
		return nil, false
	}
	n, ok := data.Lookup(snap.Tree, t.path)
	if !ok || n.Schema().Secret {
		return nil, false
	}
	return data.JSON(n.WithoutSecrets(), ietf), true
}
