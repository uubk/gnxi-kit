package plan

import (
	"fmt"
	"strings"

	"github.com/uubk/gnxi-kit/v2/cli/conf"
)

// Difference is a place where the switch does not hold what was desired.
type Difference struct {
	Path []conf.PathElem
	// Want and Got are the values at Path, nil for none.
	Want, Got any
	node      *conf.Node
}

// String names the place and how it differs. It shows the values of a leaf
// that holds no secret, and nothing of a block, which may hold secrets.
func (d Difference) String() string {
	var how string
	switch {
	case d.Want == nil:
		how = "not wanted, present"
	case d.Got == nil:
		how = "wanted, absent"
	case d.node == nil:
		how = "differs"
	case d.node.Secret:
		how = "another secret"
	case d.node.Kind == conf.KContainer || d.node.Kind == conf.KList:
		how = "other content"
	default:
		how = fmt.Sprintf("want %v, got %v", d.Want, d.Got)
	}
	return conf.FormatPath(d.Path) + ": " + how
}

// maxListed is how many differences Differences.String names.
const maxListed = 10

// Differences are the places where the switch does not hold what was desired.
type Differences []Difference

// String names the first differences, as Difference.String does.
func (ds Differences) String() string {
	var b strings.Builder
	for i, d := range ds {
		if i == maxListed {
			fmt.Fprintf(&b, "; and %d more", len(ds)-i)
			break
		}
		if i > 0 {
			b.WriteString("; ")
		}
		b.WriteString(d.String())
	}
	return b.String()
}

func entryElem(list *conf.Node, e conf.Tree) conf.PathElem {
	keys := make(map[string]string, len(list.Keys))
	for _, k := range list.Keys {
		keys[k], _ = e[k].(string)
	}
	return conf.PathElem{Name: list.Name, Keys: keys}
}

// Verify compares desired with actual, the configuration read back from
// the switch, and lists where they differ. It does not count what differs
// by design: a secret that both hold, since the switch prints a mask; what
// the switch keeps by itself, or fills in where desired leaves it out;
// read-only values desired leaves out; the
// order of list entries and of values the switch holds as a set.
func Verify(root *conf.Node, desired, actual conf.Tree) Differences {
	var out Differences
	want := conf.Normalize(root, conf.Kept(root, conf.Normalize(root, desired)))
	got := conf.Normalize(root, unstated(root, want, conf.Normalize(root, conf.Kept(root, conf.Normalize(root, actual)))))
	compare(root, want, got, nil, &out)
	return out
}

// unstated copies got without the read-only values want leaves out, so
// that a fixed block holding nothing else counts as absent.
func unstated(n *conf.Node, want, got conf.Tree) conf.Tree {
	out := conf.Tree{}
	for _, c := range n.Children {
		g, has := got[c.Name]
		w, wanted := want[c.Name]
		switch {
		case !has || (c.ReadOnly && !wanted):
		case c.ReadOnly:
			out[c.Name] = g
		case c.Kind == conf.KContainer:
			sub, _ := w.(conf.Tree)
			out[c.Name] = unstated(c, sub, g.(conf.Tree))
		case c.Kind == conf.KList:
			var kept []conf.Tree
			for _, e := range g.([]conf.Tree) {
				kept = append(kept, unstated(c, c.Entry(entries(want, c.Name), e), e))
			}
			out[c.Name] = kept
		default:
			out[c.Name] = g
		}
	}
	return out
}

func compare(n *conf.Node, want, got conf.Tree, path []conf.PathElem, out *Differences) {
	for _, c := range n.Children {
		w, wanted := want[c.Name]
		g, has := got[c.Name]
		if !wanted && !has {
			continue
		}
		at := append(path[:len(path):len(path)], conf.PathElem{Name: c.Name})
		switch {
		case c.ReadOnly && !wanted:
		case c.Kind == conf.KContainer:
			wt, _ := w.(conf.Tree)
			gt, _ := g.(conf.Tree)
			if c.Cmd != "" && wanted != has {
				*out = append(*out, Difference{Path: at, Want: w, Got: g, node: c})
				continue
			}
			compare(c, wt, gt, at, out)
		case c.Kind == conf.KList:
			ws, gs := entries(want, c.Name), entries(got, c.Name)
			for _, e := range ws {
				at := append(path[:len(path):len(path)], entryElem(c, e))
				if ge := c.Entry(gs, e); ge != nil {
					compare(c, e, ge, at, out)
				} else {
					*out = append(*out, Difference{Path: at, Want: e, node: c})
				}
			}
			for _, e := range gs {
				if c.Entry(ws, e) == nil {
					at := append(path[:len(path):len(path)], entryElem(c, e))
					*out = append(*out, Difference{Path: at, Got: e, node: c})
				}
			}
		case c.Secret && wanted && has:
		case !equal(c, w, g):
			*out = append(*out, Difference{Path: at, Want: w, Got: g, node: c})
		}
	}
}
