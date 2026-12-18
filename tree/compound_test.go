package tree

import (
	"github.com/uubk/gnxi-kit/v2/schema"
	"strings"
	"testing"
)

func TestSecretErrorsOmitInput(t *testing.T) {
	s := (&schema.Schema{Module: "m", Root: &schema.Node{Name: "r", Children: []*schema.Node{{Name: "pin", Kind: schema.Leaf, Secret: true, Type: schema.Type{Base: schema.Uint32}}}}}).Bind()
	p, err := Resolve(s.Root, []Elem{{Name: "r"}, {Name: "pin"}})
	if err != nil {
		t.Fatal(err)
	}
	_, jsonErr := Build(s.Root, []byte(`{"r":{"pin":"not-for-logs"}}`))
	_, scalarErr := ParseScalar(p, "not-for-logs")
	for _, err := range []error{jsonErr, scalarErr} {
		if err == nil || strings.Contains(err.Error(), "not-for-logs") {
			t.Errorf("secret was accepted or echoed: %v", err)
		}
	}
}

func TestCompoundEdit(t *testing.T) {
	root := (&schema.Schema{Module: "m", Root: &schema.Node{Name: "r", Children: []*schema.Node{{Name: "port", Kind: schema.List, Keys: []string{"site", "id"}, Children: []*schema.Node{{Name: "site", Kind: schema.Leaf}, {Name: "id", Kind: schema.Leaf, Type: schema.Type{Base: schema.Uint32}}, {Name: "token", Kind: schema.Leaf, Secret: true}}}}}}).Bind().Root
	old, err := Build(root, []byte(`{"r":{"port":[{"site":"a/b","id":1,"token":"old"},{"site":"a/b","id":2,"token":"other"}]}}`))
	if err != nil {
		t.Fatal(err)
	}
	p, err := Resolve(root, []Elem{{Name: "r"}, {Name: "port", Keys: map[string]string{"site": "a/b", "id": "01"}}, {Name: "token"}})
	if err != nil {
		t.Fatal(err)
	}
	v, err := ParseScalar(p, "new")
	if err != nil {
		t.Fatal(err)
	}
	next, err := Update(old, p, v)
	if err != nil {
		t.Fatal(err)
	}
	u, d := Leaves(old, next, Top(root))
	if len(d) != 0 || len(u) != 1 || string(JSON(u[0].Node, false)) != `"new"` || u[0].Path.Elems()[1].Keys["id"] != "1" {
		t.Fatal(u, d)
	}
	if got := string(RootJSON(next.WithoutSecrets(), true)); got != `{"m:r":{"port":[{"site":"a/b","id":1},{"site":"a/b","id":2}]}}` {
		t.Fatal(got)
	}
	if _, err := Resolve(root, []Elem{{Name: "r"}, {Name: "port", Keys: map[string]string{"id": "1"}}}); err == nil {
		t.Fatal("partial keys accepted")
	}
}
