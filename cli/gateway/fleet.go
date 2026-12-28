package gateway

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net/netip"
	"reflect"
	"slices"
	"strings"
	"sync"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/uubk/gnxi-kit/v2/auth"
	"github.com/uubk/gnxi-kit/v2/cli/conf"
	"github.com/uubk/gnxi-kit/v2/cli/gnmi"
	"github.com/uubk/gnxi-kit/v2/cli/gnoi"
	"github.com/uubk/gnxi-kit/v2/cli/internal/syslog"
	"github.com/uubk/gnxi-kit/v2/gnsi"
)

// gone answers a call of a target that a Set of the gateway changes or
// removes.
func gone(name string) *status.Status {
	return status.Newf(codes.Unavailable, "the target %q was changed or removed: call again", name)
}

// errStopping refuses a change of the gateway while it stops.
var errStopping = status.Error(codes.Unavailable, "the gateway is stopping")

// fleet serves the named targets and the gateway models.
type fleet struct {
	process Options
	m       *instruments
	// listener, where not nil, routes the syslog messages of the
	// switches; acct is told of the lines typed on them.
	listener *syslog.Listener
	acct     *gnsi.Accounting
	router   *gnmi.Router
	log      *slog.Logger
	// rotating tells whether a Credentialz rotation runs on a switch.
	rotating func(name string) bool

	// changing is held by the start, the change and the stop of the
	// targets, one at a time.
	changing sync.Mutex
	ctx      context.Context
	stopped  bool
	running  sync.WaitGroup
	// doc is the targets file in force, and read its bytes as the gateway
	// read or wrote them last.
	doc  targetsDoc
	read []byte

	mu      sync.RWMutex
	targets []*fleetTarget
	// own is the snapshot of the gateway's own model, replaced with
	// changed closed on each change.
	own     *gnmi.Snapshot
	changed chan struct{}
	// status is the snapshot of the status model, replaced with
	// statusChanged closed, by the holder of publishing.
	status        *gnmi.Snapshot
	statusChanged chan struct{}
	publishing    sync.Mutex
}

// fleetTarget is a target of the fleet: what the targets file states of it,
// and how it runs.
type fleetTarget struct {
	*Target
	o Options
	// what describes it in the log.
	what []any
	stop context.CancelFunc
	done chan struct{}
}

func newFleet(o Options, m *instruments, listener *syslog.Listener, acct *gnsi.Accounting, router *gnmi.Router, log *slog.Logger) *fleet {
	return &fleet{process: o, m: m, listener: listener, acct: acct, router: router, log: log,
		changed: make(chan struct{}), statusChanged: make(chan struct{})}
}

// load registers the targets and gateway models before they start.
func (f *fleet) load(ctx context.Context) error {
	f.doc, f.read = f.process.doc, f.process.read
	served := f.process.Targets
	made := f.newTargets(ctx, served)
	for i, o := range served {
		t, what, err := made[i].t, made[i].what, made[i].err
		if err == nil {
			err = f.route(t)
		}
		if err == nil {
			err = f.router.Add(t.name, t.server)
		}
		if err != nil {
			return fmt.Errorf("target %q: %w", o.Name, err)
		}
		ft := &fleetTarget{Target: t, o: o, what: what}
		f.m.add(t)
		f.targets = append(f.targets, ft)
	}
	tree, err := f.doc.tree()
	if err != nil {
		return err
	}
	f.own = &gnmi.Snapshot{Tree: tree, Time: time.Now()}
	f.publishStatus()
	f.router.Own(gnmi.NewServer(gnmi.Model{Root: f.process.Kind.OwnGrammar(), Module: f.process.Kind.OwnModule(), Source: ownSource{f}}, f.log,
		gnmi.Model{Root: StatusGrammar(), Module: f.process.Kind.StatusModule(), Source: statusSource{f}}))
	return nil
}

// route has the syslog messages of the senders of t reach it.
func (f *fleet) route(t *Target) error {
	if f.listener == nil || t.sw == nil {
		return nil
	}
	var err error
	t.syslog, err = f.listener.Route(t.senders, t.sw.Stale, t.log)
	return err
}

