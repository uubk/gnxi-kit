package gateway

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Generate writes each module of the kind as a file of its name.
func TestGenerate(t *testing.T) {
	dir := t.TempDir()
	if err := Generate(testKind, dir, false); err != nil {
		t.Fatal(err)
	}
	want, err := Modules(testKind)
	if err != nil {
		t.Fatal(err)
	}
	files, err := os.ReadDir(dir)
	// The configuration, the gateway's two, the state of a switch, and
	// the three areas.
	if err != nil || len(files) != len(want) || len(want) != 7 {
		t.Fatalf("%d files of %d modules, %v; want 7", len(files), len(want), err)
	}
	for _, m := range want {
		got, err := os.ReadFile(filepath.Join(dir, m.Module.Name+".yang"))
		if err != nil || string(got) != m.Text || !strings.HasPrefix(m.Text, "module "+m.Module.Name+" {") {
			t.Errorf("%s.yang: %v, or not the module", m.Module.Name, err)
		}
	}
}

// A module that changed since a release keeps no revision the release
// recorded: Generate refuses it and writes nothing. Between releases it
// records nothing.
func TestGenerateMovesRevisions(t *testing.T) {
	dir := t.TempDir()
	revisions := filepath.Join(dir, RevisionsFile)
	if err := os.WriteFile(revisions, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := Generate(testKind, dir, false); err != nil {
		t.Fatalf("Generate with an empty %s: %v", RevisionsFile, err)
	}
	if err := Generate(testKind, dir, true); err != nil {
		t.Fatal(err)
	}
	recorded, err := os.ReadFile(revisions)
	if err != nil {
		t.Fatal(err)
	}
	own := testKind.OwnModule()
	line := own.Name + " " + own.Revision + " "
	at := strings.Index(string(recorded), line)
	if at < 0 {
		t.Fatalf("%s lacks %q", recorded, line)
	}
	// Another hash under the same revision: the module changed since.
	end := at + strings.IndexByte(string(recorded[at:]), '\n')
	changed := string(recorded[:at]) + line + strings.Repeat("0", 64) + string(recorded[end:])
	if err := os.WriteFile(revisions, []byte(changed), 0o600); err != nil {
		t.Fatal(err)
	}
	module := filepath.Join(dir, own.Name+".yang")
	if err := os.Remove(module); err != nil {
		t.Fatal(err)
	}
	if err := Generate(testKind, dir, false); err == nil || !strings.Contains(err.Error(), own.Name) {
		t.Errorf("Generate after a change under the released revision: %v; want it refused", err)
	}
	if _, err := os.Stat(module); !os.IsNotExist(err) {
		t.Errorf("a refused Generate wrote %s: %v", module, err)
	}
	// Under another revision the change is taken, and without release the
	// record stays.
	earlier := strings.Replace(changed, line, own.Name+" 2000-01-01 ", 1)
	if err := os.WriteFile(revisions, []byte(earlier), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := Generate(testKind, dir, false); err != nil {
		t.Errorf("Generate after a change under a new revision: %v", err)
	}
	if got, _ := os.ReadFile(revisions); string(got) != earlier {
		t.Errorf("Generate without release wrote %s", RevisionsFile)
	}
}
