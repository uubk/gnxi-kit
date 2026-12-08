// Package rpcguard contains gRPC panic recovery interceptors.
package rpcguard

import (
	"context"
	"log/slog"
	"runtime/debug"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// Recovery turns a panic in a handler into an Internal error, so that a bug
// one request runs into leaves the other targets and streams serving.
type Recovery struct{ Log *slog.Logger }

func (r Recovery) Unary(ctx context.Context, req any, info *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (_ any, err error) {
	defer r.catch(info.FullMethod, &err)
	return handler(ctx, req)
}

func (r Recovery) Stream(srv any, ss grpc.ServerStream, info *grpc.StreamServerInfo, handler grpc.StreamHandler) (err error) {
	defer r.catch(info.FullMethod, &err)
	return handler(srv, ss)
}

func (r Recovery) catch(method string, err *error) {
	if v := recover(); v != nil {
		r.Log.Error("panic in a call", "method", method, "panic", v, "stack", string(debug.Stack()))
		*err = status.Error(codes.Internal, "internal error")
	}
}
