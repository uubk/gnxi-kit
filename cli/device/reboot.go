package device

import (
	"context"
	"errors"
	"fmt"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/uubk/gnxi-kit/v2/auth"
	"github.com/uubk/gnxi-kit/v2/cli/session"
)

// Reboot is the reboot a client asked for and what came of it, and the
// restarts seen. Owned with mu.
type reboot struct {
	// by and message are who asked and why; when is the time the switch
	// reloads, zero where none is asked for.
	by, message string
	when        time.Time
	// awaited tells that the switch is taken to be restarting, since since
	// and until deadline at the latest.
	awaited         bool
	since, deadline time.Time
	// count is how many restarts of the switch were seen.
	count int
	// outcome is how the last reboot asked for ended, with its failure.
	outcome string
	failure string
}

// Outcomes of the last reboot a client asked for.
const (
	// RebootNone tells that none ended yet.
	RebootNone = ""
	// RebootDone is a reboot after which the switch was seen restarted.
	RebootDone = "done"
	// RebootFailed is one that did not run, or after which the switch was
	// not seen restarted in time.
	RebootFailed = "failed"
)

// await takes the switch to be restarting from now on, for at most wait.
func (r *reboot) await(now time.Time, wait time.Duration) {
	r.awaited, r.since, r.deadline = true, now, now.Add(wait)
}

// end ends the reboot asked for.
func (r *reboot) end(done bool, failure string) {
	r.awaited, r.when = false, time.Time{}
	r.outcome, r.failure = RebootFailed, failure
	if done {
		r.outcome, r.failure = RebootDone, ""
	}
}

// seen counts a restart, which is that of the reboot asked for, if any.
func (r *reboot) seen() {
	r.count++
	if r.awaited || !r.when.IsZero() {
		r.end(true, "")
	}
}

// RebootOptions say how to restart the switch.
type RebootOptions struct {
	// Delay is the time until the reload, rounded up to whole minutes;
	// zero reloads at once.
	Delay time.Duration
	// Force reloads a switch whose running configuration is not saved,
	// which loses what is not.
	Force bool
	// Message is why, for the log.
	Message string
}

// RebootStatus is what is known of the restarts of the switch.
type RebootStatus struct {
	// Active tells that a reload is scheduled, or that the switch is taken
	// to be restarting. When is the time of the reload, zero if unknown.
	Active bool
	When   time.Time
	// Reason is the message of the reboot asked for, or what else the
	// reload is.
	Reason string
	// Count is how many restarts the gateway has seen since it started.
	Count int
	// Outcome is how the last reboot a client asked for ended, one of
	// RebootNone, RebootDone and RebootFailed, and Failure why it failed.
	Outcome, Failure string
}

// RebootAwaited tells whether the switch is taken to be restarting.
func (s *Switch) RebootAwaited() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.reboot.awaited
}

// awaitingReboot tells whether the switch is taken to be restarting at now:
// from the time its reboot is due until it is seen restarted, or RebootWait
// has passed.
func (s *Switch) awaitingReboot(now time.Time) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	r := &s.reboot
	if !r.awaited && !r.when.IsZero() && !now.Before(r.when) {
		r.await(r.when, s.opts.RebootWait)
	}
	if r.awaited && now.After(r.deadline) {
		s.log.Warn("the switch was not seen to restart after the reboot asked for", "waited", s.opts.RebootWait)
		r.end(false, fmt.Sprintf("the switch was not seen restarted within %v of the reload", s.opts.RebootWait))
	}
	return r.awaited
}

// rebootGrace is how long after its reload was due a switch that answers
// may show the uptime of before: a reload takes a session down in seconds,
// and the switch counts a delay in minutes.
const rebootGrace = 2 * guardSlack

// stillUp ends the wait for a restart of a switch that answers, with the
// uptime of before, rebootGrace after its reload was due: it has not
// reloaded. Called after a read that succeeded.
func (s *Switch) stillUp(now time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if r := &s.reboot; r.awaited && now.Sub(r.since) > rebootGrace {
		s.log.Warn("the switch has not reloaded: it answers, and has run since before the reboot asked for")
		r.end(false, fmt.Sprintf("the switch answers %v after the reload was due and has not restarted", rebootGrace))
	}
}

