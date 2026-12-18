package gnsi

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"sync"

	apb "github.com/openconfig/gnsi/authz"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"

	"github.com/uubk/gnxi-kit/v2/auth"
	"github.com/uubk/gnxi-kit/v2/store"
)

// authzFile holds the policy in force.
const authzFile = "authz.json"

// authzState is a policy as it was uploaded.
type authzState struct {
	parsed    *auth.Policy
	Version   string `json:"version"`
	CreatedOn uint64 `json:"created_on"`
	Policy    string `json:"policy"`
}

// authorization is the policy of the gate.
type authorization struct {
	gate        *auth.Gate
	files       files
	restrictLog *slog.Logger

	// rotating is held by the one Rotate in progress.
	rotating sync.Mutex

	mu sync.Mutex
	// state is the policy in force, nil for none.
	state *authzState
}

// Restriction is a rotating Authz policy that narrows the gate's roles.
// Its uploader must retain permission to rotate it.
type Restriction struct{ authzServer }

func NewRestriction(ctx context.Context, settings store.Store, log *slog.Logger) (*Restriction, error) {
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	a := &authorization{files: files{settings}, restrictLog: log}
	if err := a.load(ctx); err != nil {
		return nil, err
	}
	return &Restriction{authzServer{a: a}}, nil
}

func (z *Restriction) Check(ctx context.Context, id auth.Identity, method string) error {
	if st := z.a.current(); st != nil {
		md, _ := metadata.FromIncomingContext(ctx)
		if ok, by := st.parsed.Decide(id.Name, method, md); !ok {
			return status.Errorf(codes.PermissionDenied, "policy %q (version %q) denies %s to %q (rule %q)", st.parsed.Name, st.Version, method, id.Name, by)
		}
	}
	return nil
}

func (a *authorization) parse(text string) (*auth.Policy, error) {
	if a.restrictLog != nil {
		return auth.ParseRestriction(text)
	}
	return auth.ParsePolicy(text)
}

// load reads the policy that was finalized last.
func (a *authorization) load(ctx context.Context) error {
	var st authzState
	ok, err := a.files.load(ctx, authzFile, &st)
	if err != nil || !ok {
		return err
	}
	if st.parsed, err = a.parse(st.Policy); err != nil {
		return err
	}
	a.state = &st
	return nil
}

// bind makes the gate decide by the policy in force.
func (a *authorization) bind(gate *auth.Gate) {
	a.gate = gate
	if st := a.current(); st != nil {
		gate.SetPolicy(st.parsed)
	}
}

func (a *authorization) current() *authzState {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.state
}

// put puts st in force, nil for none.
func (a *authorization) put(st *authzState) {
	var p *auth.Policy
	if st != nil {
		p = st.parsed
	}
	a.mu.Lock()
	a.state = st
	a.mu.Unlock()
	if a.gate != nil {
		a.gate.SetPolicy(p)
	}
}

type authzServer struct {
	apb.UnimplementedAuthzServer
	a *authorization
}

