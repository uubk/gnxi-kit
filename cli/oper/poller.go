package oper

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"reflect"
	"runtime/debug"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/uubk/gnxi-kit/v2/cli/conf"
	"github.com/uubk/gnxi-kit/v2/cli/gnmi"
)

const (
	// withdrawAfter is how many intervals data is served after the poll
	// that read it, while later polls fail.
	withdrawAfter = 3
	// unsupportedEvery is the time between two polls of an area the switch
	// has no command for: its image changes with a reload only.
	unsupportedEvery = time.Hour
)

// Poller keeps one area current. It is a gnmi.Source, and the Shower of its
// area.
type Poller struct {
	area    Area
	q       Shower
	replies Replies
	every   time.Duration
	log     *slog.Logger
	now     func() time.Time

	mu      sync.Mutex
	snap    *gnmi.Snapshot
	changed chan struct{}
	stats   Stats
	// poke makes Run poll without waiting.
	poke chan struct{}

	// Owned by Run.
	prev conf.Tree
	// failure, skipped and lacking are what was logged last, absent tells
	// that the area was logged as not served, so that each is logged once.
	failure, skipped, lacking string
	absent                    error
	// unknown are the commands the switch does not know, with what it
	// answered and when.
	unknown map[string]unknownCommand
}

// unknownCommand is the answer of the switch to a command it does not
// know.
type unknownCommand struct {
	answer string
	at     time.Time
}

// NewPoller returns a poller that reads the area every interval, or every
// a.Every when interval is zero. replies tells a command the switch does
// not know by its answer, and now gives the time of a snapshot.
func NewPoller(a Area, q Shower, replies Replies, interval time.Duration, log *slog.Logger, now func() time.Time) *Poller {
	if interval <= 0 {
		interval = a.Every
	}
	return &Poller{area: a, q: q, replies: replies, every: interval, log: log.With("area", a.Name), now: now, changed: make(chan struct{}),
		poke: make(chan struct{}, 1), unknown: map[string]unknownCommand{}}
}

// Show runs a show command for the area. A command the switch answered as
// one it does not know is not asked again for unsupportedEvery: what an
// image knows changes with a reload only.
func (p *Poller) Show(ctx context.Context, command string) (string, error) {
	if u, ok := p.unknown[command]; ok {
		if p.now().Sub(u.at) < unsupportedEvery {
			return u.answer, nil
		}
		delete(p.unknown, command)
	}
	text, err := p.q.Show(ctx, command)
	if err == nil && p.replies.unknown(command, text) {
		p.unknown[command] = unknownCommand{answer: text, at: p.now()}
	}
	return text, err
}

// reportLacking logs the commands of a served area that the switch does
// not know, when they are not those of the poll before.
func (p *Poller) reportLacking() {
	commands := slices.Sorted(maps.Keys(p.unknown))
	text := strings.Join(commands, "; ")
	if text == p.lacking {
		return
	}
	p.lacking = text
	if text != "" {
		p.log.Info("the switch does not know commands of the area; what they tell is left out", "commands", text)
	}
}

// Current returns the state, nil while none is loaded or it is withdrawn,
// and a channel that is closed at the next publish.
func (p *Poller) Current() (*gnmi.Snapshot, <-chan struct{}) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.snap, p.changed
}

func (p *Poller) publish(snap *gnmi.Snapshot) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.snap = snap
	close(p.changed)
	p.changed = make(chan struct{})
}

// Run polls the switch until ctx ends.
func (p *Poller) Run(ctx context.Context) {
	for {
		wait := p.poll(ctx)
		timer := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		case <-p.poke:
			timer.Stop()
		}
	}
}

// Poke makes Run read the area now: the switch is known to be in another
// state than the one served.
func (p *Poller) Poke() {
	select {
	case p.poke <- struct{}{}:
	default:
	}
}

// poll reads the area once, publishes what it holds and returns the time to
// the next poll. An area the switch does not run or has no command for is
// served empty; any other failure keeps the data for a while.
func (p *Poller) poll(ctx context.Context) time.Duration {
	started := time.Now()
	tree, skipped, err := p.read(ctx)
	p.count(time.Since(started), skipped, err)
	wait := p.every
	switch {
	case err == nil:
		p.absent = nil
		p.reportSkipped(skipped)
		p.reportLacking()
	case errors.Is(err, ErrUnsupported), errors.Is(err, ErrUnconfigured):
		tree = conf.Tree{}
		kind := ErrUnconfigured
		if errors.Is(err, ErrUnsupported) {
			kind, wait = ErrUnsupported, max(p.every, unsupportedEvery)
		}
		if p.absent != kind {
			p.absent = kind
			p.log.Info("the area is not served: "+kind.Error(), "answer", firstLine(err))
		}
	default:
		if ctx.Err() == nil {
			p.failed(err)
		}
		// A read that failed is tried again once the session may be
		// opened anew, not after the area's interval.
		return min(wait, redialAfter)
	}
	if p.failure != "" {
		p.failure = ""
		p.log.Info("the state is read again")
	}
	p.prev = tree
	// A tree that is what the one before was keeps its snapshot, so that
	// subscribers on change are not woken for nothing; its time moves on.
	if snap, _ := p.Current(); snap != nil && reflect.DeepEqual(snap.Tree, tree) {
		tree = snap.Tree
	}
	p.publish(&gnmi.Snapshot{Tree: tree, Time: p.now()})
	return wait
}

// read reads the area. A panic, as of a parser on output it does not
// expect, is a failed read whose stack is logged, so that the other areas
// and switches stay served.
func (p *Poller) read(ctx context.Context) (tree conf.Tree, skipped []string, err error) {
	defer func() {
		if v := recover(); v != nil {
			p.log.Error("panic reading the area", "panic", v, "stack", string(debug.Stack()))
			err = fmt.Errorf("reading the area: panic: %v", v)
		}
	}()
	return p.area.Read(ctx, p, p.prev)
}

func firstLine(err error) string {
	cause, _, _ := strings.Cut(err.Error(), "\n")
	return cause
}

// failed logs a new cause once, and withdraws data that is too old.
func (p *Poller) failed(err error) {
	cause := firstLine(err)
	if errors.Is(err, context.DeadlineExceeded) {
		cause = fmt.Sprintf("no answer in time: %s", cause)
	}
	if cause != p.failure {
		p.failure = cause
		p.log.Warn("cannot read the state", "cause", cause)
	}
	if snap, _ := p.Current(); snap != nil && p.now().Sub(snap.Time) > withdrawAfter*p.every {
		p.log.Warn("the state is withdrawn: the switch may be in another one by now")
		p.prev = nil
		p.publish(nil)
	}
}

// reportSkipped logs what was left out when it is not what was left out at
// the poll before.
func (p *Poller) reportSkipped(skipped []string) {
	skipped = slices.Clone(skipped)
	slices.Sort(skipped)
	text := strings.Join(slices.Compact(skipped), "; ")
	if text == p.skipped {
		return
	}
	p.skipped = text
	if text != "" {
		p.log.Warn("output of the switch does not fit the model and is left out", "what", text)
	}
}
