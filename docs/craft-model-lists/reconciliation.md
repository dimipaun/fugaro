# Craft model lists: reconciliation

Checked against `main` at 5b8e872943, 2026-12-26. Decisions D5330–D5343. Where this document and [spec.md](spec.md) disagree, this one wins.

One capability: no module map.

## Assumptions

- A1. A list means the owner finds every model on it good enough. Fugaro compares price, never quality.
- A2. "Cheapest" is the lowest estimate on a typical run, not a promise about this run.
- A3. A list has at least two models. One model is `model`.
- A4. Prices are public: the read sends model IDs and no credential, repository or project name.

## What the repository already has

| Spec concept | Already in the repository |
| --- | --- |
| A craft's model | `config.Craft.Model` (`internal/config/craft.go`), in the local config's `crafts`, an engine's crafts, the project layer and the policy node |
| Which layer wins | `craft.Resolve` (`internal/craft/resolve.go`): engine, repository and layer, node; a craft that sets none follows its parent |
| An engine's crafts | `engine.Lineup` (`internal/engine/resolve.go`): `extends` once, field by field, then inheritance |
| The slot a run reads | `applyEngine`, then `applyCrafts` (`internal/runner/craftmodel.go`), called once by `resolvePolicy` |
| A project-only craft setting | effort: local config, published to the node, ignored with a note in a repository or layer (craft-effort D4643) |
| Holding a member back from older readers | `effortHeld`, `effortPublishStage` (`internal/cli/update_effort_publish_stage.go`, D4644) |
| Endpoint prices | `gencatalog` reads the same endpoint list, but it is a build-time `main` package |
| Which provider may be priced from OpenRouter | `config.CatalogEligible`: openrouter.ai, its subdomains, or loopback for tests |

## Findings

- **F1 (Gap).** An engine's model beats a craft's, and the owner's coder model is set in an engine. A list on crafts alone would do nothing there. → D5331.
- **F2 (Wrong).** The spec says the list reaches a run "the way `model` does". A model may also be set in the project layer, which a launcher can embed in a task. Newer project-only craft settings live in the local config and the node alone (D4643). → D5332.
- **F3 (Gap).** Releases 0.47 and 0.48 read the node's `crafts` strictly (`DisallowUnknownFields`), so an unknown `models` makes them refuse the whole node. 0.49 ignores it. Engines are read leniently by every runner: an engine craft with `models` and no `model` would silently run whatever the layers below say. → D5333.
- **F4 (Gap).** `config.Craft` and `config.Crafts` are compared with `==` in many places (`publishedCrafts`, `policy.go`, `engines_validate` callers). A slice field would not compile there. → D5334.
- **F5 (Gap).** The launcher asks for the run's grant before the run chooses: `launchRunModels` feeds `chainGrantSources`. A grant that covers only the first model would refuse the chosen one. → D5335.
- **F6 (Gap).** Model and list must move together. `publishedCrafts`, `effortsOnto` and `engine.Lineup` merge field by field, so a new `model` could keep an old list beside it. → D5334.
- **F7 (Gap).** `WriteEngineLevels` reads the engine's lineup itself, not the resolved crafts. A choice applied to only one of the two would run two models. → D5336.
- **F8 (Gap).** `resolvePolicy` runs before `prepareFollowUp` and `prepareResume`, so the choice cannot use what those read. → D5338.
- **F9 (Exists).** The provider's `require_zdr` defaults to true and prices only zero-retention endpoints (`catalogModel`). It does not control where OpenRouter sends a call. → D5339.
- **F10 (Gap).** The spec leaves out a listed model served by another provider, whose price this feature cannot read. → D5340.
- **F11 (Gap).** `gencatalog` ignores time-of-day prices, and uses the input price where an endpoint gives no cached price. → D5339.
- **F12 (Rule).** The gateway refuses `models` and `provider` in a request (`routedKeys`). Nothing here sends either. No change.
- **F13 (Exists).** A trial run of `gencatalog` with `mistralai/mistral-5-flash` succeeded on 2026-12-25: 2 endpoints, 1 of them zero-retention. The catalog row needs no generator change. → T2.

### The formula against real charges

Seven runs, prices read 2026-12-25, zero-retention endpoints, no route fee:

| Run | Reported by OpenRouter | DeepSeek estimate | Mistral estimate |
| --- | --- | --- | --- |
| 513c | $0.172 | $0.153 | $0.213 |
| 5caf | $0.167 | $0.142 | $0.176 |
| 123c | $0.014 | $0.011 | $0.009 |
| f7a7 | $0.110 | $0.120 | $0.146 |
| dd70 | $0.121 | $0.063 | $0.084 |
| 12c3 | $0.139 | $0.216 | $0.299 |
| e57f | $0.139 | $0.217 | $0.300 |
| Total | $0.862 | $0.922 | $1.227 |

