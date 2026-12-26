# Craft model lists: implementation plan

Builds [spec.md](spec.md) as amended by [reconciliation.md](reconciliation.md). **Status: in progress ([docs/status.md](../status.md)); all ten tasks approved by the owner 2026-12-26, built by local agents on `main`.** Check 1760 is the owner's.

Answers that shaped it: Fugaro picks once per run from live OpenRouter prices (D5330); lists on crafts and engines (D5331); one fixed token mix (D5337); a follow-up keeps the earlier model (D5338).

## Conventions

- CLAUDE.md and `.claude/rules/tests.md` apply. New test files in `internal/cli` carry `//fugaro:labels`.
- **Always:** targeted tests by name; the fake price server is `httptest` on loopback; `gofmt`, `go vet`.
- **Ask first:** a new dependency, a version bump of any format, a change to `routedKeys`.
- **Never:** a real network call in a test, a secret-shaped literal, a prompt, an edit under `.github/workflows/`.
- Every message to a person is one line of at most 140 characters, with no decision number.

## Global constraints

- A price problem never fails, delays past 5 seconds, or questions a run (D5341).
- The price read carries no credential, repository or project name (A4).
- `Model` and `Models` move together everywhere (D5334). A configuration with no list behaves exactly as before, byte for byte in the node and the record.
- Typical run: 200,000 input, 10,800,000 cached input, 64,000 output tokens (D5337).

**Review focus**, each with the task that pins it:

| Failure | Pinned by |
| --- | --- |
| A narrower layer's `model` keeps a wider layer's list | T4, T5 |
| The run's grant misses the chosen model | T6 |
| Fugaro writes a local config it then refuses | T3 |
| An older job image refuses the project layer | C1 |
| An unrouted list is published and blocks the next update | T5, T6 |
| A list the owner removed stays on the node | T5 |
| The engine's level write and the craft write pick different models | T7 |
| An endpoint priced 0, negative or not a number wins | T1 |
| A resumed run switches model | T7 |
| An older reader refuses the node, or runs a model nobody chose | T5 |
| The earlier run's record names a model no longer on the list | T7 |

## Slice 1: the parts (inert)

