// Package gnmi is a gNMI server over data trees of YANG modules generated
// from a grammar: the configuration of a switch, which Set changes when its
// Source is a Writer, and read-only state data (config false), which Get
// serves as STATE and OPERATIONAL data. Clients read and state the text of a
// leaf the grammar marks Quoted without the double quotes the switch holds
// around it (conf.Shown, conf.Held); the trees of a Source hold them.
package gnmi

import (
	"context"
	"log/slog"

	gpb "github.com/openconfig/gnmi/proto/gnmi"
	kit "github.com/uubk/gnxi-kit/v2/gnmi"
	"github.com/uubk/gnxi-kit/v2/schema"
	"google.golang.org/protobuf/proto"

	"github.com/uubk/gnxi-kit/v2/cli/conf"
)

// Model is a YANG module the server serves: Root is the grammar of its top
// container, and Source holds the data.
type Model struct {
	Root *conf.Node
	// StateSchema describes operational data that has no CLI grammar.
	StateSchema *schema.Schema
	Module      conf.Module
	Source      Source
	// Actions are the leaves of a read-only model that a Set may write.
	Actions []Action
}

// Action is a leaf that holds no data and that a Set writes true to, to ask
// for something to be done: gNMI has no call for it, and a leaf of the
// gateway's own model is what every client can write.
type Action struct {
	// Path names the leaf, a conf.Bool, below the top container of its
	// model.
	Path []string
	// Run does it, for the caller of ctx. Its error carries a gRPC status.
	Run func(ctx context.Context) error
}

// tree is a model as the server serves it.
type tree struct {
	Model
	schema *schema.Node
	// state marks read-only data.
	state bool
}

// modelData names the module of t, with its revision as its version.
func (t *tree) modelData() *gpb.ModelData {
	return &gpb.ModelData{Name: t.Module.Name, Version: t.Module.Revision}
}

// Server implements the gNMI service for one target: one switch, or one
// file. It reads no target from a request; a Router serves several of them
// by name.
type Server struct {
	gpb.UnimplementedGNMIServer
	// trees holds the configuration first, then the state models.
	trees  []*tree
	reader *kit.Server
	kit.SubscriptionCount
}

// NewServer serves the configuration model config and the read-only models
// state. The top containers of all models have different names.
func NewServer(config Model, log *slog.Logger, state ...Model) *Server {
	s := &Server{trees: []*tree{{Model: config, schema: config.Schema()}}}
	for _, m := range state {
		var root *schema.Node
		if m.StateSchema != nil {
			root = m.StateSchema.Root
			m.Module = conf.Module{Name: m.StateSchema.Module, Revision: m.StateSchema.Revision}
		} else {
			root = m.Schema()
		}
		s.trees = append(s.trees, &tree{Model: m, state: true, schema: root})
	}
	models := make([]kit.Model, len(s.trees))
	for i, tr := range s.trees {
		models[i] = kit.Model{Schema: &schema.Schema{Root: tr.schema, Module: tr.Module.Name, Revision: tr.Module.Revision, State: tr.state}, Source: &wireSource{tr: tr, log: log}}
	}
	s.reader = kit.NewServer(models[0], log, models[1:]...)
	return s
}

// version is the version of the gNMI specification the proto files carry.
var version = proto.GetExtension(gpb.File_github_com_openconfig_gnmi_proto_gnmi_gnmi_proto.Options(), gpb.E_GnmiService).(string)

// supportedEncodings are the encodings of values the server reads and
// writes.
func supportedEncodings() []gpb.Encoding {
	return []gpb.Encoding{gpb.Encoding_JSON, gpb.Encoding_JSON_IETF, gpb.Encoding_PROTO}
}

func (s *Server) Capabilities(context.Context, *gpb.CapabilityRequest) (*gpb.CapabilityResponse, error) {
	resp := &gpb.CapabilityResponse{SupportedEncodings: supportedEncodings(), GNMIVersion: version}
	for _, t := range s.trees {
		resp.SupportedModels = append(resp.SupportedModels, t.modelData())
	}
	return resp, nil
}

// Get answers each path with one notification. That of a path without
// wildcards holds the whole value at the path; that of one with wildcards
// holds one update per node it names, at the path of the node; with PROTO a
// value is one update per leaf below it. A request without paths asks for
// the prefix. The configuration is CONFIG data, the
// state models STATE and OPERATIONAL data. A path without data is NotFound,
// except the empty path and a path with wildcards, whose notification then
// has no update. The empty path, and a path whose first element is a
// wildcard, leave out a state model that has no data loaded; a path that
// names such a model is Unavailable.
func (s *Server) Get(ctx context.Context, req *gpb.GetRequest) (*gpb.GetResponse, error) {
	return s.reader.TelemetryGet(ctx, req)
}

func (s *Server) Subscribe(stream gpb.GNMI_SubscribeServer) error {
	return s.reader.TelemetrySubscribe(stream, s.SubscriptionCount.Open)
}
