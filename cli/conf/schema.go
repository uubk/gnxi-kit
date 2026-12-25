// Package conf is a grammar-driven engine for CLI configuration text: one
// grammar yields a parser, a renderer and a YANG module.
package conf

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
)

type Kind int

const (
	KContainer Kind = iota
	KList
	KLeaf
	KLeafList
	// KFlag is a leaf that is present or absent and carries no value.
	KFlag
	// KBool is a leaf the switch prints only when it differs from Default,
	// with a leading "no" when false.
	KBool
)

// Node is one node of the grammar and of the YANG tree.
//
// Cmd is the line that sets it. In a template, {name} takes the value of a
// leaf, {} the value of the node itself, {name*} and {*} the rest of the
// line, and [ ... ] is optional. A leaf without Cmd is set by the template
// of its parent, or of a sibling when the parent is a list without Cmd.
// A container without Cmd only groups its children.
type Node struct {
	Name     string
	Kind     Kind
	Cmd      string
	Type     *Type
	Keys     []string
	Children []*Node

	// Exit is the line that closes the block, for blocks the switch does
	// not close by indentation alone.
	Exit string
	// Indent is how much deeper the lines of the block are printed.
	Indent int
	// Own, on the root, are the starts of the lines outside every block
	// that open a block the switch keeps for itself, as its certificates:
	// what it prints of one is no configuration.
	Own []string
	// Default is the value of a KBool the switch does not print.
	Default bool
	// PerLine prints a leaf-list as one line per value.
	PerLine bool
	// Ranges prints a leaf-list on one line as runs of neighbours. With
	// Overwrite the line states the whole list, which its removal, Remove,
	// takes away; without, a line adds the values it names and the removal
	// takes those it names.
	Ranges Ranges
	// More is the line that goes on with a leaf-list of Ranges where the
	// switch prints no line longer than Width, blanks before it counted: a
	// template like Cmd.
	More  string
	Width int
	// Runs prints the entries of a list that hold nothing but their key
	// together, neighbours as ranges: "vlan 60-61", "vlan 63,65". An entry
	// with content prints by itself and ends the line before it.
	Runs Ranges
	// Joins prints the entries of a list that hold the same content as
	// one block, at the place of the first of them, their keys as ranges:
	// "vlan configuration 2-3,5,9". A line typed names one entry.
	Joins Ranges
	// Unset is the line the switch prints where the node holds nothing, as
	// "no ip address" in an interface without an address.
	Unset string
	// Body marks a leaf whose value is text that may span lines. The
	// switch prints its line with a delimiter in place of the value, then
	// the lines of the text, the last one ending with the delimiter; an
	// empty line of the text prints as the delimiter alone. A text of one
	// line is typed between two delimiters; one of several lines after its
	// line with a delimiter alone, line by line, the last ending with the
	// delimiter (Command). The line has no value but the text.
	Body bool
	// OpenNotes is what the line that opens a text of several lines
	// prints: the switch asking for the text.
	OpenNotes Note
	// Quoted marks a leaf of free text that the switch holds and prints
	// with the pair of double quotes it was typed in, as part of the text.
	// A tree holds the text as the switch does; a client of the model
	// reads and states it without the pair (Shown, Held).
	Quoted bool
	// Secret marks a value the switch masks when it prints it, as Mask: a
	// value typed in clear text prints as Mask, one in the form the type
	// takes for encrypted as it is.
	Secret bool
	Mask   string
	// Unprinted is the value of a leaf the switch does not print, its
	// default: a tree holds it as absent.
	Unprinted string
	// Implied is the value of a key that a line leaving the key out stands
	// for. Unlike Unprinted, the switch prints it; a removal leaves it out.
	Implied string
	// RemoveAbsent is the error line the switch answers the removal of an
	// entry it lacks with; without it, it takes the removal and changes
	// nothing.
	RemoveAbsent string
	// Stays marks a value of the line of an entry that overwrites (Overwrite)
	// that the switch keeps where the line typed again leaves it out: only
	// the removal of the entry takes it away.
	Stays bool
	// Members marks a leaf-list on one line whose line adds the values it
	// names to those held, in the order typed, and whose removal takes away
	// the values it names.
	Members bool
	// Admits, when set, checks a value of the node before a line sets it:
	// top is the whole configuration, block the innermost block the line
	// is typed in (top at the top), value the value of a leaf or the values
	// the line of a block or entry states. An error refuses the
	// line; an *Ignored takes it and changes nothing.
	Admits func(n *Node, top, block Tree, value any) error
	// AdmitsRemoval checks dependencies before applying a removal line.
	AdmitsRemoval func(top Tree) error

	// Always tells the blocks the switch always has: their line only enters
	// them, nothing creates or removes them, and without content they
	// count as absent.
	Always func(entry Tree) bool
	// Once marks a value that, once set, is neither changed nor removed.
	Once bool
	// SameMode marks a block whose prompt can equal the one outside it.
	SameMode bool
	// ReadOnly marks what the switch states and no command sets.
	ReadOnly bool
	// Reload marks settings that take effect after a reload only; it covers
	// the nodes below.
	Reload bool
	// Overwrite marks a command that replaces the value it set before.
	// Without it the old value takes a removal first.
	Overwrite bool
	// Keeps tells, of a block whose line overwrites, the values of its line
	// as held and those a line typed over it states, that the switch takes
	// the line and keeps the block as it is: such a line takes the removal
	// of the block first.
	Keeps func(held, line Tree) bool
	// Remove is the line that removes the node, a template like Cmd.
	// Without it the removal is "no" and the command line.
	Remove string
	// Leaves tells, of the block the node stands in as its removal left
	// it, that the removal also leaves that block for the mode outside it.
	Leaves func(block Tree) bool
	// Clears names children of the block the command stands in; the switch
	// drops them when the node changes.
	Clears []string
	// Prompt is the mode a block shows in the prompt, a template of keys
	// in braces (Mode).
	Prompt string
	// Derived tells the entries of a list the switch keeps by itself, given
	// the tree that holds the list.
	Derived func(parent, entry Tree) bool
	// Derive adds to the node's tree what the switch keeps by itself.
	Derive func(tree Tree)
	// Fills gives a block or entry of the node the values the switch fills
	// in where the line leaves them out, and takes away those it then does
	// not print, so that the form typed and the form printed are one; top
	// is the whole configuration.
	Fills func(top, t Tree)
	// Group, when set, orders the entries of a list as the switch prints
	// them: by their group, the lower first, and in a group in the order
	// they were made, or by their keys where the list is Sorted.
	Group func(entry Tree) int
	// AfterSibling names a sibling right after whose lines the switch
	// prints those of the node where the sibling prints any; elsewhere the
	// node prints at its place.
	AfterSibling string
	// Headless marks a line the switch prints without the line of the
	// block that holds it where the block holds nothing but such lines.
	Headless bool
	// Ordered marks a leaf-list printed one line per value, or of Members,
	// whose order is part of the value: a value goes in only at the end.
	Ordered bool
	// Sorted marks a list the switch prints sorted by its keys, numbers by
	// their value and an enumeration in the order of its values, or a
	// leaf-list printed one line per value that it prints sorted so;
	// another list it prints in the order its entries were made.
	Sorted bool
	// Notes is what the command line prints when it succeeds, and
	// RemoveNotes what the removal prints.
	Notes, RemoveNotes Note
	// RemoveAsks marks a removal the switch runs only once a question it
	// asks is answered.
	RemoveAsks bool
	// Repeat is how the switch takes the line of the node typed again where
	// it holds it already.
	Repeat Repeat
	// Content marks a block the switch prints only with content: without
	// it, it counts as absent. The content of an entry whose line holds all
	// it has, with no lines below it, is the values of its line but its
	// keys.
	Content bool
	// After names the top-level node after whose lines the switch prints
	// those of this node, which stands below grouping containers only.
	After string
	// Host marks the leaf whose value the prompt shows before the mode.
	Host bool
	// Evidence tells how the node's line is known. Compile gives a node
	// without one that of its parent, and the root Captured.
	Evidence Evidence
	// Image is the kind of image that has the node, AnyImage for both.
	// Compile gives a node without one that of its parent.
	Image Image
	// Doc describes a node of read-only data in its YANG module.
	Doc string

	toks       []tok
	removeToks []tok
	moreToks   []tok
	parent     *Node
	// reshown tells that the node or one below it is Quoted or masked:
	// that a client reads it otherwise than a tree holds it.
	reshown bool
}

