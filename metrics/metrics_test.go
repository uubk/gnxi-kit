package metrics

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/uubk/gnxi-kit/v2/auth"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func TestWrite(t *testing.T) {
	r := &Registry{}
	c := r.Counter("x_requests_total", "Requests,\nby \\ code.", "method", "code")
	c.Inc("Get", "OK")
	c.Add(2, "Get", "OK")
	c.Inc("Set", `a"b\c`)
	c.Add(-5, "Set", `a"b\c`)
	g := r.Gauge("x_up", "Up.")
	g.Set(3)
	g.Add(-2)
	h := r.Histogram("x_seconds", "Time.", []float64{0.1, 1}, "method")
	for _, v := range []float64{0.05, 0.1, 0.5, 7} {
		h.Observe(v, "Get")
	}
	r.GaugeFunc("x_func", "Told at the scrape.", []string{"area"}, func(emit Emit) {
		emit(2, "b")
		emit(1.5, "a")
	})
	r.CounterFunc("x_none_total", "Without a sample.", nil, func(Emit) {})
	r.Counter("x_unused_total", "Never counted.", "l")

	const want = `# HELP x_requests_total Requests,\nby \\ code.
# TYPE x_requests_total counter
x_requests_total{method="Get",code="OK"} 3
x_requests_total{method="Set",code="a\"b\\c"} 1
# HELP x_up Up.
# TYPE x_up gauge
x_up 1
# HELP x_seconds Time.
# TYPE x_seconds histogram
x_seconds_bucket{method="Get",le="0.1"} 2
x_seconds_bucket{method="Get",le="1"} 3
x_seconds_bucket{method="Get",le="+Inf"} 4
x_seconds_sum{method="Get"} 7.65
x_seconds_count{method="Get"} 4
# HELP x_func Told at the scrape.
# TYPE x_func gauge
x_func{area="a"} 1.5
x_func{area="b"} 2
`
	var b strings.Builder
	if err := r.Write(&b); err != nil {
		t.Fatal(err)
	}
	if b.String() != want {
		t.Errorf("got\n%s\nwant\n%s", b.String(), want)
	}
}

func TestWriteStopsOnError(t *testing.T) {
	r := &Registry{}
	r.Gauge("first", "First.", "large").Set(1, strings.Repeat("a", 64<<10))
	r.GaugeFunc("second", "Second.", nil, func(Emit) {
		t.Error("collected another family after the writer failed")
	})
	client, server := net.Pipe()
	client.Close()
	defer server.Close()
	if err := r.Write(server); err == nil {
		t.Error("lost write error")
	}
}

func TestScrapeLimit(t *testing.T) {
	r := &Registry{}
	started := make(chan struct{}, 3)
	resume := make(chan struct{})
	r.GaugeFunc("busy", "Busy.", nil, func(emit Emit) {
		started <- struct{}{}
		<-resume
		emit(1)
	})
	h := Handler(r, nil)
	get := func(path string) int {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, path, nil))
		return w.Code
	}
	var wg sync.WaitGroup
	for range 2 {
		wg.Go(func() { get(PathMetrics) })
		<-started
	}
	if get(PathHealthy) != http.StatusOK {
		t.Error("scrapes block health checks")
	}
	result := make(chan int, 1)
	go func() { result <- get(PathMetrics) }()
	select {
	case <-started:
		t.Error("third concurrent scrape reached the collector")
	case code := <-result:
		if code != http.StatusServiceUnavailable {
			t.Errorf("overload: got %d", code)
		}
	}
	close(resume)
	wg.Wait()
	if get(PathMetrics) != http.StatusOK {
		t.Error("scrape slot not released")
	}
}

func TestServe(t *testing.T) {
	for _, cancelFirst := range []bool{true, false} {
		lis, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithCancel(t.Context())
		if cancelFirst {
			cancel()
		} else {
			lis.Close()
		}
		err = Serve(ctx, lis, nil, slog.New(slog.DiscardHandler))
		cancel()
		if cancelFirst && err != nil || !cancelFirst && !errors.Is(err, net.ErrClosed) {
			t.Errorf("cancel first %v: %v", cancelFirst, err)
		}
	}
}

func TestSampleTime(t *testing.T) {
	r := &Registry{}
	r.GaugeFuncAt("up", "Up.", nil, func(emit EmitAt) { emit(time.Unix(0, 0), 1) })
	r.CounterFuncAt("bytes_total", "Bytes.", []string{"port"}, func(emit EmitAt) {
		emit(time.Unix(123, 456789000), 42, "a")
		emit(time.Time{}, 3, "b")
	})
	var b strings.Builder
	if err := r.Write(&b); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(b.String(), "\nup 1 0\n") || !strings.HasSuffix(b.String(), `bytes_total{port="a"} 42 123456
bytes_total{port="b"} 3
`) {
		t.Error(b.String())
	}
}

