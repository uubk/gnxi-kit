package gnmi

import (
	"errors"
	"io"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	gpb "github.com/openconfig/gnmi/proto/gnmi"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/uubk/gnxi-kit/v2/gnmitest"
	"github.com/uubk/gnxi-kit/v2/internal/modeltest"
	"github.com/uubk/gnxi-kit/v2/testkit"
)

const subConfig = `{"demo":{"interfaces":{"ethernet":[{"name":"eth0","mtu":"1500","description":"up"},{"name":"eth1"}]},"system":{"host-name":"r1"}}}`

var t0 = time.Unix(1_800_000_000, 0)

// fakeClock fires its timers when the test advances it.
type fakeClock struct {
	mu      sync.Mutex
	now     time.Time
	waiters []waiter
}

type waiter struct {
	at time.Time
	ch chan time.Time
}

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *fakeClock) After(d time.Duration) <-chan time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	w := waiter{at: c.now.Add(d), ch: make(chan time.Time, 1)}
	if d <= 0 {
		w.ch <- c.now
		return w.ch
	}
	c.waiters = append(c.waiters, w)
	return w.ch
}

// advance waits for a timer to be set, moves the time on and fires the
// timers that are due.
func (c *fakeClock) advance(t *testing.T, d time.Duration) {
	t.Helper()
	testkit.Eventually(t, "a timer of the server", func() bool {
		c.mu.Lock()
		defer c.mu.Unlock()
		return len(c.waiters) > 0
	})
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
	var rest []waiter
	for _, w := range c.waiters {
		if w.at.After(c.now) {
			rest = append(rest, w)
			continue
		}
		w.ch <- c.now
	}
	c.waiters = rest
}

type subRig struct {
	t      *testing.T
	client gpb.GNMIClient
	src    *gnmitest.Source
	clock  *fakeClock
}

func newSubRig(t *testing.T) *subRig {
	t.Helper()
	src := gnmitest.NewSource(gnmitest.Tree(t, modeltest.Config, subConfig), t0)
	clock := &fakeClock{now: t0}
	srv := newServer(Model{Schema: modeltest.ConfigModule, Source: src}, slog.New(slog.DiscardHandler), clock)
	return &subRig{t: t, client: gnmitest.Serve(t, srv), src: src, clock: clock}
}

func (r *subRig) publish(demo string, at time.Time) {
	r.t.Helper()
	r.src.Publish(gnmitest.Tree(r.t, modeltest.Config, demo), at)
}

// session is one Subscribe call; a single goroutine receives for it.
type session struct {
	gpb.GNMI_SubscribeClient
	received chan received
}

type received struct {
	resp *gpb.SubscribeResponse
	err  error
}

func (r *subRig) open(req *gpb.SubscribeRequest) *session {
	r.t.Helper()
	stream, err := r.client.Subscribe(r.t.Context())
	if err != nil {
		r.t.Fatal(err)
	}
	if err := stream.Send(req); err != nil {
		r.t.Fatal(err)
	}
	s := &session{GNMI_SubscribeClient: stream, received: make(chan received, 16)}
	go func() {
		for {
			resp, err := stream.Recv()
			s.received <- received{resp, err}
			if err != nil {
				return
			}
		}
	}()
	return s
}

func list(mode gpb.SubscriptionList_Mode, subs ...*gpb.Subscription) *gpb.SubscribeRequest {
	return &gpb.SubscribeRequest{Request: &gpb.SubscribeRequest_Subscribe{Subscribe: &gpb.SubscriptionList{Mode: mode, Subscription: subs}}}
}

func sub(path string) *gpb.Subscription { return &gpb.Subscription{Path: gnmitest.Path(path)} }

func sample(path string, every time.Duration) *gpb.Subscription {
	return &gpb.Subscription{Path: gnmitest.Path(path), Mode: gpb.SubscriptionMode_SAMPLE, SampleInterval: uint64(every)}
}

// next returns the next message: the lines of a notification joined by
// "; ", "sync", "EOF", or the status code of the error.
func next(t *testing.T, s *session) (string, *gpb.Notification) {
	t.Helper()
	select {
	case r := <-s.received:
		switch {
		case errors.Is(r.err, io.EOF):
			return "EOF", nil
		case r.err != nil:
			return status.Code(r.err).String(), nil
		case r.resp.GetSyncResponse():
			return "sync", nil
		}
		return strings.Join(gnmitest.Lines(r.resp.GetUpdate()), "; "), r.resp.GetUpdate()
	case <-time.After(3 * time.Second):
		t.Fatal("no message from the server")
		return "", nil
	}
}

