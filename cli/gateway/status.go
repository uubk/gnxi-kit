package gateway

import (
	"reflect"
	"slices"
	"strconv"
	"time"

	"github.com/uubk/gnxi-kit/v2/cli/device"

	"github.com/uubk/gnxi-kit/v2/cli/oper"

	"github.com/uubk/gnxi-kit/v2/cli/conf"
	"github.com/uubk/gnxi-kit/v2/cli/gnmi"
)

// StatusModule names the YANG module of how the gateway stands with each
// target: <name>-gateway-oper.
func (k *Kind) StatusModule() conf.Module {
	return conf.Module{
		Name:         k.Name + "-gateway-oper",
		Namespace:    "urn:" + k.Organization + ":" + k.Name + "-gateway-oper",
		Prefix:       k.Prefix + "gs",
		Organization: k.Organization,
		Description: "How an " + k.Name + " gateway stands with each target it serves: what it holds of it and how its reads go. " +
			"The gateway serves the module as the empty target, beside " + k.Name + "-gateway, and updates it within a second; " +
			"it asks no switch for it.",
		Revision: "2026-12-07",
	}
}

// Names of the nodes of the status model.
const (
	stTop             = "gateway-oper"
	stReachable       = "reachable"
	stSince           = "since"
	stError           = "error"
	stSoftwareVersion = "software-version"
	stConfigTime      = "config-time"
	stReadFailures    = "read-failures"
	stKind            = "kind"
	stStaleNode       = "stale"
	stSession         = "session"
	stGuardNode       = "guard"
	stSavedDiffers    = "saved-differs"
	stArea            = "area"
	stAreaStatus      = "status"
	stReadTime        = "read-time"
	stSkipped         = "skipped"
	stHostKey         = "host-key"

	kindSwitch = "switch"
	kindFile   = "file"
)

// statusPoll is how often the status model is worked out again.
const statusPoll = time.Second

// StatusGrammar is the grammar of the status model. Its nodes have no
// command.
func StatusGrammar() *conf.Node {
	leaf := func(name string, t *conf.Type, doc string) *conf.Node { return conf.Leaf(name, "", t, conf.Doc(doc)) }
	flag := func(name, doc string) *conf.Node { return conf.Bool(name, "", false, conf.Doc(doc)) }
	return conf.Container(stTop, "", conf.List(ownTarget, "", flagName,
		conf.Doc("The targets the gateway serves, in the order of gateway.json."),
		leaf(flagName, conf.String, "The name a request gives as its target."),
		flag(stReachable, "Whether the last read of the target's configuration worked."),
		leaf(stSince, conf.DateAndTime, "When reachable last changed; absent before the first read ends."),
		leaf(stError, conf.String, "Why the last read failed; absent while reachable."),
		leaf(stSoftwareVersion, conf.String, "The software the device reports; absent until known."),
		leaf(stConfigTime, conf.DateAndTime, "When the configuration served was read; absent until one is read."),
		leaf(stReadFailures, conf.Uint64, "How many periodic configuration reads failed since the target started."),
		leaf(stKind, conf.Enum(kindSwitch, kindFile), "Whether the target is a switch or a configuration file."),
		flag(stStaleNode, "A switch: whether it was said to have changed since the configuration served was read."),
		flag(stSession, "A switch: whether a session on it is open."),
		leaf(stGuardNode, conf.Enum(device.GuardStatuses()...), "A switch: the status of its reload guard, which /gateway/reload/guard of the switch tells in full."),
		flag(stSavedDiffers, "A switch: whether its saved configuration differs from the running one; absent until both are read."),
		leaf(stHostKey, conf.String, "A switch whose host key gateway.json names none of: the key it presented first, as a line of authorized_keys, "+
			"which the gateway checks it against until the target is removed; absent until the switch is first reached."),
		conf.List(stArea, "", flagName,
			conf.Doc("A switch: the areas of operational state the gateway reads."),
			leaf(flagName, conf.String, "The name of the area, as the state flag names it."),
			leaf(stAreaStatus, conf.Enum(oper.Statuses()...), "Whether the area is served; unconfigured where the switch does not run it, "+
				"unsupported where it has no command for it, unread where no data is held: none read yet, or withdrawn after failed reads."),
			leaf(stReadTime, conf.DateAndTime, "When the area was last read without a failure; absent before that."),
			leaf(stReadFailures, conf.Counter64, "How many reads of the area failed since the target started."),
			leaf(stSkipped, conf.Uint32, "How many kinds of output the last read left out as not fitting the model."),
		),
	))
}

