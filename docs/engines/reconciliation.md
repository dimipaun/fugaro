# Engines: reconciliation

Checked against `main` at `5e950246a6` on 2026-12-12. **Where this document disagrees with [spec.md](spec.md), it wins.**

## The design, as amended

An **engine** is a named block of [crafts](../model-crafts/spec.md), each set to an exact model ID, defined once in the project layer (`defaults.engines`). An engine may `extends` one other engine (one level only). The project picks an engine with `defaults.engine` (`default`, `repos`, `areas`), using the order rigor already uses. A run may name one with `fugaro run --engine NAME`, and a `--pr` follow-up keeps the engine its PR's runs recorded. At bootstrap the runner turns the name into models from the published policy node and writes them into the run's model slots. They beat every project model key and lose only to the escalation ladder's grade. No release gate is needed: the runner upgrades itself to the launcher's release before it reads the task (D4134). The run records `engine` in its run record, `fugaro report --by engine` groups spend by it, and `runs ls`, the PR body and the console show it. Escalation, the ladder, the ceiling and per-engine budgets are not part of this work (D4121, D4127).

A project with no engines runs exactly as today.

## Assumptions

- A1. "Job" in the spec means one run, and "task" means a run together with its `--pr` follow-ups (the chain `runstore` already sums).
- A2. "Project Fugaro YAML" means the project layer (`~/.config/fugaro/projects/<project>.layer.yaml`, published as `projectpolicy.Policy`), not a repository's `fugaro.yaml`.
- A3. "Recipe roles" means the model slots a run's stages fill, which the code calls crafts.
- A4. The spec's V6/V8/V12 lineups are examples, not defaults Fugaro ships: Fugaro ships no engine.
- A5. "Areas" are the project layer's rigor areas (`rigor.Area`: `name`, `match`, `members`), not a new grouping.

## What the repository already has

| Spec concept | What the repository has |
| --- | --- |
| Role | Craft: `config.CraftCoder`, `CraftReview`, `CraftSeniorReview`, `CraftSecurityReview`, `CraftMergeJudge` (`internal/config/craft.go`), with fixed inheritance (`craftParent`: review and merge-judge follow coder, security-review follows senior-review) |
| Model entry (`opus`, `deepseek`) | None. A model is an exact ID; the routing table (`projectpolicy.ModelRouting`, `internal/routing`) decides how it is reached; aliases are refused (docs/models-commands) |
| Project lineup of models | `defaults.agent.crafts` (`config.LayerAgent`), resolved by `craft.Resolve` (`internal/craft/resolve.go`) |
| A stronger lineup on a stuck PR | The escalation ladder's R2 on `model_grades.strong` or `strongest` (`config.ModelGrades`, `internal/escalation`, `task.Spec.ModelGrade`) |
| Precedence default, area, repo | `rigor.Resolve` (`internal/rigor/resolve.go`), areas as `rigor.Area` (`internal/rigor/area.go`), written by `fugaro rigor set` (`newRigorSetCmd`, `internal/cli/rigor.go`) |
| Model order at a stage | `craft.ModelRungs`: `task.grade` > `agent.levels.<level>.model` > `agent.crafts.<craft>.model` > `agent.models.<role>` > `agent.model`, applied in `(*run).stageModel` (`internal/runner/routing.go`) |
| Cost per role and per model | `runstore.StageTiming` (`stages[].model`, `stages[].model_usd`), `runstore.Cost.ModelBy`; chain totals in `internal/runstore/chain.go` |
| Spend by a dimension | `fugaro report --by` (`ee/report/report.go` `ParseDim`), eight words; `ByMode` already reads run records (`Rec.Mode`); the console mirrors them (`SPEND_DIMENSIONS`, `console/src/renderer/screens/spend.ts`) |
| Follow-up keeps a launch choice | `--pr` keeps recipe and tier (`internal/cli/followup.go`) |

## Findings

