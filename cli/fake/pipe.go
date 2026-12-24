// Package fake is what the fake switches of tests share: an SSH server that
// runs a CLI on its shells and commands on its exec requests, and an
// in-memory connection that knows when its switch is silent.
package fake

import (
	"io"
	"slices"
	"sync"
)

// pipe is an in-memory connection between a client and a switch. A write
// does not wait for the reader, and a read returns at most one write, so
// output written in pieces reaches the reader in those pieces. The pipe
// knows when the switch waits for input and the client has read all it
// sent: then the switch stays silent until it is typed to (Quiet).
type pipe struct {
	mu   sync.Mutex
	cond *sync.Cond
	// queue holds the writes not yet read, by the end that reads them.
	queue [2][][]byte
	// waiting tells which end blocks in Read on an empty queue.
	waiting [2]bool
	closed  bool
	// quiet is closed while both ends wait; silent tells that it is.
	quiet  chan struct{}
	silent bool
}

// The ends of a pipe.
const (
	clientEnd = iota
	switchEnd
)

// End is one end of a Pipe.
type End struct {
	p    *pipe
	side int
}

// Pipe returns the two ends of an in-memory connection, that of the client
// and that of the switch. A write does not wait for the reader, and a read
// returns at most one write.
func Pipe() (client, server *End) {
	p := &pipe{quiet: make(chan struct{})}
	p.cond = sync.NewCond(&p.mu)
	return &End{p, clientEnd}, &End{p, switchEnd}
}

// Read returns the next write of the other end, or as much of it as fits.
// After Close it returns what is left, then io.EOF.
func (e *End) Read(b []byte) (int, error) {
	p := e.p
	p.mu.Lock()
	defer p.mu.Unlock()
	for len(p.queue[e.side]) == 0 && !p.closed {
		p.waiting[e.side] = true
		p.update()
		p.cond.Wait()
	}
	p.waiting[e.side] = false
	q := p.queue[e.side]
	if len(q) == 0 {
		return 0, io.EOF
	}
	n := copy(b, q[0])
	if n == len(q[0]) {
		p.queue[e.side] = q[1:]
	} else {
		q[0] = q[0][n:]
	}
	return n, nil
}

func (e *End) Write(b []byte) (int, error) {
	p := e.p
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return 0, io.ErrClosedPipe
	}
	if len(b) == 0 {
		return 0, nil
	}
	other := 1 - e.side
	p.queue[other] = append(p.queue[other], slices.Clone(b))
	p.waiting[other] = false
	p.update()
	p.cond.Broadcast()
	return len(b), nil
}

// Close closes both ends.
func (e *End) Close() error {
	p := e.p
	p.mu.Lock()
	defer p.mu.Unlock()
	p.closed = true
	p.update()
	p.cond.Broadcast()
	return nil
}

// Quiet returns a channel that is closed once the switch waits for input
// and the client waits for output: the switch sends nothing more until the
// client writes. A closed pipe is not quiet; its reads end.
func (e *End) Quiet() <-chan struct{} {
	e.p.mu.Lock()
	defer e.p.mu.Unlock()
	return e.p.quiet
}

// update makes quiet tell whether both ends wait.
func (p *pipe) update() {
	silent := p.waiting[clientEnd] && p.waiting[switchEnd] && !p.closed
	switch {
	case silent && !p.silent:
		close(p.quiet)
	case !silent && p.silent:
		p.quiet = make(chan struct{})
	}
	p.silent = silent
}
