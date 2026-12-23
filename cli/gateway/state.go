package gateway

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/uubk/gnxi-kit/v2/cli/oper"

	"github.com/uubk/gnxi-kit/v2/cli/gnmi"
	"github.com/uubk/gnxi-kit/v2/cli/session"
)

// minStateInterval is the shortest time between two reads of an area.
const minStateInterval = time.Second

// Values of -state that name no area.
const (
	stateAll  = "all"
	stateNone = "none"
)

// StateArea is an area of operational state to read, every interval; zero
// for the area's own.
type StateArea struct {
	Name     string
	Interval time.Duration
}

// StateAreas is the value of -state.
type StateAreas []StateArea

// AllAreas are the areas of state of k, each read at its own interval.
func AllAreas(k *Kind) StateAreas {
	var out StateAreas
	for _, a := range k.areas() {
		out = append(out, StateArea{Name: a.Name})
	}
	return out
}

// stateUsage lists the areas with their intervals.
func stateUsage(k *Kind) string {
	var parts []string
	for _, a := range k.areas() {
		parts = append(parts, fmt.Sprintf("%s (every %v)", a.Name, a.Every))
	}
	return strings.Join(parts, ", ")
}

func (s StateAreas) String() string {
	if len(s) == 0 {
		return stateNone
	}
	parts := make([]string, len(s))
	for i, a := range s {
		parts[i] = a.Name
		if a.Interval > 0 {
			parts[i] += "=" + a.Interval.String()
		}
	}
	return strings.Join(parts, ",")
}

// stateFlag is the flag -state of a target of kind.
type stateFlag struct {
	areas *StateAreas
	kind  *Kind
}

func (f stateFlag) String() string {
	if f.areas == nil {
		return stateNone
	}
	return f.areas.String()
}

func (f stateFlag) Set(v string) error {
	s := f.areas
	switch v {
	case stateAll:
		*s = AllAreas(f.kind)
		return nil
	case stateNone:
		*s = nil
		return nil
	}
	var out StateAreas
	for _, part := range strings.Split(v, ",") {
		name, every, timed := strings.Cut(strings.TrimSpace(part), "=")
		a := StateArea{Name: name}
		if timed {
			d, err := time.ParseDuration(every)
			if err != nil || d < minStateInterval {
				return fmt.Errorf("the interval %q of %s is not a duration of at least %v", every, name, minStateInterval)
			}
			a.Interval = d
		}
		out = append(out, a)
		if err := out.check(f.kind); err != nil {
			return err
		}
	}
	*s = out
	return nil
}

// operState is the pollers of the areas of operational state, and the
// session they share.
type operState struct {
	conn *oper.Conn
	// names are the areas of pollers, in their order.
	names   []string
	pollers []*oper.Poller
	models  []gnmi.Model
}

// check refuses a name that is no area, and one named twice.
func (s StateAreas) check(k *Kind) error {
	known := AllAreas(k)
	for i, a := range s {
		switch {
		case !slices.ContainsFunc(known, func(k StateArea) bool { return k.Name == a.Name }):
			return fmt.Errorf("%q is no area of state; the areas are %s", a.Name, known.String())
		case slices.ContainsFunc(s[:i], func(k StateArea) bool { return k.Name == a.Name }):
			return fmt.Errorf("the area %s is named twice", a.Name)
		}
	}
	return nil
}

// newOperState returns the pollers of areas, which read the switch over a
// session of their own, opened with dial: a read of the state never waits
// for a change of the configuration, nor a change for a read, and a state
// session that is lost leaves the other alone.
func newOperState(areas StateAreas, all []oper.Area, replies oper.Replies, dial func(context.Context) (io.ReadWriteCloser, error), sopts session.Options, log *slog.Logger) *operState {
	s := &operState{conn: oper.NewConn(dial, sopts, log, time.Now)}
	for _, a := range all {
		i := slices.IndexFunc(areas, func(k StateArea) bool { return k.Name == a.Name })
		if i < 0 {
			continue
		}
		p := oper.NewPoller(a, s.conn, replies, areas[i].Interval, log, time.Now)
		s.names = append(s.names, a.Name)
		s.pollers = append(s.pollers, p)
		s.models = append(s.models, gnmi.Model{StateSchema: a.Schema, Source: p})
	}
	return s
}

// run polls every area until ctx ends, then closes the session.
func (s *operState) run(ctx context.Context) {
	var wg sync.WaitGroup
	for _, p := range s.pollers {
		wg.Go(func() { p.Run(ctx) })
	}
	wg.Wait()
	s.conn.Close()
}
