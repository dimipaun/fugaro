# Reconciliation: pool management

Checked against `origin/integration/0.50.0` at `d3bb34439d`, 2026-12-25, not `main`: the pool commands this changes (#6803, #6808, #6814) are only there. Nothing was run; every finding was read in the code. It wins over [spec.md](spec.md).

One capability, so no capability map.

## Assumptions

- A1. "Account" means any pool member: a subscription token or a key credential.
- A2. "Live runs may use it" is judged from what the credentials service recorded for a run (its slip), not only from the account that serves it now.
- A3. An agent's session may run the shared commands (D3425) and is refused for a person's own pools, as today. The shared rename is the exception (D5136).

## Findings

| # | Class | Finding | Consequence |
| --- | --- | --- | --- |
| F1 | Rule | `config.ValidatePools` refuses a pool with no member. The local config's loader, both publishes and the read of the published policy all call it, and that read refuses the **whole** policy. | D5124 |
| F2 | Exists | The service already treats an empty pool as "nothing here" and goes to the next source: `launcherPools.LauncherPool`, `personalPoolRef`, `planSources`. | No service change for serving |
| F3 | Exists | `effortHold` already answers "may this reach the published policy yet": it names a catalog image or a credentials service of an older release, and an unknown release is not older. | D5124 reuses it |
| F4 | Gap | A pool may share a credential's name only while that credential is its one member (`PoolMayTakeItsOnlyMembersName`), and `accounts add` writes such pools. Emptying one by a move would make the config unreadable. | D5125 |
| F5 | Rule | A token in no pool is a problem, not a warning (`loneSubscriptionProblems`, D3176). `routing.Problems` already returns warnings, and nothing uses them today. | D5126 |
| F6 | Gap | A route to an empty pool is refused as `no_reach` (`poolReaches`), and a craft whose access names one is refused by `craftAccessRefusal`. | D5126 |
| F7 | Gap | `craft.Access.check` refuses to hand a run a pool with no member. | The launch warns first (D5127, amended) |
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
| F18 | Gap | With F5 a warning, the command `accounts switch` prints for a pooled account is no longer refused. But `accounts add` names a pool after its account, and `accountsSwitchRefusals` first refuses any FROM that is a pool's name, the emptied pool's too. | An empty pool is left out of that refusal, and the hint is `pool rm POOL FROM --shared`; closes #6830 |
| F19 | Gap | A token contributed through the intake carries the pool's name in a label (`LabelPoolContributions`). Nothing in the credentials service serves from it. | D5132 |
| F20 | Rule | An empty pool reaches the published policy before a job started on an older image ends. | Accepted by the owner: an update is required (D5124). Stated limit: a teammate's older CLI refuses the policy too, until they upgrade |
| F21 | Gap | The database keeps no empty list: a published `members: []` reads back with no `members`, so every later publish would see a change. `yamledit.UpsertSeqItemListByKey` refuses an empty list too. | D5134 |
| F22 | Gap | `accountsRmPublishable` refuses an account only the published policy types by reading the "in no pool" problem (`strandedToken`). As a warning, that problem no longer refuses, and the token would be deleted. | D5131 |
| F23 | Rule | The live registry is not evidence that a run is live: a run writes it itself. The service reads the write-once outcome instead (`Authenticator.checkLive`). | D5122 |
| F24 | Gap | A published pool's name hides a person's own pool of that name (`poolHeldByNode`). A designation does not say which of the two it names. | D5128 |
| F25 | Gap | A `launcher-pool` route names no pool, so emptying a designated pool moves its runs with nothing naming it. | D5133 |
| F26 | Gap | The policy stage always runs under the effort hold (`effortHeldInUpdate`), at every door, so that value cannot say whether an empty pool may be published. | D5135 |
| F28 | Gap | A publish fills a pool's owner, users, `legacy_open`, rule, principal and threshold from the published pool of the same name (`publishedCraftPools`, `modelRoutingForPublish`). A new name has none, so it would serve nobody. | D5128 |
| F29 | Gap | `publishedCraftPools` carries the owner only for a pool that is not the project's own (`!sharedByProject`). The strategy is lost for every pool. | D5121 |
| F30 | Gap | `fugaro update` publishes craft efforts in a stage of their own after the images move (`effortPublishStage`). A held empty pool has no such stage. | D5135 |
| F31 | Rule | Slips and pauses are decoded strictly (`decodeStrict`). A CLI that read them so would refuse a newer service's record. | D5122 |
| F32 | Gap | A dry run of the project document's publish reports a conflict as an ordinary pending change (`publishProjectOnce`). | D5131 |
| F33 | Rule | Pools, routes and crafts also live in the published project document, which an agent's session reads instead of the file. An agent's session cannot publish it (`publishProjectConfig`). | D5128, D5136 |
| F34 | Rule | A publish knows the file is behind by its `policy_generation`. | D5128 |
| F35 | Rule | While the policy publishes a name, a designation of it means the published pool, whoever has a pool of their own by that name (`LauncherPool`). | D5128, D5130 |
| F27 | Rule | The credentials service is the writer of `creds/`; an administrator's write over IAM is accepted (`internal/creds/designation.go`). | D5136 |

## Decisions

| # | Question | Recommendation | Answer |
| --- | --- | --- | --- |
| D5120 | How is one account taken out of a pool? | `pool rm POOL ACCOUNT...`; without an account it removes the pool, as today | 2026-12-25, Dimi: as recommended |
| D5121 | The config states no strategy and the published pool has one: which wins? | The published one, as for the owner | 2026-12-25, Dimi: as recommended. `--strategy failover` is the way back |
| D5122 | Do paused runs block a rename? | Yes, with the runs listed | 2026-12-25, Dimi: as recommended |
| D5136 | May an agent's session rename a shared pool? It also writes other people's designations. | No: the owner's terminal alone. The other shared commands stay open to it | 2026-12-25, Dimi: as recommended |
| D5123 | Which release? | 0.51.0, since 0.50.0 is in UAT | 2026-12-25, Dimi: 0.50.0, everything; not the recommendation |
| D5124 | What of readers that refuse an empty pool? | Publish it only where they do not look | 2026-12-25, Dimi: require an update; not the recommendation. Applied below |
| D5133 | A route's pool becomes empty: what happens? | Allow, warn, and use the next source | 2026-12-25, Dimi: as recommended |

## Resolutions

- **D5120, applied.** `accounts pool rm POOL [ACCOUNT...] [--shared]`. An account the pool does not list is refused, and nothing is written. `pool set` still refuses an empty list; its hint names `pool rm POOL ACCOUNT...`.
- **D5124, applied.** A command that would leave a shared pool empty is refused while `effortHold` gives a reason: "an older release cannot read an empty pool: run `fugaro update` first". A publish of a config that already holds one, written by hand, leaves the published pool as it is and says so in one line. The policy's version does not change: a reader has nothing new to enforce.
- **D5134.** An empty pool has no `members` key, in the file and in the published policy: `config.Pool.Members` becomes `omitempty`, and `yamledit.RemoveSeqItemFieldByKey` writes it. `accounts pool ls --json` keeps its `members: []`.
- **D5125.** An empty pool may keep the name of a credential. Adding a different account to it is refused as today; `pool rename` is the way out, and the refusal names it.
- **D5126.** `routing.Problems` returns three things as warnings: a token in no pool, a route to an empty pool, and a table whose route has no other source. A pool that has members, none of which serve the model, is still a problem. `doctor` shows the warnings as warnings.
- **D5127.** A launch is refused when a model it can call has only empty pools to go to: "pool X is empty: add an account". A chain that also names the launcher's pool, a key or another pool that has members is not refused (the launcher's pool: see the last amendment). The same holds for a craft whose access names an empty pool on a project with no routing table.
- **D5127, amended** (owner, 2026-12-25). The launch warns, one line per pool, "pool X is empty: add an account", and goes on; a spare warning is accepted.
- **D5127, amended** (owner, 2026-12-29). A route naming the launcher's pool warns too, where its shared pools are all empty and the launcher has no pool of their own with an account. Where that cannot be read (an agent's session, a failed call) the launch says nothing.
- **D5133, applied.** The warning is one line per route: "pool X is empty: MODEL now uses SOURCE", with "(paid)" for a key or a provider, or "no source is left for MODEL". The routes are the config's, or the published ones when the config states none. It covers a `launcher-pool` route too: "runs served from X by designation now use SOURCE". An edit that empties a person's own pool prints "your pool X is empty: your runs use another source until you add an account".
- **D5122, who may use a pool.** `creds.PoolUsers` finds the runs:
  - Live: a claimed slip inside `Expires()` whose run has no outcome. Paused: a pause with neither `ResumedBy` nor `Cancelled`.
  - The pool is any of a slip's `Pool`, `NamedPool`, `ResolvedPool` and `Sources[].Pool`, or a pause's `Pool` and `ResolvedPool`. A slip that covers `launcher-pool`, or a pause, that names none counts when its launcher designated this pool.
  - It decodes only the fields it needs and skips the ones it does not know. A slip whose path names a run with an outcome, or a run older than any slip's life, is ended and is not decoded. Any other record with a bad value in a needed field refuses the rename, naming the record.
  - The refusal lists each run with its launcher: only a pause's own launcher can cancel it, so somebody else's pause can block a shared rename until it resumes or they cancel it.
  - Stated limits: a run launched and not yet claimed, and one that starts after the check, are not seen.
