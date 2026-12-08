package auth

import (
	"context"
	"log/slog"
	"slices"
	"strings"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
)

const (
	tokenCore = "tok-core-31a7"
	tokenLab  = "tok-lab-90c2"
	tokenAll  = "tok-all-5e44"

	methodSwitch  = "/test.Service/Switch"
	methodGateway = "/test.Service/Gateway"
	methodNothing = "/test.Service/Nothing"

	// noTarget is a handler that tells the gate no switch.
	noTarget = "-"
)

func TestRestrictedTargets(t *testing.T) {
	store, err := Load(t.Context(), writeValue(t, strings.Join([]string{
		"token core read-write " + tokenCore + " targets=core-*,edge-1 expires=2027-01-01T00:00:00Z",
		"token lab read-write " + tokenLab + " expires=2027-01-01T00:00:00Z targets=*-lab",
		"token all read-write " + tokenAll,
	}, "\n")), slog.New(slog.DiscardHandler), func() time.Time { return clock })
	if err != nil {
		t.Fatal(err)
	}
	roles := map[string]Role{methodSwitch: ReadWrite, methodGateway: ReadOnly, methodNothing: ReadOnly}
	targeted := map[string]bool{methodSwitch: true}
	// policy lets "all" reach the switch core-2 alone, as an Authz policy
	// with a header does, and refuses a call that reaches no switch but
	// carries one.
	policy := func(ctx context.Context, id Identity, method string) error {
		md, _ := metadata.FromIncomingContext(ctx)
		switch {
		case method != methodSwitch && len(md.Get(TargetKey)) > 0:
			return status.Error(codes.PermissionDenied, "a switch on a call that reaches none")
		case id.Name == "all" && method == methodSwitch && !slices.Equal(md.Get(TargetKey), []string{"core-2"}):
			return status.Error(codes.PermissionDenied, "denied by the policy")
		}
		return nil
	}
	var refused []Call
	failed := func(_ context.Context, r Call) {
		if r.Err != nil {
			refused = append(refused, r)
		}
	}
	plain := New(Options{Credentials: store, Roles: roles, Targeted: targeted, GatewayTarget: true, Account: failed})
	policed := New(Options{Credentials: store, Roles: roles, Targeted: targeted, GatewayTarget: true, Restrict: policy, Account: failed})
	plain.GatewayOnly(methodGateway)
	policed.GatewayOnly(methodGateway)

	cases := []struct {
		name   string
		gate   *Gate
		token  string
		method string
		// target is what the handler tells Target, sent what the caller
		// sends under TargetKey.
		target, sent string
		code         codes.Code
	}{
		{"a beginning of names", plain, tokenCore, methodSwitch, "core-7", "", codes.OK},
		{"a name", plain, tokenCore, methodSwitch, "edge-1", "", codes.OK},
		{"a name that begins with one named", plain, tokenCore, methodSwitch, "edge-12", "", codes.PermissionDenied},
		{"a name that holds the beginning later", plain, tokenCore, methodSwitch, "xcore-1", "", codes.PermissionDenied},
		{"an end of names", plain, tokenLab, methodSwitch, "core-lab", "", codes.OK},
		{"a name that holds the end earlier", plain, tokenLab, methodSwitch, "lab-core", "", codes.PermissionDenied},
		{"the gateway itself, by a caller limited to some switches", plain, tokenCore, methodSwitch, "", "", codes.PermissionDenied},
		{"the gateway itself, by a caller of every switch", plain, tokenAll, methodSwitch, "", "", codes.OK},
		{"a method of the gateway, by a caller limited to some switches", plain, tokenCore, methodGateway, noTarget, "", codes.PermissionDenied},
		{"a method of the gateway, by a caller of every switch", plain, tokenAll, methodGateway, noTarget, "", codes.OK},
		{"a method that reaches nothing, by a caller limited to some switches", plain, tokenCore, methodNothing, noTarget, "", codes.OK},
		{"the policy sees the switch", policed, tokenAll, methodSwitch, "core-2", "", codes.OK},
		{"the policy refuses another switch", policed, tokenAll, methodSwitch, "core-3", "", codes.PermissionDenied},
		{"the policy sees the switch, not what the caller sent", policed, tokenAll, methodSwitch, "core-3", "core-2", codes.PermissionDenied},
		{"the policy sees no switch the caller sent on a call that reaches none", policed, tokenAll, methodNothing, noTarget, "core-2", codes.OK},
		{"a switch the policy lets but the caller's line does not", policed, tokenCore, methodSwitch, "edge-2", "", codes.PermissionDenied},
		{"a handler that tells no switch", plain, tokenAll, methodSwitch, noTarget, "", codes.Internal},
	}
	for _, c := range cases {
		md := metadata.Pairs(mdAuthorization, "Bearer "+c.token)
		if c.sent != "" {
			md.Set(TargetKey, c.sent)
		}
		ctx := metadata.NewIncomingContext(context.Background(), md)
		handle := func(ctx context.Context) error {
			if c.target == noTarget {
				return nil
			}
			return c.gate.Target(ctx, c.target)
		}
		for _, kind := range []string{"unary", "stream"} {
			refused = nil
			var err error
			if kind == "unary" {
				_, err = c.gate.Unary()(ctx, nil, &grpc.UnaryServerInfo{FullMethod: c.method}, func(ctx context.Context, _ any) (any, error) {
					return nil, handle(ctx)
				})
			} else {
				err = c.gate.Stream()(nil, fakeStream{ctx: ctx}, &grpc.StreamServerInfo{FullMethod: c.method}, func(_ any, ss grpc.ServerStream) error {
					return handle(ss.Context())
				})
			}
			if status.Code(err) != c.code {
				t.Errorf("%s (%s): %v; want %v", c.name, kind, err, c.code)
			}
			if c.code == codes.PermissionDenied && c.target != noTarget && (len(refused) != 1 || refused[0].Target != c.target) {
				t.Errorf("%s (%s): told of the refusals %+v; want one for %q", c.name, kind, refused, c.target)
			}
		}
	}
	if err := plain.Target(context.Background(), "core-1"); status.Code(err) != codes.Internal {
		t.Errorf("Target outside a call the gate let in: %v; want Internal", err)
	}
	if err := (*Gate)(nil).Target(context.Background(), "core-1"); err != nil {
		t.Errorf("Target without a gate: %v", err)
	}
}
