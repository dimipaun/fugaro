# `fugaro doctor` output: reconciliation

Checked against `origin/main` at `65e1deb9a5` on 2026-12-18; round-1 review fixes re-checked the same day. **Where this file and [spec.md](spec.md) disagree, this
file wins.** Every decision below was answered by the owner on 2026-12-18.

## Modules

The owner approved this map (D4490).

| Id | Owns | Depends on |
| --- | --- | --- |
| `doctor-bugs` | E1–E5, and the update behaviour the stale advice hides (D4493) | — |
| `doctor-speed` | D1: parallel checks with timeouts, progress while they run | — |
| `doctor-screen` | D2–D9: one layout, short findings with one fix, `--explain`, folding, the summary, the tests | `doctor-bugs` (the same render code); `report.SummaryBlock` (update-output S2, already merged, #5932) |

## Assumptions

- A1. "Finding" is one `doctorCheck` (`internal/cli/doctor.go`). Its `ID` is a wire value that `--json` readers see, so a
  finding's meaning never changes under its ID; a new condition gets a new ID.
- A2. The 2026-10-30 (PR #1428) and 2026-12-08 (PR #5046) owner rulings on doctor's screen stand except where a
  decision below amends them (cited in `printDoctorReport`'s comment, `internal/cli/doctor_render.go`).
- A3. `troubleshoot` runs doctor's default human view in-process into `doctor.txt` (`troubleshootDoctor`), stderr
  included (`SetErr(&buf)`), under a 20s total budget (`doctorTimeout`, `internal/diagnoseagent/evidence.go`) after
  which the output is thrown away. Anything doctor draws for progress must stay off that writer, and doctor must
  finish inside its caller's deadline.

## What the repository already has

| Spec concept | What exists |
| --- | --- |
| Findings, severities | `doctorCheck`: `ID`, `OK`, `Problem`, `Fix`, `Severity` (`""` error, `warning`, `info`), `Class`, `Skipped`; unexported `unread`, `updateFix`, `ownFix` |
| "Update does not fix this one" | `ownFix` (`doctor.go`): an update-class check whose own state `fugaro update` does not fix |
| Who acts on a finding | `classifyDoctorChecks`/`doctorClassOf`: actionable, update, decision, measure, audit, security |
| A short form per finding | `doctorShorts` and `doctorShortsByPrefix` (`doctor_render.go`): a short title and a `fix` per ID for part of the IDs; `spend-drift` must have none (spend-accuracy SA5.3) |
| Series folded into one line | `doctorCollapse` (`doctor_render.go`) |
| A verdict line, one line when clean | `doctorVerdictLine` (owner ruling 2026-10-30): `fugaro doctor: ok — everything checked is ok`, pinned by `TestDoctorAllFineIsOneLine` |
| Blocks by who acts | `printDoctorUpdate`, `printDoctorNeedsYou`, `printDoctorDecisions` (owner ruling 2026-12-08) |
| Colour | `doctorStyle` → `report.NewStyle` |
| A log | doctor keeps an invocation log (`OpenInvocationLog`, `report_invocation_log.go`; `TestNoLogSetIsExactlyTheClosedSet`) |
| `--json` | `doctorOutput`: `ok`, `checks[]`, `project`, `fugaro_yaml`, `secrets`, `plugin`, `release`, `notes`, `error`; held to `console/docs/json-contract.md` §6.4 by `docs_desktop_console_test.go` |

## Findings

### doctor-speed

- **F1. Gap (D1).** `runDoctor` (`doctor.go`) appends about 100 checks one after another. None runs in parallel and none
  has a timeout. They are not independent: some reads feed later checks (`projSM`/`projSecrets`/`projOK` feed four;
  `repoSecrets` feeds `o.Secrets`, which feeds `doctorProjectSecretStoredChecks` and `doctorSecretScopeChecks`),
  clients are made mid-sequence (`crmSvc`, `iamSvc`), and there are early returns (`--offline`, no installation, an
  error). Parallel checks therefore need phases: the shared reads first, then the independent checks at once. The slow ones are cloud reads: project and service-account IAM (`preflight.IAMPolicy`,
  `doctorTokenSigners`, `doctorOrchestratorIdentity`), bucket IAM (`doctorRunsBucketIAM`), job policies
  (`doctorLauncherReach`, `doctorImageEnvChecks`, `doctorJobMountChecks`), RTDB (`doctorPolicyChecks`,
  `doctorRulesSkew`, `doctorOrchestratorBreaker`, `doctorPauseChecks`) and Secret Manager (`doctorProjectSecrets`,
  `doctorSecretManagerChecks`). Doctor uses no `report.Reporter` and draws nothing while it waits.
- **F2. Gap (D1, A3).** A spinner must go to stderr on a terminal only, judged from `cmd.ErrOrStderr()` and never
  `os.Stderr`, since `troubleshoot` captures stderr; `--json` keeps stdout clean (G2). A per-check timeout must also
  stay inside the caller's deadline, or one slow check costs troubleshoot all of `doctor.txt`.

### doctor-screen

- **F3. Rule (D2).** The 2026-12-08 ruling groups by who acts (`==> Run fugaro update`, `==> Needs you`,
  `==> Yours to decide`); the spec asked for topic groups. Answered by D4491: the action blocks stay, security first
  within each, with a topic tag on each line.
- **F4. Wrong (D2: "three different layouts").** `--security` changes only the rendering, not which checks run; `--all`
  is a separate renderer (`printDoctorChecks`, `doctorCheckLine` in `doctor.go`, and the `v.all` branch of
  `printDoctorReport`) with its own wording and severities spelled out. Its "(truncated)" is not a cut of the line:
  `pluginwire.Printable` bounds a repository-sourced value inside some `Problem` texts, and stays.
- **F5. Wrong (D3).** The default view cuts titles with "…" (`doctorClip` from `doctorTitle`: `doctorTitleLimit` 100,
  `doctorHeadLimit` 120, `doctorLineLimit` 160; `firstSentence`). A title is cut wherever the ID has no entry in
  `doctorShorts`.
- **F6. Gap (D3, D4).** `Fix` is prose. The indented line under a finding (`doctorCommandLine`) prints the whole of
  it, which is where the 300–1000-character lines and the design-internal names come from (the design's section 4.3,
  D1942, Check 68, `docs/m9-budget-and-dashboard/spec.md §6.0`). There is no `--explain`.
- **F7. Gap (D5).** `doctorSeeAll` ("see: `fugaro doctor --all`") prints when a check has no fix and when a series'
  instances have different fixes (`doctorCommandLine`, `doctorGroupCommand`).
- **F8. Exists (D5).** Infos are already hidden in the default view; series already fold (`doctorCollapse`). What is
  missing is the count of what passed and the same folding in `--all` (image-env ×7).
- **F9. Rule (D6).** A clean run prints one line (ruling of 2026-10-30). Answered by D4492: it still does; the
  summary block prints only when something is listed.
- **F10. Gap (D7).** A finding whose fix is `fugaro update` says so whether or not an update is due. The owner's
  premise is "the installation is already at this CLI's version". The closest record is the required-CLI stamp
  (`doctorRequiredStamp`: `config/policy/required_cli`'s `Min`), which update's last stage raises project-wide to the
  release it ran, never lowers, and holds while the credentials service is held. Being project-wide, it says nothing
  of machine-local findings (the plugin, the login unit, the local config) after another machine's update, nor of
  images the nightly job rebuilds; so the rule applies only to the update-class findings the project-wide stages own
  (`doctorProjectUpdateIDs`), and only when the stamp is read (unknown is not older). The `ownFix` flag already marks an update-class check update does not fix;
  D4493 builds on it. Answered by D4493.
- **F11. Gap (D9).** `--json` must only gain fields. `console/docs/json-contract.md` §6.4 and its test change with any
  added field.

### doctor-bugs

- **F12. Wrong (E1).** `doctorVerdictLine` counts every item one by one: each update-class finding, each series
  instance, and infos counted as warnings. The body folds update items into one line and series into one counted
  line, so the header says 11 and the list shows 8.
- **F13. Wrong (E2).** `orchestrator-unit` is two conditions under one ID: the unit written from an older template
  (`doctorOrchestratorUnit`) and the unit loaded with its daemon not running (`doctorOrchestratorDaemon`,
  `doctor.go`). `doctorShorts["orchestrator-unit"]` always reads "written from an older template", so the default
  view states the wrong problem for the second one. Under A1 the daemon state gets its own ID, `orchestrator-daemon`.
- **F14. Wrong (E3).** Stale advice: `job-token-grant` says "an operator runs fugaro update (0.9.0 or later) in that
  repository's checkout" (`internal/infra/hardening.go`, `sealRelease`); the same "in that repository's checkout"
  is in `doctor_job_mounts.go` and in the `project-secret-extra-accessors` short. `update` is project-wide
  (`docs/update-from-anywhere`). `token-signers-2` (`doctor_signers.go`, the `OldMinter` arm; its own text carries no
  version or checkout) and `orchestrator-identity` say `fugaro update` moves or re-applies the grants, yet both were
  still there right after the owner's 0.43.0 update (U1).
- **F15. Wrong (E4).** `doctorOrchestratorSize` (`doctor_orchestrator_size.go`) returns `OK: true, Severity: "info"`
  with no `Problem` under the threshold, and `printDoctorChecks` prints any check with a severity: a blank
  `info orchestrator-state-size:` line.
- **F16. Wrong (E5).** `emitDoctor` (`doctor.go`) prints, under `--all` only, `releaseLine()` at the top and the
  `project:` line and `printDoctorSecrets` after the report.

## Decisions

| # | Question | Recommendation | Answer (2026-12-18) |
| --- | --- | --- | --- |
| D4490 | Split into modules? | Three: `doctor-bugs`, `doctor-speed`, `doctor-screen` | As recommended |
| D4491 | Topic groups (spec D2) or the 2026-12-08 action blocks? | The action blocks stay; security first within each; each line carries a short topic tag; `--security` and `--all` use the same blocks. Amends spec D2 | As recommended |
| D4492 | What a clean run prints | One verdict line, as the 2026-10-30 ruling has it (today's `fugaro doctor: ok — everything checked is ok`, kept as pinned); the summary block only when something is listed. Amends spec D6 | As recommended |
| D4493 | A finding whose fix is `fugaro update`, when the installation is already at this CLI's version | It says "fugaro update did not fix this" and gives the manual command; the three cases of F14 are investigated as update bugs in `doctor-bugs` | As recommended. **Scoped after review** (F10): the trigger is the required-CLI stamp, read and at least this binary's version, and only for the findings the project-wide update stages own; set through `ownFix`; the manual command is the short's `fix` |

## Resolutions

- **D4494. Short titles live in one table.** `doctorShorts` and `doctorShortsByPrefix` move to their own file and cover
  every finding ID but `spend-drift` (exempt by SA5.3), each title at most 100 characters so the line with its glyph,
  tag and ID stays under 140, with no decision, Check or section number and no `docs/` path. A census test finds the
  IDs with a syntax-tree pass that resolves the ID constants and functions (`orchestratorSizeCheckID`,
  `bitbucketTokenCheckID`, …), the literals in the doctor files, `breaker_notice.go`, `claude_gate.go`,
  `project_status.go`, `tempxdg.go`, `internal/preflight` (via `fromPreflight`) and `internal/infra`, and a declared
  prefix list for the IDs built with `fmt` (`token-signers-N`, `image-config-<wf>`); it fails on one without a short.
  The `Problem` text is unchanged and stays in `--json` and `--explain`.
- **D4495. One fix command.** Each short's existing `fix` field holds at most one command; the screen's `fix:` line
  prints only that, or nothing. The update block keeps its class commands in `doctorUpdateFixes`; for the IDs in
  `doctorProjectUpdateIDs` the `ownFix` arm of `doctorShortFix` prints the short's `fix` instead of the first
  sentence of the check's own `Fix`. `Fix` keeps its prose for `--json` and `--explain`. `doctorSeeAll` goes: a series whose instances differ
  prints its instances in place (up to 5, then a count and `--explain <id>`).
- **D4496. `fugaro doctor --explain <id>`** prints that finding's (or series') `Problem` and `Fix` in full, wrapped,
  under a heading per ID it matched. No prompt, no network beyond the run itself. The CLI reference
  (`website/content/cli-reference.md`) is regenerated for the new flag.
- **D4497. One renderer.** `--all` and `--security` go through the default renderer: `--security` adds the
  security-class infos and `--all` every info, under the same blocks, folded the same way. `printDoctorChecks` and
  `doctorCheckLine` go.
- **D4498. Counts match.** The verdict counts what it lists: one per line shown (a folded series is one), warnings and
  decisions apart; passed checks and read infos only as "· N other checks, nothing to change"; an unread check stays a
  finding.
- **D4499. Parallel checks, in phases.** The shared reads and clients run first; then the independent checks run at
  most 8 at once, each with a timeout of 20s or the caller's remaining deadline less a second, whichever is shorter; a
  timed-out check ends `Skipped` "timed out"; the output order stays the registration order; early returns keep their
  meaning.
- **D4500. Progress.** When `cmd.ErrOrStderr()` is a terminal, doctor draws its own one-line progress (the group being
  read and n/N) with `report.Style` (`internal/report` exports no spinner, and doctor stays out of the reporter); nothing is drawn off a terminal, under `--json` or into `troubleshoot`'s capture.
- **D4501. E2:** the daemon state is its own finding, `orchestrator-daemon`, with its own short; `orchestrator-unit`
  keeps the template meaning.
- **D4502. E3:** the advice names `fugaro update` with no version and no checkout; D4493 then applies.
- **D4503. E4:** under the threshold, `doctorOrchestratorSize` returns a plain pass (no severity).
- **D4504. E5:** the release line and the secrets list become info findings (`release`, `secrets`), listed in
  `doctorMeasureIDs` so a clean run stays one line; the `--json` top-level `release` and `secrets` fields stay. The
  `project:` line after `--all` stays: about 20 owner-run check scripts (`scripts/live-checks/`) parse it and
  `chk49Citations` pins its format. Check 124's script also parses `warning batch-` lines; it moves to `--json` (CK).
- **D4505. The summary** (when something is listed) uses update-output's summary block: counts, a numbered To do list
  in the blocks' order, and the path of doctor's own invocation log (none when the log is another command's, as inside
  `troubleshoot`); `SummaryBlock` gains a noun for its "other" line, "steps" when empty, so update's line is unchanged. `emitDoctor`'s `note:` lines print before the report.
- **D4506. JSON.** Additive only: `checks[].title` (the short's `problem` field) and `checks[].command` (its `fix`),
  written into §6.4 of the console contract with its test.

## Open items

None.

## UNVERIFIED

- U1. Why `token-signers-2` (the token-minter row on the operator) and `orchestrator-identity` (no runner role on any
  job) survived the owner's 0.43.0 `fugaro update`: the update did not run that step, ran it and failed quietly, or
  the advice was never true. Settled by task UB's red tests with `internal/gcpfake`; a live read is Check 1400.
  The orchestrator grant is settled by #6005; the rest is job-launch-grant's UP1 and DR2 (R17).
- U2. Whether the Google API clients doctor shares are safe across goroutines. Settled by SP1 under `-race`.
- U3. How long the owner's doctor takes and which check dominates. Settled by Check 1401 (a timed run).
- U4. Whether `console/docs/json-contract.md` §6.4 enumerates check IDs, so that BUG1's `release` and `secrets` findings need a
  line there. Settled by BUG1's run of `TestDocsDesktopConsole`.
