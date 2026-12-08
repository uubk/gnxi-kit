package store

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	// serviceAccount is where a pod finds the token, the CA and the
	// namespace of its service account.
	serviceAccount = "/var/run/secrets/kubernetes.io/serviceaccount"
	// requestTimeout bounds a request to the API server.
	requestTimeout = 30 * time.Second
	// maxObject bounds an answer of the API server; an object holds at
	// most 1 MiB.
	maxObject = 4 << 20
)

// keyRE is what the API server takes as a key of a ConfigMap or a Secret.
var keyRE = regexp.MustCompile(`^[-._a-zA-Z0-9]+$`)

// resource is a kind of object that keeps values under keys.
type resource struct{ prefix, plural, kind string }

var (
	configMaps    = resource{ConfigMapPrefix, "configmaps", "ConfigMap"}
	secretObjects = resource{SecretPrefix, "secrets", "Secret"}
)

// kubernetes keeps each value under a key of one ConfigMap or Secret, which
// a Save creates when missing. The gateway's service account needs get,
// create and patch on it.
type kubernetes struct {
	resource
	// api is the URL of the API server.
	api       string
	client    *http.Client
	tokenFile string
	namespace string
	name      string
	// secretType is the type of a Secret a Save creates; empty for Opaque.
	secretType string
}

// inCluster is the object ref names, [<namespace>/]<name>, reached as the
// pod's service account.
func inCluster(r resource, ref string) (*kubernetes, error) {
	ns, name, ok := strings.Cut(ref, "/")
	if !ok {
		ns, name = "", ref
	}
	if name == "" || strings.Contains(name, "/") {
		return nil, fmt.Errorf("names no object: give %s[<namespace>/]<name>", r.prefix)
	}
	host, port := os.Getenv("KUBERNETES_SERVICE_HOST"), os.Getenv("KUBERNETES_SERVICE_PORT")
	if host == "" || port == "" {
		return nil, errors.New("the gateway runs in no Kubernetes pod: KUBERNETES_SERVICE_HOST and KUBERNETES_SERVICE_PORT are not set")
	}
	if ns == "" {
		raw, err := os.ReadFile(serviceAccount + "/namespace")
		if err != nil {
			return nil, fmt.Errorf("the namespace of the pod: %w", err)
		}
		ns = strings.TrimSpace(string(raw))
	}
	ca, err := os.ReadFile(serviceAccount + "/ca.crt")
	if err != nil {
		return nil, fmt.Errorf("the CA of the API server: %w", err)
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(ca) {
		return nil, fmt.Errorf("%s/ca.crt holds no certificate", serviceAccount)
	}
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.TLSClientConfig = &tls.Config{RootCAs: pool, MinVersion: tls.VersionTLS12}
	return &kubernetes{resource: r, api: "https://" + net.JoinHostPort(host, port),
		client: &http.Client{Transport: transport, Timeout: requestTimeout}, tokenFile: serviceAccount + "/token",
		namespace: ns, name: name}, nil
}

func (k *kubernetes) String() string { return k.kind + " " + k.namespace + "/" + k.name }

func (k *kubernetes) collection() string {
	return "/api/v1/namespaces/" + url.PathEscape(k.namespace) + "/" + k.plural
}

func (k *kubernetes) object() string { return k.collection() + "/" + url.PathEscape(k.name) }

func (k *kubernetes) Load(ctx context.Context, name string) ([]byte, error) {
	if !keyRE.MatchString(name) {
		return nil, fmt.Errorf("%s: %q is no key", k, name)
	}
	var obj struct {
		Data map[string]string `json:"data"`
	}
	code, err := k.call(ctx, http.MethodGet, k.object(), "", nil, &obj)
	if code == http.StatusNotFound {
		return nil, fmt.Errorf("%s: %w", k, fs.ErrNotExist)
	}
	if err != nil {
		return nil, err
	}
	v, ok := obj.Data[name]
	if !ok {
		return nil, fmt.Errorf("%s, key %s: %w", k, name, fs.ErrNotExist)
	}
	if k.resource == configMaps {
		return []byte(v), nil
	}
	raw, err := base64.StdEncoding.DecodeString(v)
	if err != nil {
		return nil, fmt.Errorf("%s, key %s: %w", k, name, err)
	}
	return raw, nil
}

// Save patches the keys into the object in one change, a removed one as
// null, and creates the object where it is missing; the other keys stay
// as they are.
func (k *kubernetes) Save(ctx context.Context, values map[string][]byte) error {
	data := make(map[string]any, len(values))
	created := map[string]any{}
	for name, value := range values {
		switch {
		case !keyRE.MatchString(name):
			return fmt.Errorf("%s: %q is no key", k, name)
		case value == nil:
			data[name] = nil
			continue
		case k.resource != configMaps:
			data[name] = base64.StdEncoding.EncodeToString(value)
		case !utf8.Valid(value):
			return fmt.Errorf("%s, key %s: a ConfigMap keeps only UTF-8 text", k, name)
		default:
			data[name] = string(value)
		}
		created[name] = data[name]
	}
	const mergePatch = "application/merge-patch+json"
	code, err := k.call(ctx, http.MethodPatch, k.object(), mergePatch, map[string]any{"data": data}, nil)
	if code != http.StatusNotFound {
		return err
	}
	obj := map[string]any{"apiVersion": "v1", "kind": k.kind, "metadata": map[string]string{"name": k.name}, "data": created}
	if k.secretType != "" {
		obj["type"] = k.secretType
	}
	if code, err = k.call(ctx, http.MethodPost, k.collection(), "application/json", obj, nil); code == http.StatusConflict {
		// Another writer created it since the patch.
		_, err = k.call(ctx, http.MethodPatch, k.object(), mergePatch, map[string]any{"data": data}, nil)
	}
	return err
}

// Shared: a namespace's ConfigMaps are read more widely than its Secrets.
func (k *kubernetes) Shared(context.Context, string) (bool, error) {
	return k.resource == configMaps, nil
}

// call sends body as JSON to path, decodes the answer into out unless out
// is nil, and returns the status code of the answer, 0 for none.
func (k *kubernetes) call(ctx context.Context, method, path, contentType string, body, out any) (int, error) {
	fail := func(err error) (int, error) { return 0, fmt.Errorf("%s: %w", k, err) }
	// The kubelet rotates the token in its file.
	token, err := os.ReadFile(k.tokenFile)
	if err != nil {
		return fail(fmt.Errorf("the token of the service account: %w", err))
	}
	var rd io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return fail(err)
		}
		rd = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, k.api+path, rd)
	if err != nil {
		return fail(err)
	}
	req.Header.Set("Authorization", "Bearer "+strings.TrimSpace(string(token)))
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", contentType)
	}
	resp, err := k.client.Do(req)
	if err != nil {
		return fail(err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxObject))
	if err != nil {
		return fail(err)
	}
	if resp.StatusCode/100 != 2 {
		var st struct {
			Message string `json:"message"`
		}
		_ = json.Unmarshal(raw, &st)
		return resp.StatusCode, fmt.Errorf("%s: %s: %s %s", k, method, resp.Status, st.Message)
	}
	if out != nil {
		if err := json.Unmarshal(raw, out); err != nil {
			return resp.StatusCode, fmt.Errorf("%s: %w", k, err)
		}
	}
	return resp.StatusCode, nil
}
