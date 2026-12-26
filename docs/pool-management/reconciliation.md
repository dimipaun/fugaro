# Reconciliation: pool management

Checked against `origin/integration/0.50.0` at `d3bb34439d`, 2026-12-25, not `main`: the pool commands this changes (#6803, #6808, #6814) are only there. Nothing was run; every finding was read in the code. It wins over [spec.md](spec.md).

One capability, so no capability map.

## Assumptions

- A1. "Account" means any pool member: a subscription token or a key credential.
- A2. "Live runs may use it" is judged from what the credentials service recorded for a run (its slip), not only from the account that serves it now.
- A3. An agent's session may run the shared commands (D3425) and is refused for a person's own pools, as today.
- A4. A pool's own name is unique only inside its kind: the shared pools and the credentials of one config, or one person's pools.

## Findings

| # | Class | Finding | Consequence |
| --- | --- | --- | --- |
| F1 | Rule | `config.ValidatePools` refuses a pool with no member. The local config's loader, both publishes and the read of the published policy all call it, and that read refuses the **whole** policy. | D5124 |
| F2 | Exists | The service already treats an empty pool as "nothing here" and goes to the next source: `launcherPools.LauncherPool`, `personalPoolRef`, `planSources`. | No service change for serving |
| F3 | Exists | `effortHold` already answers "may this reach the published policy yet": it names a catalog image or a credentials service of an older release, and an unknown release is not older. | D5124 reuses it |
| F4 | Gap | A pool may share a credential's name only while that credential is its one member (`PoolMayTakeItsOnlyMembersName`), and `accounts add` writes such pools. Emptying one by a move would make the config unreadable. | D5125 |
| F5 | Rule | A token in no pool is a problem, not a warning (`loneSubscriptionProblems`, D3176). `routing.Problems` already returns warnings, and nothing uses them today. | D5126 |
| F6 | Gap | A route to an empty pool is refused as `no_reach` (`poolReaches`), and a craft whose access names one is refused by `craftAccessRefusal`. | D5126 |
| F7 | Gap | `craft.Access.check` refuses to hand a run a pool with no member. | The launch refuses first (D5127) |
| F8 | Wrong | The spec updates "the person's designation". **Every** person who designated a shared pool has a record naming it (`creds/designations`). | D5128 |
| F9 | Gap | A slip covers a pool by its name (`grantCovers`). After a rename its run skips the pool and can go to a paid key. A run whose launcher only designated the pool has no name in its slip. | D5122, D5128 |
| F10 | Gap | A paused run stores the pool's name (`creds.Pause.Pool`, `ResolvedPool`) and resolves it when it resumes. | D5122 |
| F11 | Gap | `ownEdit` publishes one named pool (`namedPool`) when there is no terminal. A move changes two pools, and a rename changes a pool, the routes and the crafts. | D5129 |
| F12 | Exists | A member list written on one line (`members: [a, b]`) is refused by `yamledit.UpsertSeqItemListByKey`, before anything is written. | The new commands refuse it too |
| F13 | Gap | A person's pool is written whole: `writePersonalPool` compares with the value it reads itself, not with the one the CLI read. This is #6832. | D5130 |
| F14 | Exists | `removePersonalPool` already drops a pool and its designation in one patch, but the patch is not conditional on what was read. | D5130 |
| F15 | Gap | #6828: the check in `accountsRmPublishable` stops at the policy stage's plan. `publishDocument`, `installOptions` and the no-terminal confirmation come after the delete. `publishProjectConfig` has a dry run. | D5131 |
| F16 | Gap | #6829: `nodeOnlyPoolRefusal` reads the published pools and not the published crafts. `publishedCrafts` keeps a published access this file does not state. | D5131 |
| F17 | Gap | #6827: `publishedCraftPools` carries over the owner and the allowed users, not the strategy. | D5121 |
| F18 | Exists | With F5 a warning, the command `accounts switch` prints for a pooled account is no longer refused. For the last member it prints `pool set` with TO in its place. | It prints `pool rm POOL FROM --shared`; closes #6830 |
| F19 | Gap | A token contributed through the intake carries the pool's name in a label (`LabelPoolContributions`). Nothing in the credentials service serves from it. | D5132 |
| F20 | Rule | An empty pool reaches the published policy before a job started on an older image ends. | Accepted by the owner: an update is required (D5124) |
| F21 | Gap | The database keeps no empty list: a published `members: []` reads back with no `members`, so every later publish would see a change. `yamledit.UpsertSeqItemListByKey` refuses an empty list too. | D5134 |

## Decisions

| # | Question | Recommendation | Answer |
| --- | --- | --- | --- |
| D5120 | How is one account taken out of a pool? | `pool rm POOL ACCOUNT...`; without an account it removes the pool, as today | 2026-12-25, Dimi: as recommended |
| D5121 | The config states no strategy and the published pool has one: which wins? | The published one, as for the owner | 2026-12-25, Dimi: as recommended. `--strategy failover` is the way back |
| D5122 | Do paused runs block a rename? | Yes, with the runs listed | 2026-12-25, Dimi: as recommended |
| D5123 | Which release? | 0.51.0, since 0.50.0 is in UAT | 2026-12-25, Dimi: 0.50.0, everything; not the recommendation |
| D5124 | What of readers that refuse an empty pool? | Publish it only where they do not look | 2026-12-25, Dimi: require an update; not the recommendation. Applied below |
| D5133 | A route's pool becomes empty: what happens? | Allow, warn, and use the next source | 2026-12-25, Dimi: as recommended |

## Resolutions

- **D5120, applied.** `accounts pool rm POOL [ACCOUNT...] [--shared]`. An account the pool does not list is refused, and nothing is written. `pool set` still refuses an empty list; its hint names `pool rm POOL ACCOUNT...`.
- **D5124, applied.** A command that would leave a shared pool empty is refused while `effortHold` gives a reason: "an older release cannot read an empty pool: run `fugaro update` first". A publish of a config that already holds one, written by hand, leaves the published pool as it is and says so in one line. The policy's version does not change: a reader has nothing new to enforce.
- **D5134.** An empty pool has no `members` key, in the file and in the published policy: `config.Pool.Members` becomes `omitempty`, and `yamledit.RemoveSeqItemFieldByKey` writes it. `accounts pool ls --json` keeps its `members: []`.
- **D5125.** An empty pool may keep the name of a credential. Adding a different account to it is refused as today; `pool rename` is the way out, and the refusal names it.
- **D5126.** `routing.Problems` returns three things as warnings: a token in no pool, a route to an empty pool, and a table whose route has no other source. A pool that has members, none of which serve the model, is still a problem. `doctor` shows the warnings as warnings.
- **D5127.** A launch is refused when a model it can call has only empty pools to go to: "pool X is empty: add an account". A chain that also names the launcher's pool, a key or another pool that has members is not refused. The same holds for a craft whose access names an empty pool on a project with no routing table.
- **D5133, applied.** The warning is one line per route: "pool X is empty: MODEL now uses SOURCE", with "(paid)" for a key or a provider, or "no source is left for MODEL".
- **D5122 and D5128, the rename.** A run "may use" a pool when it is live or paused and its slip or pause names the pool, or when its slip covers the launcher's pool, names none, and its launcher designated this one. Live means a fresh registry entry; the slip gives the pool. The order is: check, write the config, publish, then move every designation that names OLD to NEW, each conditional on what was read. A failure after the publish prints the same command, which finishes the job when it finds NEW there and OLD gone. A caller who cannot read `creds/` is refused before anything is written.
  - Stated limit, as for `accounts rm`: a run that starts after the check is not seen.
  - NEW may not be the name of a pool, of a credential or `mine`. A repository's `fugaro.yaml` that names OLD in a craft's access is not edited: the command prints one line saying so.
- **D5129.** With no terminal, a publish carries every pool the command line names, and the routes and crafts a rename rewrites. Anything else waiting in the file stays out, as today.
- **Move.** `--from` may be left out when one pool lists the account; otherwise it is refused, naming the pools. A TO that does not exist is refused, naming `pool add`. An account already in TO only leaves FROM. The rule that a pool stays on one half of a run is asked of TO.
- **D5130.** One new route, `POST /v1/pool/personal/edit`, takes one of `add`, `remove`, `rename` and `move`. The service reads the caller's own records, applies the edit and writes conditionally on what it read, with the three attempts the store already makes. Rename and move touch several records, so they are one conditional write of the person's `creds/personal_pools/<id>` node. A rename then moves the designation; if that fails, the answer says so and the same call finishes it. The service makes D5122's check for a person's own pool. The old routes stay: a CLI of the release before still calls them. A service without the route answers 404, which the CLI already turns into "run `fugaro update`".
- **D5131.** Before `accounts rm` deletes anything it also asks: a dry run of the project document's publish, `installOptions` on the config it would write, and, with no terminal, whether the publish would need a confirmation. A published craft whose access names the account, and that this config does not state, is refused, naming `fugaro accounts craft set CRAFT --access NAME`.
- **`accounts rm` and pools.** It empties a pool and keeps it. The pool is not recorded in `node_removals`, and a craft whose access names the pool is left alone.
- **D5132.** A rename does not relabel contributed tokens. The help says a contributor withdraws under the old name and an admin marks the renamed pool again.

## Open tensions

- D5123 puts a new service route and a new policy shape into a release in UAT. Nothing here depends on that choice: every task can land on the next integration branch instead.

## Open items

None.

## UNVERIFIED

- U1. That the operator who may publish the policy can also read and write `creds/slips`, `creds/pauses` and `creds/designations`. The task that builds the check settles it against the fakes' rules; the live check settles it for real.
- U2. How a run already started on an older image behaves when an empty pool is published under it. D5124 accepts the outcome.
- U3. That a craft's retired access that names an empty pool does not stop a run the routing table can serve (F7). T5 has a test for it.
