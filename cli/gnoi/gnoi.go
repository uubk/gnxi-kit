// Package gnoi serves the gNOI services System and OS for the switches of a
// gateway: it restarts a switch with what device.Switch does on its CLI,
// and hands what differs between kinds of switches, replacing the software
// and probing the network, to the Software and the Probes of the target.
//
// A gNOI request has no field for a target. A call names its switch in the
// metadata auth.TargetKey; a call without it is refused.
package gnoi

import (
	"context"
	"log/slog"
	"time"

	ospb "github.com/openconfig/gnoi/os"
	spb "github.com/openconfig/gnoi/system"
	"golang.org/x/crypto/ssh"
	"google.golang.org/grpc"

	"github.com/uubk/gnxi-kit/v2/auth"
	"github.com/uubk/gnxi-kit/v2/cli/device"
	kit "github.com/uubk/gnxi-kit/v2/gnoi"
)

// HashKey is the metadata key that holds the SHA-256 of the image of an
// Install in hexadecimal: its request has no field for one. An image that
// hashes otherwise is refused before it reaches the switch.
const HashKey = "x-gnoi-sha256"

// Target is a switch the services work on.
type Target struct {
	Switch *device.Switch
	// Software replaces the software of the switch; without it OS is
	// Unimplemented.
	Software Software
	// Probes are the ping and the traceroute of the switch; without them
	// Ping and Traceroute are Unimplemented.
	Probes Probes
	// Refresh, when set, is called when the software of the switch may
	// have changed.
	Refresh func()
	// Probe, when set, runs a probe on the switch, as oper.Conn does,
	// within timeout; without it Ping and Traceroute are refused.
	Probe func(ctx context.Context, command string, timeout time.Duration) (string, error)
	// Login is the account the gateway logs in to the switch with, and
	// HostKey the host key it checks the switch against, nil where the
	// key is not given as one.
	Login   string
	HostKey ssh.PublicKey
	Log     *slog.Logger
}

// Software is gNOI OS on one kind of switch. Its errors carry a gRPC
// status, or are those Refuse makes.
type Software interface {
	// Install runs an Install on t after its first message req, and
	// returns how many bytes the switch took.
	Install(ctx context.Context, t *Target, stream ospb.OS_InstallServer, req *ospb.TransferRequest) (sent int64, err error)
	Activate(ctx context.Context, t *Target, req *ospb.ActivateRequest) (*ospb.ActivateResponse, error)
	Verify(ctx context.Context, t *Target, req *ospb.VerifyRequest) (*ospb.VerifyResponse, error)
}

// Probes are the ping and the traceroute of one kind of switch: the
// command of a request to t, and what reads the output of that command as
// the responses of the call. Their errors carry a gRPC status.
type Probes interface {
	Ping(t *Target, req *spb.PingRequest) (Probe, func(text string) ([]*spb.PingResponse, error), error)
	Traceroute(t *Target, req *spb.TracerouteRequest) (Probe, func(text string) ([]*spb.TracerouteResponse, error), error)
}

// Resolver finds the target the call of ctx names with name, empty for a
// call that names none, once the gate lets the call reach it, and returns
// the name it is served under. Its error carries a gRPC status.
type Resolver func(ctx context.Context, name string) (string, *Target, error)

type backend struct {
	name   string
	target *Target
	done   func(device.Operation)
}

// Register serves System and OS over the switches resolve selects.
func Register(srv grpc.ServiceRegistrar, resolve Resolver, done func(device.Operation)) {
	s := kit.New(func(ctx context.Context, _ string) (kit.Backend, context.Context, error) {
		name, t, err := resolve.Of(ctx)
		if err != nil {
			return kit.Backend{}, nil, err
		}
		b := &backend{name: name, target: t, done: done}
		return kit.Backend{System: &system{s: b}, OS: &software{s: b}}, context.Background(), nil
	})
	spb.RegisterSystemServer(srv, systemRPC{s})
	ospb.RegisterOSServer(srv, s)
}

type systemRPC struct{ *kit.Server }

// SetPackage is gateway-scoped and unsupported, regardless of target.
func (systemRPC) SetPackage(stream spb.System_SetPackageServer) error {
	return spb.UnimplementedSystemServer{}.SetPackage(stream)
}

// Roles states the role each method needs. What restarts a switch or
// replaces its software needs auth.Admin, and so do the methods that are
// not implemented, so that only a caller who may use the service learns
// that. A probe needs auth.ReadWrite: it sends from the switch but changes
// nothing.
func Roles() map[string]auth.Role {
	return map[string]auth.Role{
		spb.System_Time_FullMethodName:                   auth.ReadOnly,
		spb.System_RebootStatus_FullMethodName:           auth.ReadOnly,
		spb.System_Reboot_FullMethodName:                 auth.Admin,
		spb.System_CancelReboot_FullMethodName:           auth.Admin,
		spb.System_Ping_FullMethodName:                   auth.ReadWrite,
		spb.System_Traceroute_FullMethodName:             auth.ReadWrite,
		spb.System_SetPackage_FullMethodName:             auth.Admin,
		spb.System_SwitchControlProcessor_FullMethodName: auth.Admin,
		spb.System_KillProcess_FullMethodName:            auth.Admin,
		ospb.OS_Verify_FullMethodName:                    auth.ReadOnly,
		ospb.OS_Install_FullMethodName:                   auth.Admin,
		ospb.OS_Activate_FullMethodName:                  auth.Admin,
	}
}

// Targeted states what the methods of the services reach: each implemented
// one, one switch; the others nothing of a switch, and so the gateway.
func Targeted() map[string]bool {
	return map[string]bool{
		spb.System_Time_FullMethodName:         true,
		spb.System_RebootStatus_FullMethodName: true,
		spb.System_Reboot_FullMethodName:       true,
		spb.System_CancelReboot_FullMethodName: true,
		spb.System_Ping_FullMethodName:         true,
		spb.System_Traceroute_FullMethodName:   true,
		ospb.OS_Verify_FullMethodName:          true,
		ospb.OS_Install_FullMethodName:         true,
		ospb.OS_Activate_FullMethodName:        true,
	}
}

// Of finds the target the call of ctx names in its metadata auth.TargetKey.
func (r Resolver) Of(ctx context.Context) (string, *Target, error) {
	name, err := auth.MetadataTarget(ctx)
	if err != nil {
		return "", nil, err
	}
	return r(ctx, name)
}

// operated tells of the operation kind on the target name that started at
// started and ended with err.
func (s *backend) operated(kind string, started time.Time, err error) {
	s.done(device.Operation{Target: s.name, Kind: kind, Outcome: device.OutcomeOf(err), Took: time.Since(started)})
}
