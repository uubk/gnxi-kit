package gnmitest

import "testing"

func TestPath(t *testing.T) {
	for _, c := range []struct {
		text, origin string
		elems        int
		key, value   string // of the last element, when it has one
	}{
		{"/a/b[k=v]", "", 2, "k", "v"},
		{"/a/b[k=v]/c", "", 3, "", ""},
		{"demo:/a/b", "demo", 2, "", ""},
		{"/routes-oper/family[name=inet]/route[prefix=198.51.100.0/24]/entry[protocol=static]", "", 4, "protocol", "static"},
		{"/routes-oper/family[name=inet]/route[prefix=198.51.100.0/24]", "", 3, "prefix", "198.51.100.0/24"},
		{"/routes-oper/family[name=inet6]/route[prefix=fd00:99:102::/64]", "", 3, "prefix", "fd00:99:102::/64"},
		{"/bgp-oper/neighbor[address=2001:db8::2]", "", 2, "address", "2001:db8::2"},
		{"o:/routes-oper/family[name=inet6]/route[prefix=::/0]", "o", 3, "prefix", "::/0"},
	} {
		p := Path(c.text)
		if p.Origin != c.origin || len(p.Elem) != c.elems {
			t.Errorf("%s: origin %q, %d elements", c.text, p.Origin, len(p.Elem))
			continue
		}
		if last := p.Elem[len(p.Elem)-1]; c.key != "" && last.Key[c.key] != c.value {
			t.Errorf("%s: last key %v", c.text, last.Key)
		}
		if got := Text(p); got != c.text {
			t.Errorf("%s is written %s", c.text, got)
		}
	}
}
