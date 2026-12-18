package tree

import "github.com/uubk/gnxi-kit/v2/internal/modeltest"

import "testing"

func TestLookupJSON(t *testing.T) {
	tree := mustTree(t, `{"demo":{"interfaces":{"ethernet":[{"name":"eth0","address":["dhcp","10.0.0.1/24"],"mtu":"1500","disable":[null],"offload":{"gro":[null]},"description":"x \"y\""},{"name":"eth1"}]},"system":{"host-name":"r1"}}}`)
	cases := []struct {
		path string
		ietf bool
		want string
	}{
		{"/demo/system/host-name", false, `"r1"`},
		{"/demo/system/host-name", true, `"r1"`},
		{"/demo/interfaces/ethernet[name=eth0]/mtu", false, `1500`},
		{"/demo/interfaces/ethernet[name=eth0]/disable", false, `[null]`},
		{"/demo/interfaces/ethernet[name=eth0]/address", true, `["dhcp","10.0.0.1/24"]`},
		{"/demo/interfaces/ethernet[name=eth0]/name", false, `"eth0"`},
		{"/demo/interfaces/ethernet[name=eth0]/description", false, `"x \"y\""`},
		{"/demo/interfaces/ethernet[name=eth1]", false, `{"name":"eth1"}`},
		{"/demo/interfaces/ethernet[name=eth0]/offload", true, `{"demo:gro":[null]}`},
		{"/demo/interfaces/ethernet", false, `[{"name":"eth0","address":["dhcp","10.0.0.1/24"],"description":"x \"y\"","disable":[null],"mtu":1500,"offload":{"gro":[null]}},{"name":"eth1"}]`},
		{"/demo/interfaces/ethernet", true, `[{"demo:name":"eth0","demo:address":["dhcp","10.0.0.1/24"],"demo:description":"x \"y\"","demo:disable":[null],"demo:mtu":1500,"demo:offload":{"gro":[null]}},{"demo:name":"eth1"}]`},
		{"/demo/interfaces", true, `{"demo:ethernet":[{"name":"eth0","address":["dhcp","10.0.0.1/24"],"description":"x \"y\"","disable":[null],"mtu":1500,"offload":{"gro":[null]}},{"name":"eth1"}]}`},
		{"/demo", true, `{"demo:interfaces":{"ethernet":[{"name":"eth0","address":["dhcp","10.0.0.1/24"],"description":"x \"y\"","disable":[null],"mtu":1500,"offload":{"gro":[null]}},{"name":"eth1"}]},"demo:system":{"host-name":"r1"}}`},
	}
	for _, c := range cases {
		n, ok := Lookup(tree, mustPath(t, c.path))
		if !ok {
			t.Errorf("%s: no data", c.path)
			continue
		}
		if got := string(JSON(n, c.ietf)); got != c.want {
			t.Errorf("%s ietf=%v:\n got %s\nwant %s", c.path, c.ietf, got, c.want)
		}
	}
	for _, absent := range []string{
		"/demo/interfaces/ethernet[name=eth9]",
		"/demo/interfaces/ethernet[name=eth9]/name",
		"/demo/interfaces/ethernet[name=eth1]/mtu",
		"/demo/interfaces/dummy",
		"/demo/service",
	} {
		if _, ok := Lookup(tree, mustPath(t, absent)); ok {
			t.Errorf("%s: data found", absent)
		}
	}
	if got, want := string(RootJSON(tree, true)), `{"demo:demo":{"interfaces":`; got[:len(want)] != want {
		t.Errorf("RootJSON ietf = %s", got)
	}
	if got := string(RootJSON(Empty(modeltest.Config), false)); got != `{"demo":{}}` {
		t.Errorf("empty = %s", got)
	}
}
