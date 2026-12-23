package gnsi

import (
	"context"
	"crypto/rsa"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"maps"
	"slices"
	"strings"
	"sync"
	"time"

	crpb "github.com/openconfig/gnsi/credentialz"
	kit "github.com/uubk/gnxi-kit/v2/gnsi"
	"golang.org/x/crypto/ssh"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/uubk/gnxi-kit/v2/cli/conf"
	"github.com/uubk/gnxi-kit/v2/cli/device"
)

// Target is a switch whose credentials are rotated.
type Target struct {
	Switch *device.Switch
	// Root is the grammar of its configuration, and Accounts where that
	// holds the accounts.
	Root     *conf.Node
	Accounts Accounts
	// Keys are the SSH keys of the switch; without them client keys and
	// host keys are Unimplemented.
	Keys Keys
	// Login is the account the gateway logs in to the switch with, and
	// HostKey the host key it checks the switch against, nil where the
	// key is not given as one.
	Login   string
	HostKey ssh.PublicKey
	Log     *slog.Logger
}

// Accounts names the list of accounts in a configuration, its key and the
// leaf that holds the password of an account.
type Accounts struct {
	List, Name, Password string
}

// ClientKey is a public key the switch logs a client in with.
type ClientKey struct {
	// Account is whose key it is; empty on a switch that takes one list of
	// keys for every account.
	Account string
	// Key is the key; nil for one the switch holds as Hash alone.
	Key     ssh.PublicKey
	Comment string
	// Hash is what a switch that keeps no key prints of one it holds, as
	// its Keys read it and take it back.
	Hash string
}

// Keys are the SSH keys of one kind of switch. Their errors carry a gRPC
// status.
type Keys interface {
	// Takes tells whether the switch logs in with a client key of kind,
	// and Kinds says which kinds it does.
	Takes(kind crpb.KeyType) bool
	Kinds() string
	// Shared tells that the switch takes one list of client keys for
	// every account.
	Shared() bool
	// MaxClientKeys is how many client keys the switch holds: for each
	// account, where it does not take one list for all.
	MaxClientKeys() int
	// ClientKeys reads the client keys of the switch, and SetClientKeys
	// makes keys those it holds, in place of all it held.
	ClientKeys(ctx context.Context) ([]ClientKey, error)
	SetClientKeys(ctx context.Context, keys []ClientKey) error
	// CanGenerate tells whether the switch generates a host key as params
	// say, and GenerateHostKeys has it generate those of params; host is
	// the key the gateway checks the switch against, nil where it is not
	// given as one.
	CanGenerate(params crpb.KeyGen) bool
	GenerateHostKeys(ctx context.Context, params []crpb.KeyGen, host ssh.PublicKey) (*crpb.GenerateKeysResponse, error)
}

// Resolver finds the target the call of ctx names with name, as
// Resolver does.
type Resolver func(ctx context.Context, name string) (string, *Target, error)

// restoreTimeout bounds taking back the client keys of a rotation that
// ended without a Finalize.
const restoreTimeout = time.Minute

// Credentialz is gNSI Credentialz over the SSH server of a switch, which a
// call names as gNOI does (auth.TargetKey):
//
//   - Client keys: the keys of all accounts of a request are those the
//     switch holds after it, each with its description as its comment.
//     They are copied at once, so that the client can log in with them,
//     and the keys before are copied back when the stream ends without a
//     Finalize.
//   - Passwords, as text, are set at the Finalize: the switch prints none,
//     so a password set before could not be set back. The account the
//     gateway logs in with is refused.
//   - Host keys are generated as the Keys of the target do, and not taken
//     back.
//
// Versions and creation times are not kept. One rotation runs on a switch
// at a time.
type credentials struct {
	crpb.UnimplementedCredentialzServer
	name     string
	target   *Target
	rotating *sync.Map
}

// Credentials serves switch SSH credentials and reports which switches
// have rotations that may still need to restore client keys.
func Credentials(resolve Resolver) (crpb.CredentialzServer, func(string) bool) {
	var rotating sync.Map
	server := kit.TargetCredentials(func(ctx context.Context, name string) (crpb.CredentialzServer, context.Context, error) {
		name, t, err := resolve(ctx, name)
		if err != nil {
			return nil, nil, err
		}
		return &credentials{name: name, target: t, rotating: &rotating}, context.Background(), nil
	})
	return server, func(name string) bool { _, ok := rotating.Load(name); return ok }
}

