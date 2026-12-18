package tree

import (
	"errors"
	"strings"
	"testing"

	"github.com/uubk/gnxi-kit/v2/internal/modeltest"
)

var stateRoot = modeltest.State().Root

func TestEntries(t *testing.T) {
	item := stateRoot.Child("item")
	a, b, again := &Node{model: item, key: "a"}, &Node{model: item, key: "b"}, &Node{model: item, key: "a"}
	got := (&Node{model: item, children: []*Node{a, b, again}}).entries()
	if len(got) != 2 || got["a"] != a || got["b"] != b {
		t.Errorf("entries = %v", got)
	}
	if got := (&Node{model: item}).entries(); len(got) != 0 {
		t.Errorf("entries of an empty list = %v", got)
	}
}

const stateDoc = `{"test-oper":{"item":[{"name":"a","address":["x","y"],"counters":{"rx-bytes":18446744073709551615},"mtu":1500,"up":true,"size":18446744073709551615,"load":0.25}]}}`

func statePath(t *testing.T, elems ...Elem) Path {
	t.Helper()
	p, err := Resolve(stateRoot, elems)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func TestStateJSON(t *testing.T) {
	tree, err := Build(stateRoot, []byte(stateDoc))
	if err != nil {
		t.Fatal(err)
	}
	if got := string(RootJSON(tree, false)); got != stateDoc {
		t.Errorf("plain:\n got %s\nwant %s", got, stateDoc)
	}
	want := `{"demo-oper:test-oper":{"item":[{"name":"a","address":["x","y"],"counters":{"rx-bytes":"18446744073709551615"},"mtu":1500,"up":true,"size":"18446744073709551615","load":"0.25"}]}}`
	if got := string(RootJSON(tree, true)); got != want {
		t.Errorf("ietf:\n got %s\nwant %s", got, want)
	}
	entry, ok := Lookup(tree, statePath(t, Elem{Name: "test-oper"}, Elem{Name: "item", Keys: map[string]string{"name": "a"}}))
	if !ok {
		t.Fatal("no entry")
	}
	want = `{"demo-oper:name":"a","demo-oper:address":["x","y"],"demo-oper:counters":{"rx-bytes":"18446744073709551615"},"demo-oper:mtu":1500,"demo-oper:up":true,"demo-oper:size":"18446744073709551615","demo-oper:load":"0.25"}`
	if got := string(JSON(entry, true)); got != want {
		t.Errorf("entry:\n got %s\nwant %s", got, want)
	}
}

func TestStateResolve(t *testing.T) {
	item := map[string]string{"name": "a"}
	if _, err := Resolve(stateRoot, []Elem{{Name: "demo-oper:test-oper"}, {Name: "demo-oper:item", Keys: item}}); err != nil {
		t.Errorf("own module: %v", err)
	}
	for _, elems := range [][]Elem{
		{{Name: "vyos:test-oper"}},
		{{Name: "test-oper"}, {Name: "vyos:item", Keys: item}},
	} {
		if _, err := Resolve(stateRoot, elems); !errors.Is(err, ErrNoNode) {
			t.Errorf("%v: err = %v, want ErrNoNode", elems, err)
		}
	}

}
func TestStateParse(t *testing.T) {
	entry := func(member string) string { return `{"test-oper":{"item":[{"name":"a",` + member + `}]}}` }
	counter := func(v string) string { return entry(`"counters":{"rx-bytes":` + v + `}`) }
	for _, c := range []struct{ doc, want string }{
		{counter(`7`), `"rx-bytes":7`},
		{counter(`"7"`), `"rx-bytes":7`},
		{counter(`9007199254740993`), `"rx-bytes":9007199254740993`},
		{entry(`"up":false`), `"up":false`},
		{entry(`"size":9007199254740993`), `"size":9007199254740993`},
		{entry(`"size":"7"`), `"size":7`},
		{entry(`"load":0.25`), `"load":0.25`},
		{entry(`"load":"0.25"`), `"load":0.25`},
		{entry(`"load":1`), `"load":1`},
		{entry(`"load":0.126`), `"load":0.13`},
		{entry(`"load":-1.5`), `"load":-1.5`},
	} {
		tree, err := Build(stateRoot, []byte(c.doc))
		if err != nil {
			t.Errorf("%s: %v", c.doc, err)
			continue
		}
		if got := string(RootJSON(tree, false)); !strings.Contains(got, c.want) {
			t.Errorf("%s: got %s, want it to hold %s", c.doc, got, c.want)
		}
	}
	for _, doc := range []string{counter(`-1`), counter(`1.5`), counter(`true`), entry(`"up":"true"`), entry(`"up":1`), entry(`"mtu":true`),
		entry(`"size":-1`), entry(`"size":"x"`), entry(`"size":1.5`), entry(`"load":"x"`), entry(`"load":true`)} {
		if _, err := Build(stateRoot, []byte(doc)); !errors.Is(err, ErrBadValue) {
			t.Errorf("%s: err = %v, want ErrBadValue", doc, err)
		}
	}
	up := statePath(t, Elem{Name: "test-oper"}, Elem{Name: "item", Keys: map[string]string{"name": "a"}}, Elem{Name: "up"})
	if _, err := ParseScalar(up, "true"); err != nil {
		t.Errorf("ParseScalar true: %v", err)
	}
	if _, err := ParseScalar(up, "yes"); !errors.Is(err, ErrBadValue) {
		t.Errorf("ParseScalar yes: err = %v", err)
	}
}

func TestBuild(t *testing.T) {
	for _, doc := range []string{
		`{"test-oper":{"nope":1}}`,
		`{"other":{}}`,
		`{"vyos:test-oper":{}}`,
		`{"test-oper":{}`,
		`[]`,
	} {
		if _, err := Build(stateRoot, []byte(doc)); err == nil {
			t.Errorf("%s: no error", doc)
		}
	}
	tree, err := Build(stateRoot, []byte(`{"demo-oper:test-oper":{}}`))
	if err != nil || len(tree.children) != 0 {
		t.Errorf("empty: %v, %v", tree, err)
	}
}

func TestLeavesCounter(t *testing.T) {
	old, err := Build(stateRoot, []byte(`{"test-oper":{}}`))
	if err != nil {
		t.Fatal(err)
	}
	tree, err := Build(stateRoot, []byte(stateDoc))
	if err != nil {
		t.Fatal(err)
	}
	updates, _ := Leaves(old, tree, statePath(t, Elem{Name: "test-oper"}))
	got := map[string]string{}
	for _, u := range updates {
		got[pathText(u.Path)] = string(JSON(u.Node, true))
	}
	for path, want := range map[string]string{
		"/test-oper/item[name=a]/counters/rx-bytes": `"18446744073709551615"`,
		"/test-oper/item[name=a]/up":                `true`,
		"/test-oper/item[name=a]/name":              `"a"`,
	} {
		if got[path] != want {
			t.Errorf("%s = %s, want %s", path, got[path], want)
		}
	}
}
func pathText(p Path) string {
	s := ""
	for _, e := range p.Elems() {
		s += "/" + e.Name
		for k, v := range e.Keys {
			s += "[" + k + "=" + v + "]"
		}
	}
	return s
}