### C1: the shape
- Acceptance: a local config, an engine and a node can hold `models`; a config without it encodes exactly as before; a repository's or layer's `models` is dropped with one note naming the local key; a published layer never carries one.
- Files: `internal/config/model_list.go` (new), `internal/config/model_list_test.go` (new), `internal/config/craft.go`, `internal/config/retired.go`, `internal/config/layer.go` (`clearLocalCraftKeys`), `internal/config/craft_max_output_strip.go`, `internal/config/craft_max_output_strip_test.go`, `internal/cli/config_publish.go`, `internal/cli/project_cmd.go` (the fence below), `internal/cli/craft_models_fence_test.go` (new), `internal/cli/craft.go` (`craftNoEffort` only), `internal/craft/resolve.go` (the `Effective` field only), `internal/runstore/model_choice.go` (new), `internal/runstore/runstore.go`, `internal/settings/registry.go`, `internal/settings/registry_new_rows_test.go`, `internal/cli/testdata/writer_gaps.golden`, `schemas/result.schema.json`, `schemas/settings.schema.json`, `schemas/fugaro.schema.json`, `schemas/project-repos.schema.json`, `docs/repo-settings.md`, `internal/cli/docs_config_management_test.go`, `docs/config-management/README.md`, `docs/config-management/reconciliation.md` (the registry's row count). Over five because the reflection and schema tests fail unless a new field lands with its rows.
- Reuses: `localCraftKeys` and `dropCraftKeys` (`retired.go`); `StripCraftMaxOutput`, extended to `models`, its publish note naming the keys it removed; `EngineRecord` as the pattern for a record block.
- Interfaces, produced:
  - `type config.ModelList string`; `config.NewModelList(ids ...string) ModelList`; `(ModelList).IDs() []string`; YAML and JSON as a list of strings; comparable; omitted when empty.
  - `config.Craft.Models ModelList` (`models`); `Craft.MarshalYAML` leaves `model` out when `Models` is set, JSON keeps both. `Crafts.Inherited` takes `Model` and `Models` from the parent together.
  - `craft.Effective.Models config.ModelList`.
  - `runstore.ModelChoice{Model string; Reason string; Candidates []ModelCandidate}`, `runstore.ModelCandidate{Model string; USD *float64}` (nil when unread), constants `ChoiceCheapest = "cheapest"`, `ChoiceKept = "kept"`, `ChoicePricesUnread = "prices_unread"`; `Record.ModelChoices map[string]ModelChoice` (`model_choices`, omitempty).
- The fence, on the policy node only (the shared project config keeps a list, D5344): `publishedCrafts` and `publishedEngines` clear `Models`, as `withoutEngineMaxOutput` clears the limit, until T5 lifts it. Without it this task alone would publish a list older readers refuse.
- Tests: `TestNoNodePublishCarriesAModelListYet`, `TestCraftYAMLLeavesOutTheFilledModel`, `TestModelListRoundTrips`, `TestCraftWithoutModelsEncodesAsBefore`, `TestInheritedModelAndListMoveTogether`, `TestRepositoryCraftModelsIsIgnoredWithANote`, `TestLayerCraftModelsIsCleared`, `TestStripCraftModels`, and the existing `TestRegistryCoversEveryConfigField`.
- Command: `go test ./internal/config/ ./internal/runstore/ ./internal/settings/ ./schemas/ -run 'ModelList|CraftYAML|CraftWithoutModels|InheritedModel|CraftModelsIs|StripCraft|TestRegistry|Schema' -count=1 && go test ./internal/cli/ -run 'WriterGaps|Docs|ConfigPublish|NodePublishCarries' -count=1`
- Red step: `TestModelListRoundTrips` fails to compile.
- Depends on: none.
- Commit: `feat(config): a craft may name a list of models`
- Reviewer tier: opus, independent review (a wire format).

### T1: what a model would cost
- Acceptance: given a provider base URL and a model, it returns the estimate of D5337 and D5339 in dollars, or an error naming the cause.
- Files: `internal/modelprice/modelprice.go` (new), `internal/modelprice/modelprice_test.go` (new).
- Reuses: the endpoint shape and stand-in rule of `gencatalog/main.go` (a `main` package, so its few fields are declared again).
- Interfaces, produced: `modelprice.Estimate(ctx context.Context, c *http.Client, r modelprice.Route, models []string) (map[string]float64, error)` with `Route{BaseURL string; RequireZDR bool; FeePct float64}`. It reads `<BaseURL>/v1/models/<id>/endpoints` per model and, with `RequireZDR`, `<BaseURL>/v1/endpoints/zdr` once, all in parallel; the caller's context sets the limit. An error for any model is an error for all.
- Rules: one endpoint per tag, the dearer where a tag has two prices; zero-retention rows match on `model_id` and `tag`; a missing cached price is the input price; an endpoint with a missing, zero, negative or unreadable input or output price is left out; no endpoint left is an error; a body over 8 MiB is an error (the zero-retention list is 1.3 MB today). Estimate = Σ(1/c) ÷ Σ(1/c²) over endpoint costs c, times (1 + `FeePct`/100): `config.RouteFeePct` is a percentage.
- Tests: `TestEstimateWeighsCheapEndpoints` (two endpoints worked by hand), `TestEstimateCountsCachedInput` (the lower input price loses), `TestEstimateZDR`, `TestEstimateAddsAPercentageFee`, `TestEstimateLeavesOutAnUnpricedEndpoint`, `TestEstimateFailures` (404, bad JSON, no endpoint, timeout), `TestEstimateSendsNoCredential`.
- Command: `go test -race ./internal/modelprice/ -count=1`
- Red step: `TestEstimateWeighsCheapEndpoints` fails to compile.
- Depends on: none.
- Commit: `feat(modelprice): estimate a model's cost from live endpoint prices`
- Reviewer tier: standard.

### T2: Mistral 5 Flash in the price catalog
- Acceptance: `fugaro models search mistral` finds `mistralai/mistral-5-flash` with both tiers.
- Files: `scripts/gen-price-catalog.sh`, `internal/pricing/catalog/catalog.json`, `internal/pricing/catalog/testdata/openrouter/models.json`, `.../zdr.json`, `.../models_mistralai_mistral-5-flash_endpoints.json` (new), `.../README.md`, `internal/pricing/catalog/gencatalog/main_test.go` (its allowlist and date), `docs/release.md` (the snapshot loop's list).
- Reuses: the generator as it is (F13), and the snapshot steps in the testdata README. Add the new model's snapshot without refreshing the other models' prices.
- Tests: the existing `TestGeneratedFileMatchesSnapshots`; `TestCatalogHoldsMistralFlash` in `main_test.go`.
- Command: `go test ./internal/pricing/... -count=1 && go test ./internal/cli/ -run 'ModelsSearch' -count=1`
- Red step: `TestCatalogHoldsMistralFlash` fails.
- Depends on: none.
- Commit: `feat(pricing): price mistralai/mistral-5-flash`
- Reviewer tier: standard.

### T3: what a list may hold
- Acceptance: a bad list is refused where it is written, at its own key; a good one reads back with `Model` set to its first.
- Files: `internal/config/craft_models.go` (new), `internal/config/craft_models_test.go` (new), `internal/config/engines_validate.go`, `internal/localcfg/localcfg.go`, `internal/projectpolicy/policy.go`, `internal/projectpolicy/craft_models_test.go` (new).
- Reuses: `ModelIDProblem`, `ProviderFor`, `CatalogEligible`; `internal/config/craft_effort.go` for a check that needs the providers.
- Rules, local config: refuse `model` beside `models` once, in `parse`, on the document as written; `validate` runs again on the filled config (`Override`, on every cloud command) and accepts a `Model` that is empty or the first. Refuse fewer than two IDs, a repeat, a comma, a bad ID, and a model no `CatalogEligible` provider serves (D5340). After the checks, fill `Model` with the first, in `crafts` and in every engine, before `CraftEffortProblems` runs, so an effort beside a list is refused as it is beside a model.
- Rules, node: a strict read refuses `models` whose first is not `model`; any other read drops the list and keeps `model`.
- Interfaces, produced: `config.ValidateCraftModels(c Crafts, e Engines, providers map[string]ModelProvider) []Problem`.
- Tests: `TestValidateCraftModels` (one case per rule), `TestLocalConfigFillsTheFirstModel`, `TestLocalConfigWithAListSurvivesARewrite` (parse, `Marshal`, parse, then a reordered list parses too), `TestOverrideAcceptsALoadedList` (`Override("", "")`), `TestEffortBesideAListIsRefused`, `TestEngineWithOnlyAListIsValid`, `TestNodeDropsAListThatDisagrees`, `TestStrictNodeRefusesAListThatDisagrees`.
- Command: `go test ./internal/config/ ./internal/localcfg/ ./internal/projectpolicy/ -run 'CraftModels|FillsTheFirst|SurvivesARewrite|OverrideAccepts|BesideAList|OnlyAList|ListThatDisagrees|Engines' -count=1`
- Red step: `TestValidateCraftModels` fails to compile.
- Depends on: C1 (the type and field).
- Commit: `feat(config): check a craft's model list`
- Reviewer tier: standard.

### T4: the list resolves with its model
- Acceptance: whichever layer or engine wins a craft's model also decides its list, an empty one included.
- Files: `internal/craft/resolve.go`, `internal/craft/model_test.go`, `internal/engine/resolve.go`, `internal/engine/resolve_test.go`, `internal/runner/poolchoice.go` (`craftLayers` clears a repository's lists, as it does efforts), `internal/runner/poolchoice_list_test.go` (new).
- Reuses: the `models` map in `craft.Resolve`; the field-by-field merge in `engine.Lineup`.
- Interfaces: fills `Effective.Models` (C1); `Lineup` answers crafts with `Models`.
- Tests: `TestResolveListFollowsItsModel` (a narrower single model clears a wider list), `TestResolveInheritsTheList`, `TestLineupChildModelReplacesTheParentsList`, `TestCraftLayersClearARepositorysList`.
- Command: `go test ./internal/craft/ ./internal/engine/ -run 'List' -count=1 && go test ./internal/runner/ -run 'CraftLayersClear' -count=1`
- Red step: `TestResolveListFollowsItsModel` fails.
- Depends on: C1 (the fields).
- Commit: `feat(craft): resolve a model list with its model`
- Reviewer tier: standard.

### T5: publishing a list
- Acceptance: `update` publishes `model` at once and a top-level craft's `models` only when the effort hold clears; an engine's list goes at once.
- Files: `internal/cli/project_cmd.go` (`publishedCrafts`, `craftLines`), `internal/cli/update_effort_publish_stage.go` (`statesEffort`, `effortsOnto`, its texts), `internal/cli/update_engines_move.go` (`mergeReposEngines`), `internal/cli/projectcfg_publish.go` (`mergeProject`), `internal/cli/craft_models_publish_test.go` (new), `internal/cli/craft_models_fence_test.go` (deleted). Over five because each is a separate writer of the published list, and one left behind splits it from its model.
- Reuses: `effortHeld`; `unknownWidening`, which already reports any change to a craft's models, so it needs no new rule.
- Rules: lift C1's fence and delete its test. A local `model` replaces the node's model and drops its list, hold or no hold. A local `models` replaces both; under the hold it sets the node's `model` to its first and keeps the node's list only while the two lists are equal, because a stale list could name a model whose route is gone and block the policy stage. A craft the local config does not set keeps both. A local list counts in `statesEffort`. `effortsOnto` copies a list only where the node's `model` is its first. `mergeReposEngines` keeps the list of the local or published craft whose model it takes; a list in the repos file is not moved, and one line names it, as for `effort`. `mergeProject` merges `model` and `models` as separate keys, so a merge can leave a craft with both, which the read-back refuses: keep the published form where the published side was chosen, else this machine's (F22). The publish diff prints the list. Before it writes, the effort stage runs `ModelRoutingProblems` on the patched node and skips with that problem as its reason (F19). Where engines-default T8 has landed, the engine it copies into the local file keeps its lists; `TestStaleMachineKeepsTheNodesList` pins it.
- Tests: `TestPublishedCraftsHoldAList`, `TestPublishedCraftModelClearsTheNodesList` (held and not, `[A,B]` to `A` included), `TestHeldPublishDropsAChangedList` (`[X,Y]` to `[X,Z]` with Y's route gone), `TestEffortStageSkipsAnUnroutedCraft` (with the test-selector craft, which has the hole today), `TestEffortStagePublishesTheList`, `TestPublishedEngineCarriesItsList`, `TestEngineMoveKeepsTheListWithItsModel`, `TestProjectMergeKeepsModelAndListTogether` (no base, and a conflict resolved to each side), `TestPublishDiffShowsAList`, `TestAddingAListedModelIsALoosening` (a pin: green from the start), `TestPreviousReleaseReadsAnEngineList` (a struct without `models` decodes the first model).
- Command: `go test ./internal/cli/ -run 'PublishedCraft|HeldPublish|PublishedEngine|EffortStage|ListedModel|PreviousReleaseReads|UpdateHolds|EngineMove|ProjectMergeKeeps|PublishDiffShows|StaleMachine' -count=1`
- Red step: `TestPublishedCraftsHoldAList` fails.
- Depends on: C1 (the fields). It builds its configs as structs, so it needs none of T3's parsing.
- Commit: `feat(update): publish a craft's model list`
- Reviewer tier: opus, independent review (the published policy).

## Slice 2: the choice

### T6: every listed model is checked and granted
- Acceptance: a list whose second model is not allowed, routed or priced is refused at launch, naming it; the launch's grant covers every model listed in the launcher's config or the node; `validate` never judges a list a run ignores.
- Files: `internal/cli/run.go` (`launchRunModels`, `launchLevelModels`), `internal/cli/validate.go` (`craftsOf`; `validateCraftLayers` clears the ignored keys with `craftNoEffort`), `internal/cli/recipes_skew.go` (`launchEngineCrafts`), `internal/cli/claude_gate.go` (`runCraftModels`), `internal/cli/routing.go` (`routingModels`), `internal/projectpolicy/policy.go` (`publishedModels`), `internal/projectpolicy/engines.go`, `internal/cli/craft_models_launch_test.go` (new), `internal/projectpolicy/engines_test.go`. Over five because each is a separate reader of the same answer, and one left behind lets an unchecked model run.
- Reuses: `config.CraftModel`: a list adds one entry per model, at the `models` key's path. The existing checks then judge each. The grant also takes the node's crafts, which `launchResolve` has already read.
- Tests: `TestLaunchGrantCoversEveryListedModel`, `TestLaunchGrantCoversTheNodesList`, `TestUpdateTwiceWithAnUnroutedList` (the first skips the list with its reason, the second still reads the node), `TestRoutingRmKeepsAListedModelsEntry`, `TestLaunchRefusesAListedModel` (not allowed, not routed, not priced), `TestValidateIgnoresARepositorysList`, `TestEngineRoutingProblemsNamesAListedModel`.
- Command: `go test ./internal/cli/ -run 'ListedModel|LaunchGrant|RepositorysList|UnroutedList|RoutingRm|ClaudeGate' -count=1 && go test ./internal/projectpolicy/ -run 'ListedModel|EngineRouting' -count=1`
- Red step: `TestLaunchGrantCoversEveryListedModel` finds one source.
- Depends on: T4 (it reads the resolved lists, which is behaviour); T3 (both edit `projectpolicy/policy.go`); T5 (the two-updates test needs its check).
- Commit: `feat(launch): check and grant every listed model`
- Reviewer tier: opus, independent review (it decides the credential grant).

### T7: the run picks its model
- Acceptance: a run whose craft has a list runs the cheapest for every stage of that craft and records why; with no list it makes no request.
- Files: `internal/runner/modelchoice.go` (new), `internal/runner/modelchoice_test.go` (new), `internal/runner/policy.go` (one call, after `applyEngine` and before `applyCrafts`), `internal/config/levels.go` and `internal/cli/recipes_skew.go` (D5345 at launch), `internal/modelprice/modelprice.go` and its test (the two fixes below).
- Reuses: `stageCrafts` and `resolveEngine`, both memoized, whose answers it rewrites; `modelProviders`; `stageCraft`; `Store.Sibling(id).ReadRecord`.
- Order, per distinct list: the earlier run's model when it is on the list, taken from the first craft in `CraftNames` order that has one (D5338), else `modelprice.Estimate` under one 5-second context for the whole run, else the first model. The lowest estimate wins; a tie goes to the earlier in the list.
- Rules: write the choice into both the resolved crafts and the engine's lineup, then clear nothing else. A list whose models sit on two providers is estimated per provider. While review levels 1 and 2 are both on, the senior review's choice leaves out the model level 1 runs, and the launch judges its list the same way (D5345). Record one `ModelChoice` per craft that has a list. One log line names the craft, the model and the reason.
- In `modelprice`, from T1's review: a JSON type error reads "unexpected response shape", not a Go type; and a test pins that the first failure ends the other reads.
- Tests: `TestEstimateStopsAtTheFirstFailure`, `TestRunPicksTheCheapestListedModel` (slot, pins and record agree), `TestEngineLevelsRunTheChosenModel`, `TestFollowUpKeepsTheEarlierModel`, `TestFollowUpChoosesAgainWhenTheModelLeftTheList`, `TestFollowUpReadsTheStageModelOfAnOlderRecord`, `TestResumeKeepsTheModel`, `TestUnreadPricesUseTheFirstModel`, `TestSlowPricesStopAtTheLimit`, `TestNoListMakesNoRequest`, `TestCraftsSharingAListShareTheChoice`.
- Command: `go test ./internal/runner/ -run 'ListedModel|ChosenModel|EarlierModel|ChoosesAgain|StageModelOfAnOlder|ResumeKeepsTheModel|UnreadPrices|SlowPrices|NoListMakes|SharingAList' -count=1 && go test -race ./internal/modelprice/ -count=1`
- Red step: `TestRunPicksTheCheapestListedModel` runs the first model.
- Depends on: C1 (the record), T1 (the estimate), T4 (the resolved lists).
- Commit: `feat(runner): run the cheapest of a craft's listed models`
- Reviewer tier: opus, independent review (it decides where a repository's code is sent).

### T8: writing and reading a list
- Acceptance: both writers save a list and refuse a bad one before writing; both listings print it.
- Files: `internal/cli/engines_set.go`, `internal/cli/engines.go`, `internal/cli/models_use.go`, `internal/cli/writers_models_use.go`, `internal/cli/craft.go`, `internal/cli/craft_models_test.go` (new), `internal/cli/testdata/writer_gaps.golden`, `schemas/craft-ls.schema.json`, `website/content/cli-reference.md` (generated: `go run ./ee/clidoc`). Over five because the two writers, two readers and their pinned lists are one surface.
- Reuses: `craftEffortWrite` as the pattern, its refusal in a coding agent's session included; `yamledit` for the list.
- Rules: `--craft coder=A,B` writes `models` and one ID writes `model`; writing either removes the other, and `models use crafts.<craft>.models A` with one ID does the same. `engines set NAME --strength N` on an engine only the node holds copies its lists too, and so does `--effort` once engines-default T10 has landed. `craft ls` judges every listed model and reports the first problem, naming the model. `craft ls --json` adds `models` beside `model`. `engines list --json` keeps `crafts` (craft to first model) and adds `craft_models`, craft to list, only for crafts that have one. The text shows `A or B, cheapest per run`.
- Tests: `TestEnginesSetWritesAList`, `TestEnginesSetOneModelClearsTheList`, `TestEnginesSetStrengthKeepsTheList`, `TestModelsUseWritesACraftList`, `TestModelsUseWithOneModelClearsTheList`, `TestCraftLsNamesAnUnservableListedModel`, `TestCraftListWritesRefuseACodingAgentSession`, `TestCraftLsShowsAList`, `TestEnginesListShowsAList`.
- Command: `go test ./internal/cli/ -run 'WritesAList|ClearsTheList|CraftList|ShowsAList|WriterGaps|EnginesSet|EnginesList|CraftLs' -count=1 && go test ./ee/clidoc/ ./internal/clidoc/... -count=1`
- Red step: `TestEnginesSetWritesAList` writes one ID holding a comma.
- Depends on: T3 (the write reads back through its checks), T4 (the listings print the resolved list).
- Commit: `feat(cli): write and show a craft's model list`
- Reviewer tier: standard.

## Slice 3: proof and words

### T9: end to end, and the documents
- Acceptance: one test goes from `engines set` through publish to a run's record; the documents say what a list does and does not do.
- Files: `internal/cli/craft_models_e2e_test.go` (new), `docs/multi-model.md`, `docs/gcp-live-checklist.md` (Check 1760), `plugin/skills/working/reference/launch.md`, and the notes file of the release it ships in.
- Reuses: `craft_effort_e2e_test.go`.
- The documents say: the pick is by price alone; it is an estimate on a typical run; unread prices use the first model; a follow-up keeps its model; how to add Mistral (`fugaro models add`, then `fugaro engines set`). The release notes say to upgrade every CLI before the first list (D5344).
- Tests: `TestCraftModelListEndToEnd`; the existing Docs tests; the website's check.
- Command: `go test ./internal/cli/ -run 'CraftModelListEndToEnd|Docs' -count=1 && go test ./plugin/ -count=1 && (cd website && npm run check)`
- Red step: `TestCraftModelListEndToEnd` finds no `model_choices`.
- Depends on: T2 (the documented example is priced), T5, T6, T7, T8 (it runs all of them).
- Commit: `docs(craft-model-lists): how a list works, with an end-to-end test`
- Reviewer tier: opus, independent review (a plugin skill).

## Parallel execution

| Level | Tasks |
| --- | --- |
| 0 | C1, T1, T2 |
| 1 | T3, T4, T5 |
| 2 | T6, T7, T8 |
| 3 | T9 |

Critical path, as `fugaro plan graph` reads it: C1 → T3 → T6 → T9, 4 of 10 tasks. C1 → T4 → T7 → T9 is as long in tasks, and T7 is the largest task.

**Shared files**, never two writers in one level but for the last row, which the release rule orders:

| File | Writers |
| --- | --- |
| `internal/craft/resolve.go` | C1 (0), T4 (1) |
| `internal/projectpolicy/policy.go` | T3 (1), T6 (2) |
| `internal/cli/craft.go` | C1 (0), T8 (2) |
| `internal/cli/project_cmd.go` | C1 (0), T5 (1) |
| `internal/cli/craft_models_fence_test.go` | C1 (0), T5 (1, deletes it) |
| `internal/cli/testdata/writer_gaps.golden` | C1 (0), T8 (2) |
| `internal/modelprice/modelprice.go` and its test | T1 (0), T7 (2) |
| `internal/cli/recipes_skew.go` | T6 (2), T7 (2): T6 merges first |

**Release rule:** T3, T5, T6 and T7 ship in one release, and T6 merges before T7. T5 without T6 could publish an unrouted list the next release refuses to read; T7 without T6 would let a run choose a model its launch neither checked nor was granted. It is an order of merging, not of building, so it is no edge.

## Order against engines-default

That plan is approved and edits the same files (F21). Launch each task here only after the ones it names there have landed:

| Task here | After, in engines-default | Shared file |
| --- | --- | --- |
| C1 | T4, T6, T17, T18, T21 | the registry and its count, `project_cmd.go`, `retired.go`, `layer.go`, `craft_max_output_strip.go` |
| T3 | T2, T4, T19 | `engines_validate.go`, `localcfg.go`, `projectpolicy/policy.go` |
| T4 | T19 | `internal/engine/resolve.go` (comments) |
| T5 | T6, T7, T8, T9, T12, T13, T21 | `project_cmd.go`, `update_engines_move.go`, `update_effort_publish_stage.go`; T8 for its behaviour |
| T6 | T11, T16, T19 | `projectpolicy/engines.go`, `projectpolicy/policy.go`, `recipes_skew.go` |
| T7 | T16 | `recipes_skew.go` |
| T8 | T2, T4, T5, T10 | `engines_set.go`, `models_use.go`, `writer_gaps.golden`, `cli-reference.md` |
| T9 | T19, T20 | `docs/multi-model.md`, `docs/gcp-live-checklist.md` |

C1 also shares `docs/repo-settings.md` with its T20: a text merge, not worth a wait. T1 and T2 share nothing with it. These are launch conditions, not edges: the graph holds this plan's tasks only.

## Dependencies broken and kept

The contract-first switch is on. C1 already holds every shape two tasks share, so no further edge was broken:

- T3, T4, T5 → C1: kept; they compile against its types.
- T7 → T1: only an interface, but T1 is at level 0 and off the critical path, so a contract would add two tasks and save nothing.
- T6, T7, T8 → T4: kept; their tests need lists that really resolve.
- T6 → T3: kept; one file.
- T6 → T5: kept; its test runs T5's check.
- T8 → T3: kept; the writers rely on its refusals.
- T9 → all: kept; it runs them together.

## The estimate

Not quoted: `fugaro plan graph` prints its estimate line only in the text form, and a coding agent's session gets the JSON form, which has none. The owner sees it with `fugaro plan graph --plan docs/craft-model-lists/implementation-plan.md`. It is informational and reserves no budget.

## Checks

- **1760** (owner-run, sandbox, after the release): see the reconciliation. No agent runs it.

## After the deploy

Nothing beyond `fugaro update`. Using a list is the owner's choice, not a release step; whoever writes the first one upgrades every CLI of the project before it (D5344).

## Considered and declined

- Per-call routing by OpenRouter, failover to another listed model, the built-in catalog or run history as the price source, a configurable token mix (D5330, D5337).
- `runs show` and the console printing the choice: the record and the log hold it, and each stage already names its model.
- F12 needs no task: nothing sends the fields the gateway refuses.
