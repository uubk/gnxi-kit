package gnoi_test

import (
	"context"
	"log/slog"
	"os"
	"path/filepath"
	"testing"
	"time"

	opb "github.com/openconfig/gnoi/os"
	spb "github.com/openconfig/gnoi/system"
	"github.com/uubk/gnxi-kit/v2/auth"
	"github.com/uubk/gnxi-kit/v2/gnmitest"
	"github.com/uubk/gnxi-kit/v2/gnoi"
	"github.com/uubk/gnxi-kit/v2/store"
	"github.com/uubk/gnxi-kit/v2/target"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
)

type clock struct {
	spb.UnimplementedSystemServer
	value uint64
}

func (c clock) Time(context.Context, *spb.TimeRequest) (*spb.TimeResponse, error) {
	return &spb.TimeResponse{Time: c.value}, nil
}

func (c clock) Ping(req *spb.PingRequest, s spb.System_PingServer) error {
	return s.Send(&spb.PingResponse{Source: req.GetDestination(), Time: int64(c.value)})
}

func (c clock) Traceroute(req *spb.TracerouteRequest, s spb.System_TracerouteServer) error {
	return s.Send(&spb.TracerouteResponse{Address: req.GetDestination(), Rtt: int64(c.value)})
}

func TestProbeDispatch(t *testing.T) {
	reg := target.New[gnoi.Backend]("controller", nil)
	reg.Put("edge", gnoi.Backend{System: clock{value: 22}})
	sys := spb.NewSystemClient(gnmitest.ServeRPC(t, gnoi.New(reg.Resolve).Register))
	ctx := metadata.AppendToOutgoingContext(t.Context(), auth.TargetKey, "edge")
	ping, err := sys.Ping(ctx, &spb.PingRequest{Destination: "probe"})
	if err != nil {
		t.Fatal(err)
	}
	p, err := ping.Recv()
	if err != nil || p.GetSource() != "probe" || p.GetTime() != 22 {
		t.Fatalf("Ping: %v, %v", p, err)
	}
	trace, err := sys.Traceroute(ctx, &spb.TracerouteRequest{Destination: "hop"})
	if err != nil {
		t.Fatal(err)
	}
	h, err := trace.Recv()
	if err != nil || h.GetAddress() != "hop" || h.GetRtt() != 22 {
		t.Fatalf("Traceroute: %v, %v", h, err)
	}
}

type installer struct{ opb.UnimplementedOSServer }

func (installer) Install(s opb.OS_InstallServer) error {
	if _, err := s.Recv(); err != nil {
		return err
	}
	if err := s.Send(&opb.InstallResponse{}); err != nil {
		return err
	}
	_, err := s.Recv()
	return err
}

func TestDispatch(t *testing.T) {
	p := filepath.Join(t.TempDir(), "credentials")
	log := slog.New(slog.DiscardHandler)
	if err := os.WriteFile(p, []byte("token ops admin ops-token\ntoken reader read-only read-token targets=edge\n"), 0600); err != nil {
		t.Fatal(err)
	}
	store, err := auth.Load(t.Context(), store.File(p), log, time.Now)
	if err != nil {
		t.Fatal(err)
	}
	methods := map[string]bool{}
	for _, m := range gnoi.Targeted() {
		methods[m] = true
	}
	gate := auth.New(auth.Options{Credentials: store, Log: log, Roles: gnoi.Roles(), Targeted: methods})
	reg := target.New[gnoi.Backend]("controller", gate.Target)
	reg.Put("controller", gnoi.Backend{System: clock{value: 11}})
	reg.Put("edge", gnoi.Backend{System: clock{value: 22}, OS: installer{}})
	conn := gnmitest.ServeRPC(t, gnoi.New(reg.Resolve).Register, grpc.UnaryInterceptor(gate.Unary()), grpc.StreamInterceptor(gate.Stream()))
	sys := spb.NewSystemClient(conn)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	root := metadata.AppendToOutgoingContext(ctx, "authorization", "Bearer ops-token")
	reader := metadata.AppendToOutgoingContext(ctx, "authorization", "Bearer read-token")
	edge := metadata.AppendToOutgoingContext(reader, auth.TargetKey, "edge")
	for _, tc := range []struct {
		ctx  context.Context
		want uint64
		code codes.Code
	}{{root, 11, codes.OK}, {edge, 22, codes.OK}, {reader, 0, codes.PermissionDenied}, {metadata.AppendToOutgoingContext(root, auth.TargetKey, "missing"), 0, codes.NotFound}} {
		v, err := sys.Time(tc.ctx, &spb.TimeRequest{})
		if status.Code(err) != tc.code || v.GetTime() != tc.want {
			t.Fatalf("Time = %v %v", v, err)
		}
	}
	if _, err := sys.Reboot(edge, &spb.RebootRequest{}); status.Code(err) != codes.PermissionDenied {
		t.Fatal(err)
	}
	if _, err := opb.NewOSClient(conn).Verify(root, &opb.VerifyRequest{}); status.Code(err) != codes.Unimplemented {
		t.Fatal(err)
	}
	s, err := opb.NewOSClient(conn).Install(metadata.AppendToOutgoingContext(root, auth.TargetKey, "edge"))
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Send(&opb.InstallRequest{}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Recv(); err != nil {
		t.Fatal(err)
	}
	reg.Remove("edge")
	if _, err := s.Recv(); status.Code(err) != codes.Unavailable {
		t.Fatalf("removed install: %v", err)
	}
}
