package gnmi

import (
	"log/slog"
	"strings"
	"testing"
	"time"

	gpb "github.com/openconfig/gnmi/proto/gnmi"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/uubk/gnxi-kit/v2/gnmitest"
	"github.com/uubk/gnxi-kit/v2/internal/modeltest"
	"github.com/uubk/gnxi-kit/v2/schema"
	data "github.com/uubk/gnxi-kit/v2/tree"
)

// operModule is a small state module demo-<name>-oper with the top container
// <name>-oper.
func operModule(name string) *schema.Schema {
	return (&schema.Schema{
		Module: "demo-" + name + "-oper", State: true,
		Root: &schema.Node{Name: name + "-oper", Kind: schema.Container, Children: []*schema.Node{
			{Name: "item", Kind: schema.List, Keys: []string{"name"}, Children: []*schema.Node{
				{Name: "name", Kind: schema.Leaf},
				{Name: "count", Kind: schema.Leaf, Type: schema.Type{Base: schema.Counter64}},
				{Name: "up", Kind: schema.Leaf, Type: schema.Type{Base: schema.Boolean}},
			}},
		}},
	}).Bind()
}

type stateRig struct {
	*subRig
	server       *Server
	a, b         *gnmitest.Source
	aRoot, bRoot *schema.Node
}

func (r *stateRig) oper(root *schema.Node, items string) *data.Node {
	r.t.Helper()
	n, err := data.Build(root, []byte(`{"`+root.Name+`":{"item":[`+items+`]}}`))
	if err != nil {
		r.t.Fatal(err)
	}
	return n
}

const (
	itemX  = `{"name":"x","count":1,"up":true}`
	aJSON  = `{"item":[` + itemX + `]}`
	t1Nano = 1_800_000_001_000_000_000
)

var t1 = time.Unix(0, t1Nano)

// newStateRig serves the configuration and the state models a and b; a has
// data read at t1, b has it when withB is set.
func newStateRig(t *testing.T, withB bool) *stateRig {
	t.Helper()
	a, b := operModule("a"), operModule("b")
	r := &stateRig{subRig: &subRig{t: t, clock: &fakeClock{now: t0}}, aRoot: a.Root, bRoot: b.Root}
	config := gnmitest.NewWriter(gnmitest.Tree(t, modeltest.Config, `{"demo":{"system":{"host-name":"r1"}}}`), t0)
	r.src = config.Source
	r.a = gnmitest.NewSource(r.oper(r.aRoot, itemX), t1)
	r.b = gnmitest.NewSource(nil, time.Time{})
	if withB {
		r.b.Publish(r.oper(r.bRoot, itemX), t0)
	}
	r.server = newServer(Model{Schema: modeltest.ConfigModule, Source: config}, slog.New(slog.DiscardHandler), r.clock,
		Model{Schema: a, Source: r.a}, Model{Schema: b, Source: r.b})
	r.client = gnmitest.Serve(t, r.server)
	return r
}

// get returns the lines of the answer's notifications, or the status code.
func (r *stateRig) get(req *gpb.GetRequest) string {
	r.t.Helper()
	resp, err := r.client.Get(r.t.Context(), req)
	if err != nil {
		return status.Code(err).String()
	}
	var lines []string
	for _, n := range resp.Notification {
		lines = append(lines, strings.Join(gnmitest.Lines(n), "; "))
	}
	return strings.Join(lines, " | ")
}

func getReq(path string, typ gpb.GetRequest_DataType, models ...string) *gpb.GetRequest {
	req := &gpb.GetRequest{Type: typ}
	if path != "/" {
		req.Path = []*gpb.Path{gnmitest.Path(path)}
	}
	for _, m := range models {
		req.UseModels = append(req.UseModels, &gpb.ModelData{Name: m})
	}
	return req
}

const configJSON = `{"system":{"host-name":"r1"}}`

func TestRootWithState(t *testing.T) {
	r := newStateRig(t, true)
	req := getReq("/", gpb.GetRequest_ALL)
	req.Encoding = gpb.Encoding_JSON_IETF
	resp, err := r.client.Get(t.Context(), req)
	if err != nil {
		t.Fatal(err)
	}
	want := `{"demo:demo":` + configJSON + `,"demo-a-oper:a-oper":{"item":[{"name":"x","count":"1","up":true}]},"demo-b-oper:b-oper":{"item":[{"name":"x","count":"1","up":true}]}}`
	n := resp.Notification[0]
	if got := string(n.Update[0].Val.GetJsonIetfVal()); got != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
	if n.Timestamp != t1Nano {
		t.Errorf("timestamp %d, want the newest snapshot's", n.Timestamp)
	}
}

