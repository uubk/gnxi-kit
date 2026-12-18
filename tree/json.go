package tree

import (
	"bytes"
	"cmp"
	"encoding/json"
	"slices"

	"github.com/uubk/gnxi-kit/v2/schema"
)

// JSON renders the value of n as gNMI carries it: an object for a container
// or list entry, an array for a list or leaf-list, a scalar for a leaf,
// [null] for a flag. ietf qualifies the members of the outermost object,
// or of each entry of a list, with the module name, and writes 64-bit
// integers and decimals as strings at every depth.
func JSON(n *Node, ietf bool) []byte {
	b := newWriter()
	writeValue(b, n, ietf, ietf)
	return b.Bytes()
}

// SortedJSON renders RFC 7951 scalar values with lexically ordered
// object members. qualify includes module names on the outer members.
func SortedJSON(n *Node, qualify bool) []byte {
	b := newWriter()
	b.sorted = true
	b.enc.SetEscapeHTML(true)
	writeValue(b, n, true, qualify)
	return b.Bytes()
}

// RootJSON renders the whole tree below its top container.
func RootJSON(tree *Node, ietf bool) []byte {
	b := newWriter()
	b.WriteByte('{')
	writeName(b, tree.model, tree.model.Name, ietf)
	writeValue(b, tree, ietf, false)
	b.WriteByte('}')
	return b.Bytes()
}

// writeName writes the member name of a node of the module s belongs to.
func writeName(b *writer, s *schema.Node, name string, qualify bool) {
	if qualify {
		name = s.Module + ":" + name
	}
	writeString(b, name)
	b.WriteByte(':')
}

// writer is a buffer with the encoder of its strings.
type writer struct {
	bytes.Buffer
	enc    *json.Encoder
	sorted bool
}

func newWriter() *writer {
	w := &writer{}
	w.enc = json.NewEncoder(&w.Buffer)
	w.enc.SetEscapeHTML(false)
	return w
}

func writeString(b *writer, s string) {
	// A string always encodes.
	_ = b.enc.Encode(s)
	b.Truncate(b.Len() - 1) // the newline Encode adds
}

// wide reports whether base is a number that IETF JSON writes as a string.
func wide(base schema.Base) bool {
	return base == schema.Counter64 || base == schema.Uint64 || base == schema.Decimal
}

func writeScalar(b *writer, t schema.Type, v string, ietf bool) {
	switch {
	case t.Base == schema.Int32, t.Base == schema.Uint32, t.Base == schema.Boolean, wide(t.Base) && !ietf:
		b.WriteString(v)
	default:
		writeString(b, v)
	}
}

// writeValue writes n; qualify applies to the members of the object written,
// or of the entries of the list written.
func writeValue(b *writer, n *Node, ietf, qualify bool) {
	switch {
	case n.IsList():
		b.WriteByte('[')
		for i, e := range n.children {
			if i > 0 {
				b.WriteByte(',')
			}
			writeValue(b, e, ietf, qualify)
		}
		b.WriteByte(']')
	case n.model.Kind == schema.Container || n.IsEntry():
		b.WriteByte('{')
		children := n.children
		if n.IsEntry() {
			keys := keyValues(n.key)
			children = make([]*Node, 0, len(n.model.Keys)+len(n.children))
			for _, k := range n.model.Keys {
				children = append(children, &Node{model: n.model.Child(k), values: []string{keys[k]}})
			}
			children = append(children, n.children...)
		}
		if b.sorted {
			if !n.IsEntry() {
				children = slices.Clone(children)
			}
			slices.SortFunc(children, func(a, b *Node) int { return cmp.Compare(a.model.Name, b.model.Name) })
		}
		for i, c := range children {
			if i > 0 {
				b.WriteByte(',')
			}
			writeName(b, n.model, c.model.Name, qualify)
			writeValue(b, c, ietf, false)
		}
		b.WriteByte('}')
	case n.model.Kind == schema.Leaf:
		writeScalar(b, n.model.Type, n.values[0], ietf)
	case n.model.Kind == schema.LeafList:
		b.WriteByte('[')
		for i, v := range n.values {
			if i > 0 {
				b.WriteByte(',')
			}
			writeScalar(b, n.model.Type, v, ietf)
		}
		b.WriteByte(']')
	case n.model.Kind == schema.Flag:
		b.WriteString("[null]")
	}
}
