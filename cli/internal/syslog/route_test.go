package syslog

import (
	"log/slog"
	"net"
	"net/netip"
	"testing"
)

// Each message goes to the switch it comes from, and to no other.
func TestRoutes(t *testing.T) {
	quiet := slog.New(slog.DiscardHandler)
	l := New(nil, quiet)
	changed := map[string]int{}
	routes := map[string]*Route{}
	for name, senders := range map[string][]string{"a": {"192.0.2.1", "2001:db8::1"}, "b": {"192.0.2.2"}} {
		var from []netip.Addr
		for _, s := range senders {
			from = append(from, netip.MustParseAddr(s))
		}
		r, err := l.Route(from, func() { changed[name]++ }, quiet)
		if err != nil {
			t.Fatal(err)
		}
		routes[name] = r
	}
	if _, err := l.Route([]netip.Addr{netip.MustParseAddr("192.0.2.9"), netip.MustParseAddr("::ffff:192.0.2.2")}, func() {}, quiet); err == nil {
		t.Error("a sender of two switches is taken")
	}
	const change, other = "running-config was changed from console", "Interface ethernet 1/1/1, state up"
	for _, m := range []struct{ from, msg string }{
		{"192.0.2.1", change}, {"2001:db8::1", change}, {"192.0.2.1", other},
		{"192.0.2.2", change},
		{"192.0.2.3", change}, {"192.0.2.9", change},
	} {
		l.take(&net.UDPAddr{IP: net.ParseIP(m.from), Port: 514}, []byte(m.msg))
	}
	if changed["a"] != 2 || changed["b"] != 1 {
		t.Errorf("changes told: %v; want 2 of a, 1 of b", changed)
	}
	if a, b := routes["a"], routes["b"]; a.Taken() != 3 || a.Changes() != 2 || b.Taken() != 1 || b.Changes() != 1 || l.Dropped() != 2 {
		t.Errorf("a took %d (%d changes), b %d (%d), dropped %d", a.Taken(), a.Changes(), b.Taken(), b.Changes(), l.Dropped())
	}
}