// Repeat is how the switch takes a line typed again where it holds it.
type Repeat int

const (
	// RepeatByKind takes a value or a block again and refuses a member of
	// a leaf-list again.
	RepeatByKind Repeat = iota
	// RepeatTaken takes the line again, and changes nothing.
	RepeatTaken
	// RepeatRefused refuses the line again.
	RepeatRefused
)

// Evidence tells how well a line of the grammar is known.
type Evidence int

const (
	// Captured lines are seen in a configuration a switch printed.
	Captured Evidence = iota + 1
	// Printed lines are printed by a switch in a manual: the output of a
	// show command, a part of a configuration, or a configuration listing.
	Printed
	// Typed lines are typed in a manual only; how the switch prints them
	// is a guess.
	Typed
)

var evidenceNames = map[Evidence]string{Captured: "captured", Printed: "printed", Typed: "typed"}

func (e Evidence) String() string { return evidenceNames[e] }

// Evidences are the levels of Evidence, best known first.
func Evidences() []Evidence { return []Evidence{Captured, Printed, Typed} }

// Note is output a command line prints when it succeeds, besides warnings.
type Note struct {
	// Lines match the lines the switch may print, each line one of them.
	Lines []*regexp.Regexp
	// Print is the output for line, typed with block left as the innermost
	// block (nil at the top), as a fake switch prints it; empty for none.
	Print func(line string, block Tree) string
}

