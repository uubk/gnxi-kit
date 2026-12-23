package transcript

import (
	"io"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

// MaskedSecret stands for a masked secret when a recording is played to
// another switch: in what is sent, and in what the recording says comes
// back, so that an echo or a secret printed in clear matches.
const MaskedSecret = "masked-secret"

// Difference is a place where another switch answers otherwise than the
// recorded one did.
type Difference struct {
	// At is where the write stands in the recording, as "file:line"; the
	// greeting before the first write stands at line 1.
	At   string
	Sent string
	Want string
	Got  string
}

// stream is a recorded session played to another switch. What the switch
// sends is read at once into pending, so that the switch never waits on
// the comparison, and taken from there answer by answer.
type stream struct {
	rec Recording
	rw  io.ReadWriteCloser

	mu      sync.Mutex
	pending string
	ended   bool
	// more is signalled when pending grows or the stream ends.
	more chan struct{}
	// q tells when the switch waits for input; nil where the stream
	// cannot tell.
	q quieter
}

// Compare plays the writes of recorded sessions to another switch, in the
// order of their times, each session on a stream open gives it when its
// first write is due, and compares what comes back after each write with
// what the recording holds, carriage returns aside.
//
// A stream is compared as one text: where the recorded switch sent part of
// its output after a write that the other switch sends before it (a
// greeting that came after the first line typed), the answers match as
// long as the text does. No time decides an answer that matches: it is
// taken once it has come. One that differs is taken once it ends like the
// recorded one, or once the switch is silent: where the stream tells when
// the switch waits for input (Quiet), then; else once nothing has come for
// quiet. Compare closes the streams it opens.
func Compare(recs []Recording, open func() io.ReadWriteCloser, quiet time.Duration) ([]Difference, error) {
	type write struct {
		s, i int
		at   time.Time
	}
	var writes []write
	for s, rec := range recs {
		for i, e := range rec.Events {
			if e.Dir == ToSwitch {
				writes = append(writes, write{s, i, rec.Opened.Add(e.At)})
			}
		}
	}
	slices.SortStableFunc(writes, func(a, b write) int { return a.at.Compare(b.at) })
	streams := make([]*stream, len(recs))
	var readers sync.WaitGroup
	defer func() {
		for _, st := range streams {
			if st != nil {
				st.rw.Close()
			}
		}
		readers.Wait()
	}()
	var out []Difference
	// answer compares what comes on stream s with the events from i to the
	// next write.
	answer := func(s, i int, at, sent string) {
		st := streams[s]
		var want strings.Builder
		for ; i < len(st.rec.Events) && st.rec.Events[i].Dir == FromSwitch; i++ {
			want.WriteString(st.rec.Events[i].Data)
		}
		w := clean(unmask(want.String()))
		if got := st.take(w, quiet); got != w {
			out = append(out, Difference{At: at, Sent: sent, Want: w, Got: got})
		}
	}
	start := func(s int) {
		st := &stream{rec: recs[s], rw: open(), more: make(chan struct{}, 1)}
		if q, ok := st.rw.(quieter); ok && q.Quiet() != nil {
			st.q = q
		}
		streams[s] = st
		readers.Add(1)
		go func() {
			defer readers.Done()
			st.read()
		}()
		answer(s, 0, st.rec.Name+":1", "")
	}
	for _, w := range writes {
		if streams[w.s] == nil {
			start(w.s)
		}
		st, e := streams[w.s], recs[w.s].Events[w.i]
		if _, err := io.WriteString(st.rw, unmask(e.Data)); err != nil {
			return out, err
		}
		answer(w.s, w.i+1, st.rec.Name+":"+strconv.Itoa(e.Line), e.Data)
	}
	for s := range recs {
		if streams[s] == nil {
			start(s)
		}
	}
	return out, nil
}

// read moves what the switch sends into pending until the stream ends.
func (st *stream) read() {
	buf := make([]byte, 4096)
	for {
		n, err := st.rw.Read(buf)
		st.mu.Lock()
		st.pending += clean(string(buf[:n]))
		st.ended = err != nil
		st.mu.Unlock()
		select {
		case st.more <- struct{}{}:
		default:
		}
		if err != nil {
			return
		}
	}
}

// stall is how long an answer that matches the recording so far may stop
// before it counts as cut short. It bounds the wait for a switch that
// stops part-way; a switch that answers as recorded never meets it.
const stall = 10 * time.Second

// take takes the answer to a write from what has come: want, once what has
// come starts with it, leaving the rest for the next answer. What has come
// is waited for while it matches want so far; once it differs, it is taken
// whole when it ends with the last line of want, the stream ends, or the
// switch is silent. Where the stream tells when the switch waits for input,
// it is taken whole then, matching or not.
func (st *stream) take(want string, quiet time.Duration) string {
	end := want[strings.LastIndexByte(want, '\n')+1:]
	silent := false
	for {
		st.mu.Lock()
		got := st.pending
		matching := strings.HasPrefix(want, got)
		switch {
		case strings.HasPrefix(got, want):
			st.pending = got[len(want):]
			st.mu.Unlock()
			return want
		case silent || st.ended || (end != "" && !matching && strings.HasSuffix(got, end)):
			st.pending = ""
			st.mu.Unlock()
			return got
		}
		st.mu.Unlock()
		var quieted <-chan struct{}
		var timer <-chan time.Time
		switch {
		case st.q != nil:
			quieted = st.q.Quiet()
		case matching:
			timer = time.After(stall)
		default:
			timer = time.After(quiet)
		}
		select {
		case <-st.more:
		case <-quieted:
			silent = true
		case <-timer:
			silent = true
		}
	}
}

func clean(s string) string { return strings.ReplaceAll(s, "\r", "") }

func unmask(s string) string { return strings.ReplaceAll(s, Mask, MaskedSecret) }
