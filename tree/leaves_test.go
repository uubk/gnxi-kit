package tree

import (
	"fmt"
	"reflect"
	"slices"
	"sort"
	"strings"
	"testing"
)

func TestLeaves(t *testing.T) {
	cases := []struct {
		name, old, new, under string
		want                  []string
	}{
		{"equal", editBase, editBase, "/demo", nil},
		{"leaf changed", `{"demo":{"system":{"host-name":"a"}}}`, `{"demo":{"system":{"host-name":"b"}}}`, "/demo",
			[]string{`/demo/system/host-name "b"`}},
		{"number", `{"demo":{"interfaces":{"ethernet":[{"name":"eth0","mtu":"1500"}]}}}`, `{"demo":{"interfaces":{"ethernet":[{"name":"eth0","mtu":"9000"}]}}}`, "/demo/interfaces",
			[]string{`/demo/interfaces/ethernet[name=eth0]/mtu 9000`}},
		{"leaf removed", `{"demo":{"system":{"host-name":"a"}}}`, `{"demo":{"system":{}}}`, "/demo",
			[]string{`delete /demo/system/host-name`}},
		{"entry removed", `{"demo":{"interfaces":{"ethernet":[{"name":"eth0","mtu":"1500"},{"name":"eth1"}]}}}`, `{"demo":{"interfaces":{"ethernet":[{"name":"eth1"}]}}}`, "/demo",
			[]string{`delete /demo/interfaces/ethernet[name=eth0]`}},
		{"container removed", `{"demo":{"service":{"ssh":{"port":[22]}},"system":{}}}`, `{"demo":{"system":{}}}`, "/demo",
			[]string{`delete /demo/service`}},
		{"entry added", `{"demo":{}}`, `{"demo":{"interfaces":{"ethernet":[{"name":"eth0","mtu":"1500","disable":[null],"address":["a","b"]}]}}}`, "/demo",
			[]string{`/demo/interfaces/ethernet[name=eth0]/address ["a","b"]`, `/demo/interfaces/ethernet[name=eth0]/disable [null]`,
				`/demo/interfaces/ethernet[name=eth0]/mtu 1500`, `/demo/interfaces/ethernet[name=eth0]/name "eth0"`}},
		{"empty entry added", `{"demo":{"interfaces":{}}}`, `{"demo":{"interfaces":{"ethernet":[{"name":"eth1"}]}}}`, "/demo",
			[]string{`/demo/interfaces/ethernet[name=eth1]/name "eth1"`}},
		{"empty container added", `{"demo":{}}`, `{"demo":{"service":{"ssh":{}}}}`, "/demo",
			[]string{`/demo/service/ssh {}`}},
		{"leaf-list changed", `{"demo":{"interfaces":{"ethernet":[{"name":"eth0","address":["a","b"]}]}}}`, `{"demo":{"interfaces":{"ethernet":[{"name":"eth0","address":["b"]}]}}}`, "/demo",
			[]string{`/demo/interfaces/ethernet[name=eth0]/address ["b"]`}},
		{"flag removed", `{"demo":{"interfaces":{"ethernet":[{"name":"eth0","disable":[null]}]}}}`, `{"demo":{"interfaces":{"ethernet":[{"name":"eth0"}]}}}`, "/demo",
			[]string{`delete /demo/interfaces/ethernet[name=eth0]/disable`}},
		{"entries reordered", `{"demo":{"interfaces":{"ethernet":[{"name":"eth0"},{"name":"eth1"}]}}}`, `{"demo":{"interfaces":{"ethernet":[{"name":"eth1"},{"name":"eth0"}]}}}`, "/demo", nil},
		{"user-ordered entries reordered", `{"demo":{"interfaces":{"dummy":[{"name":"d0"},{"name":"d1","mtu":"1500"}]}}}`, `{"demo":{"interfaces":{"dummy":[{"name":"d1","mtu":"1500"},{"name":"d0"}]}}}`, "/demo",
			[]string{`/demo/interfaces/dummy[name=d0]/name "d0"`, `/demo/interfaces/dummy[name=d1]/mtu 1500`, `/demo/interfaces/dummy[name=d1]/name "d1"`, `delete /demo/interfaces/dummy`}},
		{"user-ordered entry inserted", `{"demo":{"interfaces":{"dummy":[{"name":"d0"},{"name":"d2"}]}}}`, `{"demo":{"interfaces":{"dummy":[{"name":"d0"},{"name":"d1"},{"name":"d2"}]}}}`, "/demo",
			[]string{`/demo/interfaces/dummy[name=d1]/name "d1"`}},
		{"user-ordered entry removed", `{"demo":{"interfaces":{"dummy":[{"name":"d0"},{"name":"d1"},{"name":"d2"}]}}}`, `{"demo":{"interfaces":{"dummy":[{"name":"d0"},{"name":"d2"}]}}}`, "/demo",
			[]string{`delete /demo/interfaces/dummy[name=d1]`}},
		{"user-ordered in the same order", `{"demo":{"interfaces":{"dummy":[{"name":"d1","mtu":"1500"},{"name":"d0"}]}}}`, `{"demo":{"interfaces":{"dummy":[{"name":"d1","mtu":"9000"},{"name":"d0"}]}}}`, "/demo",
			[]string{`/demo/interfaces/dummy[name=d1]/mtu 9000`}},
		{"change outside the path", `{"demo":{"system":{"host-name":"a"}}}`, `{"demo":{"system":{"host-name":"b"}}}`, "/demo/interfaces", nil},
		{"under a leaf", `{"demo":{"system":{"host-name":"a"}}}`, `{"demo":{"system":{"host-name":"b"}}}`, "/demo/system/host-name",
			[]string{`/demo/system/host-name "b"`}},
		{"under an entry", `{"demo":{"interfaces":{"ethernet":[{"name":"eth0","mtu":"1500"},{"name":"eth1","mtu":"1500"}]}}}`, `{"demo":{"interfaces":{"ethernet":[{"name":"eth0","mtu":"9000"},{"name":"eth1","mtu":"9000"}]}}}`,
			"/demo/interfaces/ethernet[name=eth1]", []string{`/demo/interfaces/ethernet[name=eth1]/mtu 9000`}},
		{"under a whole list", `{"demo":{"interfaces":{"ethernet":[{"name":"eth0","mtu":"1500"},{"name":"eth1"}]}}}`, `{"demo":{"interfaces":{"ethernet":[{"name":"eth0","mtu":"9000"},{"name":"eth2"}]}}}`,
			"/demo/interfaces/ethernet", []string{`/demo/interfaces/ethernet[name=eth0]/mtu 9000`, `/demo/interfaces/ethernet[name=eth2]/name "eth2"`, `delete /demo/interfaces/ethernet[name=eth1]`}},
		{"parent of the path removed", `{"demo":{"interfaces":{"ethernet":[{"name":"eth0","mtu":"1500"}]}}}`, `{"demo":{}}`, "/demo/interfaces/ethernet[name=eth0]/mtu",
			[]string{`delete /demo/interfaces/ethernet[name=eth0]/mtu`}},
		{"path appears", `{"demo":{}}`, `{"demo":{"interfaces":{"ethernet":[{"name":"eth0","mtu":"1500"}]}}}`, "/demo/interfaces/ethernet[name=eth0]",
			[]string{`/demo/interfaces/ethernet[name=eth0]/mtu 1500`, `/demo/interfaces/ethernet[name=eth0]/name "eth0"`}},
		{"absent before and after", `{"demo":{}}`, `{"demo":{"system":{}}}`, "/demo/interfaces", nil},
	}
	for _, c := range cases {
		updates, deletes := Leaves(mustTree(t, c.old), mustTree(t, c.new), mustPath(t, c.under))
		var got []string
		for _, u := range updates {
			got = append(got, pathText(u.Path)+" "+string(JSON(u.Node, false)))
			if u.Node.Schema() != u.Path.Schema() {
				t.Errorf("%s: %s has another schema node than its path", c.name, pathText(u.Path))
			}
		}
		sort.Strings(got)
		for _, d := range deletes {
			got = append(got, "delete "+pathText(d))
		}
		if !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s:\n got %q\nwant %q", c.name, got, c.want)
		}
	}
}

