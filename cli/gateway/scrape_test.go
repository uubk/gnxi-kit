package gateway

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/uubk/gnxi-kit/v2/metrics"
)

// sample is the value of series in the text of a scrape.
func sample(text, series string) (v float64, ok bool) {
	for _, line := range strings.Split(text, "\n") {
		if rest, found := strings.CutPrefix(line, series+" "); found {
			v, err := strconv.ParseFloat(rest, 64)
			return v, err == nil
		}
	}
	return 0, false
}

// scrape gets path from the metrics server at addr.
func scrape(t *testing.T, addr, path string) (int, string) {
	t.Helper()
	resp, err := http.Get("http://" + addr + path)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return resp.StatusCode, string(body)
}

// A scrape of a gateway whose switch cannot be reached opens no session.
func TestScrapeDialsNothing(t *testing.T) {
	m := newInstruments(testKind)
	dial := func(context.Context) (io.ReadWriteCloser, error) {
		t.Error("a scrape dialled the switch")
		return nil, errors.New("no switch")
	}
	state := map[string]time.Duration{}
	for _, a := range testKind.areas() {
		state[a.Name] = 0
	}
	target, err := NewSwitch(testKind, "sw", SwitchOptions{Dial: dial, State: state, Areas: testKind.areas(), Changed: m.changed("sw")})
	if err != nil {
		t.Fatal(err)
	}
	m.add(target)
	srv := httptest.NewServer(metrics.Handler(m.reg, m.status))
	defer srv.Close()
	addr := strings.TrimPrefix(srv.URL, "http://")
	code, text := scrape(t, addr, metrics.PathMetrics)
	if code != http.StatusOK {
		t.Fatalf("%d %s", code, text)
	}
	for series, want := range map[string]float64{
		`test_gnmi_config_loaded{target="sw"}`:                                       0,
		`test_gnmi_session_up{target="sw",session="config"}`:                         0,
		`test_gnmi_session_up{target="sw",session="state"}`:                          0,
		`test_gnmi_state_area_status{target="sw",area="interfaces",status="unread"}`: 1,
		`test_gnmi_reload_guard_status{target="sw",status="none"}`:                   1,
	} {
		if got, ok := sample(text, series); !ok || got != want {
			t.Errorf("%s = %v, %t; want %v", series, got, ok, want)
		}
	}
	for _, absent := range []string{"test_gnmi_config_last_read_timestamp_seconds{", "test_gnmi_config_saved_differs{", "test_gnmi_state_last_read_timestamp_seconds{"} {
		if strings.Contains(text, absent) {
			t.Errorf("%s has a value before a read", absent)
		}
	}
	if code, _ := scrape(t, addr, metrics.PathHealthy); code != http.StatusOK {
		t.Errorf("%s: %d", metrics.PathHealthy, code)
	}
	if code, body := scrape(t, addr, metrics.PathReady); code != http.StatusServiceUnavailable || !strings.Contains(body, "nothing is loaded") {
		t.Errorf("%s: %d %s; want 503 while no configuration is loaded", metrics.PathReady, code, body)
	}
	if resp, err := http.Post(srv.URL+metrics.PathMetrics, "text/plain", nil); err != nil || resp.StatusCode != http.StatusMethodNotAllowed {
		t.Errorf("POST: %v, %v; want 405", resp, err)
	}
}
