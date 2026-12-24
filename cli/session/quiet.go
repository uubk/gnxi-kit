package session

import (
	"context"
	"errors"
	"time"
)

// quieter is a stream that knows when the switch has said all it will say
// until it is typed to, as a fake switch in the same process, or a
// recording played back, does. Quiet returns a channel that is closed once
// the switch waits for input and all it sent has been read, or nil where
// the stream cannot tell.
type quieter interface{ Quiet() <-chan struct{} }

// ErrSilent is returned when the switch waits for input before it showed
// what the session waits for; only a stream that tells silence (quieter)
// shows it, where another one runs into Timeout.
var ErrSilent = errors.New("the switch waits for input without having answered")

// silence tells when the switch has gone silent: from the stream where it
// can tell, else once Settle has passed without output.
type silence struct {
	q      quieter
	settle time.Duration
	timer  *time.Timer
	// C is closed once the switch is silent; nil while disarmed.
	C <-chan struct{}
}

// silence starts watching for silence from now.
func (s *Session) silence() *silence {
	w := &silence{q: s.quiet, settle: s.opts.Settle}
	w.reset()
	return w
}

// exact reports whether the stream tells silence: then it is final, and
// the switch sends nothing more until it is typed to.
func (w *silence) exact() bool { return w.q != nil }

// reset watches from now on: output came, or a line was typed.
func (w *silence) reset() {
	if w.q != nil {
		w.C = w.q.Quiet()
		return
	}
	w.stop()
	c := make(chan struct{})
	w.C = c
	w.timer = time.AfterFunc(w.settle, func() { close(c) })
}

// disarm stops watching until the next reset.
func (w *silence) disarm() {
	w.stop()
	w.C = nil
}

func (w *silence) stop() {
	if w.timer != nil {
		w.timer.Stop()
	}
}

// bound bounds ctx by Timeout, unless the stream tells silence: then a
// switch that does not answer is known at once.
func (s *Session) bound(ctx context.Context) (context.Context, context.CancelFunc) {
	if s.quiet != nil {
		return context.WithCancel(ctx)
	}
	return context.WithTimeout(ctx, s.opts.Timeout)
}
