# Implementation plan: what a config-writing command prints

Plan only: **no task is approved; CP, added at the owner's word on 2026-12-19, is not yet approved.** Against `origin/main` at `f4c2601b48`, 2026-12-19. Decisions are in
[reconciliation.md](reconciliation.md).

## Conventions

- Tests are hermetic (`t.TempDir()`, `t.Setenv("HOME", …)`, `internal/gcpfake`) and carry the label
  `docs/test-labels/map.json` gives their file.
- Scope: a write that goes on to publish, and `config publish`. `fugaro update`, setup and the other callers of the
  shared code print what they print today, and a task that changes their screen is wrong.
- A pinned line changes in the same task as the code that prints it.
- No prompt anywhere (docs/no-prompt-policy); no `.github/workflows` edit.

## Slices

1. **The write**: WC, then WA1, WA2, WA3 (the after-write callers).
2. **The publish**: HR, LP, then LS, PS and CP.
3. **The pins and docs**: PIN, DOCU.

## Waits outside this plan

one-project-file N1 (approved, not launched) rewrites `settings_write.go`, `init_layer_stage.go`, `config_publish.go`,
`models_write.go` and `secrets_expiry.go`; update-output S4 and S6a write `init.go`. Whichever lands second rebases
on the first. No task here waits for them.

## Tasks

### WC: a write can hand its details to its caller
- Acceptance: `settingsEdit` gains a details collector; with one, `applySettingsEdit` puts the bare path, the diff and
  the "wrote … (backup at …)" line into it and prints `✔ saved <path>`, with `~` for the home directory and the style
  `questionStyle` resolves; the diff stays on screen for a widening and for an edit that changes more than one key or
  deletes one, counted by keys (D4564); a refusal inside it prints as today; with none, every line is as today; a
  helper prints collected lines as today, for a caller whose path does not reach the hook.
- Files: `internal/cli/settings_write.go`, `internal/cli/settings_write_lines_test.go` (new).
- Tests: `TestSettingsWriteCollectsDetails`, `TestSettingsWriteKeepsTheWideningDiff`,
  `TestSettingsWriteKeepsTheDiffForMoreKeys`, `TestSettingsWriteSavedLineObeysNoColor`,
  `TestSettingsWriteWithoutCollectorIsUnchanged`.
- Command: `go test ./internal/cli/ -run 'TestSettingsWrite' -count=1`.
- Red step: an edit with a collector still prints its path on a line of its own.
- Depends on: none.
- Commit: `feat(settings): a config write can hand its detail lines to its caller (D4564)`.
- Reviewer tier: standard.

### HR: the after-write run has a reporter
- Acceptance: `publishAfterWrite` opens a reporter for the calling command's door, brief and quiet on unchanged steps
  (a new opener in `report_flags.go`), sets `r.rep`, `r.repLog` and `ReportBorrowed` as `accountsAddRunStages` does,
  and closes its sink without calling `Summary`, printing nothing more on success; it writes the write's collected lines (`afterWriteChange` gains
  them) into that reporter's log first, and prints them as today on every path that opens no reporter; `initOptions` gains `afterWrite`, set by the hook alone; no "fugaro X: result", no
  stage table, no preview header or "○ will do" row prints (D4563); a failing stage keeps the reporter's failure
  block and `afterWriteOwed`'s sentence (D4567).
- Files: `internal/cli/write_publish.go`, `internal/cli/after_write.go`, `internal/cli/init.go` (the field),
  `internal/cli/report_flags.go`, `internal/cli/write_publish_test.go`.
- Tests: `TestAfterWriteHasNoResultHeader`, `TestAfterWriteHasNoPreview`, `TestAfterWriteLogsTheWriteDetails`,
  `TestAfterWriteWithNoReporterPrintsTheDetails`, `TestAfterWriteFailureKeepsItsSentence`, `TestAfterWritePrintsNoClosingLine`, and the existing
  `TestAfterWrite*`.
- Command: `go test ./internal/cli/ -run 'TestAfterWrite|TestSettingsSetDuringUpdate|TestPublishDuringUpdate|TestConfigOwnership' -count=1`.
- Red step: a fake one-key write prints "fugaro settings set: result".
- Depends on: none.
- Commit: `feat(settings): the publish after a write uses the step reporter (D4563, D4567)`.
- Reviewer tier: standard.

