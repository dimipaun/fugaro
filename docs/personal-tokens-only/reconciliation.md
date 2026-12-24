# Reconciliation: personal tokens only

Checked against `main` at `602bdfd8f8`, 2026-12-24, after [#6664](https://github.com/dimipaun/fugaro/pull/6664). Where this disagrees with [spec.md](spec.md), this wins.

## Capability map

| Module | Does | State |
| --- | --- | --- |
| `pool-only` | A chain of `launcher-pool` alone is valid; a launch with no pool is refused | **Shipped** in #6664 ([implementation-plan.md](implementation-plan.md)) |
| `queued-pool` | Queued runs work on a pool-only project, on the pool of whoever runs the orchestrator | Planned: [queued-pool-plan.md](queued-pool-plan.md) |

## Findings

| # | Class | Finding | Consequence |
| --- | --- | --- | --- |
| F1 | Wrong | The spec says `launcher-pool, anthropic` requires a pool on a repository the key does not admit; every source is admitted (D4209) | Fixed by #6664 |
| F2 | Exists | `fugaro orchestrator run` launches as its operator: the slip call presents their login (`slipIdentity`, `run.go`), so their pool is already the one granted | No new grant or consent |
| F3 | Gap | With no checkout a launch cannot read `fugaro.yaml` (`cascadeRefConfig`, `run.go`), so a queued launch gets no slip and reads models from the project layer only | Fall back to the forge read (`launchDocumentAtTheRef`, `project_job.go`) |
| F4 | Wrong | A queued launch's pool refusal is an untyped error, which ends the orchestrator's whole cycle (`carry`, `internal/orchestrator/tick.go`), every tick | Refuse the item (`orchestrator.ItemRefused`) |
| F5 | Gap | The resident service (`orchestrator serve`) only re-issues recorded attempts, has no routing table and no person's login, so it never gets a pool | Out of scope; a pool-only re-issue fails at its first model call |
| F6 | Wrong | `SECURITY.md` says a pool-only launch never starts without a slip; a resident re-issue can | Sentence corrected |
| F7 | Gap | `scripts/live-checks/check-881-*` and its test still say D3180 refuses a pool-only chain | In the documents task |

## Decisions

| D | Question | Answer (2026-12-24) | Why |
| --- | --- | --- | --- |
| D5040 | Always allow the chain, or an opt-in setting | **Always allow** | Writing the chain is the opt-in |
| D5041 | Queued work on a pool-only project | **Queued runs use a pool** (not the recommendation) | The queue must work |
| D5042 | One part or two | **Two; `pool-only` ships alone** | The issue need not wait |
| D5043–D5045 | Consent: who pays, when, how far | **Withdrawn, amended after review** | They rested on a wrong fact (F2): no service account launches queued work |
| D5046 | Whose pool pays for a queued run | **Whoever runs `orchestrator run`**, including for items others approved | It is how the daemon already launches; no consent machinery |

## Resolutions

- **R1.** An operator with two pools and no designation blocks the item, naming the fix; the cycle goes on.
- **R2.** A refusal blocks the item; nothing retries it by itself.

## Open tensions

None.

## Unverified

- That a follow-up's refusal blocks its item rather than being retried for 24 hours (`orchestrator_followup.go`).
- #6664's own review: GitHub shows none, though its description asks for one.
- No test was run against this design.
