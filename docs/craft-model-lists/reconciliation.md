# Craft model lists: reconciliation

Checked against `main` at c93be710cc, 2026-12-26; 26442218b0 merged afterwards and read for overlap (F21). Decisions D5330–D5345. Where this document and [spec.md](spec.md) disagree, this one wins.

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

- **F14 (Wrong).** Refusing `model` beside `models` would break Fugaro's own writers: `localcfg.Config.Marshal` renders the loaded struct, and `update`, `setup` and others parse the result again. Found in review round 1. Keeping both keys in the file is no way out: a hand edit or a key-by-key merge (`configmerge`) would leave a `model` that is not the first. → D5334.
- **F15 (Wrong).** `validateCraftLayers` reads only the repository's file and the project layer, never the local config, and does not drop the ignored craft keys. → D5335.
- **F16 (Gap).** Job images up to 0.49 decode the project layer strictly and refuse it whole for an unknown craft key. `StripCraftMaxOutput` exists for that reason. → D5332.
- **F17 (Gap).** `mergeReposEngines` (`update_engines_move.go`) merges an engine craft's model alone. A list in the repos file is ignored (D5332), so it is named there, not moved. → T5.
- **F18 (Gap).** `crafts` and `engines` are also published in the bucket's `fugaro/project-config.yaml`. `parseProjectDoc` drops unknown top-level keys only, then decodes strictly, at 0.47, 0.48 and 0.49. A teammate's CLI, or an installation job on an old image, refuses the whole document once it holds a list. A coding run does not read it. → D5344.
- **F19 (Gap).** The effort stage patches the node with no routing check, while the next update reads the node strictly and refuses one with an unrouted model. Publishing an unrouted list would block every later update. The test-selector craft, which that stage copies whole, has this hole today. → T5, T6.
- **F20 (Gap).** Under the hold a list is not published, so going back from a list to its first model must drop the node's list at once, or runs keep choosing from it. → D5333.
- **F21 (Gap).** [engines-default](../engines-default/README.md), 20 tasks approved on 2026-12-26 and landing now, changes the same engine writers and publish. Its T8 copies the node's engine into the local file and its T10 copies a node's engine for `--effort`; either would lose a list if it copies field by field. → T5, T8, and the order in the plan.
- **F22 (Gap).** `mergeProject` (`projectcfg_publish.go`) merges the shared project config key by key. A published `model` and a local `models` can both survive, and `checkProjectDocument` then refuses the merged file, so nothing publishes. Found after landing. → T5.
- **F23 (Gap).** The levels guard (`internal/config/levels.go`, D721) refuses a run whose review levels 1 and 2 run one model. With overlapping lists the day's prices could make both pick it. Found while building T7. → D5345.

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
| D5332 | Which documents carry it? (F2) | Resolution, following D4643: the local config, published to the node. In a repository's `fugaro.yaml` or the project layer it is ignored with one note naming the local key; it never ends a run. A publish strips it from the layer (F16). |
| D5333 | Older readers (F3) | Resolution: every published list carries `model` too, set to the list's first model, so an older reader runs that one. The top-level crafts' `models` waits under the existing effort hold; under the hold the node keeps its list only while it equals the local one, so a list replaced by a `model`, or changed, leaves the node at once (F20). Deleting the key with nothing in its place keeps the node's, as `model` does today. An engine's list needs no hold. No version bump, no new gate. |
| D5334 | The shape (F4, F6) | Resolution: `config.ModelList`, a comparable string type that reads and writes as a YAML or JSON list. In the local config a craft sets `model` or `models`, never both, judged once on the file as written: `Override` validates the loaded config again after `Model` is filled. Reading it fills `Model` with the list's first; writing YAML leaves `model` out when there is a list, so Fugaro's own rewrites (F14) read back and a later hand edit of the list cannot disagree with a stale `model`. In the node's JSON a list always has its `model` beside it; where they disagree a lenient reader drops the list. Model and list always move together in a merge. |
| D5335 | Checks and the grant (F5) | Resolution: every launch check of a craft's model, and the launch's grant, covers every listed model, from the launcher's config and from the node. `fugaro validate` judges none: it reads the repository's file and the layer alone, where a list is ignored (F15). This amends spec requirement 2: allowed and priced are checked at launch. |
| D5336 | Inheritance (spec question 5, F7) | Resolution: a craft that inherits takes the parent's model and list together. One choice is made per distinct list, so crafts that share a list run one model, except the senior review under D5345 and a security review with exactly the senior review's list, which follows it. The choice is written into both the resolved crafts and the engine's lineup, before `applyCrafts`. |
| D5337 | The token mix (spec question 1) | Owner, 2026-12-26: **one fixed mix in the code.** The average of the seven runs, rounded: 200,000 input, 10,800,000 cached input, 64,000 output. It is used for every craft. |
| D5338 | Follow-ups and resumed runs (spec question 4, F8) | Owner, 2026-12-26: **keep the earlier run's model while it is on the list**, else choose again. The choice is made in the job. It reads the earlier run's record (`Resumes`, else `PreviousRun`): its recorded choice for the craft, else the model of that craft's last stage. Where crafts sharing a list ran different models, the first craft in `CraftNames` order with one on the list decides. A record that cannot be read, or names no model for the craft, means choose again. |
| D5339 | Which endpoints and prices count (spec question 2, F9, F11) | Resolution: the catalog's own rules. `require_zdr` on prices the zero-retention endpoints only; a missing cached price is the input price, and so is one of 0, which the catalog refuses too; time-of-day prices are ignored; the route fee, a percentage, is added. Zero-retention rows match on model and tag; of two prices for one tag the dearer counts. |
| D5340 | A listed model on another provider (F10) | Resolution: refused when the config is checked. Every listed model must be served by a provider `config.CatalogEligible` accepts. |
| D5341 | When prices cannot be read | Resolution: 5 seconds for all reads together, no retry. Any failure uses the first model and logs one line with the cause. |
| D5342 | What is recorded | Resolution: `result.json` gains `model_choices`, by craft: the model, the reason (`cheapest`, `kept`, `prices_unread`) and each candidate's estimate in dollars. It says what was chosen from the list; a review level's own model or a vision swap can still override it, and each stage's `model` says what ran. Additive; the version stays 1. |
| D5343 | How it is written and shown | Resolution: `fugaro engines set NAME --craft coder=A,B`, `fugaro models use crafts.<craft>.models A,B`; `fugaro craft ls` and `fugaro engines list` print the list. A listed ID may not contain a comma. |
| D5344 | Older CLIs and the shared project config (F18) | Owner, 2026-12-26: **accept it, and say so in the release notes**: upgrade every CLI before the first list. `effort` and `max_output_tokens` shipped with the same exposure, the owner accepted it for `none` (D5177), and it starts only when someone writes a list. Declined: keeping lists out of that document, which would hide them from every teammate's CLI. |
| D5345 | Lists that let review levels 1 and 2 pick one model (F23) | Owner, 2026-12-26: **the senior review skips it.** Level 1 picks first; level 2 picks from what is left on its list. With nothing left, or a fixed senior model equal to level 1's, the run is refused as today: a fixed senior model that is first on the coder's list at every launch, one later on it only on days level 1 picks it. Declined (the recommendation): refusing every overlap at launch; leaving it to the day's prices. |

Check **1760** (owner, on the sandbox, after the release): publish an engine whose coder lists both models, run one task, and see `model_choices.coder` in its record name the cheaper one with both estimates. Then follow up on its pull request and see `kept`.

## Open tensions and items

- Outside this plan: `parseProjectDoc` refuses a whole document for one unknown nested key, against the rule that a reader ignores what it does not know. Worth its own issue (F18).
- For the owner to know: when two estimates are close, the pick is near a coin toss (one run's estimate can be off by half). That is acceptable under A1.
- Today the feature would keep choosing DeepSeek. Its value comes when prices move.

## UNVERIFIED

- U1. That a job can reach the provider's public price list. The runner is outside the command fence and already makes outbound calls, but no run has made this one. Check 1760 settles it; a failure uses the first model.
- U2. Whether the estimate fits Mistral, and whether Mistral caches our prompts as well as DeepSeek. Settled by comparing `reported_usd` with the estimate on the first Mistral runs.
- U3. Which endpoints the owner's OpenRouter account allows. An account that pins providers makes the average cover endpoints it never uses.
