package conf

import (
	"cmp"
	"slices"
	"strings"
)

// Tree is a container or a list entry. A leaf is a string, a flag or bool a
// bool, a leaf-list a []string, a container a Tree and a list a []Tree.
type Tree map[string]any

// Unparsed is a line the grammar has no command for.
type Unparsed struct {
	Line int
	// Mode is the grammar path of the block the line stands in.
	Mode string
	Text string
}

const (
	separatorLine = "!"
	endLine       = "end"
	negation      = "no"
)

// mode is an open block: lines indented by at least indent belong to it.
type mode struct {
	node   *Node
	tree   Tree
	indent int
}

type parser struct {
	stack []mode
	// raw is the line being read, with its blanks.
	raw string
	// body is the leaf whose text the lines are, up to the line that ends
	// with its delimiter.
	body *body
	// joins are the blocks read that stand for several entries (Joins).
	joins []join
}

// join is a block of several entries of list in tree in: the lines of the
// block are read into the entry of the first key, and are those of all.
type join struct {
	list *Node
	in   Tree
	keys []string
}

// spread gives every entry of the blocks of several what the first of them
// holds.
func (p *parser) spread() {
	for _, j := range p.joins {
		key := j.list.Keys[0]
		first := entry(j.in, j.list, map[string]any{key: j.keys[0]})
		for _, k := range j.keys[1:] {
			e := entry(j.in, j.list, map[string]any{key: k})
			for name, v := range Clone(first) {
				if name != key {
					e[name] = v
				}
			}
		}
	}
}

// body is the text of a leaf with a Body, read so far.
type body struct {
	node  *Node
	tree  Tree
	delim string
	lines []string
}

// bodyLine takes line, the next line of a text, given the lines after it.
// A line that ends with the delimiter ends the text. The delimiter alone is
// an empty line of the text, but where no line follows, or a separator or
// "end": then it ends the text, after an empty line or none, which the
// switch prints alike.
func (p *parser) bodyLine(line string, after []string) {
	b := p.body
	last, closed := strings.CutSuffix(line, b.delim)
	if line == b.delim && b.node.Type.mark == "" {
		next := ""
		for _, a := range after {
			if next = strings.TrimSpace(a); next != "" {
				break
			}
		}
		closed = next == "" || next == separatorLine || next == endLine
	}
	b.lines = append(b.lines, last)
	if closed {
		b.tree[b.node.Name] = textValue(b.lines)
		p.body = nil
	}
}

// Parse reads configuration text as the switch prints it, up to its "end"
// line. Lines without a command in the grammar are returned, not dropped,
// but for those of a block the switch keeps for itself (Node.Own).
func Parse(root *Node, text string) (Tree, []Unparsed) {
	tree := Tree{}
	p := &parser{stack: []mode{{node: root, tree: tree}}}
	var unparsed []Unparsed
	// unknown tells that the last line outside every block had no command:
	// the indented lines after it are those of a block the grammar lacks.
	unknown := false
	// own tells that the last line outside every block opened a block the
	// switch keeps for itself.
	own := false
	lines := strings.Split(text, "\n")
	for i, raw := range lines {
		raw = strings.TrimRight(raw, "\r")
		line := strings.TrimSpace(raw)
		if b := p.body; b != nil {
			p.bodyLine(line, lines[i+1:])
			continue
		}
		indent := len(raw) - len(strings.TrimLeft(raw, " "))
		if line == "" {
			continue
		}
		// The switch prints the separator between sections only.
		if line == separatorLine {
			p.stack, unknown, own = p.stack[:1], false, false
			continue
		}
		if line == endLine && indent == 0 {
			break
		}
		if indent == 0 {
			own = slices.ContainsFunc(root.Own, func(start string) bool { return strings.HasPrefix(line, start) })
		}
		if own {
			p.stack, unknown = p.stack[:1], false
			continue
		}
		if unknown && indent > 0 {
			unparsed = append(unparsed, Unparsed{Line: i + 1, Mode: p.top().node.path(), Text: raw})
			continue
		}
		known := p.line(strings.Fields(line), line, indent)
		if !known {
			unparsed = append(unparsed, Unparsed{Line: i + 1, Mode: p.top().node.path(), Text: raw})
		}
		if indent == 0 {
			unknown = !known
		}
	}
	p.spread()
	return tree, unparsed
}

func (p *parser) top() *mode { return &p.stack[len(p.stack)-1] }