// start runs the targets until ctx ends or they are stopped.
func (f *fleet) start(ctx context.Context) {
	f.changing.Lock()
	defer f.changing.Unlock()
	f.ctx = ctx
	for _, t := range f.targets {
		f.run(t)
		f.announce(t)
	}
	f.running.Go(func() {
		tick := time.NewTicker(statusPoll)
		defer tick.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-tick.C:
				f.publishStatus()
			}
		}
	})
}

// run runs t. The caller holds changing.
func (f *fleet) run(t *fleetTarget) {
	ctx, stop := context.WithCancel(f.ctx)
	t.stop, t.done = stop, make(chan struct{})
	f.running.Go(func() {
		defer close(t.done)
		t.Run(ctx)
	})
}

// announce logs what t serves, and how its Sets are kept.
func (f *fleet) announce(t *fleetTarget) {
	t.log.Info("serving the target", t.what...)
	switch {
	case t.sw == nil:
	case t.o.Save:
		t.log.Warn("each Set the switch holds is saved with write memory: the saved configuration, which a reload boots, follows every change")
	default:
		t.log.Warn("no Set is saved: write memory is left to the operator, and a reload, a power loss or a guard reload that runs boots the saved configuration without the changes since")
	}
}

// stop has the targets stop once a change of them in progress ended, and
// waits for them: a change of a switch in progress runs to its end first.
// The context of start ends before.
func (f *fleet) stop() {
	f.changing.Lock()
	f.stopped = true
	f.changing.Unlock()
	f.running.Wait()
}

// count is the number of targets.
func (f *fleet) count() int {
	f.mu.RLock()
	defer f.mu.RUnlock()
	return len(f.targets)
}

// operations finds the switch a gNOI or gNSI call names by the rule of the
// router. A call that names none is for the gateway itself, which no call
// of these services works on; the gate decides first whether its caller
// may name the gateway.
func (f *fleet) operations(ctx context.Context, name string) (string, *gnoi.Target, error) {
	name, t, err := f.served(ctx, name)
	if err != nil {
		return "", nil, err
	}
	return name, t.Operations(), nil
}

// served finds the switch the call of ctx names with name, and returns the
// name it is served under. Its error carries a gRPC status.
func (f *fleet) served(ctx context.Context, name string) (string, *Target, error) {
	served, err := f.router.Resolve(ctx, name)
	if name == "" && (err == nil || status.Code(err) == codes.NotFound) {
		return "", nil, status.Errorf(codes.InvalidArgument, "the call names no switch: name one in the metadata %s; the targets are %s",
			auth.TargetKey, strings.Join(f.router.Reachable(ctx), ", "))
	}
	if err != nil {
		return "", nil, err
	}
	f.mu.RLock()
	defer f.mu.RUnlock()
	i := slices.IndexFunc(f.targets, func(t *fleetTarget) bool { return t.name == served })
	switch {
	case i < 0:
		return "", nil, status.Errorf(codes.NotFound, "the gateway serves no target %q", served)
	case f.targets[i].sw == nil:
		return "", nil, status.Errorf(codes.Unimplemented, "the target %q serves a configuration file, not a switch", served)
	}
	return served, f.targets[i].Target, nil
}

// ownSource is the gateway's own model as a gNMI source that takes
// changes: a change of the targets.
type ownSource struct{ f *fleet }

func (s ownSource) Current() (*gnmi.Snapshot, <-chan struct{}) {
	s.f.mu.RLock()
	defer s.f.mu.RUnlock()
	return s.f.own, s.f.changed
}

// Change makes the gateway serve the targets the edited tree lists, as
// change says.
func (s ownSource) Change(ctx context.Context, edit func(conf.Tree) (conf.Tree, error), then func(context.Context) error) (*gnmi.Snapshot, error) {
	f := s.f
	f.changing.Lock()
	defer f.changing.Unlock()
	if f.stopped || f.ctx == nil || f.ctx.Err() != nil {
		return nil, errStopping
	}
	snap, _ := s.Current()
	wanted, err := edit(snap.Tree)
	if err != nil {
		return nil, err
	}
	if err := f.change(ctx, wanted); err != nil {
		return nil, err
	}
	if err := then(ctx); err != nil {
		return nil, err
	}
	snap, _ = s.Current()
	return snap, nil
}

