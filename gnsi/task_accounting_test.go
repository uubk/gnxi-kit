package gnsi

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"testing"
	"time"

	gpb "github.com/openconfig/gnmi/proto/gnmi"
	spb "github.com/openconfig/gnoi/system"
	apb "github.com/openconfig/gnsi/acctz"
	"github.com/uubk/gnxi-kit/v2/auth"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"
)

// collect subscribes to a from since and returns the first n records sent.
func collect(t *testing.T, a *Accounting, since *timestamppb.Timestamp, n int) []*apb.RecordResponse {
	t.Helper()
	errEnough := errors.New("enough")
	var got []*apb.RecordResponse
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	err := a.subscribe(ctx, since, func(r *apb.RecordResponse) error {
		got = append(got, r)
		if len(got) == n {
			return errEnough
		}
		return nil
	})
	if !errors.Is(err, errEnough) {
		t.Fatalf("%v after %d records; want %d", err, len(got), n)
	}
	return got
}

// The history keeps the last records; a subscriber that asks for records it
// let go is told so on the first it is sent, and one that asks for all is
// not.
func TestAccountingHistory(t *testing.T) {
	a := NewAccounting(func(_, _ *gpb.Path) {}, nil)
	const extra = 5
	for range accountingHistory + extra {
		a.add(&apb.RecordResponse{}, false)
	}
	retained := a.records[10].r.GetTimestamp()
	after := 0
	for _, k := range a.records {
		if k.r.GetTimestamp().AsTime().After(retained.AsTime()) {
			after++
		}
	}
	for _, c := range []struct {
		name      string
		since     *timestamppb.Timestamp
		want      int
		truncated bool
	}{
		{"no time", nil, accountingHistory, false},
		{"a zero time", timestamppb.New(time.Unix(0, 0)), accountingHistory, false},
		{"a time before the start", timestamppb.New(a.started.Add(-time.Hour)), accountingHistory, true},
		{"a time of a record let go", timestamppb.New(a.started), accountingHistory, true},
		{"a time of a record kept", retained, after, false},
	} {
		got := collect(t, a, c.since, c.want)
		if got[0].GetHistoryIstruncated() != c.truncated || got[1].GetHistoryIstruncated() {
			t.Errorf("%s: truncated %t, then %t; want %t, then false", c.name, got[0].GetHistoryIstruncated(), got[1].GetHistoryIstruncated(), c.truncated)
		}
		if last := got[len(got)-1]; last.GetTimestamp().AsTime() != a.records[len(a.records)-1].r.GetTimestamp().AsTime() {
			t.Errorf("%s: the last record sent is not the last kept", c.name)
		}
	}
}

// A flood of refusals of callers that did not authenticate lets go of the
// oldest of them, not of the records before them, and a subscriber is told
// of the gap.
func TestAccountingRefusals(t *testing.T) {
	a := NewAccounting(func(_, _ *gpb.Path) {}, nil)
	const calls = 100
	for i := range calls {
		a.add(&apb.RecordResponse{ComponentName: fmt.Sprint("call ", i)}, false)
	}
	for range 3 * maxRefusals {
		a.add(&apb.RecordResponse{ComponentName: "refusal"}, true)
	}
	got := collect(t, a, nil, calls+maxRefusals)
	for i, r := range got[:calls] {
		if r.GetComponentName() != fmt.Sprint("call ", i) || r.GetHistoryIstruncated() {
			t.Fatalf("record %d is %v; want call %d, not truncated", i, r, i)
		}
	}
	if r := got[calls]; r.GetComponentName() != "refusal" || !r.GetHistoryIstruncated() {
		t.Errorf("the first refusal kept is %v; want it marked truncated", r)
	}
}

// A record is not stamped before the one before it, whatever the clock says.
func TestAccountingClockBack(t *testing.T) {
	a := NewAccounting(func(_, _ *gpb.Path) {}, nil)
	ahead := time.Now().Add(time.Hour)
	a.last = ahead
	a.add(&apb.RecordResponse{}, false)
	if got := a.records[0].r.GetTimestamp().AsTime(); got.Before(ahead) {
		t.Errorf("stamped %v, before the record before it at %v", got, ahead)
	}
}

// fakeStream receives req once.
type fakeStream struct {
	grpc.ServerStream
	ctx context.Context
	req proto.Message
}

func (f *fakeStream) Context() context.Context { return f.ctx }

