package conf

import (
	"cmp"
	"net/netip"
	"slices"
	"strconv"
)

// Normalize returns a copy of tree that holds only what a command set:
// no entry the switch keeps by itself, no fixed block and no entry of a list
// without a command that holds nothing beyond its own line, no default, no
// empty list or grouping container. Ranged lists and Sorted lists are sorted,
// Grouped lists by group.
// A key of an entry that the line leaves out holds its default; a block or
// entry holds what the switch fills in (Fills).
func Normalize(root *Node, tree Tree) Tree { return normalize(root, tree, tree) }

func normalize(root *Node, tree, top Tree) Tree {
	out := Tree{}
	for _, c := range root.Children {
		switch v := tree[c.Name].(type) {
		case Tree:
			if sub := normalize(c, v, top); len(sub) > 0 || (c.Cmd != "" && !(c.Content && c.contentless(sub))) {
				out[c.Name] = sub
			}
		case []Tree:
			var entries []Tree
			for _, e := range v {
				if c.Derived != nil && c.Derived(tree, e) {
					continue
				}
				e = normalize(c, e, top)
				if (c.Fixed(e) || c.Cmd == "") && c.bare(e) || c.Content && c.contentless(e) {
					continue
				}
				entries = append(entries, e)
			}
			if c.Sorted {
				slices.SortStableFunc(entries, c.compareEntries)
			}
			if c.Group != nil {
				slices.SortStableFunc(entries, func(a, b Tree) int { return cmp.Compare(c.Group(a), c.Group(b)) })
			}
			if len(entries) > 0 {
				out[c.Name] = entries
			}
		case []string:
			switch {
			case len(v) == 0:
			case c.Ranges != nil:
				out[c.Name] = c.Ranges.Sort(v)
			case c.Sorted:
				out[c.Name] = slices.SortedFunc(slices.Values(v), c.compareValues)
			default:
				out[c.Name] = slices.Clone(v)
			}
		case string:
			if c.Unprinted == "" || v != c.Unprinted || slices.Contains(root.Keys, c.Name) {
				out[c.Name] = v
			}
		case bool:
			if (c.Kind == KFlag && v) || (c.Kind == KBool && v != c.Default) {
				out[c.Name] = v
			}
		}
	}
	for _, k := range root.Keys {
		if _, ok := out[k]; !ok && len(out) > 0 {
			if leaf := root.Child(k); leaf != nil && cmp.Or(leaf.Unprinted, leaf.Implied) != "" {
				out[k] = cmp.Or(leaf.Unprinted, leaf.Implied)
			}
		}
	}
	if root.Fills != nil && len(out) > 0 {
		root.Fills(top, out)
	}
	return out
}

// printed turns tree, a normalized tree of n, into what the switch prints:
// with the entries it keeps by itself and with secrets masked, unless they
// are encrypted already. A secret that keys an entry is masked too, as the
// ICX6430 prints an SNMP community: the entries of such a list print alike,
// and read back as one.
func printed(n *Node, tree Tree) {
	if n.Derive != nil {
		n.Derive(tree)
	}
	for _, c := range n.Children {
		switch v := tree[c.Name].(type) {
		case Tree:
			printed(c, v)
		case []Tree:
			for _, e := range v {
				printed(c, e)
			}
		case string:
			if c.Secret && !c.Type.isEncrypted(v) {
				tree[c.Name] = c.Mask
			}
		}
	}
}

// Kept is a copy of tree, a normalized one, with what the switch keeps by
// itself where the configuration leaves it out (Derive), as it prints it.
func Kept(root *Node, tree Tree) Tree {
	out := Clone(tree)
	var walk func(n *Node, t Tree)
	walk = func(n *Node, t Tree) {
		if n.Derive != nil {
			n.Derive(t)
		}
		for _, c := range n.Children {
			switch v := t[c.Name].(type) {
			case Tree:
				walk(c, v)
			case []Tree:
				for _, e := range v {
					walk(c, e)
				}
			}
		}
	}
	walk(root, out)
	return out
}

// StandIns pairs each secret of tree that is in the encrypted form with
// the mask of its node, where the mask is in that form too: the stand-in a
// model prints for a secret it holds in clear text, where the switch
// prints what it encrypted, which the model cannot know. The pairs suit
// strings.NewReplacer.
func StandIns(root *Node, tree Tree) []string {
	var out []string
	var walk func(n *Node, t Tree)
	walk = func(n *Node, t Tree) {
		for _, c := range n.Children {
			switch v := t[c.Name].(type) {
			case Tree:
				walk(c, v)
			case []Tree:
				for _, e := range v {
					walk(c, e)
				}
			case string:
				if c.Secret && v != c.Mask && c.Type.isEncrypted(v) && c.Type.isEncrypted(c.Mask) {
					out = append(out, v, c.Mask)
				}
			}
		}
	}
	walk(root, tree)
	return out
}

// compareValues orders two values of leaf n: those of an enumeration in
// the order of its values, numbers, addresses and ports by their value.
func (n *Node) compareValues(x, y string) int {
	if i, j := slices.Index(n.Type.enum, x), slices.Index(n.Type.enum, y); i >= 0 && j >= 0 {
		return cmp.Compare(i, j)
	}
	i, errI := strconv.ParseUint(x, 10, 64)
	j, errJ := strconv.ParseUint(y, 10, 64)
	if errI == nil && errJ == nil {
		return cmp.Compare(i, j)
	}
	a, errA := netip.ParseAddr(x)
	b, errB := netip.ParseAddr(y)
	if errA == nil && errB == nil {
		return a.Compare(b)
	}
	if c, ok := n.Type.ordered(x, y); ok {
		return c
	}
	return cmp.Compare(x, y)
}

// compareEntries orders two entries of list n by their keys, each as
// compareValues orders it.
func (n *Node) compareEntries(a, b Tree) int {
	for _, k := range n.Keys {
		x, _ := a[k].(string)
		y, _ := b[k].(string)
		if c := n.Child(k).compareValues(x, y); c != 0 {
			return c
		}
	}
	return 0
}
