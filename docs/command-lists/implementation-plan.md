# Implementation plan: a workflow command is a list of lines

This plan builds `spec.md` as amended by `reconciliation.md`. Nothing is implemented, and **no task is approved**: each needs the owner's explicit go.

The answers it builds on (owner, 2026-12-11):
- The list form, in `fugaro.yaml` version 2 (D3950, amended after review). Version 1 is converted in memory and named through the D3423 window.
- An item may span lines (D3952).
- Items joined at load (R1).
- The six keys, in `fugaro.yaml` and in the project layer.
- No pull request opened by `update` (D3951).

## Conventions

- `CLAUDE.md` and `.claude/rules/tests.md` apply: hermetic tests, `//fugaro:labels` on a new test file in an opted-in package, and no secret-shaped literal.
- Run targeted tests, named in each task. Use the Docs filter for a doc change.
- Always: build, `gofmt -l .` and `go vet ./...` before each commit; a schema or doc changes with the code that needs it.
- Ask first: a new key; a launch gate on the runner's release (R6 says none); any write to a repository (D3951 says none); a new dependency (R1 needs none: the quoting is a few lines of Go).
- Never: edit `.github/workflows/`; move this repository's own `fugaro.yaml` to version 2 before T8's turn (F10); rewrite version-1 fixtures, which keep reading.

## Global constraints and review focus

- A version-1 file runs exactly as before: same commands, same log text. Pinned by T1's `TestV1CommandsUnchanged`.
- A one-item list is its item verbatim. A longer list stops at the first failing item, carries `cd`, `export` and functions across items, and can't let an unbalanced quote in one item reach the next (R1). Pinned by T1's tests, which run the joined text through `sh -c`.
- A version-2 file meeting a CLI from before this release is refused at launch with the chain's `brew upgrade` line (F2). Pinned by the existing `upgradeTo` tests, extended in T1.
- No message passes 140 characters.

## Tasks

### T1: fugaro.yaml version 2

- Acceptance:
  - `CurrentVersion` is 2. `SupportedVersions` lists version 1 with `DeprecatedIn` set to this release, then version 2.
  - At version 2 the six keys decode from a non-empty list of non-empty items (R2) and join as R1 says. A string there is refused, with one line naming the list form.
  - The 1 → 2 upgrader turns each string into a one-item list. A list in a version-1 file is refused, naming `version: 2`.
  - The `./script` check reads the first word of every item of `build` and `test` (F7).
- Files: `internal/config/versions.go`, `internal/config/commands.go` (new), `internal/config/config.go`, `internal/config/validate.go`, `internal/config/commands_test.go` (new), `internal/config/versions_test.go`.
- Interfaces: the `Commands` fields stay `string` (the joined text), so no reader changes (F6). The items are kept beside them for the `./script` check.
- Tests:
  - `TestV1CommandsUnchanged`
  - `TestV2CommandListJoins`
  - `TestV2OneItemIsVerbatim`
  - `TestV2ListStopsAtFirstFailure`
  - `TestV2ListCarriesShellState`
  - `TestV2UnbalancedQuoteStaysInItsItem`
  - `TestV2StringRefused`
  - `TestV1ListNamesVersion2`
  - `TestScriptCheckEveryItem`
  - The existing `TestV1ReadsUnchanged`, updated.
- Command: `go test ./internal/config/ -run 'TestV1|TestV2|TestScriptCheckEveryItem|TestUpgrade' -count=1`.
- Red step: `TestV2CommandListJoins` fails on today's chain ("newer than the 1 this release reads").
- Depends on: none.
- Commit: `config: fugaro.yaml version 2, workflow commands as lists (T1)`.
- Reviewer tier: standard.

### T2: the project layer's version 2

