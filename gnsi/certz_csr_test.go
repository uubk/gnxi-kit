package gnsi

import (
	"crypto/x509"
	"encoding/pem"
	"testing"

	cpb "github.com/openconfig/gnsi/certz"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func TestGenerateCSR(t *testing.T) {
	san := &cpb.V3ExtensionSAN{Dns: []string{"gw.example"}, Ips: []string{"2001:db8::1"}, Uris: []string{"spiffe://example/gw"}}
	for _, c := range []struct {
		suite cpb.CSRSuite
		sig   x509.SignatureAlgorithm
	}{
		{cpb.CSRSuite_CSRSUITE_X509_KEY_TYPE_RSA_2048_SIGNATURE_ALGORITHM_SHA_2_384, x509.SHA384WithRSA},
		{cpb.CSRSuite_CSRSUITE_X509_KEY_TYPE_ECDSA_SECP521R1_SIGNATURE_ALGORITHM_SHA_2_512, x509.ECDSAWithSHA512},
		{cpb.CSRSuite_CSRSUITE_X509_KEY_TYPE_EDDSA_ED25519, x509.PureEd25519},
	} {
		_, raw, err := generateCSR(&cpb.CSRParams{CsrSuite: c.suite, CommonName: "gw", Organization: "GECO", IpAddress: "192.0.2.1", San: san})
		if err != nil {
			t.Fatalf("%v: %v", c.suite, err)
		}
		b, _ := pem.Decode(raw)
		csr, err := x509.ParseCertificateRequest(b.Bytes)
		if err != nil || csr.CheckSignature() != nil {
			t.Fatalf("%v: %v", c.suite, err)
		}
		if csr.SignatureAlgorithm != c.sig || csr.Subject.CommonName != "gw" || csr.Subject.Organization[0] != "GECO" ||
			len(csr.IPAddresses) != 2 || csr.DNSNames[0] != "gw.example" || csr.URIs[0].String() != "spiffe://example/gw" {
			t.Errorf("%v: %v %v %v %v %v", c.suite, csr.SignatureAlgorithm, csr.Subject, csr.IPAddresses, csr.DNSNames, csr.URIs)
		}
	}
	for name, p := range map[string]*cpb.CSRParams{
		"no suite":       {CommonName: "gw"},
		"no common name": {CsrSuite: cpb.CSRSuite_CSRSUITE_X509_KEY_TYPE_EDDSA_ED25519},
		"no IP address":  {CsrSuite: cpb.CSRSuite_CSRSUITE_X509_KEY_TYPE_EDDSA_ED25519, CommonName: "gw", IpAddress: "gw.example"},
	} {
		if _, _, err := generateCSR(p); status.Code(err) != codes.InvalidArgument {
			t.Errorf("%s: %v", name, err)
		}
	}
}
