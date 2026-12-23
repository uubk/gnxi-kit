package conf

import (
	"reflect"
	"strings"
	"testing"
)

func TestKeywordRanges(t *testing.T) {
	ranges := testPorts("ethe")
	cases := []struct {
		line  string
		ports []string
	}{
		{"ethe 1/1/2", []string{"1/1/2"}},
		{"ethe 1/1/2 ethe 1/1/48", []string{"1/1/2", "1/1/48"}},
		{"ethe 1/1/1 ethe 1/1/3 to 1/1/5 ethe 2/1/1", []string{"1/1/1", "1/1/3", "1/1/4", "1/1/5", "2/1/1"}},
		// Two neighbours are already a range.
		{"ethe 2/3/4 to 2/3/5", []string{"2/3/4", "2/3/5"}},
		// A range never crosses a slot.
		{"ethe 1/1/48 ethe 1/2/1", []string{"1/1/48", "1/2/1"}},
	}
	for _, c := range cases {
		got, err := ranges.Parse(strings.Fields(c.line))
		if err != nil || !reflect.DeepEqual(got, c.ports) {
			t.Errorf("Parse(%q) = %v, %v; want %v", c.line, got, err, c.ports)
		}
		if back := strings.Join(ranges.Format(c.ports), " "); back != c.line {
			t.Errorf("Format(%v) = %q; want %q", c.ports, back, c.line)
		}
	}
	for _, bad := range []string{"1/1/1", "ethe", "ethe 1/1", "ethe 1/1/5 to 1/1/3", "ethe 1/1/1 to 2/1/3", "ethe 1/1/1 to 1/1/2000000000"} {
		if got, err := ranges.Parse(strings.Fields(bad)); err == nil {
			t.Errorf("Parse(%q) = %v; want an error", bad, got)
		}
	}
}

func TestTypes(t *testing.T) {
	cases := []struct {
		name  string
		typ   *Type
		words string
		value string
	}{
		{"netmask", IPv4Interface, "203.0.113.10 255.255.255.128", "203.0.113.10/25"},
		{"host mask", IPv4Interface, "10.0.0.1 255.255.255.255", "10.0.0.1/32"},
		{"ipv6 interface", IPv6Interface, "2001:db8:1:a001:1000:1000:1000:1001/120", "2001:db8:1:a001:1000:1000:1000:1001/120"},
		{"prefix", Prefix, "203.0.113.128/25", "203.0.113.128/25"},
		{"null route", NextHop, "null0", "null0"},
		{"vlan", VlanID, "1243", "1243"},
		{"mac", MAC, "0000.5e00.5301", "0000.5e00.5301"},
		{"text", Text, "Uplink to core, room 2", "Uplink to core, room 2"},
		{"statement", Statement("permit", "deny"), "permit ip any any", "permit ip any any"},
		{"phrase", Enum("gre ip", "ipv6ip"), "gre ip", "gre ip"},
		{"interface", Interface, "loopback 1", "loopback 1"},
		{"port interface", Interface, "ethernet 1/1/1", "ethernet 1/1/1"},
		{"union", Union(IPv4, Interface), "ve 10", "ve 10"},
		{"plain key", Key, "secret", "secret"},
		{"encrypted key", Key, "2 $LV5afDgzVg==", "2 $LV5afDgzVg=="},
		{"delimited", Delimited, "$Welcome$", "Welcome"},
		{"port", Port, "1/1/48", "1/1/48"},
	}
	for _, c := range cases {
		got, err := c.typ.parse(strings.Fields(c.words))
		if err != nil || got != c.value {
			t.Errorf("%s: parse(%q) = %q, %v; want %q", c.name, c.words, got, err, c.value)
			continue
		}
		if back := strings.Join(c.typ.format(got), " "); back != c.words {
			t.Errorf("%s: format(%q) = %q; want %q", c.name, got, back, c.words)
		}
	}
	rejected := []struct {
		name  string
		typ   *Type
		words string
	}{
		{"vlan 0", VlanID, "0"},
		{"vlan 4095", VlanID, "4095"},
		{"host bits in a prefix", Prefix, "203.0.113.129/25"},
		{"hole in a netmask", IPv4Interface, "10.0.0.1 255.0.255.0"},
		{"ipv4 as ipv6", IPv6, "10.0.0.1"},
		{"enum", Enum("short", "long"), "medium"},
		{"mac with colons", MAC, "00:00:5e:00:53:01"},
		{"statement lead", Statement("permit", "deny"), "remark x"},
		{"phrase half", Enum("gre ip", "ipv6ip"), "gre"},
		{"interface kind", Interface, "port 1"},
		{"union", Union(IPv4, Interface), "2001:db8::1"},
		{"unequal delimiters", Delimited, "$Welcome#"},
		{"a delimiter inside", Delimited, "$Pay $5$"},
		{"quotes as delimiters", Delimited, `"Welcome"`},
		{"a key of one digit", Key, "1"},
	}
	for _, c := range rejected {
		if got, err := c.typ.parse(strings.Fields(c.words)); err == nil {
			t.Errorf("%s: parse(%q) = %q; want an error", c.name, c.words, got)
		}
	}
	// Values a client states, in too few words for the type.
	short := []struct {
		name  string
		typ   *Type
		value string
	}{
		{"address without a length", IPv4Interface, "10.0.0.1"},
		{"interface kind alone", Interface, "ve"},
		{"empty interface", Interface, ""},
		{"union member alone", Union(IPv4, Interface), "ve"},
		{"next hop or interface", Union(NextHop, Interface), "tunnel"},
		{"port number past int", Port, "1/1/99999999999999999999"},
		{"port number past the bound", Port, "1/1/1000"},
		{"port number with a sign", Port, "+1/1/1"},
	}
	for _, c := range short {
		if got, err := c.typ.Canonical(c.value); err == nil {
			t.Errorf("%s: Canonical(%q) = %q; want an error", c.name, c.value, got)
		}
	}
}

