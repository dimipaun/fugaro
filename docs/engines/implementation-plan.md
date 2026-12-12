# Engines: implementation plan

This plan builds [spec.md](spec.md) as amended by [reconciliation.md](reconciliation.md). **Nothing is implemented. No task is approved**: each one needs the owner's explicit go before it is launched. The answers that shaped it are D4120–D4128. The resolutions are D4129–D4133. Escalation is out of scope (D4121).

## Conventions

- `CLAUDE.md` and the rules that load: `.claude/rules/tests.md` (every new `_test.go`; test labels where the package opts in), `.claude/rules/console.md` (T9, T10).
- Always: targeted tests before each commit (`go test <pkg> -run '<names>' -count=1`); `go build ./... && gofmt -l . && go vet ./...`; `go test ./internal/cli/ -run Docs` when a task touches a doc or a pinned string; hermetic tests (`t.TempDir()`, `internal/gcpfake`); no secret-shaped literal; placeholder model IDs only (`vendor/model-a`).
- Ask first: a new dependency, a policy version bump (D4133 says none is needed), any change to `.github/workflows/`.
- Never: a model ID in a task file (D4130); an engine key in a repository's `fugaro.yaml` (D4122); a prompt or confirmation in `fugaro engines` (the no-prompt policy); a credential in an engine (credentials follow the model through the routing table).
- Messages: one line, under about 140 characters, with what happened and the fix.
- A field never changes meaning: `engine` is new everywhere it appears; no existing field is reused.

## Global constraints and review focus

| Constraint | Pinned by |
| --- | --- |
| A project with no engines runs and displays exactly as today | T5 `TestNoCatalogLeavesTheRungsAsToday`, T8 `TestStatusLineWithoutEngineIsUnchanged` |
| A task never carries an engine's model IDs; the runner resolves the name from the published policy | B2 (schema), T5 `TestRunnerResolvesTheNameFromThePolicy` |
| An unknown name fails at launch, and again in the runner if it gets that far | T4 `TestRunEngineUnknownIsRefusedNamingTheList`, T5 `TestUnknownEngineRefusesTheRun` |
| The ladder's grade still beats an engine (D4125) | T5 `TestGradeBeatsEngine` |
| An older reader skips `engines`, `engine` and `Spec.Engine` without refusing | B1, B2 decode tests |

## Slices

1. **Catalog** (B1, C1, T1, T2, T6, T7): engines can be defined, validated, published and listed. Inert: no run reads them yet.
2. **Runs** (B2, T3, T4, T5, I1): a run resolves and runs its engine and records it.
3. **Visibility** (T8, T9, T10): the PR body, `runs ls`, `report --by engine` and the console show it.
4. **Words** (T11, T12): the old meaning of "engine" is reworded, and the user docs land.

## Tasks

### B1: the catalog types
- Acceptance: `config.Engine`, `config.Engines`, `config.LayerEngine` and `config.EngineArea` decode from `defaults.engines` and `defaults.engine` in the project layer, the local config and the policy node; `engine.Config`, `engine.Request`, `engine.Resolved` and the sources `default|project|area|repo|request|carried` exist; a document without these keys decodes unchanged, and an older reader of the policy node skips them.
- Files: `internal/config/engines.go` (new; `EngineArea` reuses `rigor.Member`), `internal/engine/engine.go` (new: types only), `internal/config/layer.go` (`LayerDefaults.Engines`, `LayerDefaults.Engine`), `internal/localcfg/localcfg.go` (the same two fields), `internal/projectpolicy/policy.go` (`Policy.Engines`, `Policy.Engine`), `internal/config/engines_test.go` (new: decode only).
- Interfaces: produces the types every catalog and run task codes against.
- Tests: `TestEnginesDecodeFromTheLayer`, `TestEnginesAbsentDecodesAsBefore`, `TestPolicyNodeWithoutEnginesReads`.
- Command: `go test ./internal/config/ ./internal/localcfg/ ./internal/projectpolicy/ -run 'Engines|PolicyNodeWithoutEngines' -count=1`
- Red step: `TestEnginesDecodeFromTheLayer` fails because `defaults.engines` is an unknown key under the strict layer decoder.
- Depends on: none.
- Commit: `feat(engines): the catalog types (B1)`
- Reviewer tier: opus, with an independent `fugaro review --pr N` before the tasks that build on it launch (policy node wire format).