### LP: `publishLayer` and `fanOutLayer` split screen from log; `config publish` uses them
- Acceptance: `publishLayer` and `fanOutLayer` each gain a form taking a screen and a log writer, and the old forms
  call them with one writer for both, so `config rollback`, update's routing and the layer stage print as today; in
  the new forms the sha256 line, diff, generation line, `writeMergedLayer`'s merged-and-backup line, the mirror's
  success line and the copies go to the log, while the executable-key banner, the conflict refusal, a mirror's
  warning, a failed copy and the "already has this exact layer" notes stay on screen; `config publish` uses them and
  its step line drops the bucket path, generation and sha256 to the log (D4565).
- Files: `internal/cli/config_publish.go`, `internal/cli/config_mirror.go`, `internal/cli/config_publish_test.go`,
  `internal/cli/report_writers_test.go`.
- Tests: `TestPublishLayerSplitKeepsTheBannerOnScreen`, `TestPublishLayerSplitLogsTheMirror`,
  `TestConfigPublishDetailsGoToTheLog`, `TestConfigPublishFailedCopyStaysOnScreen`, and the existing
  `TestConfigPublish*`, `TestRollback*`.
- Command: `go test ./internal/cli/ -run 'TestPublishLayer|TestConfigPublish|TestRollback|TestMirror' -count=1`.
- Red step: `config publish` to a fake bucket prints "copied to builds/".
- Depends on: none.
- Commit: `feat(config): config publish keeps hashes and copies in its log (D4565)`.
- Reviewer tier: standard.

### CP: `config publish` says how many repositories read it
- Acceptance: a successful `config publish` ends its layer step on `published the project layer of <name>, N
  repositories read it`, N = `len(env.lc.Repos) - failed` (`1 repository read it` for one; no clause for 0, as LS);
  the step ends after `fanOutLayerSplit` returns so its Outcome carries N, and the fan-out still names a failed copy on
  screen; the per-repository copy lines, hashes and generation stay in the log; `--json` none exists (D4590).
- Files: `internal/cli/config_publish.go`, `internal/cli/config_publish_test.go`, `internal/cli/report_writers_test.go`
  (the files LP touched; all exist).
- Tests: `TestConfigPublishSaysHowManyRepositoriesReadIt`, `TestConfigPublishCountIsSingularForOne`,
  `TestConfigPublishWithNoReposHasNoCount`, `TestConfigPublishCountExcludesFailedCopies`, and the existing
  `TestConfigPublish*`, `TestFanOut*`, `TestLayer*`.
- Command: `go test ./internal/cli/ -run 'TestConfigPublish|TestPublish|TestFanOut|TestLayer|Docs' -count=1`.
- Red step: `config publish` to a fake project with 3 repositories ends on `published the project layer of <name>`
  alone.
- Depends on: none (LP is merged).
- Commit: `feat(config): config publish says how many repositories read it (D4590)`.
- Reviewer tier: standard.

### LS: the layer stage under `afterWrite`
- Acceptance: under `afterWrite`, the layer stage calls LP's split form (the banner and the conflict refusal stay on
  screen), sends `fanOutLayer`'s copies and its own "published … (generation, sha256)" and "adopts" lines to its
  reporter's log, its Outcome reads `published, N repositories read it at their next run` with N =
  `len(lc.Repos) - failed` (`published` when N is 0), a failed copy is `N copies failed; see <log>` in place of
  "(listed above)", and
  `layerStage.confirmWrite` prints no `note:` line (D4565, D4566); without `afterWrite`, nothing it prints changes.
- Files: `internal/cli/init_layer_stage.go`, `internal/cli/init_layer_stage_test.go`.
- Tests: `TestTheLayerStageAfterAWriteSaysWhoReadsIt`, `TestTheLayerStageAfterAWriteHasNoNote`,
  `TestTheLayerStageAfterAWriteWithNoRepos`, `TestTheLayerStageAfterAWriteShowsTheBanner`,
  `TestTheLayerStageUnderUpdateIsUnchanged`, and the existing `TestTheLayerStage*`, `TestUpdateLayerStage*`,
  `TestUpdatePublishes*`, `TestConfigOwnership*`.
- Command: `go test ./internal/cli/ -run 'TestTheLayerStage|TestUpdateLayerStage|TestUpdatePublishes|TestConfigOwnership' -count=1`.
- Red step: an after-write publish prints "copied to builds/".
- Depends on: LP (the split form); HR (the `afterWrite` field).
- Commit: `feat(config): a publish after a write says who reads it and asks nothing (D4565, D4566)`.
- Reviewer tier: standard.