// Option adjusts a Node at construction.
type Option func(*Node)

func Exit(line string) Option { return func(n *Node) { n.Exit = line } }
func Indent(by int) Option    { return func(n *Node) { n.Indent = by } }

// Owns names blocks the switch keeps for itself by the starts of the lines
// that open them (Node.Own).
func Owns(starts ...string) Option { return func(n *Node) { n.Own = starts } }

func PerLine() Option { return func(n *Node) { n.PerLine = true } }
func Ranged(r Ranges) Option {
	return func(n *Node) { n.Ranges = r }
}

// Wrapped goes on with the leaf-list on lines of the template more where a
// line would pass width.
func Wrapped(width int, more string) Option {
	return func(n *Node) { n.Width, n.More = width, more }
}
func Runs(r Ranges) Option     { return func(n *Node) { n.Runs = r } }
func Joined(r Ranges) Option   { return func(n *Node) { n.Joins = r } }
func Unset(line string) Option { return func(n *Node) { n.Unset = line } }
func Body() Option             { return func(n *Node) { n.Body = true } }
func Quoted() Option           { return func(n *Node) { n.Quoted = true } }
func Secret(mask string) Option {
	return func(n *Node) { n.Secret, n.Mask = true, mask }
}
func Evidenced(e Evidence) Option { return func(n *Node) { n.Evidence = e } }
func Unprinted(v string) Option   { return func(n *Node) { n.Unprinted = v } }
func Implied(v string) Option     { return func(n *Node) { n.Implied = v } }
func RemoveAbsent(text string) Option {
	return func(n *Node) { n.RemoveAbsent = text }
}
func Members() Option { return func(n *Node) { n.Members = true } }
func Stays() Option   { return func(n *Node) { n.Stays = true } }
func Sorted() Option  { return func(n *Node) { n.Sorted = true } }
func Admits(check func(n *Node, top, block Tree, value any) error) Option {
	return func(n *Node) { n.Admits = check }
}
func AdmitsRemoval(check func(top Tree) error) Option {
	return func(n *Node) { n.AdmitsRemoval = check }
}
func Ordered() Option            { return func(n *Node) { n.Ordered = true } }
func Fixed() Option              { return FixedWhen(func(Tree) bool { return true }) }
func Once() Option               { return func(n *Node) { n.Once = true } }
func SameMode() Option           { return func(n *Node) { n.SameMode = true } }
func ReadOnly() Option           { return func(n *Node) { n.ReadOnly = true } }
func Reload() Option             { return func(n *Node) { n.Reload = true } }
func Overwrites() Option         { return func(n *Node) { n.Overwrite = true } }
func Host() Option               { return func(n *Node) { n.Host = true } }
func Notes(note Note) Option     { return func(n *Node) { n.Notes = note } }
func OpenNotes(note Note) Option { return func(n *Node) { n.OpenNotes = note } }
func RemoveNotes(note Note) Option {
	return func(n *Node) { n.RemoveNotes = note }
}
func RemoveAsks() Option { return func(n *Node) { n.RemoveAsks = true } }
func KeepsWhen(keeps func(held, line Tree) bool) Option {
	return func(n *Node) { n.Keeps = keeps }
}
func FixedWhen(is func(entry Tree) bool) Option {
	return func(n *Node) { n.Always = is }
}
func Repeats(r Repeat) Option { return func(n *Node) { n.Repeat = r } }
func Content() Option         { return func(n *Node) { n.Content = true } }
func PrintedAfter(top string) Option {
	return func(n *Node) { n.After = top }
}
func Remove(line string) Option {
	return func(n *Node) { n.Remove = line }
}
func RemoveLeaves(when func(block Tree) bool) Option {
	return func(n *Node) { n.Leaves = when }
}
func Clears(children ...string) Option {
	return func(n *Node) { n.Clears = children }
}
func Prompt(mode string) Option {
	return func(n *Node) { n.Prompt = mode }
}
func Derived(is func(parent, entry Tree) bool) Option {
	return func(n *Node) { n.Derived = is }
}
func Derive(add func(tree Tree)) Option {
	return func(n *Node) { n.Derive = add }
}
func Fills(fill func(top, t Tree)) Option {
	return func(n *Node) { n.Fills = fill }
}
func Headless() Option { return func(n *Node) { n.Headless = true } }
func Grouped(group func(entry Tree) int) Option {
	return func(n *Node) { n.Group = group }
}
func PrintedAfterSibling(name string) Option {
	return func(n *Node) { n.AfterSibling = name }
}

