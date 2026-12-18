package gnsi_test

import (
	"context"
	"errors"
	"io"
	"testing"
	"time"

	cp "github.com/openconfig/gnsi/certz"
	cr "github.com/openconfig/gnsi/credentialz"
	"github.com/uubk/gnxi-kit/v2/auth"
	"github.com/uubk/gnxi-kit/v2/gnsi"
	"github.com/uubk/gnxi-kit/v2/target"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
)

func password() *cr.RotateAccountCredentialsRequest {
	return &cr.RotateAccountCredentialsRequest{Request: &cr.RotateAccountCredentialsRequest_Password{Password: &cr.PasswordRequest{Accounts: []*cr.PasswordRequest_Account{{Account: "operator", Version: "v1", Password: &cr.PasswordRequest_Password{Value: &cr.PasswordRequest_Password_Plaintext{Plaintext: "replacement"}}}}}}}
}

func TestGatewayPasswordRotation(t *testing.T) {
	dir := t.TempDir()
	conn, _, _ := serve(t, dir)
	ctx := t.Context()
	root := metadata.AppendToOutgoingContext(ctx, "authorization", "Bearer root-token")
	client := cr.NewCredentialzClient(conn)
	profiles := cp.NewCertzClient(conn)
	check := func(password string, want codes.Code) {
		t.Helper()
		_, err := profiles.GetProfileList(metadata.AppendToOutgoingContext(ctx, "username", "operator", "password", password), &cp.GetProfileListRequest{})
		if status.Code(err) != want {
			t.Fatalf("password status %v; want %v", err, want)
		}
	}
	for _, tc := range []struct {
		ctx  context.Context
		want codes.Code
	}{{metadata.AppendToOutgoingContext(root, auth.TargetKey, "edge"), codes.Unimplemented}, {metadata.AppendToOutgoingContext(ctx, "authorization", "Bearer scoped"), codes.PermissionDenied}} {
		r, err := client.RotateAccountCredentials(tc.ctx)
		if err != nil {
			t.Fatal(err)
		}
		_, err = r.Recv()
		if status.Code(err) != tc.want {
			t.Fatal(err)
		}
	}
	for _, finalize := range []bool{false, true} {
		r, err := client.RotateAccountCredentials(root)
		if err != nil {
			t.Fatal(err)
		}
		if err = r.Send(password()); err != nil {
			t.Fatal(err)
		}
		if _, err = r.Recv(); err != nil {
			t.Fatal(err)
		}
		check("replacement", codes.OK)
		check("initial", codes.Unauthenticated)
		if finalize {
			if err = r.Send(&cr.RotateAccountCredentialsRequest{Request: &cr.RotateAccountCredentialsRequest_Finalize{Finalize: &cr.FinalizeRequest{}}}); err != nil {
				t.Fatal(err)
			}
		}
		if err = r.CloseSend(); err != nil {
			t.Fatal(err)
		}
		_, err = r.Recv()
		if finalize && !errors.Is(err, io.EOF) || !finalize && status.Code(err) != codes.Aborted {
			t.Fatal(err)
		}
		if !finalize {
			check("replacement", codes.Unauthenticated)
			check("initial", codes.OK)
		}
	}
	again, _, _ := serve(t, dir)
	profiles = cp.NewCertzClient(again)
	check("initial", codes.Unauthenticated)
	check("replacement", codes.OK)
}

type pendingCredentials struct {
	cr.UnimplementedCredentialzServer
}

func (pendingCredentials) RotateAccountCredentials(stream cr.Credentialz_RotateAccountCredentialsServer) error {
	if _, err := stream.Recv(); err != nil {
		return err
	}
	if err := stream.Send(&cr.RotateAccountCredentialsResponse{}); err != nil {
		return err
	}
	_, err := stream.Recv()
	return err
}

func TestCredentialTargetLifetime(t *testing.T) {
	var reg *target.Registry[cr.CredentialzServer]
	conn, _, _ := serve(t, t.TempDir(), func(s *gnsi.Server, g *auth.Gate) {
		reg = target.New[cr.CredentialzServer]("controller", g.Target)
		s.SetCredentialTargets(reg.Resolve)
		reg.Put("edge", pendingCredentials{})
	})
	client := cr.NewCredentialzClient(conn)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	scope := metadata.AppendToOutgoingContext(ctx, "authorization", "Bearer scoped")
	if _, err := client.GetPublicKeys(metadata.AppendToOutgoingContext(scope, auth.TargetKey, "elsewhere"), &cr.GetPublicKeysRequest{}); status.Code(err) != codes.PermissionDenied {
		t.Fatal(err)
	}
	r, err := client.RotateAccountCredentials(metadata.AppendToOutgoingContext(scope, auth.TargetKey, "edge"))
	if err != nil {
		t.Fatal(err)
	}
	if err = r.Send(password()); err != nil {
		t.Fatal(err)
	}
	if _, err = r.Recv(); err != nil {
		t.Fatal(err)
	}
	reg.Put("edge", nil)
	if _, err = r.Recv(); status.Code(err) != codes.Unavailable {
		t.Fatalf("replaced target: %v", err)
	}
}
