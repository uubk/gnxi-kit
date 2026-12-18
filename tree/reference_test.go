package tree

import (
	"github.com/uubk/gnxi-kit/v2/schema"
	"testing"
)

func TestReferencesStayInTheirSite(t *testing.T) {
	root := (&schema.Schema{Module: "m", Prefix: "m", Root: &schema.Node{Name: "r", Children: []*schema.Node{
		{Name: "site", Kind: schema.List, Keys: []string{"name"}, Children: []*schema.Node{
			{Name: "name", Kind: schema.Leaf}, {Name: "port", Kind: schema.List, Keys: []string{"id"}, Children: []*schema.Node{{Name: "id", Kind: schema.Leaf, Type: schema.Type{Base: schema.Uint32}}}},
			{Name: "uplink", Kind: schema.Leaf, Type: schema.Type{Path: "../port/id"}},
		}}, {Name: "primary", Kind: schema.Leaf, Type: schema.Type{Path: "/m:r/m:site/m:name"}},
	}}}).Bind().Root
	for _, tc := range []struct {
		doc   string
		valid bool
	}{
		{`{"r":{"primary":"b","site":[{"name":"a","uplink":1,"port":[{"id":1}]},{"name":"b"}]}}`, true},
		{`{"r":{"site":[{"name":"a","uplink":"1"},{"name":"b","port":[{"id":1}]}]}}`, false},
		{`{"r":{"primary":"a","site":[{"name":"b"}]}}`, false},
	} {
		_, err := Build(root, []byte(tc.doc))
		if (err == nil) != tc.valid {
			t.Errorf("%s: %v", tc.doc, err)
		}
	}
}
