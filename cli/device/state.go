package device

import (
	_ "embed"
	"math"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/uubk/gnxi-kit/v2/cli/conf"
	"github.com/uubk/gnxi-kit/v2/cli/gnmi"
	"github.com/uubk/gnxi-kit/v2/cli/plan"
)

// revision is the revision of the state module.
const revision = "2026-12-27"

// StateModule names the YANG module of the state tree of a gateway called
// name, as "icx-gnmi", of organization: <name>-state, with prefix.
func StateModule(name, prefix, organization string) conf.Module {
	return conf.Module{
		Name:         name + stateSuffix,
		Namespace:    "urn:" + organization + ":" + name + stateSuffix,
		Prefix:       prefix,
		Organization: organization,
		Revision:     revision,
	}
}

// stateSuffix ends the name of the state module after that of its gateway.
const stateSuffix = "-state"

//go:embed state.yang
var stateYANG string

// StateYANG is the text of the state module m of a gateway whose
// configuration the module config holds.
func StateYANG(m conf.Module, config string) string {
	return strings.NewReplacer(
		"@module@", m.Name, "@namespace@", m.Namespace, "@prefix@", m.Prefix, "@organization@", m.Organization,
		"@revision@", m.Revision, "@gateway@", strings.TrimSuffix(m.Name, stateSuffix), "@config@", config,
	).Replace(stateYANG)
}

// Guard statuses.
const (
	// GuardNone is no reload scheduled.
	GuardNone = "none"
	// guardArmed is a guard reload scheduled for the change in progress.
	guardArmed = "armed"
	// guardPending is a guard reload a failed change left scheduled.
	guardPending = "pending"
	// guardScheduled is a reload "show reload" tells of that this run did
	// not schedule: one of an earlier run, or of others.
	guardScheduled = "scheduled"
	// guardRequested is a reload a client asked for with Reboot.
	guardRequested = "requested"
)

// Names of the nodes of the state tree.
const (
	stCache      = "cache"
	stSaved      = "saved"
	stReload     = "reload"
	stGuard      = "guard"
	stReadTime   = "read-time"
	stExpiry     = "expiry-time"
	stStale      = "stale"
	stStaleTime  = "stale-time"
	stUnparsed   = "unparsed-lines"
	stDiffers    = "differs"
	stBootTime   = "boot-time"
	stPending    = "pending"
	stStatus     = "status"
	stReloadTime = "reload-time"
	stSave       = "save"
	stControl    = "control"
	stSecrets    = "secrets"
	stChanged    = "changed"
)

// StateGrammar is the grammar of the state tree: what the gateway knows of
// the switch beside its running configuration. Its nodes have no command.
func StateGrammar() *conf.Node {
	return conf.Container("gateway", "",
		conf.Container(stCache, "",
			conf.Leaf(stReadTime, "", conf.String),
			conf.Leaf(stExpiry, "", conf.String),
			conf.Bool(stStale, "", false),
			conf.Leaf(stStaleTime, "", conf.String),
			conf.Leaf(stUnparsed, "", conf.Uint(0, math.MaxUint32)),
		),
		conf.Container(stSaved, "",
			conf.Leaf(stReadTime, "", conf.String),
			conf.Bool(stDiffers, "", false),
			conf.Bool(stSave, "", false),
		),
		conf.Container(stReload, "",
			conf.Leaf(stBootTime, "", conf.String),
			conf.LeafList(stPending, "", conf.String),
			conf.Container(stGuard, "",
				conf.Leaf(stStatus, "", conf.Enum(GuardNone, guardArmed, guardPending, guardScheduled, guardRequested)),
				conf.Leaf(stReloadTime, "", conf.String),
			),
		),
		conf.Container(stSecrets, "",
			conf.LeafList(stChanged, "", conf.String),
		),
		// What a Set asks the gateway to do; it holds no data.
		conf.Container(stControl, "",
			conf.Bool(stSave, "", false),
		),
	)
}

// SavePath is the path of the leaf below the top container of the state
// tree that a Set writes true to, to have the running configuration saved.
func SavePath() []string { return []string{stControl, stSave} }

// State is the source of the state tree, whose grammar is StateGrammar.
func (s *Switch) State() gnmi.Source { return stateSource{s} }

type stateSource struct{ s *Switch }

func (st stateSource) Current() (*gnmi.Snapshot, <-chan struct{}) {
	st.s.mu.Lock()
	defer st.s.mu.Unlock()
	return st.s.state, st.s.stateChanged
}

// stamp writes t as a YANG date-and-time.
func stamp(t time.Time) string { return t.UTC().Format(time.RFC3339Nano) }

