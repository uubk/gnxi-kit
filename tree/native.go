package tree

import (
	"encoding/json"
	"fmt"
	"slices"
	"strconv"

	"github.com/uubk/gnxi-kit/v2/schema"
)

// FromNative binds already canonical data from a native reader without a
// JSON round trip. Containers and entries are M, lists []M, leaf-lists
// []string, flag and boolean values bool, and other scalars string.
// A false flag has no node. Use Build for untrusted input.
func FromNative[M ~map[string]any](s *schema.Node, value any) (*Node, error) {
	n := &Node{model: s}
	switch v := value.(type) {
	case M:
		if s.Kind != schema.Container && s.Kind != schema.List {
			break
		}
		if s.Kind == schema.List {
			keys := make(map[string]string, len(s.Keys))
			for _, name := range s.Keys {
				text, ok := v[name].(string)
				if !ok {
					return nil, fmt.Errorf("%s: missing key %s", s.Name, name)
				}
				keys[name] = text
			}
			raw, _ := json.Marshal(keys)
			n.key = string(raw)
		}
		for _, child := range s.Children {
			cv, ok := v[child.Name]
			if !ok || slices.Contains(s.Keys, child.Name) {
				continue
			}
			c, err := FromNative[M](child, cv)
			if err != nil {
				return nil, err
			}
			if c != nil {
				n.children = append(n.children, c)
			}
		}
		return n, nil
	case []M:
		if s.Kind != schema.List {
			break
		}
		for _, entry := range v {
			e, err := FromNative[M](s, entry)
			if err != nil {
				return nil, err
			}
			n.children = append(n.children, e)
		}
		return n, nil
	case []string:
		if s.Kind != schema.LeafList {
			break
		}
		n.values = slices.Clone(v)
		return n, nil
	case string:
		if s.Kind != schema.Leaf {
			break
		}
		n.values = []string{v}
		return n, nil
	case bool:
		switch {
		case s.Kind == schema.Flag && !v:
			return nil, nil
		case s.Kind == schema.Flag:
			return n, nil
		case s.Kind == schema.Leaf && s.Type.Base == schema.Boolean:
			n.values = []string{strconv.FormatBool(v)}
			return n, nil
		}
	}
	return nil, fmt.Errorf("%s: unexpected native value %T", s.Name, value)
}
