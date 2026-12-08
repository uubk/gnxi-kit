// Package auth authenticates the callers of a gRPC server and authorizes
// their calls. A caller is known by a client certificate the TLS handshake
// verified, by a bearer token, or by a user name and password, the last two
// sent as metadata with each call and looked up in a credentials file
// (Store). Each caller has a role, and each method of a service states the
// role it needs; a method that states none is refused. A call of a
// targeted method is for one of the targets of a gateway, which the
// service learns from the request: the gate checks the method when the
// call comes in, and the target when the service calls Target.
package auth

import (
	"context"
	"crypto/x509"
	"fmt"
	"log/slog"
	"strings"
	"sync/atomic"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/peer"
	"google.golang.org/grpc/status"
)

// Role is what a caller may do. A role includes the roles below it.
type Role int

const (
	// ReadOnly reads: Capabilities, Get and Subscribe of gNMI.
	ReadOnly Role = iota + 1
	// ReadWrite also changes the router: Set of gNMI.
	ReadWrite
	// Admin also replaces the router's software and reboots it: SetPackage
	// and Reboot of gNOI System, Activate of gNOI OS.
	Admin
)

// Names of the roles, as the credentials file and the flags spell them.
const (
	nameReadOnly  = "read-only"
	nameReadWrite = "read-write"
	nameAdmin     = "admin"
)

func (r Role) String() string {
	switch r {
	case ReadOnly:
		return nameReadOnly
	case ReadWrite:
		return nameReadWrite
	case Admin:
		return nameAdmin
	}
	return "none"
}

// ParseRole reads the name of a role.
func ParseRole(s string) (Role, error) {
	switch s {
	case nameReadOnly:
		return ReadOnly, nil
	case nameReadWrite:
		return ReadWrite, nil
	case nameAdmin:
		return Admin, nil
	}
	return 0, fmt.Errorf("the roles are %s, %s and %s", nameReadOnly, nameReadWrite, nameAdmin)
}

// Ways a caller is known, as logs name them.
const (
	MethodNone        = "none"
	MethodCertificate = "certificate"
	MethodToken       = "token"
	MethodPassword    = "password"
)

// Metadata keys of the credentials of a call: the bearer token as grpc-go's
// oauth credentials and gnmic --token send it, and the user name and password
// of the gNMI convention, as gnmic -u/-p and Telegraf send them.
const (
	mdAuthorization = "authorization"
	mdUsername      = "username"
	mdPassword      = "password"
	schemeBearer    = "bearer"
)

// TargetKey is the metadata that names the target of a call. An
// authorization policy matches the target the gateway resolved under this
// header, never what the caller sent.
const TargetKey = "x-gnoi-target"

// Identity is an authenticated caller.
type Identity struct {
	// Name is the name of its line in the credentials file, or the subject
	// of its certificate; empty for a caller of a server without
	// authentication.
	Name   string
	Role   Role
	Method string
	// Targets are the patterns of the targets the caller reaches; nil for
	// all.
	Targets []string
}

type identityKey struct{}

// FromContext is the caller of the call ctx belongs to. ok is false where no
// caller was authenticated: outside a call, and on a server without
// authentication.
func FromContext(ctx context.Context) (id Identity, ok bool) {
	id, _ = ctx.Value(identityKey{}).(Identity)
	return id, id.Method != "" && id.Method != MethodNone
}

// Options configure a Gate.
type Options struct {
	// Certificates makes a client certificate the TLS handshake verified
	// authenticate its caller, who is named by the first of the common name
	// and the DNS, e-mail and URI names of the certificate that a
	// certificate line of Credentials names.
	Certificates bool
	// CertificateRole is the role of a certificate no line names, under its
	// common name, or its first other name; zero refuses such a certificate.
	CertificateRole Role
	// Credentials holds the tokens, passwords and certificate names; nil
	// for none.
	Credentials *Store
	// Roles states the role each method needs, by its full name
	// ("/gnmi.gNMI/Get"). Each service adds its methods.
	Roles map[string]Role
	// Targeted names the methods whose calls are for a target, by their
	// full names.
	Targeted map[string]bool
	// DefaultRoles can require a higher role on the registry's named default.
	DefaultTarget string
	DefaultRoles  map[string]Role
	// GatewayTarget permits an empty resolved name for the gateway itself.
	// Credentials limited to named targets never reach it.
	GatewayTarget bool
	// Restrict may further narrow an admitted call. Its metadata contains
	// only the resolved target under TargetKey, never the caller's selector.
	Restrict func(context.Context, Identity, string) error
	// Account, when not nil, is told of each call the gate decided on.
	Account func(ctx context.Context, c Call)
	Log     *slog.Logger
}