// rebootDue is when the reboot asked for is due, if one is scheduled.
func (s *Switch) rebootDue() (time.Time, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.reboot.when, !s.reboot.when.IsZero() && !s.reboot.awaited
}

// Asked reads the scheduled reload into the guard, through a new session
// where the one there fails; false where the switch cannot be asked. Called
// with turn held.
func (s *Switch) Asked(ctx context.Context) bool {
	fresh := s.sess == nil
	r, ok := s.scheduled(ctx)
	if !ok && !fresh && ctx.Err() == nil {
		r, ok = s.scheduled(ctx)
	}
	if !ok {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.takeReload(r)
	s.updateState()
	return true
}

// GuardStatus is the status of the guard.
func (s *Switch) GuardStatus() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.guard.status
}

// caller names who made the call of ctx.
func caller(ctx context.Context) string {
	if id, ok := auth.FromContext(ctx); ok {
		return id.Name
	}
	return ""
}

// ErrRestarting refuses what a switch that restarts cannot do.
var ErrRestarting = status.Error(codes.FailedPrecondition, "the switch is restarting")

// Reboot restarts the switch: "reload" at once, or "reload after" for a
// delay, with the flash its boot preference names. The switch boots its
// saved configuration, so a running configuration that differs from it is
// refused unless forced. A reload that is scheduled already, by the guard of
// a Set or by others, is not replaced.
//
// Status codes: InvalidArgument for a delay the switch does not take;
// FailedPrecondition while a reload is scheduled or the switch restarts, for
// a configuration that is not saved, and for a reload the switch refuses;
// Unavailable when the switch cannot be asked.
func (s *Switch) Reboot(ctx context.Context, o RebootOptions) error {
	if longest := s.opts.Session.Dialect.MaxReload; o.Delay < 0 || o.Delay > longest {
		return status.Errorf(codes.InvalidArgument, "the switch takes a delay of up to %v", longest)
	}
	if err := s.Acquire(ctx); err != nil {
		return err
	}
	defer s.Release()
	if s.RebootAwaited() {
		return ErrRestarting
	}
	if s.opts.Busy != nil {
		if err := s.opts.Busy(); err != nil {
			return err
		}
	}
	if !s.Asked(ctx) {
		return status.Error(codes.Unavailable, "the switch cannot be asked whether a reload is scheduled")
	}
	if s.GuardStatus() != GuardNone {
		return status.Errorf(codes.FailedPrecondition, "a reload is scheduled already: %s; CancelReboot cancels it", s.GuardState())
	}
	if _, err := s.Reread(ctx); err != nil {
		return status.Errorf(codes.Unavailable, "cannot read the configuration of the switch: %v", err)
	}
	s.ReadSaved(ctx)
	switch differs, known := s.SavedState(); {
	case o.Force:
	case !known:
		return status.Error(codes.Unavailable, "the saved configuration cannot be read, so whether a reload loses changes is unknown; force reboots all the same")
	case differs:
		return status.Error(codes.FailedPrecondition,
			"the running configuration differs from the saved one, which the switch boots: save it first, or force the reboot and lose the difference")
	}
	sess, err := s.Session(ctx)
	if err != nil {
		return status.Errorf(codes.Unavailable, "%v", err)
	}
	log := s.LogOf(ctx).With("message", o.Message, "force", o.Force)
	if o.Delay == 0 {
		if err := sess.Reload(ctx, o.Force); err != nil {
			s.Drop()
			if errors.Is(err, session.ErrRejected) {
				return status.Errorf(codes.FailedPrecondition, "the switch does not reload: %v", err)
			}
			return status.Errorf(codes.Unavailable, "whether the switch reloads is unknown: %v", err)
		}
		s.Drop()
		now := time.Now()
		s.mu.Lock()
		s.reboot.by, s.reboot.message, s.reboot.when = caller(ctx), o.Message, now
		s.reboot.await(now, s.opts.RebootWait)
		s.mu.Unlock()
		s.markStale()
		s.wake()
		log.Warn("the switch reloads on request")
		return nil
	}
	flash := ""
	if s.opts.BootImage != nil {
		flash = s.opts.BootImage(ctx)
	}
	start := time.Now()
	after, err := sess.ScheduleReloadFrom(ctx, o.Delay, flash)
	if err == nil {
		var shown session.Reload
		if shown, err = sess.ShowReload(ctx); err == nil && !shown.Scheduled {
			return status.Errorf(codes.FailedPrecondition, "%v", errGuardNotShown)
		}
	}
	switch {
	case errors.Is(err, session.ErrRejected):
		return status.Errorf(codes.FailedPrecondition, "the switch does not schedule the reload: %v", err)
	case err != nil:
		s.DropUnlessSynced(err)
		s.Asked(ctx)
		return status.Errorf(codes.Unavailable, "whether the reload is scheduled is unknown (RebootStatus tells): %v", err)
	}
	s.mu.Lock()
	s.reboot.by, s.reboot.message, s.reboot.when = caller(ctx), o.Message, start.Add(after)
	s.reboot.awaited = false
	s.guard = guard{status: guardRequested, until: start.Add(after + guardSlack)}
	s.updateState()
	s.mu.Unlock()
	s.wake()
	log.Warn("reload scheduled on request", "after", after, "image", flash)
	return nil
}

