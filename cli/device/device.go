// Package device keeps the configuration of one switch configured through a
// CLI for the gNMI server:
// it reads it through a CLI session, serves it as a gnmi.Source, and changes
// it as a gnmi.Writer.
//
// The configuration is cached. It is read again every Interval, when Stale
// says the switch changed and no read has started since, before a change and
// after one. One session does all of this, one command at a time, so changes
// are serialised. A session that fails is closed; the next use dials a new
// one, and Run retries with a growing backoff while the switch cannot be
// reached.
//
// Beside the configuration, State serves what the gateway knows of the
// switch: the age of the cache, whether the saved configuration differs from
// the running one, the settings that wait for a reload, and the reload
// guard. Run reads the saved configuration and the scheduled reload with
// each read it makes, and each new session reads the uptime, so that a
// restarted gateway learns them from the switch.
//
// Beside changes, a Switch saves the configuration (Save) and restarts the
// switch (Reboot, CancelReboot, RebootStatus), each in the turn of the
// Session, as gNOI asks. What a gateway does on its kind of switch beside
// that, as replacing its software, takes the turn with Acquire and uses the
// methods that are called with the turn held.
package device

import (
	"cmp"
	"context"
	"fmt"
	"io"
	"log/slog"
	"runtime/debug"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/uubk/gnxi-kit/v2/cli/conf"
	"github.com/uubk/gnxi-kit/v2/cli/gnmi"
	"github.com/uubk/gnxi-kit/v2/cli/session"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

const (
	defaultInterval   = 5 * time.Minute
	defaultMinBackoff = time.Second
	defaultMaxBackoff = time.Minute
	// defaultRebootWait is how long a switch may take to restart; a stack
	// takes some minutes.
	defaultRebootWait = 15 * time.Minute
	defaultRebootPoll = 5 * time.Second
	// ageIntervals is how many intervals the last configuration is served
	// while the switch cannot be read, unless MaxAge says otherwise.
	ageIntervals = 3
)

// Options configure a Switch.
type Options struct {
	// Dial opens a CLI stream to the switch, as session.New takes it.
	Dial    func(context.Context) (io.ReadWriteCloser, error)
	Session session.Options
	// Interval is how often the configuration is read again.
	Interval time.Duration
	// MaxAge is how old the last configuration read may grow while the
	// switch cannot be read before it is withdrawn.
	MaxAge time.Duration
	// MinBackoff and MaxBackoff bound the wait between attempts to read a
	// switch that cannot be reached; the wait doubles from one to the other.
	MinBackoff, MaxBackoff time.Duration
	// Save runs "write memory" after a change the switch holds.
	Save bool
	// PreparePasswords supplies a context to confirm new credentials on a
	// fresh connection. A nil commit means there is no rotation. desired
	// states each secret the switch holds already in the switch's form.
	PreparePasswords func(ctx context.Context, before, desired conf.Tree) (confirm context.Context, commit func() error, release func(), err error)
	// Guard, when set, guards each change with a reload the switch runs
	// after Guard (whole minutes, at most the dialect's MaxReload) from its
	// saved configuration, unless the change cancels it in time.
	Guard time.Duration
	// Timed, when set, runs each change under the switch's own rollback,
	// as the dialect's Timed has it: after Timed (whole minutes, at most
	// its Max) the switch returns by itself to the configuration from
	// before a change that was not confirmed, and a change that fails is
	// first taken back with it.
	Timed time.Duration
	// Held, when set, returns desired with each secret that the switch
	// prints as another text than the one it is set with, and that before
	// holds, as before holds it. It is called with the turn held.
	Held func(ctx context.Context, desired, before conf.Tree) (conf.Tree, error)
	// Written, when set, keeps what the switch printed for the secrets a
	// change stated (Written).
	Written Written
	// Beside, when set, reads what the switch keeps of its configuration
	// outside the text it prints, as lines of the grammar typed at the top
	// of config mode. They count as lines of the running and of the saved
	// configuration alike: nothing tells whether the switch saved them. It
	// is called with the turn held.
	Beside func(ctx context.Context, sess *session.Session) (string, error)
	// Admit, when set, says why no change is made to a switch that holds
	// running; empty where one is.
	Admit func(running conf.Tree) string
	// Image reads the label and the kind of the software image from "show
	// version"; a change that sets a node the switch's image lacks is
	// refused. Without it every node is taken to be there.
	Image  func(showVersion string) (label string, img conf.Image)
	Logger *slog.Logger
	// Changed, when set, is told of each Change that had its turn.
	Changed func(ChangeReport)
	// Typed, when set, is told of the config lines typed for the call of
	// ctx, as logs name them: a line that holds a secret by a label.
	Typed func(ctx context.Context, lines []string)
	// Version, when set, is told what "show version" prints, each time it
	// is read.
	Version func(showVersion string)
	// Restarted, when set, is told that the switch was seen to have
	// restarted.
	Restarted func()
	// Busy, when set, says why the switch must not reload now; nil where
	// it may.
	Busy func() error
	// BootImage, when set, names the image a scheduled reload boots, where
	// the CLI lets a reload name one. It is called with the turn held.
	BootImage func(ctx context.Context) string
	// Clock reads the time from what "show clock" prints; without it Time
	// is not served.
	Clock func(showClock string) (time.Time, bool)
	// RebootWait is how long after a reboot was due the switch may take to
	// come back, and RebootPoll the time between two looks while it does.
	RebootWait, RebootPoll time.Duration
}

// Switch is the configuration of one switch.
type Switch struct {
	root *conf.Node
	opts Options
	log  *slog.Logger

	// turn is held by whoever uses the session; it serialises reads and
	// changes.
	turn chan struct{}
	sess *session.Session
	// seen holds the unparsed lines logged so far; owned with turn.
	seen map[string]bool
	// unsavedTold tells that the guard warned of unsaved changes since the
	// saved configuration was last the running one; owned with turn.
	unsavedTold bool
	tally       tally
	// own is the switch's own rollback of the last change; owned with
	// turn.
	own timed

	// up tells that a session is open; connects counts the sessions
	// opened, typed the lines typed in them, readFailures the failed reads
	// of Run.
	up                            atomic.Bool
	connects, typed, readFailures atomic.Int64

	nudge chan struct{}
	// retired, once set, refuses every turn asked for after Retire.
	retired atomic.Pointer[status.Status]

	mu      sync.Mutex
	snap    *gnmi.Snapshot
	changed chan struct{}
	// staleAt is when the switch was last said to have changed, zero once a
	// read that started later is published.
	staleAt time.Time
	// staleSince is when the cache became stale, zero while it is not.
	staleSince time.Time
	// unparsed are the lines of the configuration served that the grammar
	// has no command for (unparsedLines).
	unparsed []string
	// saved is the saved configuration, nil until known, with the lines of
	// it the grammar has no command for, and savedAt when it was read or
	// written.
	saved         conf.Tree
	savedUnparsed []string
	savedAt       time.Time
	// baseline is the configuration the switch booted with, nil until
	// known: taken to be the saved configuration when first read, and after
	// the switch restarts.
	baseline conf.Tree
	// boot is when the switch started, zero until known.
	boot time.Time
	// image is the kind of image the switch runs, imageLabel its label.
	image      conf.Image
	imageLabel string
	// reachable tells whether the last read of Run worked, since when
	// that last changed, and readError why it failed.
	reachable bool
	since     time.Time
	readError string
	guard     guard
	// reboot is the reboot a client asked for, and the restarts seen.
	reboot reboot
	// state is the state tree served, replaced on every change.
	state        *gnmi.Snapshot
	stateChanged chan struct{}
	derived      derived
	// written are the secrets written (Written); writtenRead tells that
	// Options.Written was read, owned with turn.
	written     writtenSecrets
	writtenRead bool
}

// guard is the status of a reload that may be pending, and the time by
// which it has run.
type guard struct {
	status string
	until  time.Time
}

// New returns a Switch that reads the configuration below root once Run or
// Change is called.
func New(root *conf.Node, opts Options) *Switch {
	opts.Interval = cmp.Or(opts.Interval, defaultInterval)
	opts.MaxAge = cmp.Or(opts.MaxAge, ageIntervals*opts.Interval)
	opts.MinBackoff = cmp.Or(opts.MinBackoff, defaultMinBackoff)
	opts.MaxBackoff = max(cmp.Or(opts.MaxBackoff, defaultMaxBackoff), opts.MinBackoff)
	opts.RebootWait = cmp.Or(opts.RebootWait, defaultRebootWait)
	opts.RebootPoll = cmp.Or(opts.RebootPoll, defaultRebootPoll)
	log := cmp.Or(opts.Logger, slog.New(slog.DiscardHandler))
	opts.Session.Logger = cmp.Or(opts.Session.Logger, log)
	s := &Switch{
		root:    root,
		opts:    opts,
		log:     log,
		turn:    make(chan struct{}, 1),
		seen:    map[string]bool{},
		nudge:   make(chan struct{}, 1),
		changed: make(chan struct{}),
		guard:   guard{status: GuardNone},
	}
	s.opts.Session.OnTyped = func() { s.typed.Add(1) }
	s.updateState()
	return s
}

func (s *Switch) Current() (*gnmi.Snapshot, <-chan struct{}) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.snap, s.changed
}

