package device

import (
	"context"
	"errors"
	"fmt"
	"sync/atomic"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/uubk/gnxi-kit/v2/cli/conf"
	"github.com/uubk/gnxi-kit/v2/cli/gnmi"
	"github.com/uubk/gnxi-kit/v2/cli/plan"
	"github.com/uubk/gnxi-kit/v2/cli/session"
)

// Change makes the switch hold what edit returns for its configuration, read
// just before. It plans the change, types the plan, reads the configuration
// back and checks it against what edit returned.
//
// The switch has no transactions, so the change is atomic as far as a way
// back reaches: if a line is rejected, or the switch does not hold the
// result, Change plans from what the switch then holds back to what it held
// before, types that, and reports whether the switch is back where it was.
// With Guard, a reload is scheduled before the first line, where the switch
// shows none scheduled by others, and read back. It is cancelled
// once the switch holds the change, or is back where it was, and only then
// is the configuration saved; otherwise it stays scheduled, and no change
// is made until it has run.
//
// Status codes: InvalidArgument for a change that sets what the switch's
// image lacks; Unavailable when the switch cannot be read before the
// Change, or cannot be read back after it, or the guard reload cannot be
// scheduled; FailedPrecondition for a change the planner refuses, a guard
// reload the switch refuses, and while a guard reload may be pending;
// Aborted for a change that failed and was taken back; Internal for one
// that failed and could not be taken back, and for a change that holds but
// whose guard could not be cancelled or that could not be saved.
//
// Once the switch holds the change, then runs before the turn passes to
// another caller; Save called from it saves within the turn, and not again
// where the change was saved.
//
// Once planned, the change runs to its end even if ctx ends.
func (s *Switch) Change(ctx context.Context, edit func(conf.Tree) (conf.Tree, error), then func(context.Context) error) (*gnmi.Snapshot, error) {
	if err := s.Acquire(ctx); err != nil {
		return nil, err
	}
	defer s.Release()
	s.tally = tally{}
	started, typed := time.Now(), s.typed.Load()
	snap, err := s.change(ctx, started, edit)
	s.report(started, typed, err)
	if err != nil {
		if s.tally.began {
			s.LogOf(ctx).Error("the change failed", "error", err)
		} else {
			s.LogOf(ctx).Warn("the change is refused", "error", err)
		}
		return nil, err
	}
	turn := &heldTurn{s: s}
	defer turn.over.Store(true)
	if err := then(context.WithValue(ctx, turnKey{}, turn)); err != nil {
		return nil, err
	}
	return snap, nil
}

// turnKey is the key of the context of the then of a Change; its value is
// the heldTurn.
type turnKey struct{}

// heldTurn is the turn of s, held until over.
type heldTurn struct {
	s    *Switch
	over atomic.Bool
}

// holdsTurn reports whether ctx is that of the then of a Change of s that
// still holds the turn.
func (s *Switch) holdsTurn(ctx context.Context) bool {
	t, _ := ctx.Value(turnKey{}).(*heldTurn)
	return t != nil && t.s == s && !t.over.Load()
}

