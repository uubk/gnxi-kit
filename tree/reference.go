package tree

import "github.com/uubk/gnxi-kit/v2/schema"

// Validate checks leafrefs after a batch of edits, when all entries exist.
func (n *Node) Validate() error {
	type query struct {
		scope *Node
		leaf  *schema.Node
	}
	index := map[query]map[string]bool{}
	ancestors := map[*schema.Node]*Node{}
	return n.walk(func(v *Node) error {
		ancestors[v.model] = v
		scope, leaf := v.model.Reference()
		if leaf == nil {
			return nil
		}
		q := query{ancestors[scope], leaf}
		if q.scope == nil {
			return badValue("validate %s from the module root", v.model.Name)
		}
		allowed := index[q]
		if allowed == nil {
			allowed = map[string]bool{}
			err := q.scope.walk(func(dest *Node) error {
				if dest.model == leaf {
					for _, val := range dest.values {
						allowed[val] = true
					}
				}
				return nil
			})
			if err != nil {
				return err
			}
			index[q] = allowed
		}
		for _, val := range v.values {
			if !allowed[val] {
				return badValue("%s has no referent at %s", v.model.Name, v.model.Type.Path)
			}
		}
		return nil
	})
}

// walk visits instance nodes, including the key leaves of each entry.
func (n *Node) walk(visit func(*Node) error) error {
	if !n.IsList() {
		if err := visit(n); err != nil {
			return err
		}
	}
	if n.IsEntry() {
		keys := keyValues(n.key)
		for _, name := range n.model.Keys {
			if err := visit(&Node{model: n.model.Child(name), values: []string{keys[name]}}); err != nil {
				return err
			}
		}
	}
	for _, c := range n.children {
		if err := c.walk(visit); err != nil {
			return err
		}
	}
	return nil
}
