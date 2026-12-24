# `fugaro doctor` output: implementation plan

Builds [spec.md](spec.md) as amended by [reconciliation.md](reconciliation.md). **Nothing is implemented, and no
task is approved: each needs the owner's explicit go.** Decisions D4490–D4493 were answered on 2026-12-18, all as
recommended; D4494–D4506 are the reconciliation's resolutions.

## Conventions

- `CLAUDE.md`, and `.claude/rules/tests.md` for every `_test.go`. A new test file carries `//fugaro:labels doctor`
  (the label doctor's tests already use); an existing one keeps its own.
- **Fugaro asks for nothing.** `--explain` and the progress line ask nothing and wait for nothing.
- **Laconic.** Every new on-screen string passes `TestMessagesAreLaconic`; the allowlist only shrinks.
- **G1–G11** of [cli-output-console-graph](../cli-output-console-graph/implementation-plan-output.md): `--json` stdout
  stays clean (G2), exit codes and `--strict` do not change (G3), no ANSI or carriage return off a terminal (G4), an
  agent sees the same default view (G11).
- **A field never changes meaning.** `checks[].title` and `checks[].command` are added; `problem` and `fix` keep their
  text; a new condition gets a new ID (`orchestrator-daemon`), never an old one's.
- **troubleshoot's capture** (`troubleshootDoctor`, which also captures stderr) gets the same default view and never a
  progress frame, and doctor finishes inside its 20s budget (`doctorTimeout`, `internal/diagnoseagent/evidence.go`).
- Hermetic tests only: `internal/gcpfake`, `internal/testutil`; no secret-shaped literal.
- Targeted tests, never a whole package. Doc changes: `go test ./internal/cli/ -run Docs`.
- Boundaries. **Always**: the red test first; the decision numbers in the commit. **Ask first**: a new dependency.
  **Never**: a live cloud action by an agent; an edit under `.github/workflows/`; deleting a failing test.
- Rigor `pro` (the default); the decoupling pass is on.

## Global constraints and review focus

| Constraint | Pinned by |
| --- | --- |
| A clean run prints one line (D4492) | DS2a |
| No finding line over 140 characters; no design-internal name on screen; at most one fix command (D4494, D4495) | DS1 |
| The verdict's counts match the lines listed (D4498) | BUG1, DS2a |
| `--all` and `--security` use the default renderer (D4497) | DS2r |
| A project-wide update finding says "fugaro update did not fix this" only when the required-CLI stamp is read and at least this binary's version; never a local or nightly-rebuild one (D4493) | DS1, DS2a |
| Shared reads first, then checks at most 8 at once inside the caller's deadline, in registration order on output; `-race` clean (D4499) | SP1 |
| No progress frame off a terminal, under `--json` or in troubleshoot's capture (D4500) | SP1 |
| `--json` only gains `title` and `command` (D4506) | DS2e |

## Slices

1. **Bugs** (`doctor-bugs`): BUG1, BUG2, UB, and CK (check 124 off the old layout). A hotfix if wanted.
2. **Speed** (`doctor-speed`): SP1.
3. **The screen** (`doctor-screen`): RN and DS1, then DS2a and DS2e, then DS2r, then DOCU.

## Builds on

DS2a uses update-output's summary block, `report.SummaryBlock`, already merged (#5932). Nothing waits outside this plan.

## Tasks

### BUG1: the render bugs
- Acceptance: the verdict counts one per line the body shows (E1); the daemon-not-running state is its own finding
  `orchestrator-daemon` with its own short, and `orchestrator-unit` keeps the template meaning (E2, D4501); under the
  threshold `orchestrator-state-size` is a plain pass (E4, D4503); no `project:`/`secrets:` footer prints after
  `--all` except its `project:` line, which stays (about 20 owner-run check scripts parse it, and `chk49Citations`
  pins its format); the release line and the secrets list become the info findings `release` and `secrets`, listed in
  `doctorMeasureIDs`, while `--json`'s top-level `release` and `secrets` stay (E5, D4504); the
  `project-secret-extra-accessors` short drops "in that repository's checkout"; `doctorOutput` keeps the required-CLI
  stamp `doctorRequiredStamp` reads (`config/policy/required_cli`'s `Min`), unexported, for DS2a (D4493);
  `orchestrator-daemon`, outside the `orchestrator-unit` update prefix and already `ownFix`, lists under "Needs you".
- Files: `internal/cli/doctor_render.go`, `internal/cli/doctor.go`, `internal/cli/doctor_orchestrator_size.go`,
  `internal/cli/doctor_bugs_test.go` (new), `internal/cli/doctor_screen_test.go` (its verdict pin).
- Tests: `TestDoctorVerdictCountsWhatItLists`, `TestDoctorDaemonStateIsItsOwnFinding`,
  `TestDoctorStateSizeUnderThresholdIsAPass`, `TestDoctorAllKeepsOnlyTheProjectLine`, `TestDoctorReleaseAndSecretsKeepCleanOneLine`.
- Command: `go test ./internal/cli/ -run 'TestDoctorVerdictCounts|TestDoctorDaemonState|TestDoctorStateSize|TestDoctorAllKeepsOnlyTheProjectLine|TestDocsProjectCentric|TestDoctorReleaseAndSecrets|TestDoctorAllFineIsOneLine|TestDoctorScreen|TestDocsDesktopConsole' -count=1`.
- Red step: a fake with one update finding, a series of three and a shown info: the verdict says 5, the body shows 3.
- Depends on: none.
- Commit: `fix(doctor): counts match, the daemon state has its own finding, no footer (D4498, D4501, D4503, D4504)`.
- Reviewer tier: standard.

### BUG2: the stale update advice
- Acceptance: `job-token-grant` (every place in `hardening.go` that writes it, and its summary in `doctor_bucket.go`
  `tokenGrantChecks`) and the job-mounts finding name `fugaro update` with no version, no checkout and no "in each
  repository" (D4502); the texts tests pin change with them. (`token-signers-2`'s
  own text is already free of both; UB decides its advice.)
- Files: `internal/infra/hardening.go`, `internal/infra/hardening_test.go`, `internal/cli/doctor_bucket.go`,
  `internal/cli/doctor_bucket_test.go`, `internal/cli/doctor_job_mounts.go`, `internal/cli/doctor_job_mounts_test.go`
  (six: three sources and the tests that pin their text).
- Tests: `TestJobTokenGrantAdviceIsProjectWide`, `TestJobMountAdviceIsProjectWide`.
- Command: `go test ./internal/cli/ ./internal/infra/ -run 'TestJobTokenGrant|TestJobMountAdvice|TestDoctorJobMount|TestDoctorJobTokenGrant|TestRunsBucketFindings|TestHardening' -count=1`.
- Red step: the job-token-grant fix still says "0.9.0 or later".
- Depends on: none.
- Commit: `fix(doctor): update advice is project-wide (D4502)`.
- Reviewer tier: **opus** (`internal/infra`, IAM findings).

### UB: why update left the minter row and the orchestrator's rows
- Acceptance: a gcpfake installation with the token-minter row on an operator and an orchestrator account holding no
  runner role reproduces the owner's state; after `update` the row is moved and the rows are applied, or the test
  proves update never did this and the finding's advice changes to the manual command (U1). Either way a red test
  pins the answer.
- Files: predicted `internal/cli/update_*.go` and `internal/infra/*.go` touched by the cause, or, if update never did
  this, `internal/cli/doctor_signers.go` and `internal/cli/doctor_orchestrator_identity.go` for the advice; and
  `internal/cli/update_signer_rows_test.go` (new). The task names the files in its first commit.
- Tests: `TestUpdateAndTheOperatorMinterRow`, `TestUpdateAndTheOrchestratorRows`: each reproduces the owner's state
  and asserts whichever answer the investigation proves.
- Command: `go test ./internal/cli/ ./internal/infra/ -run 'TestUpdateAndTheOperatorMinterRow|TestUpdateAndTheOrchestratorRows|TestDoctorTokenSigners|TestDoctorOrchestratorIdentity|TestUpdateLeavesARunInFlightRunning' -count=1`.
- Red step: the reproduction, before the fix.
- Depends on: none.
- Commit: `fix(update): <the cause> (D4493, U1)`.
- Reviewer tier: **opus** with an independent review (IAM, the token signer).

### RN: a noun for the summary block's "other" line
- Acceptance: `report.SummaryBlock` gains an `OtherNoun` field; empty keeps "steps", so update's line is unchanged;
  doctor will set "checks".
- Files: `internal/report/summary.go`, `internal/report/summary_test.go`.
- Tests: `TestSummaryBlockOtherNoun`, `TestSummaryBlockOtherNounDefaultsToSteps`.
- Command: `go test ./internal/report/ -run 'TestSummaryBlock' -count=1`.
- Red step: a block with `OtherNoun: "checks"` still says "steps".
- Depends on: none.
- Commit: `feat(report): the summary block's other line takes a noun (D4505)`.
- Reviewer tier: standard.

### CK: check 124 reads doctor's JSON
- Acceptance: `scripts/live-checks/check124.sh` reads the batch findings from `fugaro doctor --json` instead of parsing
  `warning batch-` lines from `--all`, so DS2r's layout cannot break it; its shell test passes.
- Files: `scripts/live-checks/check124.sh`, `scripts/live-checks/check124_test.sh`.
- Command: `bash scripts/live-checks/check124_test.sh`.
- Red step: the test feeds the new `--all` layout and the script finds no batch finding.
- Depends on: none.
- Commit: `chore(checks): check 124 reads doctor --json`.
- Reviewer tier: standard.

### SP1: checks in phases and in parallel, with progress
- Acceptance: `runDoctor` keeps its early returns and runs in phases: the shared reads and clients first (`projSM`,
  `projSecrets`, `repoSecrets`, `crmSvc`, `iamSvc`), then the independent checks at most 8 at once, each bounded by 20s
  or the caller's remaining deadline less a second; a timed-out check is `Skipped` "timed out"; output order is
  registration order; when `cmd.ErrOrStderr()` is a terminal it shows a spinner naming the group and n/N; nothing is
  drawn off a terminal, under `--json` or into `troubleshoot`'s capture; a doctor under a 20s caller deadline with one
  hung check still returns its output; `-race` passes.
- Files: `internal/cli/doctor.go` (`runDoctor`), `internal/cli/doctor_parallel.go` (new),
  `internal/cli/doctor_progress.go` (new: its own one-line progress drawn with `report.Style`, since `internal/report`
  exports no spinner and doctor stays out of the reporter, `exemptListings`), `internal/cli/doctor_parallel_test.go`
  (new), `internal/cli/doctor_progress_test.go` (new).
- Tests: `TestDoctorRunsChecksInParallel`, `TestDoctorSharedReadsRunFirst`, `TestDoctorCheckTimesOut`,
  `TestDoctorHonoursTheCallersDeadline`, `TestDoctorSharedReadsHonourTheDeadline`, `TestDoctorOrderIsStable`, `TestDoctorProgressOnlyOnATerminal`,
  `TestTroubleshootDoctorCaptureHasNoProgress`.
- Command: `go test -race ./internal/cli/ -run 'TestDoctorRunsChecksInParallel|TestDoctorSharedReads|TestDoctorCheckTimesOut|TestDoctorHonours|TestDoctorOrderIsStable|TestDoctorProgress|TestTroubleshootDoctor' -count=1`.
- Red step: two fake checks that each wait 1s take 2s.
- Depends on: BUG1 (the same file, `doctor.go`).
- Commit: `perf(doctor): checks run in phases and in parallel, with progress (D4499, D4500)`.
- Reviewer tier: standard; tier large (it reorders `runDoctor`).

### DS1: a short title and one command for every finding
- Acceptance: `doctorShorts` and `doctorShortsByPrefix` move to `doctor_titles.go`; every finding ID but `spend-drift`
  (SA5.3) has a short (by ID or prefix) whose title is at most 100 characters, with no decision, Check or section
  number and no `docs/` path, and whose existing `fix` field holds at most one command; the census (D4494) finds the
  IDs with a syntax-tree pass that resolves ID constants and functions, covers the doctor files, `breaker_notice.go`,
  `claude_gate.go`, `project_status.go`, `tempxdg.go`, `internal/preflight` and `internal/infra`, and uses a declared
  prefix list for IDs built with `fmt`; `doctorProjectUpdateIDs` lists the update-class findings the project-wide
  update stages own (not the plugin, the login unit, the local config or the nightly-rebuilt images), and each of
  them has a manual command in its short's `fix` (D4493).
- Files: `internal/cli/doctor_titles.go` (new), `internal/cli/doctor_render.go` (the maps leave it),
  `internal/cli/doctor_titles_test.go` (new).
- Tests: `TestEveryDoctorFindingHasAShort`, `TestDoctorShortsAreLaconic`, `TestDoctorShortsNameNoInternals`,
  `TestDoctorShortsHaveOneCommand`, `TestDoctorProjectUpdateIDsHaveAManualCommand`.
- Command: `go test ./internal/cli/ -run 'TestEveryDoctorFindingHasAShort|TestDoctorShorts|TestDoctorProjectUpdateIDs' -count=1`.
- Red step: the census finds IDs with no short.
- Depends on: BUG1 (the same file, `doctor_render.go`; and the new `orchestrator-daemon`, `release`, `secrets` IDs).
- Commit: `feat(doctor): a short title and one command for every finding (D4494, D4495)`.
- Reviewer tier: standard.

### DS2a: the screen
- Acceptance: the default renderer keeps the action blocks, security first within each, a short topic tag per line,
  the short's title (its `problem` field) and a `fix:` line with the one command or none (D4491, D4495); a series
  whose instances differ prints them in place up to 5, then a count and `--explain <id>`, never "see: fugaro doctor
  --all"; passed checks and read infos count as "· N other checks, nothing to change", while an unread check stays a
  finding (unknown is not older); when the required-CLI stamp BUG1 keeps is read and is at least this binary's
  version (a dev build never), a finding in DS1's `doctorProjectUpdateIDs` whose command is `fugaro update` is marked
  `ownFix` and says "fugaro update did not fix this" with the manual command its short holds (D4493); machine-local
  and nightly-rebuild findings never say it; a clean run stays `fugaro doctor: ok — everything checked is ok`, one
  line (D4492); otherwise `report.SummaryBlock` (with RN's `OtherNoun: "checks"`) ends the screen, with the To do list
  and the path of doctor's own invocation log, and no log line when that log is not doctor's (inside `troubleshoot`)
  (D4505); for the IDs in `doctorProjectUpdateIDs` the `ownFix` arm of `doctorShortFix` prints the short's `fix`
  instead of `firstSentence(c.Fix)`, and `doctorUpdateFixes` keeps the class commands of the update block.
- Files: `internal/cli/doctor_render.go`, `internal/cli/doctor_render_test.go`, `internal/cli/doctor_screen_test.go`,
  `internal/cli/doctor_brokering_test.go`, `internal/cli/doctor_summary_test.go` (new).
- Tests: `TestDoctorCleanIsOneLine`, `TestDoctorSecurityFirst`, `TestDoctorFixLineIsOneCommand`,
  `TestDoctorSeriesPrintsInPlace`, `TestDoctorUnreadIsNotOK`, `TestDoctorUpdateDidNotFixThis`,
  `TestDoctorUpdateDidNotFixThisNeedsAReadStamp`, `TestDoctorLocalFindingsNeverSayUpdateDidNotFix`,
  `TestDoctorSummaryBlock`, `TestDoctorSummaryNamesNoForeignLog`.
- Command: `go test ./internal/cli/ -run 'Doctor' -count=1` (the doctor tests; the default view moves under all of them).
- Red step: a fake with a security warning and a reviews decision lists the decision first.
- Depends on: DS1 (the same file, the shorts and `doctorProjectUpdateIDs`); BUG1 (the stamp it keeps, and the same
  file `doctor_screen_test.go`); RN (the noun).
- Commit: `feat(doctor): one screen: security first, one fix, a summary (D4491-D4493, D4495, D4498, D4505)`.
- Reviewer tier: standard.

### DS2e: `--explain`, the JSON fields, the notes
- Acceptance: `fugaro doctor --explain <id>` prints the finding's `Problem` and `Fix` in full under a heading per ID it matched
  (D4496); `checks[].title` (the short's `problem`) and `checks[].command` (the short's `fix`) are added to `--json`
  and to §6.4 of the console contract (D4506); `emitDoctor`'s `note:` lines print before the report, so the summary
  block is the screen's last part.
- Files: `internal/cli/doctor.go` (`emitDoctor`, the flag, the fields), `internal/cli/doctor_explain.go` (new),
  `console/docs/json-contract.md`, `internal/cli/doctor_views_test.go` (new), `website/content/cli-reference.md`
  (regenerated with `go run ./ee/clidoc` for the new flag).
- Tests: `TestDoctorExplain`, `TestDoctorJSONTitleAndCommand`, `TestDoctorNotesPrintFirst`, and the contract's
  `TestDocsDesktopConsole`.
- Command: `go test ./internal/cli/ -run 'TestDoctorExplain|TestDoctorJSON|TestDoctorNotesPrintFirst|TestDocsDesktopConsole|TestCliReferenceNamesEveryCommandAndFlag' -count=1 && go test ./ee/clidoc/ -run TestCliReferenceIsCurrent -count=1`.
- Red step: `fugaro doctor --explain runs-bucket-iam` is an unknown flag.
- Depends on: SP1 (the same file, `doctor.go`); DS1 (the shorts the fields carry).
- Commit: `feat(doctor): --explain, title and command in --json (D4496, D4506)`.
- Reviewer tier: standard.

### DS2r: one renderer for every view
- Acceptance: the `v.all` branch of `printDoctorReport` and `doctorVisible`'s `v.all` arm route `--all` and
  `--security` to DS2a's renderer (`--security` adds the security infos, `--all` every info) (D4497);
  `printDoctorChecks` is deleted and `doctorCheckLine` moves into the test helper `doctorAllOutput`, so the many tests
  that check a check's own text through it keep doing so without the screen; the tests that pin `--all` or
  `--security` through the command itself move to the new layout or to `--json`. Eight files, over the usual five:
  the routing breaks them at once, and the helper keeps the rest (about six more test files) untouched.
- Files: `internal/cli/doctor_render.go`, `internal/cli/doctor.go` (the deletion), `internal/cli/doctor_render_test.go`
  (`doctorAllOutput`), `internal/cli/doctor_screen_test.go`, `internal/cli/doctor_security_test.go`,
  `internal/cli/doctor_launcher_test.go`, `internal/cli/plugin_notices_test.go`, `internal/cli/releaseinfo_test.go`.
- Tests: `TestDoctorAllUsesTheScreen`, `TestDoctorSecurityAddsSecurityInfos`, and the tests of the files above.
- Command: `go test ./internal/cli/ -run 'Doctor|DriftAlarm|ADatabaseOutside|ARecorded|PluginNotice|ReleaseInfo' -count=1`.
- Red step: `--all` prints an `info x:` line.
- Depends on: DS2a (the renderer it routes to, and the same files); DS2e (the same file, `doctor.go`).
- Commit: `feat(doctor): --all and --security use the one screen (D4497)`.
- Reviewer tier: standard.

### DOCU: the documents
- Acceptance: every doc and skill that shows doctor's screen or names its flags says the new shape and `--explain`;
  the Docs and plugin tests pass; the release notes (`docs/releases/vX.Y.Z.md`) name the change.
- Files: predicted `docs/*.md` that show doctor output, `plugin/skills/working/SKILL.md`,
  `plugin/skills/setup/SKILL.md`, `plugin/skills/update/SKILL.md`, `plugin/skills/working/reference/status.md`,
  `plugin/skills/setup/reference/decisions.md`, `docs/releases/vX.Y.Z.md`.
- Command: `go test ./internal/cli/ -run Docs -count=1 && go test ./plugin/ -run 'TestSetupSkill|TestWorkingSkill|TestUpdateSkill' -count=1`.
- Depends on: DS2r and DS2e.
- Commit: `docs(doctor): the new screen and --explain`.
- Reviewer tier: security-reviewer by path (plugin skills).

## Parallel execution

| Level | Tasks |
| --- | --- |
| L0 | BUG1, BUG2, UB, RN, CK |
| L1 | SP1, DS1 |
| L2 | DS2a, DS2e |
| L3 | DS2r |
| L4 | DOCU |

**Critical path:** BUG1 → DS1 → DS2a → DS2r → DOCU (and BUG1 → SP1 → DS2e → DS2r), five levels; every edge on it is
a shared file or a behaviour the next task prints. The bugs and UB ship first.

### Dependencies broken

None. The pass is on. The one candidate, DS2a → DS1 (the renderer needs only the short's shape), was declined: a
contract would own `doctor_titles.go`, which is the file DS1 fills, and DS1 must also take the maps out of
`doctor_render.go`, which DS2a rewrites.

### Dependencies kept

- **SP1 → BUG1**: the same file, `doctor.go`.
- **DS1 → BUG1**: the same file, `doctor_render.go`, and the IDs BUG1 adds.
- **DS2a → DS1**: the same file, the shorts and `doctorProjectUpdateIDs`; **DS2a → BUG1**: the stamp BUG1 keeps, and
  `doctor_screen_test.go`; **DS2a → RN**: the noun.
- **DS2e → SP1**: the same file, `doctor.go`; **DS2e → DS1**: the shorts the JSON fields carry.
- **DS2r → DS2a**: the renderer it routes to, and the same files; **DS2r → DS2e**: the same file, `doctor.go`.
- **DOCU → DS2r, DS2e**: the docs describe the result.

### Shared files

| File | Writers, by level |
| --- | --- |
| `internal/cli/doctor.go` | BUG1 (L0), SP1 (L1), DS2e (L2), DS2r (L3) |
| `internal/cli/doctor_render.go` | BUG1 (L0), DS1 (L1), DS2a (L2), DS2r (L3) |
| `internal/cli/doctor_screen_test.go` | BUG1 (L0), DS2a (L2), DS2r (L3) |
| `internal/cli/doctor_render_test.go` | DS2a (L2), DS2r (L3) |
| `internal/cli/doctor_brokering_test.go` | DS2a (L2) |
| `internal/cli/doctor_job_mounts_test.go`, `doctor_bucket_test.go` | BUG2 (L0) |
| `scripts/live-checks/check124.sh`, `check124_test.sh` | CK (L0) |
| `website/content/cli-reference.md` | DS2e (L2) |
| `internal/cli/doctor_job_mounts.go`, `doctor_bucket.go`, `internal/infra/hardening.go`, `hardening_test.go` | BUG2 (L0) |
| `internal/cli/doctor_titles.go` | DS1 (L1) |
| `internal/report/summary.go`, `summary_test.go` | RN (L0) |
| `console/docs/json-contract.md` | DS2e (L2) |
| `internal/cli/doctor_security_test.go`, `doctor_launcher_test.go`, `plugin_notices_test.go`, `releaseinfo_test.go` | DS2r (L3) |
| UB's files (predicted `update_*.go`, `internal/infra/*.go`, or `doctor_signers.go` and `doctor_orchestrator_identity.go`) | UB (L0); it names them in its first commit, and a clash with BUG2's files moves UB behind BUG2 |

No level holds two writers of one file.

## Checks

- **Check 1400** (owner-run, after UB merges and `fugaro update` runs): `fugaro doctor --all` no longer lists
  `token-signers-2` or `orchestrator-identity`, or lists them with "fugaro update did not fix this".
- **Check 1401** (owner-run, after the release): `time fugaro doctor` on project `fugaro`, before and after; the
  default screen has no line over 140 characters and its counts match its lines.

## After deploy

None beyond "run `fugaro update`".
