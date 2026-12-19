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

## Tasks

### J1: the judge's model through stageModel (runner)

- Change: `applyCrafts` records the merge-judge craft's effective model (`craft.ModelFor(crafts, "merge_judge")`, which already carries the engine's). `applyGrade` with a grade clears it. `stageModel(stageMergeJudge)` answers it when set, else the coder slot. Export `CraftJudgeModel(crafts map[string]craft.Effective, rcp *recipe.Recipe) string`, which answers "" when `!recipe.UsesMergeJudge(rcp)`, for J3. Update the `config.CraftMergeJudge` comment in `internal/config/craft.go` only if J2 has not.
- Files: `internal/runner/routing.go`, `internal/runner/craftmodel.go`, `internal/runner/runner.go` (the run field), `internal/runner/judgemodel_test.go` (new).
- Acceptance: the judge stage's model is grade > engine > merge-judge craft > coder slot; every reader of `stageModel` sees it.
- Verification: `go test -race ./internal/runner/ -run 'TestJudge|TestGradeBeatsJudgeCraft|TestRoutingGradeAppliesToCoderAndJudge|TestPool' -count=1`.
- Tier: small.

### J2: drop the engine rule (config)

- Change: delete `mergeJudgeProblem` and `engineCoderAndJudge` from `internal/config/engines_validate.go`, and their bullet in its doc comment. Rewrite the `CraftMergeJudge` comment in `internal/config/craft.go` to say the judge inherits the coder's model and access when it sets none.
- Files: `internal/config/engines_validate.go`, `internal/config/craft.go`, `internal/config/engines_validate_test.go`.
- Acceptance: `fugaro engines set v4 --craft coder=vendor/model-a --craft merge-judge=vendor/model-b ...` validates; the test that pinned the refusal now pins acceptance.
- Verification: `go test ./internal/config/ ./internal/localcfg/ -run 'Engine' -count=1`; `go test ./internal/cli/ -run 'TestEngines' -count=1`.
- Tier: trivial.

### J3: the launch judges the judge model (cli)

- Change: `launchCraftWrites` marks `config.CraftMergeJudge` written when `runner.CraftJudgeModel(cr.eff, in.Recipe)` answers a model, so `launchCraftsRead` puts it through the D1665 checks.
- Files: `internal/cli/recipes_skew.go`, `internal/cli/launch_judge_model_test.go` (new, labelled).
- Acceptance: a merge-judge launch whose judge model has no route or price row is refused naming the craft; a launch of any other recipe is unchanged.
- Verification: `go test ./internal/cli/ -run 'TestLaunchJudgesTheJudgeModel|TestLaunchTakesTheCraftsTheRunsBootstrapResolves' -count=1`.
- Depends on: J1 (the exported function).
- Tier: small.

### J4: docs

- Change: in `docs/engines/reconciliation.md`, add one line under D4131: "The merge-judge clause is withdrawn by D4561 ([docs/merge-judge-slot](../merge-judge-slot/reconciliation.md))." In `docs/multi-model.md` near line 340, say a merge judge that names a model runs it. In the PR body, a `### For operators` text for the next release: run `fugaro update`; a launch between the layer publish and the image rebuild may fail at bootstrap and is relaunched (D4562).
- Files: `docs/engines/reconciliation.md`, `docs/multi-model.md`.
- Acceptance: no doc claims the judge must run the coder's model.
- Verification: `go test ./internal/cli/ -run Docs -count=1`; `git grep -n "coder's slot" -- docs` finds no live claim.
- Tier: trivial.

## Levels and critical path

- Level 0: J1, J2, J4 (no file shared).
- Level 1: J3.
- Critical path: J1 → J3.

## Contract-first pass

`planning.decoupling` is on. The one edge, J3 → J1, needs only `CraftJudgeModel`'s signature, so it could be broken by a contract task. It is kept: J1 is small, and a contract task plus an integration task would cost more than the one level it saves.

## Shared files

| File | Writers |
| --- | --- |
| `internal/config/craft.go` | J2 (J1 only if J2 has not landed) |

## Considered and declined

- F9 (`escalation.merge_judge` has no reader; stale `mergeJudgeSince` comments): a follow-up issue, not this plan.

## Graph read

`fugaro plan graph` reads the graph with no refusal: 2 levels, critical path J1 → J3, bottleneck J1. No edge is broken. The read prints no estimate line for this plan; nothing is reserved either way.
