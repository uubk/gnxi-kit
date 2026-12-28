package device

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/uubk/gnxi-kit/v2/cli/conf"
	"github.com/uubk/gnxi-kit/v2/cli/session"
)

// bootSlack is how much later than the start known a start read must be to
// tell a restart. IOS 15.2(7)E9 prints the uptime in whole minutes ("uptime
// is 3 days, 0 hours, 44 minutes"), so two reads of a switch that kept
// running can put its start up to a minute apart, and reading it takes a
// while besides.
const bootSlack = 90 * time.Second

// ReadSaved reads the saved configuration. The first one read, and the
// first after a restart, is taken for the configuration the switch booted
// with. A failure leaves what is known. Called with turn held.
func (s *Switch) ReadSaved(ctx context.Context) {
	tree, unparsed, ok := s.startup(ctx)
	if !ok {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.takeSaved(tree, unparsed)
	s.updateState()
}

// startup reads the saved configuration, with the lines the grammar has no
// command for (unparsedLines); false after a failure, which it logs. Called
// with turn held.
func (s *Switch) startup(ctx context.Context) (conf.Tree, []string, bool) {
	sess, err := s.Session(ctx)
	if err != nil {
		s.log.Warn("cannot read the saved configuration", "error", err)
		return nil, nil, false
	}
	text, err := s.whole(ctx, sess, sess.StartupConfig)
	if err != nil {
		s.log.Warn("cannot read the saved configuration", "error", err)
		s.DropUnlessSynced(err)
		return nil, nil, false
	}
	tree, unparsed := conf.Parse(s.root, text)
	return tree, unparsedLines(unparsed), true
}

// takeSaved records tree, with its lines the grammar has no command for, as
// the saved configuration read now. Called with mu held.
func (s *Switch) takeSaved(tree conf.Tree, unparsed []string) {
	if s.baseline == nil {
		s.baseline = tree
	}
	s.saved, s.savedUnparsed, s.savedAt = tree, unparsed, time.Now()
}

// bootConfig is the configuration the switch is taken to have booted with,
// nil while unknown.
func (s *Switch) bootConfig() conf.Tree {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.baseline
}

// wroteSaved records that the switch saved tree, with its lines the grammar
// has no command for.
func (s *Switch) wroteSaved(tree conf.Tree, unparsed []string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.saved, s.savedUnparsed, s.savedAt = tree, unparsed, time.Now()
	s.updateState()
}

// readReload reads the scheduled reload into the guard: a reload the switch
// no longer tells of has run or was cancelled, and one it tells of is
// pending, whoever scheduled it. Output the session cannot read changes
// nothing. Called with turn held.
func (s *Switch) readReload(ctx context.Context) {
	r, ok := s.scheduled(ctx)
	if !ok {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.takeReload(r)
	s.updateState()
}

// shown is what "show reload" told, and when it was read.
type shown struct {
	session.Reload
	at time.Time
}

// scheduled reads the scheduled reload; false where the session cannot
// read it. Called with turn held.
func (s *Switch) scheduled(ctx context.Context) (shown, bool) {
	sess, err := s.Session(ctx)
	if err != nil {
		return shown{}, false
	}
	r, err := sess.ShowReload(ctx)
	if err != nil {
		s.log.Debug("cannot read the scheduled reload", "error", err)
		s.DropUnlessSynced(err)
		return shown{}, false
	}
	return shown{Reload: r, at: time.Now()}, true
}

// takeReload takes what "show reload" told into the guard. Called with mu
// held.
func (s *Switch) takeReload(r shown) {
	until := r.at.Add(r.In + guardSlack)
	switch g := s.guard; {
	case !r.Scheduled && g.status == guardRequested:
		// Gone before its time, others cancelled it; else it runs.
		if r.at.Before(s.reboot.when.Add(-guardSlack)) {
			s.log.Warn("the reboot a client asked for is no longer scheduled: it was cancelled on the switch")
			s.reboot.end(false, "the reload was cancelled on the switch")
		} else {
			s.reboot.await(r.at, s.opts.RebootWait)
		}
		s.guard = guard{status: GuardNone}
	case !r.Scheduled && g.status != GuardNone:
		s.log.Info("the switch has no reload scheduled: it has run or was cancelled", "guard", g.status)
		s.guard = guard{status: GuardNone}
	case r.Scheduled && g.status == GuardNone:
		s.log.Warn("a reload is scheduled on the switch; no change is made until it has run or is cancelled", "by", until)
		s.guard = guard{status: guardScheduled, until: until}
	case r.Scheduled:
		s.guard.until = until
	}
}

// readBoot reads "show version" on a new session: the kind of image the
// switch runs, and when it started. A later start than the one known is a
// restart: a scheduled reload has run, the switch runs its saved
// configuration, and every setting is in effect. A switch that does not
// tell its uptime leaves its start unknown. Called with turn held.
func (s *Switch) readBoot(ctx context.Context) error {
	text, up, err := s.sess.Version(ctx)
	if err == nil || errors.Is(err, session.ErrUnknownOutput) {
		s.learnImage(text)
		if s.opts.Version != nil {
			s.opts.Version(text)
		}
	}
	switch {
	case errors.Is(err, session.ErrRejected), errors.Is(err, session.ErrUnknownOutput):
		s.log.Debug("cannot read the uptime", "error", err)
		return nil
	case err != nil:
		return err
	}
	boot := time.Now().Add(-up)
	s.mu.Lock()
	restarted := false
	switch {
	case s.boot.IsZero():
		s.boot = boot
	case boot.After(s.boot.Add(bootSlack)):
		s.log.Info("the switch has restarted", "boot", boot, "image", s.imageLabel)
		s.boot, s.baseline, restarted = boot, nil, true
		s.guard = guard{status: GuardNone}
		s.reboot.seen()
		// What is cached is from before the restart.
		s.staleAt = time.Now()
		if s.staleSince.IsZero() {
			s.staleSince = s.staleAt
		}
	}
	s.updateState()
	s.mu.Unlock()
	if restarted {
		s.wake()
		if s.opts.Restarted != nil {
			s.opts.Restarted()
		}
	}
	return nil
}

// DropUnlessSynced closes the session after a command failed, unless the
// switch answered in a way the session follows.
func (s *Switch) DropUnlessSynced(err error) {
	if !errors.Is(err, session.ErrRejected) && !errors.Is(err, session.ErrUnknownOutput) {
		s.Drop()
	}
}

// learnImage takes the kind of image the switch runs from "show version",
// with Options.Image.
func (s *Switch) learnImage(version string) {
	if s.opts.Image == nil {
		return
	}
	label, img := s.opts.Image(version)
	s.mu.Lock()
	defer s.mu.Unlock()
	if img != s.image {
		s.log.Info("the switch runs a "+img.String()+" image", "label", label)
	}
	s.image, s.imageLabel = img, label
}

// Image is the kind of image the switch runs, AnyImage while it is not
// known.
func (s *Switch) Image() conf.Image {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.image
}

// missing is why the switch cannot take desired: the nodes it sets that
// the switch's image lacks and before does not hold. Empty when it can.
func (s *Switch) missing(before, desired conf.Tree) string {
	s.mu.Lock()
	img, label := s.image, s.imageLabel
	s.mu.Unlock()
	had := conf.Missing(s.root, before, img)
	var out []string
	for _, p := range conf.Missing(s.root, desired, img) {
		if !slices.Contains(had, p) {
			out = append(out, p)
		}
	}
	if len(out) == 0 {
		return ""
	}
	return fmt.Sprintf("the switch runs the %s image %s, which has no %s", img, label, strings.Join(out, ", "))
}
