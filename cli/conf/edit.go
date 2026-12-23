package conf

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
)

// ErrKeyLeaf reports an edit of a key leaf, which the path of its entry
// sets.
var ErrKeyLeaf = errors.New("a key leaf is set by the path of its entry")

// DecodeJSON is the inverse of EncodeJSON for node n. For one entry of list
// n, keys are the key values of its path, which the value may leave out;
// nil keys decode the whole list. A member name may carry module as its
// prefix ("module:name"). Values are checked against their types and
// brought into canonical form.
func DecodeJSON(n *Node, keys map[string]string, data []byte, module string) (any, error) {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return nil, fmt.Errorf("decode: %w", err)
	}
	if dec.More() {
		return nil, errors.New("decode: data after the value")
	}
	v = unqualify(v, module)
	if n.Kind != KList || keys == nil {
		return nodeFromJSON(n, v)
	}
	obj, ok := v.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("%s: an entry is an object, not %T", n.path(), v)
	}
	for k, kv := range keys {
		if _, has := obj[k]; !has {
			obj[k] = kv
		}
	}
	return branchFromJSON(n, obj)
}

// unqualify takes the module prefix off the member names of every object in v.
func unqualify(v any, module string) any {
	switch v := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(v))
		for name, m := range v {
			out[strings.TrimPrefix(name, module+":")] = unqualify(m, module)
		}
		return out
	case []any:
		for i, m := range v {
			v[i] = unqualify(m, module)
		}
	}
	return v
}

// Delete returns a copy of tree without what path names. Path is canonical,
// as Resolve gives it; the empty path is all of tree. A path that holds
// nothing is no error.
func Delete(root *Node, tree Tree, path []PathElem) (Tree, error) {
	if len(path) == 0 {
		return Tree{}, nil
	}
	out := Clone(tree)
	holder, n, err := walk(root, out, path, false)
	if err != nil || holder == nil {
		return out, err
	}
	last := path[len(path)-1]
	if n.Kind == KList && last.Keys != nil {
		entries, _ := holder[n.Name].([]Tree)
		if i := keyIndex(entries, last.Keys); i >= 0 {
			setEntries(holder, n, slices.Delete(entries, i, i+1))
		}
		return out, nil
	}
	delete(holder, n.Name)
	return out, nil
}

// Replace returns a copy of tree with value at path in place of what path
// holds: a value of the node, as DecodeJSON gives it. A list entry takes the
// key values of the path.
func Replace(root *Node, tree Tree, path []PathElem, value any) (Tree, error) {
	return put(root, tree, path, value, false)
}

// Merge returns a copy of tree with value merged in at path: a container or
// list entry keeps what value does not name, a list keeps the entries value
// does not name, and anything else is replaced.
func Merge(root *Node, tree Tree, path []PathElem, value any) (Tree, error) {
	return put(root, tree, path, value, true)
}

func put(root *Node, tree Tree, path []PathElem, value any, merge bool) (Tree, error) {
	if len(path) == 0 {
		v, ok := value.(Tree)
		if !ok {
			return nil, fmt.Errorf("%s: want a container, got %T", root.path(), value)
		}
		if !merge {
			return Clone(v), nil
		}
		out := Clone(tree)
		if err := mergeBranch(root, out, Clone(v)); err != nil {
			return nil, err
		}
		return out, nil
	}
	out := Clone(tree)
	holder, n, err := walk(root, out, path, true)
	if err != nil {
		return nil, err
	}
	value = cloneValue(value)
	last := path[len(path)-1]
	if n.Kind == KList && last.Keys != nil {
		e, ok := value.(Tree)
		if !ok {
			return nil, fmt.Errorf("%s: want an entry, got %T", n.path(), value)
		}
		if err := entryKeysOf(n, e, last.Keys); err != nil {
			return nil, err
		}
		entries, _ := holder[n.Name].([]Tree)
		switch i := keyIndex(entries, last.Keys); {
		case i < 0:
			holder[n.Name] = append(entries, e)
		case merge:
			if err := mergeBranch(n, entries[i], e); err != nil {
				return nil, err
			}
		default:
			entries[i] = e
		}
		return out, nil
	}
	if merge {
		if err := mergeValue(n, holder, value); err != nil {
			return nil, err
		}
	} else {
		holder[n.Name] = value
	}
	return out, nil
}

