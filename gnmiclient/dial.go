package gnmiclient

import (
	"context"
	"crypto/tls"
	"fmt"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/backoff"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/keepalive"
)

// Per-call credential metadata.
const (
	mdAuthorization = "authorization"
	mdUsername      = "username"
	mdPassword      = "password"
	schemeBearer    = "Bearer "
)

// connectTimeout is how long one attempt to connect may take.
const connectTimeout = 20 * time.Second

// The adapters allow pings at least 30 seconds apart.
const (
	keepaliveTime    = 45 * time.Second
	keepaliveTimeout = 20 * time.Second
)

// Credentials of an endpoint: a token, or a user and a password, or neither.
type Credentials struct{ Token, Username, Password string }

// perRPC sends the credentials with every call.
type perRPC struct {
	creds  Credentials
	secure bool
}

func (p perRPC) GetRequestMetadata(context.Context, ...string) (map[string]string, error) {
	if p.creds.Token != "" {
		return map[string]string{mdAuthorization: schemeBearer + p.creds.Token}, nil
	}
	return map[string]string{mdUsername: p.creds.Username, mdPassword: p.creds.Password}, nil
}

func (p perRPC) RequireTransportSecurity() bool { return p.secure }

// Dial is the connection to an endpoint, made when first used; tc is nil for
// no TLS.
func Dial(address string, tc *tls.Config, c Credentials) (*grpc.ClientConn, error) {
	return dial(address, tc, c, keepalive.ClientParameters{Time: keepaliveTime, Timeout: keepaliveTimeout})
}

// dial is Dial with the keepalive of the connection: a connection that has
// brought nothing for its Time is pinged, and replaced when no answer comes
// within its Timeout. Without it a path that died without a word keeps its
// connection until the kernel gives up on it.
func dial(address string, tc *tls.Config, c Credentials, ka keepalive.ClientParameters) (*grpc.ClientConn, error) {
	transport := insecure.NewCredentials()
	if tc != nil {
		transport = credentials.NewTLS(tc)
	}
	// A server that is away is tried again as often as a subscriber tries:
	// grpc-go 1.85 waits up to two minutes by default.
	reconnect := backoff.DefaultConfig
	reconnect.MaxDelay = maxRetry
	opts := []grpc.DialOption{
		grpc.WithTransportCredentials(transport),
		grpc.WithConnectParams(grpc.ConnectParams{Backoff: reconnect, MinConnectTimeout: connectTimeout}),
		grpc.WithKeepaliveParams(ka),
	}
	if c != (Credentials{}) {
		opts = append(opts, grpc.WithPerRPCCredentials(perRPC{creds: c, secure: tc != nil}))
	}
	conn, err := grpc.NewClient(address, opts...)
	if err != nil {
		return nil, fmt.Errorf("the gNMI endpoint %s: %w", address, err)
	}
	return conn, nil
}
