package gnsi

import (
	"crypto"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"net"
	"net/url"

	cpb "github.com/openconfig/gnsi/certz"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// suite is a key and a signature algorithm of a CSR.
type suite struct {
	newKey func() (crypto.Signer, error)
	sig    x509.SignatureAlgorithm
}

func rsaKey(bits int) func() (crypto.Signer, error) {
	return func() (crypto.Signer, error) { return rsa.GenerateKey(rand.Reader, bits) }
}

func ecKey(c elliptic.Curve) func() (crypto.Signer, error) {
	return func() (crypto.Signer, error) { return ecdsa.GenerateKey(c, rand.Reader) }
}

// suites are the suites of CSR the gateway generates: all that gNSI lists.
var suites = map[cpb.CSRSuite]suite{
	cpb.CSRSuite_CSRSUITE_X509_KEY_TYPE_RSA_2048_SIGNATURE_ALGORITHM_SHA_2_256:         {rsaKey(2048), x509.SHA256WithRSA},
	cpb.CSRSuite_CSRSUITE_X509_KEY_TYPE_RSA_2048_SIGNATURE_ALGORITHM_SHA_2_384:         {rsaKey(2048), x509.SHA384WithRSA},
	cpb.CSRSuite_CSRSUITE_X509_KEY_TYPE_RSA_2048_SIGNATURE_ALGORITHM_SHA_2_512:         {rsaKey(2048), x509.SHA512WithRSA},
	cpb.CSRSuite_CSRSUITE_X509_KEY_TYPE_RSA_3072_SIGNATURE_ALGORITHM_SHA_2_256:         {rsaKey(3072), x509.SHA256WithRSA},
	cpb.CSRSuite_CSRSUITE_X509_KEY_TYPE_RSA_3072_SIGNATURE_ALGORITHM_SHA_2_384:         {rsaKey(3072), x509.SHA384WithRSA},
	cpb.CSRSuite_CSRSUITE_X509_KEY_TYPE_RSA_3072_SIGNATURE_ALGORITHM_SHA_2_512:         {rsaKey(3072), x509.SHA512WithRSA},
	cpb.CSRSuite_CSRSUITE_X509_KEY_TYPE_RSA_4096_SIGNATURE_ALGORITHM_SHA_2_256:         {rsaKey(4096), x509.SHA256WithRSA},
	cpb.CSRSuite_CSRSUITE_X509_KEY_TYPE_RSA_4096_SIGNATURE_ALGORITHM_SHA_2_384:         {rsaKey(4096), x509.SHA384WithRSA},
	cpb.CSRSuite_CSRSUITE_X509_KEY_TYPE_RSA_4096_SIGNATURE_ALGORITHM_SHA_2_512:         {rsaKey(4096), x509.SHA512WithRSA},
	cpb.CSRSuite_CSRSUITE_X509_KEY_TYPE_ECDSA_PRIME256V1_SIGNATURE_ALGORITHM_SHA_2_256: {ecKey(elliptic.P256()), x509.ECDSAWithSHA256},
	cpb.CSRSuite_CSRSUITE_X509_KEY_TYPE_ECDSA_PRIME256V1_SIGNATURE_ALGORITHM_SHA_2_384: {ecKey(elliptic.P256()), x509.ECDSAWithSHA384},
	cpb.CSRSuite_CSRSUITE_X509_KEY_TYPE_ECDSA_PRIME256V1_SIGNATURE_ALGORITHM_SHA_2_512: {ecKey(elliptic.P256()), x509.ECDSAWithSHA512},
	cpb.CSRSuite_CSRSUITE_X509_KEY_TYPE_ECDSA_SECP384R1_SIGNATURE_ALGORITHM_SHA_2_256:  {ecKey(elliptic.P384()), x509.ECDSAWithSHA256},
	cpb.CSRSuite_CSRSUITE_X509_KEY_TYPE_ECDSA_SECP384R1_SIGNATURE_ALGORITHM_SHA_2_384:  {ecKey(elliptic.P384()), x509.ECDSAWithSHA384},
	cpb.CSRSuite_CSRSUITE_X509_KEY_TYPE_ECDSA_SECP384R1_SIGNATURE_ALGORITHM_SHA_2_512:  {ecKey(elliptic.P384()), x509.ECDSAWithSHA512},
	cpb.CSRSuite_CSRSUITE_X509_KEY_TYPE_ECDSA_SECP521R1_SIGNATURE_ALGORITHM_SHA_2_256:  {ecKey(elliptic.P521()), x509.ECDSAWithSHA256},
	cpb.CSRSuite_CSRSUITE_X509_KEY_TYPE_ECDSA_SECP521R1_SIGNATURE_ALGORITHM_SHA_2_384:  {ecKey(elliptic.P521()), x509.ECDSAWithSHA384},
	cpb.CSRSuite_CSRSUITE_X509_KEY_TYPE_ECDSA_SECP521R1_SIGNATURE_ALGORITHM_SHA_2_512:  {ecKey(elliptic.P521()), x509.ECDSAWithSHA512},
	cpb.CSRSuite_CSRSUITE_X509_KEY_TYPE_EDDSA_ED25519: {func() (crypto.Signer, error) {
		_, k, err := ed25519.GenerateKey(rand.Reader)
		return k, err
	}, x509.PureEd25519},
}

// generateCSR makes a key and a CSR of the parameters, as PEM.
func generateCSR(p *cpb.CSRParams) (crypto.Signer, []byte, error) {
	s, ok := suites[p.GetCsrSuite()]
	switch {
	case !ok:
		return nil, nil, status.Errorf(codes.InvalidArgument, "the gateway generates no CSR of the suite %v", p.GetCsrSuite())
	case p.GetCommonName() == "":
		return nil, nil, status.Error(codes.InvalidArgument, "a CSR needs a common name")
	}
	tmpl := &x509.CertificateRequest{
		SignatureAlgorithm: s.sig,
		Subject: pkix.Name{
			CommonName: p.GetCommonName(), Country: nonEmpty(p.GetCountry()), Province: nonEmpty(p.GetState()),
			Locality: nonEmpty(p.GetCity()), Organization: nonEmpty(p.GetOrganization()), OrganizationalUnit: nonEmpty(p.GetOrganizationalUnit()),
		},
		DNSNames:       p.GetSan().GetDns(),
		EmailAddresses: append(nonEmpty(p.GetEmailId()), p.GetSan().GetEmails()...),
	}
	for _, text := range append(nonEmpty(p.GetIpAddress()), p.GetSan().GetIps()...) {
		ip := net.ParseIP(text)
		if ip == nil {
			return nil, nil, status.Errorf(codes.InvalidArgument, "%q is no IP address", text)
		}
		tmpl.IPAddresses = append(tmpl.IPAddresses, ip)
	}
	for _, text := range p.GetSan().GetUris() {
		u, err := url.Parse(text)
		if err != nil {
			return nil, nil, status.Errorf(codes.InvalidArgument, "%q is no URI", text)
		}
		tmpl.URIs = append(tmpl.URIs, u)
	}
	key, err := s.newKey()
	if err != nil {
		return nil, nil, status.Error(codes.Internal, err.Error())
	}
	der, err := x509.CreateCertificateRequest(rand.Reader, tmpl, key)
	if err != nil {
		return nil, nil, status.Errorf(codes.InvalidArgument, "the CSR: %v", err)
	}
	return key, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE REQUEST", Bytes: der}), nil
}

func nonEmpty(s string) []string {
	if s == "" {
		return nil
	}
	return []string{s}
}
