# accounts: removing one pool member needs 'pool add'; let accounts rm drop it

Issue #6677, filed by paulkore on 2026-12-24; its body and its one comment below are as filed, unchanged.

Removing one member from a shared pool takes a command whose name says the opposite.

## What happens

A shared pool `<pool>` with members `<a>` and `<b>`. Removing account `<a>`:

```
$ fugaro accounts rm <a>
fugaro: credentials.<a> is still a member of pools.<pool>.members, so removing the account would leave the pool with a member no block defines: run `fugaro accounts pool add --shared` for the member that pool should keep, or `fugaro accounts pool rm --shared` for the pool, and run this again; nothing was written
```

The fix it names is `fugaro accounts pool add --shared <pool> <b>`: `pool add` sets the whole member list, so naming only `<b>` drops `<a>`. Read as English, it adds `<b>`, which is already a member.

Around it:

- No command removes one member from a pool the config defines. `accounts pool rm-member` is for members contributed through the intake.
- `accounts rm` already removes a pool the account was the only member of (`accountsRmPoolMember`), but refuses when the pool keeps other members.

## Ask

- `accounts rm` drops the member from every pool that keeps other members, and says so, as it already does for a pool it empties.
- `accounts pool add` adds the members it names; replacing the whole list gets its own spelling (`accounts pool set`, or a `--replace` flag).

Fugaro 0.48.0.

## Comment by paulkore, 2026-12-24

The two rules also deadlock when the `pool add` the refusal names is run first:

```
$ fugaro accounts pool add --shared <pool> <b>
declare pools.<pool>.members = [<b>], in this order, keeping the strategy the pool has (failover when it is new)
  ✔ saved      ~/.config/fugaro/projects/<project>.yaml
✖ Publishing the policy
Error: the routing table this publish would write is not one a run can be served by, so nothing was written: model_routing the subscription token <a> is in no pool: put it in a pool, which may be a pool of one (D3176)
stopped at policy; fix: fix what the error says and rerun fugaro accounts pool add: it resumes at policy
fugaro: pools.<pool>.members is saved and is not live yet: run `fugaro apply` to finish the steps it can answer
```

`accounts rm <a>` refuses while `<a>` is in a pool; taking `<a>` out first leaves a subscription token in no pool, which the publish refuses. The way through is undocumented: run `accounts rm <a>` on the saved-but-unpublished config, whose own publish then carries both changes. The printed fixes (`rerun fugaro accounts pool add`, `fugaro apply`) both repeat the refused publish.

Letting `accounts rm` drop the member itself, as asked above, removes the deadlock.
