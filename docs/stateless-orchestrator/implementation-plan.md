# The stateless orchestrator: the implementation plan

**Status (2026-11-10): twelve of the plan's twenty tasks are merged on `main`** — O0 (#1823), O1 (#1822), O2 (#1945), O3 (#1954), O4 (#1825),
O5 (#2043), O6 (#1950), O7 (#2040), O8 (#2064), O10 (#2191), O17 (#2024) and O18 (#2112). Open as drafts: O9 (#2193) and O12 (#2290). Not
started: O11, O13, O14 (it follows #2193 and #2207), and the three this revision writes — **O16 is now two tasks**: **O16a** (the state scopes,
the catalogue rows and the read handlers, dormant; **approved and launchable**, after the open #1994) and **O16b** (serving them; approved,
waits on the MCP folder's wiring task), and **O19** (a workspace's refusal pauses the queue; approved, its gate W7 #2275 merged and **the reading of
2026-11-13 found the run record does not mark the refusal, so it was blocked on a W-side record change** — U12 resolved NO, and that change is now
in a draft pull request: `halt.workspace_refusal` on the halt, 2026-11-15, while the marker names a refusal without authenticating one, so O19
still owes U12's bound on the pause or a source a run cannot write). **The owner answered
D2020-D2022 as recommended and approved all tasks on 2026-11-10** (reconciliation section 8). The paragraph below is the status of 2026-11-08, kept.

**Status (2026-11-08): six tasks of this plan are built, all merged on `main`.** **Task O0, the state schema, the typed patch and the validator, is merged on `main`** on
2026-11-07 — pull request #1823, commit `36abeffc` — whose eleven files `internal/orchestrator/state.go`, `patch.go`, `validate.go`, `summary.go`, their tests,
`testdata/state-a.json` and the two `schemas/` documents are on `main`. **Task O1, the deterministic security-sensitive classifier, is merged too** — pull request
#1822, commit `405dae8b`, merged 2026-11-07 — and the owner approved it as part of the 0.22.0 scope: its four files — `internal/orchestrator/sensitivity/classify.go`,
`classify_test.go`, `export_test.go` and `testdata/paths.txt` — carry the interface, the allowlist, the eight tests, the red step and the commit message the O1
section below states. **O2, the `orchestrator/` subtree, its rules and the `fugaro update` convergence, O3, the compare-and-swap state store, the daemon lease and the audit log, O4, the guardrail policy fields, and O6, the dependency-driven launcher, are merged too** (#1945, `5053cbce`; #1954, `70ec7800`; #1950, `6145e445` — 2026-11-08 — and #1825, `8e534f5d`, 2026-11-07).
**Every other task, file and step below is plan only, and no other task is approved**: this line records what `main` holds and nothing more.

**BF2 (2026-11-08) adds one task to this plan: O14, the long-run triage rule, with the decisions D1244-D1247 in the reconciliation.** It is **design
only** — no code, no approval — and it is written here at **level 7**, one past the plan's deepest task, because it regenerates the same generated
`website/content/cli-reference.md` the later command tasks write (below); its rule needs no model call and no task after O8. Its third input, BF1's
open-findings file, **landed 2026-11-25**: `internal/runner/findings.go` writes it at finalize, beside the run's record, and the rule's read of it is a read run rather than the `findings_absent` every long run used to be (reconciliation U10).

*The status as first written, kept:* **Status: plan only; nothing is implemented; no task approved.** Written 2026-11-04 against `origin/main` at `5998d67c7`. **Rounds 1 and 2 of the independent
security review (verdict "fix first") are applied in this revision** (round 2: the launch claim is per run id and is the fence, an approval covered one attempt only (**superseded below by the owner's 2026-11-04 retry ruling**: one approval covers the first attempt and at most one automatic retry), the Routine allowlist, the lease versus the state compare-and-swap; the round-1 corrections follow): the corrections are in reconciliation section 3 (the rules do not bind a person's
write; person-only is a mitigation; the launch claim is per run id, so it is the fence), in G2, G4, G5, G11, O0-O12 below, and in D1241-D1243.

**The owner answered D1241-D1243 and Q1-Q4 on 2026-11-04, and ruled the last open tension T7 on 2026-11-05; this revision follows every answer
through.** Four of them change what the plan
builds, and each is stated where it lands rather than only here: **the retry rule** (not the recommendation: one approval covers the first attempt
and at most one automatic retry of the same approved spec — G4, O0, O6), **Q2** (**the owner's answer, 2026-11-04 — a different answer from the one
this PR first recorded, which is superseded**: `fugaro setup` installs the unit as one of its listed steps and `fugaro orchestrator install` moves it
to the new template, so **`fugaro update` never touches the unit**; O8, O9, G11), **T7** (**the owner's ruling of 2026-11-05, not the recommendation,
which amends Q2: `fugaro update` re-renders an installed unit when the rendered template changed, so the HARD RULE is literally true; `update` never
installs one** — O9, G11, and reconciliation section 6; **superseded by D2700 (2026-11-16): `fugaro update` installs the login unit on a machine that has
none**, the owner's answer recorded as D2700 in `docs/orchestrator-graph-estimates/reconciliation.md` and noted at T7's own row below, so `update` both
re-renders an installed unit and installs a missing one), and
**D1243** (the session-start print reads a local cache the daemon writes: O8 gains the cache writer and O10 moves to level 4). D1241 lifts O2's gate,
D1242 gates nothing, **Q1** rules that the rollback is manual with the old scripts kept 14 days and no command built for it (O11, Check 302), Q3 names
the notification channel, and Q4 gates slice 2 on a measured 14-day run of slice 1 — **a gate the owner waived on 2026-11-14: slice 2 is approved now,
without the 14 days and without waiting for Check 303, whose number is still measured but gates nothing, and the 14 days stays only as Q1's rollback
window for the old scripts, which gates nothing**.

## 1. Opening and status

This plan builds [spec.md](spec.md) (the owner's spec, verbatim) **as amended by [reconciliation.md](reconciliation.md)**: where the two
disagree the reconciliation wins. Nothing here is implemented. **No task is approved: each needs the owner's explicit go, by name.**
Findings are cited as F#, decisions as D#, open tensions as T# (reconciliation section 6).

**The owner's answers of 2026-11-04 that shaped this plan** (all the recommendation except D1235, the retry rule and Q2):

| Decision | What the plan builds | Binds |
| --- | --- | --- |
| D1220 | State in the Realtime Database, a new `orchestrator/` subtree, one state node per orchestrator written with `PutIfMatch`; no Firestore | O2, O3 |
| D1221 | The first slice is a local deterministic daemon, no model call | slice 1 |
| D1222 | Core: schema, validator, single-user daemon. `ee/`: shared agents, handoff, batch approval, workspace caps | O0-O11 core; O17-O19 `ee/` |
| D1223 | `fugaro orchestrator state / events / patch --json` before any MCP tool | O5 |
| D1224 | MCP run names kept; the work item is `work_item`, never "task"; state group `get_state`, `get_events`, `apply_patch` | O0, O5, O16 |
| D1225 | Only a person-class identity resolves a person's decision or sets `goal_set`; at the CLI that means at least a Typed confirmation at a real terminal, residual stated (reconciliation section 3, D1242). **Amended 2026-11-29 by the owner's ruling: a session lands every op, so the CLI asks nothing and the Typed confirmation is removed; the spec digest an approval carries is the fence** | O0, O5 |
| D1226 | A cycle spawns only an already-approved work item, through the single launch path, capped | O6 |
| D1227 | New scopes `state:read`, `state:write` (a later edit to the MCP design, T3) | O16 |
| D1228 | Local `claude -p` with max-turns, a pinned `max_output_tokens`, 6 per hour and 40 per day, a breaker after 3 failed or empty cycles | O12 |
| D1229, D1230 | Level-triggered v1; a small audit log with deterministic ids and a server-assigned order | O3, O7 |
| D1231 | Intent first, recording the minted run id and the launch-spec digest, launch under that run id, re-issue under it on recovery (the per-run-id claim is the fence), then commit | O6 |
| D1232 | launchd and a systemd user unit, one instance by an RTDB heartbeat lease; no Windows | O3, O9 |
| D1233 | No `summary_replace`; the summary is generated on read | O0 |
| D1234 | The security-sensitive class is deterministic code over changed paths; the model per class is a tightening-only local key | O1, O4, O12 |
| **D1235 (not the recommendation)** | **Cut over at once, no shadow week** | O11, T1 |
| D1236 | The two owner-verbatim specs are not edited; the README notes are written (on `main` since #1682 merged the folder) | done |
| D1237 | One session-start hook slot shared with `docs/plugin-user-scope` | O10 |
| D1238 | The daemon and decision agents never run a gated converge or publish command | O8, O12 |
| D1239 | Project-policy guardrail fields, tightening-only, conservative defaults | O4 |
| D1240 | The local daemon may ship before the MCP chain; MCP-dependent parts are 0.21.0 or later | slices |
| D1241 | The person's own credential writes the `orchestrator/` node, the CLI and the daemon both; O0's validator is the whole shape check; the rules refuse **every identity they evaluate** — a run-scoped job token and a minter-minted custom token alike — and no write-own guarantee is claimed. O2's gate is lifted | O2, O3, O5 |
| D1242 | The terminal Typed confirmation stands, and a paired-device channel comes later; the later channel may reshape O0's `Approval`, so no task or test is gated on it. **Amended 2026-11-29 (D1225's amendment): the Typed confirmation is removed; no paired-device channel is built and nothing is gated on one** | O0, O5 |
| D1243 | The session-start print reads a local cache the daemon writes (atomic, with a freshness stamp the print shows); `state --brief --offline` never reaches the network | O5, O8, O10 |
| **D1244-D1247 (BF2, 2026-11-08, all the recommendation)** | The **long-run triage rule**: deterministic code, no model call; a run past the local key `orchestrator.triage_after` (**default `2h`**, refused when it is not under the run's budget) — **replaced by D2032 of `docs/outer-loop-escalation`, and the key was never built: O14's note below says how** — is triaged from the run's record, the pull request's state **and its CI state** (**a read O14 adds**) and **BF1's open-findings file** — the four outcomes are tried in one fixed order (**escalate, then recommend-only, then merge-as-is, then restart**, the fail-closed one before the two that act): **merge as-is plus a follow-up task** on a **finished** run with a **ready** (not draft) pull request, commits, green CI, **a changed-path set wholly inside the routine allowlist** and no critical finding and none high in a security path (automatic **only** then), **restart as smaller sub-tasks** on no commits, no progress while still in flight, or a finding looping across rounds, **escalate** (cancel plus a `waiting_on: person` decision) on a finding **read as** critical or a security-path one at high, and **recommend only** (nothing merged, cancelled or restarted) when an input cannot be read — no CI answer, an absent or unattributable findings file, an unknown severity, a truncated path set, an unreadable record; every triage is appended to the audit log (O3) under `<run>:triage`, and **`fugaro runs watch` prints the same triage read-only** | O14, G12 |
| **Retry rule (2026-11-04, not the recommendation)** | **One approval covers the first attempt and at most one automatic retry of the same approved spec; a refusal (a failed `Precheck`, the kill switch, a spend cap, a validation refusal) is never retried; a second failure needs a person's new approval; the retry counts toward every cap** | O0, O6, G4 |
| Q2 (**the owner's answer, 2026-11-04 — a different answer from the one this PR first recorded, which is superseded**) | **`fugaro setup` installs the unit** as one of its listed steps (real terminal only, refused under a coding agent's marker, and in a managed project no extra confirmation: the plan line names the unit and its path), **upgrades move to `fugaro orchestrator install`**, and **`fugaro update` never touches the unit** — **amended 2026-11-05 by T7: `update` never *installs* a unit, and it does re-render and reload one already installed**; the HARD RULE carve-out it left is **T7**, now ruled. The "never *installs*" half of that amendment is itself **superseded by D2700 (2026-11-16)** — `update` now installs the one a machine is missing (the owner's answer of 2026-11-16 in `docs/orchestrator-graph-estimates/reconciliation.md`; T7's own row below carries the note) | O8, O9, G11 |
| **T7 (2026-11-05, not the recommendation; amends Q2)** | **`fugaro update` re-renders the daemon's unit when the rendered template changed, so the HARD RULE is literally true**: it only ever re-renders and reloads a unit that is **already installed** (never installs one, never creates one for a project that did not choose it), behind the same plan-and-confirm rules as every other `update` step (a managed project's gate stays, a terminal asks for the step's class); `fugaro setup` still installs the first one (Q2); `fugaro orchestrator install` stays the explicit command but no release's `### For operators` ever needs it; the daemon's self-restart and its start-up `Migrate` stay. **superseded by D2700 (2026-11-16): `fugaro update` installs the login unit on a machine that has none** — the owner's answer of 2026-11-16, D2700 in `docs/orchestrator-graph-estimates/reconciliation.md` (F36 found it and D2700 supersedes it explicitly; F48 keeps the fence): so the "never installs one" above is T7's ruling as it stood and not today's boundary, the install keeps the same fence as the re-render (`PersonAtTheTerminal`; nothing is asked, and a run with no terminal, a coding agent's session or `--dry-run` writes no unit and says so in one line), and the test that held the old boundary, `TestUpdateNeverInstallsAUnit`, is `TestUpdateInstallsMissingUnit` now, built by R2 of that plan; the re-render of an installed unit is untouched | O8, O9, G11 |
| Q3 | The macOS notification plus the owner's existing mobile push; Linux falls back to the desktop notifier. What the tree actually carries is U9: no push implementation, and the mailbox is a foreground channel | O7, O9 |
| Q4 | Slice 2 (O12, O13) is approved only after slice 1 has run 14 days and Check 303 measured the cycle cost — **waived by the owner on 2026-11-14: slice 2 is approved now, without the 14 days and without waiting for Check 303, whose number is still measured but gates nothing; the 14 days stays only as Q1's rollback window for the old scripts and gates nothing** | O12, O13, D1228 |
| **D2020-D2022 (2026-11-10, all the recommendation)** | Asked when O16 and O19 were made tasks: the front door reads the node through a read-only custom role (D2020 (a)), `apply_patch` is not served in this plan (D2021 (a)), O19 is a workspace's refusal pausing the queue (D2022 (a)). Each answer is what O16a, O16b and O19 are written to; reconciliation section 8 | O16a (D2021), O16b (D2020), O19 (D2022) |

**Tensions** (reconciliation section 6): the ones the plan must not resolve are T2 (the launch in v1 is the local `fugaro run` path, never an MCP
`spawn_task`; the state group must not depend on it), T3 (the new scopes are an edit to the MCP design), T4 (MCP-dependent work waits for the MCP
threat-model amendment) and T5 (the workspace design reuses MCP). **2026-11-10:** T3 and T4 are written into `docs/mcp-server` by the pull
request that split O16 (O16, reconciliation section 8), and T5 is re-read as D2022. T1 was ruled on 2026-11-04 (no shadow week; the scripts are kept 14 days and the
rollback is the manual one the owner ruled). **T6 — Q2's offer against the managed no-prompt rule — was closed by the owner's second answer of
2026-11-04** (the install moved to `fugaro setup`, so the question of what an offer does in a managed project no longer arises). **T7 — the carve-out
of the HARD RULE that answer left behind — was ruled on 2026-11-05, and not the recommendation: `fugaro update` re-renders an installed unit when the
rendered template changed, so the HARD RULE is literally true and no second operator command is ever needed** (O9, G11). **No question of 2026-11-04 to 2026-11-08 is left
open; the pass of 2026-11-10 that made O16 and O19 tasks put three new ones to the owner, D2020-D2022, answered the same day, all the
recommendation** (section 8). **BF1 is not a tension but an external input**: the triage rule BF2 adds (O14) reads the findings file BF1's runner writes when it
finalizes, **and that writer landed 2026-11-25** — `internal/runner/findings.go`, the run's open findings beside its record (reconciliation U10) — where the plan first read it as outside this repository and failing closed for every long run.

## 2. Conventions

Read first: `CLAUDE.md`, `.claude/rules/ee.md` (any `ee/` task), `.claude/rules/credentials-service.md` (O3, O12 touch writes and credentials
adjacent code), `.claude/rules/terraform.md` (O2 edits `internal/infra/firebasedb.go`, which that rule loads for: no Terraform changes, but run its checks as they apply). Standing rules, each pinned by a task (section 3 names it):

- **No secret-shaped literal** in any test, doc, log or fixture. Fixtures use marker values.
- **No agent performs a live cloud action.** Checks 300-305 are written by agents and **run by the owner**. Never against project `belong`
  from an agent run. **Check 300 ran 2026-11-10 and passed**; 301-305 are still the owner's.
- **Hermetic tests**: `internal/gcpfake` (its RTDB fake honours ETag and if-match), `internal/testutil`, `t.TempDir()`; the rules emulator
  tests are the repo's existing pattern (`internal/budget/rules/emulator_*_test.go`).
- **`fugaro update` is the whole upgrade (the HARD RULE), literally.** The owner's Q2 answer of 2026-11-04 cut the daemon unit out of `update`, which
  left the carve-out **T7** open; **the owner ruled T7 on 2026-11-05, and not the recommendation: `update` re-renders the unit itself**, so no release
  ever asks for a second command and the HARD RULE is true as written. Everything that was in `update` stays in it: O2 ships the rules convergence
  inside `update`, with a test that an installation at the previous rules generation converges in one run, and the release's `### For operators` is
  still "run `fugaro update`" plus what it asks. **What the two answers put on the unit:** `fugaro setup` installs the first one as a listed step of
  its own plan (real terminal only, refused under a coding agent's marker, and in a managed project no extra confirmation — the plan line names the
  unit and its path); **`update` re-renders and reloads a unit that is already installed when the rendered template changed, and never installs one**
  (O9) — a write to the person's own home and service manager, behind the same plan-and-confirm rules as every other `update` step;
  **superseded by D2700 (2026-11-16)**: `fugaro update` installs the login unit on a machine that has none, so the "never installs one" above is the
  ruling as it then stood, and a machine neither door has reached — a teammate's, one whose unit was removed — gets its daemon from the one command the
  person already runs, with the re-render's own fence (a terminal; nothing is asked) and the per-project lease keeping one daemon live and the others on
  standby (F36 and D2700 of `docs/orchestrator-graph-estimates/reconciliation.md`, and T7's row above); and `fugaro orchestrator install` stays as the
  explicit command (a machine that skipped `setup`, and repair) which no release depends on. An upgraded binary
  reaches a running daemon **without an operator step** by the daemon itself: it
  checks the binary the unit names each tick, exits cleanly when its version **differs** from the one running (not only when it is newer: whoever can write that path already owns the login unit, so a downgrade escalates nothing), and launchd (`KeepAlive`) or systemd (`Restart=always`)
  starts the new one (O8); the state node's `schema_version` migration runs in the daemon's start-up for the same reason.
- **The long-run triage is code, and it fails closed (BF2, G12).** No model call decides an outcome. The four outcomes are tried in one fixed order — escalate, then
  recommend-only, then merge-as-is, then restart: the fail-closed outcome is tried before the two that act, so an input nobody read is a print and never a cancel. The merge needs **positive evidence**, and only for a **finished** run (the record's status terminal) whose pull request is
  **ready, not a draft** — commits, a green CI **read from the provider** (a read this task adds; a failed read is `CIUnknown`, no merge), **a diff wholly inside the routine
  allowlist** (O1's `Classify` over every changed path, so one Sensitive path is no merge), no critical finding, and none high in a security path, the path being decided by
  O1's `Classify` over the finding's own file and never by a word it uses about itself. Everything else is read against the run and never in its favour: an absent or unreadable
  findings file, a severity the triage does not know, an unreadable record, a truncated path set and no CI answer all take the **recommend-only** outcome, tried before the two that act — nothing merged, cancelled or restarted, and the input it could not read printed. A run the triage cancels is cancelled through the `fugaro cancel` path (the runner sees the marker and finalizes a draft PR), never killed, and the triage never re-launches the same spec: what made no progress becomes smaller work items waiting for a person's approval (D1226).
- **`ee/` boundary**: nothing outside `ee/` imports `ee/`; `go test ./internal/eeboundary/ -count=1` after any `ee/` or registration change; the
  core builds and tests with `ee/` deleted; `TestCoreNeverImportsEE` is the standing guard, and no core task here imports `ee/`.
- **A field never changes meaning**: every new wire shape (state, patch, `--json` output, policy keys) is additive with a `schema_version` and a
  schema in `schemas/` (F21); the work item's fields (`phase`, `rigor_tier`) are named in O0 so that none equals a run-record or
  MCP field with a different meaning.
- **Release notes**: a task that changes what `fugaro update` does adds its line to the release notes' `### For operators` in the same PR
  (`docs/releases/README.md`); the file is `docs/releases/vX.Y.Z.md` of the release the owner assigns under D1240 (O2 creates the entry). **A release
  that changes the daemon unit's template is carried by `fugaro update` like any other upgrade** (T7 ruled, O9): it adds no operator line, and no
  release's `### For operators` requires `fugaro orchestrator install`; the release that first ships the orchestrator may name it as the optional adoption command for an installation that predates it (`update` neither offers nor performs the first install) — the HARD RULE's promise is that the one command is the whole upgrade.
- **Comments explain why**; no TODO, no section headers. A fix round adds no functionality.
- **Plugin tests** check every command and flag a skill names against the CLI: O5 and O10 move together (O10 depends on O5).
- **Docs tests**: a task that edits a doc runs `GOFLAGS=-p=2 go test ./internal/cli/ -run 'Docs' -count=1`.

### Global constraints and Review focus (each pinned by a task)

| # | Constraint a reviewer holds every task to | Pinned by |
| --- | --- | --- |
| G1 | The LLM never writes state: typed ops only, validated by code (spec) | O0 `TestUnknownOpIsRefused` |
| G2 | A `waiting_on: person` decision, an approval and `goal_set` are closed only by a person-class actor, which at the CLI needs a Typed confirmation at a real terminal (`CanConfirm(Typed)`); the agent-marker check is a mitigation, not a barrier (`stage.go` `AgentAdvice`), so an `env -u CLAUDECODE` call or a direct node write is the residual; **D1242 (answered 2026-11-04) defers the stronger channel, so the Typed confirmation is the fence for now**; the Typed confirmation is itself beatable by a pty wrapper (`script`, `expect`), so it stops an accident, not an adversary (D1225, F20). **Amended 2026-11-29 by the owner's ruling (D1225's amendment below): the Typed confirmation and the agent-marker check are both removed — a session lands every op, and the spec digest an approval carries is what keeps it honest; the CLI tests are O5 `TestASessionLandsEveryOpWithNoConfirmation` and `TestAnAgentSessionLandsTheSameOps`.** | O0 `TestAgentActorCannotResolveAPersonDecision`; O5 `TestPersonOpsNeedATypedConfirmation`, `TestPatchFromAnAgentSessionRefusesPersonOps` (the accident only) — **the person-class pair is replaced by D1225's amendment of 2026-11-29 with `TestASessionLandsEveryOpWithNoConfirmation` and `TestAnAgentSessionLandsTheSameOps`** |
| G3 | Free text (`facts`, `note`, titles, decision text) is data: length-capped, control characters stripped, fenced as untrusted in **every** surface that prints it into a session or a prompt, from slice 1 (O5's `state --brief`, O10's session-start print) and in O12's prompts, never above the system prompt | O0 `TestFactValuesAreCappedAndCleaned`, O5 `TestStateBriefFencesAndCleansStoredText`, O10 `TestSessionStartPrintFencesStoredText`, O12 `TestUntrustedTextIsFenced` |
| G4 | A cycle launches only an approved work item under the **full launch spec the person approved** (every field but a named bookkeeping list, bound by one `SpecDigest(WorkItem)` in the approval; any edit clears the approval); **one approval covers the first attempt and at most one automatic retry of that same approved spec** (owner ruling 2026-11-04, not the recommendation): the retry reuses the approval only while `SpecDigest(item)` still equals the approval's digest, committing the retry's intent spends the allowance and clears `Approved` while the first intent clears nothing, a **second** failure needs a person's new approval, and a failure whose cause is a refusal is never retried; **the attempt count is read off the intents stamped with the standing approval's `At`**, so a later approval cannot inherit an earlier one's attempts; **a refusal burns no attempt only when the `Launcher` refuses before the start** (no `launch.json` under the intent's run id — the run record says spend cap or refused only after it started, and a started run counts, or a refused start would relaunch until a cap stopped it); caps per cycle, hour, day, running and per minute are code, derived from committed intents, and the retry counts toward every one of them (D1226, D1239) | O0 `TestEditAfterApprovalRevokes`, `TestSessionCannotRequeueAnApprovedItem`, `TestUpsertCannotSetApproved`, `TestApprovalCarriesTheAttemptsItCovers`, `TestRetentionNeverDropsAnIntentInsideTheCapWindow`, `TestRetentionKeepsTheIntentsOfAStandingApproval`, `TestRetryCountsOnlyIntentsOfTheStandingApproval`, O6 `TestSpawnNeverLeavesTheApprovedItem`, `TestOneAutomaticRetryUnderTheSameApproval`, `TestRetryRefusedWhenTheSpecChanged`, `TestRefusalIsNotRetried`, `TestAPreStartRefusalReissuesTheSameIntent`, `TestAStartedRunsRefusalCounts`, `TestAFailedAttemptNeedsANewApproval` (the second failure, not the first), `TestCapsStopALoop`, `TestCapsSurviveARestart` |
| G5 | Money is at-most-once: the intent, with the minted run id, is committed before the launch; recovery re-issues the same launch under the recorded run id (through `--retry` when `task.json` exists; when it does not, `--retry` refuses "has no task.json", so the task is recreated under the recorded run id **only if `SpecDigest(item)` still equals the intent's digest AND either the approval still stands or the intent is the retry that spent it (`intent.ApprovalAt` equals the item's `SpentApprovalAt` — committing a retry's intent clears `Approved`, so "the approval stands" alone would abandon every crashed retry)**, otherwise the intent is marked abandoned, nothing having started), which reports "already-launched" or launches once, and never mints a second run id; **the per-run-id launch claim IS the concurrency fence** (`internal/cli/run.go` `launchRun`: the claim is never deleted after a launch, a stale claim is taken over by a generation-matched overwrite) (D1231) | O6 `TestRecoveryReissuesUnderTheRecordedRunID`, O8 `TestCrashBetweenIntentAndLaunchMakesOneRun`, `TestCrashAfterTaskJSONBeforeTheStartStillStartsOnce`, `TestRecoveryBeforeTaskJSONAfterAnEditAbandonsTheIntent`, `TestRecoveryBeforeTaskJSONOfASpentRetryStartsOnce` (real runstore and gcpfake) |
| G6 | The security-sensitive class is code over changed paths, never lowered by config or by the model (D1234) | O1 `TestPromptPathsAreAlwaysSensitive`, O4 `TestModelKeyOnlyTightens` |
| G7 | Kill switch, `Precheck` and spend caps are always consulted; the daemon cannot widen a ceiling | O6 `TestKillSwitchStopsSpawning` |
| G8 | The daemon and decision agents never run a gated converge or publish command, never pass `Yes` to a confirmation, and never answer a refusal with an action (D1238, F20) | O8 `TestDaemonDoesNotDependOnGatedCommands` (an import and dependency test), `TestDaemonNeverPassesYes`, O12 `TestDecisionAgentRunsWithTheAgentDenyRules` |
| G9 | One daemon per orchestrator id by the lease; **the state compare-and-swap, not the lease, serialises intents** (a daemon that lost its lease could win a `PutIfMatch` after a re-read, so `Save` checks the lease before it writes — **amended at O3: there is no retry to re-check before, the write is conditional and single, and a 412 is `ErrStateMoved`**); a stale writer's write is refused, never forced (D1232, F5); `state`, `lease` and `audit` are **siblings** under `orchestrator/<id>` (a PUT of the parent wipes children and every heartbeat would move a shared ETag) | O3 `TestTwoDaemonsOneLease`, `TestSaveRechecksTheLeaseBeforeARetry`, `TestHeartbeatDoesNotMoveTheStateETag` |
| G10 | A failed or empty cycle is a visible state (a `pending_decisions` item), never a silent no-op (owner lesson 22) | O6 `TestBreakerRaisesADecision`, O12 `TestEmptyCycleCountsAsFailed` |
| G11 | A rules, policy, **state-schema** or **daemon-unit** change converges under `fugaro update` from the previous generation, with no other operator step (the HARD RULE, ruled literally true on 2026-11-05): `update` re-renders an **already installed** unit when the rendered template changed and never installs one (O9, T7) — **superseded by D2700 (2026-11-16): `fugaro update` installs the login unit on a machine that has none**, so a machine with no unit converges to one under the same command (F36 and D2700 of `docs/orchestrator-graph-estimates/reconciliation.md`, and T7's row above keeps the old boundary visible) — `Migrate` runs in the daemon's start-up (O8), and an upgraded binary reaches the running daemon by the daemon's own version check and clean exit, not by a command. `fugaro setup` installs the first unit (Q2) and `fugaro orchestrator install` stays the explicit command (a machine that skipped `setup`, repair), which no release depends on | O2 `TestUpdateConvergesTheOrchestratorRulesFromThePreviousGeneration`, O0 `TestMigrateFromThePreviousSchemaVersion`, O8 `TestMigrateRunsAtDaemonStart`, `TestDaemonRestartsWhenTheUnitBinaryDiffers`, O9 `TestUpdateRerendersAnInstalledUnitWhenTheTemplateChanged`, `TestUpdateNeverInstallsAUnit` (its boundary superseded by D2700; the test is `TestUpdateInstallsMissingUnit` now, R2), `TestInstallRerendersAndRestartsAPreviousVersionUnit`, `TestSetupInstallsTheUnitAsAPlanStep` |
| G12 | The long-run triage (BF2, O14) is deterministic code with **no model call**; it merges **only** on positive evidence (commits, a **green CI read through the provider** — never a guess, and `CIUnknown` is no merge — **every changed path `Routine`**, no critical finding, none high in a security path) and **fails closed** on every missing or ambiguous input into the **recommend-only** outcome, which merges, cancels and restarts nothing; it cancels a run that made no progress instead of re-running the same spec; it escalates a finding **read as** critical or security-path-high to a person (a `waiting_on: person` decision); every triage is appended to the audit log under `<run>:triage`, and `fugaro runs watch` prints the same triage and **writes nothing** | O14 `TestTriageNeverCallsAModel`, `TestTriageMergesOnlyWithGreenCIAndANonCriticalFindingSet`, `TestTriageReadsCIThroughTheProvider`, `TestTriageFailsClosedWithoutACIAnswer`, `TestTriageNeverMergesWhileCIIsPending`, `TestTriageBlocksTheMergeOnASensitiveChangedPath`, `TestTriageNeverMergesATruncatedPathSet`, `TestTriageRecommendsOnlyWhenAnInputCannotBeRead`, `TestTriageNeverCancelsOnAnUnreadableFindingsFile`, `TestTriageFailsClosedWithoutAFindingsFile`, `TestTriageFailsClosedOnAnUnknownSeverity`, `TestTriageUsesThePathClassifierForSecurity`, `TestTriageEscalatesOnACriticalFinding`, `TestTriageRestartsOnNoProgress`, `TestTriageCancelsThroughTheCancelPath`, `TestTriageIsWrittenToTheAuditLog`, `TestRunsWatchPrintsTheTriageWithoutWriting` |

**Reviewer tier.** *Security*: `security-reviewer` (Opus), a mandatory independent review, at least one mutation check, routed by changed
paths (rules, guards, the launch path, prompts and plugin skills are security paths per the owner's routing rule). *Light*: `light-reviewer`.
Each task states its tier.

## 3. Slices and tasks

**Slice 1: the local deterministic daemon (D1221): O0-O11.** It retires the owner's sweep, the Monitor watcher and the queue scripts (F18,
U3) and makes **no model call**. **Slice 2: the decision agent and the full cycle (D1228): O12-O13.** **Slice 3: the MCP state group and the
`ee/` shared parts: O16-O19.** **BF2's O14 is slice 1 too** (deterministic, no model call, the same trust boundary as the rest of the daemon) even
though the plan writes it after O13 and it sits at level 7: nothing about its rule waits for slice 2, and only the generated `cli-reference.md` it
regenerates chains it there. O12 is slice 2, not slice 1: D1221 puts the first slice at no model call, the decision agent's system prompt
is unwritten and the bounds D1228 names are proposals not measurements (U4), so a first slice carrying it would carry the unmeasured part;
the slice 1 daemon already contains the circuit-breaker and spawn caps the decision agent will run under (O6).

Checks come from the reserved block **300-309**, verified free on 2026-11-04: the register's top Check in `docs/` on `origin/main` is 273 (274-299 are reserved by other designs, so they are not free either), and
no open pull request diff adds one in 300-399. **One task, O2, writes Checks 300-305 into `docs/gcp-live-checklist.md` as NOT RUN** (the file has one writer, so no level holds two); the other tasks name their Check and do not edit the file. **Checks 306-309 stay reserved.** Check 300 has since run — **PASSED 2026-11-10**, installation `fugaro` — and the register's row and section carry the record; 301-305 are still the owner's.

Common to every task: the **Command** is a targeted `go test` with `-count=1`, then `go build ./... && gofmt -l . && go vet ./...`.
Tasks are mergeable one at a time. The commit message is `type(scope): subject (Oz)` and carries the attribution trailers.

### O0. The state schema, the typed patch and the validator (core)

- **Files (11):** `internal/orchestrator/state.go` (new), `internal/orchestrator/patch.go` (new), `internal/orchestrator/validate.go` (new),
  `internal/orchestrator/summary.go` (new), `internal/orchestrator/state_test.go` (new), `internal/orchestrator/patch_test.go` (new),
  `internal/orchestrator/summary_test.go` (new), `internal/orchestrator/export_test.go` (new), `internal/orchestrator/testdata/state-a.json`
  (new), `schemas/orchestrator-state.schema.json` (new), `schemas/orchestrator-patch.schema.json` (new).
- **Interfaces:** `type State struct{ SchemaVersion int; Rev int64; AgentID, Role, Goal string; WorkItems []WorkItem; Decisions []Decision;
  Facts map[string]Fact; ... }`. `WorkItem{ID, Title, Repo, Recipe, RigorTier, Brief, DependsOn, Phase, RunID, Approved *Approval, SpentApprovalAt, Attempts, Note}`: **`Phase`, `RunID`, `SpentApprovalAt`, `Attempts` and `Intents` are written only by the `Daemon` actor** (a session's `work_item_upsert` carrying them is refused, so a session cannot requeue an approved item, bump `Attempts`, mark a dependency `done` or forge a spent approval); **`Approved` is written only by `work_item_approve`, for every actor: an upsert carrying `Approved` is refused** (the digest is unkeyed, so a session could compute it and forge an approval through the CLI); **one approval covers the first attempt and at most one automatic retry of the same approved spec** (owner ruling 2026-11-04, not the recommendation): O6 clears `Approved` in the same `PutIfMatch` **only when the retry's intent is committed** — the allowance spent — and the first intent clears nothing, so a **second** failure needs a person's new approval. **A standing approval never outlives the item it approves: the same `PutIfMatch` that moves an item's `Phase` to `done` or `cancelled` clears `Approved` too**, so a successful run cannot leave an approval lying on a finished item for a later tick to relaunch. **`SpentApprovalAt` is how a spent approval stays identifiable after `Approved` is gone** (the `At` of the approval the retry's commit spent), and it is bookkeeping: `Migrate` and retention carry it, and recovery reads it (O6). **`Phase`
  is `queued|running|review|done|failed|blocked|cancelled`**, not `status`; the run's own state stays the run record's. `Approval{By, At, SpecDigest, Attempts}`, where **`Attempts` is the attempts the approval covers** (the one the person approved plus at most one automatic retry, so 2): **the digest is `func SpecDigest(WorkItem) Digest`, over every field except a named bookkeeping list** (`Phase`, `RunID`, `SpentApprovalAt`, `Attempts`, `Note`, `Approved`), so a field added later is digested by default and a reflective test pins the list; it is the **only** digest O6 and the approve op use, so the two cannot drift;
  any `work_item_upsert` that changes a digested field clears `Approved`, so a later upsert cannot rewrite a brief under a standing approval.
  `Intent{ID (item + attempt), RunID (minted before the start), SpecDigest, ApprovalAt (the `At` of the approval this attempt spends), At (server time), Outcome}` and `Counters` (the per-hour and per-day
  decision-call counts, O12) are **fields of `State`, named here** (`Intents []Intent`, `Counters Counters`); O6 and O12 use them and edit neither
  `state.go` nor the schema. `Decision{ID, Question,
  WaitingOn (person|session|daemon), ...}`. `Fact{Value, By}` carries provenance (`by`: person, session, daemon, decision-agent). **A name is a database key — amended at O3:** `idRE` and `agentRE` admit no dot (and no colon), and both schemas' patterns match, because a fact key is written as a property name in the RTDB document and the transport refuses `. $ # [ ] /` and control characters anywhere in the tree, not only in a path: a dotted fact key passed `ValidateState`, `EncodeState` and then failed at the node's write, and since every tick re-derives the same state and the intent that stops a second spawn cannot be committed (D1231), the orchestrator id was wedged for ever. The refusal is this package's own (`ErrInvalid`), before anything reaches the database (`TestANameTheDatabaseRefusesIsRefusedHere`), so O5's patch examples and O2's rules may not spell a name with a dot. `Patch{BaseRev, Ops}`
  with ops `work_item_upsert`, `work_item_approve` (the digest is the fence: it is refused if it no longer equals the current `SpecDigest`, and a session lands it like any op — D1225 as amended 2026-11-29), `work_item_archive`, `decision_add`, `decision_resolve`, `fact_set`, `fact_delete`, `goal_set` (no
  `summary_replace`, D1233). `func Apply(State, Patch, Actor) (State, error)` with `Actor{Class: Person|Session|Daemon|DecisionAgent}`;
  `func Summarize(State) string` generated on read, capped; a **retention rule** keeps the state node inside the ~4k-token target (done items, resolved decisions and old `Intents` and briefs are archived out past a cap, **but an `Intent` younger than the longest cap window, 24 hours, is never archived, **nor is any `Intent` of an item whose `Approved` still stands or whose `SpentApprovalAt` names it**, because the attempt the approval covers is counted off the intents: an item paused by a cap or the kill switch for longer than the window must not come back with its count reset and spend the retry again;** the caps are derived from committed intents, so a session that inflates facts, items or decisions must not force an eviction that lowers the per-day count; if the node is still over the cap with only in-window intents left, the daemon stops spawning, fail closed, O6), **free text fenced and cleaned** (G3). `func Migrate(State) (State, bool)` raises an
  older `schema_version` to the current one in place (the store and `fugaro update` call it). Imports no `ee/`, no cloud package (pure).
- **Schema/rules/config change:** two new JSON Schemas; the decode is strict (unknown field is an error). No rules, no config.
- **Tests:** `TestStateRefusesAnUnknownField`, `TestUnknownOpIsRefused`, `TestStaleBaseRevIsRejected`, `TestAllowedPhaseTransitions`,
  `TestAgentActorCannotResolveAPersonDecision`, `TestOnlyAPersonSetsGoalOrApprovesAWorkItem`, `TestFactValuesAreCappedAndCleaned`
  (uses `internal/safetext`), `TestWorkItemFieldsAreNotTheRunRecordsFields`, `TestSummaryIsGeneratedAndCapped`, `TestSchemasMatchTheStructs`,
  `TestEditAfterApprovalRevokes` (an upsert touching rigor, brief, repo, recipe or `DependsOn` clears the approval), `TestApprovalBindsTheFullLaunchSpec`, `TestApprovalCarriesTheAttemptsItCovers` (the approval's `Attempts` is 2 and O6 reads it), `TestSpecDigestCoversEveryFieldButTheBookkeepingList` (reflective), `TestApproveCarriesTheDigestThePersonSaw`, `TestSessionCannotRequeueAnApprovedItem`, `TestOnlyTheDaemonWritesPhaseRunIDAndAttempts`, `TestRetentionKeepsStateUnderTheCap`, `TestRetentionNeverDropsAnIntentInsideTheCapWindow`,
  `TestRetentionKeepsTheIntentsOfAStandingApproval`, `TestIntentCarriesTheApprovalItSpends`, `TestApprovalIsClearedWhenTheItemIsDoneOrCancelled`,
  `TestOversizeOrMalformedStateIsRefusedClientSide` (the rules refuse a token writer outright, so the shape and size check is here, not there),
  `TestSpentApprovalAtIsBookkeepingAndSurvivesMigrate`, `TestUpsertCannotSetApproved` (an upsert carrying `Approved` is refused for every actor),
  `TestMigrateFromThePreviousSchemaVersion`.
- **Command:** `go test ./internal/orchestrator/ -count=1 && go test ./schemas/ -count=1`
- **Depends on:** none. **Level 0.**
- **Commit:** `feat(orchestrator): the state schema, the typed patch and its validator (O0)`
- **Red step:** `TestAgentActorCannotResolveAPersonDecision` fails to build (package absent); then fails when `Apply` lets any actor close a
  `waiting_on: person` item.
- **Reviewer:** security (G1-G3 live here; a stored-prompt-injection carrier).

### O1. The deterministic security-sensitive classifier

- **Files (4):** `internal/orchestrator/sensitivity/classify.go` (new), `internal/orchestrator/sensitivity/classify_test.go` (new),
  `internal/orchestrator/sensitivity/testdata/paths.txt` (new), `internal/orchestrator/sensitivity/export_test.go` (new).
- **Interfaces:** `func Classify(changedPaths []string) Class` (`Routine|Sensitive`), by path only. **An allowlist, not a denylist:** `Routine` only
  when **every** path matches an allowlisted routine prefix (`docs/**` and `website/**`, each minus the tree's and the files' exceptions named below; **`mobile/**` and the console renderer are not on it** (`mobile/src/accounts/secure-store.js`, `mobile/src/mailbox/gate.js` and `mac.js` hold credentials and MACs); a `_test.go` file is routine only inside an allowlisted tree, so a test edit in `internal/orchestrator`, `internal/initflow`,
  `internal/agentenv`, `internal/managed`, `schemas/`, `ee/` or `.claude/` is Sensitive). **Everything else, and every unknown, unmatched or malformed
  path, is Sensitive** — a path carrying a byte outside ASCII included, because `strings.ToLower` folds the ASCII range and not the case
  variants a case-insensitive filesystem folds (`ſ` is `s`), and because one name's composed and decomposed spellings are one file on HFS+ — so the classifier's own package, the daemon and the guards default to Sensitive. The owner's routing rule (credentials, writes
  and guards, the managed gate, Terraform and IAM, the agent environment and gateway, agent prompts, recipes, `CLAUDE.md`, `AGENTS.md`, `.claude/**`,
  plugin skills, CI) is a test fixture the allowlist must never contradict; the fixture also lists `mobile/src/accounts/secure-store.js`, `mobile/src/mailbox/gate.js`, `mobile/src/mailbox/mac.js` and the console's pairing and write paths, which must never be Routine. No input but paths: a title or description cannot lower it.
- **The exceptions inside the two routine trees are what a reader does not read: a file, or the class of files a tool reads, and the review rounds of 2026-11-07 added them.** Both trees are on the allowlist for what a reader reads, so
  a path under one that is not reading matter is the path an exception names — the same reason `docs/pending-workflows/**` was already one. **In `website/**`** (the
  routing rule gives the light reviewer docs, tests and design, and the website is this plan's own allowance for a tree that is mostly rendered copy):
  `website/package.json` and `website/package-lock.json` (the install scripts CI and the owner's machine run), `website/content/downloads.json` and
  `website/data/console-sha256sums.txt` (the URLs and the checksums a reader checks a console build against), `website/data/install.yaml` (the install commands a
  reader pastes) and `website/content/security.md` (the published security policy — `SECURITY.md` byte for byte **below a generated header**, and the one website path
  `.claude/rules/credentials-service.md` scopes as security-sensitive). **In `docs/**`**: `docs/release-streams.yaml` (the release gate's own catalogue —
  `internal/streams` refuses a file that breaks it, `scripts/release.sh` takes the CLI stream's name and version from it, and a CI guard fails on a bump that leaves
  its `current` behind), `docs/**/*.graph.json` (**the class** of plan graph artifacts rather than the one file it is written for today — a tool draws a graph
  beside the plan it belongs to, `internal/cli/plan_status.go` walks the whole `docs/` tree for that suffix and reads what it finds, so an entry naming only
  `docs/console-dependency-graph/implementation-plan.graph.json` would leave the next artifact, here or in a repository that took Fugaro, in the cheap class until
  somebody remembered to extend this list; a guard that depends on remembering is not one),
  `docs/website/redesign/capture-screenshots.mjs` and `docs/website/redesign/sample-logo-hue.py` (scripts, committed to be re-runnable). Narrowing an allowlist is the
  direction a review may move it in on its own; **open for the owner is the wider half of that finding** — whether the site's *code* (its layouts, its client scripts
  and its build config: `website/src/layouts/`, `website/public/scripts/`, `website/astro.config.mjs`) should be Sensitive too, which would take the whole tree off
  the allowlist. The one security control the site is held to is **already Sensitive and stays so**: the deployed CSP is `firebase.json` at the repository's root,
  outside `website/**`, and is pinned by `website/test/origins.mjs` and `website/test/brand.mjs`.
- **Schema/rules/config change:** none.
- **Tests:** `TestPromptPathsAreAlwaysSensitive`, `TestDescriptionCannotLowerTheClass` (the signature has no description argument; a
  reflective test pins it), `TestEmptyPathListIsSensitive` (fail closed), `TestUnlistedPathIsSensitive`, `TestOnlyAllowlistedPathsAreRoutine`,
  `TestTestEditsInGuardTreesAreSensitive`, `TestRoutingRuleFixtureIsNeverRoutine`, `TestRulesTableMatchesTheReviewerRoutingText`.
- **Command:** `go test ./internal/orchestrator/sensitivity/ -count=1`
- **Depends on:** none. **Level 0.**
- **Commit:** `feat(orchestrator): the path-based security-sensitive classifier (O1)`
- **Red step:** `TestEmptyPathListIsSensitive` fails to build, then fails when an empty list returns `Routine`.
- **Reviewer:** security.

### O2. The `orchestrator/` subtree, its rules and the `fugaro update` convergence

- **Files (11; `internal/infra/firebasedb.go` is the marker's Plan and write, as the credentials marker is at `rules.PathCredsRulesMarker()` there; open PR #1715 (the mcpauth subtree) edits the same rules template, so the later of the two rebases), and the emulator and parity tests carry `//go:build firebase`:** `internal/budget/rules/rules.go`, `internal/budget/rules/rules.json.tmpl`, `internal/budget/rules/marker.go`, `internal/infra/firebasedb.go`,
  `internal/budget/rules/emulator_orchestrator_test.go` (new), `internal/budget/rules/parity_test.go`, `internal/cli/update_converge_test.go`,
  `docs/releases/vX.Y.Z.md` (the release the owner assigns; created or amended), `internal/budget/rules/rules_test.go` (edit: `isNamedAddition` and `TestRulesPreexistingPathsUnchanged` must name the new subtree; PR #1715 edits the same test and golden for `mcpauth`, so the later of the two rebases), `internal/budget/rules/testdata/rules.golden.json` (regenerated), `docs/gcp-live-checklist.md` (the one writer: Checks 300-305 as written; 300 has since run, **PASSED 2026-11-10**).
- **Interfaces:** a top-level `orchestrator/<id>/` subtree: `.read` for the signed-in person, and a `.write` that is **`false` for every identity the
  rules evaluate** — a run-scoped job token, a minter-minted custom token and any other token-based writer alike, not a denylist of run-scoped jobs
  with a shape check behind it; **shape and size are the client-side validator's (O0's), never the rules'**, because a value that passes a shape check
  is still a write this subtree refuses. **The rules do not bind a person's OAuth write** (IAM bypasses them), so this task claims no write-own
  guarantee. **D1241 was answered on 2026-11-04 as (a), the recommendation: the person's own credential writes the node and O0's validator
  is the whole shape check, so O2's gate is lifted** and what it builds is the token-refusing rules and the converge only. Siblings under `orchestrator/<id>`:
  `state`, `lease` and `audit` (a PUT of the parent would wipe children and a heartbeat would move a shared ETag). **Rules generation:** a marker of its own, on the credentials cascade's precedent (`marker.go`), **not** a `RulesVersion`
  bump, because a bump drops every published policy on an installation that has not redeployed. Task O2 confirms or reverses this in its red step.
- **Schema/rules/config change:** the rules template and marker; `fugaro update`'s rules stage writes the marker after the PUT.
- **Tests:** emulator: `TestOrchestratorSubtreeIsReadableOnlyBySignedInPeople`, `TestOrchestratorRefusesEveryTokenWriter` (a run-scoped job token and a
  minter-minted non-person token both refused, with the person write first proved to succeed, so the deny is not vacuous — the oversize and malformed
  cases are O0's client-side test, not this one); `TestUpdateConvergesTheOrchestratorRulesFromThePreviousGeneration` (an installation at the
  previous generation converges in one `fugaro update` run, nothing else needed), `TestUpdateRefusesToRewindTheOrchestratorMarker`.
- **Command:** `go test -tags firebase ./internal/budget/rules/ -run 'Orchestrator|Parity' -count=1 && go test ./internal/budget/rules/ -count=1 && go test ./internal/cli/ -run 'TestUpdate.*Orchestrator' -count=1`
- **Depends on:** O0 (field names). D1241 is answered, so nothing else gates it. **Level 1.**
- **Commit:** `feat(rules): the orchestrator subtree, closed to every token writer, converged by update (O2)`
- **Red step:** `TestOrchestratorRefusesEveryTokenWriter` fails against the unchanged rules (a deny-by-default root makes it pass vacuously, so the
  test first proves a person write succeeds, then a job and a minted token write fail).
- **OWNER-RUN, Check 300:** with a real installation that is **not** project `belong`: run `fugaro update`; confirm the person's own credential
  (D1241's answer) can write the state node and no token identity can. O2 writes the check text, the owner runs it. Operators' line: "run `fugaro update`".
  **Run 2026-11-10 on installation `fugaro` (project `fugaro-dev`) with CLI 0.22.1: every fact passed** — the register's row and section carry the record.
- **Reviewer:** security (rules and guards).

### O3. The state store, the audit log and the daemon lease

- **Files (8):** `internal/orchestrator/store.go` (new), `internal/orchestrator/lease.go` (new), `internal/orchestrator/audit.go` (new),
  `internal/orchestrator/store_test.go` (new), `internal/orchestrator/lease_test.go` (new), `internal/orchestrator/audit_test.go` (new),
  `internal/orchestrator/testdata/lease-a.json` (new), `internal/orchestrator/export_store_test.go` (new; O0 owns `export_test.go`, so the
  table has no shared writer).
- **Interfaces:** `type Store interface{ Load(ctx) (State, ETag, error); Save(ctx, State, ETag) error }` over `internal/rtdb` `GetETag`/`PutIfMatch` **on the `state` node
  only, a sibling of `lease` and `audit`** (never a PUT of `orchestrator/<id>`), never forced (F5), **the lease checked before the write** (the lease and the state ETag are separate nodes, so a lost lease does not by itself fail a `PutIfMatch`) — **amended by O3's implementation: `Save` makes exactly one conditional write and a 412 comes back as `ErrStateMoved` with no second attempt, because a body derived from the document the caller read at its ETag would, under a fresher ETag, write over whatever landed in between (a lost update, and a revision standing for two documents); the earlier "bounded re-read on 412, re-checking the lease before each retry" is therefore the caller's re-read — level-triggered, D1229 — and the lease check sits before the one write, which is what stops a daemon whose lease moved from recording the intent it would act on (D1231); the lease's own claim, beat and release keep a bounded re-read (`leaseAttempts`, `ErrLeaseContention`), because there the decision is a pure function of the node just read**; `Load` applies O0's
  `Migrate` and the next `Save` writes the migrated `schema_version`; `Lease` after `internal/mailbox/lease.go`'s heartbeat-lease pattern; `Audit.Append(ctx, Entry)` with
  a deterministic id (`<run>:<transition>`) and a server-assigned order (`rtdb.ServerNow`), D1229 and D1230.
- **Schema/rules/config change:** none (O2 holds the rules).
- **Tests:** `TestTwoDaemonsOneLease`, `TestStaleSaveIsRefusedNotForced`, `TestSaveRechecksTheLeaseBeforeARetry`, `TestAuditAppendIsIdempotentOnADerivedId`, `TestLeaseExpiresWhenTheHolderStopsBeating`,
  `TestStoreFailsClosedOnAnUnreadableState`,
  `TestHeartbeatDoesNotMoveTheStateETag`, `TestLoadMigratesAnOlderSchemaVersion`.
- **Command:** `go test ./internal/orchestrator/ -run 'Store|Lease|Audit' -count=1`
- **Depends on:** O0. **Level 1.**
- **Commit:** `feat(orchestrator): the compare-and-swap state store, the daemon lease and the audit log (O3)`
- **Red step:** `TestTwoDaemonsOneLease` fails to build, then fails when both daemons believe they hold the lease.
- **Reviewer:** security (single-writer fence).

### O4. The guardrail policy fields, tightening-only

- **Files (8):** `internal/projectpolicy/policy.go`, `internal/projectpolicy/orchestrator_test.go` (new), `internal/policy/merge.go`,
  `internal/policy/orchestrator_merge_test.go` (new), `internal/localcfg/localcfg.go`, `internal/localcfg/orchestrator_test.go` (new), and the two files that carry the
  keys as settings, which this task's own commit `8e534f5d` wrote: `internal/settings/registry.go` (the rows, `locTighten`) and `schemas/settings.schema.json` (the
  `$defs.keyDefaults` entries `TestSettingsSchema` pins to `settings.Rows()`).
- **Interfaces:** an optional `orchestrator:` block in the published policy: `max_running` (default the person's `max_parallel`), `batch_size`
  (default 10, D1239), `spawn_per_minute` (default 2, conservative), `spawn_per_hour` and `spawn_per_day` (defaults 12 and 60), `decision_model_per_class` (tightening-only, G6; the tier order is **haiku < sonnet < opus**, an unknown model name is refused, and the Sensitive class never drops below opus); a local `orchestrator:` key holding the same plus the
  model names. `policy.Merge` only tightens. Additive optional keys: no policy version bump (F22: confirmed or reversed in the red step against
  `internal/projectpolicy/version.go`).
- **Schema/rules/config change:** the policy and local-config schemas that list their keys gain the block (a `schemas/` entry exists for the project
  layer; if none lists the policy keys, the red step records that).
- **Tests:** `TestPolicyDefaultsAreConservative`, `TestMergeNeverRaisesTheRunningCap`, `TestModelKeyOnlyTightens` (uses the tier order, refuses an unknown model and a lowering of the Sensitive class),
  `TestOrchestratorBlockDecodesStrictly`, `TestSpawnPerMinuteHasADefault`.
- **Command:** `go test ./internal/projectpolicy/ ./internal/policy/ ./internal/localcfg/ -run Orchestrator -count=1`
- **Depends on:** none. **Level 0.**
- **Commit:** `feat(policy): the orchestrator's spawn guardrails, tightening only (O4)`
- **Red step:** `TestMergeNeverRaisesTheRunningCap` fails to build, then fails when a local value above the project's wins.
- **Reviewer:** security (guards).

### O5. `fugaro orchestrator state / events / patch --json`

- **Files (8):** `website/content/cli-reference.md` (regenerated by `go run ./ee/clidoc`, guarded by `TestCliReferenceIsCurrent` in `ee/clidoc`),
  `internal/cli/orchestrator_cmd.go` (new), `internal/cli/orchestrator_state.go` (new), `internal/cli/orchestrator_patch.go` (new),
  `internal/cli/orchestrator_cmd_test.go` (new), `internal/cli/orchestrator_patch_test.go` (new), `internal/cli/root.go` (one line registering the command),
  `schemas/orchestrator-output.schema.json` (new).
- **Interfaces:** `state [--brief]` prints the generated summary from the live node (short, one screen), **with stored text fenced and cleaned** (G3);
  **`state --brief --offline` prints the daemon's cached brief instead and reaches no network** (D1243: the cache is O8's writer, the print shows its
  freshness stamp, and with no cache yet it says so rather than falling back to the node); `events [--since]` reads the
  audit log; `patch -f file|-` validates with O0; **the actor is `Session`, raised to `Person` only by the Typed confirmation; no flag, environment variable or file selects `Daemon` or `DecisionAgent`, and `Approved` is written only by `work_item_approve`, never an upsert**; **person-only ops (`work_item_approve`, `goal_set`, resolving a person decision) need a Typed confirmation at a real
  terminal that shows the digested spec** (the approve op carries that digest) (`initflow.CanConfirm(Typed)`) and are refused otherwise, and no flag covers them. The agent-marker check
  (`AgentRefusal`, `internal/initflow/stage.go`) stays as an extra refusal but **is a mitigation, not a barrier** (`env -u CLAUDECODE`, or a direct node
  write, passes it), so it is not what G2 rests on; the residual is D1242, whose paired-device channel is deferred and gates nothing. **Amended 2026-11-29 (D1225's amendment): the Typed confirmation is removed too — the actor stays `Session` and a session lands every op, so no op of the vocabulary is a person's alone and the CLI asks nothing; the digest the approval carries is the fence.** No `spawn`, no `retry`: launch is the daemon's (T2).
- **Schema/rules/config change:** the `--json` output schema, additive, `schema_version` 1.
- **Tests:** `TestStateBriefFitsOneScreen`, `TestEventsJSONMatchesTheSchema`, `TestStateBriefFencesAndCleansStoredText`, `TestStateBriefOfflineReadsOnlyTheCache`; the person-class pair this list first named, `TestPersonOpsNeedATypedConfirmation` and `TestPatchFromAnAgentSessionRefusesPersonOps`, is **replaced by D1225's amendment of 2026-11-29** with `TestASessionLandsEveryOpWithNoConfirmation` and `TestAnAgentSessionLandsTheSameOps`
  (a client that fails every call proves no node read), `TestPatchRejectsAStaleRev`, `TestApproveShowsTheSpecItDigests`, `TestPatchNeverActsAsTheDaemon`,
  `TestCommandIsRegisteredOnce`; `go test ./ee/clidoc/ -count=1` for the regenerated reference.
- **Command:** `go test ./internal/cli/ -run 'TestOrchestrator|TestStateBrief|TestEventsJSON|TestPatch' -count=1`
- **Depends on:** O0, O3, O2 (`patch` writes the real node with the person's own credential, D1241's answer). **Level 2.**
- **Commit:** `feat(cli): fugaro orchestrator state, events and patch with --json (O5)`
- **Red step:** `TestPersonOpsNeedATypedConfirmation` fails to build, then fails when a patch with no terminal closes a person decision. **P1 is resolved
  as negative:** the agent-session detection is not a barrier (`stage.go` `AgentAdvice`, `init.go`), so G2 rests on the Typed confirmation and the
  residual is D1242. **Amended 2026-11-29 (D1225's amendment): the Typed confirmation this red step is about is removed — a session lands every op and
  the digest an approval carries is the fence; the red step now is O5's `TestASessionLandsEveryOpWithNoConfirmation`.**
- **Reviewer:** security (the person-class fence).

### O6. The dependency-driven launcher: intent-first claims, caps, running cap and breaker

- **Files (8):** `internal/orchestrator/launch.go` (new), `internal/orchestrator/intent.go` (new), `internal/orchestrator/caps.go` (new),
  `internal/orchestrator/breaker.go` (new), `internal/orchestrator/launch_test.go` (new), `internal/orchestrator/caps_test.go` (new),
  `internal/orchestrator/breaker_test.go` (new), `internal/orchestrator/export_launch_test.go` (new).
- **Interfaces:** `type RunView` (the read-only view `Plan` takes; **O6 defines it**, O7's `runview.go` only implements `RunViewReader` to fill it). `type Launcher interface{ Launch(ctx, Spec, RunID) (RunID, error) }` implemented in O8 over the `fugaro run` path (the core
  must not import `internal/cli`); `func Plan(State, RunView, Caps, Now) []Action`: an item is eligible only if `Approved` by a person **and the
  approval's `SpecDigest` equals O0's `SpecDigest` of the item's current state** (the same function, not a second list of fields), **the item has no intents stamped with that approval's `At` at or above the attempt being planned** (the id is item + attempt, so this is the same test), all `DependsOn` are `done`, the
  running count and the per-cycle, per-minute, per-hour and per-day counts are under `Caps`, and the kill switch is off (consulted through an
  interface over `budget`). **A retry is planned only for the attempt the approval still covers** (the approved attempt plus one): the item's latest
  intent for that approval must have **failed** — an outcome the run reported, and the retry reuses the approval only while `SpecDigest(item)` still
  equals the approval's digest — and **the attempt count, read off the intents stamped with that approval's `At`, must be below the approval's `Attempts`**
  (a later approval's intents are not inherited, and the count does not fall out of reach when the window evicts an intent: O0's retention keeps the
  intents of a standing approval). A failure whose cause is a **refusal** (a failed
  `Precheck`, the kill switch, a spend cap, a validation refusal) is never retried. **A refusal burns no attempt only when the `Launcher` refuses
  before the start — no `launch.json` under the intent's run id.** A run that started and then reported a refusal (its record says spend cap or refused)
  is an attempt like any other: the outcome came from a started run, so counting it as "no attempt" would leave the item eligible and relaunch it every
  tick until a cap stopped it. A pre-start refusal is **replanned under the same intent** — the id is item + attempt, so nothing new is committed and
  the planner's "no intent for the attempt being planned" still holds — and the caps count that refused intent once. **The per-minute, per-hour and per-day counts are derived from the committed `Intents` using their server time**
  (`rtdb.ServerNow`), never from in-memory counters, so a launchd restart loop does not reset them, and **a retry is an intent like any other: it counts toward the per-cycle, per-minute, per-hour, per-day and running caps**. **Intent first (D1231, corrected):** the committed intent carries the **run id minted before the start** (`task.NewRunID`), **the attempt it is for**, the spec digest and **the `At` of the approval it spends**, and **committing the retry's intent clears `Approved` and sets `SpentApprovalAt` to that approval's `At` in the same `PutIfMatch`** — the retry spends the allowance, so a second failure never relaunches under a standing approval, while the first intent clears nothing; `Launch` starts the run under that id;
  **recovery re-issues the same launch under the recorded run id: through `--retry` when `task.json` exists; when it does not, `retrySpec` refuses ("has no task.json"), and rebuilding the task from the item's current spec would launch a spec edited after the intent under the old intent, so the task is recreated under the recorded run id only when `SpecDigest(item)` equals the intent's digest **and either the approval still stands or the intent is the retry that spent it** (`intent.ApprovalAt` equals the item's `SpentApprovalAt`; committing a retry clears `Approved`, so "the approval stands" alone would abandon every retry that crashed before `task.json`), else the intent is marked `abandoned` (nothing started). Through `launchRun`, which reports "already-launched" if `launch.json` exists or launches once if not, and never mints a second run id** (`internal/cli/run.go` `launchRun`: the claim is `<run prefix>launching`, one per run id, never deleted after a launch, taken over only when stale by a generation-matched overwrite, so **the per-run-id claim IS the concurrency fence** for two daemons and a stale claim; "adopt, never issue" would strand an item in `running` if the crash fell between `task.json` and the start); `Breaker` counts consecutive failed or empty cycles (3) and writes a `pending_decisions` item; **ticks that end "still in flight" do not count toward it**. If the state node is over its size cap with only in-window intents left, `Plan` returns no spawn (fail closed). An ambiguous launch error leaves the intent in flight up to `ClaimTTL` (10 minutes, the open item in section 6); the runner's `ErrDuplicateExecution` is the second fence.
- **Schema/rules/config change:** none.
- **Tests:** `TestSpawnNeverLeavesTheApprovedItem`, `TestUnapprovedItemIsNeverLaunched`, `TestCapsStopALoop`, `TestKillSwitchStopsSpawning`,
  `TestRecoveryReissuesUnderTheRecordedRunID` (a fake that records started run ids; the real-store crash test is O8's), `TestEditedSpecIsNeverLaunched`,
  `TestCapsSurviveARestart` (a new process with the same committed intents has the same counts), `TestBreakerRaisesADecision`, `TestStillInFlightTicksDoNotTripTheBreaker`,
  `TestOneAutomaticRetryUnderTheSameApproval` (a first `failed` attempt is retried once under the same approval, with a new run id for the retry's attempt), `TestRetryRefusedWhenTheSpecChanged` (an edit after the first failure revokes the approval and nothing is retried), `TestRefusalIsNotRetried` (a `Precheck` refusal, the kill switch, a capped launch and a validation refusal each plan no retry, and each of them refuses **before the start**, so no attempt is burned and the item is still eligible once the refusal's cause clears), `TestAPreStartRefusalReissuesTheSameIntent` (the refusal leaves no `launch.json`, so the next tick replans it under the intent already recorded, and the caps count it once), `TestAStartedRunsRefusalCounts` (a run that started and reported a refusal is an attempt: the item is not relaunched on the next tick and the allowance is spent), `TestRetryCountsTowardEveryCap`, `TestAFailedAttemptNeedsANewApproval` (**the second** failure: the allowance is spent, so a person's new approval is needed), `TestOversizeStateStopsSpawning`, `TestRecoveryBeforeTaskJSONAfterAnEditAbandonsTheIntent` (the fake; the real-store run is O8's), `TestDependencyOrderIsRespected`.
- **Command:** `go test ./internal/orchestrator/ -run 'Launch|Caps|Breaker|Plan' -count=1`
- **Depends on:** O0, O4 (the `Caps` values; the type is defined here and O4 fills it in O8). **Level 1.**
- **Commit:** `feat(orchestrator): the dependency-driven launcher with intent-first claims and spawn caps (O6)`
- **Red step:** `TestRecoveryReissuesUnderTheRecordedRunID` fails to build, then fails when recovery mints a new run id instead of reusing the recorded
  one; `TestOneAutomaticRetryUnderTheSameApproval` fails when a first failure is retried twice, or not at all.
- **Reviewer:** security (money).

### O7. The reconcile tick and notifications

- **Files (6):** `internal/orchestrator/tick.go` (new), `internal/orchestrator/runview.go` (new: implements `RunViewReader` only; O6 owns `RunView`), `internal/orchestrator/notify.go` (new),
  `internal/orchestrator/tick_test.go` (new), `internal/orchestrator/notify_test.go` (new), `internal/orchestrator/export_tick_test.go` (new).
- **Interfaces:** `Tick(ctx, Store, RunViewReader, Launcher, Notifier)`: load, fold finished runs into the item phases **by joining on the run id the daemon recorded in the intent, never on a run-writable field** (a run's own heartbeat, title or label), ask `Plan` (O6), execute
  intents, commit; a `Notifier` interface (a log sink here; O9 supplies the sinks **Q3** names — the macOS OS notification first, the owner's existing
  mobile push as the second channel, the desktop notifier on Linux) fires on a finished run or a decision needed; level-triggered, no cursor
  (D1229). Nothing in it calls a model (D1221).
- **Schema/rules/config change:** none.
- **Tests:** `TestTickMarksAFinishedRunDone`, `TestTickIsIdempotentOnRepeat`, `TestTickNotifiesOnceForADecision`, `TestTickMakesNoModelCall` (the
  dependency list has no agent package), `TestTickLeavesAPersonDecisionOpen`, `TestTickJoinsOnTheRecordedRunIDOnly`, `TestStillInFlightTicksAreNotFailures`.
- **Command:** `go test ./internal/orchestrator/ -run 'Tick|Notify' -count=1`
- **Depends on:** O3, O6. **Level 2.**
- **Commit:** `feat(orchestrator): the reconcile tick and its notifications (O7)`
- **Red step:** `TestTickIsIdempotentOnRepeat` fails to build, then fails when a second tick launches again.
- **Reviewer:** light (no new guard; the money path is O6's). **Q3 was answered on 2026-11-04** (the recommendation): the **macOS notification** plus the
  owner's existing **mobile push**, with **Linux falling back to the desktop notifier**. What the tree itself carries is **U9** (reconciliation section
  5): no push implementation exists anywhere — the phone's push is design-only under D121's "no push in v1", the console's notification is an unbuilt
  design gap (F27/D33) — and the only device channel that does exist is the RTDB mailbox the phone polls. So the mobile half is **UNVERIFIED against
  `main`** (read as the owner's own setup, the way F18 reads the scripts) and the plan ships the OS notification as slice 1's channel, with O9's
  `Notifier` free to reach the others.

### O8. The foreground daemon command and the run-path launcher

- **Files (11):** `website/content/cli-reference.md` (regenerated), `internal/cli/orchestrator_run.go` (new), `internal/cli/orchestrator_launcher.go` (new), `internal/cli/orchestrator_version.go` (new: the binary-version check and the clean exit that hands the unit to the new binary), `internal/orchestrator/cache.go` (new: the session-start cache writer, D1243), `internal/orchestrator/cache_test.go` (new), `internal/cli/orchestrator_run_test.go` (new),
  `internal/cli/orchestrator_launcher_test.go` (new), `internal/cli/orchestrator_version_test.go` (new), `internal/cli/orchestrator_cmd.go` (edit: adds the `run` subcommand), `internal/cli/launch_budget.go`
  (a read-only export if one is needed; otherwise untouched).
- **Interfaces:** `fugaro orchestrator run` = the lease, then `Tick` every N seconds, with the SSE stream of the project's RTDB as a wake-up (resume
  gives a full `put`, F8); the `Launcher` implemented over the same pre-launch path `fugaro run` uses (claim plus `budget.Precheck`, F11, T2). **After
  each tick it writes the session-start cache (D1243): `$XDG_CACHE_HOME/fugaro/orchestrator/<id>.json`, placed through `localcfg.UserDir(..., DirCache)`
  the way the name check's cache is, **written atomically (a temp file in the same directory, then a rename, mode 0600)** and carrying the generated
  brief, the server time it was written and its own schema version; the brief is fenced and cleaned (G3), and the write is best effort, so a failure is
  logged and never fails the tick. That stamp is what O5's `--offline` print and O10's session-start print show, so staleness is visible rather than
  silent.** It
  refuses any gated converge or publish command (G8): the daemon reports "update due" and nothing else; **it never passes `Yes`** to any confirmation
  and the daemon package does not depend on the gated-command packages.
  **Start-up, before the first tick (the daemon converges its own state node — Q2's answer ran `update` past it, and T7's ruling of 2026-11-05 keeps
  this: `Migrate` at start-up is the daemon's, while the unit's own template is `update`'s re-render, O9):** the state is loaded through O3's store, whose `Load` applies O0's `Migrate`, so a state node left at an older
  `schema_version` is migrated **by the daemon's own start-up** and the next `Save` writes the raised version — not by `update`, which no longer
  touches anything under `orchestrator/`. **Each tick then checks the binary the unit names against the running process:** the daemon reads the version
  of **the path the unit rendered into it** (`fugaro orchestrator run --binary <stable path>`, which `install` writes; never `os.Executable()`, which on
  Linux is `readlink /proc/self/exe` — the resolved, versioned path `brew upgrade` deletes, so the read would fail after every upgrade and, a failed read
  being no reason to exit, the daemon would never restart) through a bounded `--version` call — no network, no model, a few milliseconds — and **when
  that version differs from the running one it exits cleanly (status 0, lease released), so launchd's `KeepAlive` or systemd's `Restart=always` starts
  the new binary from the same stable path.** The rule is **differs**, not "newer": a downgrade restarts the daemon too, and escalates nothing, because
  whoever can write that path already owns the login unit. That is what makes a `brew upgrade` reach a running daemon with no operator step and no unit
  re-render at all — the re-render is for a *template* change, and it is `fugaro update`'s own step (O9, T7); a read that fails, or an unparseable version, is logged and **never** a reason to exit (a broken package-manager link must not stop the
  daemon), and the check is **skipped only while a `Launch` is in progress**, never for a run merely in flight, so a busy queue still upgrades and a
  tick never abandons a start. A foreground `run` with no `--binary` runs the check off: nothing restarts it.
- **Schema/rules/config change:** none.
- **Tests:** `TestDaemonDoesNotDependOnGatedCommands` (an import and dependency test over `go list -deps`, not a string check), `TestDaemonNeverPassesYes`,
  `TestCacheIsWrittenAtomically` (a reader concurrent with the writer never sees a partial file, and an interrupted write leaves the previous cache in
  place), `TestCacheCarriesItsFreshnessStamp`, `TestCacheWriteFailureNeverFailsATick`,
  `TestCrashBetweenIntentAndLaunchMakesOneRun` (the real `internal/runstore` and `internal/gcpfake`: crash after the intent, again after `task.json` and before the start, and again after the start; recover each time, one run, never a stuck `running` item), `TestCrashAfterTaskJSONBeforeTheStartStillStartsOnce`, `TestRecoveryBeforeTaskJSONAfterAnEditAbandonsTheIntent` (recover before `task.json`: an edit since the intent abandons it, an unchanged spec recreates the task under the recorded run id), `TestRecoveryBeforeTaskJSONOfASpentRetryStartsOnce` (the crash is a retry's, so `Approved` is gone: the intent is still the item's spent one, and the task is recreated once under the recorded run id), `TestRunLauncherUsesTheLaunchClaim`, `TestRunLauncherRunsPrecheck`, `TestRunStopsWhenTheLeaseIsLost`,
  `TestRunReportsUpdateDueAndDoesNothingElse`, `TestMigrateRunsAtDaemonStart` (a state node at the previous `schema_version` is migrated by the
  daemon's own start-up and the next write carries the raised version), `TestDaemonRestartsWhenTheUnitBinaryDiffers` (the stub binary at **the path the
  unit rendered**, not `os.Executable()`, reports a different version — a newer one and a downgrade alike — so the daemon exits 0 with the lease released
  and nothing launched; an equal version keeps it running, an unreadable one is logged and does not exit, and an in-progress `Launch` skips the check).
- **Command:** `go test ./internal/orchestrator/ -run 'TestCache|TestMigrate' -count=1 && go test ./internal/cli/ -run 'TestDaemon|TestRunLauncher|TestRunStops|TestRunReports|TestMigrate|TestCrash|TestRecoveryBefore' -count=1` (the cache writer and its tests are `internal/orchestrator` files, and the crash and recovery tests are named `TestCrash*` and `TestRecoveryBefore*`, so a `-run` without them would pass over the whole money path)
- **Depends on:** O0 (`Migrate` at start-up), O2 (the node must exist), O5, O7. **Level 3.**
- **Commit:** `feat(cli): the orchestrator daemon loop over the fugaro run launch path (O8)`
- **Red step:** `TestRunLauncherRunsPrecheck` fails to build, then fails when the launcher skips `Precheck`; `TestDaemonRestartsWhenTheUnitBinaryDiffers`
  fails when the daemon keeps running after the binary at the unit's path has moved on, which is the upgrade hole T7 is about.
- **Reviewer:** security (the launch path).

### O9. The unit: `fugaro setup`'s step, `update`'s re-render and `fugaro orchestrator install`

- **Files (16):** `website/content/cli-reference.md` (regenerated), `internal/orchestrator/service/launchd.go` (new), `internal/orchestrator/service/systemd.go` (new),
  `internal/orchestrator/service/service.go` (new), `internal/orchestrator/service/service_test.go` (new), `internal/orchestrator/service/testdata/unit-a.golden`
  (new), `internal/cli/orchestrator_install.go` (new), `internal/cli/orchestrator_install_test.go` (new), `internal/cli/orchestrator_cmd.go` (edit: install,
  uninstall, status), **the setup step: `internal/cli/init_orchestrator_stage.go` (new), `internal/cli/init_orchestrator_stage_test.go` (new), and
  `internal/cli/init_stages.go` (edit: registers the two stages, one per door)**, **the update-side step (T7's ruling): `internal/cli/update_unit_stage.go`
  (new) with `internal/cli/update_unit_stage_test.go` (new)**, **and the drift report: `internal/cli/doctor.go` (edit: `doctor`
  reports a unit written from an older template) with `internal/cli/doctor_orchestrator_test.go` (new)** — so the person is told "update due" for the
  unit the one way the CLI already reports drift, and O10's session-start nudge can carry the same line. **`internal/cli/update.go` is not touched by this task**: `update` already runs `initStages` (`init_stages.go`'s list, which `converge` builds for both doors), so the update-side step is registered there like the checkout stage, and `update.go`'s own flags and stages are none of this task's business.
- **Interfaces:** `fugaro orchestrator install|uninstall|status`: writes a per-user unit that runs `fugaro orchestrator run`, restarts after a crash or
  reboot (`KeepAlive` on launchd, `Restart=always` on systemd), never touches a system path or needs root; macOS and Linux only (D1232), Windows
  answers "not supported" (`docs/windows-cli`). Content is rendered from a fixed template with the binary path quoted; nothing from state or policy
  goes into the unit. **The unit points at the stable binary path** (the package manager's stable link, e.g. Homebrew's `opt` path, never a versioned
  `Cellar` path that `brew upgrade` removes, which would crash-loop) and **names it twice: as the program to run and as `fugaro orchestrator run
  --binary <stable path>`**, so O8's version check reads the path the unit actually re-runs, not the process's own resolved executable — which on Linux
  is the versioned path the upgrade deletes. **`install` is idempotent and means "install, or re-render from
  the current template and restart"**: it writes the unit when there is none, re-renders it when there is one, then restarts the service; it
  **never migrates state** — that is the daemon's own start-up (O8, T7) — and `install` is refused under a coding agent's marker while no flag
  covers it (a unit runs code at login); **the residual is the same one G2 names — `env -u CLAUDECODE fugaro orchestrator install` — and it escalates
  nothing, because whoever can call that can write a plist into the login directory directly** (the marker is a mitigation, not a barrier).
  **Amended 2026-11-26: D3425 (`docs/ground-rules/reconciliation.md` §A) lifts the refusal — a coding agent's session runs
  `fugaro orchestrator install` like any other command, so the sentence above is the rule as it stood and not today's boundary. Amended
  2026-12-07: the command asks nothing at any terminal either (the no-prompt policy, D1540): it writes or re-renders the unit and prints one
  line naming the file and the uninstall that undoes it, and no `--ask` gate covers a typed word here.**
  **The owner's Q2 answer (2026-11-04 — a different answer from the one this PR first recorded, which is superseded):** the **first install belongs
  to `fugaro setup`**, as one of its listed steps. The setup step renders the plan line every stage
  renders — naming the unit it writes and where it is written — and calls the very same installer `fugaro orchestrator install` calls, so there is one
  implementation and no second renderer; it is registered for the `setup` door in `initStages` (`update` runs the same list and its door removes this
  step, the way it removes the project stage's creation path), it is **a real terminal only and refused under a coding agent's marker** (the unit is
  written by the person's own run, never by an agent), and in a **managed project it follows the no-prompt rule**: no extra confirmation, because the
  step is a line of a plan the person already reads before it is applied. **That closes T6** — nothing asks a question the no-prompt rule forbids.

  **T7's ruling (2026-11-05, not the recommendation; it amends Q2's "`update` never touches the unit"):** **`fugaro update` re-renders the daemon's
  unit, so the HARD RULE is literally true and no release ever asks for a second command.** The **update-side step** (`update_unit_stage.go`,
  registered for the `update` door in `initStages`, and by nothing else) does four things, and nothing more:
  **detect** an installed unit (the platform's own login-unit file under the person's home — `~/Library/LaunchAgents/<label>.plist` on macOS, and
  `localcfg.UserDir(..., DirConfig)` joined with `systemd/user/<name>.service` on Linux — the same path `install` writes; none installed means the
  step ends there, with a plan line saying so);
  **compare** the template it would render now with the file on disk, using `service.Render`, the same renderer `install` uses, so there is no second
  renderer and no stamp to drift;
  **re-render** the file when the two differ — the unit's text, the stable binary path and the `run --binary` argument alike — and leave a current unit
  byte-for-byte alone (a re-render that churns an identical file, or a reload with nothing to reload, would make the one command noisy on every run);
  and **reload** the login service (`launchctl` at the user's own login level on macOS, `systemctl --user` on Linux, the same interface
  `install` uses, faked in tests) so the running daemon picks the re-rendered unit up.
  **The program a re-render writes is one a release installed**: a unit runs its program at every login and restarts it whenever it stops, so the update
  door re-points an installed unit only at a versioned build outside the system's temporary directory, and an `update` run from a checkout's `go build` or
  from `go run`'s temporary binary writes nothing, prints **both paths** (the one the unit names and the one this run is) and names
  `fugaro orchestrator install` — the command that points a unit at another program deliberately. A re-render that keeps the program the unit already
  names still happens from any build, so a release that changes only the template still converges under one `fugaro update` (the HARD RULE), and the
  `setup` door keeps the re-point. **This narrowing is the implementation's and not an owner's**: it is recorded, with its date and its one-place
  reversal, in the reconciliation's T8 section (T7's re-render and T8's reading both say the re-render names the program the unit already named, and the
  code did not).
  **It is a write to the person's own home and their own service manager, never to a system path and never to the cloud**, and it is stated as such in
  the plan line: no root, no `sudo`, no network. **It never installs a unit**: a machine without one — a project that did not choose the daemon, or a
  person who skipped `setup` — gets no daemon from `update`, and that is a boundary of the ruling rather than an oversight. **That boundary is
  superseded by D2700 (2026-11-16)**: `fugaro update` installs the login unit on a machine that has none — the owner's answer of 2026-11-16, D2700 in
  `docs/orchestrator-graph-estimates/reconciliation.md` (F36; F48 keeps the fence) — so the boundary sentence above is T7's ruling as it stood and the
  step installs as well as re-renders. **It follows the same
  plan-and-confirm rules as every other `update` step**: a managed project's gate stays exactly as it is (no new prompt and no new exemption for this
  step), and at a terminal it asks for the step's own class — **`Typed`**, the strictest, because a unit is code that runs at login and `--yes` never
  covers one (the same class `install` takes) — with the agent-marker refusal G2 names applying here too, so an agent-driven `update` writes no unit
  and the drift stays visible through `doctor` and O10's nudge until the person runs the command themselves. **`fugaro orchestrator install` stays the
  explicit command** — the first install on a machine that skipped `setup`, and repair — and the re-render reuses its installer rather than a second
  copy of it, but **no release's `### For operators` ever needs it**. `Migrate` stays the daemon's own start-up (O8), so this step carries no state work.

  **The owner's answer of 2026-11-10 on the step's confirmation (reconciliation T8; NOT the recommendation — it supersedes T7's "a terminal asks for the
  step's own class, which is `Typed`" above).** The owner's complaint of **2026-11-10** is that `fugaro update` stays the whole upgrade **with no extra
  confirmation prompt**, and it decides open item (1) of T7's ruling: **the re-render step asks nothing at a terminal.** It prints its line of the plan —
  the file it re-renders and where it lives — and re-renders it, which is the standing Q2 gave the setup step's line (no extra confirmation, because the
  step is a line of a plan the person already reads before it is applied). Everything T7 fenced stays fenced and nothing is widened: `--yes` never covers
  the step, so an unattended run leaves it for the person and names `fugaro update`; a coding agent's session writes no unit; a run with nobody at it
  writes no unit; the managed gate stays exactly as it is; and `update` never installs one — until **D2700 (2026-11-16)** has it install the login unit
  on a machine that has none, which is recorded above and changes nothing this paragraph fences. The consequence is stated rather than hidden: **a release that
  changes only the unit's template asks the person nothing**, because no covered stage has anything to change and the run's single confirmation is asked
  lazily. `TestUpdateRerendersAnInstalledUnitWhenTheTemplateChanged` holds the behavior — `askedSomething` fails it if the step ever prints a question —
  and `TestDocsStatelessOrchestratorUnitRerenderAsksNothing` holds this paragraph. **The reversal is one place**: `internal/cli/update_unit_stage.go`'s
  `Apply`, plus this paragraph and that pin.
- **Schema/rules/config change:** none.
- **Tests:** `TestLaunchdPlistMatchesTheGolden`, `TestSystemdUnitMatchesTheGolden`, `TestInstallWritesOnlyUnderTheUserHome`, `TestWindowsIsRefusedNamed`,
  `TestUninstallRemovesWhatInstallWrote`, `TestInstallRefusedUnderAnAgentMarker`, `TestUnitPointsAtTheStableBinaryPath` (never a versioned
  `Cellar`-style path, and passed again as `run --binary`), `TestUnitPinsKeepAliveForACleanExit` (the goldens carry `KeepAlive=true` on launchd and
  `Restart=always` on systemd, not `SuccessfulExit`, because the daemon exits 0 on purpose when the binary differs and a unit that treats a clean exit
  as done would never hand over), `TestInstallRerendersAndRestartsAPreviousVersionUnit` (a unit written by the previous version is re-rendered from the new
  template and the service restarted, by one `fugaro orchestrator install` and by nothing else), `TestInstallIsIdempotent` (a second run re-renders
  what it wrote and restarts once), `TestSetupInstallsTheUnitAsAPlanStep` (a `setup` run's plan names the unit and its path, and the step calls the
  same installer), `TestSetupInstallsInAManagedProjectWithoutAPrompt` (a managed project's `setup` reaches the step with no confirmation of its own:
  the plan line is the only thing the person is shown), `TestSetupNeverInstallsUnderAnAgentMarker` (an agent session's `setup` runs to completion and
  writes no unit, the step skipped with the marker's own sentence), and `TestDoctorReportsAnOutOfDateUnitTemplate` (the file on disk differs from what
  the current template renders, so `doctor` reports the drift — never a command to run silently, and never a write). **T7's ruling adds the update-side
  half**, all in `update_unit_stage_test.go`: `TestUpdateRerendersAnInstalledUnitWhenTheTemplateChanged` (a machine whose unit was rendered from the
  previous template converges under **one `fugaro update`** — the file is re-rendered from the current template and the service reloaded — with no
  second command, which is the HARD RULE), `TestUpdateNeverInstallsAUnit` (**superseded by D2700 (2026-11-16)**: T7's boundary — no unit installed
  means `update` writes none — is no longer the rule; the test is `TestUpdateInstallsMissingUnit` now, where a machine with none gets one and a run with
  no terminal, a coding agent's session or `--dry-run` writes none and says so in one line, built by R2 of `docs/orchestrator-graph-estimates/implementation-plan.md`),
  `TestUpdateLeavesACurrentUnitAlone` (the rendered text equals the file: no write and no
  reload, so a repeated `update` is quiet), `TestUpdateRerendersAUnitThatNamesAnotherPathOfTheSameInstall` (the render carries the stable path, so a
  unit written under another prefix — a moved Homebrew installation — re-renders, and the plan line names both paths),
  `TestUpdateNeverRepointsAUnitAtABuildThatWillNotBeThereTomorrow` (the program a re-render writes is one a release installed: a unit naming
  `/opt/homebrew/opt/fugaro/bin/fugaro`, met by an `update` running from a `dev` build or from a build in the temporary directory, is left exactly as
  it is — no write, no reload, no question — and the plan line names both paths and `fugaro orchestrator install`),
  `TestUpdateUnitStepAsksNothingAndIsLeftForThePerson` (the step asks nothing at a terminal, and `--yes` still does not cover it:
  an agent-marker run writes no unit), `TestUpdateUnitStepTouchesNoSystemPath` (the write stays under the person's home and no `sudo` is asked for), and
  `TestUpdateUnitStepUsesTheInstallersRenderer` (the step calls `service.Render` and the installer's reload, so there is no second renderer). Tests
  render into `t.TempDir()` and never call
  `launchctl` or `systemctl` (an interface is faked).
- **Command:** `go test ./internal/orchestrator/service/ -count=1 && go test ./internal/cli/ -run 'TestLaunchd|TestSystemd|TestInstall|TestUninstall|TestWindows|TestSetup|TestUpdateRerenders|TestUpdateInstalls|TestUpdateNeverRepoints|TestUpdateLeaves|TestUpdateUnitStep|TestDoctorReportsAnOutOfDateUnitTemplate' -count=1`
- **Depends on:** O8. **Level 4.**
- **Commit:** `feat(cli): install the orchestrator unit from fugaro setup and re-render it from fugaro update (O9)`
- **Red step:** `TestInstallWritesOnlyUnderTheUserHome` fails to build, then fails when a path outside the home is accepted; **and, for T7's ruling,
  `TestUpdateRerendersAnInstalledUnitWhenTheTemplateChanged` fails while `update` leaves the previous template's unit in place — an installation at the
  previous template version must converge under `fugaro update` alone, which is the HARD RULE.**
- **OWNER-RUN, Check 301 (text written by O2):** on the owner's Mac: `fugaro orchestrator install`, close the terminal, reboot, confirm the daemon is running and exactly one
  instance holds the lease (start a second by hand and see it refuse); **then the upgrade half: a brew-style upgrade on a
  throwaway machine, with the daemon running, and the daemon must notice the new binary and exit so launchd starts it, with no command typed**; on a
  Linux machine the same with systemd. **Then T7's own half, which a fake cannot settle:** take that machine to a release that changes the unit's
  template, run **`fugaro update`** and nothing else, and confirm the unit file is re-rendered, the service reloaded, the daemon running under it, and
  that a second `fugaro update` writes nothing. No agent runs it.
- **Reviewer:** security — **`security-reviewer` (Opus), a mandatory independent review with at least one mutation check** (the owner's routing rule
  puts a guard and a write path here, and T7's ruling doubles it: code that runs at login, plus code `fugaro update` runs on the person's own machine).

### O10. The plugin skill and the shared session-start hook slot

- **Files (6):** `plugin/skills/orchestrator/SKILL.md` (new), `plugin/skills/orchestrator/reference/state.md` (new), `plugin/orchestrator_skill_test.go` (new),
  the session-start print (**`docs/plugin-user-scope` designs no hook: its nudge is a skill sentence running `doctor --offline`, F17**; this task writes the
  print as a skill sentence, and a real plugin hook only if the Claude Code plugin hook configuration is confirmed in the red step;
  the path `plugin/skills/hooks/session-start` is not where Claude Code plugin hooks live), `plugin/plugin_test.go` (edit: the new skill in the list), `plugin/readme_test.go` (edit).
- **Interfaces:** the skill teaches a session to read **`fugaro orchestrator state --brief --offline`** first (the daemon's cached brief), to record
  decisions and facts through `patch` as they happen and never to rely on chat history; it names only commands O5 has (the plugin tests check them).
  **D1243 was answered on 2026-11-04: the print reads O8's local cache and reaches no network, so D952's no-network rule holds at session start.** The
  print shows the short summary, any pending decision and **the cache's freshness stamp**, so a stale cache is visible rather than silent, **fenced and
  cleaned** (G3), ordered after the update nudge — **which carries O9's doctor line when the installed unit was rendered from an older template**, so
  an `update` that could not confirm the re-render (an agent-marker run, a run with no terminal) leaves a drift the person is told about rather than a
  silent one.
- **Schema/rules/config change:** the plugin skill list.
- **Tests:** `TestOrchestratorSkillNamesOnlyRealCommandsAndFlags`, `TestSessionStartPrintsOneScreen`, `TestSessionStartPrintFencesStoredText`, `TestHookNeverRunsAGatedCommand`,
  `TestSessionStartPrintMakesNoNetworkCall` (the print's command is the `--offline` one and a client that fails every call still prints the cache),
  `TestSessionStartPrintShowsTheFreshnessStamp`, `TestSkillSaysFirestoreIsNotTheStore`.
- **Command:** `go test ./plugin/ -count=1`
- **Depends on:** O5 and **O8** (D1243's answer makes the cache O8's writer, so this task moved from level 3 to **level 4**). **Level 4.** External: `docs/plugin-user-scope`'s nudge (a skill sentence, unbuilt); the fallback is the `CLAUDE.md` instruction (D1237's stated fallback).
- **Commit:** `feat(plugin): the orchestrator skill and the session-start state print (O10)`
- **Red step:** `TestOrchestratorSkillNamesOnlyRealCommandsAndFlags` fails when the skill names a flag the CLI lacks.
- **Reviewer:** security (plugin skills are security paths).

### O11. The cutover: the one-time import and the rollback note (D1235)

- **Files (7):** `website/content/cli-reference.md` (regenerated), `internal/cli/orchestrator_import.go` (new), `internal/cli/orchestrator_import_test.go` (new), `internal/cli/orchestrator_cmd.go` (edit: `import`),
  `docs/how-to/orchestrator-cutover.md` (new), `docs/releases/vX.Y.Z.md` (edit: the cutover line), `internal/cli/docs_orchestrator_cutover_test.go` (new).
- **Interfaces:** `fugaro orchestrator import -f dump.json` takes the one-time session dump (spec "Migration") through O0's validator and caps
  (**the first stored-prompt-injection surface**), as a `patch` from a person; the how-to states the **cutover at once** (D1235): the daemon replaces the
  owner's sweep, watcher and queue scripts the day it is started. **The how-to carries the manual rollback (T1, answered 2026-11-04, the
  recommendation):** the old scripts are not deleted by any step here and are **kept for 14 days**, and the rollback is the three steps the owner runs
  by hand — (1) stop the daemon (`fugaro orchestrator uninstall`), (2) re-arm the sweep, the Monitor watcher and the queue scripts, (3) confirm one
  launch through the scripts before removing anything. **No rollback command is built**, so those steps are the whole rollback and the how-to is where
  they live.
- **Schema/rules/config change:** none.
- **Tests:** `TestImportRunsTheSameValidatorAsPatch`, `TestImportRefusesAnOversizeDump`, `TestImportNeverMarksAnItemApproved` (a dump cannot approve work:
  a person approves), `TestDocsOrchestratorCutoverNamesTheManualRollback` (the how-to's three steps, the 14 days and the absence of a rollback command).
- **Command:** `go test ./internal/cli/ -run 'TestImport|Docs' -count=1`
- **Depends on:** O5, O8, O9. **Level 5.**
- **Commit:** `feat(cli): import the session dump and document the cutover and its rollback (O11)`
- **Red step:** `TestImportNeverMarksAnItemApproved` fails to build, then fails when a dump's `approved` is honoured.
- **OWNER-RUN, Check 302 (text written by O2):** the cutover itself, on the owner's own installation (never `belong`'s sandbox from an agent): start the daemon, confirm
  one finished run, one dependency-driven launch, one notification, with the spend caps and kill switch tested first. Because there is no shadow week
  (D1235), the owner runs this with the scripts still in place **but never launching at once**: the two share no launch key (the claim is per run id),
  so scripts and daemon both launching the same work would double-launch. The check starts with the scripts' launching stopped (their watching may
  stay). **The scripts then stay on disk for 14 days** (T1's answer), and the check's second half, run at any point inside those 14 days, is the
  **manual rollback**: stop the daemon with `fugaro orchestrator uninstall`, re-arm the sweep, the watcher and the queue scripts, and see one launch
  through them. **No rollback command is built**, so those steps are the whole rollback and the owner decides when the scripts are removed.
- **Reviewer:** security (an import into stored state).

### O12. The decision agent: brief, bounds, runner (slice 2)

- **Files (10):** `internal/orchestrator/decide/brief.go` (new), `internal/orchestrator/decide/runner.go` (new), `internal/orchestrator/decide/bounds.go` (new),
  `internal/orchestrator/decide/output.go` (new), `internal/orchestrator/decide/prompts/system.md` (new), `internal/orchestrator/decide/brief_test.go` (new),
  `internal/orchestrator/decide/runner_test.go` (new), `internal/orchestrator/decide/bounds_test.go` (new), `internal/orchestrator/decide/export_test.go` (new),
  `schemas/orchestrator-decision.schema.json` (new).
- **Interfaces:** a fresh `claude -p` per decision with a small brief (the CI failure excerpt and the item, never the whole state), `--max-turns`, a
  pinned `agent.max_output_tokens` (owner lesson 21), the model chosen by O1's class and O4's key, call counters (6 per hour, 40 per day) held in O0's `State.Counters` (derived with server time, `TestCountersSurviveARestart`; this task edits neither
  `state.go` nor the schema), the deny rules a coding agent's session has (G8), the output validated as an O0 patch from `DecisionAgent`, never a person-only op, and an
  empty or failed result counts toward O6's breaker (G10). The decision and its reasoning are written to the audit log (O3). Prompts, facts and event text
  are fenced as untrusted.
- **Schema/rules/config change:** the decision-output schema; the numbers (6, 40, 3) are config with the proposals as defaults (U4: not measured).
- **Tests:** `TestUntrustedTextIsFenced`, `TestDecisionAgentRunsWithTheAgentDenyRules`, `TestEmptyCycleCountsAsFailed`, `TestHourlyAndDailyCapsStopCalls`,
  `TestModelComesFromTheClassifierNotTheOutput`, `TestDecisionCannotSpawnAnUnapprovedItem`, `TestOutputTokenPinIsPassed`, `TestCountersSurviveARestart`.
- **Command:** `go test ./internal/orchestrator/decide/ -count=1`
- **Depends on:** O0, O1, O3, O4, O6. **Level 2.** Not started before the owner approves slice 2 by name, and **Q4 adds a gate under that go
  (answered 2026-11-04, the recommendation): slice 2 is approved only after slice 1 has run 14 days and Check 303 has measured the cycle cost —
  waived by the owner on 2026-11-14, so slice 2 is approved now, without the 14 days and without waiting for the check, whose number is still
  measured but gates nothing, the 14 days staying only as Q1's rollback window for the old scripts. The
  bounds D1228 proposes (6 calls per hour, 40 per day, a breaker at 3) stay proposals until Check 303's number confirms or replaces them.**
- **Commit:** `feat(orchestrator): the bounded decision agent (O12)`
- **Red step:** `TestDecisionAgentRunsWithTheAgentDenyRules` fails to build, then fails when the runner omits the deny rules.
- **OWNER-RUN, Check 303 (text written by O2):** with the owner's own Claude login: one real decision call, the count caps and the breaker proved, the cost of a cycle
  measured (this is what turns U4 from a target into a number). **It is also Q4's gate:** slice 2's approval waits for this number and for slice 1's 14 days, so
  the check is run before O12 is started, not after — **and the owner waived that gate on 2026-11-14: slice 2 is approved without it, the number is still
  measured and gates nothing, and what the check is now is an owner-run measurement rather than a gate O12 waits behind**.
- **Reviewer:** security (prompts and the agent environment).

### O13. The decision agent in the tick (slice 2)

- **Files (5):** `website/content/cli-reference.md` (regenerated: the new flag), `internal/orchestrator/tick.go` (edit), `internal/cli/orchestrator_run.go` (edit: the `--decide` flag, off by default), `internal/orchestrator/tick_decide_test.go`
  (new), `internal/cli/orchestrator_run_decide_test.go` (new).
- **Interfaces:** the tick wakes the decision agent only for the cases the spec's table names (retries exhausted, stuck past the timeout, an ambiguous
  review result); every other event stays code (spec "When to wake the LLM"). Off unless asked; the breaker pauses the daemon and raises a decision.
- **Schema/rules/config change:** none.
- **Tests:** `TestTickWakesTheAgentOnlyForJudgementCases`, `TestHeartbeatsNeverWakeTheAgent`, `TestBreakerPausesTheDaemon`, `TestDecideIsOffByDefault`.
- **Command:** `go test ./internal/orchestrator/ ./internal/cli/ -run 'Decide|WakesTheAgent|Heartbeats|BreakerPauses' -count=1`
- **Depends on:** O8, O12, O11 (both regenerate `cli-reference.md`, so they are chained), and **Q4's gate, which it shares with O12** (slice 1 run
  14 days, Check 303's cost measured) — **waived by the owner on 2026-11-14: slice 2 is approved without it, so the 14 days is only Q1's rollback
  window for the old scripts and Check 303's number is still measured but gates nothing**. **Level 6.**
- **Commit:** `feat(orchestrator): wake the decision agent for judgement cases only (O13)`
- **Red step:** `TestHeartbeatsNeverWakeTheAgent` fails to build, then fails when a heartbeat triggers a call.
- **Reviewer:** security.

### O14. The long-run triage rule and `fugaro runs watch` (BF2, slice 1)

- **Amended by `docs/outer-loop-escalation` (E0; D2032, D2036, D2041, D2042, D2043):** O14 is re-scoped to **read the ladder**. That plan's
  per-mode ladder table — its local keys `escalation.r2_after_hours`, `escalation.r2_after_attempts`, `escalation.r3_after_hours` and
  `escalation.critical_path_factor` — is the threshold, and the single local key `orchestrator.triage_after` this section names below, which
  **was never built** (docs only), is retired with it: every threshold sentence below is read through this note. The rule itself is unchanged —
  its three reads, its four outcomes, the fixed order they are tried in, its fail-closed reading, its audit id and its read-only print all
  stand — and the ladder calls it: that plan's rung 3 is this rule's `MergeAsIs` and its rung 4 this rule's `Restart`, its rungs 0 to 2 run before the rule is
  read, and every R0 rebased head gets a `review-only` run before a merge is eligible (D2043). **Nor does this task own the merge call:** that plan gives
  `Merge`, `MarkReady` and its own `Checks` to its task **E8**, whose `Merge` carries the expected head SHA, never an admin or bypass flag, refuses where the
  provider's API has no expected-head precondition (its **G14**) and spends the gated mint **E16** builds, and that plan's **G13** forbids rung 0 any direct
  merge. So every merge sentence below is read through this note too: O14 consumes that call under that plan's gate and adds no merge path of its own, and the
  three provider implementations below are read the same way — the CI read stays this task's where it lands first (that plan's E8 shrinks to `MarkReady`,
  `Merge` and its marker if it does).

- **Files (25):** `internal/orchestrator/triage.go` (new: the rule), `internal/orchestrator/triage_test.go` (new), `internal/orchestrator/export_triage_test.go`
  (new; O0 owns `export_test.go`), `internal/orchestrator/tick.go` (edit: one more step of the same tick), `internal/localcfg/localcfg.go` (edit: reads the
  `orchestrator.triage_after` key and refuses a value that is not under the run's budget), `internal/localcfg/triage_test.go` (new), and the six files the key itself
  lives in and is pinned by, without which the local-only claim is not established: `internal/policy/merge.go` (edit: `Orchestrator.TriageAfter`, `KeyOrchestratorTriageAfter`,
  `WithDefaults`, `SetsNothing` and the shape rule in `ValidOrchestrator`), `internal/policy/orchestrator_merge_test.go` (edit: the key's own validation),
  `internal/settings/registry.go` (edit: the row, built with `locLocal` so `Layers` is `[local]` alone — no `shared` stand-in, no project layer) and
  `schemas/settings.schema.json` (edit: the key's `$defs.keyDefaults` entry, which `TestSettingsSchema` pins to `settings.Rows()` and which fails the build without
  it), `internal/projectpolicy/policy.go` (edit: `checkOrchestratorMembers` refuses `triage_after` **by name** — `orchestratorMembers` is derived from
  `policy.Orchestrator`'s own tags, so the field would otherwise be accepted in a published policy) and `internal/projectpolicy/orchestrator_test.go` (edit: that
  refusal), `internal/gitprov/gitprov.go` (edit: the **CI read** D1244/D1245 need, which no other code in the tree makes — **`Merge` is that plan's E8's, not
  this task's, per the note above**), `internal/gitprov/github/github.go` and `github_test.go`,
  `internal/gitprov/bitbucket/bitbucket.go` and `bitbucket_test.go`, `internal/gitprov/fake/fake.go` and `fake_test.go` (edits: the three
  implementations of the CI read, and of `Merge` and `MarkReady` where that plan's E8 has not landed them first), `internal/cli/orchestrator_triage.go` (new: the `Merger`, `CIChecker` and `Canceller` seams), `internal/cli/orchestrator_triage_test.go`
  (new), `internal/cli/runs.go` (edit: registers `watch`), `internal/cli/runs_watch.go` (new: the read-only command), `internal/cli/runs_watch_test.go`
  (new), `website/content/cli-reference.md` (regenerated by `go run ./ee/clidoc`).
- **Interfaces:** `Triage(in TriageInput) TriageOutcome`, where `TriageInput` is the run's `runstore.Record`, the pull request's state (draft or ready,
  CI green, red or pending), the findings read from BF1's finalize artifact, the threshold and `Now`; `TriageOutcome` is one of `MergeAsIs`, `Restart`,
  `Escalate` or `RecommendOnly`, with its reasons and whether it is **taken without a person**: `MergeAsIs` (lands work) and `Restart` (cancels the run) are,
  `Escalate` cancels and asks, and `RecommendOnly` **acts on nothing** — it merges nothing, cancels nothing and restarts nothing, and its print names the
  input it could not read. **The four are tried in one fixed order and the first that matches wins — `Escalate`, then `RecommendOnly`, then `MergeAsIs`, then
  `Restart`** — so the two overlaps that would otherwise be decided by accident are decided by rule: a run whose head is pushed, green and routine but which
  stopped moving is **merged**, not restarted, because `Restart`'s no-progress signal is read only while the run is still in flight and a finished run has no
  progress left to make; and a run that would otherwise be **restarted** — no commits, no movement, a finding looping — is only **recommended on** while any
  input is unreadable, because `Restart` cancels and an input nobody read is not evidence that the run is bad (`Escalate` stays first: it acts on a finding the
  triage **did** read). The rule is pure code — no agent
  package and no model call — and it makes **one provider read the tick did not make before**: the pull request's CI state, through
  `gitprov.Provider.CI(ctx, number) (CIState, error)` (`CIGreen`, `CIRed`, `CIPending`, `CIUnknown`), which is why that read is in this task's file list
  (nothing in the tree reads a pull request's checks today: `gitprov.PRInfo` carries no checks field, and neither `fugaro watch` nor `runs ls` reads
  one). **`MergeAsIs` also requires the run to be over and its pull request ready**: the record's status is **terminal** (anything but `running`) and
  `gitprov.PRInfo.Draft` is false, so a run still in flight — whose pull request the runner opens as a draft — and a draft pull request, which is what a
  failed or a cancelled run leaves behind, are never merged, however green the CI. A finding's security path is O1's `Classify` over the finding's own file, never a word in the finding — and **`MergeAsIs` also requires
  `sensitivity.Classify(record.ChangedFiles.Paths) == sensitivity.Routine` over the whole diff**, with the set complete (`Truncated` false, non-nil), so one
  path outside the routine allowlist (a workflow under `.github/`, `internal/creds`, `CLAUDE.md`, a prompt, Terraform, a tree nobody classified) is no
  merge however green the CI is: the run can write the CI configuration that judges it. A severity the triage does not know, an
  absent or unreadable findings file (or one it cannot attribute to the runner's finalize), an unreadable record, a truncated path set, and a CI read that
  fails or answers neither green nor red nor pending (`CIUnknown`) all read as **unreadable inputs**, which is `RecommendOnly`, tried before `MergeAsIs` and
  `Restart` — never a cancel, so a triage that cannot see does not kill the run it cannot judge (D1245, D1247). A finding **read as** critical, or a high one in a security path, is
  `Escalate`. The tick (O7) triages every run past the threshold and acts through three seams it carries, implemented in
  `internal/cli/orchestrator_triage.go`: a `CIChecker` over `gitprov.Provider.CI`, a `Merger` over `gitprov.Provider.Merge` (**that plan's E8 adds the call**, per the note above; the fake, GitHub and
  Bitbucket), and a `Canceller` over the `fugaro cancel` path (the marker plus the backend's `Cancel`, so the runner finalizes a draft PR). A `Restart` files the smaller scopes as work items
  **waiting for an approval** (never approved by the daemon, D1226); an `Escalate` raises a `waiting_on: person` decision (O0); a `RecommendOnly` raises
  nothing and files nothing. Every outcome is appended
  to O3's audit under `<run>:triage`, so a repeated tick appends nothing. `fugaro runs watch` prints the outcome, the reasons and the threshold for each
  run in the window using the same function, writes nothing, merges nothing and has **no flag that acts**.
- **Schema/rules/config change:** the **local** key `orchestrator.triage_after` (default `2h`), local-only — and the files above are what makes that true, so
  none of it is left to a reader: the field goes on `policy.Orchestrator` (the `orchestrator:` block's one struct, decoded strictly in both layers, so an
  unlisted member there is refused), the project path refuses it **by name** in `checkOrchestratorMembers` (its member list is derived from the struct's tags, so
  without the refusal a published policy could set the person's own threshold), its registry row is `locLocal` — `Layers: [local]` alone, no `shared`
  stand-in — and `schemas/settings.schema.json` carries its `$defs.keyDefaults` entry, which the schema's own comment allows as **a member added within the
  version** (a key is deliberately not an enum there), so **no format version bumps and nothing is retyped**: the settings schema gains one key, and the run
  record, task and CLI wire shapes are untouched. `gitprov.Provider` gains the CI
  read — **not `Merge`, which is that plan's E8's**, per the note above (Go interface additions; no run record, task or CLI wire shape changes — a provider's CI answer is a run-time read, never stored). The run
  record gains **nothing**: BF1's 80%-of-budget outcome is not this task's, the findings file is the runner's own (`internal/runner/findings.go`), and the
  triage reads it from **the run's own storage — the runner's finalize artifact** — never from a path in the checkout the run itself can write.
- **Tests:** `TestTriageNeverCallsAModel` (the package's imports carry no agent package), `TestTriageMergesOnlyWithGreenCIAndANonCriticalFindingSet`,
  `TestTriageFailsClosedWithoutAFindingsFile`, `TestTriageReadsTheArtifactTheRunnerWrites` (the daemon's own reader over the bytes `internal/runner`
  writes at finalize, `TestWriteFindingsPinsTheArtifact`'s counterpart), `TestTriageFailsClosedOnAnUnknownSeverity`, `TestTriageUsesThePathClassifierForSecurity` (one high
  finding, two paths: merge for the non-security one, escalate for the security one), `TestTriageEscalatesOnACriticalFinding`, `TestTriageRestartsOnNoCommits`,
  `TestTriageRestartsOnNoProgress`, `TestTriageRestartsOnALoopingFinding`, `TestTriageIgnoresARunUnderTheThreshold`,
  `TestTriageThresholdMustBeUnderTheRunBudget`, `TestTriageIsWrittenToTheAuditLog`, `TestTriageAppendsOnceAcrossTicks`,
  `TestTriageReadsCIThroughTheProvider` (the CI answer is the provider's and the rule never invents one), `TestTriageFailsClosedWithoutACIAnswer`
  (the read errors), `TestTriageNeverMergesWhileCIIsPending`, `TestTriageRecommendsOnlyWhenAnInputCannotBeRead` (each unreadable input, one at a time,
  produces `RecommendOnly` and no action), `TestTriageNeverCancelsOnAnUnreadableFindingsFile` (an absent findings file — a run that finalized before the runner wrote one, or whose write did not land — on a run whose record alone
  would be a restart: the fail-closed outcome is tried before the two that act, so an unreadable input is never a cancel), `TestTriageBlocksTheMergeOnASensitiveChangedPath` (a `.github/workflows/` or `internal/creds` diff with a clean findings file and green CI is never merged),
  `TestTriageNeverMergesATruncatedPathSet` (200 paths and `Truncated: true`), `TestTriageReadsTheFindingsFileFromTheRunsArtifactNotTheCheckout` (a findings
  file inside the checkout is not evidence), `TestTriageRefusesAnUnknownSeverityWithoutCancelling`, `TestTriageNeverMergesAnInFlightRun` (the record's status is
  `running`: no merge, however green the CI), `TestTriageNeverMergesADraftPullRequest` (`PRInfo.Draft` true), `TestTriagePrefersEscalateOverEveryOtherOutcome`
  (a critical finding on a run that also has green CI, a routine diff and a pushed head), `TestTriageMergesAFinishedStalledRunRatherThanRestartingIt` (the
  overlap: a finished run whose stage, head and pushed head stopped moving, green CI, a routine diff, no critical finding — merged, not restarted); gitprov: `TestGitHubCIStateFromChecks`, `TestBitbucketCIStateFromPipeline`,
  `TestFakeCIStateIsSettable`; CLI: `TestTriageCancelsThroughTheCancelPath`, `TestTriageMergesThroughTheProvider`,
  `TestTriageRestartFilesSmallerItemsWaitingForApproval`,
  `TestRunsWatchPrintsTheTriageWithoutWriting` (every write fails and the print still stands), `TestRunsWatchPrintsTheSameOutcomeAsTheDaemon`,
  `TestRunsWatchHasNoFlagThatActs`, `TestRunsWatchIsRegisteredOnce`; localcfg: `TestTriageAfterDefaultsToTwoHours`, `TestTriageAfterIsLocalOnly`,
  `TestTriageAfterRefusesAValueAtOrAboveTheRunBudget`; policy: `TestTriageAfterIsRefusedInAnotherCase`, `TestTriageAfterHasNoProjectDefault`; projectpolicy:
  `TestProjectPolicyRefusesTheLocalOnlyTriageKey` (a published `orchestrator: {triage_after: …}` is refused by name, not accepted and ignored); schemas:
  `TestSettingsSchema` (existing, and it fails until `$defs.keyDefaults` carries the new row).
- **Command:** `go test ./internal/orchestrator/ ./internal/cli/ ./internal/localcfg/ ./internal/policy/ ./internal/projectpolicy/ ./schemas/ ./internal/gitprov/... -run 'Triage|RunsWatch|Merge|SettingsSchema|Orchestrator' -count=1`
- **Depends on:** O0, O1, O3, O7, O8 — whose deepest is level 3 — **and O9, O11 and O13, which write the same generated
  `website/content/cli-reference.md`, which is what puts it at level 7**: the rule itself waits on none of them. **Externally: BF1**, the runner change
  that writes the file this rule's third input comes from, **landed 2026-11-25** (`internal/runner/findings.go`, the run's open findings beside its
  record), so the third read is a read of a file this repository writes (reconciliation U10) rather than the `findings_absent` every long run used to be. **Level 7.**
- **Commit:** `feat(orchestrator): triage a long run, and print it read-only (O14)`
- **Red step:** `TestTriageMergesOnlyWithGreenCIAndANonCriticalFindingSet` fails to build, then fails when a run with a critical finding is merged;
  `TestTriageFailsClosedWithoutAFindingsFile` fails when an absent file is read as an empty (therefore non-critical) finding set;
  `TestTriageBlocksTheMergeOnASensitiveChangedPath` fails when a `.github/workflows/ci.yml` diff with a clean findings file is merged, which is the
  hole a findings-only path check leaves open; `TestTriageNeverMergesAnInFlightRun` fails when a `running` record with green CI is merged, and
  `TestTriageMergesAFinishedStalledRunRatherThanRestartingIt` fails when that finished, stalled, green run is restarted instead — the overlap the fixed
  order decides; `TestProjectPolicyRefusesTheLocalOnlyTriageKey` fails to build until the project path refuses the key by name.
- **Owner-run:** none claimed — **Checks 306-309 stay reserved**. The merge and cancel paths are exercised against the fake provider and the fake
  backend, and the first real automatic merge happens on the owner's own installation, which is where a Check would go if the owner wants one.
- **Reviewer:** security (code that merges to the default branch without a person, and the fence that keeps it to non-critical findings).

### O16. The MCP state group and its scopes (slice 3): split into O16a and O16b on 2026-11-10

**Why two.** O16 waited for M7's registry and for the two MCP amendments T3 and T4 (reconciliation section 6). On 2026-11-10 the registry is on
`main` (`ee/coordinator/mcpauth/tools.go:74-96`, the catalogue; `Register` refuses a name it does not map and `Call`, `tools.go:303`, checks
the scope before a handler runs), the review T4 waited on merged as `docs/mcp-server/reconciliation.md` §4a, and this pull request writes
T3 and T4 into `docs/mcp-server/spec.md` §5, §8 and §11 (reconciliation section 8, F24). What is **not** there is a way for the front door to
reach the `orchestrator/` node: its account holds no database grant (`deploy/terraform/gcp/modules/installation/coordinator.tf:315-337`,
F27), and **M8's own read tools are built and served by no binary** (`docs/mcp-server/README.md`, the status line). So the task splits
where the MCP folder's own tasks split: **O16a** builds the scopes, the catalogue rows and the read handlers over an interface, registered
by a function nothing calls yet — the way M8's `RegisterReadTools` (`ee/coordinator/mcpauth/tool_status.go:112`) is — and **O16b** serves
them, which waits on the MCP wiring (its decision, D2020, was answered (a) on 2026-11-10). `apply_patch` is catalogued and **not served** by
either half (D2021, answered (a) on 2026-11-10).

#### O16a. The state scopes, the catalogue rows and the read handlers, dormant (`ee/`; approved 2026-11-10, launchable after #1994)

- **Files (7):** `ee/coordinator/mcpauth/limits.go` (edit: the two scopes, the vocabulary, the refusal's message, a `DefaultScopes` list),
  `ee/coordinator/mcpauth/limits_test.go` (edit: the vocabulary pin at `:414` names four scopes), `ee/coordinator/mcpauth/authorize.go`
  (edit: `requestedScopes`' no-scope answer, `:504-507`), `ee/coordinator/mcpauth/authorize_test.go` (edit), `ee/coordinator/mcpauth/tools.go`
  (edit: three catalogue rows), `ee/coordinator/mcpauth/tool_state.go` (new), `ee/coordinator/mcpauth/tool_state_test.go` (new). Every new
  file carries the two-line `ee/` notice (`.claude/rules/ee.md`).
- **Interfaces:** `ScopeStateRead = "state:read"`, `ScopeStateWrite = "state:write"`; `ScopeVocabulary` becomes `tasks:read, tasks:write,
  state:read, state:write` (D1227's answer, which amends D927: `docs/mcp-server/reconciliation.md` §4a); **`DefaultScopes = tasks:read,
  tasks:write`**, which is what `requestedScopes` answers for an authorization that names no scope, so a default sign-in never holds a state
  scope (R1: D1227's own reason, "a `tasks:write` token must not silently become a state editor", read one step further). Catalogue rows:
  `get_state` and `get_events` map to `state:read`, `apply_patch` to `state:write`. `type StateReach interface{ Load(ctx, id string)
  (orchestrator.State, error); Events(ctx, id string, since time.Duration) ([]orchestrator.Entry, error) }` — **no write method**, so the
  state group as built can neither write the node nor reach a launch (T2, D2021). `func RegisterStateTools(reg *Registry, reach StateReach)
  error` registers `get_state` and `get_events` and **never** `apply_patch`. `get_state` takes `{"id": string}` (required; checked with
  `orchestrator.PathState`, `internal/orchestrator/store.go:278`, before any read) and answers **the same fields, with the same meanings, as
  `fugaro orchestrator state --json`** (`internal/cli/orchestrator_state.go:61-72`: `version` 1, `kind` `"state"`, `id`, `source` `"node"`,
  `rev`, `schema_version`, `brief`), where `brief` is `orchestrator.Summarize` (`internal/orchestrator/summary.go:49`, fenced and capped, G3);
  `get_events` takes `{"id": string, "since": duration}` and answers `fugaro orchestrator events --json`'s fields
  (`orchestrator_state.go:233-239`), each entry's `text` cleaned on the way out (`internal/safetext`), the order the server stamp's
  (D1230), and no cursor (D1229). The caller's identity is read for the audit line only: every admitted role reads every orchestrator id of the
  project (the spec's read-all), and nothing here is a write.
- **Schema/rules/config change:** the scope vocabulary is a **wire contract** (a token record in the store carries its scopes, and the
  metadata document's `scopes_supported` lists them, `metadata.go:107`), changed **additively**: no stored record changes shape and no name
  changes meaning. No rules, no Terraform, no policy.
- **Tests:** `TestScopeVocabularyNamesTheStateScopes` (with the pin at `limits_test.go:414` moved to four names),
  `TestAnAuthorizationWithNoScopeGetsOnlyTheTaskScopes` (R1), `TestATaskScopeTokenCannotReachTheStateTools` (D1227),
  `TestAStateScopeTokenCannotReachTheTaskTools`, `TestATokenMintedBeforeTheStateScopesStillServes` (**the HARD RULE's converge test**: a
  token record holding `tasks:read tasks:write` as the store holds it today is served unchanged and gains no state scope),
  `TestApplyPatchIsCataloguedAndNotServed` (its scope is decided, `tools/list` does not name it, a call is `ErrNoSuchTool`),
  `TestStateReachHasNoWriteMethod` (reflective), `TestGetStateAnswersTheFencedBrief`, `TestGetEventsCleansStoredText` (G3),
  `TestStateToolsRefuseAnIDTheDatabaseWouldRefuse`, `TestStateToolsFailClosedOnAnUnreadableNode` (a reach error is the tool's refusal, never a
  partial answer), `TestStateToolAnswersMatchTheOrchestratorOutputSchema` (both answers validate against
  `schemas/orchestrator-output.schema.json`, so the two surfaces cannot drift); the existing `scopes_test.go` catalogue test and
  `metadata_test.go:93` stay green unchanged.
- **Command:** `go test ./ee/coordinator/mcpauth/ -run 'Scope|State|ApplyPatch|Authoriz|Catalogue|Metadata|Vocabulary' -count=1 && go test ./internal/eeboundary/ -count=1`
- **Depends on:** O0, O3 and O5 (merged: the state, the store's paths and the output schema), M7 (merged), and **this docs pull request**
  (the amendment it implements). **Serializes after the open #1994** (roles-scopes RS3, which edits `ee/coordinator/mcpauth/authorize.go` and
  `identity.go`): the later of the two rebases; no other open pull request touches `ee/coordinator/mcpauth/` on 2026-11-10. **Level 2.**
- **Commit:** `feat(mcpauth): the orchestrator state scopes and the state group's read tools, dormant (O16a)`
- **Red step:** `TestScopeVocabularyNamesTheStateScopes` fails to build (`ScopeStateRead` undefined); then
  `TestAnAuthorizationWithNoScopeGetsOnlyTheTaskScopes` fails once the vocabulary grows and `requestedScopes` still answers the whole of it —
  the silent widening R1 exists to stop.
- **`fugaro update` and runs in flight:** nothing to migrate — the store's records keep their shape, and the front door is **off on every
  installation** (D934: no released `fugaro update` writes its flag), so there is no deployed door to converge; the converge test above is
  the proof that a record minted before this change is served after it. The release note adds no operator line. **Rollout residual, stated:**
  while two revisions of a turned-on front door serve, the older refuses a token carrying a state scope **whole** (`scopes.go:38-48`) — a
  refusal, never a wrong answer; no run reads a scope.
- **Owner-run:** none (nothing is served; Check 305 is O16b's).
- **Reviewer:** **security, level 3 in the run** (`--review-levels`): an authorization server's scope vocabulary and default.

#### O16b. The state group served: the front door's reach into the node (`ee/` + Terraform; approved 2026-11-10; WAITS on the wiring)

- **Waits on, and the trigger for each:** (1) **D2020** answered — **done 2026-11-10, (a), a read-only role** (how the front door reads the node);
  (2) **an MCP-folder task that serves M8's read tools from a binary** — **the owner assigned it on 2026-11-11 and it is built: the MCP
  plan's M12**, whose `ee/coordinator/cli/coordinator_serve.go` registers M8's four read tools on the
  front door's own registry; O16b registers `RegisterStateTools` beside `RegisterReadTools` in that
  file; (3) O16a merged.
  `apply_patch` stays out: **D2021** was answered (a) on 2026-11-10, so O16b serves the two read tools only.
- **What can be named now (D2020 (a), the answer):** `ee/coordinator/mcpauth/state_reach.go` (new: `StateReach` over `internal/rtdb`, read-only,
  as the front door's own account) and its test; a custom role holding **`firebasedatabase.instances.get` and nothing else**, bound to the
  `mcp_server` account under the same `var.mcp_server` switch, in a file of `deploy/terraform/gcp/modules/installation/` beside
  `mcpauth_store.tf` (never `coordinator.tf`, whose comment pins that it names the account exactly twice, `coordinator.tf:331-337`);
  a `grantRules` row in `internal/infra/tf/cover.go` added on purpose (`.claude/rules/terraform.md`); the golden plans regenerated by
  `scripts/gen-golden-plans.sh`; the events read that `fugaro orchestrator events` does inline (`internal/cli/orchestrator_state.go:255-275`)
  moved into `internal/orchestrator` so the CLI and the front door read the log one way (CLAUDE.md, "search before you write a helper");
  `docs/gcp-live-checklist.md` (Check 305's text); `docs/releases/vX.Y.Z.md` (`### For operators`: "run `fugaro update`", and that the managed
  plan gate refuses an IAM loosening, so the step asks its own typed confirmation at the operator's terminal, the precedent
  `docs/workspaces/implementation-plan.md` W7 states).
- **Tests named now:** `TestFrontDoorStateRoleHoldsNoDatabaseWrite` (the role holds `instances.get` and not `instances.update`; a later
  change that added the write fails here first), `TestStateReachReadsAsTheFrontDoorsOwnAccount`, `TestCoverAdmitsTheStateReadGrantOnPurpose`,
  `TestUpdateGrantsTheStateReadFromThePreviousRelease` (**the HARD RULE's converge test**: an installation with the front door on at the
  release before converges in one `fugaro update`, a second writes nothing), `TestEventsAreReadOneWayByTheCLIAndTheFrontDoor`.
- **Runs in flight:** the binding is on the front door's account, which no run holds; a run in flight reads and writes exactly what it did.
- **Serializes after** the open #2207 (`fugaro orchestrator ls`, which edits `internal/cli/orchestrator_state.go`).
- **Amended 2026-11-11 (two owner rulings, recorded by the coordinator's roadmap work).** (1) The wiring
  task this half waits on is now written: **M12** of `docs/mcp-server/implementation-plan.md` (the
  coordinator plan's D2119), and O16b registers `RegisterStateTools` in the file M12 names. (2) **No
  conflict with the coordinator's roadmap writes**: the owner considered a database write role on the
  same `mcp_server` account (the coordinator plan's D2118 (B)) and declined it; the roadmap is written
  by a non-public job running as the coordinator's account, so the get-only role above and
  `TestFrontDoorStateRoleHoldsNoDatabaseWrite` stand as written.
- **OWNER-RUN, Check 305** (O16b writes its text into the register's reserved section): with the front door on, a real MCP client holding
  `state:read` reads `get_state` and `get_events` for the installation's orchestrator; a token holding only `tasks:*` is refused both; the
  front door's role in the real project holds no database write; `apply_patch` is absent from `tools/list`. Never against `belong`.
- **Commit (when written):** `feat(mcpauth): serve the orchestrator state group over a read-only grant (O16b)`. **Reviewer:** security,
  level 3 (IAM, a public endpoint's reach). **Level:** gated.

### O17. `ee/`: a project-owned agent and handoff (slice 3)

- **Files (6):** `ee/orchestrator/handoff.go` (new), `ee/orchestrator/handoff_test.go` (new), `ee/orchestrator/doc.go` (new), `ee/register/orchestrator.go` (new),
  `ee/register/orchestrator_test.go` (new), `internal/orchestrator/hooks.go` (new: the core's extension point the registration fills, with no `ee/` import).
- **Interfaces:** handoff of an agent between developers by an owner or admin; an agent owned by the project rather than a person; registered the way
  the coordinator's CLI is. Every file carries the two-line licence notice.
- **Tests:** `TestHandoffNeedsOwnerOrAdmin`, `TestCoreBuildsWithoutEE` (the eeboundary guard is run), `TestAgentOwnedByTheProjectHasNoPersonIdentity`.
- **Command:** `go test ./ee/... ./internal/eeboundary/ -count=1`
- **Depends on:** O0, O3, O4. **Level 2.** **Commit:** `feat(ee): hand an orchestrator agent to another developer (O17)`. **Red step:** `TestHandoffNeedsOwnerOrAdmin`.
  **Reviewer:** security. **OWNER-RUN, Check 304 (text written by O2):** the handoff on a real installation, two people.

### O18. `ee/`: batch approval (slice 3)

- **Files (4):** `ee/orchestrator/batch.go` (new), `ee/orchestrator/batch_test.go` (new), `ee/register/orchestrator.go` (edit: registers it),
  `ee/register/orchestrator_test.go` (edit).
- **Interfaces:** the project setting for how many work items one approval covers (the default is O4's 10, never the spec's 50 without a person raising it).
- **Tests:** `TestBatchDefaultIsTenAndOnlyAPersonRaisesIt`, `TestBatchNeverWidensTheProjectCap`.
- **Command:** `go test ./ee/... ./internal/eeboundary/ -count=1`
- **Depends on:** O17. **Level 3.** **Commit:** `feat(ee): batch approval for orchestrator work items (O18)`. **Red step:** `TestBatchDefaultIsTenAndOnlyAPersonRaisesIt`.
  **Reviewer:** security.

### O19. `ee/`: a workspace's refusal pauses the queue (slice 3; approved 2026-11-10; BLOCKED 2026-11-13 on a W-side record change — U12 resolved NO; **the W-side change landed 2026-11-15 as `halt.workspace_refusal`, and O19 itself is still its own task**)

**What "workspace caps" can mean, read against `main` on 2026-11-10** (reconciliation section 8, F29). D1222 put "workspace caps" in `ee/`
and said nothing more. The workspaces work is now mostly on `main`: W0-W6 and W8 are merged and **W7 — the cap's meter, its alarm and the
member's binding — was then the open draft #2275**, with W9 (the docs) after it; both have since merged (W7 as `d3b7613f` on 2026-11-11, W9 as
#2421), and **W7's own merge is what the reading below measured: it left the refusal unmarked, so O19 is blocked and not launchable.**
Its money fence is metered at the workspace's credentials service
(W7) and its stop is `budget.PathKillGlobal` **in the workspace's own database** (`internal/cli/budget_kill_workspace.go:7-12`), whose rules
are closed to every reader (`internal/budget/rules/workspace.json.tmpl`); the headroom reaches a member's **job service account** only (W7's
interface). The daemon runs on the **person's** credential and reads its own project's kill switch (`internal/cli/orchestrator_run.go:351-378`).
So **no read path from the daemon to the workspace's stop or room exists or is planned**, and a run the daemon starts into a stopped workspace is
a started run whose refusal counts as an attempt (G4) — it spends its approval's allowance, and the breaker pauses the daemon only after three
such cycles (`internal/orchestrator/breaker.go`, `BreakerThreshold`). **D2022** put the choice to the owner, who answered **the recommendation
(a)** on 2026-11-10; **this task is written for it**.

- **Files (22):** `internal/orchestrator/hooks.go` (edit: a `WorkspaceFuncs` seam, `Refused func(RunReport) bool`, set once by
  `ee/register`; **the core default answers false**, so an untagged build behaves exactly as today), `internal/orchestrator/hooks_test.go`
  (edit), `internal/orchestrator/runview.go` (edit: `RunReport` carries the refusal's source as the run record states it — **the field's name
  and spelling were W7's to set, and #2275 merged without writing one — it is `halt.workspace_refusal` as of 2026-11-15, below**), `internal/cli/orchestrator_run.go` (edit: the reader fills that field from the run
  record) with `internal/cli/orchestrator_run_test.go` (edit), `internal/orchestrator/breaker.go` (edit: a trip at once, which raises the
  breaker's **own** question with the workspace's reason, so the pause is the one `Plan` already refuses over through `BreakerOpen`,
  `breaker.go:170`, and no new pause mechanism exists — but the question is **not** the streak's, and it is not the same decision: it carries
  an id of its own, `breaker-tripped-workspace-<stamp>`, because it lifts itself after `WorkspacePauseWindow` while the streak's waits for a
  person however long that takes, and the questions that have lapsed go out with the next one raised, so the document stays under its caps
  (the reading of 2026-11-16 below)), `internal/orchestrator/breaker_test.go` (edit), `internal/orchestrator/tick.go` (edit: the fold asks
  the seam about a refused run and puts the question in the same patch as the outcome it folds, so the two land together or not at all),
  `internal/orchestrator/tick_workspace_test.go` (new: the refusal's own tests, beside `tick_test.go`'s), `ee/orchestrator/workspace.go` (new),
  `ee/orchestrator/workspace_test.go` (new), `ee/register/orchestrator.go` (edit: installs the seam), `ee/register/orchestrator_test.go` (edit),
  and the files the bound added past those 13: `internal/orchestrator/launch.go` and `internal/orchestrator/escalate_launch.go` with their
  tests (`LadderLaunch` and the launch gate read the window-aware `BreakerOpen`), `internal/orchestrator/export_test.go`,
  `internal/orchestrator/tick_decide_test.go`, `internal/orchestrator/ladder_test.go`, `internal/gateway/workspace_refusal.go` (edit:
  `ValidWorkspaceRefusalHalt`, the one halt shape the rule corroborates), `internal/eeboundary/seam_test.go` (edit: the seam setter in
  `seamSetterNames`), and `docs/stateless-orchestrator/reconciliation.md` (edit: U12's follow-up, the ruling recorded where the unit that
  asked for it lives).
- **Interfaces:** `orchestrator.SetWorkspace(WorkspaceFuncs) error` on the pattern of `SetHandoff` and `SetBatch` (`hooks.go:108`, `:187`:
  refuses a second call and a nil function); `ee/orchestrator.WorkspaceRefused(RunReport) bool` answers true only for a run whose record
  says the workspace's credentials service refused it (its stop or its cap) **and** whose halt is the one shape that path writes
  (`gateway.ValidWorkspaceRefusalHalt`); the trip's decision is `waiting_on: person` (a person resolves it, D1225), and it is the only
  question of the prefix a person does not have to answer: it lifts itself after `orchestrator.WorkspacePauseWindow`; the audit line is
  `<run>:workspace-refused` (D1230). Nothing new is read from any database, no cap number is added,
  and the money fence stays W7's and W8's.
- **Schema/rules/config change:** **none** — the decision is the existing breaker decision (the prefix only the daemon may write,
  `breaker.go`'s `BreakerDecisionID`; the trip's own id is that prefix plus `-workspace-<stamp>`, which the id's rules already admit, and the
  state's shape carries the question's `at` either way), the audit transition is a name the existing pattern admits, and `RunReport` is
  in-process. Stated so a
  reviewer checks it: **if W7's record field turns out to need a run-record change, that change is W7's (or a W-task's) and not this task's**,
  and this task waits for it.
- **Tests:** `TestAWorkspaceRefusalPausesTheQueueAtOnce` (one refused run, and the next tick plans no launch for any item),
  `TestAWorkspaceRefusalRaisesOnePersonDecision`, `TestOnlyAPersonLiftsTheWorkspacePause`, `TestAnOrdinaryRefusalStillCountsTowardTheBreaker`
  (a refusal the seam does not claim keeps O6's rule), `TestTheCoreDefaultClaimsNoRefusal` (an untagged build: unchanged behaviour),
  `TestSetWorkspaceRefusesASecondCall`, `TestWorkspaceRefusedReadsOnlyTheRunRecord` (no database, no network), `TestRunViewCarriesTheWorkspaceRefusal` (the CLI reader), `TestCoreBuildsWithoutEE`
  (the eeboundary guard is run). **The bound the ruling of 2026-11-16 asked for adds:** `TestAWorkspacePauseExpires` (the pause lifts itself
  when `WorkspacePauseWindow` has passed) and `TestAForgedMarkerPausesAtMostTheWindow` (a marker whose halt is the shape holds the queue for
  one window, once, and no longer) — the two ends of what a forger reaches; `TestTheWorkspaceRuleReadsNothingButTheReport` and
  `TestTheUntaggedBuildClaimsNoRefusal` (the rule's table row by row, and the core default); `TestAWorkspaceRefusalLeavesAnAuditLine` (the
  line is evidence and its failure is the cycle's, not the pause's); `TestARefusedRunWhoseWriteFailsIsAskedAboutOnTheRetry` (the outcome and
  the pause are one patch, so a store that refuses the write loses neither) and `TestNRefusalsAcrossNWindowsLeaveTheNodeBounded` (a refusal a
  window for as many windows as it takes leaves the node at one question, under its caps and still writable — without it the state crosses
  `MaxStateBytes` and every write from every class, a person's included, is refused with `ErrTooLarge` for good).
- **Command:** `go test ./internal/orchestrator/ -run 'Workspace|Breaker|Tick|Refus|Marker' -count=1 && go test ./internal/cli/ -run TestRunViewCarriesTheWorkspaceRefusal -count=1 && go test ./ee/orchestrator/ ./ee/register/ -run 'Workspace|Orchestrator|Untagged' -count=1 && go test ./internal/eeboundary/ -count=1`
  (the filters are the names the tests above are written with, and not just the task's own two words: `Refus` is what reaches
  `TestTheCoreDefaultClaimsNoRefusal`, `TestARefusedRunWhoseWriteFailsIsAskedAboutOnTheRetry` and
  `TestNRefusalsAcrossNWindowsLeaveTheNodeBounded`, `Marker` is what reaches `TestAForgedMarkerPausesAtMostTheWindow` — the bound's other
  end — and `Untagged` is what reaches `TestTheUntaggedBuildClaimsNoRefusal` in `ee/orchestrator`.)
- **Depends on:** O6, O7, O8 and O18 (merged), **O14** (it writes `tick.go` at level 7), and externally **D2022 answered (a)** (done
  2026-11-10) and **W7** (#2275, merged 2026-11-11 as `d3b7613f`). **Serializes after** the open #2207 (`internal/cli/orchestrator_run.go`) and #2202 (`internal/cli/orchestrator_run_test.go`), and after O13 and O14 (`tick.go`,
  `orchestrator_run.go`). **Level 8**, and both external triggers have fired — **which did not make it launchable: the reading below blocked it,
  and what unblocks it is a W-side change that puts the refusal's source in the run record, not W7's merge. That change landed 2026-11-15
  (`halt.workspace_refusal`, the third reading below) — **and it does not make O19 launchable on its own: the marker names a refusal without
  authenticating one, so the bound U12 asked for is still O19's to write**, which the third reading below states; scheduling O19 after the
  record change is the plan's to do, and nothing in this task is done here.**
- **What waits, exactly, and the trigger:** the `RunReport` field and the reader's mapping waited for **W7's merge** — the trigger, #2275, which
  landed 2026-11-11 — and the first act was reading how a call the workspace refused (its stop, its cap or a failed settle) reaches the run
  record — where the plan already stated the stand: **if it does not reach it distinguishably, O19 cannot be built as written and is reported to
  the owner as a gap in W7 rather than worked around here. It does not reach it distinguishably.** W9 (docs) is not a dependency: O19 edits no
  `SECURITY.md` sentence.
  Read 2026-11-13 (the trigger fired: W7 merged as `d3b7613f`, #2275): W7 wrote no run-record field, the workspace's stop reaches the record as
  the same `budget_unavailable`/`run` halt a member's own service outage writes, and the cap's refusal is on no call path at all, so O19 is
  blocked and no task of this plan implements it until a W-side change puts the refusal's source in the record — the reading, with its
  citations, is `docs/stateless-orchestrator/reconciliation.md` **U12 (resolved NO)**.
  Read 2026-11-15 (**the W-side change U12 asked for has landed, and it is not this task's**): a run a workspace refused can say so in its own
  record — `halt.workspace_refusal` (`runstore.Halt.WorkspaceRefusal`), one of `stop`, `cap` or `settle`, absent for every run no workspace
  refused. The member's gateway reads the marker off a refusal onto the halt (`gateway.WorkspaceRefusalHeader`, `internal/gateway/service.go`'s
  `serviceAnswer`) and the runner copies it into the record (`internal/runner/gateway.go`'s `gatewayHalt`); `credsvc.SetWorkspaceRefusal` is
  the writer and has no caller yet, so no refusal of this release carries it; the halt's `reason`, `scope` and `detail` are what they always
  were. So the field `RunReport` waits for is named and on `main`, and **O19 is a task of its own that reads it** — the seam, the trip at once
  and the tests are still O19's to write. **The field does not meet U12's consideration, and O19 must not read it as if it did:** the record is
  the run's own write, so a run can put the marker in its own record — its job account writes `result.json`, and a hostile run reads that
  account's token from the metadata server (`SECURITY.md`, "Runs of one repository can see each other") — and O19 therefore still owes a bound
  on the pause, or a source a run cannot write, before it stops a queue on a claimed refusal. The field names the refusal; it does not
  authenticate it.
  Read 2026-11-16 (**the bound is written, and the owner chose its shape**; `docs/stateless-orchestrator/reconciliation.md`'s U12 follow-up
  records it too, and what is below is the task's own statement of it): put the question U12 left open — a source a run cannot write is not
  available, so what bound does the pause owe — and the owner ruled **corroborate and auto-expire**, the recommendation. *Corroborate:*
  `ee/orchestrator.WorkspaceRefused` answers true only for a marker that is one of the three **and** a halt that is the shape that path writes
  — `budget_unavailable` / `run` / `the credentials service cannot read the state it must read (state_unavailable)`, the one shape
  `gateway.ValidWorkspaceRefusalHalt` states, which all three markers share because all three reach a member's gateway as the same typed
  refusal; a marker with another reason, another scope, another sentence, or no halt at all is an ordinary refusal, and it counts toward the
  breaker exactly as O6's rule says (`TestWorkspaceRefusedReadsOnlyTheRunRecord` pins the combinations row by row). *Auto-expire:* the trip
  raises the breaker's own question — `breaker-tripped-workspace-<stamp>`, `waiting_on: person`, the id only the daemon may write — and it
  lifts itself after `orchestrator.WorkspacePauseWindow`, one hour (`internal/orchestrator/breaker.go`), unless a person answers it first;
  `BreakerOpen` reads the pause off the unanswered, **unexpired** questions of the prefix, so nothing has to retire the decision, and a person
  may still answer it after the window — the answer then changes nothing. **What a forged marker can and cannot do, in two sentences:** it
  cannot stop the queue on the word alone — a record that claims a refusal without the halt shape the workspace's own path writes is an
  ordinary refusal, trips nothing early, and the next approved item is launched as before — while one that does carry the shape, which a run
  can write because the halt is in the same record it writes, holds the queue for at most one window, once, and a person who wants the queue
  stopped for longer stops it the way the other stops work, with the kill switch. **And the half no other pass would have given back:** the
  question is a decision nothing retires — retention never drops an open one, and `Retain` has no caller in the loop at all — so the lapsed
  ones go out with the next question the fold raises (`dropLapsedWorkspaceQuestions`, on `decide/bounds.go`'s `dropStaleCallRecords` pattern),
  which is what keeps a refusal a window from filling the document: past `MaxStateBytes` and `MaxDecisions` every write from every class, a
  person's included, is refused with `ErrTooLarge` for good, `Apply` validating the state before the patch as well as the one after it
  (`TestNRefusalsAcrossNWindowsLeaveTheNodeBounded`). The trip also leaves the audit line `<run>:workspace-refused` (D1230), and a log that
  cannot be written costs the evidence and not the stop. What U12 said of the field is still true: `credsvc.SetWorkspaceRefusal` has no
  caller, so no record of this release carries a marker for an honest path to corroborate.
- **Commit:** `feat(ee): a workspace's refusal pauses the orchestrator's queue (O19)`
- **Red step:** `TestAWorkspaceRefusalPausesTheQueueAtOnce` fails to build (no seam), then fails while a refused run is folded as an ordinary
  refusal and the next approved item is launched into the same stop.
- **`fugaro update` and runs in flight:** no format changes, so nothing to migrate; a run in flight keeps its record, its ledger and its
  counters, and the daemon reads its outcome only after it ends.
- **Owner-run:** none claimed (Checks 306-309 stay reserved). **Reviewer:** security, level 3 in the run (a guard on the launch path).

## 4. Parallel execution

Edges (a task depends on the tasks to its left): O2 <- O0; O3 <- O0; O6 <- O0, O4; O5 <- O0, O3, O2; O7 <- O3, O6; O12 <- O0, O1, O3, O4, O6; O8 <- O0, O2, O5, O7 (**O0 because the daemon's start-up runs `Migrate`**, T7);
O10 <- O5, O8 (**D1243's answer: the cache is O8's writer**); O17 <- O0, O3, O4; O9 <- O8 (**T7 moved `Migrate` and the binary check into O8, so
O9 no longer needs O0 or O3**); O13 <- O8, O12, O11; O18 <- O17; O11 <- O5, O8, O9; **O14 <- O0, O1, O3, O7, O8** (the rule),
**and O14 <- O9, O11, O13** — not for anything the rule needs, but because all four regenerate the same `website/content/cli-reference.md`, which has one
writer per level. **Added 2026-11-10:** **O16a <- O0, O3, O5** (all merged; it shares no file with any task of this plan, and outside it
serializes after the open #1994 on `ee/coordinator/mcpauth/authorize.go`); **O16b <- O16a**, plus the MCP folder's wiring task (external;
D2020 answered 2026-11-10); **O19 <- O6, O7, O8, O18** (the rule) **and O19 <- O14** (both write `internal/orchestrator/tick.go`, and O13 before it writes
`internal/cli/orchestrator_run.go`), plus W7 (#2275) external, merged 2026-11-11 (D2022 answered 2026-11-10) — **and that merge does not unblock
it: the refusal is unmarked in the run record, so O19 waits on a W-side record change (U12 resolved NO 2026-11-13).**

| Level | Tasks (can all run at once) |
| --- | --- |
| 0 | O0, O1, O4 |
| 1 | O2, O3, O6 |
| 2 | O5, O7, O12, O17, **O16a** |
| 3 | O8, O18 |
| 4 | O9, O10 |
| 5 | O11 |
| 6 | O13 |
| 7 | O14 (BF2) |
| 8 | **O19** (blocked: a W-side record change; U12 resolved NO 2026-11-13) |
| gated | **O16b** (the MCP wiring task) |

**Critical path:** O0 -> O3 -> O5 -> O8 -> O9 -> O11, six levels, unchanged by D1243 (O10's own path is O0 -> O3 -> O5 -> O8 -> O10, five). Slice 1
(O0-O11 minus O12/O13) completes at level 5; slice 2 adds O12 at level 2 and O13 at level 6 (after O11, because both regenerate `cli-reference.md`),
one level beyond slice 1 once approved **and once Q4's gate is met — a gate the owner waived on 2026-11-14, so what slice 2 waits for is the
owner's own go by name**; slice 3's `ee/` tasks run beside slice 1, its MCP task waits. **BF2's O14 is the
deepest task in the plan at level 7 and it is not a critical-path step**: its rule needs nothing past level 3, and the chain that reaches it is the
generated `cli-reference.md` alone (O9 -> O11 -> O13 -> O14), so the daemon's triage behaviour is ready with slice 1 and only its read-only command,
which regenerates that file, lands last.

### Shared-files table (no level holds two writers of one file)

| File | Writers (level) | Same level? |
| --- | --- | --- |
| `internal/cli/orchestrator_cmd.go` | O5 (2), O8 (3), O9 (4), O11 (5) | no, one per level |
| `internal/cli/orchestrator_run.go` and its test | O8 (3), O13 (6), **O19 (8)**; outside, the open #2207 (the file) and #2202 (the test) | no; O19 after both |
| `internal/orchestrator/tick.go` | O7 (2), O13 (6), O14 (7), **O19 (8)** | no |
| `internal/cli/root.go` | O5 (2) | one writer |
| `docs/releases/vX.Y.Z.md` | O2 (1), O11 (5) | no |
| `docs/gcp-live-checklist.md` | O2 (1) (Checks 300-305 as written; 300 has since run, **PASSED 2026-11-10**) and **O16b (gated: Check 305's text)** | no, one per level |
| `ee/coordinator/mcpauth/limits.go`, `authorize.go`, `tools.go`, their tests, `tool_state.go` and its test | **O16a (2)** in this plan; outside it, the open #1994 (RS3) edits `authorize.go` and `identity.go` | one writer here; serialized with #1994 |
| `ee/coordinator/mcpauth/state_reach.go`, the front door's read role, `internal/infra/tf/cover.go`, the golden plans | O16b (gated) | one writer |
| `internal/cli/orchestrator_state.go` | O5 (2), O16b (gated: the events read moves into `internal/orchestrator`); outside, the open #2207 | no; O16b after #2207 |
| `internal/orchestrator/hooks.go` and its test, `ee/register/orchestrator.go` and its test | O17 (2), O18 (3), **O19 (8)** | no |
| `internal/orchestrator/breaker.go` and its test, `internal/orchestrator/runview.go` | O6 (1, `breaker.go`), O7 (2, `runview.go`), **O19 (8)** | no |
| `internal/budget/rules/rules_test.go`, `internal/budget/rules/testdata/rules.golden.json` | O2 (1) | one writer |
| `internal/orchestrator/runview.go` | O7 (2); O6 (1) defines the `RunView` type in `launch.go`, not there | one writer |
| `plugin/plugin_test.go`, `plugin/readme_test.go` | O10 (4) | one writer |
| `internal/budget/rules/*` (other than the two rows above), `internal/infra/firebasedb.go`, `internal/cli/update_converge_test.go` | O2 (1) | one writer |
| `internal/projectpolicy/policy.go`, `internal/policy/merge.go` | O4 (0), O14 (7) — O14 adds the local-only `TriageAfter` field to `policy.Orchestrator` and the by-name refusal of it on the project path | no |
| `internal/settings/registry.go`, `schemas/settings.schema.json` | O4 (0, the guardrail keys, built in `8e534f5d`), O14 (7, the local-only key's row and its `$defs.keyDefaults` entry) | no |
| `internal/localcfg/localcfg.go` | O4 (0), O14 (7) — O14 adds the **local-only** `orchestrator.triage_after` (**replaced by D2032 of `docs/outer-loop-escalation`, and never built**), which the policy layers must not carry | no |
| `internal/orchestrator/export_test.go` | O0 (0); O3, O6, O7 each add an `export_<area>_test.go` of their own | one writer |
| `internal/cli/launch_budget.go` | O8 (3) | one writer |
| `schemas/*` | each schema has one writer (O0, O5, O12) | one writer each |
| `internal/orchestrator/state.go` and `schemas/orchestrator-state.schema.json` | O0 (0) only; O6 and O12 use `Intents` and `Counters` and edit neither | one writer |
| `website/content/cli-reference.md` (generated by `go run ./ee/clidoc`) | O5 (2), O8 (3), O9 (4), O11 (5), O13 (6), O14 (7: `fugaro runs watch`) | no, one per level |
| `internal/cli/init_stages.go`, `internal/cli/init_orchestrator_stage.go` and `internal/cli/update_unit_stage.go` with their tests (the setup step Q2 moved the first install into, and the update-side re-render T7's ruling adds) | O9 (4) | one writer |
| `internal/cli/orchestrator_version.go` and its test (the binary-version check, T7) | O8 (3) | one writer |
| `internal/cli/doctor.go` and its orchestrator test (the out-of-date unit template) | O9 (4) | one writer |
| `internal/cli/update.go` | **no writer: the unit's re-render is a stage of `initStages`, which O9 registers (`update` already runs that list)**, so no task here edits `update.go` itself | — |
| `internal/orchestrator/cache.go` and its test (D1243's writer) | O8 (3); O5 (2) reads the cache file the daemon produces at runtime, never this source file | one writer |
| `internal/cli/runs.go`, `internal/cli/runs_watch.go` and its test (BF2's read-only print) | O14 (7) | one writer |
| `internal/gitprov/gitprov.go`, `internal/gitprov/{github,bitbucket,fake}/*.go` and `internal/gitprov/gitprov_test.go` (the `Merge` BF2's automatic merge needs) | O14 (7) | one writer |

**Re-checked for D1243 and the new level table:** every file above has one writer per level (level 3 is O8 and O18, level 4 is O9 and O10, and neither pair
shares a path), and O10's move from level 3 to level 4 takes the `plugin/` files with it, so no level gained a second writer.

**Re-checked for Q2's second answer:** the unit moved out of `update` and into O9, so `internal/cli/update.go` lost its only writer and the setup step
brought three files (`init_stages.go`, the new stage and its test) into O9, which is still the only writer of each; the level table and the critical path
are unchanged (O9 is level 4 either way, and O8's new dependence on O0 is on a level-0 task, so it stays at level 3), and the binary-version check added
`orchestrator_version.go` to O8's own level.

**Re-checked for the fix round:** the unit's drift report put `internal/cli/doctor.go` and its new orchestrator test in O9 (level 4), where nothing else
touches either; O8 gained no file (the cache and crash tests its Command names were already its own), and the retry and refusal rules changed no
interface, so **the edges, the level table, the critical path and the shared-files table are as they were**.

**Re-checked for T7's ruling:** the update-side step is **two files in O9** (`internal/cli/update_unit_stage.go` and its test) plus a registration in
`init_stages.go`, which was already O9's, so **no level gained a writer and `internal/cli/update.go` still has none** (level 4 is O9 and O10, and O10
writes only `plugin/` files); it needs no state, so **O9 <- O8 is unchanged**, and O9 stays at level 4 — the critical path (O0 -> O3 -> O5 -> O8 -> O9
-> O11) does not move. The one thing the ruling *removes* is the second-command escape hatch the table's rows used to lean on: what converged the unit
is now `update` itself.

**Re-checked for BF2 (O14):** level 7 holds O14 alone, and each file it shares with an earlier task is written at a level nothing else writes it at —
`internal/orchestrator/tick.go` (O7 at 2, O13 at 6), `internal/localcfg/localcfg.go` (O4 at 0), `internal/policy/merge.go` and
`internal/projectpolicy/policy.go` (O4 at 0), `internal/settings/registry.go` and `schemas/settings.schema.json` (O4 at 0 for the guardrail keys) and the
generated `website/content/cli-reference.md`
(O5 at 2, O8 at 3, O9 at 4, O11 at 5, O13 at 6) — so **no level gained a second writer**. Its own files (`triage.go`, its tests and export, the
`gitprov` `Merge` and its test, `orchestrator_triage.go` with its test, `runs.go`, `runs_watch.go` with its test) have one writer each. It adds no file
to O9's unit work, so **the edges above O9, the level table below level 7 and O9's level are unchanged**; the critical path grows only by the generated
reference, which is why the rule is stated as ready at level 3 and the plan carries it at level 7. **The key's six files are why the list is 25 and not
19** — `internal/policy/merge.go`, `internal/settings/registry.go`, `schemas/settings.schema.json` and the project-path refusal in
`internal/projectpolicy/policy.go`, with their two tests: without them the local-only
claim has nothing that makes it true — the field would be a member of the shared block, its default would be missing from `$defs.keyDefaults` (which
`TestSettingsSchema` fails on) and a published policy could set the person's own threshold.

**Re-checked for O16a, O16b and O19 (2026-11-10):** O16a's seven files are all under `ee/coordinator/mcpauth/` and no other task of this plan writes
there, so level 2 gains no shared writer (its one outside writer is the open #1994, serialized above). O19 at level 8 is alone at its level, and each file
it shares — `tick.go` (O7, O13, O14), `orchestrator_run.go` (O8, O13), `hooks.go` and `ee/register/orchestrator.go` (O17, O18), `breaker.go` (O6),
`runview.go` (O7) — is written at a level nothing else writes it at. O16b is gated and outside the levels; its one shared file inside the plan is
`docs/gcp-live-checklist.md` (O2, merged) and its one outside writer is #2207. **The critical path (O0 -> O3 -> O5 -> O8 -> O9 -> O11) does not move**:
O16a is off it and O19 hangs off level 7.

## 5. Owner-run items, exactly

Checks 300 (O2: rules and `fugaro update` on a real installation, not `belong`), 301 (O9: the daemon under launchd and systemd across a reboot and
a second instance, **the upgrade half — a brew-style upgrade on a throwaway machine with the daemon running, which must notice the new
binary and hand over to it with no command typed — and T7's own half, a release that changes the unit's template converging under `fugaro update`
alone, with a second `update` writing nothing**), 302 (O11: the cutover on the owner's own installation **and, inside the 14 days, the manual rollback** — stop the daemon with
`fugaro orchestrator uninstall`, re-arm the sweep, the watcher and the queue scripts, and see one launch through them), 303 (O12: one real decision
call and the measured cost, **which was Q4's gate for slice 2 together with slice 1's 14 days — waived by the owner on 2026-11-14: the number is
still measured and gates nothing, as the 14 days, which stays only as Q1's rollback window for the old scripts**), 304 (O17:
a two-person handoff), 305 (**O16b**: the MCP state group, served — O16b writes its text; O16a serves nothing and claims none). 306-309 are reserved. **BF2's O14 claims none of them**: its merge and cancel
paths are exercised against the fake provider and the fake backend, and the first real automatic merge happens on the owner's own installation, which is
where a Check would go if the owner wants one. No agent performs any of them. **Check 300 is the one of these that has run — PASSED
2026-11-10, on installation `fugaro` — so 301 to 304 stay the owner's and 305 waits for O16b.** **The manual rollback is
the one owner action here that has no command behind it** (T1, answered 2026-11-04): it is the three steps Check 302 names, run by hand. **After T7's
ruling (2026-11-05) no upgrade asks for a command at all**: a binary upgrade is the daemon's own hand-over, a template change is `fugaro update`'s
re-render, and `fugaro orchestrator install` is the explicit command for a machine that skipped `setup` or needs a repair — **`update` never installs a
unit, so Check 301's template half starts from a machine that has one** — **until D2700 (2026-11-16): `fugaro update` installs the login unit on a
machine that has none, so that half may start from a machine `update` has just given a unit** (the note is at T7's row above and in section 6; Check 301
itself is unchanged, and it is the owner's to run).

## 6. Owner questions: the answers, and the three left open on 2026-11-10

**Q1-Q4 were all answered on 2026-11-04, and D1241-D1243 with them. Q2 was answered a second time on the same day, which closed T6, and the last
tension the answers left open, T7, was ruled on 2026-11-05** (reconciliation section 6): **the ruling is not the recommendation — `fugaro update`
re-renders an installed unit rather than leaving the person a second command**, so **this section puts nothing to the owner any more** and the plan
follows the ruling through O9, G11 and the conventions above.

- **Q1 (T1): answered.** No one-command rollback. The old scripts are **kept for 14 days** and the rollback is **manual and documented** — stop the
  daemon, re-arm the sweep, the watcher and the queue scripts (O11's how-to, Check 302's second half, section 5).
- **Q2: answered twice.** **The owner's answer, 2026-11-04 (a different answer from the one this PR first recorded, which is superseded):**
  **`fugaro setup` installs the daemon** — one of its listed steps, shown in its plan, at a real terminal only, refused under a coding agent's marker,
  the unit written by the person's own run and never by an agent — and in a **managed project the step follows the no-prompt rule**: no extra
  confirmation, because the plan line already names the unit and its path. **Upgrades move out of `fugaro update`** and into
  **`fugaro orchestrator install`**, which installs or re-renders and restarts the unit; **`fugaro update` never touches it** — **amended on
  2026-11-05 by the T7 ruling below, and the "never installs one" half of that amendment is superseded by D2700 (2026-11-16)**: `fugaro update` installs
  the login unit on a machine that has none. The first answer
  (an offer inside `update`) is gone, and with it the collision that was **T6**: nothing now asks a question the no-prompt rule forbids.
- **T7: ruled 2026-11-05, and not the recommendation.** **`fugaro update` re-renders the daemon's unit when the rendered template changed**, so the HARD
  RULE is literally true and no release asks the person for a second command. The boundaries: `update` **only ever re-renders and reloads a unit that is
  already installed** and never installs one (a machine that skipped `setup` stays without a daemon until a person asks for one) — **superseded by D2700
  (2026-11-16): `fugaro update` installs the login unit on a machine that has none**, so a machine that skipped `setup` gets its daemon from the one
  command the person already runs, behind the same fence (a terminal; nothing is asked) and with the per-project lease keeping one daemon live (D2700 of
  `docs/orchestrator-graph-estimates/reconciliation.md`; the ruling above is kept as it stood); the step sits behind
  the same plan-and-confirm rules as every other `update` step, takes the strict `Typed` class because a unit is code that runs at login, and writes
  only under the person's own home and service manager — never a cloud write, never root; `fugaro setup` still installs the first one (Q2) and `fugaro
  orchestrator install` stays as the explicit command (a machine that skipped `setup`, repair) that no release's `### For operators` needs; and the
  daemon's self-restart on a changed binary and its start-up `Migrate` stay as O8 has them (O9, G11).
- **Q3 (P2): answered.** The macOS OS notification, plus the owner's existing mobile push as the second channel; Linux falls back to the desktop
  notifier. **What the tree actually carries is U9** (reconciliation section 5): no push implementation exists in it, so the mobile half is UNVERIFIED
  against `main` and slice 1 ships the OS notification.
- **Q4: answered, and waived on 2026-11-14.** Slice 2 (O12, O13) is approved only after slice 1 has **run 14 days** and **Check 303 has measured the cycle cost**, which is also
  what turns D1228's proposed bounds (6 per hour, 40 per day, the breaker at 3) from proposals into numbers. The gate sits on O12 and on O13 — **and the
  owner waived it on 2026-11-14: slice 2 is approved now, without slice 1's 14 days and without waiting for Check 303, whose number is still measured but
  gates nothing; the 14 days stays only as Q1's rollback window for the old scripts, and it gates nothing either.**
- **Open items (round 3): two of the three are now ruled.** (1) **D1242 is answered and gates nothing**: the terminal Typed confirmation stands, the
  paired-device channel comes later, and the later channel may reshape O0's `Approval` without any task or test here depending on that shape. **Amended
  2026-11-29: D1225's amendment removes the Typed confirmation and builds no paired-device channel.** (2) **The
  retry rule is answered, not the recommendation: the spec's "Task failed, first time: Code retries" row stands.** One approval covers the first attempt
  and at most one automatic retry of the same approved spec; a refusal is never retried, and it burns no attempt only when the `Launcher` refuses before
  the start; a second failure needs a person; the retry counts toward every
  cap; `spec.md` is not edited (G4, O0, O6; reconciliation section 3). (3) **Still reported, not decided:** an ambiguous launch error stays in flight up
  to `ClaimTTL` (10 minutes: `launchRun`'s contract, the runner's `ErrDuplicateExecution` is the second fence); a daemon's repeated "still in flight"
  ticks must not count toward the circuit breaker (O6, O7 tests).
- **Open items T7's ruling raises (reported, not decided here).** (1) **An `update` that cannot confirm the unit step writes no unit**: an agent-marker
  run, a run with no terminal, or a managed-project gate that declines the step leaves an out-of-date unit behind, and the person has to run `fugaro
  update` again where they can answer. The ruling keeps the managed gate exactly as it is (no exemption for this step), so the plan builds that; what is
  **reported rather than decided** is whether that consequence is the right one for a managed project, where Q2 did give the setup step its no-prompt
  reading. (2) **A hand-edited unit is reverted**: the
  comparison is the rendered template against the file on disk, so a person who edited their plist or unit by hand sees `update` overwrite it (which is
  what `fugaro orchestrator install` already does). Reported rather than decided: nothing in either ruling says whether such an edit should be preserved,
  and a second stamp would be needed to tell it from an old template (O9, section 3).
- **D1241, D1242, D1243** (the round-1 security review's questions, now answered in the reconciliation's decision table and its section 6): D1241 the
  person's own credential writes the node, so **O2's gate is lifted**; D1242 the terminal Typed confirmation now and a paired-device channel later, so
  **nothing is gated** — **amended 2026-11-29: D1225's amendment removes the Typed confirmation and builds no paired-device channel**; D1243 the
  session-start print reads a local cache, so **O8 gains the cache writer and O10 depends on O8 (level 4)**.
  **D1248-D1249 stay reserved.**
- **Put to the owner on 2026-11-10 and answered the same day, all three as recommended (reconciliation section 8); the owner also approved all
  tasks that day:**
  **D2020** — how the front door reads the `orchestrator/` node once the state group is served; recommendation (a), a custom role holding
  `firebasedatabase.instances.get` alone on the `mcp_server` account, which costs a whole-database read on a public service (U11); it gates
  O16b only. **D2021** — whether `apply_patch` is served through the front door; recommendation (a), catalogued and not served (the CLI's
  `patch` stays the write), because serving it needs a database write on the public service and the owner's D935 answer keeps database admin
  off it; it shapes O16a's `TestApplyPatchIsCataloguedAndNotServed` and nothing else. **D2022** — what O19 ("workspace caps") delivers;
  recommendation (a), a workspace's refusal pauses the queue at once, with no new read and no new cap number; it gates O19. **D2023-D2029
  are reserved.** **O16a was gated by none of them** and is approved and launchable, after the open #1994; O16b (approved) waits on the
  MCP wiring task and O19 (approved) is **blocked**, its gate W7 (#2275) having merged without marking the refusal in the run record: what it
  waits on is a W-side record change (U12 resolved NO 2026-11-13).
- **BF2, 2026-11-08: the long-run triage rule (D1244-D1247), one task, O14, all four the recommendation.** A run past the local threshold
  `orchestrator.triage_after` (default `2h`, under the run's budget) — **replaced by D2032 of `docs/outer-loop-escalation`, and the key was never built: O14's note above says how** — is triaged by code from three reads — the run's record, the pull request's state and
  **its CI state** (through the provider read this task adds), and BF1's open-findings file — and the outcome is one of four: **merge as-is plus a follow-up task** (the owner's default, and automatic **only** on
  commits, green CI, **a diff wholly inside the routine allowlist** and a finding set with no critical finding and none high in a security path), **restart as smaller
  sub-tasks** (the owner's ruling: no commits, no progress, or a finding looping across rounds means cancel the run and split the work, never re-run the
  same spec), **escalate** (a finding **read as** critical, or a security-path one at high, cancels the run and raises a `waiting_on: person` decision), or
  **recommend only** — the fail-closed outcome for an input nobody could read (no CI answer, an absent or unattributable findings file, an unknown severity,
  a truncated path set, an unreadable record): nothing is merged, cancelled or restarted, and the print says what could not be read. Every
  triage goes to the audit log under `<run>:triage` and `fugaro runs watch` prints the same triage read-only. **Open, and reported rather than decided**
  (reconciliation section 6): BF1's writer landed 2026-11-25 (`internal/runner/findings.go`), so the rule's third input is a read rather than the
  `findings_absent` of every run before it, while the 80%-of-budget outcome that would produce the long run the rule was designed around is still not
  in the tree; the automatic merge is the first merge this design takes away from a person, bounded by the evidence above; and the routine-allowlist diff
  gate makes that merge rarer than the owner's answer sounds, because a code change is never merged by code (D1234's allowlist, not a denylist).

## 7. UNVERIFIED added by this plan

- **P1. Resolved as negative.** `initflow`'s agent-session detection is not reliable as a fence (its own text: "a mitigation, not a barrier"); G2's CLI
  half rested on a Typed confirmation at a real terminal, with the residual in D1242; **D1225's amendment of 2026-11-29 removes the confirmation, so P1 is moot for the patch path — the digest is the fence.**
- **P2. Resolved as to the choice.** Q3 was answered on 2026-11-04: the macOS OS notification, plus the owner's existing mobile push, with the desktop
  notifier on Linux. What stays open is **U9** (reconciliation section 5): no push implementation is in the tree, so the mobile half could not be
  verified against `main`.
- **P3.** Whether a new top-level RTDB subtree needs a `RulesVersion` bump or a marker of its own: this plan recommends the marker (the credentials cascade
  precedent) and O2's red step confirms it against `internal/projectpolicy/version.go`.
- **P4.** Everything reconciliation U1-U8 carries stays open; in particular the cost of a cycle (U4) is measured only by Check 303.
- **P5 (BF2).** BF1's open-findings file, O14's third input: **the writer landed 2026-11-25** — `internal/runner/findings.go`, `WriteFindings` at the
  runner's own finalize step — so this is no longer a file outside the repository. `git grep` over this branch's `main` on 2026-11-08 found no
  "completed with open findings" outcome, no findings file under the runs bucket and no 80%-of-budget rule in `internal/runner` or `internal/config`
  (reconciliation U10); **the file is written now and the outcome is still not**, which is what stays open here. The writer follows the reader rather than
  the other way round — the shape is `triageFindingsObject` in `internal/cli/orchestrator_triage.go`, and the runner writes exactly it — so the round trip
  is pinned from both ends (`TestWriteFindingsPinsTheArtifact`, `TestTriageReadsTheArtifactTheRunnerWrites`) instead of the reader resting on the brief's
  description of a file nobody wrote. What stays true either way is the behaviour without the file — the
  rule **fails closed**, reading an absent or unattributable file as an **unreadable input**, which is the **recommend-only** outcome: nothing merged,
  cancelled or restarted (D1247). It is never an empty (therefore non-critical) finding set, which would let the merge through, and **never a critical
  one**: the fixed order tries `Escalate` first, so a "critical" reading of an absent file would cancel a long run instead of printing what could not be
  read. That is what its red step proves.
