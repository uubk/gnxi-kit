// Package gateway is the command of a gateway for one Kind of switch
// configured through a CLI: a gNMI server over switches reached over SSH
// and over configuration files, with the gNOI services System and OS and
// gNSI for the switches, and what it is made of: a Target serves one switch
// or one file, and a gnmi.Router serves several by their names. Main is the
// command; a program that serves switches its own way builds Targets and
// registers their Servers, or a Router of them, on its gRPC server.
package gateway

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net"
	"os"
	"os/signal"
	"sync"
	"syscall"
	"time"

	gpb "github.com/openconfig/gnmi/proto/gnmi"
	azpb "github.com/openconfig/gnsi/authz"
	cpb "github.com/openconfig/gnsi/certz"
	crpb "github.com/openconfig/gnsi/credentialz"
	"golang.org/x/crypto/ssh"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/keepalive"
	"google.golang.org/grpc/status"

	"github.com/uubk/gnxi-kit/v2/auth"
	"github.com/uubk/gnxi-kit/v2/cli/conf"
	"github.com/uubk/gnxi-kit/v2/cli/gnmi"
	"github.com/uubk/gnxi-kit/v2/cli/gnoi"
	"github.com/uubk/gnxi-kit/v2/cli/gnsi"
	"github.com/uubk/gnxi-kit/v2/cli/internal/syslog"
	kitgnsi "github.com/uubk/gnxi-kit/v2/gnsi"
	"github.com/uubk/gnxi-kit/v2/metrics"
	"github.com/uubk/gnxi-kit/v2/rpcguard"
)

// shutdownGrace is how long open calls may run on after a stop signal.
// STREAM subscriptions never end on their own and are cut after it.
const shutdownGrace = 2 * time.Second

// Main runs the command of the gateway for kind until SIGINT or SIGTERM.
// Logs go to stderr.
func Main(kind *Kind, args []string, stderr io.Writer) error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	opts, err := ParseFlags(ctx, kind, args, stderr)
	if errors.Is(err, flag.ErrHelp) {
		return nil
	}
	if err != nil {
		return err
	}
	return Run(ctx, opts, slog.New(slog.NewTextHandler(stderr, nil)))
}

// Run listens where o says and serves until ctx is done.
func Run(ctx context.Context, o Options, log *slog.Logger) error {
	lc := &net.ListenConfig{}
	lis, err := lc.Listen(ctx, "tcp", o.Places.Listen)
	if err != nil {
		return fmt.Errorf("listen: %w", err)
	}
	l := Listeners{GNMI: lis}
	if o.SyslogListen != "" {
		if l.Syslog, err = lc.ListenPacket(ctx, "udp", o.SyslogListen); err != nil {
			l.close()
			return fmt.Errorf("listen for syslog messages: %w", err)
		}
	}
	if o.MetricsListen != "" {
		if l.Metrics, err = lc.Listen(ctx, "tcp", o.MetricsListen); err != nil {
			l.close()
			return fmt.Errorf("listen for metrics: %w", err)
		}
	}
	return Serve(ctx, l, o, log)
}

// Listeners are where the gateway listens: for gNMI, and where not nil for
// the syslog messages of the switches and for scrapes of the metrics.
type Listeners struct {
	GNMI    net.Listener
	Syslog  net.PacketConn
	Metrics net.Listener
}

func (l Listeners) close() {
	l.GNMI.Close()
	if l.Syslog != nil {
		l.Syslog.Close()
	}
	if l.Metrics != nil {
		l.Metrics.Close()
	}
}

