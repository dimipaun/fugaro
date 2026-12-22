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
- **F7 (Gap).** These messages name `accounts add` for a project account and gain `--shared`: `internal/cli/accounts_switch.go`, `internal/cli/creds.go`, `internal/cli/initsecrets.go`, `internal/cli/update_routing_migrate.go` (`routingNoAccountWarn`), `internal/cli/accounts_managed.go`, `internal/cli/doctor.go`. `internal/cli/workspace_project_status.go` names a project account of the member's own project, so it gains `--shared` too (*corrected in review round 1*). Round 1 also found: `accounts_rm.go`, `accounts_switch.go` (three lines), `accounts_craft.go`, `accounts_pool.go`, `doctor_routing.go`, the writers registry `writers_pools.go`, and the command descriptions in `root.go` and `report_exempt.go`.
- **F8 (Gap).** The service has no route that lists or deletes a person's pools. Only declare (`/v1/pool/personal`) and get (`/v1/pool/personal/get`) exist.
- **F9 (Gap).** A personal pool named like a published pool is refused (`poolHeldByNode`). Reserving `mine` must not make the loader refuse an existing config (HARD RULE: `update` converges an installation as it is).
- **F10 (Wrong, after the change).** Doctor's `routing-launcher-pool` check (`doctorRoutingLauncherPoolChecks`) warns when a chain names `launcher-pool` and the project declares no pool. Once personal pools exist, that premise is false.
- **F11 (Gap).** The launching CLI cannot see a person's pools; the service can. The refusal for "two or more pools, no designation" (D4762) belongs at the slip grant (`internal/credsvc/slip.go`), whose answer the CLI prints.
- **F12 (Gap).** A pool with no members resolves to none (D3180). Point 1 must say whether it counts.
- **F13 (Rule).** Pinned and generated text moves with the flags: `website/content/cli-reference.md` (generated, `go run ./ee/clidoc`), `scripts/live-checks/lib/fugaro-surface.tsv` (generated), `plugin/skills/setup/SKILL.md`, `plugin/skills/setup/reference/decisions.md`, `docs/project-claude-accounts.md`, `docs/model-credentials-routing/contract-pools.md` (the designation section), `SECURITY.md` and `website/content/security.md` (the personal-pool paragraph).

- **F14 (Wrong, review round 1).** The routing table is computed before the publish (`routingMigrationFor`, called early in `internal/cli/init_stages.go`); `raiseBudgetMode` is a tail step after it. An insert or a budget write at the tail reaches the published node only on the next update.
- **F15 (Wrong, review round 1).** `grantPool` (`internal/credsvc/slip.go`) refuses a `named_pool` that is not published (`errGrantNoPool`), so `fugaro run --pool <your own pool>` is refused today. A pre-existing gap; see O1.
- **F16 (Gap, review round 1).** `chainSourceReachesVertex` (`internal/infra/chain_spec.go`) answers true for any `launcher-pool` source, so D4763's insert would enable the Vertex API and the service's Vertex permission on every installation.
- **F17 (Gap, review round 1).** The pool is resolved per model call, not at the grant. A second pool added mid-run, read at call time, must not silently send the call to a paid source (D4762).
- **F18 (Gap, review round 1).** S1's new path skips `poolHeldByNode`: a personal pool named like a pool published later would be served the published pool's members (`chain.go` re-resolves by name).
- **F19 (Gap, review round 1).** The new routes must be listed in `aheadOfTheSharedParse` (`internal/credsvc/scope_installation.go`), or the shared parse refuses them.
- **F20 (Gap, review round 1).** The console draws a row for every pool in `pools` (`console/src/renderer/manage/kinds/pools.ts`); personal pools in that array would show as project pools.
- **F21 (Rule, review round 1).** R17 reads the published `budget` (`lc.Budget`, `projectpolicy.Policy.Checks`); enforcement reads the database's `config/mode` and caps. Settles U1: B1 writes both.

