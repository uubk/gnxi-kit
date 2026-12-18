package tree

import "github.com/uubk/gnxi-kit/v2/internal/modeltest"

import (
	"errors"
	"testing"
)

const editBase = `{"demo":{"interfaces":{"ethernet":[{"name":"eth0","address":["dhcp","10.0.0.1/24"],"description":"old","mtu":"1500","disable":[null]},{"name":"eth1"}]},"system":{"host-name":"r0"}}}`

func TestEdit(t *testing.T) {
	eth0 := `{"name":"eth0","address":["dhcp","10.0.0.1/24"],"description":"old","disable":[null],"mtu":1500}`
	rest := `,"system":{"host-name":"r0"}}}`
	base := `{"demo":{"interfaces":{"ethernet":[` + eth0 + `,{"name":"eth1"}]}` + rest
	cases := []struct {
		name, op, path, value string
		want                  string // "" means ErrBadValue
	}{
		{"update leaf", "update", "/demo/system/host-name", `"r1"`,
			`{"demo":{"interfaces":{"ethernet":[` + eth0 + `,{"name":"eth1"}]},"system":{"host-name":"r1"}}}`},
		{"update creates parents", "update", "/demo/interfaces/dummy[name=dum0]/description", `"x"`,
			`{"demo":{"interfaces":{"dummy":[{"name":"dum0","description":"x"}],"ethernet":[` + eth0 + `,{"name":"eth1"}]}` + rest},
		{"replace creates parents", "replace", "/demo/service/ssh/port", `["22"]`,
			`{"demo":{"interfaces":{"ethernet":[` + eth0 + `,{"name":"eth1"}]},"service":{"ssh":{"port":[22]}}` + rest},
		{"replace entry drops omitted", "replace", "/demo/interfaces/ethernet[name=eth0]", `{"description":"a"}`,
			`{"demo":{"interfaces":{"ethernet":[{"name":"eth0","description":"a"},{"name":"eth1"}]}` + rest},
		{"update entry merges", "update", "/demo/interfaces/ethernet[name=eth0]", `{"description":"a"}`,
			`{"demo":{"interfaces":{"ethernet":[{"name":"eth0","address":["dhcp","10.0.0.1/24"],"description":"a","disable":[null],"mtu":1500},{"name":"eth1"}]}` + rest},
		{"replace whole list", "replace", "/demo/interfaces/ethernet", `[{"name":"eth9"}]`,
			`{"demo":{"interfaces":{"ethernet":[{"name":"eth9"}]}` + rest},
		{"replace whole list with nothing", "replace", "/demo/interfaces/ethernet", `[]`,
			`{"demo":{"interfaces":{}` + rest},
		{"update whole list merges by key", "update", "/demo/interfaces/ethernet", `[{"name":"eth1","mtu":9000},{"name":"eth9"}]`,
			`{"demo":{"interfaces":{"ethernet":[` + eth0 + `,{"name":"eth1","mtu":9000},{"name":"eth9"}]}` + rest},
		{"update container merges", "update", "/demo/interfaces", `{"ethernet":[{"name":"eth1","description":"b"}]}`,
			`{"demo":{"interfaces":{"ethernet":[` + eth0 + `,{"name":"eth1","description":"b"}]}` + rest},
		{"replace container", "replace", "/demo/interfaces", `{"ethernet":[{"name":"eth1","description":"b"}]}`,
			`{"demo":{"interfaces":{"ethernet":[{"name":"eth1","description":"b"}]}` + rest},
		{"body key equal to path key", "replace", "/demo/interfaces/ethernet[name=eth1]", `{"name":"eth1","mtu":"9000"}`,
			`{"demo":{"interfaces":{"ethernet":[` + eth0 + `,{"name":"eth1","mtu":9000}]}` + rest},
		{"body key differs from path key", "replace", "/demo/interfaces/ethernet[name=eth1]", `{"name":"eth2"}`, ""},
		{"write key leaf", "update", "/demo/interfaces/ethernet[name=eth0]/name", `"eth5"`, ""},
		{"delete key leaf", "delete", "/demo/interfaces/ethernet[name=eth0]/name", ``, ""},
		{"uint32 as number", "update", "/demo/interfaces/ethernet[name=eth1]/mtu", `9000`,
			`{"demo":{"interfaces":{"ethernet":[` + eth0 + `,{"name":"eth1","mtu":9000}]}` + rest},
		{"uint32 as string", "update", "/demo/interfaces/ethernet[name=eth1]/mtu", `"9000"`,
			`{"demo":{"interfaces":{"ethernet":[` + eth0 + `,{"name":"eth1","mtu":9000}]}` + rest},
		{"uint32 out of range", "update", "/demo/interfaces/ethernet[name=eth1]/mtu", `70000`, ""},
		{"uint32 fraction", "update", "/demo/interfaces/ethernet[name=eth1]/mtu", `1.5`, ""},
		{"uint32 bool", "update", "/demo/interfaces/ethernet[name=eth1]/mtu", `true`, ""},
		{"string leaf given a number", "update", "/demo/system/host-name", `5`, ""},
		{"flag set", "update", "/demo/interfaces/ethernet[name=eth1]/disable", `[null]`,
			`{"demo":{"interfaces":{"ethernet":[` + eth0 + `,{"name":"eth1","disable":[null]}]}` + rest},
		{"flag given true", "update", "/demo/interfaces/ethernet[name=eth1]/disable", `true`, ""},
		{"flag delete", "delete", "/demo/interfaces/ethernet[name=eth0]/disable", ``,
			`{"demo":{"interfaces":{"ethernet":[{"name":"eth0","address":["dhcp","10.0.0.1/24"],"description":"old","mtu":1500},{"name":"eth1"}]}` + rest},
		{"leaf-list keeps order and duplicates", "replace", "/demo/interfaces/ethernet[name=eth0]/address", `["b","a","b"]`,
			`{"demo":{"interfaces":{"ethernet":[{"name":"eth0","address":["b","a","b"],"description":"old","disable":[null],"mtu":1500},{"name":"eth1"}]}` + rest},
		{"update leaf-list with nothing removes it", "update", "/demo/interfaces/ethernet[name=eth0]/address", `[]`,
			`{"demo":{"interfaces":{"ethernet":[{"name":"eth0","description":"old","disable":[null],"mtu":1500},{"name":"eth1"}]}` + rest},
		{"update whole list with nothing changes nothing", "update", "/demo/interfaces/ethernet", `[]`, base},
		{"replace with nothing below an absent entry creates nothing", "replace", "/demo/interfaces/dummy[name=dum5]/address", `[]`, base},
		{"update with nothing below an absent entry creates nothing", "update", "/demo/interfaces/dummy[name=dum5]/address", `[]`, base},
		{"leaf-list given a scalar", "replace", "/demo/interfaces/ethernet[name=eth0]/address", `"a"`, ""},
		{"unknown member", "update", "/demo/interfaces/ethernet[name=eth0]", `{"frobnicate":1}`, ""},
		{"object for a leaf", "update", "/demo/system/host-name", `{"a":"b"}`, ""},
		{"empty value", "update", "/demo/system/host-name", ``, ""},
		{"broken JSON", "update", "/demo/system/host-name", `{`, ""},
		{"array for a container", "update", "/demo/system", `[]`, ""},
		{"entry without key in a list body", "update", "/demo/interfaces/ethernet", `[{"mtu":1500}]`, ""},
		{"same entry twice", "update", "/demo/interfaces/ethernet", `[{"name":"a"},{"name":"a"}]`, ""},
		{"same member twice", "update", "/demo/system", `{"host-name":"a","demo:host-name":"b"}`, ""},
		{"qualified members", "update", "/demo/interfaces", `{"demo:ethernet":[{"demo:name":"eth1","demo:description":"b"}]}`,
			`{"demo":{"interfaces":{"ethernet":[` + eth0 + `,{"name":"eth1","description":"b"}]}` + rest},
		{"member of another module", "update", "/demo/system", `{"other:host-name":"a"}`, ""},
		{"delete absent", "delete", "/demo/interfaces/dummy[name=dum0]", ``, base},
		{"delete below absent", "delete", "/demo/service/ssh/port", ``, base},
		{"delete entry", "delete", "/demo/interfaces/ethernet[name=eth1]", ``,
			`{"demo":{"interfaces":{"ethernet":[` + eth0 + `]}` + rest},
		{"delete last entries drops the list", "delete", "/demo/interfaces/ethernet", ``,
			`{"demo":{"interfaces":{}` + rest},
		{"delete leaf keeps its container", "delete", "/demo/system/host-name", ``,
			`{"demo":{"interfaces":{"ethernet":[` + eth0 + `,{"name":"eth1"}]},"system":{}}}`},
		{"delete everything", "delete", "/demo", ``, `{"demo":{}}`},
		{"replace everything", "replace", "/demo", `{"system":{"host-name":"n"}}`, `{"demo":{"system":{"host-name":"n"}}}`},
		{"update everything", "update", "/demo", `{"system":{"host-name":"n"}}`,
			`{"demo":{"interfaces":{"ethernet":[` + eth0 + `,{"name":"eth1"}]},"system":{"host-name":"n"}}}`},
	}
	for _, c := range cases {
		tree := mustTree(t, editBase)
		p := mustPath(t, c.path)
		var got *Node
		var err error
		if c.op == "delete" {
			got, err = Delete(tree, p)
		} else {
			var v Value
			if v, err = ParseJSON(p, []byte(c.value)); err == nil {
				if c.op == "replace" {
					got, err = Replace(tree, p, v)
				} else {
					got, err = Update(tree, p, v)
				}
			}
		}
		if after := string(RootJSON(tree, false)); after != base {
			t.Errorf("%s: the input tree changed:\n%s", c.name, after)
		}
		if c.want == "" {
			if !errors.Is(err, ErrBadValue) {
				t.Errorf("%s: err = %v, want ErrBadValue", c.name, err)
			}
			continue
		}
		if err != nil {
			t.Errorf("%s: %v", c.name, err)
			continue
		}
		if s := string(RootJSON(got, false)); s != c.want {
			t.Errorf("%s:\n got %s\nwant %s", c.name, s, c.want)
		}
	}
}