func TestHandler(t *testing.T) {
	r := &Registry{}
	r.Gauge("x_up", "Up.").Set(1)
	rec := httptest.NewRecorder()
	r.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	if got := rec.Header().Get("Content-Type"); got != ContentType {
		t.Errorf("content type %q", got)
	}
	if !strings.Contains(rec.Body.String(), "x_up 1\n") {
		t.Errorf("body %q", rec.Body.String())
	}
}

func TestConcurrent(t *testing.T) {
	r := &Registry{}
	c := r.Counter("x_total", "x", "l")
	h := r.Histogram("x_seconds", "x", []float64{1})
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			for range 100 {
				c.Inc("a")
				h.Observe(0.5)
				_ = r.Write(&strings.Builder{})
			}
		})
	}
	wg.Wait()
	var b strings.Builder
	_ = r.Write(&b)
	if !strings.Contains(b.String(), `x_total{l="a"} 800`) || !strings.Contains(b.String(), "x_seconds_count 800") {
		t.Errorf("got\n%s", b.String())
	}
}

func TestMisuse(t *testing.T) {
	r := &Registry{}
	c := r.Counter("x_total", "x", "l")
	for name, f := range map[string]func(){
		"a name twice":       func() { r.Gauge("x_total", "x") },
		"label values":       func() { c.Inc() },
		"descending buckets": func() { r.Histogram("x_seconds", "x", []float64{2, 1}) },
	} {
		func() {
			defer func() {
				if recover() == nil {
					t.Errorf("%s: no panic", name)
				}
			}()
			f()
		}()
	}
}

func TestHandlerReady(t *testing.T) {
	cases := []struct {
		name    string
		targets []Status
		query   string
		code    int
	}{
		{"none", nil, "", http.StatusServiceUnavailable},
		{"one of two", []Status{{Name: "a", Ready: false}, {Name: "b", Ready: true}}, "", http.StatusOK},
		{"neither", []Status{{Name: "a", Ready: false}, {Name: "b", Ready: false}}, "", http.StatusServiceUnavailable},
		{"the one not ready", []Status{{Name: "a", Ready: false}, {Name: "b", Ready: true}}, "?target=a", http.StatusServiceUnavailable},
		{"the one ready", []Status{{Name: "a", Ready: false}, {Name: "b", Ready: true}}, "?target=b", http.StatusOK},
		{"an unknown one", []Status{{Name: "a", Ready: true}}, "?target=x", http.StatusNotFound},
	}
	for _, c := range cases {
		h := Handler(&Registry{}, func() []Status { return c.targets })
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, PathReady+c.query, nil))
		if rec.Code != c.code {
			t.Errorf("%s: %d %q; want %d", c.name, rec.Code, rec.Body.String(), c.code)
		}
	}
	rec := httptest.NewRecorder()
	Handler(&Registry{}, func() []Status { return nil }).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, PathHealthy, nil))
	if rec.Code != http.StatusOK {
		t.Errorf("healthz: %d", rec.Code)
	}
}

// A call counts under the target it reached when that is served, else
// under the gateway.
func TestCalls(t *testing.T) {
	r := &Registry{}
	c := NewCalls(r, "x", Build{Version: "v1.2.3", Revision: "abc"}, func(name string) string {
		if name == "a" {
			return name
		}
		return GatewayLabel
	})
	for _, target := range []string{"a", "stranger"} {
		_, _ = c.Unary(t.Context(), nil, &grpc.UnaryServerInfo{FullMethod: "/gnmi.gNMI/Get"}, func(ctx context.Context, _ any) (any, error) {
			_ = (*auth.Gate)(nil).Target(ctx, target)
			return nil, status.Error(codes.NotFound, "x")
		})
	}
	var b strings.Builder
	if err := r.Write(&b); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`x_rpcs_total{target="a",service="gnmi.gNMI",method="Get",code="NotFound"} 1`,
		`x_rpcs_total{target="",service="gnmi.gNMI",method="Get",code="NotFound"} 1`, `x_rpcs_in_flight{service="gnmi.gNMI",method="Get"} 0`, `x_build_info{version="v1.2.3",revision="abc",goversion="go`} {
		if !strings.Contains(b.String(), want) {
			t.Errorf("lacks %s:\n%s", want, b.String())
		}
	}
}

func TestTargets(t *testing.T) {
	r := &Registry{}
	read := time.Unix(1700000000, 0)
	tg := NewTargets(r, "x", func() []Status {
		return []Status{{Name: "a", Ready: true, LastRead: read, ReadFailures: 2}, {Name: "b"}}
	})
	tg.Set("a", SetRolledBack)
	var b strings.Builder
	if err := r.Write(&b); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`x_config_loaded{target="a"} 1`, `x_config_loaded{target="b"} 0`,
		`x_config_last_read_timestamp_seconds{target="a"} 1.7e+09`, `x_config_read_failures_total{target="a"} 2`,
		`x_sets_total{target="a",outcome="rolled_back"} 1`} {
		if !strings.Contains(b.String(), want) {
			t.Errorf("lacks %s:\n%s", want, b.String())
		}
	}
	if strings.Contains(b.String(), `x_config_last_read_timestamp_seconds{target="b"}`) {
		t.Errorf("a target never read has a read time:\n%s", b.String())
	}
}
