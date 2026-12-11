# Implementation plan: a workflow command is a list of lines

This plan builds `spec.md` as amended by `reconciliation.md`. Nothing is implemented, and **no task is approved**: each needs the owner's explicit go.

The answers it builds on (owner, 2026-12-11):
- The list form, in `fugaro.yaml` version 2 (D3950, amended after review). Version 1 is read as today and named through the D3423 window.
- An item may span lines (D3952), and `[]` clears an optional command (D3954).
- New files are version 1 until the required-CLI stamp reaches this release (D3953).
- Items joined at load (R1).
- The six keys, in `fugaro.yaml` and in the project layer.
- No pull request opened by `update` (D3951).

## Conventions

- `CLAUDE.md` and `.claude/rules/tests.md` apply: hermetic tests, `//fugaro:labels` on a new test file in an opted-in package, and no secret-shaped literal.
- Run targeted tests, named in each task. Use the Docs filter for a doc change.
- Always: build, `gofmt -l .` and `go vet ./...` before each commit; a schema or doc changes with the code that needs it.
- Ask first: a new key; a launch gate on the runner's release (R6 says none); any write to a repository (D3951 says none); a new dependency (R1 needs none).
- Never: edit `.github/workflows/`; move this repository's own `fugaro.yaml` to version 2 before T10's turn (F2); rewrite version-1 fixtures, which keep reading.

## Global constraints and review focus

- A version-1 file decodes exactly as today, with the same command text and the same problem line numbers (F8). Pinned by T1's `TestV1CommandsUnchanged` and `TestV1ProblemLinesUnchanged`.
- A one-item list is its item verbatim. A longer list stops at the first failing item, keeps an item's own `set -e`, carries `cd`, `export` and functions across items, and keeps an unbalanced quote inside its item (R1). Pinned by T1's tests, which run the joined text through `sh -c`.
- The version rule is checked per file, before the merge, never in the decoder (F9, R3). Pinned by T1 and T2.
- No notice urges version 2 while an installation reader would refuse it (R7). Pinned by T7.
- No message passes 140 characters.

## Tasks

### T1: fugaro.yaml version 2

- Acceptance:
  - `CurrentVersion` is 2 and `SupportedVersions` lists versions 1 and 2. Neither is deprecated yet: T7 opens the window.
  - The `Commands` decoder accepts a string or a list of non-empty items (R2), and joins a list as R1 says. `build` and `test` need an item; `[]` on the other four means unset (D3954). Unknown keys under `commands` stay refused.
  - R3's rule runs on the file's own tree: a string in a version-2 file is refused, and a list in a version-1 file is refused, naming `version: 2`.
  - A version-1 file reaches the decode as its own bytes (F8), and validation accepts every supported version.
  - `Commands.Items(key string) []string` exports the items (T5 reads them).
  - The `./script` check reads the first word of every item of `build` and `test` (F7).
- Files: `internal/config/versions.go`, `internal/config/commands.go` (new), `internal/config/config.go`, `internal/config/validate.go`, `internal/config/commands_test.go` (new), `internal/config/versions_test.go`, `internal/config/config_test.go`, `internal/config/retired_refuse_test.go`. That is eight files, because the last three pin `CurrentVersion` and change with it (F12).
- Interfaces: the `Commands` fields stay `string` (the joined text), so no reader changes (F6).
- Tests:
  - `TestV1CommandsUnchanged`
  - `TestV1ProblemLinesUnchanged`
  - `TestV2CommandListJoins`
  - `TestV2OneItemIsVerbatim`
  - `TestV2ListStopsAtFirstFailure`
  - `TestV2SetEInNonLastItem`
  - `TestV2ListCarriesShellState`
  - `TestV2UnbalancedQuoteStaysInItsItem`
  - `TestV2StringRefused`
  - `TestV2EmptyListClearsProfileLint`
  - `TestV2EmptyBuildRefused`
  - `TestV2CommandsUnknownKeyRefused`
  - `TestV1ListNamesVersion2`
  - `TestScriptCheckEveryItem`
  - The updated `TestV1ReadsUnchanged`, `TestRetiredKeysAreRejectedWithTheFix` and `config_test.go`'s version cases.
- Command: `go test ./internal/config/ -count=1`. The package is fast, and the bump reaches many of its tests.
- Red step: `TestV2CommandListJoins` fails on today's chain ("newer than the 1 this release reads").
- Depends on: none.
- Commit: `config: fugaro.yaml version 2, workflow commands as lists (T1)`.
- Reviewer tier: standard.

### T2: the project layer's version 2

