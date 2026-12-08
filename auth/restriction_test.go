package auth

import (
	"testing"

	"google.golang.org/grpc/metadata"
)

// A deny rule that matches wins over an allow rule; a call no rule allows
// is denied; patterns match whole strings, prefixes and suffixes; a caller
// without a name matches no principal, "*" included.
func TestRestriction(t *testing.T) {
	const text = `{
		"name": "lab",
		"deny_rules": [
			{"name": "no-set-for-bots", "source": {"principals": ["bot-*"]}, "request": {"paths": ["/gnmi.gNMI/Set"]}}
		],
		"allow_rules": [
			{"name": "admins", "source": {"principals": ["root", "*@ops.example"]}},
			{"name": "read", "source": {"principals": ["*"]}, "request": {"paths": ["/gnmi.gNMI/Get", "/gnmi.gNMI/Subscribe"]}},
			{"name": "bots", "source": {"principals": ["bot-*"]}, "request": {"paths": ["/gnmi.gNMI/*"]}},
			{"name": "tagged", "request": {"paths": ["/gnoi.system.System/Time"], "headers": [{"key": "x-tag", "values": ["lab-*"]}]}}
		]
	}`
	p, err := ParseRestriction(text)
	if err != nil {
		t.Fatal(err)
	}
	tagged := metadata.Pairs("x-tag", "lab-3")
	for _, c := range []struct {
		principal, rpc string
		md             metadata.MD
		want           bool
	}{
		{"root", "/gnmi.gNMI/Set", nil, true},
		{"alice@ops.example", "/gnoi.system.System/Reboot", nil, true},
		{"alice@ops.example.org", "/gnoi.system.System/Reboot", nil, false},
		{"telegraf", "/gnmi.gNMI/Get", nil, true},
		{"telegraf", "/gnmi.gNMI/Set", nil, false},
		{"", "/gnmi.gNMI/Get", nil, false},
		{"bot-1", "/gnmi.gNMI/Capabilities", nil, true},
		{"bot-1", "/gnmi.gNMI/Set", nil, false},
		{"", "/gnoi.system.System/Time", tagged, true},
		{"telegraf", "/gnoi.system.System/Time", metadata.Pairs("x-tag", "prod-3"), false},
		{"telegraf", "/gnoi.system.System/Time", nil, false},
		// The values of a header are matched joined: "prod-1,lab-2".
		{"telegraf", "/gnoi.system.System/Time", metadata.Pairs("x-tag", "prod-1", "x-tag", "lab-2"), false},
		{"telegraf", "/gnoi.system.System/Time", metadata.Pairs("x-tag", "lab-1", "x-tag", "prod-2"), true},
	} {
		if got, _ := p.Decide(c.principal, c.rpc, c.md); got != c.want {
			t.Errorf("%q calls %s with %v: allowed %t; want %t", c.principal, c.rpc, c.md, got, c.want)
		}
	}

	for name, text := range map[string]string{
		"no name":         `{"allow_rules": [{"name": "a"}]}`,
		"no allow rules":  `{"name": "p", "deny_rules": [{"name": "d"}]}`,
		"a rule unnamed":  `{"name": "p", "allow_rules": [{}]}`,
		"an unknown key":  `{"name": "p", "allow_rules": [{"name": "a"}], "extra": 1}`,
		"a pseudo-header": `{"name": "p", "allow_rules": [{"name": "a", "request": {"headers": [{"key": ":path", "values": ["*"]}]}}]}`,
		"not JSON":        `name: p`,
		"a second policy": `{"name": "p", "allow_rules": [{"name": "a"}]} {}`,
		"a stray brace":   `{"name": "p", "allow_rules": [{"name": "a"}]} }`,
	} {
		if _, err := ParseRestriction(text); err == nil {
			t.Errorf("%s: taken", name)
		}
	}
}
