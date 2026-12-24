package conf

import (
	"errors"
	"reflect"
	"testing"
)

func testTree() Tree {
	return Tree{
		"hostname": "sw",
		"telnet":   Tree{"server": false},
		"vlan": []Tree{
			{"id": "5", "name": "users", "tagged": []string{"1/1/1", "1/1/2"}, "spanning-tree": true},
			{"id": "6"},
		},
		"vrf": []Tree{{
			"name":           "a",
			"address-family": []Tree{{"afi": "ipv4", "rd": "1:1"}},
		}},
		"neighbor": []Tree{{"address": "2001:db8::1", "remote-as": "65000"}},
	}
}

// elems builds a path from names and, after a name, the keys of its entry.
func elems(items ...any) []PathElem {
	out := []PathElem{}
	for _, it := range items {
		switch v := it.(type) {
		case string:
			out = append(out, PathElem{Name: v})
		case map[string]string:
			out[len(out)-1].Keys = v
		}
	}
	return out
}

type keys = map[string]string

func TestResolve(t *testing.T) {
	root, tree := testGrammar(t), testTree()
	cases := []struct {
		name  string
		path  []PathElem
		node  string
		canon []PathElem
		value any
	}{
		{"the root", nil, "root", elems(), tree},
		{"a leaf", elems("hostname"), "hostname", elems("hostname"), "sw"},
		{"a bool", elems("telnet", "server"), "server", elems("telnet", "server"), false},
		{"a whole list", elems("vlan"), "vlan", elems("vlan"), tree["vlan"]},
		{"an entry", elems("vlan", keys{"id": "5"}), "vlan", elems("vlan", keys{"id": "5"}), tree["vlan"].([]Tree)[0]},
		{"a key in canonical form", elems("vlan", keys{"id": "06"}, "id"), "id", elems("vlan", keys{"id": "6"}, "id"), "6"},
		{"an address key", elems("neighbor", keys{"address": "2001:DB8:0::1"}, "remote-as"), "remote-as",
			elems("neighbor", keys{"address": "2001:db8::1"}, "remote-as"), "65000"},
		{"a leaf-list", elems("vlan", keys{"id": "5"}, "tagged"), "tagged", elems("vlan", keys{"id": "5"}, "tagged"), []string{"1/1/1", "1/1/2"}},
		{"a flag", elems("vlan", keys{"id": "5"}, "spanning-tree"), "spanning-tree", elems("vlan", keys{"id": "5"}, "spanning-tree"), true},
		{"an unset flag", elems("vlan", keys{"id": "6"}, "spanning-tree"), "spanning-tree", elems("vlan", keys{"id": "6"}, "spanning-tree"), nil},
		{"a missing entry", elems("vlan", keys{"id": "7"}, "name"), "name", elems("vlan", keys{"id": "7"}, "name"), nil},
		{"a nested entry", elems("vrf", keys{"name": "a"}, "address-family", keys{"afi": "ipv4"}, "rd"), "rd",
			elems("vrf", keys{"name": "a"}, "address-family", keys{"afi": "ipv4"}, "rd"), "1:1"},
		{"a missing container", elems("ntp", "server"), "server", elems("ntp", "server"), nil},
	}
	for _, c := range cases {
		got, err := Resolve(root, tree, c.path)
		if err != nil {
			t.Errorf("%s: %v", c.name, err)
			continue
		}
		if got.Node.Name != c.node || !reflect.DeepEqual(got.Path, c.canon) || !reflect.DeepEqual(got.Value, c.value) {
			t.Errorf("%s: got %s %v %v; want %s %v %v", c.name, got.Node.Name, got.Path, got.Value, c.node, c.canon, c.value)
		}
	}
}

func TestResolveRejects(t *testing.T) {
	root := testGrammar(t)
	cases := []struct {
		name string
		path []PathElem
		want error
	}{
		{"an unknown node", elems("nonsense"), ErrUnknownNode},
		{"below a leaf", elems("hostname", "more"), ErrUnknownNode},
		{"a list without keys inside a path", elems("vlan", "name"), ErrBadKey},
		{"a value of the wrong type", elems("vlan", keys{"id": "5000"}), ErrBadKey},
		{"an unknown key", elems("vlan", keys{"name": "users"}), ErrBadKey},
		{"too many keys", elems("vlan", keys{"id": "5", "name": "users"}), ErrBadKey},
		{"keys on a container", elems("telnet", keys{"id": "5"}), ErrBadKey},
		{"a control character in a key", elems("vrf", keys{"name": "a\x1a"}), ErrBadKey},
	}
	for _, c := range cases {
		if got, err := Resolve(root, testTree(), c.path); !errors.Is(err, c.want) {
			t.Errorf("%s: Resolve = %v, %v; want %v", c.name, got, err, c.want)
		}
	}
}

func TestEncodeJSON(t *testing.T) {
	root, tree := testGrammar(t), testTree()
	cases := []struct {
		name   string
		path   []PathElem
		module string
		want   string
	}{
		{"a number", elems("vlan", keys{"id": "5"}, "id"), "m", `5`},
		{"a string", elems("hostname"), "m", `"sw"`},
		{"a flag", elems("vlan", keys{"id": "5"}, "spanning-tree"), "m", `[null]`},
		{"a leaf-list", elems("vlan", keys{"id": "5"}, "tagged"), "m", `["1/1/1","1/1/2"]`},
		{"an entry", elems("vlan", keys{"id": "6"}), "m", `{"m:id":6}`},
		{"a whole list", elems("vrf"), "m", `[{"m:address-family":[{"afi":"ipv4","rd":"1:1"}],"m:name":"a"}]`},
		{"bare members", elems("telnet"), "", `{"server":false}`},
	}
	for _, c := range cases {
		r, err := Resolve(root, tree, c.path)
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		got, err := EncodeJSON(r.Node, r.Value, c.module)
		if err != nil || string(got) != c.want {
			t.Errorf("%s: EncodeJSON = %s, %v; want %s", c.name, got, err, c.want)
		}
	}
}
