# Account tokens reach the credentials bundle

Owner: Dimi Paun. Written 2026-12-13 from the owner's words: "let's do a spec for https://github.com/dimipaun/fugaro/issues/5285", and issue #5285 below as filed, unchanged.

## Issue #5285: Upgrade to profile jobs leaves a Claude account's OAuth token out of the credentials bundle: first run halts as budget_unavailable, nothing warns

**0.39.0, an installation upgraded from 0.37, one Claude OAuth account (`claude_accounts.<name>`), Bitbucket.** After `fugaro update` moved launches to the shared profile jobs ("job switch: launches move to the profile jobs (3 mapped entries)"), the first run halted at its first model call:

```
halt: budget_unavailable (scope run): the credentials service cannot read the state it must read (state_unavailable)
agent: Failed to authenticate. API Error: 403 fugaro: budget halted: the credentials service cannot read the state it must read (state_unavailable)
```

The credentials service logged:

```
credsvc: refusedcreds: no candidate is usable and none becomes usable by waiting: every candidate is broken (the operator clears one, C1.21), holds a mark with no time to wait for, or is refused by a concurrency cap no lapse frees; tried=; type=state_unavailable
```

**Cause.** The account's OAuth token was stored the pre-service way, as the project secret `fugaro-project-<p>-claude-oauth-token-<account>-…` with one enabled version, which the old per-account jobs mounted. It was never in the credentials service's bundle (`fugaro creds ls` listed only the Bitbucket entries). A profile job is served model calls only from the bundle, so there was no candidate at all (`tried=` empty).

The update's `credentials-copy` stage skips account tokens by design (`internal/cli/update_keys.go`: "every account's OAuth token are NOT enumerated"), and reported `no model key this installation holds outside the credentials service's bundle has a value to copy`. Nothing else noticed the gap:

- `fugaro accounts ls` and `fugaro accounts pool ls`: the account is `available`.
- `fugaro doctor`: no check about the account's token being absent from the bundle.
- `fugaro project repos status`: `credentials-service-ready: the credentials service serves <repo>`.
- The launch: accepted.

The halt names the budget and "state", not the missing credential.

The fix was one owner command:
`gcloud secrets versions access latest --secret <the account's container> | fugaro creds set claude-oauth-token-<account>`.

**Expected** (the update is the whole upgrade):

1. `fugaro update`, when it switches launches to profile jobs, checks that every account those jobs draw on has its token in the bundle. For one that doesn't, it either copies it from the account's own container (the owner's update already reads containers for KS12), or stops the switch with the one line that fixes it (the command above).
2. `fugaro doctor`, `accounts ls` and `project repos status` report an account whose token is not in the bundle as not servable, rather than `available` / `serves`.
3. A forward refused because no candidate exists at all says so, naming the account and `fugaro creds set claude-oauth-token-<account>`, instead of `budget_unavailable` / `state_unavailable`.

