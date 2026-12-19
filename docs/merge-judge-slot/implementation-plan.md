# Merge judge gets its own slot: implementation plan

Builds [spec.md](spec.md) as amended by [reconciliation.md](reconciliation.md) (D4560–D4564). **Nothing is implemented. No task is approved**: each one needs the owner's explicit go.

## Conventions

- `CLAUDE.md`, `.claude/rules/tests.md`. `internal/cli` is opted in to test labels, so J3's new test file carries `//fugaro:labels`.
- Always: targeted tests (`go test <pkg> -run '<names>' -count=1`), `go build ./... && gofmt -l . && go vet ./...`, `go test ./internal/cli/ -run Docs` when a doc or pinned string changes. Hermetic tests, placeholder model IDs (`vendor/model-a`).
- Never: a new config key, role or schema field (D4560); a version gate on the image release (D4562).
- Messages: one line, under about 140 characters.

## Global constraints

| Constraint | Pinned by |
| --- | --- |
| A project that sets no judge model runs the judge on the coder's model, as today | J1 `TestJudgeWithoutCraftRunsTheCoderModel` |
| A grade still beats the judge craft (D4561) | J1 `TestGradeBeatsJudgeCraft`, existing `TestRoutingGradeAppliesToCoderAndJudge` |
| The judge's model passes the D1665 launch checks when the recipe uses it | J3 `TestLaunchJudgesTheJudgeModel` |
| The judge's model passes the bootstrap model checks, gets a route and is routed | J1 `TestJudgeModelOffTheAllowListRefuses`, `TestJudgeModelGetsARoute`, `TestJudgeModelIsRouted` |

## Tasks

### J1: the judge's model, end to end in the runner

- Change: `applyCrafts` records the merge-judge craft's effective model in a run field (`craft.ModelFor(crafts, "merge_judge")`, which already carries the engine's) when `recipe.UsesMergeJudge`. `applyGrade` with a grade clears it. `stageModel(stageMergeJudge)` answers it when set, else the coder slot. Following the vision model's pin slot and the diagnose model's route and checks (F10): a judge pin slot in `pinSlots`, so `routing.claude` moves it; a `gatewayRoutes` entry, so its provider gets a route; a `judgeAgents` entry in `modelAgents` (as `diagnoseAgents`), so the allow-list, the pin checks and the provider data and gateway policies judge it (`checkModels`; `config.PinWarnings` and `catalogStale` read only the agent, a gap the level and diagnose models share, left to a follow-up). Export `CraftJudgeModel(crafts map[string]craft.Effective, rcp *recipe.Recipe, grade string) string` for J3: "" when the recipe has no judge or a grade is named (D4565). The new pin slot raises `pinSlots`' count by one: update the count and its failure message in `routing_levels_test.go`. Fix `applyGrade`'s comment in `routing.go`, which says the coder slot is what the judge stage pins. Fix the comment of `TestJudgeCraftFollowsTheCoder` (`poolchoice_internal_test.go`), which says the judge runs the coder's model. Never touches `internal/config/craft.go` (J2's).
- Files: `internal/runner/routing.go`, `internal/runner/craftmodel.go`, `internal/runner/runner.go` (the run field), `internal/runner/providers.go`, `internal/runner/gateway.go`, `internal/runner/judgemodel_test.go` (new), `internal/runner/routing_levels_test.go`, `internal/runner/poolchoice_internal_test.go`.
- Acceptance: the judge stage's model is grade > engine > merge-judge craft > coder slot; a judge model off the allow-list or not approved for the repository's data refuses the run at bootstrap; a judge model on its own provider gets a route; a routed Claude ID is rewritten.
- Verification: `go test -race ./internal/runner/ -run 'TestJudge|TestGradeBeatsJudgeCraft|TestRoutingGradeAppliesToCoderAndJudge|TestPoolJudgedForTheJudgeStage' -count=1`, with `TestJudgeModelOffTheAllowListRefuses`, `TestJudgeModelGetsARoute` and `TestJudgeModelIsRouted` among the new tests.
- Tier: medium (8 files, three of them a one-line edit).

### J2: drop the engine rule (config)

