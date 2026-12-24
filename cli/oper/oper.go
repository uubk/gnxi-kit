// Package oper reads the operational state of a switch configured through
// a CLI: areas, each a module of read-only data with a function that turns
// what the switch prints for show commands into a tree of it, and a poller
// that keeps one area current. A gateway writes the areas of its kind of
// switch with the nodes and the Builder of this package.
package oper

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/uubk/gnxi-kit/v2/cli/conf"
	"github.com/uubk/gnxi-kit/v2/schema"
)

// Shower runs a show command on the switch and returns what it prints.
type Shower interface {
	Show(ctx context.Context, command string) (string, error)
}

// Area is one kind of operational state.
type Area struct {
	// Name for logs and flags, like "interfaces".
	Name string
	*schema.Schema
	// Every is the time between two polls unless another one is asked for.
	Every time.Duration
	// Read asks the switch and returns the area's tree. prev is the tree of
	// the poll before, nil when there is none. skipped names what the
	// switch printed that did not fit the model and was left out.
	Read func(ctx context.Context, q Shower, prev conf.Tree) (tree conf.Tree, skipped []string, err error)
}

// ErrUnconfigured is what a Read returns when the switch does not run what
// the area is about.
var ErrUnconfigured = errors.New("not configured")

// ErrUnsupported is what a Read returns when the switch has no command for
// the area: its image or model lacks it.
var ErrUnsupported = errors.New("not on this switch")

// Refusal is the answer of a switch that does not run a command.
type Refusal struct {
	Command, Text string
	// Unknown tells that the switch does not know the command.
	Unknown bool
}

func (r *Refusal) Error() string { return fmt.Sprintf("%q: %s", r.Command, r.Text) }

// Is makes a refusal of a command the switch does not know an
// ErrUnsupported.
func (r *Refusal) Is(target error) bool { return target == ErrUnsupported && r.Unknown }

// Replies tells the answers of a kind of switch to a show command apart.
type Replies struct {
	// Error reports whether a line, without the blanks around it, is one
	// the switch prints for a command it does not run, and Unknown whether
	// such a line is that of a command it does not know.
	Error, Unknown func(line string) bool
	// Reprint, when set, reports whether a line, without the blanks
	// around it, is one the switch prints before the line of an error: the
	// command again, or a mark under what it refuses.
	Reprint func(command, line string) bool
}

// Ask runs a show command and returns what it prints. An answer whose first
// line is an error is a *Refusal.
func (r Replies) Ask(ctx context.Context, q Shower, command string) (string, error) {
	text, err := q.Show(ctx, command)
	if err != nil {
		return "", err
	}
	if l, ok := r.refused(command, text); ok {
		return "", &Refusal{Command: command, Text: l, Unknown: r.Unknown(l)}
	}
	return text, nil
}

// refused is the first line of what command printed that is neither blank
// nor a Reprint, where it is an error.
func (r Replies) refused(command, text string) (string, bool) {
	for _, l := range strings.Split(text, "\n") {
		if l = strings.TrimSpace(l); l != "" && (r.Reprint == nil || !r.Reprint(command, l)) {
			return l, r.Error(l)
		}
	}
	return "", false
}

// unknown reports whether text is the answer to command where the switch
// does not know it.
func (r Replies) unknown(command, text string) bool {
	l, refused := r.refused(command, text)
	return refused && r.Unknown(l)
}

// Part is a command that tells a part of an area, and what reads its
// answer.
type Part struct {
	Command string
	Read    func(text string)
}

// Answer asks a command that tells a part of an area. ok is false where the
// switch refuses it: a command it does not know leaves its part out, and
// any other refusal is noted in b as left out.
func (r Replies) Answer(ctx context.Context, b *Builder, q Shower, command string) (text string, ok bool, err error) {
	text, err = r.Ask(ctx, q, command)
	var refused *Refusal
	switch {
	case errors.Is(err, ErrUnsupported):
		return "", false, nil
	case errors.As(err, &refused):
		b.Skip(refused.Error())
		return "", false, nil
	case err != nil:
		return "", false, err
	}
	return text, true, nil
}

// Parts asks every command and has its answer read. An area none of whose
// commands the switch knows is not on this switch.
func (r Replies) Parts(ctx context.Context, b *Builder, q Shower, all ...Part) error {
	known := false
	for _, p := range all {
		text, err := r.Ask(ctx, q, p.Command)
		var refused *Refusal
		switch {
		case errors.Is(err, ErrUnsupported):
			continue
		case errors.As(err, &refused):
			b.Skip(refused.Error())
		case err != nil:
			return err
		default:
			p.Read(text)
		}
		known = true
	}
	if !known {
		return ErrUnsupported
	}
	return nil
}

// epochTolerance is how far a time worked out from how long ago the switch
// says it was may move between two polls and stay the one served: the
// switch prints whole seconds.
const epochTolerance = 5

// SteadyEpoch is the time ago before now in seconds since 1970, or was,
// the one served before, where the two are within epochTolerance.
func SteadyEpoch(now time.Time, ago time.Duration, was any) string {
	epoch := now.Add(-ago).Unix()
	if text, ok := was.(string); ok {
		if e, err := strconv.ParseInt(text, 10, 64); err == nil && max(e-epoch, epoch-e) <= epochTolerance {
			epoch = e
		}
	}
	return strconv.FormatInt(epoch, 10)
}