// Call is a call the gate decided on.
type Call struct {
	// Method is the full name of the method.
	Method   string
	Identity Identity
	// Request is the request of a unary call, nil for a stream.
	Request any
	// Target is the target of a call of a targeted method, empty before
	// it is known.
	Target string
	// Err is the status that refused the call, nil for one let in.
	Err error
}

// Gate authenticates and authorizes the calls of a gRPC server.
type Gate struct {
	o              Options
	gatewayOnly    map[string]bool
	optionalTarget map[string]bool
	// policy, when set, decides each call in place of the roles.
	policy atomic.Pointer[Policy]
}

// SetPolicy makes p decide each call from now on; nil returns to the
// roles. A call already let in runs on.
func (g *Gate) SetPolicy(p *Policy) { g.policy.Store(p) }

// GatewayOnly marks a method as gateway-wide before serving. Under role-based
// authorization a credential scoped to devices cannot administer the gateway.
func (g *Gate) GatewayOnly(method string) {
	if g.gatewayOnly == nil {
		g.gatewayOnly = map[string]bool{}
	}
	g.gatewayOnly[method] = true
}

// OptionalTarget marks a call as gateway-wide unless a target is explicitly selected.
// Configure it before serving; the targeted handler must resolve and authorize the selector.
func (g *Gate) OptionalTarget(method string) {
	if g.optionalTarget == nil {
		g.optionalTarget = map[string]bool{}
	}
	g.optionalTarget[method] = true
}

// Credentials is the store used to authenticate gateway passwords, nil without one.
func (g *Gate) Credentials() *Store { return g.o.Credentials }

// Probe tells whether a caller of the name may call the method, without
// metadata: by the policy when one is set, else by the caller's role.
func (g *Gate) Probe(name, method string) bool {
	if p := g.policy.Load(); p != nil {
		allow, _ := p.Decide(name, method, metadata.MD{})
		return allow
	}
	id := Identity{Name: name}
	switch {
	case !g.Enabled():
		id.Role = Admin
	case g.o.Credentials != nil:
		e := g.o.Credentials.active(name)
		id.Role, id.Targets = e.role, e.targets
		if id.Targets != nil && g.optionalTarget[method] {
			return false
		}
	}
	if id.Role == 0 && g.o.Certificates {
		id.Role = g.o.CertificateRole
	}
	return g.authorize(nil, id, method, nil) == nil
}

// New returns a Gate. Without Certificates and Credentials every caller is
// let in with the highest role, yet only to methods that state a role.
func New(o Options) *Gate { return &Gate{o: o} }

// Enabled tells whether callers are authenticated.
func (g *Gate) Enabled() bool { return g.o.Certificates || g.o.Credentials != nil }

