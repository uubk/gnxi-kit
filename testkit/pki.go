package testkit

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials"

	"github.com/uubk/gnxi-kit/v2/store"
)

// TLSDial dials with TLS that trusts roots.
func TLSDial(roots *x509.CertPool) grpc.DialOption {
	return grpc.WithTransportCredentials(credentials.NewTLS(&tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS12}))
}

// Authority is a certificate authority of a test.
type Authority struct {
	Cert *x509.Certificate
	Key  *ecdsa.PrivateKey
}

// NewAuthority makes an authority of the common name name.
func NewAuthority(t *testing.T, name string) Authority {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: name},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour),
		IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	return Authority{Cert: cert, Key: key}
}

// Issue returns a certificate of the authority for a client with the common
// name cn, or for the server on the loopback address.
func (a Authority) Issue(t *testing.T, cn string, server bool) tls.Certificate {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(time.Now().UnixNano()), Subject: pkix.Name{CommonName: cn},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour),
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth},
	}
	if server {
		tmpl.ExtKeyUsage = []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}
		tmpl.IPAddresses = []net.IP{net.IPv4(127, 0, 0, 1)}
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, a.Cert, &key.PublicKey, a.Key)
	if err != nil {
		t.Fatal(err)
	}
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}
}

// Pool is the pool that trusts the authority alone.
func (a Authority) Pool() *x509.CertPool {
	p := x509.NewCertPool()
	p.AddCert(a.Cert)
	return p
}

// PKI is the certificates of a test: an authority and one the gateway does
// not know, and the directories of TLS that hold a server certificate of
// the authority, TLSCA with the authority's certificate as ca.crt.
type PKI struct {
	CA, Other  Authority
	TLS, TLSCA string
}

// NewPKI makes the certificates of a test, in directories of the test.
func NewPKI(t *testing.T) PKI {
	t.Helper()
	p := PKI{CA: NewAuthority(t, "test CA"), Other: NewAuthority(t, "another CA"), TLS: t.TempDir(), TLSCA: t.TempDir()}
	write := func(name, kind string, der []byte, dirs ...string) {
		for _, dir := range dirs {
			if err := os.WriteFile(filepath.Join(dir, name), pem.EncodeToMemory(&pem.Block{Type: kind, Bytes: der}), 0o600); err != nil {
				t.Fatal(err)
			}
		}
	}
	server := p.CA.Issue(t, "gateway", true)
	key, err := x509.MarshalPKCS8PrivateKey(server.PrivateKey)
	if err != nil {
		t.Fatal(err)
	}
	write(store.TLSCertKey, "CERTIFICATE", server.Certificate[0], p.TLS, p.TLSCA)
	write(store.TLSKeyKey, "PRIVATE KEY", key, p.TLS, p.TLSCA)
	write(store.CAKey, "CERTIFICATE", p.CA.Cert.Raw, p.TLSCA)
	return p
}