// Read reads the configuration of the switch now, publishes it and
// returns it.
func (s *Switch) Read(ctx context.Context) (*gnmi.Snapshot, error) {
	if err := s.Acquire(ctx); err != nil {
		return nil, err
	}
	defer s.Release()
	snap, err := s.Reread(ctx)
	if err != nil {
		return nil, status.Errorf(codes.Unavailable, "cannot read the configuration of the switch: %v", err)
	}
	return snap, nil
}

// Stale says that the switch may hold another configuration than the one
// cached, which Run then reads again unless a read starts in the meantime,
// such as the read-back of a change in progress. Until then, a failure to
// Read withdraws the cached configuration.
func (s *Switch) Stale() {
	s.markStale()
	s.wake()
}

func (s *Switch) markStale() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.staleAt = time.Now()
	if s.staleSince.IsZero() {
		s.staleSince = s.staleAt
		s.updateState()
	}
}

func (s *Switch) stale() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return !s.staleAt.IsZero()
}

// wake makes Run read the configuration again without waiting.
func (s *Switch) wake() {
	select {
	case s.nudge <- struct{}{}:
	default:
	}
}

// Unparsed counts the lines of the configuration last read that the grammar
// has no command for. They are not served, and changes leave them alone.
func (s *Switch) Unparsed() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.unparsed)
}

