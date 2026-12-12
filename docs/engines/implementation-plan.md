# Engines: implementation plan

This plan builds [spec.md](spec.md) as amended by [reconciliation.md](reconciliation.md). **Nothing is implemented. No task is approved**: each one needs the owner's explicit go before it is launched. The owner's answers that shaped it are D4120–D4128 and D4134. The resolutions are D4129–D4136 (D4133 is withdrawn). Escalation is out of scope (D4121).

## Conventions

- `CLAUDE.md` and the rules that load: `.claude/rules/tests.md`; `.claude/rules/console.md` (T9, T10); `.claude/rules/credentials-service.md` (T13, which edits `SECURITY.md` and `website/content/security.md`).
- Test labels: `internal/cli` is opted in (`docs/test-labels/map.json`), so every new `internal/cli/*_test.go` carries its `//fugaro:labels` (T2, T4, T6, T7, T8, T12, E1).
- The CLI reference is generated: a task that changes CLI help runs `go run ./ee/clidoc` and commits `website/content/cli-reference.md`, which `ee/clidoc/cliref_test.go` pins. Those tasks are chained by edges, so one file never has two writers at once.
- Always: targeted tests before each commit (`go test <pkg> -run '<names>' -count=1`); `go build ./... && gofmt -l . && go vet ./...`; `go test ./internal/cli/ -run Docs` when a task touches a doc or a pinned string; hermetic tests (`t.TempDir()`, `internal/gcpfake`); no secret-shaped literal; placeholder model IDs only (`vendor/model-a`).
- Ask first: a new dependency, a policy version bump (none is needed: the node takes new members), any change to `.github/workflows/`.
- Never: an engine's model IDs in a task file (D4130); an engine key in a repository's `fugaro.yaml` (D4122); a prompt or confirmation in `fugaro engines` (the no-prompt policy); a credential in an engine (D4131).
- Messages: one line, under about 140 characters, with what happened and the fix.
- A field never changes meaning: `engine` is new everywhere it appears.

## Global constraints and review focus

| Constraint | Pinned by |
| --- | --- |
| A project with no engines runs and displays exactly as today | T5 `TestNoEngineLeavesTheSlotsAsToday`, T8 `TestStatusLineWithoutEngineIsUnchanged` |
| The runner reads engines from the published node only, never from the layer the task carries | T5 `TestRunnerReadsEnginesFromTheNodeOnly` |
| The task carries a name and no models | B2 `TestTaskEngineRefusesAModelShape` |
| An unknown or unpublished name fails at launch, and again in the runner if it gets that far | T4 `TestRunEngineUnknownIsRefusedNamingTheList`, T5 `TestUnknownEngineRefusesTheRun` |
| An image older than the engines release is refused at launch, never at bootstrap (D4134) | T4 `TestEngineLaunchToOlderImageIsRefused` |
| An engine's models pass the D1665 launch checks | T4 `TestEngineModelPassesTheLaunchChecks` |
| The ladder's grade still beats an engine (D4125); an engine beats a level's model | T5 `TestGradeBeatsEngine`, `TestEngineBeatsLevelModel` |
| The policy node takes `engines` and `engine` as members older readers skip | B1 `TestPolicyNodeWithoutEnginesReads`, the existing `projectpolicy.Decode` tests |

## Slices

1. **Catalog** (B1, T1, T2, T6, T7): engines can be defined, validated, published and listed. Inert: no run reads them yet.
2. **Runs** (B2, B3, T3, T4, T5, E1): a run resolves its engine, runs it and records it.
3. **Visibility** (T8, T9, T10): the PR body, `runs ls`, `diagnose`, `report --by engine` and the console show it.
4. **Words** (T11, T13, T12): the old meaning of "engine" is reworded, and the user docs land.

## Tasks

