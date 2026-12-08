package access_test

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"io"
	"log/slog"
	"math/big"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/uubk/gnxi-kit/access"
	"github.com/uubk/gnxi-kit/auth"
	"github.com/uubk/gnxi-kit/gnsi"
	"github.com/uubk/gnxi-kit/store"
)

func load(t *testing.T, dir string, o access.TLSOptions) (gnsi.TLS, error) {
	t.Helper()
	loc, err := store.OpenTLS(dir)
	if err != nil {
		t.Fatal(err)
	}
	if o.Log == nil {
		o.Log = slog.New(slog.DiscardHandler)
	}
	return access.LoadTLS(t.Context(), loc, o)
}

// handshake connects a client that trusts roots, with cert where not nil,
// to a server of cfg over loopback, and returns the error of either side.
func handshake(t *testing.T, cfg *tls.Config, roots *x509.CertPool, name string, cert *tls.Certificate) error {
	t.Helper()
	l, err := tls.Listen("tcp", "127.0.0.1:0", cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	served := make(chan error, 1)
	go func() {
		c, err := l.Accept()
		if err != nil {
			served <- err
			return
		}
		defer c.Close()
		// The read completes the handshake; TLS 1.3 tells the client of a
		// refused certificate after its own handshake ends.
		_, err = c.Read(make([]byte, 1))
		served <- err
	}()
	client := &tls.Config{RootCAs: roots, ServerName: name, MinVersion: tls.VersionTLS12}
	if cert != nil {
		client.Certificates = []tls.Certificate{*cert}
	}
	c, err := tls.Dial("tcp", l.Addr().String(), client)
	if err == nil {
		_, err = c.Write([]byte{0})
		if err == nil {
			_, err = c.Read(make([]byte, 1))
			if errors.Is(err, io.EOF) {
				err = nil
			}
		}
		c.Close()
	}
	serr := <-served
	if err == nil {
		err = serr
	}
	return err
}

// A missing certificate is generated for the names given and the address
// listened on, kept for the owner alone, and read again at the next start.
func TestGenerate(t *testing.T) {
	dir := t.TempDir()
	var logs bytes.Buffer
	o := access.TLSOptions{Names: []string{"gw.example.net"}, Listen: "192.0.2.7:9339", Log: slog.New(slog.NewTextHandler(&logs, nil))}
	first, err := load(t, dir, o)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(logs.String(), "generated a self-signed certificate") {
		t.Errorf("log %q", logs.String())
	}
	if first.ClientCAs != nil || first.Config.ClientAuth != tls.NoClientCert {
		t.Error("a client certificate is asked for without CAs")
	}
	info, err := os.Stat(filepath.Join(dir, store.TLSKeyKey))
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Errorf("the key is kept as %v, %v", info.Mode().Perm(), err)
	}
	leaf, err := x509.ParseCertificate(first.Config.Certificates[0].Certificate[0])
	if err != nil {
		t.Fatal(err)
	}
	roots := x509.NewCertPool()
	roots.AddCert(leaf)
	for _, name := range []string{"gw.example.net", "192.0.2.7", "localhost", "127.0.0.1"} {
		if err := handshake(t, first.Config, roots, name, nil); err != nil {
			t.Errorf("a client of %s: %v", name, err)
		}
	}
	if err := handshake(t, first.Config, roots, "other.example.net", nil); err == nil {
		t.Error("the certificate holds a name it was not given")
	}
	again, err := load(t, dir, o)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(again.Config.Certificates[0].Certificate[0], leaf.Raw) {
		t.Error("the certificate is generated again though one is kept")
	}
}

// A client certificate is taken only where CAs are kept, and required only
// where asked.
func TestClientCertificates(t *testing.T) {
	dir := t.TempDir()
	if _, err := load(t, dir, access.TLSOptions{}); err != nil {
		t.Fatal(err)
	}
	ca, client := authority(t)
	if err := os.WriteFile(filepath.Join(dir, store.CAKey), pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: ca.Raw}), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, require := range []bool{false, true} {
		got, err := load(t, dir, access.TLSOptions{RequireCert: require})
		if err != nil {
			t.Fatal(err)
		}
		if got.ClientCAs == nil {
			t.Fatal("the CAs kept are not taken")
		}
		roots := x509.NewCertPool()
		leaf, _ := x509.ParseCertificate(got.Config.Certificates[0].Certificate[0])
		roots.AddCert(leaf)
		if err := handshake(t, got.Config, roots, "localhost", &client); err != nil {
			t.Errorf("require %t: a client certificate of the CA: %v", require, err)
		}
		if err := handshake(t, got.Config, roots, "localhost", nil); (err == nil) == require {
			t.Errorf("require %t: a client without a certificate: %v", require, err)
		}
	}
	if err := os.Remove(filepath.Join(dir, store.TLSCertKey)); err != nil {
		t.Fatal(err)
	}
	if _, err := load(t, dir, access.TLSOptions{}); err == nil || !strings.Contains(err.Error(), "go together") {
		t.Errorf("a key without its certificate: %v", err)
	}
}