func build(n *Node, items []any) *Node {
	for _, item := range items {
		switch v := item.(type) {
		case *Node:
			n.Children = append(n.Children, v)
		case Option:
			v(n)
		default:
			panic(fmt.Sprintf("conf: %s: unexpected item %T", n.Name, item))
		}
	}
	return n
}

// Container takes child nodes and options.
func Container(name, cmd string, items ...any) *Node {
	return build(&Node{Name: name, Kind: KContainer, Cmd: cmd, Indent: 1}, items)
}

// List takes its key leaf names separated by spaces, then child nodes and options.
func List(name, cmd, keys string, items ...any) *Node {
	return build(&Node{Name: name, Kind: KList, Cmd: cmd, Keys: strings.Fields(keys), Indent: 1}, items)
}

func Leaf(name, cmd string, t *Type, opts ...Option) *Node {
	return apply(&Node{Name: name, Kind: KLeaf, Cmd: cmd, Type: t}, opts)
}

func LeafList(name, cmd string, t *Type, opts ...Option) *Node {
	return apply(&Node{Name: name, Kind: KLeafList, Cmd: cmd, Type: t}, opts)
}

func Flag(name, cmd string, opts ...Option) *Node {
	return apply(&Node{Name: name, Kind: KFlag, Cmd: cmd}, opts)
}

func Bool(name, cmd string, def bool, opts ...Option) *Node {
	return apply(&Node{Name: name, Kind: KBool, Cmd: cmd, Default: def}, opts)
}

func apply(n *Node, opts []Option) *Node {
	for _, o := range opts {
		o(n)
	}
	return n
}

// Child is the child of n with that name, nil when it has none.
func (n *Node) Child(name string) *Node {
	for _, c := range n.Children {
		if c.Name == name {
			return c
		}
	}
	return nil
}

// Fixed reports whether entry is a block the switch always has.
func (n *Node) Fixed(entry Tree) bool { return n.Always != nil && n.Always(entry) }

// contentless reports whether entry of a Content node counts as absent.
func (n *Node) contentless(entry Tree) bool {
	if n.block() {
		return n.bare(entry)
	}
	for name := range entry {
		if !slices.Contains(n.Keys, name) {
			return false
		}
	}
	return true
}

// bare reports whether entry holds nothing but what its own line states.
func (n *Node) bare(entry Tree) bool {
	header := placeholders(n.toks, slices.Clone(n.Keys))
	for name := range entry {
		if !slices.Contains(header, name) {
			return false
		}
	}
	return true
}

func (n *Node) branch() bool { return n.Kind == KContainer || n.Kind == KList }

// scope resolves a placeholder of n's template to the leaf it stands for.
func (n *Node) scope(name string) *Node {
	switch {
	case n.branch():
		return n.Child(name)
	case name == "":
		return n
	default:
		return n.parent.Child(name)
	}
}

// block reports whether lines can follow n's own line as its content.
func (n *Node) block() bool {
	for _, c := range n.Children {
		if c.Cmd != "" || (c.branch() && c.block()) {
			return true
		}
	}
	return false
}

