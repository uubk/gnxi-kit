package conf

import (
	"errors"
	"reflect"
	"testing"
)

func TestEdit(t *testing.T) {
	root := testGrammar(t)
	vlan := func(id string) []PathElem { return []PathElem{{Name: "vlan", Keys: map[string]string{"id": id}}} }
	at := func(p []PathElem, name string) []PathElem {
		return append(append([]PathElem(nil), p...), PathElem{Name: name})
	}
	del := func(p []PathElem) func(Tree) (Tree, error) {
		return func(t Tree) (Tree, error) { return Delete(root, t, p) }
	}
	rep := func(p []PathElem, v any) func(Tree) (Tree, error) {
		return func(t Tree) (Tree, error) { return Replace(root, t, p, v) }
	}
	mrg := func(p []PathElem, v any) func(Tree) (Tree, error) {
		return func(t Tree) (Tree, error) { return Merge(root, t, p, v) }
	}
	cases := []struct {
		name string
		edit func(Tree) (Tree, error)
		// change makes the expected tree from the test tree.
		change func(Tree)
		err    error
	}{
		{"delete everything", del(nil), func(t Tree) { clear(t) }, nil},
		{"delete a leaf", del([]PathElem{{Name: "hostname"}}), func(t Tree) { delete(t, "hostname") }, nil},
		{"delete an entry", del(vlan("5")), func(t Tree) { t["vlan"] = t["vlan"].([]Tree)[1:] }, nil},
		{"merge nothing", mrg(nil, Tree{}), func(Tree) {}, nil},
		{"delete what is not there", del(at(vlan("7"), "name")), func(Tree) {}, nil},
		{"delete a key", del(at(vlan("5"), "id")), nil, ErrKeyLeaf},
		{"delete a list", del([]PathElem{{Name: "vlan"}}), func(t Tree) { delete(t, "vlan") }, nil},
		{"replace a leaf", rep([]PathElem{{Name: "hostname"}}, "x"), func(t Tree) { t["hostname"] = "x" }, nil},
		{"replace an entry", rep(vlan("5"), Tree{"name": "x"}),
			func(t Tree) { t["vlan"].([]Tree)[0] = Tree{"id": "5", "name": "x"} }, nil},
		{"replace an entry with other keys", rep(vlan("5"), Tree{"id": "6"}), nil, nil},
		{"replace a key", rep(at(vlan("5"), "id"), "7"), nil, ErrKeyLeaf},
		{"replace the root", rep(nil, Tree{"hostname": "y"}), func(t Tree) { clear(t); t["hostname"] = "y" }, nil},
		{"make an entry on the way", rep(at(vlan("7"), "name"), "seven"),
			func(t Tree) { t["vlan"] = append(t["vlan"].([]Tree), Tree{"id": "7", "name": "seven"}) }, nil},
		{"make a container on the way", rep([]PathElem{{Name: "ntp"}, {Name: "server"}}, []string{"192.0.2.1"}),
			func(t Tree) { t["ntp"] = Tree{"server": []string{"192.0.2.1"}} }, nil},
		{"merge an entry", mrg(vlan("5"), Tree{"name": "x"}), func(t Tree) { t["vlan"].([]Tree)[0]["name"] = "x" }, nil},
		{"merge a list", mrg([]PathElem{{Name: "vlan"}}, []Tree{{"id": "6", "name": "six"}, {"id": "8"}}),
			func(t Tree) {
				t["vlan"].([]Tree)[1]["name"] = "six"
				t["vlan"] = append(t["vlan"].([]Tree), Tree{"id": "8"})
			}, nil},
		{"merge the root", mrg(nil, Tree{"vrf": []Tree{{"name": "a", "rd": "3:3"}}, "hostname": "z"}),
			func(t Tree) { t["vrf"].([]Tree)[0]["rd"] = "3:3"; t["hostname"] = "z" }, nil},
		{"merge an unknown node", mrg(nil, Tree{"colour": "red"}), nil, ErrUnknownNode},
		{"a list inside a path without keys", rep([]PathElem{{Name: "vlan"}, {Name: "name"}}, "x"), nil, ErrBadKey},
	}
	for _, c := range cases {
		tree := testTree()
		got, err := c.edit(tree)
		if !reflect.DeepEqual(tree, testTree()) {
			t.Errorf("%s: the tree edited changed", c.name)
		}
		if c.change == nil {
			if err == nil || c.err != nil && !errors.Is(err, c.err) {
				t.Errorf("%s: %v, %v; want %v", c.name, got, err, c.err)
			}
			continue
		}
		want := testTree()
		c.change(want)
		if err != nil || !reflect.DeepEqual(got, want) {
			t.Errorf("%s:\n got %v, %v\nwant %v", c.name, got, err, want)
		}
	}
}

func TestDecodeJSON(t *testing.T) {
	root := testGrammar(t)
	vlan := root.Child("vlan")
	cases := []struct {
		name string
		node *Node
		keys map[string]string
		data string
		want any
		ok   bool
	}{
		{"an entry", vlan, map[string]string{"id": "5"}, `{"m:name":"x","tagged":["1/1/2","1/1/1"]}`,
			Tree{"id": "5", "name": "x", "tagged": []string{"1/1/2", "1/1/1"}}, true},
		{"an entry with its key", vlan, map[string]string{"id": "5"}, `{"id":5}`, Tree{"id": "5"}, true},
		{"a list", vlan, nil, `[{"m:id":5},{"id":"6"}]`, []Tree{{"id": "5"}, {"id": "6"}}, true},
		{"a list entry without its key", vlan, nil, `[{"name":"x"}]`, nil, false},
		{"two entries with one key", vlan, nil, `[{"id":5,"name":"a"},{"id":"05","name":"b"}]`, nil, false},
		{"a leaf", root.Child("hostname"), nil, `"sw"`, "sw", true},
		{"a bool", root.Child("telnet").Child("server"), nil, `false`, false, true},
		{"a flag", vlan.Child("spanning-tree"), nil, `[null]`, true, true},
		{"a value out of range", vlan.Child("id"), nil, `5000`, nil, false},
		{"a number for an address", root.Child("ntp").Child("server"), nil, `[1]`, nil, false},
		{"two values", root.Child("hostname"), nil, `"a" "b"`, nil, false},
		{"a control character", root.Child("hostname"), nil, `"x\u0015no vlan 5"`, nil, false},
		{"a question mark", root.Child("hostname"), nil, `"a?"`, nil, false},
		{"a letter outside ASCII", root.Child("hostname"), nil, `"sw\u00e9"`, nil, false},
		{"a blank in a word", root.Child("hostname"), nil, `"a b"`, nil, false},
		{"an empty word", root.Child("hostname"), nil, `""`, nil, false},
		{"an entry that is not an object", vlan, map[string]string{"id": "5"}, `[]`, nil, false},
	}
	for _, c := range cases {
		got, err := DecodeJSON(c.node, c.keys, []byte(c.data), "m")
		if (err == nil) != c.ok || c.ok && !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: %#v, %v; want %#v", c.name, got, err, c.want)
		}
	}
}
