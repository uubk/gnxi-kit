// Package tree holds immutable, schema-bound configuration and state data.
package tree

import (
	"slices"
	"sync"
	"time"

	"github.com/uubk/gnxi-kit/v2/schema"
)

// Node is one node of a configuration. Nodes are never changed once built.
type Node struct {
	model *schema.Node
	// key is the key value of a list entry.
	key string
	// values holds the value of a Leaf, or the values of a LeafList in order.
	values []string
	// children of a container or list entry are the children present, in
	// schema order. children of a list are its entries, which have the
	// list's model and their key, in the router's order.
	children []*Node
}

func (n *Node) Schema() *schema.Node    { return n.model }
func (n *Node) Values() []string        { return slices.Clone(n.values) }
func (n *Node) Children() []*Node       { return slices.Clone(n.children) }
func (n *Node) Keys() map[string]string { return keyValues(n.key) }

// WithoutSecrets projects a tree for remote readers. Unchanged subtrees are shared.
func (n *Node) WithoutSecrets() *Node {
	if n.model.Secret {
		return nil
	}
	var children []*Node
	for i, c := range n.children {
		v := c.WithoutSecrets()
		if v != c && children == nil {
			children = make([]*Node, 0, len(n.children))
			children = append(children, n.children[:i]...)
		}
		if children != nil && v != nil {
			children = append(children, v)
		}
	}
	if children == nil {
		return n
	}
	out := *n
	out.children = children
	return &out
}

// IsEntry reports whether n is an entry of a list, not the list.
func (n *Node) IsEntry() bool { return n.model.Kind == schema.List && n.key != "" }

// IsList reports whether n is a list, not one of its entries.
func (n *Node) IsList() bool { return n.model.Kind == schema.List && n.key == "" }

// Child returns the child for the schema node s, nil when it is absent.
func (n *Node) Child(s *schema.Node) *Node {
	for _, c := range n.children {
		if c.model == s {
			return c
		}
	}
	return nil
}

// entry returns the entry of the list n with the key, nil when it is absent.
func (n *Node) entry(key string) *Node {
	for _, c := range n.children {
		if c.key == key {
			return c
		}
	}
	return nil
}

// entries returns the entries of the list n by key; of entries with the
// same key, the first.
func (n *Node) entries() map[string]*Node {
	byKey := make(map[string]*Node, len(n.children))
	for _, c := range n.children {
		if _, again := byKey[c.key]; !again {
			byKey[c.key] = c
		}
	}
	return byKey
}

// Empty is the configuration that holds nothing.
func Empty(root *schema.Node) *Node { return &Node{model: root} }

// Snapshot is one configuration of the router, never changed once published.
type Snapshot struct {
	Tree *Node
	// Time is when the configuration was read.
	Time time.Time
}

// Published is the latest snapshot of a source, with a channel for its
// readers that is closed at the next publish. The zero value holds none.
type Published struct {
	mu      sync.Mutex
	snap    *Snapshot
	changed chan struct{}
}

// Current returns the snapshot, nil while none is published or it is
// withdrawn, and a channel that is closed at the next publish.
func (p *Published) Current() (*Snapshot, <-chan struct{}) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.changed == nil {
		p.changed = make(chan struct{})
	}
	return p.snap, p.changed
}

// Publish replaces the snapshot; nil withdraws it.
func (p *Published) Publish(snap *Snapshot) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.snap = snap
	if p.changed != nil {
		close(p.changed)
	}
	p.changed = make(chan struct{})
}
