# `fugaro update` output: implementation plan

Builds [spec.md](spec.md) as amended by [reconciliation.md](reconciliation.md). **Nothing is implemented, and no
task is approved: each needs the owner's explicit go.** Decisions D4440–D4444 were answered on 2026-12-18;
D4445–D4454 are the reconciliation's resolutions. D4442 and D4444 were amended after review (see the reconciliation).

## Conventions

- `CLAUDE.md`, and `.claude/rules/tests.md` for every `_test.go`. `internal/cli` is opted in to test labels: a new
  test file carries `//fugaro:labels update`; an existing one keeps its own label (`runs_prstate_test.go` is `runs`).
- **The update HARD RULE.** No task adds a step to the upgrade or a second command. `TestUpdateLeavesARunInFlightRunning`
  stays green in every task that touches `internal/cli/init*.go` or `update_*.go`.
- **Fugaro asks for nothing.** No task adds a prompt.
- **Laconic.** Every new on-screen string passes `TestMessagesAreLaconic`; the allowlist only shrinks. A summary
  (D4445) is at most 60 characters. `internal/cli/testdata/laconic_allowlist.txt` and `laconicAllowlistMax` are the one
  shared file the plan accepts at one level: a task only removes its own deleted messages' lines there, and the
  second to merge rebases.
- **G1–G11** of [cli-output-console-graph](../cli-output-console-graph/implementation-plan-output.md) hold: prompts,
  CONFIRM lines, left-for-you blocks and the "stopped at … fix:" line are never hidden (G1), `--json` stdout stays
  clean (G2), exit codes do not change (G3), no ANSI or carriage return off a terminal (G4), a failure prints its
  context on screen (G8), an agent sees the same default view (G11).
- **A field never changes meaning.** `StageResult.summary` and `todo` are added; `detail` keeps its meaning; no format version moves.
- Hermetic tests only: `internal/gcpfake`, `internal/testutil`, a fake Terraform; no secret-shaped literal.
- Targeted tests, never a whole package: each task's command below. Doc changes: `go test ./internal/cli/ -run Docs`.
- Boundaries. **Always**: the red test first; the decision numbers in the commit. **Ask first**: a new dependency,
  a stored record's schema. **Never**: a live cloud action by an agent; an edit under `.github/workflows/`; deleting a
  failing test.
- Rigor is `pro` for this repository (the default); the decoupling pass is on (`planning.decoupling: true`).

## Global constraints and review focus

| Constraint | Pinned by |
| --- | --- |
| A repeat update with nothing to change writes ≤12 lines to the terminal; a version change ≤25, plus one per warning and per To do item, and the in-flight lines (D4444, amended) | I1 |
| A no-op step leaves no line on the update screen; the spinner still names it while it runs (D4441) | S1, I1 |
| No screen line of update is a cut-off `Detail`: a step shows its `summary`, or its name (D4445) | S0 |
| Every stage and tail step belongs to one of six groups (D4446) | S0 |
| Every line `r.w` writes also reaches the log; the G1, G8 and in-flight lines stay on screen (D4448) | S6a |
| A warning text prints once per run, with its count; every update warning says what to do or "no action needed" (D4449) | S4, I1 |
| One project header per process; `update --check` prints as before (D4450) | S5 |
| The local config never records a project config generation older than the one on disk (D4453) | B2 |
| An entry update rebuilds is built at its branch head from a fresh copy; one it does not rebuild gets no command on screen; the nightly check is unchanged (D4442) | B1a, B1b |
| Off a terminal and in an agent session: the same lines, no ANSI, no redraw; `--json` unchanged (R9, G4, G11) | I1 |
| A failed run still prints "Rerun … to resume at …" (G3) | S2, I1 |
| A run in flight is untouched (the HARD RULE) | B1b, B2, S6a, P2b: `TestUpdateLeavesARunInFlightRunning` |

## Slices

1. **Bug fixes** (`update-bugs`): B1a then B1b, and B2. Each fix ships alone, as a hotfix if wanted.
2. **Speed** (`update-speed`): P1 now; P2b on the owner's go (D4443).
3. **The screen** (`update-screen`): S0, S1, S2, S5 first; then S3a–d and S4; then S6a and S7; then I1; then DOCU.

## Tasks

