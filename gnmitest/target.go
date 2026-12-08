package gnmitest

import (
	"context"

	gpb "github.com/openconfig/gnmi/proto/gnmi"
	"google.golang.org/grpc"
	"google.golang.org/grpc/metadata"
	"google.golang.org/protobuf/proto"
)

// Targeted fills absent prefix targets and routing metadata on outgoing RPCs.
func Targeted(target, key string) []grpc.DialOption {
	named := func(ctx context.Context) context.Context {
		if md, _ := metadata.FromOutgoingContext(ctx); len(md.Get(key)) != 0 {
			return ctx
		}
		return metadata.AppendToOutgoingContext(ctx, key, target)
	}
	return []grpc.DialOption{
		grpc.WithChainUnaryInterceptor(func(ctx context.Context, method string, req, reply any, cc *grpc.ClientConn, invoke grpc.UnaryInvoker, opts ...grpc.CallOption) error {
			switch r := req.(type) {
			case *gpb.GetRequest:
				r = proto.CloneOf(r)
				r.Prefix = prefixed(r.Prefix, target)
				req = r
			case *gpb.SetRequest:
				r = proto.CloneOf(r)
				r.Prefix = prefixed(r.Prefix, target)
				req = r
			}
			return invoke(named(ctx), method, req, reply, cc, opts...)
		}),
		grpc.WithChainStreamInterceptor(func(ctx context.Context, desc *grpc.StreamDesc, cc *grpc.ClientConn, method string, streamer grpc.Streamer, opts ...grpc.CallOption) (grpc.ClientStream, error) {
			s, err := streamer(named(ctx), desc, cc, method, opts...)
			if err != nil {
				return nil, err
			}
			return targetedStream{s, target}, nil
		}),
	}
}

func prefixed(p *gpb.Path, target string) *gpb.Path {
	if p == nil {
		return &gpb.Path{Target: target}
	}
	if p.Target == "" {
		p.Target = target
	}
	return p
}

type targetedStream struct {
	grpc.ClientStream
	target string
}

func (s targetedStream) SendMsg(m any) error {
	if r, ok := m.(*gpb.SubscribeRequest); ok && r.GetSubscribe() != nil {
		r = proto.CloneOf(r)
		r.GetSubscribe().Prefix = prefixed(r.GetSubscribe().Prefix, s.target)
		m = r
	}
	return s.ClientStream.SendMsg(m)
}
