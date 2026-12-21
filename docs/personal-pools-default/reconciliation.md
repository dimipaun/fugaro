# Reconciliation: personal pools by default

Checked against `origin/main` at `70177c4901`, 2026-12-21. Where this disagrees with `spec.md`, this wins.

## Assumptions

- A1. "Pool" in the spec's point 1 means the person's own personal pools in this project. A shared pool still reaches a run through a chain's `pool:NAME` source or a designation.
- A2. "Only ONE pool" counts per project: a personal pool's members are one project's per-user containers (D3179 as amended).
- A3. `--personal` is removed, not kept as an alias (pre-1.0).
- A4. The spec's "mypool" is an example; D4761 names the default.

## What the repository already has

| Spec concept | Already there |
| --- | --- |
| A person's own pool | `fugaro accounts pool add NAME --personal`, stored at `creds/personal_pools/<subject>/<pool>` (`internal/credsvc/personalpool_route.go`) |
| Store a token and join a pool | `fugaro accounts add NAME --pool POOL --personal` (`runAccountsAddPersonal`, `internal/cli/accounts_pool_personal.go`) |
| Choose the pool for your runs | `fugaro accounts pool designate POOL` (`internal/credsvc/designation_route.go`), which accepts a personal pool (`personalPoolFor`) |
| Choose per run | `fugaro run --pool NAME` (`poolGate`, `internal/cli/run.go`) |

## Findings

- **F1 (Wrong).** The spec implies that a person with one pool needs a designation only to pick it. In fact, a person with no designation and no `--pool` gets no pool at all, not even a shared one: `poolForLauncher` answers a pool without a name only for a service account (`poolOfServiceAccount`, `internal/credsvc/launcherpool.go`). The call falls through to the chain's next source (D3180).
- **F2 (Gap).** A personal pool serves a run only through a chain's `launcher-pool` source. The migration writes none (`internal/routing/migrate.go`), and only a `cascade` repository gets one (`repoAuthSources`, `internal/cli/update_repoauth.go`). On most projects the spec's one command stores a token no run uses.
- **F3 (Rule).** R17: a paid source (`anthropic`, `provider`, `vertex`) after a pool is a problem unless `budget.mode` is `enforce` with `budget.per_run_usd` above 0 (`paidAfterPool`, `internal/routing/checks.go`). Putting `launcher-pool` first in a chain that pays trips it.
- **F4 (Rule).** `fugaro update` raises the budget mode to enforce only on a managed project, never over a mode the owner chose (D1542, `config/modeSet`), and not when the caps are missing, because enforce without them halts every run (D6) (`raiseBudgetMode`, `internal/cli/update_budget_mode.go`). No default cap ships; `docs/design/v1.md` shows `per_run_usd: 5` as an example.
- **F5 (Exists).** `accounts add --personal` already stores first and joins second, the safe order. It refuses a pool the caller has not declared.
- **F6 (Rule).** D4382: `accounts add NAME` declares a project account, behind the admin gate (`accessGateProject`), in a pool of one with the project principal. The flip moves that to `--shared`; D4382's shape is unchanged under it.
- **F7 (Gap).** These messages name `accounts add` for a project account and gain `--shared`: `internal/cli/accounts_switch.go`, `internal/cli/creds.go`, `internal/cli/initsecrets.go`, `internal/cli/update_routing_migrate.go` (`routingNoAccountWarn`), `internal/cli/accounts_managed.go`, `internal/cli/doctor.go`. In `internal/cli/workspace_project_status.go` the account is a member's own ("on X's own machine"), and the message keeps its form.
- **F8 (Gap).** The service has no route that lists or deletes a person's pools. Only declare (`/v1/pool/personal`) and get (`/v1/pool/personal/get`) exist.
- **F9 (Gap).** A personal pool named like a published pool is refused (`poolHeldByNode`). Reserving `mine` must not make the loader refuse an existing config (HARD RULE: `update` converges an installation as it is).
- **F10 (Wrong, after the change).** Doctor's `routing-launcher-pool` check (`doctorRoutingLauncherPoolChecks`) warns when a chain names `launcher-pool` and the project declares no pool. Once personal pools exist, that premise is false.
- **F11 (Gap).** The launching CLI cannot see a person's pools; the service can. The refusal for "two or more pools, no designation" (D4762) belongs at the slip grant (`internal/credsvc/slip.go`), whose answer the CLI prints.
- **F12 (Gap).** A pool with no members resolves to none (D3180). Point 1 must say whether it counts.
- **F13 (Rule).** Pinned and generated text moves with the flags: `website/content/cli-reference.md` (generated, `go run ./ee/clidoc`), `scripts/live-checks/lib/fugaro-surface.tsv` (generated), `plugin/skills/setup/SKILL.md`, `plugin/skills/setup/reference/decisions.md`, `docs/project-claude-accounts.md`, `docs/model-credentials-routing/contract-pools.md` (the designation section), `SECURITY.md` and `website/content/security.md` (the personal-pool paragraph).

## Decisions