// Run reads the configuration now, every Interval and after Stale, until ctx
// is done. It then waits for a change in progress to end, which is not cut
// short, and closes the session.
func (s *Switch) Run(ctx context.Context) {
	backoff := s.opts.MinBackoff
	always := true
	for {
		wait := s.opts.Interval
		// A switch that restarts is read until it is back: what it holds
		// then is its saved configuration.
		awaited := s.awaitingReboot(time.Now())
		if awaited {
			s.markStale()
			always = true
		}
		err := s.refreshed(ctx, always)
		switch {
		case err == nil || ctx.Err() != nil:
			backoff = s.opts.MinBackoff
		case s.Retired():
			// The gateway stops serving the switch this way; a read
			// refused meanwhile is no failure of the switch.
			wait = s.opts.MinBackoff
		default:
			s.readFailures.Add(1)
			s.log.Warn("cannot read the configuration", "error", err, "retry", backoff)
			wait, backoff = backoff, min(2*backoff, s.opts.MaxBackoff)
		}
		if ctx.Err() == nil && !s.Retired() {
			s.mu.Lock()
			reachable := err == nil
			if s.since.IsZero() || s.reachable != reachable {
				s.since = time.Now()
			}
			s.reachable = reachable
			s.readError = ""
			if err != nil {
				s.readError = err.Error()
			}
			s.mu.Unlock()
		}
		if awaited {
			wait = min(wait, s.opts.RebootPoll)
		}
		if due, ok := s.rebootDue(); ok {
			wait = min(wait, max(time.Until(due), 0))
		}
		timer := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			timer.Stop()
			s.turn <- struct{}{}
			s.Drop()
			<-s.turn
			return
		case <-timer.C:
			always = true
		case <-s.nudge:
			timer.Stop()
			always = false
		}
	}
}

