package gateway

import (
	"context"
	"net"
	"testing"
	"time"

	"github.com/uubk/gnxi-kit/v2/cli/reach"
)

// A resolver that does not answer delays the start by the wait at most.
func TestSendersResolverSilent(t *testing.T) {
	t.Parallel()
	silent := &net.Resolver{PreferGo: true, Dial: func(context.Context, string, string) (net.Conn, error) {
		c, other := net.Pipe()
		t.Cleanup(func() { other.Close() })
		return c, nil
	}}
	o := Options{Reach: reach.Flags{Target: reach.Hop{Addr: "sw.example:22"}}}
	started := time.Now()
	const wait = 200 * time.Millisecond
	if _, err := senders(context.Background(), o, silent, wait); err == nil || time.Since(started) > wait+2*time.Second {
		t.Errorf("senders: %v after %v; want an error within %v", err, time.Since(started), wait)
	}
}
