package gnmi

import (
	"encoding/json"
	"errors"
	"slices"
	"strings"

	gpb "github.com/openconfig/gnmi/proto/gnmi"
	"github.com/uubk/gnxi-kit/v2/schema"
	data "github.com/uubk/gnxi-kit/v2/tree"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func wildcard(e *gpb.PathElem) bool {
	name := e.GetName()
	if _, local, ok := strings.Cut(name, ":"); ok {
		name = local
	}
	if name == wildcardAny || name == wildcardOne {
		return true
	}
	for _, v := range e.GetKey() {
		if v == wildcardOne {
			return true
		}
	}
	return false
}

// A prefix shared by several concrete paths cannot go on the notification.
func (s *Server) readPrefix(prefix *gpb.Path) *gpb.Path {
	if !slices.ContainsFunc(prefix.GetElem(), wildcard) {
		if len(prefix.GetElem()) == 0 {
			return prefix
		}
		t, err := s.resolve(nil, prefix, codes.InvalidArgument)
		if err == nil && (t.path.Schema().Kind != schema.List || len(prefix.GetElem()[len(prefix.GetElem())-1].GetKey()) != 0) {
			return prefix
		}
	}
	return &gpb.Path{Origin: prefix.GetOrigin(), Target: prefix.GetTarget()}
}

func (s *Server) readTelemetry(prefix, path *gpb.Path, use models, config, state bool, enc gpb.Encoding) (*gpb.Notification, error) {
	sel, err := s.selectTelemetry(prefix, path, use, config, state)
	if err != nil {
		return nil, err
	}
	v, err := s.view(sel.scope)
	if err != nil {
		return nil, err
	}
	n := sel.notification(v, enc)
	if len(n.Update) == 0 && !sel.all && !sel.pattern {
		return nil, status.Error(codes.NotFound, "the path holds no data")
	}
	if n.Timestamp == 0 {
		n.Timestamp = s.clock.Now().UnixNano()
	}
	return n, nil
}

type selection struct {
	scope
	paths        map[*tree]data.Path
	cursors      map[*tree]data.Cursor
	base, reply  *gpb.Path
	all, pattern bool
}

func (s *Server) selectTelemetry(prefix, path *gpb.Path, use models, config, state bool) (*selection, error) {
	// Validate origins and deprecated fields before interpreting patterns.
	if len(prefix.GetElement())+len(path.GetElement()) != 0 { //nolint:staticcheck // reject the deprecated field
		return nil, status.Error(codes.InvalidArgument, "use elem instead of element")
	}
	root, err := s.resolve(&gpb.Path{Origin: prefix.GetOrigin()}, &gpb.Path{Origin: path.GetOrigin()}, codes.InvalidArgument)
	if err != nil {
		return nil, err
	}
	base := s.readPrefix(prefix)
	sel := &selection{base: base, paths: map[*tree]data.Path{}, cursors: map[*tree]data.Cursor{}}
	elems := slices.Concat(prefix.GetElem(), path.GetElem())
	sel.reply = &gpb.Path{Origin: path.GetOrigin(), Elem: elems[len(base.GetElem()):]}
	wild := slices.ContainsFunc(elems, wildcard)
	for len(elems) > 0 && elems[len(elems)-1].GetName() == wildcardAny && len(elems[len(elems)-1].GetKey()) == 0 {
		elems = elems[:len(elems)-1]
	}
	all := len(elems) == 0
	sel.all = all
	parts := make([]data.Elem, len(elems))
	for i, e := range elems {
		parts[i] = data.Elem{Name: e.GetName(), Keys: e.GetKey()}
	}
	var bad error
	found := false
	for _, tr := range s.trees {
		if !use.has(tr) || tr.state && !state || !tr.state && !config || root.origin != "" && root.origin != tr.Module {
			continue
		}
		var p data.Path
		var cur data.Cursor
		if !all {
			partial := wild
			if !partial {
				p, err = data.Resolve(tr.Root, parts)
				if errors.Is(err, data.ErrBadKeys) {
					partial = true
				} else if err != nil {
					continue
				}
			}
			if partial {
				cur, err = data.CompilePattern(tr.Root, parts)
				if err != nil {
					if !errors.Is(err, data.ErrNoNode) {
						bad = err
					}
					continue
				}
			}
		}
		found = true
		sel.add(tr, !all && !wildcard(&gpb.PathElem{Name: elems[0].GetName()}))
		if all {
			p = data.Top(tr.Root)
		}
		sel.paths[tr] = p
		if cur.Live() {
			sel.pattern = true
			sel.cursors[tr] = cur
		}
	}
	if !found && !all {
		if bad != nil {
			return nil, status.Error(codes.InvalidArgument, bad.Error())
		}
		var tops []string
		for _, tr := range s.trees {
			if (root.origin == "" || root.origin == tr.Module) && use.has(tr) {
				tops = append(tops, tr.Root.Name)
			}
		}
		return nil, status.Errorf(codes.NotFound, "no matching schema node; the data tree has the top nodes %s", strings.Join(tops, ", "))
	}
	return sel, nil
}

func (sel *selection) notification(v view, enc gpb.Encoding) *gpb.Notification {
	n := &gpb.Notification{Prefix: sel.base}
	members := map[string]json.RawMessage{}
	for _, tr := range sel.trees {
		snap := v.snapshot(tr)
		if snap == nil {
			continue
		}
		n.Timestamp = max(n.Timestamp, snap.Time.UnixNano())
		node := snap.Tree.WithoutSecrets()
		if node == nil {
			continue
		}
		emit := func(p *gpb.Path, v *data.Node) {
			if enc == gpb.Encoding_PROTO {
				n.Update = append(n.Update, ProtoUpdates(v, p)...)
			} else {
				n.Update = append(n.Update, &gpb.Update{Path: p, Val: typedValue(data.SortedJSON(v, enc == gpb.Encoding_JSON_IETF), enc)})
			}
		}
		switch {
		case sel.all:
			if tr.state && len(node.Children()) == 0 {
				continue
			}
			if enc == gpb.Encoding_PROTO {
				emit(relative(data.Top(tr.Root), sel.base, sel.reply.GetOrigin()), node)
			} else {
				name := tr.Root.Name
				if enc == gpb.Encoding_JSON_IETF {
					name = tr.Module + ":" + name
				}
				members[name] = data.SortedJSON(node, false)
			}
		case sel.pattern:
			if tr.state && len(node.Children()) == 0 {
				continue
			}
			sel.cursors[tr].Walk(node, data.Top(tr.Root), func(p data.Path, v *data.Node) { emit(relative(p, sel.base, sel.reply.GetOrigin()), v) })
		default:
			if v, ok := data.Lookup(node, sel.paths[tr]); ok {
				emit(sel.reply, v)
			}
		}
	}
	if len(members) > 0 {
		raw, _ := json.Marshal(members) // members hold rendered JSON
		n.Update = []*gpb.Update{{Path: &gpb.Path{Origin: sel.reply.GetOrigin()}, Val: typedValue(raw, enc)}}
	}
	return n
}
