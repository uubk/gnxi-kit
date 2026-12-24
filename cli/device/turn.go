package device

import (
	"context"
	"errors"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/uubk/gnxi-kit/v2/cli/session"
)

// TypeConfig types lines in config mode. Called with the turn held.
func (s *Switch) TypeConfig(ctx context.Context, lines []session.Line) error {
	sess, err := s.Session(ctx)
	if err != nil {
		return err
	}
	if err := sess.EnterConfig(ctx); err != nil {
		s.Drop()
		return err
	}
	_, err = s.TypeLines(ctx, sess, lines)
	if xerr := sess.ExitConfig(ctx); xerr != nil {
		s.Drop()
	}
	return err
}

// TypedStatus is the gRPC status of err, the failure of lines typed for
// what: FailedPrecondition where the switch refused one, Unavailable
// otherwise.
func TypedStatus(err error, what string) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, session.ErrRejected), errors.Is(err, session.ErrMode):
		return status.Errorf(codes.FailedPrecondition, "%s: %v", what, err)
	}
	return status.Errorf(codes.Unavailable, "%s: %v", what, err)
}
