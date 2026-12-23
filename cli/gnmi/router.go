package gnmi

import (
	"context"
	"slices"
	"strings"
	"sync/atomic"

	gpb "github.com/openconfig/gnmi/proto/gnmi"
	"github.com/uubk/gnxi-kit/v2/auth"
	kit "github.com/uubk/gnxi-kit/v2/gnmi"
	targets "github.com/uubk/gnxi-kit/v2/target"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// Router serves named switches and, at the empty target, the gateway.
type Router struct {
	*kit.Mux[*Server]
	targets.Registry[*Server]
	gate *auth.Gate
	own  atomic.Pointer[Server]
}

func NewRouter(gate *auth.Gate) *Router {
	r := &Router{gate: gate}
	r.Mux = kit.NewMux(r.server)
	return r
}

func (r *Router) Own(s *Server) { r.own.Store(s) }

func (r *Router) Reachable(ctx context.Context) []string {
	names := r.Names()
	if id, ok := auth.FromContext(ctx); ok {
		return slices.DeleteFunc(names, func(n string) bool { return !id.Reaches(n) })
	}
	return names
}

func (r *Router) Resolve(ctx context.Context, name string) (string, error) {
	_, _, err := r.server(ctx, name)
	if err != nil {
		return "", err
	}
	return name, nil
}

func (r *Router) server(ctx context.Context, name string) (*Server, context.Context, error) {
	if err := r.gate.Target(ctx, name); err != nil {
		return nil, nil, err
	}
	if name == "" {
		if own := r.own.Load(); own != nil {
			return own, context.Background(), nil
		}
		return nil, nil, status.Errorf(codes.NotFound, "the empty target is the gateway itself, which serves no model: name a switch in the target of the path prefix; the targets are %s", strings.Join(r.Reachable(ctx), ", "))
	}
	s, life, err := r.Lookup(name)
	if err != nil {
		return nil, nil, status.Errorf(codes.NotFound, "the gateway serves no target %q; the targets are %s", name, strings.Join(r.Reachable(ctx), ", "))
	}
	// Retirement waits for in-flight switch changes to finish.
	if method, _ := grpc.Method(ctx); method == gpb.GNMI_Set_FullMethodName {
		life = context.Background()
	}
	return s, life, nil
}

func (r *Router) Capabilities(context.Context, *gpb.CapabilityRequest) (*gpb.CapabilityResponse, error) {
	resp := &gpb.CapabilityResponse{SupportedEncodings: supportedEncodings(), GNMIVersion: version}
	servers := r.Values()
	if own := r.own.Load(); own != nil {
		servers = append([]*Server{own}, servers...)
	}
	for _, s := range servers {
		for _, t := range s.trees {
			if !slices.ContainsFunc(resp.SupportedModels, func(m *gpb.ModelData) bool { return m.GetName() == t.Module.Name }) {
				resp.SupportedModels = append(resp.SupportedModels, t.modelData())
			}
		}
	}
	return resp, nil
}