// refreshed is refresh. A panic, as of a parser on output it does not
// expect, is a failed read whose stack is logged, so that the other switches
// stay served.
func (s *Switch) refreshed(ctx context.Context, always bool) (err error) {
	defer func() {
		if v := recover(); v != nil {
			s.log.Error("panic reading the switch", "panic", v, "stack", string(debug.Stack()))
			err = fmt.Errorf("reading the switch: panic: %v", v)
		}
	}()
	return s.refresh(ctx, always)
}

// refresh reads the configuration, unless always is unset and the cache is
// not stale, and with it the saved configuration and the scheduled reload,
// and publishes the three at once: the state tree is complete as soon as
// a configuration is served.
func (s *Switch) refresh(ctx context.Context, always bool) error {
	if err := s.Acquire(ctx); err != nil {
		return err
	}
	defer s.Release()
	if !always && !s.stale() {
		return nil
	}
	if s.sess != nil && s.RebootAwaited() {
		// A session that outlived the reload tells by the uptime.
		if err := s.readBoot(ctx); err != nil {
			s.Drop()
		}
	}
	started := time.Now()
	snap, unparsed, err := s.fetch(ctx, started)
	if err != nil {
		return err
	}
	saved, savedUnparsed, savedOK := s.startup(ctx)
	reload, reloadOK := s.scheduled(ctx)
	s.stillUp(time.Now())
	s.mu.Lock()
	defer s.mu.Unlock()
	if savedOK {
		s.takeSaved(saved, savedUnparsed)
	}
	if reloadOK {
		s.takeReload(reload)
	}
	s.publishLocked(snap, unparsed, started)
	return nil
}

// Acquire takes the turn, which Release gives back. Its error carries a
// gRPC status.
func (s *Switch) Acquire(ctx context.Context) error {
	select {
	case s.turn <- struct{}{}:
	case <-ctx.Done():
		return status.FromContextError(ctx.Err()).Err()
	}
	if why := s.retired.Load(); why != nil {
		<-s.turn
		return why.Err()
	}
	return nil
}

// Retire refuses every turn not yet taken with why, a gRPC status: the gateway no longer serves the
// switch this way. Run then ends as it does when its context ends. Nil
// serves the switch again.
func (s *Switch) Retire(why *status.Status) { s.retired.Store(why) }

// Retired tells whether the switch is retired.
func (s *Switch) Retired() bool { return s.retired.Load() != nil }

// Hold waits for the turn, retired or not, and returns the func that gives
// it back: whoever retires the switch knows then that what had the turn
// before has ended. Its error carries a gRPC status.
func (s *Switch) Hold(ctx context.Context) (func(), error) {
	select {
	case s.turn <- struct{}{}:
		return s.Release, nil
	case <-ctx.Done():
		return nil, status.FromContextError(ctx.Err()).Err()
	}
}

// Release gives the turn back.
func (s *Switch) Release() { <-s.turn }

// Retirement is why the switch is retired, nil while it is not.
func (s *Switch) Retirement() *status.Status { return s.retired.Load() }

// Root is the grammar of the configuration.
func (s *Switch) Root() *conf.Node { return s.root }

// Open is the session that is open, nil where none is. Called with the turn
// held.
func (s *Switch) Open() *session.Session { return s.sess }

// Reread reads the configuration and publishes it. Called with the turn
// held.
func (s *Switch) Reread(ctx context.Context) (*gnmi.Snapshot, error) {
	started := time.Now()
	snap, unparsed, err := s.fetch(ctx, started)
	if err != nil {
		return nil, err
	}
	s.publish(snap, unparsed, started)
	return snap, nil
}

