package gateway

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/uubk/gnxi-kit/v2/cli/conf"
	"github.com/uubk/gnxi-kit/v2/cli/device"
)

// Generated is a YANG module of a gateway, and its text.
type Generated struct {
	Module conf.Module
	Text   string
}

// Modules are the YANG modules of a gateway for k: that of the
// configuration from its grammar, the gateway's own from its flags, that
// of the state of a switch, and those of its areas of operational state.
func Modules(k *Kind) ([]Generated, error) {
	modules := []Generated{
		{k.Module(), conf.YANG(k.Module(), k.Grammar())},
		{k.OwnModule(), conf.DataYANG(k.OwnModule(), k.OwnGrammar())},
		{k.StatusModule(), conf.StateYANG(k.StatusModule(), StatusGrammar())},
		{k.StateModule(), device.StateYANG(k.StateModule(), k.Module().Name)},
	}
	for _, a := range k.areas() {
		var text strings.Builder
		if err := a.YANG(&text); err != nil {
			return nil, err
		}
		modules = append(modules, Generated{conf.Module{Name: a.Module, Revision: a.Revision}, text.String()})
	}
	return modules, nil
}

// Generate writes the YANG modules of a gateway for k into dir, each as
// <module>.yang. It refuses a module that changed under a revision
// RevisionsFile holds for it, and then writes nothing. With release it
// writes RevisionsFile anew, with the modules as they are.
func Generate(k *Kind, dir string, release bool) error {
	modules, err := Modules(k)
	if err != nil {
		return fmt.Errorf("generate: %w", err)
	}
	released, err := readRevisions(filepath.Join(dir, RevisionsFile))
	if err != nil {
		return fmt.Errorf("generate: %w", err)
	}
	var stale []string
	lines := make([]string, len(modules))
	for i, m := range modules {
		r := revision{m.Module.Revision, m.hash()}
		if b, ok := released[m.Module.Name]; ok && b.date == r.date && b.hash != r.hash {
			stale = append(stale, m.Module.Name)
		}
		lines[i] = m.Module.Name + " " + r.date + " " + r.hash
	}
	if len(stale) > 0 {
		return fmt.Errorf("generate: %s changed since the release %s records under the same revision; give each a new Revision",
			strings.Join(stale, ", "), RevisionsFile)
	}
	for _, m := range modules {
		if err := os.WriteFile(filepath.Join(dir, m.Module.Name+".yang"), []byte(m.Text), 0o644); err != nil {
			return fmt.Errorf("generate: %w", err)
		}
	}
	if !release {
		return nil
	}
	slices.Sort(lines)
	if err := os.WriteFile(filepath.Join(dir, RevisionsFile), []byte(strings.Join(lines, "\n")+"\n"), 0o644); err != nil {
		return fmt.Errorf("generate: %w", err)
	}
	return nil
}

// RevisionsFile names, per module, its revision and the hash of its text as
// they were released.
const RevisionsFile = "revisions.txt"

// hash is the SHA-256 of the text of g, in hex.
func (g Generated) hash() string {
	sum := sha256.Sum256([]byte(g.Text))
	return hex.EncodeToString(sum[:])
}

// revision is what RevisionsFile holds of a module.
type revision struct{ date, hash string }

// readRevisions reads path; a file that is not there holds no module.
func readRevisions(path string) (map[string]revision, error) {
	data, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	out := map[string]revision{}
	for _, l := range strings.Split(string(data), "\n") {
		f := strings.Fields(l)
		switch len(f) {
		case 0:
		case 3:
			out[f[0]] = revision{f[1], f[2]}
		default:
			return nil, fmt.Errorf("%s: %q is no line of a module, its revision and its hash", path, l)
		}
	}
	return out, nil
}
