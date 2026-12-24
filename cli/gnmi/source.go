package gnmi

import (
	"context"
	"log/slog"
	"os"
	"sync"
	"time"

	"github.com/uubk/gnxi-kit/v2/cli/conf"
)

// Snapshot is one configuration of the switch. Its Tree is never changed
// once published; a new configuration is a new Snapshot.
type Snapshot struct {
	Tree conf.Tree
	// Time is when the configuration was read from the switch.
	Time time.Time
}

// Source holds the configuration the server serves.
type Source interface {
	// Current returns the configuration, nil while none is loaded, and a
	// channel that is closed when it is replaced.
	Current() (*Snapshot, <-chan struct{})
}

// FileSource is a Source that reads configuration text, as the switch
// prints it, from a file, and reads it again when the file's modification
// time or size changes.
type FileSource struct {
	root     *conf.Node
	path     string
	interval time.Duration
	log      *slog.Logger

	mu      sync.Mutex
	snap    *Snapshot
	changed chan struct{}
	// reachable tells whether the last read worked, since when that last
	// changed, lastRead when the configuration served was read, readError
	// why it failed, and readFailures counts failures.
	reachable    bool
	since        time.Time
	lastRead     time.Time
	readError    string
	readFailures uint64

	// Owned by Run.
	seen    os.FileInfo
	lastErr string
}

// FileStats is how the reads of a FileSource stand.
type FileStats struct {
	Reachable    bool
	Since        time.Time
	LastRead     time.Time
	Error        string
	ReadFailures uint64
}

// NewFileSource returns a source for the file at path, parsed with the
// grammar below root and checked every interval once Run is called.
func NewFileSource(root *conf.Node, path string, interval time.Duration, log *slog.Logger) *FileSource {
	return &FileSource{root: root, path: path, interval: interval, log: log, changed: make(chan struct{})}
}

func (f *FileSource) Current() (*Snapshot, <-chan struct{}) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.snap, f.changed
}

// Stats returns how the reads stand. It reads no file.
func (f *FileSource) Stats() FileStats {
	f.mu.Lock()
	defer f.mu.Unlock()
	return FileStats{Reachable: f.reachable, Since: f.since, LastRead: f.lastRead, Error: f.readError, ReadFailures: f.readFailures}
}

// Run reads the file now and whenever it changes, until ctx is done. A file
// that cannot be read keeps the last configuration in place.
func (f *FileSource) Run(ctx context.Context) {
	tick := time.NewTicker(f.interval)
	defer tick.Stop()
	for {
		f.poll()
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

func (f *FileSource) poll() {
	info, err := os.Stat(f.path)
	if err == nil && f.seen != nil && info.ModTime().Equal(f.seen.ModTime()) && info.Size() == f.seen.Size() {
		return
	}
	var text []byte
	if err == nil {
		text, err = os.ReadFile(f.path)
	}
	if err != nil {
		// A file being replaced fails for a moment; say so once.
		if err.Error() != f.lastErr {
			f.log.Warn("cannot read configuration", "file", f.path, "error", err)
			f.lastErr = err.Error()
		}
		f.record(err)
		return
	}
	f.seen, f.lastErr = info, ""
	tree, unparsed := conf.Parse(f.root, string(text))
	if len(unparsed) > 0 {
		f.log.Warn("configuration has lines without a command in the grammar; they are not served",
			"file", f.path, "lines", len(unparsed), "first", unparsed[0].Line)
	}
	f.log.Info("configuration loaded", "file", f.path, "modified", info.ModTime())
	f.publish(&Snapshot{Tree: tree, Time: info.ModTime()})
	f.record(nil)
}

func (f *FileSource) record(err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	reachable := err == nil
	now := time.Now()
	if f.since.IsZero() || f.reachable != reachable {
		f.since = now
	}
	if reachable {
		f.lastRead = now
	}
	f.reachable = reachable
	f.readError = ""
	if err != nil {
		f.readError = err.Error()
		f.readFailures++
	}
}

func (f *FileSource) publish(s *Snapshot) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.snap = s
	close(f.changed)
	f.changed = make(chan struct{})
}