func (p *parser) line(words []string, line string, indent int) bool {
	p.raw = line
	for len(p.stack) > 1 {
		cur := p.top()
		if cur.node.Exit != "" && line == cur.node.Exit {
			p.stack = p.stack[:len(p.stack)-1]
			return true
		}
		if indent >= cur.indent {
			break
		}
		p.stack = p.stack[:len(p.stack)-1]
	}
	cur := p.top()
	if p.try(cur.node, func() Tree { return cur.tree }, words, indent) {
		return true
	}
	return len(p.stack) == 1 && indent > 0 && p.headless(cur.node, cur.tree, words, indent)
}

// headless takes an indented line outside every block as a line of a block
// of g whose line the switch leaves out (Headless), and enters the block.
func (p *parser) headless(g *Node, t Tree, words []string, indent int) bool {
	for _, c := range g.Children {
		switch {
		case c.Cmd == "" && c.Kind == KContainer:
			if p.headless(c, subtree(t, c.Name), words, indent) {
				return true
			}
			if sub, ok := t[c.Name].(Tree); ok && len(sub) == 0 {
				delete(t, c.Name)
			}
		case c.Kind == KContainer && c.Cmd != "" && c.block() && holdsHeadless(c):
			var sub Tree
			made := false
			if s, ok := t[c.Name].(Tree); ok {
				sub = s
			} else {
				sub, made = Tree{}, true
			}
			if p.try(c, func() Tree { return sub }, words, indent) {
				t[c.Name] = sub
				p.stack = append(p.stack, mode{node: c, tree: sub, indent: indent})
				return true
			}
			if made {
				delete(t, c.Name)
			}
		}
	}
	return false
}

// holdsHeadless reports whether a line below n is Headless.
func holdsHeadless(n *Node) bool {
	return slices.ContainsFunc(n.Children, func(c *Node) bool {
		return c.Headless || (c.Cmd == "" && c.Kind == KContainer && holdsHeadless(c))
	})
}

// try matches the line against the commands of g. tree yields the tree of
// g and is called only on a match, so that no empty containers appear.
func (p *parser) try(g *Node, tree func() Tree, words []string, indent int) bool {
	for _, c := range g.Children {
		if c.Unset != "" && p.raw == c.Unset {
			return true
		}
		switch {
		case c.Cmd == "" && c.Kind == KContainer:
			sub := func() Tree { return subtree(tree(), c.Name) }
			if p.try(c, sub, words, indent) {
				return true
			}
		case c.Cmd == "" && c.Kind == KList:
			for _, leaf := range c.Children {
				if leaf.Cmd == "" {
					continue
				}
				if vals, neg, ok := matchNode(leaf, words, p.raw); ok {
					setLeaf(leaf, entry(tree(), c, vals), vals, neg)
					return true
				}
			}
		case c.Cmd == "":
		case c.Body && c.Cmd != "":
			if d, ok := c.opens(words); ok {
				p.body = &body{node: c, tree: tree(), delim: d}
				return true
			}
			fallthrough
		default:
			if keys, ok := c.run(words, c.Runs); ok {
				for _, k := range keys {
					entry(tree(), c, map[string]any{c.Keys[0]: k})
				}
				return true
			}
			if keys, ok := c.run(words, c.Joins); ok {
				t := tree()
				for _, k := range keys {
					entry(t, c, map[string]any{c.Keys[0]: k})
				}
				p.joins = append(p.joins, join{list: c, in: t, keys: keys})
				p.stack = append(p.stack, mode{node: c, tree: entry(t, c, map[string]any{c.Keys[0]: keys[0]}), indent: indent + c.Indent})
				return true
			}
			vals, neg, ok := matchNode(c, words, p.raw)
			if !ok && c.moreToks != nil {
				if more, went := c.bind(c.moreToks, words, p.raw); went {
					t := tree()
					old, _ := t[c.Name].([]string)
					t[c.Name] = append(old, more[""].([]string)...)
					return true
				}
			}
			if first, opens := c.opensWith(p.raw); !ok && opens {
				p.body = &body{node: c, tree: tree(), delim: c.Type.mark, lines: []string{first}}
				return true
			}
			if !ok {
				continue
			}
			switch c.Kind {
			case KContainer, KList:
				var sub Tree
				if c.Kind == KList {
					sub = entry(tree(), c, vals)
				} else {
					sub = subtree(tree(), c.Name)
				}
				for name, v := range vals {
					sub[name] = v
				}
				if c.block() {
					p.stack = append(p.stack, mode{node: c, tree: sub, indent: indent + c.Indent})
				}
			default:
				setLeaf(c, tree(), vals, neg)
			}
			return true
		}
	}
	return false
}

