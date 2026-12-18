# `fugaro update` output: implementation plan

Builds [spec.md](spec.md) as amended by [reconciliation.md](reconciliation.md). **Nothing is implemented, and no
task is approved: each needs the owner's explicit go.** Decisions D4440–D4444 were answered on 2026-12-18;
D4445–D4454 are the reconciliation's resolutions.

## Conventions

- `CLAUDE.md`, and `.claude/rules/tests.md` for every `_test.go`. `internal/cli` is opted in to test labels: a new or
  changed test file there carries `//fugaro:labels update`.
- **The update HARD RULE.** No task adds a step to the upgrade or a second command. `TestUpdateLeavesARunInFlightRunning`
  stays green in every task that touches `internal/cli/init*.go` or `update_*.go`.
- **Fugaro asks for nothing.** No task adds a prompt.
- **Laconic.** Every new on-screen string passes `TestMessagesAreLaconic`; the allowlist only shrinks. A summary
  (D4445) is at most 60 characters.
- **G1–G11** of [cli-output-console-graph](../cli-output-console-graph/implementation-plan-output.md) hold: prompts,
  CONFIRM lines and left-for-you blocks are never hidden (G1), `--json` stdout stays clean (G2), exit codes do not
  change (G3), no ANSI or carriage return off a terminal (G4).
- **A field never changes meaning.** `StageResult.summary` is added; `detail` keeps its meaning; no format version moves.
- Hermetic tests only: `internal/gcpfake`, `internal/testutil`, a fake Terraform; no secret-shaped literal.
- Targeted tests, never a whole package: each task's command below. Doc changes: `go test ./internal/cli/ -run Docs`.
- Boundaries. **Always**: the red test first; the decision numbers in the commit. **Ask first**: a new dependency,
  a stored record's schema. **Never**: a live cloud action by an agent; an edit under `.github/workflows/`; deleting a
  failing test.
- Rigor is `pro` for this repository (the default); the decoupling pass is on (`planning.decoupling: true`).

## Global constraints and review focus

| Constraint | Pinned by |
| --- | --- |
| A repeat update with nothing to change writes ≤12 lines to the terminal; a version change ≤25 plus one per warning and per To do item (D4444) | I1 |
| A no-op step leaves no line on the update screen; the spinner still names it while it runs (D4441) | S1, I1 |
| No screen line of update is a cut-off `Detail`; every stage and tail step that ends changed, warned or failed has a `summary` (D4445) | S3a, S3b, S3c |
| Every stage and tail step belongs to one of six groups (D4446) | S0 |
| Every line `r.w` writes also reaches the log (D4448) | S6 |
| A warning text prints once per run, with its count (D4449) | S4 |
| One project header per process (D4450) | S5 |
| The local config never records a project config generation older than the one on disk (D4453) | B2 |
| An entry update rebuilds is built at its branch head; one it does not rebuild gets no command on screen (D4442) | B1 |
| Off a terminal and in an agent session: the same lines, no ANSI, no redraw; `--json` unchanged (R9, G4, G11) | I1 |
| A failed run still prints "Rerun … to resume at …" (G3) | S2 |

## Slices

1. **Bug fixes** (`update-bugs`): B1, B2. Each ships alone, as a hotfix if wanted.
2. **Speed** (`update-speed`): P1 now; P2b later (D4443).
3. **The screen** (`update-screen`): S0, S1, S5 first, then S2–S7 side by side, then I1, then DOCU.

## Tasks

### B1: the catalog rebuild builds the branch head
- Acceptance: when update rebuilds a catalog entry whose build record is behind its branch, the build is of the
  branch head and the new record names it; an entry update does not rebuild gets the result line "go: 3 commits behind
  its branch" and no `run fugaro image build` advice; the nightly check is unchanged (O1).
- Files: `internal/cli/update_catalog_guard.go`, `internal/cli/init_images_catalog.go`,
  `internal/cli/update_catalog_guard_test.go`.
