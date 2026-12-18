package gnsi

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	gpb "github.com/openconfig/gnmi/proto/gnmi"
	acpb "github.com/openconfig/gnsi/acctz"
	"github.com/uubk/gnxi-kit/v2/auth"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"
)

func TestSetAccountingRecordsOnlyPaths(t *testing.T) {
	p := &gpb.Path{Elem: []*gpb.PathElem{{Name: "passphrase"}}}
	u := &gpb.Update{Path: p, Val: &gpb.TypedValue{Value: &gpb.TypedValue_StringVal{StringVal: "secret"}}}
	updates := []*gpb.Update{u}
	req := &gpb.SetRequest{Prefix: &gpb.Path{Target: "controller"}, Delete: []*gpb.Path{p}, Update: updates, Replace: updates, UnionReplace: updates}
	safe := []*gpb.Update{{Path: p}}
	want := &gpb.SetRequest{Prefix: req.Prefix, Delete: req.Delete, Update: safe, Replace: safe, UnionReplace: safe}
	for _, decision := range []error{nil, errors.New("refused")} {
		r := record(t.Context(), auth.Call{Method: gpb.GNMI_Set_FullMethodName, Request: req, Err: decision}, time.Now())
		var got gpb.SetRequest
		if err := r.GetGrpcService().GetProtoVal().UnmarshalTo(&got); err != nil || !proto.Equal(&got, want) || u.GetVal() == nil {
			t.Fatalf("expected paths only without modifying the request (decode error %v)", err)
		}
	}
}

var errEnough = errors.New("enough")

// received subscribes from t and returns the first n records, as the
// seconds of their times, and which of them say that history was lost.
func received(a *Accounting, t time.Time, n int) (secs []int64, lost []bool) {
	_ = a.subscribe(context.Background(), timestamppb.New(t), func(r *acpb.RecordResponse) error {
		secs = append(secs, r.GetTimestamp().GetSeconds())
		lost = append(lost, r.GetHistoryIstruncated())
		if len(secs) == n {
			return errEnough
		}
		return nil
	})
	return secs, lost
}

func at(sec int64) *acpb.RecordResponse {
	return &acpb.RecordResponse{Timestamp: timestamppb.New(time.Unix(sec, 0))}
}

// A history of 3 records that has lost the one of second 11.
func TestHistory(t *testing.T) {
	a := newAccounting(func() time.Time { return time.Unix(10, 0) }, 3)
	for sec := int64(11); sec <= 14; sec++ {
		a.add(at(sec), false)
	}
	for _, c := range []struct {
		name string
		from time.Time
		n    int
		secs []int64
		lost []bool
	}{
		{"everything", time.Time{}, 3, []int64{12, 13, 14}, []bool{false, false, false}},
		{"after the lost record", time.Unix(11, 0), 3, []int64{12, 13, 14}, []bool{false, false, false}},
		{"before the lost record", time.Unix(10, 500), 2, []int64{12, 13}, []bool{true, false}},
		{"before the start", time.Unix(9, 0), 1, []int64{12}, []bool{true}},
		{"the latest", time.Unix(13, 0), 1, []int64{14}, []bool{false}},
	} {
		secs, lost := received(a, c.from, c.n)
		if !slices.Equal(secs, c.secs) || !slices.Equal(lost, c.lost) {
			t.Errorf("%s: %v %v, want %v %v", c.name, secs, lost, c.secs, c.lost)
		}
	}
}

// A subscriber that falls behind the history is told so once.
func TestHistoryBehind(t *testing.T) {
	a := newAccounting(time.Now, 2)
	a.add(at(1), false)
	var secs []int64
	var lost []bool
	_ = a.subscribe(context.Background(), nil, func(r *acpb.RecordResponse) error {
		secs, lost = append(secs, r.GetTimestamp().GetSeconds()), append(lost, r.GetHistoryIstruncated())
		switch len(secs) {
		case 1:
			for sec := int64(2); sec <= 4; sec++ {
				a.add(at(sec), false)
			}
		case 3:
			return errEnough
		}
		return nil
	})
	if !slices.Equal(secs, []int64{1, 3, 4}) || !slices.Equal(lost, []bool{false, true, false}) {
		t.Errorf("%v %v", secs, lost)
	}
}
