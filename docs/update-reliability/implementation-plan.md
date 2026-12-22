# Implementation plan: update reliability

Builds `spec.md` as amended by `reconciliation.md`.

**Status: nothing is implemented; no task is approved; each needs the owner's explicit go.** First row of the 0.47.0 scope (owner, 2026-12-22), which orders launches and approves nothing. Answers that shaped the plan:
- D4840: six modules, one per issue (#6262 and #6267 share `quiet-output`).
- D4841: one non-interactive gcloud runner; the first re-authentication failure refuses once, naming `gcloud auth login`; no up-front check (G1, G2).
- D4842: `fugaro/config.yaml` is written once at the end of an update, skipped when unchanged, with a 429 retried (P1).
- D4843: one read per repository per run (T3).
- D4844: the person route answers a throttle with 429, `Retry-After`, the class and the reset (T1, T2).
- D4845: the rebuild stays last; advisory reads stop at the first throttle, and a throttled rebuild names the wait (T4).
- D4846: a two-pool launch is refused (FO2).
- D4847: `SUMMARY` inside the opening rule, in `update` and `doctor` (Q3).

## Conventions

- `CLAUDE.md`, `.claude/rules/tests.md`, `.claude/rules/credentials-service.md` (T1, FR1), `.claude/rules/ee.md` (G1 touches `ee/licence/mint`), `.claude/rules/website.md` (FE3 regenerates the CLI reference). `internal/cli` is opted in to test labels: a new or changed test file there carries its `//fugaro:labels` (`docs/test-labels/map.json`).
- A test name below that is not in the code today is a new test. Hermetic tests only: `internal/gcpfake`, `internal/testutil` (its `FakeCommand` for a fake gcloud), `t.TempDir()`. No secret-shaped literal.
- Messages are one short line, under about 140 characters once filled, with no decision number or internal name.
- **Always:** run the named tests, plus `go build ./... && gofmt -l . && go vet ./...`, and `go test ./internal/cli/ -run Docs` when a doc changes. **Ask first:** a new wire field, a new dependency. **Never:** a `.github/workflows` edit, a live cloud action by an agent, a confirmation prompt, a change to a wire field's meaning.
- Wire formats only gain use of fields that exist (`WireError.class`, `reset_at`); no version bump.
- Launch by the plan's edges: every pair of tasks that writes one file has an edge.
- The decoupling pass is on (`planning.decoupling: true`).

## Global constraints and review focus

- No gcloud child ever waits on a terminal (G1's `TestGcloudChildThatOpensTheTerminalFailsAtOnce`).
- The person route writes exactly one audit line per refusal and names no token (T1's `TestPersonProxyThrottleIsOneAuditLine`).
- An update that reads Bitbucket never reads one repository twice while the service has not moved (T3's `TestUpdateReadsEachRepositoryOnce`).
- A failed update still publishes a shared config it changed (P1's `TestFailedUpdateStillPublishesTheSharedConfig`), and keeps D4453's generation record (`TestSharedConfigPublishRecordsTheGeneration`).
- `repos add` then `repos add` again writes nothing on the second run (N1's `TestFirstEnrolmentSettlesInOneRun`).

## Slices and tasks

### Slice 1: gcloud-noninteractive (#6252)

#### G1: one gcloud runner that never waits on a terminal
- Acceptance: every gcloud child Fugaro starts runs through one helper that sets `CLOUDSDK_CORE_DISABLE_PROMPTS=1` (and keeps `CLOUDSDK_CORE_SHOULD_PROMPT_TO_ENABLE_API=false`), gives no stdin, starts the child in a session of its own (no controlling terminal; a build-tagged no-op where the platform has none), sets `WaitDelay`, and returns the first line of stderr in its error. `billing.ExecRunner`, `reviewGcloudRun` and `ee/licence/mint`'s `execRunner` use it.
- Files: `internal/gcloudexec/gcloudexec.go` (new), `internal/gcloudexec/gcloudexec_test.go` (new), `internal/billing/gcloud.go`, `internal/cli/reviewverify.go`, `ee/licence/mint/kms.go`.
- Interfaces: produces `gcloudexec.Output(ctx, args...) ([]byte, error)`, whose error's text carries gcloud's first stderr line.
- Tests: `TestGcloudChildThatOpensTheTerminalFailsAtOnce` (a fake gcloud on `PATH` that reads `/dev/tty` exits within a second), `TestGcloudChildGetsDisablePrompts`, `TestGcloudErrorCarriesTheFirstStderrLine`.
- Command: `go test ./internal/gcloudexec/ ./internal/billing/ ./ee/licence/... -count=1 && go test ./internal/cli/ -run 'TestPerson|TestReview' -count=1`
- Red step: the `/dev/tty` test against today's `reviewGcloudRun` blocks until its timeout.
- Depends on: none.
- Commit: `fix(gcloud): every gcloud child runs with no prompts and no terminal (#6252)`
- Reviewer tier: standard.

#### G2: an expired gcloud login refuses once, naming gcloud auth login
- Acceptance: when `personGcloudIdentity`'s child fails on re-authentication, the refusal is `gcloud login expired: run gcloud auth login, then <the command> again`. The failure is remembered for the process, so later identity mints in the same update refuse at once rather than start gcloud again. Other gcloud failures keep today's line.
- Files: `internal/cli/personid.go`, `internal/cli/personid_test.go`.
- Interfaces: consumes G1's error text.
- Tests: `TestPersonIdentityReauthNamesGcloudAuthLogin`, `TestPersonIdentityReauthFailsOncePerRun`.
- Command: `go test ./internal/cli/ -run 'TestPersonIdentity' -count=1`
- Red step: the first test expects `gcloud auth login`; today's line names `application-default login`.
- Depends on: G1, for the stderr line in the error (behaviour: today the stderr is dropped).
- Commit: `fix(update): an expired gcloud login refuses once, naming gcloud auth login (#6252)`
- Reviewer tier: standard.

### Slice 2: bitbucket-throttle (#6263)

#### T1: the person route answers a throttle with 429 and its reset
- Acceptance: `personProxy` answers a `bbtokens.ClassThrottled` refusal like `bitbucketProxy` does: 429, `Retry-After`, and a body of `exhausted_until` with `class: token_throttled` and `reset_at`. `refuseThrottled` fills `class` and `reset_at` on both routes. The answer still writes exactly one audit line and names no token. Other refusal classes are unchanged.
- Files: `internal/credsvc/bitbucketproxy_person.go`, `internal/credsvc/bitbucketproxy.go`, `internal/credsvc/bitbucketproxy_person_test.go`, `internal/credsvc/bitbucketproxy_person_contract_test.go`.
- Interfaces: produces the 429 answer on both routes, in the existing `WireError` shape (`internal/credsvc/wire.go`, unchanged).
- Tests: `TestPersonProxyThrottleAnswers429WithReset`, `TestPersonProxyThrottleIsOneAuditLine`, `TestPersonProxyOtherRefusalsStay400` (cross-class).
- Command: `go test ./internal/credsvc/ -run 'TestPersonProxy|TestBitbucketProxy' -count=1`
- Red step: the first test fails on today's 400 `request_refused`.
- Depends on: none.
- Commit: `fix(credsvc): the person route answers a Bitbucket throttle with 429 and its reset (#6263)`
- Reviewer tier: opus, with an independent review (`fugaro review --pr N`) before landing.

#### T2: the CLI names a throttle and its wait
- Acceptance:
  - `httpjson.StatusError` keeps `Retry-After`.
  - `repofiles`' reason for a 429 `exhausted_until` (or the 400 `request_refused` whose message holds `token_throttled`, from a service not yet updated) is `Bitbucket rate limit reached; retry after HH:MM`, from `reset_at` or `Retry-After`.
  - A typed `repofiles.Throttled{Until}` error is matchable with `errors.As`.
- Files: `internal/gitprov/httpjson/httpjson.go`, `internal/gitprov/httpjson/httpjson_test.go`, `internal/repofiles/reader.go`, `internal/repofiles/reader_test.go`.
- Interfaces: consumes T1's answer by its shape in `wire.go`, which exists today, so T2 needs no contract task and no edge. Produces `repofiles.Throttled`.
- Tests: `TestStatusErrorKeepsRetryAfter`, `TestReasonNamesTheThrottleAndItsWait`, `TestReasonReadsAnOldServicesThrottle`.
- Command: `go test ./internal/gitprov/httpjson/ ./internal/repofiles/ -count=1`
- Red step: the reason test fails on `HTTP 429: exhausted_until`.
- Depends on: none.
- Commit: `fix(bitbucket): a throttled read says so and names the wait (#6263)`
- Reviewer tier: standard.

#### T3: one read per repository per update
- Acceptance:
  - Lift reads through the run's `reposState` memo, not its own `repofiles.Read` pass.
  - After the service moves, `rereadStage` re-reads only the repositories whose first read was refused or unread.
  - Lift's plan is re-read only when `Held` changes.
  - `initflow.Lift`'s doc comment says what the stage does today (F18).
- Files: `internal/cli/update_lift.go`, `internal/cli/update_repos.go`, `internal/initflow/stage.go`, `internal/cli/update_repos_test.go`, `internal/cli/update_lift_refuse_test.go`.
- Interfaces: the memo gains the reads lift needs (`fugaro.yaml`, `.fugaro/recipes`) as extra paths.
- Tests: `TestUpdateReadsEachRepositoryOnce` (a counting fake provider: one `Repository` call per repository over a whole update), `TestRereadFetchesOnlyRefusedRepositories`.
- Command: `go test ./internal/cli/ -run 'TestUpdateReadsEach|TestReread|TestLift|TestUpdateLift' -count=1 && go test ./internal/initflow/ -count=1`
- Red step: the counting test sees 2–3 reads per repository today.
- Depends on: none.
- Commit: `fix(update): read each repository once per update (#6263)`
- Reviewer tier: standard.

#### T4: advisory reads stop at a throttle; a throttled rebuild names the wait
- Acceptance:
  - When lift or the enrolled reads meet `repofiles.Throttled`, the advisory steps stop reading and print one line: `Bitbucket rate limit reached for N repositories; retry after HH:MM`.
  - Steps that plan from the reads skip as unread, as they do today for a refusal.
  - When the catalog rebuild meets a throttle (its source resolve, or an earlier throttle in this run that has not ended), it submits no build, and the to-do says `the Bitbucket token is rate-limited until HH:MM; then fugaro update`.
  - A throttle met only inside Cloud Build's clone step keeps today's line (limit recorded in the PR).
- Files: `internal/cli/update_lift.go`, `internal/cli/update_repos_read.go`, `internal/cli/init_images_catalog.go`, `internal/cli/update_throttle_test.go` (new).
- Interfaces: consumes T2's `repofiles.Throttled`.
- Tests: `TestThrottleStopsAdvisoryReadsWithOneLine`, `TestThrottledRebuildNamesTheWait`, `TestThrottledRebuildSubmitsNoBuild`.
- Command: `go test ./internal/cli/ -run 'TestThrottle' -count=1`
- Red step: the one-line test sees one `lift: … could not be read` line per repository.
- Depends on: T2, for `repofiles.Throttled` (the type; a contract task for one struct would cost more than the wait); T3, for one file (`internal/cli/update_lift.go`).
- Commit: `fix(update): a Bitbucket throttle stops the advisory reads and names the wait (#6263)`
- Reviewer tier: standard.

### Slice 3: shared-config-publish (#6264)

#### P1: publish the shared config once, at the end
- Acceptance:
  - During `fugaro update`, `publishSharedConfig` records that the shared config changed; one publish runs after the last stage, and also when the update fails.
  - `publishSharedValue` skips the `fugaro/config.yaml` write when the merged bytes equal what it read, and retries a 429 up to four times with backoff (2, 4, 8, 16 s, jittered; the sleep is a seam).
  - The summary carries one line: `Shared config: published`, `unchanged`, or `not published: <reason>`.
  - D4453's generation record and `refreshLocalOptIn` (R15) still follow the publish.
  - Setup keeps its own publish points.
- Files: `internal/cli/init.go`, `internal/cli/sharedcfg.go`, `internal/cli/update_screen_summary.go`, `internal/cli/sharedcfg_test.go`, `internal/cli/update_shared_config_test.go` (new).
- Interfaces: none outside the package.
- Tests: `TestUpdatePublishesTheSharedConfigOnce`, `TestSharedConfigSkipsAnUnchangedWrite`, `TestSharedConfigRetriesA429`, `TestFailedUpdateStillPublishesTheSharedConfig`, `TestSharedConfigPublishRecordsTheGeneration`, `TestSummaryNamesTheSharedConfigOutcome`.
- Command: `go test ./internal/cli/ -run 'TestSharedConfig|TestUpdatePublishesTheShared|TestFailedUpdateStillPublishes|TestSummaryNamesTheShared|TestUpdateScreen' -count=1`
- Red step: the once test counts one `Put` per enrolled repository today.
- Depends on: none.
- Commit: `fix(update): publish the shared config once, skip an unchanged write, retry a 429 (#6264)`
- Reviewer tier: standard.

### Slice 4: quiet-output (#6262, #6267)

#### Q1: a retirement with nothing to retire stays quiet
- Acceptance: "Nothing to retire: …" goes to `stageDetail()` (the log, and the terminal with `-v`). A plain update with nothing to retire prints no retirement line. A retired root keeps its line and its count.
- Files: `internal/cli/init_retire.go`, `internal/cli/update_retire_root_test.go`.
- Interfaces: none.
- Tests: `TestUpdateRetiresEveryRepoRoot` (changed: the line is in the log, not the screen), `TestNothingToRetirePrintsNoLine`, `TestNothingToRetireShowsWithVerbose`.
- Command: `go test ./internal/cli/ -run 'TestUpdateRetires|TestNothingToRetire|TestRetire' -count=1`
- Red step: `TestNothingToRetirePrintsNoLine` finds one line per repository.
- Depends on: none.
- Commit: `fix(update): a repository with no root to retire prints no line (#6262)`
- Reviewer tier: standard.

#### Q2: one line for a note that repeats across repositories
- Acceptance: `warn`'s D4449 grouping keys a note on its text with the repository name taken out. The same note for N repositories prints once: the text, `(N repositories: a, b, c, …)`, and the full list in the log. This covers `noteRootRetireHold`, `noteUnservedRepo` and `convergeSharedEnrolments`' notes. Notes that differ beyond the name still print one each.
- Files: `internal/cli/init.go`, `internal/cli/update_screen_summary.go`, `internal/cli/init_retire.go`, `internal/cli/update_repo_records.go`, `internal/cli/update_warn_group_test.go` (new).
- Interfaces: callers pass the repository name beside the text (`warnRepo(repo, msg)`).
- Tests: `TestRepeatedRepoNoteIsOneLine`, `TestDifferentRepoNotesStaySeparate`.
- Command: `go test ./internal/cli/ -run 'TestRepeatedRepoNote|TestDifferentRepoNotes|TestUpdateScreen|TestWarn' -count=1`
- Red step: twelve identical-cause notes print twelve lines.
- Depends on: P1, for two files (`internal/cli/init.go`, `internal/cli/update_screen_summary.go`); Q1, for one file (`internal/cli/init_retire.go`).
- Commit: `fix(update): a note that repeats for every repository prints once with the count (#6262)`
- Reviewer tier: standard.

#### Q3: the summary block opens with a SUMMARY rule
- Acceptance:
  - `SummaryBlock.Render` draws the opening rule as `──── SUMMARY ────`: 60 columns, the label centred, `-` in ASCII.
  - The closing rule stays bare.
  - Doctor drops its separate `Summary` header line.
  - Both rules stay outside the D4444 line budget.
- Files: `internal/report/summary.go`, `internal/report/summary_test.go`, `internal/cli/doctor_render.go`, `internal/cli/doctor_render_test.go`, `internal/cli/update_screen_budget_test.go` (`isRule` accepts the labelled rule).
- Interfaces: none.
- Tests: `TestSummaryBlockFencedByRules` (changed: the opening rule carries the label), `TestSummaryBlockLabelInASCII`, doctor's render test (changed).
- Command: `go test ./internal/report/ -count=1 && go test ./internal/cli/ -run 'TestDoctorRender|TestDoctorSummary|TestUpdateScreen|TestUpdateManaged|TestInitReport' -count=1`
- Red step: the changed fence test fails on a bare opening rule.
- Depends on: none.
- Commit: `feat(output): the summary block opens with a SUMMARY rule (#6267)`
- Reviewer tier: standard.

### Slice 5: enrol-default (#6197)

#### N1: repos add compares against the default it is about to publish
- Acceptance:
  - `reposEnrolmentImage` passes `workflowKeyRedundant` the default the node will have after this run: `planDefault` when the run publishes the local catalog, `node.DefaultEntry()` under `--no-apply`.
  - A first enrolment writes no key for a workflow on the default entry.
  - A second `repos add` writes nothing.
  - A pinned workflow, or one on a non-default entry, keeps its key.
- Files: `internal/cli/project_enroll_converge.go`, `internal/cli/project_enroll_converge_test.go`.
- Interfaces: none.
- Tests: `TestFirstEnrolmentSettlesInOneRun` (new). Changed to expect no key: `TestReposAddConvergesAHalfDoneEnrolment`, `TestReposAddPublishesOverTheGenerationItsAllowListWriteLanded`, `TestReposAddWritesWorkflowImagesNotRepoImages`, `TestReposAddKeepsAnEmptyRepoImagesEmpty`. `TestReposAddIsIdempotentOverACompletedEnrolment` keeps its pin, as the pinned case.
- Command: `go test ./internal/cli/ -run 'TestReposAdd|TestFirstEnrolment|TestBulkEnrol' -count=1`
- Red step: `TestFirstEnrolmentSettlesInOneRun` sees the second run drop a key.
- Depends on: none.
- Commit: `fix(repos): a first enrolment writes no key the next run would drop (#6197)`
- Reviewer tier: standard.

### Slice 6: followups-0-46 (#6310)

#### FS1: setup names a resumed answer and the right source (S1, S2, S4)
- Acceptance:
  - A resumed setup prints one info line naming the saved budget and rigor answers it took.
  - An invalid saved rigor mode is refused naming `rigor_pending` in the config, not `--rigor`.
  - A test pins that `resumesFirstApply` answers false with the mark set and no created label.
- Files: `internal/cli/setup.go`, `internal/cli/setup_resume_test.go`.
- Tests: `TestResumedSetupNamesTheSavedAnswers`, `TestBadSavedRigorNamesTheConfig`, `TestResumesFirstApplyNeedsTheCreatedLabel`.
- Command: `go test ./internal/cli/ -run 'TestResumedSetup|TestBadSavedRigor|TestResumesFirstApply|TestSetupResume' -count=1`
- Red step: the info-line test finds no line.
- Depends on: none.
- Commit: `fix(setup): a resumed setup names its saved answers and their source (#6310)`
- Reviewer tier: standard.

#### FS3: a model_grades that update cannot remove names the hand edit
- Acceptance: when `settleGrades` cannot drop `model_grades`, its warning and the publish's `gradesRemain` refusal name the file and the key to delete by hand, not `fugaro update`.
- Files: `internal/cli/update_grades_migrate.go`, `internal/cli/project_cmd.go`, `internal/cli/update_grades_migrate_test.go`.
- Tests: `TestGradesLeftInPlaceNamesTheHandEdit`.
- Command: `go test ./internal/cli/ -run 'TestGrades|TestUpdateGrades|TestProjectPublish' -count=1`
- Red step: the refusal names `fugaro update`.
- Depends on: none.
- Commit: `fix(update): grades update cannot remove name the hand edit (#6310)`
- Reviewer tier: standard.

#### FE1: level-effort rows are one type and name the craft key
- Acceptance: the agent and layer level-effort rows have one type (`TypeEnum` over `config.Efforts`). Both descriptions name `crafts.<craft>.effort`. `whyLevelEffort` stops pairing "ignored" with "settable", and `docs/repo-settings.md` is regenerated.
- Files: `internal/settings/meta_agent.go`, `internal/settings/meta_layer.go`, `internal/config/scope.go`, `docs/repo-settings.md`.
- Tests: the settings registry and docs tests (`go test ./internal/settings/ ./internal/config/`, `-run Docs`).
- Command: `go test ./internal/settings/ ./internal/config/ -count=1 && go test ./internal/cli/ -run 'Docs|TestSettings' -count=1`
- Red step: a new registry test asserting both rows share one type fails.
- Depends on: none.
- Commit: `fix(settings): level-effort rows name crafts.<craft>.effort (#6310)`
- Reviewer tier: standard.

#### FE2: settings set on a level effort points at the craft key
- Acceptance: `fugaro settings set` on a level effort refuses with `fugaro models use crafts.<craft>.effort` (`levelEffortCraft`'s line), not with `fugaro models`.
- Files: `internal/cli/settings_set.go`, `internal/cli/settings_set_test.go`.
- Tests: `TestSettingsSetLevelEffortNamesTheCraftKey`.
- Command: `go test ./internal/cli/ -run 'TestSettingsSet' -count=1`
- Red step: the refusal names `fugaro models`.
- Depends on: none.
- Commit: `fix(settings): a level effort points at the craft key in one hop (#6310)`
- Reviewer tier: opus (security floor `settings-writes`).

#### FE3: project-pool pointers say --shared
- Acceptance: the three pointers name `fugaro accounts pool add --shared <name> …` for a project pool; the CLI reference is regenerated.
- Files: `plugin/skills/setup/reference/decisions.md`, `docs/multi-model.md`, `internal/cli/accounts_add.go`, `website/content/cli-reference.md`.
- Tests: `go test ./plugin/`, the Docs filter, `go run ./internal/clidoc`.
- Command: `go test ./plugin/ -count=1 && go test ./internal/cli/ -run 'Docs|TestAccountsAdd' -count=1`
- Red step: none (wording); the plugin lint checks the flag exists.
- Depends on: none.
- Commit: `docs(accounts): a project pool is added with --shared (#6310)`
- Reviewer tier: opus (plugin skill).

#### FR1: run-branch helpers exclude review mode
- Acceptance: `budgetBranch` and `launchBranch` return no run branch for `recipe.ModeReview`, as `task.Validate` does.
- Files: `internal/cli/launch_budget.go`, `internal/credsvc/launch_start.go`, `internal/cli/launch_budget_test.go`, `internal/credsvc/launch_start_test.go`.
- Tests: `TestBudgetBranchSkipsReviewMode`, `TestLaunchBranchSkipsReviewMode`.
- Command: `go test ./internal/cli/ -run 'TestBudgetBranch|TestLaunchBudget' -count=1 && go test ./internal/credsvc/ -run 'TestLaunchBranch|TestLaunchStart' -count=1`
- Red step: both return a branch for a review task.
- Depends on: none.
- Commit: `fix(launch): review tasks carry no run branch in the budget and launch helpers (#6310)`
- Reviewer tier: opus, with an independent review (credentials service).

#### FR2: a fan-out context ref on Bitbucket goes through the proxy
- Acceptance: `TestFanOutContextRefBitbucketUsesTheProxy` drives a fan-out launch whose context ref is on Bitbucket and asserts the read goes to the credentials service's proxy.
- Files: `internal/cli/run_context_bitbucket_test.go`.
- Command: `go test ./internal/cli/ -run 'TestFanOutContextRef|TestContextRefBitbucket' -count=1`
- Red step: with the resolver stubbed back to a direct read, the test fails.
- Depends on: none.
- Commit: `test(run): a fan-out Bitbucket context ref uses the proxy (#6310)`
- Reviewer tier: standard.

#### FR3: the working skill and status.md name a draft kept on request
- Acceptance: the working skill's stalled definition and `docs/status.md`'s rule 6 carry the kept-draft clause as CLAUDE.md words it. The skill stays within `maxSkillBytes`, paid for by moving a `--draft` sentence it shares with `reference/launch.md`. Only the rules at the top of `docs/status.md` change, no spec row.
- Files: `plugin/skills/working/SKILL.md`, `plugin/skills/working/reference/launch.md`, `docs/status.md`.
- Command: `go test ./plugin/ -count=1 && go test ./internal/cli/ -run Docs -count=1`
- Red step: none (wording).
- Depends on: none.
- Commit: `docs(working): a draft kept on request is stalled and waits for a person (#6310)`
- Reviewer tier: opus (plugin skill).

#### FD1: the docs owed from 0.46.0 (R4, O3)
- Acceptance:
  - `docs/config-management/reconciliation.md`'s X1b sentence says 583 again, and a new sentence records fixes-after-0-45-1 S2: 585 rows, 254 carried, 331 without.
  - The personal-pools S2 pin window has a line in the release notes of the first unreleased CLI version.
  - `docs/job-launch-grant/README.md` says the plan shipped in 0.45.0.
- Files: `docs/config-management/reconciliation.md`, `docs/releases/v0.46.0.md` (or the next unreleased notes file), `docs/job-launch-grant/README.md`.
- Command: `go test ./internal/cli/ -run Docs -count=1`
- Red step: none (docs).
- Depends on: none.
- Commit: `docs: restore the 583 figure, the pin-window note and job-launch-grant's status (#6310)`
- Reviewer tier: standard.

#### FK1: the context progress line keeps the log and ends its frame (K1–K4)
- Acceptance:
  - `contextProgress` unwraps the tee only on a terminal (K1).
  - The progress test asserts `reading context` (K2).
  - A test pins `image_build_catalog.go`'s wiring (K3).
  - A failed read on a terminal ends the frame with a newline (K4).
- Files: `internal/cli/catalog_copy.go`, `internal/cli/catalog_copy_progress_test.go`, `internal/cli/image_build_catalog.go`, `internal/cli/image_build_catalog_test.go`.
- Tests: `TestContextProgressLineIsLaconicAndSafe` (changed), `TestContextProgressKeepsTheLogOffATerminal`, `TestContextProgressEndsTheFrameOnAFailedRead`, `TestCatalogBuildPrintsTheContextProgress`.
- Command: `go test ./internal/cli/ -run 'TestContextProgress|TestCatalogBuildPrints|TestImageBuildCatalog' -count=1`
- Red step: the changed test fails on empty output once it asserts the text.
- Depends on: none.
- Commit: `fix(image): the context progress line keeps the log and ends its frame (#6310)`
- Reviewer tier: standard.

#### FM1: an argv element is redacted as one token
- Acceptance: `redactArgv` redacts the userinfo of one argv element as a whole, a space included: no part of `user:pa ss@host` or `user:pa ss:x@host` survives. Free text keeps `RedactURLsIn`'s behaviour.
- Files: `internal/config/providers.go`, `internal/cli/report_invocation_log.go`, `internal/config/redact_url_fuzz_test.go`, `internal/cli/url_leaks_test.go`.
- Tests: `TestRedactArgvElementWithASpace`, the fuzz seed for the two cases.
- Command: `go test ./internal/config/ -run 'Redact' -count=1 && go test ./internal/cli/ -run 'TestURLLeaks|TestRedactArgv|TestInvocationLog' -count=1`
- Red step: `pa` survives today.
- Depends on: none.
- Commit: `fix(log): redact an argv element's userinfo whole, spaces included (#6310)`
- Reviewer tier: opus (redaction).

#### FM2: no raw RTDB value in an error
- Acceptance: `credentials_mobile.go`'s two refusals name the environment variable, not its value. `firestore.ValidateURL` says `the value is not a URL`, as `rtdb.ValidateURL` does.
- Files: `internal/cli/credentials_mobile.go`, `internal/cli/credentials_mobile_test.go`, `internal/firestore/client.go`, `internal/firestore/client_test.go`.
- Tests: `TestCredentialsMobileNamesTheVariableNotItsValue`, `TestFirestoreValidateURLEchoesNoValue`.
- Command: `go test ./internal/cli/ -run 'TestCredentialsMobile' -count=1 && go test ./internal/firestore/ -count=1`
- Red step: the value appears in the error today.
- Depends on: none.
- Commit: `fix(credentials): name the variable, never its value, in a URL refusal (#6310)`
- Reviewer tier: opus (credentials).

#### FO1: a stage's effort pin is always in managed settings
- Acceptance: `writeManagedSettings` writes the stage's effort pin into the container's managed settings when the gateway is off and when an account serves the stage, so a checkout's `.claude/settings.json` cannot set the effort (owner, 2026-12-22: node only). A stage with no node effort writes no pin.
- Files: `internal/runner/agentenv.go`, `internal/runner/stageeffort_test.go`.
- Tests: `TestBudgetOffStagePinsEffortInManagedSettings`, `TestAccountStagePinsEffortInManagedSettings`, `TestCheckoutEnvCannotSetTheEffort`.
- Command: `go test ./internal/runner/ -run 'TestBudgetOffStagePins|TestAccountStagePins|TestCheckoutEnv|TestStageEffort' -count=1`
- Red step: with the gateway off, no managed settings file is written.
- Depends on: none.
- Commit: `fix(runner): a stage's effort pin always goes in managed settings (#6310)`
- Reviewer tier: opus (agent environment).

#### FO2: a two-pool launch is refused
- Acceptance: `runSlipEnv` makes the two-pools grant refusal fatal, as D4762 says: the run is not launched and the line names the fix. Other non-resume grant errors keep today's warning.
- Files: `internal/cli/run.go`, `internal/cli/personal_pools_default_end_to_end_test.go`.
- Tests: `TestPersonalPoolsByDefaultEndToEnd` (changed: no run is created), `TestTwoPoolLaunchIsRefused`.
- Command: `go test ./internal/cli/ -run 'TestPersonalPoolsByDefault|TestTwoPoolLaunch|TestRunSlip' -count=1`
- Red step: the run is created with a warning today.
- Depends on: none.
- Commit: `fix(run): a two-pool launch is refused, not launched without a slip (#6310)`
- Reviewer tier: standard.

## Parallel execution

| Level | Tasks |
| --- | --- |
| 0 | G1, T1, T2, T3, P1, Q1, Q3, N1, FS1, FS3, FE1, FE2, FE3, FR1, FR2, FR3, FD1, FK1, FM1, FM2, FO1, FO2 |
| 1 | G2, T4, Q2 |

Critical path: two tasks (G1 → G2, T2 or T3 → T4, P1 or Q1 → Q2).

### Edges kept

- G2 needs G1: behaviour. G2 classifies the stderr line that G1's runner starts returning.
- T4 needs T2: it consumes `repofiles.Throttled`. This is an interface, but a contract task for one struct is nearly the task itself, so the break gains nothing.
- T4 needs T3: they share one file, `internal/cli/update_lift.go`.
- Q2 needs P1: they share two files, `internal/cli/init.go` and `internal/cli/update_screen_summary.go`.
- Q2 needs Q1: they share one file, `internal/cli/init_retire.go`.

### Edges broken

None by a contract task. T2 does not wait for T1: the answer it reads is the `WireError` shape in `internal/credsvc/wire.go` that exists today, and a test fake serves it. The plan states that shape instead of building a contract task. The other kept edges are behaviour or shared files.

`fugaro plan graph` reads the graph with no refusal: 2 levels, critical path 2.

### Shared files

| File | Tasks (level), with the edge between them |
| --- | --- |
| `internal/cli/update_lift.go` | T3 (0) → T4 (1) |
| `internal/cli/init.go` | P1 (0) → Q2 (1) |
| `internal/cli/update_screen_summary.go` | P1 (0) → Q2 (1) |
| `internal/cli/init_retire.go` | Q1 (0) → Q2 (1) |

No level holds two writers of one file, and each pair has an edge.

### Contract changes anticipated

None: the plan holds no contract. If T1's review changes the 429 body, T2's reason test follows on its pull request.

## Checks the plan takes

Checks 1560–1569 are reserved; 1560 and 1561 are used. The owner runs each. No agent runs any step.

- **Check 1560 (G1, G2, U1, U5):** on a machine where `gcloud auth print-access-token` fails and `gcloud auth application-default print-access-token` works, run `fugaro update --project <name>`.
  - PASS: it never waits. If it reaches gcloud, it ends at once with `gcloud login expired: run gcloud auth login, then fugaro update again`, printed once.
- **Check 1561 (T1–T4, P1, Q1, Q2, Q3, U2):** after `fugaro update` has deployed the credentials service, run `fugaro update --project <name>` on the Bitbucket project with the most enrolled repositories. PASS:
  - no `could not publish the shared config` warning, and the summary says `Shared config: published` or `unchanged`;
  - no "Nothing to retire" line;
  - the summary opens with the `SUMMARY` rule;
  - if a throttle is met, one line names it and its wait, and the to-do names the time.

## After-deploy steps

T1's and FR1's pull requests change the credentials service; FO1's changes the runner image. Each carries the `### For operators` line `run fugaro update`. Until then the CLI reads an old service's 400 throttle answer through T2's fallback. No other step.