### B1a: a fresh copy of the definition at the head
- Acceptance: for a catalog entry whose build record is behind its branch, update stages a fresh copy at the branch
  head with `writeCatalogDockerfile` (through `gitprov.Opener`, as `image build` from anywhere does), composed with
  the bake plan the current copy carries, so its checkout stage stays; it hands the head commit and the staged
  generation on; the "no path under fugaro update writes a definition" comment in `image_build_catalog.go` is
  amended; when the copy may not be written (`builds/catalog/` is outside a launcher's grant) or cannot be read,
  the entry keeps its recorded commit and gets the info line `go: built at 9f94d55, its branch is at 625e272` in the
  catalog step's result; no `run fugaro image build` advice is printed anywhere.
- Files: `internal/cli/update_catalog_head.go` (new), `internal/cli/catalog_copy.go`,
  `internal/cli/image_build_catalog.go` (the comment), `internal/cli/update_catalog_guard.go`,
  `internal/cli/update_catalog_head_test.go` (new).
- Interfaces: produces, per entry, the head commit and the staged definition's generation and SHA256.
- Tests: `TestUpdateCatalogStagesTheHeadDefinition`, `TestUpdateCatalogKeepsTheBake`,
  `TestUpdateCatalogBehindNamesNoCommand`, `TestUpdateCatalogCopyRefusedKeepsItsCommit`,
  `TestUpdateCatalogContextEntryAtHead` (U5, per provider fake).
- Command: `go test ./internal/cli/ -run 'TestUpdateCatalogStages|TestUpdateCatalogKeepsTheBake|TestUpdateCatalogBehind|TestUpdateCatalogCopyRefused|TestUpdateCatalogContextEntry|TestCatalogGuard|TestWriteCatalogDockerfile' -count=1`.
- Red step: with the `gitprov` fake holding the definition at commit B and the record at A, nothing is staged at B.
- Depends on: none.
- Commit: `fix(update): stage a catalog entry's definition at its branch head (D4442)`.
- Reviewer tier: **opus** with an independent review (which commit a catalog image is built from).

### B1b: the rebuild builds the staged head
- Acceptance: when update rebuilds an entry B1a staged, the resubmit builds the head commit from the staged copy,
  through an override in `imageBuildOptions` and `catalogResubmitter`; the nightly check passes no override and still
  builds the recorded commit (O1); the build still passes `admitCatalogResubmit`.
- Files: `internal/cli/image.go` (`imageBuildOptions`), `internal/cli/image_build_catalog_resubmit.go`
  (`runCatalogResubmit` carries it), `internal/cli/catalog_resubmit.go`, `internal/cli/image_check_catalog.go`,
  `internal/cli/init_images_catalog.go`, `internal/cli/update_catalog_head_build_test.go` (new). Six files: the
  override is one field threaded through four of them.
- Tests: `TestUpdateCatalogRebuildBuildsBranchHead`, `TestNightlyCatalogCheckStillBuildsRecordedCommit`.
- Command: `go test ./internal/cli/ -run 'TestUpdateCatalogRebuild|TestNightlyCatalogCheck|TestCatalogResubmit|TestImageCheck|TestUpdateLeavesARunInFlightRunning' -count=1`.
- Red step: a staged head at B, the resubmit's build spec names A.
- Depends on: B1a (it builds what B1a stages: behaviour).
- Commit: `fix(update): a catalog rebuild builds the branch head (D4442)`.
- Reviewer tier: **opus** with an independent review. Release note: "A catalog image update rebuilds now picks up
  its branch's new commits."

### B2: the project config generation never goes back
- Acceptance: `publishSharedConfig` records the new generation into the engine's config as well as the copy;
  `writeLocalConfig` never replaces an on-disk `project_config_generation` with an older one; after a run that
  publishes and then writes the local config from a stale copy, the file holds the published generation.
- Files: `internal/cli/init.go` (`publishSharedConfig`, `writeLocalConfig`),
  `internal/cli/update_config_generation_test.go` (new).
- Tests: `TestUpdateKeepsThePublishedConfigGeneration`, `TestWriteLocalConfigNeverLowersTheGenerationAcrossWrites`.
- Command: `go test ./internal/cli/ -run 'TestUpdateKeepsThePublishedConfigGeneration|TestWriteLocalConfigNeverLowersTheGenerationAcrossWrites|TestUpdateLeavesARunInFlightRunning' -count=1`.
- Red step: publish (generation 2) through a copy, then `writeLocalConfig` from the stale config: the file reads 1.
- Depends on: none.
- Commit: `fix(update): the recorded project config generation never goes back (D4453)`.
- Reviewer tier: standard. The commit body names the writer that printed the owner's diff (U1).

### P1: the runs-in-flight check reads in parallel
- Acceptance: `pauseFigures` reads pause records with at most 8 at once; each GCS read is bounded at 30s; with 200
  fake pauses the check gives the same answer as today.
- Files: `internal/cli/runs_prstate.go`, `internal/cli/update_in_flight.go`, `internal/cli/runs_prstate_test.go`.
- Tests: `TestPauseFiguresReadsInParallel`, `TestPauseFiguresSameAnswer`.
- Command: `go test -race ./internal/cli/ -run 'TestPauseFigures|TestUpdateLeavesARunInFlightRunning' -count=1`.
- Red step: a fake store that counts concurrent reads sees at most 1.
- Depends on: none.
- Commit: `perf(update): the runs-in-flight check reads pauses in parallel (D4454)`.
- Reviewer tier: standard.

### P1b: the pause step names the count it read when it is slow
- Acceptance: when the runs-in-flight check's pause walk takes over 10s, the step's line names the number of pause
  records it read (`read 143 pauses`); under 10s the line is unchanged. The figure is the walk's own count, never a guess.
- Files: `internal/cli/runs_prstate.go`, `internal/cli/update_in_flight.go`, `internal/cli/runs_prstate_test.go`.
- Tests: `TestPauseFiguresNamesTheCountWhenSlow`, `TestPauseFiguresQuietWhenFast` (a fake clock; each arm through the real step).
- Command: `go test ./internal/cli/ -run 'TestPauseFigures|TestUpdateLeavesARunInFlightRunning' -count=1`.
- Red step: with a fake clock past 10s the line names no count.
- Depends on: none (P1 landed).
- Commit: `feat(update): a slow pause walk names the count it read (D4454)`.
- Reviewer tier: standard.

### S0: the stage summary, the To do lines and the groups
- Acceptance: `initflow.StageResult` and `Outcome` carry `Summary string` (`json:"summary,omitempty"`) and
  `Todo []string` (`json:"todo,omitempty"`), redacted like `Detail`; a step's screen line shows its `Summary`, or its
  name when it has none, never `Short(Detail)` (amended: Summary if set, else Detail; the name-only rule is I1's); `initflow.Group(name) string` answers one of the six groups (D4446)
  for every stage name and for the names it is given (the tail steps' names live in `internal/cli`; S3a's test checks
  them), and `TestEveryStepHasAGroup` fails on a stage with none.
- Files: `internal/initflow/loop.go`, `internal/initflow/stage.go`, `internal/initflow/groups.go` (new),
  `internal/initflow/groups_test.go` (new).
- Tests: `TestEveryStepHasAGroup`, `TestScreenLineShowsSummaryOrName`, `TestSummaryIsRedacted`.
- Command: `go test ./internal/initflow/ -run 'TestEveryStepHasAGroup|TestScreenLineShowsSummaryOrName|TestSummaryIsRedacted' -count=1`.
- Red step: a step with a long `Detail` and no summary draws a line ending in "…".
- Depends on: none.
- Commit: `feat(update): a stage summary, To do lines and six groups (D4445, D4446)`.
- Reviewer tier: standard.

### S1: no line for a no-op step
- Acceptance: under a new reporter option, a step that ends unchanged or skipped writes no line (the log still gets
  it); the spinner names it while it runs; other commands keep today's lines; `Reporter.RerunLine()` returns the
  "Rerun … to resume at …" line `closingLine` would print, or "" (for the summary block).
- Files: `internal/report/report.go`, `internal/report/style.go`, `internal/report/report_test.go`.
- Tests: `TestQuietUnchangedStepsLeaveNoLine`, `TestQuietUnchangedStepsStillLog`, `TestRerunLine`.
- Command: `go test ./internal/report/ -run 'TestQuiet|TestRerunLine' -count=1`.
- Red step: an unchanged step under the option writes `=`.
- Depends on: none.
- Commit: `feat(report): a no-op step leaves no line when asked (D4441)`.
- Reviewer tier: standard.

### S2: the summary block
- Acceptance: `report.SummaryBlock` (header, group lines, other-count, To do, log path) and its `Render` write the
  header, one line per group that did something, the dim "· N other steps, nothing to change", the numbered To do
  list and `Log: <path>`; groups are plain strings (`internal/report` cannot import `internal/initflow`, which
  imports it); colour and glyphs follow `report.Style`; a `Rerun` field, when set, prints above the block (I1 fills
  it from S1's `RerunLine`).
- Files: `internal/report/summary.go` (new), `internal/report/summary_test.go` (new).
- Tests: `TestSummaryBlockRender`, `TestSummaryBlockPlain`, `TestSummaryBlockFailedKeepsRerun`.
- Command: `go test ./internal/report/ -run 'TestSummaryBlock' -count=1`.
- Red step: the test calls a `Render` that does not exist.
- Depends on: none.
- Commit: `feat(report): the update summary block (D4447)`.
- Reviewer tier: standard.

### S3a–S3d: summaries for the steps that matter
- Acceptance: each step below that can end changed, warned or failed sets a `Summary` of at most 60 characters,
  written for people ("4 resources updated", "installed 0.43.0"), never a cut of `Detail`. The steps not named fall
  back to their name (D4445).
- Files:
  - S3a, the engine stages (installation, Firebase, installation-2, credentials service: `engineStage.Apply`), the
    policy stage, and the 15 tail steps: `tailStep` gains a summary and To do lines and keeps a result per tail step
    (name, state, summary, todo) for the summary block, without changing `--json`; its test checks every tail-step
    name has a group (D4446). Files: `internal/cli/init_stages.go`, `internal/cli/init_policy_migrate.go`,
    `internal/cli/update_summaries_engine_test.go` (new).
  - S3b, repositories and this machine: `internal/cli/init_repo_stage.go`, `internal/cli/init_checkout_upgrade.go`
    (its `cloud: done:` lines become the summary), `internal/cli/init_plugin_stage.go` (its `printStep` call becomes
    the summary and the To do "Restart running Claude Code sessions"; `printStep` itself is unchanged, so
    `update --check` prints as before), `internal/cli/initsecrets.go`, `internal/cli/update_summaries_repos_test.go`
    (new).
  - S3c, credentials: `internal/cli/update_keys.go`, `internal/cli/update_route.go`, `internal/cli/update_lift.go`,
    `internal/cli/update_model_prices.go`, `internal/cli/update_summaries_creds_test.go` (new).
  - S3d, the rest of the policy group: `internal/cli/update_repos.go`, `internal/cli/update_workspace.go`,
    `internal/cli/update_version_stamp.go`, `internal/cli/init_layer_stage.go`,
    `internal/cli/update_summaries_layer_test.go` (new).
- Tests: `TestStageSummariesEngine`, `TestEveryTailStepHasAGroup`, `TestTailStepSummary`, `TestStageSummariesRepos`,
  `TestPluginStageAsksForARestart`, `TestStageSummariesCreds`, `TestStageSummariesLayer`.
- Command: `go test ./internal/cli/ -run 'TestStageSummaries|TestEveryTailStepHasAGroup|TestTailStepSummary|TestPluginStageAsksForARestart|TestTailStepsPrintLines|TestUpdateTailStepWarned' -count=1`.
- Red step: the stage ends changed with an empty `Summary`.
- Depends on: S0 (the fields).
- Commit: `feat(update): <group> steps say what they did (D4445)`.
- Reviewer tier: standard.

### S4: a warning once
- Acceptance: `initRun.warn` prints a text once per run and counts its repeats (`warnRepeats`, mutex-guarded; I1
  draws the `(×N)`); a repeat still lands in `res.Warnings`, so `--json` and a tail step's "warned" state do not change; the warnings in S4's files say what to
  do or "no action needed"; the Bitbucket-token warnings print once each.
- Files: `internal/cli/init.go` (`warn` only), `internal/cli/update_retire_copies.go`,
  `internal/cli/update_profile_keys.go`, `internal/cli/update_warn_once_test.go` (new).
- Tests: `TestUpdateWarnsOnce`, `TestUpdateWarnCountShown` (I1's), `TestRepeatedWarningStaysInJSON`, `TestRetiredCopyWarningsSayNoActionNeeded`.
- Command: `go test ./internal/cli/ -run 'TestUpdateWarnsOnce|TestRepeatedWarningStaysInJSON|TestRetiredCopyWarnings|TestUpdateTailStepWarned|TestMessagesAreLaconic' -count=1`.
- Red step: three plans, one warning text, three lines.
- Depends on: B2 (the same file, `init.go`).
- Commit: `feat(update): a warning prints once (D4449)`.
- Reviewer tier: standard.

### S5: nested commands run quietly
- Acceptance: one project header per process; inside update, the nested `image refresh` writes its step headings and
  "is done" to the log only and hands its stage one result; `printStep` and `fugaro update --check` are unchanged.
- Files: `internal/cli/project.go`, `internal/cli/image_refresh.go`, `internal/cli/update_quiet_nested_test.go` (new).
- Tests: `TestUpdatePrintsOneProjectHeader`, `TestNestedRefreshIsQuiet`.
- Command: `go test ./internal/cli/ -run 'TestUpdatePrintsOneProjectHeader|TestNestedRefreshIsQuiet|TestImageRefresh|TestUpdateCheck' -count=1`.
- Red step: an update over three repositories prints the header four times.
- Depends on: none.
- Commit: `feat(update): nested commands hand back one line (D4450)`.
- Reviewer tier: standard.

### S6a: every line reaches the log
- Acceptance: `runWriter`, `r.notes()` and `r.progress()` tee into the reporter's log, and lines written before the
  reporter opens are held and written to it, redacted, when it does; a tail step's buffered lines reach the log; P2's "planning it once more" notice and the four pre-loop
  info lines ("config pinned", "job switch", "mapped N workflows", "removed … from the local config's profiles") are
  log-only (D4443, F12; the generic "a plain `r.w` line is log-only" flip is I1's, see Amendments); if `jobModelLines` writes elsewhere than `r.w`, S6a routes it (U4).
- Files: `internal/cli/init.go` (`runWriter`, `notes`, `progress`, `rootUnchanged`), `internal/cli/update_in_flight.go`,
  `internal/cli/update_job_model_migrate.go` (only if U4 needs it),
  `internal/cli/update_log_tee_test.go` (new).
- Tests: `TestUpdateRunWriterReachesTheLog`, `TestUpdateEarlyLinesReachTheLog`, `TestReplanNoticeIsLogOnly`,
  `TestPreLoopInfoLinesAreLogOnly`,
  `TestInFlightLinesStayOnScreen`, `TestFailedStepLinesStayOnScreen`, `TestUpdateEarlyLinesAreRedacted`,
  `TestTailStepLinesReachTheLog`.
- Command: `go test ./internal/cli/ -run 'TestUpdateRunWriter|TestUpdateEarlyLines|TestReplanNotice|TestPreLoopInfoLines|TestInFlightLinesStayOnScreen|TestFailedStepLines|TestTailStepLinesReachTheLog|TestUpdateLeavesARunInFlightRunning' -count=1`.
- Red step: a line printed through `r.w` is missing from the log.
- Depends on: B2, S4 (the same file, `init.go`); P1 (the same file, `update_in_flight.go`).
- Commit: `feat(update): every line reaches the log (D4443, D4448)`.
- Reviewer tier: standard.

### S7: images, short and with progress
- Acceptance: on screen an image reads `<name> <tag> @<7 hex>`; the full reference is in the log; the catalog
  rebuild's running line shows `n/N <entry>` and the time elapsed; the Images stages set their `Summary`.
- Files: `internal/cli/init_images.go`, `internal/cli/init_images_catalog.go`, `internal/cli/imageref_short.go` (new),
  `internal/cli/update_images_screen_test.go` (new).
- Tests: `TestShortImageRef`, `TestCatalogRebuildShowsProgress`, `TestImagesStageSummary`.
- Command: `go test ./internal/cli/ -run 'TestShortImageRef|TestCatalogRebuildShowsProgress|TestImagesStageSummary' -count=1`.
- Red step: the screen holds a 150-character reference.
- Depends on: B1b (the same file, `init_images_catalog.go`); S0 (the field).
- Commit: `feat(update): short image names and catalog progress (D4451, D4452)`.
- Reviewer tier: standard.

### I1: wire the screen together
- Acceptance: update runs with S1's option, builds S2's `SummaryBlock` from the stage results, S0's groups and every
  step's `Todo` (the loop stages' results and S3a's tail-step results), with S1's `RerunLine` above it on a failure,
  and prints it where `r.rep.Summary()` runs today; the line budget holds (D4444) with fakes and
  nothing in flight, for a repeat update and for a version change; with no terminal and in an agent session the lines
  are the same without ANSI; a census fails on an update warning that says neither what to do nor "no action needed".
- Files: `internal/cli/update_screen_summary.go` (new; `update_summary.go` is RL4's backfill), `internal/cli/report_flags.go`, `internal/cli/init_stages.go` (the
  `Summary()` call sites), `internal/cli/update_screen_budget_test.go` (new),
  `internal/cli/update_warnings_census_test.go` (new).
- Tests: `TestUpdateScreenLineBudgetNoop`, `TestUpdateScreenLineBudgetVersionChange`, `TestUpdateScreenPlain`,
  `TestUpdateScreenToDo`, `TestUpdateWarningsSayWhatToDo`.
- Command: `go test ./internal/cli/ -run 'TestUpdateScreen|TestUpdateWarningsSayWhatToDo|TestTailStepsPrintLines|TestNoRawTerraformOnScreen|TestUpdateLeavesARunInFlightRunning' -count=1`.
- Red step: the version-change fake run writes more than 25 lines.
- Depends on: S1, S2, S3a–d, S4, S5, S6a, S7 (the lines it counts and joins).
- Commit: `feat(update): the screen, the summary and the To do list (D4441, D4444, D4447)`.
- Reviewer tier: standard.

### DOCU: the documents
- Acceptance: every doc and skill that shows or describes update's screen (the `=` mark, the closing line, where the
  log is) says the new shape; the Docs and plugin tests pass; the release notes (`docs/releases/vX.Y.Z.md` of the
  release that ships it) name the change and B1's.
- Files: predicted `docs/*.md` that show update output, `plugin/skills/update/SKILL.md`, `docs/releases/vX.Y.Z.md`.
- Command: `go test ./internal/cli/ -run Docs -count=1 && go test ./plugin/ -run 'TestUpdateSkill' -count=1`.
- Depends on: I1.
- Commit: `docs(update): the new screen`.
- Reviewer tier: security-reviewer by path (plugin skills).

### P2b: the installation root is planned twice on a version change
- Acceptance: a version change plans and applies the installation root twice: once with the base image pin, the
  catalog-check, reports and profile jobs and the services' URLs the outputs already carry, all known before its first
  plan, and once for the credentials-service image after the policy node (the owner's ruling of 2026-11-10 keeps that
  order; amended 2026-12-20 from "once"); a first setup still needs its second apply, because the registry does not
  exist yet; a repeat update plans it zero times (NU3).
- Files: `internal/cli/init.go` (`installRoot`), `internal/cli/init_stages.go`, `internal/cli/update_one_plan_test.go`
  (new).
- Tests: `TestVersionChangePlansInstallationOnce`, `TestUpdateLeavesARunInFlightRunning`.
- Command: `go test ./internal/cli/ -run 'TestVersionChangePlansInstallationOnce|TestUpdateLeavesARunInFlightRunning' -count=1`.
- Red step: a fake version change counts three plans of the installation root.
- Depends on: I1, S6a (the same files). Launched only on the owner's separate go (D4443: "later").
- Commit: `perf(update): a version change plans the installation root twice (D4443, amends D3477)`.
- Reviewer tier: opus (update's stage order and the Terraform that carries IAM).

## Parallel execution

| Level | Tasks |
| --- | --- |
| L0 | B1a, B2, P1, S0, S1, S2, S5 |
| L1 | B1b, S3a, S3b, S3c, S3d, S4 |
| L2 | S6a, S7 |
| L3 | I1 |
| L4 | DOCU, P2b (P2b only on its own go) |

**Critical path:** five levels, along three chains of the same length: B1a → B1b → S7 → I1 → DOCU (the one
`fugaro plan graph` names), B2 → S4 → S6a → I1 → DOCU (three writers of `init.go`), and S0 → S3a → … → I1 (the
field). B2 and P1 are at L0 and B1a/B1b at L0–L1, so the bug fixes and P1 can ship first, as a hotfix.

### Dependencies broken

None. The decoupling pass is on. It was tried on S2 → S3 with a contract holding the field, the groups and the
block's shape; `fugaro plan graph` reported no gain, because the path runs through `init.go`, and S2 turned out to
need no code of S0 at all (`internal/report` takes the groups as plain strings), so the edge is gone rather than
broken.

### Dependencies kept

- **S3a–d, S7 → S0**: they write the fields S0 adds.
- **S4 → B2; S6a → B2, S4**: the same file, `init.go`.
- **S6a → P1**: the same file, `update_in_flight.go`.
- **B1b → B1a**: it builds what B1a stages.
- **S7 → B1b**: the same file, `init_images_catalog.go`.
- **I1 → S1, S2, S3a–d, S4, S5, S6a, S7**: it counts the lines they print (behaviour).
- **DOCU → I1**: the docs describe what I1 prints.
- **P2b → I1, S6a**: the same files, and the owner's later go.

### Shared files

| File | Writers, by level |
| --- | --- |
| `internal/cli/init.go` | B2 (L0), S4 (L1, `warn` only), S6a (L2), P2b (L4) |
| `internal/cli/init_stages.go` | S3a (L1), I1 (L3), P2b (L4) |
| `internal/cli/init_images_catalog.go` | B1b (L1), S7 (L2) |
| `internal/cli/update_in_flight.go` | P1 (L0), S6a (L2) |
| `internal/cli/update_catalog_guard.go`, `catalog_copy.go`, `image_build_catalog.go`, `update_catalog_head.go` | B1a (L0) |
| `internal/cli/image.go`, `image_build_catalog_resubmit.go`, `catalog_resubmit.go`, `image_check_catalog.go` | B1b (L1) |
| `internal/cli/update_profile_keys.go` | S4 (L1) |
| `internal/cli/init_images.go` | S7 (L2) |
| `internal/cli/project.go`, `image_refresh.go` | S5 (L0) |
| `internal/cli/init_plugin_stage.go` | S3b (L1) |
| `internal/report/report.go`, `style.go` | S1 (L0) |
| `internal/report/summary.go` | S2 (L0) |
| `internal/initflow/loop.go`, `stage.go`, `groups.go` | S0 (L0) |
| `internal/cli/report_flags.go` | I1 (L3) |
| `internal/cli/testdata/laconic_allowlist.txt` | removal-only, any task (the accepted exception, above) |

No level holds two writers of one file, apart from the allowlist's removals.

## Checks

- **Check 1410** (owner-run, after the release): `fugaro update` on project `fugaro`, twice, with no run in flight.
  The first run's screen is ≤25 lines plus warnings and To do items; the second ≤12; both end with the summary and a
  log path that opens.
- **Check 1411** (owner-run): the "Checking for runs in flight" step of Check 1410's first run takes under 15s, and
  `project_config_generation` in the local config afterwards equals the generation `fugaro project config show
  --json` reports.

## After deploy

None beyond "run `fugaro update`". B1's change goes in the release notes' highlights, not in `### For operators`.

## Amendments 2026-12-19

- **B1a and B1b are one task**, landed as #5947 `fix(update): a catalog rebuild stages and builds its branch head`.
- **S4** only counts a repeated warning (`warn`'s map is mutex-guarded). **I1** draws `(×N)`: it reads `warnRepeats` per
  step, appends it, and resets it per step (`TestUpdateWarnCountShown`). S4 landed as #5940.
- **S0**'s acceptance: the screen shows Summary if set, else Detail; the name-only rule moves to I1. S0 landed as #5945.
- **B2** landed as #5934; its test is `TestWriteLocalConfigNeverLowersTheGenerationAcrossWrites`. The reconciliation's U1 is settled by it.
- **S6a** landed as #5953 with a narrower rule: the tee into the log, and four named pre-loop lines log-only. The generic
  "a plain `r.w` line is log-only" flip, with the replay of a failed step's diverted lines, is I1's.
- **S3a–S3d and S7** landed (#5948, #5956, #5961, #5962, #5959).
- **P1b** carries D4454's second sentence ("the step's line names the count it read when it takes over 10s"); the owner
  said to add the task on 2026-12-19.
