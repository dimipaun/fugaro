# Implementation plan: what a config-writing command prints

Plan only: **no task is approved.** Against `origin/main` at `f4c2601b48`, 2026-12-19. Decisions are in
[reconciliation.md](reconciliation.md).

## Conventions

- Tests are hermetic (`t.TempDir()`, `t.Setenv("HOME", …)`, `internal/gcpfake`) and carry the label of the area they test (`write` for the hook and the write, `init` for the layer stage), as `docs/test-labels/map.json` lists.
- A pinned line changes in the same task as the code that prints it.
- No prompt anywhere (docs/no-prompt-policy); no `.github/workflows` edit.

## Slices

1. **The write** (`settings_write.go`): WL.
2. **The publish**: HR, LP, LS.
3. **The pins and docs**: PIN, DOCU.

## Tasks

### WL: the write prints one line
- Acceptance: `applySettingsEdit` prints `fugaro <cmd>: <what>` and `✔ saved <path>` with `~` for the home
  directory, and no bare path line; the diff prints only when the edit changes more than one key or removes one; the
  backup path goes to the invocation log (D4564); `modelsUseWhat` reads `vision → moonshotai/kimi-k3 (project
  fugaro)`; a `--dry-run` document is unchanged.
- Files: `internal/cli/settings_write.go`, `internal/cli/models_use.go`, `internal/cli/settings_write_lines_test.go`
  (new), `internal/cli/models_add_dryrun_test.go`.
- Tests: `TestSettingsWriteIsTwoLines`, `TestSettingsWriteDiffOnlyForMore`, `TestSettingsWriteBackupGoesToTheLog`,
  `TestModelsUseWhatIsShort`, and `TestModelsAdd`.
- Command: `go test ./internal/cli/ -run 'TestSettingsWrite|TestModelsUseWhat|TestModelsAdd|TestSettingsSet' -count=1`.
- Red step: a one-key edit prints its path on a line of its own.
- Depends on: none.
- Commit: `feat(settings): a config write prints what changed and where it is saved (D4564)`.
- Reviewer tier: standard.

### HR: the after-write run has a reporter
- Acceptance: `publishAfterWrite` opens a brief reporter for the calling command's door, quiet on unchanged steps,
  with the invocation log, and hands it to the run with `ReportBorrowed` (D4563); no "fugaro X: result", no stage
  table, no preview header or "○ will do" row prints; a stage that fails still prints its line and `afterWriteOwed`'s
  sentence (D4567).
- Files: `internal/cli/write_publish.go`, `internal/cli/write_publish_test.go`.
- Tests: `TestAfterWriteHasNoResultHeader`, `TestAfterWriteHasNoPreview`, `TestAfterWriteFailureIsOneLine`, and the
  existing `TestAfterWrite*`.
- Command: `go test ./internal/cli/ -run 'TestAfterWrite' -count=1`.
- Red step: a fake one-key write prints "fugaro settings set: result".
- Depends on: none.
- Commit: `feat(settings): the publish after a write uses the step reporter (D4563, D4567)`.
- Reviewer tier: standard.

### LP: `publishLayer`'s details go to the log
- Acceptance: `publishLayer`'s sha256 line, its diff and its generation line, and `fanOutLayer`'s per-repository
  copies, go to the log writer its caller passes; a failed copy still prints its line; `fanOutLayer` returns the count
  it copied; `config publish` and `config rollback` pass their reporter's log (D4565, D4568).
- Files: `internal/cli/config_publish.go`, `internal/cli/config_rollback.go`, `internal/cli/config_publish_test.go`,
  `internal/cli/report_writers_test.go`, `internal/cli/managed_owner_terminal_test.go`.
- Tests: `TestPublishLayerDetailsGoToTheLog`, `TestFanOutLayerCountsCopies`, `TestFanOutLayerFailureStaysOnScreen`,
  and the pins above.
- Command: `go test ./internal/cli/ -run 'TestPublishLayer|TestFanOutLayer|TestConfigPublish|TestConfigRollback|TestReportWriters|TestManagedOwnerTerminal' -count=1`.
- Red step: a publish to a fake bucket prints "copied to builds/".
- Depends on: none.
- Commit: `feat(config): a layer publish keeps hashes and copies in the log (D4565, D4568)`.
- Reviewer tier: standard.