// derived is what the state tree tells from comparing configurations,
// worked out again only when one of them is replaced.
type derived struct {
	snap            *gnmi.Snapshot
	saved, baseline conf.Tree
	written         writtenSecrets
	differs         bool
	pending         []string
	changedSecrets  []string
}

// derive works out derived for the configurations known. Called with mu
// held.
func (s *Switch) derive() derived {
	d := s.derived
	same := func(a, b conf.Tree) bool {
		return reflect.ValueOf(a).UnsafePointer() == reflect.ValueOf(b).UnsafePointer()
	}
	sameWritten := reflect.ValueOf(d.written).UnsafePointer() == reflect.ValueOf(s.written).UnsafePointer()
	if d.snap == s.snap && same(d.saved, s.saved) && same(d.baseline, s.baseline) && sameWritten {
		return d
	}
	d = derived{snap: s.snap, saved: s.saved, baseline: s.baseline, written: s.written}
	if s.snap != nil {
		d.changedSecrets = s.changedSecrets(s.snap.Tree)
	}
	if s.snap != nil && s.saved != nil {
		d.differs = len(plan.Verify(s.root, s.saved, s.snap.Tree)) > 0 || !slices.Equal(s.unparsed, s.savedUnparsed)
	}
	if s.snap != nil && s.baseline != nil {
		d.pending = awaitingReload(s.root, s.baseline, s.snap.Tree)
	}
	s.derived = d
	return d
}

// updateState publishes the state tree if it changed. Called with mu held.
func (s *Switch) updateState() { s.updateStateAt(time.Now()) }

// updateStateAt publishes the state tree as of at if it changed. Called
// with mu held.
func (s *Switch) updateStateAt(at time.Time) {
	tree := s.stateTree()
	if s.state != nil && reflect.DeepEqual(s.state.Tree, tree) {
		return
	}
	s.state = &gnmi.Snapshot{Tree: tree, Time: at}
	if s.stateChanged != nil {
		close(s.stateChanged)
	}
	s.stateChanged = make(chan struct{})
}

// stateTree is the state as a tree of StateGrammar. Called with mu held.
func (s *Switch) stateTree() conf.Tree {
	cache := conf.Tree{stStale: !s.staleSince.IsZero()}
	if !s.staleSince.IsZero() {
		cache[stStaleTime] = stamp(s.staleSince)
	}
	saved := conf.Tree{stSave: s.opts.Save}
	reload := conf.Tree{}
	secrets := conf.Tree{}
	if s.snap != nil {
		d := s.derive()
		if len(d.changedSecrets) > 0 {
			secrets[stChanged] = d.changedSecrets
		}
		cache[stReadTime] = stamp(s.snap.Time)
		cache[stExpiry] = stamp(s.snap.Time.Add(s.opts.MaxAge))
		cache[stUnparsed] = strconv.Itoa(len(s.unparsed))
		if s.saved != nil {
			saved[stDiffers] = d.differs
		}
		if len(d.pending) > 0 {
			reload[stPending] = d.pending
		}
	}
	if !s.savedAt.IsZero() {
		saved[stReadTime] = stamp(s.savedAt)
	}
	if !s.boot.IsZero() {
		reload[stBootTime] = stamp(s.boot)
	}
	guard := conf.Tree{stStatus: s.guard.status}
	if s.guard.status != GuardNone {
		guard[stReloadTime] = stamp(s.guard.until)
	}
	reload[stGuard] = guard
	return conf.Tree{stCache: cache, stSaved: saved, stReload: reload, stSecrets: secrets}
}

// awaitingReload lists, as gNMI paths, the settings of running that differ
// from baseline below a node marked Reload.
func awaitingReload(root *conf.Node, baseline, running conf.Tree) []string {
	var out []string
	for _, ch := range conf.Diff(root, baseline, running) {
		if keyLeaf(ch.Path) || !needsReload(root, ch.Path) {
			continue
		}
		out = append(out, "/"+root.Name+conf.FormatPath(ch.Path))
	}
	return out
}

// keyLeaf reports whether path names a key leaf of a list entry.
func keyLeaf(path []conf.PathElem) bool {
	if len(path) < 2 {
		return false
	}
	_, ok := path[len(path)-2].Keys[path[len(path)-1].Name]
	return ok
}

// needsReload reports whether a node on path is marked Reload.
func needsReload(root *conf.Node, path []conf.PathElem) bool {
	n := root
	for _, e := range path {
		if n = n.Child(e.Name); n == nil {
			return false
		}
		if n.Reload {
			return true
		}
	}
	return false
}
