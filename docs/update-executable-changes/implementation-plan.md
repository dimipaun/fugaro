# Implementation plan: the layer stage's executable-changes refusal

Builds `spec.md` as amended by `reconciliation.md`.

**Status: nothing is implemented, and no task is approved.** The task needs the owner's explicit go. Answers that shaped the plan:
- D4360: the stage's refusal names `fugaro config publish --executable-changes` (T1).
- D4361, D4362 are resolutions: the stage's lines reach the log; the refusal still stops the update.
- D4363: the non-default runs bucket gap (F8) goes to #5783, not this plan.
- D4364: the layer stage's missing access gate (F9) goes to #5784, not this plan.

## Conventions

- `CLAUDE.md` and `.claude/rules/tests.md`. `internal/cli` is opted in to test labels: tests go in the existing `init_layer_stage_test.go` and `config_publish_test.go`, which carry their `//fugaro:labels`.
- A test name the plan gives that is not in the code today is a new test. Hermetic tests only (`internal/gcpfake`, `internal/testutil`, `t.TempDir()`); no secret-shaped literal.
- **Always:** run the named tests, plus `go build ./... && gofmt -l . && go vet ./...`. **Ask first:** a new flag on any command (D4360 says none). **Never:** a `.github/workflows` edit, a live cloud action by an agent, a change to which keys the gate counts, or to the sentence `config publish`, `config rollback`, `workflow` or `settings` print.
- Rigor is `pro` (`rigor.default` unset). The decoupling pass is on (`planning.decoupling: true`).

## Global constraints and review focus

- The gate is unchanged (A3): an executable change is still refused without the owner's flag, and the object is not written (`TestUpdateLayerStageRefusesExecutableChangesWithoutTheFlag` keeps that half).
- `config publish` keeps its own sentence, "run again with --executable-changes" (F1): T1 tightens `TestPublishRefusesExecutableChangeWithoutFlag` to pin it, since the existing tests check only for `--executable-changes`.
- The refusal stays under 140 characters (F3).

## Tasks

### T1: the layer stage names config publish, and its lines reach the log
- Acceptance: when the layer stage (`fugaro update`, `setup`, `apply`, or a `settings` write's after-steps; A1) meets an executable change, its error is `nothing was published: commands or image steps change (shown above); review them, then run fugaro config publish --executable-changes`, with the program name from `selfCommand()` (F3). `config publish` and `config rollback` still say "run again with --executable-changes". Everything `publish` prints (the diff, the `EXECUTABLE CHANGES` banner and its keys, the published and fan-out lines) is in the update's log as well as on the terminal (F4). After `fugaro config publish --executable-changes` publishes the same file, the next `fugaro update`'s layer stage has nothing to do (F2). `docs/project-layer.md`, in the `--executable-changes` paragraph, says in one sentence that `fugaro update`, `fugaro apply` and a `settings` write's after-steps take no such flag and their refusal names `fugaro config publish --executable-changes`, and section 8's "only gates `fugaro config publish`" is corrected to say the update stage refuses too (F7).
- Files: `internal/cli/config_publish.go`, `internal/cli/config_publish_test.go`, `internal/cli/init_layer_stage.go`, `internal/cli/init_layer_stage_test.go`, `docs/project-layer.md`.
- How: the refusal sentence becomes the caller's. `publishLayer` keeps its signature and its sentence, and returns its executable refusal wrapping a sentinel error; the stage matches it with `errors.Is` and returns its own sentence (F3) as a `userErr`, so the exit code stays `ExitUserError` and no other call site changes. Not a new parameter (Go has no default, so every call site and test would change) and not a field of `layerRecord` (it says where the generation is recorded). In `layerStage.publish`, `w := loggedOut(s.e.r.w, s.e.r.repLog)`, passed to `publishLayer` and used for the stage's own lines. Update the stage file's header comment to say what the refusal names.
- Interfaces: produces no flag, no wire field and no exported name.
- Tests: tighten `TestUpdateLayerStageRefusesExecutableChangesWithoutTheFlag` to assert the whole remedy (`config publish --executable-changes`) and that the error does not say "run again with" (F6); `TestUpdateLayerStageLogsTheExecutableChangesBanner` (the log, read with `newestLog(t, "update")` as this file's tests already do, holds `=== EXECUTABLE CHANGES` and the changed key); `TestUpdateLayerStageHasNothingToDoAfterConfigPublishTakesTheChange` (refused update, then `config publish --executable-changes` in the same rig, which has the default runs bucket and `fakeTerminal`, then `update`: the object is the edit and the layer row reads done, as `TestUpdateLayerStageIsANoOpWhenNothingChanged` asserts. The rig's file:// bucket keeps no generations, so the test asserts the row and the object, not a generation. If `config publish` cannot run in that rig, publish with `publishLayer(..., true, nil, layerRecord{path: policyConfigPath(lc), lc: lc, file: file}, nil)`); tighten `TestPublishRefusesExecutableChangeWithoutFlag` to assert "run again with --executable-changes"; plus the existing `TestConfigPublish*`, `TestPublish*`, `TestRollbackOfTheLayerRefusesAnAgentAndNeedsTheExecutableFlag` and the tests that run the stage's publish (`TestUpdatePublishes*`, `TestSetupWritesTheRigor*`, `TestTheLayerStage*`, `TestSettingsSetLayer*`, `TestSettingsUnsetLayer*`, `TestManagedOwnerTerminalLayer*`).
- Command: `go test ./internal/cli/ -run 'TestUpdateLayerStage|TestManagedOwnerTerminalLayer|TestUpdatePublishes|TestSetupWritesTheRigor|TestTheLayerStage|TestSettingsSetLayer|TestSettingsUnsetLayer|TestConfigPublish|TestPublish|TestRollback|TestExecutable|Docs' -count=1`
- Red step: the tightened `TestUpdateLayerStageRefusesExecutableChangesWithoutTheFlag` fails on `main`: the error says "run again with --executable-changes".
- Depends on: nothing.
- Commit: `fix(update): the layer stage's refusal names config publish --executable-changes (#5779)`
- Reviewer tier: standard. `config_publish.go` holds a write guard, so the review checks the gate still refuses (one mutation: drop the `!executable` check and see the refusal test fail).

## Parallel execution

One task, one level, no edges: nothing for the decoupling pass to break. `fugaro plan graph` reads the graph with no refusal; the critical path is T1.

### Shared files

| File | Writer |
| --- | --- |
| `internal/cli/config_publish.go`, `config_publish_test.go`, `init_layer_stage.go`, `init_layer_stage_test.go`, `docs/project-layer.md` | T1 |

## Checks the plan takes

None. Numbers reserved: D4360–D4369 (D4360–D4364 used), Checks 1330–1339 (none used).

## After-deploy steps

None. `brew upgrade` carries the fix; the layer stage runs on the owner's machine.

## Considered and declined

- `fugaro update --executable-changes` (D4360).
- Letting the update go on past the refused publish (D4362): `checkout` needs `layer`, and a declined confirmation already stops the same way.
- Routing every stage's output into the log: the issue names this stage, and other steps already pick `loggedOut` one by one.
- Closing F8 here (D4363): #5783.
- Passing a `settings set/unset --executable-changes` through to the chained layer step: the owner's flag would then reach the publish, but that is a new behaviour beyond #5779; after T1 the chain names `config publish`, which works.
- Closing F9 here (D4364): #5784.
