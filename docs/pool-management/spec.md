# Pool management: rename, move, empty pools

Owner: Dimi Paun. Date: 2026-12-25. Status: draft for reconciliation.

## Why

Managing pools means working around two rules: a pool must have a member, and a subscription token must be in a pool. They make removing the last account of a pool, moving an account and switching accounts fail or need several steps. A pool also cannot be renamed.

## What we want

1. **Rename a pool.** `fugaro accounts pool rename OLD NEW` also updates the routes, the crafts and the person's designation that name it. It is refused while live runs may use the pool.
2. **A pool may be empty.** Removing the last account leaves the pool in place, empty.
   - When a route uses the empty pool, the change is allowed with a warning. Runs use the route's next source, and the warning names it, above all when it is a paid key.
   - When the route has no next source, a new launch is refused: "pool X is empty: add an account".
   - Older job images refuse a policy that holds an empty pool. Requiring `fugaro update` first is acceptable.
3. **A token in no pool is a warning,** not a refusal. This gives `accounts switch` a way forward for a pooled account (#6830).
4. **Move an account.** `fugaro accounts pool move ACCOUNT --to POOL [--from POOL]` is one write: the account is never in neither pool. It does not move between a person's own pools and the shared ones, because the token is stored in a different place.
5. **A person's own pools are edited atomically.** The credentials service takes one edit call for add, remove, rename and move, so two edits at once lose nothing (#6832).
6. **Fix the open issues.**
   - #6827: `pool add` must not reset the strategy of a pool only the published policy holds.
   - #6828: `accounts rm` must refuse before it deletes the token, never after.
   - #6829: `accounts rm` must refuse while a craft only the published policy holds names the account.
   - #6831: Check 631 passes `--shared` on its shared-pool commands, and its fake refuses them without it.

## Success

- Each of `pool rename`, `pool move` and removing the last account is one command, for shared pools and for a person's own.
- `accounts rm` of a pool's last account succeeds when a route uses the pool, and leaves the pool.
- No command leaves an account in neither pool, or deletes a token and then refuses.
- Issues #6827 to #6832 can be closed.

## Not wanted

- Moving a token between a person and the project.
- A confirmation prompt.
- Labels or aliases for pools.
- A silent move to a paid key.
