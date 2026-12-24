package conf

import (
	"reflect"
	"strings"
	"testing"
)

func quotedGrammar(t *testing.T) *Node {
	t.Helper()
	root, err := Compile(Container("root", "",
		Leaf("contact", "contact {}", Text, Quoted(), Overwrites()),
		Leaf("motd", "motd {}", Text, Overwrites()),
		Container("snmp", "",
			Leaf("location", "location {}", Text, Quoted(), Overwrites()),
		),
		List("port", "interface {id}", "id",
			Leaf("id", "", Uint(1, 48)),
			Leaf("name", "port-name {}", Text, Quoted(), Overwrites()),
			LeafList("rule", "{}", Statement("permit", "deny"), PerLine()),
		),
	))
	if err != nil {
		t.Fatal(err)
	}
	return root
}

func TestShownValue(t *testing.T) {
	root := quotedGrammar(t)
	cases := []struct {
		node     *Node
		in, want string
	}{
		{root.Child("contact"), `"Voice-2"`, `Voice-2`},
		{root.Child("contact"), `Voice-2`, `Voice-2`},
		{root.Child("contact"), `"Uplink  1"`, `Uplink  1`},
		{root.Child("contact"), `""Voice""`, `"Voice"`},
		{root.Child("contact"), `"a" and "b"`, `a" and "b`},
		{root.Child("contact"), `"Voice`, `"Voice`},
		{root.Child("contact"), `Voice"`, `Voice"`},
		// What stands between the quotes is no value of the leaf.
		{root.Child("contact"), `""`, `""`},
		{root.Child("contact"), `"`, `"`},
		{root.Child("contact"), `" a "`, `" a "`},
		// Not marked.
		{root.Child("motd"), `"Voice-2"`, `"Voice-2"`},
	}
	for _, c := range cases {
		if got := c.node.Shown(c.in); got != c.want {
			t.Errorf("%s: Shown(%s) = %s; want %s", c.node.Name, c.in, got, c.want)
		}
	}
}

func TestShownTree(t *testing.T) {
	root := quotedGrammar(t)
	text := "contact \"exampleCo NOC\"\nmotd \"hello\"\nlocation \"Building 1\"\n" +
		"interface 1\n port-name \"Voice-2\"\n permit \"a\"\n!\ninterface 2\n port-name Desk\n!\n"
	held, unparsed := Parse(root, text)
	if len(unparsed) > 0 {
		t.Fatalf("unparsed: %v", unparsed)
	}
	before := Clone(held)
	got := Shown(root, held)
	want := Tree{
		"contact": "exampleCo NOC",
		"motd":    `"hello"`,
		"snmp":    Tree{"location": "Building 1"},
		"port": []Tree{
			{"id": "1", "name": "Voice-2", "rule": []string{`permit "a"`}},
			{"id": "2", "name": "Desk"},
		},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("Shown = %v; want %v", got, want)
	}
	if !reflect.DeepEqual(held, before) {
		t.Errorf("Shown changed its tree: %v", held)
	}
	// The text the switch printed is what the tree renders, quotes and all.
	if rendered := Render(root, held); !strings.Contains(rendered, `port-name "Voice-2"`) {
		t.Errorf("rendered:\n%s", rendered)
	}
	// A tree without quotes to hide is returned itself.
	plain := Tree{"contact": "noc", "port": []Tree{{"id": "2", "name": "Desk"}}}
	if got := Shown(root, plain); reflect.ValueOf(got).Pointer() != reflect.ValueOf(plain).Pointer() {
		t.Error("Shown copied a tree it does not change")
	}
}

