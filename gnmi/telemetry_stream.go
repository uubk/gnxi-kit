package gnmi

import (
	"slices"
	"time"

	gpb "github.com/openconfig/gnmi/proto/gnmi"
	data "github.com/uubk/gnxi-kit/tree"
	"google.golang.org/protobuf/proto"
)

type sentValue struct {
	update *gpb.Update
	at     time.Time
}

func (sub *subscription) samples(n *gpb.Notification, ups []*gpb.Update, now time.Time) {
	last := sub.sent
	sub.sent = make(map[string]sentValue, len(ups))
	for _, u := range ups {
		b, _ := proto.MarshalOptions{Deterministic: true}.Marshal(u.Path)
		key := string(b)
		previous, sent := last[key]
		delete(last, key)
		if sent && sub.suppress && proto.Equal(u.Val, previous.update.Val) && (sub.heartbeat == 0 || now.Sub(previous.at) < sub.heartbeat) {
			sub.sent[key] = previous
			continue
		}
		n.Update = append(n.Update, u)
		sub.sent[key] = sentValue{u, now}
	}
	var gone []string
	for key := range last {
		gone = append(gone, key)
	}
	slices.Sort(gone)
	for _, key := range gone {
		n.Delete = append(n.Delete, last[key].update.Path)
	}
}

func (sel *selection) coversPath(tr *tree, p data.Path) bool {
	if c := sel.cursors[tr]; c.Live() {
		return c.Along(p).Matched()
	}
	q, ok := sel.paths[tr]
	return ok && q.Covers(p)
}

func (sel *selection) below(tr *tree, old *data.Node, p data.Path, visit func(data.Path)) {
	if c := sel.cursors[tr]; c.Live() {
		n, ok := data.Lookup(old, p)
		if ok {
			c.Along(p).Walk(n, p, func(q data.Path, _ *data.Node) { visit(q) })
		}
		return
	}
	if q, ok := sel.paths[tr]; ok && p.Covers(q) {
		if _, ok := data.Lookup(old, q); ok {
			visit(q)
		}
	}
}

// telemetryChanges compares all published models on one wakeup: a backend
// can publish its configuration and derived state in one transaction.
func (s *Server) telemetryChanges(stream gpb.GNMI_SubscribeServer, subs []*subscription, v view, enc gpb.Encoding) error {
	n := &gpb.Notification{Prefix: subs[0].sel.base}
	for i, tr := range v.trees {
		snap, _ := tr.Source.Current()
		if snap == nil || snap == v.snaps[i] {
			continue
		}
		old := data.Empty(tr.Root)
		if prev := v.snaps[i]; prev != nil {
			old = prev.Tree.WithoutSecrets()
		}
		v.snaps[i] = snap
		n.Timestamp = max(n.Timestamp, snap.Time.UnixNano())
		updates, deletes := data.InstanceLeaves(old, snap.Tree.WithoutSecrets(), data.Top(tr.Root))
		for _, u := range updates {
			for _, sub := range subs {
				if sub.sample || !sub.sel.coversPath(tr, u.Path) {
					continue
				}
				p := relative(u.Path, n.Prefix, sub.path.GetOrigin())
				if enc == gpb.Encoding_PROTO {
					n.Update = append(n.Update, ProtoUpdates(u.Node, p)...)
				} else {
					n.Update = append(n.Update, &gpb.Update{Path: p, Val: typedValue(data.SortedJSON(u.Node, enc == gpb.Encoding_JSON_IETF), enc)})
				}
				break
			}
		}
		for _, d := range deletes {
			covered := false
			for _, sub := range subs {
				if !sub.sample && sub.sel.coversPath(tr, d) {
					n.Delete = append(n.Delete, relative(d, n.Prefix, sub.path.GetOrigin()))
					covered = true
					break
				}
			}
			if covered {
				continue
			}
			for _, sub := range subs {
				if !sub.sample {
					sub.sel.below(tr, old, d, func(p data.Path) { n.Delete = append(n.Delete, relative(p, n.Prefix, sub.path.GetOrigin())) })
				}
			}
		}
	}
	if len(n.Update)+len(n.Delete) == 0 {
		return nil
	}
	return send(stream, n)
}
