# Engines: reconciliation

Checked against `main` at `5e950246a6` on 2026-12-12. **Where this document disagrees with [spec.md](spec.md), it wins.**

## The design, as amended

An **engine** is a named block of [crafts](../model-crafts/spec.md), each set to an exact model ID, defined once in the project layer (`defaults.engines`). An engine may `extends` one other engine (one level only). The project picks an engine with `defaults.engine` (`default`, `repos`, `areas`), using the order rigor already uses. A run may name one with `fugaro run --engine NAME`, and a `--pr` follow-up keeps the engine its PR's runs recorded. At bootstrap the runner turns the name into models. That model beats every project model key and loses only to the escalation ladder's grade. The run records `engine` in its run record, `fugaro report --by engine` groups spend by it, and `runs ls`, the PR body and the console show it. Escalation, the ladder, the ceiling and per-engine budgets are not part of this work (D4121, D4127).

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
- **F11 (Gap).** Who resolves the engine, and what a task may carry. If a task carried model IDs, a launcher could run a model outside the owner's catalog (`task.Overrides.Model` is refused by the task validator for this kind of reason). → D4130.
- **F12 (Gap).** Validation: unknown craft, chained `extends`, an `extends` that names no engine, a default, repo or area entry that names no engine, a model no routing entry matches. Model grades already have this shape (`config.ValidateModelGrades`, `projectpolicy/modelgrades.go`). → D4131.
- **F13 (Gap).** Display. The PR body status line is `rigor: <level> (<from>...)` (`(*run).rigorPart`, `internal/runner/prflow.go`), `runs ls` has a `MODE` column, and the console filter is `LiveFilterField = 'status' | 'launcher' | 'recipe' | 'repo'`. The mode is lower case everywhere, so the spec's "Startup · V8" is a display the code does not use. → D4132.
- **F14 (Gap).** Mixed releases. An image built before this work ignores a task's `engine` and runs the project's crafts. The record then carries no `engine`, which shows what happened. → D4133.

## Decisions

