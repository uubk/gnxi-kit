package conf

import (
	"reflect"
	"slices"
	"strings"
)

// Change is a value set at Path, or the removal of what Path names.
type Change struct {
	Path []PathElem
	Node *Node
	// Value is the new value; nil removes what Path names.
	Value any
}

// Diff lists what changes from tree a to tree b below root, in the order of
// the grammar. A leaf, leaf-list, flag or bool that is new or different is
// set. A leaf that disappears is removed, and so is a list entry or a
// container with a command, as one change each. A container with a command
// that appears empty is set to an empty Tree. A change in the order of list
// entries is not reported.
func Diff(root *Node, a, b Tree) []Change {
	var out []Change
	diffBranch(root, a, b, nil, &out)
	return out
}

func diffBranch(n *Node, a, b Tree, path []PathElem, out *[]Change) {
	for _, c := range n.Children {
		av, bv := present(c, a), present(c, b)
		if av == nil && bv == nil {
			continue
		}
		p := append(slices.Clip(path), PathElem{Name: c.Name})
		switch c.Kind {
		case KContainer:
			at, _ := av.(Tree)
			bt, _ := bv.(Tree)
			if c.Cmd != "" {
				switch {
				case at != nil && bt == nil:
					*out = append(*out, Change{Path: p, Node: c})
					continue
				case at == nil && bt != nil && len(bt) == 0:
					*out = append(*out, Change{Path: p, Node: c, Value: Tree{}})
					continue
				}
			}
			diffBranch(c, at, bt, p, out)
		case KList:
			diffList(c, av, bv, path, out)
		default:
			switch {
			case av != nil && bv == nil:
				*out = append(*out, Change{Path: p, Node: c})
			case bv != nil && !reflect.DeepEqual(av, bv):
				*out = append(*out, Change{Path: p, Node: c, Value: bv})
			}
		}
	}
}

// diffList compares the entries of list c by their keys.
func diffList(c *Node, av, bv any, path []PathElem, out *[]Change) {
	as, _ := av.([]Tree)
	bs, _ := bv.([]Tree)
	elem := func(e Tree) []PathElem {
		return append(slices.Clip(path), PathElem{Name: c.Name, Keys: entryKeys(c, e)})
	}
	byKey := func(entries []Tree) map[string]Tree {
		m := make(map[string]Tree, len(entries))
		for _, e := range entries {
			if k := keyString(c, e); m[k] == nil {
				m[k] = e
			}
		}
		return m
	}
	olds, news := byKey(as), byKey(bs)
	for _, e := range as {
		if _, ok := news[keyString(c, e)]; !ok {
			*out = append(*out, Change{Path: elem(e), Node: c})
		}
	}
	for _, e := range bs {
		diffBranch(c, olds[keyString(c, e)], e, elem(e), out)
	}
}

// keyString is the key values of entry e of list, as one string.
func keyString(list *Node, e Tree) string {
	var b strings.Builder
	for _, k := range list.Keys {
		s, _ := e[k].(string)
		b.WriteString(s)
		b.WriteByte(0)
	}
	return b.String()
}

// present is the value t holds for c, nil when it holds none. An unset
// flag holds none.
func present(c *Node, t Tree) any {
	v, ok := t[c.Name]
	if !ok || (c.Kind == KFlag && v != true) {
		return nil
	}
	return v
}
