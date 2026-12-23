package gnmi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	gpb "github.com/openconfig/gnmi/proto/gnmi"
	kit "github.com/uubk/gnxi-kit/v2/gnmi"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/uubk/gnxi-kit/v2/cli/conf"
)

// Writer is a Source whose configuration can be changed.
type Writer interface {
	Source
	// Change reads the configuration, makes the switch hold what edit
	// returns for it, then runs then, before anything else reaches the
	// switch, and returns the configuration read back. An error carries a
	// gRPC status; one of edit or then passes unchanged.
	Change(ctx context.Context, edit func(conf.Tree) (conf.Tree, error), then func(context.Context) error) (*Snapshot, error)
}

// setOp is one operation of a SetRequest, checked against the grammar.
type setOp struct {
	op   gpb.UpdateResult_Operation
	path *gpb.Path
	t    target
	// value is the decoded value of a replace or update.
	value any
}

// Set applies the deletes, then the replaces, then the updates of a request,
// each in the order given, to the configuration as the switch holds it when
// the request runs, and makes the switch hold the result. A replace sets
// the value at its path and removes what the value leaves out below it; an
// update merges the value in. A delete of a path that holds nothing is no
// error; that of the empty path removes the whole configuration. Values are
// JSON or JSON_IETF; a leaf also takes a scalar of TypedValue, a leaf-list a
// ScalarArray of them, and a flag a true BoolVal or the JSON true. State
// data is read-only.
// The request edits the configuration as Get gives it; a text that reads as
// the one the switch holds stays as the switch holds it, quotes and all.
//
// A replace or update that writes true to the leaf of an Action asks for it.
// Actions run in the order given once the switch holds the changes of the
// request, before another request reaches the switch, and not at all when
// those fail; a request of actions alone changes nothing.
func (s *Server) Set(ctx context.Context, req *gpb.SetRequest) (*gpb.SetResponse, error) {
	w, ok := s.trees[0].Source.(Writer)
	if !ok {
		return nil, status.Error(codes.Unimplemented,
			"Set is refused: the gateway serves a configuration file, which it does not change; it takes Set when it serves a switch")
	}
	prefix := req.GetPrefix()
	held := ""
	prepare := func(o kit.Operation) (setOp, func(context.Context) error, error) {
		name := pathString(prefix, o.Path)
		if a := s.action(prefix, o.Path); a != nil {
			if o.Kind == gpb.UpdateResult_DELETE {
				return setOp{}, nil, status.Errorf(codes.InvalidArgument, "%s: the leaf holds no data to delete; true asks for what it does", name)
			}
			if !asks(o.Value) {
				return setOp{}, nil, status.Errorf(codes.InvalidArgument, "%s: true asks for what the leaf does; it takes no other value", name)
			}
			return setOp{}, func(ctx context.Context) error {
				if err := a.Run(ctx); err != nil {
					st, _ := status.FromError(err)
					return status.Errorf(st.Code(), "%s: %s%s", name, held, st.Message())
				}
				return nil
			}, nil
		}
		t, err := s.writable(prefix, o.Path)
		op := setOp{op: o.Kind, path: o.Path, t: t}
		if err != nil || o.Kind == gpb.UpdateResult_DELETE {
			return op, nil, err
		}
		op.value, err = s.decode(t, o.Value)
		if err != nil {
			code, msg := codes.InvalidArgument, err.Error()
			if st, ok := status.FromError(err); ok {
				code, msg = st.Code(), st.Message()
			}
			return op, nil, status.Errorf(code, "%s: %s", name, msg)
		}
		return op, nil, nil
	}
	return kit.ApplySet(ctx, req, prepare, func(ctx context.Context, ops []setOp, then func(context.Context) error) (time.Time, error) {
		held = "the switch holds the changes of the request, but "
		snap, err := w.Change(ctx, func(tree conf.Tree) (conf.Tree, error) { return s.edit(tree, prefix, ops) }, then)
		if err != nil {
			return time.Time{}, err
		}
		return snap.Time, nil
	})
}

// action is the action whose leaf prefix and path name, nil for any other
// path.
func (s *Server) action(prefix, path *gpb.Path) *Action {
	t, err := s.resolve(prefix, path)
	if err != nil || t.top {
		return nil
	}
	names := make([]string, len(t.path))
	for i, e := range t.path {
		names[i] = e.Name
	}
	for i, a := range t.tree.Actions {
		if slices.Equal(a.Path, names) {
			return &t.tree.Actions[i]
		}
	}
	return nil
}

// asks reports whether v is true, as a scalar or as JSON.
func asks(v *gpb.TypedValue) bool {
	switch x := v.GetValue().(type) {
	case *gpb.TypedValue_BoolVal:
		return x.BoolVal
	case *gpb.TypedValue_JsonIetfVal:
		return strings.TrimSpace(string(x.JsonIetfVal)) == "true"
	case *gpb.TypedValue_JsonVal:
		return strings.TrimSpace(string(x.JsonVal)) == "true"
	}
	return false
}

// writable resolves a path of a Set, which must lie in the configuration. A
// wildcard is refused, for a delete too: what a request removes from the
// switch stands in the request.
func (s *Server) writable(prefix, path *gpb.Path) (target, error) {
	t, err := s.resolve(prefix, path)
	switch {
	case err != nil:
		return target{}, err
	case t.tree.state:
		return target{}, status.Errorf(codes.InvalidArgument, "%s: state data is read-only", pathString(prefix, path))
	}
	return t, nil
}

