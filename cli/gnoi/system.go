package gnoi

import (
	"context"
	"math"
	"time"

	"github.com/uubk/gnxi-kit/v2/cli/device"

	spb "github.com/openconfig/gnoi/system"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// system is gNOI System: Reboot, RebootStatus, CancelReboot, Time, and with
// the Probes of the target Ping and Traceroute. The other methods are
// Unimplemented.
type system struct {
	spb.UnimplementedSystemServer
	s *backend
}

// Reboot restarts the switch with a reload, at once or after a delay, which
// the switch counts in whole minutes. COLD is the one method a
// switch has. A switch whose running configuration is not saved is not
// restarted unless force is set: a reload loses what is not saved.
func (y *system) Reboot(ctx context.Context, req *spb.RebootRequest) (*spb.RebootResponse, error) {
	t := y.s.target
	started := time.Now()
	err := reboot(ctx, t, req)
	y.s.operated(device.KindReboot, started, err)
	if err != nil {
		return nil, err
	}
	return &spb.RebootResponse{}, nil
}

func reboot(ctx context.Context, t *Target, req *spb.RebootRequest) error {
	switch {
	case req.GetMethod() != spb.RebootMethod_COLD:
		return status.Errorf(codes.InvalidArgument, "the method %v is not one the switch has: it reloads, which is COLD", req.GetMethod())
	case len(req.GetSubcomponents()) > 0:
		return status.Error(codes.InvalidArgument, "the switch is restarted as a whole: subcomponents are not supported")
	case req.GetDelay() > math.MaxInt64:
		return status.Error(codes.InvalidArgument, "the delay is longer than the switch takes")
	}
	return t.Switch.Reboot(ctx, device.RebootOptions{Delay: time.Duration(req.GetDelay()), Force: req.GetForce(), Message: req.GetMessage()})
}

// RebootStatus tells of the reload scheduled on the switch and of the last
// reboot a client asked for.
func (y *system) RebootStatus(ctx context.Context, req *spb.RebootStatusRequest) (*spb.RebootStatusResponse, error) {
	t := y.s.target
	if len(req.GetSubcomponents()) > 0 {
		return nil, status.Error(codes.InvalidArgument, "the switch is restarted as a whole: subcomponents are not supported")
	}
	st, err := t.Switch.RebootStatus(ctx)
	if err != nil {
		return nil, err
	}
	resp := &spb.RebootStatusResponse{Active: st.Active, Reason: st.Reason, Count: uint32(st.Count), Method: spb.RebootMethod_COLD}
	if st.Active {
		if !st.When.IsZero() {
			resp.When = uint64(st.When.UnixNano())
			resp.Wait = uint64(max(time.Until(st.When), 0).Nanoseconds())
		}
		return resp, nil
	}
	resp.Status = &spb.RebootStatus{Status: spb.RebootStatus_STATUS_UNKNOWN}
	switch st.Outcome {
	case device.RebootDone:
		resp.Status.Status = spb.RebootStatus_STATUS_SUCCESS
	case device.RebootFailed:
		resp.Status.Status, resp.Status.Message = spb.RebootStatus_STATUS_FAILURE, st.Failure
	}
	return resp, nil
}

// CancelReboot cancels the reload scheduled on the switch.
func (y *system) CancelReboot(ctx context.Context, req *spb.CancelRebootRequest) (*spb.CancelRebootResponse, error) {
	t := y.s.target
	started := time.Now()
	var err error
	if len(req.GetSubcomponents()) > 0 {
		err = status.Error(codes.InvalidArgument, "the switch is restarted as a whole: subcomponents are not supported")
	} else {
		err = t.Switch.CancelReboot(ctx, req.GetMessage())
	}
	y.s.operated(device.KindCancelReboot, started, err)
	if err != nil {
		return nil, err
	}
	return &spb.CancelRebootResponse{}, nil
}

// Time is the clock of the switch.
func (y *system) Time(ctx context.Context, _ *spb.TimeRequest) (*spb.TimeResponse, error) {
	t := y.s.target
	now, err := t.Switch.Time(ctx)
	if err != nil {
		return nil, err
	}
	return &spb.TimeResponse{Time: uint64(now.UnixNano())}, nil
}
