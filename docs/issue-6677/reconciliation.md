# Reconciliation: removing one pool member

Checked against `origin/main` at `673b055b4d`, 2026-12-25. It wins over [spec.md](spec.md).

One capability, so no capability map.

## Assumptions

- A1. "Every pool that keeps other members" means the pools of the project's local config (`pools:`). A person's own pools hold their own containers, which `accounts rm` never touches.
- A2. "Says so, as it already does" means the sentence `accounts rm` prints before it writes.
- A3. The issue's "Ask" is the scope. The comment's deadlock is part of it.

## Findings

| # | Class | Finding | Consequence |
| --- | --- | --- | --- |
| F1 | Exists | `accountsRmPoolMember` splits the pools into emptied (removed with the account) and kept (refused). The refusal is as the issue quotes it. | The kept half becomes a drop |
| F2 | Exists | `accounts pool add` replaces the whole list, shared (`runAccountsPoolAdd`) and own (`runAccountsPoolAddPersonal`). Left with no member, it changes the other fields and keeps the list. | D5090, D5091 |
| F3 | Exists | The deadlock. **Reproduced** in the test rig with a routing table: `pool add` dropping a token is saved, then the publish refuses it ("is in no pool", D3176); `accounts rm` on that saved config then succeeds. | D5092 |
| F4 | Gap | Worse than the issue. **Reproduced**: when the table still names the pool an account empties, `accounts rm` writes the config, **deletes the token's secret**, and only then is the publish refused. The bundle entry goes even earlier (`accountsRmBundle`). | D5092 |
| F5 | Gap | Dropping a member can also break the table: a pool of provider keys can be left with no member that serves a model the table sends to it. Refusing kept pools hides this case today. | D5092 covers it |
| F6 | Gap | `accounts pool rm --shared` has the same trap. **Reproduced**: the config is saved, the publish refuses, and `accounts rm` does not get out of it when the table names the pool. | D5092 |
| F7 | Gap | With no terminal, a publish carries only the command's own edit, and `namedPool.into` copies the pool's **whole** local list to the node. For an `add`, that would also publish members waiting in the file and drop members only the node has. | D5094 |
| F8 | Gap | `accounts switch` refuses an account in a pool and prints `accounts pool add` with the other members (`accountsSwitchRefusals`). Once `add` adds, that line does nothing. For a pool of one it already prints no member at all. | It prints `pool set` with the other members, or with TO for a pool of one |
| F9 | Gap | The settings row `pools.*.members` prints `accounts pool add --shared <pool> <value>` as the way to set the list (`accountsPoolWriters`). | It names `pool set` |
| F10 | Exists | The credentials service takes a person's whole pool on every write (`PersonalPoolRequest`). `accounts add` already reads it, adds a name and sends it back (`personalPoolWithMember`). | No service change |
| F11 | Exists | A member list written on one line (`members: [a, b]`) is refused by `yamledit.UpsertSeqItemListByKey`. | `accounts rm` refuses it too, before it writes anything |
| F12 | Exists | `accounts rm` refuses while a live run is served by the account. A run served by another member keeps going: the pool stays. | Nothing to add |
| F13 | Exists | `accounts pool rm-member` removes a container contributed through the intake, not a config member. | Unchanged |
| F14 | Gap | The publish refuses for more than the routing table. **Reproduced in review**: a project with no published node yet; a pool only the node holds, which still lists the removed account (`publishedCraftPools` keeps it); a node newer than this file (D854). In the first and the last the secret was already deleted. | D5092, amended |

## Decisions

| # | Question | Recommendation | Answer |
| --- | --- | --- | --- |
| D5090 | How is replacing the whole list spelled? | `pool add --replace`: no new command. Alternative: `pool set`, which reads better and costs a command | 2026-12-25, Dimi: `pool set`; not the recommendation |
| D5091 | Do a person's own pools change too? | Yes: one command, one meaning. Alternative: shared only | 2026-12-25, Dimi: as recommended |
| D5092 | Which commands check the publish's rules before they write? | `accounts rm`, `pool add` and `pool rm`. Alternatives: `accounts rm` alone, or none | 2026-12-25, Dimi: as recommended. **Amended after review**: the question spoke of the routing table; F14 shows the publish refuses for other reasons too, so the check is the publish's whole plan. The three commands and "nothing written or deleted" stand. 2026-12-25, Dimi: confirmed as amended |

## Resolutions

