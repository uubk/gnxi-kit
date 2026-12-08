package schema

import "strings"

func (s *Schema) bindReferences(parents map[*Node]*Node) {
	for n := range parents {
		path := n.Type.Path
		if path == "" {
			continue
		}
		parts := strings.Split(path, "/")
		scope := n
		local := func(name string) string { return strings.TrimPrefix(name, s.Prefix+":") }
		if parts[0] == "" && len(parts) > 1 && local(parts[1]) == s.Root.Name {
			scope = s.Root
			parts = parts[2:]
		} else {
			for len(parts) > 0 && parts[0] == ".." && scope != nil {
				scope = parents[scope]
				parts = parts[1:]
			}
		}
		leaf := scope
		for _, name := range parts {
			if leaf == nil {
				break
			}
			leaf = leaf.Child(local(name))
		}
		if scope == nil || leaf == nil || leaf.Kind != Leaf && leaf.Kind != LeafList {
			panic("schema: invalid leafref " + path)
		}
		n.refScope, n.refLeaf = scope, leaf
	}
	for n := range parents {
		if n.refLeaf == nil {
			continue
		}
		dest := n
		seen := map[*Node]bool{}
		for dest.refLeaf != nil {
			if seen[dest] {
				panic("schema: cyclic leafref " + n.Type.Path)
			}
			seen[dest] = true
			dest = dest.refLeaf
		}
		path := n.Type.Path
		n.Type = dest.Type
		n.Type.Path = path
	}
}