// reading is how the configuration reads of a target stand.
type reading struct {
	reachable bool
	since     time.Time
	lastRead  time.Time
	err       string
	failures  uint64
}

func readingOf(t *Target) reading {
	if t.sw != nil {
		st := t.sw.Stats()
		return reading{reachable: st.Reachable, since: st.Since, err: st.ReadError, failures: uint64(st.ReadFailures)}
	}
	if src, ok := t.source.(*gnmi.FileSource); ok {
		st := src.Stats()
		return reading{reachable: st.Reachable, since: st.Since, lastRead: st.LastRead, err: st.Error, failures: st.ReadFailures}
	}
	return reading{}
}

// statusTree is the tree of the status model for targets, whose host keys
// kept keys holds.
func statusTree(targets []*fleetTarget, keys *hostKeys) conf.Tree {
	entries := make([]conf.Tree, 0, len(targets))
	for _, t := range targets {
		e := conf.Tree{flagName: t.name, stKind: kindFile}
		r := readingOf(t.Target)
		if !r.since.IsZero() {
			e[stReachable] = r.reachable
			e[stSince] = r.since.UTC().Format(time.RFC3339Nano)
		}
		if r.err != "" {
			e[stError] = r.err
		}
		e[stReadFailures] = strconv.FormatUint(r.failures, 10)
		if snap, _ := t.source.Current(); snap != nil {
			at := r.lastRead
			if at.IsZero() {
				at = snap.Time
			}
			e[stConfigTime] = at.UTC().Format(time.RFC3339Nano)
		}
		if t.sw != nil {
			st := t.sw.Stats()
			e[stKind], e[stStaleNode], e[stSession], e[stGuardNode] = kindSwitch, st.Stale, st.Up, st.Guard
			if st.Software != "" {
				e[stSoftwareVersion] = st.Software
			}
			if st.SavedKnown {
				e[stSavedDiffers] = st.SavedDiffers
			}
			if k := keys.get(t.name); k != "" {
				e[stHostKey] = k
			}
		}
		if t.oper != nil {
			areas := make([]conf.Tree, len(t.oper.pollers))
			for i, p := range t.oper.pollers {
				st := p.Stats()
				a := conf.Tree{flagName: t.oper.names[i], stAreaStatus: st.Status,
					stReadFailures: strconv.FormatInt(st.Failures, 10), stSkipped: strconv.Itoa(st.Skipped)}
				if !st.ReadTime.IsZero() {
					a[stReadTime] = st.ReadTime.UTC().Format(time.RFC3339Nano)
				}
				areas[i] = a
			}
			e[stArea] = areas
		}
		entries = append(entries, e)
	}
	return conf.Tree{ownTarget: entries}
}

// publishStatus replaces the status model where it changed. It asks the
// switches outside mu, which gNOI and the gateway's own model wait for,
// and one at a time, so none publishes an older status over a newer one.
func (f *fleet) publishStatus() {
	f.publishing.Lock()
	defer f.publishing.Unlock()
	f.mu.RLock()
	targets := slices.Clone(f.targets)
	last := f.status
	f.mu.RUnlock()
	tree := statusTree(targets, f.process.hostKeys)
	if last != nil && reflect.DeepEqual(tree, last.Tree) {
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.status = &gnmi.Snapshot{Tree: tree, Time: time.Now()}
	close(f.statusChanged)
	f.statusChanged = make(chan struct{})
}

// statusSource is the status model as a gNMI source.
type statusSource struct{ f *fleet }

func (s statusSource) Current() (*gnmi.Snapshot, <-chan struct{}) {
	s.f.mu.RLock()
	defer s.f.mu.RUnlock()
	return s.f.status, s.f.statusChanged
}