### B1: the catalog types
- Acceptance: `config.Engine`, `config.Engines`, `config.LayerEngine` and `config.EngineArea` decode from `defaults.engines` and `defaults.engine` in the project layer, the local config and the policy node; `schemas/project-layer.schema.json` carries both; `engine.Config`, `engine.Request`, `engine.Resolved` and the sources `default|project|area|repo|request|carried` exist; a document without these keys decodes unchanged.
- Files: `internal/config/engines.go` (new; `EngineArea` reuses `rigor.Member`), `internal/engine/engine.go` (new: types only), `internal/config/layer.go`, `internal/localcfg/localcfg.go`, `internal/projectpolicy/policy.go` (fields only), `schemas/project-layer.schema.json`, `internal/config/engines_test.go` (new: decode only).
- Interfaces: produces the types every catalog and run task codes against.
- Tests: `TestEnginesDecodeFromTheLayer`, `TestEnginesAbsentDecodesAsBefore`, `TestPolicyNodeWithoutEnginesReads`.
- Command: `go test ./internal/config/ ./internal/localcfg/ ./internal/projectpolicy/ ./schemas/... -run 'Engines|PolicyNodeWithoutEngines|Schema' -count=1`
- Red step: `TestEnginesDecodeFromTheLayer` fails because `defaults.engines` is an unknown key under the strict layer decoder.
- Depends on: none.
- Commit: `feat(engines): the catalog types (B1)`
- Reviewer tier: opus, with an independent `fugaro review --pr N` before the tasks that build on it launch (policy node wire format).

### B2: the task field
- Acceptance: `task.Spec.Engine` (json `engine`) exists; `schemas/task.schema.json` allows a name only (`^[A-Za-z0-9-]{1,32}$`), never models; `docs/engines/wire.md` (new) says what each reader of `engine` may rely on, in the task and in the run record.
- Files: `internal/task/task.go`, `schemas/task.schema.json`, `docs/engines/wire.md` (new), `internal/task/engine_test.go` (new).
- Interfaces: produces the field T4 writes and T5 reads.
- Tests: `TestTaskEngineRoundTrips`, `TestTaskEngineRefusesAModelShape`.
- Command: `go test ./internal/task/ ./schemas/... -run 'Engine|Schema' -count=1`
- Red step: `TestTaskEngineRoundTrips` fails because `Spec` has no `Engine`.
- Depends on: none.
- Commit: `feat(engines): the task's engine field (B2)`
- Reviewer tier: opus, with an independent `fugaro review --pr N` (task wire format).

### B3: the run record fields
- Acceptance: `runstore.EngineRecord{Name, From, Area}`, `runstore.Record.Engine` (json `engine`), `runstore.Summary`'s `engine` (a name, decoded by `DecodeSummary`) and `runview.Row`'s engine exist; `schemas/result.schema.json`, `schemas/run-summary.schema.json` and `schemas/runs-stream.schema.json` carry `engine`.
- Files: `internal/runstore/engine.go` (new), `internal/runstore/runstore.go`, `internal/runstore/summary.go`, `internal/runview/runview.go`, `schemas/result.schema.json`, `schemas/run-summary.schema.json`, `schemas/runs-stream.schema.json`.
- Interfaces: produces the fields T5 writes, and T4, T8, T9 and T10 read. Because the field is all T8, T9 and T10 need, they wait on this and not on T5.
- Tests: `TestRecordEngineRoundTrips`, `TestSummaryCarriesEngine`, the existing schema tests.
- Command: `go test ./internal/runstore/ ./internal/runview/ ./schemas/... -run 'Engine|Summary|Schema' -count=1`
- Red step: `TestRecordEngineRoundTrips` fails because `Record` has no `Engine`.
- Depends on: none.
- Commit: `feat(engines): the run record's engine (B3)`
- Reviewer tier: opus (run record wire format). Seven files, each a field or a schema line.

