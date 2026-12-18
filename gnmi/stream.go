package gnmi

import (
	"bytes"
	"context"
	"errors"
	"io"
	"slices"
	"time"

	gpb "github.com/openconfig/gnmi/proto/gnmi"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	data "github.com/uubk/gnxi-kit/v2/tree"
)

type streamGroup struct {
	subs []*subscription
	v    view
}

// A PROTO notification has one measurement time. Split even root and
// wildcard subscriptions so each model also has its own sample history.
func modelGroups(subs []*subscription, v view) []streamGroup {
	groups := make([]streamGroup, len(v.trees))
	for i, tr := range v.trees {
		g := &groups[i]
		g.v.add(tr, !v.optional[i])
		g.v.snaps = v.snaps[i : i+1]
		for _, sub := range subs {
			if slices.Contains(sub.sel.trees, tr) {
				part := *sub
				sel := *sub.sel
				sel.scope = g.v.scope
				part.sel = &sel
				g.subs = append(g.subs, &part)
			}
		}
	}
	return groups
}

// stream serves a STREAM subscription until the client leaves.
func (s *Server) stream(stream gpb.GNMI_SubscribeServer, list *gpb.SubscriptionList, subs []*subscription, initial view) error {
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
	trees := initial.trees
	published := make(chan int, len(trees))
	for i, tr := range trees {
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

	groups := []streamGroup{{subs, initial}}
	if list.GetEncoding() == gpb.Encoding_PROTO {
		// At cold start wait for one poll, not every slow model. Do not
		// report sync for an adapter that has no measurements yet.
		for !list.GetUpdatesOnly() && !slices.ContainsFunc(initial.snaps, func(snap *data.Snapshot) bool { return snap != nil }) {
			select {
			case <-ctx.Done():
				return nil
			case err := <-received:
				return err
			case <-published:
				initial = s.held(initial.scope)
			}
		}
		groups = modelGroups(subs, initial)
	}
	if !list.GetUpdatesOnly() {
		for _, group := range groups {
			if err := s.sendAll(stream, list, group.subs, group.v); err != nil {
				return err
			}
		}
	}
	if err := sendSync(stream); err != nil {
		return err
	}

	for {
		var timer <-chan time.Time
		if due, ok := nextDue(groups); ok {
			timer = s.clock.After(max(due.Sub(s.clock.Now()), 0))
		}
		select {
		case <-ctx.Done():
			return nil
		case err := <-received:
			return err
		case i := <-published:
			group := groups[0]
			if len(groups) > 1 {
				group = groups[i]
			}
			subs, v := group.subs, group.v
			if subs[0].sel != nil {
				if err := s.telemetryChanges(stream, subs, v, list.GetEncoding()); err != nil {
					return err
				}
				continue
			}
			old, snap := s.change(v, i)
			if snap == nil {
				continue
			}
			if err := sendChanges(stream, list, subs, v.trees[i], old, snap); err != nil {
				return err
			}
		case <-timer:
			for _, group := range groups {
				if err := s.sendDue(stream, list, group.subs, group.v.scope); err != nil {
					return err
				}
			}
		}
	}
}

// A withdrawal removes operational data. Loss of access to configuration
// does not mean the device deleted its configuration.
func (s *Server) change(v view, i int) (*data.Node, *data.Snapshot) {
	tr, prev := v.trees[i], v.snaps[i]
	snap, _ := tr.Source.Current()
	if snap == prev || (snap == nil && !tr.state) {
		return nil, nil
	}
	v.snaps[i] = snap
	if prev == nil {
		return data.Empty(tr.Root), snap
	}
	if snap == nil {
		snap = &data.Snapshot{Tree: data.Empty(tr.Root), Time: s.clock.Now()}
	}
	return prev.Tree, snap
}

// nextDue returns the earliest time a sample or heartbeat is due.
func nextDue(groups []streamGroup) (time.Time, bool) {
	var due time.Time
	for _, group := range groups {
		for _, sub := range group.subs {
			for _, t := range []time.Time{sub.nextSample, sub.nextHeartbeat} {
				if !t.IsZero() && (due.IsZero() || t.Before(due)) {
					due = t
				}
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
// sources hold now.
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
				if !tr.state && !sub.sel.optional[i] && v.snapshot(tr) == nil {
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
	if len(n.Delete)+len(n.Update) == 0 {
		return nil
	}
	if len(n.Delete) > 0 && (list.GetEncoding() != gpb.Encoding_PROTO || v.snaps[0] == nil) {
		n.Timestamp = now.UnixNano()
	}
	return send(stream, n)
}

// withdrawn reports whether a required configuration is unavailable.
func (sub *subscription) withdrawn(v view) bool {
	for i, tr := range v.trees {
		if !tr.state && v.snaps[i] == nil && sub.covers(tr) {
			return true
		}
	}
	return false
}