func TestHeld(t *testing.T) {
	root := quotedGrammar(t)
	held := Tree{
		"contact": `"exampleCo NOC"`,
		"snmp":    Tree{"location": "Building 1"},
		"port": []Tree{
			{"id": "1", "name": `"Voice-2"`},
			{"id": "2", "name": "Desk"},
			{"id": "3", "name": `""Lab""`},
			{"id": "4", "name": `" a "`},
		},
	}
	cases := []struct {
		name string
		edit func(t Tree)
		// want is the change to held; err a part of the error.
		want func(t Tree)
		err  string
	}{
		{"what Shown gives is what is held", func(Tree) {}, func(Tree) {}, ""},
		{"another value is taken as stated",
			func(t Tree) { t["port"].([]Tree)[0]["name"] = "Voice-3"; t["contact"] = "noc" },
			func(t Tree) { t["port"].([]Tree)[0]["name"] = "Voice-3"; t["contact"] = "noc" }, ""},
		{"the value of another entry is another value",
			func(t Tree) { t["port"].([]Tree)[1]["name"] = "Voice-2" },
			func(t Tree) { t["port"].([]Tree)[1]["name"] = "Voice-2" }, ""},
		{"a new entry",
			func(t Tree) { t["port"] = append(t["port"].([]Tree), Tree{"id": "5", "name": "New"}) },
			func(t Tree) { t["port"] = append(t["port"].([]Tree), Tree{"id": "5", "name": "New"}) }, ""},
		{"entries in another order",
			func(t Tree) { p := t["port"].([]Tree); p[0], p[2] = p[2], p[0] },
			func(t Tree) { p := t["port"].([]Tree); p[0], p[2] = p[2], p[0] }, ""},
		{"a value removed", func(t Tree) { delete(t, "contact") }, func(t Tree) { delete(t, "contact") }, ""},
		{"quotes around the value held without", func(t Tree) { t["port"].([]Tree)[1]["name"] = `"Desk"` }, nil, `"\"Desk\"" would read as "Desk"`},
		{"the value held, with its quotes", func(t Tree) { t["port"].([]Tree)[0]["name"] = `"Voice-2"` }, nil, "root/port/name"},
		{"quotes around a new value", func(t Tree) { t["snmp"] = Tree{"location": `"Room 2"`} }, nil, "root/snmp/location"},
		{"quotes that are not read away", func(t Tree) { t["contact"] = `""` }, func(t Tree) { t["contact"] = `""` }, ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			stated := Clone(Shown(root, held))
			c.edit(stated)
			got, err := Held(root, held, stated)
			if c.err != "" {
				if err == nil || !strings.Contains(err.Error(), c.err) {
					t.Fatalf("Held = %v, %v; want an error with %q", got, err, c.err)
				}
				return
			}
			want := Clone(held)
			c.want(want)
			if err != nil || !reflect.DeepEqual(got, want) {
				t.Errorf("Held = %v, %v; want %v", got, err, want)
			}
		})
	}
}

func TestQuotedCompile(t *testing.T) {
	for name, root := range map[string]*Node{
		"a word":      Container("root", "", Leaf("name", "name {}", String, Quoted())),
		"a leaf-list": Container("root", "", LeafList("rule", "{}", Text, PerLine(), Quoted())),
		"a body":      Container("root", "", Leaf("banner", "banner {}", Delimited, Body(), Quoted())),
		"a key":       Container("root", "", List("port", "port {name}", "name", Leaf("name", "", Text, Quoted()))),
		"a flag":      Container("root", "", Flag("on", "on", Quoted())),
	} {
		if _, err := Compile(root); err == nil || !strings.Contains(err.Error(), "is quoted") {
			t.Errorf("%s: Compile: %v; want it refused", name, err)
		}
	}
}

func TestQuotedYANG(t *testing.T) {
	yang := YANG(Module{Name: "m", Namespace: "urn:m", Prefix: "m"}, quotedGrammar(t))
	if !strings.Contains(yang, "  extension quoted {") {
		t.Errorf("the module declares no extension:\n%s", yang)
	}
	if got := strings.Count(yang, "m:quoted;"); got != 3 {
		t.Errorf("%d leaves carry the extension; want 3:\n%s", got, yang)
	}
}
