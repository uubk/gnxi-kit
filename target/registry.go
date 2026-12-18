// Package target resolves RPC selectors to live backend services.
package target

import (
	"context"
	"fmt"
	"slices"
	"sync"

	"github.com/uubk/gnxi-kit/v2/auth"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

type entry[T any] struct {
	value  T
	life   context.Context
	cancel context.CancelCauseFunc
}
type Registry[T any] struct {
	defaultName string
	authorize   func(context.Context, string) error
	mu          sync.RWMutex
	entries     map[string]entry[T]
	names       []string
}

// New uses the named default for calls without a selector. Pass gate.Target
// to authorize the resolved name before looking up the service.
func New[T any](defaultName string, authorize func(context.Context, string) error) *Registry[T] {
	if defaultName == "" {
		panic("target: the default needs a name")
	}
	return &Registry[T]{defaultName: defaultName, authorize: authorize, entries: make(map[string]entry[T])}
}

// Put starts a new lifetime, ending the previous one even for the same name.
func (r *Registry[T]) Put(name string, value T) {
	if name == "" {
		panic("target: empty name")
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.put(name, value, removed(name))
}

func removed(name string) error { return status.Errorf(codes.Unavailable, "target %q removed", name) }

func (r *Registry[T]) put(name string, value T, why error) {
	if old, ok := r.entries[name]; ok {
		old.cancel(why)
	} else {
		r.names = append(r.names, name)
	}
	if r.entries == nil {
		r.entries = make(map[string]entry[T])
	}
	life, cancel := context.WithCancelCause(context.Background())
	r.entries[name] = entry[T]{value, life, cancel}
}

// Add and Replace require a new and an existing name respectively. The
// zero registry can be used with explicit names via Lookup.
func (r *Registry[T]) Add(name string, value T) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if name == "" {
		return fmt.Errorf("a target needs a name")
	}
	if _, ok := r.entries[name]; ok {
		return fmt.Errorf("the target %q is named twice", name)
	}
	r.put(name, value, nil)
	return nil
}
func (r *Registry[T]) Replace(name string, value T, why error) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, ok := r.entries[name]; !ok {
		return fmt.Errorf("the gateway serves no target %q", name)
	}
	r.put(name, value, why)
	return nil
}
func (r *Registry[T]) Remove(name string) { r.Retire(name, removed(name)) }
func (r *Registry[T]) Retire(name string, why error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if e, ok := r.entries[name]; ok {
		e.cancel(why)
		delete(r.entries, name)
		r.names = slices.Delete(r.names, slices.Index(r.names, name), slices.Index(r.names, name)+1)
	}
}

// Names and Values return snapshots in insertion order.
func (r *Registry[T]) Names() []string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return slices.Clone(r.names)
}
func (r *Registry[T]) Values() []T {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]T, 0, len(r.names))
	for _, name := range r.names {
		out = append(out, r.entries[name].value)
	}
	return out
}

func (r *Registry[T]) Resolve(ctx context.Context, prefix string) (T, context.Context, error) {
	return Resolve(ctx, prefix, r.defaultName, r.authorize, r.Lookup)
}

// Resolve selects and authorizes a target before lookup. Gateways with an
// atomic fleet snapshot may supply its lookup instead of a Registry.
func Resolve[T any](ctx context.Context, prefix, defaultName string, authorize func(context.Context, string) error, lookup func(string) (T, context.Context, error)) (T, context.Context, error) {
	var zero T
	header, err := auth.MetadataTarget(ctx)
	if err != nil {
		return zero, nil, err
	}
	if prefix != "" && header != "" && prefix != header {
		return zero, nil, status.Error(codes.InvalidArgument, "prefix and metadata name different targets")
	}
	name := prefix
	if name == "" {
		name = header
	}
	if name == "" {
		name = defaultName
	}
	if authorize != nil {
		if err := authorize(ctx, name); err != nil {
			return zero, nil, err
		}
	}
	return lookup(name)
}

// Lookup returns an already authorized target without interpreting selectors.
func (r *Registry[T]) Lookup(name string) (T, context.Context, error) {
	var zero T
	r.mu.RLock()
	defer r.mu.RUnlock()
	e, ok := r.entries[name]
	if !ok {
		return zero, nil, status.Errorf(codes.NotFound, "unknown target %q", name)
	}
	return e.value, e.life, nil
}
