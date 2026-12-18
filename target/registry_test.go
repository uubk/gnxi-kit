package target

import (
	"context"
	"github.com/uubk/gnxi-kit/v2/auth"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"testing"
)

func TestResolve(t *testing.T) {
	var authorized string
	r := New[string]("controller", func(_ context.Context, name string) error { authorized = name; return nil })
	r.Put("controller", "settings")
	r.Put("ap", "radios")
	for _, tc := range []struct {
		prefix, header, name, value string
		code                        codes.Code
	}{
		{"", "", "controller", "settings", codes.OK}, {"ap", "", "ap", "radios", codes.OK}, {"", "ap", "ap", "radios", codes.OK}, {"ap", "ap", "ap", "radios", codes.OK}, {"controller", "ap", "", "", codes.InvalidArgument}, {"gone", "", "gone", "", codes.NotFound},
	} {
		ctx := t.Context()
		if tc.header != "" {
			ctx = metadata.NewIncomingContext(ctx, metadata.Pairs(auth.TargetKey, tc.header))
		}
		authorized = ""
		v, _, err := r.Resolve(ctx, tc.prefix)
		if status.Code(err) != tc.code || authorized != tc.name || v != tc.value {
			t.Errorf("%+v: got %q, authorized %q, %v", tc, v, authorized, err)
		}
	}
	_, life, _ := r.Resolve(t.Context(), "ap")
	r.Remove("ap")
	r.Put("ap", "new")
	if status.Code(context.Cause(life)) != codes.Unavailable {
		t.Fatalf("removed generation: %v", context.Cause(life))
	}
	v, next, _ := r.Resolve(t.Context(), "ap")
	if v != "new" || next.Err() != nil {
		t.Fatal("replacement unavailable")
	}
}
