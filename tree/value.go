package tree

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"

	"github.com/uubk/gnxi-kit/v2/orderedjson"
	"github.com/uubk/gnxi-kit/v2/schema"
)

// ErrBadValue is returned for a value of the wrong shape or type, with a
// member the schema does not have, with a key that differs from its path,
// or meant for a key leaf.
var ErrBadValue = errors.New("invalid value")

func badValue(format string, args ...any) error {
	return fmt.Errorf("%w: %s", ErrBadValue, fmt.Sprintf(format, args...))
}

// Value is a parsed value for one path: the node to put there, nil when
// the value holds nothing (an empty list or leaf-list).
type Value struct {
	node *Node
}

// ParseJSON reads a JSON or JSON_IETF value for p; the module name before a
// member is optional at every depth.
func ParseJSON(p Path, raw []byte) (Value, error) {
	if p.isKey() {
		return Value{}, badValue("%s is a key and set by the path", p.Schema().Name)
	}
	v, err := orderedjson.Decode(raw)
	if err != nil {
		return Value{}, badValue("%v", err)
	}
	s := p.Schema()
	if len(p.steps) > 0 && s.Kind == schema.List && !p.wholeList() {
		n, err := parseEntry(s, v, p.steps[len(p.steps)-1].key)
		return Value{node: n}, err
	}
	n, err := parseNode(s, v)
	return Value{node: n}, err
}

// ParseRoot reads the value of a Set at the root: an object whose one
// member is the top container.
func ParseRoot(root *schema.Node, raw []byte) (Value, error) {
	v, err := orderedjson.Decode(raw)
	if err != nil {
		return Value{}, badValue("%v", err)
	}
	o, ok := v.(*orderedjson.Object)
	if !ok || len(*o) != 1 {
		return Value{}, badValue("the value at the root is an object with the one member %s", root.Name)
	}
	if name, ok := localName(root, (*o)[0].Name); !ok || name != root.Name {
		return Value{}, badValue("%s is not %s", (*o)[0].Name, root.Name)
	}
	n, err := parseNode(root, (*o)[0].Value)
	return Value{node: n}, err
}

// Build returns the tree of a document in the model's own JSON: an object
// whose one member is the top container.
func Build(root *schema.Node, raw []byte) (*Node, error) {
	v, err := ParseRoot(root, raw)
	return checked(v.node, err)
}

// BuildObject binds the members of a decoded top container without re-encoding them.
func BuildObject(root *schema.Node, members *orderedjson.Object) (*Node, error) {
	return checked(parseNode(root, members))
}

func checked(n *Node, err error) (*Node, error) {
	if err != nil {
		return nil, err
	}
	if err := n.Validate(); err != nil {
		return nil, err
	}
	return n, nil
}

// ParseScalar reads the text of a scalar for a leaf.
func ParseScalar(p Path, text string) (Value, error) {
	s := p.Schema()
	if p.isKey() || s.Kind != schema.Leaf {
		return Value{}, badValue("%s does not take a scalar", s.Name)
	}
	c, err := canonical(s, text)
	if err != nil {
		return Value{}, err
	}
	return Value{node: &Node{model: s, values: []string{c}}}, nil
}

// ParseList reads the texts of scalars for a leaf-list.
func ParseList(p Path, texts []string) (Value, error) {
	s := p.Schema()
	if s.Kind != schema.LeafList {
		return Value{}, badValue("%s does not take a list of scalars", s.Name)
	}
	if len(texts) == 0 {
		return Value{}, nil
	}
	n := &Node{model: s}
	for _, text := range texts {
		c, err := canonical(s, text)
		if err != nil {
			return Value{}, err
		}
		n.values = append(n.values, c)
	}
	return Value{node: n}, nil
}

// ParseFlag is the value that sets a leaf without a value.
func ParseFlag(p Path) (Value, error) {
	s := p.Schema()
	if s.Kind != schema.Flag {
		return Value{}, badValue("%s takes a value", s.Name)
	}
	return Value{node: &Node{model: s}}, nil
}

