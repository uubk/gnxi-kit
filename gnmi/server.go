// Package gnmi is a gNMI server over data trees of YANG modules: the
// configuration of a router, which Set changes when its Source is a Writer,
// and read-only state data, which Get serves as STATE and OPERATIONAL data.
package gnmi

import (
	"context"
	"log/slog"

	gpb "github.com/openconfig/gnmi/proto/gnmi"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"

	"github.com/uubk/gnxi-kit/v2/schema"
)

// Model is a YANG module the server serves.
type Model struct {
	*schema.Schema
	Source Source
}

// tree is a model as the server serves it.
type tree struct {
	Model
	// state marks read-only data.
	state bool
}

// Server implements the gNMI service.
type Server struct {
	gpb.UnimplementedGNMIServer
	// trees holds the configuration first, then the state models.
	trees []*tree
	log   *slog.Logger
	clock clock
}

// NewServer serves the configuration model config and the read-only models
// state. The top containers of all models have different names.
func NewServer(config Model, log *slog.Logger, state ...Model) *Server {
	return newServer(config, log, realClock{}, state...)
}

func newServer(config Model, log *slog.Logger, c clock, state ...Model) *Server {
	s := &Server{trees: []*tree{{Model: config}}, log: log, clock: c}
	for _, m := range state {
		s.trees = append(s.trees, &tree{Model: m, state: true})
	}
	return s
}

// version is the version of the gNMI specification the proto files carry.
var version = proto.GetExtension(gpb.File_github_com_openconfig_gnmi_proto_gnmi_gnmi_proto.Options(), gpb.E_GnmiService).(string)

func capabilities() *gpb.CapabilityResponse {
	return &gpb.CapabilityResponse{
		SupportedEncodings: []gpb.Encoding{gpb.Encoding_JSON, gpb.Encoding_JSON_IETF},
		GNMIVersion:        version,
	}
}

func (s *Server) Capabilities(context.Context, *gpb.CapabilityRequest) (*gpb.CapabilityResponse, error) {
	resp := capabilities()
	for _, t := range s.trees {
		resp.SupportedModels = append(resp.SupportedModels, &gpb.ModelData{Name: t.Module, Organization: t.Organization, Version: t.Revision})
	}
	return resp, nil
}

// checkEncoding takes JSON, which is also what a request without encoding
// asks for, and JSON_IETF.
func checkEncoding(e gpb.Encoding) error {
	if e != gpb.Encoding_JSON && e != gpb.Encoding_JSON_IETF {
		return status.Errorf(codes.Unimplemented, "encoding %s is not supported, only JSON and JSON_IETF", e)
	}
	return nil
}

// models are the models a request is narrowed to by name; nil for all.
type models map[string]bool

func (m models) has(t *tree) bool { return m == nil || m[t.Module] }

// useModels returns the models use_models names. Naming none the server
// has is an error.
func (s *Server) useModels(named []*gpb.ModelData) (models, error) {
	if len(named) == 0 {
		return nil, nil
	}
	use := models{}
	for _, m := range named {
		if s.model(m.GetName()) != nil {
			use[m.GetName()] = true
		}
	}
	if len(use) == 0 {
		return nil, status.Error(codes.InvalidArgument, "use_models names no model the server has")
	}
	return use, nil
}

func typedValue(raw []byte, encoding gpb.Encoding) *gpb.TypedValue {
	if encoding == gpb.Encoding_JSON_IETF {
		return &gpb.TypedValue{Value: &gpb.TypedValue_JsonIetfVal{JsonIetfVal: raw}}
	}
	return &gpb.TypedValue{Value: &gpb.TypedValue_JsonVal{JsonVal: raw}}
}
