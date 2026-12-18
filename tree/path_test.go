package tree

import "github.com/uubk/gnxi-kit/v2/internal/modeltest"

import (
	"errors"
	"reflect"
	"strings"
	"testing"
)

// parsePath reads /a/b[k=v]/c into elems.
func parsePath(s string) []Elem {
	var elems []Elem
	for _, part := range strings.Split(strings.TrimPrefix(s, "/"), "/") {
		if part == "" {
			continue
		}
		e := Elem{Name: part}
		if i := strings.IndexByte(part, '['); i >= 0 {
			e.Name = part[:i]
			e.Keys = map[string]string{}
			for _, kv := range strings.Split(strings.TrimSuffix(part[i+1:], "]"), "][") {
				k, v, _ := strings.Cut(kv, "=")
				e.Keys[k] = v
			}
		}
		elems = append(elems, e)
	}
	return elems
}

func mustPath(t testing.TB, s string) Path {
	t.Helper()
	p, err := Resolve(modeltest.Config, parsePath(s))
	if err != nil {
		t.Fatalf("%s: %v", s, err)
	}
	return p
}

func TestResolve(t *testing.T) {
	cases := []struct {
		path  string
		err   error
		whole bool
		canon string
	}{
		{"/demo", nil, false, "/demo"},
		{"/demo:demo/demo:interfaces", nil, false, "/demo/interfaces"},
		{"/demo/interfaces/ethernet[name=eth0]/mtu", nil, false, "/demo/interfaces/ethernet[name=eth0]/mtu"},
		{"/demo/interfaces/ethernet[name=eth0]", nil, false, "/demo/interfaces/ethernet[name=eth0]"},
		{"/demo/interfaces/ethernet", nil, true, "/demo/interfaces/ethernet"},
		{"/demo/interfaces/ethernet[name=eth0]/name", nil, false, "/demo/interfaces/ethernet[name=eth0]/name"},
		{"/demo/interfaces/ethernet/mtu", ErrBadKeys, false, ""},
		{"/demo/interfaces/ethernet[foo=x]", ErrBadKeys, false, ""},
		{"/demo/interfaces/ethernet[name=eth0][foo=x]", ErrBadKeys, false, ""},
		{"/demo/interfaces/ethernet[name=]", ErrBadKeys, false, ""},
		{"/demo/interfaces[name=x]", ErrBadKeys, false, ""},
		{"/demo[name=x]", ErrBadKeys, false, ""},
		{"/demo/nonsense", ErrNoNode, false, ""},
		{"/other", ErrNoNode, false, ""},
		{"/other:demo", ErrNoNode, false, ""},
		{"/demo/other:interfaces", ErrNoNode, false, ""},
		{"/demo/system/host-name/x", ErrNoNode, false, ""},
		{"/", ErrNoNode, false, ""},
	}
	for _, c := range cases {
		p, err := Resolve(modeltest.Config, parsePath(c.path))
		if !errors.Is(err, c.err) || (c.err == nil && err != nil) {
			t.Errorf("%s: err = %v, want %v", c.path, err, c.err)
			continue
		}
		if err != nil {
			continue
		}
		if p.wholeList() != c.whole {
			t.Errorf("%s: wholeList = %v", c.path, p.wholeList())
		}
		if !reflect.DeepEqual(p.Elems(), parsePath(c.canon)) {
			t.Errorf("%s: Elems = %v", c.path, p.Elems())
		}
	}
	if p := mustPath(t, "/demo/interfaces/ethernet[name=eth0]/mtu"); p.Schema().Name != "mtu" {
		t.Errorf("Schema = %s", p.Schema().Name)
	}
	if p := mustPath(t, "/demo"); p.Schema() != modeltest.Config {
		t.Error("Schema of the top path is not the root")
	}
}

func mustTree(t testing.TB, doc string) *Node {
	t.Helper()
	n, err := Build(modeltest.Config, []byte(doc))
	if err != nil {
		t.Fatal(err)
	}
	return n
}