- **D5128, the shared rename.** Four steps, each skipped when it is already done:
  1. The published policy: OLD becomes NEW wherever it stands in that document (`craft_pools`, `model_routing.pools`, the routes, the crafts' accesses), as one write under the ETag it read, checked by `checkPolicyBytes`. Everything the document holds for the pool goes with it, and nothing else waiting in the file is published there.
  2. The config: the same edit, and the policy's new generation in the same write. Until then the file is behind the policy, so another publish stops instead of adding OLD back (F34).
  3. The project document, with `publishProjectConfig`, which carries the whole file as after any command.
  4. The designations that name OLD, each written conditionally on what was read.
- **D5128, refused before the first write.** Besides D5122's check:
  - NEW is `mine`, or the name of a pool or a credential in the config or the published policy, or of anyone's own pool.
  - The file and the policy both hold OLD and list different members: publish the edit first. A held empty pool is this case, and the refusal says to run `fugaro update`.
  - The project document's dry run finds a conflict (F32).
- **D5128, a rerun.** Once the policy holds NEW and not OLD, the check for runs is not made again: the runs that would use OLD are the ones the rest of the rename repairs. NEW is this rename's own when the file's OLD has the same members, or the file holds NEW and not OLD; otherwise it is a taken name. A rerun that finds nothing left to do, and no designation to move, says there is no pool OLD.
- **D5128, whose designation.** One that names OLD means the published pool (F35), so it moves, whoever has a pool of their own named OLD. Two exceptions leave it alone, with a line saying how many: a pool the policy never held, and a rerun that finds the file already renamed, where a person with their own pool OLD may have designated that one since.
- **D5128, stated limits.**
  - Between steps 1 and 4 a new run of a designating person finds no pool and uses the next source.
  - A config on another machine still says OLD until it takes the project document. The command prints one line saying so.
  - A designation left from an older pool named OLD moves too.
  - A repository's `fugaro.yaml` that names OLD in a craft's access is not edited: the command prints one line saying so.
- **D5136, applied.** The shared rename writes other people's designations with the administrator's own database access, so an agent's session is refused it. Such a session could not finish step 3 either (F33).
- **D5135.** The empty pool has its own hold, carried on the config beside the effort's (`localcfg.Config`). `fugaro update` sets it for its policy stage, since the images move after; every other door asks `emptyPoolHold`. A publish that nobody asked for holds.
  - While a pool is held, a credential it lists stays published with it, and its removal stays recorded in the file. So `accounts rm --no-apply`, then an upgrade, never leaves a published pool that lists an undefined credential.
  - `fugaro update` then publishes the held pools and those removals in `effortPublishStage`, after the images and the service moved. An agent's session publishes them too; the efforts stay the owner's.
- **D5129.** With no terminal, a publish carries every pool the command line names, and a rename's own write is whole by itself (D5128). Anything else waiting in the file stays out, as today.
- **Move.** `--from` may be left out when one pool lists the account; otherwise it is refused, naming the pools. A TO that does not exist is refused, naming `pool add`. An account already in TO only leaves FROM. The rule that a pool stays on one half of a run is asked of TO. A pool only the published policy holds is refused, in a move and in `rm POOL ACCOUNT`, by `nodeOnlyPoolRefusal`, as `accounts rm` does today.
- **D5130.** One new route, `POST /v1/pool/personal/edit`, takes one of `add`, `remove`, `rename` and `move`. The service reads the caller's own records, applies the edit and writes conditionally on what it read, with the three attempts the store already makes. Every edit is one conditional write of the person's `creds/personal_pools/<id>` node, and it carries the other records as the bytes that were read, the unreadable ones included. The service makes D5122's check before a rename.
  - A rename of a designated pool keeps D4768: write NEW beside OLD, move the designation, drop OLD. A repeat of the call finishes one that stopped: NEW is its own leftover when it has OLD's members and rule and the designation names OLD or NEW, and is otherwise a taken name, which `pool rm` clears.
  - An undesignated pool is renamed in one write. The designation is read again after it, and moved if it names OLD by then.
  - `add` creates a pool that is missing, with at least one member; with `Rule` alone it changes a pool that exists. `move` names both pools, and the CLI works out a `--from` left out from the caller's list. A published name is refused as the name joined or taken, never as the one left, so a hidden pool can be renamed. Its rename leaves the designation, which means the published pool (F35), and asks nothing about runs.
  - The old routes stay: a CLI of the release before still calls them. A service without the route answers 404, which the CLI already turns into "run `fugaro update`".
- **D5131.** Before `accounts rm` deletes anything it also asks: a dry run of the project document's publish, whose result now says when it is a conflict (F32), `settlePublishedCatalog` and then `installOptions` on the config it would write, as `accountsAddRunStages` does, and, with no terminal, whether the publish would need a confirmation. A published craft whose access names the account, and that this config does not state, is refused, naming `fugaro accounts craft rm CRAFT`. An account the published policy types and this config does not is refused by asking that, not by the "in no pool" problem (F22).
- **D5131, amended (owner, 2026-12-25).** "Does not state" is judged on the config `rm` would write: a craft that states a model and `access` naming the account is refused too.
- **`accounts rm` and pools.** It empties a pool and keeps it. The pool is not recorded in `node_removals`, and a craft whose access names the pool is left alone.
- **D5132.** A rename does not relabel contributed tokens. The help says a contributor withdraws under the old name and an admin marks the renamed pool again.

## Open tensions

- D5123 puts a new service route and a new policy shape into a release in UAT. Nothing here depends on that choice: every task can land on the next integration branch instead.

## Open items

- The fixes of review round 3 were checked against the code by their author, not by a fourth reviewer: D5128's four steps, F32 to F35 and `creds.PoolUser`.

## UNVERIFIED

- U1. That the operator who may publish the policy can also read `creds/slips`, `creds/pauses`, `creds/personal_pools` and `outcomes`, and write `creds/designations`. The task that builds the check settles it against the fakes' rules; the live check settles it for real.
- U2. How a run already started on an older image behaves when an empty pool is published under it. D5124 accepts the outcome.
- U3. That a craft's retired access that names an empty pool does not stop a run the routing table can serve (F7). T5 has a test for it.
