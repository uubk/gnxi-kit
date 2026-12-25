package conf

import (
	"maps"
	"reflect"
	"regexp"
	"slices"
	"strings"
)

type renderer struct {
	lines []string
	// later is the node printed after another top-level node than its
	// own, while it is.
	later *Node
}

// Render writes tree as configuration text in the order of the grammar,
// which is the order the switch prints.
func Render(root *Node, tree Tree) string {
	r := &renderer{}
	section := func(print func()) {
		before := len(r.lines)
		print()
		if len(r.lines) > before {
			r.lines = append(r.lines, separatorLine)
		}
	}
	for _, c := range root.Children {
		if c.AfterSibling != "" && r.prints(root.Child(c.AfterSibling), tree, 0) {
			continue
		}
		section(func() { r.node(c, tree, 0) })
		if r.prints(c, tree, 0) {
			for _, d := range root.Children {
				if d.AfterSibling == c.Name {
					section(func() { r.node(d, tree, 0) })
				}
			}
		}
		for _, d := range printedAfter(root, c.Name) {
			if holder, ok := holderOf(d, tree); ok {
				section(func() {
					r.later = d
					r.node(d, holder, 0)
					r.later = nil
				})
			}
		}
	}
	r.lines = append(r.lines, endLine)
	return strings.Join(r.lines, "\n") + "\n"
}

// printedAfter is the nodes below grouping containers of n printed after
// the top-level node top.
func printedAfter(n *Node, top string) []*Node {
	var out []*Node
	for _, c := range n.Children {
		switch {
		case c.After == top:
			out = append(out, c)
		case c.Cmd == "" && c.Kind == KContainer:
			out = append(out, printedAfter(c, top)...)
		}
	}
	return out
}

// holderOf is the tree of tree, the whole configuration, that holds n.
func holderOf(n *Node, tree Tree) (Tree, bool) {
	if n.parent.parent == nil {
		return tree, true
	}
	t, ok := holderOf(n.parent, tree)
	if !ok {
		return nil, false
	}
	sub, ok := t[n.parent.Name].(Tree)
	return sub, ok
}

func (r *renderer) emit(indent int, words []string) {
	r.lines = append(r.lines, strings.Repeat(" ", indent)+strings.Join(words, " "))
}

// prints reports whether child c of tree prints a line; nil prints none.
func (r *renderer) prints(c *Node, tree Tree, indent int) bool {
	if c == nil {
		return false
	}
	before := len(r.lines)
	r.node(c, tree, indent)
	some := len(r.lines) > before
	r.lines = r.lines[:before]
	return some
}

func (r *renderer) children(g *Node, tree Tree, indent int) {
	for _, c := range g.Children {
		if c.AfterSibling != "" && r.prints(g.Child(c.AfterSibling), tree, indent) {
			continue
		}
		before := len(r.lines)
		r.node(c, tree, indent)
		if len(r.lines) == before {
			continue
		}
		for _, d := range g.Children {
			if d.AfterSibling == c.Name {
				r.node(d, tree, indent)
			}
		}
	}
}

// node writes child c of the container or entry held in tree, or the line
// the switch prints where tree holds nothing of it (Unset).
func (r *renderer) node(c *Node, tree Tree, indent int) {
	if c.After != "" && r.later != c {
		return
	}
	before := len(r.lines)
	r.held(c, tree, indent)
	if len(r.lines) == before && c.Unset != "" {
		r.emit(indent, []string{c.Unset})
	}
}

// held writes what tree holds of its child c.
func (r *renderer) held(c *Node, tree Tree, indent int) {
	switch c.Kind {
	case KContainer:
		sub, ok := tree[c.Name].(Tree)
		switch {
		case c.Cmd == "":
			// Without the container, the lines of what it lacks (Unset).
			r.children(c, sub, indent)
		case ok:
			r.block(c, sub, indent)
		}
	case KList:
		entries, _ := tree[c.Name].([]Tree)
		var run []string
		flush := func() {
			if len(run) == 0 {
				return
			}
			if words, ok := c.words(c.toks, Tree{c.Keys[0]: strings.Join(c.Runs.Format(run), " ")}, nil); ok {
				r.emit(indent, words)
			}
			run = nil
		}
		if c.Joins != nil {
			r.joined(c, entries, indent)
			return
		}
		for _, e := range entries {
			switch {
			case c.Runs != nil && c.bare(e):
				key, _ := e[c.Keys[0]].(string)
				run = append(run, key)
			case c.Cmd == "":
				r.children(c, e, indent)
			default:
				flush()
				r.block(c, e, indent)
			}
		}
		flush()
	case KLeaf:
		if c.Body {
			r.body(c, tree, indent)
			return
		}
		fallthrough
	default:
		for _, words := range leafLines(c, tree, indent) {
			r.emit(indent, words)
		}
	}
}