// SavedState tells whether the saved configuration differs from the running
// one, and whether both are known.
func (s *Switch) SavedState() (differs, known bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.snap == nil || s.saved == nil {
		return false, false
	}
	return s.derive().differs, true
}

// CancelReboot cancels the reload scheduled on the switch, whoever
// scheduled it, with "reload cancel". None scheduled is no error.
func (s *Switch) CancelReboot(ctx context.Context, message string) error {
	if err := s.Acquire(ctx); err != nil {
		return err
	}
	defer s.Release()
	if s.RebootAwaited() {
		return ErrRestarting
	}
	if !s.Asked(ctx) {
		return status.Error(codes.Unavailable, "the switch cannot be asked whether a reload is scheduled")
	}
	was := s.GuardStatus()
	if was == GuardNone {
		return nil
	}
	if err := s.disarmReload(ctx); err != nil {
		return status.Errorf(codes.Unavailable, "the reload is not cancelled: %v; %s", err, s.GuardState())
	}
	s.mu.Lock()
	s.guard = guard{status: GuardNone}
	if was == guardRequested {
		s.reboot.when = time.Time{}
	}
	s.updateState()
	s.mu.Unlock()
	s.wake()
	s.LogOf(ctx).Warn("scheduled reload cancelled on request", "was", was, "message", message)
	return nil
}

// disarmReload cancels the scheduled reload, through a new session if the
// one there fails. Called with turn held.
func (s *Switch) disarmReload(ctx context.Context) error {
	err := s.cancelReload(ctx)
	if err != nil && !errors.Is(err, session.ErrRejected) && !errors.Is(err, errReloadLeft) && ctx.Err() == nil {
		err = s.cancelReload(ctx)
	}
	return err
}

// RebootStatus tells of the reload scheduled, asking the switch unless it
// is taken to be restarting, and of the restarts seen. Where the switch
// cannot be asked it tells what was known before.
func (s *Switch) RebootStatus(ctx context.Context) (RebootStatus, error) {
	if err := s.Acquire(ctx); err != nil {
		return RebootStatus{}, err
	}
	defer s.Release()
	if !s.awaitingReboot(time.Now()) {
		s.Asked(ctx)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	r := s.reboot
	st := RebootStatus{Count: r.count, Outcome: r.outcome, Failure: r.failure}
	switch s.guard.status {
	case guardRequested:
		st.Active, st.When, st.Reason = true, r.when, r.message
	case guardArmed, guardPending:
		st.Active, st.When, st.Reason = true, s.guard.until.Add(-guardSlack), "the reload that guards a Set of the gateway"
	case guardScheduled:
		st.Active, st.When, st.Reason = true, s.guard.until.Add(-guardSlack), "a reload this run of the gateway did not schedule"
	default:
		if r.awaited {
			st.Active, st.When, st.Reason = true, r.when, r.message
		}
	}
	return st, nil
}
