package session

import (
	"regexp"
	"strings"
	"testing"
)

func TestParsePrompt(t *testing.T) {
	cases := []struct {
		line string
		host string
		mode Mode
		ok   bool
	}{
		{"SSH@sw-exampleCo-cx>", "SSH@sw-exampleCo-cx", ModeUser, true},
		{"SSH@sw-exampleCo-cx#", "SSH@sw-exampleCo-cx", ModePrivileged, true},
		{"telnet@sw-exampleCo-cx#", "telnet@sw-exampleCo-cx", ModePrivileged, true},
		{"sw-exampleCo-cx#", "sw-exampleCo-cx", ModePrivileged, true},
		{"SSH@ICX6610-48 Router#", "SSH@ICX6610-48 Router", ModePrivileged, true},
		{"SSH@sw-exampleCo-cx(config)#", "SSH@sw-exampleCo-cx", ModeConfig, true},
		{"SSH@sw-exampleCo-cx(config-vif-10)#", "SSH@sw-exampleCo-cx", "config-vif-10", true},
		{"SSH@sw-exampleCo-cx(config-if-e1000-1/3/1)#", "SSH@sw-exampleCo-cx", "config-if-e1000-1/3/1", true},
		{"SSH@sw-exampleCo-cx(config)", "", "", false},
		{"SSH@sw-exampleCo-cx()#", "", "", false},
		{"#", "", "", false},
		{"interface ve 10", "", "", false},
		{"Password:", "", "", false},
	}
	for _, c := range cases {
		host, mode, ok := parsePrompt(c.line)
		if host != c.host || mode != c.mode || ok != c.ok {
			t.Errorf("parsePrompt(%q) = %q, %q, %v; want %q, %q, %v", c.line, host, mode, ok, c.host, c.mode, c.ok)
		}
	}
}

func TestClassify(t *testing.T) {
	const note = "Reload required.  Please write memory and then reload or power cycle."
	notes := []*regexp.Regexp{regexp.MustCompile(`^Reload required\. +Please write memory and then reload or power cycle\.$`), regexp.MustCompile(`^ip-route: [0-9]+$`)}
	cases := []struct {
		name   string
		out    string
		notes  []*regexp.Regexp
		status Status
	}{
		{"nothing", "", nil, StatusOK},
		{"blank lines", "\n  \n", nil, StatusOK},
		{"warning", "Warning: All IPv4 and IPv6 addresses (including link-local) on this interface have been removed", nil, StatusWarning},
		{"error dash", "Error - cannot configure secondary ports of a trunk", nil, StatusError},
		{"error colon", "Error: can only assign one primary ip address per subnet", nil, StatusError},
		{"invalid input", "Invalid input -> foo\nType ? for a list", nil, StatusError},
		{"error in lower case", "error - port ethe 1/1/4 to 1/1/6 are not member of default vlan", nil, StatusError},
		{"warning then error", "Warning: x\nError: y", nil, StatusError},
		{"unknown text", "something happened", nil, StatusError},
		{"a note not allowed", note, nil, StatusError},
		{"notes allowed", "ip-route: 10000\n" + note, notes, StatusOK},
		{"notes and a warning, indented", "  ip-route: 10000\nWarning: Please revalidate these values.\n" + note, notes, StatusWarning},
		{"a note and an error", note + "\nError: too many", notes, StatusError},
		{"an error line that a note matches", "Error :UDP Port 67 is not programmed", []*regexp.Regexp{regexp.MustCompile(`^Error :UDP Port 67 is not programmed$`)}, StatusOK},
		{"an error line that no note matches", "Error: x", []*regexp.Regexp{regexp.MustCompile(`^Note`)}, StatusError},
		{"an error of another form", "ERROR: vlan 3001 not defined or active", nil, StatusError},
		{"a note and something else", note + "\nport 1/1/1 is in use", notes, StatusError},
	}
	for _, c := range cases {
		if got := testDialect.Classify(strings.Split(c.out, "\n"), c.notes); got != c.status {
			t.Errorf("%s: classify = %v; want %v", c.name, got, c.status)
		}
	}
}

func TestRejected(t *testing.T) {
	cases := []struct {
		out string
		msg string
		ok  bool
	}{
		{"Write startup-config done.", "", false},
		{"Disable page display mode", "", false},
		{"Invalid input -> show foo\nType ? for a list", "Invalid input -> show foo", true},
		{"  Error - not allowed", "Error - not allowed", true},
	}
	for _, c := range cases {
		msg, ok := testDialect.Rejected(strings.Split(c.out, "\n"))
		if msg != c.msg || ok != c.ok {
			t.Errorf("rejected(%q) = %q, %v; want %q, %v", c.out, msg, ok, c.msg, c.ok)
		}
	}
}

func TestModeMatches(t *testing.T) {
	cases := []struct {
		want, got Mode
		ok        bool
	}{
		{"config-vlan-5", "config-vlan-5", true},
		{"config-vlan-5", "config-vlan-50", false},
		{"config-if-e*-1/1/4", "config-if-e1000-1/1/4", true},
		{"config-if-e*-1/1/4", "config-if-e10000-1/1/4", true},
		{"config-if-e*-1/1/4", "config-if-e1000-1/1/5", false},
		{"config-if-e*-1/1/4", "config-if-e-1/1/4", false},
		{"config-port-security-e*-1/1/4", "config-port-security-e1000-1/1/4", true},
	}
	for _, c := range cases {
		if got := c.want.Matches(c.got); got != c.ok {
			t.Errorf("%q.Matches(%q) = %v; want %v", c.want, c.got, got, c.ok)
		}
	}
}