// joined writes the entries of list c, which joins those of the same
// content (Joins): each block names the keys of its entries.
func (r *renderer) joined(c *Node, entries []Tree, indent int) {
	key := c.Keys[0]
	content := func(e Tree) Tree {
		rest := maps.Clone(e)
		delete(rest, key)
		return rest
	}
	done := make([]bool, len(entries))
	for i, e := range entries {
		if done[i] {
			continue
		}
		var keys []string
		for j := i; j < len(entries); j++ {
			if !done[j] && reflect.DeepEqual(content(e), content(entries[j])) {
				k, _ := entries[j][key].(string)
				keys, done[j] = append(keys, k), true
			}
		}
		block := maps.Clone(e)
		block[key] = strings.Join(c.Joins.Format(keys), " ")
		r.block(c, block, indent)
	}
}

// body writes leaf c, which has a Body, as the switch prints it. The lines
// of the text stand without indentation.
func (r *renderer) body(c *Node, tree Tree, indent int) {
	v, ok := tree[c.Name].(string)
	if !ok {
		return
	}
	if mark := c.Type.mark; mark != "" {
		if !strings.Contains(v, "\n") {
			r.emit(indent, c.header(mark+v+mark))
			return
		}
		r.emit(indent, c.header(mark))
		r.lines = append(r.lines, markedLines(v, mark)...)
		return
	}
	d, ok := delimiter(v)
	if !ok {
		return
	}
	r.emit(indent, c.header(d))
	r.lines = append(r.lines, textLines(v, d)...)
}

// header is the line of a leaf with a Body with mark, a delimiter, in place
// of the text: the line the switch prints before the text, and the line
// that opens a text of several lines.
func (n *Node) header(mark string) []string {
	words, _ := fill(n.toks, func(name string) ([]string, bool) {
		return []string{mark}, name == ""
	})
	return words
}

func (r *renderer) block(c *Node, sub Tree, indent int) {
	words, ok := c.words(c.toks, sub, nil)
	if !ok {
		return
	}
	if !c.headless(sub) {
		r.emit(indent, words)
	}
	r.children(c, sub, indent+c.Indent)
	if c.Exit != "" {
		r.emit(indent, []string{c.Exit})
	}
}

// leafLines is the command lines of leaf c of tree, printed indent deep,
// none when the switch would print none.
func leafLines(c *Node, tree Tree, indent int) [][]string {
	if c.Cmd == "" {
		return nil
	}
	line := func(own any, neg bool) [][]string {
		words, ok := c.words(c.toks, tree, own)
		if !ok {
			return nil
		}
		if neg {
			words = append([]string{negation}, words...)
		}
		return [][]string{words}
	}
	switch c.Kind {
	case KFlag:
		if on, _ := tree[c.Name].(bool); on {
			return line(nil, false)
		}
	case KBool:
		if v, ok := tree[c.Name].(bool); ok && v != c.Default {
			return line(nil, !v)
		}
	case KLeafList:
		if c.moreToks != nil {
			return c.wrapped(tree, indent)
		}
		if !c.PerLine {
			return line(tree[c.Name], false)
		}
		values, _ := tree[c.Name].([]string)
		var out [][]string
		for _, v := range values {
			out = append(out, line(v, false)...)
		}
		return out
	default:
		return line(tree[c.Name], false)
	}
	return nil
}

// wrapped is the lines of leaf-list n of tree, which goes on on lines of
// More: each holds the items that fit Width, and one at least.
func (n *Node) wrapped(tree Tree, indent int) [][]string {
	values, _ := tree[n.Name].([]string)
	var out [][]string
	var held []string
	toks := n.toks
	for _, item := range n.Ranges.(Itemized).Items(values) {
		with, _ := n.words(toks, tree, slices.Concat(held, item))
		if len(held) > 0 && indent+len(strings.Join(with, " ")) > n.Width {
			words, _ := n.words(toks, tree, held)
			out, held, toks = append(out, words), nil, n.moreToks
		}
		held = append(held, item...)
	}
	if words, ok := n.words(toks, tree, held); ok {
		out = append(out, words)
	}
	return out
}

// words fills toks, a template of n. tree is the block itself for a
// container or a list, and the tree that holds n for a leaf, whose own
// value is own.
func (n *Node) words(toks []tok, tree Tree, own any) ([]string, bool) {
	return fill(toks, func(name string) ([]string, bool) {
		if name == "" {
			return formatValue(n, own)
		}
		leaf := n.scope(name)
		return formatValue(leaf, tree[leaf.Name])
	})
}