// Unary is the interceptor of unary calls.
func (g *Gate) Unary() grpc.UnaryServerInterceptor {
	return func(ctx context.Context, req any, info *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (any, error) {
		ctx, err := g.admit(ctx, info.FullMethod, req)
		if err != nil {
			return nil, err
		}
		resp, err := handler(ctx, req)
		return resp, checked(ctx, err)
	}
}

// Stream is the interceptor of streaming calls. A stream is admitted when
// it opens and runs on if its credentials expire or leave the file.
func (g *Gate) Stream() grpc.StreamServerInterceptor {
	return func(srv any, ss grpc.ServerStream, info *grpc.StreamServerInfo, handler grpc.StreamHandler) error {
		ctx, err := g.admit(ss.Context(), info.FullMethod, nil)
		if err != nil {
			return err
		}
		return checked(ctx, handler(srv, admitted{ServerStream: ss, ctx: ctx}))
	}
}

// admitted is a stream whose context holds its caller.
type admitted struct {
	grpc.ServerStream
	ctx context.Context
}

func (a admitted) Context() context.Context { return a.ctx }

// admit returns ctx with the caller of a call to the method, or the status
// that refuses the call: Unauthenticated for a caller that is not known,
// PermissionDenied for one whose role does not reach the method. req is
// the request of a unary call, nil for a stream.
//
// A call of a targeted method is let in once its caller is known and, where
// no policy is set, its role reaches the method; Target decides the rest
// and accounts for it.
func (g *Gate) admit(ctx context.Context, fullMethod string, req any) (context.Context, error) {
	id, err := g.authenticate(ctx)
	targeted := g.o.Targeted[fullMethod]
	p := g.policy.Load()
	if err == nil && g.optionalTarget[fullMethod] {
		var name string
		name, err = MetadataTarget(ctx)
		targeted = name != ""
		if err == nil && !targeted && p == nil && id.Targets != nil {
			err = status.Error(codes.PermissionDenied, "gateway-wide access required")
		}
	}
	if err == nil && !(targeted && p != nil) {
		err = g.authorize(p, id, fullMethod, untargeted(ctx))
	}
	if err == nil && !targeted {
		err = g.restrict(ctx, id, fullMethod, "")
	}
	c := Call{Method: fullMethod, Identity: id, Request: req, Err: err}
	if err != nil || !targeted {
		g.decided(ctx, c)
	}
	if err != nil {
		return nil, err
	}
	ctx = context.WithValue(ctx, identityKey{}, id)
	if targeted {
		ctx = context.WithValue(ctx, callKey{}, &pending{call: c})
	}
	return ctx, nil
}

type callKey struct{}

// MetadataTarget returns the target the metadata TargetKey of an incoming
// call names, "" for none: calls whose request has no gNMI prefix, like
// those of gNOI, name their target so. More than one is InvalidArgument.
func MetadataTarget(ctx context.Context) (string, error) {
	switch v := metadata.ValueFromIncomingContext(ctx, TargetKey); len(v) {
	case 0:
		return "", nil
	case 1:
		return v[0], nil
	}
	return "", status.Errorf(codes.InvalidArgument, "the metadata %s names more than one target", TargetKey)
}

// Target decides whether the call of ctx, of a targeted method, may reach
// the target, and accounts for it: by the policy when one is set, which
// sees the target as the metadata TargetKey, else by the targets of the
// caller. The registry supplies the canonical name even for its default.
func (g *Gate) Target(ctx context.Context, target string) error {
	if r, ok := ctx.Value(reachedKey{}).(*atomic.Pointer[string]); ok {
		r.Store(&target)
	}
	if g == nil {
		return nil
	}
	pending, ok := ctx.Value(callKey{}).(*pending)
	if !ok {
		return status.Errorf(codes.Internal, "the gate let in no call of a targeted method for the target %q", target)
	}
	pending.decided.Store(true)
	c := pending.call
	c.Target = target
	if target == "" && !g.o.GatewayTarget {
		c.Err = status.Error(codes.Internal, "target authorization needs a resolved name")
	} else if p := g.policy.Load(); p != nil {
		md := untargeted(ctx)
		if target != "" {
			md.Set(TargetKey, target)
		}
		c.Err = g.authorize(p, c.Identity, c.Method, md)
	} else if err := g.authorize(nil, c.Identity, c.Method, nil); err != nil {
		// The policy that admitted the call may be gone.
		c.Err = err
	} else if need, ok := g.o.DefaultRoles[c.Method]; ok && target == g.o.DefaultTarget && c.Identity.Role < need {
		c.Err = status.Errorf(codes.PermissionDenied, "%s on %q needs the role %v; %s has the role %v", c.Method, target, need, quoted(c.Identity.Name), c.Identity.Role)
	} else if !c.Identity.Reaches(target) {
		c.Err = status.Errorf(codes.PermissionDenied, "%s may not reach the target %q", quoted(c.Identity.Name), target)
	}
	if c.Err == nil {
		c.Err = g.restrict(ctx, c.Identity, c.Method, target)
	}
	g.decided(ctx, c)
	return c.Err
}

// untargeted is the metadata of the call of ctx without TargetKey.
func untargeted(ctx context.Context) metadata.MD {
	md, _ := metadata.FromIncomingContext(ctx)
	md = md.Copy()
	if md == nil {
		md = metadata.MD{}
	}
	delete(md, TargetKey)
	return md
}

// decided accounts for a call, and logs it when it is refused.
func (g *Gate) decided(ctx context.Context, c Call) {
	if g.o.Account != nil {
		g.o.Account(ctx, c)
	}
	if c.Err == nil || g.o.Log == nil {
		return
	}
	level := slog.LevelInfo
	if status.Code(c.Err) == codes.PermissionDenied {
		level = slog.LevelWarn
	}
	from := ""
	if p, ok := peer.FromContext(ctx); ok && p.Addr != nil {
		from = p.Addr.String()
	}
	args := []any{"rpc", c.Method, "by", c.Identity.Name, "method", c.Identity.Method, "from", from, "reason", status.Convert(c.Err).Message()}
	if c.Target != "" {
		args = append(args, "target", c.Target)
	}
	g.o.Log.Log(ctx, level, "call refused", args...)
}

// authorize lets the policy decide a call with the metadata, when one is
// set, and otherwise checks the role of id against the one the method
// states.
func (g *Gate) authorize(p *Policy, id Identity, fullMethod string, md metadata.MD) error {
	if p != nil {
		allow, by := p.Decide(id.Name, fullMethod, md)
		switch {
		case allow:
			return nil
		case by == "":
			return status.Errorf(codes.PermissionDenied, "no rule of the authorization policy %q lets %s call %s", p.Name, quoted(id.Name), fullMethod)
		}
		return status.Errorf(codes.PermissionDenied, "the rule %q of the authorization policy %q refuses %s to %s", by, p.Name, fullMethod, quoted(id.Name))
	}
	need, ok := g.o.Roles[fullMethod]
	switch {
	case g.gatewayOnly[fullMethod] && id.Targets != nil:
		return status.Errorf(codes.PermissionDenied, "%s requires gateway-wide access", fullMethod)
	case !ok:
		return status.Errorf(codes.PermissionDenied, "%s states no role and is refused to everyone", fullMethod)
	case id.Role < need:
		return status.Errorf(codes.PermissionDenied, "%s needs the role %v; %s has the role %v", fullMethod, need, quoted(id.Name), id.Role)
	}
	return nil
}

func quoted(name string) string {
	if name == "" {
		return "the caller"
	}
	return fmt.Sprintf("%q", name)
}

// Refusals. None holds what the caller sent.
var (
	errNoCredentials = status.Error(codes.Unauthenticated, "no credentials: the call carries none the target takes")
	errScheme        = status.Error(codes.Unauthenticated, "the authorization metadata is not one \"Bearer <token>\"")
	errUnknown       = status.Error(codes.Unauthenticated, "the credentials are not known")
	errExpired       = status.Error(codes.Unauthenticated, "the credentials have expired")
)

// authenticate tells who calls. Credentials sent with the call come before
// the certificate of the connection, and must be valid where the server has
// a credentials file. The Identity of a failure names the method tried.
func (g *Gate) authenticate(ctx context.Context) (Identity, error) {
	if !g.Enabled() {
		return Identity{Role: Admin, Method: MethodNone}, nil
	}
	md, _ := metadata.FromIncomingContext(ctx)
	if s := g.o.Credentials; s != nil {
		if auth := md.Get(mdAuthorization); len(auth) > 0 {
			id := Identity{Method: MethodToken}
			scheme, token, _ := strings.Cut(strings.TrimSpace(auth[0]), " ")
			token = strings.TrimSpace(token)
			if len(auth) != 1 || !strings.EqualFold(scheme, schemeBearer) || token == "" {
				return id, errScheme
			}
			return s.identify(id, kindToken, "", token)
		}
		if user := md.Get(mdUsername); len(user) > 0 {
			id := Identity{Method: MethodPassword}
			password := md.Get(mdPassword)
			if len(user) != 1 || len(password) != 1 {
				return id, errUnknown
			}
			return s.identify(id, kindPassword, user[0], password[0])
		}
	}
	if cert := verified(ctx); cert != nil && g.o.Certificates {
		return g.certificate(cert)
	}
	return Identity{Method: MethodNone}, errNoCredentials
}

// verified is the client certificate the TLS handshake of the connection
// verified, nil for none.
func verified(ctx context.Context) *x509.Certificate {
	p, ok := peer.FromContext(ctx)
	if !ok {
		return nil
	}
	info, ok := p.AuthInfo.(credentials.TLSInfo)
	if !ok || len(info.State.VerifiedChains) == 0 || len(info.State.VerifiedChains[0]) == 0 {
		return nil
	}
	return info.State.VerifiedChains[0][0]
}

// certificate is the identity of a verified certificate.
func (g *Gate) certificate(cert *x509.Certificate) (Identity, error) {
	id := Identity{Method: MethodCertificate}
	var names []string
	if cert.Subject.CommonName != "" {
		names = append(names, cert.Subject.CommonName)
	}
	names = append(names, cert.DNSNames...)
	names = append(names, cert.EmailAddresses...)
	for _, u := range cert.URIs {
		names = append(names, u.String())
	}
	if len(names) > 0 {
		id.Name = names[0]
	}
	if s := g.o.Credentials; s != nil {
		for _, name := range names {
			if e, ok := s.named(name); ok {
				return s.take(id, e)
			}
		}
	}
	if g.o.CertificateRole == 0 && g.policy.Load() == nil {
		return id, status.Errorf(codes.PermissionDenied, "the certificate of %s has no role", quoted(id.Name))
	}
	id.Role = g.o.CertificateRole
	return id, nil
}