func expect(t *testing.T, s *session, want ...string) {
	t.Helper()
	for _, w := range want {
		if got, _ := next(t, s); got != w {
			t.Fatalf("got  %q\nwant %q", got, w)
		}
	}
}

// quiet checks that the server sends nothing for a moment.
func quiet(t *testing.T, s *session) {
	t.Helper()
	select {
	case r := <-s.received:
		t.Fatalf("unexpected message %v %v", r.resp, r.err)
	case <-time.After(60 * time.Millisecond):
	}
}

func TestSubscribeOnce(t *testing.T) {
	r := newSubRig(t)
	stream := r.open(list(gpb.SubscriptionList_ONCE, sub("/demo/system/host-name"), sub("/demo/interfaces/dummy"), sub("/demo:demo/interfaces/ethernet[name=eth1]")))
	got, n := next(t, stream)
	if want := `/demo/system/host-name "r1"; /demo:demo/interfaces/ethernet[name=eth1] {"name":"eth1"}`; got != want {
		t.Errorf("got %q", got)
	}
	if n.Timestamp != t0.UnixNano() {
		t.Errorf("timestamp %d", n.Timestamp)
	}
	expect(t, stream, "sync", "EOF")

	// No path holds data: no notification.
	expect(t, r.open(list(gpb.SubscriptionList_ONCE, sub("/demo/interfaces/dummy"))), "sync", "EOF")

	// No subscriptions: the prefix.
	req := list(gpb.SubscriptionList_ONCE)
	req.GetSubscribe().Prefix = gnmitest.Path("/demo/system")
	req.GetSubscribe().Prefix.Target = "router1"
	stream = r.open(req)
	got, n = next(t, stream)
	if got != `/ {"host-name":"r1"}` || n.Prefix.GetTarget() != "router1" {
		t.Errorf("prefix subscription: %q, prefix %v", got, n.Prefix)
	}
	expect(t, stream, "sync", "EOF")

	// updates_only: the sync alone.
	req = list(gpb.SubscriptionList_ONCE, sub("/demo/system"))
	req.GetSubscribe().UpdatesOnly = true
	expect(t, r.open(req), "sync", "EOF")

	// JSON_IETF.
	req = list(gpb.SubscriptionList_ONCE, sub("/demo/system"))
	req.GetSubscribe().Encoding = gpb.Encoding_JSON_IETF
	expect(t, r.open(req), `/demo/system {"demo:host-name":"r1"}`, "sync", "EOF")
}

func TestSubscribeErrors(t *testing.T) {
	r := newSubRig(t)
	bad := func(mutate func(*gpb.SubscriptionList)) *gpb.SubscribeRequest {
		req := list(gpb.SubscriptionList_STREAM, sub("/demo/system"))
		mutate(req.GetSubscribe())
		return req
	}
	cases := []struct {
		name string
		req  *gpb.SubscribeRequest
		want codes.Code
	}{
		{"poll first", &gpb.SubscribeRequest{Request: &gpb.SubscribeRequest_Poll{Poll: &gpb.Poll{}}}, codes.InvalidArgument},
		{"proto encoding", bad(func(l *gpb.SubscriptionList) { l.Encoding = gpb.Encoding_PROTO }), codes.Unimplemented},
		{"unknown model", bad(func(l *gpb.SubscriptionList) { l.UseModels = []*gpb.ModelData{{Name: "other"}} }), codes.InvalidArgument},
		{"wildcard", bad(func(l *gpb.SubscriptionList) {
			l.Subscription = []*gpb.Subscription{sub("/demo/interfaces/ethernet[name=*]")}
		}), codes.Unimplemented},
		{"unknown node", bad(func(l *gpb.SubscriptionList) { l.Subscription = []*gpb.Subscription{sub("/demo/nonsense")} }), codes.NotFound},
		{"missing key", bad(func(l *gpb.SubscriptionList) {
			l.Subscription = []*gpb.Subscription{sub("/demo/interfaces/ethernet/mtu")}
		}), codes.InvalidArgument},
		{"short sample interval", bad(func(l *gpb.SubscriptionList) {
			l.Subscription = []*gpb.Subscription{sample("/demo/system", 500*time.Millisecond)}
		}), codes.InvalidArgument},
		{"short heartbeat", bad(func(l *gpb.SubscriptionList) { l.Subscription[0].HeartbeatInterval = uint64(time.Millisecond) }), codes.InvalidArgument},
		{"unknown mode", bad(func(l *gpb.SubscriptionList) { l.Subscription[0].Mode = 9 }), codes.InvalidArgument},
	}
	for _, c := range cases {
		if got, _ := next(t, r.open(c.req)); got != c.want.String() {
			t.Errorf("%s: got %s, want %s", c.name, got, c.want)
		}
	}
	// qos, allow_aggregation and the subscription mode are ignored in ONCE.
	req := list(gpb.SubscriptionList_ONCE, &gpb.Subscription{Path: gnmitest.Path("/demo/system"), Mode: 9, SampleInterval: 5})
	req.GetSubscribe().Qos = &gpb.QOSMarking{Marking: 3}
	req.GetSubscribe().AllowAggregation = true
	expect(t, r.open(req), `/demo/system {"host-name":"r1"}`, "sync", "EOF")

	r.src.Withdraw()
	if got, _ := next(t, r.open(list(gpb.SubscriptionList_ONCE, sub("/demo/system")))); got != codes.Unavailable.String() {
		t.Errorf("no data: got %s", got)
	}
}