func (f *fakeStream) RecvMsg(m any) error {
	proto.Merge(m.(proto.Message), f.req)
	return nil
}

// A stream the client sends one request on is recorded with it, under the
// task ID the handler finds; one the client streams on without one.
func TestAccountingStream(t *testing.T) {
	a := NewAccounting(func(_, _ *gpb.Path) {}, nil)
	ping := &spb.PingRequest{Destination: "10.1.2.3", NetworkInstance: "mgmt"}
	for _, c := range []struct {
		name    string
		info    grpc.StreamServerInfo
		payload bool
	}{
		{"server streaming", grpc.StreamServerInfo{FullMethod: spb.System_Ping_FullMethodName, IsServerStream: true}, true},
		{"client streaming", grpc.StreamServerInfo{FullMethod: spb.System_Ping_FullMethodName, IsClientStream: true, IsServerStream: true}, false},
	} {
		var task any
		err := a.Stream()(nil, &fakeStream{ctx: t.Context(), req: ping}, &c.info, func(_ any, ss grpc.ServerStream) error {
			if err := ss.RecvMsg(&spb.PingRequest{}); err != nil {
				return err
			}
			task = ss.Context().Value(taskKey{})
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
		r := a.records[len(a.records)-1].r
		got := &spb.PingRequest{}
		if pv := r.GetGrpcService().GetProtoVal(); pv != nil {
			if err := pv.UnmarshalTo(got); err != nil {
				t.Fatal(err)
			}
		}
		if (r.GetGrpcService().GetProtoVal() != nil) != c.payload || c.payload && !proto.Equal(got, ping) {
			t.Errorf("%s: recorded %v", c.name, r.GetGrpcService())
		}
		if task == nil || task != r.GetTaskIds()[0] {
			t.Errorf("%s: the handler finds the task %v; recorded %v", c.name, task, r.GetTaskIds())
		}
	}
}

// A call the gate refuses for its switch, after it was recorded on
// arrival, has its refusal recorded under the same task.
func TestAccountingRefusedForSwitch(t *testing.T) {
	a := NewAccounting(func(_, _ *gpb.Path) {}, nil)
	handler := func(ctx context.Context, _ any) (any, error) {
		err := status.Error(codes.PermissionDenied, "may not reach b")
		a.Refused(ctx, auth.Call{Method: gpb.GNMI_Get_FullMethodName, Target: "b", Err: err})
		return nil, err
	}
	_, _ = a.Unary()(t.Context(), &gpb.GetRequest{}, &grpc.UnaryServerInfo{FullMethod: gpb.GNMI_Get_FullMethodName}, handler)
	got := collect(t, a, nil, 2)
	if len(got[0].GetTaskIds()) != 1 || !slices.Equal(got[0].GetTaskIds(), got[1].GetTaskIds()) || got[1].GetComponentName() != "b" {
		t.Errorf("the records of the call: %v and %v; want one task, the refusal of b", got[0], got[1])
	}
}

// A Set is recorded with the values open lets through, and no other.
func TestAccountingOpenValues(t *testing.T) {
	open := func(_, path *gpb.Path) bool { return path.GetElem()[0].GetName() == "open" }
	a := NewAccounting(func(_, _ *gpb.Path) {}, open)
	val := func(s string) *gpb.TypedValue { return &gpb.TypedValue{Value: &gpb.TypedValue_StringVal{StringVal: s}} }
	set := &gpb.SetRequest{Update: []*gpb.Update{
		{Path: &gpb.Path{Elem: []*gpb.PathElem{{Name: "open"}}}, Val: val("shown")},
		{Path: &gpb.Path{Elem: []*gpb.PathElem{{Name: "closed"}}}, Val: val("secret")},
	}}
	_, _ = a.Unary()(t.Context(), set, &grpc.UnaryServerInfo{FullMethod: gpb.GNMI_Set_FullMethodName}, func(context.Context, any) (any, error) { return nil, nil })
	var got gpb.SetRequest
	if err := collect(t, a, nil, 1)[0].GetGrpcService().GetProtoVal().UnmarshalTo(&got); err != nil {
		t.Fatal(err)
	}
	if u := got.GetUpdate(); len(u) != 2 || u[0].GetVal().GetStringVal() != "shown" || u[1].GetVal() != nil {
		t.Errorf("the record of the Set: %v; want the open value alone", &got)
	}
}
