# Test-level selection: the verify scope names

Stage 1 of `spec.md` (D3830): a launch may narrow its verify to an area of one
package, and the engine carries that claim to the repository's own test command
as data. This document fixes the names and the contract; the plan's
`implementation-plan.md` and `reconciliation.md` win where they differ from
`spec.md`, and this document wins on spelling.

## The flags

- `fugaro run --verify-run REGEX` — the `-run` expression the test command
  applies.
- `fugaro run --verify-packages LIST` — the packages it applies to.

They are set together or not at all (a `-run` filter applies to the packages it
is given), the expression must compile, and both are refused on a mode: review
recipe, which runs no verify of its own. A follow-up (`--pr`) keeps its chain's
scope unless it names its own.

## The names

| Where | Name | Writer | Reader |
| --- | --- | --- | --- |
| Flags | `--verify-run`, `--verify-packages` | a person, the plugin | `internal/cli` |
| Task fields | `verify_run`, `verify_packages` | the launcher | the runner (`internal/task`) |
| Verify settings | `verify_run`, `verify_packages` | the runner | `fugaro verify` |
| Environment | `FUGARO_VERIFY_RUN`, `FUGARO_VERIFY_PACKAGES` | `internal/verify` | the repository's `commands.test` |
| Verify record | `scope_filter` | `fugaro verify` | `fugaro runs show`, `fugaro diagnose` |

The constants are `verify.EnvRun` and `verify.EnvPackages`; the task fields are
`task.Spec.VerifyRun` and `task.Spec.VerifyPackages`. The environment pair rides
beside `FUGARO_VERIFY_BASE` and `FUGARO_VERIFY_SCOPE`, the selection a verify
already computes (on the final verify `FUGARO_VERIFY_BASE` is the base SHA, for every workflow), and reaches the command through the environment
`internal/verify` builds (`envWithSelection`).

## The contract

- **A command that reads neither variable runs its whole selection.** Both are
  absent unless the task named a scope, so a workflow that never learns them
  behaves exactly as it did before they existed, and a build and a lint are
  handed neither.
- **The scope is the launcher's claim, and CI stays the merge gate.** Which
  tests a scope names, how a package is cut and what a diff outside the named
  packages falls back to are the repository's own (`fugaro.yaml`,
  `scripts/ci-affected`); the engine passes the launch's filter through as data
  (F4).
- **A task that carries the fields needs a runner that reads them.**
  `task.Parse` decodes with `DisallowUnknownFields`, so a runner before the
  release that reads them refuses the whole spec at bootstrap; a scoped launch
  onto such a job image is therefore refused at launch, naming the image's
  release (F5, `internal/cli/run_verify_scope.go`'s `verifyScopeSince`).
- **The fields are additive.** A launch that names no scope writes no key, and
  the record's `scope_filter` is an addition to the verify record (S3).
