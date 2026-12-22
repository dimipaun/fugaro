# Implementation plan: update summary

Builds `spec.md` as amended by `reconciliation.md`.

**Status: nothing is implemented; no task is approved; each needs the owner's explicit go.** Answers that shaped the plan:
- D4890: on a 403 or 429, read where `releases/latest` points (T1).
- D4891: a missed raise is a warning line and a Next item, exit 0 (T2).
- D4892: the summary says what changed (T4–T7).
- D4893: 0.47.0. Task pull requests target `integration/0.47.0`.

## Conventions

- `CLAUDE.md` and `.claude/rules/tests.md`. A new or changed test file in `internal/cli` carries its `//fugaro:labels`.
- A test name below that is not in the code today is a new test. Hermetic only: `httptest`, `internal/gcpfake`, `t.TempDir()`.
- A summary is at most 60 characters (D4445), a message under about 140.
- **Always:** the named tests, plus `go build ./... && gofmt -l . && go vet ./...`, and `go test ./internal/cli/ -run Docs -count=1` when a doc changes. **Ask first:** a new `--json` field. **Never:** a prompt, a `.github/workflows` edit, a live cloud action by an agent.
- `--json`: `warned` and `summary` already exist on a stage's result and keep their meaning. No format version moves.
- The decoupling pass is on (`planning.decoupling: true`).

