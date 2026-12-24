package conf

import (
	"errors"
	"reflect"
	"strings"
	"testing"
)

// modelGrammar has a node for each rule a Config follows.
func modelGrammar(t *testing.T) *Node {
	t.Helper()
	root, err := Compile(Container("root", "",
		Leaf("version", "ver {}", String, ReadOnly()),
		Leaf("hostname", "hostname {}", String, Overwrites()),
		Leaf("contact", "contact {}", String),
		Container("telnet", "", Bool("server", "telnet server", true)),
		List("vlan", "vlan {id} [name {name}] by port", "id", Overwrites(), Remove("no vlan {id}"), Prompt("config-vlan-{id}"),
			Leaf("id", "", VlanID),
			Leaf("name", "", String),
			LeafList("tagged", "tagged {*}", Port, Ports("ethe")),
		),
		List("route", "route {prefix} [{distance}]", "prefix",
			Leaf("prefix", "", Prefix),
			Leaf("distance", "", Uint(1, 255)),
		),
		List("user", "username {name} password {password}", "name", Overwrites(),
			Leaf("name", "", String),
			Leaf("password", "", String, Secret("***")),
		),
		List("community", "community {name} {access}", "name",
			Leaf("name", "", String, Secret("***")),
			Leaf("access", "", Enum("ro", "rw")),
		),
		List("port", "interface {id}", "id", Fixed(),
			Leaf("id", "", Uint(1, 48)),
			Flag("disable", "disable", Remove("enable")),
			Leaf("vrf", "vrf forwarding {}", String, Clears("address")),
			LeafList("address", "ip address {}", IPv4Interface, PerLine()),
			Leaf("rd", "rd {}", String, Once()),
		),
		Container("bgp", "router bgp",
			Derive(func(bgp Tree) {
				bgp["neighbor"] = append(bgp["neighbor"].([]Tree), Tree{"address": "2001:db8::1", "activate": false})
			}),
			List("neighbor", "", "address", Remove("no neighbor {address}"),
				Derived(func(_, n Tree) bool { return n["address"] == "2001:db8::1" }),
				Leaf("address", "", IP),
				Leaf("remote-as", "neighbor {address} remote-as {}", ASN),
				Bool("activate", "neighbor {address} activate", true),
			),
		),
	))
	if err != nil {
		t.Fatal(err)
	}
	return root
}