| # | Question | Answer |
| --- | --- | --- |
| D4760 | Does a person's only personal pool serve their runs with no designation (spec point 1, F1)? | **Yes** (2026-12-21, the spec). With no designation and no `--pool`, a person with exactly one personal pool in this project is served from it. A designation, or `--pool`, still wins. |
| D4761 | The default personal pool's name (spec point 3) | **`mine`** (2026-12-21, recommended). Reserved: no write path creates a shared pool of that name (R6). |
| D4762 | Two or more personal pools, no designation, no `--pool` | **Refused at launch** (2026-12-21, recommended), with one line naming `fugaro accounts pool designate POOL`. Never a silent fall-through to a paid source. |
| D4763 | No chain names `launcher-pool` on most projects (F2) | **`update` puts `launcher-pool` first in every Claude chain that lacks it** (2026-12-21, *not the recommendation*, which was: the table stays the admin's, and `accounts add` names the fix). |
| D4764 | D4763 trips R17 on a chain that pays (F3) | **Insert, and enforce the budget** (2026-12-21, *not the recommendation*, which was: insert only where R17 already allows). |
| D4765 | The per-run cap `update` writes where none is set | **$5** (2026-12-21, recommended). |
| D4766 | A budget mode or cap the owner chose (D1542) | **Kept; skip the insert** on a chain where it would trip R17, with one line naming the cause and the fix (2026-12-21, recommended). |
| D4767 | No route removes a personal pool (F8) | **Add `/v1/pool/personal/rm`**, keyed on the verified subject. `accounts pool rm NAME` is personal by default (2026-12-21, recommended). |
| D4768 | `accounts pool ls` shows only shared pools (F8) | **It shows the caller's own too**, through a new `/v1/pool/personal/list` (names, rules and members, never a value). `--json` gains `personal: true` on those pools, a new field (2026-12-21, recommended). |
| D4769 | Enforce needs daily caps too (F4, D6) | **`update` writes default daily caps where they are unset: $50/day global and $20/day as the per-repository default** (2026-12-21, *not the recommendation*, which was: skip unless the caps are set). |

## Resolutions (one defensible answer each)

- **R1. The count (F12).** "Exactly one" counts the person's personal pools in this project that hold at least one member. An empty pool is none (D3180).
- **R2. Order of the lookup.** `--pool`, then the designation, then the sole personal pool (D4760), then none. A designation of a shared pool still wins over a personal pool.
- **R3. Where the D4762 refusal lives (F11).** In the slip grant, when the grant's sources include `launcher-pool`, the grant names no pool, the caller has no designation for this project and has two or more non-empty personal pools. A resume and an orchestrator reissue carry their pool and are never refused by it (D3191).
- **R4. The flip (spec point 2, D4761).** `accounts add NAME` stores the token in the caller's own container and joins pool `--pool`, which defaults to `mine`; the pool is created with `NAME` as its one member if it is missing (rule `failover`). `accounts pool add NAME [MEMBER...]` and `accounts pool rm NAME` are personal by default. `--shared` selects today's config behaviour, unchanged (D4382). `--personal` is removed (A3).
- **R5. Refused without `--shared`.** On `accounts add`: `--type`, `--ask`, `--yes`. On `accounts pool add`: `--owner`, `--allow-user`, `--strategy`, `--layer`, `--service-account`. Each refusal is one line: "`<flag>` is for a shared pool: add `--shared`".
- **R6. `mine` is reserved on write (F9).** `accounts pool add mine --shared`, `accounts add mine --shared` (its pool of one) and `accounts add X --shared --pool mine` are refused. The loader still loads a config that already has one. While such a published pool exists, a personal `mine` is refused by `poolHeldByNode`, and the refusal names the rename.
- **R7. Messages (F7).** Each message that names `accounts add` for a project account gains `--shared`.
- **R8. Doctor (F10).** `routing-launcher-pool` is retired: doctor reads no personal pool, so it cannot tell "nobody has a pool".
- **R9. Which chains are Claude chains (D4763).** An entry whose chain has an `anthropic` or `pool` source and no `launcher-pool`. `launcher-pool` goes first. An entry whose chain is only `provider` or `vertex` sources is left as it is.
- **R10. When the insert enforces (D4764–D4766, D4769).** If inserting would trip R17 and the budget is not enforcing: on a managed project whose mode no owner chose, `update` writes `enforce`, `per_run_usd: 5` where unset, and the daily caps of D4769 where unset, then inserts. Each of the three writes prints one line, and the caps written also go in the update summary's To do (R13). On a project whose mode an owner chose, or one that is not managed (the gate `raiseBudgetMode` already uses), the insert is skipped for that entry, with one line naming the fix. Nothing here may fail `update`.
- **R11. No stored data migrates.** Designations and personal pools keep their shape. Three things are new: two service routes, which an older CLI never calls, and one JSON field.
- **R13. The caps are conspicuous (owner, 2026-12-21).** When `update` writes any cap, its end summary carries a To do item (`r.owe`) that names each figure written and the command to change it, e.g. `budget now enforces $5/run, $50/day, $20/day per repo (set by update): change with fugaro budget set`. It shows on every update until an owner sets the caps themselves. The release note's `### For operators` entry leads with the same figures.
- **R12. Security.** The implicit pool is read under the verified subject on the slip, as a designation is, so no run can draw on another person's pool. The two new routes key on the caller's verified subject and carry no owner field. All credentials-service work is on a security path and lands only on the owner's word.

## Open tensions and items

- **T1 (D4763 + D4769 against D1542's spirit).** `update` now writes budget caps nobody typed. D4766 keeps a chosen mode, but a project whose mode was seeded and never chosen gets $50/day global, $20/day per repository and $5 per run. A busy project can hit them and halt runs. Recorded as the owner's answer. Made conspicuous, not removed (R13): the update summary's To do names the figures until an owner sets them.

## UNVERIFIED

- **U1.** R17 reads the published policy's `budget.mode` and `budget.per_run_usd` (`projectpolicy.Policy.Checks`), while `raiseBudgetMode` writes the database's `config/mode`. Whether those are one setting is unchecked: B1's first step settles it, and R10 writes whichever R17 reads plus whichever enforcement reads.
- **U2.** R9's "Claude chain" test against a project that routes a Claude model only through `vertex`. Settled by U1's reader in B1.
