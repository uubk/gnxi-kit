package device

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/uubk/gnxi-kit/v2/cli/conf"
	"github.com/uubk/gnxi-kit/v2/cli/session"
)

// timedSlack is how long after its time the switch's own rollback is
// taken to have run: the switch counts in minutes.
const timedSlack = time.Minute

// timed is the switch's own rollback of the change in its turn.
type timed struct {
	// kept is where the switch keeps the configuration from before the
	// change, and until the time by which it has returned to it; zero
	// where none is pending.
	kept  string
	until time.Time
}

// pending reports whether the switch may still return by itself.
func (t timed) pending() bool { return time.Now().Before(t.until) }

// enterConfig moves sess to config mode: under the switch's own rollback
// for a change of Options.Timed, which is then pending.
func (s *Switch) enterConfig(ctx context.Context, sess *session.Session, change bool) error {
	if !change || s.opts.Timed == 0 {
		return sess.EnterConfig(ctx)
	}
	start := time.Now()
	kept, err := sess.EnterTimed(ctx, s.opts.Timed)
	if err != nil {
		return err
	}
	s.own = timed{kept: kept, until: start.Add(s.opts.Timed + timedSlack)}
	s.LogOf(ctx).Info("the switch returns to its configuration unless the change is confirmed", "kept", kept, "after", s.opts.Timed)
	return nil
}

// confirm ends the switch's own rollback of a change the switch holds.
func (s *Switch) confirm(ctx context.Context) error {
	if s.own.until.IsZero() {
		return nil
	}
	sess, err := s.Session(ctx)
	if err != nil {
		return err
	}
	if err := sess.Confirm(ctx); err != nil {
		s.DropUnlessSynced(err)
		return err
	}
	kept := s.own.kept
	s.own = timed{}
	s.deleteKept(ctx, sess, kept)
	return nil
}

// deleteKept deletes the configuration the switch kept to return to,
// which holds its keys as the change found them, once nothing returns to
// it. A file that stays is only logged: the change itself stands.
func (s *Switch) deleteKept(ctx context.Context, sess *session.Session, kept string) {
	if kept == "" {
		return
	}
	if err := sess.DeleteKept(ctx, kept); err != nil {
		s.DropUnlessSynced(err)
		s.LogOf(ctx).Warn("the configuration from before the change stays on the switch", "kept", kept, "err", err)
	}
}

// revert takes a failed change back with the switch's own rollback, where
// the change runs under one, and reads the configuration back. It returns
// what the switch then holds, now where it cannot be read, and says how
// the rollback went.
func (s *Switch) revert(ctx context.Context, now conf.Tree) (conf.Tree, string) {
	if s.own.until.IsZero() {
		return now, ""
	}
	s.LogOf(ctx).Warn("taking a failed change back with the rollback of the switch", "kept", s.own.kept)
	sess, err := s.Session(ctx)
	if err == nil {
		_, err = sess.Revert(ctx, s.own.kept)
	}
	said := "the switch ran its own rollback; "
	switch {
	case err == nil:
		kept := s.own.kept
		s.own = timed{}
		s.deleteKept(ctx, sess, kept)
	case errors.Is(err, session.ErrRejected), errors.Is(err, session.ErrNoRollback):
		s.own = timed{}
		said = fmt.Sprintf("the switch's own rollback failed (%v); ", err)
	default:
		s.DropUnlessSynced(err)
		said = fmt.Sprintf("the switch's own rollback could not be run (%v)%s; ", err, s.keepTimed())
	}
	after, err := s.Reread(ctx)
	if err != nil {
		return now, said
	}
	return after.Tree, said
}

// keepTimed says that the switch's own rollback is pending, where it is.
func (s *Switch) keepTimed() string {
	if !s.own.pending() {
		return ""
	}
	return fmt.Sprintf("; unless \"%s\" is typed on it, the switch returns by itself to the configuration from before the change by %s",
		s.opts.Session.Dialect.Timed.Confirm, s.own.until.Format(time.RFC3339))
}
