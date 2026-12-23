package gateway

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"net"
	"time"

	gpb "github.com/openconfig/gnmi/proto/gnmi"
	cpb "github.com/openconfig/gnsi/certz"
	"google.golang.org/grpc/credentials"

	kitaccess "github.com/uubk/gnxi-kit/v2/access"
	"github.com/uubk/gnxi-kit/v2/auth"
	"github.com/uubk/gnxi-kit/v2/cli/gnoi"
	"github.com/uubk/gnxi-kit/v2/cli/gnsi"
	"github.com/uubk/gnxi-kit/v2/gnmi"
	kitgnsi "github.com/uubk/gnxi-kit/v2/gnsi"
)

// credentialsPoll is how often the credentials file is checked for changes.
const credentialsPoll = 2 * time.Second

// credentialsUsage describes the credentials for the help of a flag.
const credentialsUsage = "The credentials, read again when they change, are lines of " +
	"\"token <name> <role> <token>\" for the metadata \"authorization: Bearer <token>\", " +
	"\"password <name> <role> <password>\" for the metadata username and password, " +
	"\"cert <name> <role>\" for a certificate with that common name or DNS, e-mail or URI name; " +
	"a role is read-only (Capabilities, Get, Subscribe; RebootStatus, Time and Verify of gNOI), read-write (also Set) " +
	"or admin (also Reboot and CancelReboot of gNOI System, Install and Activate of gNOI OS), a secret may be given as sha256:<hex>, " +
	"and a line may end in expires=<RFC 3339 time> and in targets=<names> (\"core-*,edge-1\"), " +
	"which limits its caller to those switches and keeps it from the gateway itself"

// checkAccess verifies the stores the settings and gNSI services need.
func checkAccess(o Options) error {
	switch {
	case o.at.Settings == nil:
		return fmt.Errorf("-%s is required", kitaccess.FlagSettings)
	case o.at.Secrets == nil:
		return fmt.Errorf("-%s is required", kitaccess.FlagSecrets)
	}
	return nil
}

// access is who may call the gateway: the transport credentials of the
// server and the gate of its calls.
type access struct {
	creds credentials.TransportCredentials
	gate  *auth.Gate
	// store is the credentials file, nil for none.
	store *auth.Store
	// certz is the TLS profile and authz the policy that narrows the roles.
	certz cpb.CertzServer
	authz *kitgnsi.Restriction
}

// newAccess reads the TLS and the credentials of o. failed is told of each call refused.
func newAccess(ctx context.Context, o Options, failed func(context.Context, auth.Call), log *slog.Logger) (access, error) {
	var a access
	if err := checkAccess(o); err != nil {
		return a, err
	}
	loaded, err := o.Places.Load(ctx, o.at, log, time.Now)
	if err != nil {
		return a, err
	}
	a.store = loaded.Credentials
	var cfg *tls.Config
	if a.certz, cfg, err = kitgnsi.ServerProfile(ctx, o.at.Secrets, loaded.TLS); err != nil {
		return a, err
	}
	a.creds = credentials.NewTLS(cfg)
	if a.authz, err = kitgnsi.NewRestriction(ctx, o.at.Settings, log); err != nil {
		return a, err
	}
	roles := serviceRoles()
	targeted := gnoi.Targeted()
	maps.Copy(targeted, gnsi.Targeted())
	for _, m := range gnmi.Targeted() {
		targeted[m] = m != gpb.GNMI_Capabilities_FullMethodName
	}
	gatewayRoles := map[string]auth.Role{gpb.GNMI_Set_FullMethodName: auth.Admin}
	a.gate = auth.New(auth.Options{
		Certificates:    loaded.Certificates(),
		CertificateRole: o.Places.CertRole,
		Credentials:     a.store,
		Roles:           roles,
		Targeted:        targeted,
		GatewayTarget:   true,
		DefaultRoles:    gatewayRoles,
		Restrict:        a.authz.Check,
		Account: func(ctx context.Context, c auth.Call) {
			if c.Err != nil {
				failed(ctx, c)
			}
		},
		Log: log,
	})
	for m := range roles {
		if !targeted[m] && m != gpb.GNMI_Capabilities_FullMethodName {
			a.gate.GatewayOnly(m)
		}
	}
	return a, nil
}

// serviceRoles states the role each method of the services needs.
func serviceRoles() map[string]auth.Role {
	roles := gnmi.Roles()
	maps.Copy(roles, gnoi.Roles())
	maps.Copy(roles, gnsi.Roles())
	return roles
}

// refusing is creds that tell refused of each TLS handshake refused for
// the client certificate: with method auth.MethodNone where it sent none,
// auth.MethodCertificate where it does not verify.
type refusing struct {
	credentials.TransportCredentials
	refused func(addr net.Addr, method string, err error)
}

func (r refusing) ServerHandshake(c net.Conn) (net.Conn, credentials.AuthInfo, error) {
	conn, info, err := r.TransportCredentials.ServerHandshake(c)
	var bad *tls.CertificateVerificationError
	switch {
	case errors.Is(err, kitaccess.ErrNoClientCert):
		r.refused(c.RemoteAddr(), auth.MethodNone, err)
	case errors.As(err, &bad):
		r.refused(c.RemoteAddr(), auth.MethodCertificate, err)
	}
	return conn, info, err
}

func (r refusing) Clone() credentials.TransportCredentials {
	return refusing{TransportCredentials: r.TransportCredentials.Clone(), refused: r.refused}
}

// warn logs what the access leaves open.
func (a access) warn(o Options, log *slog.Logger) {
	if !a.gate.Enabled() {
		log.Warn("serving without authentication on a loopback address: every process of this host has the role admin, "+
			"which reads, changes and restarts a switch and replaces its software, boot code and PoE firmware; "+
			"the credentials of -"+kitaccess.FlagSecrets+" and the client CAs of -"+kitaccess.FlagTLS+" authenticate clients", "listen", o.Places.Listen)
	}
}
