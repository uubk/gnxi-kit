package conf

import (
	"reflect"
	"strings"
	"testing"
)

// imageGrammar has nodes of either image and of both, and a line printed
// with two blanks.
func imageGrammar(t *testing.T) *Node {
	t.Helper()
	root, err := Compile(Container("root", "",
		Leaf("address", "address {}", IPv4Interface, OnImage(SwitchImage)),
		List("vlan", "vlan {id}", "id",
			Leaf("id", "", VlanID),
			Leaf("router-interface", "router-interface {}", VlanID, OnImage(RouterImage)),
			List("gateway", "gateway  {address} {metric}", "address", OnImage(SwitchImage),
				Leaf("address", "", IPv4),
				Leaf("metric", "", Uint(1, 5)),
			),
			Container("dual", "dual [  {vlan}]", Leaf("vlan", "", VlanID)),
		),
		Container("bgp", "bgp", OnImage(RouterImage), Leaf("as", "as {}", ASN)),
	))
	if err != nil {
		t.Fatal(err)
	}
	return root
}

func TestImages(t *testing.T) {
	root := imageGrammar(t)
	tree, unparsed := Parse(root, "address 192.0.2.5 255.255.255.0\nvlan 2\n router-interface 2\n gateway  192.0.2.1 1\nbgp\n as 64500\n")
	if len(unparsed) > 0 {
		t.Fatalf("unparsed %v", unparsed)
	}
	if as := root.Child("bgp").Child("as"); as.Image != RouterImage {
		t.Errorf("a node below a router node is of the %s image", as.Image)
	}
	cases := []struct {
		img  Image
		want []string
	}{
		{AnyImage, nil},
		{SwitchImage, []string{"/vlan/router-interface", "/bgp"}},
		{RouterImage, []string{"/address", "/vlan/gateway"}},
	}
	for _, c := range cases {
		if got := Missing(root, tree, c.img); !reflect.DeepEqual(got, c.want) {
			t.Errorf("Missing on the %s image = %v; want %v", c.img, got, c.want)
		}
	}
	yang := YANG(Module{Name: "m", Namespace: "urn:m", Prefix: "m"}, root)
	for _, want := range []string{"feature switch-image {", "feature router-image {", "leaf address {\n      m:cli \"address {}\";\n      if-feature switch-image;",
		"container bgp {\n      m:cli \"bgp\";\n      if-feature router-image;"} {
		if !strings.Contains(yang, want) {
			t.Errorf("the module lacks %q", want)
		}
	}
	if strings.Count(yang, "if-feature") != 4 {
		t.Errorf("if-feature on other nodes than the marked ones:\n%s", yang)
	}
}

// Two blanks in a template are printed, read as one and typed as one.
func TestGap(t *testing.T) {
	root := imageGrammar(t)
	cases := []struct{ text, typed string }{
		{"vlan 2\n gateway  192.0.2.1 1\n", "gateway 192.0.2.1 1"},
		{"vlan 2\n dual  7\n", "dual 7"},
		{"vlan 2\n dual\n", "dual"},
	}
	for _, c := range cases {
		tree, unparsed := Parse(root, c.text)
		if len(unparsed) > 0 {
			t.Errorf("%q: unparsed %v", c.text, unparsed)
			continue
		}
		if got := Render(root, tree); got != c.text+"!\nend\n" {
			t.Errorf("%q renders as %q", c.text, got)
		}
		again, _ := Parse(root, strings.ReplaceAll(c.text, "  ", " "))
		if !reflect.DeepEqual(again, tree) {
			t.Errorf("%q with one blank reads as %v", c.text, again)
		}
		vlan := root.Child("vlan")
		entry := tree["vlan"].([]Tree)[0]
		var line string
		for _, n := range vlan.Children {
			if v, ok := entry[n.Name]; ok && n.Cmd != "" {
				switch v := v.(type) {
				case Tree:
					line, _ = n.Line(v, nil, false)
				case []Tree:
					line, _ = n.Line(v[0], nil, false)
				}
			}
		}
		if line != c.typed {
			t.Errorf("%q is typed as %q; want %q", c.text, line, c.typed)
		}
	}
}