func TestConfig(t *testing.T) {
	type line struct {
		text string
		// err is nil, ErrRefused or ErrNoCommand.
		err     error
		cleared bool
		// mode is the mode after the line, empty at the top.
		mode string
	}
	ok := func(text string) line { return line{text: text} }
	in := func(text, mode string) line { return line{text: text, mode: mode} }
	refused := func(text, mode string) line { return line{text: text, err: ErrRefused, mode: mode} }
	unknown := func(text, mode string) line { return line{text: text, err: ErrNoCommand, mode: mode} }
	const (
		vlan5 = "config-vlan-5"
		// The grammar gives these blocks no prompt.
		block = "?"
	)
	cases := []struct {
		name  string
		start string
		lines []line
		// text is what the configuration prints after the lines.
		text string
	}{
		{
			name: "blocks are entered and left",
			lines: []line{
				in("vlan 5 name a by port", vlan5), in("tagged ethe 1/1/1 to 1/1/2", vlan5), ok("exit"),
				ok("hostname sw"), in("router bgp", block), in("neighbor 192.0.2.1 remote-as 64500", block), ok("exit"),
			},
			text: "hostname sw\n!\nvlan 5 name a by port\n tagged ethe 1/1/1 to 1/1/2\n!\n" +
				"router bgp\n neighbor 192.0.2.1 remote-as 64500\n no neighbor 2001:db8::1 activate\n!\nend\n",
		},
		{
			// The lines after it run in the outer mode.
			name:  "a line that enters no block leaves the mode as it is",
			lines: []line{unknown("vlan 5000 by port", ""), unknown("tagged ethe 1/1/1", ""), ok("hostname sw")},
			text:  "hostname sw\n!\nend\n",
		},
		{
			name: "only a line that enters a block is taken from inside another",
			lines: []line{
				in("vlan 5 by port", vlan5), in("vlan 6 by port", "config-vlan-6"),
				unknown("hostname sw", "config-vlan-6"), unknown("no vlan 5", "config-vlan-6"),
			},
			text: "vlan 5 by port\nvlan 6 by port\n!\nend\n",
		},
		{
			name:  "a value takes a removal first unless the command overwrites",
			start: "hostname a\ncontact a\n",
			lines: []line{
				ok("hostname b"), refused("contact b", ""), refused("no contact b", ""),
				ok("contact a"), ok("no contact a"), ok("contact b"), refused("no contact a", ""),
			},
			text: "hostname b\n!\ncontact b\n!\nend\n",
		},
		{
			name:  "the line of a block",
			start: "vlan 5 name a by port\nroute 192.0.2.0/24 5\n",
			lines: []line{
				refused("route 192.0.2.0/24 6", ""), ok("route 192.0.2.0/24"), ok("route 198.51.100.0/24"),
				// A block that is not there is taken away silently; so is the separator.
				ok("no route 192.0.2.0/24 5"), ok("no route 192.0.2.0/24"), ok("!"),
				in("vlan 5 name b by port", vlan5), ok("exit"),
				// A value the line leaves out stays.
				in("vlan 5 by port", vlan5), ok("exit"),
				ok("no vlan 5"), ok("no vlan 5"),
			},
			text: "route 198.51.100.0/24\n!\nend\n",
		},
		{
			name: "a value stands in a list once",
			lines: []line{
				in("vlan 5 by port", vlan5), in("tagged ethe 1/1/1 to 1/1/3", vlan5),
				refused("tagged ethe 1/1/3 to 1/1/4", vlan5), refused("no tagged ethe 1/1/9", vlan5),
				in("no tagged ethe 1/1/2", vlan5), ok("exit"),
				in("interface 1", block), in("ip address 192.0.2.1 255.255.255.0", block),
				refused("ip address 192.0.2.1 255.255.255.0", block), refused("no ip address 192.0.2.2 255.255.255.0", block),
				in("ip address 192.0.2.2 255.255.255.0", block), in("no ip address 192.0.2.1 255.255.255.0", block),
			},
			text: "vlan 5 by port\n tagged ethe 1/1/1 ethe 1/1/3\n!\ninterface 1\n ip address 192.0.2.2 255.255.255.0\n!\nend\n",
		},
		{
			name:  "a fixed block is entered, never removed, and not printed empty",
			start: "interface 2\n disable\n",
			lines: []line{
				in("interface 1", block), ok("exit"), refused("no interface 1", ""), refused("no interface 2", ""),
				in("interface 2", block), unknown("no disable", block), in("enable", block), refused("enable", block),
			},
			text: "end\n",
		},
		{
			name:  "a change that clears",
			start: "interface 1\n ip address 192.0.2.1 255.255.255.0\n",
			lines: []line{
				in("interface 1", block), {text: "vrf forwarding red", cleared: true, mode: block},
				in("ip address 192.0.2.1 255.255.255.0", block), refused("vrf forwarding blue", block),
				{text: "no vrf forwarding red", cleared: true, mode: block},
			},
			text: "end\n",
		},
		{
			name:  "values that stay",
			start: "ver 1\ninterface 1\n rd 1:1\n",
			lines: []line{
				refused("ver 2", ""), refused("no ver 1", ""),
				in("interface 1", block), refused("rd 2:2", block), refused("no rd 1:1", block), in("rd 1:1", block),
			},
			text: "ver 1\n!\ninterface 1\n rd 1:1\n!\nend\n",
		},
		{
			name: "a list without a command",
			lines: []line{
				in("router bgp", block), in("no neighbor 192.0.2.1", block),
				in("neighbor 192.0.2.1 remote-as 64500", block), refused("neighbor 192.0.2.1 remote-as 64501", block),
				in("no neighbor 192.0.2.1 activate", block), in("no neighbor 192.0.2.1 remote-as 64500", block),
				// The last command of an entry takes the entry with it.
				in("neighbor 192.0.2.1 activate", block), in("no neighbor 192.0.2.1", block), in("!", block),
				in("neighbor 192.0.2.2 remote-as 64500", block), in("neighbor 192.0.2.3 remote-as 64500", block),
				in("no neighbor 192.0.2.2", block), ok("exit"), ok("no telnet server"), ok("telnet server"),
			},
			text: "router bgp\n neighbor 192.0.2.3 remote-as 64500\n no neighbor 2001:db8::1 activate\n!\nend\n",
		},
		{
			name:  "a secret is printed as its mask",
			lines: []line{ok("username a password x"), ok("username a password y"), ok("username b password z"), ok("no username b password z")},
			text:  "username a password ***\n!\nend\n",
		},
		{
			name:  "a secret that keys an entry is printed as its mask, and no line names an entry by it",
			lines: []line{ok("community a ro"), ok("community b rw"), line{text: "no community *** rw", err: ErrMaskedKey}},
			text:  "community *** ro\ncommunity *** rw\n!\nend\n",
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			root := modelGrammar(t)
			start, unparsed := Parse(root, c.start)
			if len(unparsed) > 0 {
				t.Fatalf("start: %+v", unparsed)
			}
			cfg := NewConfig(root, start)
			cursor := cfg.Cursor()
			for _, l := range c.lines {
				effect, err := cursor.Line(l.text)
				if !errors.Is(err, l.err) || (l.err == nil && err != nil) || effect.Cleared != l.cleared {
					t.Fatalf("%q: cleared %t, %v; want %t, %v", l.text, effect.Cleared, err, l.cleared, l.err)
				}
				mode := ""
				if node, tree := cursor.Block(); node != nil {
					if mode = node.Mode(tree); mode == "" {
						mode = block
					}
				}
				if mode != l.mode || (mode == "") != (cursor.Depth() == 0) {
					t.Fatalf("%q: mode %q at depth %d; want %q", l.text, mode, cursor.Depth(), l.mode)
				}
			}
			if got := cfg.Text(); got != c.text {
				t.Errorf("text:\n%s\nwant:\n%s", got, c.text)
			}
		})
	}
}