func TestParseOther(t *testing.T) {
	tree := mustTree(t, editBase)
	host := mustPath(t, "/demo/system/host-name")
	addr := mustPath(t, "/demo/interfaces/ethernet[name=eth1]/address")
	flag := mustPath(t, "/demo/interfaces/ethernet[name=eth1]/disable")
	mtu := mustPath(t, "/demo/interfaces/ethernet[name=eth1]/mtu")

	v, err := ParseScalar(host, "r9")
	if err != nil {
		t.Fatal(err)
	}
	got, _ := Update(tree, host, v)
	if n, _ := Lookup(got, host); n.Values()[0] != "r9" {
		t.Errorf("ParseScalar: %v", n.Values())
	}
	if v, err = ParseScalar(mtu, "09000"); err != nil {
		t.Fatal(err)
	}
	got, _ = Update(tree, mtu, v)
	if n, _ := Lookup(got, mtu); n.Values()[0] != "9000" {
		t.Errorf("ParseScalar canonical: %v", n.Values())
	}
	if v, err = ParseList(addr, []string{"b", "a"}); err != nil {
		t.Fatal(err)
	}
	got, _ = Update(tree, addr, v)
	if n, _ := Lookup(got, addr); len(n.Values()) != 2 || n.Values()[0] != "b" {
		t.Errorf("ParseList: %v", n.Values())
	}
	if v, err = ParseFlag(flag); err != nil {
		t.Fatal(err)
	}
	got, _ = Update(tree, flag, v)
	if _, ok := Lookup(got, flag); !ok {
		t.Error("ParseFlag: flag is not set")
	}
	for name, err := range map[string]error{
		"scalar out of range": second(ParseScalar(mtu, "5")),
		"scalar for a list":   second(ParseScalar(addr, "a")),
		"scalar for a flag":   second(ParseScalar(flag, "a")),
		"scalar for a key":    second(ParseScalar(mustPath(t, "/demo/interfaces/ethernet[name=eth1]/name"), "a")),
		"list for a leaf":     second(ParseList(host, []string{"a"})),
		"flag for a leaf":     second(ParseFlag(host)),
	} {
		if !errors.Is(err, ErrBadValue) {
			t.Errorf("%s: err = %v", name, err)
		}
	}
}