// walk finds the tree that holds the last element of path. With create it
// makes the containers and list entries on the way; without, it returns a
// nil holder where one is missing.
func walk(root *Node, tree Tree, path []PathElem, create bool) (Tree, *Node, error) {
	n, t := root, tree
	for i, e := range path {
		c := n.Child(e.Name)
		if c == nil {
			return nil, nil, fmt.Errorf("%s: %q: %w", n.path(), e.Name, ErrUnknownNode)
		}
		if i == len(path)-1 {
			if n.Kind == KList && slices.Contains(n.Keys, c.Name) {
				return nil, nil, fmt.Errorf("%s: %w", c.path(), ErrKeyLeaf)
			}
			return t, c, nil
		}
		switch c.Kind {
		case KContainer:
			sub, ok := t[c.Name].(Tree)
			if !ok {
				if !create {
					return nil, c, nil
				}
				sub = Tree{}
				t[c.Name] = sub
			}
			t = sub
		case KList:
			if e.Keys == nil {
				return nil, nil, fmt.Errorf("%s needs keys inside a path: %w", c.path(), ErrBadKey)
			}
			entries, _ := t[c.Name].([]Tree)
			j := keyIndex(entries, e.Keys)
			if j < 0 {
				if !create {
					return nil, c, nil
				}
				entry := Tree{}
				for k, v := range e.Keys {
					entry[k] = v
				}
				t[c.Name] = append(entries, entry)
				j = len(entries)
				entries = t[c.Name].([]Tree)
			}
			t = entries[j]
		default:
			return nil, nil, fmt.Errorf("%s: %q: %w", c.path(), path[i+1].Name, ErrUnknownNode)
		}
		n = c
	}
	return nil, nil, errors.New("empty path")
}

// entryKeysOf checks the key values of entry e of list n against keys, and
// fills in those e leaves out.
func entryKeysOf(n *Node, e Tree, keys map[string]string) error {
	for _, k := range n.Keys {
		v, has := e[k]
		switch {
		case !has:
			e[k] = keys[k]
		case v != keys[k]:
			return fmt.Errorf("%s: key %s is %v in the value and %s in the path", n.path(), k, v, keys[k])
		}
	}
	return nil
}

func keyIndex(entries []Tree, keys map[string]string) int {
	return slices.IndexFunc(entries, func(e Tree) bool { return hasKeys(e, keys) })
}

// mergeBranch merges src, a tree of n, into dst.
func mergeBranch(n *Node, dst, src Tree) error {
	for name, v := range src {
		c := n.Child(name)
		if c == nil {
			return fmt.Errorf("%s: %q: %w", n.path(), name, ErrUnknownNode)
		}
		if err := mergeValue(c, dst, v); err != nil {
			return err
		}
	}
	return nil
}

// mergeValue merges v, a value of c, into the tree that holds c.
func mergeValue(c *Node, holder Tree, v any) error {
	mismatch := fmt.Errorf("%s: unexpected value %T", c.path(), v)
	switch c.Kind {
	case KContainer:
		src, ok := v.(Tree)
		if !ok {
			return mismatch
		}
		dst, ok := holder[c.Name].(Tree)
		if !ok {
			holder[c.Name] = src
			return nil
		}
		return mergeBranch(c, dst, src)
	case KList:
		src, ok := v.([]Tree)
		if !ok {
			return mismatch
		}
		dst, _ := holder[c.Name].([]Tree)
		for _, e := range src {
			if i := keyIndex(dst, entryKeys(c, e)); i >= 0 {
				if err := mergeBranch(c, dst[i], e); err != nil {
					return err
				}
			} else {
				dst = append(dst, e)
			}
		}
		setEntries(holder, c, dst)
	default:
		holder[c.Name] = v
	}
	return nil
}

// Clone is a deep copy of tree.
func Clone(tree Tree) Tree {
	if tree == nil {
		return Tree{}
	}
	return cloneValue(tree).(Tree)
}

func cloneValue(v any) any {
	switch v := v.(type) {
	case Tree:
		out := make(Tree, len(v))
		for k, m := range v {
			out[k] = cloneValue(m)
		}
		return out
	case []Tree:
		out := make([]Tree, len(v))
		for i, e := range v {
			out[i] = cloneValue(e).(Tree)
		}
		return out
	case []string:
		return slices.Clone(v)
	}
	return v
}
