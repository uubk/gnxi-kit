package reach

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/pem"
	"flag"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/uubk/gnxi-kit/v2/cli/fake"
	"github.com/uubk/gnxi-kit/v2/cli/session"
	"github.com/uubk/gnxi-kit/v2/store"
	"golang.org/x/crypto/ssh"
)

func newKey(t *testing.T) ssh.PublicKey {
	t.Helper()
	pub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	key, err := ssh.NewPublicKey(pub)
	if err != nil {
		t.Fatal(err)
	}
	return key
}

func authorizedKey(k ssh.PublicKey) string {
	return strings.TrimSpace(string(ssh.MarshalAuthorizedKey(k)))
}

func TestHostKey(t *testing.T) {
	a, b := newKey(t), newKey(t)
	knownHosts := filepath.Join(t.TempDir(), "known_hosts")
	if err := os.WriteFile(knownHosts, []byte("192.0.2.1 "+authorizedKey(a)+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name string
		h    Hop
		key  ssh.PublicKey
		ok   bool
	}{
		{"pinned", Hop{HostKey: authorizedKey(a)}, a, true},
		{"pinned, another key", Hop{HostKey: authorizedKey(a)}, b, false},
		{"known hosts", Hop{KnownHosts: knownHosts}, a, true},
		{"known hosts, another key", Hop{KnownHosts: knownHosts}, b, false},
	}
	addr := &net.TCPAddr{IP: net.ParseIP("192.0.2.1"), Port: 22}
	for _, c := range cases {
		check, err := hostKey(c.h)
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		if err := check("192.0.2.1:22", addr, c.key); (err == nil) != c.ok {
			t.Errorf("%s: %v", c.name, err)
		}
	}
	if _, err := hostKey(Hop{HostKey: "ssh-ed25519 nonsense"}); err == nil {
		t.Error("a bad pinned key is taken")
	}
}

// kept is a FirstUse in memory.
type kept struct{ key ssh.PublicKey }

func (k *kept) Kept(context.Context) (ssh.PublicKey, error)     { return k.key, nil }
func (k *kept) Keep(_ context.Context, key ssh.PublicKey) error { k.key = key; return nil }

// The key a switch presents first is kept and checked from then on, also
// by a dialer made after it was kept.
func TestFirstUse(t *testing.T) {
	a, b := newKey(t), newKey(t)
	addr := &net.TCPAddr{IP: net.ParseIP("192.0.2.1"), Port: 22}
	k := &kept{}
	check, err := firstUse(t.Context(), k)
	if err != nil {
		t.Fatal(err)
	}
	if err := check("192.0.2.1:22", addr, a); err != nil {
		t.Fatalf("the first key: %v", err)
	}
	if k.key == nil || authorizedKey(k.key) != authorizedKey(a) {
		t.Fatalf("kept %v; want the first key", k.key)
	}
	for _, c := range []struct {
		name string
		key  ssh.PublicKey
		ok   bool
	}{{"the first key again", a, true}, {"another key", b, false}} {
		if err := check("192.0.2.1:22", addr, c.key); (err == nil) != c.ok {
			t.Errorf("%s: %v", c.name, err)
		}
	}
	later, err := firstUse(t.Context(), k)
	if err != nil {
		t.Fatal(err)
	}
	if err := later("192.0.2.1:22", addr, b); err == nil {
		t.Error("a later dialer takes another key than the one kept")
	}
	if authorizedKey(k.key) != authorizedKey(a) {
		t.Error("another key replaced the one kept")
	}
}

func TestCheck(t *testing.T) {
	const sw = "-switch 192.0.2.1 -user admin -password-secret pw -host-key k "
	cases := []struct {
		args string
		// err is part of the error; empty for none.
		err string
	}{
		{sw, ""},
		{sw + "-enable-password-secret e -command-timeout 10s -ssh-ciphers aes128-ctr,aes256-ctr", ""},
		{"-switch s -password-secret pw -host-key k", "needs -user"},
		{"-switch s -user u -host-key k -private-key-secret key", ""},
		{"-switch s -user u -host-key k", "needs -password-secret or -private-key-secret"},
		{"-switch s -user u -password-secret pw", "-known-hosts and -host-key"},
		{sw + "-command-timeout 0s", "-command-timeout must be positive"},
	}
	for _, c := range cases {
		var f Flags
		fs := flag.NewFlagSet("test", flag.ContinueOnError)
		fs.SetOutput(io.Discard)
		f.Register(fs, "the switch")
		if err := fs.Parse(strings.Fields(c.args)); err != nil {
			t.Fatal(err)
		}
		set := map[string]bool{}
		fs.Visit(func(fl *flag.Flag) { set[fl.Name] = true })
		err := f.Check(set)
		if c.err == "" && err != nil || c.err != "" && (err == nil || !strings.Contains(err.Error(), c.err)) {
			t.Errorf("Check(%q) = %v; want %q", c.args, err, c.err)
		}
	}
	// A switch with a FirstUse may name no host key, but not two.
	for _, c := range []struct {
		h   Hop
		err string
	}{
		{Hop{Addr: "s", User: "u", Password: "pw"}, ""},
		{Hop{Addr: "s", User: "u", Password: "pw", HostKey: "k", KnownHosts: "f"}, "-known-hosts and -host-key"},
	} {
		f := Flags{Target: c.h, CommandTimeout: time.Second, FirstUse: &kept{}}
		if err := f.Check(map[string]bool{}); c.err == "" && err != nil || c.err != "" && (err == nil || !strings.Contains(err.Error(), c.err)) {
			t.Errorf("Check(%+v) with FirstUse = %v; want %q", c.h, err, c.err)
		}
	}
}

// The passwords are those the secrets of -secrets hold by the names the
// flags give, without their last line break.
func TestResolve(t *testing.T) {
	dir := t.TempDir()
	for name, value := range map[string]string{"sw": "pw-sw\n", "enable": "en\r\n"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(value), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	key := authorizedKey(newKey(t))
	var f Flags
	fs := flag.NewFlagSet("test", flag.ContinueOnError)
	f.Register(fs, "the switch")
	f.RegisterSecrets(fs)
	if err := fs.Parse([]string{"-secrets", dir, "-switch", "192.0.2.1", "-user", "u", "-password-secret", "sw", "-host-key", key,
		"-enable-password-secret", "enable", "-command-timeout", "7ns"}); err != nil {
		t.Fatal(err)
	}
	dialect := &session.Dialect{}
	target, opts, err := f.Resolve(t.Context(), dialect)
	if err != nil {
		t.Fatal(err)
	}
	if target.Addr != "192.0.2.1:22" || opts.EnablePassword != "en" || opts.Timeout != 7 {
		t.Errorf("target %+v, options %+v", target, opts)
	}
	f.EnablePassword = "missing"
	if _, _, err := f.Resolve(t.Context(), dialect); err == nil || !strings.Contains(err.Error(), "enable password") || !strings.Contains(err.Error(), "missing") {
		t.Errorf("Resolve: %v; want an error about the enable password", err)
	}
	f.Secrets = nil
	if _, _, err := f.Resolve(t.Context(), dialect); err == nil || !strings.Contains(err.Error(), "no secrets") {
		t.Errorf("Resolve without secrets: %v", err)
	}
}

// A user logs in with the private key of -private-key-secret, in OpenSSH or
// PKCS#1 PEM, offered before the password; the serial console takes none.
func TestPrivateKey(t *testing.T) {
	_, edKey, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	openSSH, err := ssh.MarshalPrivateKey(edKey, "")
	if err != nil {
		t.Fatal(err)
	}
	rsaKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	pkcs1 := &pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(rsaKey)}
	keys := map[string][]byte{"ed25519": pem.EncodeToMemory(openSSH), "rsa": pem.EncodeToMemory(pkcs1)}
	var passwords atomic.Int32
	srv, err := fake.Listen(fake.Options{
		Login: func(_, _ string) error {
			passwords.Add(1)
			return fake.ErrBadLogin
		},
		PublicKey: func(user string, key ssh.PublicKey) error {
			for _, text := range keys {
				signer, err := ssh.ParsePrivateKey(text)
				if err != nil {
					return err
				}
				if user == "u" && bytes.Equal(key.Marshal(), signer.PublicKey().Marshal()) {
					return nil
				}
			}
			return fake.ErrBadLogin
		},
		Shell: func(io.ReadWriteCloser) error { return nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()
	_, otherKey, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	other, err := ssh.MarshalPrivateKey(otherKey, "")
	if err != nil {
		t.Fatal(err)
	}
	const garbage = "-----BEGIN OPENSSH PRIVATE KEY-----\nnot-a-key-at-all\n-----END OPENSSH PRIVATE KEY-----\n"
	dir := t.TempDir()
	for name, value := range map[string][]byte{"rsa": keys["rsa"], "ed25519": keys["ed25519"], "other": pem.EncodeToMemory(other), "pw": []byte("wrong"), "bad": []byte(garbage)} {
		if err := os.WriteFile(filepath.Join(dir, name), value, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	secrets := store.Dir(dir)
	for _, c := range []struct {
		name, key, password string
		ok                  bool
	}{
		{"an RSA key", "rsa", "", true},
		{"an Ed25519 key", "ed25519", "", true},
		{"a key before a password", "ed25519", "pw", true},
		{"a key the switch refuses", "other", "", false},
	} {
		f := Flags{Target: Hop{Addr: srv.Addr(), User: "u", PrivateKey: c.key, Password: c.password, HostKey: authorizedKey(srv.HostKey())},
			Secrets: secrets, CommandTimeout: time.Second}
		if err := f.Check(map[string]bool{}); err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		target, _, err := f.Resolve(t.Context(), &session.Dialect{})
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		conn, err := session.DialSSH(t.Context(), target)
		if err == nil {
			conn.Close()
		}
		if (err == nil) != c.ok {
			t.Errorf("%s: login %v; want it to succeed %v", c.name, err, c.ok)
		}
	}
	if n := passwords.Load(); n > 0 {
		t.Errorf("%d passwords offered; want the key first, which the switch takes", n)
	}

	f := Flags{Target: Hop{Addr: srv.Addr(), User: "u", PrivateKey: "bad", HostKey: authorizedKey(srv.HostKey())},
		Secrets: secrets, CommandTimeout: time.Second}
	_, _, err = f.Resolve(t.Context(), &session.Dialect{})
	if err == nil || !strings.Contains(err.Error(), "the secret bad") || strings.Contains(err.Error(), "not-a-key") {
		t.Errorf("Resolve with a bad key: %v; want an error naming the secret and not its text", err)
	}

	set := map[string]bool{"private-key-secret": true}
	if err := (&Flags{Serial: "/dev/ttyUSB0", Baud: session.DefaultBaud, CommandTimeout: time.Second}).Check(set); err == nil || !strings.Contains(err.Error(), "-private-key-secret is for -switch") {
		t.Errorf("Check of a console with a key: %v", err)
	}
}
