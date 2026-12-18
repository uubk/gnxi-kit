package tree

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/uubk/gnxi-kit/v2/schema"
)

// MaxPatternElems is the longest wildcard path. Bit i of a cursor marks
// a match of the first i elements, including i == 0.
const MaxPatternElems = 63

type patternElem struct {
	module, name string
	keys         map[string]string
	// fits maps matching list schemas to the canonical literal keys.
	fits map[*schema.Node]map[string]string
}

type pattern struct {
	elems []patternElem
	live  map[*schema.Node]bool
}

// Cursor follows one compiled wildcard path through instance data. A
// matched node includes its subtree; below a dead cursor nothing matches.
type Cursor struct {
	p      *pattern
	states uint64
}

func (c Cursor) Matched() bool { return c.states != 0 && c.states&(1<<len(c.p.elems)) != 0 }
func (c Cursor) Live() bool    { return c.states != 0 }

// CompilePattern checks a read path against root. A star names one node,
// three dots name zero or more, and missing and star keys match any value.
// ErrNoNode means the pattern matches no schema node in this model.
func CompilePattern(root *schema.Node, elems []Elem) (Cursor, error) {
	if len(elems) > MaxPatternElems {
		return Cursor{}, fmt.Errorf("%w: a pattern has at most %d elements", ErrBadKeys, MaxPatternElems)
	}
	p := &pattern{live: map[*schema.Node]bool{}}
	for _, e := range elems {
		module, name, qualified := strings.Cut(e.Name, ":")
		if !qualified {
			module, name = "", e.Name
		}
		if (name == "*" || name == "...") && len(e.Keys) > 0 {
			return Cursor{}, fmt.Errorf("%w: %s takes no keys", ErrBadKeys, name)
		}
		p.elems = append(p.elems, patternElem{module, name, e.Keys, map[*schema.Node]map[string]string{}})
	}
	var keyErr error
	var mark func(*schema.Node, uint64) bool
	mark = func(n *schema.Node, before uint64) bool {
		c := p.step(before, n, nil, &keyErr)
		found := c.Matched()
		if !found && c.Live() {
			for _, child := range n.Children {
				if mark(child, c.states) {
					found = true
				}
			}
		}
		p.live[n] = found
		return found
	}
	start := p.closure(1)
	if !mark(root, start) {
		if keyErr != nil {
			return Cursor{}, keyErr
		}
		return Cursor{}, ErrNoNode
	}
	return p.step(start, root, nil, nil), nil
}

func (p *pattern) closure(s uint64) uint64 {
	for i, e := range p.elems {
		if e.name == "..." && s&(1<<i) != 0 {
			s |= 1 << (i + 1)
		}
	}
	return s
}

func (e *patternElem) bind(n *schema.Node) error {
	keys := make(map[string]string)
	for _, k := range slices.Sorted(maps.Keys(e.keys)) {
		if !slices.Contains(n.Keys, k) {
			return fmt.Errorf("%w: %s has no key %s", ErrBadKeys, n.Name, k)
		}
		if v := e.keys[k]; v != "*" {
			text, err := n.Child(k).Canonical(v)
			if err != nil {
				return fmt.Errorf("%w: %s: %s: %w", ErrBadKeys, n.Name, k, err)
			}
			keys[k] = text
		}
	}
	e.fits[n] = keys
	return nil
}

func (p *pattern) step(s uint64, n *schema.Node, keys map[string]string, checking *error) Cursor {
	var next uint64
	for i := range p.elems {
		if s&(1<<i) == 0 {
			continue
		}
		e := &p.elems[i]
		switch {
		case e.name == "...":
			next |= 1 << i
			continue
		case e.module != "" && e.module != n.Module, e.name != "*" && e.name != n.Name:
			continue
		case len(e.keys) == 0:
		case checking != nil:
			if err := e.bind(n); err != nil {
				if *checking == nil {
					*checking = err
				}
				continue
			}
		default:
			known, ok := e.fits[n]
			if !ok {
				continue
			}
			matches := true
			for k, v := range known {
				if keys[k] != v {
					matches = false
					break
				}
			}
			if !matches {
				continue
			}
		}
		next |= 1 << (i + 1)
	}
	return Cursor{p, p.closure(next)}
}

// Child advances the cursor by one child or keyed list entry.
func (c Cursor) Child(n *schema.Node, keys map[string]string) Cursor {
	if !c.Live() || !c.p.live[n] {
		return Cursor{}
	}
	return c.p.step(c.states, n, keys, nil)
}

// Along follows p until it or one of its ancestors matches.
func (c Cursor) Along(p Path) Cursor {
	for _, s := range p.steps {
		if !c.Live() || c.Matched() {
			break
		}
		c = c.Child(s.node, keyValues(s.key))
	}
	return c
}

// Walk visits the highest matching nodes in instance order, including key leaves.
func (c Cursor) Walk(n *Node, p Path, visit func(Path, *Node)) {
	if !c.Live() || n == nil || n.model.Secret {
		return
	}
	if c.Matched() {
		visit(p, n)
		return
	}
	keys := n.Keys()
	for _, s := range n.model.Children {
		ch := n.Child(s)
		if v, ok := keys[s.Name]; ok {
			ch = &Node{model: s, values: []string{v}}
		}
		if ch == nil {
			continue
		}
		if ch.IsList() {
			for _, e := range ch.children {
				next := c.Child(s, e.Keys())
				if next.Live() {
					next.Walk(e, p.append(s.Name, e.key), visit)
				}
			}
			continue
		}
		next := c.Child(s, nil)
		if next.Live() {
			next.Walk(ch, p.append(s.Name, ""), visit)
		}
	}
}