// Change is Change with turn held, for a change that started at started.
func (s *Switch) change(ctx context.Context, started time.Time, edit func(conf.Tree) (conf.Tree, error)) (*gnmi.Snapshot, error) {
	asked := false
	if s.guarded(time.Now()) {
		// The reload may have run, or been cancelled, since the switch was
		// last asked.
		s.readReload(ctx)
		if s.guarded(time.Now()) {
			return nil, status.Error(codes.FailedPrecondition, s.refusal())
		}
		asked = true
	}
	if s.own.pending() {
		return nil, status.Error(codes.FailedPrecondition, "no change before the switch's own rollback of the last change has run"+s.keepTimed())
	}
	s.own = timed{}
	before, err := s.Reread(ctx)
	if err != nil {
		return nil, status.Errorf(codes.Unavailable, "cannot read the configuration of the switch: %v", err)
	}
	if s.bootConfig() == nil {
		// What waits for a reload is told against it.
		s.ReadSaved(ctx)
	}
	desired, err := edit(before.Tree)
	if err != nil {
		return nil, err
	}
	stated := desired
	if why := s.missing(before.Tree, desired); why != "" {
		return nil, status.Error(codes.InvalidArgument, why)
	}
	if s.opts.Admit != nil {
		if why := s.opts.Admit(before.Tree); why != "" {
			return nil, status.Error(codes.FailedPrecondition, why)
		}
	}
	if s.opts.Held != nil {
		if desired, err = s.opts.Held(ctx, desired, before.Tree); err != nil {
			return nil, status.Errorf(codes.Unavailable, "%v", err)
		}
	}
	desired = s.heldWritten(desired, before.Tree)
	p, err := plan.New(s.root, before.Tree, desired)
	if err != nil {
		return nil, status.Errorf(codes.FailedPrecondition, "no plan: %v", err)
	}
	if len(p.Steps) == 0 {
		return s.kept(ctx, before.Tree, stated, before)
	}
	if s.opts.Guard > 0 && !asked {
		// One others scheduled since the switch was last asked the guard
		// would replace, and then cancel. A Set that types no line needs
		// no guard and does not ask.
		s.readReload(ctx)
		if s.guarded(time.Now()) {
			return nil, status.Error(codes.FailedPrecondition, s.refusal())
		}
	}
	after, err := s.apply(context.WithoutCancel(ctx), started, before.Tree, desired, p)
	if err != nil {
		return nil, err
	}
	return s.kept(ctx, before.Tree, stated, after)
}

// kept records the secrets stated as the switch prints them in held
// (keepWritten), and returns held.
func (s *Switch) kept(ctx context.Context, before, stated conf.Tree, held *gnmi.Snapshot) (*gnmi.Snapshot, error) {
	if err := s.keepWritten(context.WithoutCancel(ctx), before, stated, held.Tree); err != nil {
		return nil, status.Errorf(codes.Internal, "the switch holds the change, but what it prints of the secrets stated was not kept: %v", err)
	}
	return held, nil
}

// apply types p, a change that started at started, and checks it.
func (s *Switch) apply(ctx context.Context, started time.Time, before, desired conf.Tree, p plan.Plan) (*gnmi.Snapshot, error) {
	var confirm context.Context
	var commit func() error
	if s.opts.PreparePasswords != nil {
		var release func()
		var err error
		// A password stated in clear text that the switch holds as its
		// digest is no new password.
		confirm, commit, release, err = s.opts.PreparePasswords(ctx, before, conf.HeldSecrets(s.root, desired, before))
		if err != nil {
			return nil, err
		}
		if commit != nil {
			defer release()
		}
	}
	s.LogOf(ctx).Info("applying a change", "lines", len(p.Steps))
	if s.opts.Guard > 0 {
		if err := s.arm(ctx); err != nil {
			code := codes.Unavailable
			if errors.Is(err, session.ErrRejected) || errors.Is(err, errGuardNotShown) {
				code = codes.FailedPrecondition
			}
			msg := fmt.Sprintf("no line was typed: the guard reload cannot be scheduled: %v", err)
			if s.guarded(time.Now()) {
				msg += "; " + s.GuardState()
			}
			return nil, status.Error(code, msg)
		}
	}
	// From here on the cache is withdrawn if the switch cannot be read.
	s.markStale()
	s.tally.began = true
	applied, err := s.configure(ctx, p, true)
	if commit != nil {
		s.Drop()
		defer func() {
			if commit != nil {
				s.Drop()
				s.wake()
			}
		}()
		if err != nil {
			return nil, status.Errorf(codes.Internal, "%s; switch passwords were not confirmed%s", outcome(p, applied, err), s.keep())
		}
		ctx = confirm
		if _, err := s.Session(ctx); err != nil {
			return nil, status.Errorf(codes.FailedPrecondition, "cannot confirm the switch passwords with a fresh login: %v%s", err, s.keep())
		}
	}
	after, rerr := s.Reread(ctx)
	if rerr != nil {
		s.wake()
		return nil, status.Errorf(codes.Unavailable, "%s; the switch cannot be read back, so what it holds is unknown: %v%s",
			outcome(p, applied, err), rerr, s.keep())
	}
	var fault string
	switch diffs := plan.Verify(s.root, desired, after.Tree); {
	case err != nil:
		fault = outcome(p, applied, err)
	case len(diffs) > 0:
		fault = fmt.Sprintf("the switch took all %d lines but differs from the desired configuration at %s", len(p.Steps), diffs)
	}
	if fault != "" {
		now, reverted := s.revert(ctx, after.Tree)
		if commit != nil {
			// Readback masks the old passwords, so only the switch's own
			// rollback restores them.
			if reverted != "" && len(plan.Verify(s.root, before, now)) == 0 {
				s.tally.rollback = RollbackRestored
				return nil, status.Errorf(codes.Aborted, "%s; switch passwords were not kept; %sthe switch holds the configuration from before the change%s",
					fault, reverted, s.settle(ctx))
			}
			return nil, status.Errorf(codes.Internal, "%s; %sswitch passwords were not kept%s", fault, reverted, s.keep())
		}
		state, back := s.rollback(ctx, before, now, secrets(p, applied))
		state = reverted + state
		if back {
			state += s.clearOpened(ctx, before, p, applied)
		}
		if !back {
			s.tally.rollback = RollbackFailed
			return nil, status.Errorf(codes.Internal, "%s; %s%s", fault, state, s.keep())
		}
		s.tally.rollback = RollbackRestored
		return nil, status.Errorf(codes.Aborted, "%s; %s%s", fault, state, s.settle(ctx))
	}
	if p.Reload {
		s.LogOf(ctx).Warn("the change takes effect after write memory and a reload; the state tree lists what waits for it")
	}
	if err := s.confirm(ctx); err != nil {
		return nil, status.Errorf(codes.Internal, "the switch holds the change, but its own rollback cannot be ended: %v%s", err, s.keep())
	}
	if s.opts.Guard > 0 {
		if err := s.disarm(ctx); err != nil {
			return nil, status.Errorf(codes.Internal, "the switch holds the change, but the guard reload cannot be cancelled (%v), so %s, without the change",
				err, s.GuardState())
		}
	}
	if commit != nil {
		if err := commit(); err != nil {
			return nil, status.Errorf(codes.Internal, "the switch holds the change, but keeping its passwords failed: %v", err)
		}
		commit = nil
	}
	if s.opts.Save {
		if err := s.save(ctx, after.Tree); err != nil {
			return nil, status.Errorf(codes.Internal, "the switch holds the change, but saving it failed: %v", err)
		}
		s.tally.saved = true
	}
	s.LogOf(ctx).Info("the switch holds the change", "lines", len(p.Steps), "took", time.Since(started).Round(time.Millisecond))
	return after, nil
}