func testGrammar(t *testing.T) *Node {
	t.Helper()
	root, err := Compile(Container("root", "",
		Leaf("hostname", "hostname {}", String),
		Container("telnet", "", Bool("server", "telnet server", true)),
		List("vlan", "vlan {id} [name {name}] by port", "id",
			Leaf("id", "", VlanID),
			Leaf("name", "", String),
			LeafList("tagged", "tagged {*}", Port, Ports("ethe")),
			Flag("spanning-tree", "spanning-tree"),
		),
		List("vrf", "vrf {name}", "name", Exit("exit-vrf"),
			Leaf("name", "", String),
			List("address-family", "address-family {afi}", "afi", Indent(0), Exit("exit-address-family"),
				Leaf("afi", "", Enum("ipv4", "ipv6")),
				Leaf("rd", "rd {}", String),
			),
			Leaf("rd", "rd {}", String),
		),
		List("neighbor", "", "address",
			Leaf("address", "", IP),
			Leaf("remote-as", "neighbor {address} remote-as {}", ASN),
			Bool("activate", "neighbor {address} activate", true),
		),
		Container("ntp", "ntp", LeafList("server", "server {}", IP, PerLine())),
	))
	if err != nil {
		t.Fatal(err)
	}
	return root
}

func TestParse(t *testing.T) {
	text := strings.Join([]string{
		"hostname sw",
		"no telnet server",
		"vlan 5 name users by port",
		" tagged ethe 1/1/1 to 1/1/2 ",
		" spanning-tree",
		"!",
		"vlan 6 by port",
		"vrf a",
		" address-family ipv4",
		" rd 1:1",
		" exit-address-family",
		" rd 2:2",
		"exit-vrf",
		"neighbor 10.0.0.1 remote-as 65000",
		"no neighbor 10.0.0.2 activate",
		"end",
		"hostname after-the-end",
	}, "\n")
	want := Tree{
		"hostname": "sw",
		"telnet":   Tree{"server": false},
		"vlan": []Tree{
			{"id": "5", "name": "users", "tagged": []string{"1/1/1", "1/1/2"}, "spanning-tree": true},
			{"id": "6"},
		},
		"vrf": []Tree{{
			"name":           "a",
			"address-family": []Tree{{"afi": "ipv4", "rd": "1:1"}},
			"rd":             "2:2",
		}},
		"neighbor": []Tree{
			{"address": "10.0.0.1", "remote-as": "65000"},
			{"address": "10.0.0.2", "activate": false},
		},
	}
	root := testGrammar(t)
	got, unparsed := Parse(root, text)
	if len(unparsed) != 0 {
		t.Fatalf("unparsed: %+v", unparsed)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("tree:\n got %v\nwant %v", got, want)
	}
	again, _ := Parse(root, Render(root, got))
	if !reflect.DeepEqual(again, want) {
		t.Fatalf("rendered text parses to %v", again)
	}
}

