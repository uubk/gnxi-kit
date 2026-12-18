// Package schematest validates generated YANG modules.
package schematest

import (
	"github.com/uubk/gnxi-kit/v2/schema"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func Validate(t *testing.T, s *schema.Schema) {
	t.Helper()
	yanglint, err := exec.LookPath("yanglint")
	if err != nil {
		t.Skip("yanglint is not installed")
	}
	file := filepath.Join(t.TempDir(), s.Module+".yang")
	f, err := os.Create(file)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.YANG(f); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command(yanglint, file).CombinedOutput(); err != nil || len(out) > 0 {
		t.Errorf("yanglint: %v\n%s", err, out)
	}
}
