// Package rpcscope ties a dispatched operation to the selected target instance.
package rpcscope

import (
	"context"

	"google.golang.org/grpc"
)

func Context(ctx, life context.Context) (context.Context, func()) {
	ctx, cancel := context.WithCancelCause(ctx)
	stop := context.AfterFunc(life, func() { cancel(context.Cause(life)) })
	if err := context.Cause(life); err != nil {
		cancel(err)
	}
	return ctx, func() { stop(); cancel(nil) }
}

type Bidi[Req, Resp any] struct {
	grpc.BidiStreamingServer[Req, Resp]
	Ctx context.Context
}

func (b Bidi[Req, Resp]) Context() context.Context { return b.Ctx }

// Recv ends with the target. gRPC releases the transport receive when its handler returns.
func (b Bidi[Req, Resp]) Recv() (*Req, error) {
	type result struct {
		req *Req
		err error
	}
	ch := make(chan result, 1)
	go func() { r, e := b.BidiStreamingServer.Recv(); ch <- result{r, e} }()
	select {
	case <-b.Ctx.Done():
		return nil, context.Cause(b.Ctx)
	case r := <-ch:
		return r.req, r.err
	}
}

type Out[Resp any] struct {
	grpc.ServerStreamingServer[Resp]
	Ctx context.Context
}

func (s Out[Resp]) Context() context.Context { return s.Ctx }