- **F1 (Exists).** The spec's roles are the crafts. `first_reviewer` is `review`, `senior_reviewer` is `senior-review`, `security_reviewer` is `security-review`, and the spec leaves out `merge-judge`. Recipes declare steps (`internal/recipe`, `StepFirstLine`...), not roles, so "the roles the recipe declares" (spec §3) has no source. What follows: an engine's keys are the five craft names, a closed set, and inheritance follows `craftParent`. → D4120.
- **F2 (Wrong).** "Model names refer to model entries already defined in project config" (spec §3): no such entries exist. Models are exact IDs, and `fugaro models add` refuses an alias. → D4120.
- **F3 (Rule).** Spec §4 step 4, "Repo's Fugaro YAML", conflicts with D3237: every model key in a repository file is lifted to the project (`config.LiftedKeys`, `internal/config/lifted.go`: `agent.crafts.*.model`, `agent.models.*`, `agent.levels.*.model`, `model_grades.*`). → D4122.
- **F4 (Exists, overlap).** Spec §5 duplicates the escalation ladder (docs/outer-loop-escalation: R2 runs one stronger pass on a model grade). The ladder is built (E0–E13, E16) but not working yet (docs/status.md). Stalled follow-ups stop after two runs (`stalled.MaxAttempts`). → D4121.
- **F5 (Rule).** The name "engine" already means "Fugaro core" in text a user reads: `doctor` says "from the engine's floor" (`internal/cli/doctor_security.go`), and `--used-usd` help says "what the engine read from the chain's runs" (`internal/cli/chain_continues.go`). `--engine` is free. "Tier" is taken (`--tier`, credential tiers, review tiers). → D4123.
- **F6 (Gap).** "Same precedence as rigor" (spec §4) is not what the spec lists. Rigor ranks an area whose `members` name the repo above the repo entry (D3294), and an area that matches only by `match` below it. Rigor also re-resolves from the run's diff, but an engine must be fixed before the coder starts. → D4124.
- **F7 (Gap).** The spec does not say where an engine sits among the existing model keys. If it took the craft rung, `agent.levels.<level>.model` would quietly beat it. → D4125.
- **F8 (Exists).** Cost per stage and per model is already recorded. Only the run-level engine name is missing (`runstore.Record` has `rigor`, `recipe`, `tier`, but no lineup). → D4126.
- **F9 (Gap).** The spec names no writer for the catalog. Every other layer key has a command (`fugaro rigor set`, `fugaro models use`). → D4128.
- **F10 (Gap).** A follow-up's engine is not stated once escalation is gone. `--pr` keeps recipe and tier today. → D4129.
- **F11 (Gap).** Who resolves the engine, and what a task may carry. A task can already carry a model ID (`overrides.model`, an `ab` challenger; the validator refuses `overrides.model` beside `ab` only to keep the arms comparable). An engine adds no new path for one: the task carries a name, and the models come from the published node. → D4130.
- **F12 (Gap).** Validation: unknown craft, chained `extends`, an `extends` that names no engine, a default, repo or area entry that names no engine, a model no routing entry matches. Model grades already have this shape (`config.ValidateModelGrades`, `projectpolicy/modelgrades.go`). → D4131.
- **F13 (Gap).** Display. The PR body status line is `rigor: <level> (<from>...)` (`(*run).rigorPart`, `internal/runner/prflow.go`), `runs ls` has a `MODE` column, and the console filter is `LiveFilterField = 'status' | 'launcher' | 'recipe' | 'repo'`. The mode is lower case everywhere, so the spec's "Startup · V8" is a display the code does not use. → D4132.
- **F14 (Exists, settled in review round 2).** Mixed releases. `task.Parse` is strict (`DisallowUnknownFields`), but a cloud runner first upgrades itself to the release stamped in the task and re-execs (`upgradeToStamp`, `internal/cli/exec.go`, D3441). An image below `selfupgrade.MinRunner` is refused at launch and rebuilt by `fugaro update` (D3467). The per-key image gates such as `modelGradesSince` were retired (ground-rules CV3, D3446). So a task carrying `engine` parses on every image a launch may use. Round 1 missed the self-upgrade. → D4133, D4134.
- **F15 (Gap, review round 1).** Model slots. The craft model is a bootstrap write into the run's slots (`(*run).applyCrafts` → `WriteCraftRoles`, `internal/runner/craftmodel.go`, called from `resolvePolicy` before `applyGrade`), because the gateway's pins and cost read the slots (D1661). An engine read only in `stageModel` would leave the gateway refusing the model the run was told to run. `WriteCraftLevels` skips a level whose model is already set (`cfgLevelModel`), so a craft layer can never beat `agent.levels.<level>.model`. The launch mirrors the write (`launchCraftWrites`, `internal/cli/recipes_skew.go`). A shadow arm refuses a coder craft that names a model (`refuseArm`). → D4136.
- **F16 (Gap, review rounds 1 and 2).** An engine's model passes the same launch checks a craft's model does (D1665 in `internal/cli/recipes_skew.go`: the allow-list, the route, a price row and the craft's access). An engine never names a credential, but each craft's `access` stays the project's, and a pool access is admitted only if every member serves the stage's exact model (`config.PoolModelProblems`, D1637). An engine that changes a craft's model can therefore make its pool refuse. → D4131.
- **F18 (Gap, review round 2).** Publishing. `fugaro update` publishes grades from the local config (`add("model_grades", publishedModelGrades(...))`, `internal/cli/init_policy_publish.go`), and the settings registry test (`TestRegistryCoversEveryConfigField`, `internal/settings/registry_test.go`) fails for any new layer field without a registry entry. Policy-node members are top level and listed in `knownTopLevelKeys` (`internal/projectpolicy`). → plan tasks B1, B4, T2.
- **F19 (Gap, review round 2).** Edge cases: a `--pr` follow-up whose carried engine was since removed; a `match` area when no `--path` is given. → D4137.
- **F17 (Gap, review round 1).** Two areas in one rank naming different engines. Rigor takes the strictest; engines have no order. → D4135.

## Decisions

| # | Question | Recommendation, and the alternative | Answer |
| --- | --- | --- | --- |
| D4120 | What does an engine hold? (F1, F2) | Crafts mapped to exact model IDs, reusing craft inheritance and the routing table. Alternative: a new alias catalog (`opus` → an ID), which is a second naming layer. | **Crafts → model IDs**, 2026-12-12 (the recommendation) |
| D4121 | How does engine escalation relate to the escalation ladder? (F4) | One ladder: engines replace the model grades. Alternatives: the two side by side; no escalation yet. | **No escalation yet**, 2026-12-12 (not the recommendation). Spec §5, `ladder`, `ceiling`, `auto_escalate`, `--allow-above-ceiling`, the effectiveness and rung-landed reports, and open questions 1 and 2 move to a later spec. |
| D4122 | Where can an engine be chosen? (F3) | Project layer (default, area, repo) plus `fugaro run --engine`, with no repository key. Alternative: `engine:` in fugaro.yaml as a pointer, which puts a model choice back in repository hands. | **Project + `--engine`**, 2026-12-12 (the recommendation). Spec §4 step 4 is dropped. |
| D4123 | Name of the axis (F5) | "engine", rewording the existing user-facing uses meaning Fugaro core. Alternatives: leave the old text; another word. | **Engine; reword the old**, 2026-12-12 (the recommendation) |
| D4124 | Precedence order (F6) | Rigor's order: default < `match` area < repo entry < `members` area < `--engine`, resolved once before the coder starts from the repository's membership and `--path`, never from the diff. Alternative: the spec's literal order. | **Rigor's order, at launch**, 2026-12-12 (the recommendation). **Amended after review** (round 1): "at launch" is read as "once, at the runner's bootstrap, before the coder starts": the runner resolves it from the published node (D4130), which the launcher cannot alter. The intent (fixed once, never from the diff) is kept. **Confirmed by the owner 2026-12-12** (review round 2). |
| D4125 | Rank of an engine among model keys (F7) | Just below `task.grade`: a resolved engine beats every project model key, and the ladder's grade still wins on R2. Alternative: at the crafts rung. | **Below grade only**, 2026-12-12 (the recommendation) |
| D4126 | Reporting scope (F8, spec §6) | The run record gains `engine`; `report --by engine`; per-craft cost from the stages; an engine column and filter in `runs ls` and the console. Alternative: also `--by area`. | **Engine dimension**, 2026-12-12 (the recommendation). `--by area` is declined. |
| D4127 | Per-engine budgets (spec open question 3) | Reporting only; the existing caps are the fence. Alternative: a new cap scope. | **Reporting only**, 2026-12-12 (the recommendation) |
| D4128 | Who writes the catalog (F9) | `fugaro engines set NAME [--extends E] --craft C=ID...`, `engines rm NAME`, `engines use NAME [--repo R \| --area GLOB --name N]`, mirroring `rigor set`, plus `engines list`. Alternative: hand-edit the project file. | **engines set, rm and use, plus list**, 2026-12-12 (the recommendation) |
| D4129 | A follow-up's engine (F10) | Resolution: a `--pr` follow-up keeps the engine its PR's runs recorded, as it keeps recipe and tier; `--engine` replaces it. | stated, no question (follows from D4121) |
| D4130 | Who resolves, and what the task carries (F11) | Resolution: the task carries only a name (`task.Spec.Engine`). The runner resolves it against the **published policy node only**, never the layer the task carries, so an edited local layer file cannot put models into a run. It runs the project's own choice when the task names none. The launcher checks a name against the same published node, so an unpublished engine is refused at launch and not in the runner. The runner refuses an unknown name as a known field with a bad value. | stated, no question; "node only" added after review round 1 |
| D4131 | Validation (F12, F16) | Resolution: keys are the five crafts (closed set, strict decode); each holds a model only, and an `access` is refused (the craft's access stays the project's, and the routing table serves the model); `merge-judge`, if set, equals the engine's `coder` model, because the judge runs the coder's slot (`config.CraftMergeJudge`); a pool access that cannot serve the engine's model is refused at launch with the craft named (D1637); a name is 1–32 of `[A-Za-z0-9-]`; `extends` names an engine that extends none; every model is a model ID that a routing entry matches (checked at publish, as grades are) and passes the D1665 launch checks (allow-list, route, price row) at launch; `default`, `repos` and `areas` name catalog engines. A refusal names the key and the fix, in one line. | stated, no question; amended after review round 1 |
| D4132 | Display (F13) | Resolution: the PR body status line gains `engine: <name> (<from>)` beside the rigor part; `runs ls` gains an `ENGINE` column; `--json` gains `engine`; the console gains an `engine` live filter and spend dimension. Lower case as today; no "Startup · V8" form. | stated, no question |
| D4133 | Mixed releases (F14) | Resolution: no version gate, because an older runner would ignore `engine`. | **Withdrawn after review** (round 1): the premise was wrong (F14), since an older runner refuses the task. D4134 replaces it. The policy node still takes `engines` and `engine` as new members older readers skip (`projectpolicy.Decode`), so the policy version does not change. |
| D4134 | How does a launch treat an image older than the engines release? (F14) | A launcher gate, `engineSince` in `recipes_skew.go` like `modelGradesSince`: a launch that would carry `engine`, or a layer with engines, to an older image is refused in one line naming the fix. This is allowed under the gate rule because the old reader refuses the whole task rather than ignoring one field. Alternatives: strip the field and warn; make the runner tolerant one release first. | ~~Launcher gate~~, 2026-12-12, on a wrong premise. **Re-asked after review round 2: No gate**, 2026-12-12 (the recommendation): the runner self-upgrades (F14), as every field since CV3 relies on. |
| D4135 | Two areas in one rank (F17) | Resolution: the first in file order wins, and `engines list` shows which. Rigor's "strictest" has no meaning for engines. | stated, no question (review round 1) |
| D4136 | Model slots and arms (F15) | Resolution: at bootstrap, after the craft write and before `applyGrade`, the runner writes the engine's models into the role and level slots, overwriting a level's model (D4125). `WriteCraftLevels` cannot do this, since it skips a set level. `applyGrade` still runs after and wins. The launch's `launchCraftWrites` mirrors the same write, so the launch checks judge the models the run will use. Amended after review round 2. A challenger arm with an engine whose coder names a model is refused, as `refuseArm` refuses a craft's. | stated, no question (review round 1) |
| D4137 | Edge cases (F19) | Resolution: a follow-up whose carried engine is no longer in the catalog is refused at launch, naming `--engine` and the catalog. With no declared paths, a `match` area matches nothing, so the repository entry or the default decides. | stated, no question (review round 2) |

## Spec items declined or deferred

- §5 auto-escalation, `ladder`, `ceiling`, `auto_escalate`, `--allow-above-ceiling`, "flagged for a human", passing the stop reason to the escalated run: deferred (D4121).
- §6 "which rung finally landed it" and the effectiveness report: deferred with escalation (D4121). Spend by area: declined (D4126).
- §4 step 4 (repository file): dropped (D4122). "If unspecified, the first rung of the ladder": with no ladder, no default means no engine, which is today's behaviour.
- §7 "Startup · V8 (escalated from V6)": becomes the lower-case status line of D4132.
- §8 open questions 1 and 2: deferred with escalation. Question 3: D4127.

## Open tensions and items

- O1. Open PR #5333 (project-config-publishing, D4090–D4109) changes how the whole project config is published. Whichever merges second re-checks that `defaults.engines` reaches the policy node by the new path (task T2).

## UNVERIFIED

- U1. `craft.ModelRungs` is pinned in `internal/craft/model_test.go`, and listed in `docs/model-crafts/activation-contract.md`. Whether a docs test pins that table is unverified, so T5 owns both files and runs the Docs tests.
- U2. Settled in review round 2: `TestRegistryCoversEveryConfigField` requires every new layer field registered, so B1 registers them.
- U3. Settled in review round 1: `website/content/cli-reference.md` is generated (`go run ./ee/clidoc`) and pinned by `ee/clidoc/cliref_test.go`, so every task that changes CLI help regenerates it.
- U4. Settled in review round 2: `config.CraftMergeJudge`'s comment says the judge runs the coder's slot, so D4131 holds `merge-judge` to the coder's model.
