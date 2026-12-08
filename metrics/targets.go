package metrics

// Outcomes of a Set on a device, as every gateway counts them. A gateway
// counts those it can tell apart.
const (
	// SetApplied is a Set the device holds.
	SetApplied = "applied"
	// SetUnchanged is a Set that needed no change of the device.
	SetUnchanged = "unchanged"
	// SetRefused is a Set refused before the device was changed.
	SetRefused = "refused"
	// SetRolledBack is a Set that failed and was taken back.
	SetRolledBack = "rolled_back"
	// SetFailed is a Set that failed and left the device changed.
	SetFailed = "failed"
	// SetUnknown is a Set whose effect on the device is not known.
	SetUnknown = "unknown"
)

// Targets are the metrics every gateway exports of its targets: whether a
// configuration is loaded, when it was read, the reads that failed, and
// the Sets by outcome.
type Targets struct {
	sets Counter
}

// NewTargets registers the metrics of the targets in r, under the prefix of
// the gateway; status tells how each stands at a scrape.
func NewTargets(r *Registry, prefix string, status func() []Status) *Targets {
	r.GaugeFunc(prefix+"_config_loaded", "Whether a configuration is served.", []string{"target"}, func(emit Emit) {
		for _, s := range status() {
			v := 0.0
			if s.Ready {
				v = 1
			}
			emit(v, s.Name)
		}
	})
	r.GaugeFunc(prefix+"_config_last_read_timestamp_seconds",
		"When the configuration served was read, in seconds since the epoch; time() minus it is its age. Absent while none is served.",
		[]string{"target"}, func(emit Emit) {
			for _, s := range status() {
				if !s.LastRead.IsZero() {
					emit(float64(s.LastRead.UnixNano())/1e9, s.Name)
				}
			}
		})
	r.CounterFunc(prefix+"_config_read_failures_total", "Periodic reads of the configuration that failed.", []string{"target"}, func(emit Emit) {
		for _, s := range status() {
			emit(float64(s.ReadFailures), s.Name)
		}
	})
	return &Targets{sets: r.Counter(prefix+"_sets_total",
		"Sets that reached a device, by outcome: applied, unchanged (no change needed), refused (the device was not changed), "+
			"rolled_back (failed and taken back), failed (the device is left changed), unknown (its effect is not known).", "target", "outcome")}
}

// Set counts a Set of the target with the outcome, one of the Set
// constants.
func (t *Targets) Set(target, outcome string) { t.sets.Inc(target, outcome) }
