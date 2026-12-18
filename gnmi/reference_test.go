package gnmi_test

import (
	pb "github.com/openconfig/gnmi/proto/gnmi"
	"github.com/uubk/gnxi-kit/v2/gnmi"
	"github.com/uubk/gnxi-kit/v2/gnmitest"
	"github.com/uubk/gnxi-kit/v2/schema"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"log/slog"
	"testing"
)

func TestSetValidatesTheFinalTree(t *testing.T) {
	s := (&schema.Schema{Module: "site", Root: &schema.Node{Name: "site", Children: []*schema.Node{{Name: "active", Kind: schema.Leaf, Type: schema.Type{Path: "../names"}}, {Name: "names", Kind: schema.LeafList}}}}).Bind()
	src := gnmitest.NewWriter(gnmitest.Tree(t, s.Root, `{"site":{}}`), at)
	c := gnmitest.Serve(t, gnmi.NewServer(gnmi.Model{Schema: s, Source: src}, slog.New(slog.DiscardHandler)))
	if _, err := c.Set(t.Context(), &pb.SetRequest{Update: []*pb.Update{update("/site/active", jsonVal(`"new"`)), update("/site/names", jsonVal(`["new"]`))}}); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Set(t.Context(), &pb.SetRequest{Delete: []*pb.Path{gnmitest.Path("/site/names")}}); status.Code(err) != codes.InvalidArgument {
		t.Fatal(err)
	}
	if got := held(src); got != `{"site":{"active":"new","names":["new"]}}` {
		t.Fatal(got)
	}
}
