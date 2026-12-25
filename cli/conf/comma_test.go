package conf

import (
	"reflect"
	"slices"
	"strings"
	"testing"
)

func TestCommaRanges(t *testing.T) {
	cases := []struct {
		name   string
		r      CommaRanges
		word   string
		values []string
		// printed is how the values print, word where it is empty.
		printed string
	}{
		{"single values", CommaRanges{Min: 1, Max: 4094}, "20,30", []string{"20", "30"}, ""},
		{"a range", CommaRanges{Min: 1, Max: 4094}, "50-52", []string{"50", "51", "52"}, ""},
		{"two neighbours", CommaRanges{Min: 1, Max: 4094}, "60-61,63", []string{"60", "61", "63"}, ""},
		{"two neighbours below a run of three", CommaRanges{Min: 1, Max: 4094, Run: 3}, "70,71", []string{"70", "71"}, ""},
		{"three neighbours in a run of three", CommaRanges{Min: 1, Max: 4094, Run: 3}, "20,30,40,50-52", []string{"20", "30", "40", "50", "51", "52"}, ""},
		{"a range typed for two", CommaRanges{Min: 1, Max: 4094, Run: 3}, "70-71", []string{"70", "71"}, "70,71"},
		{"out of order", CommaRanges{Min: 1, Max: 4094}, "30,20,20", []string{"30", "20", "20"}, "20,30"},
	}
	for _, c := range cases {
		got, err := c.r.Parse([]string{c.word})
		if err != nil || !slices.Equal(got, c.values) {
			t.Errorf("%s: Parse(%q) = %v, %v; want %v", c.name, c.word, got, err, c.values)
		}
		want := c.printed
		if want == "" {
			want = c.word
		}
		if printed := c.r.Format(c.values); !slices.Equal(printed, []string{want}) {
			t.Errorf("%s: Format(%v) = %v; want %q", c.name, c.values, printed, want)
		}
	}
	r := CommaRanges{Min: 1, Max: 4094}
	for _, bad := range [][]string{{"0"}, {"4095"}, {"5-3"}, {"a"}, {"1,"}, {"-3"}, {"1", "2"}, {"+7"}} {
		if got, err := r.Parse(bad); err == nil {
			t.Errorf("Parse(%q) = %v; want an error", bad, got)
		}
	}
	if got := r.Format(nil); got != nil {
		t.Errorf("Format of nothing = %v; want no word", got)
	}
}

// linesGrammar has the lines of a switch that prints VLANs as IOS does.
func linesGrammar(t *testing.T) *Node {
	t.Helper()
	ids := CommaRanges{Min: 1, Max: 4094}
	root, err := Compile(Container("root", "",
		Container("aaa", "",
			Flag("new-model", "aaa new-model", Unset("no aaa new-model")),
		),
		List("vlan", "vlan {id}", "id", Runs(ids), Sorted(), Prompt("config-vlan"),
			Leaf("id", "", VlanID),
			Leaf("name", "name {}", String, Overwrites()),
		),
		List("stp", "spanning-tree vlan {vlan} priority {priority}", "priority",
			Leaf("priority", "", Uint(0, 61440)),
			LeafList("vlan", "", VlanID, Ranged(ids)),
		),
		List("port", "interface {name}", "name", Fixed(), Prompt("config-if"),
			Leaf("name", "", String),
			LeafList("allowed", "switchport trunk allowed vlan {*}", VlanID, Ranged(CommaRanges{Min: 1, Max: 4094, Run: 3}), Overwrites(),
				Remove("no switchport trunk allowed vlan"), Wrapped(40, "switchport trunk allowed vlan add {*}")),
			Leaf("address", "ip address {}", IPv4Interface, Overwrites(), Unset("no ip address")),
		),
		List("user", "username {name}", "name", Remove("no username {name}"), RemoveAsks(),
			Leaf("name", "", String),
		),
	))
	if err != nil {
		t.Fatal(err)
	}
	return root
}

