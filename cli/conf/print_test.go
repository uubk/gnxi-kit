package conf

import (
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"
)

// printGrammar has a text that keeps its blanks, a leaf the switch does
// not print at its default, a sorted list whose ports a check admits, and
// keys that print encrypted or masked.
func printGrammar(t *testing.T) *Node {
	t.Helper()
	admit := func(n *Node, top, holder Tree, value any) error {
		if slices.Contains(value.([]string), "1/1/9") {
			return &PrintedError{Text: "error - port 1/1/9 is taken"}
		}
		return nil
	}
	root, err := Compile(Container("root", "",
		List("vlan", "vlan {id} by port", "id", Sorted(), Remove("no vlan {id}"),
			Leaf("id", "", Uint(1, 4095)),
			LeafList("tagged", "tagged {*}", Port, Ports("ethe"), Admits(admit)),
		),
		Leaf("location", "location {}", Text),
		List("user", "user {name} [privilege {privilege}] password {password}", "name",
			Leaf("name", "", String),
			Leaf("privilege", "", Enum("0", "5"), Unprinted("0")),
			Leaf("password", "", String, Secret(".....")),
		),
		Leaf("key", "key {}", Key, Secret("2 $.....")),
	))
	if err != nil {
		t.Fatal(err)
	}
	return root
}

// Free text keeps the blanks between its words as the line has them, when
// it is read, typed and removed; a removal with other blanks removes it.
func TestKeptBlanks(t *testing.T) {
	root := printGrammar(t)
	const line = `location a  b   "c  d"`
	tree, unparsed := Parse(root, line+"  \n")
	if want := `a  b   "c  d"`; len(unparsed) > 0 || tree["location"] != want {
		t.Fatalf("Parse = %q, %v; want %q", tree["location"], unparsed, want)
	}
	if got, _ := root.Child("location").Line(Tree{}, tree["location"], false); got != line {
		t.Errorf("Line = %q; want %q", got, line)
	}
	cases := []struct {
		line    string
		refused bool
	}{
		{"no location a b \"c d\"", false},
		{"no location e", true},
	}
	for _, c := range cases {
		cfg := NewConfig(root, tree)
		_, err := cfg.Cursor().Line(c.line)
		if refused := errors.Is(err, ErrRefused); refused != c.refused || (!refused && cfg.Tree()["location"] != nil) {
			t.Errorf("%q: %v, %v", c.line, err, cfg.Tree())
		}
	}
}

// A leaf at its unprinted value is absent; a sorted list prints its
// entries by key, numbers by value; a value a node does not admit is
// refused in the words of its error.
func TestPrintRules(t *testing.T) {
	root := printGrammar(t)
	cfg := NewConfig(root, Tree{})
	k := cfg.Cursor()
	for _, line := range []string{"vlan 30 by port", "exit", "vlan 4 by port", "exit", "user a privilege 0 password x", "user b privilege 5 password y"} {
		if _, err := k.Line(line); err != nil {
			t.Fatalf("%s: %v", line, err)
		}
	}
	want := "vlan 4 by port\nvlan 30 by port\n!\nuser a password .....\nuser b privilege 5 password .....\n!\nend\n"
	if got := cfg.Text(); got != want {
		t.Errorf("Text:\n%s\nwant:\n%s", got, want)
	}
	_, _ = k.Line("vlan 4 by port")
	var printed *PrintedError
	if _, err := k.Line("tagged ethe 1/1/8 to 1/1/9"); !errors.As(err, &printed) || !errors.Is(err, ErrRefused) {
		t.Errorf("a port not admitted: %v", err)
	}
}

// The encrypted value of a key whose mask is in the encrypted form stands
// for that mask; a masked or clear one stands for nothing.
func TestStandIns(t *testing.T) {
	root := printGrammar(t)
	cases := []struct {
		tree Tree
		want []string
	}{
		{Tree{"key": "2 $ZW5jcnlwdGVk"}, []string{"2 $ZW5jcnlwdGVk", "2 $....."}},
		{Tree{"key": "2 $....."}, nil},
		{Tree{"key": "clear"}, nil},
		{Tree{"user": []Tree{{"name": "a", "password": "1 $abc"}}}, nil},
	}
	for _, c := range cases {
		if got := StandIns(root, c.tree); !reflect.DeepEqual(got, c.want) {
			t.Errorf("%v: %q; want %q", c.tree, got, c.want)
		}
	}
	if text := NewConfig(root, Tree{"key": "clear"}).Text(); !strings.Contains(text, "key 2 $.....\n") {
		t.Errorf("a clear key prints as\n%s", text)
	}
}
