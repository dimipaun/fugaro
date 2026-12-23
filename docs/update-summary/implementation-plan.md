# Implementation plan: update summary

Builds `spec.md` as amended by `reconciliation.md`.

**Status: nothing is implemented; no task is approved; each needs the owner's explicit go.** Answers that shaped the plan:
- D4890: on a 403 or 429, read where `releases/latest` points (T1).
- D4891: a missed raise is a warning line and a Next item, exit 0 (T2).
- D4892: the summary says what changed (T3–T8).
- D4893: 0.47.0. Task pull requests target `integration/0.47.0`.

## Conventions

- `CLAUDE.md` and `.claude/rules/tests.md`. A new or changed test file in `internal/cli` carries its `//fugaro:labels`.
- A test name below that is not in the code today is a new test. Hermetic only: `httptest`, `internal/gcpfake`, `t.TempDir()`.
- A summary is at most 60 characters (D4445), a message under about 140.
- **Always:** the named tests, plus `go build ./... && gofmt -l . && go vet ./...`, and `go test ./internal/cli/ -run Docs -count=1` when a doc changes. **Ask first:** a new `--json` field. **Never:** a prompt, a `.github/workflows` edit, a live cloud action by an agent.
- `--json`: `warned` and `summary` already exist on a stage's result and keep their meaning. No format version moves.
- The decoupling pass is on (`planning.decoupling: true`).