- Acceptance: a layer at version 1 or 2 is accepted, with R3's rule on its own tree. A version-1 layer merged under a version-2 `fugaro.yaml` resolves, and the reverse does too. `update` doesn't rewrite the layer (R4).
- Files: `internal/config/layer.go`, `internal/config/layer_commands_test.go` (new), `internal/config/layer_test.go`, `internal/cli/settings_layer_test.go` (it pins "must be 1").
- Tests: `TestLayerV1CommandsUnchanged`, `TestLayerV2CommandLists`, `TestLayerV2StringRefused`, `TestLayerV1UnderRepoV2Resolves`, `TestLayerV2WorkflowListReplacesProfileList`, and the updated "must be 1" case.
- Command: `go test ./internal/config/ -run 'TestLayer' -count=1 && go test ./internal/cli/ -run 'TestSettingsWithALayerFile' -count=1`.
- Red step: `TestLayerV2CommandLists` fails today ("must be 1").
- Depends on: T1 (kept: it reuses T1's decoder and per-file rule; a contract for them would be most of T1).
- Commit: `config: project layer version 2, profile commands as lists (T2)`.
- Reviewer tier: standard.

### T3: the schemas

- Acceptance: `fugaro.schema.json` and `project-layer.schema.json` accept `version` 1 or 2. At version 2 the six keys are arrays of non-empty strings, non-empty for `build` and `test`; at version 1 they are strings.
- Files: `schemas/fugaro.schema.json`, `schemas/project-layer.schema.json`, `schemas/schemas_test.go`.
- Tests: `TestSchemaCommandListsV2`, `TestSchemaCommandStringsV1`.
- Command: `go test ./schemas/ -run 'TestSchemaCommand' -count=1`.
- Red step: a version-2 document fails today's `version` rule.
- Depends on: none.
- Commit: `schemas: version 2, workflow commands as lists (T3)`.
- Reviewer tier: standard.

### T4: an ordered sequence write

- Acceptance: `yamledit.SetSequence(doc, path, items)` replaces a scalar or a sequence at `path` with the items, in order with repeats kept, and leaves comments elsewhere in the document alone.
- Files: `internal/yamledit/yamledit.go`, `internal/yamledit/sequence_test.go` (new).
- Tests: `TestSetSequenceReplacesScalar`, `TestSetSequenceKeepsOrderAndRepeats`, `TestSetSequenceKeepsComments`.
- Command: `go test ./internal/yamledit/ -run TestSetSequence -count=1`.
- Red step: the function doesn't exist.
- Depends on: none.
- Commit: `yamledit: an ordered sequence write (T4)`.
- Reviewer tier: standard.

### T5: settings and workflow write lists

- Acceptance:
  - `fugaro settings` reads and sets the twelve commands keys as R5 says, settling U1 against `image.setup` first. In a version-1 file it writes a string as today.
  - `fugaro workflow add/set --set commands.*` writes a one-item list in a version-2 file.
  - The help examples, and `website/content/cli-reference.md` regenerated by `ee/clidoc`, show the list form.
- Files: `internal/cli/settings_set.go` (where `settings set` writes), `internal/cli/settings_write.go`, `internal/cli/settings_read.go`, `internal/cli/workflow.go`, `internal/cli/command_lists_writers_test.go` (new), `website/content/cli-reference.md`. That is six files: the regenerated reference rides with the help text it mirrors.
- Tests: `TestSettingsSetCommandV2WritesList`, `TestSettingsCommandJSONArrayRoundTrip`, `TestSettingsCommandBracketTextIsPlain`, `TestSettingsSetCommandV1WritesString`, `TestWorkflowSetCommandV2WritesList`.
- Command: `go test ./internal/cli/ -run 'TestSettingsSetCommand|TestSettingsCommand|TestWorkflowSetCommand|Docs' -count=1 && go test ./ee/clidoc/ -count=1 && (cd website && npm run check)`.
- Red step: `TestSettingsSetCommandV2WritesList` finds a scalar written.
- Depends on: T1 (kept: what it writes is validated by T1's loader); T4 (kept: it calls `SetSequence`).
- Commit: `cli: settings and workflow write command lists (T5)`.
- Reviewer tier: standard.

### T6: new files are version 2

- Acceptance: `fugaro config example` writes version 2, with lists. `fugaro config init` and `project enroll`'s starter file write version 1 until the required-CLI stamp reaches this release, then version 2 (D3953).
- Files: `internal/config/example.yaml`, `internal/cli/config_init.go`, `internal/cli/config_init_v2_test.go` (new).
- Tests: `TestConfigExampleIsV2`, `TestConfigInitWritesV1BelowStamp`, `TestConfigInitWritesV2AtStamp`, `TestEnrollStarterFollowsStamp`, and the existing `TestFugaroSchemaCorpus`, which validates the example against the schema.
- Command: `go test ./internal/cli/ -run 'TestConfigExampleIsV2|TestConfigInitWrites|TestEnrollStarterFollowsStamp' -count=1 && go test ./schemas/ -run TestFugaroSchemaCorpus -count=1`.
- Red step: `TestConfigInitWritesV2AtStamp` reads `version: 1`.
- Depends on: T1 (kept: the files must load at version 2); T3 (kept: `TestFugaroSchemaCorpus` validates the version-2 example against T3's schema).
- Commit: `cli: new fugaro.yaml files are version 2 (T6)`.
- Reviewer tier: standard.

### T7: the window opens, and the notice names what to change

- Acceptance:
  - `SupportedVersions` marks version 1 deprecated in this release (R8).
  - CV2's line for a version-1 repository is the same from `doctor`, `update` and `validate`, under 140 characters, for example `fugaro.yaml is version 1: write version: 2, commands as lists (build: [make])`.
  - The line prints only when the required-CLI stamp is at or above this release (R7).
  - `docs/release.md`'s checklist checks `DeprecatedIn` beside `policySince` (R8).
  - The release notes' `### For operators` says that `update` names each repository still on version 1, and that nothing stops working.
- Files: `internal/config/versions.go`, `internal/cli/doctor_config_version.go`, `internal/cli/doctor_config_version_test.go`, the `validate` command's file (named by the task), `docs/release.md`, and the next release's notes (`docs/releases/README.md` says which file). That is six files; the two docs are one line each.
- Tests: `TestConfigVersionNoticeNamesCommandLists`, `TestConfigVersionNoticeWaitsForStamp`, `TestValidateNamesVersion1`, and the rewritten `TestDoctorNamesDeprecatedVersion` and `TestUpdateNamesDeprecatedVersion`.
- Command: `go test ./internal/cli/ -run 'ConfigVersionNotice|NamesDeprecatedVersion|TestValidateNamesVersion1|Doctor|TestUpdate' -count=1`. The broad `Doctor` and `TestUpdate` filters catch version-1 fixtures that newly earn a line (F12).
- Red step: today's table has no deprecated version, so no notice prints.
- Depends on: T1 (kept: it edits T1's table and relies on its version 2).
- Commit: `doctor, update, validate: name repositories on fugaro.yaml version 1 (T7)`.
- Reviewer tier: standard.

### T8: docs and skills

- Acceptance: the docs, skills and website named in F11 show version 2 and the list form, with one example of a multi-line `test` item. They say a repository moves to version 2 after `fugaro update` of this release (F2), the setup skill writes the version D3953 names, `docs/project-layer.md` covers the layer's version 2 and `[]` (D3954), and none shows a version-2 string.
- Files: `README.md`, `docs/project-layer.md`, `docs/base-image.md`, `plugin/skills/setup/SKILL.md`, `plugin/skills/setup/reference/services-and-images.md`, `plugin/skills/setup/reference/discovery.md`, `plugin/skills/setup/reference/validation.md`, `plugin/skills/working/reference/launch.md`, `plugin/skills/landing/SKILL.md`, `docs/layered-config/*`, `docs/secrets-brokering/*`, `website/src/**`, `website/test/*.mjs`. This is a doc sweep, over five files by design.
- Tests: `go test ./internal/cli/ -run Docs -count=1`, `go test ./plugin/... -count=1`, and `npm run check` in `website/`.
- Red step: none (a doc change).
- Depends on: T1 (kept: the docs tests and `plugin/setup_skill_test.go` parse the examples through the loader).
- Commit: `docs: fugaro.yaml version 2 and command lists (T8)`.
- Reviewer tier: opus, with the security reviewer (it changes plugin skills, F13).

### T9: Check 1120's script

- Acceptance: `scripts/live-checks/check-1120-command-lists.sh` runs the owner's live check below, refuses `CLAUDECODE`, and prints one pass or fail line per step. Its `_test.sh` drives it hermetically, as its neighbours' tests do.
- Files: `scripts/live-checks/check-1120-command-lists.sh` (new), `scripts/live-checks/check-1120-command-lists_test.sh` (new), `docs/gcp-live-checklist.md`.
- Tests: `bash scripts/live-checks/check-1120-command-lists_test.sh`, and `go test ./internal/cli/ -run Docs -count=1`.
- Red step: the `_test.sh` fails before the script exists.
- Depends on: T1, T2, T7 (kept: the script asserts their behaviour and text).
- Commit: `scripts: Check 1120, command lists live (T9)`.
- Reviewer tier: standard.

### T10: this repository's own file (after the release; not in the graph)

- Acceptance: this repository's `fugaro.yaml` is version 2, each command a one-item list holding today's block verbatim. It lands once project fugaro's required-CLI stamp is at the release (R7): `update` has run, and a launcher below it is refused.
- Files: `fugaro.yaml`.
- Tests: `fugaro validate`, and `go test ./scripts/ -run TestVerify -count=1`.
- Commit: `fugaro.yaml: version 2, commands as lists (T10)`.
- Reviewer tier: standard.

T10 is left out of the graph on purpose: its gate is the project's stamp, which no edge can express, so a by-level launcher must never start it.

## Parallel execution

| Level | Tasks |
| --- | --- |
| 1 | T1, T3, T4 |
| 2 | T2, T5, T6, T7, T8 |
| 3 | T9 |
| After the release | T10 (not in the graph) |

`fugaro plan graph` reads three levels, the critical path T1 → T2 → T9 and T1 as the bottleneck.

**Contract-first pass** (`planning.decoupling` is on; rigor is `pro`). No edge was broken.
- Every edge into T1 needs T1's behaviour: its loader validates what T2, T5, T6 and T8 write and parse, and T7 edits its table. A contract would be the decoder itself, which is T1.
- T5 needs T4's behaviour, an ordered write with comments kept, not just its signature.
- T9 asserts live behaviour.

Edges kept:
- T2, T5, T6, T7, T8 → T1: they use, or are checked by, T1's loader and table.
- T5 → T4: it calls `SetSequence`.
- T6 → T3: the schema corpus test validates the version-2 example.
- T9 → T1, T2, T7: it asserts their behaviour and text.

### Shared files

| File | Writer | Level |
| --- | --- | --- |
| `internal/config/{versions,commands,config,validate}.go` and their tests | T1 | 1 |
| `internal/config/versions.go` | T7 | 2 |
| `schemas/*` | T3 | 1 |
| `internal/yamledit/*` | T4 | 1 |
| `internal/config/layer.go`, `layer_test.go`, `layer_commands_test.go`, `internal/cli/settings_layer_test.go` | T2 | 2 |
| `internal/cli/settings_{set,write,read}.go`, `workflow.go`, `command_lists_writers_test.go`, `website/content/cli-reference.md` | T5 | 2 |
| `internal/config/example.yaml`, `internal/cli/config_init.go`, `config_init_v2_test.go` | T6 | 2 |
| `internal/cli/doctor_config_version*.go`, the validate command's file, `docs/release.md`, the release notes | T7 | 2 |
| `README.md`, `docs/project-layer.md`, `docs/base-image.md`, `plugin/skills/**`, `docs/layered-config`, `docs/secrets-brokering`, `website/src/**`, `website/test/*.mjs` | T8 | 2 |
| `scripts/live-checks/check-1120-*`, `docs/gcp-live-checklist.md` | T9 | 3 |

No level holds two writers of one file: T1 and T7 both write `versions.go`, at levels 1 and 2. `internal/cli` tests that T7's notice reaches are read, not written, by the other level-2 tasks.

## Estimate

The installed `fugaro plan graph` (0.38.3) printed no estimate line for this plan, only the levels, the critical path and the bottleneck. Any estimate is informational and reserves no budget.

## Checks

Checks 1120–1129 are reserved; 1120 is used.

- **Check 1120** (owner-run, after the release is installed and `update` has run on project fugaro):
  1. `update`, `doctor` and `validate` name a repository on version 1 with T7's line.
  2. Its runs still pass unchanged.
  3. Once the repository is on version 2, a run whose `test` is a three-item list passes.
  4. A list whose first item sets `set -e` and then fails stops there.
  5. A launch of a version-2 repository by a CLI from before the release is refused with the `brew upgrade` line.

  The script is T9's.

## After-deploy steps

- T7's PR writes the release's `### For operators`: run `fugaro update`; it names each repository still on `fugaro.yaml` version 1, and nothing stops working.
- T10 lands once project fugaro's required-CLI stamp is at the release.

## Later, not in this plan

The release that refuses version 1, after the D3423 window, by its own ruling. Its `update` rewrites the project layer to version 2 first, as `stripTheLayerFirst` does: the published object, the local layer file, the per-repository copies, the executable gate passed through with unchanged values, and a warning in an agent's session (R4).

## Considered and declined

- Retyping version 1 in place and refusing strings in one release (D3950, first answer, amended after review).
- A two-release transition outside the version chain (D3950).
- `update` opening the conversion pull request (D3951).
- One-line items only (D3952).
- The `{ a\n} && { b\n}` and `eval … && eval …` joins (F5).
- A launch gate on the runner's release (R6).
- Spec §4's "`config publish` normalizes, no wire change": the layer travels as raw text (F1), so the layer gets its own version 2 (R4).
- Spec §5's naming at the run's bootstrap: the run's log isn't where a person reads a fix; `doctor`, `update` and `validate` name it (R7).
- Each item as its own `sh -c`, naming the failing item (spec, out of scope).
