package plan

import (
	"fmt"
	"reflect"
	"slices"

	"github.com/uubk/gnxi-kit/v2/cli/conf"
)

// at yields a tree of the model as it is now, nil when the model has none
// there. The model changes with every line, so it is asked each time.
type at func() conf.Tree

func child(m at, name string) at {
	return func() conf.Tree {
		t, _ := m()[name].(conf.Tree)
		return t
	}
}

func entry(m at, list *conf.Node, like conf.Tree) at {
	return func() conf.Tree { return list.Entry(entries(m(), list.Name), like) }
}

func entries(t conf.Tree, name string) []conf.Tree {
	e, _ := t[name].([]conf.Tree)
	return e
}

func values(t conf.Tree, name string) []string {
	v, _ := t[name].([]string)
	return v
}

// without is the values of a that b lacks.
func without(a, b []string) []string {
	var out []string
	for _, v := range a {
		if !slices.Contains(b, v) {
			out = append(out, v)
		}
	}
	return out
}

// set reports whether c is a leaf-list that holds each value once, in no
// order of its own.
func set(c *conf.Node) bool {
	return c.Kind == conf.KLeafList && !c.Ordered && (c.PerLine || c.Ranges != nil || c.Members)
}

// common is how many values a and b share from the first.
func common(a, b []string) int {
	n := 0
	for n < len(a) && n < len(b) && a[n] == b[n] {
		n++
	}
	return n
}

// equal compares two values of c.
func equal(c *conf.Node, a, b any) bool {
	if set(c) {
		as, _ := a.([]string)
		bs, _ := b.([]string)
		return len(without(as, bs)) == 0 && len(without(bs, as)) == 0
	}
	return reflect.DeepEqual(a, b)
}

// inside is ctx with the block c of tree opened.
func inside(ctx []frame, c *conf.Node, tree conf.Tree, reload bool) ([]frame, bool) {
	cmd, ok := c.Command(tree, nil, false)
	outer := make([]conf.Tree, len(ctx))
	for i, f := range ctx {
		outer[i] = f.tree
	}
	f := frame{node: c, cmd: cmd, mode: c.Mode(tree, outer...), reload: reload, tree: tree}
	return append(ctx[:len(ctx):len(ctx)], f), ok
}

// remove takes out of the model what want lacks below n, last child
// first, and what has to go before another value can be set.
func (p *planner) remove(n *conf.Node, m at, want conf.Tree, ctx []frame, reload bool) {
	for i := len(n.Children) - 1; i >= 0 && p.err == nil; i-- {
		c := n.Children[i]
		reload := reload || c.Reload
		switch {
		case c.ReadOnly:
		case c.Kind == conf.KContainer && c.Cmd == "":
			sub, _ := want[c.Name].(conf.Tree)
			p.remove(c, child(m, c.Name), sub, ctx, reload)
		case c.Kind == conf.KContainer:
			sub, _ := want[c.Name].(conf.Tree)
			p.removeBlock(c, child(m, c.Name), sub, ctx, reload)
		case c.Kind == conf.KList:
			old := slices.Clone(entries(m(), c.Name))
			for _, e := range slices.Backward(old) {
				wanted := c.Entry(entries(want, c.Name), e)
				switch {
				case c.Cmd != "":
					p.removeBlock(c, entry(m, c, e), wanted, ctx, reload)
				case wanted == nil && c.Remove != "":
					cmd, ok := c.Command(e, nil, true)
					p.command(ctx, cmd, ok, reload)
				default:
					p.remove(c, entry(m, c, e), wanted, ctx, reload)
				}
			}
		case c.Cmd != "":
			p.removeLeaf(c, m, want, ctx, reload)
		}
	}
}

// dropsStaying reports whether want lacks a value of the line of block
// have that only the removal of the block takes away (Stays).
func dropsStaying(c *conf.Node, have, want conf.Tree) bool {
	for _, l := range c.Children {
		_, had := have[l.Name]
		_, wanted := want[l.Name]
		if l.Stays && had && !wanted {
			return true
		}
	}
	return false
}

// removeBlock handles a container or list entry with a command: want is
// nil when it is to go.
func (p *planner) removeBlock(c *conf.Node, m at, want conf.Tree, ctx []frame, reload bool) {
	have := m()
	if have == nil {
		return
	}
	in, _ := inside(ctx, c, have, reload)
	line, _ := c.Line(want, nil, false)
	changes := want != nil && line != in[len(in)-1].cmd.Line
	recreate := false
	switch {
	case !c.Overwrite:
		recreate = changes
	case want != nil:
		recreate = dropsStaying(c, have, want) || changes && c.KeepsLine(have, want)
	}
	switch {
	case c.Fixed(have), want != nil && !recreate:
		p.remove(c, m, want, in, reload)
	default:
		cmd, ok := c.Command(have, nil, true)
		p.command(ctx, cmd, ok, reload)
	}
}

