package oper

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"sync/atomic"
	"time"

	"github.com/uubk/gnxi-kit/v2/cli/session"
)

// redialAfter is the least time between two attempts to open the session.
const redialAfter = 30 * time.Second

// Conn is a CLI session of its own for show commands, opened when the first
// is asked and again after it is lost. It is a Shower for several pollers,
// which take turns.
type Conn struct {
	dial  func(ctx context.Context) (io.ReadWriteCloser, error)
	opts  session.Options
	log   *slog.Logger
	now   func() time.Time
	probe chan struct{}

	// turn holds a token while no command runs.
	turn chan struct{}
	// The rest is owned by who holds the token.
	s *session.Session
	// failed is why the session could not be opened last, at the time tried.
	failed error
	tried  time.Time
	// stale tells that the session is to be opened anew before its next
	// command.
	stale atomic.Bool

	stats connStats
}

// NewConn returns a Conn that opens its sessions with dial and opts, whose
// Timeout bounds one show command.
func NewConn(dial func(ctx context.Context) (io.ReadWriteCloser, error), opts session.Options, log *slog.Logger, now func() time.Time) *Conn {
	c := &Conn{dial: dial, opts: opts, log: log, now: now, turn: make(chan struct{}, 1), probe: make(chan struct{}, 1)}
	c.turn <- struct{}{}
	return c
}

// Probe holds a separate session only until the command or Ctrl-C ends.
func (c *Conn) Probe(ctx context.Context, command string, timeout time.Duration) (string, error) {
	select {
	case c.probe <- struct{}{}:
		defer func() { <-c.probe }()
	case <-ctx.Done():
		return "", ctx.Err()
	}
	s, err := c.login(ctx, nil)
	if err != nil {
		return "", fmt.Errorf("session for probe: %w", err)
	}
	defer s.Close()
	return s.Probe(ctx, command, timeout)
}

// Show runs a show command. After a failure the session is closed, and the
// next call opens another one.
func (c *Conn) Show(ctx context.Context, command string) (string, error) {
	select {
	case <-c.turn:
	case <-ctx.Done():
		return "", ctx.Err()
	}
	defer func() { c.turn <- struct{}{} }()
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if c.stale.Swap(false) {
		// The switch is back: a session it refused before says nothing.
		c.failed = nil
		if c.s != nil {
			c.s.Close()
			c.s = nil
			c.stats.up.Store(false)
		}
	}
	if c.s == nil {
		if err := c.open(ctx); err != nil {
			return "", err
		}
	}
	text, err := c.s.Show(ctx, command)
	if err != nil {
		c.s.Close()
		c.s = nil
		c.stats.up.Store(false)
		if ctx.Err() == nil {
			c.log.Warn("the session for state is lost; the next read opens another one", "error", err)
		}
		return "", err
	}
	return text, nil
}

// Reopen makes the next command open a new session, also within
// redialAfter of one that failed: the switch restarted, and the session
// there is one of before. It waits for nothing.
func (c *Conn) Reopen() { c.stale.Store(true) }

func (c *Conn) login(ctx context.Context, typed func()) (*session.Session, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	rw, err := c.dial(ctx)
	if err != nil {
		return nil, err
	}
	opts := c.opts
	opts.OnTyped = typed
	return session.New(ctx, rw, opts)
}

// open opens the session, at most once every redialAfter.
func (c *Conn) open(ctx context.Context) error {
	if c.failed != nil && c.now().Sub(c.tried) < redialAfter {
		return c.failed
	}
	c.tried = c.now()
	s, err := c.login(ctx, func() { c.stats.typed.Add(1) })
	if err != nil {
		err = fmt.Errorf("session for state: %w", err)
		// A caller abandoning a read says nothing about reachability.
		c.failed = nil
		if ctx.Err() == nil {
			c.failed = err
		}
		return err
	}
	c.s = s
	c.failed = nil
	c.stats.up.Store(true)
	c.stats.connects.Add(1)
	c.log.Info("session for state opened")
	return nil
}

// Close closes the session. No Show may run.
func (c *Conn) Close() {
	<-c.turn
	defer func() { c.turn <- struct{}{} }()
	if c.s != nil {
		c.s.Close()
		c.s = nil
		c.stats.up.Store(false)
	}
}
