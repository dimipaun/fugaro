# Reconciliation: the orchestrator pushes a stalled pull request forward

Checked against `origin/main` at `8c09bc2ef`, 2026-12-01. Where this disagrees with `spec.md`, this wins. Numbers taken: D3620 to D3629, F60 to F69.

## Assumptions

- "Stalled" is the five-state word of CLAUDE.md: no run going, no pause, not ready (outcome `draft`).
- "The orchestrator" is the daemon of `docs/stateless-orchestrator` and `docs/central-orchestrator` (`internal/orchestrator`, `ee/orchestrator`).

## Findings

- **F60 (exists).** The daemon already retries an approved work item: `ApprovalAttempts = 2` (`internal/orchestrator/state.go:56`), `nextAttempt` (`intent.go:256`) starts the next attempt until the allowance is spent, and a spent allowance waits for a person. Spec points 1 and 2 are this, for approved items.
- **F61 (exists).** A stalled PR has a ladder, rungs R0 rebase, R1 resume, R2 one stronger pass, R3 merge with follow-ups (D1245's gate), R4 split (`internal/escalation/rung.go`, `docs/outer-loop-escalation`), bounded by `MaxOuterAttempts = 16` (`state.go:97`). Spec point 5 is R3.
- **F62 (exists).** A breaker stops the daemon after `BreakerThreshold = 3` empty cycles and asks a person (`breaker.go`); spawn caps and a kill switch bound every start (`caps.go`).
- **F63 (the gap).** All of that applies to a **work item the daemon holds under a person's approval**. A run started by hand (`fugaro run --plan-task`, or an agent's own launch) is not an item: nothing follows its failure up. A night of hand-launched runs ended failed with no move.
- **F64 (the gap).** An item's retry needs the person's approval of that spec first (`nextAttempt` returns false with no `Approved`), so an installation that never approved items, or runs no daemon, gets none of F60 to F62. UNVERIFIED: whether the owner's installation runs a daemon (`fugaro orchestrator` not read).
- **F65 (the gap, the night's real cause).** Three of the stalled PRs ended `tests failing on the final commit` with zero failing tests: the verify test step hit `timeouts.verify` (25m) on 25764 tests. A retry on the same PR repeats it. The record's `failure_class` is `tests_failed` for these and `unclassified` for a stage timeout (3h) or a budget stop, so no rule can tell "the same failure twice" from "a new one". Spec point 4 needs a class for a verify timeout and one for a stage timeout.
- **F66.** Spec point 3 (needs a person: no credential, budget cap, policy refusal) matches the halt reasons the records already carry (`no_credential`, `stage_budget`); the daemon's triage reads them (`triage.go`). The naming of the fix is not uniform: a `no_credential` halt names no command.
- **F67 (licence).** The daemon is born in the business-licensed folder (D435; `ee/orchestrator`), reached through `ee/register`. "Any user of Fugaro" therefore gets F60 to F62 only on a licensed installation; the core has no follow-up of a stalled PR at all.
- **F68.** `plugin/skills/working/SKILL.md:89` defines the five states and `landing` classifies a PR, but neither tells the agent to follow a stalled PR up on its own: `working` says a follow-up is launched on the person's ask. Plugin tests check every command a skill names, so a new line is bound to the CLI.
- **F69.** `fugaro run --pr N` continues a PR, but it needs a reachable credentials service (a launch from a session whose ADC login lapsed is refused: "your own Google ID token could not be minted"). A follow-up that cannot launch must say so, not stop silently.

## Decisions

All answers empty; recommendations marked.

| # | Question | Recommendation | Alternative | Answer |
| --- | --- | --- | --- | --- |
| D3620 | Where does the automatic follow-up live: a hand-launched run becomes an item the daemon follows up, or the CLI itself follows up its own runs? | **A run launched by `fugaro run` registers as a daemon item with an implicit approval of 2 attempts** (the person who launched it approved it by launching it). One engine, the F60 to F62 machinery. | A CLI-side `--follow-up N` that launches the next run from the launcher's machine: works with no daemon but ends with the laptop. | 2026-12-01: launch registers an item (Recommended). |
| D3621 | Licence: core or `ee/`? | **The follow-up of a stalled PR is core** (a small deterministic loop in `internal/`), the ladder stays `ee/`. | All `ee/`: licensed installations only, contradicts "any user". | 2026-12-01: small deterministic loop in the core, ladder stays in `ee/` (Recommended). |
| D3622 | How many automatic attempts? | **2 per PR** (matches `ApprovalAttempts`), the spec's number. | 1, or the policy's `orchestrator.attempts` key. | 2026-12-01: 2 attempts per PR, counted by failure class (Recommended). |
| D3623 | Failure classes that are never retried identically | **Add `verify_timeout`, `stage_timeout`, `crash` and `no_credential` classes; the same class twice stops and names the setting** (the 45m `timeouts.verify`, the stage timeout, the missing credential). | Retry anything twice. | 2026-12-01: new classes `verify_timeout`, `stage_timeout`, `crash`, `no_credential`; the same class twice stops and names the setting; `no_credential` never retries (Recommended). |
| D3624 | What a stalled PR with passing verify and a ship review does | **Land as-is** (R3's gate, D1245), only off a security path. | Leave it ready for a person. | 2026-12-01: land as-is, off security paths (Recommended). |
| D3625 | Where the stop is reported | **`fugaro status` and the orchestrator document**, one line per PR: class of each attempt and the one thing to change. | The PR comment only. | OPEN (not asked): recommendation stands, `fugaro status` and the orchestrator document. |
| D3626 | The skill text | **`working` says: follow up a stalled PR yourself, read the failure class first, at most 2, never on a security path without the person's word; `landing` points to it.** | No skill change. | OPEN (not asked): recommendation stands, the `working` skill text. |
| D3627 | Cost | **Every follow-up spends under the existing budget caps and spawn caps; no new money switch.** | A per-PR spend cap. | OPEN (not asked): recommendation stands, the existing budget and spawn caps. |

## Open tensions and items

- None between the five answers. D3625 to D3627 are open with their recommendations; the tasks that wait on them (SF5, SF6) are marked.
- Open item: F64's UNVERIFIED daemon state of the owner's installation.

## UNVERIFIED

- Whether the owner's installation runs the daemon, and why it did not follow up the night's PRs (F64).
- Whether R0 to R4 act on a PR whose run was hand-launched (the ladder reads an item's ledger, `escalate_launch.go`); it is believed not to.
- That a run's `failure_class` field can gain classes without a record version bump (adding a value, not retyping the field).
