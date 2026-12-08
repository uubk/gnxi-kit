package gnmi

import (
	"context"
	"time"

	gpb "github.com/openconfig/gnmi/proto/gnmi"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// Operation is a Set operation before its value is decoded against the model.
type Operation struct {
	Kind  gpb.UpdateResult_Operation
	Path  *gpb.Path
	Value *gpb.TypedValue
}

// ApplySet prepares every operation before applying the batch. An action runs
// after the edits, in request order, before the backend releases the target.
// A batch of actions alone runs without changing the configuration.
func ApplySet[T any](ctx context.Context, req *gpb.SetRequest,
	prepare func(Operation) (T, func(context.Context) error, error),
	apply func(context.Context, []T, func(context.Context) error) (time.Time, error),
) (*gpb.SetResponse, error) {
	if len(req.GetUnionReplace()) != 0 {
		return nil, status.Error(codes.Unimplemented, "union_replace is not supported")
	}
	var edits []T
	var actions []func(context.Context) error
	resp := &gpb.SetResponse{Prefix: req.GetPrefix()}
	add := func(kind gpb.UpdateResult_Operation, path *gpb.Path, value *gpb.TypedValue) error {
		edit, action, err := prepare(Operation{kind, path, value})
		if err != nil {
			return err
		}
		if action != nil {
			actions = append(actions, action)
		} else {
			edits = append(edits, edit)
		}
		resp.Response = append(resp.Response, &gpb.UpdateResult{Path: path, Op: kind})
		return nil
	}
	for _, p := range req.GetDelete() {
		if err := add(gpb.UpdateResult_DELETE, p, nil); err != nil {
			return nil, err
		}
	}
	for _, group := range []struct {
		kind   gpb.UpdateResult_Operation
		values []*gpb.Update
	}{{gpb.UpdateResult_REPLACE, req.GetReplace()}, {gpb.UpdateResult_UPDATE, req.GetUpdate()}} {
		for _, u := range group.values {
			if err := add(group.kind, u.GetPath(), u.GetVal()); err != nil {
				return nil, err
			}
		}
	}
	run := func(ctx context.Context) error {
		for _, a := range actions {
			if err := a(ctx); err != nil {
				return err
			}
		}
		return nil
	}
	at := time.Now()
	var err error
	if len(actions) > 0 && len(edits) == 0 {
		err = run(ctx)
	} else {
		at, err = apply(ctx, edits, run)
	}
	if err != nil {
		if _, ok := status.FromError(err); !ok {
			return nil, status.Error(codes.Internal, err.Error())
		}
		return nil, err
	}
	resp.Timestamp = at.UnixNano()
	return resp, nil
}
