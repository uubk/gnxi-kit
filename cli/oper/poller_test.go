package oper

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/uubk/gnxi-kit/v2/cli/conf"
)

// script is a Shower that answers with what answer returns.
type script struct {
	mu     sync.Mutex
	asked  int
	answer func(command string) (string, error)
}

func (s *script) Show(_ context.Context, command string) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.asked++
	return s.answer(command)
}

// logLines are the messages logged, one per line.
type logLines struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (l *logLines) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.Write(p)
}

func (l *logLines) count(part string) int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return strings.Count(l.buf.String(), part)
}

func (l *logLines) logger() *slog.Logger { return slog.New(slog.NewTextHandler(l, nil)) }

const (
	showPorts  = "show ports"
	showOwners = "show owners"
	portsOff   = "ports are off"
	unknownTo  = "Invalid input"
)

// testReplies are the answers of a switch that starts every error with
// "Error" or unknownTo.
var testReplies = Replies{
	Error:   func(l string) bool { return strings.HasPrefix(l, "Error") || strings.HasPrefix(l, unknownTo) },
	Unknown: func(l string) bool { return strings.HasPrefix(l, unknownTo) },
}

var testModule, testRoot = Module("test", "example", "2026-01-01", "ports", "Ports of a test switch.",
	List("port", "name", "A port", Leaf("name", Str), Leaf("vlan", VLAN), Leaf("owner", Str)))

// testArea reads "<name> <vlan>" lines of showPorts and "<name> <owner>"
// lines of showOwners.
func testArea() Area {
	return Area{Name: "ports", Schema: testModule, Every: time.Minute,
		Read: func(ctx context.Context, q Shower, _ conf.Tree) (conf.Tree, []string, error) {
			var b Builder
			var ports []conf.Tree
			port := testRoot.Child("port")
			err := testReplies.Parts(ctx, &b, q,
				Part{Command: showPorts, Read: func(text string) {
					for _, l := range Lines(text) {
						f := strings.Fields(l)
						if len(f) != 2 {
							if l != "" {
								b.Skip(l)
							}
							continue
						}
						e := conf.Tree{"name": f[0]}
						b.Put(e, port, "vlan", f[1])
						ports = append(ports, e)
					}
				}},
				Part{Command: showOwners, Read: func(text string) {
					for _, l := range Lines(text) {
						if f := strings.Fields(l); len(f) == 2 {
							if e := Entry(ports, "name", f[0]); e != nil {
								e["owner"] = f[1]
							}
						}
					}
				}})
			if err != nil {
				return nil, nil, err
			}
			if len(ports) == 0 && len(b.Skipped) == 1 && b.Skipped[0] == portsOff {
				return nil, nil, ErrUnconfigured
			}
			return conf.Tree{"port": ports}, b.Skipped, nil
		}}
}

func vlanOf(snap *Poller, name string) any {
	s, _ := snap.Current()
	if s == nil {
		return nil
	}
	ports, _ := s.Tree["port"].([]conf.Tree)
	if e := Entry(ports, "name", name); e != nil {
		return e["vlan"]
	}
	return nil
}

// A poll publishes the tree; a failure keeps it for withdrawAfter
// intervals and is logged once; the area is read again after it.
func TestPollerFailure(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	var fail error
	q := &script{answer: func(string) (string, error) { return "1/1 7\n", fail }}
	var log logLines
	p := NewPoller(testArea(), q, testReplies, time.Minute, log.logger(), func() time.Time { return now })
	if snap, _ := p.Current(); snap != nil {
		t.Fatal("data before the first poll")
	}
	_, changed := p.Current()
	if wait := p.poll(t.Context()); wait != time.Minute {
		t.Errorf("next poll in %v", wait)
	}
	select {
	case <-changed:
	default:
		t.Error("a publish does not close the channel")
	}
	first, _ := p.Current()
	if first == nil || first.Time != now || vlanOf(p, "1/1") != "7" {
		t.Fatalf("snapshot %+v", first)
	}

	fail = errors.New("connection closed")
	for range 3 {
		now = now.Add(time.Minute)
		p.poll(t.Context())
	}
	if snap, _ := p.Current(); snap != first {
		t.Error("the data is gone within three intervals of failures")
	}
	now = now.Add(time.Minute)
	p.poll(t.Context())
	if snap, _ := p.Current(); snap != nil {
		t.Error("the data is served after more than three intervals of failures")
	}
	if n := log.count("cannot read the state"); n != 1 {
		t.Errorf("the failure is logged %d times", n)
	}
	fail = nil
	p.poll(t.Context())
	if snap, _ := p.Current(); snap == nil || log.count("read again") != 1 {
		t.Error("the area is not read again")
	}
}

