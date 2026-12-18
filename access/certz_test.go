package access_test

import (
	"bytes"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"io"
	"math/big"
	"testing"
	"time"

	cp "github.com/openconfig/gnsi/certz"
	"github.com/uubk/gnxi-kit/v2/access"
	"github.com/uubk/gnxi-kit/v2/auth"
	"github.com/uubk/gnxi-kit/v2/gnmitest"
	"github.com/uubk/gnxi-kit/v2/gnsi"
	"github.com/uubk/gnxi-kit/v2/store"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func TestFirstClientTrust(t *testing.T) {
	ca, client, key := authority(t)
	_, untrusted, _ := authority(t)
	caPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: ca.Raw})
	trust := &cp.Entity{Version: "v1", Entity: &cp.Entity_TrustBundle{TrustBundle: &cp.CertificateChain{Certificate: &cp.Certificate{
		Type: cp.CertificateType_CERTIFICATE_TYPE_X509, Encoding: cp.CertificateEncoding_CERTIFICATE_ENCODING_PEM,
		CertificateType: &cp.Certificate_RawCertificate{RawCertificate: caPEM},
	}}}}
	der, err := x509.CreateRevocationList(rand.Reader, &x509.RevocationList{
		Number: big.NewInt(1), ThisUpdate: time.Now(), NextUpdate: time.Now().Add(time.Hour),
		RevokedCertificateEntries: []x509.RevocationListEntry{{SerialNumber: big.NewInt(2), RevocationTime: time.Now()}},
	}, ca, key)
	if err != nil {
		t.Fatal(err)
	}
	crl := &cp.Entity{Version: "v1", Entity: &cp.Entity_CertificateRevocationListBundle{CertificateRevocationListBundle: &cp.CertificateRevocationListBundle{
		CertificateRevocationLists: []*cp.CertificateRevocationList{{CertificateRevocationList: pem.EncodeToMemory(&pem.Block{Type: "X509 CRL", Bytes: der})}},
	}}}
	for _, tc := range []struct {
		name            string
		single, require bool
	}{{"full", false, false}, {"full required", false, true}, {"single", true, false}, {"single required", true, true}} {
		t.Run(tc.name, func(t *testing.T) {
			dir, secrets := t.TempDir(), store.Dir(t.TempDir())
			ctx := t.Context()
			start := func() (cp.CertzClient, *tls.Config, gnsi.TLS) {
				base, err := load(t, dir, access.TLSOptions{RequireCert: tc.require})
				if err != nil {
					t.Fatal(err)
				}
				if tc.single {
					z, cfg, err := gnsi.ServerProfile(ctx, secrets, base)
					if err != nil {
						t.Fatal(err)
					}
					return cp.NewCertzClient(gnmitest.ServeRPC(t, func(s grpc.ServiceRegistrar) { cp.RegisterCertzServer(s, z) })), cfg, base
				}
				s, err := gnsi.New(ctx, gnsi.Options{Secrets: secrets, Settings: secrets, TLS: &base})
				if err != nil {
					t.Fatal(err)
				}
				s.Bind(auth.New(auth.Options{}))
				return cp.NewCertzClient(gnmitest.ServeRPC(t, s.Register)), s.ServerTLS(), base
			}
			z, cfg, base := start()
			roots := x509.NewCertPool()
			roots.AddCert(base.Config.Certificates[0].Leaf)
			check := func(active, revoked bool) {
				t.Helper()
				current, err := cfg.GetConfigForClient(nil)
				if err != nil {
					t.Fatal(err)
				}
				want := tls.NoClientCert
				if active {
					want = tls.VerifyClientCertIfGiven
				}
				if (current.ClientCAs != nil) != active || current.ClientAuth != want {
					t.Fatalf("trust active = %t: %v", active, current.ClientAuth)
				}
				if err := handshake(t, cfg, roots, "localhost", &untrusted); (err != nil) != active {
					t.Fatalf("untrusted certificate: %v", err)
				}
				if err := handshake(t, cfg, roots, "localhost", nil); (err != nil) != (active && tc.require) {
					t.Fatalf("without certificate: %v", err)
				}
				if err := handshake(t, cfg, roots, "localhost", &client); (err != nil) != revoked {
					t.Fatalf("with certificate, revoked = %t: %v", revoked, err)
				}
			}
			const id = "system_default_profile"
			for _, step := range []struct{ revoke, finalize bool }{{false, false}, {true, false}, {true, true}} {
				check(false, false)
				entities := []*cp.Entity{trust}
				if step.revoke {
					entities = append(entities, crl)
				}
				r, err := z.Rotate(ctx)
				if err != nil {
					t.Fatal(err)
				}
				if err := r.Send(&cp.RotateCertificateRequest{SslProfileId: id, RotateRequest: &cp.RotateCertificateRequest_Certificates{Certificates: &cp.UploadRequest{Entities: entities}}}); err != nil {
					t.Fatal(err)
				}
				if _, err := r.Recv(); err != nil {
					t.Fatal(err)
				}
				check(true, step.revoke)
				if _, _, raw, err := base.Location.Load(ctx); err != nil || raw != nil {
					t.Fatalf("trust persisted before finalize: %v", err)
				}
				if step.finalize {
					if err := r.Send(&cp.RotateCertificateRequest{SslProfileId: id, RotateRequest: &cp.RotateCertificateRequest_FinalizeRotation{FinalizeRotation: &cp.FinalizeRequest{}}}); err != nil {
						t.Fatal(err)
					}
				}
				if err := r.CloseSend(); err != nil {
					t.Fatal(err)
				}
				_, err = r.Recv()
				if step.finalize && !errors.Is(err, io.EOF) || !step.finalize && status.Code(err) != codes.Aborted {
					t.Fatal(err)
				}
			}
			_, cfg, base = start()
			if !bytes.Equal(base.ClientCAs, caPEM) {
				t.Fatal("missing trust after restart")
			}
			check(true, true)
		})
	}
}
