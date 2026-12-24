package transcript

import (
	"bufio"
	"bytes"
	"cmp"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Recorder is a stream that records what passes through it to a
// transcript file. It is told the secrets to mask through Secret, which a
// session calls before it types one.
type Recorder struct {
	rw   io.ReadWriteCloser
	file *os.File
	path string
	name string

	mu      sync.Mutex
	w       *bufio.Writer
	start   time.Time
	lines   int
	partial []byte
	at      time.Duration
	secrets []string
	err     error
}

// epoch is where the times of the recordings of a process start: a
// recording opens at the wall clock of epoch plus the time passed since, on
// the clock that also measures the times of its events, so that the events
// of two recordings compare as they happened. The wall clock runs at a rate
// of its own (measured 9 µs a second faster on macOS 27.2), which over a
// run puts the writes of a session opened later that much after those of
// one opened before.
var epoch = time.Now()

// Record records rw to a new transcript file. Closing the Recorder closes
// rw and the file.
func Record(rw io.ReadWriteCloser, file string) (*Recorder, error) {
	f, err := os.OpenFile(file, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return nil, fmt.Errorf("transcript: %w", err)
	}
	r := &Recorder{rw: rw, file: f, path: file, name: filepath.Base(file), w: bufio.NewWriter(f), start: time.Now()}
	r.put(header)
	opened := epoch.Round(0).Add(r.start.Sub(epoch))
	r.put(fmt.Sprintf("%c %s %s", noteMark, openedNote, opened.UTC().Format(time.RFC3339Nano)))
	if err := r.flush(); err != nil {
		f.Close()
		return nil, err
	}
	return r, nil
}

// Path is the transcript file.
func (r *Recorder) Path() string { return r.path }

// Secret makes the recorder write Mask for text from now on.
func (r *Recorder) Secret(text string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if text != "" && !slices.Contains(r.secrets, text) {
		r.secrets = append(r.secrets, text)
		// Longer secrets first, so that one inside another is masked whole.
		slices.SortFunc(r.secrets, func(a, b string) int { return cmp.Compare(len(b), len(a)) })
	}
}

// Note writes a note and returns where it stands, as "file:line".
func (r *Recorder) Note(text string) string {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.cut()
	for _, line := range strings.Split(r.mask(text), "\n") {
		r.put(fmt.Sprintf("%c %s", noteMark, line))
	}
	pos := r.position()
	_ = r.flush()
	return pos
}

// Position is where the next line of the transcript stands, as
// "file:line".
func (r *Recorder) Position() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.cut()
	return fmt.Sprintf("%s:%d", r.name, r.lines+1)
}

func (r *Recorder) position() string { return fmt.Sprintf("%s:%d", r.name, r.lines) }

// Err is the first error writing the transcript.
func (r *Recorder) Err() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.err
}

func (r *Recorder) Read(p []byte) (int, error) {
	n, err := r.rw.Read(p)
	if n > 0 {
		r.mu.Lock()
		r.received(p[:n])
		r.mu.Unlock()
	}
	return n, err
}

func (r *Recorder) Write(p []byte) (int, error) {
	r.mu.Lock()
	r.cut()
	r.event(ToSwitch, time.Since(r.start), string(p))
	_ = r.flush()
	r.mu.Unlock()
	return r.rw.Write(p)
}

// Quiet passes on the channel of a stream that tells when the switch waits
// for input; nil where the stream cannot tell.
func (r *Recorder) Quiet() <-chan struct{} {
	if q, ok := r.rw.(quieter); ok {
		return q.Quiet()
	}
	return nil
}

// quieter is a stream that tells when the switch waits for input and all
// it sent has been read.
type quieter interface{ Quiet() <-chan struct{} }

// Close ends the transcript and closes the stream.
func (r *Recorder) Close() error {
	err := r.rw.Close()
	r.mu.Lock()
	defer r.mu.Unlock()
	r.cut()
	r.put(fmt.Sprintf("%c closed after %.3f", noteMark, time.Since(r.start).Seconds()))
	ferr := r.flush()
	if cerr := r.file.Close(); ferr == nil {
		ferr = cerr
	}
	if err == nil && r.err == nil {
		err = ferr
	}
	return err
}

// received records data from the switch: each complete line at once, the
// rest when the next event comes.
func (r *Recorder) received(data []byte) {
	r.partial = append(r.partial, data...)
	r.at = time.Since(r.start)
	for {
		i := bytes.IndexByte(r.partial, '\n')
		if i < 0 {
			break
		}
		r.event(FromSwitch, r.at, string(r.partial[:i+1]))
		r.partial = r.partial[i+1:]
	}
	_ = r.flush()
}

// cut records the part of a line received so far.
func (r *Recorder) cut() {
	if len(r.partial) > 0 {
		r.event(FromSwitch, r.at, string(r.partial))
		r.partial = nil
	}
}

func (r *Recorder) event(dir byte, at time.Duration, data string) {
	r.put(Event{Dir: dir, At: at, Data: r.mask(data)}.String())
}

func (r *Recorder) mask(text string) string {
	for _, s := range r.secrets {
		text = strings.ReplaceAll(text, s, Mask)
	}
	return text
}

func (r *Recorder) put(line string) {
	if r.err != nil {
		return
	}
	r.lines++
	if _, err := r.w.WriteString(line + "\n"); err != nil {
		r.err = err
	}
}

func (r *Recorder) flush() error {
	if r.err == nil {
		r.err = r.w.Flush()
	}
	return r.err
}

// Dir numbers the transcripts of one directory: each stream recorded gets
// the next free number.
type Dir struct {
	path string
	mu   sync.Mutex
	next int
}

// Suffix ends the name of every transcript file.
const Suffix = ".transcript"

// OpenDir makes path if needed and numbers new transcripts after those it
// holds.
func OpenDir(path string) (*Dir, error) {
	if err := os.MkdirAll(path, 0o700); err != nil {
		return nil, fmt.Errorf("transcripts: %w", err)
	}
	files, err := Files(path)
	if err != nil {
		return nil, err
	}
	d := &Dir{path: path, next: 1}
	for _, f := range files {
		if n, err := strconv.Atoi(strings.TrimSuffix(filepath.Base(f), Suffix)); err == nil && n >= d.next {
			d.next = n + 1
		}
	}
	return d, nil
}

// Record records rw to the next transcript of the directory.
func (d *Dir) Record(rw io.ReadWriteCloser) (*Recorder, error) {
	d.mu.Lock()
	n := d.next
	d.next++
	d.mu.Unlock()
	return Record(rw, filepath.Join(d.path, fmt.Sprintf("%03d%s", n, Suffix)))
}

// Files lists the transcripts of a directory in the order they were made.
func Files(dir string) ([]string, error) {
	files, err := filepath.Glob(filepath.Join(dir, "*"+Suffix))
	if err != nil {
		return nil, err
	}
	slices.Sort(files)
	return files, nil
}
