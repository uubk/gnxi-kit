package conf

import (
	"reflect"
	"strings"
	"testing"
)

// lineGrammar has templates with values of varying width and flags in the
// line of their parent.
func lineGrammar(t *testing.T) *Node {
	t.Helper()
	root, err := Compile(Container("root", "",
		List("server", "server {address} [port {port}] [{usage}] [key {key}] [dot1x {dot1x}]", "address",
			Evidenced(Typed),
			Leaf("address", "", IP),
			Leaf("port", "", Uint(1, 65535)),
			Leaf("usage", "", Enum("default", "accounting-only")),
			Leaf("key", "", Key, Secret("...")),
			Flag("dot1x", ""),
		),
		Leaf("source", "source {}", Union(IPv4, Interface)),
		Leaf("mode", "mode {}", Enum("gre ip", "ipv6ip")),
		Container("acl", "acl", Evidenced(Printed),
			Leaf("name", "name {}", Text, Evidenced(Captured)),
			LeafList("rule", "{}", Statement("permit", "deny", "remark"), PerLine(), Ordered()),
		),
	))
	if err != nil {
		t.Fatal(err)
	}
	return root
}

func TestVariableWidth(t *testing.T) {
	cases := []struct {
		line string
		want Tree
	}{
		{"server 192.0.2.1", Tree{"server": []Tree{{"address": "192.0.2.1"}}}},
		{"server 192.0.2.1 dot1x", Tree{"server": []Tree{{"address": "192.0.2.1", "dot1x": true}}}},
		{"server 192.0.2.1 key 2 $abc= dot1x", Tree{"server": []Tree{{"address": "192.0.2.1", "key": "2 $abc=", "dot1x": true}}}},
		{"server 192.0.2.1 port 1812 default key secret", Tree{"server": []Tree{{"address": "192.0.2.1", "port": "1812", "usage": "default", "key": "secret"}}}},
		{"source loopback 1", Tree{"source": "loopback 1"}},
		{"source 192.0.2.9", Tree{"source": "192.0.2.9"}},
		{"mode gre ip", Tree{"mode": "gre ip"}},
		{"acl\n name Uplink  to core\n permit ip any any\n remark the rest\n deny ip any any", Tree{"acl": Tree{
			"name": "Uplink  to core",
			"rule": []string{"permit ip any any", "remark the rest", "deny ip any any"},
		}}},
	}
	root := lineGrammar(t)
	for _, c := range cases {
		got, unparsed := Parse(root, c.line)
		if len(unparsed) > 0 || !reflect.DeepEqual(got, c.want) {
			t.Errorf("%q: Parse = %v, %v; want %v", c.line, got, unparsed, c.want)
			continue
		}
		want := strings.Join(strings.Fields(c.line), " ")
		if back := strings.Join(strings.Fields(strings.TrimSuffix(Render(root, got), "!\nend\n")), " "); back != want {
			t.Errorf("%q: Render = %q", c.line, back)
		}
	}
	for _, bad := range []string{"server 192.0.2.1 accounting", "source 2001:db8::1", "mode gre", "acl\n frobnicate"} {
		if _, unparsed := Parse(root, bad); len(unparsed) == 0 {
			t.Errorf("%q parses", bad)
		}
	}
}

func TestEvidence(t *testing.T) {
	root := lineGrammar(t)
	cases := []struct {
		node *Node
		want Evidence
	}{
		{root, Captured},
		{root.Child("source"), Captured},
		{root.Child("server"), Typed},
		{root.Child("server").Child("key"), Typed},
		{root.Child("acl"), Printed},
		{root.Child("acl").Child("rule"), Printed},
		{root.Child("acl").Child("name"), Captured},
	}
	for _, c := range cases {
		if c.node.Evidence != c.want {
			t.Errorf("%s: evidence %s; want %s", c.node.path(), c.node.Evidence, c.want)
		}
	}
	yang := YANG(Module{Name: "m", Prefix: "m"}, root)
	for _, want := range []string{"container root {\n    m:evidence captured;", "list server {\n      m:cli", "m:evidence typed;", "m:evidence printed;"} {
		if !strings.Contains(yang, want) {
			t.Errorf("YANG lacks %q", want)
		}
	}
	if n := strings.Count(yang, ":evidence "); n != 4 {
		t.Errorf("YANG has %d evidence statements; want 4:\n%s", n, yang)
	}
}

func TestOrderedValues(t *testing.T) {
	cfg := NewConfig(lineGrammar(t), Tree{})
	k := cfg.Cursor()
	for _, line := range []string{"acl", "permit ip any any", "deny ip any any", "no permit ip any any", "permit ip any any"} {
		if _, err := k.Line(line); err != nil {
			t.Fatalf("%q: %v", line, err)
		}
	}
	if got, want := cfg.Tree()["acl"].(Tree)["rule"], []string{"deny ip any any", "permit ip any any"}; !reflect.DeepEqual(got, want) {
		t.Errorf("rules %v; want %v", got, want)
	}
}
