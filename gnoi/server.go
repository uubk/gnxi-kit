// Package gnoi dispatches System, OS and Healthz calls to one backend per target.
package gnoi

import (
	"context"

	hp "github.com/openconfig/gnoi/healthz"
	op "github.com/openconfig/gnoi/os"
	sp "github.com/openconfig/gnoi/system"
	"github.com/uubk/gnxi-kit/v2/auth"
	"github.com/uubk/gnxi-kit/v2/internal/rpcscope"
	"google.golang.org/grpc"
)

// Backend may omit services or embed their generated Unimplemented servers.
type Backend struct {
	System  sp.SystemServer
	OS      op.OSServer
	Healthz hp.HealthzServer
}
type Server struct {
	sp.UnimplementedSystemServer
	op.UnimplementedOSServer
	hp.UnimplementedHealthzServer
	resolve func(context.Context, string) (Backend, context.Context, error)
}

// New takes target.Registry[Backend].Resolve, or an adapter with the same contract.
func New(resolve func(context.Context, string) (Backend, context.Context, error)) *Server {
	return &Server{resolve: resolve}
}
func (s *Server) Register(r grpc.ServiceRegistrar) {
	sp.RegisterSystemServer(r, s)
	op.RegisterOSServer(r, s)
	hp.RegisterHealthzServer(r, s)
}
func route[T any](ctx context.Context, s *Server, call func(context.Context, Backend) (T, error)) (T, error) {
	var zero T
	b, life, err := s.resolve(ctx, "")
	if err != nil {
		return zero, err
	}
	ctx, done := rpcscope.Context(ctx, life)
	defer done()
	if err := context.Cause(ctx); err != nil {
		return zero, err
	}
	if b.System == nil {
		b.System = sp.UnimplementedSystemServer{}
	}
	if b.OS == nil {
		b.OS = op.UnimplementedOSServer{}
	}
	if b.Healthz == nil {
		b.Healthz = hp.UnimplementedHealthzServer{}
	}
	v, err := call(ctx, b)
	if gone := context.Cause(life); gone != nil {
		return zero, gone
	}
	return v, err
}

func (s *Server) Reboot(ctx context.Context, r *sp.RebootRequest) (*sp.RebootResponse, error) {
	return route(ctx, s, func(ctx context.Context, b Backend) (*sp.RebootResponse, error) { return b.System.Reboot(ctx, r) })
}
func (s *Server) RebootStatus(ctx context.Context, r *sp.RebootStatusRequest) (*sp.RebootStatusResponse, error) {
	return route(ctx, s, func(ctx context.Context, b Backend) (*sp.RebootStatusResponse, error) {
		return b.System.RebootStatus(ctx, r)
	})
}
func (s *Server) CancelReboot(ctx context.Context, r *sp.CancelRebootRequest) (*sp.CancelRebootResponse, error) {
	return route(ctx, s, func(ctx context.Context, b Backend) (*sp.CancelRebootResponse, error) {
		return b.System.CancelReboot(ctx, r)
	})
}
func (s *Server) Time(ctx context.Context, r *sp.TimeRequest) (*sp.TimeResponse, error) {
	return route(ctx, s, func(ctx context.Context, b Backend) (*sp.TimeResponse, error) { return b.System.Time(ctx, r) })
}
func (s *Server) Ping(r *sp.PingRequest, stream sp.System_PingServer) error {
	_, err := route(stream.Context(), s, func(ctx context.Context, b Backend) (struct{}, error) {
		return struct{}{}, b.System.Ping(r, rpcscope.Out[sp.PingResponse]{ServerStreamingServer: stream, Ctx: ctx})
	})
	return err
}
func (s *Server) Traceroute(r *sp.TracerouteRequest, stream sp.System_TracerouteServer) error {
	_, err := route(stream.Context(), s, func(ctx context.Context, b Backend) (struct{}, error) {
		return struct{}{}, b.System.Traceroute(r, rpcscope.Out[sp.TracerouteResponse]{ServerStreamingServer: stream, Ctx: ctx})
	})
	return err
}
func (s *Server) Activate(ctx context.Context, r *op.ActivateRequest) (*op.ActivateResponse, error) {
	return route(ctx, s, func(ctx context.Context, b Backend) (*op.ActivateResponse, error) { return b.OS.Activate(ctx, r) })
}
func (s *Server) Verify(ctx context.Context, r *op.VerifyRequest) (*op.VerifyResponse, error) {
	return route(ctx, s, func(ctx context.Context, b Backend) (*op.VerifyResponse, error) { return b.OS.Verify(ctx, r) })
}
func (s *Server) Install(stream op.OS_InstallServer) error {
	_, err := route(stream.Context(), s, func(ctx context.Context, b Backend) (struct{}, error) {
		return struct{}{}, b.OS.Install(rpcscope.Bidi[op.InstallRequest, op.InstallResponse]{BidiStreamingServer: stream, Ctx: ctx})
	})
	return err
}
func (s *Server) Get(ctx context.Context, r *hp.GetRequest) (*hp.GetResponse, error) {
	return route(ctx, s, func(ctx context.Context, b Backend) (*hp.GetResponse, error) { return b.Healthz.Get(ctx, r) })
}
func (s *Server) List(ctx context.Context, r *hp.ListRequest) (*hp.ListResponse, error) {
	return route(ctx, s, func(ctx context.Context, b Backend) (*hp.ListResponse, error) { return b.Healthz.List(ctx, r) })
}
func (s *Server) Check(ctx context.Context, r *hp.CheckRequest) (*hp.CheckResponse, error) {
	return route(ctx, s, func(ctx context.Context, b Backend) (*hp.CheckResponse, error) { return b.Healthz.Check(ctx, r) })
}
func (s *Server) Acknowledge(ctx context.Context, r *hp.AcknowledgeRequest) (*hp.AcknowledgeResponse, error) {
	return route(ctx, s, func(ctx context.Context, b Backend) (*hp.AcknowledgeResponse, error) {
		return b.Healthz.Acknowledge(ctx, r)
	})
}
func (s *Server) Artifact(r *hp.ArtifactRequest, stream hp.Healthz_ArtifactServer) error {
	_, err := route(stream.Context(), s, func(ctx context.Context, b Backend) (struct{}, error) {
		return struct{}{}, b.Healthz.Artifact(r, rpcscope.Out[hp.ArtifactResponse]{ServerStreamingServer: stream, Ctx: ctx})
	})
	return err
}

func Roles() map[string]auth.Role {
	return map[string]auth.Role{sp.System_SetPackage_FullMethodName: auth.Admin, sp.System_Time_FullMethodName: auth.ReadOnly, sp.System_RebootStatus_FullMethodName: auth.ReadOnly, sp.System_CancelReboot_FullMethodName: auth.Admin, sp.System_Reboot_FullMethodName: auth.Admin, op.OS_Verify_FullMethodName: auth.ReadOnly, op.OS_Activate_FullMethodName: auth.Admin, op.OS_Install_FullMethodName: auth.Admin, hp.Healthz_Get_FullMethodName: auth.ReadOnly, hp.Healthz_List_FullMethodName: auth.ReadOnly, hp.Healthz_Artifact_FullMethodName: auth.ReadOnly, hp.Healthz_Check_FullMethodName: auth.ReadWrite, hp.Healthz_Acknowledge_FullMethodName: auth.ReadWrite}
}
func Targeted() []string {
	var out []string
	for m := range Roles() {
		out = append(out, m)
	}
	return out
}
