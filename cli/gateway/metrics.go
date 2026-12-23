package gateway

import (
	"slices"
	"sync"
	"time"

	"github.com/uubk/gnxi-kit/v2/cli/device"

	"github.com/uubk/gnxi-kit/v2/cli/oper"

	"github.com/uubk/gnxi-kit/v2/cli/internal/syslog"
	"github.com/uubk/gnxi-kit/v2/metrics"
)

// Label names.
const (
	labelTarget    = "target"
	labelSession   = "session"
	labelArea      = "area"
	labelStatus    = "status"
	labelResult    = "result"
	labelOperation = "operation"
)

// Values of the session label: the session that reads and changes the
// configuration, and the one that reads the state.
const (
	sessionConfig = "config"
	sessionState  = "state"
)

// Values of the result label of syslog messages.
const (
	syslogChange = "config_change"
	syslogOther  = "other"
)

// Buckets, in seconds. A Set types its lines one by one: about a second on
// a switch for one line.
var (
	setBuckets = []float64{.25, .5, 1, 2, 3, 5, 10, 20, 30, 60, 120}
	// An image takes minutes to reach the flash.
	opBuckets = []float64{.5, 1, 2, 5, 10, 30, 60, 120, 300, 600, 900}
)

// instruments are the metrics of the gateway. Those of a switch carry its
// name as the label target. A scrape reads the counts the gateway keeps and
// the snapshots it holds: nothing of it reaches a switch.
type instruments struct {
	reg *metrics.Registry

	calls         *metrics.Calls
	targetMetrics *metrics.Targets
	setDuration   metrics.Histogram
	setCommands   metrics.Counter
	rollbacks     metrics.Counter
	operations    metrics.Counter
	opDuration    metrics.Histogram
	installBytes  metrics.Counter

	// listener takes the syslog messages; nil for none.
	listener *syslog.Listener

	mu      sync.Mutex
	targets []*Target
}

func newInstruments(k *Kind) *instruments {
	r := &metrics.Registry{}
	m := &instruments{reg: r}
	m.calls = metrics.NewCalls(r, k.metrics(), metrics.Build{Version: stampedVersion, Revision: stampedRevision}, m.served)
	m.targetMetrics = metrics.NewTargets(r, k.metrics(), m.status)
	r.GaugeFunc(k.metric("subscriptions"), "Open subscriptions, by mode.", []string{labelTarget, "mode"}, func(emit metrics.Emit) {
		for _, t := range m.all() {
			for mode, n := range t.server.Subscriptions() {
				emit(float64(n), t.name, mode)
			}
		}
	})

	m.setDuration = r.Histogram(k.metric("set_duration_seconds"), "How long a Set took once it had its turn on the switch.", setBuckets, labelTarget)
	m.setCommands = r.Counter(k.metric("set_commands_total"), "Lines typed on the switch for Sets, the reads before and after included.", labelTarget)
	m.rollbacks = r.Counter(k.metric("set_rollbacks_total"),
		"Failed Sets that were to be taken back, by result: restored, failed.", labelTarget, labelResult)

	m.operations = r.Counter(k.metric("operations_total"),
		"Operations on the switch beside Sets, by operation (save, reboot, cancel_reboot, os_install, os_activate) and outcome: "+
			"ok, refused (the switch was not changed), failed.", labelTarget, labelOperation, "outcome")
	m.opDuration = r.Histogram(k.metric("operation_duration_seconds"), "How long an operation took.", opBuckets, labelTarget, labelOperation)
	m.installBytes = r.Counter(k.metric("os_install_bytes_total"), "Bytes of software images the switch took.", labelTarget)

	m.sessions(k, r)
	m.config(k, r)
	m.areas(k, r)
	r.CounterFunc(k.metric("syslog_messages_total"),
		"Syslog datagrams of the switch, by result: config_change (read the switch again), other.",
		[]string{labelTarget, labelResult}, func(emit metrics.Emit) {
			for _, t := range m.all() {
				if t.syslog != nil {
					emit(float64(t.syslog.Changes()), t.name, syslogChange)
					emit(float64(t.syslog.Taken()-t.syslog.Changes()), t.name, syslogOther)
				}
			}
		})
	r.CounterFunc(k.metric("syslog_dropped_total"), "Syslog datagrams dropped: from an address no target sends from.", nil, func(emit metrics.Emit) {
		m.mu.Lock()
		l := m.listener
		m.mu.Unlock()
		if l != nil {
			emit(float64(l.Dropped()))
		}
	})
	return m
}

