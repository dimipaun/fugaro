# What the credentials service does when a run's credentials run out: reconciliation

Amends [spec.md](spec.md) against `origin/main` at `dafd6f2434` (2026-12-09). Where this file disagrees with the spec, this file wins. Spec owner: Dimi Paun.

## Assumptions

- "Run out of tier A, and the wait is longer than `wait_in_job`" means the point `pauseAction` decides today (`internal/credsvc/pause.go:231`), after the credential selection has found nothing it can serve.
- "Continue with this OAuth token" means the service keeps serving a subscription token whose included usage is spent, and Anthropic bills the account's extra usage.

## Findings

| # | Class | Finding | Consequence |
| --- | --- | --- | --- |
| F1 | Exists under another name | `credentials.fallback` and `credentials.wait_threshold` are already retired: release 2 (`migrateRelease2`, `internal/projectpolicy/migrate.go:467`) empties them and folds `fallback: auto` into `model_routing`, where a key (the project's Anthropic key, a provider key) is already an ordered chain entry (`docs/model-credentials-routing/`, R4). They are still decoded and read (`cascade.go:785`, `Settings.tiers()` in `internal/creds/select.go:630`). | The spec's `anthropic_api_key` and `key:<name>` options exist. What is missing is deleting the leftover readers. The fold assumes every node was folded: a node with no `model_routing` block is skipped (`migrate.go:561`) and keeps `fallback: auto`, which the service stops reading in T3a — the plan's Deferred section carries the gap. |
| F2 | Wrong | The spec's single list mixes two decision points: which credential serves (the chain, in the service) and what a run does when none can (`pauseAction`). | `on_exhausted` covers only the second: D3850. |
| F3 | Missing | `pause.mode` (`on`, `off`) is the only control of that second point; `off` is a halt (`pause.go:236`). | `halt` and `pause` replace it. |
| F4 | Missing | Nothing models extra usage: exhaustion is HTTP 429 with a unified reset header or a long `Retry-After` (`internal/credsvc/forward.go:2004`, `readUsageLimit` 2113), and the mark is written by `Selector.Exhausted` (`select.go:707`) at `cascade.go:1342` and `1396`. | `continue:<token>` rests on an unverified fact: D3852. |
| F5 | Contradiction | `pause` decodes strictly in the release behind; a new member needs a policy version bump (`version.go:233`, now 12; `TestTheReleaseBehindRefusesAMemberInsidePause`). | One bump to 13 with its migrator inside `fugaro update`, and a test that an installation at 12 converges. |
| F6 | Mismatch | Pause settings are project-wide; no per-profile level carries pause or credential settings, and `profiles.*.claude_accounts` is already a retired key (`policy.go:3747`). | Project-wide: D3851. |
| F7 | Tension | A `continue:<token>` call uses a subscription token but spends money. The cost split has only notional (subscription) and billed (a metered source) classes (`internal/runstore/cost.go:25`), and Fugaro's gateway cannot cap spend Anthropic bills to the account. | Open item O1. |
| F8 | Boundary | The wire carries wait, pause, halt (`internal/runstore/pause.go:386`); a gateway of a release behind refuses an unknown action (`internal/gateway/service.go:1165`). `continue` is the service serving the call, not an answer to the run. | No wire change. |
| F9 | Ordering | `RetiredProfileKeys` and its tail step hold profile keys only, so they cannot remove `pause.mode`; the removal follows `migrateRemovedMode` (`migrate.go:365`) and a repeat `fugaro update` must republish nothing. | T1 writes `migrateV12ToV13` and a test for the repeat run. |
| F10 | Missing | About 20 files read `fallback` or `wait_threshold` and about 15 tests pin `pause.mode` (settings, schema, CLI writers, runner, docs). | The plan splits the removal into T3a to T3c and the settings surface into T7, and lists the pinned tests under T1 and T2. |

## Decisions

| # | Question | Answer |
| --- | --- | --- |
| D3850 | Does `on_exhausted` list `key:` steps? | No: keys stay in the chain; `on_exhausted` says only what happens after it is exhausted and the wait is over `wait_in_job`. 2026-12-09, as recommended: one place orders keys. |
| D3851 | Where is it set? | Project-wide, in the `pause` block; no per-profile level. 2026-12-09, as recommended: keeps jobs and credentials independent. |
| D3852 | How is `continue:<token>` ordered? | Live check first, code after: Check 1040 reads the real response on an account with extra usage on; `continue:` tasks wait on its result. 2026-12-09, as recommended. |
| D3853 | A list or one value? | A list, resolved without a question: a `continue:` step can itself be exhausted, so the list ends in `halt` or `pause`. Default `[pause]`. |

## Open items

- **O1.** How a `continue:` call is classed and capped: recorded as its own route class (calls served after exhaustion, with no USD figure Fugaro can vouch for), the budget block unchanged, and the account's extra-usage limit named as the only cap. Recommendation; the owner decides before T6.
- **O2.** Whose token may continue: only a token its owner marked for extra usage, with an expiry. Recommendation; the owner decides before T6.

## UNVERIFIED

- Whether Anthropic answers 429 for an account with extra usage on, and with which headers: Check 1040 settles it.
- The tier C offering path in credsvc (the schema rows exist: T3c and T7).
- Which website tests pin pause or fallback wording (none matched an exact search).