**Waits outside this plan.** `update-reliability` P1 (PR #6359) and Q2 write `internal/cli/init.go` and `internal/cli/update_screen_summary.go`; P1 also writes `init_stages.go`, and Q2 `init_retire.go`. T3, T5 and T7 launch after P1 merges, T5 and T7 also after Q2. PRs #6369 and #6370 write `init_stages.go` too: rebase over whichever lands first.

## Global constraints and review focus

- An unknown is never read as "published" or as "not published" (T1 `TestLatestFallbackOnlyConfirms`).
- No lookup follows a redirect (`TestPublishedRefusesARedirect`, kept; T1 `TestLatestFallbackFollowsNothing`).
- A failed lookup never stops an agent's session at this step (T2 `TestStampMissDoesNotStopAnAgentSession`).
- An update with nothing to change names no change (T8 `TestNoopUpdateNamesNoChange`).
- No work left for a person is lost from the screen (T3 `TestRepoNoticeIsANextItem`).

## Slice 1: stamp-raise

### T1: the release lookup survives a rate limit
- Acceptance:
  - On a 403 or 429 from the API, `Published` asks `https://github.com/<Repo>/releases/latest` once, without following the redirect.
  - A 3xx whose `Location` is exactly `https://github.com/<Repo>/releases/tag/v<version>` answers true. Everything else returns the API's own error.
  - That error is `*updatecheck.RefusedError{Status int, Reset time.Time}`. `Reset` comes from `X-RateLimit-Reset`, is zero when the header is absent or unreadable, and is in the error's text, so it reaches the log.
  - Both requests share the one `FetchTimeout`. No credential is sent.
- Files: `internal/updatecheck/published.go`, `internal/updatecheck/published_test.go`, `internal/cli/update_version_stamp.go` (the call and its endpoint seam only), `docs/required-version-stamp/README.md` (D3269 amended by D4890).
- Interfaces: produces `RefusedError`; `Published` takes the latest-page URL as a parameter, as it takes the API's.
- Tests: `TestLatestFallbackConfirmsThisRelease`, `TestLatestFallbackOnlyConfirms` (another tag, another host, a longer tag, a 200, a 404), `TestLatestFallbackFollowsNothing`, `TestRefusedErrorCarriesTheReset`, `TestNoFallbackOnANetworkFailure`; `TestLookupFailureIsAnError` and `TestPublishedRefusesARedirect` kept.
- Command: `go test ./internal/updatecheck/ -count=1 && go test ./internal/cli/ -run 'Stamp|Docs' -count=1`
- Red step: a 403 with the redirect in place is an error today.
- Depends on: none.
- Commit: `fix(update): confirm the release from its latest page when GitHub's API refuses (D4890)`
- Reviewer tier: opus with an independent review. The answer decides a fence on every member of the project.

### T2: a missed raise is on the screen
- Acceptance:
  - `initflow.Plan` gains `Warned bool` and `Summary string`. The loop carries both to the stage's result when the plan has nothing to do, and draws the step's line with the warning mark.
  - When the lookup fails, the stage's summary is `required CLI still 0.45.1`, and `owe` gets `run fugaro update after HH:MM to raise the required CLI to 0.46.0`, or `run fugaro update again later to raise …` with no reset time. It is said once although `promised` runs in `Plan` and `Apply`; the lookup is made once per run.
  - The exit code stays 0, and an agent's session goes on to the later stages.
  - A build that is not a published release keeps today's log line and no warning.
  - A raise reads `required CLI 0.45.1 → 0.46.0`; a first stamp reads `required CLI 0.46.0`.
- Files: `internal/initflow/stage.go`, `internal/initflow/loop.go`, `internal/cli/update_version_stamp.go`, `internal/cli/update_version_stamp_test.go`, `docs/design/update-in-flight.md` (the version-stamp row).
- Interfaces: consumes `RefusedError` (T1); produces `Plan.Warned` and `Plan.Summary`.
- Tests: `TestStampMissWarnsAndNamesTheRerun`, `TestStampMissWithNoResetTime`, `TestStampMissDoesNotStopAnAgentSession`, `TestDevBuildLeavesTheStampAlone` (kept), `TestStampLookupIsMadeOnce`.
- Command: `go test ./internal/initflow/ -count=1 && go test ./internal/cli/ -run 'Stamp|Docs' -count=1`
- Red step: the first test finds the step counted as unchanged.
- Depends on: T1 (`RefusedError`, and one file, `update_version_stamp.go`).
- Commit: `fix(update): a required CLI that was not raised is a warning with its next step (D4891)`
- Reviewer tier: standard.

## Slice 2: true-summary

### T3: work left for a person is a Next item, not a change
- Acceptance:
  - `noticeRepoValues`, `noticeClaudeGate` and `noticeConfigVersions` write their lines to `stageDetail()` and call `owe`. `reportRepos` and `--json` are unchanged.
  - One helper turns the notice lines into items: `<repo>: <edit>`; repositories with the same edit share one, with up to three names, then `and N more`.
  - `tailStep` settles a step that called `owe` and printed nothing as unchanged.
  - The `named the values a release left` summary is gone.
- Files: `internal/cli/init_stages.go`, `internal/cli/repo_notices.go`, `internal/cli/claude_gate.go`, `internal/cli/doctor_config_version.go`, `internal/cli/repo_notices_owed_test.go` (new).
- Interfaces: produces `(*initEngine).oweRepoLines([]initflow.RepoLine)`.
- Tests: `TestRepoNoticeIsANextItem`, `TestSameEditIsOneNextItem`, `TestNoticeStepIsUnchanged`, `TestTailStepsPrintLines` (kept).
- Command: `go test ./internal/cli/ -run 'RepoNotice|SameEdit|NoticeStep|TailStep|UpdateScreen|ClaudeGate|ConfigVersion' -count=1`
- Red step: a version 1 `fugaro.yaml` gives a Credentials & policy phrase and no Next item today.
- Depends on: none here; `update-reliability` P1.
- Commit: `fix(update): a repository's own edit is a next step, not a change (D4892)`
- Reviewer tier: standard.

### T4: the other steps that change nothing say so
- Acceptance:
  - `rewriteLayerRouting` prints its diff through a writer that does not mark the step changed, and calls `oweRepoLines`. When it did rewrite the published layer, the step is still a change.
  - `reportOrchestratorSize` uses `r.warn`.
  - `reindexRunIndex`'s "holds the index" line goes to `stageDetail()`.
- Files: `internal/cli/update_layer_routing.go`, `internal/cli/update_orchestrator_size.go`, `internal/cli/update_runindex.go`, `internal/cli/update_quiet_steps_test.go` (new).
- Interfaces: consumes `oweRepoLines` (T3).
- Tests: `TestLayerRoutingOfferIsANextItem`, `TestOrchestratorSizeIsAWarning`, `TestHeldRunIndexIsUnchanged`.
- Command: `go test ./internal/cli/ -run 'LayerRouting|OrchestratorSize|RunIndex|Reindex' -count=1`
- Red step: each step is drawn as changed today.
- Depends on: T3 (its `tailStep` rule is what makes an owed step unchanged: behaviour, not a shape).
- Commit: `fix(update): a step that only reports is not a change`
- Reviewer tier: standard.

### T5: infrastructure, credentials, locations and the repositories' move
- Acceptance:
  - `writeRecordedLocations` compares through `localcfg.CanonicalConfig`; a second update prints no locations line. A real change reads `data locations recorded`.
  - The installation stages read `5 cloud resources updated`, or `changed` when any resource was created, replaced or deleted; one reads `1 cloud resource updated`. Two stages of a group are one total, `changed` if either is.
  - The credentials-service stage reads `credentials service updated`.
  - The checkout stage reads `3 repositories moved to base 0.46.0`, plus `, 1 skipped`. `summaryBlock` leaves it out when `Images` changed in the same run and nothing was skipped.
- Files: `internal/cli/init_stages.go`, `internal/cli/update_screen_summary.go`, `internal/cli/init_checkout_upgrade.go`, `internal/cli/update_summaries_repos_test.go`, `internal/cli/update_screen_todo_test.go`.
- Interfaces: none outside the package.
- Tests: `TestUnchangedLocationsSayNothing` (with a config split in two files), `TestResourcesTextAddsUp`, `TestCredentialsServiceSummary`, `TestCheckoutLineOnlyWhenImagesDidNotMove`; `TestAnInstallationFromBeforeTheRecordConverges` kept.
- Command: `go test ./internal/cli/ -run 'Locations|TheRecord|ResourcesText|CredentialsServiceSummary|Checkout|UpdateScreen|SummaryBlock' -count=1`
- Red step: `TestUnchangedLocationsSayNothing` fails on the first run after a split config.
- Depends on: T3, for one file (`internal/cli/init_stages.go`); `update-reliability` P1 and Q2.
- Commit: `fix(update): the summary says what changed, and an unchanged record is silent (D4892)`
- Reviewer tier: standard.

### T6: images and plugin wording
- Acceptance:
  - A moved base reads `base 0.45.1 → 0.46.0`; a first pin reads `base 0.46.0`; several kinds read `3 base images → 0.46.0`. The old version is the pin `record` replaced. With a copied release image too: `, release images copied`.
  - The catalog reads `3 catalog images rebuilt`; the plugin `plugin 0.46.0`.
- Files: `internal/cli/init_images.go`, `internal/cli/init_images_catalog.go`, `internal/cli/init_plugin_stage.go`, `internal/cli/init_images_test.go`, `internal/cli/update_images_screen_test.go`.
- Interfaces: none outside the package.
- Tests: `TestBasePinSummaryNamesBothVersions`, `TestFirstBasePinSummary`, `TestPluginSummaryNamesThePlugin`; the pinned phrases in `update_images_screen_test.go` move with the wording.
- Command: `go test ./internal/cli/ -run 'BasePin|PluginSummary|Images|CatalogImages|UpdateConverge' -count=1`
- Red step: the first test finds `base image`.
- Depends on: none.
- Commit: `fix(update): the summary names the base's versions and the plugin (D4892)`
- Reviewer tier: standard.

### T7: the repository stage is changed only by a change
- Acceptance:
  - The stage is changed only when the local config's bytes moved during it, a repository's own root was retired, or a repository was added or removed. `writeLocalConfig` records that it wrote; the stage reads that before and after.
  - Its summary is `added <repo>`, `removed <repo>`, `N repositories moved to shared jobs`, or `updated <repo>'s settings`; never the stage's title.
  - The enrolment note still reaches the log and the review screen.
  - A held repository is reported as today.
- Files: `internal/cli/init.go`, `internal/cli/init_repo_stage.go`, `internal/cli/init_retire.go`, `internal/cli/update_repo_stage_summary_test.go` (new).
- Interfaces: none outside the package.
- Tests: `TestReenrolmentIsNoChange`, `TestRetireWalkThatRetiresNothingIsNoChange`, `TestRepositoryStageNamesWhatItDid`, `TestHeldRepositoryStillReported`.
- Command: `go test ./internal/cli/ -run 'Reenrolment|RetireWalk|RepositoryStage|HeldRepository|RetireRoot|EnrolConverge' -count=1`
- Red step: a second update in a checkout reports the stage changed.
- Depends on: none here; `update-reliability` P1 and Q2.
- Commit: `fix(update): an enrolled repository is not onboarded again on the summary (D4892)`
- Reviewer tier: standard.

### T8: the whole summary, pinned
- Acceptance:
  - A version-change update against the fakes gives the spec's four group lines, word for word, the plugin's Next item and one for the version 1 `fugaro.yaml`.
  - The same update run again gives no group line for a step that changed nothing.
  - A step title never appears in a group line, except the four that D4445 lets fall back to it.
- Files: `internal/cli/update_summary_true_test.go` (new).
- Interfaces: none.
- Tests: `TestVersionChangeSummaryIsExact`, `TestNoopUpdateNamesNoChange`, `TestNoGroupLineIsAStepTitle`.
- Command: `go test ./internal/cli/ -run 'VersionChangeSummary|NoopUpdate|NoGroupLine|UpdateScreenLineBudget' -count=1`
- Red step: all three fail on `integration/0.47.0` before this plan.
- Depends on: T2, T4, T5, T6, T7 (their behaviour: it reads the finished screen).
- Commit: `test(update): pin the summary of a version change and of a repeat`
- Reviewer tier: standard.

## Parallel execution

| Level | Tasks |
| --- | --- |
| 0 | T1, T3, T6, T7 |
| 1 | T2, T4, T5 |
| 2 | T8 |

Critical path: three tasks, by T1 → T2 → T8 or T3 → T5 → T8.

### Edges kept

- T2 needs T1: the error type, and both write `update_version_stamp.go`.
- T4 needs T3: T3's `tailStep` rule is behaviour T4's tests read.
- T5 needs T3: one file, `init_stages.go`.
- T8 needs T2, T4, T5, T6, T7: it tests the finished screen.

### Edges broken

None. A contract for T1's one error type would cost as much as it saves, and T1 and T2 share a file anyway.

### Shared files

| File | Tasks (level) |
| --- | --- |
| `internal/cli/update_version_stamp.go` | T1 (0) → T2 (1) |
| `internal/cli/init_stages.go` | T3 (0) → T5 (1) |

No level holds two writers of one file.

### Contract changes anticipated

None: the plan holds no contract.

## Checks the plan takes

Checks 1575–1579 are reserved; 1575 is used. The owner runs it. No agent runs any step.

- **Check 1575:** after 0.47.0 is installed, run `fugaro update --project sandbox`, then the same line again. PASS:
  - the first summary names versions and counts as in D4892, with no "locations", "Onboarding the repositories" or "named the values";
  - Next names `dimipaun/fugaro-rehearsal` and its edit, if its `fugaro.yaml` is still version 1;
  - the second summary names no change, apart from what really moved;
  - `fugaro doctor --project sandbox` has no `cli-below-required` finding, and the required CLI is 0.47.0.

The rate-limit fallback has no live check: it would mean using up GitHub's quota on purpose. T1's tests cover it.

## After-deploy steps

None. The changes are in the CLI; `brew upgrade` and `fugaro update` are the whole upgrade.
