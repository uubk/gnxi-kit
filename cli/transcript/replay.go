package transcript

import (
	"fmt"
	"io"
	"regexp"
	"strconv"
	"strings"
	"sync"
)

// Mismatch is a write that does not follow a recording.
type Mismatch struct {
	// At is where the recording stands, as "file:line".
	At   string
	Want string
	Got  string
}

func (m *Mismatch) Error() string {
	return fmt.Sprintf("replay %s: want %s, got %s", m.At, strconv.Quote(m.Want), strconv.Quote(m.Got))
}

// Replay is a stream that plays the switch's side of a recording: it sends
// what the switch sent up to the first write, then for each write that
// matches the recorded one what the switch sent after it. A masked secret
// in a recorded write matches any text of one line, which then stands for
// the mask in what the switch sends after it. A write that does not match
// fails with a *Mismatch, as does every write after it. The switch is quiet
// (Quiet) once what it sent before the next write has been read: a session
// that waits for silence plays the recording the same way however long
// the recorded switch took.
type Replay struct {
	name   string
	events []Event

	mu     sync.Mutex
	ready  *sync.Cond
	next   int
	out    []byte
	secret string
	closed bool
	err    error
	// reading tells that a Read waits for output; quiet is closed while
	// it does and the recording holds none before the next write.
	reading bool
	quiet   chan struct{}
	silent  bool
}

// NewReplay plays events, read from the transcript file name.
func NewReplay(name string, events []Event) *Replay {
	r := &Replay{name: name, events: events, quiet: make(chan struct{})}
	r.ready = sync.NewCond(&r.mu)
	r.release()
	return r
}

// Open plays the recording in a transcript file.
func Open(file string) (*Replay, error) {
	events, err := Read(file)
	if err != nil {
		return nil, err
	}
	return NewReplay(file, events), nil
}

// release queues what the switch sent before the next write.
func (r *Replay) release() {
	for r.next < len(r.events) && r.events[r.next].Dir == FromSwitch {
		r.out = append(r.out, strings.ReplaceAll(r.events[r.next].Data, Mask, r.secret)...)
		r.next++
	}
	r.update()
	r.ready.Broadcast()
}

func (r *Replay) Read(p []byte) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for len(r.out) == 0 && !r.closed {
		r.reading = true
		r.update()
		r.ready.Wait()
	}
	r.reading = false
	r.update()
	if len(r.out) == 0 {
		return 0, io.EOF
	}
	n := copy(p, r.out)
	r.out = r.out[n:]
	return n, nil
}

func (r *Replay) Write(p []byte) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	switch {
	case r.closed:
		return 0, io.ErrClosedPipe
	case r.err != nil:
		return 0, r.err
	case r.next >= len(r.events):
		r.err = &Mismatch{At: fmt.Sprintf("%s:end", r.name), Want: "", Got: string(p)}
		return 0, r.err
	}
	e := r.events[r.next]
	secret, ok := matchMasked(e.Data, string(p))
	if !ok {
		r.err = &Mismatch{At: fmt.Sprintf("%s:%d", r.name, e.Line), Want: e.Data, Got: string(p)}
		return 0, r.err
	}
	if secret != "" {
		r.secret = secret
	}
	r.next++
	r.release()
	return len(p), nil
}

// Quiet returns a channel that is closed once everything the recorded
// switch sent before the next write has been read.
func (r *Replay) Quiet() <-chan struct{} {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.quiet
}

// update makes quiet tell whether a Read waits for output that comes only
// after a write.
func (r *Replay) update() {
	silent := r.reading && len(r.out) == 0 && !r.closed
	switch {
	case silent && !r.silent:
		close(r.quiet)
	case !silent && r.silent:
		r.quiet = make(chan struct{})
	}
	r.silent = silent
}

// matchMasked matches got against want, in which Mask stands for any text
// of one line, and returns what the last mask stands for.
func matchMasked(want, got string) (string, bool) {
	if !strings.Contains(want, Mask) {
		return "", want == got
	}
	parts := strings.Split(want, Mask)
	for i, p := range parts {
		parts[i] = regexp.QuoteMeta(p)
	}
	m := regexp.MustCompile("^" + strings.Join(parts, `([^\r\n]*)`) + "$").FindStringSubmatch(got)
	if m == nil {
		return "", false
	}
	return m[len(m)-1], true
}

// Done reports whether every recorded write has been made.
func (r *Replay) Done() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, e := range r.events[r.next:] {
		if e.Dir == ToSwitch {
			return false
		}
	}
	return true
}

// Err is the first mismatch, nil if none.
func (r *Replay) Err() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.err
}

func (r *Replay) Close() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.closed = true
	r.update()
	r.ready.Broadcast()
	return nil
}
