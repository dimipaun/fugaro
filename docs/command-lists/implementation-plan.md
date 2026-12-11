# Implementation plan: a workflow command is a list of lines

This plan builds `spec.md` as amended by `reconciliation.md`. Nothing is implemented, and **no task is approved**: each needs the owner's explicit go.

The answers it builds on (owner, 2026-12-11):
- The list form only.
- Lines joined at load (R1).
- The six keys, in `fugaro.yaml` and in the project layer.
- One release that refuses strings (D3950, not the recommendation).
- `update` names each repository and does not edit it (D3951).

## Conventions

- `CLAUDE.md` and `.claude/rules/tests.md` apply: hermetic tests, `//fugaro:labels` on a new test file in an opted-in package, and no secret-shaped literal.
- Run targeted tests: `go test ./internal/config/ -run 'TestCommand' -count=1`, or the Docs filter for a doc change.
- Always: build, `gofmt -l .` and `go vet ./...` before each commit; schema and docs change with the code that needs them.
- Ask first: any new key, any launch gate on the runner's release (R5 says none), any write to a repository (D3951 says none).
- Never: edit `.github/workflows/`; change this repository's own `fugaro.yaml` before T8's turn (F10).

## Global constraints and review focus

- A one-item list must run exactly as the string did, and show the same text in logs and in the banner (R1). Pinned by T1.
- A failing line stops the rest, and `cd`, `export` and a trailing `#` comment don't leak across lines. Pinned by T1's runner-level test, which runs the joined string through `sh -c`.
- Every refusal names its path and the fix in one line, under 140 characters (R3). Pinned by T7.
- A run in flight keeps the layer embedded in its task when `update` rewrites the layer (R4). Pinned by T4.

## Tasks

### T1: lists load

- Acceptance: the six keys load from a list of lines in `fugaro.yaml` and in a layer profile, joined as R1 says, and are checked against R2's line rule. A string still loads until T7. The `./script` check covers every line of `build` and `test` (F6).
- Files: `internal/config/commands.go` (new), `internal/config/config.go`, `internal/config/validate.go`, `internal/config/commands_test.go` (new).
- Interfaces: the `Commands` fields stay `string` (the joined text), so no reader changes (F5).
- Tests: `TestCommandListJoins`, `TestCommandListOneItemIsTheLine`, `TestCommandListStopsAtFirstFailure` (runs the joined text through `sh -c`), `TestCommandListLineRule`, `TestCommandListScriptCheckEveryLine`, `TestCommandListReplacesProfileList` (F8).
- Command: `go test ./internal/config/ -run 'TestCommandList' -count=1`.
- Red step: `TestCommandListJoins` fails on today's decoder (`cannot unmarshal !!seq into string`).
- Depends on: none.
- Commit: `config: a workflow command may be a list of lines (T1)`.
- Reviewer tier: standard.

### T2: the schemas take a list

- Acceptance: in `fugaro.schema.json` and `project-layer.schema.json`, the six keys accept a non-empty array of items that match `image.setup`'s item pattern, or a string until T7.
- Files: `schemas/fugaro.schema.json`, `schemas/project-layer.schema.json`, `schemas/schemas_test.go`.
- Tests: `TestSchemaCommandList` (a list passes; an empty list, a two-line item and a `<<` item fail).
- Command: `go test ./schemas/ -run TestSchemaCommandList -count=1`.
- Red step: a list fails today's `"type": "string"`.
- Depends on: none.
- Commit: `schemas: workflow commands take a list of lines (T2)`.
- Reviewer tier: standard.

### T3: settings reads and sets a list

- Acceptance: `fugaro settings` reads and sets the twelve commands keys the way it does `image.setup` (U2, settled by this task first). `settings set` writes a one-item list for a single value. `--json` keeps `value` a string.
- Files: `internal/settings/meta_workflows.go`, `internal/settings/meta_layer.go`, `internal/cli/settings_set.go`, `internal/cli/settings_commands_list_test.go` (new).
- Tests: `TestSettingsSetCommandWritesList`, `TestSettingsReadCommandList`.
- Command: `go test ./internal/cli/ -run 'TestSettingsSetCommandWritesList|TestSettingsReadCommandList' -count=1`.
- Red step: `settings set workflows.default.commands.build make` writes a scalar today.
- Depends on: T1 (kept: the write is validated by the loader, which must accept a list).
- Commit: `settings: commands keys are lists of lines (T3)`.
- Reviewer tier: standard.

