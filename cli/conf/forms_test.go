package conf

import (
	"reflect"
	"testing"
)

// formsGrammar has a node of each way the switch prints a line otherwise
// than it was typed.
func formsGrammar(t *testing.T) *Node {
	t.Helper()
	root, err := Compile(Container("root", "",
		Container("auth", "authentication",
			Leaf("vlan", "vlan {}", String),
			Leaf("tries", "tries {}", String, Headless()),
		),
		List("host", "host {address} [port {port}]", "address port",
			Leaf("address", "", String),
			Leaf("port", "", String, Unprinted("514")),
		),
		List("pool", "pool {name}", "name", Fills(func(_, t Tree) {
			if _, ok := t["lease"]; !ok {
				t["lease"] = "1"
			}
		}),
			Leaf("name", "", String),
			Leaf("lease", "lease {}", String),
		),
		List("trap", "trap {address} [{kind}]", "address", Grouped(func(e Tree) int {
			if e["kind"] == "late" {
				return 1
			}
			return 0
		}), Leaf("address", "", String), Leaf("kind", "", String)),
		Flag("client", "client"),
		Flag("server", "server", PrintedAfterSibling("dns")),
		Leaf("dns", "dns {}", String),
	))
	if err != nil {
		t.Fatal(err)
	}
	return root
}

func TestForms(t *testing.T) {
	cases := []struct {
		name        string
		tree        Tree
		text        string
		parsedAgain Tree
	}{
		{"a block of headless lines only prints them without its line",
			Tree{"auth": Tree{"tries": "3"}}, " tries 3\n!\nend\n", nil},
		{"a block with another line prints its line",
			Tree{"auth": Tree{"vlan": "2", "tries": "3"}}, "authentication\n vlan 2\n tries 3\n!\nend\n", nil},
		{"a key at its default is left out and read back",
			Tree{"host": []Tree{{"address": "a", "port": "514"}, {"address": "a", "port": "70"}}},
			"host a\nhost a port 70\n!\nend\n", nil},
		{"a value the switch fills in",
			Tree{"pool": []Tree{{"name": "p"}}}, "pool p\n lease 1\n!\nend\n",
			Tree{"pool": []Tree{{"name": "p", "lease": "1"}}}},
		{"a node after a sibling that prints",
			Tree{"client": true, "server": true, "dns": "d"}, "client\n!\ndns d\n!\nserver\n!\nend\n", nil},
		{"a node at its place where the sibling prints nothing",
			Tree{"client": true, "server": true}, "client\n!\nserver\n!\nend\n", nil},
	}
	root := formsGrammar(t)
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := Render(root, Normalize(root, c.tree)); got != c.text {
				t.Errorf("Render = %q; want %q", got, c.text)
			}
			back, unparsed := Parse(root, c.text)
			want := c.parsedAgain
			if want == nil {
				want = Normalize(root, c.tree)
			}
			if len(unparsed) > 0 || !reflect.DeepEqual(Normalize(root, back), want) {
				t.Errorf("Parse = %v, %v; want %v", back, unparsed, want)
			}
		})
	}
}

// The switch prints the entries of a Grouped list by group, each group in
// the order made.
func TestGrouped(t *testing.T) {
	root := formsGrammar(t)
	cfg := NewConfig(root, Tree{})
	k := cfg.Cursor()
	for _, line := range []string{"trap c late", "trap b", "trap a"} {
		if _, err := k.Line(line); err != nil {
			t.Fatal(err)
		}
	}
	if got := cfg.Text(); got != "trap b\ntrap a\ntrap c late\n!\nend\n" {
		t.Errorf("Text = %q", got)
	}
}
