# `fugaro doctor` output: implementation plan

Builds [spec.md](spec.md) as amended by [reconciliation.md](reconciliation.md). **Nothing is implemented, and no
task is approved: each needs the owner's explicit go.** Decisions D4490–D4493 were answered on 2026-12-19, all as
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
| `--all` and `--security` use the default renderer (D4497) | DS2b |
| A finding whose fix is `fugaro update` says "fugaro update did not fix this" when the installation's stamp is this binary's version (D4493) | DS2a |
| Shared reads first, then checks at most 8 at once inside the caller's deadline, in registration order on output; `-race` clean (D4499) | SP1 |
| No progress frame off a terminal, under `--json` or in troubleshoot's capture (D4500) | SP1 |
| `--json` only gains `title` and `command` (D4506) | DS2b |

## Slices

1. **Bugs** (`doctor-bugs`): BUG1, BUG2, UB. A hotfix if wanted.
2. **Speed** (`doctor-speed`): SP1.
3. **The screen** (`doctor-screen`): DS1, then DS2a, then DS2b, then DOCU.

## Builds on

DS2a uses update-output's summary block, `report.SummaryBlock`, already merged (#5932). Nothing waits outside this plan.

## Tasks

### BUG1: the render bugs
- Acceptance: the verdict counts one per line the body shows (E1); the daemon-not-running state is its own finding
  `orchestrator-daemon` with its own short, and `orchestrator-unit` keeps the template meaning (E2, D4501); under the
  threshold `orchestrator-state-size` is a plain pass (E4, D4503); no `project:`/`secrets:` footer prints after
  `--all`, whose release line and secrets list become the info findings `release` and `secrets`, listed in
  `doctorMeasureIDs`, while `--json`'s top-level `release` and `secrets` stay (E5, D4504); the
  `project-secret-extra-accessors` short drops "in that repository's checkout"; `doctorOutput` keeps the required-CLI
  stamp `doctorRequiredStamp` reads, unexported, for DS2a (D4493).
- Files: `internal/cli/doctor_render.go`, `internal/cli/doctor.go`, `internal/cli/doctor_orchestrator_size.go`,
  `internal/cli/doctor_bugs_test.go` (new).
- Tests: `TestDoctorVerdictCountsWhatItLists`, `TestDoctorDaemonStateIsItsOwnFinding`,
  `TestDoctorStateSizeUnderThresholdIsAPass`, `TestDoctorAllPrintsNoFooter`, `TestDoctorReleaseAndSecretsKeepCleanOneLine`.
- Command: `go test ./internal/cli/ -run 'TestDoctorVerdictCounts|TestDoctorDaemonState|TestDoctorStateSize|TestDoctorAllPrintsNoFooter|TestDoctorReleaseAndSecrets|TestDoctorAllFineIsOneLine|TestDoctorScreen|TestDocsDesktopConsole' -count=1`.
- Red step: a fake with one update finding, a series of three and an info: the verdict says 5, the body shows 2.
- Depends on: none.
- Commit: `fix(doctor): counts match, the daemon state has its own finding, no footer (D4498, D4501, D4503, D4504)`.
- Reviewer tier: standard.

### BUG2: the stale update advice
- Acceptance: `job-token-grant` (every place in `hardening.go` that writes it) and the job-mounts finding name
  `fugaro update` with no version and no checkout (D4502); the texts tests pin change with them. (`token-signers-2`'s
  own text is already free of both; UB decides its advice.)
- Files: `internal/infra/hardening.go`, `internal/cli/doctor_job_mounts.go`, `internal/infra/hardening_test.go`.
- Tests: `TestJobTokenGrantAdviceIsProjectWide`, `TestJobMountAdviceIsProjectWide`.
- Command: `go test ./internal/cli/ ./internal/infra/ -run 'TestJobTokenGrant|TestJobMountAdvice|TestDoctorJobMount|TestHardening' -count=1`.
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

### SP1: checks in phases and in parallel, with progress
- Acceptance: `runDoctor` keeps its early returns and runs in phases: the shared reads and clients first (`projSM`,
  `projSecrets`, `repoSecrets`, `crmSvc`, `iamSvc`), then the independent checks at most 8 at once, each bounded by 20s
  or the caller's remaining deadline less a second; a timed-out check is `Skipped` "timed out"; output order is
  registration order; when `cmd.ErrOrStderr()` is a terminal it shows a spinner naming the group and n/N; nothing is
  drawn off a terminal, under `--json` or into `troubleshoot`'s capture; a doctor under a 20s caller deadline with one
  hung check still returns its output; `-race` passes.