- Interfaces: consumes the guard's `catalogBuiltAt`; produces a `behind` count per entry.
- Tests: `TestUpdateCatalogRebuildBuildsBranchHead`, `TestUpdateCatalogBehindNamesNoCommand`.
- Command: `go test ./internal/cli/ -run 'TestUpdateCatalog|TestUpdateLeavesARunInFlightRunning' -count=1`.
- Red step: a fake catalog entry recorded at commit A, branch at B, base changed: the build spec names A.
- Depends on: none.
- Commit: `fix(update): a catalog rebuild builds the branch head (D4442)`.
- Reviewer tier: standard. Release note: "A catalog image update rebuilds now picks up its branch's new commits."

### B2: the project config generation never goes back
- Acceptance: after a run that publishes the project config and then writes the local config again, the file holds
  the published generation; a write never replaces a generation on disk with an older one.
- Files: `internal/cli/projectcfg_publish.go`, `internal/cli/init.go` (`writeConfig`), `internal/cli/init_images.go`
  (`record`), `internal/cli/update_config_generation_test.go` (new).
- Interfaces: none new.
- Tests: `TestUpdateKeepsThePublishedConfigGeneration`.
- Command: `go test ./internal/cli/ -run 'TestUpdateKeepsThePublishedConfigGeneration|TestUpdateLeavesARunInFlightRunning' -count=1`.
- Red step: publish (gen 2) through the copy, then a writer built from the stale config: the file reads gen 1.
- Depends on: none.
- Commit: `fix(update): the recorded project config generation never goes back (D4453)`.
- Reviewer tier: standard. Settles U1 in the commit body.

### P1: the runs-in-flight check reads in parallel
- Acceptance: `pauseFigures` reads pause records with at most 8 at once; each GCS read is bounded at 30s; with
  200 fake pauses the check makes the same answer as today.
- Files: `internal/cli/runs_prstate.go`, `internal/cli/update_in_flight.go`, `internal/cli/runs_prstate_test.go`.
- Tests: `TestPauseFiguresReadsInParallel`, `TestPauseFiguresSameAnswer`.
- Command: `go test -race ./internal/cli/ -run 'TestPauseFigures|TestUpdateLeavesARunInFlightRunning' -count=1`.
- Red step: a fake store that counts concurrent reads sees at most 1.
- Depends on: none.
- Commit: `perf(update): the runs-in-flight check reads pauses in parallel (D4454)`.
- Reviewer tier: standard.

### S0: the stage summary field and the groups
- Acceptance: `initflow.StageResult` has `Summary string \`json:"summary,omitempty"\``; `initflow.Group(name) string`
  answers one of the six groups (D4446) for every stage and tail-step name, and a test fails on a name with none.
- Files: `internal/initflow/loop.go` (the field only), `internal/initflow/groups.go` (new),
  `internal/initflow/groups_test.go` (new).
- Tests: `TestEveryStepHasAGroup`.
- Command: `go test ./internal/initflow/ -run 'TestEveryStepHasAGroup' -count=1`.
- Red step: the test lists the tail-step names and finds no group.
- Depends on: none.
- Commit: `feat(update): a stage summary field and six groups (D4445, D4446)`.
- Reviewer tier: standard.

### S1: no line for a no-op step
- Acceptance: on the update screen, a step that ends unchanged or skipped writes no line (the log still gets it); the
  spinner names it while it runs; `=` is not drawn on the update screen; other commands keep today's lines.
- Files: `internal/report/report.go`, `internal/report/style.go`, `internal/report/report_test.go`.
- Tests: `TestQuietUnchangedStepsLeaveNoLine`, `TestQuietUnchangedStepsStillLog`.
- Command: `go test ./internal/report/ -run 'TestQuiet' -count=1`.
- Red step: an unchanged step under the new option writes `=`.
- Depends on: none.
- Commit: `feat(report): a no-op step leaves no line when asked (D4441)`.
- Reviewer tier: standard.