### T1: catalog validation
- Acceptance: `config.ValidateEngines` refuses, one problem each, naming the key and the fix: a craft outside `config.CraftNames`; an `access` on any craft (D4131); a name outside `[A-Za-z0-9-]{1,32}`; `extends` naming no engine, or an engine that itself extends; an empty model, or one that is not a model ID; a `merge-judge` model that differs from the engine's `coder` model if U4 holds; `default`, a `repos` value or an area `engine` naming no catalog engine. A valid catalog yields no problem.
- Files: `internal/config/engines_validate.go` (new), `internal/config/engines_validate_test.go` (new), `internal/config/layer.go` and `internal/localcfg/localcfg.go` (the `ValidateEngines` call beside `ValidateModelGrades`).
- Interfaces: consumes B1; produces `config.ValidateEngines`, which T7 calls.
- Tests: `TestEnginesUnknownCraftRefused`, `TestEnginesAccessRefused`, `TestEnginesExtendsChainRefused`, `TestEnginesExtendsUnknownRefused`, `TestEnginesDefaultMustBeInCatalog`, `TestEnginesBadNameRefused`, `TestEnginesValidCatalogPasses`.
- Command: `go test ./internal/config/ -run 'Engines' -count=1`
- Red step: `TestEnginesAccessRefused` fails because nothing refuses an `access` in an engine.
- Depends on: B1 (types).
- Commit: `feat(engines): validate the catalog (T1)`
- Reviewer tier: opus (it keeps credentials out of engines).

### T2: publishing the catalog
- Acceptance: `fugaro update`'s project-layer publish carries `defaults.engines` and `defaults.engine` into the policy node, as `publishedModelGrades` carries grades; a model no routing entry matches is refused at publish in one line naming the engine, the craft and `fugaro routing`; `layer.defaults.engines.*` and `layer.defaults.engine.*` are registered with `fugaro settings` if the registry requires it (U2).
- Files: `internal/projectpolicy/engines.go` (new, on the shape of `modelgrades.go`), `internal/projectpolicy/engines_test.go` (new), `internal/cli/project_cmd.go`, `internal/cli/project_engines_test.go` (new, labelled), `internal/settings/meta_layer.go` (only if U2 holds).
- Interfaces: consumes B1; produces the published node T4 and T5 read.
- Tests: `TestPublishCarriesEngines`, `TestPublishRefusesUnroutedEngineModel`, `TestPublishWithoutEnginesUnchanged`.
- Command: `go test ./internal/projectpolicy/ ./internal/cli/ -run 'Engines|PublishWithoutEngines' -count=1`
- Red step: `TestPublishCarriesEngines` fails because the node has no engines after publish.
- Depends on: B1 (types).
- Commit: `feat(engines): publish the catalog with the project layer (T2)`
- Reviewer tier: opus (policy publish path). O1: if #5333 merged first, follow its publish path.

### T3: the resolver
- Acceptance: `engine.Resolve` returns the engine for a repository and its declared paths in rigor's order (D4124): no catalog gives no engine; then `default` < an area matching only by `match` < `repos.<owner/name>` < an area whose `members` name the repository < the request. A carried name (a `--pr` follow-up, D4129) ranks as a request. Within one rank the first area in file order wins (D4135). `extends` is applied once (the child's models over the parent's, craft by craft), and `config.Crafts.Inherited` fills the rest. `Resolved.From` names the rank, and `Resolved.Area` the area.
- Files: `internal/engine/resolve.go` (new), `internal/engine/resolve_test.go` (new).
- Interfaces: consumes B1; produces `engine.Resolve`, which T5 and T6 call.
- Tests: `TestResolveNoCatalogIsNoEngine`, `TestResolveMemberAreaBeatsRepoEntry`, `TestResolveRepoEntryBeatsMatchArea`, `TestResolveRequestBeatsAll`, `TestResolveFirstAreaInFileOrderWins`, `TestResolveExtendsOneLevel`, `TestResolveFromNamesTheRank`.
- Command: `go test ./internal/engine/ -run 'Resolve' -count=1`
- Red step: `TestResolveMemberAreaBeatsRepoEntry` fails while the repository entry wins.
- Depends on: B1 (types).
- Commit: `feat(engines): resolve a run's engine in rigor's order (T3)`
- Reviewer tier: standard.