### PS: the Policy stage under `afterWrite`
- Acceptance: under `afterWrite`, the Policy stage's `note:` lines are skipped (its `confirmStageWrite` calls, the
  direct `note:` in `policyMigrationConfirm`, and `confirmOwnWrite`'s note when nobody is at the session) and its diff
  goes to the
  reporter's log, both where `Plan` prints it and in `policyMigrationConfirm`, except a loosening's diff and
  `looseningWhy`, which stay on screen; its step line stays; without `afterWrite`, nothing it prints changes (D4566).
- Files: `internal/cli/init_policy_migrate.go`, `internal/cli/init.go` (`confirmOwnWrite`),
  `internal/cli/init_policy_after_write_test.go` (new).
- Tests: `TestPolicyStageAfterAWriteHasNoNote`, `TestPolicyStageAfterAWriteLogsItsDiff`,
  `TestPolicyStageAfterAWriteShowsALoosening`, `TestPolicyStageUnderUpdateIsUnchanged`, and the existing `TestUpdatePolicyMigrat*`.
- Command: `go test ./internal/cli/ -run 'TestPolicyStage|TestUpdatePolicyMigrat|TestUpdateMigration' -count=1`.
- Red step: `accounts pool` against a fake prints a `note: this rewrites` line.
- Depends on: HR (the `afterWrite` field).
- Commit: `feat(config): a policy publish after a write asks nothing (D4566)`.
- Reviewer tier: standard.

### WA1: `models` and `settings set` hand over their details
- Acceptance: `models use`, `models provider` (each of its three after-write calls) and `settings set` set a collector
  on the edit and hand the lines to `runAfterWrite`, and print them with WC's helper on every path that does not
  reach it (`settings set` with no step owed or `--no-apply`, `models use --layer repo`); `models_write.go` is
  untouched, so `models add` and `models rm` print as today; `modelsUseWhat` reads `vision → moonshotai/kimi-k3`,
  and the agent refusal that quotes it changes with it; the tests that pinned the old lines move.
- Files: `internal/cli/models_use.go`, `internal/cli/models_provider.go`, `internal/cli/settings_set.go`,
  `internal/cli/settings_set_test.go`, `internal/cli/models_after_write_test.go` (new).
- Tests: `TestModelsUseWhatIsShort`, `TestSettingsSetAfterWriteIsTwoLines`, and the existing `TestSettingsSet*`,
  `TestProvider*`.
- Command: `go test ./internal/cli/ -run 'TestModelsUse|TestSettingsSet|TestProvider|TestModelsProvider|TestPublishDuringUpdate|TestConfigOwnership' -count=1`.
- Red step: `settings set` on a fake prints "wrote … (backup at".
- Depends on: WC (the collector); HR (the field on `afterWriteChange`).
- Commit: `feat(models): models and settings set print what changed and where it is saved (D4564)`.
- Reviewer tier: standard.

### WA2: `accounts` hand over their details
- Acceptance: `accounts` cascade, craft and pool pass a collector and hand the lines over, printing them with WC's
  helper on any path that does not reach the hook, as WA1; their tests move.
- Files: `internal/cli/accounts_cascade.go`, `internal/cli/accounts_craft.go`, `internal/cli/accounts_pool.go`,
  `internal/cli/accounts_after_write_test.go` (new).
- Tests: the existing craft, pool and cascade tests, and `TestAccountsPoolAfterWriteIsTwoLines`.
- Command: `go test ./internal/cli/ -run 'Craft|Pool|Cascade|TestConfigOwnership' -count=1`.
- Red step: `accounts pool` on a fake prints its path on a line of its own.
- Depends on: WC; HR.
- Commit: `feat(accounts): account writes print what changed and where it is saved (D4564)`.
- Reviewer tier: standard.

### WA3: `secrets` expiry and project binaries hand over their details
- Acceptance: as WA1, for `secrets_expiry.go` and `project_binaries.go`.
- Files: `internal/cli/secrets_expiry.go`, `internal/cli/project_binaries.go`, `internal/cli/write_callers_test.go`
  (new).
- Tests: `TestSecretsExpiryAfterWriteIsTwoLines`, `TestBinariesAfterWriteIsTwoLines`, and the existing
  `TestSecrets*`, `TestBinaries*`.
