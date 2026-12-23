// Package syslog takes the syslog messages of switches over UDP, tells them
// apart by the address they come from, and reports those that tell of a
// change to a configuration.
package syslog

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/netip"
	"regexp"
	"sync"
	"sync/atomic"
)

// configChanged matches the texts FastIron 08.0.30 logs when a configuration
// changes: "running-config was changed from console" (security guide
// p.211, a log buffer line), "startup-config was changed" and
// "startup-config was changed by <user>" (admin guide p.95, p.292), and the
// trap texts "Running-config was changed from telnet." and "Startup-config
// was changed from console." (MIB reference p.717). How the switch frames
// them in a syslog datagram is unknown, so the text may stand anywhere.
var configChanged = regexp.MustCompile(`(?i)\b(?:running|startup)-config was changed\b`)

// maxDatagram is the largest datagram read whole.
const maxDatagram = 8192

// Listener reads syslog datagrams and hands each to the route of the
// switch that sent it. Datagrams from other addresses are dropped and
// counted.
type Listener struct {
	conn net.PacketConn
	log  *slog.Logger

	mu     sync.RWMutex
	routes map[netip.Addr]*Route

	dropped atomic.Int64
}

// Route is the messages of one switch: those from its addresses.
type Route struct {
	changed func()
	log     *slog.Logger

	taken, changes atomic.Int64
}

// New returns a Listener on conn without a route.
func New(conn net.PacketConn, log *slog.Logger) *Listener {
	return &Listener{conn: conn, log: log, routes: map[netip.Addr]*Route{}}
}

// Route takes the messages from senders, the addresses of one switch, and
// calls changed for each that tells of a configuration change; log is the
// log of that switch. An address sends for one switch only.
func (l *Listener) Route(senders []netip.Addr, changed func(), log *slog.Logger) (*Route, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	r := &Route{changed: changed, log: log}
	for _, a := range senders {
		if l.routes[a.Unmap()] != nil {
			return nil, fmt.Errorf("the syslog sender %v is that of another switch too", a.Unmap())
		}
	}
	for _, a := range senders {
		l.routes[a.Unmap()] = r
	}
	return r, nil
}

// Unroute frees the senders of r: their messages are dropped, until
// another route takes them.
func (l *Listener) Unroute(r *Route) {
	l.mu.Lock()
	defer l.mu.Unlock()
	for a, other := range l.routes {
		if other == r {
			delete(l.routes, a)
		}
	}
}

// Dropped counts the datagrams from addresses that no route takes.
func (l *Listener) Dropped() int64 { return l.dropped.Load() }

// Taken counts the datagrams of the route, and Changes those of them that
// told of a configuration change.
func (r *Route) Taken() int64 { return r.taken.Load() }

func (r *Route) Changes() int64 { return r.changes.Load() }

// Run reads datagrams until ctx is done or conn fails, and closes conn.
func (l *Listener) Run(ctx context.Context) {
	stop := context.AfterFunc(ctx, func() { l.conn.Close() })
	defer stop()
	defer l.conn.Close()
	buf := make([]byte, maxDatagram)
	for {
		n, addr, err := l.conn.ReadFrom(buf)
		if err != nil {
			if ctx.Err() == nil && !errors.Is(err, net.ErrClosed) {
				l.log.Warn("syslog listener stops", "error", err)
			}
			l.log.Info("syslog listener stopped", "dropped", l.Dropped())
			return
		}
		l.take(addr, buf[:n])
	}
}

func (l *Listener) take(addr net.Addr, msg []byte) {
	from := netip.Addr{}
	if u, ok := addr.(*net.UDPAddr); ok {
		from = u.AddrPort().Addr().Unmap()
	}
	l.mu.RLock()
	r := l.routes[from]
	l.mu.RUnlock()
	if r == nil {
		l.dropped.Add(1)
		l.log.Debug("syslog message from another sender dropped", "from", addr.String(), "dropped", l.Dropped())
		return
	}
	r.taken.Add(1)
	if configChanged.Match(msg) {
		r.changes.Add(1)
		r.log.Info("the switch reports a configuration change", "message", string(msg))
		r.changed()
	}
}
