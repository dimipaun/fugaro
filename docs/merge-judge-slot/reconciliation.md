# Merge judge gets its own slot: reconciliation

Checked against `main` at `56d5fad125` on 2026-12-19. Where this disagrees with [spec.md](spec.md), this wins.

## Assumptions

- "Any craft can take any model" means the model half only. The judge's access is already its own craft (F2).
- "Its own slot" is a result, not a mechanism. The owner chose the narrowest mechanism (D4560).
- The judge is the escalation ladder's rung-3 advisory judge (`internal/recipe/catalog/merge-judge.yaml`, `mode: evaluate`). It is not a picker between parallel attempts.

## Findings

- **F1 (Constraint).** The judge's model is the coder slot's. `config.StageRole` (`internal/config/config.go`) has no `merge_judge` case, so `runner.stageModel` (`internal/runner/routing.go`) answers `Agent.ModelFor(RoleCoder)` for it. → D4560.
- **F2 (Already exists).** The judge's access is already its own: `stageCraft` maps `stageMergeJudge` to `config.CraftMergeJudge` (`internal/runner/routing.go`, mirrored in `internal/craft/model.go`). So does the pool walk (`poolStages` adds the judge when `recipe.UsesMergeJudge`). Only the model is tied. → D4560.
- **F3 (Gap).** Most readers of a stage's model go through `r.stageModel`: pricing (`cost.go`), the agent's pins (`agentenv.go`), the pool member check (`poolchoice.go`) and the verdict record (`mergejudge.go`). A judge model answered there reaches them. Nothing needs a role. → D4560.
- **F10 (Gap, review round 1).** Three readers do not include the judge stage. `gatewayRoutes` (`internal/runner/providers.go`) lists the coder, reviewer, background, review levels and diagnose models, so a judge model on a provider no other pin uses gets no route and goes direct to Anthropic. `modelAgents` (`internal/runner/gateway.go`) holds only `levelAgents` and `diagnoseAgents`, so the allow-list (`CheckAllowed`), the provider data policy (`checkProviderModels`) and the pin warnings never judge the judge model. `applyRouting` rewrites only `pinSlots` (`internal/runner/routing.go`), so `routing.claude` would not move it. The precedents are the vision model for the pin slot (`visionSlot`) and the diagnose model for the route and the checks (`diagnoseAgents`). → D4560.
- **F4 (Wrong, silent).** The project layer's `agent.crafts.merge-judge.model` (a project-only key, `config/scope.go`) is accepted (`config/scope.go`, `config/lifted.go`) and then ignored. `WriteCraftRoles` writes only the coder and senior-review crafts (`internal/runner/craftmodel.go`), so the judge runs the coder's model with no error. → D4564.
- **F5 (Constraint).** Only engines refuse the setting, and the schema says so (`schemas/project-layer.schema.json`, the engine `crafts` description): `mergeJudgeProblem` in `config.ValidateEngines` (`internal/config/engines_validate.go`, D4131). It is called by `validateLayer` (`internal/config/layer.go`) and by `localcfg` (`internal/localcfg/localcfg.go`). → D4561.
- **F6 (Skew).** The runner parses the project layer it carries with `config.ParseProjectLayer` (`internal/runner/runner.go`), which runs `ValidateEngines`. A job image one release behind refuses the whole layer when an engine's judge differs from its coder: the run fails at bootstrap naming the invalid layer. A run already in flight carries its own copy and is untouched. → D4562.
- **F7 (Constraint).** The ladder's grade writes the coder slot, and the judge follows it (`applyGrade`, `TestRoutingGradeAppliesToCoderAndJudge`). The rung-3 launch passes `step.Grade` (`internal/orchestrator/escalate_launch.go`). → D4561.
- **F8 (Gap).** A launch judges only the crafts the run writes (`launchCraftsRead`, `launchCraftWrites` in `internal/cli/recipes_skew.go`). A judge model the run now reads would skip the D1665 launch checks (allow-list, route, price row, pool) unless the launch writes it too. → D4563.
- **F9 (Dead, out of scope).** `localcfg.EscalationMergeJudge` (`escalation.merge_judge`) has no caller outside a test. Several comments name `mergeJudgeSince`, which no longer exists (`config/config.go`, `config/layer.go`, `config/resolve.go`). Considered and declined here; a follow-up.

## Decisions

| # | Question | Answer |
| --- | --- | --- |
| D4560 | Own `Role` (as the spec wrote it) or model only? | **Model only** (owner, 2026-12-19). `stageModel(stageMergeJudge)` answers the merge-judge craft's effective model, else the coder slot. `StageRole` is unchanged, so the judge keeps the coder's output limit and managed-settings role, and no config key or hash changes. Amended after review round 1 (F10): the judge model is held in a run field with its own pin slot in `pinSlots`, a `gatewayRoutes` entry and a `judgeAgents` entry in `modelAgents`, each only when the recipe uses the judge, as the vision model is. |
| D4561 | Does a task grade beat the merge-judge craft on the judge stage? | **Amended 2026-12-19 (owner, D4579 of [docs/grade-engines](../grade-engines/reconciliation.md)): the judge craft wins.** Grades are being retired, judge runs never carry one (F7), and a grade moves only the coder slot, which the judge reads when it names no model of its own. First answered "grade wins". `mergeJudgeProblem` is deleted, so an engine's `merge-judge` may name any model; D4131's merge-judge clause is withdrawn by this line alone. |
| D4562 | Old job images refuse a layer whose engine judge differs from its coder. Reorder `fugaro update`, or accept the window? | **Accept the window** (owner, 2026-12-19; not the recommendation). No code. The release notes say a launch between the layer publish and the image rebuild may fail at bootstrap and is relaunched. |
| D4563 | Resolution: the launch writes the judge model as the run does, so D1665's checks judge it when the recipe uses the judge. | Stated, no question. |
| D4564 | Resolution: the project layer's `agent.crafts.merge-judge.model` is now honoured, with no new key. A layer that set it today got the coder's model silently; it now gets what it wrote. | Stated, no question. |
| D4565 | Withdrawn 2026-12-19 with D4561's amendment: the launch takes no grade for the judge. | Withdrawn. |

## Open tensions and items

- The output limit stays per role (D4560): a judge or security-review model whose maximum output is below its role's limit is refused by the gateway. The owner chose a separate issue for a per-craft output limit (2026-12-19).

## UNVERIFIED

- Whether the published policy node's reader (`internal/projectpolicy`) re-runs `ValidateEngines`. No call outside `config` and `localcfg` was found, so it appears not to.
- The order of `fugaro update`'s policy publish and image rebuild steps (moot under D4562).
- Which grade, if any, rung 3 names for a judge launch in a default installation.
