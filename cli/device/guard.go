package device

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/uubk/gnxi-kit/v2/cli/session"
)

// guardSlack is how long after its time a reload is taken to have run: the
// switch counts in minutes.
const guardSlack = time.Minute

var (
	errGuardPending = errors.New("a reload may be pending, which write memory would defeat")
	errTimedPending = errors.New("the switch's own rollback may be pending, which leaves what write memory saves")
)

// errGuardNotShown is a guard reload the switch took but does not show,
// errReloadLeft one it shows after its cancel.
var (
	errGuardNotShown = errors.New("the switch shows no reload after scheduling one")
	errReloadLeft    = errors.New("the switch still shows a reload after cancelling it")
)

// Guarded reports whether a reload may be pending at now. One whose time has
// passed is taken to have run.
func (s *Switch) guarded(now time.Time) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.guard.status == GuardNone {
		return false
	}
	if !now.Before(s.guard.until) {
		s.guard = guard{status: GuardNone}
		s.updateState()
		return false
	}
	return true
}

// setGuard sets the status of the guard and the time by which its reload
// runs.
func (s *Switch) setGuard(status string, until time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.guard = guard{status: status, until: until}
	s.updateState()
}

// leaveGuard leaves the guard reload of a change scheduled.
func (s *Switch) leaveGuard() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.guard.status == guardArmed {
		s.guard.status = guardPending
		s.updateState()
	}
}

// GuardState says that a reload may be pending and when it runs.
func (s *Switch) GuardState() string {
	s.mu.Lock()
	g := s.guard
	s.mu.Unlock()
	what := "the guard reload stays scheduled"
	switch g.status {
	case guardScheduled:
		what = "a reload is scheduled on the switch, by an earlier run of the gateway or by others"
	case guardRequested:
		what = "a reboot a client asked for is scheduled"
	}
	return fmt.Sprintf("%s: unless it is cancelled, the switch reboots into its saved configuration by %s",
		what, g.until.Format(time.RFC3339))
}

// refusal says why no change is made while a reload may be pending, and
// how that ends.
func (s *Switch) refusal() string {
	s.mu.Lock()
	status := s.guard.status
	s.mu.Unlock()
	const ends = "; once the running configuration is the one wanted, CancelReboot of gNOI System ends it where the gateway serves gNOI, or \"reload cancel\" on the switch, which the next Set notices"
	switch status {
	case guardScheduled:
		return "no change while a reload is scheduled: " + s.GuardState() + ends
	case guardRequested:
		return "no change while a reboot is scheduled: " + s.GuardState() + "; CancelReboot of gNOI System cancels it"
	}
	return "no change before the guard reload of a failed change has run: " + s.GuardState() + ends
}

// arm schedules the guard reload and reads it back with "show reload".
// When the switch refuses it, or takes it and shows none, none is pending;
// after any other failure one may be, and arm tries to cancel it. Called
// with turn held.
func (s *Switch) arm(ctx context.Context) error {
	sess, err := s.Session(ctx)
	if err != nil {
		return err
	}
	start := time.Now()
	after, err := sess.ScheduleReload(ctx, s.opts.Guard)
	until := start.Add(after + guardSlack)
	if err == nil {
		var shown session.Reload
		if shown, err = sess.ShowReload(ctx); err == nil && !shown.Scheduled {
			s.setGuard(GuardNone, time.Time{})
			return errGuardNotShown
		}
	}
	switch {
	case err == nil:
		s.setGuard(guardArmed, until)
		s.LogOf(ctx).Info("guard reload scheduled", "after", after)
		// Said once until the saved configuration is the running one again.
		differs := s.savedDiffers()
		if differs && !s.unsavedTold {
			s.LogOf(ctx).Warn("the saved configuration differs from the running one: should the guard reload run, it undoes what is not saved too")
		}
		s.unsavedTold = differs
		return nil
	case errors.Is(err, session.ErrRejected):
		s.setGuard(GuardNone, time.Time{})
		return err
	}
	s.setGuard(guardPending, until)
	s.Drop()
	if cerr := s.disarm(ctx); cerr != nil {
		return fmt.Errorf("%w; cancelling a reload it may have scheduled: %v", err, cerr)
	}
	return err
}

// disarm cancels the guard reload and checks with "show reload" that none
// is left. Called with turn held.
func (s *Switch) disarm(ctx context.Context) error {
	if err := s.disarmReload(ctx); err != nil {
		s.leaveGuard()
		return err
	}
	s.setGuard(GuardNone, time.Time{})
	s.LogOf(ctx).Info("guard reload cancelled")
	return nil
}

func (s *Switch) cancelReload(ctx context.Context) error {
	sess, err := s.Session(ctx)
	if err != nil {
		return err
	}
	if err := sess.CancelReload(ctx); err != nil {
		if !errors.Is(err, session.ErrRejected) {
			s.Drop()
		}
		return err
	}
	shown, err := sess.ShowReload(ctx)
	switch {
	case err != nil:
		s.DropUnlessSynced(err)
		return fmt.Errorf("reading back the cancelled reload: %w", err)
	case shown.Scheduled:
		return fmt.Errorf("%w, in %v", errReloadLeft, shown.In)
	}
	return nil
}

// settle ends the guard of a change after which the switch holds either the
// configuration from before or the desired one, and says how that went.
func (s *Switch) settle(ctx context.Context) string {
	if s.opts.Guard == 0 {
		return ""
	}
	if err := s.disarm(ctx); err != nil {
		return fmt.Sprintf("; the guard reload cannot be cancelled (%v), so %s", err, s.GuardState())
	}
	return "; the guard reload is cancelled"
}

// keep leaves the guard of a change, and the switch's own rollback of it,
// pending and says so.
func (s *Switch) keep() string {
	if s.opts.Guard == 0 {
		return s.keepTimed()
	}
	s.leaveGuard()
	return s.keepTimed() + "; " + s.GuardState()
}

// savedDiffers reports whether the saved configuration is known to differ
// from the running one.
func (s *Switch) savedDiffers() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.derive().differs
}

// Guarded tells whether a reload may be pending on the switch.
func (s *Switch) Guarded() bool { return s.guarded(time.Now()) }
