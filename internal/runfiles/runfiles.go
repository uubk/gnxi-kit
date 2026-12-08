// Package runfiles finds the files Bazel gives a test or a program it runs.
package runfiles

import (
	"fmt"
	"os"
	"path/filepath"
)

// Dir returns the directory of this process's runfiles.
func Dir() (string, error) {
	for _, v := range []string{"RUNFILES_DIR", "TEST_SRCDIR"} {
		if dir := os.Getenv(v); dir != "" {
			return dir, nil
		}
	}
	exe, err := os.Executable()
	if err != nil {
		return "", fmt.Errorf("find the runfiles: %w", err)
	}
	return exe + ".runfiles", nil
}

// Path returns the file at rloc, a path as $(rlocationpath) gives it.
func Path(rloc string) (string, error) {
	dir, err := Dir()
	if err != nil {
		return "", err
	}
	p := filepath.Join(dir, filepath.FromSlash(rloc))
	if _, err := os.Stat(p); err != nil {
		return "", fmt.Errorf("find the runfile %s: %w", rloc, err)
	}
	return p, nil
}
