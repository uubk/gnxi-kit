package metrics

import (
	"context"
	"runtime"
	"runtime/debug"
	"strings"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/status"

	"github.com/uubk/gnxi-kit/v2/auth"
)

// GatewayLabel is the target label of the gateway itself, and of a name it
// does not serve.
const GatewayLabel = ""

// Calls counts the gRPC calls of a gateway: those ended, by target,
// service, method and code, how long they took, those in progress, and
// those refused. Its metric names start with the prefix of the gateway,
// such as "vyos_gnmi".
type Calls struct {
	rpcs         Counter
	duration     Histogram
	inFlight     Gauge
	AuthFailures Counter
	// served maps the target a call named to its label: GatewayLabel for
	// one the gateway does not serve, as a caller names any it likes and
	// each would be a series of its own.
	served func(string) string
}

// rpcBuckets are the bounds of call durations, in seconds.
var rpcBuckets = []float64{0.005, 0.025, 0.1, 0.5, 1, 2.5, 10, 30, 120}

// Build is the version of a gateway and the revision it was built from, as
// a stamped build sets them; empty for those of Go's build information.
type Build struct{ Version, Revision string }

// NewCalls registers the metrics of the calls, and those of the build and
// the start of the process, in r. served maps a target name to its label.
func NewCalls(r *Registry, prefix string, b Build, served func(string) string) *Calls {
	version, revision := "unknown", "unknown"
	if info, ok := debug.ReadBuildInfo(); ok {
		if info.Main.Version != "" {
			version = info.Main.Version
		}
		for _, s := range info.Settings {
			if s.Key == "vcs.revision" {
				revision = s.Value
			}
		}
	}
	if b.Version != "" {
		version = b.Version
	}
	if b.Revision != "" {
		revision = b.Revision
	}
	r.Gauge(prefix+"_build_info", "The build of the gateway; the value is 1.", "version", "revision", "goversion").
		Set(1, version, revision, runtime.Version())
	r.Gauge(prefix+"_start_time_seconds", "When the gateway started, in seconds since the epoch.").
		Set(float64(time.Now().UnixNano()) / 1e9)
	return &Calls{
		rpcs: r.Counter(prefix+"_rpcs_total", "Calls ended, by target, gRPC service, method and status code. "+
			"The target is empty for the gateway itself and for a name it does not serve.", "target", "service", "method", "code"),
		duration: r.Histogram(prefix+"_rpc_duration_seconds",
			"How long calls took, by target as for "+prefix+"_rpcs_total; for a stream, such as Subscribe, how long it was open.",
			rpcBuckets, "target", "service", "method"),
		inFlight: r.Gauge(prefix+"_rpcs_in_flight", "Calls in progress.", "service", "method"),
		AuthFailures: r.Counter(prefix+"_auth_failures_total",
			"Calls refused, by target as for "+prefix+"_rpcs_total, how the caller tried to authenticate (none, certificate, token, password) "+
				"and why (unauthenticated, permission_denied).", "target", "method", "reason"),
		served: served,
	}
}

// Served is the label of the target name.
func (c *Calls) Served(name string) string { return c.served(name) }

func (c *Calls) call(ctx context.Context, fullMethod string, handle func(context.Context) error) error {
	service, method, _ := strings.Cut(strings.TrimPrefix(fullMethod, "/"), "/")
	ctx, reached := auth.Reached(ctx)
	c.inFlight.Add(1, service, method)
	started := time.Now()
	err := handle(ctx)
	c.inFlight.Add(-1, service, method)
	target := c.served(reached())
	c.duration.Observe(time.Since(started).Seconds(), target, service, method)
	st, ok := status.FromError(err)
	if !ok {
		st = status.FromContextError(err)
	}
	c.rpcs.Inc(target, service, method, st.Code().String())
	return err
}

// Unary counts unary calls. It goes before the gate, so that a call the
// gate refuses counts too.
func (c *Calls) Unary(ctx context.Context, req any, info *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (resp any, err error) {
	err = c.call(ctx, info.FullMethod, func(ctx context.Context) error {
		resp, err = handler(ctx, req)
		return err
	})
	return resp, err
}

// Stream counts streams, as Unary does.
func (c *Calls) Stream(srv any, ss grpc.ServerStream, info *grpc.StreamServerInfo, handler grpc.StreamHandler) error {
	return c.call(ss.Context(), info.FullMethod, func(ctx context.Context) error { return handler(srv, counted{ServerStream: ss, ctx: ctx}) })
}

// counted is a stream whose context records the target it reaches.
type counted struct {
	grpc.ServerStream
	ctx context.Context
}

func (c counted) Context() context.Context { return c.ctx }
