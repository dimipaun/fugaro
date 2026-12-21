# Effort per craft: reconciliation

Checked against `main` at f86d46d3d9, 2026-12-20. Decisions D4630–D4642. Where this document and [spec.md](spec.md) disagree, this one wins.

## Assumptions

- A1. "Effort" is Claude Code's reasoning effort, the closed set `config.Efforts` (low, medium, high, xhigh, max), delivered as `CLAUDE_CODE_EFFORT_LEVEL` by `agent.EffortVars`. No new mechanism.
- A2. The review craft ↔ level map is the one `craft.stageCraft` already holds: `review_first` → review (l1), `review` and `triage` → senior-review (l2), `adversarial` → security-review (l3), `plan`/`implement`/`fix` → coder, `merge_judge` → merge-judge.
- A3. Only effort leaves the levels. `agent.levels.lN.model`, `none` and `focus`, and the task's `review_levels` model, `none` and `focus`, stay as they are.
- A4. The release ships whole: every task lands before the cut, so no release has a runner reading level effort beside an update that moved it to crafts.

## What the repository already has

| Spec concept | Already in the repository |
| --- | --- |
| A craft's settings | `config.Craft` (`internal/config/craft.go`): `model`, `access` only |
| Per-field inheritance | `config.CraftParent` and `craft.Resolve` (`internal/craft/resolve.go`): review and merge-judge follow the coder, security-review follows senior-review; each half resolves on its own, narrowest layer first |
| Effort today | `config.LevelSetting.Effort`, resolved in `config.Levels` (`internal/config/levels.go`), set in `agent.levels.lN.effort` (repo), `defaults.agent.levels.lN.effort` (project layer) and the task's `review_levels` (`fugaro run --review-levels`) |
| Effort into a stage | `(*run).applyStageEffort` runs for every stage (`internal/runner/runner.go`, `checkpoint_stage.go`); only `reviewEffort` answers anything, for review stages |
| Provider refusal | `levels.go` refuses an effort on a provider-served level (D725); `agent.EffortVars` sends none for a provider stage |
| Layer rule | `agent.levels.*.effort` is tighten-only by rank (`config.tightenRule`, `nodeRank` in `internal/config/tighten.go`) |
| Engines | `config.Engine` crafts reuse `config.Craft`; `ValidateEngines` refuses an engine craft with `access` or with no `model` (`internal/config/engines_validate.go`); `fugaro engines set --craft CRAFT=MODEL` (`internal/cli/engines_set.go`) |
| Recorded effort | `runstore.ReviewSummary.Effort` per review round, read by `ee/ab.ReviewerRun` and `ee/report` |
| Project-only keys | `config.LiftedKeys` (`internal/config/lifted.go`): dropped from a branch's file, but on the default branch `liftedRefusals` (`lifted_drop.go`) and the runner's `liftedRefusal` (`internal/runner/rigor.go`) end the run |
| Keys dropped without refusal | `dropIgnoredKeys` (`internal/config/retired.go`): dropped with a note, never refused |
| Strict readers | the policy node's `crafts` (`internal/projectpolicy/policy.go`, `DisallowUnknownFields`), the task's project layer (`config.ParseProjectLayer`, `KnownFields`), `config.LevelSetting.UnmarshalJSON`; `task.Spec.Validate` refuses a version other than 1 |
| Engine `extends` | `lineupOf` (`internal/engine/resolve.go`) merges whole crafts, parent then child |

## Findings