func TestRootWithoutSomeState(t *testing.T) {
	r := newStateRig(t, false)
	if got, want := r.get(getReq("/", gpb.GetRequest_ALL)), `/ {"demo":`+configJSON+`,"a-oper":`+aJSON+`}`; got != want {
		t.Errorf("root: %s", got)
	}
	if got := r.get(getReq("/b-oper", gpb.GetRequest_ALL)); got != "Unavailable" {
		t.Errorf("/b-oper: %s", got)
	}
	if got := r.get(getReq("/b-oper/item[name=x]/up", gpb.GetRequest_STATE)); got != "Unavailable" {
		t.Errorf("below /b-oper: %s", got)
	}
	if got, want := r.get(getReq("/", gpb.GetRequest_STATE)), `/ {"a-oper":`+aJSON+`}`; got != want {
		t.Errorf("root STATE: %s", got)
	}
	r.a.Withdraw()
	resp, err := r.client.Get(t.Context(), getReq("/", gpb.GetRequest_OPERATIONAL))
	if err != nil || len(resp.Notification) != 1 || len(resp.Notification[0].Update) != 0 {
		t.Errorf("root STATE without state: %v %v", resp, err)
	}
	if got, want := r.get(getReq("/", gpb.GetRequest_ALL)), `/ {"demo":`+configJSON+`}`; got != want {
		t.Errorf("root without state: %s", got)
	}
}

func TestRootWithoutConfig(t *testing.T) {
	r := newStateRig(t, true)
	r.src.Withdraw()
	if got := r.get(getReq("/", gpb.GetRequest_ALL)); got != "Unavailable" {
		t.Errorf("root: %s", got)
	}
	if got := r.get(getReq("/a-oper/item[name=x]/up", gpb.GetRequest_ALL)); got != `/a-oper/item[name=x]/up true` {
		t.Errorf("state path: %s", got)
	}
	if got, want := r.get(getReq("/", gpb.GetRequest_STATE)), `/ {"a-oper":`+aJSON+`,"b-oper":`+aJSON+`}`; got != want {
		t.Errorf("root STATE: %s", got)
	}
}

func TestUseModels(t *testing.T) {
	r := newStateRig(t, true)
	if got, want := r.get(getReq("/", gpb.GetRequest_ALL, "demo-a-oper")), `/ {"a-oper":`+aJSON+`}`; got != want {
		t.Errorf("root: %s", got)
	}
	if got := r.get(getReq("/demo/system", gpb.GetRequest_ALL, "demo-a-oper")); got != "NotFound" {
		t.Errorf("/demo/system: %s", got)
	}
	if got := r.get(getReq("/a-oper/item[name=x]/count", gpb.GetRequest_ALL, "demo-a-oper", "other")); got != `/a-oper/item[name=x]/count 1` {
		t.Errorf("named model: %s", got)
	}
	if got := r.get(getReq("/", gpb.GetRequest_ALL, "other")); got != "InvalidArgument" {
		t.Errorf("unknown model: %s", got)
	}
	// A subscription is narrowed the same way.
	req := list(gpb.SubscriptionList_ONCE)
	req.GetSubscribe().UseModels = []*gpb.ModelData{{Name: "demo-b-oper"}}
	expect(t, r.open(req), `/ {"b-oper":`+aJSON+`}`, "sync", "EOF")
	req = list(gpb.SubscriptionList_ONCE, sub("/demo/system"))
	req.GetSubscribe().UseModels = []*gpb.ModelData{{Name: "demo-b-oper"}}
	expect(t, r.open(req), "NotFound")
}

func TestStateTypes(t *testing.T) {
	r := newStateRig(t, true)
	for _, c := range []struct {
		path string
		typ  gpb.GetRequest_DataType
		want string
	}{
		{"/a-oper", gpb.GetRequest_CONFIG, "NotFound"},
		{"/demo/system", gpb.GetRequest_STATE, "NotFound"},
		{"/a-oper", gpb.GetRequest_STATE, `/a-oper ` + aJSON},
		{"/a-oper", gpb.GetRequest_ALL, `/a-oper ` + aJSON},
		{"/demo/system", gpb.GetRequest_ALL, `/demo/system {"host-name":"r1"}`},
		{"/", gpb.GetRequest_CONFIG, `/ {"demo":` + configJSON + `}`},
	} {
		if got := r.get(getReq(c.path, c.typ)); got != c.want {
			t.Errorf("%s %v: %s", c.path, c.typ, got)
		}
	}
}

func TestSetState(t *testing.T) {
	r := newStateRig(t, true)
	_, err := r.client.Set(t.Context(), &gpb.SetRequest{Update: []*gpb.Update{{
		Path: gnmitest.Path("/a-oper/item[name=x]/up"),
		Val:  &gpb.TypedValue{Value: &gpb.TypedValue_JsonVal{JsonVal: []byte(`false`)}},
	}}})
	if status.Code(err) != codes.InvalidArgument || !strings.Contains(status.Convert(err).Message(), "read-only") {
		t.Errorf("err = %v", err)
	}
}

