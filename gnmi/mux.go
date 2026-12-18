package gnmi

import (
	"context"
	"errors"
	"io"
	"slices"

	gpb "github.com/openconfig/gnmi/proto/gnmi"
	"github.com/uubk/gnxi-kit/v2/auth"
	"github.com/uubk/gnxi-kit/v2/internal/rpcscope"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// Targets returns the server of the target with the name for the call of
// ctx, and the lifetime of the target, which ends with a gRPC status as its
// cause when the target goes away. An error carries a gRPC status.
type Targets[T gpb.GNMIServer] func(ctx context.Context, name string) (T, context.Context, error)

// Mux serves the gNMI service of several targets, each by its own Server:
// a request names its target in the target of its prefix, which every
// answer carries back.
type Mux[T gpb.GNMIServer] struct {
	gpb.UnimplementedGNMIServer
	targets     Targets[T]
	fleetModels []string
}

// NewMux serves targets resolved by a target.Registry or a service adapter over it.
func NewMux[T gpb.GNMIServer](targets Targets[T]) *Mux[T] {
	return &Mux[T]{targets: targets}
}

// NewFleetMux advertises the fleet's models together. Capabilities is
// gateway-wide; other calls select the target by prefix alone.
func NewFleetMux[T gpb.GNMIServer](targets Targets[T], models []string) *Mux[T] {
	return &Mux[T]{targets: targets, fleetModels: models}
}

// Capabilities has no prefix; metadata or the default selects the target.
func (m *Mux[T]) Capabilities(ctx context.Context, req *gpb.CapabilityRequest) (*gpb.CapabilityResponse, error) {
	if m.fleetModels != nil {
		resp := capabilities()
		for _, name := range m.fleetModels {
			resp.SupportedModels = append(resp.SupportedModels, &gpb.ModelData{Name: name})
		}
		return resp, nil
	}
	s, _, err := m.targets(ctx, "")
	if err != nil {
		return nil, err
	}
	return s.Capabilities(ctx, req)
}

func (m *Mux[T]) Get(ctx context.Context, req *gpb.GetRequest) (*gpb.GetResponse, error) {
	s, _, err := m.target(ctx, req.GetPrefix(), req.GetPath()...)
	if err != nil {
		return nil, err
	}
	return s.Get(ctx, req)
}

func (m *Mux[T]) Set(ctx context.Context, req *gpb.SetRequest) (*gpb.SetResponse, error) {
	paths := slices.Clone(req.GetDelete())
	for _, u := range req.GetReplace() {
		paths = append(paths, u.GetPath())
	}
	for _, u := range req.GetUpdate() {
		paths = append(paths, u.GetPath())
	}
	for _, u := range req.GetUnionReplace() {
		paths = append(paths, u.GetPath())
	}
	s, life, err := m.target(ctx, req.GetPrefix(), paths...)
	if err != nil {
		return nil, err
	}
	ctx, done := rpcscope.Context(ctx, life)
	defer done()
	if err := context.Cause(ctx); err != nil {
		return nil, err
	}
	resp, err := s.Set(ctx, req)
	if gone := context.Cause(life); gone != nil {
		return nil, gone
	}
	return resp, err
}

func (m *Mux[T]) Subscribe(stream gpb.GNMI_SubscribeServer) error {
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
	var paths []*gpb.Path
	for _, s := range list.GetSubscription() {
		paths = append(paths, s.GetPath())
	}
	s, life, err := m.target(stream.Context(), list.GetPrefix(), paths...)
	if err != nil {
		return err
	}
	// A subscription ends with its target, with the target's cause.
	ctx, done := rpcscope.Context(stream.Context(), life)
	defer done()
	err = s.Subscribe(&replayed{GNMI_SubscribeServer: stream, ctx: ctx, first: req})
	if gone := context.Cause(life); gone != nil && stream.Context().Err() == nil {
		return gone
	}
	return err
}

// target returns the server of the target the prefix names. The metadata
// of the call may name it too, and paths may not.
func (m *Mux[T]) target(ctx context.Context, prefix *gpb.Path, paths ...*gpb.Path) (T, context.Context, error) {
	var zero T
	name := prefix.GetTarget()
	if m.fleetModels != nil {
		header, err := auth.MetadataTarget(ctx)
		if err != nil {
			return zero, nil, err
		}
		if header != "" && header != name {
			return zero, nil, status.Error(codes.InvalidArgument, "prefix and metadata name different targets")
		}
	}
	for _, p := range paths {
		if p.GetTarget() != "" {
			return zero, nil, status.Error(codes.InvalidArgument, "a path names no target: the prefix does")
		}
	}
	return m.targets(ctx, name)
}

// replayed is a stream whose first request was read already, with the
// context ctx.
type replayed struct {
	gpb.GNMI_SubscribeServer
	ctx   context.Context
	first *gpb.SubscribeRequest
}

func (r *replayed) Context() context.Context { return r.ctx }

// Sends are serial. Returning on removal lets gRPC close the transport and
// release the one in-flight send even when the client never reads again.
func (r *replayed) Send(resp *gpb.SubscribeResponse) error {
	if err := context.Cause(r.ctx); err != nil {
		return err
	}
	done := make(chan error, 1)
	go func() { done <- r.GNMI_SubscribeServer.Send(resp) }()
	select {
	case err := <-done:
		return err
	case <-r.ctx.Done():
		return context.Cause(r.ctx)
	}
}

func (r *replayed) Recv() (*gpb.SubscribeRequest, error) {
	if f := r.first; f != nil {
		r.first = nil
		return f, nil
	}
	return r.GNMI_SubscribeServer.Recv()
}
