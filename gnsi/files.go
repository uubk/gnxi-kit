package gnsi

import (
	"context"

	"github.com/uubk/gnxi-kit/v2/store"
)

// files keeps what the services are given in a store, one JSON value each.
type files struct{ s store.Store }

// load reads the value of the name into v, and tells whether it exists.
func (f files) load(ctx context.Context, name string, v any) (bool, error) {
	return store.LoadJSON(ctx, f.s, name, v)
}

// save keeps v as the value of the name. A caller that goes away after a
// finalize does not cut it short.
func (f files) save(ctx context.Context, name string, v any) error {
	return store.SaveJSON(context.WithoutCancel(ctx), f.s, name, v)
}