// A block the switch keeps for itself is no configuration: its lines are
// neither read nor told as lines without a command.
func TestParseSkipsOwnBlocks(t *testing.T) {
	root, err := Compile(Container("test", "", Owns("crypto pki "),
		Leaf("hostname", "hostname {}", String),
		Container("crypto", "", Leaf("key", "crypto key {}", String))))
	if err != nil {
		t.Fatal(err)
	}
	text := "hostname sw\n!\ncrypto pki certificate chain TP-self-signed-1\n certificate self-signed 01\n  30820229 30820192\n  \tquit\n" +
		"crypto pki trustpoint TP-self-signed-1\n enrollment selfsigned\ncrypto key k1\nunknown line\n its block\nend\n"
	tree, unparsed := Parse(root, text)
	if want := (Tree{"hostname": "sw", "crypto": Tree{"key": "k1"}}); !reflect.DeepEqual(tree, want) {
		t.Errorf("tree = %v; want %v", tree, want)
	}
	if len(unparsed) != 2 || unparsed[0].Text != "unknown line" || unparsed[1].Text != " its block" {
		t.Errorf("unparsed = %+v; want the unknown line and its block", unparsed)
	}
}

func TestParseKeepsUnknownLinesApart(t *testing.T) {
	cases := []struct {
		name, text string
		want       []Unparsed
	}{
		{"at the top", "frobnicate 3\nhostname sw\n", []Unparsed{{1, "root", "frobnicate 3"}}},
		{"in a block", "vlan 5 by port\n frobnicate\n spanning-tree\n", []Unparsed{{2, "root/vlan", " frobnicate"}}},
		// A block with an exit line holds on to lines it does not know.
		{"in a closed block", "vrf a\n frobnicate\n rd 2:2\nexit-vrf\n", []Unparsed{{2, "root/vrf", " frobnicate"}}},
		{"a value of the wrong type", "vlan 5000 by port\n", []Unparsed{{1, "root", "vlan 5000 by port"}}},
	}
	for _, c := range cases {
		_, got := Parse(testGrammar(t), c.text)
		if !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: unparsed = %+v; want %+v", c.name, got, c.want)
		}
	}
}

func TestRenderHidesDefaults(t *testing.T) {
	root := testGrammar(t)
	tree := Tree{
		"telnet":   Tree{"server": true},
		"neighbor": []Tree{{"address": "10.0.0.1", "remote-as": "65000", "activate": true}},
	}
	want := "neighbor 10.0.0.1 remote-as 65000\n!\nend\n"
	if got := Render(root, tree); got != want {
		t.Errorf("Render = %q; want %q", got, want)
	}
}

func TestCompileRejects(t *testing.T) {
	cases := []struct {
		name string
		root *Node
	}{
		{"an unknown placeholder", Container("root", "", List("vlan", "vlan {id}", "id"))},
		{"a key that is no leaf", Container("root", "", List("vlan", "vlan", "id"))},
		{"an unbalanced group", Container("root", "", Leaf("a", "a [ {}", String))},
		{"a rest placeholder on a leaf", Container("root", "", Leaf("a", "a {*}", String))},
		{"a flag outside a group", Container("root", "", List("a", "a {id} {f}", "id", Leaf("id", "", String), Flag("f", "")))},
		{"an ordered leaf", Container("root", "", Leaf("a", "a {}", String, Ordered()))},
		{"a body on a container", Container("root", "", Container("a", "a", Body()))},
		{"a block that keeps without overwriting", Container("root", "",
			Container("a", "a [b {b}]", KeepsWhen(func(_, _ Tree) bool { return true }), Flag("b", "")))},
		{"a node of one image below one of the other", Container("root", "",
			Container("a", "a", OnImage(RouterImage), Flag("b", "b", OnImage(SwitchImage))))},
		{"printed text with a command", Container("root", "", Leaf("a", "a {}", Verbatim))},
		{"printed text below a command", Container("root", "", List("a", "a {id}", "id", Leaf("id", "", Uint(1, 9)), Leaf("b", "", Verbatim)))},
	}
	for _, c := range cases {
		if _, err := Compile(c.root); err == nil {
			t.Errorf("%s: Compile succeeded", c.name)
		}
	}
}

