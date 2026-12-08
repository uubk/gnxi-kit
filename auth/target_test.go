package auth

import (
	"context"
	"log/slog"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
)

// A call of a targeted method reaches the targets of its caller's line, or
// those a policy lets it reach by the target the gate puts in its
// metadata, never by what the caller sent; each call is accounted once,
// with its target.
func TestTarget(t *testing.T) {
	const tokenCore, tokenAll, tokenAll2, tokenAdmin = "tok-core-71ac", "tok-all-0d3e", "tok-all2-9b4f", "tok-admin-c2e8"
	store, err := Load(t.Context(), writeValue(t, "token core read-write "+tokenCore+" targets=core-*,edge-1 expires=2027-01-01T00:00:00Z\n"+
		"token all read-only "+tokenAll+"\ntoken all2 read-write "+tokenAll2+"\ntoken admin admin "+tokenAdmin+"\n"), slog.New(slog.DiscardHandler), func() time.Time { return clock })
	if err != nil {
		t.Fatal(err)
	}
	var calls []Call
	o := Options{Credentials: store, Roles: testRoles, Targeted: map[string]bool{methodRead: true, methodWrite: true}, DefaultTarget: "controller", DefaultRoles: map[string]Role{methodWrite: Admin},
		Account: func(_ context.Context, c Call) { calls = append(calls, c) }}
	roles := New(o)
	policy := New(o)
	p, err := ParsePolicy(`{"name": "p", "allow_rules": [
		{"name": "core", "source": {"principals": ["core"]}, "request": {"headers": [{"key": "x-gnoi-target", "values": ["core-*"]}]}}]}`)
	if err != nil {
		t.Fatal(err)
	}
	policy.SetPolicy(p)
	// dropped loses its policy between the admission and the target.
	dropped := New(o)
	o.Targeted = nil
	untargeted := New(o)
	untargeted.SetPolicy(p)

	bg := context.Background()
	spoofed := func(ctx context.Context, target string) context.Context {
		md, _ := metadata.FromIncomingContext(ctx)
		return metadata.NewIncomingContext(ctx, metadata.Join(md, metadata.Pairs(TargetKey, target)))
	}
	cases := []struct {
		name   string
		gate   *Gate
		ctx    context.Context
		method string
		target string
		code   codes.Code
	}{
		{"by a pattern's prefix", roles, bearer(bg, tokenCore), methodWrite, "core-3", codes.OK},
		{"by a name", roles, bearer(bg, tokenCore), methodWrite, "edge-1", codes.OK},
		{"another target", roles, bearer(bg, tokenCore), methodWrite, "edge-2", codes.PermissionDenied},
		{"the gateway to a caller of some targets", roles, bearer(bg, tokenCore), methodWrite, "controller", codes.PermissionDenied},
		{"the gateway to a caller of all", roles, bearer(bg, tokenAll), methodRead, "controller", codes.OK},
		{"a write of the gateway by a writer", roles, bearer(bg, tokenAll2), methodWrite, "controller", codes.PermissionDenied},
		{"a write of the gateway by an admin", roles, bearer(bg, tokenAdmin), methodWrite, "controller", codes.OK},
		{"a write of a target by a writer", roles, bearer(bg, tokenAll2), methodWrite, "edge-2", codes.OK},
		{"a line without targets", roles, bearer(bg, tokenAll), methodRead, "edge-2", codes.OK},
		{"the role before the target", roles, bearer(bg, tokenAll), methodWrite, "edge-2", codes.PermissionDenied},

		{"the policy by the target", policy, bearer(bg, tokenCore), methodWrite, "core-1", codes.OK},
		{"the policy refuses a target", policy, bearer(bg, tokenCore), methodWrite, "edge-1", codes.PermissionDenied},
		{"the policy refuses the role's target", policy, bearer(bg, tokenAll), methodRead, "core-1", codes.PermissionDenied},
		{"a target the caller sends counts not", policy, spoofed(bearer(bg, tokenCore), "core-1"), methodWrite, "edge-1", codes.PermissionDenied},
		{"the role once the policy is gone", dropped, bearer(bg, tokenAll), methodWrite, "core-1", codes.PermissionDenied},
		{"nor on a method without target", untargeted, spoofed(bearer(bg, tokenCore), "core-1"), methodWrite, "", codes.PermissionDenied},
	}
	for _, c := range cases {
		calls = nil
		ran := false
		dropped.SetPolicy(p)
		_, err := c.gate.Unary()(c.ctx, nil, &grpc.UnaryServerInfo{FullMethod: c.method}, func(ctx context.Context, _ any) (any, error) {
			if c.gate == untargeted {
				return nil, nil
			}
			dropped.SetPolicy(nil)
			ran = true
			return nil, c.gate.Target(ctx, c.target)
		})
		if status.Code(err) != c.code {
			t.Errorf("%s: %v; want %v", c.name, err, c.code)
		}
		if len(calls) != 1 || status.Code(calls[0].Err) != c.code || ran && calls[0].Target != c.target {
			t.Errorf("%s: accounted %+v", c.name, calls)
		}
	}
	if err := roles.Target(bg, "core-1"); status.Code(err) != codes.Internal {
		t.Errorf("Target outside a call: %v", err)
	}
}