func second(_ Value, err error) error { return err }

func TestParseRoot(t *testing.T) {
	tree := mustTree(t, editBase)
	top := mustPath(t, "/demo")
	for _, ok := range []string{`{"demo":{"system":{"host-name":"n"}}}`, `{"demo:demo":{"system":{"host-name":"n"}}}`} {
		v, err := ParseRoot(modeltest.Config, []byte(ok))
		if err != nil {
			t.Errorf("%s: %v", ok, err)
			continue
		}
		got, err := Replace(tree, top, v)
		if err != nil || string(RootJSON(got, false)) != `{"demo":{"system":{"host-name":"n"}}}` {
			t.Errorf("%s: %v %s", ok, err, RootJSON(got, false))
		}
	}
	for _, bad := range []string{`{"x":{}}`, `{"demo":{},"x":{}}`, `{}`, `[]`, `{"other:demo":{}}`, `{"demo":[]}`, ``} {
		if _, err := ParseRoot(modeltest.Config, []byte(bad)); !errors.Is(err, ErrBadValue) {
			t.Errorf("%s: err = %v", bad, err)
		}
	}
}

func TestMergeListOrder(t *testing.T) {
	tree := mustTree(t, `{"demo":{"interfaces":{"dummy":[{"name":"a","address":["10.0.0.1/32"],"description":"old"},{"name":"b","description":"old"},{"name":"c","address":["10.0.0.3/32"],"description":"old"},{"name":"d"}]}}}`)
	list := mustPath(t, "/demo/interfaces/dummy")
	v, err := ParseJSON(list, []byte(`[{"name":"e"},{"name":"c","description":"new"},{"name":"f","description":"new"},{"name":"a","description":"new"}]`))
	if err != nil {
		t.Fatal(err)
	}
	got, err := Update(tree, list, v)
	if err != nil {
		t.Fatal(err)
	}
	want := `{"demo":{"interfaces":{"dummy":[` +
		`{"name":"a","address":["10.0.0.1/32"],"description":"new"},{"name":"b","description":"old"},` +
		`{"name":"c","address":["10.0.0.3/32"],"description":"new"},{"name":"d"},` +
		`{"name":"e"},{"name":"f","description":"new"}]}}}`
	if s := string(RootJSON(got, false)); s != want {
		t.Errorf("merged:\n got %s\nwant %s", s, want)
	}
	for _, name := range []string{"b", "d"} {
		entry := mustPath(t, "/demo/interfaces/dummy[name="+name+"]")
		before, _ := Lookup(tree, entry)
		after, _ := Lookup(got, entry)
		if before == nil || before != after {
			t.Errorf("the entry %s was built again", name)
		}
	}
	// A list that is absent is the new one.
	got, err = Update(mustTree(t, `{"demo":{"system":{"host-name":"r0"}}}`), list, v)
	if err != nil {
		t.Fatal(err)
	}
	want = `{"demo":{"interfaces":{"dummy":[{"name":"e"},{"name":"c","description":"new"},{"name":"f","description":"new"},{"name":"a","description":"new"}]},"system":{"host-name":"r0"}}}`
	if s := string(RootJSON(got, false)); s != want {
		t.Errorf("into nothing:\n got %s\nwant %s", s, want)
	}
}