// items is a state tree with the items first to last-1; mtu gives each its
// MTU.
func items(t testing.TB, first, last int, mtu func(i int) int) *Node {
	t.Helper()
	var b strings.Builder
	b.WriteString(`{"test-oper":{"item":[`)
	for i := first; i < last; i++ {
		if i > first {
			b.WriteByte(',')
		}
		fmt.Fprintf(&b, `{"name":"k%d","mtu":%d}`, i, mtu(i))
	}
	b.WriteString(`]}}`)
	tree, err := Build(stateRoot, []byte(b.String()))
	if err != nil {
		t.Fatal(err)
	}
	return tree
}

func TestLeavesLargeList(t *testing.T) {
	old := items(t, 0, 5000, func(int) int { return 1500 })
	tree := items(t, 2500, 7500, func(i int) int {
		if i < 5000 && i%2 == 0 {
			return 9000
		}
		return 1500
	})
	updates, deletes := Leaves(old, tree, statePath(t, Elem{Name: "test-oper"}))
	var got, want []string
	for _, d := range deletes {
		got = append(got, "delete "+pathText(d))
	}
	for _, u := range updates {
		got = append(got, pathText(u.Path)+" "+string(JSON(u.Node, false)))
	}
	for i := range 2500 {
		want = append(want, fmt.Sprintf("delete /test-oper/item[name=k%d]", i))
	}
	for i := 2500; i < 7500; i++ {
		entry := fmt.Sprintf("/test-oper/item[name=k%d]", i)
		switch {
		case i >= 5000:
			want = append(want, entry+fmt.Sprintf(`/name "k%d"`, i), entry+"/mtu 1500")
		case i%2 == 0:
			want = append(want, entry+"/mtu 9000")
		}
	}
	if !slices.Equal(got, want) {
		t.Errorf("%d changes, want %d", len(got), len(want))
		for i := range min(len(got), len(want)) {
			if got[i] != want[i] {
				t.Fatalf("change %d: %s, want %s", i, got[i], want[i])
			}
		}
	}
}
