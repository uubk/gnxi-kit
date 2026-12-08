// Package gnmitest has helpers for tests that speak gNMI.
package gnmitest

import (
	"context"
	"net"
	"sort"
	"strings"
	"testing"

	gpb "github.com/openconfig/gnmi/proto/gnmi"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/test/bufconn"
)

// Path reads a path like /a/b[k=v]/c; "origin:" may stand before it.
func Path(s string) *gpb.Path {
	p := &gpb.Path{}
	// A path that begins with "/" has no origin: ":/" may be in a key.
	if i := strings.Index(s, ":/"); i >= 0 && !strings.HasPrefix(s, "/") {
		p.Origin, s = s[:i], s[i+1:]
	}
	for _, part := range splitElems(s) {
		e := &gpb.PathElem{Name: part}
		if i := strings.IndexByte(part, '['); i >= 0 {
			e.Name = part[:i]
			e.Key = map[string]string{}
			for _, kv := range strings.Split(strings.TrimSuffix(part[i+1:], "]"), "][") {
				k, v, _ := strings.Cut(kv, "=")
				e.Key[k] = v
			}
		}
		p.Elem = append(p.Elem, e)
	}
	return p
}

// splitElems splits at the slashes outside of brackets.
func splitElems(s string) []string {
	var parts []string
	depth, start := 0, 0
	for i := 0; i <= len(s); i++ {
		if i < len(s) {
			switch s[i] {
			case '[':
				depth++
			case ']':
				depth--
			}
		}
		if i == len(s) || s[i] == '/' && depth == 0 {
			if i > start {
				parts = append(parts, s[start:i])
			}
			start = i + 1
		}
	}
	return parts
}

// Text writes a path as Path reads it.
func Text(p *gpb.Path) string {
	var b strings.Builder
	if p.GetOrigin() != "" {
		b.WriteString(p.GetOrigin() + ":")
	}
	if len(p.GetElem()) == 0 {
		b.WriteString("/")
	}
	for _, e := range p.GetElem() {
		b.WriteString("/" + e.GetName())
		keys := make([]string, 0, len(e.GetKey()))
		for k := range e.GetKey() {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			b.WriteString("[" + k + "=" + e.GetKey()[k] + "]")
		}
	}
	return b.String()
}

// Lines renders a notification: "path value" for an update, "delete path"
// for a delete.
func Lines(n *gpb.Notification) []string {
	var lines []string
	for _, u := range n.GetUpdate() {
		lines = append(lines, Text(u.GetPath())+" "+Value(u.GetVal()))
	}
	for _, d := range n.GetDelete() {
		lines = append(lines, "delete "+Text(d))
	}
	return lines
}

// Value is the JSON a typed value carries.
func Value(v *gpb.TypedValue) string {
	switch x := v.GetValue().(type) {
	case *gpb.TypedValue_JsonVal:
		return string(x.JsonVal)
	case *gpb.TypedValue_JsonIetfVal:
		return string(x.JsonIetfVal)
	}
	return v.String()
}

// Serve runs a real gRPC client and server over an in-memory connection.
func Serve(t testing.TB, srv gpb.GNMIServer, opts ...grpc.ServerOption) gpb.GNMIClient {
	t.Helper()
	return gpb.NewGNMIClient(ServeRPC(t, func(r grpc.ServiceRegistrar) { gpb.RegisterGNMIServer(r, srv) }, opts...))
}

// ServeRPC connects a client to the registered services in memory.
func ServeRPC(t testing.TB, register func(grpc.ServiceRegistrar), opts ...grpc.ServerOption) *grpc.ClientConn {
	t.Helper()
	lis := bufconn.Listen(1024 * 1024)
	g := grpc.NewServer(opts...)
	register(g)
	go func() { _ = g.Serve(lis) }()
	t.Cleanup(g.Stop)
	conn, err := grpc.NewClient("passthrough:///memory", grpc.WithContextDialer(func(ctx context.Context, _ string) (net.Conn, error) { return lis.DialContext(ctx) }), grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	return conn
}
