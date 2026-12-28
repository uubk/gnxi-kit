package schema_test

import (
	"bytes"
	"github.com/uubk/gnxi-kit/v2/schema"
	"github.com/uubk/gnxi-kit/v2/schematest"
	"strings"
	"testing"
)

func TestModule(t *testing.T) {
	s := (&schema.Schema{Module: "example", Prefix: "ex", Namespace: "urn:example", Revision: "2026-01-02", Root: &schema.Node{Name: "config", Children: []*schema.Node{
		{Name: "link", Kind: schema.List, Keys: []string{"zone", "name"}, Children: []*schema.Node{{Name: "zone", Kind: schema.Leaf}, {Name: "name", Kind: schema.Leaf, Type: schema.Type{Pattern: "[a-z]+"}}}},
		{Name: "route", Kind: schema.List, Keys: []string{"name"}, UserOrdered: true, Children: []*schema.Node{{Name: "name", Kind: schema.Leaf}}},
		{Name: "peer", Kind: schema.Leaf, Type: schema.Type{Path: "../link/name"}},
		{Name: "offset", Kind: schema.Leaf, Type: schema.Type{Base: schema.Int32, Ranges: []schema.Range{{Min: -7, Max: 3}}}, Defaults: []string{"-2"}},
		{Name: "labels", Kind: schema.LeafList, Defaults: []string{"", "blue"}},
		{Name: "token", Kind: schema.Leaf, Secret: true},
		{Name: "since", Kind: schema.Leaf, YANGType: "yang:date-and-time;"},
	}}}).Bind()
	var b bytes.Buffer
	if err := s.YANG(&b); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`key "zone name"`, `ex:secret;`, `pattern "[a-z]+"`, `type leafref`, `range "-7..3"`, `default "-2"`, `default "";`, `default "blue";`, `import ietf-yang-types { prefix yang; }`, `type yang:date-and-time;`} {
		if !strings.Contains(b.String(), want) {
			t.Errorf("missing %s", want)
		}
	}
	_, route, _ := strings.Cut(b.String(), "list route {")
	route, _, _ = strings.Cut(route, "leaf name")
	if n := strings.Count(b.String(), "ordered-by user;"); n != 2 || !strings.Contains(route, "ordered-by user;") {
		t.Errorf("want ordered-by user on the route list and the leaf-list only, got %d in\n%s", n, b.String())
	}
	schematest.Validate(t, s)
}