- **D5093, `accounts rm`.** It takes the account out of every pool that keeps another member, every occurrence of it, and keeps the order of the rest. The sentence gains ``remove <name> from pools.<pool>.members (keeps <members>)``, one part per pool. A pool it empties goes as today. A kept pool is not recorded in `node_removals`, and a craft whose access names it is left alone.
- **D5090, applied.** `accounts pool set NAME MEMBER... [--shared]` replaces the list of a pool that exists, in the order given.
  - It takes no other flag: `pool add NAME --owner ...` already changes the other fields and keeps the members.
  - A pool that does not exist is refused, naming `pool add`. So is an empty list, naming `pool rm`.
  - An agent's session may run it with `--shared`, as it may run `pool add --shared`, and is refused for its own pools, as today.
- **D5091, applied.** `accounts pool add NAME MEMBER...` appends the members the pool lacks, in the order given, and leaves the rest in place. One already there is not an error. One named twice on the command line is refused, as today. A new pool is created as today. `--allow-user` still states the whole list of people: the issue does not ask for that.
- **D5092, applied.** One check: the policy stage's own plan (`policyMigrateStage.plan`), run on the config the command would write. It only reads, and it is what the publish at the owner's terminal runs, so the two cannot disagree on the plan (O2 is what comes after it).
  - It judges the project keys of the config being written, in an agent's session too. `initRun.setProject` would replace them there with the published ones (`pullAgentView`), and the check would then pass an edit the owner's `fugaro apply` refuses (**reproduced in review**).
  - `accounts rm` asks it before the bundle entry goes, and refuses on any error it returns and on a node newer than this file (`policyMigration.generations`), naming `fugaro update`. The pool commands ignore that second state: they delete nothing, and the publish asks about it as today.
  - `pool add`, `pool set` and `pool rm`, with `--shared`, refuse only when the config **before** the edit passes and the one after does not. Otherwise a config with two problems could not be repaired one command at a time.
  - Where the stage would skip (no budget database, or one that is not this project's), the check passes: nothing will be published.
  - The refusal is the stage's own reason, with `nothing was written: ` before it only where the reason does not already say so. The reason names the fix for a token left in no pool ("put it in a pool"). The read-back's reason (`checkPolicyBytes`) is cut to its first clause. For that reason alone, `pool set` and `pool rm` add ``to drop the account itself, run `fugaro accounts rm <token>` ``, naming that token; for a pool still routed, `accounts rm` is no way out (F6). `accounts rm` does not add it: with two stranded tokens it would send the person round in a circle.
  - For a pool only the node holds, and that `node_removals.pools` does not name (a removal waiting to be published is fine), `accounts rm` names the way out: ``pools.<pool> is published but not in this config: run `fugaro accounts pool add --shared <pool> <its members>` first``, with `--strategy` when the node's pool has one, or the pool would turn into a failover pool. Where this config does not define one of those members, `pool add` would refuse it, so the message says instead: ``pools.<pool> also lists <member>, which this config does not define: run this from the config that does``.
- **D5094.** With no terminal, `pool add` publishes the node's list plus the members named on the command line, those already waiting in the file included. The node's list is the one read before the merge: `ownEdit` has already dropped a member only the node has by the time `into` runs. `pool set` publishes the list as written. A pool the file does not hold is new to this file, so at a terminal the file's list is published, as today: the check refuses that where it strands a token. A key member dropped this way is accepted, as today.

To retire a routed pool, point the table elsewhere (`fugaro routing set`), then `accounts rm` each token. The last one takes the pool with it. The one state with no way out on this machine is a published pool with a member only another machine's config defines.

## Open tensions

None.

## Open items

- O1. `accounts switch FROM TO` refuses while FROM is in a pool and says to take it out first. On a project with a routing table, that leaves FROM in no pool, which is refused unless another pool holds it. The switch had this problem before #6677. It needs its own issue.
- O2. With no terminal, a publish that loosens can still be refused after `accounts rm` has deleted the token: that refusal is made at the publish's confirmation, not in its plan. It is so today. A person at a terminal is not affected, and an agent's session is refused the command.

## UNVERIFIED

- U1. That no script of a user's relies on `pool add` replacing the list. The repository's own do not: `check631.sh` creates its pool (its step on the refusal T1 removes is changed by T1), and `check629.sh` prints a line that is right only once `add` adds.
- U2. O1 was read in the code, not run.