### T4: `fugaro run --engine`, the follow-up carry and the release gate
- Acceptance: `fugaro run --engine NAME` writes `Spec.Engine`; a name the published node's catalog lacks is refused before anything is written, in one line listing the catalog's names; the engine's models pass the D1665 checks a craft's model passes in `recipes_skew.go` (allow-list, route, price row); `engineSince` refuses a launch that would carry `engine`, or a layer with engines, to an image older than the release that ships them, in one line naming the fix (D4134); `--pr` with no `--engine` carries the engine the PR's latest run recorded (D4129), and `--engine` replaces it; a launch from an agent's session may pass the flag; the `working` skill names it; the CLI reference is regenerated.
- Files: `internal/cli/run.go`, `internal/cli/followup.go`, `internal/cli/recipes_skew.go`, `internal/cli/run_engine_test.go` (new, labelled), `plugin/skills/working/SKILL.md`, `website/content/cli-reference.md` (regenerated).
- Interfaces: consumes B1 (the node's catalog), B2 (`Spec.Engine`) and B3 (`Record.Engine`).
- Tests: `TestRunEngineWritesTheName`, `TestRunEngineUnknownIsRefusedNamingTheList`, `TestEngineModelPassesTheLaunchChecks`, `TestEngineLaunchToOlderImageIsRefused`, `TestFollowUpCarriesTheRecordedEngine`, `TestFollowUpEngineFlagReplacesIt`, `ee/clidoc/cliref_test.go`, the plugin skill flag check.
- Command: `go test ./internal/cli/ -run 'RunEngine|EngineModel|EngineLaunch|FollowUp.*Engine' -count=1 && go test ./ee/clidoc/ ./ee/plugincheck/... ./plugin/... -count=1`
- Red step: `TestRunEngineWritesTheName` fails with "unknown flag: --engine".
- Depends on: B1, B2, B3 (types and fields); T11 (both regenerate the CLI reference).
- Commit: `feat(engines): fugaro run --engine, kept by a follow-up, gated by release (T4)`
- Reviewer tier: opus (plugin skill, launch checks).

### T5: the runner runs the engine
- Acceptance: at bootstrap the runner resolves the engine with `engine.Resolve` from the published policy node only (D4130), the repository, `Spec.Paths` and `Spec.Engine`; a name the node lacks ends the run with outcome `none` and one line naming it; the resolved engine enters `applyCrafts` as the strongest craft layer, so `WriteCraftRoles` and the level slots carry its models over `agent.levels.<level>.model`, and `applyGrade` still runs after and wins (D4125, D4136); `craft.ModelRungs` lists `engine.<craft>` just below `task.grade`; a challenger arm with an engine whose coder names a model is refused, as `refuseArm` refuses a craft's; the record gets `engine` when one resolved and none otherwise; with no engine the slots are unchanged. Settles U4, and if it holds, amends the reconciliation and T1's rule in a documents pull request first.
- Files: `internal/runner/craftmodel.go`, `internal/runner/policy.go`, `internal/runner/engine.go` (new), `internal/craft/model.go`, `internal/runner/engine_internal_test.go` (new).
- Interfaces: consumes T3 (`engine.Resolve`), B2 and B3; produces the recorded field.
- Tests: `TestEngineBeatsLevelModel`, `TestGradeBeatsEngine`, `TestNoEngineLeavesTheSlotsAsToday`, `TestUnknownEngineRefusesTheRun`, `TestRunnerReadsEnginesFromTheNodeOnly`, `TestEngineOnAnArmIsRefused`, `TestRecordCarriesEngine`; `go test ./internal/cli/ -run Docs` for U1.
- Command: `go test ./internal/runner/ ./internal/craft/ -run 'Engine|NoEngine|Rungs' -count=1`
- Red step: `TestEngineBeatsLevelModel` fails because the reviewer slot holds the level's model.
- Depends on: T3 (the resolver: the runner's tests check what it resolves, not just its shape), B2, B3 (fields).
- Commit: `feat(engines): a run's slots carry its engine's models (T5)`
- Reviewer tier: opus (it sets the models the gateway pins, prices and routes).

### T6: `fugaro engines list`
- Acceptance: `fugaro engines list` prints the catalog (name, `extends`, each craft's model after inheritance), the default, the repository and area entries, and the effective engine for the current checkout's repository with its source; `--json` prints the same as one document; with no catalog it prints one line saying none is defined and naming `fugaro engines set`; asks nothing; the CLI reference is regenerated.
- Files: `internal/cli/engines.go` (new: the `engines` command and `list`), `internal/cli/root.go`, `internal/cli/engines_test.go` (new, labelled), `website/content/cli-reference.md` (regenerated).
- Interfaces: consumes T3 (`engine.Resolve`).
- Tests: `TestEnginesListPrintsTheCatalog`, `TestEnginesListJSON`, `TestEnginesListEmptySaysHow`, `TestEnginesListShowsEffective`, `ee/clidoc/cliref_test.go`.
- Command: `go test ./internal/cli/ -run 'EnginesList' -count=1 && go test ./ee/clidoc/ -count=1`
- Red step: `TestEnginesListPrintsTheCatalog` fails with "unknown command".
- Depends on: T3 (the effective engine it prints); T4 (both regenerate the CLI reference).
- Commit: `feat(engines): fugaro engines list (T6)`
- Reviewer tier: standard.

### T7: `fugaro engines set`, `rm` and `use`
- Acceptance: `engines set NAME [--extends E] [--description TEXT] --craft CRAFT=ID...` writes or replaces one engine in the project layer; `engines rm NAME` removes it and refuses, naming them, while `default`, a repository or an area points at it; `engines use NAME` sets the default, `--repo owner/name` a repository entry, `--area GLOB --name N [--repo R]` an area, the same flags as `fugaro rigor set`; each write runs `config.ValidateEngines` and refuses without writing; asks nothing; ends with `next: fugaro update`, as `rigor set` does; the CLI reference is regenerated.
- Files: `internal/cli/engines_set.go` (new), `internal/cli/engines_use.go` (new), `internal/cli/engines_write_test.go` (new, labelled), `internal/cli/engines.go`, `website/content/cli-reference.md` (regenerated).
- Interfaces: consumes T1 (`config.ValidateEngines`).
- Tests: `TestEnginesSetWritesTheLayer`, `TestEnginesRmRefusesWhileUsed`, `TestEnginesUseRepoAndArea`, `TestEnginesWriteAsksNothing`, `TestEnginesWriteEndsWithUpdate`, `ee/clidoc/cliref_test.go`.
- Command: `go test ./internal/cli/ -run 'EnginesSet|EnginesRm|EnginesUse|EnginesWrite' -count=1 && go test ./ee/clidoc/ -count=1`
- Red step: `TestEnginesSetWritesTheLayer` fails with "unknown command".
- Depends on: T6 (it owns `internal/cli/engines.go`, where these subcommands register, and both regenerate the CLI reference); T1 (the refusals its tests check).
- Commit: `feat(engines): fugaro engines set, rm and use (T7)`
- Reviewer tier: standard.

### T8: the PR body, `runs ls` and `diagnose`
- Acceptance: the PR body status line reads `rigor: <level> (<from>) · engine: <name> (<from>)` when the record has an engine, and is byte for byte unchanged when it has none; `runs ls` has an `ENGINE` column (`-` when none), fed from `runview.Row`, and `--json` carries `engine`; `fugaro diagnose` prints an `Engine:` line beside `Rigor:`.
- Files: `internal/runner/prflow.go`, `internal/runner/prflow_engine_internal_test.go` (new), `internal/cli/runs.go`, `internal/cli/diagnose.go`, `internal/cli/runs_engine_test.go` (new, labelled).
- Interfaces: consumes B3.
- Tests: `TestStatusLineCarriesEngine`, `TestStatusLineWithoutEngineIsUnchanged`, `TestRunsLsEngineColumn`, `TestDiagnoseEngineLine`.
- Command: `go test ./internal/runner/ ./internal/cli/ -run 'StatusLine|RunsLsEngine|DiagnoseEngine' -count=1`
- Red step: `TestStatusLineCarriesEngine` fails because the line has no engine part.
- Depends on: B3 (fields).
- Commit: `feat(engines): show the engine in the PR body, runs ls and diagnose (T8)`
- Reviewer tier: standard.

### T9: `report --by engine`, with the console's three copies
- Acceptance: `ParseDim` takes `engine`; its rows come from run records (`Rec.Engine`, read exactly as `Rec.Mode` is, through a `reportByEngine` path beside the by-mode one), with a `none` row for runs without one; `render.go`'s header map has its key; the help line lists it, and the CLI reference is regenerated; the console's `SPEND_DIMENSIONS` (`spend.ts`), the IPC allow-list `REPORT_DIMENSIONS` (`ipc.ts`) and the redactor's table (`redact.ts`) carry it, so `report-dimensions.test.ts` passes; `internal/digest/period.go`'s own `ParseDim` gains it only if it mirrors `report`'s list. Per-craft cost stays the stages' figures.
- Files: `ee/report/report.go`, `ee/report/render.go`, `ee/report/cli/report.go`, `ee/report/engine_test.go` (new), `console/src/renderer/screens/spend.ts`, `console/src/main/ipc.ts`, `console/src/source/redact.ts`, `website/content/cli-reference.md` (regenerated). Eight files, because the console test makes the CLI list and its three copies one change.
- Interfaces: consumes B3.
- Tests: `TestReportByEngine`, `TestReportByEngineNoneRow`, `ee/clidoc/cliref_test.go`, `console/test/unit/report-dimensions.test.ts`, `spend.test.ts`.
- Command: `go test ./ee/report/... -run 'Engine' -count=1 && go test ./ee/clidoc/ -count=1 && (cd console && npm run test:unit -- --maxWorkers=2 report-dimensions spend)`
- Red step: `TestReportByEngine` fails with "unknown breakdown engine".
- Depends on: B3 (fields); T7 (both regenerate the CLI reference).
- Commit: `feat(engines): report --by engine and the console's spend switch (T9)`
- Reviewer tier: opus (console IPC allow-list).

### T10: the console's run list
- Acceptance: `LiveFilterField` gains `'engine'`; the live run list has an engine column fed from the runs stream's `engine`, blank when absent; the filter narrows by it.
- Files: `console/src/renderer/screens/live-filter.ts`, `console/src/renderer/screens/live.ts`, `console/test/unit/live-filter.test.ts`, `console/docs/json-contract.md`.
- Interfaces: consumes B3 (`engine` in the run summary and stream).
- Tests: `live-filter.test.ts` (the engine filter), `live.test.ts`.
- Command: `cd console && npm run typecheck && npm run test:unit -- --maxWorkers=2 live-filter live`
- Red step: the engine filter test fails as an unknown field.
- Depends on: B3 (fields).
- Commit: `feat(engines): filter the console's live runs by engine (T10)`
- Reviewer tier: standard.

### T11: reword the old "engine" in the CLI
- Acceptance: no CLI string means Fugaro itself by "engine": doctor's security line says "Fugaro's floor"; `--used-usd`'s help and the chain-continues errors say "what Fugaro read"; the `voice_serve.go` message that means Fugaro is reworded, and a voice provider's "engine" is kept (a different meaning); the CLI reference is regenerated.
- Files: `internal/cli/doctor_security.go`, `internal/cli/chain_continues.go`, `internal/cli/voice_serve.go`, `website/content/cli-reference.md` (regenerated).
- Interfaces: none.
- Tests: the existing doctor, chain-continues and voice tests updated to the new words; `ee/clidoc/cliref_test.go`.
- Command: `go test ./internal/cli/ -run 'Docs|DoctorSecurity|ChainContinues|Voice' -count=1 && go test ./ee/clidoc/ -count=1`
- Red step: the doctor security test, updated first to the new line, fails on "engine's floor".
- Depends on: none.
- Commit: `fix(cli): "engine" stops meaning Fugaro itself (T11)`
- Reviewer tier: standard.

### T13: reword the old "engine" in the docs
- Acceptance: `README.md`, `SECURITY.md`, `website/content/security.md`, `plugin/skills/setup/SKILL.md`, `plugin/skills/working/reference/launch.md` and `docs/project-layer.md` no longer say "engine" where they mean Fugaro itself ("the engine stops it", "the head of its engine"); every pinned sentence changes with its test, in `internal/cli/docs_*_test.go` and `website/test/*.mjs`.
- Files: the six above.
- Interfaces: none.
- Tests: the pinned-docs tests.
- Command: `go test ./internal/cli/ -run Docs -count=1 && go test ./plugin/... ./ee/plugincheck/... -count=1 && (cd website && npm run check)`
- Red step: none (wording only); the pinned-docs tests must stay green.
- Depends on: none.
- Commit: `docs: "engine" stops meaning Fugaro itself (T13)`
- Reviewer tier: opus (`SECURITY.md` under `.claude/rules/credentials-service.md`, plugin skills).

### E1: end to end
- Acceptance: against `internal/gcpfake`, a project with engines `small` and `large` (placeholder models), `repos.<repo>: large` and a member area `small` resolves `small` (D4124); `--engine large` beats it; a `--pr` follow-up keeps it; each stage's slot holds the engine's model; the record carries `engine` with its source; `engines set` refuses an `access`; an unrouted model is refused at publish.
- Files: `internal/cli/engines_end_to_end_test.go` (new, labelled).
- Interfaces: checks T2, T4, T5, T6 and T7 together.
- Tests: `TestEnginesEndToEnd`.
- Command: `go test ./internal/cli/ -run 'EnginesEndToEnd' -count=1`
- Red step: the test is written first and fails on whichever task's behaviour is missing from the tree.
- Depends on: T2, T4, T5, T6, T7 (the test drives them).
- Commit: `test(engines): end to end (E1)`
- Reviewer tier: standard.

### T12: user docs
- Acceptance: `docs/multi-model.md` gains an "Engines" section (define, choose, run, read the cost); `docs/project-layer.md` lists `defaults.engines` and `defaults.engine` and their order; the release notes' `### For operators` entry says to run `fugaro update`, with no other step; `internal/cli/docs_engines_test.go` pins the section's order sentence.
- Files: `docs/multi-model.md`, `docs/project-layer.md`, the release notes file of the release that ships T5, `internal/cli/docs_engines_test.go` (new, labelled).
- Interfaces: describes what T4, T7 and T9 add. It ships in the same release as T5 and E1.
- Tests: `TestEnginesDocNamesTheOrder`, `go test ./internal/cli/ -run Docs -count=1`.
- Command: as above.
- Red step: `TestEnginesDocNamesTheOrder` fails before the section exists.
- Depends on: T4, T7, T9 (it documents their flag and commands, and the plugin and docs tests read the real ones); T13 (both edit `docs/project-layer.md`).
- Commit: `docs(engines): define, choose and read engines (T12)`
- Reviewer tier: standard.

### Check 1180 (owner-run, after the release)
On the owner's installation, after `brew upgrade` and `fugaro update`: `fugaro engines set small --craft coder=<a routed model ID> --craft senior-review=<a routed model ID>`, then `fugaro engines use small`, then `fugaro update`. Launch one run, then `fugaro runs show <id> --json | jq .engine` shows `small` from `project`, and `fugaro report --by engine` lists it. No agent runs any step of it.

## Parallel execution

Edges kept, each with its reason:

- T1, T2, T3 and T4 → B1: the catalog types they code against (the types are the dependency, so a contract would not help).
- T5 and T6 → T3, T7 → T1: they call the resolver and the validator. The contract-first pass (the switch is on, mode `startup`) tried breaking these three edges with a stub contract, and `fugaro plan graph` measured no gain (weight 12.5 before and after), because the generated CLI reference already chains T4 → T6 → T7 → T9. The break is undone, so the plan has no contract and no integration task.
- T4 and T5 → B2; T4, T5, T8, T9 and T10 → B3: the fields they read or write. T8, T9 and T10 need only the field, so they no longer wait on T5, with no contract.
- T4 → T11, T6 → T4, T7 → T6, T9 → T7: each regenerates `website/content/cli-reference.md`. T7 → T6 also because T6 owns `internal/cli/engines.go`.
- T12 → T13: both edit `docs/project-layer.md`. T12 → T4, T7, T9: it documents what they add.
- E1 → T2, T4, T5, T6, T7: its end-to-end test drives them.

No edge is broken by contract (see the pass's result above).

Levels:

| Level | Tasks |
| --- | --- |
| 0 | B1, B2, B3, T11, T13 |
| 1 | T1, T2, T3, T4, T8, T10 |
| 2 | T5, T6 |
| 3 | T7 |
| 4 | T9, E1 |
| 5 | T12 |

Critical path: B1 → T3 → T6 → T7 → T9 → T12 (6 tasks), with T11 → T4 → T6 beside it; the generated CLI reference sets most of it.

Shared files (no level holds two writers of one file, and every pair of writers is ordered by an edge):

| File | Writers | Levels |
| --- | --- | --- |
| `website/content/cli-reference.md` | T11, T4, T6, T7, T9 | 0, 1, 2, 3, 4 |
| `internal/cli/engines.go` | T6, T7 | 2, 3 |
| `docs/project-layer.md` | T13, T12 | 0, 5 |
| `internal/config/layer.go`, `internal/localcfg/localcfg.go` | B1, T1 | 0, 1 |
| `internal/projectpolicy/policy.go`, `schemas/project-layer.schema.json` | B1 | 0 |
| `internal/task/task.go`, `schemas/task.schema.json` | B2 | 0 |
| `internal/runstore/*.go`, `internal/runview/runview.go`, `schemas/result.schema.json`, `schemas/run-summary.schema.json`, `schemas/runs-stream.schema.json` | B3 | 0 |
| `internal/cli/run.go`, `internal/cli/followup.go`, `internal/cli/recipes_skew.go` | T4 | 1 |
| `internal/cli/project_cmd.go` | T2 | 1 |
| `internal/cli/runs.go`, `internal/cli/diagnose.go`, `internal/runner/prflow.go` | T8 | 1 |
| `internal/runner/craftmodel.go`, `internal/runner/policy.go`, `internal/craft/model.go` | T5 | 2 |
| `console/src/renderer/screens/spend.ts`, `console/src/main/ipc.ts`, `console/src/source/redact.ts` | T9 | 4 |
| `console/src/renderer/screens/live-filter.ts`, `live.ts` | T10 | 1 |


## The graph read

See [the graph](implementation-plan.graph.json). What `fugaro plan graph` reported is below.

`fugaro plan graph --plan docs/engines/implementation-plan.md` (fugaro 0.39.2) reads the graph without a refusal: 17 tasks in 6 levels, with critical path B1 → T3 → T6 → T7 → T9 → T12 (6 tasks) and bottleneck B1. The contract-first pass measured no gain and was undone (see "Parallel execution"), so the read reports no broken edge.

This build prints its read as JSON with no estimate line, so this plan quotes none. Any estimate is informational and reserves no budget.

## After deploy

No backfill and no secret. The release notes say: run `fugaro update`, and nothing else (T12). Until the job images rebuild on the release, an engine launch is refused by `engineSince` with its fix (D4134). A project gets engines only once its owner runs `fugaro engines set`.
