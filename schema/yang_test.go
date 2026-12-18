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
	schematest.Validate(t, s)
}
