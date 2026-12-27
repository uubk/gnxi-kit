package session

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
)

// ErrNoRollback is returned where the switch has no rollback pending.
var ErrNoRollback = errors.New("the switch has no rollback pending")

var errNoTimed = errors.New("the CLI of the switch has no rollback of its own")

// EnterTimed moves from privileged EXEC to config mode under the switch's
// own rollback, which runs after d, rounded up to whole minutes, unless
// Confirm ends it. It returns where the switch keeps the configuration it
// returns to.
func (s *Session) EnterTimed(ctx context.Context, d time.Duration) (kept string, err error) {
	t := s.d.Timed
	switch {
	case t == nil:
		return "", errNoTimed
	case d <= 0 || d > t.Max:
		return "", fmt.Errorf("rollback: %v is not between a minute and %v", d, t.Max)
	}
	text, err := s.Enter(ctx, t.Configure(int((d+time.Minute-1)/time.Minute)))
	if err != nil {
		return "", err
	}
	return t.Kept(text), nil
}

// Confirm ends the rollback of EnterTimed, so that the switch keeps what
// it holds, from privileged EXEC.
func (s *Session) Confirm(ctx context.Context) error {
	t := s.d.Timed
	if t == nil {
		return errNoTimed
	}
	text, err := s.Exec(ctx, t.Confirm)
	if t.None(text) {
		return fmt.Errorf("%q: %w: %s", t.Confirm, ErrNoRollback, strings.TrimSpace(text))
	}
	return err
}

// Revert runs the rollback of EnterTimed at once, from privileged EXEC,
// and answers what the switch asks so that it goes on. Where none is
// pending, it returns to what the switch keeps at kept, if that is known.
// It returns what the switch printed; an error tells that the switch may
// not be back where it was.
func (s *Session) Revert(ctx context.Context, kept string) (string, error) {
	t := s.d.Timed
	if t == nil {
		return "", errNoTimed
	}
	command := t.Revert
	text, err := s.Ask(ctx, command, false)
	if t.None(text) {
		if kept == "" {
			return text, fmt.Errorf("%q: %w: %s", command, ErrNoRollback, strings.TrimSpace(text))
		}
		command = t.Restore(kept)
		var restored string
		restored, err = s.Ask(ctx, command, false)
		text += restored
	}
	if t.Failed(text) {
		return text, fmt.Errorf("%q: %w: %s", command, ErrRejected, strings.TrimSpace(text))
	}
	return text, err
}

// DeleteKept deletes what the switch keeps at kept, from privileged EXEC.
func (s *Session) DeleteKept(ctx context.Context, kept string) error {
	t := s.d.Timed
	if t == nil {
		return errNoTimed
	}
	_, err := s.Exec(ctx, t.Delete(kept))
	return err
}