- Files: `internal/cli/doctor.go` (`runDoctor`), `internal/cli/doctor_parallel.go` (new),
  `internal/cli/doctor_progress.go` (new), `internal/cli/doctor_parallel_test.go` (new),
  `internal/cli/doctor_progress_test.go` (new).
- Tests: `TestDoctorRunsChecksInParallel`, `TestDoctorSharedReadsRunFirst`, `TestDoctorCheckTimesOut`,
  `TestDoctorHonoursTheCallersDeadline`, `TestDoctorOrderIsStable`, `TestDoctorProgressOnlyOnATerminal`,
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
  prefix list for IDs built with `fmt`.
- Files: `internal/cli/doctor_titles.go` (new), `internal/cli/doctor_render.go` (the maps leave it),
  `internal/cli/doctor_titles_test.go` (new).
- Tests: `TestEveryDoctorFindingHasAShort`, `TestDoctorShortsAreLaconic`, `TestDoctorShortsNameNoInternals`,
  `TestDoctorShortsHaveOneCommand`.
- Command: `go test ./internal/cli/ -run 'TestEveryDoctorFindingHasAShort|TestDoctorShorts' -count=1`.
- Red step: the census finds IDs with no short.
- Depends on: BUG1 (the same file, `doctor_render.go`; and the new `orchestrator-daemon`, `release`, `secrets` IDs).
- Commit: `feat(doctor): a short title and one command for every finding (D4494, D4495)`.
- Reviewer tier: standard.

### DS2a: the screen
- Acceptance: the default renderer keeps the action blocks, security first within each, a short topic tag per line,
  the short title and a `fix:` line with the one command or none (D4491, D4495); a series whose instances differ prints
  them in place up to 5, then a count and `--explain <id>`, never "see: fugaro doctor --all"; passed and info checks
  count as "· N checks OK"; when the required-CLI stamp BUG1 keeps equals this binary's version, a finding whose
  command is `fugaro update` is marked `ownFix` and says "fugaro update did not fix this" with its manual command
  (D4493); the `v.all` branch of `printDoctorReport` and `doctorVisible`'s `v.all` arm route to this renderer (D4497);
  a clean run stays `fugaro doctor: ok — everything checked is ok` (D4492); a clean run is one line (D4492); otherwise the
  summary block (`report.SummaryBlock`) ends the screen, with the To do list and the log path (D4505); a healthy fake
  project prints one line.
- Files: `internal/cli/doctor_render.go`, `internal/cli/doctor_screen_test.go`, `internal/cli/doctor_render_test.go`.
- Tests: `TestDoctorCleanIsOneLine`, `TestDoctorSecurityFirst`, `TestDoctorFixLineIsOneCommand`,
  `TestDoctorSeriesPrintsInPlace`, `TestDoctorUpdateDidNotFixThis`, `TestDoctorSummaryBlock`.
- Command: `go test ./internal/cli/ -run 'TestDoctorClean|TestDoctorSecurityFirst|TestDoctorFixLine|TestDoctorSeries|TestDoctorUpdateDidNotFixThis|TestDoctorSummaryBlock|TestDoctorScreen|TestDoctorAllFineIsOneLine' -count=1`.
- Red step: a fake with a security warning and a reviews decision lists the decision first.
- Depends on: DS1 (the same file, and the shorts it prints); BUG1 (the stamp it keeps).
- Commit: `feat(doctor): one screen: security first, one fix, a summary (D4491-D4493, D4495, D4498, D4505)`.
- Reviewer tier: standard.

### DS2b: one renderer for every view, `--explain`, the JSON fields
- Acceptance: with DS2a routing every view to its renderer, `printDoctorChecks` and `doctorCheckLine` are deleted and
  `doctor_launcher_test.go`'s direct call moves to the renderer (D4497); `fugaro doctor --explain <id>` prints the
  finding's `Problem` and `Fix` in full and the IDs it matched (D4496); `checks[].title` and `checks[].command` are
  added to `--json` and to §6.4 of the console contract (D4506).