- Change: delete `mergeJudgeProblem` and `engineCoderAndJudge` from `internal/config/engines_validate.go`, and their bullet in its doc comment. Rewrite the `CraftMergeJudge` comment in `internal/config/craft.go` to say the judge inherits the coder's model and access when it sets none.
Rewrite the engine `crafts` description in `schemas/project-layer.schema.json` without the equality sentence, and the comment in `internal/settings/registry.go` that cites D4131's merge-judge refusal.
- Files: `internal/config/engines_validate.go`, `internal/config/craft.go`, `internal/config/engines_validate_test.go`, `schemas/project-layer.schema.json`, `internal/settings/registry.go`.
- Acceptance: `fugaro engines set v4 --craft coder=vendor/model-a --craft merge-judge=vendor/model-b ...` validates. `TestEnginesMergeJudgeMustMatchCoder` becomes a test that a differing judge passes, and `TestEnginesValidCatalogPasses`'s comment drops "a merge judge that matches the coder".
- Verification: `go test ./internal/config/ ./internal/localcfg/ ./schemas/ -run 'Engine|Schema' -count=1`; `go test ./internal/cli/ -run 'TestEngines' -count=1`.
- Tier: trivial.

### J3: the launch judges the judge model (cli)

- Change: `launchCraftWrites` marks `config.CraftMergeJudge` written when `runner.CraftJudgeModel(cr.eff, in.Recipe, spec.ModelGrade)` answers a model (`launchCraftWrites` gains a grade parameter, passed `string(spec.ModelGrade)` at its call; D4565), so `launchCraftsRead` puts it through the D1665 checks.
- Files: `internal/cli/recipes_skew.go`, `internal/cli/launch_judge_model_test.go` (new, labelled).
- Acceptance: a merge-judge launch whose judge model has no route or price row is refused naming the craft; one that names a grade is not judged on the craft's model; a launch of any other recipe is unchanged.
- Verification: `go test ./internal/cli/ -run 'TestLaunchJudgesTheJudgeModel|TestLaunchTakesTheCraftsTheRunsBootstrapResolves' -count=1`.
- Depends on: J1 (the exported function).
- Tier: small.

### J4: docs

- Change: in `docs/engines/reconciliation.md`, add one line under D4131 and under U4: "The merge-judge clause is withdrawn by D4561 ([docs/merge-judge-slot](../merge-judge-slot/reconciliation.md))." `docs/engines/implementation-plan.md` is history and stays. In `docs/multi-model.md` (the crafts paragraph, around line 340), replace "runs the coder's role slot" with: a merge judge that names a model runs it, on the coder's output limit. In the PR body, a `### For operators` text for the next release: run `fugaro update`; a launch between the layer publish and the image rebuild may fail at bootstrap and is relaunched (D4562).
- Files: `docs/engines/reconciliation.md`, `docs/multi-model.md`.
- Acceptance: no doc claims the judge must run the coder's model.
- Verification: `go test ./internal/cli/ -run 'Docs|Backlog' -count=1`; `git grep -n -E "coder's (role )?slot" -- docs/multi-model.md docs/engines/reconciliation.md schemas` finds only the withdrawn lines.
- Tier: trivial.

## Levels and critical path

- Level 0: J1, J2, J4 (no file shared).
- Level 1: J3.
- Critical path: J1 → J3.

## Contract-first pass

`planning.decoupling` is on. The one edge, J3 → J1, needs only `CraftJudgeModel`'s signature, so it could be broken by a contract task. It is kept: J1 is small, and a contract task plus an integration task would cost more than the one level it saves.

## Shared files

None: no file has two writers.

## Considered and declined

- Follow-ups, filed as one issue: `config.PinWarnings` and `catalogStale` skip every non-agent model (levels, diagnose, judge); the launch judges the coder craft's model even when a grade replaces it; the live budget row (`budget_session.go`) names the coder model on a judge run; the Claude gates (`claude_gate.go`, `run_attach.go`) read only the pins and levels.

- F9 (`escalation.merge_judge` has no reader; stale `mergeJudgeSince` comments): a follow-up issue, not this plan.

## Graph read

Reviewed in three rounds by fresh reviewers: round 1 found the judge model missing from the routes, the model checks and the routing pins (F10); round 2 found a test count, the pin-warnings claim and the launch's grade (D4565); round 3 found wording only.

`fugaro plan graph` reads the graph with no refusal: 2 levels, critical path J1 → J3, bottleneck J1. No edge is broken. The read prints no estimate line for this plan; nothing is reserved either way.