// busy says why t may not be changed or removed now, empty where it may:
// a reload that may be pending stays with the switch, and an install, a
// rotation of credentials and a probe run on the switch they started on.
// The switch of t is retired and its turn held, so none of them starts
// after the answer.
func (f *fleet) busy(t *fleetTarget) string {
	switch {
	case t.sw == nil:
		return ""
	case t.sw.Guarded():
		return "a reload may be pending on it"
	case t.dev.Copying != nil && t.dev.Copying():
		return "a file is being copied to it"
	case f.rotating(t.name):
		return "a rotation of its credentials runs"
	case t.probing.Load():
		return "a ping or a traceroute runs on it"
	}
	return ""
}

// change makes the gateway serve the targets of tree. It retires each
// switch removed or changed, refusing the calls that would start a change
// of it as Unavailable, waits for the change in progress on it, and refuses
// the Set where one is busy. It then writes the targets to the file, unless
// the file changed since the gateway read or wrote it, stops the targets
// removed or changed, and starts those added or changed. The caller holds
// changing.
func (f *fleet) change(ctx context.Context, tree conf.Tree) error {
	doc, err := wantedDoc(f.process.Kind, f.doc, tree)
	if err != nil {
		return status.Error(codes.InvalidArgument, err.Error())
	}
	opts, err := doc.options(f.process)
	if err != nil {
		return status.Error(codes.InvalidArgument, err.Error())
	}
	data, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return status.Error(codes.Internal, err.Error())
	}
	data = append(data, '\n')
	ownTree, err := doc.tree()
	if err != nil {
		return status.Error(codes.Internal, err.Error())
	}
	f.mu.RLock()
	old := map[string]*fleetTarget{}
	for _, t := range f.targets {
		old[t.name] = t
	}
	f.mu.RUnlock()
	next := make([]*fleetTarget, len(opts))
	var added []int
	for i, o := range opts {
		if t := old[o.Name]; t != nil && t.o.same(o) {
			next[i] = t
			continue
		}
		added = append(added, i)
	}
	addedOpts := make([]Options, len(added))
	var forgetKeys []string
	for j, i := range added {
		o := opts[i]
		previous := old[o.Name]
		if o.Reach.Target.HostKey != "" || previous != nil &&
			(previous.o.Reach.Target.Addr != o.Reach.Target.Addr || previous.o.Reach.Target.HostKey != "") {
			forgetKeys = append(forgetKeys, o.Name)
			// The candidate dialer must not capture a key that the Set drops.
			if key, ok := o.Reach.FirstUse.(keptKey); ok {
				key.fresh = true
				o.Reach.FirstUse = key
			}
		}
		addedOpts[j] = o
	}
	var started []*fleetTarget
	for j, b := range f.newTargets(ctx, addedOpts) {
		i := added[j]
		if b.err != nil {
			return status.Errorf(codes.InvalidArgument, "target %q: %v", opts[i].Name, b.err)
		}
		next[i] = &fleetTarget{Target: b.t, o: opts[i], what: b.what}
		started = append(started, next[i])
	}
	var stopped []*fleetTarget
	for _, t := range old {
		if !slices.Contains(next, t) {
			stopped = append(stopped, t)
		}
	}
	// A Set that changes no target and keeps their order leaves the file
	// as it is.
	changed, removed := doc.passwords.changed(f.doc.passwords)
	if f.read != nil && len(changed)+len(removed) == 0 && reflect.DeepEqual(ownTree, f.own.Tree) {
		return nil
	}
	if err := f.checkSenders(next); err != nil {
		return status.Error(codes.InvalidArgument, err.Error())
	}
	switch now, err := f.process.gatewayAt.Load(ctx); {
	case err != nil && !errors.Is(err, fs.ErrNotExist):
		return status.Errorf(codes.Internal, "the targets file cannot be read, nothing is changed: %v", err)
	case (err != nil) != (f.read == nil) || !bytes.Equal(now, f.read):
		return status.Error(codes.FailedPrecondition, "the targets file changed since the gateway read it: restart the gateway to serve it; nothing is changed")
	}
	// A refused Set serves the switches it retired again.
	kept := true
	defer func() {
		if kept {
			for _, t := range stopped {
				if t.sw != nil {
					t.sw.Retire(nil)
				}
			}
		}
	}()
	for _, t := range stopped {
		if t.sw == nil {
			continue
		}
		t.sw.Retire(gone(t.name))
		release, err := t.sw.Hold(ctx)
		if err != nil {
			return err
		}
		why := f.busy(t)
		release()
		if why != "" {
			return status.Errorf(codes.FailedPrecondition, "the target %q is not changed or removed while %s", t.name, why)
		}
	}
	if err := proveKeys(ctx, addedOpts, changed); err != nil {
		return err
	}
	// A caller that goes away does not cut the write short, which would leave
	// unknown what the targets file holds.
	write := context.WithoutCancel(ctx)
	secrets := f.process.at.Secrets
	if len(changed) > 0 {
		if secrets == nil {
			return status.Error(codes.FailedPrecondition, "passwords need -secrets")
		}
		if err := secrets.Save(write, changed); err != nil {
			return status.Errorf(codes.Internal, "writing device passwords: %v", err)
		}
	}
	if err := f.process.gatewayAt.Save(write, data); err != nil {
		return status.Errorf(codes.Internal, "the targets file cannot be written: %v", err)
	}
	if len(removed) > 0 {
		if err := secrets.Save(write, removed); err != nil {
			f.log.Warn("removing device passwords", "error", err)
		}
	}
	kept = false
	f.doc, f.read = doc, data
	auth.Logger(ctx, f.log).Info("a Set of the gateway changes its targets", "started", names(started), "stopped", names(stopped))
	var wg sync.WaitGroup
	for _, t := range stopped {
		t.log.Info("stopping the target: a Set of the gateway changes or removes it")
		wg.Go(func() { f.retire(t) })
	}
	wg.Wait()
	for _, t := range stopped {
		if !slices.ContainsFunc(next, func(n *fleetTarget) bool { return n.name == t.name }) {
			f.router.Retire(t.name, gone(t.name).Err())
			forgetKeys = append(forgetKeys, t.name)
		}
	}
	if err := f.process.hostKeys.forget(write, f.process.at.Settings, forgetKeys); err != nil {
		f.log.Warn("removing obsolete host keys", "error", err)
	}
	// gNOI finds a target in f.targets once the router serves it: the
	// targets are those of next before the router serves one added.
	f.mu.Lock()
	f.targets = next
	f.own = &gnmi.Snapshot{Tree: ownTree, Time: time.Now()}
	close(f.changed)
	f.changed = make(chan struct{})
	f.mu.Unlock()
	for _, t := range started {
		// checkSenders and the names of the router, which follow
		// f.targets, leave neither to fail.
		if err := f.route(t.Target); err != nil {
			panic(fmt.Sprintf("target %q: %v", t.name, err))
		}
		if old[t.name] != nil {
			err = f.router.Replace(t.name, t.server, gone(t.name).Err())
		} else {
			err = f.router.Add(t.name, t.server)
		}
		if err != nil {
			panic(err)
		}
		f.m.add(t.Target)
		f.run(t)
		f.announce(t)
	}
	f.publishStatus()
	return nil
}

func names(ts []*fleetTarget) []string {
	out := make([]string, len(ts))
	for i, t := range ts {
		out[i] = t.name
	}
	return out
}

// retire stops t, whose switch is retired, and frees what it held for the
// target after it.
func (f *fleet) retire(t *fleetTarget) {
	t.stop()
	<-t.done
	if t.syslog != nil {
		f.listener.Unroute(t.syslog)
	}
	f.m.remove(t.Target)
}

// checkSenders refuses targets of next that share a syslog sender, as the
// start does.
func (f *fleet) checkSenders(next []*fleetTarget) error {
	if f.listener == nil {
		return nil
	}
	of := map[netip.Addr]string{}
	for _, t := range next {
		for _, a := range t.senders {
			if other, ok := of[a.Unmap()]; ok && other != t.name {
				return fmt.Errorf("target %q: the syslog sender %v is that of the target %q too", t.name, a.Unmap(), other)
			}
			of[a.Unmap()] = t.name
		}
	}
	return nil
}
