package conf

import (
	"bytes"
	"encoding/json"
	"fmt"
)

// MarshalJSON encodes tree as the JSON of YANG data (RFC 7951) under the
// grammar's root container.
func MarshalJSON(m Module, root *Node, tree Tree) ([]byte, error) {
	v, err := toJSON(root, tree)
	if err != nil {
		return nil, err
	}
	return json.MarshalIndent(map[string]any{m.Name + ":" + root.Name: v}, "", "  ")
}

// UnmarshalJSON is the inverse of MarshalJSON. Values are checked against
// their types and brought into canonical form.
func UnmarshalJSON(m Module, root *Node, data []byte) (Tree, error) {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	var top map[string]any
	if err := dec.Decode(&top); err != nil {
		return nil, fmt.Errorf("decode: %w", err)
	}
	key := m.Name + ":" + root.Name
	body, ok := top[key].(map[string]any)
	if !ok || len(top) != 1 {
		return nil, fmt.Errorf("want a single object %q", key)
	}
	return branchFromJSON(root, body)
}

func toJSON(n *Node, tree Tree) (map[string]any, error) {
	out := map[string]any{}
	for name, v := range tree {
		c := n.Child(name)
		if c == nil {
			return nil, fmt.Errorf("%s: no node %q", n.path(), name)
		}
		j, err := valueJSON(c, v)
		if err != nil {
			return nil, err
		}
		if j != nil {
			out[name] = j
		}
	}
	return out, nil
}

// valueJSON is v, the value of node c, as a value for encoding/json. An
// unset flag is nil.
func valueJSON(c *Node, v any) (any, error) {
	switch v := v.(type) {
	case Tree:
		return toJSON(c, v)
	case []Tree:
		entries := make([]any, 0, len(v))
		for _, e := range v {
			j, err := toJSON(c, e)
			if err != nil {
				return nil, err
			}
			entries = append(entries, j)
		}
		return entries, nil
	case []string:
		values := make([]any, 0, len(v))
		for _, one := range v {
			values = append(values, scalarJSON(c, one))
		}
		return values, nil
	case string:
		return scalarJSON(c, v), nil
	case bool:
		switch {
		case c.Kind == KBool:
			return v, nil
		case v:
			return []any{nil}, nil
		}
		return nil, nil
	default:
		return nil, fmt.Errorf("%s: unexpected value %T", c.path(), v)
	}
}

func scalarJSON(c *Node, v string) any {
	if c.Type.Numeric {
		return json.Number(v)
	}
	return v
}

func branchFromJSON(n *Node, obj map[string]any) (Tree, error) {
	out := Tree{}
	for name, v := range obj {
		c := n.Child(name)
		if c == nil {
			return nil, fmt.Errorf("%s: no node %q", n.path(), name)
		}
		got, err := nodeFromJSON(c, v)
		if err != nil {
			return nil, err
		}
		if got != nil {
			out[name] = got
		}
	}
	for _, k := range n.Keys {
		if _, ok := out[k]; !ok {
			return nil, fmt.Errorf("%s: entry without key %q", n.path(), k)
		}
	}
	return out, nil
}

func nodeFromJSON(c *Node, v any) (any, error) {
	mismatch := mismatchJSON(c, v)
	switch c.Kind {
	case KContainer:
		obj, ok := v.(map[string]any)
		if !ok {
			return nil, mismatch
		}
		return branchFromJSON(c, obj)
	case KList:
		items, ok := v.([]any)
		if !ok {
			return nil, mismatch
		}
		entries := make([]Tree, 0, len(items))
		for _, item := range items {
			obj, ok := item.(map[string]any)
			if !ok {
				return nil, mismatch
			}
			e, err := branchFromJSON(c, obj)
			if err != nil {
				return nil, err
			}
			if entryIndex(entries, c, e) >= 0 {
				return nil, fmt.Errorf("%s: an entry with the keys of another one: %w", c.path(), ErrBadKey)
			}
			entries = append(entries, e)
		}
		return entries, nil
	case KLeafList:
		items, ok := v.([]any)
		if !ok {
			return nil, mismatch
		}
		values := make([]string, 0, len(items))
		for _, item := range items {
			s, err := scalarFromJSON(c, item)
			if err != nil {
				return nil, err
			}
			values = append(values, s)
		}
		return values, nil
	case KFlag:
		if items, ok := v.([]any); !ok || len(items) != 1 || items[0] != nil {
			return nil, mismatch
		}
		return true, nil
	case KBool:
		b, ok := v.(bool)
		if !ok {
			return nil, mismatch
		}
		return b, nil
	default:
		return scalarFromJSON(c, v)
	}
}

func scalarFromJSON(c *Node, v any) (string, error) {
	var s string
	switch v := v.(type) {
	case string:
		s = v
	case json.Number:
		s = v.String()
	default:
		return "", mismatchJSON(c, v)
	}
	// The mask of a secret stands for the one held there, which Held finds.
	if c.masked() && s == c.Mask {
		return s, nil
	}
	// Formatting and parsing again applies the same checks as a command line.
	got, err := c.Type.Canonical(s)
	if err == nil {
		err = c.Type.typable(s)
	}
	switch {
	case err != nil && c.Secret:
		// The error quotes the value.
		return "", fmt.Errorf("%s: the secret is not a valid value", c.path())
	case err != nil:
		return "", fmt.Errorf("%s: %w", c.path(), err)
	}
	return got, nil
}

// mismatchJSON tells that v is not the JSON of a value of c, and what is.
func mismatchJSON(c *Node, v any) error {
	want := map[Kind]string{
		KContainer: "an object", KList: "an array of objects, one per entry", KLeafList: "an array of strings or numbers",
		KFlag: "[null], which sets it; a delete removes it", KBool: "true or false", KLeaf: "a string or a number",
	}[c.Kind]
	got := "that"
	switch v.(type) {
	case nil:
		got = "null"
	case bool:
		got = "a boolean"
	case string:
		got = "a string"
	case json.Number:
		got = "a number"
	case []any:
		got = "an array"
	case map[string]any:
		got = "an object"
	}
	return fmt.Errorf("%s: the value is %s, not %s", c.path(), want, got)
}
