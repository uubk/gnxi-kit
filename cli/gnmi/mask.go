package gnmi

import (
	"strings"

	gpb "github.com/openconfig/gnmi/proto/gnmi"
)

// MaskKeys replaces, in place, each value of a secret list key that the
// elements of prefix and then of path name in one of models with the mask
// of that key, as a Get reads it. Either may be nil.
func MaskKeys(models []Model, prefix, path *gpb.Path) {
	elems := append(append([]*gpb.PathElem(nil), prefix.GetElem()...), path.GetElem()...)
	if len(elems) == 0 {
		return
	}
	for _, m := range models {
		if m.StateSchema != nil {
			continue
		}
		if name := elems[0].GetName(); name != m.Root.Name && name != m.Module.Name+":"+m.Root.Name {
			continue
		}
		n := m.Root
		for _, e := range elems[1:] {
			if n = n.Child(strings.TrimPrefix(e.GetName(), m.Module.Name+":")); n == nil {
				return
			}
			for k := range e.GetKey() {
				if c := n.Child(k); c != nil && c.Secret {
					e.Key[k] = c.Mask
				}
			}
		}
		return
	}
}