- Command: `go test ./internal/cli/ -run 'TestSecrets|TestBinaries|TestConfigOwnership' -count=1`.
- Red step: `secrets set NAME --expires` on a fake prints "wrote … (backup at".
- Depends on: WC; HR.
- Commit: `feat(secrets): secrets expiry and binaries print what changed and where it is saved (D4564)`.
- Reviewer tier: standard.

### PIN: the line counts
- Acceptance: on a fake project, `models use vision <id> --layer project` prints 3 lines on a terminal and the same 3
  without colour off one; a failed publish prints the `What`, `✔ saved`, the reporter's failure block and
  `afterWriteOwed`'s sentence, with no stage table (D4569); no line is over 140 characters; `fugaro update`'s screen
  for the same fake is byte for byte what it was before this plan.
- Files: `internal/cli/write_output_test.go` (new).
- Tests: `TestModelsUseOneKeyIsThreeLines`, `TestModelsUseFailedPublishHasNoTable`, `TestWriteOutputLinesAreShort`,
  `TestWriteOutputLeavesUpdateAlone`.
- Command: `go test ./internal/cli/ -run 'TestModelsUseOneKey|TestModelsUseFailedPublish|TestWriteOutput' -count=1`.
- Red step: the test counts 19 lines.
- Depends on: WA1, WA2, WA3, LS, PS, CP.
- Commit: `test(config): pin what a one-key write and publish prints (D4569)`.
- Reviewer tier: standard.

### DOCU: the documents
- Acceptance: the docs and skills that quote these lines show the new ones; the release notes name the change; the
  pinned doc sentences change with their tests.
- Files: predicted `docs/*.md` that quote these lines, `plugin/skills/working/SKILL.md`, `docs/releases/vX.Y.Z.md`.
- Command: `go test ./internal/cli/ -run Docs -count=1 && go test ./plugin/... -count=1`.
- Depends on: PIN.
- Commit: `docs(config): what a config write prints`.
- Reviewer tier: light.

## Parallel execution

| Level | Tasks |
| --- | --- |
| L0 | WC, HR, LP |
| L1 | WA1, WA2, WA3, LS, PS, CP |
| L2 | PIN |
| L3 | DOCU |

**Critical path:** HR → LS → PIN → DOCU (LP → LS, LP → CP → PIN and WC → each WA → PIN are as long), four levels.

### Dependencies broken

None. The decoupling pass is on. The candidates WA* → WC and WA* → HR need only a field each (the collector, the
lines on `afterWriteChange`), but a contract would own `settings_write.go` and `after_write.go`, the files WC and HR
are, and both tasks are small. LS → LP was declined the same way.

### Dependencies kept

- **WA1, WA2, WA3 → WC**: the collector; **→ HR**: the lines on `afterWriteChange`.
- **LS → LP**: the split forms of `publishLayer` and `fanOutLayer`; **LS → HR**, **PS → HR**: the `afterWrite` field.
- **PIN → WA1, WA2, WA3, LS, PS, CP**: it pins what they print.
- **DOCU → PIN**: the docs describe the result.

### Shared files

| File | Writers, by level |
| --- | --- |
| `internal/cli/settings_write.go` | WC (L0) |
| `internal/cli/write_publish.go`, `after_write.go`, `report_flags.go`, `write_publish_test.go` | HR (L0) |
| `internal/cli/init.go` | HR (L0, the field), PS (L1, `confirmOwnWrite`) |
| `internal/cli/config_publish.go`, `config_mirror.go`, `config_publish_test.go`, `report_writers_test.go` | LP (L0), CP (L1) |
| `internal/cli/init_layer_stage.go`, `init_layer_stage_test.go` | LS (L1) |
| `internal/cli/init_policy_migrate.go` | PS (L1) |
| `internal/cli/models_use.go`, `models_provider.go`, `settings_set.go`, `settings_set_test.go`, `models_after_write_test.go` | WA1 (L1) |
| `internal/cli/accounts_cascade.go`, `accounts_craft.go`, `accounts_pool.go`, `accounts_after_write_test.go` | WA2 (L1) |
| `internal/cli/secrets_expiry.go`, `project_binaries.go` | WA3 (L1) |

No level holds two writers of one file.

## Checks

- **Check 1440** (owner-run): after the release, `fugaro models use vision moonshotai/kimi-k3 --layer project` on
  project fugaro prints 3 lines; paste them.
