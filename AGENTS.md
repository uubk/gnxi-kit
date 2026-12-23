# gnxi-kit

gnxi-kit is a Go library for gNMI, gNOI and gNSI gateways. It knows no device. Backends own device schemas, discovery, credentials for their devices, and configuration transactions. Put shared model rules in `schema`, data operations in `tree`, target selection in `target`, and caller authorization in `auth`. `cli` is what gateways for switches configured through a CLI share: the grammar engine (`cli/conf`), the planner (`cli/plan`), and the session (`cli/session`), which takes the commands and replies of one kind of switch as a `Dialect`.

- No documentation beyond a one-line README. No specs, plans or task files. Never commit `.superpowers/`. Record deferred problems briefly in `KNOWN_ISSUES.md`; remove their entries when fixed.
- Keep comments terse, in the present tense. Explain algorithms and constraints, not history or what a function name already says. Include the version with measured third-party behavior.
- No compatibility shims for our own older builds. Change the source of truth directly. Define each fact once, export only what another package uses, and split files that mix concerns or pass roughly 2000 lines.
- Return errors with context and `%w`; handle each once. Use `log/slog` with the logger provided. Pass `context.Context` first; every goroutine has an owner that stops it. A main only parses flags and calls a package.
- Give equivalent cases the same behavior; comment on deliberate differences. Use table-driven tests where cases share a shape, share helpers in test packages, and avoid mutable package variables as test hooks.
- Run `bazel run //:gazelle` after changing packages or imports. Check `gofmt -l .`, `bazel run //tools/lint`, `bazel test //...`, and `go test ./...`. Keep parallelism modest. Any `//nolint` needs a reason on the same line.