// rotation starts a rotation on the switch the call of ctx names, and
// returns it with the func that ends it.
func (c *credentials) rotation() (*Target, func(), error) {
	name := c.name
	if _, busy := c.rotating.LoadOrStore(name, true); busy {
		return nil, nil, status.Errorf(codes.Unavailable, "another rotation runs on %s; one runs at a time", name)
	}
	return c.target, func() { c.rotating.Delete(name) }, nil
}

func (c *credentials) RotateAccountCredentials(stream grpc.BidiStreamingServer[crpb.RotateAccountCredentialsRequest, crpb.RotateAccountCredentialsResponse]) error {
	ctx := stream.Context()
	t, done, err := c.rotation()
	if err != nil {
		return err
	}
	defer done()
	// before is the client keys before the rotation, nil until it copies
	// keys; passwords are those to set at the Finalize, by account.
	var before []ClientKey
	passwords := map[string]string{}
	restore := func() error {
		if before == nil {
			return nil
		}
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), restoreTimeout)
		defer cancel()
		if err := t.Keys.SetClientKeys(ctx, before); err != nil {
			t.Log.Error("the client keys before the rotation are not copied back", "error", err)
			return status.Errorf(codes.Internal, "the client keys before the rotation are not copied back: %v", err)
		}
		return nil
	}
	// failed is err after the keys before are copied back: err alone where
	// that works, so that the client reads its status as it is.
	failed := func(err error) error {
		if rerr := restore(); rerr != nil {
			return errors.Join(err, rerr)
		}
		return err
	}
	for {
		req, err := stream.Recv()
		if err != nil {
			if rerr := restore(); rerr != nil {
				return rerr
			}
			if errors.Is(err, io.EOF) {
				return status.Error(codes.Aborted, "the stream ended without Finalize: nothing is rotated")
			}
			return err
		}
		switch r := req.GetRequest().(type) {
		case *crpb.RotateAccountCredentialsRequest_Credential:
			if t.Keys == nil {
				return failed(status.Error(codes.Unimplemented, "the gateway sets no client keys on this kind of switch"))
			}
			keys, err := clientKeys(ctx, t, r.Credential)
			if err == nil && before == nil {
				before, err = t.Keys.ClientKeys(ctx)
				if err == nil && before == nil {
					before = []ClientKey{}
				}
			}
			if err == nil {
				err = t.Keys.SetClientKeys(ctx, keys)
			}
			if err != nil {
				return failed(err)
			}
			err = stream.Send(&crpb.RotateAccountCredentialsResponse{Response: &crpb.RotateAccountCredentialsResponse_Credential{Credential: &crpb.AuthorizedKeysResponse{}}})
			if err != nil {
				return failed(err)
			}
		case *crpb.RotateAccountCredentialsRequest_Password:
			if err := takePasswords(ctx, t, r.Password, passwords); err != nil {
				return failed(err)
			}
			err = stream.Send(&crpb.RotateAccountCredentialsResponse{Response: &crpb.RotateAccountCredentialsResponse_Password{Password: &crpb.PasswordResponse{}}})
			if err != nil {
				return failed(err)
			}
		case *crpb.RotateAccountCredentialsRequest_User:
			return failed(status.Error(codes.Unimplemented, "the switch takes no SSH certificates: there are no authorized principals"))
		case *crpb.RotateAccountCredentialsRequest_Finalize:
			if len(passwords) > 0 {
				if err := setPasswords(ctx, t, passwords); err != nil {
					return failed(err)
				}
			}
			return nil
		default:
			return failed(status.Error(codes.InvalidArgument, "the request holds no request"))
		}
	}
}

// accounts are the names of the accounts the switch has, read now: an
// account added on the CLI since the last read is one.
func accounts(ctx context.Context, t *Target) ([]string, error) {
	snap, err := t.Switch.Read(ctx)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, e := range listOf(snap.Tree, t.Accounts.List) {
		if name, ok := e[t.Accounts.Name].(string); ok {
			out = append(out, name)
		}
	}
	return out, nil
}

func listOf(tree conf.Tree, name string) []conf.Tree {
	entries, _ := tree[name].([]conf.Tree)
	return entries
}

// knownAccount checks that have, the accounts of the switch, holds name.
func knownAccount(have []string, name string) error {
	if !slices.Contains(have, name) {
		return status.Errorf(codes.NotFound, "the switch has no account %q; it has %s", name, strings.Join(have, ", "))
	}
	return nil
}

