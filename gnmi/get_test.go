package gnmi_test

import (
	"log/slog"
	"reflect"
	"strings"
	"testing"
	"time"

	gpb "github.com/openconfig/gnmi/proto/gnmi"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/uubk/gnxi-kit/v2/gnmi"
	"github.com/uubk/gnxi-kit/v2/gnmitest"
	"github.com/uubk/gnxi-kit/v2/internal/modeltest"
)

const config = `{"demo":{"interfaces":{"ethernet":[{"name":"eth0","address":["dhcp","10.0.0.1/24"],"mtu":"1500","disable":[null],"description":"up"},{"name":"eth1"}]},"system":{"host-name":"r1"}}}`

const (
	eth0JSON = `{"name":"eth0","address":["dhcp","10.0.0.1/24"],"description":"up","disable":[null],"mtu":1500}`
	rootJSON = `{"interfaces":{"ethernet":[` + eth0JSON + `,{"name":"eth1"}]},"system":{"host-name":"r1"}}`
)

var (
	root = modeltest.Config
	at   = time.Unix(1_800_000_000, 5)
)

func model(src gnmi.Source) gnmi.Model {
	return gnmi.Model{Schema: modeltest.ConfigModule, Source: src}
}

// serve serves the configuration read-only.
func serve(t *testing.T) (gpb.GNMIClient, *gnmitest.Source) {
	t.Helper()
	src := gnmitest.NewSource(gnmitest.Tree(t, modeltest.Config, config), at)
	return gnmitest.Serve(t, gnmi.NewServer(model(src), slog.New(slog.DiscardHandler))), src
}

func TestCapabilities(t *testing.T) {
	c, _ := serve(t)
	resp, err := c.Capabilities(t.Context(), &gpb.CapabilityRequest{})
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(resp.SupportedEncodings, []gpb.Encoding{gpb.Encoding_JSON, gpb.Encoding_JSON_IETF}) {
		t.Errorf("encodings = %v", resp.SupportedEncodings)
	}
	if len(resp.SupportedModels) != 1 || resp.SupportedModels[0].Name != "demo" || resp.SupportedModels[0].Organization != "Example" || resp.SupportedModels[0].Version != "2026-01-02" {
		t.Errorf("models = %v", resp.SupportedModels)
	}
	if resp.GNMIVersion == "" {
		t.Error("no gNMI version")
	}
}

type getCase struct {
	name   string
	prefix string
	paths  []string
	enc    gpb.Encoding
	typ    gpb.GetRequest_DataType
	models []string
	code   codes.Code
	want   []string // one line per notification
}