func TestStreamStateArrives(t *testing.T) {
	r := newStateRig(t, false)
	s := r.open(list(gpb.SubscriptionList_STREAM, sub("/")))
	expect(t, s, `/ {"demo":`+configJSON+`,"a-oper":`+aJSON+`}`, "sync")

	r.b.Publish(r.oper(r.bRoot, itemX), t1)
	got, n := next(t, s)
	if want := `/b-oper/item[name=x]/name "x"; /b-oper/item[name=x]/count 1; /b-oper/item[name=x]/up true`; got != want {
		t.Errorf("b arrives: %q", got)
	}
	if n.GetTimestamp() != t1Nano {
		t.Errorf("timestamp %d", n.GetTimestamp())
	}

	r.b.Withdraw()
	expect(t, s, `delete /b-oper/item`)

	r.b.Publish(r.oper(r.bRoot, `{"name":"x","count":2,"up":true}`), t1)
	expect(t, s, `/b-oper/item[name=x]/name "x"; /b-oper/item[name=x]/count 2; /b-oper/item[name=x]/up true`)

	// The other models still report.
	r.a.Publish(r.oper(r.aRoot, `{"name":"x","count":1,"up":false}`), t1)
	expect(t, s, `/a-oper/item[name=x]/up false`)
}

func TestStreamStatePath(t *testing.T) {
	r := newStateRig(t, false)
	expect(t, r.open(list(gpb.SubscriptionList_STREAM, sub("/b-oper/item[name=x]/up"))), "Unavailable")
	s := r.open(list(gpb.SubscriptionList_STREAM, sub("/a-oper/item[name=x]/up")))
	expect(t, s, `/a-oper/item[name=x]/up true`, "sync")
	r.a.Withdraw()
	expect(t, s, `delete /a-oper/item[name=x]/up`)
	r.a.Publish(r.oper(r.aRoot, `{"name":"x","count":1,"up":false}`), t1)
	expect(t, s, `/a-oper/item[name=x]/up false`)
}

type telemetryRigServer struct{ *Server }

func (s telemetryRigServer) Subscribe(stream gpb.GNMI_SubscribeServer) error {
	return s.TelemetrySubscribe(stream, nil)
}

func TestProtoModelTimes(t *testing.T) {
	r := newStateRig(t, true)
	r.client = gnmitest.Serve(t, telemetryRigServer{r.server})
	const a, b = "/a-oper/item[name=x]/up", "/b-oper/item[name=x]/up"
	p := sub(a)
	p.HeartbeatInterval = uint64(time.Second)
	req := list(gpb.SubscriptionList_STREAM, p, sample(b, 0))
	req.GetSubscribe().Encoding = gpb.Encoding_PROTO
	s := r.open(req)
	check := func(path string, at time.Time) {
		t.Helper()
		got, n := next(t, s)
		if got != path+" bool_val:true" || n.GetTimestamp() != at.UnixNano() {
			t.Fatalf("got %s at %d, want %s at %d", got, n.GetTimestamp(), path, at.UnixNano())
		}
	}
	check(a, t1)
	check(b, t0)
	expect(t, s, "sync")
	r.clock.advance(t, time.Second)
	check(a, t1)
	check(b, t0)
	r.b.Withdraw()
	r.clock.advance(t, time.Second)
	check(a, t1)
	expect(t, s, "delete "+b)
}

func TestProtoRootSample(t *testing.T) {
	r := newStateRig(t, true)
	r.client = gnmitest.Serve(t, telemetryRigServer{r.server})
	p := sample("/", 0)
	p.SuppressRedundant = true
	req := list(gpb.SubscriptionList_STREAM, p)
	req.GetSubscribe().Encoding = gpb.Encoding_PROTO
	req.GetSubscribe().UpdatesOnly = true
	s := r.open(req)
	expect(t, s, "sync")
	r.clock.advance(t, time.Second)
	for _, root := range []string{"demo", "a-oper", "b-oper"} {
		got, n := next(t, s)
		if !strings.HasPrefix(got, "/"+root+"/") || len(n.GetDelete()) != 0 {
			t.Fatalf("sample of %s: %s", root, got)
		}
	}
	r.b.Publish(r.oper(r.bRoot, ""), t0)
	r.clock.advance(t, time.Second)
	if got, n := next(t, s); len(n.GetDelete()) != 3 || n.GetTimestamp() != t0.UnixNano() {
		t.Fatalf("empty b sample: %s at %d", got, n.GetTimestamp())
	}
}

