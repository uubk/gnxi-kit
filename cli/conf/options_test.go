package conf

import (
	"errors"
	"testing"
)

// optionsGrammar has a node for each way the switch takes or prints a line
// that an option of the grammar states.
func optionsGrammar(t *testing.T) *Node {
	t.Helper()
	root, err := Compile(Container("root", "",
		Flag("server", "server enable", Repeats(RepeatRefused)),
		LeafList("cause", "cause {}", String, PerLine(), Sorted(), Repeats(RepeatTaken)),
		List("user", "user {name} [privilege {privilege}] password {password}", "name", Overwrites(),
			Leaf("name", "", String),
			Leaf("privilege", "", Uint(0, 5)),
			Leaf("password", "", String),
		),
		List("acl", "acl {name}", "name", Content(), PrintedAfter("port"),
			Leaf("name", "", String),
			LeafList("rule", "{}", Statement("permit", "deny"), PerLine()),
		),
		List("vlan", "vlan {id}", "id",
			Leaf("id", "", VlanID),
			LeafList("member", "member {}", Uint(1, 48), PerLine()),
			Flag("stp", "stp", Admits(func(_ *Node, _, vlan Tree, _ any) error {
				if vlan["member"] == nil {
					return &Ignored{Text: "Warning: no ports"}
				}
				return nil
			})),
			Container("auth", "auth", Admits(func(_ *Node, _, vlan Tree, _ any) error {
				if vlan["member"] == nil {
					return &PrintedError{Text: "error - no ports"}
				}
				return nil
			}), Flag("on", "on")),
		),
		List("port", "interface {id}", "id", Fixed(),
			Leaf("id", "", Uint(1, 48)),
			Flag("disable", "disable"),
		),
		List("host", "host {address} [version {version}] [key {key}]", "address version", Overwrites(), Sorted(),
			Grouped(func(e Tree) int { return boolInt(e["version"] == "v3") }),
			Remove("no host {address} [version {version}]"), RemoveAbsent("error: no such host"),
			Leaf("address", "", IPv4),
			Leaf("version", "", Enum("v1", "v2c", "v3"), Implied("v1")),
			Leaf("key", "", String, Stays()),
		),
		LeafList("router", "router {*}", IPv4, Members()),
		List("edge", "", "port", Sorted(),
			Leaf("port", "", Port),
			Flag("on", "edge {port} on"),
		),
		List("rstp", "rstp {port} [cost {cost}] [edge {edge}]", "port", Content(), Overwrites(),
			Leaf("port", "", Port),
			Flag("edge", ""),
			Leaf("cost", "", Uint(1, 100), Stays()),
		),
	))
	if err != nil {
		t.Fatal(err)
	}
	return root
}

func TestOptions(t *testing.T) {
	type line struct {
		text    string
		err     error
		ignored bool
	}
	ok := func(text string) line { return line{text: text} }
	cases := []struct {
		name  string
		lines []line
		text  string
	}{
		{"a flag typed again is refused", []line{ok("server enable"), {text: "server enable", err: ErrRefused}}, "server enable\n!\nend\n"},
		{"a member typed again is taken, sorted", []line{ok("cause b"), ok("cause a"), ok("cause b")}, "cause a\ncause b\n!\nend\n"},
		{"an entry of its own line overwritten loses what it leaves out",
			[]line{ok("user a privilege 4 password x"), ok("user a password y")}, "user a password y\n!\nend\n"},
		{"a block without content counts as absent", []line{ok("acl x"), ok("exit")}, "end\n"},
		{"a block printed after another section", []line{ok("acl x"), ok("permit any"), ok("exit"), ok("interface 1"), ok("disable")},
			"interface 1\n disable\n!\nacl x\n permit any\n!\nend\n"},
		{"a line ignored where the block lacks ports", []line{ok("vlan 2"), {text: "stp", ignored: true}}, "vlan 2\n!\nend\n"},
		{"a block refused where it lacks ports", []line{ok("vlan 2"), {text: "auth", err: ErrRefused}, ok("member 3"), ok("stp"), ok("auth")},
			"vlan 2\n member 3\n stp\n auth\n!\nend\n"},
		{"a key a line leaves out holds its implied value, the removal too", []line{ok("host 192.0.2.2"), ok("host 192.0.2.1 version v2c"),
			ok("host 192.0.2.1"), ok("host 192.0.2.1 version v1"), ok("no host 192.0.2.2"), {text: "no host 192.0.2.2", err: ErrRefused}},
			"host 192.0.2.1 version v1\nhost 192.0.2.1 version v2c\n!\nend\n"},
		{"entries sorted by their keys in their groups", []line{ok("host 192.0.2.1 version v3"), ok("host 192.0.2.9"), ok("host 192.0.2.5")},
			"host 192.0.2.5 version v1\nhost 192.0.2.9 version v1\nhost 192.0.2.1 version v3\n!\nend\n"},
		{"a value that stays where the line typed again leaves it out", []line{ok("host 192.0.2.1 key k"), ok("host 192.0.2.1")},
			"host 192.0.2.1 version v1 key k\n!\nend\n"},
		{"members added to a line and taken away", []line{ok("router 192.0.2.1"), ok("router 192.0.2.3 192.0.2.2"),
			{text: "router 192.0.2.1", err: ErrRefused}, ok("no router 192.0.2.3")}, "router 192.0.2.1 192.0.2.2\n!\nend\n"},
		{"ports sorted by their numbers", []line{ok("edge 1/1/10 on"), ok("edge 1/1/4 on")}, "edge 1/1/4 on\nedge 1/1/10 on\n!\nend\n"},
		{"an entry whose line holds all it has counts as absent with its keys alone, and keeps what stays",
			[]line{ok("rstp 1/1/5"), ok("rstp 1/1/4 edge"), ok("rstp 1/1/4 cost 5"), ok("rstp 1/1/4 edge")}, "rstp 1/1/4 cost 5 edge\n!\nend\n"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			root := optionsGrammar(t)
			cfg := NewConfig(root, Tree{})
			k := cfg.Cursor()
			for _, l := range c.lines {
				eff, err := k.Line(l.text)
				if !errors.Is(err, l.err) || (l.err == nil && err != nil) || (eff.Ignored != nil) != l.ignored {
					t.Fatalf("%q: %v, ignored %v; want %v, %t", l.text, err, eff.Ignored, l.err, l.ignored)
				}
			}
			if got := cfg.Text(); got != c.text {
				t.Errorf("text:\n%s\nwant:\n%s", got, c.text)
			}
		})
	}
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

// A removal leaves out a key at its implied value.
func TestImpliedRemoval(t *testing.T) {
	host := optionsGrammar(t).Child("host")
	for _, c := range []struct {
		entry Tree
		want  string
	}{
		{Tree{"address": "192.0.2.1", "version": "v1"}, "no host 192.0.2.1"},
		{Tree{"address": "192.0.2.1", "version": "v2c"}, "no host 192.0.2.1 version v2c"},
	} {
		if got, _ := host.Line(c.entry, nil, true); got != c.want {
			t.Errorf("%v: %q, want %q", c.entry, got, c.want)
		}
	}
	if got, _ := host.Line(Tree{"address": "192.0.2.1", "version": "v1"}, nil, false); got != "host 192.0.2.1 version v1" {
		t.Errorf("the line: %q", got)
	}
}