// fetch reads the configuration, a read that started at started, and
// returns it with the number of its lines the grammar has no command for.
// A session that fails is replaced once. A failure withdraws the cached
// configuration when it is stale or older than MaxAge. Called with turn
// held.
func (s *Switch) fetch(ctx context.Context, started time.Time) (*gnmi.Snapshot, []string, error) {
	// The state a read publishes tells the secrets written from the others.
	s.loadWritten(ctx)
	text, err := s.running(ctx)
	if err != nil {
		s.mu.Lock()
		withdraw := s.snap != nil && (!s.staleAt.IsZero() || time.Since(s.snap.Time) > s.opts.MaxAge)
		s.mu.Unlock()
		if withdraw {
			s.log.Warn("configuration withdrawn: the switch cannot be read", "error", err)
			s.publish(nil, nil, started)
		}
		return nil, nil, err
	}
	tree, unparsed := conf.Parse(s.root, text)
	for _, u := range unparsed {
		key := u.Mode + "\x00" + strings.TrimSpace(u.Text)
		if !s.seen[key] {
			s.seen[key] = true
			s.log.Warn("configuration line without a command in the grammar; it is not served and changes leave it alone",
				"mode", u.Mode, "line", strings.TrimSpace(u.Text))
		}
	}
	return &gnmi.Snapshot{Tree: tree, Time: time.Now()}, unparsedLines(unparsed), nil
}

// unparsedLines are the lines of unparsed, each with its mode, in order: a
// set that compares the lines of two configurations the grammar has no
// command for.
func unparsedLines(unparsed []conf.Unparsed) []string {
	out := make([]string, len(unparsed))
	for i, u := range unparsed {
		out[i] = u.Mode + "\x00" + strings.TrimSpace(u.Text)
	}
	slices.Sort(out)
	return out
}

// running is the text of the running configuration.
func (s *Switch) running(ctx context.Context) (string, error) {
	fresh := s.sess == nil
	sess, err := s.Session(ctx)
	if err != nil {
		return "", err
	}
	text, err := s.whole(ctx, sess, sess.RunningConfig)
	if err == nil || fresh || ctx.Err() != nil {
		if err != nil {
			s.Drop()
		}
		return text, err
	}
	s.LogOf(ctx).Info("session failed; dialling again", "error", err)
	s.Drop()
	if sess, err = s.Session(ctx); err != nil {
		return "", err
	}
	if text, err = s.whole(ctx, sess, sess.RunningConfig); err != nil {
		s.Drop()
	}
	return text, err
}

// whole is the configuration that printed reads, behind the lines of what
// the switch keeps beside it (Options.Beside).
func (s *Switch) whole(ctx context.Context, sess *session.Session, printed func(context.Context) (string, error)) (string, error) {
	text, err := printed(ctx)
	if err != nil || s.opts.Beside == nil {
		return text, err
	}
	beside, err := s.opts.Beside(ctx, sess)
	if err != nil {
		return "", fmt.Errorf("what the switch keeps beside its configuration: %w", err)
	}
	return beside + text, nil
}

// Session returns the session, dialling one if there is none. Called with
// the turn held.
func (s *Switch) Session(ctx context.Context) (*session.Session, error) {
	if s.sess != nil {
		return s.sess, nil
	}
	rw, err := s.opts.Dial(ctx)
	if err != nil {
		return nil, fmt.Errorf("dial: %w", err)
	}
	sess, err := session.New(ctx, rw, s.opts.Session)
	if err != nil {
		return nil, err
	}
	s.LogOf(ctx).Info("session open")
	s.sess = sess
	s.up.Store(true)
	s.connects.Add(1)
	if err := s.readBoot(ctx); err != nil {
		s.Drop()
		return nil, err
	}
	return sess, nil
}

// Drop closes the session. Called with the turn held.
func (s *Switch) Drop() {
	if s.sess != nil {
		s.sess.Close()
		s.sess = nil
		s.up.Store(false)
	}
}

// publish replaces the configuration served; nil withdraws it. A snapshot
// whose read started after the switch was last said to have changed ends
// the stale state.
func (s *Switch) publish(snap *gnmi.Snapshot, unparsed []string, started time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.publishLocked(snap, unparsed, started)
}

// publishLocked is publish with mu held. The state tree, told from the
// snapshot, is published with the snapshot's time.
func (s *Switch) publishLocked(snap *gnmi.Snapshot, unparsed []string, started time.Time) {
	s.snap = snap
	if snap != nil {
		s.unparsed = unparsed
		if s.staleAt.Before(started) {
			s.staleAt, s.staleSince = time.Time{}, time.Time{}
		}
	}
	close(s.changed)
	s.changed = make(chan struct{})
	at := time.Now()
	if snap != nil {
		at = snap.Time
	}
	s.updateStateAt(at)
}
