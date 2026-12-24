// Package gatewaytest holds what the tests of the gateways of all kinds of
// switches share.
package gatewaytest

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/uubk/gnxi-kit/v2/cli/gateway"
)

// YANGCurrent fails t unless the YANG modules in dir are what a gateway for
// k generates, and what the last release recorded there lets them generate
// as they are. It validates the gateway's own modules with yanglint, and
// skips t at its end where that is not installed.
func YANGCurrent(t *testing.T, k *gateway.Kind, dir string) {
	t.Helper()
	modules, err := gateway.Modules(k)
	if err != nil {
		t.Fatal(err)
	}
	yanglint, lintErr := exec.LookPath("yanglint")
	own := map[string]bool{k.OwnModule().Name: true, k.StatusModule().Name: true}
	for _, m := range modules {
		file := filepath.Join(dir, m.Module.Name+".yang")
		want, err := os.ReadFile(file)
		if err != nil {
			t.Errorf("%v; run bazel run //:generate", err)
			continue
		}
		if m.Text != string(want) {
			t.Errorf("%s is not what the gateway generates; run bazel run //:generate", file)
		}
		if lintErr != nil || !own[m.Module.Name] {
			continue
		}
		if out, err := exec.Command(yanglint, file).CombinedOutput(); err != nil || len(out) > 0 {
			t.Errorf("yanglint %s: %v\n%s", file, err, out)
		}
	}
	if released, err := os.ReadFile(filepath.Join(dir, gateway.RevisionsFile)); err == nil {
		tmp := t.TempDir()
		if err := os.WriteFile(filepath.Join(tmp, gateway.RevisionsFile), released, 0o600); err != nil {
			t.Fatal(err)
		}
		if err := gateway.Generate(k, tmp, false); err != nil {
			t.Errorf("against %s: %v", filepath.Join(dir, gateway.RevisionsFile), err)
		}
	}
	if lintErr != nil {
		t.Skip("yanglint is not installed")
	}
}
