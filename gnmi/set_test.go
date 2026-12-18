package gnmi_test

import (
	"context"
	"log/slog"
	"reflect"
	"testing"

	gpb "github.com/openconfig/gnmi/proto/gnmi"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/uubk/gnxi-kit/v2/gnmi"
	"github.com/uubk/gnxi-kit/v2/gnmitest"
	"github.com/uubk/gnxi-kit/v2/internal/modeltest"
	data "github.com/uubk/gnxi-kit/v2/tree"
)

func serveWritable(t *testing.T) (gpb.GNMIClient, *gnmitest.Writer) {
	t.Helper()
	src := gnmitest.NewWriter(gnmitest.Tree(t, modeltest.Config, config), at)
	return gnmitest.Serve(t, gnmi.NewServer(model(src), slog.New(slog.DiscardHandler))), src
}

func jsonVal(s string) *gpb.TypedValue {
	return &gpb.TypedValue{Value: &gpb.TypedValue_JsonVal{JsonVal: []byte(s)}}
}

func ietfVal(s string) *gpb.TypedValue {
	return &gpb.TypedValue{Value: &gpb.TypedValue_JsonIetfVal{JsonIetfVal: []byte(s)}}
}

func update(path string, v *gpb.TypedValue) *gpb.Update {
	return &gpb.Update{Path: gnmitest.Path(path), Val: v}
}

func held(src gnmi.Source) string {
	snap, _ := src.Current()
	return string(data.RootJSON(snap.Tree, false))
}

func TestSetReadOnly(t *testing.T) {
	c, _ := serve(t)
	for _, req := range []*gpb.SetRequest{{}, {Delete: []*gpb.Path{gnmitest.Path("/demo/system")}}} {
		if _, err := c.Set(t.Context(), req); status.Code(err) != codes.Unimplemented {
			t.Errorf("err = %v", err)
		}
	}
}

func TestSetOrder(t *testing.T) {
	c, src := serveWritable(t)
	// Given in the order update, replace, delete; applied as delete, replace, update.
	resp, err := c.Set(t.Context(), &gpb.SetRequest{
		Prefix:  &gpb.Path{Target: "router1"},
		Update:  []*gpb.Update{update("/demo/interfaces/ethernet[name=eth0]/mtu", jsonVal(`9000`))},
		Replace: []*gpb.Update{update("/demo/system", ietfVal(`{"demo:host-name":"r2"}`))},
		Delete:  []*gpb.Path{gnmitest.Path("/demo/interfaces/ethernet[name=eth0]")},
	})
	if err != nil {
		t.Fatal(err)
	}
	want := `{"demo":{"interfaces":{"ethernet":[{"name":"eth1"},{"name":"eth0","mtu":9000}]},"system":{"host-name":"r2"}}}`
	if got := held(src); got != want {
		t.Errorf("held %s", got)
	}
	var results []string
	for _, r := range resp.Response {
		results = append(results, r.Op.String()+" "+gnmitest.Text(r.Path))
	}
	wantResults := []string{"DELETE /demo/interfaces/ethernet[name=eth0]", "REPLACE /demo/system", "UPDATE /demo/interfaces/ethernet[name=eth0]/mtu"}
	if !reflect.DeepEqual(results, wantResults) {
		t.Errorf("results = %q", results)
	}
	snap, _ := src.Current()
	if resp.Timestamp != snap.Time.UnixNano() || resp.Prefix.GetTarget() != "router1" {
		t.Errorf("timestamp %d (snapshot %d), prefix %v", resp.Timestamp, snap.Time.UnixNano(), resp.Prefix)
	}
}

