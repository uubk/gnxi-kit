package gnmi

import (
	"slices"
	"strconv"

	gpb "github.com/openconfig/gnmi/proto/gnmi"
	"github.com/uubk/gnxi-kit/v2/schema"
	data "github.com/uubk/gnxi-kit/v2/tree"
)

// ProtoUpdates renders the visible leaves in schema order. The last
// element of path names the node; for a whole list it carries no keys.
func ProtoUpdates(n *data.Node, path *gpb.Path) []*gpb.Update {
	var out []*gpb.Update
	var visit func(*data.Node, *gpb.Path)
	child := func(p *gpb.Path, name string) *gpb.Path {
		return &gpb.Path{Origin: p.GetOrigin(), Elem: append(slices.Clip(p.GetElem()), &gpb.PathElem{Name: name})}
	}
	visit = func(n *data.Node, p *gpb.Path) {
		if n == nil || n.Schema().Secret {
			return
		}
		s := n.Schema()
		var val *gpb.TypedValue
		switch {
		case n.IsList():
			for _, e := range n.Children() {
				elems := slices.Clone(p.GetElem())
				last := len(elems) - 1
				name := s.Name
				if last >= 0 {
					name = elems[last].GetName()
					elems = elems[:last]
				}
				visit(e, &gpb.Path{Origin: p.GetOrigin(), Elem: append(elems, &gpb.PathElem{Name: name, Key: e.Keys()})})
			}
			return
		case s.Kind == schema.Container || n.IsEntry():
			keys := n.Keys()
			for _, c := range s.Children {
				if v, ok := keys[c.Name]; ok {
					out = append(out, &gpb.Update{Path: child(p, c.Name), Val: protoScalar(c.Type.Base, v)})
				} else if ch := n.Child(c); ch != nil {
					visit(ch, child(p, c.Name))
				}
			}
			return
		case s.Kind == schema.Flag:
			val = &gpb.TypedValue{Value: &gpb.TypedValue_BoolVal{BoolVal: true}}
		case s.Kind == schema.LeafList:
			list := &gpb.ScalarArray{}
			for _, v := range n.Values() {
				list.Element = append(list.Element, protoScalar(s.Type.Base, v))
			}
			val = &gpb.TypedValue{Value: &gpb.TypedValue_LeaflistVal{LeaflistVal: list}}
		default:
			val = protoScalar(s.Type.Base, n.Values()[0])
		}
		out = append(out, &gpb.Update{Path: p, Val: val})
	}
	visit(n, path)
	return out
}

func protoScalar(base schema.Base, v string) *gpb.TypedValue {
	switch base {
	case schema.Uint32, schema.Uint64, schema.Counter64:
		if i, err := strconv.ParseUint(v, 10, 64); err == nil {
			return &gpb.TypedValue{Value: &gpb.TypedValue_UintVal{UintVal: i}}
		}
	case schema.Int32:
		if i, err := strconv.ParseInt(v, 10, 32); err == nil {
			return &gpb.TypedValue{Value: &gpb.TypedValue_IntVal{IntVal: i}}
		}
	case schema.Decimal:
		if f, err := strconv.ParseFloat(v, 64); err == nil {
			return &gpb.TypedValue{Value: &gpb.TypedValue_DoubleVal{DoubleVal: f}}
		}
	case schema.Boolean:
		return &gpb.TypedValue{Value: &gpb.TypedValue_BoolVal{BoolVal: v == "true"}}
	}
	return &gpb.TypedValue{Value: &gpb.TypedValue_StringVal{StringVal: v}}
}