// parseNode reads v as the node s: for a list, the whole list. It returns
// nil for a list or leaf-list without members.
func parseNode(s *schema.Node, v any) (*Node, error) {
	switch s.Kind {
	case schema.Container:
		o, ok := v.(*orderedjson.Object)
		if !ok {
			return nil, badValue("%s takes an object", s.Name)
		}
		children, _, err := parseMembers(s, o)
		if err != nil {
			return nil, err
		}
		return &Node{model: s, children: children}, nil
	case schema.List:
		items, ok := v.([]any)
		if !ok {
			return nil, badValue("%s takes an array of entries", s.Name)
		}
		if len(items) == 0 {
			return nil, nil
		}
		list := &Node{model: s}
		seen := make(map[string]bool, len(items))
		for _, item := range items {
			e, err := parseEntry(s, item, "")
			if err != nil {
				return nil, err
			}
			if seen[e.key] {
				key := e.key
				if len(s.Keys) == 1 {
					key = e.Keys()[s.Keys[0]]
				}
				return nil, badValue("%s has the entry %s twice", s.Name, key)
			}
			seen[e.key] = true
			list.children = append(list.children, e)
		}
		return list, nil
	case schema.Leaf:
		text, err := scalarText(s, v)
		if err != nil {
			return nil, err
		}
		return &Node{model: s, values: []string{text}}, nil
	case schema.LeafList:
		items, ok := v.([]any)
		if !ok {
			return nil, badValue("%s takes an array", s.Name)
		}
		if len(items) == 0 {
			return nil, nil
		}
		n := &Node{model: s}
		for _, item := range items {
			text, err := scalarText(s, item)
			if err != nil {
				return nil, err
			}
			n.values = append(n.values, text)
		}
		return n, nil
	case schema.Flag:
		if items, ok := v.([]any); !ok || len(items) != 1 || items[0] != nil {
			return nil, badValue("%s takes [null]", s.Name)
		}
		return &Node{model: s}, nil
	}
	return nil, badValue("%s: unknown kind", s.Name)
}

// parseEntry reads v as an entry of the list s. key is the key the path
// gives, "" when the value has to carry it.
func parseEntry(s *schema.Node, v any, key string) (*Node, error) {
	o, ok := v.(*orderedjson.Object)
	if !ok {
		return nil, badValue("an entry of %s is an object", s.Name)
	}
	children, bodyKey, err := parseMembers(s, o)
	if err != nil {
		return nil, err
	}
	keys := keyValues(key)
	for k, v := range bodyKey {
		if old, ok := keys[k]; ok && old != v {
			return nil, badValue("%s differs from its path", k)
		}
		keys[k] = v
	}
	key, err = entryKey(s, keys)
	if err != nil {
		return nil, badValue("%v", err)
	}
	return &Node{model: s, key: key, children: children}, nil
}

// parseMembers reads the members of o as children of s, in schema order,
// and for a list the value of the key member, "" when it is absent.
func parseMembers(s *schema.Node, o *orderedjson.Object) (children []*Node, keys map[string]string, err error) {
	seen := map[string]bool{}
	byName := map[string]*Node{}
	for _, member := range *o {
		name, ok := localName(s, member.Name)
		if !ok {
			return nil, nil, badValue("%s is of another module", member.Name)
		}
		if seen[name] {
			return nil, nil, badValue("%s is given twice", name)
		}
		seen[name] = true
		if slices.Contains(s.Keys, name) {
			text, err := scalarText(s.Child(name), member.Value)
			if err != nil {
				return nil, nil, err
			}
			if keys == nil {
				keys = map[string]string{}
			}
			keys[name] = text
			continue
		}
		cs := s.Child(name)
		if cs == nil {
			return nil, nil, badValue("%s has no member %s", s.Name, name)
		}
		n, err := parseNode(cs, member.Value)
		if err != nil {
			return nil, nil, err
		}
		if n != nil {
			byName[name] = n
		}
	}
	for _, cs := range s.Children {
		if n := byName[cs.Name]; n != nil {
			children = append(children, n)
		}
	}
	return children, keys, nil
}

// scalarText is the canonical text of the JSON scalar v for the leaf s: a
// string, for a number type also a JSON number, for a boolean true or
// false only.
func scalarText(s *schema.Node, v any) (string, error) {
	base := s.Type.Base
	var text string
	switch x := v.(type) {
	case string:
		if base == schema.Boolean {
			return "", badValue("%s takes true or false", s.Name)
		}
		text = x
	case json.Number:
		if base != schema.Int32 && base != schema.Uint32 && !wide(base) {
			return "", badValue("%s takes a string", s.Name)
		}
		// The digits as written: a number of 64 bits does not fit a float.
		text = x.String()
	case bool:
		if base != schema.Boolean {
			return "", badValue("%s does not take a boolean", s.Name)
		}
		text = strconv.FormatBool(x)
	default:
		return "", badValue("%s takes a scalar", s.Name)
	}
	return canonical(s, text)
}

func canonical(s *schema.Node, text string) (string, error) {
	c, err := s.Canonical(text)
	if err != nil {
		if s.Secret {
			return "", badValue("%s: invalid secret value", s.Name)
		}
		return "", badValue("%s: %v", s.Name, err)
	}
	return c, nil
}
