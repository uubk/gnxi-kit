// Package transcript records the bytes exchanged with a switch, with their
// timing, as text that diffs well, and plays recordings back.
//
// A transcript is a file of lines. The first is the format header; then
// each line is an event: "<" for bytes the switch sent, ">" for bytes sent
// to it, then the seconds since the stream opened and the bytes as a Go
// string literal. Lines starting with "#" are notes. What the switch sends
// is cut into one event per line; what is sent to it is one event per
// write. A secret the stream is told of stands as Mask wherever it occurs.
package transcript

import (
	"bufio"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

const header = "cli-transcript 1"

// openedNote starts the note that says when the stream opened.
const openedNote = "opened"

// Mask stands for a secret in a transcript.
const Mask = "<<secret>>"

// Directions of an event.
const (
	FromSwitch = '<'
	ToSwitch   = '>'
	noteMark   = '#'
)

// Event is one line of a transcript.
type Event struct {
	// Dir is FromSwitch or ToSwitch.
	Dir  byte
	At   time.Duration
	Data string
	// Line is the line of the file that holds the event.
	Line int
}

func (e Event) String() string {
	return fmt.Sprintf("%c %.6f %s", e.Dir, e.At.Seconds(), strconv.Quote(e.Data))
}

// Read reads the events of a transcript file.
func Read(file string) ([]Event, error) {
	rec, err := Load(file)
	return rec.Events, err
}

// Recording is a transcript file read.
type Recording struct {
	Name string
	// Opened is when the stream opened, zero if the file does not say.
	Opened time.Time
	Events []Event
}

// Load reads a transcript file.
func Load(file string) (Recording, error) {
	rec := Recording{Name: filepath.Base(file)}
	f, err := os.Open(file)
	if err != nil {
		return rec, err
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64*1024), 16*1024*1024)
	n := 0
	for sc.Scan() {
		n++
		line := sc.Text()
		switch {
		case n == 1:
			if line != header {
				return rec, fmt.Errorf("%s: not a transcript: %q", file, line)
			}
		case line == "":
		case line[0] == noteMark:
			if at, ok := strings.CutPrefix(line, fmt.Sprintf("%c %s ", noteMark, openedNote)); ok && rec.Opened.IsZero() {
				rec.Opened, _ = time.Parse(time.RFC3339Nano, at)
			}
		default:
			e, err := parseEvent(line)
			if err != nil {
				return rec, fmt.Errorf("%s:%d: %w", file, n, err)
			}
			e.Line = n
			rec.Events = append(rec.Events, e)
		}
	}
	if err := sc.Err(); err != nil {
		return rec, fmt.Errorf("%s: %w", file, err)
	}
	if n == 0 {
		return rec, fmt.Errorf("%s: empty", file)
	}
	return rec, nil
}

func parseEvent(line string) (Event, error) {
	fields := strings.SplitN(line, " ", 3)
	if len(fields) != 3 || len(fields[0]) != 1 || (fields[0][0] != FromSwitch && fields[0][0] != ToSwitch) {
		return Event{}, errors.New("not an event")
	}
	secs, err := strconv.ParseFloat(fields[1], 64)
	if err != nil {
		return Event{}, fmt.Errorf("time: %w", err)
	}
	data, err := strconv.Unquote(fields[2])
	if err != nil {
		return Event{}, fmt.Errorf("data: %w", err)
	}
	return Event{Dir: fields[0][0], At: time.Duration(secs * float64(time.Second)), Data: data}, nil
}