func TestSet(t *testing.T) {
	str := func(s string) *gpb.TypedValue { return &gpb.TypedValue{Value: &gpb.TypedValue_StringVal{StringVal: s}} }
	leaflist := &gpb.TypedValue{Value: &gpb.TypedValue_LeaflistVal{LeaflistVal: &gpb.ScalarArray{Element: []*gpb.TypedValue{str("a"), str("b")}}}}
	other := `"interfaces":{"ethernet":[` + eth0JSON + `,{"name":"eth1"}]}`
	cases := []struct {
		name string
		req  *gpb.SetRequest
		code codes.Code
		want string
	}{
		{"replace root", &gpb.SetRequest{Replace: []*gpb.Update{update("/", jsonVal(`{"demo:demo":{"system":{"host-name":"n"}}}`))}}, codes.OK,
			`{"demo":{"system":{"host-name":"n"}}}`},
		{"update root", &gpb.SetRequest{Update: []*gpb.Update{update("/", ietfVal(`{"demo":{"system":{"host-name":"n"}}}`))}}, codes.OK,
			`{"demo":{` + other + `,"system":{"host-name":"n"}}}`},
		{"replace root with another member", &gpb.SetRequest{Replace: []*gpb.Update{update("/", jsonVal(`{"x":{}}`))}}, codes.InvalidArgument, ""},
		{"delete root", &gpb.SetRequest{Delete: []*gpb.Path{gnmitest.Path("/")}}, codes.OK, `{"demo":{}}`},
		{"delete absent", &gpb.SetRequest{Delete: []*gpb.Path{gnmitest.Path("/demo/interfaces/ethernet[name=eth9]")}}, codes.OK, `{"demo":` + rootJSON + `}`},
		{"string scalar", &gpb.SetRequest{Update: []*gpb.Update{update("/demo/system/host-name", str("n"))}}, codes.OK,
			`{"demo":{` + other + `,"system":{"host-name":"n"}}}`},
		{"uint scalar", &gpb.SetRequest{Update: []*gpb.Update{update("/demo/interfaces/ethernet[name=eth1]/mtu", &gpb.TypedValue{Value: &gpb.TypedValue_UintVal{UintVal: 9000}})}}, codes.OK,
			`{"demo":{"interfaces":{"ethernet":[` + eth0JSON + `,{"name":"eth1","mtu":9000}]},"system":{"host-name":"r1"}}}`},
		{"int scalar", &gpb.SetRequest{Update: []*gpb.Update{update("/demo/interfaces/ethernet[name=eth1]/mtu", &gpb.TypedValue{Value: &gpb.TypedValue_IntVal{IntVal: 9000}})}}, codes.OK,
			`{"demo":{"interfaces":{"ethernet":[` + eth0JSON + `,{"name":"eth1","mtu":9000}]},"system":{"host-name":"r1"}}}`},
		{"negative int", &gpb.SetRequest{Update: []*gpb.Update{update("/demo/interfaces/ethernet[name=eth1]/mtu", &gpb.TypedValue{Value: &gpb.TypedValue_IntVal{IntVal: -1}})}}, codes.InvalidArgument, ""},
		{"leaf-list", &gpb.SetRequest{Replace: []*gpb.Update{update("/demo/interfaces/ethernet[name=eth1]/address", leaflist)}}, codes.OK,
			`{"demo":{"interfaces":{"ethernet":[` + eth0JSON + `,{"name":"eth1","address":["a","b"]}]},"system":{"host-name":"r1"}}}`},
		{"flag true", &gpb.SetRequest{Update: []*gpb.Update{update("/demo/interfaces/ethernet[name=eth1]/disable", &gpb.TypedValue{Value: &gpb.TypedValue_BoolVal{BoolVal: true}})}}, codes.OK,
			`{"demo":{"interfaces":{"ethernet":[` + eth0JSON + `,{"name":"eth1","disable":[null]}]},"system":{"host-name":"r1"}}}`},
		{"flag false", &gpb.SetRequest{Update: []*gpb.Update{update("/demo/interfaces/ethernet[name=eth1]/disable", &gpb.TypedValue{Value: &gpb.TypedValue_BoolVal{BoolVal: false}})}}, codes.InvalidArgument, ""},
		{"bytes", &gpb.SetRequest{Update: []*gpb.Update{update("/demo/system/host-name", &gpb.TypedValue{Value: &gpb.TypedValue_BytesVal{BytesVal: []byte("n")}})}}, codes.Unimplemented, ""},
		{"float", &gpb.SetRequest{Update: []*gpb.Update{update("/demo/system/host-name", &gpb.TypedValue{Value: &gpb.TypedValue_DoubleVal{DoubleVal: 1}})}}, codes.Unimplemented, ""},
		{"missing value", &gpb.SetRequest{Update: []*gpb.Update{update("/demo/system/host-name", nil)}}, codes.InvalidArgument, ""},
		{"wrong type", &gpb.SetRequest{Update: []*gpb.Update{update("/demo/interfaces/ethernet[name=eth1]/mtu", jsonVal(`"big"`))}}, codes.InvalidArgument, ""},
		{"unknown member", &gpb.SetRequest{Update: []*gpb.Update{update("/demo/system", jsonVal(`{"frobnicate":1}`))}}, codes.InvalidArgument, ""},
		{"body key differs", &gpb.SetRequest{Replace: []*gpb.Update{update("/demo/interfaces/ethernet[name=eth1]", jsonVal(`{"name":"eth2"}`))}}, codes.InvalidArgument, ""},
		{"write key leaf", &gpb.SetRequest{Update: []*gpb.Update{update("/demo/interfaces/ethernet[name=eth1]/name", str("eth2"))}}, codes.InvalidArgument, ""},
		{"delete key leaf", &gpb.SetRequest{Delete: []*gpb.Path{gnmitest.Path("/demo/interfaces/ethernet[name=eth1]/name")}}, codes.InvalidArgument, ""},
		{"wildcard", &gpb.SetRequest{Delete: []*gpb.Path{gnmitest.Path("/demo/interfaces/ethernet[name=*]")}}, codes.InvalidArgument, ""},
		{"unknown node", &gpb.SetRequest{Delete: []*gpb.Path{gnmitest.Path("/demo/nonsense")}}, codes.NotFound, ""},
		{"key missing", &gpb.SetRequest{Update: []*gpb.Update{update("/demo/interfaces/ethernet/mtu", jsonVal(`1500`))}}, codes.InvalidArgument, ""},
		{"union replace", &gpb.SetRequest{UnionReplace: []*gpb.Update{update("/demo/system/host-name", str("n"))}}, codes.Unimplemented, ""},
		{"one bad operation fails all", &gpb.SetRequest{Update: []*gpb.Update{update("/demo/system/host-name", str("n")), update("/demo/system/host-name", jsonVal(`{}`))}}, codes.InvalidArgument, ""},
		{"prefix", &gpb.SetRequest{Prefix: gnmitest.Path("/demo/system"), Update: []*gpb.Update{update("/host-name", str("n"))}}, codes.OK,
			`{"demo":{` + other + `,"system":{"host-name":"n"}}}`},
	}
	for _, tc := range cases {
		c, src := serveWritable(t)
		_, err := c.Set(t.Context(), tc.req)
		if status.Code(err) != tc.code {
			t.Errorf("%s: err = %v, want %v", tc.name, err, tc.code)
			continue
		}
		want := tc.want
		if err != nil {
			want = `{"demo":` + rootJSON + `}`
		}
		if got := held(src); got != want {
			t.Errorf("%s:\n got %s\nwant %s", tc.name, got, want)
		}
	}
}

// failing is a Writer whose changes fail.
type failing struct {
	gnmi.Source
	err error
}

func (f failing) Change(context.Context, func(*data.Node) (*data.Node, error)) (*data.Snapshot, error) {
	return nil, f.err
}

func TestSetDeviceError(t *testing.T) {
	for _, tc := range []struct {
		err  error
		code codes.Code
	}{
		{status.Error(codes.FailedPrecondition, "pending"), codes.FailedPrecondition},
		{status.Error(codes.Aborted, "commit failed"), codes.Aborted},
		{context.DeadlineExceeded, codes.Internal},
	} {
		src := failing{Source: gnmitest.NewSource(gnmitest.Tree(t, modeltest.Config, config), at), err: tc.err}
		c := gnmitest.Serve(t, gnmi.NewServer(model(src), slog.New(slog.DiscardHandler)))
		_, err := c.Set(t.Context(), &gpb.SetRequest{Delete: []*gpb.Path{gnmitest.Path("/demo/system")}})
		if status.Code(err) != tc.code {
			t.Errorf("%v: err = %v", tc.err, err)
		}
	}
}
