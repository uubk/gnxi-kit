package auth

import (
	"context"
	"log/slog"
	"sync/atomic"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
)

type pending struct {
	call    Call
	decided atomic.Bool
}

func checked(ctx context.Context, err error) error {
	if p, ok := ctx.Value(callKey{}).(*pending); err == nil && ok && !p.decided.Load() {
		return status.Errorf(codes.Internal, "%s reached a target without resolving it", p.call.Method)
	}
	return err
}

func (g *Gate) restrict(ctx context.Context, id Identity, method, target string) error {
	if g.o.Restrict == nil {
		return nil
	}
	md := untargeted(ctx)
	if target != "" {
		md.Set(TargetKey, target)
	}
	return g.o.Restrict(metadata.NewIncomingContext(ctx, md), id, method)
}

// Reaches reports whether the credential includes target, before any policy.
func (id Identity) Reaches(target string) bool {
	return id.Targets == nil || target != "" && anyMatch(id.Targets, target)
}

// Logger adds the authenticated caller to log.
func Logger(ctx context.Context, log *slog.Logger) *slog.Logger {
	if id, ok := FromContext(ctx); ok {
		return log.With("by", id.Name, "auth", id.Method)
	}
	return log
}

type reachedKey struct{}

// Reached records the target selected by the handler for outer interceptors.
func Reached(ctx context.Context) (context.Context, func() string) {
	r := new(atomic.Pointer[string])
	return context.WithValue(ctx, reachedKey{}, r), func() string {
		if target := r.Load(); target != nil {
			return *target
		}
		return ""
	}
}
