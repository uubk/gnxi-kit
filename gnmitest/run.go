package gnmitest

import (
	"context"
	"errors"
	"io"
	"net"
	"testing"
	"time"

	gpb "github.com/openconfig/gnmi/proto/gnmi"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"

	"github.com/uubk/gnxi-kit/v2/testkit"
)

// Watch subscribes to the path ON_CHANGE without the values it has, and
// returns the notifications that follow as Lines renders them; an error of
// the stream is one line.
func Watch(t *testing.T, c gpb.GNMIClient, path string) <-chan []string {
	t.Helper()
	stream, err := c.Subscribe(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	err = stream.Send(&gpb.SubscribeRequest{Request: &gpb.SubscribeRequest_Subscribe{Subscribe: &gpb.SubscriptionList{
		Mode:         gpb.SubscriptionList_STREAM,
		UpdatesOnly:  true,
		Subscription: []*gpb.Subscription{{Path: Path(path), Mode: gpb.SubscriptionMode_ON_CHANGE}},
	}}})
	if err != nil {
		t.Fatal(err)
	}
	if resp, err := stream.Recv(); err != nil || !resp.GetSyncResponse() {
		t.Fatalf("first answer of the stream: %v %v", resp, err)
	}
	notes := make(chan []string, 16)
	// Ends with the test: a reader that is gone does not hold it.
	send := func(lines []string) bool {
		select {
		case notes <- lines:
			return true
		case <-t.Context().Done():
			return false
		}
	}
	go func() {
		for {
			resp, err := stream.Recv()
			if err != nil {
				if !errors.Is(err, io.EOF) && status.Code(err) != codes.Canceled {
					send([]string{err.Error()})
				}
				return
			}
			if !send(Lines(resp.GetUpdate())) {
				return
			}
		}
	}()
	return notes
}

// limit bounds the start and the stop of a server that Run runs.
const limit = 5 * time.Second

// Running is a gNMI server that runs until the test ends.
type Running struct {
	Client gpb.GNMIClient
	// Conn is the connection of Client, for the server's other services.
	Conn *grpc.ClientConn
	// Log is what the server logs.
	Log    *testkit.Buffer
	cancel context.CancelFunc
	done   chan error
}

// Run runs serve, which logs to log and calls ready with the address it
// serves gNMI on, until the test ends; it returns once there is a client
// of the server, which dials with opts.
func Run(t *testing.T, serve func(ctx context.Context, log io.Writer, ready func(net.Addr)) error, opts ...grpc.DialOption) *Running {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	r := &Running{Log: &testkit.Buffer{}, cancel: cancel, done: make(chan error, 1)}
	ready := make(chan net.Addr, 1)
	go func() { r.done <- serve(ctx, r.Log, func(a net.Addr) { ready <- a }) }()
	t.Cleanup(func() {
		if err := r.Stop(t); err != nil {
			t.Errorf("the server: %v", err)
		}
	})
	var addr net.Addr
	select {
	case addr = <-ready:
	case err := <-r.done:
		r.done <- err
		t.Fatalf("the server ended: %v\n%s", err, r.Log.String())
	case <-time.After(limit):
		t.Fatal("not serving")
	}
	conn, err := grpc.NewClient(addr.String(), append([]grpc.DialOption{grpc.WithTransportCredentials(insecure.NewCredentials())}, opts...)...)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	r.Client, r.Conn = gpb.NewGNMIClient(conn), conn
	return r
}

// Stop ends the server and returns what it ended with; a server that does
// not end within a few seconds fails the test. A later Stop returns nil.
func (r *Running) Stop(t *testing.T) error {
	t.Helper()
	r.cancel()
	select {
	case err, open := <-r.done:
		if open {
			close(r.done)
		}
		return err
	case <-time.After(limit):
		t.Error("the server does not stop")
		return nil
	}
}