// add makes the metrics tell of t.
func (m *instruments) add(t *Target) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.targets = append(m.targets, t)
}

// remove makes the metrics no longer tell of t.
func (m *instruments) remove(t *Target) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.targets = slices.DeleteFunc(m.targets, func(o *Target) bool { return o == t })
}

func (m *instruments) all() []*Target {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]*Target(nil), m.targets...)
}

// listens names the listener whose dropped messages are counted.
func (m *instruments) listens(l *syslog.Listener) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.listener = l
}

func flag01(b bool) float64 {
	if b {
		return 1
	}
	return 0
}

func seconds(t time.Time) float64 { return float64(t.UnixNano()) / 1e9 }

// sessions registers the metrics of the CLI sessions.
func (m *instruments) sessions(k *Kind, r *metrics.Registry) {
	each := func(emit func(t *Target, session string, up bool, connects, commands int64)) {
		for _, t := range m.all() {
			if t.sw != nil {
				st := t.sw.Stats()
				emit(t, sessionConfig, st.Up, st.Connects, st.Commands)
			}
			if t.oper != nil {
				st := t.oper.conn.Stats()
				emit(t, sessionState, st.Up, st.Connects, st.Commands)
			}
		}
	}
	labels := []string{labelTarget, labelSession}
	r.GaugeFunc(k.metric("session_up"), "Whether the CLI session to the switch is open: config reads and changes the configuration, state reads the state.",
		labels, func(emit metrics.Emit) {
			each(func(t *Target, s string, up bool, _, _ int64) { emit(flag01(up), t.name, s) })
		})
	r.CounterFunc(k.metric("session_connects_total"), "CLI sessions opened; each after the first is a reconnect.",
		labels, func(emit metrics.Emit) {
			each(func(t *Target, s string, _ bool, connects, _ int64) { emit(float64(connects), t.name, s) })
		})
	r.CounterFunc(k.metric("session_commands_total"), "Lines typed in the CLI sessions.",
		labels, func(emit metrics.Emit) {
			each(func(t *Target, s string, _ bool, _, commands int64) { emit(float64(commands), t.name, s) })
		})
}

// config registers the metrics of the configuration cached.
func (m *instruments) config(k *Kind, r *metrics.Registry) {
	byTarget := []string{labelTarget}
	stats := func(emit func(t *Target, st device.Stats)) {
		for _, t := range m.all() {
			if t.sw != nil {
				emit(t, t.sw.Stats())
			}
		}
	}
	r.GaugeFunc(k.metric("config_stale"), "Whether the switch was said to have changed since the configuration served was read.",
		byTarget, func(emit metrics.Emit) {
			stats(func(t *Target, st device.Stats) { emit(flag01(st.Stale), t.name) })
		})
	r.GaugeFunc(k.metric("config_unparsed_lines"), "Lines of the configuration the grammar has no command for.", byTarget, func(emit metrics.Emit) {
		stats(func(t *Target, st device.Stats) { emit(float64(st.Unparsed), t.name) })
	})
	r.GaugeFunc(k.metric("config_saved_differs"),
		"Whether the saved configuration differs from the running one. Absent until both are read.", byTarget, func(emit metrics.Emit) {
			stats(func(t *Target, st device.Stats) {
				if st.SavedKnown {
					emit(flag01(st.SavedDiffers), t.name)
				}
			})
		})
	r.CounterFunc(k.metric("restarts_seen_total"), "Restarts of the switch the gateway has seen.", byTarget, func(emit metrics.Emit) {
		stats(func(t *Target, st device.Stats) { emit(float64(st.Restarts), t.name) })
	})
	r.GaugeFunc(k.metric("reload_guard_status"), "The status of the reload: 1 for the one that holds; requested is a reboot a client asked for.",
		[]string{labelTarget, labelStatus}, func(emit metrics.Emit) {
			stats(func(t *Target, st device.Stats) {
				for _, s := range device.GuardStatuses() {
					emit(flag01(s == st.Guard), t.name, s)
				}
			})
		})
}