func TestSubscribePoll(t *testing.T) {
	r := newSubRig(t)
	req := list(gpb.SubscriptionList_POLL, sub("/demo/system/host-name"))
	req.GetSubscribe().UpdatesOnly = true
	stream := r.open(req)
	expect(t, stream, "sync")
	poll := &gpb.SubscribeRequest{Request: &gpb.SubscribeRequest_Poll{Poll: &gpb.Poll{}}}
	if err := stream.Send(poll); err != nil {
		t.Fatal(err)
	}
	expect(t, stream, `/demo/system/host-name "r1"`, "sync")
	r.publish(`{"demo":{"system":{"host-name":"r2"}}}`, t0.Add(time.Second))
	if err := stream.Send(poll); err != nil {
		t.Fatal(err)
	}
	expect(t, stream, `/demo/system/host-name "r2"`, "sync")
	r.src.Withdraw()
	if err := stream.Send(poll); err != nil {
		t.Fatal(err)
	}
	expect(t, stream, codes.Unavailable.String())

	r.publish(subConfig, t0)
	stream = r.open(list(gpb.SubscriptionList_POLL, sub("/demo/system/host-name")))
	expect(t, stream, `/demo/system/host-name "r1"`, "sync")
	if err := stream.Send(list(gpb.SubscriptionList_POLL, sub("/demo/system"))); err != nil {
		t.Fatal(err)
	}
	expect(t, stream, codes.InvalidArgument.String())
}

func TestSubscribeOnChange(t *testing.T) {
	for _, mode := range []gpb.SubscriptionMode{gpb.SubscriptionMode_ON_CHANGE, gpb.SubscriptionMode_TARGET_DEFINED} {
		r := newSubRig(t)
		req := list(gpb.SubscriptionList_STREAM,
			&gpb.Subscription{Path: gnmitest.Path("demo:/ethernet[name=eth0]"), Mode: mode},
			&gpb.Subscription{Path: gnmitest.Path("/ethernet[name=eth1]/mtu"), Mode: mode})
		req.GetSubscribe().Prefix = gnmitest.Path("/demo:demo/interfaces")
		stream := r.open(req)
		expect(t, stream, `demo:/ethernet[name=eth0] {"name":"eth0","description":"up","mtu":1500}`, "sync")

		// One leaf changes: that leaf, canonical and relative to the prefix.
		t1 := t0.Add(time.Second)
		r.publish(`{"demo":{"interfaces":{"ethernet":[{"name":"eth0","mtu":"9000","description":"up"},{"name":"eth1"}]},"system":{"host-name":"other"}}}`, t1)
		got, n := next(t, stream)
		if got != `demo:/ethernet[name=eth0]/mtu 9000` || n.Timestamp != t1.UnixNano() || gnmitest.Text(n.Prefix) != "/demo:demo/interfaces" {
			t.Errorf("%v: got %q at %d, prefix %v", mode, got, n.Timestamp, n.Prefix)
		}

		// Published again unchanged: nothing.
		r.publish(`{"demo":{"interfaces":{"ethernet":[{"name":"eth0","mtu":"9000","description":"up"},{"name":"eth1"}]},"system":{"host-name":"other"}}}`, t1.Add(time.Second))
		quiet(t, stream)

		// A leaf appears, one disappears; the entry of the second subscription gains its leaf.
		r.publish(`{"demo":{"interfaces":{"ethernet":[{"name":"eth0","mtu":"9000","disable":[null]},{"name":"eth1","mtu":"1400"}]}}}`, t1.Add(2*time.Second))
		expect(t, stream, `demo:/ethernet[name=eth0]/disable [null]; /ethernet[name=eth1]/mtu 1400; delete demo:/ethernet[name=eth0]/description`)

		// Withdrawn: nothing; back again: the difference to what was sent last.
		r.src.Withdraw()
		quiet(t, stream)
		r.publish(`{"demo":{"interfaces":{"ethernet":[{"name":"eth0","mtu":"9001","disable":[null]},{"name":"eth1","mtu":"1400"}]}}}`, t1.Add(3*time.Second))
		expect(t, stream, `demo:/ethernet[name=eth0]/mtu 9001`)

		// The entry goes: one delete of it. The parent of the other path goes: a delete of that path.
		r.publish(`{"demo":{"system":{}}}`, t1.Add(4*time.Second))
		expect(t, stream, `delete demo:/ethernet[name=eth0]; delete /ethernet[name=eth1]/mtu`)
	}
}