func TestGet(t *testing.T) {
	ietf := gpb.Encoding_JSON_IETF
	cases := []getCase{
		{name: "root", paths: []string{"/"}, want: []string{`/ {"demo":` + rootJSON + `}`}},
		{name: "root ietf", paths: []string{"/"}, enc: ietf, want: []string{`/ {"demo:demo":` + rootJSON + `}`}},
		{name: "top container", paths: []string{"/demo"}, want: []string{`/demo ` + rootJSON}},
		{name: "leaf", paths: []string{"/demo/system/host-name"}, want: []string{`/demo/system/host-name "r1"`}},
		{name: "number", paths: []string{"/demo/interfaces/ethernet[name=eth0]/mtu"}, want: []string{`/demo/interfaces/ethernet[name=eth0]/mtu 1500`}},
		{name: "flag", paths: []string{"/demo/interfaces/ethernet[name=eth0]/disable"}, want: []string{`/demo/interfaces/ethernet[name=eth0]/disable [null]`}},
		{name: "whole list", paths: []string{"/demo/interfaces/ethernet"}, want: []string{`/demo/interfaces/ethernet [` + eth0JSON + `,{"name":"eth1"}]`}},
		{name: "entry ietf", paths: []string{"/demo/interfaces/ethernet[name=eth1]"}, enc: ietf, want: []string{`/demo/interfaces/ethernet[name=eth1] {"demo:name":"eth1"}`}},
		{name: "path as sent", paths: []string{"/demo:demo/demo:system/host-name"}, want: []string{`/demo:demo/demo:system/host-name "r1"`}},
		{name: "prefix", prefix: "/demo/system", paths: []string{"/host-name"}, want: []string{`/host-name "r1"`}},
		{name: "no paths", prefix: "/demo/system", want: []string{`/ {"host-name":"r1"}`}},
		{name: "no paths, no prefix", want: []string{`/ {"demo":` + rootJSON + `}`}},
		{name: "two paths", paths: []string{"/demo/system/host-name", "/demo/interfaces/ethernet[name=eth1]"},
			want: []string{`/demo/system/host-name "r1"`, `/demo/interfaces/ethernet[name=eth1] {"name":"eth1"}`}},
		{name: "config type", paths: []string{"/demo/system/host-name"}, typ: gpb.GetRequest_CONFIG, want: []string{`/demo/system/host-name "r1"`}},
		{name: "state type at the root", paths: []string{"/"}, typ: gpb.GetRequest_STATE, want: []string{``}},
		{name: "operational type at the root", paths: []string{"/"}, typ: gpb.GetRequest_OPERATIONAL, want: []string{``}},
		{name: "state type on a config path", paths: []string{"/demo/system"}, typ: gpb.GetRequest_STATE, code: codes.NotFound},
		{name: "unknown type", paths: []string{"/"}, typ: 9, code: codes.InvalidArgument},
		{name: "proto encoding", paths: []string{"/"}, enc: gpb.Encoding_PROTO, code: codes.Unimplemented},
		{name: "known model", paths: []string{"/demo/system/host-name"}, models: []string{"demo"}, want: []string{`/demo/system/host-name "r1"`}},
		{name: "unknown model", paths: []string{"/"}, models: []string{"other"}, code: codes.InvalidArgument},
		{name: "origin", paths: []string{"demo:/demo/system/host-name"}, want: []string{`demo:/demo/system/host-name "r1"`}},
		{name: "unknown origin", paths: []string{"other:/demo/system"}, code: codes.InvalidArgument},
		{name: "origins differ", prefix: "demo:/demo", paths: []string{"other:/system"}, code: codes.InvalidArgument},
		{name: "wildcard name", paths: []string{"/demo/interfaces/*"}, code: codes.Unimplemented},
		{name: "wildcard dots", paths: []string{"/demo/.../mtu"}, code: codes.Unimplemented},
		{name: "wildcard key", paths: []string{"/demo/interfaces/ethernet[name=*]"}, code: codes.Unimplemented},
		{name: "wildcard qualified", paths: []string{"/demo/demo:*"}, code: codes.Unimplemented},
		{name: "unknown top", paths: []string{"/other"}, code: codes.NotFound},
		{name: "unknown node", paths: []string{"/demo/nonsense"}, code: codes.NotFound},
		{name: "below a leaf", paths: []string{"/demo/system/host-name/x"}, code: codes.NotFound},
		{name: "absent entry", paths: []string{"/demo/interfaces/ethernet[name=eth9]"}, code: codes.NotFound},
		{name: "absent leaf", paths: []string{"/demo/interfaces/ethernet[name=eth1]/mtu"}, code: codes.NotFound},
		{name: "key missing inside", paths: []string{"/demo/interfaces/ethernet/mtu"}, code: codes.InvalidArgument},
		{name: "unknown key", paths: []string{"/demo/interfaces/ethernet[foo=x]"}, code: codes.InvalidArgument},
		{name: "key on a container", paths: []string{"/demo/system[name=x]"}, code: codes.InvalidArgument},
		{name: "one bad path fails all", paths: []string{"/demo/system/host-name", "/demo/nonsense"}, code: codes.NotFound},
	}
	c, _ := serve(t)
	for _, tc := range cases {
		req := &gpb.GetRequest{Encoding: tc.enc, Type: tc.typ}
		if tc.prefix != "" {
			req.Prefix = gnmitest.Path(tc.prefix)
			req.Prefix.Target = "router1"
		}
		for _, p := range tc.paths {
			req.Path = append(req.Path, gnmitest.Path(p))
		}
		for _, m := range tc.models {
			req.UseModels = append(req.UseModels, &gpb.ModelData{Name: m})
		}
		resp, err := c.Get(t.Context(), req)
		if status.Code(err) != tc.code {
			t.Errorf("%s: err = %v, want %v", tc.name, err, tc.code)
			continue
		}
		if err != nil {
			continue
		}
		var got []string
		for _, n := range resp.Notification {
			got = append(got, strings.Join(gnmitest.Lines(n), "\n"))
			if len(n.Update) == 0 {
				// Nothing in scope: the time of the answer.
				if n.Timestamp == 0 {
					t.Errorf("%s: no timestamp", tc.name)
				}
			} else if n.Timestamp != at.UnixNano() {
				t.Errorf("%s: timestamp %d, want %d", tc.name, n.Timestamp, at.UnixNano())
			}
			if tc.prefix != "" && (gnmitest.Text(n.Prefix) != tc.prefix || n.Prefix.Target != "router1") {
				t.Errorf("%s: prefix %v", tc.name, n.Prefix)
			}
		}
		if !reflect.DeepEqual(got, tc.want) {
			t.Errorf("%s:\n got %q\nwant %q", tc.name, got, tc.want)
		}
	}
}

func TestGetElementField(t *testing.T) {
	c, _ := serve(t)
	_, err := c.Get(t.Context(), &gpb.GetRequest{Path: []*gpb.Path{{Element: []string{"demo"}}}})
	if status.Code(err) != codes.InvalidArgument {
		t.Errorf("err = %v", err)
	}
}

func TestGetUnavailable(t *testing.T) {
	c, src := serve(t)
	src.Withdraw()
	for _, p := range []string{"/", "/demo/system"} {
		_, err := c.Get(t.Context(), &gpb.GetRequest{Path: []*gpb.Path{gnmitest.Path(p)}})
		if status.Code(err) != codes.Unavailable {
			t.Errorf("%s: err = %v", p, err)
		}
	}
}