### T4: update rewrites the project layer

- Acceptance: `fugaro update` turns each string command in the published layer's profiles into a one-item list and republishes the layer in place, following `update_layer_routing.go`. It does this after the image rebuild, or says in the task's PR why it can't (U1). A second `update` changes nothing, and a run in flight keeps its embedded layer.
- Files: `internal/cli/update_layer_commands.go` (new), `internal/cli/update_layer_commands_test.go` (new), and the update stage list it registers in (one file, named by the task).
- Tests: `TestUpdateLayerCommandsBecomeLists`, `TestUpdateLayerCommandsIdempotent`, `TestUpdateLayerCommandsLeavesRunInFlight`, `TestUpdateLayerCommandsAfterImages`.
- Command: `go test ./internal/cli/ -run 'TestUpdateLayerCommands' -count=1`.
- Red step: `TestUpdateLayerCommandsBecomeLists` finds the string untouched.
- Depends on: T1 (kept: the rewritten layer must load).
- Commit: `update: project-layer commands become lists (T4)`.
- Reviewer tier: opus, with an independent review: it writes the published layer.

### T5: fixtures to lists

- Acceptance: every test fixture and Go test literal that writes one of the six keys as a string writes a list (F9, the test half). Tests that pin a string on purpose move to T7.
- Files: `testdata/config/**`, `testdata/project-layer/**`, `testdata/fixture-repo/**`, `plugin/testdata/**`, and the `_test.go` literals in `internal/{cli,config,runner,credsvc,settings,e2e}`. This is mechanical and over five files by design, because a partial conversion leaves T7 red.
- Tests: the packages' existing tests, unchanged in meaning.
- Command: `go test ./internal/config/ ./plugin/... -count=1`, plus `go test ./internal/cli/ ./internal/runner/ -run '<the touched tests>' -count=1`.
- Red step: none (a pure conversion). `git grep` for a string command in a fixture finds nothing.
- Depends on: T1 (kept: a list fixture must load).
- Commit: `test: fixtures write commands as lists (T5)`.
- Reviewer tier: standard.

### T6: docs to lists

- Acceptance: `README.md`, `plugin/skills/setup/reference/services-and-images.md`, `docs/` and the website show only the list form, with one example of a multi-line `test`.
- Files: `README.md`, `plugin/skills/setup/reference/services-and-images.md`, `docs/layered-config/*`, `docs/secrets-brokering/*`, `website/src/**`, and the website test that pins the example, if one exists.
- Tests: `go test ./internal/cli/ -run Docs -count=1`, `go test ./plugin/... -count=1`, `npm run check` in `website/`.
- Red step: none (a doc change).
- Depends on: T1 (kept: the docs tests and `plugin/setup_skill_test.go` parse the examples through the loader).
- Commit: `docs: workflow commands are lists of lines (T6)`.
- Reviewer tier: standard (it touches a plugin skill).

### T7: strings are refused

- Acceptance: the loader refuses a string in any of the six keys with R3's one line. The schemas drop the string form. The launch from a checkout, `fugaro validate`, `doctor`, `update`'s unread line and the runner's bootstrap each print it. The release notes' `### For operators` says `update` names each repository to edit and that its runs fail until the edit lands.
- Files: `internal/config/commands.go`, `internal/config/commands_test.go`, `schemas/fugaro.schema.json`, `schemas/project-layer.schema.json`, `internal/cli/command_string_refused_test.go` (new), plus the next release's notes (`docs/releases/README.md` says which file).
- Tests: `TestCommandStringRefused`, `TestValidateNamesCommandFix`, `TestUpdateUnreadNamesCommandFix`, `TestDoctorNamesCommandFix`, `TestRunnerBootstrapNamesCommandFix`.
- Command: `go test ./internal/config/ ./internal/cli/ ./internal/runner/ -run 'CommandFix|CommandStringRefused' -count=1`.
- Red step: `TestCommandStringRefused` loads a string after T1.
- Depends on: T1, T2 (kept: it edits their files); T3, T4, T5, T6 (kept: with any string left in a fixture, a doc example or the layer, the refusal turns their tests red).
- Commit: `config: refuse a workflow command written as a string (T7)`.
- Reviewer tier: standard.

