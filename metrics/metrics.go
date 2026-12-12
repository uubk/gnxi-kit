// Package metrics is a small registry of counters, gauges and histograms
// that writes the Prometheus text exposition format, version 0.0.4.
//
// A metric is updated where the event happens, or its samples are told by a
// function at the time of a scrape. Such a function reads what the process
// holds in memory and nothing else.
package metrics

import (
	"bytes"
	"fmt"
	"io"
	"math"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

// ContentType is the media type of what Write writes.
const ContentType = "text/plain; version=0.0.4; charset=utf-8"

// Types of metrics, as the format names them.
const (
	typeCounter   = "counter"
	typeGauge     = "gauge"
	typeHistogram = "histogram"
)

// Registry holds metrics and writes them in the order they were made.
type Registry struct {
	mu       sync.Mutex
	families []*family
}

// family is the series of one metric name.
type family struct {
	name, help, kind string
	labels           []string
	// buckets are the upper bounds of a histogram, ascending, without +Inf.
	buckets []float64
	// collect tells the samples of a family that keeps none.
	collect func(EmitAt)

	mu     sync.Mutex
	series map[string]*series
}

// series is one combination of label values.
type series struct {
	values []string
	value  float64
	at     time.Time
	// counts holds, per bucket and then for +Inf, the observations up to
	// its bound that fit no bucket before it.
	counts []uint64
	sum    float64
}

func (r *Registry) add(f *family) *family {
	r.mu.Lock()
	defer r.mu.Unlock()
	if slices.ContainsFunc(r.families, func(o *family) bool { return o.name == f.name }) {
		panic("metrics: " + f.name + " is registered twice")
	}
	f.series = map[string]*series{}
	r.families = append(r.families, f)
	return f
}

// with returns the series of the label values, made at first use.
func (f *family) with(values []string) *series {
	if len(values) != len(f.labels) {
		panic(fmt.Sprintf("metrics: %s takes %d label values, not %d", f.name, len(f.labels), len(values)))
	}
	key := strings.Join(values, "\xff")
	s := f.series[key]
	if s == nil {
		s = &series{values: slices.Clone(values)}
		if f.kind == typeHistogram {
			s.counts = make([]uint64, len(f.buckets)+1)
		}
		f.series[key] = s
	}
	return s
}

// Counter is a metric that only grows.
type Counter struct{ f *family }

// Counter registers a counter with the label names given.
func (r *Registry) Counter(name, help string, labels ...string) Counter {
	return Counter{r.add(&family{name: name, help: help, kind: typeCounter, labels: labels})}
}

// Add adds v, which is not negative, to the series of the label values.
func (c Counter) Add(v float64, labelValues ...string) {
	c.f.mu.Lock()
	defer c.f.mu.Unlock()
	c.f.with(labelValues).value += max(v, 0)
}

// Inc adds one.
func (c Counter) Inc(labelValues ...string) { c.Add(1, labelValues...) }

// Gauge is a metric that goes up and down.
type Gauge struct{ f *family }

// Gauge registers a gauge with the label names given.
func (r *Registry) Gauge(name, help string, labels ...string) Gauge {
	return Gauge{r.add(&family{name: name, help: help, kind: typeGauge, labels: labels})}
}

// Set sets the series of the label values to v.
func (g Gauge) Set(v float64, labelValues ...string) {
	g.f.mu.Lock()
	defer g.f.mu.Unlock()
	g.f.with(labelValues).value = v
}

// Add adds v, which may be negative.
func (g Gauge) Add(v float64, labelValues ...string) {
	g.f.mu.Lock()
	defer g.f.mu.Unlock()
	g.f.with(labelValues).value += v
}

// Histogram counts observations in buckets.
type Histogram struct{ f *family }

// Histogram registers a histogram with the upper bounds of its buckets,
// ascending; the bucket +Inf is added.
func (r *Registry) Histogram(name, help string, buckets []float64, labels ...string) Histogram {
	if !slices.IsSorted(buckets) {
		panic("metrics: the buckets of " + name + " do not ascend")
	}
	return Histogram{r.add(&family{name: name, help: help, kind: typeHistogram, labels: labels, buckets: slices.Clone(buckets)})}
}

// Observe counts v in the series of the label values.
func (h Histogram) Observe(v float64, labelValues ...string) {
	h.f.mu.Lock()
	defer h.f.mu.Unlock()
	s := h.f.with(labelValues)
	i, _ := slices.BinarySearch(h.f.buckets, v)
	s.counts[i]++
	s.sum += v
}

// Emit tells one sample of a metric whose samples a function tells.
type Emit func(value float64, labelValues ...string)

// EmitAt tells when a sample was measured. A zero time uses the scrape time.
// Collectors must stop emitting expired samples: Prometheus may retain the
// last explicit timestamp until its lookback window expires.
type EmitAt func(at time.Time, value float64, labelValues ...string)

func atScrape(collect func(Emit)) func(EmitAt) {
	return func(emit EmitAt) {
		collect(func(v float64, labels ...string) { emit(time.Time{}, v, labels...) })
	}
}

// GaugeFunc registers a gauge whose samples collect tells at each scrape.
// collect reads memory only: it must not block, read a device or the network.
func (r *Registry) GaugeFunc(name, help string, labels []string, collect func(Emit)) {
	r.GaugeFuncAt(name, help, labels, atScrape(collect))
}

// CounterFunc is GaugeFunc for a count that only grows, kept elsewhere.
func (r *Registry) CounterFunc(name, help string, labels []string, collect func(Emit)) {
	r.CounterFuncAt(name, help, labels, atScrape(collect))
}

// GaugeFuncAt is GaugeFunc with a measurement time per sample.
func (r *Registry) GaugeFuncAt(name, help string, labels []string, collect func(EmitAt)) {
	r.add(&family{name: name, help: help, kind: typeGauge, labels: labels, collect: collect})
}

// CounterFuncAt is CounterFunc with a measurement time per sample.
func (r *Registry) CounterFuncAt(name, help string, labels []string, collect func(EmitAt)) {
	r.add(&family{name: name, help: help, kind: typeCounter, labels: labels, collect: collect})
}

// Write writes every metric in the text format. A metric without a series
// is left out.
func (r *Registry) Write(w io.Writer) error {
	r.mu.Lock()
	families := slices.Clone(r.families)
	r.mu.Unlock()
	var b bytes.Buffer
	for _, f := range families {
		all := f.snapshot()
		if len(all) == 0 {
			continue
		}
		fmt.Fprintf(&b, "# HELP %s %s\n# TYPE %s %s\n", f.name, helpEscaper.Replace(f.help), f.name, f.kind)
		for _, s := range all {
			f.write(&b, s)
			if b.Len() >= 32<<10 {
				if _, err := b.WriteTo(w); err != nil {
					return err
				}
			}
		}
	}
	_, err := b.WriteTo(w)
	return err
}

// snapshot is the series of f, sorted by their label values.
func (f *family) snapshot() []series {
	var out []series
	if f.collect != nil {
		f.collect(func(at time.Time, v float64, values ...string) {
			if len(values) != len(f.labels) {
				panic(fmt.Sprintf("metrics: %s takes %d label values, not %d", f.name, len(f.labels), len(values)))
			}
			out = append(out, series{values: slices.Clone(values), value: v, at: at})
		})
	} else {
		f.mu.Lock()
		for _, s := range f.series {
			out = append(out, series{values: s.values, value: s.value, counts: slices.Clone(s.counts), sum: s.sum})
		}
		f.mu.Unlock()
	}
	slices.SortFunc(out, func(a, b series) int { return slices.Compare(a.values, b.values) })
	return out
}

func (f *family) write(b *bytes.Buffer, s series) {
	if f.kind != typeHistogram {
		s.sample(b, f.name, f.labels, "", s.value)
		return
	}
	var n uint64
	for i, c := range s.counts {
		n += c
		le := "+Inf"
		if i < len(f.buckets) {
			le = number(f.buckets[i])
		}
		s.sample(b, f.name+"_bucket", f.labels, le, float64(n))
	}
	s.sample(b, f.name+"_sum", f.labels, "", s.sum)
	s.sample(b, f.name+"_count", f.labels, "", float64(n))
}

var (
	helpEscaper  = strings.NewReplacer(`\`, `\\`, "\n", `\n`)
	labelEscaper = strings.NewReplacer(`\`, `\\`, "\n", `\n`, `"`, `\"`)
)

// sample writes one line; le is the bound of a bucket, empty for none.
func (s *series) sample(b *bytes.Buffer, name string, labels []string, le string, v float64) {
	b.WriteString(name)
	if len(labels) > 0 || le != "" {
		b.WriteByte('{')
		for i, l := range labels {
			if i > 0 {
				b.WriteByte(',')
			}
			fmt.Fprintf(b, `%s="%s"`, l, labelEscaper.Replace(s.values[i]))
		}
		if le != "" {
			if len(labels) > 0 {
				b.WriteByte(',')
			}
			fmt.Fprintf(b, `le="%s"`, le)
		}
		b.WriteByte('}')
	}
	b.WriteByte(' ')
	b.WriteString(number(v))
	if !s.at.IsZero() {
		b.WriteByte(' ')
		b.WriteString(strconv.FormatInt(s.at.UnixMilli(), 10))
	}
	b.WriteByte('\n')
}

func number(v float64) string {
	switch {
	case math.IsInf(v, 1):
		return "+Inf"
	case math.IsInf(v, -1):
		return "-Inf"
	case math.IsNaN(v):
		return "NaN"
	}
	return strconv.FormatFloat(v, 'g', -1, 64)
}

// Handler serves the metrics to a GET.
func (r *Registry) Handler() http.Handler {
	// Allow two Prometheus replicas to scrape together.
	slots := make(chan struct{}, 2)
	return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		select {
		case slots <- struct{}{}:
			defer func() { <-slots }()
		default:
			http.Error(w, "too many concurrent scrapes", http.StatusServiceUnavailable)
			return
		}
		w.Header().Set("Content-Type", ContentType)
		_ = r.Write(w)
	})
}
