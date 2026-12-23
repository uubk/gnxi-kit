package conf

import (
	"cmp"
	"slices"
	"strings"
)

// Unseen is a block that config lines entered or made which the switch
// prints only with content (Content): where it holds the block empty, as
// after lines the model took and the switch refused, nothing it prints
// shows it, nor does the configuration read from it.
type Unseen struct {
	// Path names the block below the root.
	Path []PathElem
	// Lines remove it from the top of config mode: the lines that enter
	// the blocks around it, its removal, and an exit per block entered.
	Lines []string
}

// String is the block's path.
func (u Unseen) String() string { return FormatPath(u.Path) }

// Opened lists the blocks of Content nodes that lines, each batch typed from
// the top of config mode, enter or make and that from lacks, in the order
// first entered. A line the model refuses changes nothing of what it holds.
func Opened(root *Node, from Tree, batches [][]string) []Unseen {
	var out []Unseen
	cfg := NewConfig(root, from)
	base := Normalize(root, from)
	for _, batch := range batches {
		k := cfg.Cursor()
		for _, line := range batch {
			eff, err := k.Line(line)
			node, _ := k.Block()
			if err != nil || eff.Removal || eff.Node == nil || eff.Node != node || !node.Content {
				continue
			}
			u := k.unseen()
			if lookup(root, base, u.Path) != nil || slices.ContainsFunc(out, func(o Unseen) bool {
				return slices.Equal(o.Lines, u.Lines)
			}) {
				continue
			}
			out = append(out, u)
		}
	}
	return out
}

// unseen is the innermost block of the cursor as an Unseen.
func (k *Cursor) unseen() Unseen {
	var u Unseen
	for i, lv := range k.stack {
		u.Path = append(u.Path, grammarPath(lv.node, lv.tree, len(u.Path) > 0)...)
		if i < len(k.stack)-1 {
			line, _ := lv.node.Line(lv.tree, nil, false)
			u.Lines = append(u.Lines, line)
			continue
		}
		line, _ := lv.node.Line(lv.tree, nil, true)
		u.Lines = append(u.Lines, line)
	}
	for _, lv := range slices.Backward(k.stack[:len(k.stack)-1]) {
		u.Lines = append(u.Lines, cmp.Or(lv.node.Exit, exitLine))
	}
	return u
}

// grammarPath is the path elements of n, an entry tree of it, from the
// node above the last block entered (inner) or from the root: the grouping
// containers between and n with its keys.
func grammarPath(n *Node, tree Tree, inner bool) []PathElem {
	names := strings.Split(n.path(), "/")[1:]
	if inner {
		p := n.parent
		names = []string{n.Name}
		for p != nil && p.Cmd == "" && p.parent != nil {
			names = append([]string{p.Name}, names...)
			p = p.parent
		}
	}
	out := make([]PathElem, len(names))
	for i, name := range names {
		out[i] = PathElem{Name: name}
	}
	if len(n.Keys) > 0 {
		keys := map[string]string{}
		for _, key := range n.Keys {
			keys[key], _ = tree[key].(string)
		}
		out[len(out)-1].Keys = keys
	}
	return out
}
