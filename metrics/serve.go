package metrics

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"slices"
	"strings"
	"time"
)

// FlagListen is the flag of the address a gateway serves its metrics and
// health on over HTTP.
const FlagListen = "metrics-listen"

// ListenUsage describes FlagListen for the help of the flag.
const ListenUsage = "serve Prometheus metrics at /metrics, and /healthz and /readyz, over HTTP at this host:port; " +
	"/readyz is 200 once a target has a configuration to serve and lists every target, and /readyz?target=<name> is that of one; " +
	"a scrape reads what the gateway holds in memory and asks no device anything"

// Paths of the listener.
const (
	PathMetrics = "/metrics"
	PathHealthy = "/healthz"
	PathReady   = "/readyz"
	// QueryTarget names the one target /readyz is asked about.
	QueryTarget = "target"
)

// Status is how a target stands, as the process holds it: Ready once it
// has a configuration to serve, read last at LastRead (zero for never),
// with ReadFailures periodic reads that failed.
type Status struct {
	Name         string
	Ready        bool
	LastRead     time.Time
	ReadFailures uint64
}

// Handler serves the metrics of r, and whether the process runs and is
// ready. targets tells the status of every target; it reads what the
// process holds and asks no device.
//
// The gateway is ready once one target is: a device that cannot be reached
// must not take the gateway from the others, whose calls it would still
// answer. /readyz lists every target, and /readyz?target=name is 200 or 503
// for that one alone.
func Handler(r *Registry, targets func() []Status) http.Handler {
	mux := http.NewServeMux()
	mux.Handle("GET "+PathMetrics, r.Handler())
	mux.HandleFunc("GET "+PathHealthy, func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("ok\n"))
	})
	mux.HandleFunc("GET "+PathReady, func(w http.ResponseWriter, req *http.Request) {
		all := targets()
		if req.URL.Query().Has(QueryTarget) {
			name := req.URL.Query().Get(QueryTarget)
			i := slices.IndexFunc(all, func(t Status) bool { return t.Name == name })
			if i < 0 {
				http.Error(w, "no target "+name, http.StatusNotFound)
				return
			}
			all = all[i : i+1]
		}
		var body strings.Builder
		code := http.StatusServiceUnavailable
		for _, t := range all {
			if t.Ready {
				code = http.StatusOK
				body.WriteString(t.Name + ": ok\n")
			} else {
				body.WriteString(t.Name + ": nothing is loaded yet\n")
			}
		}
		if len(all) == 0 {
			body.WriteString("no target\n")
		}
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.WriteHeader(code)
		_, _ = io.WriteString(w, body.String())
	})
	return mux
}

// Serve serves h on lis until ctx is done, and closes lis.
func Serve(ctx context.Context, lis net.Listener, h http.Handler, log *slog.Logger) error {
	srv := &http.Server{Handler: h, ReadHeaderTimeout: 5 * time.Second, WriteTimeout: 30 * time.Second}
	stop := context.AfterFunc(ctx, func() { srv.Close() })
	defer stop()
	if err := srv.Serve(lis); err != nil && !errors.Is(err, http.ErrServerClosed) {
		log.Warn("the metrics listener stops", "error", err)
		return err
	}
	return nil
}