// Serve serves on l until ctx is done, and closes its listeners.
func Serve(ctx context.Context, l Listeners, o Options, log *slog.Logger) (err error) {
	started := false
	defer func() {
		if !started {
			l.close()
		}
	}()
	m := newInstruments(o.Kind)
	config := []gnmi.Model{{Root: o.Kind.Grammar(), Module: o.Kind.Module()}}
	acct := kitgnsi.NewAccounting(func(prefix, path *gpb.Path) { gnmi.MaskKeys(config, prefix, path) }, nil)
	// The resolver runs only once the server takes calls, after f is loaded.
	var f *fleet
	deviceCredentials, rotating := gnsi.Credentials(func(ctx context.Context, name string) (string, *gnsi.Target, error) {
		name, t, err := f.served(ctx, name)
		if err != nil {
			return "", nil, err
		}
		return name, t.Credentials(), nil
	})
	const unauthenticated = "unauthenticated"
	acc, err := newAccess(ctx, o, func(ctx context.Context, r auth.Call) {
		reason := "permission_denied"
		if status.Code(r.Err) == codes.Unauthenticated {
			reason = unauthenticated
		}
		m.calls.AuthFailures.Inc(m.calls.Served(r.Target), r.Identity.Method, reason)
		acct.Refused(ctx, r)
	}, log)
	if err != nil {
		return err
	}
	var listener *syslog.Listener
	if l.Syslog != nil {
		listener = syslog.New(l.Syslog, log)
		m.listens(listener)
	}
	router := gnmi.NewRouter(acc.gate)
	f = newFleet(o, m, listener, acct, router, log)
	f.rotating = rotating
	if err := f.load(ctx); err != nil {
		return err
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	// The metrics count a call the gate refuses too.
	rec := rpcguard.Recovery{Log: log}
	unary := []grpc.UnaryServerInterceptor{m.calls.Unary, acc.gate.Unary(), acct.Unary()}
	stream := []grpc.StreamServerInterceptor{m.calls.Stream, acc.gate.Stream(), acct.Stream()}
	// Stop waits for the handlers it cancels: a rotation of client keys
	// copies the keys before back as it ends.
	creds := refusing{TransportCredentials: acc.creds, refused: func(addr net.Addr, method string, err error) {
		m.calls.AuthFailures.Inc(metrics.GatewayLabel, method, unauthenticated)
		log.Info("TLS handshake refused for the client certificate", "from", addr.String(), "method", method, "error", err)
	}}
	srv := grpc.NewServer(grpc.Creds(creds), grpc.WaitForHandlers(true),
		grpc.KeepaliveEnforcementPolicy(keepalive.EnforcementPolicy{MinTime: 30 * time.Second}),
		grpc.ChainUnaryInterceptor(append(unary, rec.Unary)...),
		grpc.ChainStreamInterceptor(append(stream, rec.Stream)...))
	gpb.RegisterGNMIServer(srv, router)
	gnoi.Register(srv, f.operations, m.operated)
	acct.Register(srv)
	azpb.RegisterAuthzServer(srv, acc.authz)
	cpb.RegisterCertzServer(srv, acc.certz)
	crpb.RegisterCredentialzServer(srv, deviceCredentials)

	var wg sync.WaitGroup
	started = true
	if acc.store != nil {
		wg.Go(func() { acc.store.Watch(ctx, credentialsPoll) })
	}
	said := []any{"address", l.GNMI.Addr().String(), "targets", f.count()}
	if l.Metrics != nil {
		wg.Go(func() { _ = metrics.Serve(ctx, l.Metrics, metrics.Handler(m.reg, m.status), log) })
		said = append(said, "metrics", l.Metrics.Addr().String())
	}
	if listener != nil {
		wg.Go(func() { listener.Run(ctx) })
		said = append(said, "syslog", l.Syslog.LocalAddr().String())
	}
	served := make(chan error, 1)
	acc.warn(o, log)
	log.Info("serving gNMI", said...)
	// The targets run before a call comes, a Set of the gateway included.
	f.start(ctx)
	go func() { served <- srv.Serve(l.GNMI) }()

	select {
	case err = <-served:
	case <-ctx.Done():
		log.Info("stopping")
		stop(srv)
		// A stop before Serve began makes it return ErrServerStopped.
		if err = <-served; errors.Is(err, grpc.ErrServerStopped) {
			err = nil
		}
	}
	// A change to a switch in progress runs to its end first.
	cancel()
	f.stop()
	wg.Wait()
	if err != nil {
		return fmt.Errorf("serve: %w", err)
	}
	return nil
}

// built is a target newTarget made, what describes it, or why it failed.
type built struct {
	t    *Target
	what []any
	err  error
}

// newTargets makes a target of each of opts, side by side: each may wait
// up to resolveTimeout for the name of its switch.
func (f *fleet) newTargets(ctx context.Context, opts []Options) []built {
	out := make([]built, len(opts))
	var wg sync.WaitGroup
	for i, o := range opts {
		wg.Go(func() {
			out[i].t, out[i].what, out[i].err = f.newTarget(ctx, o)
		})
	}
	wg.Wait()
	return out
}

// newTarget returns the target o describes, and what the log says of it.
// m is told of its Sets, acct of the lines typed on it, and where routed
// its senders are those of its syslog messages, which
// the fleet routes to it.
func (f *fleet) newTarget(ctx context.Context, o Options) (*Target, []any, error) {
	name := o.Name
	if o.Config != "" {
		t, err := NewFile(o.Kind, name, o.Config, o.Poll, f.log)
		return t, []any{"config", o.Config}, err
	}
	d, err := newDialer(ctx, o)
	if err != nil {
		return nil, nil, err
	}
	areas := map[string]time.Duration{}
	for _, a := range o.State {
		areas[a.Name] = a.Interval
		if a.Interval == 0 {
			areas[a.Name] = o.StatePoll
		}
	}
	var hostKey ssh.PublicKey
	if o.Reach.Target.HostKey != "" {
		if hostKey, _, _, _, err = ssh.ParseAuthorizedKey([]byte(o.Reach.Target.HostKey)); err != nil {
			return nil, nil, fmt.Errorf("host key: %w", err)
		}
	}
	typed := func(ctx context.Context, lines []string) { f.acct.Command(ctx, name, lines) }
	all, err := o.Areas()
	if err != nil {
		return nil, nil, err
	}
	t, err := NewSwitch(o.Kind, name, SwitchOptions{
		Dial:         d.dial,
		Session:      d.opts,
		Reread:       o.Reread,
		Save:         o.Save,
		ReloadGuard:  o.Guard,
		State:        areas,
		Areas:        all,
		StateTimeout: o.StateTimeout,
		Changed:      f.m.changed(name),
		Typed:        typed,
		Upload:       d.upload,
		Operated:     f.m.operated,
		Login:        o.Reach.Target.User,
		HostKey:      hostKey,
		Written:      o.written,
		Logger:       f.log,
		preparePasswords: func(ctx context.Context, before, desired conf.Tree) (context.Context, func() error, func(), error) {
			return f.preparePasswords(ctx, o, d, before, desired)
		},
	})
	if err != nil {
		return nil, nil, err
	}
	what := []any{"switch", o.Reach.Target.Addr, "save", o.Save, "reload-guard", o.Guard, "state", o.State.String()}
	if f.listener != nil {
		if t.senders, err = senders(ctx, o, net.DefaultResolver, resolveTimeout); err != nil {
			return nil, nil, err
		}
		what = append(what, "syslog-senders", t.senders)
	}
	return t, what, nil
}

// stop lets open calls finish for shutdownGrace, then closes the rest. A
// Set cut off this way still runs to its end on the switch.
func stop(srv *grpc.Server) {
	done := make(chan struct{})
	go func() {
		srv.GracefulStop()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(shutdownGrace):
		srv.Stop()
		<-done
	}
}