### S2: the summary block
- Acceptance: `report.SummaryBlock` (header, group lines, other-count, To do, log path) and its `Render` write the
  header, one line per group that did something, the dim "· N other steps, nothing to change", the numbered To do
  list, and `Log: <path>`; colour and glyphs follow `report.Style` (G4 off a terminal); a failed run keeps the
  "Rerun … to resume at …" line above it.
- Files: `internal/report/summary.go` (new), `internal/report/summary_test.go` (new). `internal/report/report.go` is
  **not** touched (S1 holds it).
- Interfaces: consumes S0's groups; produces `SummaryBlock` for I1.
- Tests: `TestSummaryBlockRender`, `TestSummaryBlockPlain`, `TestSummaryBlockFailedKeepsRerun`.
- Command: `go test ./internal/report/ -run 'TestSummaryBlock' -count=1`.
- Red step: an empty block renders nothing.
- Depends on: S0 (the groups).
- Commit: `feat(report): the update summary block (D4447)`.
- Reviewer tier: standard.

### S3a, S3b, S3c: a summary for every step
- Acceptance: every stage and tail step that can end changed, warned or failed sets `Summary`, at most 60
  characters, written for people ("4 resources updated", "base 0.43.0; 3 catalog images rebuilt"); none is a cut of
  `Detail`.
- Files (a prediction; each part keeps to its group):
  - S3a, Preflight and Infrastructure: `internal/cli/init_stages.go` is **not** touched;
    `internal/cli/init_compute.go`, `internal/cli/init_firebase.go`, `internal/cli/init_rules_stage.go`,
    `internal/cli/update_summaries_infra_test.go` (new).
  - S3b, Images and Repositories: `internal/cli/init_retire.go`, `internal/cli/upgrade_cloud.go`,
    `internal/cli/update_summaries_images_test.go` (new). Not `init_images*.go` (S7 holds them; S7 writes those
    summaries).
  - S3c, Credentials & policy, This machine and the tail steps: `internal/cli/init_stages.go`,
    `internal/cli/init_policy_publish.go`, `internal/cli/init_policy_migrate.go`,
    `internal/cli/update_summaries_tail_test.go` (new).
- Tests: `TestStageSummaries<Group>` per part, each driving its stages through fakes.
- Command: `go test ./internal/cli/ -run 'TestStageSummaries' -count=1`.
- Red step: the stage ends changed with an empty `Summary`.
- Depends on: S0 (the field).
- Commit: `feat(update): <group> steps say what they did (D4445)`.
- Reviewer tier: standard.

### S4: a warning once, with what to do
- Acceptance: `initRun.warn` prints a text once per run and shows `(×N)` for repeats; every update warning ends with
  what to do or "no action needed"; the Bitbucket-token warnings print once each.
- Files: `internal/cli/init.go` (`warn` only), `internal/cli/update_retire_copies.go`,
  `internal/cli/update_profile_keys.go`, `internal/cli/update_warn_once_test.go` (new).
- Tests: `TestUpdateWarnsOnce`, `TestUpdateWarningsSayWhatToDo`.
- Command: `go test ./internal/cli/ -run 'TestUpdateWarn|TestMessagesAreLaconic' -count=1`.
- Red step: three plans, one warning text, three lines.
- Depends on: B2 (the same file, `init.go`).
- Commit: `feat(update): a warning prints once (D4449)`.
- Reviewer tier: standard.

### S5: nested commands run quietly
- Acceptance: one project header per process; the nested `image refresh` writes its step headings and "is done" to
  the log only and hands its stage one result; `printStep`'s `<name>: done:` lines move into the step's summary.
- Files: `internal/cli/project.go`, `internal/cli/image_refresh.go`, `internal/cli/update_check.go`,
  `internal/cli/update_quiet_nested_test.go` (new).
- Tests: `TestUpdatePrintsOneProjectHeader`, `TestNestedRefreshIsQuiet`.
- Command: `go test ./internal/cli/ -run 'TestUpdatePrintsOneProjectHeader|TestNestedRefreshIsQuiet|TestImageRefresh' -count=1`.
- Red step: an update over three repositories prints the header four times.
- Depends on: none.
- Commit: `feat(update): nested commands hand back one line (D4450)`.
- Reviewer tier: standard.

