package modeltest

import "github.com/uubk/gnxi-kit/v2/schema"

var ConfigModule = (&schema.Schema{Module: "demo", Organization: "Example", Revision: "2026-01-02", Root: &schema.Node{Name: "demo", Children: []*schema.Node{
	{Name: "interfaces", Children: []*schema.Node{ports("dummy", true), ports("ethernet", false)}},
	{Name: "service", Children: []*schema.Node{{Name: "ssh", Children: []*schema.Node{{Name: "port", Kind: schema.LeafList, Type: schema.Type{Base: schema.Uint32}}}}}},
	{Name: "system", Children: []*schema.Node{{Name: "host-name", Kind: schema.Leaf}, {Name: "password", Kind: schema.Leaf, Secret: true}}},
}}}).Bind()

var Config = ConfigModule.Root

// ports is a list of interfaces; dummy interfaces are ordered by the user.
func ports(name string, ordered bool) *schema.Node {
	return &schema.Node{Name: name, Kind: schema.List, Keys: []string{"name"}, UserOrdered: ordered, Children: []*schema.Node{
		{Name: "name", Kind: schema.Leaf}, {Name: "address", Kind: schema.LeafList}, {Name: "description", Kind: schema.Leaf}, {Name: "disable", Kind: schema.Flag},
		{Name: "mtu", Kind: schema.Leaf, Type: schema.Type{Base: schema.Uint32, Ranges: []schema.Range{{Min: 68, Max: 16000}}}},
		{Name: "offload", Children: []*schema.Node{{Name: "gro", Kind: schema.Flag}}},
	}}
}
