package store_test

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/uubk/gnxi-kit/v2/store"
)

// A file named by a link is written where the link points, and the link
// stays.
func TestDirSaveThroughLink(t *testing.T) {
	dir := t.TempDir()
	target, link := filepath.Join(dir, "real.json"), filepath.Join(dir, "link.json")
	if err := os.WriteFile(target, []byte(`{"a":1}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	s := store.Dir(dir)
	if err := store.SaveJSON(t.Context(), s, "link.json", map[string]int{"a": 2}); err != nil {
		t.Fatal(err)
	}
	if info, err := os.Lstat(link); err != nil || info.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("the link became %v, %v", info.Mode(), err)
	}
	var got map[string]int
	if ok, err := store.LoadJSON(t.Context(), s, "real.json", &got); !ok || err != nil || got["a"] != 2 {
		t.Errorf("the file linked to holds %v, %t %v", got, ok, err)
	}
}

// A new file is its owner's alone; a file replaced keeps its mode.
func TestDirMode(t *testing.T) {
	dir := t.TempDir()
	s, err := store.Open(filepath.Join(dir, "sub"), true)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Load(t.Context(), "x"); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("Load of a missing value: %v; want fs.ErrNotExist", err)
	}
	if err := s.Save(t.Context(), map[string][]byte{"x": []byte("1")}); err != nil {
		t.Fatal(err)
	}
	if shared, err := s.Shared(t.Context(), "x"); shared || err != nil {
		t.Errorf("a new file is shared: %t %v", shared, err)
	}
	path := filepath.Join(dir, "sub", "x")
	if err := os.Chmod(path, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := s.Save(t.Context(), map[string][]byte{"x": []byte("2")}); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil || info.Mode().Perm() != 0o644 {
		t.Errorf("the mode of the file replaced is %v, %v; want 0644", info.Mode().Perm(), err)
	}
	if shared, err := s.Shared(t.Context(), "x"); !shared || err != nil {
		t.Errorf("a file of mode 0644 is not shared: %t %v", shared, err)
	}
}

func TestOpenLocation(t *testing.T) {
	for _, c := range []struct {
		location string
		secrets  bool
		err      string
	}{
		{"configmap:gw", true, "name a Secret"},
		{"configmap:", false, "names no object"},
		{"secret:ns/a/b", true, "names no object"},
		{"secret:gw", true, "no Kubernetes pod"},
		{"", false, "no directory"},
	} {
		t.Setenv("KUBERNETES_SERVICE_HOST", "")
		_, err := store.Open(c.location, c.secrets)
		if err == nil || !strings.Contains(err.Error(), c.err) {
			t.Errorf("Open(%q, %t) = %v; want %q", c.location, c.secrets, err, c.err)
		}
	}
	v, err := store.OpenFile("/etc/gw/targets.json", "targets.json", false)
	if err != nil || v != (store.Value{Store: store.Dir("/etc/gw"), Name: "targets.json"}) {
		t.Errorf("OpenFile of a file = %v %v", v, err)
	}
	if _, err := store.OpenTLS("configmap:gw"); err == nil || !strings.Contains(err.Error(), "name a Secret") {
		t.Errorf("OpenTLS with the key in a ConfigMap: %v", err)
	}
}

func TestOpenExisting(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "missing")
	if _, err := store.OpenExisting(dir, false); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("OpenExisting: %v; want fs.ErrNotExist", err)
	}
	if _, err := store.OpenExistingTLS(dir); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("OpenExistingTLS: %v; want fs.ErrNotExist", err)
	}
	if _, err := os.Stat(dir); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("stat after opening missing directory: %v", err)
	}
	if _, err := store.OpenTLS(dir); err != nil {
		t.Fatal(err)
	}
	if _, err := store.OpenExisting(dir, true); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(dir, "file")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := store.OpenExisting(file, false); err == nil || !strings.Contains(err.Error(), file) || strings.Contains(err.Error(), "mkdir") {
		t.Errorf("OpenExisting of a file: %v", err)
	}
	if _, err := store.OpenExistingTLS("configmap:gw"); err == nil || !strings.Contains(err.Error(), "name a Secret") {
		t.Errorf("OpenExistingTLS of a ConfigMap: %v", err)
	}
}

func TestTLSMissingPair(t *testing.T) {
	for _, tc := range []struct {
		present, missing string
	}{
		{"tls.crt", "tls.key"},
		{"tls.key", "tls.crt"},
		{"", "tls.crt and tls.key"},
	} {
		dir := t.TempDir()
		loc, err := store.OpenExistingTLS(dir)
		if err != nil {
			t.Fatal(err)
		}
		if tc.present != "" {
			if err := os.WriteFile(filepath.Join(dir, tc.present), []byte("pem"), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		if _, _, err := loc.LoadPair(t.Context()); !errors.Is(err, fs.ErrNotExist) || !strings.Contains(err.Error(), "missing "+tc.missing) {
			t.Errorf("LoadPair missing %s: %v", tc.missing, err)
		}
		cert, key, _, err := loc.Load(t.Context())
		if tc.present == "" {
			if err != nil || cert != nil || key != nil {
				t.Errorf("Load without a pair: %q %q %v", cert, key, err)
			}
		} else if err == nil || !strings.Contains(err.Error(), "missing "+tc.missing) {
			t.Errorf("Load missing %s: %v", tc.missing, err)
		}
	}
}

func TestTLSLoadPairIgnoresClientCA(t *testing.T) {
	dir := t.TempDir()
	loc, err := store.OpenExistingTLS(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := loc.Save(t.Context(), []byte("cert"), []byte("key"), nil); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(dir, store.CAKey), 0o700); err != nil {
		t.Fatal(err)
	}
	if cert, key, err := loc.LoadPair(t.Context()); err != nil || string(cert) != "cert" || string(key) != "key" {
		t.Errorf("LoadPair: %q %q %v", cert, key, err)
	}
	if _, _, _, err := loc.Load(t.Context()); err == nil || !strings.Contains(err.Error(), store.CAKey) {
		t.Errorf("Load with unreadable client CAs: %v", err)
	}
}

// Files are written whole: a Save of several leaves each old or new, and a
// failed one none of them new.
func TestDirSaveSeveral(t *testing.T) {
	dir := t.TempDir()
	tls, err := store.OpenTLS(dir)
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	if err := tls.Save(ctx, []byte("cert"), []byte("key"), []byte("ca")); err != nil {
		t.Fatal(err)
	}
	if err := tls.Save(ctx, []byte("cert 2"), []byte("key 2"), nil); err != nil {
		t.Fatal(err)
	}
	s := store.Dir(dir)
	if err := s.Save(ctx, map[string][]byte{"gone": []byte("x")}); err != nil {
		t.Fatal(err)
	}
	if err := s.Save(ctx, map[string][]byte{"gone": nil, "never": nil}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Load(ctx, "gone"); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("Load of a file removed: %v", err)
	}
	for v, want := range map[store.Value]string{tls.Cert: "cert 2", tls.Key: "key 2", tls.ClientCA: "ca"} {
		if got, err := v.Load(ctx); err != nil || string(got) != want {
			t.Errorf("%s holds %q, %v; want %q", v.Name, got, err, want)
		}
	}
	// A name in a missing directory fails the Save before a file changes.
	err = s.Save(ctx, map[string][]byte{store.TLSCertKey: []byte("cert 3"), "missing/key": []byte("key 3")})
	if err == nil {
		t.Fatal("a Save into a missing directory succeeded")
	}
	if got, _ := s.Load(ctx, store.TLSCertKey); string(got) != "cert 2" {
		t.Errorf("a failed Save left %s %q", store.TLSCertKey, got)
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 3 {
		t.Errorf("a failed Save left %d files", len(entries))
	}
	// A certificate without its key is refused.
	if err := os.Remove(filepath.Join(dir, store.TLSKeyKey)); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := tls.Load(ctx); err == nil || !strings.Contains(err.Error(), "go together") {
		t.Errorf("Load of a certificate without its key: %v", err)
	}
}

func TestSecret(t *testing.T) {
	s := store.Dir(t.TempDir())
	ctx := t.Context()
	if err := s.Save(ctx, map[string][]byte{"crlf": []byte("k\r\n"), "lines": []byte("a\nb\n"), "empty": []byte("\n")}); err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name, want string
		ok         bool
	}{
		{"crlf", "k", true},
		{"lines", "a\nb", true},
		{"empty", "", false},
		{"none", "", false},
	}
	for _, c := range cases {
		v, err := store.Secret(ctx, s, c.name)
		if v != c.want || (err == nil) != c.ok {
			t.Errorf("Secret(%s) = %q, %v", c.name, v, err)
		}
	}
}
