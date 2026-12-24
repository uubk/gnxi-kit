package conf

import (
	"cmp"
	"errors"
	"fmt"
	"reflect"
	"regexp"
	"slices"
	"strings"
)

const exitLine = "exit"

var (
	// ErrNoCommand reports a line the mode has no command for.
	ErrNoCommand = errors.New("no such command")
	// ErrRefused reports a command the configuration does not take.
	ErrRefused = errors.New("refused")
	// ErrMaskedKey reports a line that names a list entry by the mask of a
	// secret key: the switch prints every such key so, and no line can
	// name the entry it holds.
	ErrMaskedKey = errors.New("names an entry by the mask of its secret key")
)

func refuse(format string, args ...any) error {
	return fmt.Errorf("%w: %s", ErrRefused, fmt.Sprintf(format, args...))
}

// PrintedError is a refusal in the words the switch prints it with.
type PrintedError struct{ Text string }

func (e *PrintedError) Error() string { return e.Text }

// Is makes a PrintedError an ErrRefused.
func (e *PrintedError) Is(target error) bool { return target == ErrRefused }

// Ignored is what Admits returns for a line the switch takes and does not
// apply: it prints Text, a warning or nothing, and holds what it held.
type Ignored struct{ Text string }

func (e *Ignored) Error() string { return "ignored: " + e.Text }

// Config is a configuration that changes one command line at a time, by
// the rules the grammar states for the switch: a value that is not marked
// Overwrite takes a removal before another one, a value already in a list
// is a duplicate, a line a block keeps (Keeps) changes nothing, a removal
// of a value names what is there, a removal of a block or entry that is not
// there changes nothing, a node with Clears drops what it names, and one
// with Admits takes only what it admits. The separator line changes
// nothing.
type Config struct {
	root *Node
	tree Tree
}

// NewConfig starts from a normalized copy of tree.
func NewConfig(root *Node, tree Tree) *Config {
	return &Config{root: root, tree: Normalize(root, tree)}
}

// Tree is the configuration as the commands left it. It is the tree the
// Config works on: read it, do not change it.
func (c *Config) Tree() Tree { return c.tree }

// Text is the configuration the way the switch prints it.
func (c *Config) Text() string {
	t := Normalize(c.root, c.tree)
	printed(c.root, t)
	return Render(c.root, t)
}

// Cursor is a place in config mode: the blocks entered so far.
type Cursor struct {
	cfg   *Config
	stack []level
	// text is the text of several lines being typed, nil when none is.
	text *openText
}

type level struct {
	node *Node
	tree Tree
}

// Cursor starts at the top of config mode.
func (c *Config) Cursor() *Cursor { return &Cursor{cfg: c} }

// Depth counts the blocks the cursor is in.
func (k *Cursor) Depth() int { return len(k.stack) }

// Block is the innermost block the cursor is in; nil at the top.
func (k *Cursor) Block() (*Node, Tree) {
	if len(k.stack) == 0 {
		return nil, nil
	}
	top := k.stack[len(k.stack)-1]
	return top.node, top.tree
}

// Mode is the mode the innermost block shows (Node.Mode), empty at the top
// and where the grammar does not name it.
func (k *Cursor) Mode() string {
	if len(k.stack) == 0 {
		return ""
	}
	outer := make([]Tree, len(k.stack)-1)
	for i, lv := range k.stack[:len(k.stack)-1] {
		outer[i] = lv.tree
	}
	top := k.stack[len(k.stack)-1]
	return top.node.Mode(top.tree, outer...)
}

// Reset returns to the top of config mode and drops a text being typed.
func (k *Cursor) Reset() { k.stack, k.text = nil, nil }

func (k *Cursor) level(depth int) level {
	if depth == 0 {
		return level{node: k.cfg.root, tree: k.cfg.tree}
	}
	return k.stack[depth-1]
}

