// Package access is what every gateway reads at its start to let callers
// in: where it keeps its TLS, its secrets and its settings, its server
// certificate, which it generates where none is kept, and the credentials
// of its callers.
package access

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"log/slog"
	"net"
	"net/netip"
	"time"

	"github.com/uubk/gnxi-kit/auth"
	"github.com/uubk/gnxi-kit/store"
)

// Names of the flags of Flags.
const (
	FlagTLS      = "tls"
	FlagTLSName  = "tls-san"
	FlagSecrets  = "secrets"
	FlagSettings = "settings"
	// FlagCertRole is the role of a client certificate no cert line of
	// the credentials names; FlagRequireCert has every client present one.
	FlagCertRole    = "client-cert-role"
	FlagRequireCert = "require-client-cert"

	FlagListen    = "listen"
	FlagInsecure  = "insecure"
	FlagCleartext = "allow-cleartext-credentials"
)

// DefaultListen is where a gateway listens unless told otherwise: on the
// host alone, as a gateway without authentication must.
const DefaultListen = "127.0.0.1:9339"

// CredentialsKey is the name of the credentials file in the secrets.
const CredentialsKey = "credentials"

// Flags are where a gateway listens, whether with TLS, and where it keeps
// what it is given and changes: its TLS, its secrets and its settings, each
// a directory or an object of its Kubernetes cluster.
type Flags struct {
	Listen string
	// Insecure serves without TLS; Cleartext lets tokens and passwords
	// cross a network without it.
	Insecure, Cleartext    bool
	TLS, Secrets, Settings string
	// Names are the names the generated certificate holds besides those
	// of the host.
	Names []string
	// CertRole is the role of a client certificate no cert line names, 0
	// for none.
	CertRole    auth.Role
	RequireCert bool
}

// Register adds the flags to fs. secrets and settings say what the gateway
// keeps in each, for their help.
func (f *Flags) Register(fs *flag.FlagSet, secrets, settings string) {
	fs.StringVar(&f.Listen, FlagListen, DefaultListen, "address to serve gRPC on; without credentials or client CAs a loopback address, given as an address (127.0.0.1 or [::1], not a name)")
	fs.BoolVar(&f.Insecure, FlagInsecure, false, "serve without TLS, for development")
	fs.BoolVar(&f.Cleartext, FlagCleartext, false, "with -"+FlagInsecure+" and credentials on an address that is not a loopback address: "+
		"take tokens and passwords that cross the network in clear text")
	fs.StringVar(&f.TLS, FlagTLS, "", "the gateway's TLS: "+store.Usage("a directory")+", a Secret and not a ConfigMap. "+
		"It holds the certificate chain "+store.TLSCertKey+" and its key "+store.TLSKeyKey+", which the gateway generates, self-signed, where they are missing, "+
		"and the CAs "+store.CAKey+" that verify client certificates, which are taken only where it holds them; gNSI Certz writes what it rotates there")
	fs.Func(FlagTLSName, "a DNS name or an IP address the certificate the gateway generates holds besides those of its host and -listen; may be repeated",
		func(s string) error {
			if s == "" {
				return errors.New("empty name")
			}
			f.Names = append(f.Names, s)
			return nil
		})
	fs.StringVar(&f.Secrets, FlagSecrets, "", "the gateway's secrets: "+store.Usage("a directory")+", a Secret and not a ConfigMap. "+
		"It holds the credentials of the callers under "+CredentialsKey+", "+secrets)
	fs.StringVar(&f.Settings, FlagSettings, "", "the gateway's settings: "+store.Usage("a directory")+". "+settings)
	fs.Var((*roleFlag)(&f.CertRole), FlagCertRole, "the role, read-only, read-write or admin, of a client certificate that no cert line of the credentials names; "+
		"without it such a certificate is refused")
	fs.BoolVar(&f.RequireCert, FlagRequireCert, false, "every client presents a certificate, also one with a token or password; needs "+store.CAKey+" in -"+FlagTLS)
}

// roleFlag is a flag that takes the name of a role.
type roleFlag auth.Role

func (r *roleFlag) String() string {
	if *r == 0 {
		return ""
	}
	return auth.Role(*r).String()
}

func (r *roleFlag) Set(s string) error {
	role, err := auth.ParseRole(s)
	*r = roleFlag(role)
	return err
}

// Places are the stores the flags name; nil, or a zero TLS, for one not
// named.
type Places struct {
	TLS      store.TLS
	Secrets  store.Store
	Settings store.Store
}

// Open opens the places the flags name.
func (f Flags) Open() (Places, error) {
	var p Places
	var err error
	if f.TLS != "" {
		if p.TLS, err = store.OpenTLS(f.TLS); err != nil {
			return p, fmt.Errorf("-%s: %w", FlagTLS, err)
		}
	}
	if f.Secrets != "" {
		if p.Secrets, err = store.Open(f.Secrets, true); err != nil {
			return p, fmt.Errorf("-%s: %w", FlagSecrets, err)
		}
	}
	if f.Settings != "" {
		if p.Settings, err = store.Open(f.Settings, false); err != nil {
			return p, fmt.Errorf("-%s: %w", FlagSettings, err)
		}
	}
	return p, nil
}

// Credentials reads the credentials file of the secrets; nil without
// secrets or without the file.
func Credentials(ctx context.Context, secrets store.Store, log *slog.Logger, now func() time.Time) (*auth.Store, error) {
	if secrets == nil {
		return nil, nil
	}
	file := store.Value{Store: secrets, Name: CredentialsKey}
	if _, err := file.Load(ctx); errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	return auth.Load(ctx, file, log, now)
}

// Loopback tells whether the address to listen on is a loopback address,
// given as an address: a name may resolve to another one.
func Loopback(listen string) bool {
	host, _, err := net.SplitHostPort(listen)
	if err != nil {
		return false
	}
	a, err := netip.ParseAddr(host)
	return err == nil && a.IsLoopback()
}
