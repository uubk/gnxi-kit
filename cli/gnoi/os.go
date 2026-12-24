package gnoi

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	ospb "github.com/openconfig/gnoi/os"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"

	"github.com/uubk/gnxi-kit/v2/cli/device"
)

// progressEvery is how many bytes of an image come in between two messages
// of progress.
const progressEvery = 1 << 20

// software is gNOI OS, with the Software of the target.
type software struct {
	ospb.UnimplementedOSServer
	s *backend
}

// Install starts an Install with its first message and has the Software of
// the target run it. What Refuse made of a failure is told as an
// InstallError of the stream.
func (o *software) Install(stream ospb.OS_InstallServer) error {
	t := o.s.target
	if t.Software == nil {
		return o.UnimplementedOSServer.Install(stream)
	}
	first, err := stream.Recv()
	if err != nil {
		return err
	}
	req := first.GetTransferRequest()
	if req == nil {
		return status.Error(codes.InvalidArgument, "an Install starts with a transfer_request")
	}
	started := time.Now()
	sent, err := t.Software.Install(stream.Context(), t, stream, req)
	op := device.Operation{Target: o.s.name, Kind: device.KindInstall, Outcome: device.OutcomeOf(err), Took: time.Since(started), Bytes: sent}
	var refusal installError
	if errors.As(err, &refusal) {
		op.Outcome = device.OperationFailed
		if sent == 0 {
			op.Outcome = device.OperationRefused
		}
		o.s.done(op)
		t.Log.Warn("software image not installed", "type", refusal.msg.GetType().String(), "detail", refusal.msg.GetDetail())
		return stream.Send(&ospb.InstallResponse{Response: &ospb.InstallResponse_InstallError{InstallError: refusal.msg}})
	}
	o.s.done(op)
	return err
}

// installError is an error told as an InstallError of the stream.
type installError struct{ msg *ospb.InstallError }

func (e installError) Error() string { return e.msg.GetDetail() }

// Refuse is the error of an Install that its stream tells as an
// InstallError of kind.
func Refuse(kind ospb.InstallError_Type, format string, args ...any) error {
	return installError{&ospb.InstallError{Type: kind, Detail: fmt.Sprintf(format, args...)}}
}

// Receive takes the image of an Install up to its transfer_end, and tells
// the client how much of it came. size is the size the request names, zero
// for none, and limit the most bytes an image may have: it is held in
// memory until the switch has it.
func Receive(stream ospb.OS_InstallServer, size uint64, limit int) ([]byte, error) {
	if size > uint64(limit) {
		return nil, Refuse(ospb.InstallError_TOO_LARGE, "an image of %d bytes; the gateway takes up to %d", size, limit)
	}
	image := make([]byte, 0, size)
	told := 0
	for {
		msg, err := stream.Recv()
		if errors.Is(err, io.EOF) {
			return nil, status.Error(codes.Aborted, "the stream ended before transfer_end; nothing was copied to the switch")
		}
		if err != nil {
			return nil, err
		}
		switch m := msg.GetRequest().(type) {
		case *ospb.InstallRequest_TransferContent:
			if len(image)+len(m.TransferContent) > limit {
				return nil, Refuse(ospb.InstallError_TOO_LARGE, "an image of more than %d bytes", limit)
			}
			image = append(image, m.TransferContent...)
			if len(image)-told >= progressEvery {
				told = len(image)
				if err := stream.Send(&ospb.InstallResponse{Response: &ospb.InstallResponse_TransferProgress{TransferProgress: &ospb.TransferProgress{BytesReceived: uint64(told)}}}); err != nil {
					return nil, err
				}
			}
		case *ospb.InstallRequest_TransferEnd:
			switch {
			case len(image) == 0:
				return nil, Refuse(ospb.InstallError_PARSE_FAIL, "an image without content")
			case size != 0 && uint64(len(image)) != size:
				return nil, Refuse(ospb.InstallError_INTEGRITY_FAIL, "%d bytes came where package_size tells %d", len(image), size)
			}
			return image, nil
		default:
			return nil, status.Error(codes.InvalidArgument, "a transfer_request stands only at the start of an Install")
		}
	}
}

// CheckHash checks image against the hash the metadata HashKey of the call
// tells, if any.
func CheckHash(ctx context.Context, image []byte) error {
	md, _ := metadata.FromIncomingContext(ctx)
	want := md.Get(HashKey)
	if len(want) == 0 {
		return nil
	}
	sum := sha256.Sum256(image)
	if got := hex.EncodeToString(sum[:]); len(want) != 1 || !strings.EqualFold(strings.TrimSpace(want[0]), got) {
		return Refuse(ospb.InstallError_INTEGRITY_FAIL, "the image of %d bytes has the SHA-256 %s, not the one the metadata %s tells", len(image), got, HashKey)
	}
	return nil
}

// syncEvery is how many percent of an image go to the switch between two
// messages of progress.
const syncEvery = 5

// Progress returns the func that is told how many of size bytes the switch
// has, and tells the client of the Install every few percent, and the
// func that returns how many it was told of last.
func Progress(stream ospb.OS_InstallServer, size int) (copied func(n int64), sent func() int64) {
	var have int64
	last := -syncEvery
	return func(n int64) {
		have = n
		if pct := int(n * 100 / int64(size)); pct >= last+syncEvery || pct == 100 && last != 100 {
			last = pct
			// A client that is gone ends the copy through its context.
			_ = stream.Send(&ospb.InstallResponse{Response: &ospb.InstallResponse_SyncProgress{SyncProgress: &ospb.SyncProgress{PercentageTransferred: uint32(pct)}}})
		}
	}, func() int64 { return have }
}

// Validated ends an Install with the version the switch holds and what is
// to say of it.
func Validated(stream ospb.OS_InstallServer, version, description string) error {
	return stream.Send(&ospb.InstallResponse{Response: &ospb.InstallResponse_Validated{Validated: &ospb.Validated{Version: version, Description: description}}})
}

// Activate has the Software of the target make the software the request
// names the one the switch boots.
func (o *software) Activate(ctx context.Context, req *ospb.ActivateRequest) (*ospb.ActivateResponse, error) {
	t := o.s.target
	if t.Software == nil {
		return o.UnimplementedOSServer.Activate(ctx, req)
	}
	started := time.Now()
	resp, err := t.Software.Activate(ctx, t, req)
	op := device.Operation{Target: o.s.name, Kind: device.KindActivate, Outcome: device.OutcomeOf(err), Took: time.Since(started)}
	if resp.GetActivateError() != nil {
		op.Outcome = device.OperationRefused
	}
	o.s.done(op)
	return resp, err
}

// ActivateFailed is the response of an Activate that fails as kind.
func ActivateFailed(kind ospb.ActivateError_Type, detail string) *ospb.ActivateResponse {
	return &ospb.ActivateResponse{Response: &ospb.ActivateResponse_ActivateError{ActivateError: &ospb.ActivateError{Type: kind, Detail: detail}}}
}

// Verify has the Software of the target tell the software the switch runs.
func (o *software) Verify(ctx context.Context, req *ospb.VerifyRequest) (*ospb.VerifyResponse, error) {
	t := o.s.target
	if t.Software == nil {
		return o.UnimplementedOSServer.Verify(ctx, req)
	}
	return t.Software.Verify(ctx, t, req)
}
