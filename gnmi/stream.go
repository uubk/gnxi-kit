package gnmi

import (
	"bytes"
	"context"
	"errors"
	"io"
	"time"

	gpb "github.com/openconfig/gnmi/proto/gnmi"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	data "github.com/uubk/gnxi-kit/tree"
)

// stream serves a STREAM subscription until the client leaves. v is the
// view the client has: without data for a tree it was not sent yet.
func (s *Server) stream(stream gpb.GNMI_SubscribeServer, list *gpb.SubscriptionList, subs []*subscription, v view) error {
	ctx, cancel := context.WithCancel(stream.Context())
	defer cancel()

	// A further request is an error; a client that closes its side stays
	// subscribed.
	received := make(chan error, 1)
	go func() {
		_, err := stream.Recv()
		switch {
		case errors.Is(err, io.EOF):
		case err != nil:
			received <- err
		default:
			received <- status.Error(codes.InvalidArgument, "a STREAM subscription takes no request after its subscription list")
		}
	}()

	// One watcher per tree tells of its publishes.
	published := make(chan int, len(v.trees))
	for i, tr := range v.trees {
		go func() {
			for {
				_, changed := tr.Source.Current()
				// Re-read after registering for the next publish: data may have
				// changed since the initial view, before this watcher started.
				select {
				case published <- i:
				case <-ctx.Done():
					return
				}
				select {
				case <-changed:
				case <-ctx.Done():
					return
				}
			}
		}()
	}

	for {
		var timer <-chan time.Time
		if due, ok := nextDue(subs); ok {
			timer = s.clock.After(max(due.Sub(s.clock.Now()), 0))
		}
		select {
		case <-ctx.Done():
			return nil
		case err := <-received:
			return err
		case i := <-published:
			if subs[0].sel != nil {
				if err := s.telemetryChanges(stream, subs, v, list.GetEncoding()); err != nil {
					return err
				}
				continue
			}
			snap, _ := v.trees[i].Source.Current()
			if snap == nil || snap == v.snaps[i] {
				// Withdrawn: the client keeps what it has until data is back.
				continue
			}
			old := data.Empty(v.trees[i].Root)
			if v.snaps[i] != nil {
				old = v.snaps[i].Tree
			}
			v.snaps[i] = snap
			if err := sendChanges(stream, list, subs, v.trees[i], old, snap); err != nil {
				return err
			}
		case <-timer:
			if err := s.sendDue(stream, list, subs, v.scope); err != nil {
				return err
			}
		}
	}
}

// nextDue returns the earliest time a sample or heartbeat is due.
func nextDue(subs []*subscription) (time.Time, bool) {
	var due time.Time
	for _, sub := range subs {
		for _, t := range []time.Time{sub.nextSample, sub.nextHeartbeat} {
			if !t.IsZero() && (due.IsZero() || t.Before(due)) {
				due = t
			}
		}
	}
	return due, !due.IsZero()
}

// sendChanges sends what changed in the tree tr between old and new below
// the paths subscribed on change, as one notification.
func sendChanges(stream gpb.GNMI_SubscribeServer, list *gpb.SubscriptionList, subs []*subscription, tr *tree, old *data.Node, new *data.Snapshot) error {
	n := &gpb.Notification{Prefix: list.GetPrefix(), Timestamp: new.Time.UnixNano()}
	old, next := old.WithoutSecrets(), new.Tree.WithoutSecrets()
	for _, sub := range subs {
		if sub.sample {
			continue
		}
		if !sub.covers(tr) {
			continue
		}
		p := sub.t.path
		if sub.t.root() {
			// The root covers the tree from its top container.
			p = data.Top(tr.Root)
		}
		updates, deletes := data.Leaves(old, next, p)
		origin := sub.path.GetOrigin()
		ietf := list.GetEncoding() == gpb.Encoding_JSON_IETF
		for _, u := range updates {
			n.Update = append(n.Update, &gpb.Update{Path: relative(u.Path, list.GetPrefix(), origin), Val: typedValue(data.JSON(u.Node, ietf), list.GetEncoding())})
		}
		for _, d := range deletes {
			n.Delete = append(n.Delete, relative(d, list.GetPrefix(), origin))
		}
	}
	if len(n.Update) == 0 && len(n.Delete) == 0 {
		return nil
	}
	return send(stream, n)
}

// sendDue sends the samples and heartbeats that are due, from the data the
// sources hold now. A subscription whose model has no data sends nothing;
// the others are not held back by it.
func (s *Server) sendDue(stream gpb.GNMI_SubscribeServer, list *gpb.SubscriptionList, subs []*subscription, sc scope) error {
	now := s.clock.Now()
	v := s.held(sc)
	n := &gpb.Notification{Prefix: list.GetPrefix(), Timestamp: v.time()}
	for _, sub := range subs {
		heartbeat := !sub.nextHeartbeat.IsZero() && !now.Before(sub.nextHeartbeat)
		sampled := !sub.nextSample.IsZero() && !now.Before(sub.nextSample)
		if heartbeat {
			sub.nextHeartbeat = now.Add(sub.heartbeat)
		}
		if sampled {
			sub.nextSample = now.Add(sub.every)
		}
		if !heartbeat && !sampled {
			continue
		}
		if sub.sel != nil {
			missing := false
			for i, tr := range sub.sel.trees {
				if !sub.sel.optional[i] && v.snapshot(tr) == nil {
					missing = true
					break
				}
			}
			if missing {
				continue
			}
			part := sub.sel.notification(v, list.GetEncoding())
			n.Prefix = part.Prefix
			if sub.sample {
				sub.samples(n, part.Update, now)
			} else {
				n.Update = append(n.Update, part.Update...)
			}
			continue
		}
		if sub.withdrawn(v) {
			continue
		}
		u := sub.whole(v, list.GetEncoding())
		if !sub.sample {
			if u != nil {
				n.Update = append(n.Update, u)
			}
			continue
		}
		raw := rawJSON(u, list.GetEncoding())
		switch {
		case u == nil && sub.last != nil:
			n.Delete = append(n.Delete, sub.path)
		case u == nil:
		case sub.suppress && !heartbeat && bytes.Equal(raw, sub.last):
		default:
			n.Update = append(n.Update, u)
		}
		sub.last = raw
	}
	if len(n.Update) == 0 && len(n.Delete) == 0 {
		return nil
	}
	return send(stream, n)
}

// withdrawn reports whether the view lacks data the subscription needs: of
// the model its path lies in, or for the root of the configuration.
func (sub *subscription) withdrawn(v view) bool {
	for i, tr := range v.trees {
		if v.snaps[i] == nil && sub.covers(tr) && !(sub.t.root() && tr.state) {
			return true
		}
	}
	return false
}
