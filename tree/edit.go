package tree

import (
	"github.com/uubk/gnxi-kit/v2/schema"
	"slices"
)

// Delete removes what is at p. A path without data leaves the tree as it is.
func Delete(tree *Node, p Path) (*Node, error) {
	if p.isKey() {
		return nil, badValue("%s is a key and cannot be deleted", p.Schema().Name)
	}
	if len(p.steps) == 0 {
		return Empty(tree.model), nil
	}
	return edit(tree, p.steps, false, func(*Node) *Node { return nil }), nil
}

// Replace puts v at p in place of what is there, and creates the
// containers and entries above it that are missing.
func Replace(tree *Node, p Path, v Value) (*Node, error) {
	if p.isKey() {
		return nil, badValue("%s is a key and set by the path", p.Schema().Name)
	}
	if v.node == nil {
		return Delete(tree, p)
	}
	return edit(tree, p.steps, true, func(*Node) *Node { return v.node }), nil
}

// Copy puts what from holds at p into tree in place of what is there.
func Copy(tree, from *Node, p Path) (*Node, error) {
	n, ok := Lookup(from, p)
	if !ok {
		return Delete(tree, p)
	}
	return Replace(tree, p, Value{node: n})
}

// Update merges v into what is at p: containers and entries are merged,
// lists by key, leaves and leaf-lists are replaced.
func Update(tree *Node, p Path, v Value) (*Node, error) {
	if p.isKey() {
		return nil, badValue("%s is a key and set by the path", p.Schema().Name)
	}
	if v.node == nil {
		// Nothing to merge into a list; a leaf-list is replaced by nothing.
		if p.Schema().Kind == schema.LeafList {
			return Delete(tree, p)
		}
		return tree, nil
	}
	return edit(tree, p.steps, true, func(old *Node) *Node { return merge(old, v.node) }), nil
}

// edit returns n with the node at steps replaced by what f makes of it; f
// gets nil for a node that is absent and returns nil to remove it. Missing
// nodes on the way are created when create is set; otherwise n is returned
// as it is.
func edit(n *Node, steps []step, create bool, f func(old *Node) *Node) *Node {
	if len(steps) == 0 {
		return f(n)
	}
	s, rest := steps[0], steps[1:]
	old := n.Child(s.node)
	if s.key == "" {
		if len(rest) == 0 {
			return n.withChild(s.node, f(old))
		}
		if old == nil {
			if !create {
				return n
			}
			old = &Node{model: s.node}
		}
		return n.withChild(s.node, edit(old, rest, create, f))
	}
	list := old
	if list == nil {
		if !create {
			return n
		}
		list = &Node{model: s.node}
	}
	entry := list.entry(s.key)
	if len(rest) == 0 {
		return n.withChild(s.node, list.withEntry(s.key, f(entry)))
	}
	if entry == nil {
		if !create {
			return n
		}
		entry = &Node{model: s.node, key: s.key}
	}
	return n.withChild(s.node, list.withEntry(s.key, edit(entry, rest, create, f)))
}

// withChild returns a copy of n whose child for the schema node s is c;
// nil removes it.
func (n *Node) withChild(s *schema.Node, c *Node) *Node {
	out := &Node{model: n.model, key: n.key}
	placed := c == nil
	for _, old := range n.children {
		if old.model == s {
			if c != nil {
				out.children = append(out.children, c)
				placed = true
			}
			continue
		}
		if !placed && slices.Index(n.model.Children, old.model) > slices.Index(n.model.Children, s) {
			out.children = append(out.children, c)
			placed = true
		}
		out.children = append(out.children, old)
	}
	if !placed {
		out.children = append(out.children, c)
	}
	return out
}

// withEntry returns a copy of the list n whose entry with the key is e,
// added at the end when it is new; nil removes it. A list left without
// entries is nil.
func (n *Node) withEntry(key string, e *Node) *Node {
	out := &Node{model: n.model}
	placed := e == nil
	for _, old := range n.children {
		if old.key == key {
			if e != nil {
				out.children = append(out.children, e)
				placed = true
			}
			continue
		}
		out.children = append(out.children, old)
	}
	if !placed {
		out.children = append(out.children, e)
	}
	if len(out.children) == 0 {
		return nil
	}
	return out
}

// merge returns old with new merged into it.
func merge(old, new *Node) *Node {
	if old == nil || new == nil {
		if new == nil {
			return old
		}
		return new
	}
	switch {
	case new.IsList():
		was, is := old.entries(), new.entries()
		out := &Node{model: old.model, children: make([]*Node, 0, len(old.children)+len(new.children))}
		for _, e := range old.children {
			out.children = append(out.children, merge(e, is[e.key]))
		}
		for _, e := range new.children {
			if was[e.key] == nil {
				out.children = append(out.children, e)
			}
		}
		return out
	case new.model.Kind == schema.Container || new.IsEntry():
		out := old
		for _, c := range new.children {
			out = out.withChild(c.model, merge(out.Child(c.model), c))
		}
		return out
	}
	return new
}
