package conf

import (
	"slices"
	"testing"
)

// Opened finds the blocks printed only with content that lines entered or
// made, with the lines that remove them, whatever the model holds after.
func TestOpened(t *testing.T) {
	root, err := Compile(Container("root", "",
		List("list", "list {kind} {name}", "name", Content(),
			Leaf("kind", "", Enum("a", "b")),
			Leaf("name", "", String),
			LeafList("rule", "{}", Statement("permit"), PerLine()),
		),
		List("port", "port {id}", "id", Fixed(),
			Leaf("id", "", String),
			Container("guard", "guard", Content(), Flag("on", "on")),
			Leaf("name", "name {}", String),
		),
	))
	if err != nil {
		t.Fatal(err)
	}
	from := Tree{"list": []Tree{{"kind": "a", "name": "old", "rule": []string{"permit x"}}}}
	cases := []struct {
		name  string
		lines [][]string
		want  [][]string
	}{
		{"a new list with a rule", [][]string{{"list a new", "permit y", "exit"}}, [][]string{{"no list a new"}}},
		{"a list of the start", [][]string{{"list a old", "permit z", "exit"}}, nil},
		{"a block in a port, twice",
			[][]string{{"port 1", "guard", "exit", "exit"}, {"port 1", "guard", "on"}},
			[][]string{{"port 1", "no guard", "exit"}}},
		{"a line of another block", [][]string{{"port 1", "name x"}}, nil},
		{"a removal", [][]string{{"no list a old"}}, nil},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			var got [][]string
			for _, u := range Opened(root, from, c.lines) {
				got = append(got, u.Lines)
			}
			if !slices.EqualFunc(got, c.want, slices.Equal) {
				t.Errorf("Opened = %q; want %q", got, c.want)
			}
		})
	}
}
