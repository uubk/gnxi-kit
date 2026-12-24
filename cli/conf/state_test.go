package conf

import (
	"strings"
	"testing"
)

func TestStateYANG(t *testing.T) {
	root := Container("things-oper", "",
		Leaf("count", "", Counter64, Doc("How many")),
		Leaf("level", "", Decimal(1)),
		List("thing", "", "name",
			Leaf("name", "", String),
			Leaf("address", "", MAC),
			Leaf("size", "", Uint32),
			Leaf("load", "", Uint64),
			Bool("on", "", false),
			LeafList("tag", "", String),
		),
	)
	got := StateYANG(Module{Name: "x-things-oper", Namespace: "urn:x", Prefix: "things-oper", Description: "Things.", Revision: "2026-11-28"}, root)
	const want = `module x-things-oper {
  yang-version 1.1;
  namespace "urn:x";
  prefix things-oper;

  import ietf-yang-types { prefix yang; }

  description "Things.";

  revision 2026-11-28;

  typedef mac-address {
    type string { pattern '[0-9a-f]{4}\.[0-9a-f]{4}\.[0-9a-f]{4}'; }
  }

  container things-oper {
    config false;
    leaf count {
      description "How many";
      type yang:counter64;
    }
    leaf level {
      type decimal64 { fraction-digits 1; }
    }
    list thing {
      key "name";
      leaf name {
        type string;
      }
      leaf address {
        type mac-address;
      }
      leaf size {
        type uint32;
      }
      leaf load {
        type uint64;
      }
      leaf on {
        type boolean;
      }
      leaf-list tag {
        type string;
      }
    }
  }
}
`
	if got != want {
		t.Errorf("StateYANG:\n%s", got)
	}
	if strings.Contains(StateYANG(Module{Name: "y"}, Container("y", "", Leaf("a", "", String))), "import") {
		t.Error("a module without such types imports one")
	}
}

func TestStateTypes(t *testing.T) {
	for _, c := range []struct {
		t        *Type
		in, want string
	}{
		{Counter64, "18446744073709551615", "18446744073709551615"},
		{Counter64, "-1", ""},
		{Uint32, "4294967295", "4294967295"},
		{Uint32, "4294967296", ""},
		{Uint64, "007", "7"},
		{Decimal(1), "56.5", "56.5"},
		{Decimal(1), "57", "57.0"},
		{Decimal(1), "warm", ""},
		{Verbatim, "tagged,  UP", "tagged,  UP"},
	} {
		got, err := c.t.Canonical(c.in)
		if got != c.want || (err != nil) != (c.want == "") {
			t.Errorf("Canonical(%q) = %q, %v; want %q", c.in, got, err, c.want)
		}
	}
	// Nothing types it, so a path names a key of it as printed.
	if err := Verbatim.typable("Uplink 1? \u00e9"); err != nil {
		t.Errorf("typable: %v", err)
	}
}
