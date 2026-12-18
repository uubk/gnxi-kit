// Package gnsi serves the gNSI services of the gateway: Acctz records the
// calls of its gRPC server for a collector, Authz rotates the policy that
// authorizes them, and Certz the certificates of its TLS. What is rotated
// is kept, the gateway's certificate, key and client CAs where its TLS was
// read from, the policy with the settings and the rest with the secrets,
// and in force again after a restart.
package gnsi

import (
	"context"
	"crypto/tls"
	"fmt"
	"log/slog"
	"time"

	acpb "github.com/openconfig/gnsi/acctz"
	apb "github.com/openconfig/gnsi/authz"
	cpb "github.com/openconfig/gnsi/certz"
	cr "github.com/openconfig/gnsi/credentialz"
	"google.golang.org/grpc"

	"github.com/uubk/gnxi-kit/v2/auth"
	"github.com/uubk/gnxi-kit/v2/store"
)

// Options configure a Server.
type Options struct {
	// Settings keeps the authorization policy; Secrets the profiles of
	// Certz, which hold keys, and the passwords Credentialz rotates.
	Settings, Secrets store.Store
	// TLS is the server TLS of the flags; nil for a server without TLS.
	TLS *TLS
	Log *slog.Logger
	// Now is the clock; time.Now when nil.
	Now func() time.Time
	// Credentialz serves device-managed credentials instead of gateway passwords.
	Credentialz cr.CredentialzServer
}

// Server implements the services.
type Server struct {
	log               *slog.Logger
	acct              *Accounting
	authz             *authorization
	certs             *certificates
	creds             credentialz
	deviceCredentials cr.CredentialzServer
}

// New reads what the services kept in o.Settings and o.Secrets.
func New(ctx context.Context, o Options) (*Server, error) {
	if o.Now == nil {
		o.Now = time.Now
	}
	if o.Log == nil {
		o.Log = slog.New(slog.DiscardHandler)
	}
	f := files{o.Secrets}
	s := &Server{log: o.Log, acct: newAccounting(o.Now, historySize), authz: &authorization{files: files{o.Settings}}}
	s.deviceCredentials = o.Credentialz
	if s.deviceCredentials == nil {
		s.creds.files = f
		if _, err := f.load(ctx, passwordFile, &s.creds.saved); err != nil {
			return nil, fmt.Errorf("gNSI passwords: %w", err)
		}
	}
	if err := s.authz.load(ctx); err != nil {
		return nil, fmt.Errorf("gNSI authorization policy: %w", err)
	}
	var notes []string
	var err error
	if s.certs, notes, err = newCertificates(ctx, f, o.TLS); err != nil {
		return nil, fmt.Errorf("gNSI certificates: %w", err)
	}
	for _, n := range notes {
		o.Log.Warn(n)
	}
	return s, nil
}

// ServerTLS is the server TLS of the gateway, which takes the profile
// system_default_profile in force at each new connection; nil without
// TLS.
func (s *Server) ServerTLS() *tls.Config {
	if s.certs.base == nil {
		return nil
	}
	return s.certs.serverConfig()
}

// Bind makes the gate of the gateway's calls decide by the authorization
// policy, and Authz rotate it. It comes before Register.
func (s *Server) Bind(gate *auth.Gate) {
	for method := range gatewayRoles() {
		gate.GatewayOnly(method)
	}
	s.authz.bind(gate)
	if s.deviceCredentials == nil {
		s.creds.gate = gate
		s.creds.install(s.creds.saved)
		for _, m := range credentialMethods {
			gate.OptionalTarget(m)
		}
	}
	if st := s.authz.current(); st != nil {
		s.log.Info("the gNSI authorization policy decides the calls", "version", st.Version)
	}
}

// Register installs the services after Bind sets their gate.
func (s *Server) Register(srv grpc.ServiceRegistrar) {
	if s.authz.gate == nil {
		panic("gnsi: Bind the gateway gate before Register")
	}
	s.acct.Register(srv)
	apb.RegisterAuthzServer(srv, &authzServer{a: s.authz})
	cpb.RegisterCertzServer(srv, &certzServer{c: s.certs})
	credentials := s.deviceCredentials
	if credentials == nil {
		credentials = &s.creds
	}
	cr.RegisterCredentialzServer(srv, credentials)
}

// Roles states the role each method needs where no authorization policy
// is set: every method manages the security of the gateway or the router
// and needs auth.Admin.
func Roles() map[string]auth.Role {
	roles := gatewayRoles()
	for _, m := range credentialMethods {
		roles[m] = auth.Admin
	}
	return roles
}

func gatewayRoles() map[string]auth.Role {
	roles := map[string]auth.Role{}
	for _, m := range []string{
		acpb.Acctz_RecordSubscribe_FullMethodName, acpb.AcctzStream_RecordSubscribe_FullMethodName,
		apb.Authz_Rotate_FullMethodName, apb.Authz_Probe_FullMethodName, apb.Authz_Get_FullMethodName,
		cpb.Certz_Rotate_FullMethodName, cpb.Certz_AddProfile_FullMethodName, cpb.Certz_DeleteProfile_FullMethodName,
		cpb.Certz_GetProfileList_FullMethodName, cpb.Certz_CanGenerateCSR_FullMethodName, cpb.Certz_GetIntegrityManifest_FullMethodName,
	} {
		roles[m] = auth.Admin
	}
	return roles
}
