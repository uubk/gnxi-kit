package device

import (
	"context"
	"log/slog"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/uubk/gnxi-kit/v2/auth"
)

// Outcomes of a change, as a ChangeReport names them.
const (
	// OutcomeApplied is a change the switch holds.
	OutcomeApplied = "applied"
	// OutcomeUnchanged is a change that needed no line.
	OutcomeUnchanged = "unchanged"
	// OutcomeRefused is a change of which no line was typed.
	OutcomeRefused = "refused"
	// OutcomeRolledBack is a change that failed and was taken back.
	OutcomeRolledBack = "rolled_back"
	// OutcomeFailed is a change that failed and left the switch in another
	// configuration than before, or in an unknown one, or that holds but is
	// not saved or still guarded.
	OutcomeFailed = "failed"
)

// Results of taking a failed change back.
const (
	RollbackRestored = "restored"
	RollbackFailed   = "failed"
)

// ChangeReport tells of one Change that had its turn.
type ChangeReport struct {
	Outcome string
	// Took is the time from the start of its turn.
	Took time.Duration
	// Commands is how many lines its session typed, reads included.
	Commands int64
	// Rollback is how taking it back went, empty where there was no need.
	Rollback string
}

// Kinds of operation on a switch beside a Change, as an Operation names
// them.
const (
	KindSave         = "save"
	KindReboot       = "reboot"
	KindCancelReboot = "cancel_reboot"
	KindInstall      = "os_install"
	KindActivate     = "os_activate"
)

// Outcomes of an operation.
const (
	// OperationOK is an operation that was done.
	OperationOK = "ok"
	// OperationRefused is one refused before the switch was changed.
	OperationRefused = "refused"
	// OperationFailed is one that failed otherwise.
	OperationFailed = "failed"
)

// Operation tells of an operation on a switch that ended.
type Operation struct {
	Target, Kind, Outcome string
	Took                  time.Duration
	// Bytes is how many bytes of an image the switch took.
	Bytes int64
}

// OutcomeOf is the outcome of an operation that ended with err, by its gRPC
// status.
func OutcomeOf(err error) string {
	switch status.Code(err) {
	case codes.OK:
		return OperationOK
	case codes.InvalidArgument, codes.FailedPrecondition, codes.NotFound, codes.Unimplemented:
		return OperationRefused
	}
	return OperationFailed
}

// tally is what a Change in progress has come to; owned with turn.
type tally struct {
	// began tells that lines of the plan may have been typed.
	began    bool
	rollback string
	// saved tells that the change was saved with write memory.
	saved bool
}

// report tells Options.Changed of the Change that ends with err.
func (s *Switch) report(started time.Time, typed int64, err error) {
	if s.opts.Changed == nil {
		return
	}
	r := ChangeReport{Took: time.Since(started), Commands: s.typed.Load() - typed, Rollback: s.tally.rollback}
	switch {
	case err == nil && s.tally.began:
		r.Outcome = OutcomeApplied
	case err == nil:
		r.Outcome = OutcomeUnchanged
	case !s.tally.began:
		r.Outcome = OutcomeRefused
	case s.tally.rollback == RollbackRestored:
		r.Outcome = OutcomeRolledBack
	default:
		r.Outcome = OutcomeFailed
	}
	s.opts.Changed(r)
}

// LogOf is the logger for a change: it names the caller ctx holds.
func (s *Switch) LogOf(ctx context.Context) *slog.Logger { return auth.Logger(ctx, s.log) }

// Stats is what a Switch counts and knows of its session and its cache.
type Stats struct {
	// Up tells that a session is open.
	Up bool
	// Connects counts the sessions opened, Commands the lines typed in
	// them, ReadFailures the failed reads of Run.
	Connects, Commands, ReadFailures int64
	// Stale tells that the switch was said to have changed since the
	// configuration cached was read; Unparsed is Unparsed.
	Stale    bool
	Unparsed int
	// SavedDiffers tells that the saved configuration differs from the
	// running one, where SavedKnown.
	SavedKnown, SavedDiffers bool
	// Guard is the status of the reload guard, one of GuardStatuses.
	Guard string
	// Restarts counts the restarts of the switch that were seen.
	Restarts int
	// Reachable tells whether the last read of Run worked, and Since when
	// that last changed, zero before the first read ends.
	Reachable bool
	Since     time.Time
	// ReadError is why the last read of Run failed, empty after one that
	// worked; Software is the label of the image the switch runs, empty
	// until known.
	ReadError, Software string
}

// Stats returns the counts as they stand. It asks the switch nothing.
func (s *Switch) Stats() Stats {
	st := Stats{Up: s.up.Load(), Connects: s.connects.Load(), Commands: s.typed.Load(), ReadFailures: s.readFailures.Load()}
	s.mu.Lock()
	defer s.mu.Unlock()
	st.Stale, st.Unparsed, st.Guard, st.Restarts = !s.staleSince.IsZero(), len(s.unparsed), s.guard.status, s.reboot.count
	st.Reachable, st.Since = s.reachable, s.since
	st.ReadError, st.Software = s.readError, s.imageLabel
	if s.snap != nil && s.saved != nil {
		st.SavedKnown, st.SavedDiffers = true, s.derive().differs
	}
	return st
}

// GuardStatuses are the statuses of the reload guard.
func GuardStatuses() []string {
	return []string{GuardNone, guardArmed, guardPending, guardScheduled, guardRequested}
}
