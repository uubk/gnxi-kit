package gnmi

import (
	"errors"
	"slices"
	"strings"

	gpb "github.com/openconfig/gnmi/proto/gnmi"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	data "github.com/uubk/gnxi-kit/v2/tree"
)

const (
	wildcardOne = "*"
	wildcardAny = "..."
)

// target is what a path of a request names.
type target struct {
	// tree is the model the path lies in; nil for the root, which is the
	// data of every model the origin allows.
	tree *tree
	path data.Path
	// origin is the module the request names as origin, "" for none.
	origin string
}

func (t target) root() bool { return t.tree == nil }

// ResolveWrite checks a native writer's path. At the data root it returns
// the requested origin and a zero Path; otherwise the module and its path.
func (s *Server) ResolveWrite(prefix, path *gpb.Path) (string, data.Path, error) {
	t, err := s.resolve(prefix, path, codes.InvalidArgument)
	if err != nil || t.root() {
		return t.origin, t.path, err
	}
	return t.tree.Module, t.path, nil
}

// resolveIn is resolve for a request narrowed to the models use: a path in
// another model is NotFound.
func (s *Server) resolveIn(use models, prefix, path *gpb.Path) (target, error) {
	t, err := s.resolve(prefix, path, codes.Unimplemented)
	if err == nil && !t.root() && !use.has(t.tree) {
		return t, status.Errorf(codes.NotFound, "the path lies in %s, which use_models does not name", t.tree.Module)
	}
	return t, err
}

// resolve checks the path of a request, the prefix followed by the path.
// wildcard is the code a wildcard gets.
func (s *Server) resolve(prefix, path *gpb.Path, wildcard codes.Code) (target, error) {
	var t target
	t.origin = prefix.GetOrigin()
	if o := path.GetOrigin(); o != "" {
		if t.origin != "" && t.origin != o {
			return t, status.Errorf(codes.InvalidArgument, "origin %s in the prefix and %s in the path", t.origin, o)
		}
		t.origin = o
	}
	if t.origin != "" && s.model(t.origin) == nil {
		return t, status.Errorf(codes.InvalidArgument, "unknown origin %s", t.origin)
	}
	if len(prefix.GetElement()) > 0 || len(path.GetElement()) > 0 { //nolint:staticcheck // the deprecated field is refused
		return t, status.Error(codes.InvalidArgument, "the deprecated path field element is not supported, use elem")
	}
	var elems []data.Elem
	for _, e := range slices.Concat(prefix.GetElem(), path.GetElem()) {
		name := e.GetName()
		if _, local, ok := strings.Cut(name, ":"); ok {
			name = local
		}
		if name == wildcardOne || name == wildcardAny {
			return t, status.Error(wildcard, "wildcards in paths are not supported")
		}
		for _, v := range e.GetKey() {
			if v == wildcardOne {
				return t, status.Error(wildcard, "wildcards in paths are not supported")
			}
		}
		elems = append(elems, data.Elem{Name: e.GetName(), Keys: e.GetKey()})
	}
	if len(elems) == 0 {
		return t, nil
	}
	module, top, qualified := strings.Cut(elems[0].Name, ":")
	if !qualified {
		module, top = "", elems[0].Name
	}
	for _, tr := range s.trees {
		if tr.Root.Name != top || module != "" && module != tr.Module || t.origin != "" && t.origin != tr.Module {
			continue
		}
		p, err := data.Resolve(tr.Root, elems)
		switch {
		case errors.Is(err, data.ErrBadKeys):
			return t, status.Error(codes.InvalidArgument, err.Error())
		case err != nil:
			return t, status.Error(codes.NotFound, err.Error())
		}
		t.tree, t.path = tr, p
		return t, nil
	}
	return t, status.Errorf(codes.NotFound, "no such node: %s", elems[0].Name)
}

// model returns the tree of the module with the name, nil when there is none.
func (s *Server) model(name string) *tree {
	for _, t := range s.trees {
		if t.Module == name {
			return t
		}
	}
	return nil
}

// covers reports whether the target reads the tree, in a request narrowed
// to the models use.
func (t target) covers(tr *tree, use models) bool {
	if !t.root() {
		return t.tree == tr
	}
	return use.has(tr) && (t.origin == "" || t.origin == tr.Module)
}