// areas registers the metrics of the areas of operational state.
func (m *instruments) areas(k *Kind, r *metrics.Registry) {
	each := func(emit func(t *Target, area string, st oper.Stats)) {
		for _, t := range m.all() {
			if t.oper == nil {
				continue
			}
			for i, p := range t.oper.pollers {
				emit(t, t.oper.names[i], p.Stats())
			}
		}
	}
	labels := []string{labelTarget, labelArea}
	r.GaugeFunc(k.metric("state_last_read_timestamp_seconds"),
		"When the area was last read without a failure, in seconds since the epoch. Absent before that.", labels, func(emit metrics.Emit) {
			each(func(t *Target, area string, st oper.Stats) {
				if !st.ReadTime.IsZero() {
					emit(seconds(st.ReadTime), t.name, area)
				}
			})
		})
	r.GaugeFunc(k.metric("state_read_duration_seconds"), "How long the last read of the area took.", labels, func(emit metrics.Emit) {
		each(func(t *Target, area string, st oper.Stats) {
			if st.Reads > 0 {
				emit(st.Took.Seconds(), t.name, area)
			}
		})
	})
	r.CounterFunc(k.metric("state_reads_total"), "Reads of the area.", labels, func(emit metrics.Emit) {
		each(func(t *Target, area string, st oper.Stats) { emit(float64(st.Reads), t.name, area) })
	})
	r.CounterFunc(k.metric("state_read_failures_total"), "Reads of the area that failed.", labels, func(emit metrics.Emit) {
		each(func(t *Target, area string, st oper.Stats) { emit(float64(st.Failures), t.name, area) })
	})
	r.GaugeFunc(k.metric("state_area_status"),
		"The status of the area, 1 for the one that holds: served, unconfigured (the switch does not run it), "+
			"unsupported (the switch has no command for it), unread (no data: none read yet, or withdrawn).",
		[]string{labelTarget, labelArea, labelStatus}, func(emit metrics.Emit) {
			each(func(t *Target, area string, st oper.Stats) {
				for _, s := range oper.Statuses() {
					emit(flag01(s == st.Status), t.name, area, s)
				}
			})
		})
	r.GaugeFunc(k.metric("state_skipped_lines"),
		"Kinds of output of the switch the last read of the area left out as not fitting the model.", labels, func(emit metrics.Emit) {
			each(func(t *Target, area string, st oper.Stats) { emit(float64(st.Skipped), t.name, area) })
		})
}

// changed returns what a switch tells its changes to.
func (m *instruments) changed(name string) func(device.ChangeReport) {
	return func(r device.ChangeReport) {
		m.targetMetrics.Set(name, r.Outcome)
		m.setDuration.Observe(r.Took.Seconds(), name)
		m.setCommands.Add(float64(r.Commands), name)
		if r.Rollback != "" {
			m.rollbacks.Inc(name, r.Rollback)
		}
	}
}

// operated counts an operation on a switch.
func (m *instruments) operated(op device.Operation) {
	m.operations.Inc(op.Target, op.Kind, op.Outcome)
	m.opDuration.Observe(op.Took.Seconds(), op.Target, op.Kind)
	if op.Bytes > 0 {
		m.installBytes.Add(float64(op.Bytes), op.Target)
	}
}

// served is name where a target of that name is served, else
// metrics.GatewayLabel: a caller names any target it likes, and each would
// be a series of its own.
func (m *instruments) served(name string) string {
	m.mu.Lock()
	defer m.mu.Unlock()
	if slices.ContainsFunc(m.targets, func(t *Target) bool { return t.name == name }) {
		return name
	}
	return metrics.GatewayLabel
}

func (m *instruments) status() []metrics.Status {
	var out []metrics.Status
	for _, t := range m.all() {
		snap, _ := t.source.Current()
		r := readingOf(t)
		st := metrics.Status{Name: t.name, Ready: snap != nil, ReadFailures: r.failures}
		if snap != nil {
			st.LastRead = r.lastRead
			if st.LastRead.IsZero() {
				st.LastRead = snap.Time
			}
		}
		out = append(out, st)
	}
	return out
}

// stampedVersion and stampedRevision are what a stamped Bazel build sets
// through x_defs, from bazel/workspace_status.sh.
var stampedVersion, stampedRevision string
