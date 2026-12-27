package gateway

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/rsa"
	"encoding/pem"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"sync/atomic"
	"time"

	"golang.org/x/crypto/ssh"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/uubk/gnxi-kit/v2/cli/conf"
	"github.com/uubk/gnxi-kit/v2/cli/fake"
)

func TestParseTargets(t *testing.T) {
	const (
		reach = `"user": "admin", "host-key": "k"`
		a     = `{"name": "a", "switch": "192.0.2.1", "save": false, ` + reach + `}`
	)
	cases := []struct {
		name string
		file string
		// err is part of the error; empty for none.
		err string
	}{
		{"one switch", `{"gateway":{"target": [` + a + `]}}`, ""},
		{"defaults", `{"gateway":{"defaults": {"save": true, ` + reach + `}, "target": [{"name": "a", "switch": "192.0.2.1"}, {"name": "b", "switch": "192.0.2.2", "save": false}]}}`, ""},
		{"a file beside a switch, without the defaults of switches",
			`{"gateway":{"defaults": {"save": true, ` + reach + `}, "target": [{"name": "a", "switch": "192.0.2.1"}, {"name": "lab", "config": "lab.conf", "poll": "10s"}]}}`, ""},
		{"every kind of value", `{"gateway":{"target": [{"name": "a", "switch": "192.0.2.1:22", "save": true, "reload-guard": "10m", "state-max-macs": "100",
			"ssh-kex": "diffie-hellman-group14-sha1,diffie-hellman-group1-sha1", "ssh-ciphers": "aes128-ctr,aes256-ctr", "state": "interfaces=30s,lldp",
			"syslog-sender": "192.0.2.1", "record": "transcripts/a", ` + reach + `}]}}`,
			"-syslog-sender needs -syslog-listen"},

		{"not JSON", `targets:`, "JSON"},
		{"not an object", `[]`, "is not a JSON object"},
		{"two values", `{"gateway":{"target": [` + a + `]}} {}`, "text follows the object"},
		{"an unknown member of the file", `{"gateway":{"switches": []}}`, `unknown member "switches"`},
		{"no targets", `{"gateway":{"defaults": {}}}`, `"target", the list of the targets, is required`},
		{"an empty list", `{"gateway":{"target": []}}`, ""},
		{"targets by name", `{"gateway":{"target": {"a": {}}}}`, `"target" is a list of objects`},
		{"a member twice", `{"gateway":{"target": [{"name": "a", "switch": "192.0.2.1", "switch": "192.0.2.2", "save": false, ` + reach + `}]}}`, `target 1: the member "switch" stands twice`},
		{"the list twice", `{"gateway":{"target": [], "target": [` + a + `]}}`, `the member "target" stands twice`},
		{"an unknown member", `{"gateway":{"target": [{"name": "a", "switch": "192.0.2.1", "password": "secret"}]}}`, `target "a": "password" belongs in -secrets`},
		{"a flag of the process", `{"gateway":{"target": [{"name": "a", "switch": "192.0.2.1", "listen": ":9339"}]}}`, `target "a": unknown member "listen"`},
		{"the settings in a target", `{"gateway":{"target": [{"name": "a", "settings": "more"}]}}`, `unknown member "settings"`},
		{"the secrets in a target", `{"gateway":{"target": [{"name": "a", "secrets": "secret:other"}]}}`, `unknown member "secrets"`},
		{"no name", `{"gateway":{"target": [{"switch": "192.0.2.1", "save": false, ` + reach + `}]}}`, `target 1: "name" is required`},
		{"an empty name", `{"gateway":{"target": [{"name": "", "switch": "192.0.2.1", "save": false, ` + reach + `}]}}`, `"name" is empty`},
		{"a name of every target", `{"gateway":{"target": [{"name": "*", "switch": "192.0.2.1", "save": false, ` + reach + `}]}}`, `would read as every target`},
		{"a name with a blank", `{"gateway":{"target": [{"name": "a b", "switch": "192.0.2.1", "save": false, ` + reach + `}]}}`, `holds a blank`},
		{"a name twice", `{"gateway":{"target": [` + a + `, {"name": "a", "switch": "192.0.2.2", "save": false, ` + reach + `}]}}`, `target "a": the name is that of another target`},
		{"a switch twice", `{"gateway":{"target": [` + a + `, {"name": "b", "switch": "192.0.2.1", "save": false, ` + reach + `}]}}`, `target "b": the switch 192.0.2.1 is that of the target "a"`},
		{"a record directory twice", `{"gateway":{"defaults": {"save": false, ` + reach + `}, "target": [{"name": "a", "switch": "192.0.2.1", "record": "r"}, {"name": "b", "switch": "192.0.2.2", "record": "r"}]}}`,
			`the record directory r is that of the target "a"`},
		{"neither a switch nor a file", `{"gateway":{"target": [{"name": "a", "save": false}]}}`, `target "a": config or switch is required`},
		{"a switch and a file", `{"gateway":{"target": [{"name": "a", "switch": "192.0.2.1", "config": "c"}]}}`, "exclude each other"},
		{"save not stated", `{"gateway":{"target": [{"name": "a", "switch": "192.0.2.1", ` + reach + `}]}}`, `target "a": -save is required`},
		{"save stated for one switch only", `{"gateway":{"defaults": {` + reach + `}, "target": [` + a + `, {"name": "b", "switch": "192.0.2.2"}]}}`, `target "b": -save is required`},
		{"save that is no boolean", `{"gateway":{"target": [{"name": "a", "switch": "192.0.2.1", "save": "sometimes", ` + reach + `}]}}`, `target "a": "save": takes a boolean`},
		{"a duration as a number", `{"gateway":{"target": [{"name": "a", "switch": "192.0.2.1", "save": false, "reread": 300, ` + reach + `}]}}`, `"reread": takes a string`},
		{"a value that is an object", `{"gateway":{"target": [{"name": "a", "switch": "192.0.2.1", "save": false, "reread": {"seconds": 10}, ` + reach + `}]}}`, `"reread": takes a string`},
		{"a null", `{"gateway":{"target": [{"name": "a", "switch": "192.0.2.1", "save": null, ` + reach + `}]}}`, `"save": takes a boolean`},
		{"a list of numbers", `{"gateway":{"target": [{"name": "a", "switch": "192.0.2.1", "save": false, "ssh-kex": [1], ` + reach + `}]}}`, `"ssh-kex": takes a string`},
		{"no user", `{"gateway":{"target": [{"name": "a", "switch": "192.0.2.1", "save": false, "host-key": "k"}]}}`, `target "a": -switch needs -user`},
		{"a password file", `{"gateway":{"target": [{"name": "a", "switch": "192.0.2.1", "save": false, "password-file": "f", ` + reach + `}]}}`, `unknown member "password-file"`},
		{"no host key, which the first contact keeps", `{"gateway":{"target": [{"name": "a", "switch": "192.0.2.1", "save": false, "user": "u"}]}}`, ""},
		{"two host keys", `{"gateway":{"target": [{"name": "a", "switch": "192.0.2.1", "save": false, "user": "u", "host-key": "k", "known-hosts": "f"}]}}`, "-known-hosts and -host-key"},
		{"a guard that is no minute", `{"gateway":{"target": [{"name": "a", "switch": "192.0.2.1", "save": false, "reload-guard": "90s", ` + reach + `}]}}`, "-reload-guard must be whole minutes"},
		{"a state poll below a second", `{"gateway":{"target": [{"name": "a", "switch": "192.0.2.1", "save": false, "state-poll": "500ms", ` + reach + `}]}}`, "-state-poll must be at least 1s"},
		{"an area that is none", `{"gateway":{"target": [{"name": "a", "switch": "192.0.2.1", "save": false, "state": "weather", ` + reach + `}]}}`, `"state": invalid value "weather": "weather" is no area of state`},
		{"a flag of a switch for a file", `{"gateway":{"target": [{"name": "lab", "config": "lab.conf", "save": false}]}}`, `target "lab": -save is for a switch`},
		{"a name in the defaults", `{"gateway":{"defaults": {"name": "a"}, "target": [` + a + `]}}`, `"defaults": "name" is stated for each target`},
		{"a switch in the defaults", `{"gateway":{"defaults": {"switch": "192.0.2.1"}, "target": [` + a + `]}}`, `"defaults": "switch" is stated for each target`},
		{"an unknown default", `{"gateway":{"defaults": {"usr": "admin"}, "target": [` + a + `]}}`, `"defaults": unknown member "usr"`},
		{"a default that every target replaces", `{"gateway":{"defaults": {"reread": "often"}, "target": [{"name": "a", "switch": "192.0.2.1", "save": false, "reread": "1m", ` + reach + `}]}}`, `"defaults": "reread": invalid value "often": parse error`},
		{"defaults that are a list", `{"gateway":{"defaults": [], "target": [` + a + `]}}`, `"defaults": is not a JSON object`},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			doc, err := readDoc([]byte(c.file))
			if err == nil {
				doc.passwords = passwords{"password.a": "pw", "password.b": "pw"}
				_, err = doc.options(Options{Kind: testKind})
			}
			if c.err == "" && err != nil || c.err != "" && (err == nil || !strings.Contains(err.Error(), c.err)) {
				t.Errorf("parseTargets: %v; want %q", err, c.err)
			}
		})
	}
}