// linesText is what Render prints: a separator after the lines of a node
// of the root only.
const linesText = `no aaa new-model
!
vlan 10
 name users
vlan 20-21,30
vlan 40
 name iot
vlan 50
!
spanning-tree vlan 1,10 priority 4096
!
interface Gi0/1
 switchport trunk allowed vlan 2,4,6,8
 switchport trunk allowed vlan add 10-12
 switchport trunk allowed vlan add 14,16
 no ip address
interface Gi0/2
 ip address 192.0.2.1 255.255.255.0
!
end
`

func TestLinesOfRunsRoundTrip(t *testing.T) {
	root := linesGrammar(t)
	tree, unparsed := Parse(root, linesText)
	if len(unparsed) != 0 {
		t.Fatalf("lines without a command: %+v", unparsed)
	}
	want := Tree{
		"vlan": []Tree{
			{"id": "10", "name": "users"}, {"id": "20"}, {"id": "21"}, {"id": "30"}, {"id": "40", "name": "iot"}, {"id": "50"},
		},
		"stp": []Tree{{"priority": "4096", "vlan": []string{"1", "10"}}},
		"port": []Tree{
			{"name": "Gi0/1", "allowed": []string{"2", "4", "6", "8", "10", "11", "12", "14", "16"}},
			{"name": "Gi0/2", "address": "192.0.2.1/24"},
		},
	}
	if !reflect.DeepEqual(tree, want) {
		t.Fatalf("tree:\n %v\nwant:\n %v", tree, want)
	}
	if got := Render(root, tree); got != linesText {
		t.Errorf("rendered:\n%s\nwant:\n%s", got, linesText)
	}
}

// A line that states the whole of a list takes the place of the list held,
// and its removal names no value.
func TestOverwrittenRanges(t *testing.T) {
	root := linesGrammar(t)
	cfg := NewConfig(root, Tree{})
	k := cfg.Cursor()
	for _, line := range []string{"interface Gi0/1", "switchport trunk allowed vlan 20,30", "switchport trunk allowed vlan 40,30"} {
		if _, err := k.Line(line); err != nil {
			t.Fatalf("%q: %v", line, err)
		}
	}
	port := cfg.Tree()["port"].([]Tree)[0]
	if got := port["allowed"]; !reflect.DeepEqual(got, []string{"30", "40"}) {
		t.Errorf("allowed = %v; want 30 and 40", got)
	}
	line, ok := root.Child("port").Child("allowed").Line(port, []string{"30", "40"}, true)
	if !ok || line != "no switchport trunk allowed vlan" {
		t.Errorf("removal = %q, %v", line, ok)
	}
	if _, err := k.Line(line); err != nil {
		t.Fatalf("%q: %v", line, err)
	}
	if _, held := port["allowed"]; held {
		t.Errorf("allowed is held after its removal: %v", port["allowed"])
	}
}

// The indented lines after a line without a command are those of a block
// the grammar lacks, whatever they read as.
func TestParseSkipsUnknownBlocks(t *testing.T) {
	root := linesGrammar(t)
	text := "crypto pki trustpoint x\n vlan 99\n  no aaa new-model\nvlan 10\n name users\ninterface Gi0/1\n unknown line\n no ip address\nend\n"
	tree, unparsed := Parse(root, text)
	var lines []int
	for _, u := range unparsed {
		lines = append(lines, u.Line)
	}
	if !slices.Equal(lines, []int{1, 2, 3, 7}) {
		t.Errorf("lines without a command: %v; want 1, 2, 3 and 7", lines)
	}
	want := Tree{"vlan": []Tree{{"id": "10", "name": "users"}}, "port": []Tree{{"name": "Gi0/1"}}}
	if !reflect.DeepEqual(tree, want) {
		t.Errorf("tree %v; want %v", tree, want)
	}
}

