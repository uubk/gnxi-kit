package auth

import (
	"testing"

	"google.golang.org/grpc/metadata"
)

const examplePolicy = `{
  "name": "example",
  "deny_rules": [{"name": "no-set-for-bob", "source": {"principals": ["bob"]}, "request": {"paths": ["/gnmi.gNMI/Set"]}}],
  "allow_rules": [
    {"name": "admins", "source": {"principals": ["admin-*", "*@ops.example"]}},
    {"name": "readers", "source": {"principals": ["*"]}, "request": {"paths": ["/gnmi.gNMI/Get", "/gnmi.gNMI/Subscribe"]}},
    {"name": "bob-from-tool", "source": {"principals": ["bob"]}, "request": {"paths": ["/gnoi.*"], "headers": [{"key": "X-Tool", "values": ["deploy"]}]}},
    {"name": "empty-lists", "source": {"principals": []}, "request": {"paths": ["/gnsi.authz.v1.Authz/Get"]}}
  ]
}`

func TestPolicyDecide(t *testing.T) {
	p, err := ParsePolicy(examplePolicy)
	if err != nil {
		t.Fatal(err)
	}
	tool := metadata.Pairs("x-tool", "deploy")
	for _, c := range []struct {
		principal, method string
		md                metadata.MD
		allow             bool
		by                string
	}{
		{"admin-anna", "/gnmi.gNMI/Set", nil, true, "admins"},
		{"eve@ops.example", "/gnoi.system.System/Reboot", nil, true, "admins"},
		{"eve@ops.example.org", "/gnoi.system.System/Reboot", nil, false, ""},
		{"carol", "/gnmi.gNMI/Get", nil, true, "readers"},
		{"carol", "/gnmi.gNMI/Set", nil, false, ""},
		{"", "/gnmi.gNMI/Get", nil, false, ""},
		{"bob", "/gnmi.gNMI/Set", tool, false, "no-set-for-bob"},
		{"bob", "/gnoi.system.System/Reboot", tool, true, "bob-from-tool"},
		{"bob", "/gnoi.system.System/Reboot", metadata.Pairs("x-tool", "other"), false, ""},
		{"bob", "/gnoi.system.System/Reboot", nil, false, ""},
		{"", "/gnsi.authz.v1.Authz/Get", nil, true, "empty-lists"},
	} {
		allow, by := p.Decide(c.principal, c.method, c.md)
		if allow != c.allow || by != c.by {
			t.Errorf("%q %s %v: %v by %q, want %v by %q", c.principal, c.method, c.md, allow, by, c.allow, c.by)
		}
	}
}

func TestParsePolicyRefused(t *testing.T) {
	for name, text := range map[string]string{
		"no JSON":           `name: x`,
		"no name":           `{"allow_rules": []}`,
		"unknown member":    `{"name": "x", "allow_rules": [{"name": "a", "sources": {}}]}`,
		"rule without name": `{"name": "x", "allow_rules": [{"source": {"principals": ["a"]}}]}`,
		"rules of one name": `{"name": "x", "deny_rules": [{"name": "a"}, {"name": "a"}]}`,
		"pseudo header":     `{"name": "x", "allow_rules": [{"name": "a", "request": {"headers": [{"key": ":path", "values": ["*"]}]}}]}`,
		"gRPC header":       `{"name": "x", "allow_rules": [{"name": "a", "request": {"headers": [{"key": "grpc-timeout", "values": ["*"]}]}}]}`,
		"host":              `{"name": "x", "allow_rules": [{"name": "a", "request": {"headers": [{"key": "Host", "values": ["*"]}]}}]}`,
		"two values":        `{"name": "x"} {"name": "y"}`,
	} {
		if _, err := ParsePolicy(text); err == nil {
			t.Errorf("%s: parsed", name)
		}
	}
}
