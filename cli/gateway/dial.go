package gateway

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/netip"
	"sync/atomic"
	"time"

	"golang.org/x/crypto/ssh"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/uubk/gnxi-kit/v2/cli/reach"
	"github.com/uubk/gnxi-kit/v2/cli/session"
	"github.com/uubk/gnxi-kit/v2/cli/transcript"
)

// dialer is how to open a CLI session on the switch.
type dialer struct {
	dial func(ctx context.Context) (io.ReadWriteCloser, error)
	opts session.Options
	// upload copies a file to the switch over a connection of its own.
	upload    func(ctx context.Context, u session.Upload) error
	passwords *atomic.Pointer[switchPasswords]
}

// newDialer reads what the options of a switch say of reaching it. With
// -record, every session it opens is recorded.
func newDialer(ctx context.Context, o Options) (dialer, error) {
	target, sopts, err := o.Reach.Resolve(ctx, o.Kind.Dialect())
	if err != nil {
		return dialer{}, err
	}
	key, err := o.Reach.Signer(ctx)
	if err != nil {
		return dialer{}, err
	}
	active := new(atomic.Pointer[switchPasswords])
	active.Store(&switchPasswords{enable: sopts.EnablePassword})
	sshTarget := func(ctx context.Context) session.SSH {
		t := target
		// A login that confirms a new password offers that password alone,
		// so that the key does not prove it, and one that confirms a switch
		// refusing passwords offers the key alone.
		if p, ok := ctx.Value(confirmPasswords{}).(*switchPasswords); ok && p.keyOnly {
			t.Auth = session.Auth(key, "")
		} else if ok && p.login != "" {
			t.Auth = session.PasswordAuth(p.login)
		} else if p := active.Load(); p.login != "" {
			t.Auth = session.Auth(key, p.login)
		}
		return t
	}
	sopts.Enable = func(ctx context.Context) (string, bool) {
		if p, ok := ctx.Value(confirmPasswords{}).(*switchPasswords); ok {
			return p.enable, p.challenge
		}
		return active.Load().enable, false
	}
	dial := func(ctx context.Context) (io.ReadWriteCloser, error) { return session.DialSSH(ctx, sshTarget(ctx)) }
	if o.Record != "" {
		dir, err := transcript.OpenDir(o.Record)
		if err != nil {
			return dialer{}, err
		}
		dial = func(ctx context.Context) (io.ReadWriteCloser, error) {
			rw, err := session.DialSSH(ctx, sshTarget(ctx))
			if err != nil {
				return nil, err
			}
			rec, err := dir.Record(rw)
			if err != nil {
				rw.Close()
				return nil, err
			}
			return rec, nil
		}
	}
	upload := func(ctx context.Context, u session.Upload) error { return session.SCP(ctx, sshTarget(ctx), u) }
	return dialer{dial: dial, opts: sopts, upload: upload, passwords: active}, nil
}

// proveKeys logs in once, with the private key alone, to each switch of opts
// whose private key changed, so that a key the switch does not take refuses
// the Set before the gateway keeps it, instead of staying hidden behind the
// password every later login also offers. The login keeps no host key.
func proveKeys(ctx context.Context, opts []Options, changed map[string][]byte) error {
	for _, o := range opts {
		if _, ok := changed[passwordKey(memberPrivateKey, o.Name)]; !ok || o.Reach.Serial != "" {
			continue
		}
		if o.Reach.FirstUse != nil {
			o.Reach.FirstUse = unkept{o.Reach.FirstUse}
		}
		target, _, err := o.Reach.Resolve(ctx, o.Kind.Dialect())
		if err != nil {
			return status.Errorf(codes.InvalidArgument, "target %q: %v", o.Name, err)
		}
		key, err := o.Reach.Signer(ctx)
		if err != nil {
			return status.Errorf(codes.InvalidArgument, "target %q: %v", o.Name, err)
		}
		target.Auth = session.Auth(key, "")
		rw, err := session.DialSSH(ctx, target)
		if err != nil {
			return status.Errorf(codes.FailedPrecondition, "target %q: a login with the new private key alone fails, nothing is changed: %v", o.Name, err)
		}
		rw.Close()
	}
	return nil
}

// unkept checks a host against the key kept, without keeping one.
type unkept struct{ reach.FirstUse }

func (unkept) Keep(context.Context, ssh.PublicKey) error { return nil }

// resolveTimeout bounds resolving the name of a switch at the start, which
// every target waits for, and in a Set of the gateway, which every other
// such Set waits for; the switches of either are resolved side by side.
const resolveTimeout = 30 * time.Second

// senders are the addresses whose syslog messages are those of the switch:
// those given, or those of the switch, which r resolves within wait.
func senders(ctx context.Context, o Options, r *net.Resolver, wait time.Duration) ([]netip.Addr, error) {
	var out []netip.Addr
	for _, s := range o.SyslogSenders {
		a, err := netip.ParseAddr(s)
		if err != nil {
			return nil, fmt.Errorf("-%s: %w", flagSyslogSender, err)
		}
		out = append(out, a)
	}
	if len(out) > 0 {
		return out, nil
	}
	host := o.Reach.Host()
	if a, err := netip.ParseAddr(host); err == nil {
		return []netip.Addr{a}, nil
	}
	ctx, cancel := context.WithTimeout(ctx, wait)
	defer cancel()
	out, err := r.LookupNetIP(ctx, "ip", host)
	if err != nil {
		return nil, fmt.Errorf("the addresses of the switch, for its syslog messages (-%s gives them): %w", flagSyslogSender, err)
	}
	return out, nil
}
