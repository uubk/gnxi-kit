// Package golangci runs golangci-lint as Bazel gives it.
package golangci

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"

	"github.com/uubk/gnxi-kit/v2/internal/runfiles"
)

// The variables that name golangci-lint and the go command of the build as
// runfiles paths; tools/lint's BUILD file sets them.
const (
	lintVariable = "GNXI_GOLANGCI_LINT"
	goVariable   = "GNXI_GO"
)

// Run runs golangci-lint run with args, ./... for none, in the workspace
// that bazel run was started in, with the go command of the build first on
// PATH. golangci-lint's exit status comes back as an *exec.ExitError.
func Run(args []string) error {
	lint, err := runfiles.Path(os.Getenv(lintVariable))
	if err != nil {
		return fmt.Errorf("lint: %w (run me with bazel run //tools/lint)", err)
	}
	goCmd, err := runfiles.Path(os.Getenv(goVariable))
	if err != nil {
		return fmt.Errorf("lint: %w", err)
	}
	dir, err := runfiles.Dir()
	if err != nil {
		return fmt.Errorf("lint: %w", err)
	}
	if len(args) == 0 {
		args = []string{"./..."}
	}
	cmd := exec.Command(lint, append([]string{"run"}, args...)...)
	cmd.Dir = os.Getenv("BUILD_WORKSPACE_DIRECTORY")
	// The go command of the build finds its SDK through the runfiles.
	cmd.Env = append(os.Environ(), "PATH="+filepath.Dir(goCmd)+string(os.PathListSeparator)+os.Getenv("PATH"),
		"RUNFILES_DIR="+dir)
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	return cmd.Run()
}
