package gnsi

import (
	"context"
	"errors"
	"io"
	"maps"
	"sync"

	cr "github.com/openconfig/gnsi/credentialz"
	"github.com/uubk/gnxi-kit/v2/auth"
	"github.com/uubk/gnxi-kit/v2/internal/rpcscope"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

var credentialMethods = []string{cr.Credentialz_RotateAccountCredentials_FullMethodName, cr.Credentialz_RotateHostParameters_FullMethodName, cr.Credentialz_CanGenerateKey_FullMethodName, cr.Credentialz_GetPublicKeys_FullMethodName}

const passwordFile = "passwords.json"

type savedPassword struct {
	Password  auth.Password
	Version   string
	CreatedOn uint64
}
type credentialz struct {
	cr.UnimplementedCredentialzServer
	gate       *auth.Gate
	files      files
	saved      map[string]savedPassword
	rotating   sync.Mutex
	resolve    func(context.Context, string) (cr.CredentialzServer, context.Context, error)
	targetOnly bool
}

// TargetCredentials dispatches every RPC to a device, including calls
// without a selector. The resolver authorizes and selects the default.
func TargetCredentials(resolve func(context.Context, string) (cr.CredentialzServer, context.Context, error)) cr.CredentialzServer {
	return &credentialz{resolve: resolve, targetOnly: true}
}

// SetCredentialTargets routes explicit selectors through an authorized target.Registry.Resolve.
// Configure before Register. Backends own their credential transactions and roll back unfinished streams.
func (s *Server) SetCredentialTargets(resolve func(context.Context, string) (cr.CredentialzServer, context.Context, error)) {
	s.creds.resolve = resolve
}

func (c *credentialz) install(values map[string]savedPassword) {
	if store := c.gate.Credentials(); store != nil {
		p := make(map[string]auth.Password, len(values))
		for name, v := range values {
			p[name] = v.Password
		}
		store.SetPasswords(p)
	}
}

// route obtains one target instance for the whole RPC; a removed instance is never re-resolved.
func credentialRoute[T any](ctx context.Context, c *credentialz, call func(context.Context, cr.CredentialzServer) (T, error)) (T, error) {
	var zero T
	name, err := auth.MetadataTarget(ctx)
	if err != nil {
		return zero, err
	}
	if name == "" && !c.targetOnly {
		return call(ctx, cr.UnimplementedCredentialzServer{})
	}
	if c.resolve == nil {
		if err := c.gate.Target(ctx, name); err != nil {
			return zero, err
		}
		return zero, status.Error(codes.Unimplemented, "target has no credential service")
	}
	b, life, err := c.resolve(ctx, name)
	if err != nil {
		return zero, err
	}
	if b == nil {
		return zero, status.Error(codes.Unimplemented, "target has no credential service")
	}
	ctx, done := rpcscope.Context(ctx, life)
	defer done()
	if err := context.Cause(ctx); err != nil {
		return zero, err
	}
	v, err := call(ctx, b)
	if cause := context.Cause(life); cause != nil {
		return zero, cause
	}
	return v, err
}

func (c *credentialz) RotateAccountCredentials(stream cr.Credentialz_RotateAccountCredentialsServer) error {
	name, err := auth.MetadataTarget(stream.Context())
	if err != nil {
		return err
	}
	if name == "" && !c.targetOnly {
		return c.passwords(stream)
	}
	_, err = credentialRoute(stream.Context(), c, func(ctx context.Context, b cr.CredentialzServer) (struct{}, error) {
		return struct{}{}, b.RotateAccountCredentials(rpcscope.Bidi[cr.RotateAccountCredentialsRequest, cr.RotateAccountCredentialsResponse]{BidiStreamingServer: stream, Ctx: ctx})
	})
	return err
}
func (c *credentialz) RotateHostParameters(stream cr.Credentialz_RotateHostParametersServer) error {
	_, err := credentialRoute(stream.Context(), c, func(ctx context.Context, b cr.CredentialzServer) (struct{}, error) {
		return struct{}{}, b.RotateHostParameters(rpcscope.Bidi[cr.RotateHostParametersRequest, cr.RotateHostParametersResponse]{BidiStreamingServer: stream, Ctx: ctx})
	})
	return err
}
func (c *credentialz) CanGenerateKey(ctx context.Context, req *cr.CanGenerateKeyRequest) (*cr.CanGenerateKeyResponse, error) {
	return credentialRoute(ctx, c, func(ctx context.Context, b cr.CredentialzServer) (*cr.CanGenerateKeyResponse, error) {
		return b.CanGenerateKey(ctx, req)
	})
}
func (c *credentialz) GetPublicKeys(ctx context.Context, req *cr.GetPublicKeysRequest) (*cr.GetPublicKeysResponse, error) {
	return credentialRoute(ctx, c, func(ctx context.Context, b cr.CredentialzServer) (*cr.GetPublicKeysResponse, error) {
		return b.GetPublicKeys(ctx, req)
	})
}

func (c *credentialz) passwords(stream cr.Credentialz_RotateAccountCredentialsServer) error {
	store := c.gate.Credentials()
	if store == nil {
		return status.Error(codes.Unimplemented, "gateway has no password store")
	}
	if !c.rotating.TryLock() {
		return status.Error(codes.Unavailable, "gateway password rotation in progress")
	}
	defer c.rotating.Unlock()
	defer func() { c.install(c.saved) }()
	next := maps.Clone(c.saved)
	if next == nil {
		next = map[string]savedPassword{}
	}
	staged := false
	for {
		req, err := stream.Recv()
		if errors.Is(err, io.EOF) {
			return status.Error(codes.Aborted, "password rotation ended without finalize")
		}
		if err != nil {
			return err
		}
		switch {
		case req.GetFinalize() != nil:
			if !staged {
				return status.Error(codes.FailedPrecondition, "nothing to finalize")
			}
			if err := c.files.save(stream.Context(), passwordFile, next); err != nil {
				return status.Errorf(codes.Internal, "save gateway passwords: %v", err)
			}
			c.saved = next
			return nil
		case req.GetPassword() != nil:
			accounts := req.GetPassword().GetAccounts()
			if len(accounts) == 0 {
				return status.Error(codes.InvalidArgument, "empty accounts")
			}
			seen := map[string]bool{}
			for _, a := range accounts {
				name := a.GetAccount()
				if name == "" || seen[name] {
					return status.Error(codes.InvalidArgument, "missing or duplicate account")
				}
				seen[name] = true
				if a.GetPassword().GetCryptoHash() != nil {
					return status.Error(codes.Unimplemented, "gateway does not accept crypt hashes")
				}
				secret := a.GetPassword().GetPlaintext()
				if secret == "" {
					return status.Error(codes.InvalidArgument, "missing password")
				}
				if prev, ok := next[name]; ok && prev.Version == a.GetVersion() && !req.GetForceOverwrite() {
					return status.Error(codes.AlreadyExists, "password version already in use")
				}
				p, err := store.PreparePassword(name, secret)
				if err != nil {
					return err
				}
				next[name] = savedPassword{Password: p, Version: a.GetVersion(), CreatedOn: a.GetCreatedOn()}
			}
			c.install(next)
			staged = true
			if err := stream.Send(&cr.RotateAccountCredentialsResponse{Response: &cr.RotateAccountCredentialsResponse_Password{Password: &cr.PasswordResponse{}}}); err != nil {
				return err
			}
		default:
			return status.Error(codes.Unimplemented, "gateway supports password credentials only")
		}
	}
}
