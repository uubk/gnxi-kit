package session

import (
	"slices"
	"strings"
)

// testDialect is the kinds of lines of a CLI that marks errors and
// warnings by how the line starts.
var testDialect = &Dialect{
	ErrorLine: func(l string) bool {
		return slices.ContainsFunc([]string{"Error", "error - ", "ERROR", "Invalid input"}, func(p string) bool { return strings.HasPrefix(l, p) })
	},
	WarningLine: func(l string) bool { return strings.HasPrefix(l, "Warning") },
}
