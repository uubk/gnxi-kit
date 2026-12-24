package gnoi

import (
	"context"
	"errors"
	"time"

	spb "github.com/openconfig/gnoi/system"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/uubk/gnxi-kit/v2/cli/session"
)

const (
	// ProbeLimit bounds the time a probe may take.
	ProbeLimit = 5 * time.Minute
	// probeSlack is time a probe takes besides waiting for replies: to
	// resolve a name, and to print.
	probeSlack = 30 * time.Second
)

// Probe is a command that waits on the network, and the time it may take.
type Probe struct {
	Command string
	Timeout time.Duration
}

// run runs p on the target.
func run(ctx context.Context, t *Target, p Probe) (string, error) {
	if t.Probe == nil {
		return "", status.Error(codes.FailedPrecondition, "probes require a target that reads state")
	}
	text, err := t.Probe(ctx, p.Command, p.Timeout)
	switch {
	case ctx.Err() == nil && errors.Is(err, context.DeadlineExceeded):
		return "", status.Errorf(codes.DeadlineExceeded, "the switch did not finish the probe within %v", p.Timeout)
	case ctx.Err() != nil:
		return "", status.FromContextError(ctx.Err()).Err()
	case errors.Is(err, session.ErrRejected):
		return "", status.Errorf(codes.InvalidArgument, "the switch refuses the probe: %v", err)
	case err != nil:
		if _, ok := status.FromError(err); ok {
			return "", err
		}
		return "", status.Errorf(codes.Unavailable, "%v", err)
	}
	return text, nil
}

// Bounded is wait rounded up to a whole unit, as the switch counts it, and
// the time a probe that waits n times for it may take; an error when that
// is more than ProbeLimit. wait is positive.
func Bounded(n int64, wait, unit time.Duration) (time.Duration, time.Duration, error) {
	if wait <= ProbeLimit {
		if r := wait % unit; r != 0 {
			wait += unit - r
		}
		if n <= int64((ProbeLimit-probeSlack)/wait) {
			return wait, probeSlack + time.Duration(n)*wait, nil
		}
	}
	return 0, 0, status.Errorf(codes.InvalidArgument, "%d waits of %v take longer than the %v a probe may", n, wait, ProbeLimit-probeSlack)
}

// Ping pings a destination from the switch. The switch prints its replies
// when it is done; they are sent then.
func (y *system) Ping(req *spb.PingRequest, stream spb.System_PingServer) error {
	t := y.s.target
	if t.Probes == nil {
		return y.UnimplementedSystemServer.Ping(req, stream)
	}
	p, parse, err := t.Probes.Ping(t, req)
	if err != nil {
		return err
	}
	return probed(stream.Context(), t, p, parse, stream.Send)
}

// Traceroute traces the route to a destination from the switch. The switch
// prints the hops when it is done; they are sent then.
func (y *system) Traceroute(req *spb.TracerouteRequest, stream spb.System_TracerouteServer) error {
	t := y.s.target
	if t.Probes == nil {
		return y.UnimplementedSystemServer.Traceroute(req, stream)
	}
	p, parse, err := t.Probes.Traceroute(t, req)
	if err != nil {
		return err
	}
	return probed(stream.Context(), t, p, parse, stream.Send)
}

// probed runs p on t and sends what parse reads from its output.
func probed[R any](ctx context.Context, t *Target, p Probe, parse func(string) ([]R, error), send func(R) error) error {
	text, err := run(ctx, t, p)
	if err != nil {
		return err
	}
	resps, err := parse(text)
	if err != nil {
		return err
	}
	for _, r := range resps {
		if err := send(r); err != nil {
			return err
		}
	}
	return nil
}