- Acceptance: a layer at version 2 writes the profiles' six keys as lists, decoded and joined as in T1. A layer at version 1 reads as today. `update` doesn't rewrite the layer (R4).
- Files: `internal/config/layer.go`, `internal/config/layer_commands_test.go` (new).
- Tests: `TestLayerV1CommandsUnchanged`, `TestLayerV2CommandLists`, `TestLayerV2StringRefused`, `TestLayerV2WorkflowListReplacesProfileList`.
- Command: `go test ./internal/config/ -run 'TestLayerV1Commands|TestLayerV2' -count=1`.
- Red step: `TestLayerV2CommandLists` fails today ("must be 1").
- Depends on: T1 (kept: it reuses T1's decoder and conversion, and a contract for them would be most of T1).
- Commit: `config: project layer version 2, profile commands as lists (T2)`.
- Reviewer tier: standard.

### T3: the schemas

- Acceptance: `fugaro.schema.json` and `project-layer.schema.json` accept `version` 1 or 2. At version 2 the six keys are non-empty arrays of non-empty strings; at version 1 they are strings.
- Files: `schemas/fugaro.schema.json`, `schemas/project-layer.schema.json`, `schemas/schemas_test.go`.
- Tests: `TestSchemaCommandListsV2`, `TestSchemaCommandStringsV1`.
- Command: `go test ./schemas/ -run 'TestSchemaCommand' -count=1`.
- Red step: a version-2 document fails today's `version` rule.
- Depends on: none.
- Commit: `schemas: version 2, workflow commands as lists (T3)`.
- Reviewer tier: standard.

### T4: writers write lists

- Acceptance:
  - `fugaro settings` reads and sets the twelve commands keys as R5 says, settling U1 against `image.setup` first. In a version-1 file it writes a string as today.
  - `fugaro workflow add/set --set commands.*` writes a one-item list in a version-2 file.
  - `fugaro config example` writes version 2 with lists.
  - The help examples and `website/content/cli-reference.md` show the list form.
- Files: `internal/cli/settings_set.go`, `internal/cli/settings_read.go`, `internal/cli/workflow.go`, `internal/config/example.yaml`, `internal/cli/command_lists_writers_test.go` (new), `website/content/cli-reference.md`.
- Tests: `TestSettingsSetCommandV2WritesList`, `TestSettingsCommandJSONArrayRoundTrip`, `TestSettingsSetCommandV1WritesString`, `TestWorkflowSetCommandV2WritesList`, `TestConfigExampleIsV2`.
- Command: `go test ./internal/cli/ -run 'TestSettingsSetCommand|TestSettingsCommandJSON|TestWorkflowSetCommand|TestConfigExampleIsV2|Docs' -count=1`.
- Red step: `TestSettingsSetCommandV2WritesList` finds a scalar written.
- Depends on: T1 (kept: what it writes is validated by T1's loader).
- Commit: `cli: settings, workflow and config example write command lists (T4)`.
- Reviewer tier: standard.

### T5: docs and skills

- Acceptance: the docs, skills and website named in F9 show version 2 and the list form, with one example of a multi-line `test` item, and none shows a version-2 string.
- Files: `README.md`, `plugin/skills/setup/SKILL.md`, `plugin/skills/setup/reference/services-and-images.md`, `plugin/skills/setup/reference/discovery.md`, `plugin/skills/setup/reference/validation.md`, `plugin/skills/working/reference/launch.md`, `plugin/skills/landing/SKILL.md`, `docs/layered-config/*`, `docs/secrets-brokering/*`, `website/src/**`, `website/test/*.mjs`. This is a doc sweep, over five files by design.
- Tests: `go test ./internal/cli/ -run Docs -count=1`, `go test ./plugin/... -count=1`, and `npm run check` in `website/`.
- Red step: none (a doc change).
- Depends on: T1 (kept: the docs tests and `plugin/setup_skill_test.go` parse the examples through the loader).
- Commit: `docs: fugaro.yaml version 2 and command lists (T5)`.
- Reviewer tier: opus, with the security reviewer (it changes plugin skills, F11).

### T6: the notice names what to change

- Acceptance:
  - CV2's line for a version-1 repository, the same from `doctor` and `update`, names version 2's change in under 140 characters, for example `fugaro.yaml is version 1: write version: 2, commands as lists (build: [make])`.
  - The release notes' `### For operators` says that `update` names each repository still on version 1, and that nothing stops working.
- Files: `internal/cli/doctor_config_version.go`, `internal/cli/doctor_config_version_commands_test.go` (new), and the next release's notes (`docs/releases/README.md` says which file).
- Tests: `TestConfigVersionNoticeNamesCommandLists`, `TestUpdateNoticeNamesCommandLists`.
- Command: `go test ./internal/cli/ -run 'TestConfigVersionNotice|TestUpdateNoticeNamesCommandLists' -count=1`.
- Red step: today's table has no deprecated version, so no notice prints.
- Depends on: T1 (kept: the notice reads T1's `SupportedVersions` row).
- Commit: `doctor, update: name repositories on fugaro.yaml version 1 (T6)`.
- Reviewer tier: standard.

### T7: Check 1120's script

- Acceptance: `scripts/live-checks/check-1120-command-lists.sh` runs the owner's live check below, refuses `CLAUDECODE`, and prints one pass or fail line per step. Its `_test.sh` drives it hermetically, as its neighbours' tests do.
- Files: `scripts/live-checks/check-1120-command-lists.sh` (new), `scripts/live-checks/check-1120-command-lists_test.sh` (new), `docs/gcp-live-checklist.md`.
- Tests: `bash scripts/live-checks/check-1120-command-lists_test.sh`, and `go test ./internal/cli/ -run Docs -count=1`.
- Red step: the `_test.sh` fails before the script exists.
- Depends on: T1, T2, T6 (kept: the script asserts their behaviour and text).
- Commit: `scripts: Check 1120, command lists live (T7)`.
- Reviewer tier: standard.

### T8: this repository's own file (after the release)

- Acceptance: this repository's `fugaro.yaml` is version 2, each command a one-item list holding today's block verbatim. It lands only after the release is installed on every machine that launches runs on this repository (F10).
- Files: `fugaro.yaml`.
- Tests: `fugaro validate`, and `go test ./scripts/ -run TestVerify -count=1`.
- Depends on: T1, and the release being installed (kept: a CLI from before the release refuses version 2 at launch).
- Commit: `fugaro.yaml: version 2, commands as lists (T8)`.
- Reviewer tier: standard.

## Parallel execution

| Level | Tasks |
| --- | --- |
| 1 | T1, T3 |
| 2 | T2, T4, T5, T6 |
| 3 | T7 |
| After the release | T8 |

`fugaro plan graph` reads three levels (it places T8 at level 2, since its wait for the installed release is outside the graph), the critical path T1 → T2 → T7 and T1 as the bottleneck.

**Contract-first pass** (`planning.decoupling` is on; rigor is `pro`). No edge was broken. Every edge into T1 needs T1's behaviour: its loader validates what T2, T4 and T5 write and parse, and its table drives T6's notice. A contract would be the decoder itself, which is T1. T7 asserts live behaviour, and T8 waits for an installed release.

Edges kept:
- T2, T4, T5, T6 → T1: they use or are checked by T1's loader and table.
- T7 → T1, T2, T6: it asserts their behaviour.
- T8 → T1 and the release: older CLIs refuse version 2.

### Shared files

| File | Writer | Level |
| --- | --- | --- |
| `internal/config/{versions,commands,config,validate}.go` and their tests | T1 | 1 |
| `schemas/*` | T3 | 1 |
| `internal/config/layer.go`, `layer_commands_test.go` | T2 | 2 |
| `internal/cli/settings_*.go`, `workflow.go`, `internal/config/example.yaml`, `website/content/cli-reference.md` | T4 | 2 |
| `README.md`, `plugin/skills/**`, `docs/layered-config`, `docs/secrets-brokering`, `website/src/**`, `website/test/*.mjs` | T5 | 2 |
| `internal/cli/doctor_config_version*.go`, the release notes | T6 | 2 |
| `scripts/live-checks/check-1120-*`, `docs/gcp-live-checklist.md` | T7 | 3 |

No level holds two writers of one file. T2 and T1 both live in `internal/config` but write different files. Each of T4 and T6 puts its tests in a new file of its own.

## Estimate

The installed `fugaro plan graph` (0.38.3) printed no estimate line for this plan, only the levels, the critical path and the bottleneck. Any estimate is informational and reserves no budget.

## Checks

Checks 1120–1129 are reserved; 1120 is used.

- **Check 1120** (owner-run, after the release is installed and `update` has run on project fugaro):
  1. `update` and `doctor` name a repository on version 1 with T6's line.
  2. Its runs still pass unchanged.
  3. Once the repository is on version 2, a run whose `test` is a three-item list passes.
  4. A list whose second item fails stops there.
  5. A launch of a version-2 repository by a CLI from before the release is refused with the `brew upgrade` line.

  The script is T7's.

## After-deploy steps

- T6's PR writes the release's `### For operators`: run `fugaro update`; it names each repository still on `fugaro.yaml` version 1, and nothing stops working.
- T8 lands after the release is installed on every machine that launches runs on this repository.

## Later, not in this plan

The release that refuses version 1, after the D3423 window, by its own ruling. Its `update` rewrites the project layer to version 2 first, as `stripTheLayerFirst` does: the published object, the local layer file, the per-repository copies, the executable gate passed through with unchanged values, and a warning in an agent's session (R4).

## Considered and declined

- Retyping version 1 in place and refusing strings in one release (D3950, first answer, amended after review).
- A two-release transition outside the version chain (D3950).
- `update` opening the conversion pull request (D3951).
- One-line items only (D3952).
- A `{ a\n} && { b\n}` join (F5).
- A launch gate on the runner's release (R6).
- Each item as its own `sh -c`, naming the failing item (spec, out of scope).
