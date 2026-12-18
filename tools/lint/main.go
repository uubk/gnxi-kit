// Command lint runs golangci-lint at its pinned version over the workspace,
// with the repository's .golangci.yml: bazel run //tools/lint. Arguments go
// to golangci-lint run, in place of ./... .
package main

import (
	"errors"
	"fmt"
	"os"
	"os/exec"

	"github.com/uubk/gnxi-kit/v2/tools/lint/internal/golangci"
)

func main() {
	err := golangci.Run(os.Args[1:])
	if ee, ok := errors.AsType[*exec.ExitError](err); ok {
		os.Exit(ee.ExitCode())
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
