package gnsi

import (
	"bytes"
	"crypto"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"fmt"
	"strings"

	cpb "github.com/openconfig/gnsi/certz"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// defaultProfile is the profile of the gateway's server.
const defaultProfile = "system_default_profile"

// PEM block types.
const (
	pemCertificate = "CERTIFICATE"
	pemCRL         = "X509 CRL"
	pemPrivateKey  = "PRIVATE KEY"
)

// entity is a certificate with its key, a trust bundle or a CRL bundle, as
// PEM. flags marks one given by the gateway's flags, which is not kept.
type entity struct {
	Version   string `json:"version"`
	CreatedOn uint64 `json:"created_on"`
	PEM       string `json:"pem,omitempty"`
	// Key is the private key of a certificate.
	Key string `json:"key,omitempty"`
	// SHA256 is the digest of PEM where the entity is kept as its version
	// alone.
	SHA256 string `json:"sha256,omitempty"`
	flags  bool
}

// version is e as its version alone, nil for nil.
func (e *entity) version() *entity {
	if e == nil {
		return nil
	}
	return &entity{Version: e.Version, CreatedOn: e.CreatedOn, SHA256: digest(e.PEM)}
}

// digest is the SHA-256 of the DER of the PEM blocks of text, which
// ignores how they are written.
func digest(text string) string {
	h := sha256.New()
	for _, b := range pemBlocks(text) {
		h.Write(b.Bytes)
	}
	return hex.EncodeToString(h.Sum(nil))
}

// profile is an SSL profile. An entity it lacks is nil.
type profile struct {
	Cert  *entity `json:"certificate,omitempty"`
	Trust *entity `json:"trust_bundle,omitempty"`
	CRL   *entity `json:"crl_bundle,omitempty"`
}

// kind is a kind of entity of a profile.
type kind int

const (
	kindCert kind = iota + 1
	kindTrust
	kindCRL
)

var kinds = []kind{kindCert, kindTrust, kindCRL}

func (k kind) String() string {
	switch k {
	case kindCert:
		return "certificate"
	case kindTrust:
		return "trust bundle"
	}
	return "CRL bundle"
}

// slot is where p holds the entity of the kind.
func (p *profile) slot(k kind) **entity {
	switch k {
	case kindCert:
		return &p.Cert
	case kindTrust:
		return &p.Trust
	}
	return &p.CRL
}

// kept is the profile as it is kept: without what the flags give.
func (p profile) kept() profile {
	k := profile{}
	for _, kd := range kinds {
		if e := *p.slot(kd); e != nil && !e.flags {
			*k.slot(kd) = e
		}
	}
	return k
}

// served is what a profile gives a TLS server.
type served struct {
	cert  *tls.Certificate
	trust *x509.CertPool
	crls  []*x509.RevocationList
}

func (p profile) served() (served, error) {
	var s served
	if p.Cert != nil {
		c, err := tls.X509KeyPair([]byte(p.Cert.PEM), []byte(p.Cert.Key))
		if err != nil {
			return s, err
		}
		s.cert = &c
	}
	if p.Trust != nil {
		certs, err := parseCerts(p.Trust.PEM)
		if err != nil {
			return s, err
		}
		s.trust = x509.NewCertPool()
		for _, c := range certs {
			s.trust.AddCert(c)
		}
	}
	if p.CRL != nil {
		var err error
		if s.crls, err = parseCRLs(p.CRL.PEM); err != nil {
			return s, err
		}
	}
	return s, nil
}

// revoked tells whether a CRL of s lists a certificate of the verified
// chains, which each end in a root.
func (s served) revoked(chains [][]*x509.Certificate) error {
	for _, chain := range chains {
		for _, c := range chain[:len(chain)-1] {
			for _, l := range s.crls {
				if !bytes.Equal(l.RawIssuer, c.RawIssuer) {
					continue
				}
				for _, r := range l.RevokedCertificateEntries {
					if r.SerialNumber.Cmp(c.SerialNumber) == 0 {
						return fmt.Errorf("the certificate %s is revoked", c.Subject)
					}
				}
			}
		}
	}
	return nil
}

func parseCerts(text string) ([]*x509.Certificate, error) {
	var certs []*x509.Certificate
	for _, b := range pemBlocks(text) {
		if b.Type != pemCertificate {
			return nil, fmt.Errorf("a PEM block of %s where certificates are given", b.Type)
		}
		c, err := x509.ParseCertificate(b.Bytes)
		if err != nil {
			return nil, err
		}
		certs = append(certs, c)
	}
	if len(certs) == 0 {
		return nil, errors.New("no certificate (PEM)")
	}
	return certs, nil
}

func parseCRLs(text string) ([]*x509.RevocationList, error) {
	var crls []*x509.RevocationList
	for _, b := range pemBlocks(text) {
		if b.Type != pemCRL {
			return nil, fmt.Errorf("a PEM block of %s where CRLs are given", b.Type)
		}
		l, err := x509.ParseRevocationList(b.Bytes)
		if err != nil {
			return nil, err
		}
		crls = append(crls, l)
	}
	if len(crls) == 0 {
		return nil, errors.New("no CRL (PEM)")
	}
	return crls, nil
}

func pemBlocks(text string) []*pem.Block {
	var blocks []*pem.Block
	rest := []byte(text)
	for {
		var b *pem.Block
		if b, rest = pem.Decode(rest); b == nil {
			return blocks
		}
		blocks = append(blocks, b)
	}
}

// fromTLS is the entity of the certificate and key of the gateway's flags.
func fromTLS(c tls.Certificate) (*entity, error) {
	var chain strings.Builder
	for _, der := range c.Certificate {
		_ = pem.Encode(&chain, &pem.Block{Type: pemCertificate, Bytes: der})
	}
	key, err := x509.MarshalPKCS8PrivateKey(c.PrivateKey)
	if err != nil {
		return nil, err
	}
	return &entity{PEM: chain.String(), Key: string(pem.EncodeToMemory(&pem.Block{Type: pemPrivateKey, Bytes: key})), flags: true}, nil
}

// certificateEntity reads a certificate chain of an upload, whose key is
// given or was generated with a CSR of the stream, generated.
func certificateEntity(chain *cpb.CertificateChain, generated crypto.Signer) (*entity, error) {
	var text strings.Builder
	for c := chain; c != nil; c = c.GetParent() {
		raw, err := certificatePEM(c.GetCertificate())
		if err != nil {
			return nil, err
		}
		text.WriteString(raw)
	}
	leaf := chain.GetCertificate()
	var key string
	switch {
	case leaf.GetKeySource() == cpb.Certificate_KEY_SOURCE_GENERATED:
		if generated == nil {
			return nil, status.Error(codes.FailedPrecondition, "the key is to be the one generated with a CSR, and this Rotate generated none")
		}
		der, err := x509.MarshalPKCS8PrivateKey(generated)
		if err != nil {
			return nil, status.Error(codes.Internal, err.Error())
		}
		key = string(pem.EncodeToMemory(&pem.Block{Type: pemPrivateKey, Bytes: der}))
	case leaf.GetKeySource() == cpb.Certificate_KEY_SOURCE_IDEVID_TPM:
		return nil, status.Error(codes.Unimplemented, "the gateway has no IDevID key")
	case len(leaf.GetRawPrivateKey()) > 0:
		key = string(leaf.GetRawPrivateKey())
	default:
		key = string(leaf.GetPrivateKey()) //nolint:staticcheck // the field before raw_private_key
	}
	if _, err := tls.X509KeyPair([]byte(text.String()), []byte(key)); err != nil {
		return nil, status.Errorf(codes.InvalidArgument, "the certificate and its key: %v", err)
	}
	return &entity{PEM: text.String(), Key: key}, nil
}

// certificatePEM is the PEM of a certificate of an upload.
func certificatePEM(c *cpb.Certificate) (string, error) {
	switch {
	case c == nil:
		return "", status.Error(codes.InvalidArgument, "a certificate chain without a certificate")
	case !x509PEM(c.GetType(), c.GetEncoding()):
		return "", status.Errorf(codes.InvalidArgument, "a certificate of the type %v encoded as %v: the gateway takes X.509 in PEM", c.GetType(), c.GetEncoding())
	case c.GetCertSource() != cpb.Certificate_CERT_SOURCE_UNSPECIFIED:
		return "", status.Errorf(codes.Unimplemented, "the gateway has no certificate of the source %v", c.GetCertSource())
	}
	raw := c.GetRawCertificate()
	if len(raw) == 0 {
		raw = c.GetCertificate() //nolint:staticcheck // the field before raw_certificate
	}
	if _, err := parseCerts(string(raw)); err != nil {
		return "", status.Errorf(codes.InvalidArgument, "a certificate: %v", err)
	}
	return string(raw), nil
}

// trustEntity reads a trust bundle given as a chain of certificates.
func trustEntity(chain *cpb.CertificateChain) (*entity, error) {
	var text strings.Builder
	for c := chain; c != nil; c = c.GetParent() {
		raw, err := certificatePEM(c.GetCertificate())
		if err != nil {
			return nil, err
		}
		text.WriteString(raw)
	}
	return &entity{PEM: text.String()}, nil
}

// trustBlockEntity reads a trust bundle given as one block of text: PEM
// certificates. A PKCS#7 block is not read.
func trustBlockEntity(b *cpb.TrustBundle) (*entity, error) {
	if _, err := parseCerts(b.GetPkcs7Block()); err != nil {
		return nil, status.Errorf(codes.InvalidArgument, "the trust bundle is read as PEM certificates: %v", err)
	}
	return &entity{PEM: b.GetPkcs7Block()}, nil
}

// crlEntity reads a CRL bundle, whose CRLs are each signed by a CA of
// trust.
func crlEntity(b *cpb.CertificateRevocationListBundle, trust *entity) (*entity, error) {
	if trust == nil {
		return nil, status.Error(codes.FailedPrecondition, "a CRL bundle needs a trust bundle to check its signatures")
	}
	cas, err := parseCerts(trust.PEM)
	if err != nil {
		return nil, status.Error(codes.Internal, err.Error())
	}
	var text strings.Builder
	for _, l := range b.GetCertificateRevocationLists() {
		if !x509PEM(l.GetType(), l.GetEncoding()) {
			return nil, status.Error(codes.InvalidArgument, "the gateway takes X.509 CRLs in PEM")
		}
		crls, err := parseCRLs(string(l.GetCertificateRevocationList()))
		if err != nil {
			return nil, status.Errorf(codes.InvalidArgument, "a CRL: %v", err)
		}
		for _, crl := range crls {
			if !signedByOne(crl, cas) {
				return nil, status.Errorf(codes.InvalidArgument, "the CRL of %s is signed by no CA of the trust bundle", crl.Issuer)
			}
		}
		text.Write(l.GetCertificateRevocationList())
	}
	if text.Len() == 0 {
		return nil, status.Error(codes.InvalidArgument, "the CRL bundle holds no CRL")
	}
	return &entity{PEM: text.String()}, nil
}

func signedByOne(crl *x509.RevocationList, cas []*x509.Certificate) bool {
	for _, ca := range cas {
		if crl.CheckSignatureFrom(ca) == nil {
			return true
		}
	}
	return false
}

// x509PEM tells whether a type and an encoding are X.509 and PEM, which
// they are when not given.
func x509PEM(t cpb.CertificateType, e cpb.CertificateEncoding) bool {
	return (t == cpb.CertificateType_CERTIFICATE_TYPE_X509 || t == cpb.CertificateType_CERTIFICATE_TYPE_UNSPECIFIED) &&
		(e == cpb.CertificateEncoding_CERTIFICATE_ENCODING_PEM || e == cpb.CertificateEncoding_CERTIFICATE_ENCODING_UNSPECIFIED)
}