func TestJSON(t *testing.T) {
	root := testGrammar(t)
	m := Module{Name: "m"}
	tree := Tree{
		"hostname": "sw",
		"telnet":   Tree{"server": false},
		"vlan":     []Tree{{"id": "5", "tagged": []string{"1/1/1"}, "spanning-tree": true}},
	}
	data, err := MarshalJSON(m, root, tree)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`"id": 5`, `"spanning-tree": [`, `"server": false`, `"m:root"`} {
		if !strings.Contains(string(data), want) {
			t.Errorf("JSON lacks %s:\n%s", want, data)
		}
	}
	back, err := UnmarshalJSON(m, root, data)
	if err != nil || !reflect.DeepEqual(back, tree) {
		t.Fatalf("UnmarshalJSON = %v, %v; want %v", back, err, tree)
	}
	for _, bad := range []string{
		`{"m:root": {"vlan": [{"id": 5000}]}}`,
		`{"m:root": {"vlan": [{"name": "keyless"}]}}`,
		`{"m:root": {"nonsense": 1}}`,
		`{"other:root": {}}`,
	} {
		if got, err := UnmarshalJSON(m, root, []byte(bad)); err == nil {
			t.Errorf("UnmarshalJSON(%s) = %v; want an error", bad, got)
		}
	}
}

// A leaf with a Body prints its line with a delimiter the text lacks, then
// the lines of the text, the last ending with the delimiter, an empty one
// as the delimiter alone, as an ICX6430 prints a banner. The delimiter
// alone ends the text only before a separator, "end" or nothing. The text
// is held without blanks around its lines.
func TestBody(t *testing.T) {
	root, err := Compile(Container("root", "",
		Leaf("motd", "banner motd {}", Delimited, Body(), Remove("no banner motd"), Overwrites()),
		Leaf("hostname", "hostname {}", String),
	))
	if err != nil {
		t.Fatal(err)
	}
	parses := []struct {
		name, text, motd string
	}{
		{"as the ICX6430 prints it", "banner motd $\nconformance banner\n$\nof three lines$\n!\nhostname sw\n", "conformance banner\n\nof three lines"},
		{"commands as text", "banner motd #\nPay $5\n#\nthe end\n!\nend\n  hostname x#\nhostname sw\n", "Pay $5\n\nthe end\n!\nend\nhostname x"},
		{"the delimiter alone last", "banner motd $\nWelcome\n$\n!\nhostname sw\nend\n", "Welcome\n"},
		{"one line", "banner motd $\n Welcome  here $\nhostname sw\n", "Welcome  here"},
	}
	for _, c := range parses {
		tree, unparsed := Parse(root, c.text)
		if want := (Tree{"motd": c.motd, "hostname": "sw"}); len(unparsed) != 0 || !reflect.DeepEqual(tree, want) {
			t.Errorf("%s: Parse = %v, %v; want %v", c.name, tree, unparsed, want)
		}
	}
	tree := Tree{"motd": "Pay $5\n\nthe end\n!\nend\nhostname x", "hostname": "sw"}
	if got := Render(root, tree); got != "banner motd #\nPay $5\n#\nthe end\n!\nend\nhostname x#\n!\nhostname sw\n!\nend\n" {
		t.Errorf("Render = %q", got)
	}
	if back, _ := Parse(root, Render(root, tree)); !reflect.DeepEqual(back, tree) {
		t.Errorf("Parse(Render) = %v", back)
	}
	motd := root.Child("motd")
	cases := []struct {
		name, value, line string
		ok                bool
	}{
		{"one word", "Welcome", "", false},
		{"a delimiter in the text", "Pay$5", "", false},
		{"a blank in the text", "Pay $5", "", false},
		{"several lines", "Welcome\nback", "", false},
	}
	for _, c := range cases {
		line, ok := motd.Line(Tree{}, c.value, false)
		if line != c.line || ok != c.ok {
			t.Errorf("%s: Line = %q, %v; want %q, %v", c.name, line, ok, c.line, c.ok)
		}
	}
	cfg := NewConfig(root, Tree{})
	// The ICX6430 refuses a text with a blank on one line.
	if _, err := cfg.Cursor().Line("banner motd $ Welcome to  the lab $"); err == nil {
		t.Errorf("a text with blanks on one line is taken")
	}
	// It answers a word between two delimiters, or after one, as the line
	// that opens a text.
	for _, line := range []string{"banner motd $Welcome$", "banner motd $Welcome"} {
		k := cfg.Cursor()
		if e, err := k.Line(line); err != nil || !e.Opens || !k.InText() {
			t.Errorf("%q: %+v, %v; want a text opened", line, e, err)
		}
	}
}

