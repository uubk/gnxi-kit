package gnmi

import (
	"log/slog"
	"sync"

	"github.com/uubk/gnxi-kit/v2/cli/conf"
	"github.com/uubk/gnxi-kit/v2/schema"
	data "github.com/uubk/gnxi-kit/v2/tree"
)

// wireSource binds one immutable shown snapshot per native publication.
type wireSource struct {
	tr   *tree
	log  *slog.Logger
	mu   sync.Mutex
	read *Snapshot
	wire *data.Snapshot
}

func (w *wireSource) Current() (*data.Snapshot, <-chan struct{}) {
	w.mu.Lock()
	defer w.mu.Unlock()
	snap, ch := w.tr.Source.Current()
	if snap == nil {
		return nil, ch
	}
	if w.read != snap {
		w.read = snap
		shown := snap.Tree
		if w.tr.Root != nil {
			shown = conf.Shown(w.tr.Root, shown)
		}
		n, err := data.FromNative[conf.Tree](w.tr.schema, shown)
		if err != nil {
			w.log.Error("invalid source snapshot", "module", w.tr.Module.Name, "error", err)
			w.wire = nil
		} else {
			w.wire = &data.Snapshot{Tree: n, Time: snap.Time}
		}
	}
	return w.wire, ch
}

// Schema projects the grammar onto the wire schema. CLI syntax stays
// in conf; paths use its canonicalization for keys such as port numbers.
func (m Model) Schema() *schema.Node {
	var bind func(*conf.Node) *schema.Node
	bind = func(n *conf.Node) *schema.Node {
		s := &schema.Node{Name: n.Name, Module: m.Module.Name, Help: n.Doc, Keys: n.Keys}
		switch n.Kind {
		case conf.KContainer:
			s.Kind = schema.Container
			s.NonPresence = n.Cmd == ""
		case conf.KList:
			s.Kind = schema.List
		case conf.KBool:
			s.Kind, s.Type.Base = schema.Leaf, schema.Boolean
		case conf.KFlag:
			s.Kind = schema.Flag
		case conf.KLeaf, conf.KLeafList:
			s.Kind = schema.Leaf
			if n.Kind == conf.KLeafList {
				s.Kind = schema.LeafList
			}
			s.Normalize = n.Type.Canonical
			switch n.Type.Scalar() {
			case conf.ScalarDecimal:
				s.Type.Base = schema.Decimal
			case conf.ScalarUint:
				s.Type.Base = schema.Uint64
				if n.Type.Numeric {
					s.Type.Base = schema.Uint32
				}
			}
		}
		for _, c := range n.Children {
			s.Children = append(s.Children, bind(c))
		}
		return s
	}
	return bind(m.Root)
}