### B2: the run wire fields
- Acceptance: `task.Spec.Engine` (json `engine`, a name), `runstore.EngineRecord{Name, From, Area}` and `runstore.Record.Engine` (json `engine`) exist; `schemas/task.schema.json`, `schemas/result.schema.json` and `schemas/run-summary.schema.json` (and `schemas/runs-stream.schema.json` where it does not reference the summary) carry `engine`; the task schema allows a name only (`^[A-Za-z0-9-]{1,32}$`) and no models; `docs/engines/wire.md` says what each reader may rely on.
- Files: `internal/task/task.go`, `internal/runstore/engine.go` (new), `internal/runstore/runstore.go`, `schemas/task.schema.json`, `schemas/result.schema.json`, `schemas/run-summary.schema.json`, `schemas/runs-stream.schema.json`, `docs/engines/wire.md` (new).
- Interfaces: produces the fields T4 writes, T5 reads and writes, and T8, T9 and T10 read. Because the field is all T8, T9 and T10 need, they wait on this and not on T5.
- Tests: `TestTaskEngineRoundTrips`, `TestTaskEngineRefusesAModelShape`, `TestRecordEngineRoundTrips`, the existing schema tests.
- Command: `go test ./internal/task/ ./internal/runstore/ ./schemas/... -run 'Engine|Schema' -count=1`
- Red step: `TestTaskEngineRoundTrips` fails because `Spec` has no `Engine`.
- Depends on: none.
- Commit: `feat(engines): the run wire fields (B2)`
- Reviewer tier: opus, with an independent `fugaro review --pr N` (task and run record are wire formats).

