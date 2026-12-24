package transcript

import (
	"io"
	"path/filepath"
	"testing"
)

type nowhere struct{}

func (nowhere) Read([]byte) (int, error)    { return 0, io.EOF }
func (nowhere) Write(p []byte) (int, error) { return len(p), nil }
func (nowhere) Close() error                { return nil }

// Two recordings open as far apart, by what their files say, as the clock
// of their events has it: the wall clock, which runs at another rate, has
// no part in it.
func TestRecordingsShareAClock(t *testing.T) {
	dir := t.TempDir()
	var recs [8]*Recorder
	for i := range recs {
		r, err := Record(nowhere{}, filepath.Join(dir, string(rune('a'+i))+".transcript"))
		if err != nil {
			t.Fatal(err)
		}
		defer r.Close()
		recs[i] = r
	}
	first, err := Load(recs[0].Path())
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range recs[1:] {
		rec, err := Load(r.Path())
		if err != nil {
			t.Fatal(err)
		}
		if got, want := rec.Opened.Sub(first.Opened), r.start.Sub(recs[0].start); got != want {
			t.Errorf("%s opened %v after the first by its file, %v by the clock of its events", r.name, got, want)
		}
	}
}
