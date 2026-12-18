package gnsi_test

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"testing"
	"time"

	ac "github.com/openconfig/gnsi/acctz"
	ap "github.com/openconfig/gnsi/authz"
	cp "github.com/openconfig/gnsi/certz"
	"github.com/uubk/gnxi-kit/v2/auth"
	"github.com/uubk/gnxi-kit/v2/gnmitest"
	"github.com/uubk/gnxi-kit/v2/gnsi"
	"github.com/uubk/gnxi-kit/v2/store"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
)

func serve(t *testing.T, dir string, setup ...func(*gnsi.Server, *auth.Gate)) (*grpc.ClientConn, *gnsi.Server, *auth.Store) {
	t.Helper()
	log := slog.New(slog.DiscardHandler)
	p := filepath.Join(t.TempDir(), "auth")
	if err := os.WriteFile(p, []byte("token root admin root-token\ntoken limited admin scoped targets=edge\npassword operator admin initial\n"), 0600); err != nil {
		t.Fatal(err)
	}
	creds, err := auth.Load(t.Context(), store.File(p), log, time.Now)
	if err != nil {
		t.Fatal(err)
	}
	s, err := gnsi.New(t.Context(), gnsi.Options{Settings: store.Dir(dir), Secrets: store.Dir(dir), Log: log})
	if err != nil {
		t.Fatal(err)
	}
	gate := auth.New(auth.Options{Credentials: creds, Roles: gnsi.Roles(), Account: s.Account, Log: log})
	s.Bind(gate)
	for _, f := range setup {
		f(s, gate)
	}
	return gnmitest.ServeRPC(t, s.Register, grpc.UnaryInterceptor(gate.Unary()), grpc.StreamInterceptor(gate.Stream())), s, creds
}

func TestGatewayServices(t *testing.T) {
	dir := t.TempDir()
	conn, s, _ := serve(t, dir)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	root := metadata.AppendToOutgoingContext(ctx, "authorization", "Bearer root-token")
	limited := metadata.AppendToOutgoingContext(ctx, "authorization", "Bearer scoped", auth.TargetKey, "edge")
	cert := cp.NewCertzClient(conn)
	if _, err := cert.AddProfile(limited, &cp.AddProfileRequest{SslProfileId: "extra"}); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("scoped admin: %v", err)
	}
	if _, err := cert.AddProfile(root, &cp.AddProfileRequest{SslProfileId: "extra"}); err != nil {
		t.Fatal(err)
	}
	s.Account(ctx, auth.Call{Target: "edge", Method: "/gnoi.os.OS/Verify"})
	records, err := ac.NewAcctzStreamClient(conn).RecordSubscribe(root, &ac.RecordRequest{})
	if err != nil {
		t.Fatal(err)
	}
	for {
		r, err := records.Recv()
		if err != nil {
			t.Fatal(err)
		}
		if r.GetComponentName() == "edge" && r.GetGrpcService().GetRpcName() == "/gnoi.os.OS/Verify" {
			break
		}
	}
	z := ap.NewAuthzClient(conn)
	for _, commit := range []bool{false, true} {
		r, err := z.Rotate(root)
		if err != nil {
			t.Fatal(err)
		}
		if err := r.Send(&ap.RotateAuthzRequest{RotateRequest: &ap.RotateAuthzRequest_UploadRequest{UploadRequest: &ap.UploadRequest{Version: "v1", Policy: `{"name":"allow-root","allow_rules":[{"name":"root","source":{"principals":["root"]}}]}`}}}); err != nil {
			t.Fatal(err)
		}
		if _, err := r.Recv(); err != nil {
			t.Fatal(err)
		}
		if v, err := z.Get(root, &ap.GetRequest{}); err != nil || v.GetVersion() != "v1" {
			t.Fatal(v, err)
		}
		if commit {
			if err := r.Send(&ap.RotateAuthzRequest{RotateRequest: &ap.RotateAuthzRequest_FinalizeRotation{FinalizeRotation: &ap.FinalizeRequest{}}}); err != nil {
				t.Fatal(err)
			}
		}
		if err := r.CloseSend(); err != nil {
			t.Fatal(err)
		}
		_, err = r.Recv()
		if commit && !errors.Is(err, io.EOF) || !commit && status.Code(err) != codes.Aborted {
			t.Fatal(err)
		}
		if !commit {
			if _, err := z.Get(root, &ap.GetRequest{}); status.Code(err) != codes.FailedPrecondition {
				t.Fatal(err)
			}
		}
	}
	again, _, _ := serve(t, dir)
	if v, err := ap.NewAuthzClient(again).Get(root, &ap.GetRequest{}); err != nil || v.GetVersion() != "v1" {
		t.Fatal(v, err)
	}
	if _, err := cp.NewCertzClient(again).DeleteProfile(root, &cp.DeleteProfileRequest{SslProfileId: "extra"}); err != nil {
		t.Fatal(err)
	}
}