func TestNormalize(t *testing.T) {
	root := modelGrammar(t)
	got := Normalize(root, Tree{
		"hostname": "sw",
		"unknown":  "x",
		"telnet":   Tree{"server": true},
		"vlan":     []Tree{{"id": "5", "tagged": []string{"1/1/3", "1/1/1", "1/1/3"}}, {"id": "6", "tagged": []string{}}},
		"port":     []Tree{{"id": "1"}, {"id": "2", "disable": false}, {"id": "3", "disable": true}},
		"bgp": Tree{"neighbor": []Tree{
			{"address": "192.0.2.1", "activate": true},
			{"address": "192.0.2.2", "activate": false},
			{"address": "2001:db8::1", "activate": false},
		}},
	})
	want := Tree{
		"hostname": "sw",
		"vlan":     []Tree{{"id": "5", "tagged": []string{"1/1/1", "1/1/3"}}, {"id": "6"}},
		"port":     []Tree{{"id": "3", "disable": true}},
		"bgp":      Tree{"neighbor": []Tree{{"address": "192.0.2.2", "activate": false}}},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("Normalize = %v; want %v", got, want)
	}
}

func TestLine(t *testing.T) {
	root := modelGrammar(t)
	vlan := Tree{"id": "5", "name": "a"}
	neighbor := Tree{"address": "192.0.2.1", "remote-as": "64500"}
	bgp := root.Child("bgp")
	cases := []struct {
		node   *Node
		tree   Tree
		own    any
		negate bool
		want   string
	}{
		{root.Child("vlan"), vlan, nil, false, "vlan 5 name a by port"},
		{root.Child("vlan"), Tree{"id": "5"}, nil, false, "vlan 5 by port"},
		{root.Child("vlan"), vlan, nil, true, "no vlan 5"},
		{root.Child("vlan").Child("tagged"), vlan, []string{"1/1/2", "1/1/1"}, true, "no tagged ethe 1/1/1 to 1/1/2"},
		{root.Child("hostname"), Tree{}, "sw", false, "hostname sw"},
		{root.Child("hostname"), Tree{}, "sw", true, "no hostname sw"},
		{root.Child("port").Child("address"), Tree{}, "192.0.2.1/24", false, "ip address 192.0.2.1 255.255.255.0"},
		{root.Child("port").Child("disable"), Tree{}, nil, true, "enable"},
		{root.Child("telnet").Child("server"), Tree{}, nil, true, "no telnet server"},
		{bgp.Child("neighbor"), neighbor, nil, true, "no neighbor 192.0.2.1"},
		{bgp.Child("neighbor").Child("remote-as"), neighbor, "64500", false, "neighbor 192.0.2.1 remote-as 64500"},
		{bgp.Child("neighbor").Child("activate"), neighbor, nil, true, "no neighbor 192.0.2.1 activate"},
		// A line without all its values, and a node without a line.
		{root.Child("vlan"), Tree{}, nil, false, ""},
		{bgp.Child("neighbor"), neighbor, nil, false, ""},
	}
	for _, c := range cases {
		got, ok := c.node.Line(c.tree, c.own, c.negate)
		if got != c.want || ok != (c.want != "") {
			t.Errorf("%s: Line(%v, %v, %t) = %q, %t; want %q", c.node.Name, c.tree, c.own, c.negate, got, ok, c.want)
		}
	}
	if got := root.Child("vlan").Mode(vlan); got != "config-vlan-5" {
		t.Errorf("Mode = %q", got)
	}
	if !root.Child("vlan").Block() || root.Child("route").Block() || strings.Contains(bgp.Mode(Tree{}), "config") {
		t.Error("Block or Mode of a node without a prompt")
	}
}

func TestEffect(t *testing.T) {
	cases := []struct {
		line    string
		node    string
		removal bool
		value   any
	}{
		{"hostname sw", "hostname", false, "sw"},
		{"no hostname sw", "hostname", true, nil},
		{"vlan 10 by port", "vlan", false, nil},
		{"tagged ethe 1/1/1", "tagged", false, []string{"1/1/1"}},
		{"exit", "", false, nil},
		{"no vlan 10", "vlan", true, nil},
		{"no telnet server", "server", true, nil},
		{"", "", false, nil},
	}
	k := NewConfig(modelGrammar(t), Tree{}).Cursor()
	for _, c := range cases {
		e, err := k.Line(c.line)
		if err != nil {
			t.Fatalf("%q: %v", c.line, err)
		}
		name := ""
		if e.Node != nil {
			name = e.Node.Name
		}
		if name != c.node || e.Removal != c.removal || !reflect.DeepEqual(e.Value, c.value) {
			t.Errorf("%q: %s, removal %t, value %v; want %s, %t, %v", c.line, name, e.Removal, e.Value, c.node, c.removal, c.value)
		}
	}
}
