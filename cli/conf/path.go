package conf

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
)

// PathElem is one step of a path below the root container: a node name and,
// for a list entry, the values of its keys.
type PathElem struct {
	Name string
	Keys map[string]string
}

var (
	// ErrUnknownNode reports a path that names no node of the grammar.
	ErrUnknownNode = errors.New("no such node")
	// ErrBadKey reports list keys that are missing, unknown, of the wrong
	// type, or given for a node that is not a list.
	ErrBadKey = errors.New("bad list key")
)

// Resolved is what a path names.
type Resolved struct {
	Node *Node
	// Path is the path with key values in canonical form.
	Path []PathElem
	// Value is what the tree holds at Path, nil when it holds nothing. A list
	// without keys at the end of a path is the whole list.
	Value any
}

// Resolve checks path against the grammar below root and looks it up in
// tree. An empty path is root itself.
func Resolve(root *Node, tree Tree, path []PathElem) (Resolved, error) {
	n := root
	canonical := make([]PathElem, 0, len(path))
	for i, e := range path {
		var c *Node
		if n.branch() {
			c = n.Child(e.Name)
		}
		if c == nil {
			return Resolved{}, fmt.Errorf("%s: %q: %w", n.path(), e.Name, ErrUnknownNode)
		}
		keys, err := canonicalKeys(c, e.Keys, i == len(path)-1)
		if err != nil {
			return Resolved{}, err
		}
		canonical = append(canonical, PathElem{Name: c.Name, Keys: keys})
		n = c
	}
	return Resolved{Node: n, Path: canonical, Value: lookup(root, tree, canonical)}, nil
}

// canonicalKeys checks the keys given for node c. A list at the end of a
// path may go without keys.
func canonicalKeys(c *Node, keys map[string]string, last bool) (map[string]string, error) {
	if c.Kind != KList {
		if len(keys) > 0 {
			return nil, fmt.Errorf("%s is not a list: %w", c.path(), ErrBadKey)
		}
		return nil, nil
	}
	if len(keys) == 0 && last {
		return nil, nil
	}
	want := fmt.Errorf("%s needs keys %s: %w", c.path(), strings.Join(c.Keys, ", "), ErrBadKey)
	if len(keys) != len(c.Keys) {
		return nil, want
	}
	out := make(map[string]string, len(keys))
	for _, k := range c.Keys {
		v, ok := keys[k]
		if !ok {
			return nil, want
		}
		leaf := c.Child(k)
		// Formatting and parsing again brings the value into canonical form.
		got, err := leaf.Type.Canonical(v)
		if err == nil {
			err = leaf.Type.typable(v)
		}
		if err != nil {
			return nil, fmt.Errorf("%s: key %s: %w: %w", c.path(), k, err, ErrBadKey)
		}
		out[k] = got
	}
	return out, nil
}

// lookup is what tree holds at a canonical path, nil if nothing.
func lookup(root *Node, tree Tree, path []PathElem) any {
	n := root
	var v any = tree
	for _, e := range path {
		cur, ok := v.(Tree)
		if !ok {
			return nil
		}
		n = n.Child(e.Name)
		v = cur[e.Name]
		if n.Kind == KList && e.Keys != nil {
			entries, _ := v.([]Tree)
			e, ok := findEntry(entries, e.Keys)
			if !ok {
				return nil
			}
			v = e
		}
		if v == nil {
			return nil
		}
	}
	if n.Kind == KFlag && v != true {
		return nil
	}
	return v
}

// Entry is the entry of list n among entries with the key values of like,
// nil when there is none.
func (n *Node) Entry(entries []Tree, like Tree) Tree {
	if i := entryIndex(entries, n, like); i >= 0 {
		return entries[i]
	}
	return nil
}

func findEntry(entries []Tree, keys map[string]string) (Tree, bool) {
	for _, e := range entries {
		if hasKeys(e, keys) {
			return e, true
		}
	}
	return nil, false
}

func hasKeys(e Tree, keys map[string]string) bool {
	for k, v := range keys {
		if s, _ := e[k].(string); s != v {
			return false
		}
	}
	return true
}

// entryKeys is the key values of entry e of list.
func entryKeys(list *Node, e Tree) map[string]string {
	out := make(map[string]string, len(list.Keys))
	for _, k := range list.Keys {
		out[k], _ = e[k].(string)
	}
	return out
}

// EncodeJSON encodes v, the value of node n, as RFC 7951 JSON. A container,
// a list entry, and each entry of a whole list, is an object whose members
// are qualified with module; an empty module leaves them bare.
func EncodeJSON(n *Node, v any, module string) ([]byte, error) {
	j, err := valueJSON(n, v)
	if err != nil {
		return nil, err
	}
	if module != "" {
		switch t := j.(type) {
		case map[string]any:
			j = qualify(t, module)
		case []any:
			for i, e := range t {
				if obj, ok := e.(map[string]any); ok {
					t[i] = qualify(obj, module)
				}
			}
		}
	}
	return json.Marshal(j)
}

func qualify(obj map[string]any, module string) map[string]any {
	out := make(map[string]any, len(obj))
	for name, v := range obj {
		out[module+":"+name] = v
	}
	return out
}

// FormatPath writes a path as "/name/list[key=value]", keys in order of
// their names.
func FormatPath(path []PathElem) string {
	var b strings.Builder
	for _, e := range path {
		b.WriteString("/" + e.Name)
		keys := make([]string, 0, len(e.Keys))
		for k := range e.Keys {
			keys = append(keys, k)
		}
		slices.Sort(keys)
		for _, k := range keys {
			fmt.Fprintf(&b, "[%s=%s]", k, e.Keys[k])
		}
	}
	return b.String()
}
