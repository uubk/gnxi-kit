package gnmitest

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/uubk/gnxi-kit/v2/schema"
	data "github.com/uubk/gnxi-kit/v2/tree"
)

// Source is a source of a gNMI server over a tree in memory.
type Source struct {
	data.Published
}

// NewSource serves tree as read at the time at; without a tree it has no
// data until a publish.
func NewSource(tree *data.Node, at time.Time) *Source {
	s := &Source{}
	if tree != nil {
		s.Published.Publish(&data.Snapshot{Tree: tree, Time: at})
	}
	return s
}

// Publish replaces the data.
func (s *Source) Publish(tree *data.Node, at time.Time) {
	s.Published.Publish(&data.Snapshot{Tree: tree, Time: at})
}

// Withdraw leaves the source without data.
func (s *Source) Withdraw() { s.Published.Publish(nil) }

// Writer is a Source that takes changes.
type Writer struct {
	*Source
	// turn serialises changes.
	turn sync.Mutex
}

func NewWriter(tree *data.Node, at time.Time) *Writer {
	return &Writer{Source: NewSource(tree, at)}
}

func (w *Writer) Change(_ context.Context, edit func(*data.Node) (*data.Node, error)) (*data.Snapshot, error) {
	w.turn.Lock()
	defer w.turn.Unlock()
	snap, _ := w.Current()
	tree, err := edit(snap.Tree)
	if err != nil {
		return nil, err
	}
	next := &data.Snapshot{Tree: tree, Time: snap.Time.Add(time.Nanosecond)}
	w.Published.Publish(next)
	return next, nil
}

// Tree reads a model document including its top container.
func Tree(t testing.TB, root *schema.Node, doc string) *data.Node {
	t.Helper()
	n, err := data.Build(root, []byte(doc))
	if err != nil {
		t.Fatal(err)
	}
	return n
}
