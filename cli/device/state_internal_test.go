package device

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/uubk/gnxi-kit/v2/cli/conf"
	"github.com/uubk/gnxi-kit/v2/cli/gnmi"
)

// statementRE finds the data nodes of a YANG module and the braces that
// nest them.
var statementRE = regexp.MustCompile(`(?m)^\s*(container|list|leaf-list|leaf)\s+([a-z0-9-]+)\s*\{|[{}]`)

// yangNodes lists the data nodes of the module text as paths.
func yangNodes(text string) []string {
	var out, stack []string
	for _, m := range statementRE.FindAllStringSubmatch(text, -1) {
		switch {
		case m[1] != "":
			stack = append(stack, m[2])
			names := slices.DeleteFunc(slices.Clone(stack), func(s string) bool { return s == "" })
			out = append(out, "/"+strings.Join(names, "/"))
		case m[0] == "{":
			stack = append(stack, "")
		default:
			stack = stack[:len(stack)-1]
		}
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// grammarNodes lists the nodes below n as paths.
func grammarNodes(n *conf.Node, at string) []string {
	var out []string
	for _, c := range n.Children {
		p := at + "/" + c.Name
		out = append(out, p)
		out = append(out, grammarNodes(c, p)...)
	}
	return out
}

func testModule() conf.Module { return StateModule("test-gnmi", "tests", "example") }

// testGrammar is a configuration with a setting that waits for a reload
// and a secret.
func testGrammar() *conf.Node {
	root, err := conf.Compile(conf.Container("test", "",
		conf.Leaf("hostname", "hostname {}", conf.String), conf.Leaf("limit", "limit {}", conf.Uint(1, 9000), conf.Reload()),
		conf.Leaf("key", "key {}", conf.Key, conf.Secret("7 *****"))))
	if err != nil {
		panic(err)
	}
	return root
}

// The module holds the nodes of StateGrammar, and no others, and no
// placeholder.
func TestStateGrammarIsTheModule(t *testing.T) {
	m := testModule()
	text := StateYANG(m, "test-config")
	for _, want := range []string{"module test-gnmi-state {", `namespace "urn:example:test-gnmi-state";`, "prefix tests;",
		`organization "example";`, "revision " + m.Revision + ";", "the test-gnmi gateway", "(module test-config)"} {
		if !strings.Contains(text, want) {
			t.Errorf("the module lacks %q", want)
		}
	}
	if strings.Contains(text, "@") {
		t.Error("the module holds a placeholder")
	}
	root := StateGrammar()
	want := append([]string{"/" + root.Name}, grammarNodes(root, "/"+root.Name)...)
	slices.Sort(want)
	if got := yangNodes(text); !slices.Equal(got, want) {
		t.Errorf("the module has the nodes\n%s\nthe grammar\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

// A state tree with every leaf set is valid data of the module.
func TestStateValidatesAgainstYANG(t *testing.T) {
	yanglint, err := exec.LookPath("yanglint")
	if err != nil {
		t.Skip("yanglint is not installed")
	}
	root := testGrammar()
	now := time.Now()
	running, _ := conf.Parse(root, "limit 3000\nkey 6 changed\n")
	saved, _ := conf.Parse(root, "limit 2000\n")
	s := New(root, Options{})
	s.snap = &gnmi.Snapshot{Tree: running, Time: now}
	s.saved, s.savedAt, s.baseline = saved, now, saved
	s.staleAt, s.staleSince, s.boot, s.unparsed = now, now, now.Add(-time.Hour), []string{"\x00a", "\x00b"}
	s.guard = guard{status: guardScheduled, until: now.Add(time.Hour)}
	s.written = writtenSecrets{"/test/key": {Digest: digest("k"), Printed: "6 written"}}
	tree := s.stateTree()
	if p, _ := tree[stReload].(conf.Tree)[stPending].([]string); len(p) != 1 {
		t.Fatalf("pending %v; want one setting", p)
	}
	changed := func(tree conf.Tree) []string {
		c, _ := tree[stSecrets].(conf.Tree)[stChanged].([]string)
		return c
	}
	if c := changed(tree); !slices.Equal(c, []string{"/test/key"}) {
		t.Fatalf("changed secrets %v; want /test/key", c)
	}
	s.written = writtenSecrets{"/test/key": {Digest: digest("k"), Printed: "6 changed"}}
	if c := changed(s.stateTree()); c != nil {
		t.Fatalf("changed secrets %v while the switch prints what was written; want none", c)
	}
	data, err := conf.MarshalJSON(testModule(), StateGrammar(), tree)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	module, file := filepath.Join(dir, testModule().Name+".yang"), filepath.Join(dir, "state.json")
	if err := os.WriteFile(module, []byte(StateYANG(testModule(), "test-config")), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, data, 0o600); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command(yanglint, module, file).CombinedOutput(); err != nil {
		t.Fatalf("yanglint: %v\n%s\n%s", err, out, data)
	}
}

// A line the grammar has no command for, in the running configuration and
// not in the saved one, makes the two differ.
func TestSavedDiffersByUnparsedLines(t *testing.T) {
	root := testGrammar()
	text := "hostname sw\n"
	running, unparsed := conf.Parse(root, text+"no such command\n")
	saved, savedUnparsed := conf.Parse(root, text)
	s := New(root, Options{})
	s.snap, s.unparsed = &gnmi.Snapshot{Tree: running, Time: time.Now()}, unparsedLines(unparsed)
	s.saved, s.savedUnparsed = saved, unparsedLines(savedUnparsed)
	if !s.derive().differs {
		t.Error("the configurations do not differ")
	}
	s.savedUnparsed = s.unparsed
	s.derived = derived{}
	if s.derive().differs {
		t.Error("the configurations differ with the same lines")
	}
}

// A guard reload is taken to be pending until its time has passed.
func TestGuarded(t *testing.T) {
	now := time.Now()
	cases := []struct {
		until time.Time
		want  bool
	}{
		{time.Time{}, false},
		{now.Add(time.Minute), true},
		{now, false},
		{now.Add(-time.Second), false},
	}
	s := New(nil, Options{})
	for _, c := range cases {
		s.guard = guard{status: guardPending, until: c.until}
		if got := s.guarded(now); got != c.want {
			t.Errorf("until %v: %t; want %t", c.until.Sub(now), got, c.want)
		}
	}
}