func TestSubscribeOnChangeRoot(t *testing.T) {
	r := newSubRig(t)
	req := list(gpb.SubscriptionList_STREAM)
	req.GetSubscribe().UpdatesOnly = true
	stream := r.open(req)
	expect(t, stream, "sync")
	r.publish(`{"demo":{"interfaces":{"ethernet":[{"name":"eth0","mtu":"1500","description":"up"}]},"system":{"host-name":"r2"},"service":{"ssh":{}}}}`, t0.Add(time.Second))
	expect(t, stream, `/demo/service/ssh {}; /demo/system/host-name "r2"; delete /demo/interfaces/ethernet[name=eth1]`)
}

func TestSubscribeHeartbeat(t *testing.T) {
	r := newSubRig(t)
	stream := r.open(list(gpb.SubscriptionList_STREAM, &gpb.Subscription{Path: gnmitest.Path("/demo/system"), HeartbeatInterval: uint64(10 * time.Second)}))
	expect(t, stream, `/demo/system {"host-name":"r1"}`, "sync")
	r.clock.advance(t, 9*time.Second)
	quiet(t, stream)
	r.clock.advance(t, time.Second)
	expect(t, stream, `/demo/system {"host-name":"r1"}`)
	r.clock.advance(t, 10*time.Second)
	expect(t, stream, `/demo/system {"host-name":"r1"}`)
}

func TestSubscribeSample(t *testing.T) {
	r := newSubRig(t)
	stream := r.open(list(gpb.SubscriptionList_STREAM, sample("/demo/system/host-name", 0)))
	expect(t, stream, `/demo/system/host-name "r1"`, "sync")
	r.clock.advance(t, time.Second)
	expect(t, stream, `/demo/system/host-name "r1"`)
	// A change is not sent before the next sample.
	r.publish(`{"demo":{"system":{"host-name":"r2"}}}`, t0.Add(time.Second))
	quiet(t, stream)
	r.clock.advance(t, time.Second)
	expect(t, stream, `/demo/system/host-name "r2"`)
	// The data goes: one delete, then nothing.
	r.publish(`{"demo":{"system":{}}}`, t0.Add(2*time.Second))
	r.clock.advance(t, time.Second)
	expect(t, stream, `delete /demo/system/host-name`)
	r.clock.advance(t, time.Second)
	quiet(t, stream)
}

func TestSubscribeSampleSuppress(t *testing.T) {
	r := newSubRig(t)
	s := sample("/demo/system/host-name", 2*time.Second)
	s.SuppressRedundant = true
	s.HeartbeatInterval = uint64(6 * time.Second)
	stream := r.open(list(gpb.SubscriptionList_STREAM, s))
	expect(t, stream, `/demo/system/host-name "r1"`, "sync")
	r.clock.advance(t, 2*time.Second)
	quiet(t, stream)
	r.publish(`{"demo":{"system":{"host-name":"r2"}}}`, t0.Add(time.Second))
	r.clock.advance(t, 2*time.Second)
	expect(t, stream, `/demo/system/host-name "r2"`)
	r.clock.advance(t, 2*time.Second)
	// Unchanged, but the heartbeat is due.
	expect(t, stream, `/demo/system/host-name "r2"`)
}

func TestSubscribeStreamSecondRequest(t *testing.T) {
	r := newSubRig(t)
	stream := r.open(list(gpb.SubscriptionList_STREAM, sub("/demo/system")))
	expect(t, stream, `/demo/system {"host-name":"r1"}`, "sync")
	if err := stream.Send(list(gpb.SubscriptionList_STREAM, sub("/demo/system"))); err != nil {
		t.Fatal(err)
	}
	expect(t, stream, codes.InvalidArgument.String())

	// A client that closes its side keeps receiving.
	stream = r.open(list(gpb.SubscriptionList_STREAM, sub("/demo/system")))
	expect(t, stream, `/demo/system {"host-name":"r1"}`, "sync")
	if err := stream.CloseSend(); err != nil {
		t.Fatal(err)
	}
	time.Sleep(20 * time.Millisecond)
	r.publish(`{"demo":{"system":{"host-name":"r2"}}}`, t0.Add(time.Second))
	expect(t, stream, `/demo/system/host-name "r2"`)
}
