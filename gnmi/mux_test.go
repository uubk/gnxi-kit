package gnmi_test

import (
	"context"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	pb "github.com/openconfig/gnmi/proto/gnmi"
	"github.com/uubk/gnxi-kit/v2/auth"
	"github.com/uubk/gnxi-kit/v2/gnmi"
	"github.com/uubk/gnxi-kit/v2/gnmitest"
	"github.com/uubk/gnxi-kit/v2/internal/modeltest"
	"github.com/uubk/gnxi-kit/v2/store"
	"github.com/uubk/gnxi-kit/v2/target"
	"github.com/uubk/gnxi-kit/v2/tree"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
)

type waitingWriter struct {
	*gnmitest.Source
	started chan struct{}
}

func (w *waitingWriter) Change(ctx context.Context, _ func(*tree.Node) (*tree.Node, error)) (*tree.Snapshot, error) {
	close(w.started)
	<-ctx.Done()
	return nil, status.FromContextError(ctx.Err()).Err()
}

func TestReplacementCancelsPendingSet(t *testing.T) {
	fleet := target.New[*gnmi.Server]("router", nil)
	w := &waitingWriter{started: make(chan struct{})}
	s := gnmi.NewServer(model(w), slog.New(slog.DiscardHandler))
	fleet.Put("router", s)
	c := gnmitest.Serve(t, gnmi.NewMux(fleet.Resolve))
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() { _, e := c.Set(ctx, &pb.SetRequest{}); done <- e }()
	select {
	case <-w.started:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	fleet.Put("router", s)
	if e := <-done; status.Code(e) != codes.Unavailable {
		t.Fatalf("replacement returned %v", e)
	}
}

type observedStream struct {
	grpc.ServerStream
	started, finished chan struct{}
}

func (s observedStream) SendMsg(m any) error {
	if m.(*pb.SubscribeResponse).GetSyncResponse() {
		close(s.started)
		defer close(s.finished)
	}
	return s.ServerStream.SendMsg(m)
}

func TestRemovalUnblocksSendToIdleClient(t *testing.T) {
	fleet := target.New[*gnmi.Server]("router", nil)
	doc := `{"demo":{"system":{"host-name":"` + strings.Repeat("x", 2<<20) + `"}}}`
	src := gnmitest.NewSource(gnmitest.Tree(t, root, doc), at)
	fleet.Put("router", gnmi.NewServer(model(src), slog.New(slog.DiscardHandler)))
	started, finished := make(chan struct{}), make(chan struct{})
	ended := make(chan error, 1)
	client := gnmitest.Serve(t, gnmi.NewMux(fleet.Resolve), grpc.StreamInterceptor(func(srv any, stream grpc.ServerStream, _ *grpc.StreamServerInfo, next grpc.StreamHandler) error {
		e := next(srv, observedStream{stream, started, finished})
		ended <- e
		return e
	}))
	ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
	defer cancel()
	stream, e := client.Subscribe(ctx)
	if e != nil {
		t.Fatal(e)
	}
	if e = stream.Send(&pb.SubscribeRequest{Request: &pb.SubscribeRequest_Subscribe{Subscribe: &pb.SubscriptionList{Mode: pb.SubscriptionList_ONCE}}}); e != nil {
		t.Fatal(e)
	}
	// No Recv: the initial snapshot fills the HTTP/2 stream window, blocking sync.
	select {
	case <-started:
	case <-ctx.Done():
		t.Fatal("sync send never started")
	}
	fleet.Remove("router")
	select {
	case e := <-ended:
		if status.Code(e) != codes.Unavailable {
			t.Fatal(e)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("handler still blocked by idle client")
	}
	select {
	case <-finished:
	case <-ctx.Done():
		t.Fatal("transport send did not exit")
	}
}

func TestAuthenticatedTargets(t *testing.T) {
	log := slog.New(slog.DiscardHandler)
	file := filepath.Join(t.TempDir(), "credentials")
	if err := os.WriteFile(file, []byte("token reader read-only abc targets=ap-*\ntoken owner admin xyz targets=controller\n"), 0600); err != nil {
		t.Fatal(err)
	}
	store, err := auth.Load(t.Context(), store.File(file), log, time.Now)
	if err != nil {
		t.Fatal(err)
	}
	targeted := map[string]bool{}
	for _, m := range gnmi.Targeted() {
		targeted[m] = true
	}
	gate := auth.New(auth.Options{Credentials: store, Roles: gnmi.Roles(), Targeted: targeted})
	fleet := target.New[*gnmi.Server]("controller", gate.Target)
	src := gnmitest.NewWriter(gnmitest.Tree(t, root, `{"demo":{"system":{"password":"hidden","host-name":"test"}}}`), at)
	fleet.Put("controller", gnmi.NewServer(model(src), log))
	ap := modeltest.State()
	fleet.Put("ap-1", gnmi.NewServer(gnmi.Model{Schema: ap, Source: gnmitest.NewSource(gnmitest.Tree(t, ap.Root, `{"test-oper":{}}`), at)}, log))
	client := gnmitest.Serve(t, gnmi.NewMux(fleet.Resolve), grpc.UnaryInterceptor(gate.Unary()), grpc.StreamInterceptor(gate.Stream()))
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	reader := metadata.AppendToOutgoingContext(ctx, "authorization", "Bearer abc")
	owner := metadata.AppendToOutgoingContext(ctx, "authorization", "Bearer xyz")
	device := metadata.AppendToOutgoingContext(reader, auth.TargetKey, "ap-1")
	for _, tc := range []struct {
		ctx    context.Context
		module string
		code   codes.Code
	}{{owner, root.Module, codes.OK}, {device, ap.Module, codes.OK}, {reader, "", codes.PermissionDenied}} {
		r, err := client.Capabilities(tc.ctx, &pb.CapabilityRequest{})
		if status.Code(err) != tc.code || err == nil && (len(r.SupportedModels) != 1 || r.SupportedModels[0].Name != tc.module) {
			t.Fatal(r, err)
		}
	}
	r, err := client.Get(owner, &pb.GetRequest{})
	if err != nil {
		t.Fatal(err)
	}
	if got := gnmitest.Value(r.Notification[0].Update[0].Val); got != `{"demo":{"system":{"host-name":"test"}}}` {
		t.Errorf("public tree: %s", got)
	}
	_, err = client.Get(device, &pb.GetRequest{Prefix: &pb.Path{Target: "controller"}})
	if status.Code(err) != codes.InvalidArgument {
		t.Fatalf("conflict: %v", err)
	}
	st, err := client.Subscribe(reader)
	if err != nil {
		t.Fatal(err)
	}
	err = st.Send(&pb.SubscribeRequest{Request: &pb.SubscribeRequest_Subscribe{Subscribe: &pb.SubscriptionList{Prefix: &pb.Path{Target: "ap-1"}, UpdatesOnly: true, Mode: pb.SubscriptionList_STREAM}}})
	if err != nil {
		t.Fatal(err)
	}
	if r, err := st.Recv(); err != nil || !r.GetSyncResponse() {
		t.Fatal(r, err)
	}
	fleet.Remove("ap-1")
	if _, err := st.Recv(); status.Code(err) != codes.Unavailable {
		t.Fatal(err)
	}
}