func TestProtoLateModel(t *testing.T) {
	r := newStateRig(t, false)
	r.client = gnmitest.Serve(t, telemetryRigServer{r.server})
	const a, b = "/a-oper/item[name=x]/up", "/b-oper/item[name=x]/up"
	req := list(gpb.SubscriptionList_STREAM, sub(a), sub(b))
	expect(t, r.open(req), "Unavailable")
	req.GetSubscribe().Encoding = gpb.Encoding_PROTO
	s := r.open(req)
	expect(t, s, a+" bool_val:true", "sync")
	r.b.Publish(r.oper(r.bRoot, itemX), t0)
	if got, n := next(t, s); got != b+" bool_val:true" || n.GetTimestamp() != t0.UnixNano() {
		t.Fatalf("late model: %s at %d", got, n.GetTimestamp())
	}
	r.src.Withdraw()
	mixed := list(gpb.SubscriptionList_STREAM, sub(a), sub(b), sub("/demo"))
	mixed.GetSubscribe().Encoding = gpb.Encoding_PROTO
	expect(t, r.open(mixed), "Unavailable")
	r.a.Withdraw()
	r.b.Withdraw()
	for _, paths := range [][]*gpb.Subscription{{sub(b)}, {sub(a), sub(b)}} {
		r.b.Withdraw()
		cold := list(gpb.SubscriptionList_STREAM, paths...)
		cold.GetSubscribe().Encoding = gpb.Encoding_PROTO
		stream := r.open(cold)
		quiet(t, stream)
		r.b.Publish(r.oper(r.bRoot, itemX), t0)
		expect(t, stream, b+" bool_val:true", "sync")
	}
}

func TestProtoWithdrawal(t *testing.T) {
	for _, mode := range []gpb.SubscriptionMode{gpb.SubscriptionMode_ON_CHANGE, gpb.SubscriptionMode_SAMPLE} {
		t.Run(mode.String(), func(t *testing.T) {
			r := newStateRig(t, false)
			r.client = gnmitest.Serve(t, telemetryRigServer{r.server})
			const path = "/a-oper/item[name=x]/up"
			p := sub(path)
			p.Mode = mode
			req := list(gpb.SubscriptionList_STREAM, p)
			req.GetSubscribe().Encoding = gpb.Encoding_PROTO
			s := r.open(req)
			expect(t, s, path+" bool_val:true", "sync")
			r.a.Withdraw()
			if mode == gpb.SubscriptionMode_SAMPLE {
				r.clock.advance(t, time.Second)
			}
			expect(t, s, "delete "+path)
			r.a.Publish(r.oper(r.aRoot, itemX), t1)
			if mode == gpb.SubscriptionMode_SAMPLE {
				r.clock.advance(t, time.Second)
			}
			expect(t, s, path+" bool_val:true")
		})
	}
}

func TestOnceRootWithoutSomeState(t *testing.T) {
	r := newStateRig(t, false)
	expect(t, r.open(list(gpb.SubscriptionList_ONCE, sub("/"))), `/ {"demo":`+configJSON+`,"a-oper":`+aJSON+`}`, "sync", "EOF")
	r.src.Withdraw()
	expect(t, r.open(list(gpb.SubscriptionList_ONCE, sub("/"))), "Unavailable")
}

// Withdrawing one model leaves the others in the sample.
func TestSampleWithoutSomeState(t *testing.T) {
	r := newStateRig(t, true)
	s := r.open(list(gpb.SubscriptionList_STREAM,
		sample("/a-oper/item[name=x]/up", 0), sample("/b-oper/item[name=x]/up", 0), sample("/demo/system/host-name", 0), sample("/", 0)))
	root := `/ {"demo":` + configJSON + `,"a-oper":` + aJSON
	expect(t, s, `/a-oper/item[name=x]/up true; /b-oper/item[name=x]/up true; /demo/system/host-name "r1"; `+root+`,"b-oper":`+aJSON+`}`, "sync")

	r.b.Withdraw()
	r.clock.advance(t, time.Second)
	expect(t, s, `/a-oper/item[name=x]/up true; /demo/system/host-name "r1"; `+root+`}; delete /b-oper/item[name=x]/up`)

	// Back: sampled again.
	r.b.Publish(r.oper(r.bRoot, `{"name":"x","count":1,"up":false}`), t1)
	r.clock.advance(t, time.Second)
	expect(t, s, `/a-oper/item[name=x]/up true; /b-oper/item[name=x]/up false; /demo/system/host-name "r1"; `+root+`,"b-oper":{"item":[{"name":"x","count":1,"up":false}]}}`)

	// Without the configuration the root is kept back, the state is not.
	r.src.Withdraw()
	r.clock.advance(t, time.Second)
	expect(t, s, `/a-oper/item[name=x]/up true; /b-oper/item[name=x]/up false`)
}
