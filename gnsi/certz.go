package gnsi

import (
	"context"
	"crypto"
	"crypto/tls"
	"errors"
	"io"
	"maps"
	"regexp"
	"slices"
	"sync"

	cpb "github.com/openconfig/gnsi/certz"
	"github.com/uubk/gnxi-kit/v2/store"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// certzFile holds the profiles and what was rotated of them. Of the
// certificate and the trust bundle of system_default_profile it holds the
// version alone: they are kept where TLS.Location says.
const certzFile = "certz.json"

// profileIDRE is an ID of a profile the gateway takes.
var profileIDRE = regexp.MustCompile(`^[A-Za-z0-9._-]{1,64}$`)

// TLS is the server TLS of the gateway as its flags give it, the start of
// the profile system_default_profile.
type TLS struct {
	// Config holds the certificate, and how a client certificate is
	// asked for.
	Config *tls.Config
	// ClientCAs is the PEM of Config.ClientCAs; nil when the gateway
	// authenticates no client certificate.
	ClientCAs []byte
	// VerifyWithCAs checks the connection once Certz installs the first
	// client CAs on a server that starts without them.
	VerifyWithCAs func(tls.ConnectionState) error
	// Location is where the certificate, its key and ClientCAs were read
	// from, and where Certz keeps what it rotates of them.
	Location store.TLS
}

// certificates are the SSL profiles; system_default_profile is the
// gateway's server TLS. Each new connection takes the profile in force.
type certificates struct {
	files files
	// base is the server TLS of the flags, nil for none, and location
	// where its certificate, key and client CAs are kept.
	base          *tls.Config
	location      store.TLS
	verifyWithCAs func(tls.ConnectionState) error
	// single restricts rotations to the gateway's profile.
	single bool

	// busy is held by the one Rotate, AddProfile or DeleteProfile in
	// progress.
	busy sync.Mutex

	mu       sync.Mutex
	profiles map[string]profile
	served   served
}

// newCertificates starts the default profile from t, nil without TLS, and
// lays over it what was rotated.
func newCertificates(ctx context.Context, f files, t *TLS) (*certificates, []string, error) {
	c := &certificates{files: f, profiles: map[string]profile{}}
	start := profile{}
	if t != nil {
		if t.Config == nil || len(t.Config.Certificates) == 0 {
			return nil, nil, errors.New("base TLS needs a server certificate")
		}
		c.base, c.location, c.verifyWithCAs = t.Config, t.Location, t.VerifyWithCAs
		if c.location.Cert.Store == nil {
			return nil, nil, errors.New("base TLS needs the location it was read from")
		}
		cert, err := fromTLS(t.Config.Certificates[0])
		if err != nil {
			return nil, nil, err
		}
		start.Cert = cert
		if t.ClientCAs != nil {
			start.Trust = &entity{PEM: string(t.ClientCAs), flags: true}
		}
	}
	var kept map[string]profile
	if _, err := f.load(ctx, certzFile, &kept); err != nil {
		return nil, nil, err
	}
	var notes []string
	d := kept[defaultProfile]
	start.CRL = d.CRL
	if d.CRL != nil && start.Trust == nil {
		notes = append(notes, "the gateway does not use the CRL bundle Certz rotated of "+defaultProfile+": it authenticates no client certificate")
	}
	// A certificate or trust bundle that is still the one Certz wrote has
	// its version; one replaced since has none.
	for _, k := range []kind{kindCert, kindTrust} {
		e, was := *start.slot(k), *d.slot(k)
		switch {
		case e == nil || was == nil:
		case was.SHA256 == digest(e.PEM):
			e.Version, e.CreatedOn, e.flags = was.Version, was.CreatedOn, false
		default:
			notes = append(notes, "the "+k.String()+" of "+defaultProfile+" changed since Certz rotated it to the version "+was.Version+": its version is unknown")
		}
	}
	maps.Copy(c.profiles, kept)
	c.profiles[defaultProfile] = start
	if err := c.put(defaultProfile, start); err != nil {
		return nil, nil, err
	}
	return c, notes, nil
}

// serverConfig is the server TLS that takes the default profile in force
// at each handshake.
func (c *certificates) serverConfig() *tls.Config {
	return &tls.Config{
		MinVersion: tls.VersionTLS12,
		GetConfigForClient: func(*tls.ClientHelloInfo) (*tls.Config, error) {
			c.mu.Lock()
			s := c.served
			c.mu.Unlock()
			cfg := c.base.Clone()
			cfg.Certificates = []tls.Certificate{*s.cert}
			if s.trust == nil {
				return cfg, nil
			}
			cfg.ClientCAs = s.trust
			switch cfg.ClientAuth {
			case tls.RequireAnyClientCert, tls.RequireAndVerifyClientCert:
				cfg.ClientAuth = tls.RequireAndVerifyClientCert
			default:
				cfg.ClientAuth = tls.VerifyClientCertIfGiven
			}
			if len(s.crls) > 0 || c.verifyWithCAs != nil {
				// Also for a resumed session.
				baseVerify := cfg.VerifyConnection
				cfg.VerifyConnection = func(cs tls.ConnectionState) error {
					for _, verify := range []func(tls.ConnectionState) error{baseVerify, c.verifyWithCAs} {
						if verify != nil {
							if err := verify(cs); err != nil {
								return err
							}
						}
					}
					return s.revoked(cs.VerifiedChains)
				}
			}
			return cfg, nil
		},
	}
}

func (c *certificates) profile(id string) (profile, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	p, ok := c.profiles[id]
	return p, ok
}

// put puts p in force as the profile of the id.
func (c *certificates) put(id string, p profile) error {
	var s served
	if id == defaultProfile && c.base != nil {
		var err error
		if s, err = p.served(); err != nil {
			return status.Errorf(codes.InvalidArgument, "the profile: %v", err)
		}
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.profiles[id] = p
	if s.cert != nil {
		c.served = s
	}
	return nil
}

// save keeps the profiles: the certificate, its key and the trust bundle
// of system_default_profile where they were read from, the versions of
// these and the rest in certzFile. A restart that finds them changed
// takes them without the version.
func (c *certificates) save(ctx context.Context) error {
	c.mu.Lock()
	kept := map[string]profile{}
	for id, p := range c.profiles {
		kept[id] = p.kept()
	}
	c.mu.Unlock()
	if c.base != nil {
		d := kept[defaultProfile]
		var cert, key, trust []byte
		if d.Cert != nil {
			cert, key = []byte(d.Cert.PEM), []byte(d.Cert.Key)
		}
		if d.Trust != nil {
			trust = []byte(d.Trust.PEM)
		}
		if err := c.location.Save(context.WithoutCancel(ctx), cert, key, trust); err != nil {
			return status.Errorf(codes.Internal, "the certificate of the gateway cannot be kept: %v", err)
		}
		d.Cert, d.Trust = d.Cert.version(), d.Trust.version()
		kept[defaultProfile] = d
	}
	if err := c.files.save(ctx, certzFile, kept); err != nil {
		return status.Errorf(codes.Internal, "the profiles cannot be kept: %v", err)
	}
	return nil
}

// upload is the profile p with the entities of up laid over it. key is
// the key generated with a CSR of the stream, nil for none.
func (c *certificates) upload(id string, p profile, up *cpb.UploadRequest, key crypto.Signer, force bool) (profile, error) {
	given := map[kind]bool{}
	var crls []*cpb.Entity
	if c.single && len(up.GetEntities()) == 0 {
		return p, status.Error(codes.InvalidArgument, "empty upload")
	}
	for _, e := range up.GetEntities() {
		if c.single {
			var err error
			if e, err = serverEntity(e); err != nil {
				return p, err
			}
			clear(given)
		}
		var k kind
		var next *entity
		var err error
		switch x := e.GetEntity().(type) {
		case *cpb.Entity_CertificateChain:
			k = kindCert
			next, err = certificateEntity(x.CertificateChain, key)
		case *cpb.Entity_TrustBundle:
			k = kindTrust
			next, err = trustEntity(x.TrustBundle)
		case *cpb.Entity_TrustBundlePkcs7:
			k = kindTrust
			next, err = trustBlockEntity(x.TrustBundlePkcs7)
		case *cpb.Entity_TrustBundlePcks7:
			k = kindTrust
			next, err = trustBlockEntity(x.TrustBundlePcks7) //nolint:staticcheck // as above
		case *cpb.Entity_CertificateRevocationListBundle:
			crls = append(crls, e)
			continue
		case *cpb.Entity_ExistingEntity:
			k, next, err = c.existing(x.ExistingEntity)
		case *cpb.Entity_AuthenticationPolicy:
			return p, status.Error(codes.Unimplemented, "the gateway takes no authentication policy")
		default:
			return p, status.Error(codes.InvalidArgument, "an entity holds nothing")
		}
		if err != nil {
			return p, err
		}
		if err := place(&p, k, next, e, given, force); err != nil {
			return p, err
		}
	}
	for _, e := range crls {
		next, err := crlEntity(e.GetCertificateRevocationListBundle(), p.Trust)
		if err != nil {
			return p, err
		}
		if err := place(&p, kindCRL, next, e, given, force); err != nil {
			return p, err
		}
	}
	if id == defaultProfile && c.base == nil && len(given) != 0 {
		return p, status.Error(codes.FailedPrecondition, "the gateway has no TLS profile to rotate")
	}
	return p, nil
}

// place puts next in p as the entity of its kind, which may come once in
// an upload, unless the entity in its place has the version of e.
func place(p *profile, k kind, next *entity, e *cpb.Entity, given map[kind]bool, force bool) error {
	if given[k] {
		return status.Error(codes.InvalidArgument, "an upload gives each of the certificate, the trust bundle and the CRL bundle once")
	}
	given[k] = true
	slot := p.slot(k)
	if old := *slot; old != nil && !old.flags && old.Version == e.GetVersion() && !force {
		return status.Errorf(codes.AlreadyExists, "the version %q is in place", e.GetVersion())
	}
	next.Version, next.CreatedOn = e.GetVersion(), e.GetCreatedOn()
	*slot = next
	return nil
}

// existingKinds are the kinds of the entity types an upload may copy.
var existingKinds = map[cpb.ExistingEntity_EntityType]kind{
	cpb.ExistingEntity_ENTITY_TYPE_CERTIFICATE_CHAIN:                  kindCert,
	cpb.ExistingEntity_ENTITY_TYPE_TRUST_BUNDLE:                       kindTrust,
	cpb.ExistingEntity_ENTITY_TYPE_CERTIFICATE_REVOCATION_LIST_BUNDLE: kindCRL,
}

// existing is the entity of another profile an upload names, and its
// kind.
func (c *certificates) existing(x *cpb.ExistingEntity) (kind, *entity, error) {
	from, ok := c.profile(x.GetSslProfileId())
	if !ok {
		return 0, nil, status.Errorf(codes.NotFound, "no profile %q", x.GetSslProfileId())
	}
	k, ok := existingKinds[x.GetEntityType()]
	switch {
	case x.GetEntityType() == cpb.ExistingEntity_ENTITY_TYPE_AUTHENTICATION_POLICY:
		return 0, nil, status.Error(codes.Unimplemented, "the gateway takes no authentication policy")
	case !ok:
		return 0, nil, status.Error(codes.InvalidArgument, "an existing entity names no type")
	}
	src := *from.slot(k)
	if src == nil {
		return 0, nil, status.Errorf(codes.FailedPrecondition, "the profile %q has no entity of the type %v", x.GetSslProfileId(), x.GetEntityType())
	}
	copied := *src
	copied.flags = false
	return k, &copied, nil
}

type certzServer struct {
	cpb.UnimplementedCertzServer
	c *certificates
}

// Rotate rotates what an upload gives of one profile: in force at once,
// for the client to test with a new connection, and kept once finalized;
// a stream that ends before puts the profile before back.
func (z *certzServer) Rotate(stream grpc.BidiStreamingServer[cpb.RotateCertificateRequest, cpb.RotateCertificateResponse]) error {
	c := z.c
	if !c.busy.TryLock() {
		return errBusy
	}
	defer c.busy.Unlock()
	var id string
	var before profile
	var key crypto.Signer
	uploaded := false
	defer func() {
		if uploaded {
			_ = c.put(id, before)
		}
	}()
	for {
		req, err := stream.Recv()
		switch {
		case errors.Is(err, io.EOF) && uploaded:
			return status.Error(codes.Aborted, "the stream ended without finalize_rotation: the profile before is back in force")
		case errors.Is(err, io.EOF) && c.single:
			return status.Error(codes.Aborted, "the stream ended without finalize_rotation")
		case errors.Is(err, io.EOF):
			return nil
		case err != nil:
			return err
		case req.GetSslProfileId() == "":
			return status.Error(codes.InvalidArgument, "a request of Rotate names its ssl_profile_id")
		case id == "":
			id = req.GetSslProfileId()
			var ok bool
			if before, ok = c.profile(id); !ok {
				return status.Errorf(codes.NotFound, "no profile %q", id)
			}
		case req.GetSslProfileId() != id:
			return status.Error(codes.InvalidArgument, "a Rotate rotates one profile")
		}
		switch r := req.GetRotateRequest().(type) {
		case *cpb.RotateCertificateRequest_GenerateCsr:
			if uploaded && !c.single {
				return status.Error(codes.InvalidArgument, "a CSR after the upload")
			}
			if len(r.GenerateCsr.GetIntegrities()) > 0 && !c.single {
				return status.Error(codes.Unimplemented, "the gateway has no integrity measurements")
			}
			var csr []byte
			if key, csr, err = generateCSR(r.GenerateCsr.GetParams()); err != nil {
				return err
			}
			resp := &cpb.GenerateCSRResponse{CertificateSigningRequest: &cpb.CertificateSigningRequest{
				Type: cpb.CertificateType_CERTIFICATE_TYPE_X509, Encoding: cpb.CertificateEncoding_CERTIFICATE_ENCODING_PEM, CertificateSigningRequest: csr,
			}}
			if err := stream.Send(&cpb.RotateCertificateResponse{RotateResponse: &cpb.RotateCertificateResponse_GeneratedCsr{GeneratedCsr: resp}}); err != nil {
				return err
			}
		case *cpb.RotateCertificateRequest_Certificates:
			if uploaded && !c.single {
				return status.Error(codes.InvalidArgument, "a Rotate uploads once")
			}
			current, _ := c.profile(id)
			next, err := c.upload(id, current, r.Certificates, key, req.GetForceOverwrite())
			if err != nil {
				return err
			}
			if err := c.put(id, next); err != nil {
				return err
			}
			uploaded = true
			if err := stream.Send(&cpb.RotateCertificateResponse{RotateResponse: &cpb.RotateCertificateResponse_Certificates{Certificates: &cpb.UploadResponse{}}}); err != nil {
				return err
			}
		case *cpb.RotateCertificateRequest_FinalizeRotation:
			if !uploaded {
				return status.Error(codes.FailedPrecondition, "finalize_rotation before an upload")
			}
			if err := c.save(stream.Context()); err != nil {
				return err
			}
			uploaded = false
			return nil
		default:
			return status.Error(codes.InvalidArgument, "a request of Rotate holds generate_csr, certificates or finalize_rotation")
		}
	}
}

var errBusy = status.Error(codes.Unavailable, "another Rotate, AddProfile or DeleteProfile is in progress")

// AddProfile adds an empty profile, which no service of the gateway uses.
func (z *certzServer) AddProfile(ctx context.Context, req *cpb.AddProfileRequest) (*cpb.AddProfileResponse, error) {
	c, id := z.c, req.GetSslProfileId()
	if c.single {
		if id == defaultProfile {
			return nil, status.Error(codes.AlreadyExists, "the profile exists")
		}
		return nil, status.Error(codes.Unimplemented, "only the server profile is supported")
	}
	if !profileIDRE.MatchString(id) {
		return nil, status.Errorf(codes.InvalidArgument, "the profile ID %q is not 1 to 64 letters, digits, '.', '_' or '-'", id)
	}
	if !c.busy.TryLock() {
		return nil, errBusy
	}
	defer c.busy.Unlock()
	if _, ok := c.profile(id); ok {
		return nil, status.Errorf(codes.AlreadyExists, "the profile %q exists", id)
	}
	_ = c.put(id, profile{})
	if err := c.save(ctx); err != nil {
		c.drop(id)
		return nil, err
	}
	return &cpb.AddProfileResponse{}, nil
}

// DeleteProfile deletes a profile other than system_default_profile.
func (z *certzServer) DeleteProfile(ctx context.Context, req *cpb.DeleteProfileRequest) (*cpb.DeleteProfileResponse, error) {
	c, id := z.c, req.GetSslProfileId()
	if id == defaultProfile {
		return nil, status.Errorf(codes.FailedPrecondition, "%s is the profile of the gateway's server and stays", defaultProfile)
	}
	if !c.busy.TryLock() {
		return nil, errBusy
	}
	defer c.busy.Unlock()
	p, ok := c.profile(id)
	if !ok {
		return nil, status.Errorf(codes.NotFound, "no profile %q", id)
	}
	c.drop(id)
	if err := c.save(ctx); err != nil {
		_ = c.put(id, p)
		return nil, err
	}
	return &cpb.DeleteProfileResponse{}, nil
}

func (c *certificates) drop(id string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.profiles, id)
}

func (z *certzServer) GetProfileList(context.Context, *cpb.GetProfileListRequest) (*cpb.GetProfileListResponse, error) {
	z.c.mu.Lock()
	defer z.c.mu.Unlock()
	return &cpb.GetProfileListResponse{SslProfileIds: slices.Sorted(maps.Keys(z.c.profiles))}, nil
}

func (z *certzServer) CanGenerateCSR(_ context.Context, req *cpb.CanGenerateCSRRequest) (*cpb.CanGenerateCSRResponse, error) {
	_, ok := suites[req.GetParams().GetCsrSuite()]
	return &cpb.CanGenerateCSRResponse{CanGenerate: ok && (z.c.single || req.GetParams().GetCommonName() != "")}, nil
}
