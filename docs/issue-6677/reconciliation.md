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
| F8 | Gap | `accounts switch` refuses an account in a pool and prints `accounts pool add` with the other members (`accountsSwitchRefusals`). Once `add` adds, that line does nothing. | It prints `pool set` |
| F9 | Gap | The settings row `pools.*.members` prints `accounts pool add --shared <pool> <value>` as the way to set the list (`accountsPoolWriters`). | It names `pool set` |
| F10 | Exists | The credentials service takes a person's whole pool on every write (`PersonalPoolRequest`). `accounts add` already reads it, adds a name and sends it back (`personalPoolWithMember`). | No service change |
| F11 | Exists | A member list written on one line (`members: [a, b]`) is refused by `yamledit.UpsertSeqItemListByKey`. | `accounts rm` refuses it too, before it writes anything |
| F12 | Exists | `accounts rm` refuses while a live run is served by the account. A run served by another member keeps going: the pool stays. | Nothing to add |
| F13 | Exists | `accounts pool rm-member` removes a container contributed through the intake, not a config member. | Unchanged |

## Decisions

| # | Question | Recommendation | Answer |
| --- | --- | --- | --- |
| D5090 | How is replacing the whole list spelled? | `pool add --replace`: no new command. Alternative: `pool set`, which reads better and costs a command | 2026-12-25, Dimi: `pool set`; not the recommendation |
| D5091 | Do a person's own pools change too? | Yes: one command, one meaning. Alternative: shared only | 2026-12-25, Dimi: as recommended |
| D5092 | Which commands check the publish's rules before they write? | `accounts rm`, `pool add` and `pool rm`. Alternatives: `accounts rm` alone, or none | 2026-12-25, Dimi: as recommended |

## Resolutions

- **D5093, `accounts rm`.** It takes the account out of every pool that keeps another member, every occurrence of it, and keeps the order of the rest. The sentence gains ``remove <name> from pools.<pool>.members (keeps <members>)``, one part per pool. A pool it empties goes as today. A kept pool is not recorded in `node_removals`, and a craft whose access names it is left alone.
- **D5090, applied.** `accounts pool set NAME MEMBER... [--shared]` replaces the list of a pool that exists, in the order given.
  - It takes no other flag: `pool add NAME --owner ...` already changes the other fields and keeps the members.
  - A pool that does not exist is refused, naming `pool add`. So is an empty list, naming `pool rm`.
  - An agent's session may run it with `--shared`, as it may run `pool add --shared`, and is refused for its own pools, as today.
- **D5091, applied.** `accounts pool add NAME MEMBER...` appends the members the pool lacks, in the order given, and leaves the rest in place. One already there is not an error. One named twice on the command line is refused, as today. A new pool is created as today. `--allow-user` still states the whole list of people: the issue does not ask for that.
- **D5092, applied.** One check, run on the config the command would write.
  - It asks for the routing problems of the node the publish would build, through the publish's own code, so the two cannot disagree.
  - `accounts rm` refuses on **any** problem, before the bundle entry goes: its publish would be refused after the delete.
  - `pool add`, `pool set` and `pool rm` refuse only a problem the edit **introduces**. Otherwise a config with two problems could not be repaired one command at a time.
  - With no published node, no table, or a node that cannot be read, the check passes and the publish answers as today (unknown is not a refusal).
  - A token left in no pool: ``<name> would be in no pool: run `fugaro accounts rm <name>`, or add it to another pool first; nothing was written``. Any other problem: the check's own path and message, then ``fix the table with `fugaro routing set`; nothing was written``.
- **D5094.** With no terminal, `pool add` publishes the node's list plus the members named on the command line, those already waiting in the file included. `pool set` publishes the list as written.

Every state has a way out: to retire a routed pool, point the table elsewhere (`fugaro routing set`), then `accounts rm` each token. The last one takes the pool with it.

## Open tensions

None.

## Open items

- O1. `accounts switch FROM TO` refuses while FROM is in a pool and says to take it out first. On a project with a routing table, that leaves FROM in no pool, which is refused unless another pool holds it. The switch had this problem before #6677. It needs its own issue.

## UNVERIFIED

- U1. That no script of a user's relies on `pool add` replacing the list. The repository's own do not: `check631.sh` creates its pool, and `check629.sh` prints a line that is right only once `add` adds.
- U2. O1 was read in the code, not run.
