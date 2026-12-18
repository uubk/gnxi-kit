// Package modeltest supplies schemas for protocol and tree tests.
package modeltest

import "github.com/uubk/gnxi-kit/v2/schema"

// State returns a new module of read-only data, demo-oper.
func State() *schema.Schema {
	return (&schema.Schema{
		Module: "demo-oper", Namespace: "urn:uubk:demo-oper", Prefix: "test-oper",
		Description: "Test state.", Revision: "2026-11-28", State: true,
		Root: &schema.Node{Name: "test-oper", Kind: schema.Container, Children: []*schema.Node{
			{Name: "item", Kind: schema.List, Keys: []string{"name"}, Help: "items", Children: []*schema.Node{
				{Name: "name", Kind: schema.Leaf},
				{Name: "address", Kind: schema.LeafList, Type: schema.Type{Base: schema.String}},
				{Name: "counters", Kind: schema.Container, Children: []*schema.Node{
					{Name: "rx-bytes", Kind: schema.Leaf, Type: schema.Type{Base: schema.Counter64}},
				}},
				{Name: "mtu", Kind: schema.Leaf, Type: schema.Type{Base: schema.Uint32}},
				{Name: "up", Kind: schema.Leaf, Type: schema.Type{Base: schema.Boolean}},
				{Name: "size", Kind: schema.Leaf, Type: schema.Type{Base: schema.Uint64}},
				{Name: "load", Kind: schema.Leaf, Type: schema.Type{Base: schema.Decimal}},
			}},
		}},
	}).Bind()
}
