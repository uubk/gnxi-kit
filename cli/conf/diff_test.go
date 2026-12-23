package conf

import (
	"fmt"
	"reflect"
	"testing"
)

func TestDiff(t *testing.T) {
	root := testGrammar(t)
	cases := []struct {
		name string
		edit func(Tree)
		want []string
	}{
		{"nothing", func(Tree) {}, nil},
		{"a leaf changes", func(t Tree) { t["hostname"] = "other" }, []string{"set hostname = other"}},
		{"a leaf disappears", func(t Tree) { delete(t, "hostname") }, []string{"delete hostname"}},
		{"a bool changes", func(t Tree) { t["telnet"] = Tree{"server": true} }, []string{"set telnet/server = true"}},
		{"a container without a command disappears", func(t Tree) { delete(t, "telnet") }, []string{"delete telnet/server"}},
		{"a leaf-list changes", func(t Tree) { entries(t, "vlan")[0]["tagged"] = []string{"1/1/1"} },
			[]string{"set vlan[id=5]/tagged = [1/1/1]"}},
		{"a flag is set", func(t Tree) { entries(t, "vlan")[1]["spanning-tree"] = true },
			[]string{"set vlan[id=6]/spanning-tree = true"}},
		{"a flag is unset", func(t Tree) { delete(entries(t, "vlan")[0], "spanning-tree") },
			[]string{"delete vlan[id=5]/spanning-tree"}},
		{"an entry disappears", func(t Tree) { t["vlan"] = entries(t, "vlan")[1:] }, []string{"delete vlan[id=5]"}},
		{"an entry appears", func(t Tree) { t["vlan"] = append(entries(t, "vlan"), Tree{"id": "7", "name": "x"}) },
			[]string{"set vlan[id=7]/id = 7", "set vlan[id=7]/name = x"}},
		{"entries change order", func(t Tree) { v := entries(t, "vlan"); t["vlan"] = []Tree{v[1], v[0]} }, nil},
		{"a nested entry disappears", func(t Tree) { delete(entries(t, "vrf")[0], "address-family") },
			[]string{"delete vrf[name=a]/address-family[afi=ipv4]"}},
		{"a container with a command appears empty", func(t Tree) { t["ntp"] = Tree{} }, []string{"set ntp = map[]"}},
		{"a container with a command appears with content", func(t Tree) { t["ntp"] = Tree{"server": []string{"10.0.0.1"}} },
			[]string{"set ntp/server = [10.0.0.1]"}},
		{"several changes, in grammar order", func(t Tree) {
			t["vlan"] = entries(t, "vlan")[:1]
			t["hostname"] = "other"
		}, []string{"set hostname = other", "delete vlan[id=6]"}},
	}
	for _, c := range cases {
		b := testTree()
		c.edit(b)
		var got []string
		for _, ch := range Diff(root, testTree(), b) {
			got = append(got, describe(ch))
		}
		if !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: Diff = %q; want %q", c.name, got, c.want)
		}
	}
}

func TestDiffRemovesContainerWithCommand(t *testing.T) {
	root := testGrammar(t)
	a := Tree{"ntp": Tree{"server": []string{"10.0.0.1"}}}
	got := Diff(root, a, Tree{})
	if len(got) != 1 || describe(got[0]) != "delete ntp" {
		t.Errorf("Diff = %v; want one delete of ntp", got)
	}
}

func entries(t Tree, list string) []Tree { return t[list].([]Tree) }

func describe(c Change) string {
	var p string
	for i, e := range c.Path {
		if i > 0 {
			p += "/"
		}
		p += e.Name
		for k, v := range e.Keys {
			p += fmt.Sprintf("[%s=%s]", k, v)
		}
	}
	if c.Value == nil {
		return "delete " + p
	}
	return fmt.Sprintf("set %s = %v", p, c.Value)
}