// formatValue is the words of v, a value of leaf.
func formatValue(leaf *Node, v any) ([]string, bool) {
	switch v := v.(type) {
	case bool:
		// A flag in the line of its parent takes no word of its own.
		return nil, v && leaf.Kind == KFlag
	case string:
		// A key at its default is left out of the line, as the switch
		// prints it.
		if leaf.Unprinted != "" && v == leaf.Unprinted && leaf.parent != nil && slices.Contains(leaf.parent.Keys, leaf.Name) {
			return nil, false
		}
		return leaf.Type.format(v), true
	case []string:
		if len(v) == 0 {
			return nil, false
		}
		if leaf.Ranges != nil {
			return leaf.Ranges.Format(v), true
		}
		var out []string
		for _, one := range v {
			out = append(out, leaf.Type.format(one)...)
		}
		return out, true
	}
	return nil, false
}

// Line is the command line that gives n the value own, or with negate the
// line that takes it away: Remove, or "no" before the command. tree is the
// block itself for a container or a list, and the tree that holds n for a
// leaf. own is a string, a []string, or nil for a node without a value. A
// text of several lines has no line of its own (see Command).
func (n *Node) Line(tree Tree, own any, negate bool) (string, bool) {
	c, ok := n.Command(tree, own, negate)
	if !ok || len(c.Continuation) > 0 {
		return "", false
	}
	return c.Line, true
}

// Command is what is typed for one line of the grammar.
type Command struct {
	Line string
	// Continuation is the lines typed after Line for a text of several
	// lines, without a prompt between: Line ends with a delimiter the text
	// lacks, and the last line of the text ends with it too.
	Continuation []string
	// Secrets are the values of Secret leaves the lines hold, as typed;
	// a mask or an encrypted value, which the switch prints as it is, is
	// none.
	Secrets []string
}

// Command is Line with the lines that follow it and the secrets it holds.
func (n *Node) Command(tree Tree, own any, negate bool) (Command, bool) {
	toks := n.toks
	if negate && n.removeToks != nil {
		toks = n.removeToks
	}
	if len(toks) == 0 {
		return Command{}, false
	}
	// The ICX6430 refuses a text with a blank between two delimiters on
	// the line ("Invalid input -> one line$"), and answers one without as
	// the line that opens a text of several lines: a text is typed after
	// the line that opens it.
	if v, _ := own.(string); n.Body && !negate && v != "" && (n.Type.mark == "" || strings.Contains(v, "\n")) {
		return n.text(v)
	}
	var c Command
	words, ok := fill(toks, func(name string) ([]string, bool) {
		leaf, v := n, own
		if name != "" {
			leaf = n.scope(name)
			v = tree[leaf.Name]
		}
		if negate && leaf.Implied != "" && v == leaf.Implied {
			return nil, false
		}
		w, ok := formatValue(leaf, v)
		if s := strings.Join(w, " "); ok && leaf.Secret && s != "" && s != leaf.Mask && !leaf.Type.isEncrypted(s) {
			c.Secrets = append(c.Secrets, s)
		}
		return w, ok
	})
	if !ok {
		return Command{}, false
	}
	if negate && n.removeToks == nil {
		words = append([]string{negation}, words...)
	}
	// A gap is printed, not typed.
	words = slices.DeleteFunc(words, func(w string) bool { return w == "" })
	c.Line = strings.Join(words, " ")
	return c, true
}

// text is the command of leaf n, which has a Body, for v, a text of
// several lines.
func (n *Node) text(v string) (Command, bool) {
	d, ok := delimiter(v)
	if !ok {
		return Command{}, false
	}
	lines := strings.Split(v, "\n")
	lines[len(lines)-1] += d
	return Command{Line: strings.Join(n.header(d), " "), Continuation: lines}, true
}

// Mode is the mode the prompt shows inside block n with the keys of tree,
// in the blocks outer, innermost last; empty when the grammar does not name
// it. Prompt is a template: a key in braces is that of n, or else of the
// innermost of outer that has it; a "*" in it stays, for a word the grammar
// does not know.
func (n *Node) Mode(tree Tree, outer ...Tree) string {
	return promptRE.ReplaceAllStringFunc(n.Prompt, func(m string) string {
		name := m[1 : len(m)-1]
		if v, ok := tree[name].(string); ok {
			return v
		}
		for _, t := range slices.Backward(outer) {
			if v, ok := t[name].(string); ok {
				return v
			}
		}
		return m
	})
}

// promptRE finds a key in a template of Prompt.
var promptRE = regexp.MustCompile(`\{[a-z-]+\}`)

// Block reports whether the line of n enters a mode.
func (n *Node) Block() bool { return n.Cmd != "" && n.branch() && n.block() }

// headless reports whether block t of n holds lines and only lines the
// switch prints without the line of the block (Headless).
func (n *Node) headless(t Tree) bool {
	some := false
	var all func(g *Node, t Tree) bool
	all = func(g *Node, t Tree) bool {
		for _, c := range g.Children {
			v, ok := t[c.Name]
			switch {
			case !ok:
			case c.Cmd == "" && c.Kind == KContainer:
				if sub, _ := v.(Tree); !all(c, sub) {
					return false
				}
			case !c.Headless:
				return false
			default:
				some = true
			}
		}
		return true
	}
	return all(n, t) && some
}
