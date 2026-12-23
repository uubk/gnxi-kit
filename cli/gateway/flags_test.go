package gateway

import (
	"flag"
	"io"
	"strings"
	"testing"
)

func TestProcessFlags(t *testing.T) {
	var got []string
	newFlagSet(&Options{Kind: testKind}, io.Discard).VisitAll(func(f *flag.Flag) { got = append(got, f.Name) })
	want := "client-cert-role listen metrics-listen require-client-cert secrets settings syslog-listen tls tls-san"
	if strings.Join(got, " ") != want {
		t.Errorf("process flags: %v", got)
	}
	if _, err := ParseFlags(t.Context(), testKind, nil, io.Discard); err == nil || !strings.Contains(err.Error(), "-settings is required") {
		t.Errorf("missing settings: %v", err)
	}
	settings := t.TempDir()
	writeSecret(t, settings, gatewayKey, `{"gateway":{"target":[{"name":"lab","config":"lab.conf"}]}}`)
	if _, err := ParseFlags(t.Context(), testKind, []string{"-settings", settings}, io.Discard); err == nil || !strings.Contains(err.Error(), "-secrets is required") {
		t.Errorf("missing secrets: %v", err)
	}
}

func TestParseStateFlags(t *testing.T) {
	const sw = "-switch 192.0.2.1 -user admin -password-secret pw -host-key k -save=false "
	const all = "interfaces,lldp,mac"
	cases := []struct {
		args string
		// areas is the value of -state as parsed, err part of the error.
		areas, err string
	}{
		{sw, all, ""},
		{sw + "-state all", all, ""},
		{sw + "-state none", "none", ""},
		{sw + "-state interfaces=30s,lldp -state-timeout 20s -state-max-macs 100", "interfaces=30s,lldp", ""},
		{sw + "-state mac=5m,lldp -state-max-macs 0", "mac=5m0s,lldp", ""},
		{sw + "-state interfaces,qos", "", "no area of state"},
		{sw + "-state lldp,lldp", "", "named twice"},
		{sw + "-state lldp=10ms", "", "at least 1s"},
		{sw + "-state lldp=soon", "", "not a duration"},
		{sw + "-state-timeout 0s", "", "-state-timeout must be positive"},
		{sw + "-state-max-macs -1", "", "-state-max-macs takes a number of entries"},
		{"-config c", "none", ""},
		{"-config c -state lldp", "", "-state is for a switch"},
	}
	for _, c := range cases {
		o := Options{Kind: testKind}
		fs := targetFlags(&o)
		err := fs.Parse(strings.Fields(c.args))
		if err == nil {
			set := map[string]bool{}
			fs.Visit(func(f *flag.Flag) { set[f.Name] = true })
			err = checkTarget(&o, set)
		}
		if c.err == "" && err != nil || c.err != "" && (err == nil || !strings.Contains(err.Error(), c.err)) {
			t.Errorf("the flags %q = %v; want %q", c.args, err, c.err)
		}
		if c.err == "" && o.State.String() != c.areas {
			t.Errorf("the flags %q: areas %s; want %s", c.args, o.State.String(), c.areas)
		}
	}
}