// An area the switch has no command for is served empty, said once, and
// asked again much later, also when it is polled before; one the switch
// does not run is asked again at the next poll. Lines left out are said
// once while they stay the same.
func TestPollerAbsentAndSkipped(t *testing.T) {
	var log logLines
	at := time.Unix(1_800_000_000, 0)
	now := func() time.Time { return at }
	unknown := &script{answer: func(string) (string, error) { return unknownTo + " -> ports\nType ? for a list\n", nil }}
	p := NewPoller(testArea(), unknown, testReplies, time.Second, log.logger(), now)
	for range 3 {
		if wait := p.poll(t.Context()); wait != unsupportedEvery {
			t.Errorf("an area the switch lacks is asked again in %v", wait)
		}
	}
	if snap, _ := p.Current(); snap == nil || len(snap.Tree) != 0 {
		t.Errorf("snapshot %+v; want an empty tree", snap)
	}
	if n := log.count("not served: not on this switch"); n != 1 || unknown.asked != 2 {
		t.Errorf("said %d times, asked %d times", n, unknown.asked)
	}
	at = at.Add(unsupportedEvery)
	if p.poll(t.Context()); unknown.asked != 4 || log.count("not served: not on this switch") != 1 {
		t.Errorf("after %v: asked %d times", unsupportedEvery, unknown.asked)
	}

	off := &script{answer: func(string) (string, error) { return portsOff + "\n", nil }}
	p = NewPoller(testArea(), off, testReplies, time.Second, log.logger(), now)
	for range 3 {
		if wait := p.poll(t.Context()); wait != time.Second {
			t.Errorf("an area the switch does not run is asked again in %v", wait)
		}
	}
	if snap, _ := p.Current(); snap == nil || len(snap.Tree) != 0 || log.count("not served: not configured") != 1 {
		t.Errorf("snapshot %+v, said %d times", snap, log.count("not served: not configured"))
	}

	odd := &script{answer: func(command string) (string, error) {
		if command == showPorts {
			return "1/1 7\nwhat is this 17\n1/2 9000\n", nil
		}
		return "", nil
	}}
	p = NewPoller(testArea(), odd, testReplies, time.Second, log.logger(), now)
	for range 3 {
		p.poll(t.Context())
	}
	if n := log.count("left out"); n != 1 || log.count("what is this N") != 1 || log.count(`port vlan \"N\"`) != 1 {
		t.Errorf("lines left out are said %d times:\n%s", n, log.buf.String())
	}
	if vlanOf(p, "1/1") != "7" || vlanOf(p, "1/2") != nil {
		t.Errorf("vlans %v and %v", vlanOf(p, "1/1"), vlanOf(p, "1/2"))
	}
}

// A command of an area that the switch does not know is said once, not as
// output that does not fit, and asked again much later; the rest of the
// area is served. Another refusal is said as left out.
func TestPollerUnknownCommand(t *testing.T) {
	var log logLines
	clock := time.Unix(1_800_000_000, 0)
	asked := map[string]int{}
	owners := unknownTo + " -> " + showOwners + "\nType ? for a list\n"
	q := &script{answer: func(command string) (string, error) {
		asked[command]++
		if command == showPorts {
			return "1/1 7\n", nil
		}
		return owners, nil
	}}
	p := NewPoller(testArea(), q, testReplies, time.Minute, log.logger(), func() time.Time { return clock })
	for range 3 {
		if wait := p.poll(t.Context()); wait != time.Minute {
			t.Errorf("next poll in %v", wait)
		}
		clock = clock.Add(time.Minute)
	}
	if vlanOf(p, "1/1") != "7" {
		t.Errorf("vlan %v", vlanOf(p, "1/1"))
	}
	if asked[showOwners] != 1 || asked[showPorts] != 3 {
		t.Errorf("asked %v", asked)
	}
	if n := log.count("does not know commands"); n != 1 || log.count(showOwners+";") != 0 || log.count("commands=\""+showOwners+"\"") != 1 || log.count("level=WARN") != 0 {
		t.Errorf("said %d times:\n%s", n, log.buf.String())
	}
	clock = clock.Add(unsupportedEvery)
	if p.poll(t.Context()); asked[showOwners] != 2 || log.count("does not know commands") != 1 {
		t.Errorf("after %v: asked %v", unsupportedEvery, asked)
	}

	owners = "Error: owners are busy\n"
	clock = clock.Add(unsupportedEvery)
	p.poll(t.Context())
	if log.count("does not fit the model") != 1 || log.count("Error: owners are busy") != 1 {
		t.Errorf("a refusal is not said as left out:\n%s", log.buf.String())
	}
}

// Run polls until its context ends.
func TestPollerRun(t *testing.T) {
	q := &script{answer: func(string) (string, error) { return "1/1 7\n", nil }}
	a := testArea()
	a.Every = time.Millisecond
	p := NewPoller(a, q, testReplies, 0, slog.New(slog.DiscardHandler), time.Now)
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() { p.Run(ctx); close(done) }()
	for {
		q.mu.Lock()
		n := q.asked
		q.mu.Unlock()
		if n >= 6 {
			break
		}
		time.Sleep(time.Millisecond)
	}
	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("Run does not stop")
	}
}

// A panic in the read of an area is a failed read, logged with its stack.
func TestPollerPanic(t *testing.T) {
	var log logLines
	a := testArea()
	a.Read = func(context.Context, Shower, conf.Tree) (conf.Tree, []string, error) {
		var w []string
		return conf.Tree{"x": w[1]}, nil, nil
	}
	p := NewPoller(a, &script{}, testReplies, time.Minute, log.logger(), time.Now)
	if wait := p.poll(t.Context()); wait > redialAfter {
		t.Errorf("next poll in %v; want a retry", wait)
	}
	if snap, _ := p.Current(); snap != nil || log.count("panic reading the area") != 1 || log.count("cannot read the state") != 1 {
		t.Errorf("snapshot %+v; log:\n%s", snap, log.buf.String())
	}
}

// A time worked out from how long ago stays the one served while it moves
// by the seconds the switch rounds to.
func TestSteadyEpoch(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	for _, c := range []struct {
		ago  time.Duration
		was  any
		want string
	}{
		{time.Hour, nil, "1799996400"},
		{time.Hour, "1799996403", "1799996403"},
		{time.Hour, "1799996395", "1799996395"},
		{time.Hour, "1799996406", "1799996400"},
		{time.Hour, "soon", "1799996400"},
	} {
		if got := SteadyEpoch(now, c.ago, c.was); got != c.want {
			t.Errorf("SteadyEpoch(%v, %v) = %s, want %s", c.ago, c.was, got, c.want)
		}
	}
}
