package device

import (
	"context"
	"fmt"
	"strings"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/uubk/gnxi-kit/v2/cli/conf"
	"github.com/uubk/gnxi-kit/v2/cli/plan"
	"github.com/uubk/gnxi-kit/v2/cli/session"
)

// Save saves the running configuration with "write memory". It is refused
// (FailedPrecondition) while a reload is scheduled that undoes a change by
// booting the saved configuration: the guard of a Set, or one others
// scheduled, and while the switch's own rollback of a change may be pending. Before a reboot a client asked for it is what makes the reboot
// keep the changes.
func (s *Switch) Save(ctx context.Context) error {
	if s.holdsTurn(ctx) {
		if s.tally.saved {
			return nil
		}
	} else {
		if err := s.Acquire(ctx); err != nil {
			return err
		}
		defer s.Release()
	}
	if s.RebootAwaited() {
		return ErrRestarting
	}
	if !s.Asked(ctx) {
		return status.Error(codes.Unavailable, "nothing is saved: the switch cannot be asked whether a reload is scheduled")
	}
	if st := s.GuardStatus(); st != GuardNone && st != guardRequested {
		return status.Errorf(codes.FailedPrecondition, "nothing is saved: %s, and saving would make it keep what it is there to undo", s.GuardState())
	}
	if s.own.pending() {
		return status.Errorf(codes.FailedPrecondition, "nothing is saved: %v%s", errTimedPending, s.keepTimed())
	}
	snap, err := s.Reread(ctx)
	if err != nil {
		return status.Errorf(codes.Unavailable, "nothing is saved: cannot read the configuration of the switch: %v", err)
	}
	if err := s.WriteMemory(ctx, snap.Tree); err != nil {
		return status.Errorf(codes.Unavailable, "whether the configuration is saved is unknown: %v", err)
	}
	s.LogOf(ctx).Info("configuration saved on request")
	return nil
}

// WriteMemory runs "write memory", reads the saved configuration back and
// records it, and checks that it holds held, unless that is nil. Called
// with turn held.
func (s *Switch) WriteMemory(ctx context.Context, held conf.Tree) error {
	sess, err := s.Session(ctx)
	if err != nil {
		return err
	}
	if err := sess.WriteMemory(ctx); err != nil {
		s.Drop()
		return fmt.Errorf("write memory: %w", err)
	}
	text, err := s.whole(ctx, sess, sess.StartupConfig)
	if err != nil {
		s.DropUnlessSynced(err)
		return fmt.Errorf("reading the saved configuration after write memory: %w", err)
	}
	saved, unparsed := conf.Parse(s.root, text)
	s.wroteSaved(saved, unparsedLines(unparsed))
	if held == nil {
		return nil
	}
	if diffs := plan.Verify(s.root, held, saved); len(diffs) > 0 {
		return fmt.Errorf("after write memory the saved configuration differs from the running one at %s", diffs)
	}
	return nil
}

const cmdShowClock = "show clock"

// Time is the clock of the switch, from "show clock".
func (s *Switch) Time(ctx context.Context) (time.Time, error) {
	if s.opts.Clock == nil {
		return time.Time{}, status.Error(codes.Unimplemented, "the gateway does not read the clock of this kind of switch")
	}
	if err := s.Acquire(ctx); err != nil {
		return time.Time{}, err
	}
	defer s.Release()
	sess, err := s.Session(ctx)
	if err != nil {
		return time.Time{}, status.Errorf(codes.Unavailable, "%v", err)
	}
	text, err := sess.Exec(ctx, cmdShowClock)
	if err != nil {
		s.DropUnlessSynced(err)
		return time.Time{}, status.Errorf(codes.Unavailable, "%v", err)
	}
	t, ok := s.opts.Clock(text)
	if !ok {
		return time.Time{}, status.Errorf(codes.Unavailable, "%q: %v: %q", cmdShowClock, session.ErrUnknownOutput, strings.TrimSpace(text))
	}
	return t, nil
}