| # | Question | Recommendation, and the alternative | Answer |
| --- | --- | --- | --- |
| D4120 | What does an engine hold? (F1, F2) | Crafts mapped to exact model IDs, reusing craft inheritance and the routing table. Alternative: a new alias catalog (`opus` → an ID), which is a second naming layer. | **Crafts → model IDs**, 2026-12-12 (the recommendation) |
| D4121 | How does engine escalation relate to the escalation ladder? (F4) | One ladder: engines replace the model grades. Alternatives: the two side by side; no escalation yet. | **No escalation yet**, 2026-12-12 (not the recommendation). Spec §5, `ladder`, `ceiling`, `auto_escalate`, `--allow-above-ceiling`, the effectiveness and rung-landed reports, and open questions 1 and 2 move to a later spec. |
| D4122 | Where can an engine be chosen? (F3) | Project layer (default, area, repo) plus `fugaro run --engine`, with no repository key. Alternative: `engine:` in fugaro.yaml as a pointer, which puts a model choice back in repository hands. | **Project + `--engine`**, 2026-12-12 (the recommendation). Spec §4 step 4 is dropped. |
| D4123 | Name of the axis (F5) | "engine", rewording the existing user-facing uses meaning Fugaro core. Alternatives: leave the old text; another word. | **Engine; reword the old**, 2026-12-12 (the recommendation) |
| D4124 | Precedence order (F6) | Rigor's order: default < `match` area < repo entry < `members` area < `--engine`, resolved once at bootstrap from the repository's membership and `--path`, never from the diff. Alternative: the spec's literal order. | **Rigor's order, at launch**, 2026-12-12 (the recommendation) |
| D4125 | Rank of an engine among model keys (F7) | Just below `task.grade`: a resolved engine beats every project model key, and the ladder's grade still wins on R2. Alternative: at the crafts rung. | **Below grade only**, 2026-12-12 (the recommendation) |
| D4126 | Reporting scope (F8, spec §6) | The run record gains `engine`; `report --by engine`; per-craft cost from the stages; an engine column and filter in `runs ls` and the console. Alternative: also `--by area`. | **Engine dimension**, 2026-12-12 (the recommendation). `--by area` is declined. |
| D4127 | Per-engine budgets (spec open question 3) | Reporting only; the existing caps are the fence. Alternative: a new cap scope. | **Reporting only**, 2026-12-12 (the recommendation) |
| D4128 | Who writes the catalog (F9) | `fugaro engines set NAME [--extends E] --craft C=ID...`, `engines rm NAME`, `engines use NAME [--repo R \| --area GLOB --name N]`, mirroring `rigor set`, plus `engines list`. Alternative: hand-edit the project file. | **engines set + use**, 2026-12-12 (the recommendation) |
| D4129 | A follow-up's engine (F10) | Resolution: a `--pr` follow-up keeps the engine its PR's runs recorded, as it keeps recipe and tier; `--engine` replaces it. | stated, no question (follows from D4121) |
| D4130 | Who resolves, and what the task carries (F11) | Resolution: the task carries only a name (`task.Spec.Engine`). The runner resolves the name against the published policy's catalog, and runs the project's own choice when the task names none. The launcher refuses a name the catalog lacks, so the error comes at launch. The runner refuses an unknown name as a known field with a bad value. A task never carries an engine's model IDs. | stated, no question |
| D4131 | Validation (F12) | Resolution: keys are the five crafts (closed set, strict decode as `config.Crafts`); a name is 1–32 of `[A-Za-z0-9-]`; `extends` names an engine that extends none; every model is a model ID that a routing entry matches (checked where the policy is published, as grades are); `default`, `repos` and `areas` name catalog engines. A refusal names the key and the fix, in one line. | stated, no question |
| D4132 | Display (F13) | Resolution: the PR body status line gains `engine: <name> (<from>)` beside the rigor part; `runs ls` gains an `ENGINE` column; `--json` gains `engine`; the console gains an `engine` live filter and spend dimension. Lower case as today; no "Startup · V8" form. | stated, no question |
| D4133 | Mixed releases (F14) | Resolution: no version gate. An older runner ignores `engine` and runs the project's crafts, which is a model choice and not an enforcement it skips (the "writer never judges a reader's release" rule). The record's missing `engine` shows it. `defaults.engines` is a new policy member that older readers skip, so the policy version does not change. | stated, no question |

## Spec items declined or deferred

- §5 auto-escalation, `ladder`, `ceiling`, `auto_escalate`, `--allow-above-ceiling`, "flagged for a human", passing the stop reason to the escalated run: deferred (D4121).
- §6 "which rung finally landed it" and the effectiveness report: deferred with escalation (D4121). Spend by area: declined (D4126).
- §4 step 4 (repository file): dropped (D4122). "If unspecified, the first rung of the ladder": with no ladder, no default means no engine, which is today's behaviour.
- §7 "Startup · V8 (escalated from V6)": becomes the lower-case status line of D4132.
- §8 open questions 1 and 2: deferred with escalation. Question 3: D4127.

## Open tensions and items

- O1. Open PR #5333 (project-config-publishing, D4090–D4109) changes how the whole project config is published. Whichever merges second re-checks that `defaults.engines` reaches the policy node by the new path (task T2).

## UNVERIFIED

- U1. Whether a docs test pins the `craft.ModelRungs` list in a document (for example docs/multi-model.md). T5 runs `go test ./internal/cli/ -run Docs` and updates any such pin.
- U2. Whether the `fugaro settings` registry (`internal/settings`) has a test that every project-layer key is registered. If so, T2 registers `layer.defaults.engines.*` and `layer.defaults.engine.*`. T2's run settles it.
- U3. Whether `website/content/cli-reference.md` is generated from the CLI or hand-written. T11 settles it by reading its generator, if there is one.