// matchNode matches words, those of line raw, against c's command. The
// values are keyed by leaf name, the node's own value by "". neg is set for
// the "no" form of a KBool.
func matchNode(c *Node, words []string, raw string) (vals map[string]any, neg, ok bool) {
	if c.Kind == KBool && len(words) > 1 && words[0] == negation {
		neg, words = true, words[1:]
	}
	vals, ok = c.bind(c.toks, words, raw)
	return vals, neg, ok
}

// rawTail is the end of line that holds its last n words, as typed.
func rawTail(line string, n int) string {
	line = strings.TrimRight(line, " \t")
	i := len(line)
	for ; n > 0 && i > 0; n-- {
		i = strings.LastIndexAny(line[:i], " \t") + 1
		if n > 1 {
			i = len(strings.TrimRight(line[:i], " \t"))
		}
	}
	return line[i:]
}

// bind matches words, those of line raw, against toks, a template of n, and
// parses the values. A value of a type that keeps its blanks is taken from
// raw.
func (n *Node) bind(toks []tok, words []string, raw string) (map[string]any, bool) {
	take := func(name string, words []string) (int, bool) {
		leaf := n.scope(name)
		if leaf.Kind == KFlag {
			return 0, true
		}
		w := leaf.Type.width(words)
		if w == 0 {
			return 0, false
		}
		if leaf.Kind == KLeafList && leaf.Ranges != nil {
			_, err := leaf.Ranges.Parse(words[:w])
			return w, err == nil
		}
		_, err := leaf.Type.parse(words[:w])
		return w, err == nil
	}
	bounds, ok := match(toks, words, take)
	if !ok {
		return nil, false
	}
	vals := map[string]any{}
	for i, b := range bounds {
		leaf := n.scope(b.name)
		if i == len(bounds)-1 && !b.rest && leaf.Kind != KFlag && leaf.Type.blanks && raw != "" {
			if tail := rawTail(raw, len(b.words)); slices.Equal(strings.Fields(tail), b.words) {
				b.words = []string{tail}
			}
		}
		v, err := parseBound(leaf, b)
		if err != nil {
			return nil, false
		}
		vals[b.name] = v
	}
	for _, k := range n.Keys {
		if _, ok := vals[k]; !ok {
			if leaf := n.Child(k); leaf != nil && cmp.Or(leaf.Unprinted, leaf.Implied) != "" {
				vals[k] = cmp.Or(leaf.Unprinted, leaf.Implied)
			}
		}
	}
	return vals, true
}

func parseBound(leaf *Node, b bound) (any, error) {
	if leaf.Kind == KFlag {
		return true, nil
	}
	if leaf.Ranges != nil && leaf.Kind == KLeafList {
		return leaf.Ranges.Parse(b.words)
	}
	if !b.rest {
		return leaf.Type.parse(b.words)
	}
	out := make([]string, 0, len(b.words))
	for _, w := range b.words {
		v, err := leaf.Type.parse([]string{w})
		if err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, nil
}

// setLeaf stores what a leaf's own command line says into tree.
func setLeaf(c *Node, tree Tree, vals map[string]any, neg bool) {
	for name, v := range vals {
		if name != "" {
			tree[name] = v
		}
	}
	switch c.Kind {
	case KFlag:
		tree[c.Name] = true
	case KBool:
		tree[c.Name] = !neg
	case KLeafList:
		if one, ok := vals[""].(string); ok {
			old, _ := tree[c.Name].([]string)
			tree[c.Name] = append(old, one)
		} else {
			tree[c.Name] = vals[""]
		}
	default:
		tree[c.Name] = vals[""]
	}
}

func subtree(t Tree, name string) Tree {
	sub, ok := t[name].(Tree)
	if !ok {
		sub = Tree{}
		t[name] = sub
	}
	return sub
}

// entry finds the entry of list whose keys are in vals, or appends one.
func entry(t Tree, list *Node, vals map[string]any) Tree {
	entries, _ := t[list.Name].([]Tree)
	for _, e := range entries {
		same := true
		for _, k := range list.Keys {
			same = same && e[k] == vals[k]
		}
		if same {
			return e
		}
	}
	e := Tree{}
	for _, k := range list.Keys {
		e[k] = vals[k]
	}
	t[list.Name] = append(entries, e)
	return e
}

// run reads words as the line of a list that prints entries together, as
// the ranges r (Runs, Joins), naming more than one: their keys.
func (n *Node) run(words []string, r Ranges) ([]string, bool) {
	if r == nil || len(words) != len(n.toks) {
		return nil, false
	}
	last := len(words) - 1
	for i, t := range n.toks[:last] {
		if words[i] != t.lit {
			return nil, false
		}
	}
	keys, err := r.Parse(words[last:])
	return keys, err == nil && len(keys) > 1
}