- In total the DeepSeek estimate is 7% high. For one run it is off by up to about half either way.
- The ranking is DeepSeek in 6 of 7; Mistral wins the shortest run.
- The reported figures miss 1 to 30 calls per run that carried no cost, so the real totals are somewhat higher.
- No Mistral run exists, so its estimate is unchecked (U2).

## Decisions

| # | Question | Answer |
| --- | --- | --- |
| D5330 | Who picks, and from which prices? | Owner, 2026-12-25: **Fugaro, once per run, from live OpenRouter prices.** Declined: OpenRouter per call, a failover list, the built-in catalog, our own cost history. |
| D5331 | Where may a list be written? (spec question 3, F1) | Owner, 2026-12-26: **on a craft and on an engine's craft.** |
| D5332 | Which documents carry it? (F2) | Resolution, following D4643: the local config, published to the node. In a repository's `fugaro.yaml` or the project layer it is ignored with one note naming the local key; it never ends a run. |
| D5333 | Older readers (F3) | Resolution: every published list carries `model` too, set to the list's first model, so an older reader runs that one. The top-level crafts' `models` waits under the existing effort hold; an engine's needs no hold. No version bump, no new gate. |
| D5334 | The shape (F4, F6) | Resolution: `config.ModelList`, a comparable string type that reads and writes as a YAML or JSON list. In the local config a craft sets `model` or `models`, never both; reading it fills `Model` with the first. In the node both are present and `model` must equal the first; otherwise a lenient reader drops the list. Model and list always move together in a merge. |
| D5335 | Checks and the grant (F5) | Resolution: every check of a craft's model, and the launch's grant, covers every listed model. |
| D5336 | Inheritance (spec question 5, F7) | Resolution: a craft that inherits takes the parent's model and list together. One choice is made per distinct list, so crafts that share a list run one model. The choice is written into both the resolved crafts and the engine's lineup, before `applyCrafts`. |
| D5337 | The token mix (spec question 1) | Owner, 2026-12-26: **one fixed mix in the code.** The average of the seven runs, rounded: 200,000 input, 10,800,000 cached input, 64,000 output. It is used for every craft. |
| D5338 | Follow-ups and resumed runs (spec question 4, F8) | Owner, 2026-12-26: **keep the earlier run's model while it is on the list**, else choose again. The choice is made in the job. It reads the earlier run's record (`Resumes`, else `PreviousRun`): its recorded choice for the craft, else the model of that craft's last stage. An unreadable record means choose again. |
| D5339 | Which endpoints and prices count (spec question 2, F9, F11) | Resolution: the catalog's own rules. `require_zdr` on prices the zero-retention endpoints only; a missing cached price is the input price; time-of-day prices are ignored; the route fee is added. |
| D5340 | A listed model on another provider (F10) | Resolution: refused when the config is checked. Every listed model must be served by a provider `config.CatalogEligible` accepts. |
| D5341 | When prices cannot be read | Resolution: 5 seconds for all reads together, no retry. Any failure uses the first model and logs one line with the cause. |
| D5342 | What is recorded | Resolution: `result.json` gains `model_choices`, by craft: the model, the reason (`cheapest`, `kept`, `prices_unread`) and each candidate's estimate in dollars. Additive; the version stays 1. |
| D5343 | How it is written and shown | Resolution: `fugaro engines set NAME --craft coder=A,B`, `fugaro models use crafts.<craft>.models A,B`; `fugaro craft ls` and `fugaro engines ls` print the list. A listed ID may not contain a comma. |

Check **1750** (owner, on the sandbox, after the release): publish an engine whose coder lists both models, run one task, and see `model_choices.coder` in its record name the cheaper one with both estimates. Then follow up on its pull request and see `kept`.

## Open tensions and items

- None open. For the owner to know: when two estimates are close, the pick is near a coin toss (one run's estimate can be off by half). That is acceptable under A1.
- Today the feature would keep choosing DeepSeek. Its value comes when prices move.

## UNVERIFIED

- U1. That a job can reach the provider's public price list. The runner is outside the command fence and already makes outbound calls, but no run has made this one. Check 1750 settles it; a failure uses the first model.
- U2. Whether the estimate fits Mistral, and whether Mistral caches our prompts as well as DeepSeek. Settled by comparing `reported_usd` with the estimate on the first Mistral runs.
- U3. Which endpoints the owner's OpenRouter account allows. An account that pins providers makes the average cover endpoints it never uses.
