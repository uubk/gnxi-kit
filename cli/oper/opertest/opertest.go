// Package opertest checks the areas of operational state of a gateway in
// its tests.
package opertest

import (
	"bytes"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/uubk/gnxi-kit/v2/cli/conf"
	"github.com/uubk/gnxi-kit/v2/cli/oper"
	kit "github.com/uubk/gnxi-kit/v2/tree"
)

// Read reads the area from q and checks that its tree is one of its model.
func Read(t *testing.T, a oper.Area, q oper.Shower, prev conf.Tree) (conf.Tree, []string) {
	t.Helper()
	tree, skipped, err := a.Read(t.Context(), q, prev)
	if err != nil {
		t.Fatalf("%s: %v", a.Name, err)
	}
	data, err := json.Marshal(map[string]conf.Tree{a.Root.Name: tree})
	if err != nil {
		t.Fatalf("%s: %v", a.Name, err)
	}
	back, err := kit.Build(a.Root, data)
	if err != nil {
		t.Fatalf("%s: the tree is not of the model: %v", a.Name, err)
	}
	native, err := kit.FromNative[conf.Tree](a.Root, tree)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(kit.RootJSON(back, true), kit.RootJSON(native, true)) {
		t.Errorf("%s: the tree changes when it is written and read:\n%s", a.Name, data)
	}
	return tree, skipped
}

// At is the value at path in tree: names of members, and "key=value" for
// the entry of a list; nil when there is none.
func At(tree conf.Tree, path ...string) any {
	var v any = tree
	for _, p := range path {
		switch x := v.(type) {
		case conf.Tree:
			v = x[p]
		case []conf.Tree:
			key, value, _ := strings.Cut(p, "=")
			e := oper.Entry(x, key, value)
			if e == nil {
				return nil
			}
			v = e
		default:
			return nil
		}
	}
	return v
}

// Want checks values of tree, given as a path of words joined by " | " and
// the value in JSON. A list reads as the number of its entries.
func Want(t *testing.T, tree conf.Tree, checks map[string]string) {
	t.Helper()
	paths := make([]string, 0, len(checks))
	for p := range checks {
		paths = append(paths, p)
	}
	slices.Sort(paths)
	for _, p := range paths {
		got, err := json.Marshal(plain(At(tree, strings.Split(p, " | ")...)))
		if err != nil {
			t.Fatal(err)
		}
		if string(got) != checks[p] {
			t.Errorf("%s = %s, want %s", p, got, checks[p])
		}
	}
}

// plain is v with the entries of a list as their number, so that a check
// can count them.
func plain(v any) any {
	if entries, ok := v.([]conf.Tree); ok {
		return fmt.Sprintf("%d entries", len(entries))
	}
	return v
}