func (p *planner) removeLeaf(c *conf.Node, m at, want conf.Tree, ctx []frame, reload bool) {
	have := m()
	old, has := have[c.Name]
	w, wanted := want[c.Name]
	if !has {
		return
	}
	negate := func(own any) {
		cmd, ok := c.Command(have, own, true)
		p.command(ctx, cmd, ok, reload)
	}
	switch {
	case c.Kind == conf.KFlag:
		if !wanted {
			negate(nil)
		}
	case c.Kind == conf.KBool:
		if !wanted {
			cmd, ok := c.Command(have, nil, !c.Default)
			p.command(ctx, cmd, ok, reload)
		}
	case c.Ordered:
		// A value goes in only at the end: what follows the first
		// difference goes, last value first, and comes back in order;
		// members go in one line.
		held := values(have, c.Name)
		gone := held[common(held, values(want, c.Name)):]
		switch {
		case len(gone) == 0:
		case c.Members:
			negate(gone)
		default:
			for _, v := range slices.Backward(gone) {
				negate(v)
			}
		}
	case c.PerLine:
		for _, v := range slices.Backward(without(values(have, c.Name), values(want, c.Name))) {
			negate(v)
		}
	case c.Ranges != nil && c.Overwrite:
		if !wanted {
			negate(nil)
		}
	case c.Ranges != nil, c.Members:
		if gone := without(values(have, c.Name), values(want, c.Name)); len(gone) > 0 {
			negate(gone)
		}
	case !wanted, !c.Overwrite && !reflect.DeepEqual(old, w):
		if c.Once {
			cmd, _ := c.Command(have, old, false)
			p.err = fmt.Errorf("%q: %w", Step{Line: cmd.Line, Secrets: cmd.Secrets}.Label(), ErrPermanent)
			return
		}
		negate(old)
	}
}

// add sets below n what want holds and the model lacks, first child first.
func (p *planner) add(n *conf.Node, m at, want conf.Tree, ctx []frame, reload bool) {
	for _, c := range n.Children {
		if p.err != nil {
			return
		}
		reload := reload || c.Reload
		switch {
		case c.ReadOnly:
		case c.Kind == conf.KContainer:
			sub, ok := want[c.Name].(conf.Tree)
			switch {
			case !ok:
			case c.Cmd == "":
				p.add(c, child(m, c.Name), sub, ctx, reload)
			default:
				p.addBlock(c, child(m, c.Name), sub, ctx, reload)
			}
		case c.Kind == conf.KList:
			for _, e := range entries(want, c.Name) {
				if c.Cmd == "" {
					p.add(c, entry(m, c, e), e, ctx, reload)
				} else {
					p.addBlock(c, entry(m, c, e), e, ctx, reload)
				}
			}
		case c.Cmd != "":
			p.addLeaf(c, m, want, ctx, reload)
		}
	}
}

// addBlock types the line of a block that is new or whose line changes,
// then sets its content.
func (p *planner) addBlock(c *conf.Node, m at, want conf.Tree, ctx []frame, reload bool) {
	in, ok := inside(ctx, c, want, reload)
	own := in[len(in)-1]
	have := m()
	if line, _ := c.Line(have, nil, false); have == nil || line != own.cmd.Line {
		switch {
		case !c.Block():
			p.command(ctx, own.cmd, ok, reload)
		case p.err == nil:
			p.sync(in)
		}
	}
	p.add(c, m, want, in, reload)
}

func (p *planner) addLeaf(c *conf.Node, m at, want conf.Tree, ctx []frame, reload bool) {
	w, wanted := want[c.Name]
	if !wanted {
		return
	}
	have := m()
	old := have[c.Name]
	state := func(own any, negate bool) {
		cmd, ok := c.Command(want, own, negate)
		p.command(ctx, cmd, ok, reload)
	}
	switch {
	case c.Kind == conf.KFlag:
		if old != true {
			state(nil, false)
		}
	case c.Kind == conf.KBool:
		if old != w {
			state(nil, w == false)
		}
	case c.Ordered:
		w := values(want, c.Name)
		added := w[common(values(have, c.Name), w):]
		switch {
		case len(added) == 0:
		case c.Members:
			state(added, false)
		default:
			for _, v := range added {
				state(v, false)
			}
		}
	case c.PerLine:
		for _, v := range without(values(want, c.Name), values(have, c.Name)) {
			state(v, false)
		}
	case c.Ranges != nil && c.Overwrite:
		if !equal(c, old, w) {
			state(w, false)
		}
	case c.Ranges != nil, c.Members:
		if added := without(values(want, c.Name), values(have, c.Name)); len(added) > 0 {
			state(added, false)
		}
	case !reflect.DeepEqual(old, w):
		state(w, false)
	}
}