// save saves held with write memory, never while a guard reload may be
// pending.
func (s *Switch) save(ctx context.Context, held conf.Tree) error {
	switch {
	case s.guarded(time.Now()):
		return errGuardPending
	case s.own.pending():
		return errTimedPending
	}
	return s.WriteMemory(ctx, held)
}

// clearOpened types the removal of each block that the lines of p up to the
// one that failed (applied were taken) entered or made, that before lacks,
// and that the switch prints only with content: it may hold one empty,
// which no read shows (conf.Opened). A removal the switch refuses, as of a
// block it does not hold, is no error. It says what it removed.
func (s *Switch) clearOpened(ctx context.Context, before conf.Tree, p plan.Plan, applied int) string {
	var typed []string
	for _, st := range p.Steps[:min(applied+1, len(p.Steps))] {
		typed = append(typed, st.Line)
		typed = append(typed, st.Continuation...)
	}
	opened := conf.Opened(s.root, before, [][]string{typed})
	if len(opened) == 0 {
		return ""
	}
	sess, err := s.Session(ctx)
	if err != nil {
		return fmt.Sprintf("; the blocks it may hold unseen (%v) are not removed: %v", opened, err)
	}
	for _, u := range opened {
		if err := sess.EnterConfig(ctx); err != nil {
			s.Drop()
			return fmt.Sprintf("; the blocks it may hold unseen (%v) are not removed: %v", opened, err)
		}
		lines := make([]session.Line, len(u.Lines))
		for i, l := range u.Lines {
			lines[i] = session.Line{Text: l}
		}
		if _, err := s.TypeLines(ctx, sess, lines); err != nil && !errors.Is(err, session.ErrRejected) {
			s.Drop()
			return fmt.Sprintf("; removing %s, which it may hold unseen: %v", u, err)
		}
		if err := sess.ExitConfig(ctx); err != nil {
			s.Drop()
		}
	}
	s.LogOf(ctx).Info("removed blocks the switch may hold unseen", "blocks", fmt.Sprint(opened))
	return fmt.Sprintf("; removed %v, which it may hold unseen", opened)
}

