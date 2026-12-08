package schema

import "testing"

func TestCanonical(t *testing.T) {
	u := Type{Base: Uint32, Ranges: []Range{{68, 16000}}}
	enum := Type{Base: Enum, Enum: []string{"reload", "reboot"}}
	cases := []struct {
		typ  Type
		in   string
		want string
		ok   bool
	}{
		{u, "1500", "1500", true},
		{u, "01500", "1500", true},
		{u, "67", "", false},
		{u, "-1", "", false},
		{u, "1e3", "", false},
		{u, "", "", false},
		{Type{Base: Uint32}, "4294967295", "4294967295", true},
		{Type{Base: Uint32}, "4294967296", "", false},
		{Type{Base: Uint32, Ranges: []Range{{1, 10}, {20, 30}}}, "25", "25", true},
		{Type{Base: Uint32, Ranges: []Range{{1, 10}, {20, 30}}}, "15", "", false},
		{enum, "reload", "reload", true},
		{enum, "halt", "", false},
		{Type{Base: String}, "any thing ü", "any thing ü", true},
		{Type{Base: IPv4Address}, "192.0.2.1", "192.0.2.1", true},
		{Type{Base: IPv4Address}, "192.0.2.256", "", false},
		{Type{Base: IPv4Address}, "2001:db8::1", "", false},
		{Type{Base: IPv6Address}, "2001:db8::1", "2001:db8::1", true},
		{Type{Base: IPv6Address}, "192.0.2.1", "", false},
		{Type{Base: IPAddress}, "192.0.2.1", "192.0.2.1", true},
		{Type{Base: IPAddress}, "2001:db8::1", "2001:db8::1", true},
		{Type{Base: IPAddress}, "router", "", false},
		{Type{Base: IPv4Prefix}, "10.0.0.0/8", "10.0.0.0/8", true},
		{Type{Base: IPv4Prefix}, "10.0.0.0", "", false},
		{Type{Base: IPv6Prefix}, "2001:db8::/32", "2001:db8::/32", true},
		{Type{Base: IPv6Prefix}, "10.0.0.0/8", "", false},
		{Type{Base: IPPrefix}, "10.0.0.1/24", "10.0.0.1/24", true},
		{Type{Base: MACAddress}, "00:50:56:AA:bb:cc", "00:50:56:AA:bb:cc", true},
		{Type{Base: MACAddress}, "00:50:56:aa:bb", "", false},
		{Type{Base: MACAddress}, "0050.56aa.bbcc", "", false},
		{Type{Base: Counter64}, "0", "0", true},
		{Type{Base: Counter64}, "18446744073709551615", "18446744073709551615", true},
		{Type{Base: Counter64}, "007", "7", true},
		{Type{Base: Counter64}, "18446744073709551616", "", false},
		{Type{Base: Counter64}, "-1", "", false},
		{Type{Base: Counter64}, "1.5", "", false},
		{Type{Base: Counter64}, "", "", false},
		{Type{Base: Uint64}, "18446744073709551615", "18446744073709551615", true},
		{Type{Base: Uint64}, "007", "7", true},
		{Type{Base: Uint64}, "18446744073709551616", "", false},
		{Type{Base: Uint64}, "-1", "", false},
		{Type{Base: Uint64}, "x", "", false},
		{Type{Base: Decimal}, "0", "0", true},
		{Type{Base: Decimal}, "0.0", "0", true},
		{Type{Base: Decimal}, "-0.001", "0", true},
		{Type{Base: Decimal}, "0.5", "0.5", true},
		{Type{Base: Decimal}, "1.25", "1.25", true},
		{Type{Base: Decimal}, "0.126", "0.13", true},
		{Type{Base: Decimal}, "0.105", "0.11", true},
		{Type{Base: Decimal}, "-1.5", "-1.5", true},
		{Type{Base: Decimal}, "12", "12", true},
		{Type{Base: Decimal}, "1e-05", "0", true},
		{Type{Base: Decimal}, "2.5E1", "25", true},
		{Type{Base: Decimal}, "92233720368547758.08", "", false},
		{Type{Base: Decimal}, "1e30", "", false},
		{Type{Base: Decimal}, "x", "", false},
		{Type{Base: Decimal}, "", "", false},
		{Type{Base: Decimal}, "1.", "", false},
		{Type{Base: Decimal}, ".5", "", false},
		{Type{Base: Decimal}, "0x10", "", false},
		{Type{Base: Decimal}, "inf", "", false},
		{Type{Base: Boolean}, "true", "true", true},
		{Type{Base: Boolean}, "false", "false", true},
		{Type{Base: Boolean}, "1", "", false},
		{Type{Base: Boolean}, "True", "", false},
		{Type{Base: Boolean}, "", "", false},
	}
	for _, c := range cases {
		got, err := c.typ.Canonical(c.in)
		if (err == nil) != c.ok {
			t.Errorf("%v %q: err = %v, want ok = %v", c.typ.Base, c.in, err, c.ok)
			continue
		}
		if c.ok && got != c.want {
			t.Errorf("%v %q = %q, want %q", c.typ.Base, c.in, got, c.want)
		}
	}
}