func (n *Node) path() string {
	if n.parent == nil {
		return n.Name
	}
	return n.parent.path() + "/" + n.Name
}

// Compile checks the grammar below root and prepares it for use.
func Compile(root *Node) (*Node, error) {
	if err := root.compile(nil); err != nil {
		return nil, err
	}
	return root, nil
}

func (n *Node) compile(parent *Node) error {
	n.parent = parent
	for p := n; n.Type.isPrinted() && p != nil; p = p.parent {
		if p.Cmd != "" {
			return fmt.Errorf("%s: text the switch prints only is typed by no command", n.path())
		}
	}
	switch {
	case n.Evidence != 0:
	case parent != nil:
		n.Evidence = parent.Evidence
	default:
		n.Evidence = Captured
	}
	switch {
	case parent == nil || parent.Image == AnyImage:
	case n.Image == AnyImage:
		n.Image = parent.Image
	case n.Image != parent.Image:
		return fmt.Errorf("%s: on the %s image below a node of the %s image", n.path(), n.Image, parent.Image)
	}
	if n.Ordered && (n.Kind != KLeafList || !n.PerLine && !n.Members) {
		return fmt.Errorf("%s: only a leaf-list printed one line per value, or of members, is ordered", n.path())
	}
	if n.Body && (n.Kind != KLeaf || !n.Type.delimited()) {
		return fmt.Errorf("%s: only a leaf of text between delimiters has a body", n.path())
	}
	if n.Unset != "" && n.Cmd == "" {
		return fmt.Errorf("%s: only a node with a line has one for nothing held", n.path())
	}
	if n.Runs != nil && (n.Kind != KList || len(n.Keys) != 1 || n.Cmd == "") {
		return fmt.Errorf("%s: only a list with a line and one key prints runs of entries", n.path())
	}
	if n.Joins != nil && (n.Kind != KList || len(n.Keys) != 1 || n.Cmd == "" || n.Runs != nil) {
		return fmt.Errorf("%s: only a list with a line and one key, which prints no runs of entries, joins entries", n.path())
	}
	if n.More != "" {
		if _, ok := n.Ranges.(Itemized); !ok || n.Kind != KLeafList || n.Width <= 0 {
			return fmt.Errorf("%s: only a leaf-list of ranges in items goes on on more lines", n.path())
		}
	}
	if n.OpenNotes.Lines != nil && !n.Body {
		return fmt.Errorf("%s: only a leaf with a body opens a text", n.path())
	}
	if n.Quoted && (n.Kind != KLeaf || !n.Type.FreeText() || n.Body || parent == nil || slices.Contains(parent.Keys, n.Name)) {
		return fmt.Errorf("%s: only a leaf of free text on one line that is no key is quoted", n.path())
	}
	n.reshown = n.Quoted || n.masked()
	for _, c := range n.Children {
		if err := c.compile(n); err != nil {
			return err
		}
		n.reshown = n.reshown || c.reshown
	}
	if n.Sorted && n.Kind != KList && (n.Kind != KLeafList || !n.PerLine || n.Ordered) {
		return fmt.Errorf("%s: only a list or a leaf-list printed one line per value, not ordered, is sorted", n.path())
	}
	if n.Content && (!n.branch() || n.Cmd == "") {
		return fmt.Errorf("%s: only a block has content", n.path())
	}
	for p := n.parent; n.After != "" && p != nil && p.parent != nil; p = p.parent {
		if p.Cmd != "" {
			return fmt.Errorf("%s: printed after %s, below a node with a line", n.path(), n.After)
		}
	}
	if n.Unprinted != "" && n.Kind != KLeaf {
		return fmt.Errorf("%s: only a leaf has an unprinted value", n.path())
	}
	if n.Implied != "" && (n.parent == nil || !slices.Contains(n.parent.Keys, n.Name)) {
		return fmt.Errorf("%s: only a key has an implied value", n.path())
	}
	if n.RemoveAbsent != "" && n.Kind != KList {
		return fmt.Errorf("%s: only a list refuses the removal of an entry it lacks", n.path())
	}
	if n.Stays && (n.Cmd != "" || n.parent == nil || n.parent.Kind != KList || !n.parent.Overwrite) {
		return fmt.Errorf("%s: only a value of the line of an entry that overwrites stays", n.path())
	}
	if n.Keeps != nil && (!n.branch() || n.Cmd == "" || !n.Overwrite) {
		return fmt.Errorf("%s: only a block whose line overwrites keeps", n.path())
	}
	if n.Members && (n.Kind != KLeafList || n.PerLine || n.Ranges != nil) {
		return fmt.Errorf("%s: only a leaf-list on one line without ranges has members", n.path())
	}
	if !n.branch() && n.Kind != KFlag && n.Kind != KBool && n.Type == nil {
		return fmt.Errorf("%s: no type", n.path())
	}
	for _, k := range n.Keys {
		if c := n.Child(k); c == nil || c.Kind != KLeaf {
			return fmt.Errorf("%s: key %q is not a leaf", n.path(), k)
		}
	}
	for _, t := range []struct {
		template string
		toks     *[]tok
	}{{n.Cmd, &n.toks}, {n.Remove, &n.removeToks}, {n.More, &n.moreToks}} {
		toks, err := compileTemplate(t.template)
		if err != nil {
			return fmt.Errorf("%s: %w", n.path(), err)
		}
		if err := n.checkPlaceholders(toks, false); err != nil {
			return err
		}
		if err := n.forms(toks); err != nil {
			return err
		}
		*t.toks = toks
	}
	if n.Runs != nil || n.Joins != nil {
		last := len(n.toks) - 1
		if last < 1 || !n.toks[last].ph || n.toks[last].name != n.Keys[0] || slices.ContainsFunc(n.toks[:last], func(t tok) bool { return t.lit == "" }) {
			return fmt.Errorf("%s: a list that prints runs of entries, or joins entries, has a line of words and its key", n.path())
		}
	}
	return nil
}