// clientKeys are the keys of req, those of all its accounts.
func clientKeys(ctx context.Context, t *Target, req *crpb.AuthorizedKeysRequest) ([]ClientKey, error) {
	have, err := accounts(ctx, t)
	if err != nil {
		return nil, err
	}
	var keys []ClientKey
	for _, cred := range req.GetCredentials() {
		if err := knownAccount(have, cred.GetAccount()); err != nil {
			return nil, err
		}
		for _, ak := range cred.GetAuthorizedKeys() {
			if len(ak.GetOptions()) > 0 {
				return nil, status.Error(codes.InvalidArgument, "the switch takes no options of a client key")
			}
			wire, err := base64.StdEncoding.DecodeString(strings.TrimSpace(string(ak.GetAuthorizedKey())))
			if err != nil {
				return nil, status.Errorf(codes.InvalidArgument, "a key of %s is no base64: %v", cred.GetAccount(), err)
			}
			k, err := ssh.ParsePublicKey(wire)
			if err != nil {
				return nil, status.Errorf(codes.InvalidArgument, "a key of %s: %v", cred.GetAccount(), err)
			}
			if got := KeyType(k); got != ak.GetKeyType() || !t.Keys.Takes(got) {
				return nil, status.Errorf(codes.InvalidArgument, "a key of %s is %v, stated as %v; %s",
					cred.GetAccount(), got, ak.GetKeyType(), t.Keys.Kinds())
			}
			key := ClientKey{Account: cred.GetAccount(), Key: k, Comment: ak.GetDescription()}
			if t.Keys.Shared() {
				key.Account = ""
			}
			if !slices.ContainsFunc(keys, func(have ClientKey) bool {
				return have.Account == key.Account && string(have.Key.Marshal()) == string(k.Marshal())
			}) {
				keys = append(keys, key)
			}
		}
	}
	most, held := t.Keys.MaxClientKeys(), map[string]int{}
	for _, k := range keys {
		held[k.Account]++
	}
	for _, account := range slices.Sorted(maps.Keys(held)) {
		switch n := held[account]; {
		case n <= most:
		case account == "":
			return nil, status.Errorf(codes.InvalidArgument, "%d client keys; the switch holds %d", n, most)
		default:
			return nil, status.Errorf(codes.InvalidArgument, "%d client keys of %s; the switch holds %d for an account", n, account, most)
		}
	}
	return keys, nil
}

// KeyType is the type of k, unspecified for one Credentialz names none for.
func KeyType(k ssh.PublicKey) crpb.KeyType {
	switch k.Type() {
	case ssh.KeyAlgoRSA:
		ck, ok := k.(ssh.CryptoPublicKey)
		if !ok {
			return crpb.KeyType_KEY_TYPE_UNSPECIFIED
		}
		pub, ok := ck.CryptoPublicKey().(*rsa.PublicKey)
		if !ok {
			return crpb.KeyType_KEY_TYPE_UNSPECIFIED
		}
		return map[int]crpb.KeyType{2048: crpb.KeyType_KEY_TYPE_RSA_2048, 3072: crpb.KeyType_KEY_TYPE_RSA_3072, 4096: crpb.KeyType_KEY_TYPE_RSA_4096}[pub.N.BitLen()]
	case ssh.KeyAlgoED25519:
		return crpb.KeyType_KEY_TYPE_ED25519
	case ssh.KeyAlgoECDSA256:
		return crpb.KeyType_KEY_TYPE_ECDSA_P_256
	case ssh.KeyAlgoECDSA384:
		return crpb.KeyType_KEY_TYPE_ECDSA_P_384
	case ssh.KeyAlgoECDSA521:
		return crpb.KeyType_KEY_TYPE_ECDSA_P_521
	}
	return crpb.KeyType_KEY_TYPE_UNSPECIFIED
}

// takePasswords checks the passwords of req and adds them to passwords.
func takePasswords(ctx context.Context, t *Target, req *crpb.PasswordRequest, passwords map[string]string) error {
	have, err := accounts(ctx, t)
	if err != nil {
		return err
	}
	for _, a := range req.GetAccounts() {
		name := a.GetAccount()
		if err := knownAccount(have, name); err != nil {
			return err
		}
		if name == t.Login {
			return status.Errorf(codes.FailedPrecondition, "the gateway logs in to the switch as %q with the password it is given: its password is changed with that", name)
		}
		if a.GetPassword().GetCryptoHash() != nil {
			return status.Error(codes.Unimplemented, "the switch takes a password as text, which it hashes itself")
		}
		pw := a.GetPassword().GetPlaintext()
		if err := typable(t, pw); err != nil {
			return status.Errorf(codes.InvalidArgument, "the password of %s %v", name, err)
		}
		passwords[name] = pw
	}
	return nil
}

