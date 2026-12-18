package gnmi

import (
	"context"

	data "github.com/uubk/gnxi-kit/v2/tree"
)

// Source holds the data of a model.
type Source interface {
	// Current returns the data, nil while none is loaded or it is
	// withdrawn, and a channel that is closed at every publish: also a
	// withdrawal or data read again unchanged.
	Current() (*data.Snapshot, <-chan struct{})
}

// Writer is a Source whose data can be changed.
type Writer interface {
	Source
	// Change reads the data, makes the device hold what edit returns for
	// it, and returns the data read back. An error carries a gRPC status;
	// one of edit passes unchanged.
	Change(ctx context.Context, edit func(*data.Node) (*data.Node, error)) (*data.Snapshot, error)
}