// checkPlaceholders checks the placeholders of toks; inGroup tells that
// toks stand in an optional group.
func (n *Node) checkPlaceholders(toks []tok, inGroup bool) error {
	for _, t := range toks {
		if t.group {
			if err := n.checkPlaceholders(t.opt, true); err != nil {
				return err
			}
			continue
		}
		if !t.ph {
			continue
		}
		leaf := n.scope(t.name)
		switch {
		case leaf == nil || leaf.branch():
			return fmt.Errorf("%s: placeholder {%s} names no leaf", n.path(), t.name)
		case leaf.Kind == KFlag && (!inGroup || t.rest || t.name == ""):
			return fmt.Errorf("%s: flag {%s} stands outside an optional group", n.path(), t.name)
		case leaf.Kind == KFlag:
		case leaf.Type == nil:
			return fmt.Errorf("%s: placeholder {%s} names a leaf without a value", n.path(), t.name)
		case t.rest && leaf.Kind != KLeafList:
			return fmt.Errorf("%s: {%s*} needs a leaf-list", n.path(), t.name)
		}
	}
	return nil
}

// forms ties each group of words alone in toks to the first secret after
// it, whose form it marks.
func (n *Node) forms(toks []tok) error {
	for i := range toks {
		if !literal(toks[i]) {
			if toks[i].group {
				if err := n.forms(toks[i].opt); err != nil {
					return err
				}
			}
			continue
		}
		for _, name := range placeholders(toks[i+1:], nil) {
			if leaf := n.scope(name); leaf.Secret {
				toks[i].form, toks[i].formOf = leaf.Type, name
				break
			}
		}
		if toks[i].form == nil {
			return fmt.Errorf("%s: the group [%s] marks the form of no secret after it", n.path(), strings.Join(literals(toks[i].opt), " "))
		}
	}
	return nil
}

// Copy is a deep copy of the compiled grammar below n, for a variant of it
// whose annotations differ. The copy's root has no parent.
func (n *Node) Copy() *Node { return n.copyUnder(nil) }

// On is a copy of n without the nodes the image img lacks.
func (n *Node) On(img Image) *Node {
	c := n.Copy()
	var drop func(n *Node)
	drop = func(n *Node) {
		n.Children = slices.DeleteFunc(n.Children, func(c *Node) bool { return !c.Has(img) })
		for _, c := range n.Children {
			drop(c)
		}
	}
	drop(c)
	return c
}

func (n *Node) copyUnder(parent *Node) *Node {
	c := *n
	c.parent = parent
	c.Children = make([]*Node, len(n.Children))
	for i, child := range n.Children {
		c.Children[i] = child.copyUnder(&c)
	}
	return &c
}
