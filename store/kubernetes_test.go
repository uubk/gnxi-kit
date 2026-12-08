package store

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

// apiServer is the part of a Kubernetes API server a store uses: objects
// with data, read, merge-patched and created.
type apiServer struct {
	t     *testing.T
	token string
	mu    sync.Mutex
	// changes counts the requests that change an object.
	changes int
	// objects holds the data of each object by its path.
	objects map[string]map[string]string
	// types holds the type each object was created with.
	types map[string]string
}

func (a *apiServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if r.Header.Get("Authorization") != "Bearer "+a.token {
		http.Error(w, `{"message":"unauthorized"}`, http.StatusUnauthorized)
		return
	}
	var body struct {
		Metadata struct{ Name string }
		Type     string
		Data     map[string]*string
	}
	if r.Body != nil {
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &body)
	}
	data, ok := a.objects[r.URL.Path]
	if r.Method != http.MethodGet {
		a.changes++
	}
	switch r.Method {
	case http.MethodGet, http.MethodPatch:
		if !ok {
			http.Error(w, `{"message":"not found"}`, http.StatusNotFound)
			return
		}
		if r.Method == http.MethodPatch {
			if r.Header.Get("Content-Type") != "application/merge-patch+json" {
				a.t.Errorf("PATCH with %q", r.Header.Get("Content-Type"))
			}
			// A merge patch removes a key given as null.
			for k, v := range body.Data {
				if v == nil {
					delete(data, k)
				} else {
					data[k] = *v
				}
			}
		}
	case http.MethodPost:
		path := r.URL.Path + "/" + body.Metadata.Name
		if _, ok := a.objects[path]; ok {
			http.Error(w, `{"message":"exists"}`, http.StatusConflict)
			return
		}
		data = map[string]string{}
		for k, v := range body.Data {
			data[k] = *v
		}
		a.objects[path] = data
		a.types[path] = body.Type
	}
	_ = json.NewEncoder(w).Encode(map[string]any{"data": data})
}

func testCluster(t *testing.T, r resource) (*kubernetes, *apiServer) {
	t.Helper()
	api := &apiServer{t: t, token: "tok", objects: map[string]map[string]string{}, types: map[string]string{}}
	srv := httptest.NewTLSServer(api)
	t.Cleanup(srv.Close)
	tokenFile := filepath.Join(t.TempDir(), "token")
	if err := os.WriteFile(tokenFile, []byte("tok\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return &kubernetes{resource: r, api: srv.URL, client: srv.Client(), tokenFile: tokenFile, namespace: "ns", name: "gw"}, api
}

// A Save creates the object, a later one keeps the other keys, and a
// Secret holds its values in base64 as the API server takes them.
func TestKubernetes(t *testing.T) {
	for _, r := range []resource{configMaps, secretObjects} {
		t.Run(r.kind, func(t *testing.T) {
			k, api := testCluster(t, r)
			ctx := t.Context()
			if _, err := k.Load(ctx, "a.json"); !errors.Is(err, fs.ErrNotExist) {
				t.Errorf("Load without the object: %v; want fs.ErrNotExist", err)
			}
			if err := k.Save(ctx, map[string][]byte{"a.json": []byte("1\n")}); err != nil {
				t.Fatal(err)
			}
			if _, err := k.Load(ctx, "b.json"); !errors.Is(err, fs.ErrNotExist) {
				t.Errorf("Load of a missing key: %v; want fs.ErrNotExist", err)
			}
			if err := k.Save(ctx, map[string][]byte{"b.json": []byte("2\n"), "c.json": []byte("3\n")}); err != nil {
				t.Fatal(err)
			}
			if err := k.Save(ctx, map[string][]byte{"c.json": nil}); err != nil {
				t.Fatal(err)
			}
			if _, err := k.Load(ctx, "c.json"); !errors.Is(err, fs.ErrNotExist) {
				t.Errorf("Load of a key removed: %v; want fs.ErrNotExist", err)
			}
			for name, want := range map[string]string{"a.json": "1\n", "b.json": "2\n"} {
				if got, err := k.Load(ctx, name); err != nil || string(got) != want {
					t.Errorf("Load(%s) = %q, %v; want %q", name, got, err, want)
				}
			}
			stored := api.objects["/api/v1/namespaces/ns/"+r.plural+"/gw"]["a.json"]
			if r == secretObjects && stored != base64.StdEncoding.EncodeToString([]byte("1\n")) {
				t.Errorf("the Secret holds %q", stored)
			}
			if shared, _ := k.Shared(ctx, "a.json"); shared != (r == configMaps) {
				t.Errorf("Shared = %t", shared)
			}
		})
	}
}

func TestKubernetesRefuses(t *testing.T) {
	k, _ := testCluster(t, configMaps)
	if err := k.Save(t.Context(), map[string][]byte{"a": {0xff}}); err == nil || !strings.Contains(err.Error(), "UTF-8") {
		t.Errorf("Save of bytes that are no text: %v", err)
	}
	if err := k.Save(t.Context(), map[string][]byte{"a/b": nil}); err == nil || !strings.Contains(err.Error(), "no key") {
		t.Errorf("Save of a key with a slash: %v", err)
	}
	if err := os.WriteFile(k.tokenFile, []byte("other"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := k.Load(t.Context(), "a"); err == nil || !strings.Contains(err.Error(), "401") {
		t.Errorf("Load with a token the server refuses: %v", err)
	}
}

// A TLS Secret is created of the type kubernetes.io/tls. Its certificate
// and key change in one request, and what it held before stays.
func TestTLSSecret(t *testing.T) {
	k, api := testCluster(t, secretObjects)
	k.secretType = tlsType
	ctx := t.Context()
	if err := k.Save(ctx, map[string][]byte{CAKey: []byte("ca")}); err != nil {
		t.Fatal(err)
	}
	if typ := api.types["/api/v1/namespaces/ns/secrets/gw"]; typ != tlsType {
		t.Errorf("the Secret was created of the type %q", typ)
	}
	api.changes = 0
	tls := TLS{Cert: Value{k, TLSCertKey}, Key: Value{k, TLSKeyKey}, ClientCA: Value{k, CAKey}}
	if err := tls.Save(ctx, []byte("cert"), []byte("key"), nil); err != nil {
		t.Fatal(err)
	}
	if api.changes != 1 {
		t.Errorf("the certificate and the key took %d changes of the Secret; want 1", api.changes)
	}
	for v, want := range map[Value]string{tls.Cert: "cert", tls.Key: "key", tls.ClientCA: "ca"} {
		if got, err := v.Load(ctx); err != nil || string(got) != want {
			t.Errorf("%s holds %q, %v; want %q", v.Name, got, err, want)
		}
	}
}
