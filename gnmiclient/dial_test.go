package gnmiclient

import (
	"context"
	"log/slog"
	"net"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	gpb "github.com/openconfig/gnmi/proto/gnmi"
	"google.golang.org/grpc"
	"google.golang.org/grpc/keepalive"

	"github.com/uubk/gnxi-kit/v2/testkit"
)

// proxy forwards TCP connections to a backend, until it is told to drop
// what those it has carry: they stay open and bring nothing, as a path that
// died without a word.
type proxy struct {
	lis     net.Listener
	backend string

	mu       sync.Mutex
	conns    []net.Conn
	dead     []*atomic.Bool
	accepted int
	wg       sync.WaitGroup
}

func newProxy(t *testing.T, backend string) *proxy {
	t.Helper()
	lis, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	p := &proxy{lis: lis, backend: backend}
	p.wg.Go(p.accept)
	t.Cleanup(func() {
		lis.Close()
		p.mu.Lock()
		for _, c := range p.conns {
			c.Close()
		}
		p.mu.Unlock()
		p.wg.Wait()
	})
	return p
}

func (p *proxy) accept() {
	for {
		client, err := p.lis.Accept()
		if err != nil {
			return
		}
		server, err := net.Dial("tcp", p.backend)
		if err != nil {
			client.Close()
			continue
		}
		dead := &atomic.Bool{}
		p.mu.Lock()
		p.conns = append(p.conns, client, server)
		p.dead = append(p.dead, dead)
		p.accepted++
		p.mu.Unlock()
		p.wg.Go(func() { forward(server, client, dead) })
		p.wg.Go(func() { forward(client, server, dead) })
	}
}

// forward copies src to dst, and drops what it reads once dead.
func forward(dst, src net.Conn, dead *atomic.Bool) {
	buf := make([]byte, 32<<10)
	for {
		n, err := src.Read(buf)
		if err != nil {
			dst.Close()
			return
		}
		if dead.Load() {
			continue
		}
		if _, err := dst.Write(buf[:n]); err != nil {
			return
		}
	}
}

// drop makes the connections so far carry nothing.
func (p *proxy) drop() {
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, d := range p.dead {
		d.Store(true)
	}
}

func (p *proxy) connections() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.accepted
}

type liveServer struct {
	gpb.UnimplementedGNMIServer
	requests atomic.Int32
}

func (s *liveServer) Subscribe(stream gpb.GNMI_SubscribeServer) error {
	if _, err := stream.Recv(); err != nil {
		return err
	}
	s.requests.Add(1)
	if err := stream.Send(&gpb.SubscribeResponse{Response: &gpb.SubscribeResponse_SyncResponse{SyncResponse: true}}); err != nil {
		return err
	}
	for {
		select {
		case <-stream.Context().Done():
			return nil
		case <-time.After(50 * time.Millisecond):
			if err := stream.Send(&gpb.SubscribeResponse{Response: &gpb.SubscribeResponse_Update{Update: &gpb.Notification{}}}); err != nil {
				return err
			}
		}
	}
}

// A connection that brings nothing and does not end is replaced, and the
// subscription runs again on the new one. grpc-go 1.85 pings no more often
// than every 10 s, which is how long the test takes at least.
func TestDialReplacesADeadConnection(t *testing.T) {
	lis, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	srv := &liveServer{}
	server := grpc.NewServer()
	gpb.RegisterGNMIServer(server, srv)
	go func() { _ = server.Serve(lis) }()
	t.Cleanup(server.Stop)
	p := newProxy(t, lis.Addr().String())
	conn, err := dial(p.lis.Addr().String(), nil, Credentials{}, keepalive.ClientParameters{Time: 10 * time.Second, Timeout: 500 * time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	// A heartbeat this long has the subscription stall once before the
	// ping, so that the subscriber's own wait stays short.
	s := New(conn, Options{Paths: []*gpb.Path{{}}, Heartbeat: 2 * time.Second, Retry: 50 * time.Millisecond, Log: slog.New(slog.DiscardHandler)})
	ctx, cancel := context.WithCancel(t.Context())
	var wg sync.WaitGroup
	wg.Go(func() { s.Run(ctx) })
	defer func() { cancel(); wg.Wait() }()
	testkit.Eventually(t, "the subscriber is synced", func() bool { return s.Status().Synced })
	p.drop()
	testkit.Within(t, 45*time.Second, "the subscription runs on a second connection", func() bool {
		return p.connections() >= 2 && srv.requests.Load() >= 2 && s.Status().Synced
	})
	if n := p.connections(); n != 2 {
		t.Errorf("%d connections were made", n)
	}
}
