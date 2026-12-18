package tree

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/uubk/gnxi-kit/v2/schema"
)

var (
	// ErrNoNode is returned for a path that names a node the schema does
	// not have, or goes on below a leaf.
	ErrNoNode = errors.New("no such node")
	// ErrBadKeys is returned for keys that are missing, unknown, empty, or
	// given to a node that is no list.
	ErrBadKeys = errors.New("invalid keys")
)

// Elem is one element of a path as a client writes it.
type Elem struct {
	// Name of the node, which may carry "module:".
	Name string
	Keys map[string]string
}

type step struct {
	node *schema.Node
	// key is the key of the entry, "" for the whole list and for other nodes.
	key string
	// keyLeaf marks the key leaf of the entry before; node is then a leaf
	// made up for it.
	keyLeaf bool
}

// Path is a checked path below the top container; without steps it is the
// top container itself.
type Path struct {
	root  *schema.Node
	steps []step
}

// Resolve checks elems, which start with the top container, against the
// schema.
func Resolve(root *schema.Node, elems []Elem) (Path, error) {
	p := Path{root: root}
	if len(elems) == 0 {
		return p, fmt.Errorf("%w: empty path", ErrNoNode)
	}
	if name, ok := localName(root, elems[0].Name); !ok || name != root.Name {
		return p, fmt.Errorf("%w: %s", ErrNoNode, elems[0].Name)
	}
	if len(elems[0].Keys) > 0 {
		return p, fmt.Errorf("%w: %s is no list", ErrBadKeys, root.Name)
	}
	for i, e := range elems[1:] {
		name, ok := localName(root, e.Name)
		if !ok {
			return p, fmt.Errorf("%w: %s", ErrNoNode, e.Name)
		}
		next, err := p.descend(name)
		if err != nil {
			return p, err
		}
		s := next.steps[len(next.steps)-1]
		last := i == len(elems)-2
		switch {
		case s.node.Kind == schema.List && !s.keyLeaf:
			if len(e.Keys) != 0 || !last {
				key, err := entryKey(s.node, e.Keys)
				if err != nil {
					return p, err
				}
				next.steps[len(next.steps)-1].key = key
			}
		case len(e.Keys) > 0:
			return p, fmt.Errorf("%w: %s is no list", ErrBadKeys, name)
		}
		p = next
	}
	return p, nil
}

// Top returns the path of the top container of the trees of root.
func Top(root *schema.Node) Path { return Path{root: root} }

// localName strips the module name, and reports whether it is the module
// of the tree n belongs to.
func localName(n *schema.Node, name string) (string, bool) {
	module, local, qualified := strings.Cut(name, ":")
	if !qualified {
		return name, true
	}
	return local, module == n.Module
}

// descend appends the child with the YANG name; for a list, its key is
// still to be set.
func (p Path) descend(name string) (Path, error) {
	parent := p.Schema()
	inEntry := false
	if n := len(p.steps); n > 0 {
		last := p.steps[n-1]
		if last.keyLeaf || parent.Kind == schema.List && last.key == "" {
			return p, fmt.Errorf("%w: %s", ErrNoNode, name)
		}
		inEntry = parent.Kind == schema.List
	}
	if parent.Kind != schema.Container && parent.Kind != schema.List {
		return p, fmt.Errorf("%w: %s below the leaf %s", ErrNoNode, name, parent.Name)
	}
	next := Path{root: p.root, steps: append(p.steps[:len(p.steps):len(p.steps)], step{})}
	if inEntry && slices.Contains(parent.Keys, name) {
		next.steps[len(next.steps)-1] = step{node: parent.Child(name), keyLeaf: true}
		return next, nil
	}
	child := parent.Child(name)
	if child == nil {
		return p, fmt.Errorf("%w: %s", ErrNoNode, name)
	}
	next.steps[len(next.steps)-1] = step{node: child}
	return next, nil
}

// Schema returns the schema node the path addresses.

func (p Path) Schema() *schema.Node {
	if len(p.steps) == 0 {
		return p.root
	}
	return p.steps[len(p.steps)-1].node
}

// wholeList reports whether the path ends at a list without a key.
func (p Path) wholeList() bool {
	if len(p.steps) == 0 {
		return false
	}
	last := p.steps[len(p.steps)-1]
	return last.node.Kind == schema.List && last.key == "" && !last.keyLeaf
}

// isKey reports whether the path ends at the key leaf of an entry.
func (p Path) isKey() bool { return len(p.steps) > 0 && p.steps[len(p.steps)-1].keyLeaf }

// Covers reports whether p names q or one of its ancestors.
func (p Path) Covers(q Path) bool {
	if p.root != q.root || len(p.steps) > len(q.steps) {
		return false
	}
	for i, s := range p.steps {
		if s.node != q.steps[i].node || s.key != "" && s.key != q.steps[i].key {
			return false
		}
	}
	return true
}

// Elems returns the canonical path starting at the top container.
func (p Path) Elems() []Elem {
	elems := []Elem{{Name: p.root.Name}}
	for _, s := range p.steps {
		e := Elem{Name: s.node.Name}
		if s.key != "" {
			e.Keys = keyValues(s.key)
		}
		elems = append(elems, e)
	}
	return elems
}

// append returns the path of the child with the YANG name; key is the key
// of the entry when the child is a list, "" otherwise. The child exists.
func (p Path) append(name, key string) Path {
	next, err := p.descend(name)
	if err != nil {
		panic("data: append: " + err.Error())
	}
	next.steps[len(next.steps)-1].key = key
	return next
}

// Lookup returns the node at p: the list itself when p ends at a list
// without key. ok is false when the path holds no data.
func Lookup(tree *Node, p Path) (n *Node, ok bool) {
	n = tree
	for _, s := range p.steps {
		if s.keyLeaf {
			return &Node{model: s.node, values: []string{keyValues(n.key)[s.node.Name]}}, true
		}
		if n = n.Child(s.node); n == nil {
			return nil, false
		}
		if s.key != "" {
			if n = n.entry(s.key); n == nil {
				return nil, false
			}
		}
	}
	return n, true
}

// The JSON tuple is comparable and preserves delimiters inside key values.
func entryKey(s *schema.Node, keys map[string]string) (string, error) {
	out := map[string]string{}
	for _, name := range s.Keys {
		v, ok := keys[name]
		if !ok || v == "" {
			return "", fmt.Errorf("%w: an entry of %s needs its key %s", ErrBadKeys, s.Name, name)
		}
		v, err := s.Child(name).Canonical(v)
		if err != nil {
			return "", fmt.Errorf("%w: %s: %w", ErrBadKeys, name, err)
		}
		out[name] = v
	}
	if len(keys) != len(s.Keys) {
		return "", fmt.Errorf("%w: %s needs only %v", ErrBadKeys, s.Name, s.Keys)
	}
	raw, _ := json.Marshal(out)
	return string(raw), nil
}
func keyValues(key string) map[string]string {
	m := map[string]string{}
	if key != "" {
		if err := json.Unmarshal([]byte(key), &m); err != nil {
			panic(err)
		}
	}
	return m
}