### T8: this repository's own file (after the release)

- Acceptance: this repository's `fugaro.yaml` writes its commands as lists, landed only after the release's `update` has rebuilt project fugaro's images (F10).
- Files: `fugaro.yaml`.
- Tests: `fugaro validate` in the checkout.
- Depends on: T7, and the release's `update` on project fugaro (kept: behaviour; an older runner refuses the list).
- Commit: `fugaro.yaml: commands as lists (T8)`.
- Reviewer tier: standard.

### T9: Check 1120's script

- Acceptance: `scripts/check-1120.sh` runs the owner's live check below, refuses `CLAUDECODE`, and prints one pass or fail line per step.
- Files: `scripts/check-1120.sh` (new), `docs/gcp-live-checklist.md`.
- Tests: `bash -n scripts/check-1120.sh`, and `go test ./internal/cli/ -run Docs -count=1`.
- Depends on: T7 (kept: the script asserts T7's refusal text).
- Commit: `scripts: Check 1120, command lists live (T9)`.
- Reviewer tier: standard.

## Parallel execution

| Level | Tasks |
| --- | --- |
| 1 | T1, T2 |
| 2 | T3, T4, T5, T6 |
| 3 | T7 |
| 4 | T9; T8 after the release |

`fugaro plan graph` reads four levels, the critical path T1 → T3 → T7 → T8 (any level-2 task ties with T3; T5, a sweep over many fixtures, is the heaviest) and T1 as the bottleneck.

**Contract-first pass** (`planning.decoupling` is on; rigor is `pro`). No edge was broken. T3, T4, T5 and T6 need T1's behaviour (a list must load through the real loader), not just an interface. T7 needs every other task's result (no string left anywhere). T8 needs the deployed runner. A contract here would be the decoder itself, which is T1.

Edges kept:
- T3, T4, T5, T6 → T1: lists must load.
- T7 → T1, T2: it edits their files.
- T7 → T3, T4, T5, T6: no string may be left.
- T8 → T7 and the release: the runner must read lists.
- T9 → T7: it asserts T7's text.

### Shared files

| File | Writers | Levels |
| --- | --- | --- |
| `internal/config/commands.go`, `commands_test.go` | T1, T7 | 1, 3 |
| `schemas/fugaro.schema.json`, `project-layer.schema.json` | T2, T7 | 1, 3 |
| `internal/cli/*_test.go` (existing literals) | T5 | 2 |
| `internal/cli/settings_*`, `update_layer_commands*` (new) | T3, T4 | 2, each its own file |
| `docs/gcp-live-checklist.md` | T9 | 4 |

No level holds two writers of one file. T3 and T4 put their tests in new files, which T5 doesn't touch.

## Estimate

The installed `fugaro plan graph` printed no estimate line for this plan, only the levels, the critical path and the bottleneck. Any estimate is informational and reserves no budget.

## Checks

Checks 1120–1129 are reserved; 1120 is used.

- **Check 1120** (owner-run, after the release's `update` on project fugaro):
  1. `update` and `doctor` name a repository whose `fugaro.yaml` writes a string command, with the fix.
  2. A launch on it is refused with the same line.
  3. After the edit, a run whose `test` is a three-line list passes.
  4. A list whose second line fails stops there.

  The script is T9's.

## After-deploy steps

- T7's PR writes the release's `### For operators`: run `fugaro update`; it names each repository whose `fugaro.yaml` writes a command as a string, and that repository's runs fail until `build: make` becomes `build: [make]`.
- T8 lands after that `update` on project fugaro.

## Considered and declined

- A transitional release accepting both forms (D3950).
- `update` opening the conversion pull request (D3951).
- A launch gate on the runner's release (R5).
- Each line as its own `sh -c`, naming the failing line (spec, out of scope).