- Files: `internal/cli/doctor.go` (`emitDoctor`, `printDoctorChecks`, the flag, the fields),
  `internal/cli/doctor_explain.go` (new), `console/docs/json-contract.md`, `internal/cli/doctor_views_test.go` (new),
  `internal/cli/doctor_launcher_test.go`.
- Tests: `TestDoctorAllUsesTheScreen`, `TestDoctorSecurityAddsSecurityInfos`, `TestDoctorExplain`,
  `TestDoctorJSONTitleAndCommand`, and the contract's `TestDocsDesktopConsole`.
- Command: `go test ./internal/cli/ -run 'TestDoctorAllUsesTheScreen|TestDoctorSecurityAdds|TestDoctorExplain|TestDoctorJSON|TestDocsDesktopConsole|TestDoctorLauncher' -count=1`.
- Red step: `fugaro doctor --explain runs-bucket-iam` is an unknown flag.
- Depends on: DS2a (the renderer it routes to); SP1 (the same file, `doctor.go`).
- Commit: `feat(doctor): one renderer, --explain, title and command in --json (D4496, D4497, D4506)`.
- Reviewer tier: standard.

### DOCU: the documents
- Acceptance: every doc and skill that shows doctor's screen or names its flags says the new shape and `--explain`;
  the Docs and plugin tests pass; the release notes (`docs/releases/vX.Y.Z.md`) name the change.
- Files: predicted `docs/*.md` that show doctor output, `plugin/skills/working/SKILL.md`,
  `plugin/skills/setup/SKILL.md`, `docs/releases/vX.Y.Z.md`.
- Command: `go test ./internal/cli/ -run Docs -count=1 && go test ./plugin/ -run 'TestSetupSkill|TestWorkingSkill|TestUpdateSkill' -count=1`.
- Depends on: DS2b.
- Commit: `docs(doctor): the new screen and --explain`.
- Reviewer tier: security-reviewer by path (plugin skills).

## Parallel execution

| Level | Tasks |
| --- | --- |
| L0 | BUG1, BUG2, UB |
| L1 | SP1, DS1 |
| L2 | DS2a |
| L3 | DS2b |
| L4 | DOCU |

**Critical path:** BUG1 → DS1 → DS2a → DS2b → DOCU, five levels; every edge on it is a shared file or a behaviour the
next task prints. The bugs and UB ship first.

### Dependencies broken

None. The pass is on. The one candidate, DS2a → DS1 (the renderer needs only the short's shape), was declined: a
contract would own `doctor_titles.go`, which is the file DS1 fills, and DS1 must also take the maps out of
`doctor_render.go`, which DS2a rewrites.

### Dependencies kept

- **SP1 → BUG1**: the same file, `doctor.go`.
- **DS1 → BUG1**: the same file, `doctor_render.go`, and the IDs BUG1 adds.
- **DS2a → DS1**: the same file, and the shorts it prints.
- **DS2a → BUG1**: the required-CLI stamp BUG1 keeps (behaviour).
- **DS2b → DS2a**: it routes every view to DS2a's renderer (behaviour); **DS2b → SP1**: the same file, `doctor.go`.
- **DOCU → DS2b**: the docs describe the result.

### Shared files

| File | Writers, by level |
| --- | --- |
| `internal/cli/doctor.go` | BUG1 (L0), SP1 (L1), DS2b (L3) |
| `internal/cli/doctor_render.go` | BUG1 (L0), DS1 (L1), DS2a (L2) |
| `internal/cli/doctor_job_mounts.go`, `internal/infra/hardening.go`, `hardening_test.go` | BUG2 (L0) |
| `internal/cli/doctor_titles.go` | DS1 (L1) |
| `console/docs/json-contract.md` | DS2b (L3) |
| UB's files (predicted `update_*.go`, `internal/infra/*.go`, or `doctor_signers.go` and `doctor_orchestrator_identity.go`) | UB (L0); it names them in its first commit, and a clash with BUG2's `hardening.go` moves UB behind BUG2 |
| `internal/cli/doctor_launcher_test.go` | DS2b (L3) |

## Checks

- **Check 1400** (owner-run, after UB merges and `fugaro update` runs): `fugaro doctor --all` no longer lists
  `token-signers-2` or `orchestrator-identity`, or lists them with "fugaro update did not fix this".
- **Check 1401** (owner-run, after the release): `time fugaro doctor` on project `fugaro`, before and after; the
  default screen has no line over 140 characters and its counts match its lines.

## After deploy

None beyond "run `fugaro update`".