- **F22 (Gap, review round 2).** The walk flags a call `fallback` when its source is not index 0 of the chain (`chainServed`, `planSources`' `i == 0`, `internal/credsvc/chain.go`). With `launcher-pool` first, every call by a launcher with no pool would be counted as a fallback in the gateway's `fallbackUSD`, the run's stage flags and the console.
- **F23 (Gap, review round 2).** The slip stores only `NamedPool`; the walk resolves the pool again at every call. A run served from the sole pool whose launcher adds a second pool mid-run, or a paused run resumed later, would be refused by R3a.
- **F24 (Gap, review round 2).** Only the mode has a who-set record (`config/modeSet`, `budget.PathModeSet`); the caps have none, and `r.owe` lives for one update. R13's "until an owner sets them" needs a record.
- **F25 (Wrong, review round 2).** R9 as written counts any `pool` chain as Claude's, so a provider pool for a non-Claude model would get `launcher-pool` and offer a person's subscription for it (`spellingFor` answers any model for `launcher-pool`).

## Decisions

| # | Question | Answer |
| --- | --- | --- |
| D4760 | Does a person's only personal pool serve their runs with no designation (spec point 1, F1)? | **Yes** (2026-12-21, the spec). With no designation and no `--pool`, a person with exactly one personal pool in this project is served from it. A designation, or `--pool`, still wins. |
| D4761 | The default personal pool's name (spec point 3) | **`mine`** (2026-12-21, recommended). Reserved: no write path creates a shared pool of that name (R6). |
| D4762 | Two or more personal pools, no designation, no `--pool` | **Refused at launch** (2026-12-21, recommended), with one line naming `fugaro accounts pool designate POOL` (not `--pool`: F15). Never a silent fall-through to a paid source. |
| D4763 | No chain names `launcher-pool` on most projects (F2) | **`update` puts `launcher-pool` first in every Claude chain that lacks it** (2026-12-21, *not the recommendation*, which was: the table stays the admin's, and `accounts add` names the fix). |
| D4764 | D4763 trips R17 on a chain that pays (F3) | **Insert, and enforce the budget** (2026-12-21, *not the recommendation*, which was: insert only where R17 already allows). |
| D4765 | The per-run cap `update` writes where none is set | **$5** (2026-12-21, recommended). |
| D4766 | A budget mode or cap the owner chose (D1542) | **Kept; skip the insert** on a chain where it would trip R17, with one line naming the cause and the fix (2026-12-21, recommended). |
| D4767 | No route removes a personal pool (F8) | **Add `/v1/pool/personal/rm`**, keyed on the verified subject. `accounts pool rm NAME` is personal by default (2026-12-21, recommended). |
| D4768 | `accounts pool ls` shows only shared pools (F8) | **It shows the caller's own too**, through a new `/v1/pool/personal/list` (names, rules and members, never a value) (2026-12-21, recommended). *Amended after review (F20):* `--json` carries them in a new top-level array `personal_pools`, not in `pools` with a `personal` flag, so a console that ignores the new key never draws them as project pools. |
| D4770 | A run's pool changes under it when its launcher adds a second pool (F23) | **Pin the pool in the slip** (2026-12-21, recommended): the grant records the pool it resolved as a new slip field; later calls and a resume use it. A slip without the field keeps today's per-call lookup. |
| D4769 | Enforce needs daily caps too (F4, D6) | **`update` writes default daily caps where they are unset: $50/day global and $20/day as the per-repository default** (2026-12-21, *not the recommendation*, which was: skip unless the caps are set). |

## Resolutions (one defensible answer each)

- **R1. The count (F12).** "Exactly one" counts the person's personal pools in this project that hold at least one member. An empty pool is none (D3180).
- **R2. Order of the lookup.** `--pool`, then the designation, then the sole personal pool (D4760), then none. A designation of a shared pool still wins over a personal pool. A designation that resolves to nothing stays none, as today; it does not fall through to the sole pool, so an explicit choice is never second-guessed.
- **R3a. At call time (F17).** If the per-call lookup finds no designation and two or more non-empty pools, the call is refused with the same line, never a fall-through to a paid source. A record that does not decode counts as a pool and is never served, so a bad record cannot shrink the count to one.
- **R3b. The pinned pool (D4770; amended after review round 3).** The grant writes `resolved_pool` in `SlipChain` (beside `named_pool`) only when it resolved the sole personal pool (D4760); a designation is still read per call, as today. The walk serves a pinned pool through `LauncherPool`'s named path, so `poolHeldByNode` and the owner check apply (R8a). A pause records it in `creds.Pause` beside `Pool`, and the resume grant re-pins it (D3191). R3a applies only to a slip with no pin. D4770 is the plan's "ask first" on the slip's shape, answered.
- **R3c. Fallback means what it meant (F22; amended after review round 3).** One definition: `first` is the first source of the chain that is not a `launcher-pool` source that is either not covered by the grant or resolved no pool for this launcher. Other sources are unchanged. A person whose own pool is exhausted and who goes to the key is still a fallback.
- **R3. Where the D4762 refusal lives (F11).** In the slip grant, when the grant's sources include `launcher-pool`, the grant names no pool, the caller has no designation for this project and has two or more non-empty personal pools. A resume and an orchestrator reissue carry their pool and are never refused by it (D3191).
- **R4. The flip (spec point 2, D4761).** `accounts add NAME` stores the token in the caller's own container and joins pool `--pool`, which defaults to `mine`; the pool is created with `NAME` as its one member if it is missing (rule `failover`). `accounts pool add NAME [MEMBER...]` and `accounts pool rm NAME` are personal by default. `--shared` selects today's config behaviour, unchanged (D4382). `--personal` is removed (A3).
- **R5. Refused without `--shared`.** On `accounts add`: `--type`, `--ask`, `--yes`. On `accounts pool add`: `--owner`, `--allow-user`, `--strategy`, `--layer`, `--service-account`. On `accounts pool rm`: `--layer`. The other pool subcommands (`rule`, `rm-member`) stay shared and say so in their help. Each refusal is one line: "`<flag>` is for a shared pool: add `--shared`".
- **R6. `mine` is reserved on write (F9).** `accounts pool add mine --shared`, `accounts add mine --shared` (its pool of one) and `accounts add X --shared --pool mine` are refused. The loader still loads a config that already has one. While such a published pool exists, a personal `mine` is refused by `poolHeldByNode`, and the refusal names the rename.
- **R7. Messages (F7).** Each message that names `accounts add` for a project account gains `--shared`.
- **R8. Doctor (F10).** `routing-launcher-pool` is retired: doctor reads no personal pool, so it cannot tell "nobody has a pool".
- **R8a. The sole pool honours `poolHeldByNode` (F18)**: a name the published node holds is never served from a personal record.
- **R9. Which chains are Claude chains (D4763), *amended after review (F25)*.** An entry every model of whose match is a Claude model, and whose chain has no `launcher-pool`. *Amended for O4 (2026-12-21):* `config.IsClaudeModel` asks whether a pattern overlaps `ClaudePatterns` (`PatternsOverlap`), so a catch-all `*` passes it; the test is instead that the match's literal part (the text before its first `*`) starts with `claude-` or `anthropic/` (`ClaudePatterns`, `internal/config/providers.go`). An entry such as `*` is skipped with one line. `launcher-pool` goes first. An entry whose chain is only `provider` or `vertex` sources is left as it is.
- **R10. When the insert enforces (D4764–D4766, D4769).** If inserting would trip R17 and the budget is not enforcing: on a managed project whose mode no owner chose, `update` writes `enforce`, `per_run_usd: 5` where unset, and the daily caps of D4769 where unset, then inserts. Each of the three writes prints one line, and the caps written also go in the update summary's To do (R13). On a project whose mode an owner chose, or one that is not managed (the gate `raiseBudgetMode` already uses), the insert is skipped for that entry, with one line naming the fix. Nothing here may fail `update`.
- **R10a. Before the publish, database first (F14, F21, review round 2).** Before `routingMigrationFor`, in this order: read `config/modeSet` and whether the project is managed (D4766); write `config/mode`, the caps, `config/capsSet = update` and `config/modeSet = update` in one atomic multi-path `Patch` (`rtdb.Client.Patch`), in the one step that raises the mode from not-enforce (a cap is never written alone, since under enforce that would be a raise D1542 fences, and the mode never lands without its caps, which D6 says halts every run); then `lc.Budget`; then the insert. A database write that fails, a project with no budget database yet, an owner's mode, or a `budget.mode` the local config states explicitly skips the insert for that entry with one line naming the cause. Each write says one in-flight line: a running run meets the caps at its next lease and the table at its next call.
- **R13a. Who set the caps (F24).** A new record `config/capsSet` (`update` or `owner`), written with the caps; `fugaro budget set` stamps `owner` on any cap it writes. Each update's tail reads it and keeps R13's To do while it says `update`.
- **R10b. Vertex (F16).** `launcher-pool` reaches Vertex only where a published pool a launcher could designate has a Vertex member; a personal pool never holds one. The insert therefore widens no IAM grant.
- **R11. No stored data migrates.** Designations and personal pools keep their shape. Three things are new: two service routes, which an older CLI never calls, and one JSON field.
- **R13. The caps are conspicuous (owner, 2026-12-21).** When `update` writes any cap, its end summary carries a To do item (`r.owe`) that names each figure written and the command to change it, e.g. `budget now enforces $5/run, $50/day, $20/day per repo (set by update): change with fugaro budget set`. It shows on every update until an owner sets the caps themselves. The release note's `### For operators` entry leads with the same figures.
- **R12a. Agent sessions.** Personal `rm` refuses an agent session, as designate and personal add do (`secretsIntakeRefusal`). `ls` in an agent session skips the personal read with one line: the read needs the person's own ID token, which an agent session is refused for the intake and the service alike. The routes are listed ahead of the shared parse (F19), and refuse every class but a launcher.
- **R12. Security.** The implicit pool is read under the verified subject on the slip, as a designation is, so no run can draw on another person's pool. The two new routes key on the caller's verified subject and carry no owner field. All credentials-service work is on a security path and lands only on the owner's word.

## Open tensions and items

- **O2 (review round 3), settled 2026-12-21.** The pin files are named in L1, L3a and L3b (found by `git grep` of each message); no level-1 task shares one. `internal/cli/apply_enforce_test.go` is run, not edited.
- **O3 (review round 3), answered 2026-12-21: accept the window** (not the recommendation, which was: S2 checks the rollout and delays the pin a release if revisions overlap). During a service rollout, a call an old revision reads with `resolved_pool` may be refused. Accepted as a limit; S2's PR states it, and no test pins it.
- **O4 (review round 3), settled 2026-12-21.** It does not: it tests overlap. R9 is amended to a prefix test.
- **O1 (F15).** `fugaro run --pool <your own pool>` is refused at the grant today. Out of this plan's scope: the plan never sends a person there. Follow-up: #6161, planned in [own-pool-grant](../own-pool-grant/).

- **T1 (D4763 + D4769 against D1542's spirit).** `update` now writes budget caps nobody typed. D4766 keeps a chosen mode, but a project whose mode was seeded and never chosen gets $50/day global, $20/day per repository and $5 per run. A busy project can hit them and halt runs. Recorded as the owner's answer. Made conspicuous, not removed (R13): the update summary's To do names the figures until an owner sets them.

## UNVERIFIED

- **U3 (accepted as O3).** Whether an old service revision still serving during a rollout reads a slip or a pause record carrying `resolved_pool`: both are strict-decoded (CS14), so such a call would be refused for that window. S2 settles it (Cloud Run's traffic shift, or a decode that accepts the one new field) and records the answer.

- **U1 (settled by F21).** R17 reads the published policy's `budget.mode` and `budget.per_run_usd` (`projectpolicy.Policy.Checks`), while `raiseBudgetMode` writes the database's `config/mode`. Whether those are one setting is unchecked: B1's first step settles it, and R10 writes whichever R17 reads plus whichever enforcement reads.
- **U2.** R9's "Claude chain" test against a project that routes a Claude model only through `vertex`. Settled by U1's reader in B1.