- **F1 (Exists).** The delivery path is done: `applyStageEffort` already runs on every stage and `EffortVars` already drops a provider stage's effort. The change is where `reviewEffort` reads the value (the stage's craft instead of its level) and that it answers non-review stages too. The comment on `EffortVars` saying "Nothing calls it yet" is stale.
- **F2 (Gap).** The spec retires `agent.levels.lN.effort` but is silent on the task's `review_levels.effort`, which `fugaro run --review-levels` writes. → D4631.
- **F3 (Rule).** Level effort is a repository key, tighten-only (`tighten.go`), and `fugaro models use` says a level's effort "still lives" in the repository; a craft's model is lifted (D3237, `LiftedKeys`). The spec does not say which a craft's effort follows. → D4632.
- **F4 (Gap).** `ValidateEngines` refuses an engine craft with no model, so an engine that changes only effort cannot be written. → D4633.
- **F5 (Gap).** `fugaro update` rewrites the local and published project layer, never a repository's committed `fugaro.yaml`. → D4634, D4639.
- **F6 (Gap).** The spec says layer merge treats craft effort "as agent.levels.*.effort is treated today" (tighten-only), which D4632 replaces; precedence against an engine's effort is unstated. → D4635.
- **F7 (Gap).** The spec says validation refuses effort "on a craft whose resolved model is a provider's", but an inherited effort (review following an Opus coder's `high`, while review's own model is a provider's) is not written on that craft. → D4636.
- **F8 (Gap).** The record holds effort for review rounds only; the coder and judge have nowhere to say it. → D4637.
- **F9 (Rule).** Removing `review_levels.effort` from the task removes a field of a wire format other binaries read: CLAUDE.md "A field never changes meaning" bumps the task format's version (`schemas/task.schema.json` `version: const 1`, `task.Spec.Version`). → D4631.
- **F10 (Rule).** one-project-file N1–N3 (approved, in the 0.45.0 gate) rename `schemas/project-layer.schema.json`, `docs/project-layer.md` and `LayerFile` and rewrite `init_layer_stage.go` (found in review round 3). grade-engines (approved, 0/18, being built on a local branch, in 0.45.0) writes `engines_set.go`, `init_policy_migrate.go`, `schemas/project-layer.schema.json` and `internal/runner/*`. This plan starts after grade-engines lands. → plan, "Global constraints".
- **F12 (Wrong, review round 1).** My description of "lifted" to the owner was wrong: a lifted key on the default branch ends every run of that repository until its file is edited, which `update` cannot do. → D4634 amended.
- **F13 (Rule, review round 1).** `task.Spec.Validate` refuses a version other than 1, so a version bump fences every job image older than the release; CLAUDE.md: "a document's version bumps only when a reader must enforce something new". The field is `omitempty`, so not writing it needs no bump. → D4631 amended.
- **F14 (Gap, review round 1).** Older job images read the node's `crafts` and the task's project layer strictly, so the first published craft effort (T7's own migration writes one) makes them refuse the whole node until they are rebuilt. → D4640, D4641.
- **F15 (Gap, review round 1).** `lineupOf` merges whole crafts, so a child engine's `coder: {effort: high}` would lose the parent's coder model. → D4633 (clarified).
- **F16 (Gap, review round 1).** `agent.levels.lN.model` stays (A3), so a level's provider model can run a stage whose craft carries an effort. → D4636 (extended).
- **F17 (Exists, review round 1).** `artifactReviewEffort` (`internal/runner/reviewartifact.go`) is a second reader of the level effort, writing `review.schema.json`'s `reviewer.effort`; `recipes_skew.go`, `models_use.go`, `writers_models_use.go`, `internal/lift/tighten.go`, `internal/config/scope.go` and `schemas/settings.schema.json` also carry it. → T3a, T3b, T4.
- **F18 (Wrong, review round 2).** Round 1's fixes put the effort in the policy node. The node's `crafts` (from the local config's `crafts`, merged by `publishedCrafts` in `internal/cli/project_cmd.go`) is read by the credentials service with `DisallowUnknownFields`. A craft's model, which D4632 likens effort to, lives in the project layer's `defaults.agent.crafts`, published by the layer stage (`internal/cli/init_layer_stage.go`). → D4632 (where), D4641 (amended).
- **F19 (Exists, review round 2).** The eager rebuild of every catalog image the release behind built is already there (D3446, `catalogBaseBehind` in `init_images_catalog.go`), and the layer stage already runs after the catalog stage (`init_stages.go`). What is missing is the case where an image stays old (a failed build, a recreation deferred while runs use the registry, a custom base). → D4640.
- **F20 (Gap, review round 2).** A level block with only an effort turns that level on today (`writesLevel` in `internal/config/levels.go`, `writesAKey` in `resolve.go`), so moving the effort out can switch a level off with no line. → D4642.
- **F21 (Gap, review round 2).** Triage runs the senior-review craft (`craft.stageCraft`) but is not a review stage (`reviewStages`), so it gets no effort today and gets senior-review's after T4. → D4637.
- **F22 (Gap, review round 2).** `LiftedKeys` lists one `.model` entry per craft; the per-craft `.effort` entries and the settings rows the registry's reflection tests require (`TestRegistryCoversEveryConfigField`) must land with the field. → C1.
- **F11 (Exists).** A/B reports key reviewers by model × effort from `ReviewSummary.Effort`; that field keeps its meaning. A coder pair's effort stays out of A/B (out of scope).

## Decisions

| # | Question | Answer |
| --- | --- | --- |
| D4630 | Do review-level efforts in config stay beside craft effort? | Owner, 2026-12-20 (spec): retire `agent.levels.lN.effort` and `defaults.agent.levels.lN.effort`; effort lives only on crafts. |
| D4631 | The task's `review_levels.effort` (F2, F9, F13) | Owner, 2026-12-20: **retire it too** — not the recommendation (keep as a per-run override). **Amended after review round 1** (F13), owner's answer when re-asked: the task stays version 1; `--review-levels` refuses `effort` with a line naming the craft key; no launcher writes it; a reader that meets it (a task queued under the previous release) ignores it. |
| D4632 | Where a craft's effort may be set (F3, F18) | Owner, 2026-12-20: **project only, lifted** — not the recommendation (project and repo, repo tighten-only). Where, clarified after review round 2: the project layer's `defaults.agent.crafts.<craft>.effort` and `defaults.engines.<e>.crafts.<craft>.effort`, as a craft's model; the local config's `crafts` and the policy node never carry it. `agent.crafts.*.effort` joins `LiftedKeys`; a repository's leftover level effort is D4634's; the tighten rule's effort branch goes (`internal/config/tighten.go`, `internal/lift/tighten.go`). Repositories lose the effort knob they have today. |
| D4633 | An engine craft with effort and no model (F4, F15) | Owner, 2026-12-20: allowed; `ValidateEngines` refuses only a craft with neither. Clarified after review round 1: `lineupOf` merges an engine's crafts with its parent's field by field, so the child's effort-only craft keeps the parent's model, and with no parent model the craft keeps the layers' model. |
| D4634 | A repo's `fugaro.yaml` still carrying `agent.levels.*.effort` (F5, F12) | Owner, 2026-12-20, **amended after review round 1**: an ignored key — dropped with one note naming the craft key, never refused, never honoured (the `dropIgnoredKeys` shape). History: first "read as the craft's, warn" (conflicted with D4632), then "lifted" on my wrong description of lifting (F12). `agent.crafts.*.effort` in a repo is lifted like `agent.crafts.*.model`: a key no released version ever allowed there, so no committed file carries it. |
| D4635 | Precedence (F6) | Resolution: effort is a third half of a craft in `craft.Resolve`, answered apart from model and access, inheriting through `CraftParent`; an engine's lineup beats the layers exactly as its model does (D4125): `lineupOf` fills an engine's inherited effort inside the engine, so an engine whose coder is `high` runs review at `high` over a layer's own review effort. |
| D4636 | Provider-served crafts (F7, F16) | Resolution: a write refuses an effort on a craft (or engine craft) whose own model is provider-served, with the D725 sentence; validate warns when a level's own provider model runs a stage whose craft carries an effort; an inherited effort that lands on a provider stage is dropped by `EffortVars`, as today, and recorded as empty. |
| D4637 | Where the record says it (F8, F21) | Resolution: the run record gains `stage_efforts` (stage → effort that reached it, empty omitted); `ReviewSummary.Effort` keeps its meaning. Every stage takes its craft's effort, so triage now runs at senior-review's; the release notes say so. |
| D4638 | The writers | Resolution: `fugaro engines set --effort CRAFT=EFFORT` (repeatable, beside `--craft`); `fugaro models use agent.crafts.<craft>.effort <value>` at `--layer project`; `fugaro craft ls` shows each craft's effort and where it came from, and `schemas/craft-ls.schema.json` gains the field. |
| D4639 | Migration in `update` (F5) | Resolution: update's layer stage (`init_layer_stage.go`) moves `defaults.agent.levels.lN.effort` from the local layer file and the published layer into `defaults.agent.crafts.<craft>.effort` (l1 → review, l2 → senior-review, l3 → security-review) in place, one line each; a craft that already has an effort keeps it and the line says the level's was dropped. Idempotent; nothing a run in flight holds changes. |
| D4640 | Older job images and the first published effort (F14, F19) | Owner, 2026-12-20: `update` rebuilds a job image that predates the release, eagerly and in the same update, before the first craft effort is published; no operator step. As built (review round 2): the catalog stage's existing rebuild (D3446) runs before the layer stage; when an image is still old after it (a failed build, a deferred recreation, a custom base), the layer stage publishes the layer without its craft efforts and prints one line naming why, and a later update publishes them. |
| D4641 | The policy node (F14, F18) | Resolution, **amended after review round 2**: effort never reaches the node, so the credentials service and its fail-closed decode are untouched; `publishedCrafts` does not copy it, and the local config's `crafts` refuses it naming the layer key. (Round 1's lenient node reader is withdrawn: that reader fails closed on purpose.) |
| D4642 | A level an effort-only block turned on (F20) | Owner, 2026-12-20: **the level follows the rigor mode** from now on — not the recommendation (keep it on). `writesLevel` stops counting effort; `update`'s migration prints one line naming each such level and how to turn it back on; a repository's ignored note says the same. |

Check **1460** (owner): on a sandbox at the release, `fugaro engines set v8h --craft coder=claude-opus-5-5 --effort coder=high`, run one task on it, and `fugaro runs show <id> --json` shows `stage_efforts.implement: high`.

## Open tensions and items

None open. D4631 and D4634 were re-asked after review round 1 and answered.

- For the owner to know (pre-existing, not changed): whoever can write the runs bucket can publish a project layer (`internal/config/layer.go`), and a launcher may embed its own `project_layer` in a task, recorded by digest but not compared to the published copy. Either can now raise or lower every repository's effort, the merge judge's included, and neither `layerWideningRules` nor `layerLevelOff` judges effort; the gateway's budget cap is the only bound.

## UNVERIFIED

- U1 and U2 were settled in review round 1 (F13, F17).
- U4. Whether the catalog stage's rebuild re-points the Cloud Run jobs at the new image before the layer stage runs (a tag or a digest pin). If the jobs pin a digest, an image rebuilt in that update would not yet be what a launch runs. T7's agent reads it first and pins it in `TestUpdateHoldsEffortWhileAnImageIsOld`.
- U3. Withdrawn after review round 2: effort never reaches the node (D4641). A run in flight read its project layer at launch, from its own task.
