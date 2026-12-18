package gnmi

import (
	"context"
	"errors"
	"strconv"
	"time"

	gpb "github.com/openconfig/gnmi/proto/gnmi"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/uubk/gnxi-kit/v2/schema"
	data "github.com/uubk/gnxi-kit/v2/tree"
)

// setOp is one operation of a SetRequest, checked against the schema.
type setOp struct {
	op gpb.UpdateResult_Operation
	t  target
	// value of a replace or update.
	value data.Value
}

// Set applies the deletes, then the replaces, then the updates, as one
// change of the configuration.
func (s *Server) Set(ctx context.Context, req *gpb.SetRequest) (*gpb.SetResponse, error) {
	config := s.trees[0]
	writer, ok := config.Source.(Writer)
	if !ok {
		return nil, status.Error(codes.Unimplemented, "the configuration is served read-only")
	}
	return ApplySet(ctx, req, func(o Operation) (setOp, func(context.Context) error, error) {
		op, err := s.setOp(req.GetPrefix(), o.Path, o.Kind, o.Value)
		return op, nil, err
	}, func(ctx context.Context, ops []setOp, _ func(context.Context) error) (time.Time, error) {
		snap, err := writer.Change(ctx, func(tree *data.Node) (*data.Node, error) {
			for _, op := range ops {
				var err error
				switch op.op {
				case gpb.UpdateResult_DELETE:
					tree, err = data.Delete(tree, op.t.path)
				case gpb.UpdateResult_REPLACE:
					tree, err = data.Replace(tree, op.t.path, op.value)
				default:
					tree, err = data.Update(tree, op.t.path, op.value)
				}
				if err != nil {
					return nil, status.Error(codes.InvalidArgument, err.Error())
				}
			}
			if err := tree.Validate(); err != nil {
				return nil, status.Error(codes.InvalidArgument, err.Error())
			}
			return tree, nil
		})
		if err != nil {
			if _, ok := status.FromError(err); !ok {
				s.log.Error("change failed", "err", err)
			}
			return time.Time{}, err
		}
		return snap.Time, nil
	})
}

// setOp checks one operation against the configuration schema.
func (s *Server) setOp(prefix, path *gpb.Path, kind gpb.UpdateResult_Operation, v *gpb.TypedValue) (setOp, error) {
	op := setOp{op: kind}
	t, err := s.resolve(prefix, path, codes.InvalidArgument)
	if err != nil {
		return op, err
	}
	config := s.trees[0]
	if t.root() {
		if t.origin != "" && t.origin != config.Module {
			return op, status.Error(codes.InvalidArgument, "state data is read-only")
		}
		// The root is the top container of the configuration, with the
		// value wrapped in it.
		t.path = data.Top(config.Root)
		t.tree = config
		if kind != gpb.UpdateResult_DELETE {
			raw, err := jsonOf(v)
			if err != nil {
				return op, err
			}
			if op.value, err = data.ParseRoot(config.Root, raw); err != nil {
				return op, status.Error(codes.InvalidArgument, err.Error())
			}
		}
		op.t = t
		return op, nil
	}
	if t.tree.state {
		return op, status.Error(codes.InvalidArgument, "state data is read-only")
	}
	op.t = t
	if kind == gpb.UpdateResult_DELETE {
		return op, nil
	}
	if op.value, err = parseValue(t.path, v); err != nil {
		return op, err
	}
	return op, nil
}

// jsonOf returns the JSON of a value that has to be JSON.
func jsonOf(v *gpb.TypedValue) ([]byte, error) {
	switch x := v.GetValue().(type) {
	case *gpb.TypedValue_JsonVal:
		return x.JsonVal, nil
	case *gpb.TypedValue_JsonIetfVal:
		return x.JsonIetfVal, nil
	case nil:
		return nil, status.Error(codes.InvalidArgument, "the value is missing")
	}
	return nil, status.Error(codes.InvalidArgument, "the value at the root is JSON")
}

// parseValue reads the value of a replace or update for the path.
func parseValue(p data.Path, v *gpb.TypedValue) (data.Value, error) {
	var value data.Value
	var err error
	switch x := v.GetValue().(type) {
	case nil:
		return value, status.Error(codes.InvalidArgument, "the value is missing")
	case *gpb.TypedValue_JsonVal:
		value, err = data.ParseJSON(p, x.JsonVal)
	case *gpb.TypedValue_JsonIetfVal:
		value, err = data.ParseJSON(p, x.JsonIetfVal)
	case *gpb.TypedValue_StringVal, *gpb.TypedValue_IntVal, *gpb.TypedValue_UintVal:
		var text string
		if text, err = scalarText(v); err != nil {
			return value, err
		}
		value, err = data.ParseScalar(p, text)
	case *gpb.TypedValue_BoolVal:
		switch {
		case p.Schema().Kind != schema.Flag:
			value, err = data.ParseScalar(p, strconv.FormatBool(x.BoolVal))
		case x.BoolVal:
			value, err = data.ParseFlag(p)
		default:
			return value, status.Errorf(codes.InvalidArgument, "%s is removed with a delete, not by setting it to false", p.Schema().Name)
		}
	case *gpb.TypedValue_LeaflistVal:
		var texts []string
		for _, e := range x.LeaflistVal.GetElement() {
			text, err := scalarText(e)
			if err != nil {
				return value, err
			}
			texts = append(texts, text)
		}
		value, err = data.ParseList(p, texts)
	default:
		return value, status.Errorf(codes.Unimplemented, "values of the kind %T are not supported", x)
	}
	if err != nil {
		if errors.Is(err, data.ErrBadValue) {
			return value, status.Error(codes.InvalidArgument, err.Error())
		}
		return value, status.Error(codes.Internal, err.Error())
	}
	return value, nil
}

// scalarText is the text of a scalar in a leaf-list value.
func scalarText(v *gpb.TypedValue) (string, error) {
	switch x := v.GetValue().(type) {
	case *gpb.TypedValue_StringVal:
		return x.StringVal, nil
	case *gpb.TypedValue_IntVal:
		return strconv.FormatInt(x.IntVal, 10), nil
	case *gpb.TypedValue_UintVal:
		return strconv.FormatUint(x.UintVal, 10), nil
	case *gpb.TypedValue_BoolVal:
		return strconv.FormatBool(x.BoolVal), nil
	}
	return "", status.Errorf(codes.Unimplemented, "values of the kind %T in a leaf-list are not supported", v.GetValue())
}