// edit applies ops to held, the configuration as the switch holds it.
func (s *Server) edit(held conf.Tree, prefix *gpb.Path, ops []setOp) (conf.Tree, error) {
	root := s.trees[0].Root
	tree := conf.Shown(root, held)
	for _, o := range ops {
		var err error
		switch o.op {
		case gpb.UpdateResult_DELETE:
			tree, err = conf.Delete(root, tree, o.t.path)
		case gpb.UpdateResult_REPLACE:
			tree, err = conf.Replace(root, tree, o.t.path, o.value)
		default:
			tree, err = conf.Merge(root, tree, o.t.path, o.value)
		}
		if err != nil {
			return nil, status.Errorf(codes.InvalidArgument, "%s: %v", pathString(prefix, o.path), err)
		}
	}
	tree, err := conf.Held(root, held, tree)
	if err != nil {
		return nil, status.Error(codes.InvalidArgument, err.Error())
	}
	return tree, nil
}

// decode reads v as a value of what t names. The value of the empty path is
// the data tree, which holds the configuration and no state.
func (s *Server) decode(t target, v *gpb.TypedValue) (any, error) {
	cfg := s.trees[0]
	data, err := s.valueJSON(t, v)
	if err != nil {
		return nil, err
	}
	if !t.top {
		var keys map[string]string
		if len(t.path) > 0 {
			keys = t.path[len(t.path)-1].Keys
		}
		return conf.DecodeJSON(t.node, keys, data, cfg.Module.Name)
	}
	var members map[string]json.RawMessage
	if err := json.Unmarshal(data, &members); err != nil {
		return nil, fmt.Errorf("decode: %w", err)
	}
	var inner json.RawMessage
	for name, m := range members {
		switch tr := top(s.trees, name); {
		case tr == nil:
			return nil, fmt.Errorf("the data tree has no member %q", name)
		case tr.state:
			return nil, fmt.Errorf("%s: state data is read-only", name)
		case inner != nil:
			return nil, fmt.Errorf("the data tree holds %s twice", tr.Root.Name)
		}
		inner = m
	}
	if inner == nil {
		return nil, fmt.Errorf("the data tree is an object with the member %q", cfg.Module.Name+":"+cfg.Root.Name)
	}
	return conf.DecodeJSON(cfg.Root, nil, inner, cfg.Module.Name)
}

var errFlag = errors.New("a flag is set with true and removed with a delete")

// valueJSON is v as JSON. A scalar becomes the JSON of the same value.
func (s *Server) valueJSON(t target, v *gpb.TypedValue) ([]byte, error) {
	switch x := v.GetValue().(type) {
	case *gpb.TypedValue_JsonIetfVal:
		return flagJSON(t, x.JsonIetfVal)
	case *gpb.TypedValue_JsonVal:
		return flagJSON(t, x.JsonVal)
	case *gpb.TypedValue_LeaflistVal:
		if t.top || t.node.Kind != conf.KLeafList {
			return nil, errors.New("a leaf-list value for a node that is not a leaf-list")
		}
		items := make([]json.RawMessage, 0, len(x.LeaflistVal.GetElement()))
		for _, e := range x.LeaflistVal.GetElement() {
			item, err := scalarJSON(e)
			if err != nil {
				return nil, err
			}
			items = append(items, item)
		}
		return json.Marshal(items)
	case nil:
		return nil, errors.New("no value")
	}
	if t.top {
		return nil, errors.New("a scalar value for the data tree")
	}
	switch t.node.Kind {
	case conf.KLeaf, conf.KBool:
	case conf.KFlag:
		if !v.GetBoolVal() {
			return nil, errFlag
		}
		return []byte("[null]"), nil
	default:
		return nil, fmt.Errorf("a scalar value for %s, which is not a leaf", t.node.Name)
	}
	return scalarJSON(v)
}

// flagJSON is data, the JSON of a value of t. That of a flag is also true,
// as a true BoolVal is: gnmic 0.50.0 sends it for "--update-value true",
// and null for "[null]".
func flagJSON(t target, data []byte) ([]byte, error) {
	if t.top || t.node.Kind != conf.KFlag {
		return data, nil
	}
	switch strings.TrimSpace(string(data)) {
	case "true":
		return []byte("[null]"), nil
	case "false", "null":
		return nil, errFlag
	}
	return data, nil
}

func scalarJSON(v *gpb.TypedValue) ([]byte, error) {
	switch x := v.GetValue().(type) {
	case *gpb.TypedValue_StringVal:
		return json.Marshal(x.StringVal)
	case *gpb.TypedValue_UintVal:
		return []byte(strconv.FormatUint(x.UintVal, 10)), nil
	case *gpb.TypedValue_IntVal:
		return []byte(strconv.FormatInt(x.IntVal, 10)), nil
	case *gpb.TypedValue_BoolVal:
		return json.Marshal(x.BoolVal)
	}
	return nil, status.Errorf(codes.Unimplemented, "value type %T is not supported; use JSON, JSON_IETF, or a string, integer or bool scalar", v.GetValue())
}
