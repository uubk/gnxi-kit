package gnoi

import (
	"context"

	sp "github.com/openconfig/gnoi/system"
)

func (s *Server) SetPackage(stream sp.System_SetPackageServer) error {
	_, err := route(stream.Context(), s, func(ctx context.Context, b Backend) (struct{}, error) {
		return struct{}{}, b.System.SetPackage(packageStream{stream, ctx})
	})
	return err
}

type packageStream struct {
	sp.System_SetPackageServer
	ctx context.Context
}

func (s packageStream) Context() context.Context { return s.ctx }

func (s packageStream) Recv() (*sp.SetPackageRequest, error) {
	type result struct {
		req *sp.SetPackageRequest
		err error
	}
	ch := make(chan result, 1)
	go func() { req, err := s.System_SetPackageServer.Recv(); ch <- result{req, err} }()
	select {
	case <-s.ctx.Done():
		return nil, context.Cause(s.ctx)
	case r := <-ch:
		return r.req, r.err
	}
}
