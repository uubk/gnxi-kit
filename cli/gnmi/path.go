package gnmi

import (
	"slices"

	gpb "github.com/openconfig/gnmi/proto/gnmi"
	"github.com/uubk/gnxi-kit/v2/cli/conf"
)

// target binds a resolved write path to its native grammar.
type target struct {
	top  bool
	tree *tree
	node *conf.Node
	path []conf.PathElem
}

func (s *Server) resolve(prefix, path *gpb.Path) (target, error) {
	module, p, err := s.reader.ResolveWrite(prefix, path)
	if err != nil {
		return target{}, err
	}
	t := target{top: p.Schema() == nil}
	for _, tr := range s.trees {
		if module == "" || module == tr.Module.Name {
			t.tree = tr
			break
		}
	}
	if !t.top {
		t.node = t.tree.Root
		for _, e := range p.Elems()[1:] {
			if t.node != nil {
				t.node = t.node.Child(e.Name)
			}
			t.path = append(t.path, conf.PathElem(e))
		}
	}
	return t, nil
}

func top(scope []*tree, name string) *tree {
	for _, t := range scope {
		if name == t.schema.Name || name == t.Module.Name+":"+t.schema.Name {
			return t
		}
	}
	return nil
}

func pathString(prefix, path *gpb.Path) string {
	var out []conf.PathElem
	for _, e := range slices.Concat(prefix.GetElem(), path.GetElem()) {
		out = append(out, conf.PathElem{Name: e.GetName(), Keys: e.GetKey()})
	}
	return conf.FormatPath(out)
}
