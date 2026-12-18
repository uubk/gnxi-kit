package access

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"fmt"
	"log/slog"
	"math/big"
	"net"
	"net/netip"
	"os"
	"slices"
	"time"

	"github.com/uubk/gnxi-kit/v2/gnsi"
	"github.com/uubk/gnxi-kit/v2/store"
)

// generatedFor is how long a generated certificate is valid.
const generatedFor = 365 * 24 * time.Hour

// TLSOptions say how LoadTLS sets up the server's TLS.
type TLSOptions struct {
	// Names are those a generated certificate holds besides the host's
	// name and the loopback addresses; Listen is the address the gateway
	// listens on, whose IP address it holds too unless it is unspecified.
	Names  []string
	Listen string
	// RequireCert requires a client certificate where the CAs that verify
	// one are kept.
	RequireCert bool
	Log         *slog.Logger
	// Now is the clock; time.Now when nil.
	Now func() time.Time
}

// ErrNoClientCert refuses a TLS handshake without the client certificate
// the gateway requires.
var ErrNoClientCert = errors.New("tls: the client sent no certificate, which the gateway requires")

// LoadTLS reads the server's TLS at loc, and generates and keeps there a
// self-signed certificate and its key where loc holds neither. A client
// certificate is verified, and accepted, only where loc holds CAs. One that
// is required is required by VerifyConnection, not by
// RequireAndVerifyClientCert, so that a handshake without one fails with
// ErrNoClientCert.
func LoadTLS(ctx context.Context, loc store.TLS, o TLSOptions) (gnsi.TLS, error) {
	if o.Now == nil {
		o.Now = time.Now
	}
	t := gnsi.TLS{Location: loc}
	certPEM, keyPEM, caPEM, err := loc.Load(ctx)
	if err != nil {
		return t, fmt.Errorf("-%s: %w", FlagTLS, err)
	}
	if certPEM == nil {
		if certPEM, keyPEM, err = generate(o); err != nil {
			return t, fmt.Errorf("generate a certificate: %w", err)
		}
		if err := loc.Save(ctx, certPEM, keyPEM, nil); err != nil {
			return t, fmt.Errorf("-%s: keep the certificate generated: %w", FlagTLS, err)
		}
		b, _ := pem.Decode(certPEM)
		sum := sha256.Sum256(b.Bytes)
		o.Log.Warn("the gateway generated a self-signed certificate: a client trusts it as it is, or Certz replaces it",
			"names", names(o), "sha256", hex.EncodeToString(sum[:]), "kept", loc.Cert.Store)
	}
	cert, err := tls.X509KeyPair(certPEM, keyPEM)
	if err != nil {
		return t, fmt.Errorf("-%s: %w", FlagTLS, err)
	}
	cfg := &tls.Config{Certificates: []tls.Certificate{cert}, MinVersion: tls.VersionTLS12, NextProtos: []string{"h2"}}
	t.Config = cfg
	if caPEM == nil {
		if o.RequireCert {
			t.VerifyWithCAs = requireClientCert
		}
		return t, nil
	}
	cfg.ClientCAs = x509.NewCertPool()
	if !cfg.ClientCAs.AppendCertsFromPEM(caPEM) {
		return t, fmt.Errorf("-%s: %s holds no certificate (PEM)", FlagTLS, store.CAKey)
	}
	t.ClientCAs = caPEM
	cfg.ClientAuth = tls.VerifyClientCertIfGiven
	if o.RequireCert {
		cfg.VerifyConnection = requireClientCert
	}
	return t, nil
}

func requireClientCert(cs tls.ConnectionState) error {
	if len(cs.PeerCertificates) == 0 {
		return ErrNoClientCert
	}
	return nil
}

// names are the names a generated certificate holds: those given first,
// then the host's, the address listened on and the loopback ones.
func names(o TLSOptions) []string {
	all := slices.Clone(o.Names)
	if host, err := os.Hostname(); err == nil && host != "" {
		all = append(all, host)
	}
	if host, _, err := net.SplitHostPort(o.Listen); err == nil {
		if a, err := netip.ParseAddr(host); err == nil && !a.IsUnspecified() {
			all = append(all, a.String())
		}
	}
	all = append(all, "localhost", "127.0.0.1", "::1")
	var out []string
	for _, n := range all {
		if !slices.Contains(out, n) {
			out = append(out, n)
		}
	}
	return out
}

// generate makes a self-signed certificate for a server of the names, and
// its key, as PEM.
func generate(o TLSOptions) (certPEM, keyPEM []byte, err error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, nil, err
	}
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 127))
	if err != nil {
		return nil, nil, err
	}
	all := names(o)
	now := o.Now()
	tmpl := &x509.Certificate{
		SerialNumber: serial, Subject: pkix.Name{CommonName: all[0]},
		NotBefore: now.Add(-time.Hour), NotAfter: now.Add(generatedFor),
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true,
	}
	for _, n := range all {
		if ip := net.ParseIP(n); ip != nil {
			tmpl.IPAddresses = append(tmpl.IPAddresses, ip)
		} else {
			tmpl.DNSNames = append(tmpl.DNSNames, n)
		}
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		return nil, nil, err
	}
	pkcs8, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		return nil, nil, err
	}
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: pkcs8}), nil
}