// typable is why pw cannot be the password of an account; nil when it can.
// The leaf of the grammar checks it as it does a Set; its mask, which a Set
// takes for the password held, is refused.
func typable(t *Target, pw string) error {
	leaf := t.Root.Child(t.Accounts.List).Child(t.Accounts.Password)
	if pw == leaf.Mask {
		return errors.New("is the mask a client reads for any password")
	}
	text, err := json.Marshal(pw)
	if err == nil {
		_, err = conf.DecodeJSON(leaf, nil, text, "")
	}
	if err != nil {
		return errors.New("is empty, holds a blank or a character the CLI does not take")
	}
	return nil
}

// setPasswords sets passwords, by account, in one change of the
// configuration.
func setPasswords(ctx context.Context, t *Target, passwords map[string]string) error {
	a := t.Accounts
	edit := func(tree conf.Tree) (conf.Tree, error) {
		for _, name := range slices.Sorted(maps.Keys(passwords)) {
			if !slices.ContainsFunc(listOf(tree, a.List), func(e conf.Tree) bool { return e[a.Name] == name }) {
				return nil, status.Errorf(codes.NotFound, "the switch has no account %q", name)
			}
			var err error
			tree, err = conf.Merge(t.Root, tree, []conf.PathElem{{Name: a.List, Keys: map[string]string{a.Name: name}}, {Name: a.Password}}, passwords[name])
			if err != nil {
				return nil, status.Errorf(codes.Internal, "the password of %s: %v", name, err)
			}
		}
		return tree, nil
	}
	_, err := t.Switch.Change(ctx, edit, func(context.Context) error { return nil })
	return err
}

func (c *credentials) RotateHostParameters(stream grpc.BidiStreamingServer[crpb.RotateHostParametersRequest, crpb.RotateHostParametersResponse]) error {
	t, done, err := c.rotation()
	if err != nil {
		return err
	}
	defer done()
	changed := false
	for {
		req, err := stream.Recv()
		switch {
		case errors.Is(err, io.EOF) && changed:
			return status.Error(codes.Aborted, "the stream ended without Finalize, but the host keys of the switch are not taken back")
		case errors.Is(err, io.EOF):
			return status.Error(codes.Aborted, "the stream ended without Finalize: nothing is rotated")
		case err != nil:
			return err
		}
		switch r := req.GetRequest().(type) {
		case *crpb.RotateHostParametersRequest_GenerateKeys:
			if t.Keys == nil {
				return status.Error(codes.Unimplemented, "the gateway generates no host keys on this kind of switch")
			}
			resp, err := t.Keys.GenerateHostKeys(stream.Context(), r.GenerateKeys.GetKeyParams(), t.HostKey)
			if err != nil {
				return err
			}
			changed = true
			if err := stream.Send(&crpb.RotateHostParametersResponse{Response: &crpb.RotateHostParametersResponse_GenerateKeys{GenerateKeys: resp}}); err != nil {
				return err
			}
		case *crpb.RotateHostParametersRequest_Finalize:
			return nil
		case nil:
			return status.Error(codes.InvalidArgument, "the request holds no request")
		default:
			return status.Errorf(codes.Unimplemented, "%T is not supported: the switch takes no SSH certificates, no CA keys and no host key it did not generate", r)
		}
	}
}

func (c *credentials) CanGenerateKey(_ context.Context, req *crpb.CanGenerateKeyRequest) (*crpb.CanGenerateKeyResponse, error) {
	t := c.target
	return &crpb.CanGenerateKeyResponse{CanGenerate: t.Keys != nil && t.Keys.CanGenerate(req.GetKeyParams())}, nil
}

func (c *credentials) GetPublicKeys(context.Context, *crpb.GetPublicKeysRequest) (*crpb.GetPublicKeysResponse, error) {
	t := c.target
	resp := &crpb.GetPublicKeysResponse{}
	if t.HostKey != nil {
		resp.PublicKeys = []*crpb.PublicKey{PublicKey(t.HostKey)}
	}
	return resp, nil
}

// PublicKey is the host key k as Credentialz tells it.
func PublicKey(k ssh.PublicKey) *crpb.PublicKey {
	return &crpb.PublicKey{PublicKey: []byte(strings.TrimSpace(string(ssh.MarshalAuthorizedKey(k)))), KeyType: KeyType(k),
		Description: "the host key the gateway checks the switch against"}
}