**Waits outside this plan.** `update-reliability` P1 (PR #6359) writes `init.go`, `init_stages.go` and `update_screen_summary.go`; Q2 writes `init.go`, `update_screen_summary.go` and `init_retire.go`. T5 and T8 launch after both merge. Open PRs #6364, #6367 and #6370 write `init.go` and `init_retire.go` (T8): launch after them, or rebase over whichever lands first. T6 shares `init_images_catalog.go` with `update-reliability` T4, not merged yet: launch after it, or rebase the same way. T1, T3 and T7 wait for nothing.

## Global constraints and review focus

- An unknown is never read as "published" or as "not published" (T1 `TestLatestFallbackOnlyConfirms`).
- No lookup follows a redirect (`TestPublishedRefusesARedirect`, kept; T1 `TestLatestFallbackFollowsNothing`).
- A failed lookup never stops an agent's session at this step (T2 `TestStampMissDoesNotStopAnAgentSession`).
- An update with nothing to change names no change (T9 `TestNoopUpdateNamesNoChange`).
- No work left for a person is lost from the screen (T3 `TestRepoNoticeIsANextItem`, `TestPlanOnlyStillPrintsNotices`).

## Slice 1: stamp-raise

### T1: the release lookup survives a rate limit
- Acceptance:
  - On a 403 or 429 from the API, `Published` asks `https://github.com/<Repo>/releases/latest` once, without following the redirect.
  - A 3xx whose `Location` is exactly `https://github.com/<Repo>/releases/tag/v<version>` answers true. Everything else returns the API's own error.
  - That error is `*updatecheck.RefusedError{Status int, Reset time.Time}`. `Reset` comes from `X-RateLimit-Reset`, only when `X-RateLimit-Remaining` is 0 and the time is ahead; else it is zero. It is in the error's text, so it reaches the log.
  - Both requests share the one `FetchTimeout`. No credential is sent.
- Files: `internal/updatecheck/published.go`, `internal/updatecheck/published_test.go`, `internal/cli/update_version_stamp.go` (the call and its endpoint seam only), `docs/required-version-stamp/README.md` and `docs/required-version-stamp/reconciliation.md` (D3269 amended by D4890).
- Interfaces: produces `RefusedError`; `Published` takes the latest-page URL as a parameter, as it takes the API's.
- Tests: `TestLatestFallbackConfirmsThisRelease`, `TestLatestFallbackOnlyConfirms` (another tag, another host, a longer tag, a 200, a 404), `TestLatestFallbackFollowsNothing`, `TestRefusedErrorCarriesTheReset`, `TestRefusedErrorIgnoresAResetThatIsNotALimit`, `TestNoFallbackOnANetworkFailure`; `TestLookupFailureIsAnError` and `TestPublishedRefusesARedirect` kept.
- Command: `go test ./internal/updatecheck/ -count=1 && go test ./internal/cli/ -run 'Stamp|Docs' -count=1`
- Red step: a 403 with the redirect in place is an error today.
- Depends on: none.
- Commit: `fix(update): confirm the release from its latest page when GitHub's API refuses (D4890)`
- Reviewer tier: opus with an independent review. The answer decides a fence on every member of the project.

### T2: a missed raise is on the screen
- Acceptance:
  - When the lookup fails, `Apply` returns `Outcome{Warned: true}` with the summary `required CLI still 0.45.1`, or `required CLI not set`. `endStep` draws a warned "done" step with the warning mark, and with its detail when it has no summary (the policy and repo-settings stages have such outcomes).
  - `owe`, called from `Apply`, gets the Next item of R8: the cause, the command with the run's `--project`, and the time or `again later`.
  - The exit code stays 0, and an agent's session goes on to the later stages.
  - A build that is not a published release keeps today's log line and no warning.
  - A raise reads `required CLI 0.45.1 → 0.46.0`; a first stamp reads `required CLI 0.46.0`.
- Files: `internal/initflow/loop.go`, `internal/cli/update_version_stamp.go`, `internal/cli/update_version_stamp_test.go`, `internal/cli/update_summaries_layer_test.go`, `docs/design/update-in-flight.md` (the version-stamp row).
- Interfaces: consumes `RefusedError` (T1).
- Tests: `TestStampMissWarnsAndNamesTheRerun`, `TestStampMissWithNoResetTime`, `TestStampMissOnAProjectWithNoStamp`, `TestStampMissDoesNotStopAnAgentSession`, `TestStageSummariesStamp` (its phrase moves), `TestDevBuildLeavesTheStampAlone` (kept).
- Command: `go test ./internal/initflow/ -count=1 && go test ./internal/cli/ -run 'Stamp|ReposMove|Policy.*Warn|StageSummaries|Docs' -count=1`
- Red step: the first test finds the step counted as unchanged.
- Depends on: T1 (`RefusedError`, and one file, `internal/cli/update_version_stamp.go`).
- Commit: `fix(update): a required CLI that was not raised is a warning with its next step (D4891)`
- Reviewer tier: standard.

## Slice 2: true-summary

### T3: work left for a person is a Next item, not a change
- Acceptance:
  - `noticeRepoValues`, `noticeClaudeGate` and `noticeConfigVersions` report through one helper, `oweRepoLines`. It writes each full line to `stageDetail()` and calls `owe` with `<repo>: <file>: <edit>`, the text `doctor` prints. Repositories with the same edit share one item: up to three names, then `and N more`.
  - A run that draws no summary (`drawsSummary` is false, as under `--plan-only`) prints the lines to `r.w` as today and owes nothing.
  - The step is then unchanged with no edit to `tailStep`. `reportRepos` and `--json` are unchanged.
- Files: `internal/cli/repo_notices.go`, `internal/cli/claude_gate.go`, `internal/cli/doctor_config_version.go`, `internal/cli/repo_notices_owed_test.go` (new), `internal/cli/update_screen_budget_test.go`.
- Interfaces: produces `(*initEngine).oweRepoLines([]initflow.RepoLine)`.
- Tests: `TestRepoNoticeIsANextItem`, `TestSameEditIsOneNextItem`, `TestNoticeStepIsUnchanged`, `TestPlanOnlyStillPrintsNotices`, `TestUpdateScreenPlain` (its "needs you" line moves to Next).
- Command: `go test ./internal/cli/ -run 'RepoNotice|SameEdit|NoticeStep|PlanOnlyStill|TailStep|UpdateScreen|ClaudeGate|ConfigVersion|DeprecatedVersion|UpdateFromThePreviousRelease' -count=1`, plus the tests in `repo_notices_test.go` by name.
- Red step: a version 1 `fugaro.yaml` gives a Credentials & policy phrase and no Next item today.
- Depends on: none.
- Commit: `fix(update): a repository's own edit is a next step, not a change (D4892)`
- Reviewer tier: standard.

### T4: the other steps that change nothing say so
- Acceptance:
  - `offerRetiredKeyRemoval` writes its diff to `stageDetail()` and calls `oweRepoLines`; the item ends `(diff in the log)`.
  - `reportOrchestratorSize` uses `r.warn`.
  - `reindexRunIndex`'s "rebuilding from the runs bucket" and "holds the index" lines go to `stageDetail()`; a finished walk still prints and is a change.
- Files: `internal/cli/update_layer_routing.go`, `internal/cli/update_orchestrator_size.go`, `internal/cli/update_runindex.go`, `internal/cli/update_quiet_steps_test.go` (new), and the existing tests of the three that pin the old place of a line.
- Interfaces: consumes `oweRepoLines` (T3).
- Tests: `TestLayerRoutingOfferIsANextItem`, `TestOrchestratorSizeIsAWarning`, `TestHeldRunIndexIsUnchanged`, `TestTheFileRemovalIsOfferedAsADiff` and `TestUpdateLeavesTheRebuildToTheWriterThatHoldsTheLease` (kept, reading the log).
- Command: `go test ./internal/cli/ -run 'LayerRouting|FileRemoval|OfferedRemoval|OrchestratorSize|RunIndex|Reindex|LeavesTheRebuild' -count=1`
- Red step: each step is drawn as changed today.
- Depends on: T3 (calls its helper, whose plan-only and grouping behaviour T4's tests read).
- Commit: `fix(update): a step that only reports is not a change`
- Reviewer tier: standard.

### T5: infrastructure, credentials and locations
- Acceptance:
  - `writeRecordedLocations` compares through `localcfg.CanonicalConfig`; a second update prints no locations line. A real change reads `data locations recorded`.
  - The installation stages read `5 cloud resources updated`, or `changed` when any resource was created, replaced or deleted; one reads `1 cloud resource updated`. Two stages of a group are one total, `changed` if either is.
  - The credentials-service stage reads `credentials service updated`.
- Files: `internal/cli/init_stages.go`, `internal/cli/update_screen_summary.go`, `internal/cli/update_summaries_engine_test.go`, `internal/cli/update_screen_todo_test.go`, `internal/cli/init_report_test.go`, `internal/cli/locations_end_to_end_test.go`.
- Interfaces: none outside the package.
- Tests: `TestUnchangedLocationsSayNothing` (a config split in two files), `TestResourcesTextAddsUp`, `TestCredentialsServiceSummary`; `TestStageSummariesEngine` and `TestUpdateDefaultOutputIsShort` move with the wording; `TestAnInstallationFromBeforeTheRecordConverges` kept.
- Command: `go test ./internal/cli/ -run 'Locations|TheRecord|ResourcesText|CredentialsServiceSummary|StageSummariesEngine|DefaultOutput|UpdateScreen|SummaryBlock' -count=1`
- Red step: `TestUnchangedLocationsSayNothing` fails on a split config.
- Depends on: none here; `update-reliability` P1 and Q2.
- Commit: `fix(update): the summary says what changed, and an unchanged record is silent (D4892)`
- Reviewer tier: standard.

### T6: images wording
- Acceptance:
  - A moved base reads `base 0.45.1 → 0.46.0`; a first pin reads `base 0.46.0`; several kinds read `3 base images → 0.46.0`. The old version is the pin `record` replaced. With a copied release image too: `, release images copied`.
  - The catalog reads `3 catalog images rebuilt`.
- Files: `internal/cli/init_images.go`, `internal/cli/init_images_catalog.go`, `internal/cli/init_images_test.go`, `internal/cli/update_images_screen_test.go`.
- Interfaces: none outside the package.
- Tests: `TestBasePinSummaryNamesBothVersions`, `TestFirstBasePinSummary`, `TestCatalogRebuildShowsProgress` (its phrase moves).
- Command: `go test ./internal/cli/ -run 'BasePin|Images|CatalogRebuild' -count=1`
- Red step: the first test finds `base image`.
- Depends on: none here; `update-reliability` T4.
- Commit: `fix(update): the summary names the base's old and new version (D4892)`
- Reviewer tier: standard.

### T7: checkout and plugin
- Acceptance:
  - `refreshPlan.current()` ignores planned builds for every repository: the build step builds nothing. A refresh with every base at its pin is `stepCurrent`, and the checkout stage is then unchanged.
  - "On new base" is gone. A skip reads `1 repository skipped`; a refresh that pinned a base itself reads `base <version> pinned`.
  - With nothing pinned and a repository skipped, the stage ends warned, not changed, with that summary; the same when every repository is skipped. Today `Apply` gives a summary only when something was done.
  - A legacy check job moved while the plan is current stays in the log, as today.
  - The plugin reads `plugin 0.46.0`.
- Files: `internal/cli/image_refresh.go`, `internal/cli/upgrade_cloud.go`, `internal/cli/init_checkout_upgrade.go`, `internal/cli/init_plugin_stage.go`, `internal/cli/update_summaries_repos_test.go`, `internal/cli/image_refresh_upgrade_test.go`, and `internal/cli/update_converge_test.go` and `internal/cli/update_repo_blocked_test.go`, which look for `installed <release>`.
- Interfaces: none outside the package.
- Tests: `TestRepoWithNothingPinnedIsCurrent`, `TestCheckoutNamesOnlySkips` (one skipped and all skipped, read from `summaryBlock`), `TestPluginSummaryNamesThePlugin`; `TestRefreshPlanCurrent`, `TestCheckoutSummaryCountsSkips`, `TestStageSummariesRepos` and `TestStageSummariesReposCountsASkip` move with the wording.
- Command: `go test ./internal/cli/ -run 'RepoWithNothing|RefreshPlanCurrent|CheckoutNames|CheckoutSummary|PluginSummary|StageSummariesRepos|UpdateConverge|HoldsTheNodeAtItsVersion|InvalidCheckoutFugaroYAML|PluginLineDoesNotRead|ImageRefresh' -count=1`
- Red step: a repository with the base already pinned answers `stepDone`.
- Depends on: none.
- Commit: `fix(update): a repository whose image did not move is not a change (D4892)`
- Reviewer tier: standard.

### T8: the repository stage is changed only by a change
- Acceptance:
  - The stage is changed only when the local config's bytes moved during it, a repository's own root was retired, or a repository was added or removed. `writeLocalConfig` records that it wrote; the stage reads that before and after.
  - Its summary is `added <repo>`, `removed <repo>`, `updated <repo>'s settings`, `updated N repositories' settings` or `N repositories moved to shared jobs`; never the stage's title.
  - The enrolment note stays the stage's `Detail`, so it still reaches the log and the review screen.
  - A held repository is reported as today.
- Files: `internal/cli/init.go`, `internal/cli/init_repo_stage.go`, `internal/cli/init_retire.go`, `internal/cli/update_repo_stage_summary_test.go` (new), `internal/cli/update_summaries_repos_test.go`.
- Interfaces: none outside the package.
- Tests: `TestReenrolmentIsNoChange`, `TestRetireWalkThatRetiresNothingIsNoChange`, `TestRepositoryStageNamesWhatItDid`, `TestHeldRepositoryStillReported`; `TestRepositoryStageSummary` moves with the rule.
- Command: `go test ./internal/cli/ -run 'Reenrolment|RetireWalk|RepositoryStage|HeldRepository|RetireRoot|EnrolConverge|OnboardingAShared|RepoEngineApplies' -count=1`
- Red step: a second update in a checkout reports the stage changed.
- Depends on: T7, for one file (`internal/cli/update_summaries_repos_test.go`); `update-reliability` P1 and Q2.
- Commit: `fix(update): an enrolled repository is not onboarded again on the summary (D4892)`
- Reviewer tier: standard.

### T9: the whole summary, pinned
- Acceptance:
  - A version-change update against the fakes, with `publishedRelease` stubbed to true, gives exactly: `5 cloud resources updated` (the fake's own count), `base <old> → <new>, N catalog images rebuilt` (with `, release images copied` when the fakes copy one), `policy migrated to version 15, credentials service updated, required CLI <old> → <new>` (the version from the constant), `plugin <new>`; and a Next list with the plugin's item and one for the version 1 `fugaro.yaml`.
  - The same update run again gives no group line for a step that changed nothing.
  - A step that changed something without a warning never shows its title in a group line, except the four that D4445 lets fall back to it.
  - `tailSummaries` drops the entries of the steps that never change anything, and `TestEveryTailStepHasAGroup` asks a summary only of a step that can.
- Files: `internal/cli/update_summary_true_test.go` (new), `internal/cli/init_stages.go`, `internal/cli/update_summaries_engine_test.go`.
- Interfaces: none.
- Tests: `TestVersionChangeSummaryIsExact`, `TestNoopUpdateNamesNoChange`, `TestNoGroupLineIsAStepTitle`, `TestEveryTailStepHasAGroup`.
- Command: `go test ./internal/cli/ -run 'VersionChangeSummary|NoopUpdate|NoGroupLine|EveryTailStep|UpdateScreenLineBudget' -count=1`
- Red step: the three new tests fail on `integration/0.47.0` before this plan.
- Depends on: T2, T4, T5, T6, T8 (their behaviour: it reads the finished screen; T7 through T8). T5 also shares `init_stages.go` and `update_summaries_engine_test.go`.
- Commit: `test(update): pin the summary of a version change and of a repeat`
- Reviewer tier: standard.

## Parallel execution

| Level | Tasks |
| --- | --- |
| 0 | T1, T3, T5, T6, T7 |
| 1 | T2, T4, T8 |
| 2 | T9 |

Critical path: three tasks, by T1 → T2 → T9, T3 → T4 → T9 or T7 → T8 → T9.

### Edges kept

- T2 needs T1: the error type, and both write `update_version_stamp.go`.
- T4 needs T3: T3's helper, whose behaviour T4's tests read.
- T8 needs T7: one test file, `update_summaries_repos_test.go`.
- T9 needs T2, T4, T5, T6, T8: it tests the finished screen.

### Edges broken

None. A contract for T1's one error type or T3's one helper would cost as much as it saves.

### Shared files

| File | Tasks (level) |
| --- | --- |
| `internal/cli/update_version_stamp.go` | T1 (0) → T2 (1) |
| `internal/cli/update_summaries_repos_test.go` | T7 (0) → T8 (1) |
| `internal/cli/init_stages.go` | T5 (0) → T9 (2) |
| `internal/cli/update_summaries_engine_test.go` | T5 (0) → T9 (2) |

No level holds two writers of one file.

### Contract changes anticipated

None: the plan holds no contract.

## Checks the plan takes

Checks 1575–1579 are reserved; 1575 is used. The owner runs it. No agent runs any step.

- **Check 1575:** after 0.47.0 is installed, run `fugaro update --project sandbox`, then the same line again. PASS:
  - the first summary names versions and counts as in D4892, with no "locations", "Onboarding the repositories", "on new base" or "named the values";
  - Next names `dimipaun/fugaro-rehearsal` and its edit, if its `fugaro.yaml` is still version 1;
  - the second summary names no change, apart from what really moved;
  - `fugaro doctor --project sandbox` has no `cli-below-required` finding, and the required CLI is 0.47.0.

The rate-limit fallback has no live check: it would mean using up GitHub's quota on purpose. T1's tests cover it.

## After-deploy steps

None. The changes are in the CLI; `brew upgrade` and `fugaro update` are the whole upgrade.