// Module returns the module <prefix>-<area>-oper of organization and its top
// container <area>-oper, which holds children.
func Module(prefix, organization, revision, area, description string, children ...any) (*schema.Schema, *schema.Node) {
	top := area + "-oper"
	m := &schema.Schema{
		Module:       prefix + "-" + top,
		Namespace:    "urn:" + organization + ":" + prefix + "-" + top,
		Prefix:       top,
		Organization: organization,
		Description:  description,
		Revision:     revision,
		State:        true, Plain: true, Root: Container(top, children...),
	}
	var usesMAC func(*schema.Node) bool
	usesMAC = func(n *schema.Node) bool {
		return n.YANGType == MAC.Name+";" || slices.ContainsFunc(n.Children, usesMAC)
	}
	if usesMAC(m.Root) {
		m.Typedefs = map[string]string{MAC.Name: MAC.YANG}
	}
	return m.Bind(), m.Root
}

func List(name, keys, doc string, children ...any) *schema.Node {
	n := Container(name, children...)
	n.Kind = schema.List
	n.NonPresence = false
	n.Keys = strings.Fields(keys)
	n.Help = doc
	return n
}

func Container(name string, children ...any) *schema.Node {
	n := &schema.Node{Name: name, Kind: schema.Container, NonPresence: true}
	for _, c := range children {
		switch c := c.(type) {
		case string:
			n.Help = c
		case *schema.Node:
			n.Children = append(n.Children, c)
		default:
			panic("invalid state schema child")
		}
	}
	return n
}

func Leaf(name string, t *conf.Type, doc ...string) *schema.Node {
	n := &schema.Node{Name: name, Kind: schema.Leaf, Help: strings.Join(doc, " "), Normalize: t.Canonical, YANGType: t.YANG}
	if t.Name != "" {
		n.YANGType = t.Name + ";"
	}
	switch {
	case t == Counter:
		n.Type.Base = schema.Counter64
	case t.Numeric:
		n.Type.Base = schema.Uint32
	case t.Scalar() == conf.ScalarUint:
		n.Type.Base = schema.Uint64
	case t.Scalar() == conf.ScalarDecimal:
		n.Type.Base = schema.Decimal
	}
	return n
}

// Leaves are leaves of one type, as children of a node.
func Leaves(t *conf.Type, names ...string) []any {
	out := make([]any, len(names))
	for i, name := range names {
		out[i] = Leaf(name, t)
	}
	return out
}

// Join is the children of a node from several lists of them.
func Join(parts ...[]any) []any { return slices.Concat(parts...) }

func Boolean(name string, doc ...string) *schema.Node {
	return &schema.Node{Name: name, Kind: schema.Leaf, Type: schema.Type{Base: schema.Boolean}, Help: strings.Join(doc, " ")}
}

func LeafList(name string, t *conf.Type, doc ...string) *schema.Node {
	n := Leaf(name, t, doc...)
	n.Kind = schema.LeafList
	return n
}

// Types of leaves.
var (
	Str     = conf.Verbatim
	Uint32  = conf.Uint32
	Counter = conf.Counter64
	Gauge64 = conf.Uint64
	Percent = conf.Uint(0, 100)
	Degrees = conf.Decimal(1)
	MAC     = conf.MAC
	VLAN    = conf.Uint(1, 4095)
)

var anyNumber = regexp.MustCompile(`[0-9]+`)

// MaxSkipped bounds what one poll names as left out.
const MaxSkipped = 12

// Builder collects what was left out of an area's tree.
type Builder struct {
	Skipped []string
}

// Skip notes what was left out. Numbers in it read as "N", so that a line
// with a counter is one note however the counter stands.
func (b *Builder) Skip(what string) {
	what = anyNumber.ReplaceAllString(strings.Join(strings.Fields(what), " "), "N")
	if len(b.Skipped) < MaxSkipped && !slices.Contains(b.Skipped, what) {
		b.Skipped = append(b.Skipped, what)
	}
}

// Put sets the leaf name of t, an entry or container of n, to v. An empty v
// sets nothing; one that is not of the leaf's type is left out.
func (b *Builder) Put(t conf.Tree, n *schema.Node, name, v string) {
	if v == "" {
		return
	}
	c := n.Child(name)
	if c == nil {
		panic("oper: " + n.Name + " has no leaf " + name)
	}
	canonical, err := c.Canonical(v)
	if err != nil {
		b.Skip(fmt.Sprintf("%s %s %q", n.Name, name, v))
		return
	}
	t[name] = canonical
}

// Lines are the lines of text without the blanks at their end.
func Lines(text string) []string {
	out := strings.Split(text, "\n")
	for i, l := range out {
		out[i] = strings.TrimRight(l, " \t\r")
	}
	return out
}

// Unquote is s without a pair of double quotes around it.
func Unquote(s string) string {
	if len(s) >= 2 && s[0] == '"' && s[len(s)-1] == '"' {
		return s[1 : len(s)-1]
	}
	return s
}

// None are the words the switch prints where a column holds no value.
func None(s string) bool {
	switch strings.ToLower(s) {
	case "", "none", "n/a":
		return true
	}
	return false
}

// Entry returns the entry of entries whose leaf key is value, nil when
// there is none.
func Entry(entries []conf.Tree, key, value string) conf.Tree {
	for _, e := range entries {
		if e[key] == value {
			return e
		}
	}
	return nil
}

// ByNumber orders entries by the number in their leaf key.
func ByNumber(entries []conf.Tree, key string) {
	slices.SortStableFunc(entries, func(x, y conf.Tree) int {
		a, _ := strconv.Atoi(fmt.Sprint(x[key]))
		b, _ := strconv.Atoi(fmt.Sprint(y[key]))
		return a - b
	})
}