// Effect is what a line did.
type Effect struct {
	// Node is what the line sets or removes; nil for a line that closes a
	// block or is empty.
	Node *Node
	// Removal marks the removal form of the line.
	Removal bool
	// Value is the value the line gives a leaf, nil for a removal.
	Value any
	// Cleared reports that the line made the switch drop other
	// configuration.
	Cleared bool
	// Opens marks a line that opens a text of several lines of Node.
	Opens bool
	// Ignored is what the switch prints for a line it takes and ignores
	// (Ignored), nil for another line.
	Ignored *Ignored
	// Left is the block a removal left for the mode outside it (Leaves),
	// nil where the line stays in its mode.
	Left Tree
}

// NoteBlock is the block a note of the line is printed for: the one it
// left, or else block, the innermost one after it.
func (e Effect) NoteBlock(block Tree) Tree {
	if e.Left != nil {
		return e.Left
	}
	return block
}

// Note is what the line may print when it succeeds.
func (e Effect) Note() Note {
	switch {
	case e.Ignored != nil:
		text := e.Ignored.Text
		return Note{Lines: []*regexp.Regexp{regexp.MustCompile("^" + regexp.QuoteMeta(text) + "$")},
			Print: func(string, Tree) string { return text }}
	case e.Node == nil:
		return Note{}
	case e.Opens:
		return e.Node.OpenNotes
	case e.Removal:
		return e.Node.RemoveNotes
	}
	return e.Node.Notes
}

// Line runs one line. A line that enters a block is also taken from inside
// another block. A line that fails leaves the configuration as it was.
// While a text of several lines is open (InText), a line is the next line
// of the text.
func (k *Cursor) Line(text string) (Effect, error) {
	if k.text != nil {
		return k.textLine(text)
	}
	raw := strings.TrimSpace(text)
	words := strings.Fields(raw)
	if len(words) == 0 {
		return Effect{}, nil
	}
	text = strings.Join(words, " ")
	if text == separatorLine {
		return Effect{}, nil
	}
	if n := len(k.stack); n > 0 && (text == exitLine || text == k.stack[n-1].node.Exit) {
		k.stack = k.stack[:n-1]
		return Effect{}, nil
	}
	for depth := len(k.stack); depth >= 0; depth-- {
		lv := k.level(depth)
		h, ok := find(lv.node, func(bool) Tree { return lv.tree }, words, raw)
		if !ok {
			continue
		}
		if depth < len(k.stack) && (h.neg || !h.node.Block()) {
			break
		}
		if h.opens != "" {
			k.text = &openText{hit: h, depth: depth, mode: lv.tree}
			return Effect{Node: h.node, Opens: true}, nil
		}
		cleared, err := k.apply(h, depth, lv.tree)
		if ig := (*Ignored)(nil); errors.As(err, &ig) {
			return Effect{Node: h.node, Ignored: ig}, nil
		}
		if err != nil {
			return Effect{}, err
		}
		e := Effect{Node: h.node, Removal: h.neg, Cleared: cleared}
		if !h.neg {
			e.Value = h.vals[""]
		}
		if h.neg && h.node.Leaves != nil && depth > 0 && depth == len(k.stack) && h.node.Leaves(lv.tree) {
			e.Left = lv.tree
			k.stack = k.stack[:depth-1]
		}
		return e, nil
	}
	return Effect{}, fmt.Errorf("%w: %s", ErrNoCommand, text)
}

// hit is a line matched to a node.
type hit struct {
	node *Node
	// list is the list without a command that node is a leaf of.
	list *Node
	// holder yields the tree that holds node, or list when set; with
	// create it builds the grouping containers on the way.
	holder func(create bool) Tree
	vals   map[string]any
	// neg marks the removal form.
	neg bool
	// opens is the delimiter of a text of several lines the line opens.
	opens string
}