// A target is its own members over the defaults, and what neither states
// is as the flags default.
func TestTargetsFile(t *testing.T) {
	settings := t.TempDir()
	file := filepath.Join(settings, gatewayKey)
	secrets := t.TempDir()
	const pemKey = "-----BEGIN OPENSSH PRIVATE KEY-----\nkey\n-----END OPENSSH PRIVATE KEY-----"
	writeSecret(t, secrets, "private-key.sw-a1", pemKey+"\n")
	writeSecret(t, secrets, "password.sw-a2", "pw2")
	text := `{"gateway":{
  "defaults": {
    "user": "gnmi", "known-hosts": "/etc/test-gnmi/known_hosts",
    "ssh-kex": "diffie-hellman-group14-sha1", "save": false, "reload-guard": "10m", "state": "interfaces=30s,lldp", "state-poll": "45s"
  },
  "target": [
    {"name": "sw-a1", "switch": "192.0.2.11"},
    {"name": "sw-a2", "switch": "192.0.2.12:2222", "save": true, "state": "none", "syslog-sender": "192.0.2.12,2001:db8::12",
     "record": "/var/lib/test-gnmi/sw-a2"},
    {"name": "lab", "config": "/srv/lab.conf"}
  ]
}}`
	if err := os.WriteFile(file, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	o, err := ParseFlags(t.Context(), testKind, []string{"-settings", settings, "-secrets", secrets, "-syslog-listen", ":514", "-metrics-listen", ":9100"}, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	if len(o.Targets) != 3 {
		t.Fatalf("%d targets", len(o.Targets))
	}
	a1, a2, lab := o.Targets[0], o.Targets[1], o.Targets[2]
	if a1.Name != "sw-a1" || a1.Reach.Target.Addr != "192.0.2.11" || a1.Reach.Target.User != "gnmi" || a1.Save ||
		a1.Reach.Target.PrivateKey != "private-key.sw-a1" || a1.Reach.Target.Password != "" || a1.Guard != 10*time.Minute ||
		a1.State.String() != "interfaces=30s,lldp" || a1.StatePoll != 45*time.Second || a1.Reread != 5*time.Minute || strings.Join(a1.Reach.KeyExchanges, " ") != "diffie-hellman-group14-sha1" {
		t.Errorf("sw-a1: %+v", a1)
	}
	if a2.Name != "sw-a2" || !a2.Save || a2.Guard != 10*time.Minute || a2.State.String() != "none" ||
		a2.Reach.Target.Password != "password.sw-a2" || strings.Join(a2.SyslogSenders, " ") != "192.0.2.12 2001:db8::12" || a2.Record != "/var/lib/test-gnmi/sw-a2" {
		t.Errorf("sw-a2: %+v", a2)
	}
	if lab.Name != "lab" || lab.Config != "/srv/lab.conf" || lab.Poll != 2*time.Second || lab.Reach.Target.User != "" {
		t.Errorf("lab: %+v", lab)
	}

	// The key reads back redacted, keeps its value where a Set restates it
	// so, and spans lines where a password does not.
	tree, err := o.doc.tree()
	if err != nil {
		t.Fatal(err)
	}
	if e := tree[ownTarget].([]conf.Tree)[0]; e[memberPrivateKey] != redacted || e["password"] != nil {
		t.Errorf("sw-a1 in the gateway model: %v", e)
	}
	if doc, err := wantedDoc(testKind, o.doc, tree); err != nil || doc.passwords["private-key.sw-a1"] != pemKey {
		t.Errorf("a Set that restates the key redacted: %v, %q", err, doc.passwords)
	}
	for _, c := range []struct {
		member, value, err string
	}{
		{memberPrivateKey, "new\nkey\n", ""},
		{"password", "new\npassword", "password.sw-a1 must fit on one line"},
	} {
		entries := slices.Clone(tree[ownTarget].([]conf.Tree))
		entries[0] = maps.Clone(entries[0])
		entries[0][c.member] = c.value
		doc, err := wantedDoc(testKind, o.doc, conf.Tree{keyDefaults: tree[keyDefaults], ownTarget: entries})
		switch {
		case c.err == "" && (err != nil || doc.passwords["private-key.sw-a1"] != "new\nkey"):
			t.Errorf("a Set of the %s %q: %v, %q", c.member, c.value, err, doc.passwords)
		case c.err != "" && (err == nil || !strings.Contains(err.Error(), c.err)):
			t.Errorf("a Set of the %s %q: %v; want %q", c.member, c.value, err, c.err)
		}
	}
	if yang := conf.DataYANG(testKind.OwnModule(), testKind.OwnGrammar()); !strings.Contains(yang, "leaf private-key {") {
		t.Errorf("the gateway model has no leaf private-key:\n%s", yang)
	}

	for _, c := range []struct{ args, err string }{
		{"-switch 192.0.2.1", "flag provided but not defined: -switch"},
		{"-save=false", "flag provided but not defined: -save"},
		{"-name gw", "flag provided but not defined: -name"},
		{"-config c", "flag provided but not defined: -config"},
		{"-syslog-sender 192.0.2.1", "flag provided but not defined: -syslog-sender"},
	} {
		if _, err := ParseFlags(t.Context(), testKind, strings.Fields(c.args), io.Discard); err == nil || !strings.Contains(err.Error(), c.err) {
			t.Errorf("ParseFlags(t.Context(), testKind, %q) = %v; want %q", c.args, err, c.err)
		}
	}
	// A sender of syslog messages needs the listener of the process.
	if _, err := ParseFlags(t.Context(), testKind, []string{"-settings", settings, "-secrets", secrets}, io.Discard); err == nil || !strings.Contains(err.Error(), `target "sw-a2": -syslog-sender needs -syslog-listen`) {
		t.Errorf("parseFlags without -syslog-listen: %v", err)
	}
	const key = "password.sw-a2"
	if err := os.Remove(filepath.Join(secrets, key)); err != nil {
		t.Fatal(err)
	}
	writeSecret(t, secrets, "password", "unused")
	if _, err := ParseFlags(t.Context(), testKind, []string{"-settings", settings, "-secrets", secrets, "-syslog-listen", ":514"}, io.Discard); err == nil ||
		!strings.Contains(err.Error(), key+" or private-key.sw-a2 in -secrets") {
		t.Fatalf("without %s: %v", key, err)
	}
}

func writeSecret(t *testing.T, dir, name, value string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte(value), 0o600); err != nil {
		t.Fatal(err)
	}
}

// A Set that changes a private key logs in with that key alone before the
// gateway keeps it: a key the switch refuses fails the Set, though the
// switch would take the password, and the login keeps no host key.
func TestProveKeys(t *testing.T) {
	newKey := func() *rsa.PrivateKey {
		private, err := rsa.GenerateKey(rand.Reader, 2048)
		if err != nil {
			t.Fatal(err)
		}
		return private
	}
	pemOf := func(k *rsa.PrivateKey) string {
		block, err := ssh.MarshalPrivateKey(k, "")
		if err != nil {
			t.Fatal(err)
		}
		return string(pem.EncodeToMemory(block))
	}
	taken, refused := newKey(), newKey()
	takenKey, err := ssh.NewPublicKey(&taken.PublicKey)
	if err != nil {
		t.Fatal(err)
	}
	var logins atomic.Int32
	srv, err := fake.Listen(fake.Options{
		Login: func(string, string) error { logins.Add(1); return nil },
		PublicKey: func(user string, key ssh.PublicKey) error {
			if user == "u" && bytes.Equal(key.Marshal(), takenKey.Marshal()) {
				return nil
			}
			return fake.ErrBadLogin
		},
		Shell: func(io.ReadWriteCloser) error { return nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()
	kept := &keepCount{}
	options := func(key *rsa.PrivateKey) Options {
		o := Options{Name: "sw", Kind: testKind}
		o.Reach.Target.Addr, o.Reach.Target.User = srv.Addr(), "u"
		o.Reach.Target.Password, o.Reach.Target.PrivateKey = "password.sw", "private-key.sw"
		o.Reach.Secrets = passwordStore{values: passwords{"password.sw": "pw", "private-key.sw": pemOf(key)}}
		o.Reach.FirstUse = kept
		o.Reach.CommandTimeout = time.Second
		return o
	}
	changed := map[string][]byte{"private-key.sw": nil}
	if err := proveKeys(t.Context(), []Options{options(taken)}, changed); err != nil {
		t.Errorf("a key the switch takes: %v", err)
	}
	err = proveKeys(t.Context(), []Options{options(refused)}, changed)
	if status.Code(err) != codes.FailedPrecondition || !strings.Contains(err.Error(), `target "sw"`) {
		t.Errorf("a key the switch refuses: %v; want FailedPrecondition", err)
	}
	if err := proveKeys(t.Context(), []Options{options(refused)}, map[string][]byte{"password.sw": nil}); err != nil {
		t.Errorf("a Set that keeps the key: %v", err)
	}
	if logins.Load() != 0 || kept.n != 0 {
		t.Errorf("the proof logged in by password %d times and kept %d host keys", logins.Load(), kept.n)
	}
}

type keepCount struct{ n int }

func (*keepCount) Kept(context.Context) (ssh.PublicKey, error) { return nil, nil }
func (k *keepCount) Keep(context.Context, ssh.PublicKey) error { k.n++; return nil }
