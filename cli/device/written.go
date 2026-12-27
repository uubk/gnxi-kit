package device

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"reflect"
	"slices"

	"github.com/uubk/gnxi-kit/v2/cli/conf"
)

// Written keeps, of each secret a change stated, what the switch printed
// for it once the change held: a digest of the value stated and the text
// printed. With it a secret the switch prints in a form no value compares
// with, as IOS prints a key in type 6, is not typed again while it prints
// what it printed then, and one whose printed text changed beside the
// gateway shows in the state tree.
type Written interface {
	// Load returns what Save kept, an error that is fs.ErrNotExist when
	// nothing is kept.
	Load(ctx context.Context) ([]byte, error)
	Save(ctx context.Context, data []byte) error
}

// writtenSecret is one secret written: the digest of the value stated and
// the text the switch printed for it.
type writtenSecret struct {
	Digest  string `json:"digest"`
	Printed string `json:"printed"`
}

// writtenSecrets are the secrets written by their gNMI paths.
type writtenSecrets map[string]writtenSecret

func digest(value string) string {
	sum := sha256.Sum256([]byte(value))
	return hex.EncodeToString(sum[:])
}

// secretAt is a secret leaf of a tree: the block that holds it, its name
// there and its node.
type secretAt struct {
	block conf.Tree
	name  string
	node  *conf.Node
}

func (a secretAt) value() string {
	v, _ := a.block[a.name].(string)
	return v
}

// secretLeaves are the secret leaves t holds below root, by their gNMI
// paths.
func secretLeaves(root *conf.Node, t conf.Tree) map[string]secretAt {
	out := map[string]secretAt{}
	var walk func(n *conf.Node, t conf.Tree, path []conf.PathElem)
	walk = func(n *conf.Node, t conf.Tree, path []conf.PathElem) {
		for _, c := range n.Children {
			at := append(path[:len(path):len(path)], conf.PathElem{Name: c.Name})
			switch v := t[c.Name].(type) {
			case conf.Tree:
				walk(c, v, at)
			case []conf.Tree:
				for _, e := range v {
					keys := map[string]string{}
					for _, k := range c.Keys {
						keys[k] = fmt.Sprint(e[k])
					}
					walk(c, e, append(path[:len(path):len(path)], conf.PathElem{Name: c.Name, Keys: keys}))
				}
			case string:
				if c.Secret {
					out["/"+root.Name+conf.FormatPath(at)] = secretAt{block: t, name: c.Name, node: c}
				}
			}
		}
	}
	walk(root, t, nil)
	return out
}

// loadWritten reads what Options.Written keeps, once. A record that cannot
// be read is logged and taken as none. Called with the turn held.
func (s *Switch) loadWritten(ctx context.Context) {
	if s.opts.Written == nil || s.writtenRead {
		return
	}
	s.writtenRead = true
	raw, err := s.opts.Written.Load(ctx)
	if errors.Is(err, fs.ErrNotExist) {
		return
	}
	var kept writtenSecrets
	if err == nil {
		err = json.Unmarshal(raw, &kept)
	}
	if err != nil {
		s.LogOf(ctx).Warn("the secrets written cannot be read; each is typed again with the next change that states it", "error", err)
		return
	}
	s.mu.Lock()
	s.written = kept
	s.mu.Unlock()
}

// heldWritten is desired with each secret it states as the switch printed
// it after that value was written, where before still holds that text.
func (s *Switch) heldWritten(desired, before conf.Tree) conf.Tree {
	s.mu.Lock()
	written := s.written
	s.mu.Unlock()
	if len(written) == 0 {
		return desired
	}
	out := conf.Clone(desired)
	held := secretLeaves(s.root, before)
	// The secrets of one block may share a line, as a user of SNMP and its
	// two keys do; a line typed again types them all, so a block keeps its
	// secrets as printed only when it keeps each of them.
	keep := map[string]string{}
	typed := map[uintptr]bool{}
	leaves := secretLeaves(s.root, out)
	for path, at := range leaves {
		w, ok := written[path]
		v := at.value()
		switch {
		case ok && v != at.node.Mask && held[path].block != nil && held[path].value() == w.Printed && w.Digest == digest(v):
			keep[path] = w.Printed
		case v != at.node.Mask && (held[path].block == nil || held[path].value() != v):
			typed[reflect.ValueOf(at.block).Pointer()] = true
		}
	}
	for path, printed := range keep {
		if at := leaves[path]; !typed[reflect.ValueOf(at.block).Pointer()] {
			at.block[at.name] = printed
		}
	}
	return out
}

// keepWritten records what after, the configuration a change left, prints
// for each secret the change stated otherwise than before held it, and
// keeps the record of every other secret after holds: one a client left as
// it was, or stated as its mask, may print otherwise than when it was
// written, which changedSecrets tells. Called with the turn held.
func (s *Switch) keepWritten(ctx context.Context, before, stated, after conf.Tree) error {
	if s.opts.Written == nil {
		return nil
	}
	s.mu.Lock()
	old := s.written
	s.mu.Unlock()
	was, given := secretLeaves(s.root, before), secretLeaves(s.root, stated)
	next := writtenSecrets{}
	for path, at := range secretLeaves(s.root, after) {
		v := given[path].value()
		stating := given[path].block != nil && v != at.node.Mask
		switch w, had := old[path]; {
		case stating && (!had || v != was[path].value()):
			next[path] = writtenSecret{Digest: digest(v), Printed: at.value()}
		case had:
			next[path] = w
		}
	}
	if maps.Equal(next, old) {
		return nil
	}
	raw, err := json.Marshal(next)
	if err != nil {
		return err
	}
	if err := s.opts.Written.Save(ctx, raw); err != nil {
		return err
	}
	s.mu.Lock()
	s.written = next
	s.updateState()
	s.mu.Unlock()
	return nil
}

// changedSecrets are the gNMI paths of the secrets a Set that states them
// types again: those written whose text the switch prints differently now,
// or not at all, and those not written that it prints sealed. Called with
// mu held.
func (s *Switch) changedSecrets(tree conf.Tree) []string {
	held := secretLeaves(s.root, tree)
	var out []string
	for path, w := range s.written {
		if at, ok := held[path]; !ok || at.value() != w.Printed {
			out = append(out, path)
		}
	}
	for path, at := range held {
		if _, ok := s.written[path]; !ok && at.node.Sealed(at.value()) {
			out = append(out, path)
		}
	}
	slices.Sort(out)
	return out
}