func find(g *Node, holder func(create bool) Tree, words []string, raw string) (hit, bool) {
	for _, c := range g.Children {
		switch {
		case c.Cmd == "" && c.Kind == KContainer:
			sub := func(create bool) Tree {
				parent := holder(create)
				if t, ok := parent[c.Name].(Tree); ok || parent == nil || !create {
					return t
				}
				return subtree(parent, c.Name)
			}
			if h, ok := find(c, sub, words, raw); ok {
				return h, true
			}
		case c.Cmd == "" && c.Kind == KList:
			if vals, ok := c.bind(c.removeToks, words, raw); ok && c.removeToks != nil {
				return hit{node: c, holder: holder, vals: vals, neg: true}, true
			}
			for _, leaf := range c.Children {
				if vals, neg, ok := matchLine(leaf, words, raw); ok {
					return hit{node: leaf, list: c, holder: holder, vals: vals, neg: neg}, true
				}
			}
		default:
			if d, ok := c.opensOnOneLine(words); ok {
				return hit{node: c, holder: holder, opens: d}, true
			}
			if vals, neg, ok := matchLine(c, words, raw); ok {
				return hit{node: c, holder: holder, vals: vals, neg: neg}, true
			}
			if d, ok := c.opens(words); ok {
				return hit{node: c, holder: holder, opens: d}, true
			}
		}
	}
	return hit{}, false
}

// matchLine matches words, those of line raw, against the command of c or
// its removal.
func matchLine(c *Node, words []string, raw string) (vals map[string]any, neg, ok bool) {
	if c.Cmd == "" {
		return nil, false, false
	}
	if vals, ok := c.bind(c.toks, words, raw); ok {
		return vals, false, true
	}
	if c.removeToks != nil {
		vals, ok = c.bind(c.removeToks, words, raw)
		return vals, true, ok
	}
	if words[0] != negation {
		return nil, false, false
	}
	vals, ok = c.bind(c.toks, words[1:], raw)
	return vals, true, ok
}

func (k *Cursor) apply(h hit, depth int, mode Tree) (cleared bool, err error) {
	c := h.node
	if list := cmp.Or(h.list, listOf(c)); list != nil {
		for _, key := range list.Keys {
			if leaf := list.Child(key); leaf.Secret && h.vals[key] == leaf.Mask {
				return false, fmt.Errorf("%w: %w: %s %s", ErrRefused, ErrMaskedKey, list.path(), leaf.Mask)
			}
		}
	}
	if c.AdmitsRemoval != nil && h.neg {
		if err := c.AdmitsRemoval(k.cfg.tree); err != nil {
			return false, err
		}
	}
	if c.Admits != nil && !h.neg && c.branch() {
		if err := c.Admits(c, k.cfg.tree, mode, Tree(h.vals)); err != nil {
			return false, err
		}
	}
	switch {
	case c.ReadOnly:
		return false, refuse("%s is read-only", c.path())
	case c.branch() && c.Cmd == "":
		holder := h.holder(false)
		entries, _ := holder[c.Name].([]Tree)
		// The ICX6430 takes "no vlan <id>" for a VLAN it lacks; any entry
		// or block is taken to go the same way, but for a list that names
		// the error it refuses that with (RemoveAbsent). A removal of a value it
		// lacks is refused, untried.
		i := entryIndex(entries, c, h.vals)
		switch {
		case i >= 0:
			setEntries(holder, c, slices.Delete(slices.Clone(entries), i, i+1))
		case c.RemoveAbsent != "":
			return false, &PrintedError{Text: c.RemoveAbsent}
		}
		return false, nil
	case c.branch():
		block, err := enter(h, k.cfg.tree)
		if ig := (*Ignored)(nil); err != nil && !errors.As(err, &ig) {
			return false, err
		}
		k.stack = k.stack[:depth]
		if block != nil && c.block() {
			k.stack = append(k.stack, level{node: c, tree: block})
		}
		return false, err
	}
	// A line that sets a Bool back to its default is not admitted either.
	back := h.neg != (c.Kind == KBool && c.Default)
	if c.Admits != nil && !back && !c.branch() {
		if err := c.Admits(c, k.cfg.tree, mode, h.vals[""]); err != nil {
			return false, err
		}
	}
	changed, err := setValue(h)
	if err != nil || !changed || len(c.Clears) == 0 {
		return false, err
	}
	for _, name := range c.Clears {
		delete(mode, name)
	}
	return true, nil
}

