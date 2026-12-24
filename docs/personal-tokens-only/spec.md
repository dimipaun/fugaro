# Personal tokens only: a chain of `launcher-pool` alone

Issue [#6655](https://github.com/dimipaun/fugaro/issues/6655). Amends D3180.

## Problem

A project where each person brings their own Claude token cannot be configured: `routing set` refuses a chain of `launcher-pool` alone, and every allowed fallback spends someone else's money or quota. D3180's reason (a launcher had to designate a pool) ended with D4760: a person's only pool serves with no designation.

## Goals

- `claude-*: launcher-pool` is a valid table.
- A launch whose launcher has no pool is refused before it starts, naming the fix.

## Non-goals

- No new project setting or flag: writing the chain is the opt-in (owner, 2026-12-24).
- No change to an exhausted pool: the run pauses or halts as `pause.on_exhausted` says.
- No launch-time check of pool members' headroom or repository admission.

## Approaches

1. **Always allow it (chosen).** Drop the refusal, gate the launch.
2. Opt-in "personal tokens only" setting. Guards against writing the chain by accident; costs a policy field, a command and a migration. Rejected.

## Design

### Table checks (`internal/routing/checks.go`)

- Remove `CodeLauncherPoolOnly` and its rule.
- Add, in the per-model checks: a chain of only `launcher-pool` answering a non-Claude model is refused (`CodeNoReach`), since a person's pool holds Claude tokens. Today `launcher-pool` spells any model, so D3180 was the only thing refusing `deepseek/*: launcher-pool`.

### Which launch needs a pool (`internal/cli/run.go`)

A launch **requires a pool** when, for any model of `launchRunModels`, the entry's chain reduced by `infra.ChainSourceServes(source, repo)` is non-empty and holds only `launcher-pool`. So `launcher-pool, anthropic` on a repository the key does not admit also requires one. No model readable: not required.

### Grant (`internal/credsvc/slip.go`)

- New request member `pool_required` (omitempty), sent only when the launch requires a pool.
- When set, the service resolves the launcher's pool with the walk's own lookup (`--pool` name, else designation, else sole personal pool). None: refuse, one audit line, error `no_pool`, no slip written:
  `you have no pool: add your token with fugaro accounts add, or check fugaro accounts pool ls and designate one`
- A resume grant ignores it: its pool is the paused run's (D3191).

### Launch refusals (`runSlipEnv` and its caller, which skips it with no service URL)

A launch that requires a pool never starts without a slip.

| Case | Launcher says |
| --- | --- |
| `no_pool` | the service's line |
| Any other path that today warns or skips and starts with no slip (no credentials service, names unreadable, grant failed, route absent) | refused, with that real cause |

A service older than this release rejects `pool_required` (strict decode), so it falls in the second row; the cause names `fugaro update`.

Launches not requiring a pool behave as today.

### What this refuses that a reader might not expect

- The orchestrator's fresh launches: its class gets no slip. Resumes work.
- A service account with no designated pool.
- A launch without a checkout, where the slip's credential names cannot be read.

A pool removed mid-run, or whose members do not admit the repository, still fails at the call as today.

### Compatibility

- No migration, no operator step beyond `fugaro update`.
- An older CLI reads the published table; it cannot re-publish it (its writer checks still refuse).

## Documents

`SECURITY.md` (the personal-pool paragraph: a launch with no pool is refused where only the pool serves; regenerate the website page), `plugin/skills/setup` (decisions table), `docs/model-credentials-routing/contract-pools.md` (D3180's chain sentence), the release notes.

## Tests

- `internal/routing`: pool-only Claude chain accepted; pool-only non-Claude refused.
- `internal/cli`: `routing set 'claude-*' launcher-pool` writes (replaces the refusal test); requires-a-pool cases (pool-only, mixed, key not admitted, no models); each no-slip path refuses when required and still only warns when not.
- `internal/credsvc`: `no_pool` for no pool, empty pool, dangling designation; granted for sole pool, `--pool`, designation; one audit line; resume unaffected.