// A text of several lines is typed after its line with a delimiter alone,
// line by line as it is, the last ending with the delimiter; the cursor
// takes every line between as text, without the blanks around it.
func TestBodyLines(t *testing.T) {
	root, err := Compile(Container("root", "",
		Leaf("motd", "banner motd {}", Delimited, Body(), Overwrites()),
		Leaf("hostname", "hostname {}", String),
	))
	if err != nil {
		t.Fatal(err)
	}
	motd := root.Child("motd")
	cases := []struct {
		name, value, held string
		want              Command
	}{
		{"two lines", "Welcome\nback", "Welcome\nback", Command{Line: "banner motd $", Continuation: []string{"Welcome", "back$"}}},
		{"blank lines and commands", "  Pay $5\n\nend\n!\nhostname x\n", "Pay $5\n\nend\n!\nhostname x\n", Command{Line: "banner motd #",
			Continuation: []string{"  Pay $5", "", "end", "!", "hostname x", "#"}}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			cmd, ok := motd.Command(Tree{}, c.value, false)
			if !ok || !reflect.DeepEqual(cmd, c.want) {
				t.Fatalf("Command = %+v, %v; want %+v", cmd, ok, c.want)
			}
			cfg := NewConfig(root, Tree{"hostname": "sw"})
			k := cfg.Cursor()
			e, err := k.Line(cmd.Line)
			if err != nil || !e.Opens || !k.InText() {
				t.Fatalf("%q: %+v, %v, in text %t", cmd.Line, e, err, k.InText())
			}
			for i, line := range cmd.Continuation {
				if e, err = k.Line(line); err != nil {
					t.Fatalf("%q: %v", line, err)
				}
				if last := i == len(cmd.Continuation)-1; k.InText() == last {
					t.Fatalf("after %q in text %t", line, k.InText())
				}
			}
			if e.Node != motd || e.Value != c.held {
				t.Errorf("the last line gives %+v", e)
			}
			if want := (Tree{"hostname": "sw", "motd": c.held}); !reflect.DeepEqual(cfg.Tree(), want) {
				t.Errorf("configuration %v; want %v", cfg.Tree(), want)
			}
		})
	}
	if line, ok := motd.Line(Tree{}, "Welcome\nback", false); ok || line != "" {
		t.Errorf("Line = %q, %v for a text of several lines", line, ok)
	}
}

// The command of a line names the secret values it holds as typed, but not
// a mask or an encrypted value, which the switch prints as they are.
func TestCommandSecrets(t *testing.T) {
	root := lineGrammar(t)
	server := root.Child("server")
	cases := []struct {
		name  string
		entry Tree
		want  []string
	}{
		{"clear text", Tree{"address": "192.0.2.1", "key": "hunter2"}, []string{"hunter2"}},
		{"clear text after a digit", Tree{"address": "192.0.2.1", "key": "0 hunter2"}, []string{"0 hunter2"}},
		{"encrypted", Tree{"address": "192.0.2.1", "key": "2 $abc="}, nil},
		{"masked", Tree{"address": "192.0.2.1", "key": "..."}, nil},
		{"none", Tree{"address": "192.0.2.1"}, nil},
	}
	for _, c := range cases {
		for _, negate := range []bool{false, true} {
			cmd, ok := server.Command(c.entry, nil, negate)
			if !ok || !reflect.DeepEqual(cmd.Secrets, c.want) {
				t.Errorf("%s, negate %t: %+v, %v; want secrets %q", c.name, negate, cmd, ok, c.want)
			}
		}
	}
}

// A port is held without leading zeros, so that it names one port once.
func TestPortCanonical(t *testing.T) {
	if got, err := Port.Canonical("01/1/007"); err != nil || got != "1/1/7" {
		t.Errorf("Canonical(01/1/007) = %q, %v; want 1/1/7", got, err)
	}
}