// authority is a CA and a client certificate it issued.
func authority(t *testing.T) (*x509.Certificate, tls.Certificate) {
	t.Helper()
	caKey, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	tmpl := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "CA"}, NotBefore: time.Now().Add(-time.Hour),
		NotAfter: time.Now().Add(time.Hour), IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &caKey.PublicKey, caKey)
	if err != nil {
		t.Fatal(err)
	}
	ca, _ := x509.ParseCertificate(der)
	key, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	leaf := &x509.Certificate{SerialNumber: big.NewInt(2), Subject: pkix.Name{CommonName: "client"}, NotBefore: time.Now().Add(-time.Hour),
		NotAfter: time.Now().Add(time.Hour), ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth}, KeyUsage: x509.KeyUsageDigitalSignature}
	der, err = x509.CreateCertificate(rand.Reader, leaf, ca, &key.PublicKey, caKey)
	if err != nil {
		t.Fatal(err)
	}
	return ca, tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}
}

// The credentials are read from the secrets, and missing credentials are
// none.
func TestSecrets(t *testing.T) {
	dir := t.TempDir()
	s := store.Dir(dir)
	ctx, log := t.Context(), slog.New(slog.DiscardHandler)
	if c, err := access.Credentials(ctx, s, log, time.Now); c != nil || err != nil {
		t.Errorf("Credentials without the file = %v, %v", c, err)
	}
	if err := s.Save(ctx, map[string][]byte{access.CredentialsKey: []byte("token a read-only t\n"), "api-key": []byte("k\r\n")}); err != nil {
		t.Fatal(err)
	}
	if c, err := access.Credentials(ctx, s, log, time.Now); err != nil || c.Count().Tokens != 1 {
		t.Errorf("Credentials = %v, %v", c, err)
	}
}

// The flags and what the places hold leave no caller in without
// authentication off the host.
func TestLoad(t *testing.T) {
	ca, _ := authority(t)
	caPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: ca.Raw})
	const token, cert = "token a admin t\n", "cert c read-only\n"
	for _, c := range []struct {
		name        string
		flags       access.Flags
		ca          bool
		credentials string
		listen      string
		insecure    bool
		err         string
	}{
		{name: "tokens", credentials: token, listen: ":9339"},
		{name: "certificates", ca: true, flags: access.Flags{CertRole: auth.ReadOnly}, listen: ":9339"},
		{name: "cert lines", ca: true, credentials: cert, listen: ":9339"},
		{name: "both required", ca: true, credentials: token + cert, flags: access.Flags{RequireCert: true}, listen: ":9339"},
		{name: "loopback alone", listen: "127.0.0.1:9339"},
		{name: "nobody", listen: ":9339", err: "without authentication"},
		{name: "insecure nobody", insecure: true, listen: "[::]:9339", err: "without authentication"},
		{name: "cert lines without CA", credentials: cert, listen: ":9339", err: "cert lines"},
		{name: "role without CA", credentials: token, flags: access.Flags{CertRole: auth.ReadOnly}, listen: ":9339", err: "-client-cert-role needs"},
		{name: "CA without role", ca: true, credentials: token, listen: ":9339", err: "no certificate has a role"},
		{name: "required without credentials", ca: true, flags: access.Flags{CertRole: auth.ReadOnly, RequireCert: true}, listen: ":9339", err: "-require-client-cert is for"},
		{name: "empty credentials", credentials: "# none\n", listen: "127.0.0.1:1", err: "hold no line"},
		{name: "tokens in clear text on the host", credentials: token, insecure: true, listen: "127.0.0.1:9339"},
		{name: "tokens in clear text", credentials: token, insecure: true, listen: ":9339", err: "in clear text"},
		{name: "tokens in clear text allowed", credentials: token, insecure: true, flags: access.Flags{Cleartext: true}, listen: ":9339"},
		{name: "clear text without credentials", insecure: true, flags: access.Flags{Cleartext: true}, listen: "127.0.0.1:9339", err: "is for credentials"},
		{name: "clear text with TLS", credentials: token, flags: access.Flags{Cleartext: true}, listen: ":9339", err: "is for -insecure"},
	} {
		t.Run(c.name, func(t *testing.T) {
			tlsDir, secrets := t.TempDir(), t.TempDir()
			if c.ca {
				if err := os.WriteFile(filepath.Join(tlsDir, store.CAKey), caPEM, 0o600); err != nil {
					t.Fatal(err)
				}
			}
			if c.credentials != "" {
				if err := os.WriteFile(filepath.Join(secrets, access.CredentialsKey), []byte(c.credentials), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			f := c.flags
			f.Secrets, f.Listen, f.Insecure = secrets, c.listen, c.insecure
			if !c.insecure {
				f.TLS = tlsDir
			}
			p, err := f.Open()
			if err != nil {
				t.Fatal(err)
			}
			_, err = f.Load(t.Context(), p, slog.New(slog.DiscardHandler), time.Now)
			if c.err == "" && err != nil || c.err != "" && (err == nil || !strings.Contains(err.Error(), c.err)) {
				t.Errorf("Load = %v; want %q", err, c.err)
			}
		})
	}
}