### S6: every line reaches the log; preflight lines fold into a step
- Acceptance: `runWriter` tees into the reporter's log; on the update screen, an `r.w` line that is not a warning, a
  prompt, a CONFIRM line or a left-for-you block (G1) is log-only; "config pinned", "job switch", "mapped N workflows",
  "removed … from the local config's profiles" and P2's "planning it once more" become the Preflight step's
  result and the log (D4443, D4448).
- Files: `internal/cli/init.go` (`runWriter`, `rootUnchanged`), `internal/cli/update_pin.go`,
  `internal/cli/update_job_model.go`, `internal/cli/update_job_model_migrate.go`,
  `internal/cli/update_log_tee_test.go` (new).
- Tests: `TestUpdateRunWriterReachesTheLog`, `TestUpdatePreflightLinesFold`, `TestReplanNoticeIsLogOnly`.
- Command: `go test ./internal/cli/ -run 'TestUpdateRunWriter|TestUpdatePreflightLines|TestReplanNotice|TestUpdateLeavesARunInFlightRunning' -count=1`.
- Red step: a line printed through `r.w` is missing from the log.
- Depends on: S4 and B2 (the same file, `init.go`; no behaviour needed).
- Commit: `feat(update): every line reaches the log; preflight lines fold (D4443, D4448)`.
- Reviewer tier: standard.

### S7: images, short and with progress
- Acceptance: on screen an image reads `<name> <tag> @<7 hex>`; the full reference is in the log; the catalog
  rebuild's running line shows `n/N <entry>` and the time elapsed; the Images stages set their `Summary`.
- Files: `internal/cli/init_images.go`, `internal/cli/init_images_catalog.go`, `internal/cli/imageref_short.go` (new),
  `internal/cli/update_images_screen_test.go` (new).
- Tests: `TestShortImageRef`, `TestCatalogRebuildShowsProgress`, `TestImagesStageSummary`.
- Command: `go test ./internal/cli/ -run 'TestShortImageRef|TestCatalogRebuildShowsProgress|TestImagesStageSummary' -count=1`.
- Red step: the screen holds a 150-character reference.
- Depends on: B1 and B2 (the same files); S0 (the field).
- Commit: `feat(update): short image names and catalog progress (D4451, D4452)`.
- Reviewer tier: standard.

### I1: wire the screen together
- Acceptance: update runs with the quiet option (S1), builds S2's `SummaryBlock` from the stage results and S0's
  groups, with the To do list from `left_for_you`, `needs-you` states and the plugin's restart, and prints it in place of `closingLine`; the line budget holds (D4444) with fakes for a repeat
  update and for a version change; with no terminal and in an agent session the lines are the same without ANSI.
- Files: `internal/cli/update_summary.go` (new), `internal/cli/report_flags.go`,
  `internal/cli/update_screen_budget_test.go` (new).
- Tests: `TestUpdateScreenLineBudgetNoop`, `TestUpdateScreenLineBudgetVersionChange`, `TestUpdateScreenPlain`,
  `TestUpdateSummaryToDo`.
- Command: `go test ./internal/cli/ ./internal/report/ -run 'TestUpdateScreen|TestUpdateSummary|TestTailStepsPrintLines|TestNoRawTerraformOnScreen|TestUpdateLeavesARunInFlightRunning' -count=1`.
- Red step: the version-change fake run writes more than 25 lines.
- Depends on: S1, S2, S3a–c, S4, S5, S6, S7 (the behaviour it joins and counts).
- Commit: `feat(update): the screen, the summary and the To do list (D4441, D4444, D4447)`.
- Reviewer tier: standard.

### DOCU: the documents
- Acceptance: every doc and skill that shows or describes update's screen (the `=` mark, the closing line, where the
  log is) says the new shape; `go test ./internal/cli/ -run Docs` and the plugin tests pass; release notes name the
  change and B1's behaviour.