### C1: the validation and resolver contract
- Acceptance: `config.ValidateEngines(l LayerEngines...) []Problem` and `engine.Resolve(Config, Request) Resolved` exist as stubs that return nil and the zero `Resolved`; `docs/engines/contract.md` gives both signatures and what a caller may rely on (validation names each problem's key; `Resolve` with no catalog returns the zero value, and `From` names the rank).
- Files: `internal/config/engines_stub.go` (new, stub), `internal/engine/stub.go` (new, stub), `docs/engines/contract.md` (new).
- Interfaces: produces the two exported names T5, T6 and T7 call. T1 and T3 write the unexported `validateEngines` and `resolve`, and I1 swaps them in.
- Tests: `go build ./... && go vet ./internal/config/ ./internal/engine/`.
- Command: as above.
- Red step: none (stubs only).
- Depends on: B1 (the stubs' signatures use its types).
- Commit: `feat(engines): the validation and resolver contract (C1)`
- Reviewer tier: standard; launched at the strictest rigor of its consumers (T5).

### T1: catalog validation
- Acceptance: `validateEngines` refuses, one problem each, naming the key and the fix: a craft outside `config.CraftNames`; a name outside `[A-Za-z0-9-]{1,32}`; `extends` naming no engine; `extends` naming an engine that itself extends (a chain); an empty model; a model that is not a model ID (the shape `agent.crafts.*.model` already checks); `default`, a `repos` value or an area `engine` naming no catalog engine. A valid catalog yields no problem.
- Files: `internal/config/engines_validate.go` (new), `internal/config/engines_validate_test.go` (new).
- Interfaces: consumes B1's types; produces `validateEngines`.
- Tests: `TestEnginesUnknownCraftRefused`, `TestEnginesExtendsChainRefused`, `TestEnginesExtendsUnknownRefused`, `TestEnginesDefaultMustBeInCatalog`, `TestEnginesBadNameRefused`, `TestEnginesValidCatalogPasses`.
- Command: `go test ./internal/config/ -run 'Engines' -count=1`
- Red step: `TestEnginesExtendsChainRefused` fails against an empty `validateEngines`.
- Depends on: B1 (types).
- Commit: `feat(engines): validate the catalog (T1)`
- Reviewer tier: standard.

### T2: publishing the catalog
- Acceptance: the project-layer publish carries `defaults.engines` and `defaults.engine` into the policy node, just as `publishedModelGrades` carries grades; a model that no routing entry matches is refused at publish with one line naming the engine, the craft and `fugaro routing`; registers `layer.defaults.engines.*` and `layer.defaults.engine.*` with `fugaro settings` if the registry requires it (U2).
- Files: `internal/projectpolicy/engines.go` (new, on the shape of `modelgrades.go`), `internal/projectpolicy/engines_test.go` (new), `internal/cli/project_cmd.go`, `internal/cli/project_engines_test.go` (new), `internal/settings/meta_layer.go` (only if U2 holds).
- Interfaces: consumes B1's fields; produces the published node that T5 reads.
- Tests: `TestPublishCarriesEngines`, `TestPublishRefusesUnroutedEngineModel`, `TestPublishWithoutEnginesUnchanged`.
- Command: `go test ./internal/projectpolicy/ ./internal/cli/ -run 'Engines|PublishWithoutEngines' -count=1`
- Red step: `TestPublishCarriesEngines` fails because the node has no engines after publish.
- Depends on: B1 (types).
- Commit: `feat(engines): publish the catalog with the project layer (T2)`
- Reviewer tier: opus (policy publish path). O1: if #5333 merged first, follow its publish path.

### T3: the resolver
- Acceptance: `resolve` returns the engine for a repository and its declared paths in rigor's order (D4124): no catalog gives no engine; then `default` < an area matching only by `match` < `repos.<owner/name>` < an area whose `members` name the repository < the request. A carried name (a `--pr` follow-up, D4129) ranks as a request. Within one rank the first area in file order wins. `extends` is applied once (the child's crafts over the parent's, model by model), and `config.Crafts.Inherited` fills the rest. `Resolved.From` names the rank, and `Resolved.Area` the area.
- Files: `internal/engine/resolve.go` (new), `internal/engine/resolve_test.go` (new).
- Interfaces: consumes B1; produces `resolve`, which T5 and T6 reach through `engine.Resolve` after I1.
- Tests: `TestResolveNoCatalogIsNoEngine`, `TestResolveMemberAreaBeatsRepoEntry`, `TestResolveRepoEntryBeatsMatchArea`, `TestResolveRequestBeatsAll`, `TestResolveExtendsOneLevel`, `TestResolveFromNamesTheRank`.
- Command: `go test ./internal/engine/ -run 'Resolve' -count=1`
- Red step: `TestResolveMemberAreaBeatsRepoEntry` fails against an empty `resolve`.
- Depends on: B1 (types).
- Commit: `feat(engines): resolve a run's engine in rigor's order (T3)`
- Reviewer tier: standard.

### T4: `fugaro run --engine` and the follow-up carry
- Acceptance: `fugaro run --engine NAME` writes `Spec.Engine`; a name the project's catalog lacks is refused before anything is written, in one line listing the catalog's names; `--pr` with no `--engine` carries the engine the PR's latest run recorded (D4129), and with `--engine` it uses the new one; a launch from an agent's session may pass it; the `working` skill names the flag.
- Files: `internal/cli/run.go`, `internal/cli/followup.go`, `internal/cli/run_engine_test.go` (new), `plugin/skills/working/SKILL.md`.
- Interfaces: consumes B1 (the catalog read) and B2 (`Spec.Engine`, `Record.Engine`).
- Tests: `TestRunEngineWritesTheName`, `TestRunEngineUnknownIsRefusedNamingTheList`, `TestFollowUpCarriesTheRecordedEngine`, `TestFollowUpEngineFlagReplacesIt`, the plugin skill flag check.
- Command: `go test ./internal/cli/ -run 'RunEngine|FollowUp.*Engine' -count=1 && go test ./plugin/... ./ee/plugincheck/... -count=1`
- Red step: `TestRunEngineWritesTheName` fails with "unknown flag: --engine".
- Depends on: B1 (catalog types), B2 (task field).
- Commit: `feat(engines): fugaro run --engine, kept by a follow-up (T4)`
- Reviewer tier: opus (plugin skill).

### T5: the runner runs the engine
- Acceptance: at bootstrap the runner resolves the engine with `engine.Resolve`, from the published policy node, the repository, `Spec.Paths` and `Spec.Engine`; a name the node's catalog lacks ends the run with outcome `none` and one line naming the name (a known field with a bad value); `craft.ModelRungs` gains `task.engine` just below `task.grade` (D4125); `stageModel` takes the engine's model for the stage's craft; the run record gets `engine` (`Name`, `From`, `Area`) when an engine resolved and no `engine` when none did; with no catalog the rungs and models are unchanged.
- Files: `internal/craft/model.go`, `internal/runner/engine.go` (new), `internal/runner/routing.go`, `internal/runner/engine_internal_test.go` (new).
- Interfaces: consumes C1 (`engine.Resolve`, a stub until I1, so its tests construct an `engine.Resolved`) and B2 (`Spec.Engine`, `Record.Engine`); produces the recorded field.
- Tests: `TestEngineModelBeatsCraftsAndLevels`, `TestGradeBeatsEngine`, `TestNoCatalogLeavesTheRungsAsToday`, `TestUnknownEngineRefusesTheRun`, `TestRunnerResolvesTheNameFromThePolicy`, `TestRecordCarriesEngine`; `go test ./internal/cli/ -run Docs` for U1.
- Command: `go test ./internal/runner/ ./internal/craft/ -run 'Engine|NoCatalog|Rungs' -count=1`
- Red step: `TestEngineModelBeatsCraftsAndLevels` fails because `stageModel` returns the level's model.
- Depends on: C1 (the resolver's signature, in place of T3), B2 (fields).
- Commit: `feat(engines): a run's stages run its engine's models (T5)`
- Reviewer tier: opus (it decides the model every stage's gateway call prices and routes).

### T6: `fugaro engines list`
- Acceptance: `fugaro engines list` prints the catalog (name, `extends`, each craft's model after inheritance), the default, the repository and area entries, and the effective engine for the current checkout's repository with its source; `--json` prints the same as one document; with no catalog it prints one line saying none is defined and how to add one (`fugaro engines set`); asks nothing.
- Files: `internal/cli/engines.go` (new: the `engines` command and `list`), `internal/cli/root.go`, `internal/cli/engines_test.go` (new).
- Interfaces: consumes C1 (`engine.Resolve`, a stub until I1).
- Tests: `TestEnginesListPrintsTheCatalog`, `TestEnginesListJSON`, `TestEnginesListEmptySaysHow`, `TestEnginesListShowsEffective`.
- Command: `go test ./internal/cli/ -run 'EnginesList' -count=1`
- Red step: `TestEnginesListPrintsTheCatalog` fails with "unknown command".
- Depends on: C1 (the resolver's signature, in place of T3).
- Commit: `feat(engines): fugaro engines list (T6)`
- Reviewer tier: standard.

### T7: `fugaro engines set`, `rm` and `use`
- Acceptance: `engines set NAME [--extends E] [--description TEXT] --craft CRAFT=ID...` writes or replaces one engine in the project layer; `engines rm NAME` removes it and refuses, naming them, while `default`, a repository or an area still points at it; `engines use NAME` sets the default, `--repo owner/name` a repository entry, `--area GLOB --name N [--repo R]` an area, the same flags as `fugaro rigor set`; each write runs `config.ValidateEngines` and refuses without writing; asks nothing; prints the command that publishes the layer, as `rigor set` does.
- Files: `internal/cli/engines_set.go` (new), `internal/cli/engines_use.go` (new), `internal/cli/engines_set_test.go` (new), `internal/cli/engines_use_test.go` (new), `internal/cli/engines.go` (registers the subcommands).
- Interfaces: consumes C1 (`config.ValidateEngines`, a stub until I1).
- Tests: `TestEnginesSetWritesTheLayer`, `TestEnginesRmRefusesWhileUsed`, `TestEnginesUseRepoAndArea`, `TestEnginesWriteAsksNothing`.
- Command: `go test ./internal/cli/ -run 'EnginesSet|EnginesRm|EnginesUse|EnginesWrite' -count=1`
- Red step: `TestEnginesSetWritesTheLayer` fails with "unknown command".
- Depends on: T6 (it owns `internal/cli/engines.go`, where these subcommands are registered); C1 (the validator's signature, in place of T1).
- Commit: `feat(engines): fugaro engines set, rm and use (T7)`
- Reviewer tier: standard.

### T8: the PR body and `runs ls`
- Acceptance: the PR body status line reads `rigor: <level> (<from>) · engine: <name> (<from>)` when the record has an engine, and is byte for byte unchanged when it has none; `runs ls` has an `ENGINE` column (`-` when none) and `--json` carries `engine`; `fugaro diagnose` prints an `Engine:` line beside `Rigor:`.
- Files: `internal/runner/prflow.go`, `internal/runner/prflow_engine_internal_test.go` (new), `internal/cli/runs.go`, `internal/cli/diagnose.go`, `internal/cli/runs_engine_test.go` (new).
- Interfaces: consumes B2 (`Record.Engine`).
- Tests: `TestStatusLineCarriesEngine`, `TestStatusLineWithoutEngineIsUnchanged`, `TestRunsLsEngineColumn`, `TestDiagnoseEngineLine`.
- Command: `go test ./internal/runner/ ./internal/cli/ -run 'StatusLine|RunsLsEngine|DiagnoseEngine' -count=1`
- Red step: `TestStatusLineCarriesEngine` fails because the line has no engine part.
- Depends on: B2 (fields).
- Commit: `feat(engines): show the engine in the PR body, runs ls and diagnose (T8)`
- Reviewer tier: standard.

### T9: `report --by engine`, with the console's three copies
- Acceptance: `ParseDim` takes `engine`; its rows come from run records (`Rec.Engine`, read exactly as `Rec.Mode` is), with a `none` row for runs without one; the help line lists it; the console's `SPEND_DIMENSIONS` (`spend.ts`), the IPC allow-list `REPORT_DIMENSIONS` (`ipc.ts`) and the redactor's table (`redact.ts`) carry it, so `report-dimensions.test.ts` passes. Per-craft cost stays the stages' (`stages[].model_usd`), with no new figure.
- Files: `ee/report/report.go`, `ee/report/cli/report.go`, `ee/report/engine_test.go` (new), `console/src/renderer/screens/spend.ts`, `console/src/main/ipc.ts`, `console/src/source/redact.ts`.
- Interfaces: consumes B2 (`Record.Engine`).
- Tests: `TestReportByEngine`, `TestReportByEngineNoneRow`, `console/test/unit/report-dimensions.test.ts`, `spend.test.ts`.
- Command: `go test ./ee/report/... -run 'Engine' -count=1 && (cd console && npm run test:unit -- --maxWorkers=2 report-dimensions spend)`
- Red step: `TestReportByEngine` fails with "unknown breakdown engine".
- Depends on: B2 (fields).
- Commit: `feat(engines): report --by engine and the console's spend switch (T9)`
- Reviewer tier: opus (console IPC allow-list).

### T10: the console's run list
- Acceptance: `LiveFilterField` gains `'engine'`; the live run list has an engine column fed from the runs stream's `engine`, blank when absent; the filter narrows by it.
- Files: `console/src/renderer/screens/live-filter.ts`, `console/src/renderer/screens/live.ts`, `console/test/unit/live-filter.test.ts`, `console/docs/json-contract.md`.
- Interfaces: consumes B2 (`engine` in the run summary).
- Tests: `live-filter.test.ts` (engine filter), the live screen's unit test.
- Command: `cd console && npm run typecheck && npm run test:unit -- --maxWorkers=2 live-filter live`
- Red step: the engine filter test fails as an unknown field.
- Depends on: B2 (fields).
- Commit: `feat(engines): filter the console's live runs by engine (T10)`
- Reviewer tier: standard.

### T11: reword the old "engine"
- Acceptance: no user-facing string means Fugaro core by "engine": doctor's security line says "Fugaro's floor", and `--used-usd`'s help and errors say "what Fugaro read from the chain's runs"; the pinned docs and website text change with their tests (U3).
- Files: `internal/cli/doctor_security.go`, `internal/cli/chain_continues.go`, `website/content/cli-reference.md` (or its generator, U3), the tests that pin these strings.
- Interfaces: none.
- Tests: the existing doctor and chain-continues tests, `go test ./internal/cli/ -run 'Docs|DoctorSecurity|ChainContinues' -count=1`, `cd website && npm run check`.
- Command: as above.
- Red step: a test asserting no "engine's floor" in doctor output fails.
- Depends on: none.
- Commit: `fix(cli): "engine" stops meaning Fugaro itself (T11)`
- Reviewer tier: standard.

### I1: integration
- Acceptance: the stub files are gone; `config.ValidateEngines` and `engine.Resolve` call T1's and T3's code; the layer and local-config validators call `ValidateEngines` beside `ValidateModelGrades`; end to end, against `internal/gcpfake`: a project with engines `small` and `large` (placeholder models), `repos.<repo>: large` and a member area `small` resolves `small` (D4124); `--engine large` beats it; a `--pr` follow-up keeps it; each stage's model is the engine's; the record carries `engine` with its source; `engines set` refuses an unknown craft; an unrouted model is refused at publish.
- Files: delete `internal/config/engines_stub.go` and `internal/engine/stub.go`; `internal/config/engines_api.go` (new), `internal/engine/api.go` (new), `internal/config/layer.go` and `internal/localcfg/localcfg.go` (the two validator calls), `internal/cli/engines_end_to_end_test.go` (new).
- Interfaces: wires C1 to T1 and T3, and checks T2, T4, T5, T6 and T7 together.
- Tests: `TestEnginesEndToEnd`, then every task's named tests again.
- Command: `go test ./internal/cli/ ./internal/runner/ ./internal/engine/ ./internal/config/ ./internal/localcfg/ -run 'Engine' -count=1`
- Red step: `TestEnginesEndToEnd` fails while the stubs answer.
- Depends on: C1, T1, T3 (the broken edges re-join), T2, T4, T5, T6, T7 (the end-to-end test drives them).
- Commit: `feat(engines): wire the catalog, resolver and runner together (I1)`
- Reviewer tier: opus.

### T12: user docs
- Acceptance: `docs/multi-model.md` gains an "Engines" section (define, choose, run, read the cost); `docs/project-layer.md` lists `defaults.engines` and `defaults.engine` and their order; the release notes' `### For operators` entry says no step is needed beyond `fugaro update`.
- Files: `docs/multi-model.md`, `docs/project-layer.md`, the release notes file of the release that ships I1.
- Interfaces: describes what T4, T7 and T9 add; it lands no earlier than I1 in a release.
- Tests: `go test ./internal/cli/ -run Docs -count=1`.
- Command: as above.
- Red step: none (documentation); the docs tests must stay green.
- Depends on: T4, T7, T9 (it documents `--engine`, `engines set`, `rm` and `use`, and `report --by engine`; the plugin and docs tests read the real commands).
- Commit: `docs(engines): define, choose and read engines (T12)`
- Reviewer tier: standard.

### Check 1180 (owner-run, after the release)
On the owner's installation: `fugaro engines set small --craft coder=<a cheap routed model ID> --craft senior-review=<a routed model ID>`, `fugaro engines use small`, publish the layer, launch one run, then `fugaro runs show <id> --json | jq .engine` shows `small` from `project`, and `fugaro report --by engine` lists it. No agent runs any step of it.

## Parallel execution

Edges kept, each with its reason:

- T1, T2, T3, T4 and C1 → B1: the catalog types they code against (the types are the dependency, so no contract would help).
- T4, T5, T8, T9 and T10 → B2: the wire fields they read or write. T8, T9 and T10 need only the field, which removes the wait on T5 without a contract.
- T7 → T6: T6 owns `internal/cli/engines.go`, where T7 registers its subcommands (one file, one writer).
- I1 → T2, T4, T5, T6, T7: its end-to-end test drives them.
- T12 → T4, T7, T9: it documents the commands and flag those tasks add, and the plugin and docs tests read the real ones.

Edges broken by contract C1 (the dependent needs only a signature):

| Was | Why a contract does |
| --- | --- |
| T5 → T3 | the runner calls `engine.Resolve`; its tests construct a `Resolved` |
| T6 → T3 | list prints a `Resolved`; its shape is enough |
| T7 → T1 | the writers call `ValidateEngines`; its signature is enough |

Levels:

| Level | Tasks |
| --- | --- |
| 0 | B1, B2, T11 |
| 1 | C1, T1, T2, T3, T4, T8, T9, T10 |
| 2 | T5, T6 |
| 3 | T7 |
| 4 | I1, T12 |

Critical path: B1 → C1 → T6 → T7 → I1, with B1 the bottleneck. Before the break, T7 waited on T1 and T6 waited on T3, behind the slower producers.

Shared files (no level holds two writers of one file):

| File | Writers | Levels |
| --- | --- | --- |
| `internal/config/layer.go`, `internal/localcfg/localcfg.go` | B1, I1 | 0, 4 |
| `internal/projectpolicy/policy.go` | B1 | 0 |
| `internal/task/task.go`, `internal/runstore/runstore.go`, `schemas/*.schema.json` | B2 | 0 |
| `internal/config/engines_stub.go`, `internal/engine/stub.go` | C1 (writes), I1 (deletes) | 1, 4 |
| `internal/cli/engines.go` | T6, T7 | 2, 3 |
| `internal/cli/run.go`, `internal/cli/followup.go` | T4 | 1 |
| `internal/cli/project_cmd.go` | T2 | 1 |
| `internal/cli/runs.go`, `internal/cli/diagnose.go`, `internal/runner/prflow.go` | T8 | 1 |
| `internal/runner/routing.go`, `internal/craft/model.go` | T5 | 2 |
| `console/src/renderer/screens/spend.ts`, `console/src/main/ipc.ts`, `console/src/source/redact.ts` | T9 | 1 |
| `console/src/renderer/screens/live-filter.ts`, `live.ts` | T10 | 1 |
| `internal/cli/doctor_security.go`, `internal/cli/chain_continues.go` | T11 | 0 |
| `docs/multi-model.md`, `docs/project-layer.md` | T12 | 4 |

B2 has eight files, most of them schema lines. T9 has six because the console test makes its three copies one change.

Contract changes anticipated: `R-C1-signature`, if T1 or T3 finds the stubbed signature short of what it needs (for example, `ValidateEngines` needing the routing table). It would reach T5, T6 and T7.

## The graph read

See [the graph](implementation-plan.graph.json). What `fugaro plan graph` reported is below.

`fugaro plan graph --plan docs/engines/implementation-plan.md` (fugaro 0.39.2) reads the graph without a refusal. It reports 3 edges broken and 13 kept, 2 tasks added (C1, I1), and 5 levels. The critical path is 5 tasks either way, and its weight goes from 10.5 to 10 (`improves: true`); the bottleneck is B1. The gain is small. The break is kept because C1 is a trivial stub patch, and I1 is the end-to-end test the plan would need anyway.

This build prints its read as JSON and printed no estimate line, so this plan quotes none. Any estimate is informational and reserves no budget.

## After deploy

No backfill and no secret. The release notes say: run `fugaro update`, and nothing else (T12). A project gets engines only once its owner runs `fugaro engines set`.