### LS: the layer stage's own lines
- Acceptance: the layer stage's `Check` drops "after your confirmation"; its outcome is `published  N repositories use
  it from their next run`, with N from `fanOutLayer`; its "published … (generation, sha256)" line goes to the log;
  `confirmStageWrite` prints nothing for a run the after-write hook opened, and keeps `fugaro update`'s `note:` line
  (D4561, D4565, D4566).
- Files: `internal/cli/init_layer_stage.go`, `internal/cli/init.go` (`confirmStageWrite`),
  `internal/cli/init_layer_stage_test.go`, `internal/cli/config_ownership_e2e_test.go`,
  `internal/cli/update_summaries_layer_test.go`.
- Tests: `TestLayerStageSaysWhoUsesIt`, `TestLayerStageAsksNothing`, `TestAfterWriteLayerPublishHasNoNote`,
  `TestUpdateLayerPublishKeepsItsNote`.
- Command: `go test ./internal/cli/ -run 'TestLayerStage|TestAfterWriteLayerPublish|TestUpdateLayerPublish|TestConfigOwnership|TestUpdateSummariesLayer|TestInitLayer' -count=1`.
- Red step: the stage's `Check` text says "after your confirmation".
- Depends on: LP (the count `fanOutLayer` returns; the log writer).
- Commit: `feat(config): the layer stage says who uses the change and asks nothing (D4561, D4566)`.
- Reviewer tier: standard.

### PIN: the line counts
- Acceptance: on a fake project, `models use vision <id> --layer project` prints 3 lines on a terminal and the same 3
  without colour off one; a publish that fails prints the write's 2 lines, the stage's failure line and
  `afterWriteOwed`'s sentence (D4569); no line is over 140 characters.
- Files: `internal/cli/write_output_test.go` (new).
- Tests: `TestModelsUseOneKeyIsThreeLines`, `TestModelsUseFailedPublishSaysWhatIsSaved`, `TestWriteOutputLinesAreShort`.
- Command: `go test ./internal/cli/ -run 'TestModelsUseOneKey|TestModelsUseFailedPublish|TestWriteOutputLines' -count=1`.
- Red step: the test counts 19 lines.
- Depends on: WL, HR, LS.
- Commit: `test(config): pin what a one-key write and publish prints (D4569)`.
- Reviewer tier: standard.

### DOCU: the documents
- Acceptance: the docs and skills that show this output show the new lines; the release notes name the change; the
  pinned doc sentences change with their tests.
- Files: predicted `docs/*.md` that quote these lines, `plugin/skills/working/SKILL.md`, `docs/releases/vX.Y.Z.md`.
- Command: `go test ./internal/cli/ -run Docs -count=1 && go test ./plugin/... -count=1`.
- Depends on: PIN.
- Commit: `docs(config): what a config write prints`.
- Reviewer tier: light.

## Parallel execution

| Level | Tasks |
| --- | --- |
| L0 | WL, HR, LP |
| L1 | LS |
| L2 | PIN |
| L3 | DOCU |

**Critical path:** LP → LS → PIN → DOCU, four levels.

### Dependencies broken

None. The decoupling pass is on. The one candidate, LS → LP (LS needs only the count `fanOutLayer` returns), was
declined: the contract would be a one-line signature in `config_publish.go`, the file LP rewrites, and LP is small.

### Dependencies kept

- **LS → LP**: the count and the log writer LP gives `publishLayer` and `fanOutLayer`.
- **PIN → WL, HR, LS**: it pins what they print.
- **DOCU → PIN**: the docs describe the result.

### Shared files

| File | Writers, by level |
| --- | --- |
| `internal/cli/settings_write.go`, `models_use.go`, `models_add_dryrun_test.go` | WL (L0) |
| `internal/cli/write_publish.go`, `write_publish_test.go` | HR (L0) |
| `internal/cli/config_publish.go`, `config_rollback.go`, `config_publish_test.go`, `report_writers_test.go`, `managed_owner_terminal_test.go` | LP (L0) |
| `internal/cli/init_layer_stage.go`, `init.go`, `init_layer_stage_test.go`, `config_ownership_e2e_test.go`, `update_summaries_layer_test.go` | LS (L1) |

No level holds two writers of one file.

## Checks

- **Check 1440** (owner-run): after the release, `fugaro models use vision moonshotai/kimi-k3 --layer project` on
  project fugaro prints 3 lines; paste them.