// listOf is n when it is a list, nil otherwise.
func listOf(n *Node) *Node {
	if n.Kind == KList {
		return n
	}
	return nil
}

func entryIndex(entries []Tree, list *Node, vals Tree) int {
	return slices.IndexFunc(entries, func(e Tree) bool {
		for _, key := range list.Keys {
			if e[key] != vals[key] {
				return false
			}
		}
		return true
	})
}

func setEntries(holder Tree, list *Node, entries []Tree) {
	if len(entries) == 0 {
		delete(holder, list.Name)
		return
	}
	holder[list.Name] = entries
}

// enter creates, changes or removes the block h names and returns its
// tree, nil after a removal. A new block, and one whose line overwrites
// its values, holds what the switch fills in (Fills); top is the whole
// configuration. A line the block keeps (Keeps) returns the block and an
// *Ignored.
func enter(h hit, top Tree) (Tree, error) {
	c := h.node
	holder := h.holder(!h.neg)
	var block Tree
	entries, _ := holder[c.Name].([]Tree)
	i := -1
	if c.Kind == KList {
		if i = entryIndex(entries, c, h.vals); i >= 0 {
			block = entries[i]
		}
	} else {
		block, _ = holder[c.Name].(Tree)
	}
	if h.neg {
		switch {
		case block == nil && c.RemoveAbsent != "":
			return nil, &PrintedError{Text: c.RemoveAbsent}
		case block == nil:
		case c.Fixed(block):
			return nil, refuse("%s cannot be removed", c.path())
		case c.Kind == KList:
			setEntries(holder, c, slices.Delete(slices.Clone(entries), i, i+1))
		default:
			delete(holder, c.Name)
		}
		return nil, nil
	}
	if block != nil {
		if c.Repeat == RepeatRefused && !c.block() && sameValues(block, h.vals) {
			return nil, refuse("%s exists already", c.path())
		}
		if c.Keeps != nil && c.Keeps(block, h.vals) {
			return block, &Ignored{}
		}
		if err := header(c, block, h.vals); err != nil {
			return nil, err
		}
		if c.Overwrite && c.Fills != nil {
			c.Fills(top, block)
		}
		return block, nil
	}
	block = Tree{}
	for name, v := range h.vals {
		block[name] = v
	}
	if c.Fills != nil {
		c.Fills(top, block)
	}
	switch {
	case c.Kind == KList:
		holder[c.Name] = append(slices.Clone(entries), block)
	default:
		holder[c.Name] = block
	}
	return block, nil
}

// header takes the values the line of an existing block states. A value
// the line leaves out stays in a block; in an entry that is its line alone
// and that the line overwrites it goes, as a user's privilege does on the
// ICX6430.
func header(c *Node, block Tree, vals map[string]any) error {
	for name, v := range vals {
		if old, has := block[name]; has && !reflect.DeepEqual(old, v) && !c.Overwrite {
			return refuse("%s exists with another %s", c.path(), name)
		}
	}
	if c.Overwrite && !c.block() {
		for _, name := range placeholders(c.toks, nil) {
			if _, stated := vals[name]; !stated && !slices.Contains(c.Keys, name) && !c.scope(name).Stays {
				delete(block, name)
			}
		}
	}
	for name, v := range vals {
		block[name] = v
	}
	return nil
}

// KeepsLine reports whether the switch keeps block held of n as it is
// where the line of want, a block of n, is typed over it (Keeps).
func (n *Node) KeepsLine(held, want Tree) bool {
	if n.Keeps == nil || held == nil {
		return false
	}
	line := Tree{}
	for _, name := range placeholders(n.toks, nil) {
		if v, ok := want[name]; ok {
			line[name] = v
		}
	}
	return n.Keeps(held, line)
}

// sameValues reports whether block holds the values vals states.
func sameValues(block Tree, vals map[string]any) bool {
	for name, v := range vals {
		if !reflect.DeepEqual(block[name], v) {
			return false
		}
	}
	return true
}