- Files: predicted `docs/*.md` that show update output, `plugin/skills/update/SKILL.md`, `docs/releases/vNEXT.md`.
- Command: `go test ./internal/cli/ -run Docs -count=1 && go test ./plugin/ -run 'TestUpdateSkill' -count=1`.
- Depends on: I1.
- Commit: `docs(update): the new screen`.
- Reviewer tier: standard (plugin skills: security-reviewer by path).

### P2b: the installation root is rendered once (later)
- Acceptance: a version change plans and applies the installation root once: the base image pin, the catalog-check
  job and the credentials-service image are known before its first plan; a repeat update plans it zero times (NU3).
- Files: `internal/cli/init.go` (`installRoot`), `internal/cli/init_stages.go`, `internal/cli/update_one_plan_test.go`
  (new).
- Tests: `TestVersionChangePlansInstallationOnce`, `TestUpdateLeavesARunInFlightRunning`.
- Depends on: I1 and S6 (the same files). Launched only on the owner's separate go (D4443: "later").
- Commit: `perf(update): the installation root is planned once (D4443, amends D3477)`.
- Reviewer tier: opus (stage order and IAM-bearing Terraform).

## Parallel execution

| Level | Tasks |
| --- | --- |
| L0 | B1, B2, P1, S0, S1, S5 |
| L1 | S2, S3a, S3b, S3c, S4, S7 |
| L2 | S6 |
| L3 | I1 |
| L4 | DOCU, P2b (P2b only on its own go) |

S4 waits a level only because B2 writes `init.go` at L0; it needs nothing B2 computes.

**Critical path:** B2 → S4 → S6 → I1 → DOCU, five levels. It runs through the three writers of `init.go`, not
through any interface. The bug fixes and P1 are at L0 and can ship first, as a hotfix.

### Dependencies broken

None. The decoupling pass is on; it was tried on S2 → S3 (the renderer and the stages that fill it) with a contract
holding the field, the groups and the block's shape. `fugaro plan graph` reported no gain (path 4 tasks, weight 5
before; 5 tasks, weight 6.5 after), because the path runs through `init.go`, so the break was undone and the
field and groups are the small task S0.

### Dependencies kept

- **S4 → B2**: the same file, `init.go`; no behaviour needed, but no level holds two writers.
- **S6 → S4, B2**: the same file, `init.go`.
- **S7 → B1, B2**: the same files, `init_images*.go`.
- **S2, S3a–c, S7 → S0**: the field and the groups they use.
- **I1 → S1–S7**: it counts the lines they print (behaviour).
- **DOCU → I1**: the docs describe what I1 prints.
- **P2b → I1, S6**: the same files, and the owner's later go.

### Shared files

| File | Writers, by level |
| --- | --- |
| `internal/cli/init.go` | B2 (L0), S4 (L1, `warn` only), S6 (L2), P2b (L4) |
| `internal/cli/init_images.go` | B2 (L0), S7 (L1) |
| `internal/cli/init_images_catalog.go` | B1 (L0), S7 (L1) |
| `internal/cli/init_stages.go` | S3c (L1), P2b (L4) |
| `internal/cli/update_catalog_guard.go` | B1 (L0) |
| `internal/cli/update_profile_keys.go` | S4 (L1) |
| `internal/report/report.go`, `style.go` | S1 (L0) |
| `internal/report/summary.go` | S2 (L1) |
| `internal/initflow/loop.go`, `groups.go` | S0 (L0) |
| `internal/cli/report_flags.go` | I1 (L3) |

No level holds two writers of one file.

## Checks

- **Check 1350** (owner-run, after the release): `fugaro update` on project `fugaro`, twice. The first run's screen is
  ≤25 lines plus warnings and To do items; the second ≤12; both end with the summary and a log path that opens.
- **Check 1351** (owner-run): the "Checking for runs in flight" step of Check 1350's first run takes under 15s, and
  `project_config_generation` in the local config afterwards equals the generation `fugaro project config show
  --json` reports.

## After deploy

None beyond "run `fugaro update`". B1's change goes in the release notes' highlights, not in `### For operators`.
