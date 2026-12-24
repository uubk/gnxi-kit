package oper

import (
	"errors"
	"sync/atomic"
	"time"
)

// Statuses of an area, as Stats names them.
const (
	// StatusUnread is an area without data: none is read yet, or what was
	// read is withdrawn.
	StatusUnread = "unread"
	// StatusServed is an area whose data is served.
	StatusServed = "served"
	// StatusUnconfigured is an area the switch does not run, served empty.
	StatusUnconfigured = "unconfigured"
	// StatusUnsupported is an area the switch has no command for, served
	// empty.
	StatusUnsupported = "unsupported"
)

// Statuses are the statuses of an area.
func Statuses() []string {
	return []string{StatusUnread, StatusServed, StatusUnconfigured, StatusUnsupported}
}

// Stats is what a Poller counts.
type Stats struct {
	// Reads counts the reads of the area, Failures those that failed.
	Reads, Failures int64
	// ReadTime is when the last read that did not fail ended, and Took how
	// long the last read took.
	ReadTime time.Time
	Took     time.Duration
	// Status is one of Statuses.
	Status string
	// Skipped is how many kinds of output the last read left out as not
	// fitting the model, at most MaxSkipped.
	Skipped int
}

// Stats returns the counts as they stand. It asks the switch nothing.
func (p *Poller) Stats() Stats {
	p.mu.Lock()
	defer p.mu.Unlock()
	st := p.stats
	if p.snap == nil {
		st.Status = StatusUnread
	}
	return st
}

// count counts a read that took took and ended with err, which left
// skipped out.
func (p *Poller) count(took time.Duration, skipped []string, err error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.stats.Reads++
	p.stats.Took = took
	switch {
	case err == nil:
		p.stats.Status, p.stats.Skipped = StatusServed, len(skipped)
	case errors.Is(err, ErrUnsupported):
		p.stats.Status, p.stats.Skipped = StatusUnsupported, 0
	case errors.Is(err, ErrUnconfigured):
		p.stats.Status, p.stats.Skipped = StatusUnconfigured, 0
	default:
		p.stats.Failures++
		return
	}
	p.stats.ReadTime = p.now()
}

// connStats is what a Conn counts.
type connStats struct {
	up              atomic.Bool
	connects, typed atomic.Int64
}

// ConnStats tells of the session of a Conn.
type ConnStats struct {
	// Up tells that the session is open.
	Up bool
	// Connects counts the sessions opened, Commands the lines typed in them.
	Connects, Commands int64
}

// Stats returns the counts as they stand. It asks the switch nothing.
func (c *Conn) Stats() ConnStats {
	return ConnStats{Up: c.stats.up.Load(), Connects: c.stats.connects.Load(), Commands: c.stats.typed.Load()}
}
