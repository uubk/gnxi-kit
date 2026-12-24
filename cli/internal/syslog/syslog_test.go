package syslog_test

import (
	"context"
	"log/slog"
	"net"
	"net/netip"
	"testing"
	"time"

	"github.com/uubk/gnxi-kit/v2/cli/internal/syslog"
)

func TestListener(t *testing.T) {
	const other = "192.0.2.1"
	cases := []struct {
		name string
		// senders are those the listener takes; the test sends from the
		// loopback address.
		senders []string
		msg     string
		changed bool
		dropped bool
	}{
		{name: "running configuration", senders: []string{"127.0.0.1"}, msg: "<190>Nov 27 10:00:00 sw Security: running-config was changed from ssh", changed: true},
		{name: "trap text", senders: []string{other, "127.0.0.1"}, msg: "Running-config was changed from telnet.", changed: true},
		{name: "startup configuration", senders: []string{"127.0.0.1"}, msg: "<14>0d18h46m28s:I:Security: startup-config was changed by operator from console", changed: true},
		{name: "another message", senders: []string{"127.0.0.1"}, msg: "<14>System: Interface ethernet 1/1/1, state up"},
		{name: "another sender", senders: []string{other}, msg: "running-config was changed from console", dropped: true},
		{name: "an IPv4-mapped sender", senders: []string{"::ffff:127.0.0.1"}, msg: "running-config was changed from console", changed: true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			conn, err := net.ListenPacket("udp4", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			var senders []netip.Addr
			for _, s := range c.senders {
				senders = append(senders, netip.MustParseAddr(s))
			}
			changes := make(chan struct{}, 1)
			l := syslog.New(conn, slog.New(slog.DiscardHandler))
			if _, err := l.Route(senders, func() { changes <- struct{}{} }, slog.New(slog.DiscardHandler)); err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithCancel(t.Context())
			done := make(chan struct{})
			go func() {
				defer close(done)
				l.Run(ctx)
			}()
			defer func() {
				cancel()
				<-done
			}()
			send(t, conn.LocalAddr(), c.msg)
			// A change comes soon; that none comes takes a while to tell.
			wait := 200 * time.Millisecond
			if c.changed {
				wait = 5 * time.Second
			}
			select {
			case <-changes:
				if !c.changed {
					t.Error("changed for a message that tells of no change")
				}
			case <-time.After(wait):
				if c.changed {
					t.Error("no change reported")
				}
			}
			if got := l.Dropped() > 0; got != c.dropped {
				t.Errorf("dropped %d; want some %t", l.Dropped(), c.dropped)
			}
		})
	}
}

func send(t *testing.T, to net.Addr, msg string) {
	t.Helper()
	c, err := net.Dial("udp4", to.String())
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if _, err := c.Write([]byte(msg)); err != nil {
		t.Fatal(err)
	}
}

// Run ends when its context does.
func TestListenerStops(t *testing.T) {
	conn, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	l := syslog.New(conn, slog.New(slog.DiscardHandler))
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() {
		defer close(done)
		l.Run(ctx)
	}()
	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("Run does not stop")
	}
}
