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
| F2 | Exists | `fugaro orchestrator run` launches under its operator's login (`slipIdentity`, `run.go`), so a slip it gets is theirs | No new grant or consent |
| F3 | Gap | With no checkout the slip's credential names cannot be read (`slipCredentialNames`), so a queued launch gets no slip: refused where a pool is required, started without one otherwise | Read the file at the forge for the names only |
| F4 | Wrong | A queued launch's pool refusal is untyped, which ends the orchestrator's whole cycle (`carry`, `internal/orchestrator/tick.go`), every tick; a third refused re-issue also fails the item (`refusedReissue`, `sweep.go`) unless it is held | Hold it as `LaunchHeld`, which `heldBy` already honours |
| F5 | Gap | A daemon's resume presents the operator's token, not the daemon identity (`env.identity`), so for another person's pause the service would refuse it; today it starts with no slip | Present the daemon identity on a resume's grant |
| F6 | Gap | The resident service (`orchestrator serve`) re-issues recorded attempts and resumes due pauses, with no routing table and no person's login | Out of scope; a pool-only re-issue or resume can fail at its first model call |
| F7 | Wrong | `SECURITY.md` says a pool-only launch never starts without a slip; a resident re-issue or resume can | T4 corrects it |
| F8 | Exists | A repository file's model and craft-access keys are dropped (`config.LiftedKeys`, D3762), so reading it at the forge changes neither | The names come from the installation's config |
| F9 | Gap | D3180's old refusal is still quoted by `scripts/live-checks/check-881-*` and `docs/gcp-live-checklist.md` | In T4 |

## Decisions

| D | Question | Answer (2026-12-24) | Why |
| --- | --- | --- | --- |
| D5040 | Always allow the chain, or an opt-in setting | **Always allow** | Writing the chain is the opt-in |
| D5041 | Queued work on a pool-only project | **Queued runs use a pool** (not the recommendation) | The queue must work |
| D5042 | One part or two | **Two; `pool-only` ships alone** | The issue need not wait |
| D5043–D5045 | Consent: who pays, when, how far | **Withdrawn, amended after review** | They rested on a wrong fact (F2): no service account launches queued work |
| D5046 | Whose pool pays for a queued run | **Whoever runs `orchestrator run`**, including for items others approved | It is how the daemon already launches; no consent machinery |
| D5047 | The operator has no pool, or two and none chosen | **Hold and retry**; no item is blocked | It is about the operator, not the item |

## Resolutions

- **R1.** Every slip or pool refusal of a queued launch is held, an outage included: none blocks or fails an item, except a follow-up (R2).
- **R2.** A held follow-up keeps today's rule: asked again, blocked after 24 hours.
- **R3.** A queued run whose chain has a paid source after `launcher-pool` now spends the operator's pool first. The release notes say so.

## Open tensions

None.

## Limits

- A held item counts as running (`CountsOf`): once `max_running` items are held, items that need no pool wait too.

## Unverified

- #6664's own review: GitHub shows none, though its description asks for one.
- No test was run against this design.
