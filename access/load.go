package access

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/uubk/gnxi-kit/v2/auth"
	"github.com/uubk/gnxi-kit/v2/gnsi"
	"github.com/uubk/gnxi-kit/v2/store"
)

// Access is what lets callers in: the server's TLS and
// the credentials, nil without them.
type Access struct {
	TLS         gnsi.TLS
	Credentials *auth.Store
}

// Certificates enables the gate for verified certificates, including those
// trusted later by Certz. Only the unauthenticated loopback gate stays off.
func (a Access) Certificates() bool { return a.TLS.ClientCAs != nil || a.Credentials != nil }

// Load reads the TLS and the credentials of p, as the flags say, and checks
// that callers authenticate off the host.
func (f Flags) Load(ctx context.Context, p Places, log *slog.Logger, now func() time.Time) (Access, error) {
	var a Access
	listen := f.Listen
	if p.TLS.Cert.Store == nil {
		return a, fmt.Errorf("TLS needs -%s", FlagTLS)
	}
	var err error
	if a.Credentials, err = Credentials(ctx, p.Secrets, log, now); err != nil {
		return a, err
	}
	var count auth.Count
	if a.Credentials != nil {
		if count = a.Credentials.Count(); count == (auth.Count{}) {
			return a, fmt.Errorf("the credentials of -%s hold no line: nobody could call", FlagSecrets)
		}
	}
	if a.TLS, err = LoadTLS(ctx, p.TLS, TLSOptions{Names: f.Names, Listen: listen, RequireCert: a.Credentials == nil || f.RequireCert, Log: log, Now: now}); err != nil {
		return a, err
	}
	certs := a.TLS.ClientCAs != nil
	// A token or password can bootstrap trust through Certz.
	bootstrap := count.Tokens+count.Passwords > 0
	switch {
	case count.Certificates > 0 && !certs && !bootstrap:
		return a, fmt.Errorf("the credentials have cert lines, which need the CAs %s in -%s", store.CAKey, FlagTLS)
	case f.CertRole != 0 && !certs && !bootstrap:
		return a, fmt.Errorf("-%s needs the CAs %s in -%s", FlagCertRole, store.CAKey, FlagTLS)
	case certs && f.CertRole == 0 && a.Credentials == nil:
		return a, fmt.Errorf("-%s holds %s, but no certificate has a role: state -%s, or cert lines in the credentials", FlagTLS, store.CAKey, FlagCertRole)
	case f.RequireCert && (!certs || a.Credentials == nil):
		return a, fmt.Errorf("-%s is for client certificates beside the credentials; %s in -%s alone requires a certificate", FlagRequireCert, store.CAKey, FlagTLS)
	case !certs && a.Credentials == nil && !Loopback(listen):
		return a, errors.New("listening on " + listen + " without authentication gives whoever reaches the port the role admin: " +
			"keep the credentials " + CredentialsKey + " in -" + FlagSecrets + " or client CAs " + store.CAKey + " in -" + FlagTLS +
			", or listen on a loopback address, given as an address (127.0.0.1 or [::1])")
	}
	return a, nil
}
