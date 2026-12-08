package gnsi

import (
	"context"
	"crypto/rsa"
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"slices"
	"time"

	cpb "github.com/openconfig/gnsi/certz"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"

	"github.com/uubk/gnxi-kit/store"
)

// ServerProfile serves only system_default_profile. Each accepted upload
// immediately replaces the server identity or trust anchors, and finalize
// persists the complete transaction.
func ServerProfile(ctx context.Context, secrets store.Store, t TLS) (cpb.CertzServer, *tls.Config, error) {
	cfg := t.Config.Clone()
	if !slices.Contains(cfg.NextProtos, "h2") {
		cfg.NextProtos = append(slices.Clone(cfg.NextProtos), "h2")
	}
	c, _, err := newCertificates(ctx, files{secrets}, &TLS{Config: cfg, ClientCAs: t.ClientCAs, Location: t.Location})
	if err != nil {
		return nil, nil, err
	}
	if len(c.profiles) != 1 || c.profiles[defaultProfile].CRL != nil {
		return nil, nil, errors.New("server profile cannot load additional profiles or revocation lists")
	}
	c.single = true
	return &certzServer{c: c}, c.serverConfig(), nil
}

// serverEntity validates server-only entities before they are made visible.
// The shared profile store consumes PEM; DER input is normalized here.
func serverEntity(e *cpb.Entity, verifies bool) (*cpb.Entity, error) {
	if e.GetVersion() == "" {
		return nil, status.Error(codes.InvalidArgument, "an entity needs a version")
	}
	e = proto.CloneOf(e)
	var chain *cpb.CertificateChain
	trust := false
	switch x := e.GetEntity().(type) {
	case *cpb.Entity_CertificateChain:
		chain = x.CertificateChain
	case *cpb.Entity_TrustBundle:
		if !verifies {
			return nil, status.Error(codes.FailedPrecondition, "server does not verify client certificates")
		}
		chain = x.TrustBundle
		trust = true
	case nil:
		return nil, status.Error(codes.InvalidArgument, "empty entity")
	default:
		return nil, status.Error(codes.Unimplemented, "server profile takes only certificate chains and trust anchors")
	}
	if chain == nil {
		return nil, status.Error(codes.InvalidArgument, "empty chain")
	}
	for link := chain; link != nil; link = link.GetParent() {
		c := link.GetCertificate()
		if c.GetType() != cpb.CertificateType_CERTIFICATE_TYPE_X509 {
			return nil, status.Error(codes.InvalidArgument, "expected X.509 certificate")
		}
		raw := c.GetRawCertificate()
		switch c.GetEncoding() {
		case cpb.CertificateEncoding_CERTIFICATE_ENCODING_DER:
			raw = pem.EncodeToMemory(&pem.Block{Type: pemCertificate, Bytes: raw})
		case cpb.CertificateEncoding_CERTIFICATE_ENCODING_PEM:
		default:
			return nil, status.Error(codes.InvalidArgument, "expected DER or PEM")
		}
		certs, err := parseCerts(string(raw))
		if err != nil {
			return nil, status.Error(codes.InvalidArgument, err.Error())
		}
		c.Encoding = cpb.CertificateEncoding_CERTIFICATE_ENCODING_PEM
		c.CertificateType = &cpb.Certificate_RawCertificate{RawCertificate: raw}
		if trust {
			for _, cert := range certs {
				if !cert.IsCA || !cert.BasicConstraintsValid {
					return nil, status.Error(codes.InvalidArgument, "trust anchor is not a CA")
				}
			}
			continue
		}
		if link != chain {
			continue
		}
		leaf := certs[0]
		now := time.Now()
		if now.Before(leaf.NotBefore) || now.After(leaf.NotAfter) {
			return nil, status.Error(codes.InvalidArgument, "server certificate is not valid now")
		}
		if len(leaf.ExtKeyUsage) > 0 && !slices.Contains(leaf.ExtKeyUsage, x509.ExtKeyUsageServerAuth) && !slices.Contains(leaf.ExtKeyUsage, x509.ExtKeyUsageAny) {
			return nil, status.Error(codes.InvalidArgument, "certificate lacks serverAuth")
		}
		if k, ok := leaf.PublicKey.(*rsa.PublicKey); ok && k.N.BitLen() < 2048 {
			return nil, status.Error(codes.InvalidArgument, "RSA server key is smaller than 2048 bits")
		}
		key := c.GetRawPrivateKey()
		if len(key) == 0 && c.GetKeySource() != cpb.Certificate_KEY_SOURCE_GENERATED {
			return nil, status.Error(codes.InvalidArgument, "expected raw or generated key")
		}
		if len(key) > 0 {
			if b, _ := pem.Decode(key); b == nil {
				c.PrivateKeyType = &cpb.Certificate_RawPrivateKey{RawPrivateKey: pem.EncodeToMemory(&pem.Block{Type: pemPrivateKey, Bytes: key})}
			}
		}
	}
	return e, nil
}