// TypeLines types lines with sess.Configure and tells Options.Typed of
// those the switch was sent.
func (s *Switch) TypeLines(ctx context.Context, sess *session.Session, lines []session.Line) ([]session.Result, error) {
	results, err := sess.Configure(ctx, lines)
	if s.opts.Typed != nil {
		typed := make([]string, 0, len(results)+1)
		for _, r := range results {
			typed = append(typed, r.Line)
		}
		if lineErr := (*session.LineError)(nil); errors.As(err, &lineErr) && lineErr.Index == len(results) {
			typed = append(typed, lineErr.Line)
		}
		if len(typed) > 0 {
			s.opts.Typed(ctx, typed)
		}
	}
	return results, err
}

// configure types the plan in config mode, as enterConfig enters it, and
// returns how many lines the switch took. It leaves the session in
// privileged EXEC or closes it.
func (s *Switch) configure(ctx context.Context, p plan.Plan, change bool) (int, error) {
	sess, err := s.Session(ctx)
	if err != nil {
		return 0, err
	}
	if err := s.enterConfig(ctx, sess, change); err != nil {
		s.Drop()
		return 0, err
	}
	results, err := s.TypeLines(ctx, sess, session.Planned(p))
	if xerr := sess.ExitConfig(ctx); xerr != nil {
		s.Drop()
	}
	var lineErr *session.LineError
	if errors.As(err, &lineErr) {
		return lineErr.Index, err
	}
	return len(results), err
}

// outcome says how far a plan got: applied lines were taken before err.
func outcome(p plan.Plan, applied int, err error) string {
	var lineErr *session.LineError
	switch {
	case err == nil:
		return fmt.Sprintf("the switch took all %d lines", len(p.Steps))
	case errors.As(err, &lineErr) && (errors.Is(err, session.ErrRejected) || errors.Is(err, session.ErrMode)):
		return fmt.Sprintf("line %d of %d %q failed after %d were taken: %v", lineErr.Index+1, len(p.Steps), lineErr.Line, applied, lineErr.Err)
	case errors.As(err, &lineErr):
		return fmt.Sprintf("line %d of %d %q failed after %d were taken, and whether the switch ran it is unknown: %v",
			lineErr.Index+1, len(p.Steps), lineErr.Line, applied, lineErr.Err)
	}
	return fmt.Sprintf("no line was typed: %v", err)
}

// secrets reports whether a line among the first applied of p sets a secret,
// which the switch prints masked.
func secrets(p plan.Plan, applied int) bool {
	for _, st := range p.Steps[:applied] {
		if len(st.Secrets) > 0 {
			return true
		}
	}
	return false
}

// rollback takes the switch from now back to before and says where that
// leaves it; back reports that the switch holds before again.
func (s *Switch) rollback(ctx context.Context, before, now conf.Tree, secret bool) (state string, back bool) {
	const again = "the switch holds the configuration from before the change"
	caveat := ""
	if secret {
		caveat = " (a secret the change set may be in place: the switch prints secrets masked)"
	}
	if len(plan.Verify(s.root, before, now)) == 0 {
		return again + caveat, true
	}
	p, err := plan.New(s.root, now, before)
	if err != nil {
		return fmt.Sprintf("no way back is planned (%v), and the switch differs from before the change at %s",
			err, plan.Verify(s.root, before, now)), false
	}
	s.LogOf(ctx).Warn("taking a failed change back", "lines", len(p.Steps))
	applied, err := s.configure(ctx, p, false)
	after, rerr := s.Reread(ctx)
	if rerr != nil {
		s.wake()
		return fmt.Sprintf("taking it back: %s; the switch cannot be read back, so what it holds is unknown: %v",
			outcome(p, applied, err), rerr), false
	}
	if diffs := plan.Verify(s.root, before, after.Tree); len(diffs) > 0 {
		return fmt.Sprintf("taking it back: %s; the switch differs from before the change at %s",
			outcome(p, applied, err), diffs), false
	}
	return fmt.Sprintf("taken back with %d lines: %s%s", len(p.Steps), again, caveat), true
}
