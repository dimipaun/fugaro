# Reconciliation: personal tokens only

Checked against `main` at `602bdfd8f8`, 2026-12-24, after [#6664](https://github.com/dimipaun/fugaro/pull/6664). Where this disagrees with [spec.md](spec.md), this wins.

## Capability map

| Module | Does | State |
| --- | --- | --- |
| `pool-only` | A chain of `launcher-pool` alone is valid; a launch with no pool is refused | **Shipped** in #6664 ([implementation-plan.md](implementation-plan.md)) |
| `queued-pool` | The resident orchestrator's runs use the pool of whoever approved the item | Planned: [queued-pool-plan.md](queued-pool-plan.md) |

## Assumptions

- "Personal tokens" are the Claude tokens of a person's own pool; a service account's designated project pool counts too.
- "Refuse at launch" covers every path that starts a run: all go through `launchRun` (`internal/cli/run.go`).

## Findings

| # | Class | Finding | Consequence |
| --- | --- | --- | --- |
| F1 | Wrong | The spec says `launcher-pool, anthropic` requires a pool on a repository the key does not admit; every source is admitted (D4209) | Fixed by #6664: a chain with a fallback requires none |
| F2 | Gap | The orchestrator's class gets no grant for a fresh run (`noGrantForTheOrchestrator`, `internal/credsvc/slip.go`), and no slip means no pool (`grantCovers`, `chain.go`) | The grant from a consent |
| F3 | Gap | A launch with no checkout cannot name the slip's credentials (`slipCredentialNames` reads through `cascadeRefConfig`, `run.go`), so the resident launcher gets no slip even with a grant | Fall back to the forge read it already makes (`serviceReadRepoConfigAtRef`, `project_job.go`) |
| F4 | Gap | With no checkout the launch reads models from the project layer only (`launchLevelsConfig`, `recipes_skew.go`), so `requiresPool` can miss a pool-only model | The same fallback |
| F5 | Gap | `Approval.By` is a free-text name in a database the orchestrator writes (`internal/orchestrator/state.go`) | Consent is the person's own record at the service |
| F6 | Exists | Approvals are written by `orchestrator patch` (`work_item_approve`, `plan_approve`) and by a hand launch of a plan task (`LaunchItem`) | Consent is recorded at both |
| F7 | Exists | The grant already resolves a person's sole or designated pool; a pause records the person, so a resume keeps working | Reused |
| F8 | Exists | `creds/` is closed in the database rules (`rules.json.tmpl`) | No rules change |
| F9 | Rule | The grant body is decoded strictly; `slipGrantOverService` reads an older service's refusal of `pool_required` as an absent route | The same for `queued` |
| F10 | Gap | On a pool-only project a queued launch with no checkout is refused "fugaro.yaml cannot be read … run from a checkout", which is not the orchestrator's cause; with no model in the layer it starts and fails at its first call | Fixed by F3, F4 and the consent grant |
| F11 | Gap | `scripts/live-checks/check-881-*` and its test still say D3180 refuses a pool-only chain | In the documents task |
| F12 | Rule | A new person route needs refusal tests for every other caller class, one audit line per refusal (`.claude/rules/credentials-service.md`) | In the consent route's task |

## Decisions

| D | Question | Answer (2026-12-24) | Why |
| --- | --- | --- | --- |
| D5040 | Always allow the chain, or an opt-in setting | **Always allow** | Writing the chain is the opt-in |
| D5041 | Queued work on a pool-only project | **Queued runs use a pool** (not the recommendation: refuse them) | The queue must work |
| D5042 | One part or two | **Two; `pool-only` ships alone** | The issue need not wait |
| D5043 | Whose pool pays for a queued run | **Whoever approved the item** | The orchestrator is shared by the project; each pays for their own work |
| D5044 | When is consent recorded | **On approval**, no extra step | Approving is the consent |
| D5045 | How far one consent reaches | **7 days, 10 runs**, that item's approved text | Covers retries and follow-ups; bounds a runaway |

## Resolutions

- **R1–R3.** Shipped in #6664 (which models require a pool; a non-Claude pool-only chain is refused). The unread-file rule once proposed as R2 is dropped: the merged code judges the models it can read.
- **R4.** A resume sends no `queued`.
- **R5.** A consent is used on any chain that names `launcher-pool`: the approver's pool serves before a paid fallback, as on a hand launch.
- **R6.** `fugaro orchestrator run` on a person's machine is that person: their pool, no consent. It only needs F3's fix.
- **R7.** A failed consent write never blocks the approval; it warns in one line.
- **R8.** An approval with no Google identity (phone, voice) records no consent.
- **R9.** An edit changes the item's digest and so voids the consent; a new approval replaces it.
- **R10.** Only the orchestrator's class may send `queued`.
- **R11.** A run of an item with no consent starts as today, and is refused only where a pool is required.

## The queued-run design

1. After an approval lands, the CLI calls `POST /v1/pool/consent` with `{slug, item, spec_digest, approved_at}`.
2. The service records it under the caller it verified, a person only, at `creds/queue_consents/<slug>/<item>`, with its own expiry.
3. The orchestrator's grant sends `queued: {item, spec_digest, approved_at}`.
4. The service grants only from its record: slug, digest and approval match, not expired, under 10 runs; the run is counted by compare-and-set. The slip's owner and launcher are the approver.
5. Pool resolution, `pool_required` and `no_pool` are then as for that person's own launch. A missing or spent record answers `no_consent`.

## Open tensions

- **T1.** D5043 says the approver pays; R6 lets a local daemon spend its own user's pool on items others approved. Recommendation: keep R6, since it is that person's machine and login. **Open.**
- **T2.** The service cannot check that the run's brief matches the digest. The orchestrator's account, or a database admin, can spend a consented pool on other work in that repository, within D5045's limits. Stated in `SECURITY.md`.

## Unverified

- Whether the service can check, without the approver's token, that they are still on the roster. The grant task must settle it, and refuse when it cannot.
- That every follow-up intent carries the approval's time.
- Workspace services' grant route with the new member.
- #6664's own review: GitHub shows none, though its description asks for one.
- No test was run against this design.
