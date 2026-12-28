package tree

import (
	"slices"

	"github.com/uubk/gnxi-kit/v2/schema"
)

// Leaf is one leaf with its value.
type Leaf struct {
	Path Path
	// Node holds the value, for JSON to render: the leaf; for a new empty
	// container that container; for the key of an entry a leaf made up
	// for it.
	Node *Node
}

// Leaves returns the difference between old and new at and below p, as
// updates of leaves and deletes. A container or entry that is gone is one
// delete of it; when the data at p is gone, one delete of p. A container
// that is new and empty is an update of it with an empty object. A
// user-ordered list whose shared entries moved is a delete of the list
// and the updates of all its entries.
func Leaves(old, new *Node, p Path) (updates []Leaf, deletes []Path) {
	return leaves(old, new, p, false)
}

// InstanceLeaves reports a removed list as deletes of its keyed entries.
func InstanceLeaves(old, new *Node, p Path) ([]Leaf, []Path) { return leaves(old, new, p, true) }

func leaves(old, new *Node, p Path, instances bool) ([]Leaf, []Path) {
	o, hadOld := Lookup(old, p)
	n, hasNew := Lookup(new, p)
	d := leafDiffer{instances: instances}
	switch {
	case !hadOld && !hasNew:
	case !hasNew:
		d.removed(o, p)
	case !hadOld:
		d.added(n, p)
	default:
		d.changed(o, n, p)
	}
	return d.updates, d.deletes
}

type leafDiffer struct {
	instances bool
	updates   []Leaf
	deletes   []Path
}

func (d *leafDiffer) removed(n *Node, p Path) {
	switch {
	case d.instances && n.IsList():
		for _, e := range n.children {
			d.deletes = append(d.deletes, p.withKey(e.key))
		}
	case n.model.NonPresence:
		for _, c := range n.children {
			d.removed(c, childPath(p, c))
		}
	default:
		d.deletes = append(d.deletes, p)
	}
}

func (d *leafDiffer) update(n *Node, p Path) {
	d.updates = append(d.updates, Leaf{Path: p, Node: n})
}

// withKey returns the path of the entry with the key in the list p ends at.
func (p Path) withKey(key string) Path {
	steps := slices.Clone(p.steps)
	steps[len(steps)-1].key = key
	return Path{root: p.root, steps: steps}
}

func childPath(p Path, c *Node) Path { return p.append(c.model.Name, "") }

func (d *leafDiffer) changed(o, n *Node, p Path) {
	switch {
	case n.IsList() && n.model.UserOrdered && !sameOrder(o, n):
		d.removed(o, p)
		d.added(n, p)
	case n.IsList():
		was, is := o.entries(), n.entries()
		for _, e := range o.children {
			if is[e.key] == nil {
				d.deletes = append(d.deletes, p.withKey(e.key))
			}
		}
		for _, e := range n.children {
			if oe := was[e.key]; oe != nil {
				d.changed(oe, e, p.withKey(e.key))
			} else {
				d.added(e, p.withKey(e.key))
			}
		}
	case n.model.Kind == schema.Container || n.IsEntry():
		for _, s := range n.model.Children {
			oc, nc := o.Child(s), n.Child(s)
			switch {
			case oc == nil && nc == nil:
			case nc == nil:
				d.removed(oc, p.append(s.Name, ""))
			case oc == nil:
				d.added(nc, childPath(p, nc))
			default:
				d.changed(oc, nc, childPath(p, nc))
			}
		}
	case n.model.Kind == schema.Flag:
	default:
		if !slices.Equal(o.values, n.values) {
			d.update(n, p)
		}
	}
}

// sameOrder reports whether the entries o and n share are in the same order.
func sameOrder(o, n *Node) bool {
	is := n.entries()
	var common []string
	for _, e := range o.children {
		if is[e.key] != nil {
			common = append(common, e.key)
		}
	}
	was := o.entries()
	i := 0
	for _, e := range n.children {
		if was[e.key] != nil {
			if common[i] != e.key {
				return false
			}
			i++
		}
	}
	return true
}

func (d *leafDiffer) added(n *Node, p Path) {
	switch {
	case n.IsList():
		for _, e := range n.children {
			d.added(e, p.withKey(e.key))
		}
	case n.IsEntry():
		keys := keyValues(n.key)
		for _, k := range n.model.Keys {
			key := p.append(k, "")
			d.update(&Node{model: key.Schema(), values: []string{keys[k]}}, key)
		}
		for _, c := range n.children {
			d.added(c, childPath(p, c))
		}
	case n.model.Kind == schema.Container:
		if len(n.children) == 0 {
			if !n.model.NonPresence {
				d.update(n, p)
			}
			return
		}
		for _, c := range n.children {
			d.added(c, childPath(p, c))
		}
	default:
		d.update(n, p)
	}
}
