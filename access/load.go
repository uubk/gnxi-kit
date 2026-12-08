package access

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/uubk/gnxi-kit/auth"
	"github.com/uubk/gnxi-kit/gnsi"
	"github.com/uubk/gnxi-kit/store"
)

// Access is what lets callers in: the server's TLS, zero without TLS, and
// the credentials, nil without them.
type Access struct {
	TLS         gnsi.TLS
	Credentials *auth.Store
}

// Certificates tells whether client certificates are verified.
func (a Access) Certificates() bool { return a.TLS.ClientCAs != nil }

// Load reads the TLS and the credentials of p, as the flags say, and checks
// that the callers of the gateway authenticate. Without TLS a gateway
// serves insecure, which is for development. Without authentication every
// caller has the highest role, which is for the host alone: a gateway that
// listens elsewhere is refused. Credentials without TLS cross the network
// as they are, which is refused off the host unless the flags allow it.
func (f Flags) Load(ctx context.Context, p Places, log *slog.Logger, now func() time.Time) (Access, error) {
	var a Access
	listen, insecure := f.Listen, f.Insecure
	switch {
	case f.Cleartext && !insecure:
		return a, fmt.Errorf("-%s is for -%s", FlagCleartext, FlagInsecure)
	case insecure && f.TLS != "":
		return a, fmt.Errorf("-insecure excludes -%s", FlagTLS)
	case !insecure && f.TLS == "":
		return a, fmt.Errorf("TLS needs -%s; -insecure serves without TLS for development", FlagTLS)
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
	if !insecure {
		if a.TLS, err = LoadTLS(ctx, p.TLS, TLSOptions{Names: f.Names, Listen: listen, RequireCert: a.Credentials == nil || f.RequireCert, Log: log, Now: now}); err != nil {
			return a, err
		}
	}
	certs := a.Certificates()
	switch {
	case count.Certificates > 0 && !certs:
		return a, fmt.Errorf("the credentials have cert lines, which need the CAs %s in -%s", store.CAKey, FlagTLS)
	case f.CertRole != 0 && !certs:
		return a, fmt.Errorf("-%s needs the CAs %s in -%s", FlagCertRole, store.CAKey, FlagTLS)
	case certs && f.CertRole == 0 && count.Certificates == 0:
		return a, fmt.Errorf("-%s holds %s, but no certificate has a role: state -%s, or cert lines in the credentials", FlagTLS, store.CAKey, FlagCertRole)
	case f.RequireCert && (!certs || a.Credentials == nil):
		return a, fmt.Errorf("-%s is for client certificates beside the credentials; %s in -%s alone requires a certificate", FlagRequireCert, store.CAKey, FlagTLS)
	case f.Cleartext && a.Credentials == nil:
		return a, fmt.Errorf("-%s is for credentials with -%s", FlagCleartext, FlagInsecure)
	case insecure && a.Credentials != nil && !f.Cleartext && !Loopback(listen):
		return a, fmt.Errorf("credentials with -%s send tokens and passwords over the network in clear text: serve with TLS, "+
			"listen on a loopback address (-%s 127.0.0.1:9339 or [::1]:9339, given as an address), or state -%s", FlagInsecure, FlagListen, FlagCleartext)
	case !certs && a.Credentials == nil && !Loopback(listen):
		return a, errors.New("listening on " + listen + " without authentication gives whoever reaches the port the role admin: " +
			"keep the credentials " + CredentialsKey + " in -" + FlagSecrets + " or client CAs " + store.CAKey + " in -" + FlagTLS +
			", or listen on a loopback address, given as an address (127.0.0.1 or [::1])")
	}
	return a, nil
}
