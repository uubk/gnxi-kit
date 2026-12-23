package conf

import "testing"

// A removal marked RemoveLeaves leaves the block where it leaves it so.
func TestRemoveLeaves(t *testing.T) {
	root, err := Compile(Container("root", "",
		List("vlan", "vlan {id}", "id",
			Leaf("id", "", String),
			LeafList("tagged", "tagged {}", String, PerLine(), RemoveLeaves(func(v Tree) bool { return v["tagged"] == nil })),
		),
	))
	if err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name  string
		lines []string
		depth int
		left  bool
	}{
		{"a port left", []string{"vlan 1", "tagged a", "tagged b", "no tagged a"}, 1, false},
		{"the last port", []string{"vlan 1", "tagged a", "no tagged a"}, 0, true},
	}
	for _, c := range cases {
		k := NewConfig(root, Tree{}).Cursor()
		var last Effect
		for _, l := range c.lines {
			if last, err = k.Line(l); err != nil {
				t.Fatalf("%s: %q: %v", c.name, l, err)
			}
		}
		if k.Depth() != c.depth || (last.Left != nil) != c.left {
			t.Errorf("%s: depth %d, left %v; want %d, %v", c.name, k.Depth(), last.Left, c.depth, c.left)
		}
	}
}