func TestPromptIsATemplate(t *testing.T) {
	root := linesGrammar(t)
	if got := root.Child("vlan").Mode(Tree{"id": "10"}); got != "config-vlan" {
		t.Errorf("mode %q; want config-vlan", got)
	}
}

// The entries of the same content are one block of the keys of all, at the
// place of the first of them; a line typed names one entry.
func TestJoinedEntries(t *testing.T) {
	const text = `vlan configuration 1,9
 guard uplink
vlan configuration 2-3,5
 guard client
 flood
vlan configuration 4
 guard client
!
end
`
	root, err := Compile(Container("root", "",
		List("configuration", "vlan configuration {id}", "id", Joined(CommaRanges{Min: 1, Max: 4094}), Sorted(), Content(),
			Leaf("id", "", VlanID),
			Leaf("guard", "guard {}", String, Overwrites()),
			Flag("flood", "flood"),
		),
	))
	if err != nil {
		t.Fatal(err)
	}
	tree, unparsed := Parse(root, text)
	if len(unparsed) != 0 {
		t.Fatalf("lines without a command: %+v", unparsed)
	}
	want := Tree{"configuration": []Tree{
		{"id": "1", "guard": "uplink"}, {"id": "9", "guard": "uplink"},
		{"id": "2", "guard": "client", "flood": true}, {"id": "3", "guard": "client", "flood": true}, {"id": "5", "guard": "client", "flood": true},
		{"id": "4", "guard": "client"},
	}}
	if !reflect.DeepEqual(tree, want) {
		t.Fatalf("tree:\n %v\nwant:\n %v", tree, want)
	}
	if got := Render(root, Normalize(root, tree)); got != text {
		t.Errorf("rendered:\n%s\nwant:\n%s", got, text)
	}

	cfg := NewConfig(root, tree)
	k := cfg.Cursor()
	for _, line := range []string{"vlan configuration 9", "guard client", "flood"} {
		if _, err := k.Line(line); err != nil {
			t.Fatalf("%q: %v", line, err)
		}
	}
	const after = `vlan configuration 1
 guard uplink
vlan configuration 2-3,5,9
 guard client
 flood
vlan configuration 4
 guard client
!
end
`
	if got := cfg.Text(); got != after {
		t.Errorf("after the lines of one entry:\n%s\nwant:\n%s", got, after)
	}
}

func TestJoinedEntriesNeedALineOfWordsAndTheKey(t *testing.T) {
	_, err := Compile(Container("root", "",
		List("configuration", "vlan {id} configuration", "id", Joined(CommaRanges{Min: 1, Max: 4094}), Leaf("id", "", VlanID)),
	))
	if err == nil || !strings.Contains(err.Error(), "joins entries") {
		t.Errorf("Compile: %v; want an error about a list that joins entries", err)
	}
}

func TestRunsNeedALineOfWordsAndTheKey(t *testing.T) {
	_, err := Compile(Container("root", "",
		List("vlan", "vlan {id} by port", "id", Runs(CommaRanges{Min: 1, Max: 4094}), Leaf("id", "", VlanID)),
	))
	if err == nil || !strings.Contains(err.Error(), "runs of entries") {
		t.Errorf("Compile: %v; want an error about runs of entries", err)
	}
}

func TestSameAs(t *testing.T) {
	folded := Key.SameAs(strings.EqualFold)
	root, err := Compile(Container("root", "", Leaf("key", "key {}", folded, Secret("***"), Overwrites())))
	if err != nil {
		t.Fatal(err)
	}
	n := root.Child("key")
	if !n.SameSecret("Abc", "aBC") || n.SameSecret("abc", "abd") || n.SameSecret("***", "abc") {
		t.Errorf("SameSecret does not follow the type")
	}
	held := HeldSecrets(root, Tree{"key": "ABC"}, Tree{"key": "abc"})
	if held["key"] != "abc" {
		t.Errorf("HeldSecrets = %v; want the form held", held["key"])
	}
}