// Rotate puts the uploaded policy in force at once, for the client to
// test, and keeps it once finalized; a stream that ends before puts the
// policy before back. The policy is that of all the gateway's services;
// authz_profile_id names no other.
func (z *authzServer) Rotate(stream grpc.BidiStreamingServer[apb.RotateAuthzRequest, apb.RotateAuthzResponse]) error {
	a := z.a
	if !a.rotating.TryLock() {
		return status.Error(codes.Unavailable, "another Rotate of the authorization policy is in progress")
	}
	defer a.rotating.Unlock()
	before := a.current()
	uploaded := false
	defer func() {
		if uploaded {
			a.put(before)
		}
	}()
	for {
		req, err := stream.Recv()
		switch {
		case errors.Is(err, io.EOF):
			return status.Error(codes.Aborted, "the stream ended without finalize_rotation: the policy before is back in force")
		case err != nil:
			return err
		case req.GetAuthzProfileId() != "":
			if a.restrictLog != nil {
				return status.Errorf(codes.NotFound, "unknown authorization profile %q", req.GetAuthzProfileId())
			}
			return status.Errorf(codes.Unimplemented, "the gateway has one authorization policy, not the profile %q", req.GetAuthzProfileId())
		}
		switch r := req.GetRotateRequest().(type) {
		case *apb.RotateAuthzRequest_UploadRequest:
			if uploaded && a.restrictLog == nil {
				return status.Error(codes.InvalidArgument, "a Rotate uploads one policy")
			}
			up := r.UploadRequest
			if cur := a.current(); cur != nil && cur.Version == up.GetVersion() && !req.GetForceOverwrite() {
				return status.Errorf(codes.AlreadyExists, "the policy in force has the version %q", up.GetVersion())
			}
			p, err := a.parse(up.GetPolicy())
			if err != nil {
				return status.Error(codes.InvalidArgument, err.Error())
			}
			if a.restrictLog != nil {
				id, _ := auth.FromContext(stream.Context())
				md, _ := metadata.FromIncomingContext(stream.Context())
				if ok, _ := p.Decide(id.Name, apb.Authz_Rotate_FullMethodName, md); !ok {
					return status.Error(codes.FailedPrecondition, "the policy denies Rotate to its uploader")
				}
			}
			a.put(&authzState{Version: up.GetVersion(), CreatedOn: up.GetCreatedOn(), Policy: up.GetPolicy(), parsed: p})
			uploaded = true
			if err := stream.Send(&apb.RotateAuthzResponse{RotateResponse: &apb.RotateAuthzResponse_UploadResponse{UploadResponse: &apb.UploadResponse{}}}); err != nil {
				return err
			}
		case *apb.RotateAuthzRequest_FinalizeRotation:
			if !uploaded {
				return status.Error(codes.FailedPrecondition, "finalize_rotation before an upload_request")
			}
			if err := a.files.save(stream.Context(), authzFile, a.current()); err != nil {
				if a.restrictLog != nil {
					a.restrictLog.Error("an Authz rotation is not kept", "error", err)
					return status.Error(codes.Internal, "the policy is not kept on the gateway's disk; its log tells why")
				}
				return status.Errorf(codes.Internal, "the policy cannot be kept: %v", err)
			}
			uploaded = false
			return nil
		default:
			return status.Error(codes.InvalidArgument, "a request of Rotate holds an upload_request or finalize_rotation")
		}
	}
}

// Probe tells what the policy in force decides for a caller of the name,
// without metadata. Without a policy the roles decide, and the version is
// empty.
func (z *authzServer) Probe(_ context.Context, req *apb.ProbeRequest) (*apb.ProbeResponse, error) {
	if req.GetRpc() == "" {
		return nil, status.Error(codes.InvalidArgument, "the probe names no RPC")
	}
	resp := &apb.ProbeResponse{Action: apb.ProbeResponse_ACTION_DENY}
	if z.a.restrictLog != nil {
		resp.Action = apb.ProbeResponse_ACTION_PERMIT
		if st := z.a.current(); st != nil {
			resp.Version = st.Version
			if ok, _ := st.parsed.Decide(req.GetUser(), req.GetRpc(), nil); !ok {
				resp.Action = apb.ProbeResponse_ACTION_DENY
			}
		}
		return resp, nil
	}
	if z.a.gate.Probe(req.GetUser(), req.GetRpc()) {
		resp.Action = apb.ProbeResponse_ACTION_PERMIT
	}
	if st := z.a.current(); st != nil {
		resp.Version = st.Version
	}
	return resp, nil
}

// Get returns the policy in force; during a Rotate the one uploaded.
func (z *authzServer) Get(context.Context, *apb.GetRequest) (*apb.GetResponse, error) {
	st := z.a.current()
	if st == nil {
		if z.a.restrictLog != nil {
			return &apb.GetResponse{}, nil
		}
		return nil, status.Error(codes.FailedPrecondition, "no authorization policy is set: the roles decide")
	}
	return &apb.GetResponse{Version: st.Version, CreatedOn: st.CreatedOn, Policy: st.Policy}, nil
}
