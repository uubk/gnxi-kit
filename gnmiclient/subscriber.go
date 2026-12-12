// Package gnmiclient maintains gNMI ON_CHANGE subscriptions.
package gnmiclient

import (
	"context"
	"log/slog"
	"sync"
	"time"

	gpb "github.com/openconfig/gnmi/proto/gnmi"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

const maxRetry = 30 * time.Second

// defaultRetry is the wait after a stream that ended, where Options give none.
const defaultRetry = time.Second

// stallAfter is how many heartbeats a stream may be silent for.
const stallAfter = 3

// Attributes of a gNMI log line.
const (
	attrCode  = "code"
	attrError = "error"
)

// errStalled ends a stream that brought nothing for stallAfter heartbeats.
var errStalled = status.Error(codes.DeadlineExceeded, "the stream brought no response for three heartbeats")

// Options are what a Subscriber subscribes with.
type Options struct {
	Target       string // gNMI prefix target
	Paths        []*gpb.Path
	Alternatives [][]*gpb.Path           // smaller selections to try on NotFound before sync
	Heartbeat    time.Duration           // asked of the server; a stream silent for three of them has stalled; 0 for none
	Retry        time.Duration           // wait after a stream that ended; 0 for 1 s
	Notify       func(*gpb.Notification) // called serially by Run
	Reset        func()                  // after every stream ends, including cancellation; nil for none
	Now          func() time.Time
	Log          *slog.Logger
}

// Status is how a subscription stands.
type Status struct {
	Synced     bool      // the stream that runs has sent sync_response
	LastUpdate time.Time // arrival of the last notification; zero for none yet
	Failures   uint64    // streams that ended or stalled
}

// Subscriber maintains one stream.
type Subscriber struct {
	client gpb.GNMIClient
	o      Options

	mu     sync.Mutex
	status Status
}

// New returns a subscriber on conn, which Run starts.
func New(conn grpc.ClientConnInterface, o Options) *Subscriber {
	if o.Retry <= 0 {
		o.Retry = defaultRetry
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	return &Subscriber{client: gpb.NewGNMIClient(conn), o: o}
}

// Status is how the subscription stands now.
func (s *Subscriber) Status() Status {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.status
}

// Run subscribes, and again whenever a stream ends, until ctx is done.
func (s *Subscriber) Run(ctx context.Context) {
	failures := 0 // in a row, without a sync between them
	for {
		synced, err := s.stream(ctx, s.o.Paths)
		for _, paths := range s.o.Alternatives {
			if synced || status.Code(err) != codes.NotFound || ctx.Err() != nil {
				break
			}
			s.o.Log.Debug("retrying with fewer gNMI paths", "paths", paths, attrError, err)
			synced, err = s.stream(ctx, paths)
		}
		s.mu.Lock()
		s.status.Synced = false
		if ctx.Err() == nil {
			s.status.Failures++
		}
		s.mu.Unlock()
		if ctx.Err() != nil {
			return
		}
		s.o.Log.Warn("the gNMI subscription ended", attrCode, status.Code(err).String(), attrError, err)
		if synced {
			failures = 0
		}
		failures++
		wait := s.o.Retry
		for i := 1; i < failures && wait < maxRetry; i++ {
			wait *= 2
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(min(wait, maxRetry)):
		}
	}
}

// request is the one request of a stream.
func (s *Subscriber) request(paths []*gpb.Path) *gpb.SubscribeRequest {
	list := &gpb.SubscriptionList{
		Prefix:   &gpb.Path{Target: s.o.Target},
		Mode:     gpb.SubscriptionList_STREAM,
		Encoding: gpb.Encoding_PROTO,
	}
	for _, path := range paths {
		list.Subscription = append(list.Subscription, &gpb.Subscription{
			Path:              path,
			Mode:              gpb.SubscriptionMode_ON_CHANGE,
			HeartbeatInterval: uint64(s.o.Heartbeat.Nanoseconds()),
		})
	}
	return &gpb.SubscribeRequest{Request: &gpb.SubscribeRequest_Subscribe{Subscribe: list}}
}

// stream runs one stream to its end, and tells whether it was synced.
func (s *Subscriber) stream(ctx context.Context, paths []*gpb.Path) (synced bool, err error) {
	if s.o.Reset != nil {
		defer s.o.Reset()
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	stream, err := s.client.Subscribe(ctx)
	if err != nil {
		return false, err
	}
	responses := make(chan *gpb.SubscribeResponse)
	failed := make(chan error, 1)
	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			resp, err := stream.Recv()
			if err != nil {
				failed <- err
				return
			}
			select {
			case responses <- resp:
			case <-ctx.Done():
				return
			}
		}
	}()
	// The cancel ends the stream, and with it the reader.
	defer func() {
		cancel()
		<-done
	}()
	// The error of a Send is that of the stream, which the reader gets.
	_ = stream.Send(s.request(paths))

	var stalled <-chan time.Time
	var timer *time.Timer
	if s.o.Heartbeat > 0 {
		timer = time.NewTimer(stallAfter * s.o.Heartbeat)
		defer timer.Stop()
		stalled = timer.C
	}
	for {
		select {
		case resp := <-responses:
			if timer != nil {
				timer.Reset(stallAfter * s.o.Heartbeat)
			}
			if s.take(resp) {
				synced = true
			}
		case err := <-failed:
			return synced, err
		case <-stalled:
			return synced, errStalled
		case <-ctx.Done():
			return synced, ctx.Err()
		}
	}
}

// take takes a response of the stream, and tells whether it is the sync.
func (s *Subscriber) take(resp *gpb.SubscribeResponse) bool {
	if resp.GetSyncResponse() {
		s.mu.Lock()
		s.status.Synced = true
		s.mu.Unlock()
		return true
	}
	n := resp.GetUpdate()
	if n == nil {
		return false
	}
	s.mu.Lock()
	s.status.LastUpdate = s.o.Now()
	s.mu.Unlock()
	if s.o.Notify != nil {
		s.o.Notify(n)
	}
	return false
}
