package gnoi

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/uubk/gnxi-kit/v2/cli/session"
)

// A probe the switch does not finish in its time is DeadlineExceeded; one
// whose client goes away is Canceled.
func TestRunTimeout(t *testing.T) {
	timedOut := &Target{Probe: func(context.Context, string, time.Duration) (string, error) {
		return "", fmt.Errorf("%q: %w", "ping 10.1.2.3", context.DeadlineExceeded)
	}}
	if _, err := run(t.Context(), timedOut, Probe{Command: "ping 10.1.2.3", Timeout: time.Second}); status.Code(err) != codes.DeadlineExceeded {
		t.Errorf("a probe that timed out: %v; want DeadlineExceeded", err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := run(ctx, timedOut, Probe{Command: "ping 10.1.2.3", Timeout: time.Second}); status.Code(err) != codes.Canceled {
		t.Errorf("a probe whose client went away: %v; want Canceled", err)
	}
}

// A probe the switch refuses is InvalidArgument, with what the switch said.
func TestRunRefused(t *testing.T) {
	refused := &Target{Probe: func(context.Context, string, time.Duration) (string, error) {
		return "", fmt.Errorf("%q: %w: %s", "ping x", session.ErrRejected, "% Unrecognized host or address, or protocol not running.")
	}}
	_, err := run(t.Context(), refused, Probe{Command: "ping x", Timeout: time.Second})
	if status.Code(err) != codes.InvalidArgument || !strings.Contains(err.Error(), "% Unrecognized host") {
		t.Errorf("a probe the switch refuses: %v; want InvalidArgument with its words", err)
	}
}

// Waits are rounded up to the unit the switch counts in, and a probe that
// would take longer than ProbeLimit is refused.
func TestBounded(t *testing.T) {
	wait, timeout, err := Bounded(5, 1500*time.Millisecond, time.Second)
	if err != nil || wait != 2*time.Second || timeout != probeSlack+10*time.Second {
		t.Errorf("Bounded(5, 1.5s, 1s) = %v, %v, %v", wait, timeout, err)
	}
	if _, _, err := Bounded(1000, time.Second, time.Second); status.Code(err) != codes.InvalidArgument {
		t.Errorf("1000 waits of a second: %v; want InvalidArgument", err)
	}
	if _, _, err := Bounded(1, 2*ProbeLimit, time.Second); status.Code(err) != codes.InvalidArgument {
		t.Errorf("a wait beyond the limit: %v; want InvalidArgument", err)
	}
}
