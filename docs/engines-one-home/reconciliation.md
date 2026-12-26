# Reconciliation: an engine has one home

Checked against `main` at `673b055b4d`, 2026-12-25; amended the same day after review rounds 1, 2 and 3. Where this disagrees with [spec.md](spec.md), this wins.

One capability, so no capability map.

## Assumptions

- A1. "`<project>.yaml`" is this machine's local project config (`internal/localcfg`), the file `fugaro models use` edits.
- A2. "The repos file" is `<project>.repos.yaml`, the project layer `config.ParseProjectRepos` reads.
- A3. "A coding agent's session" is the session mark the settings writers already read (`settingsEditConditions`, `CLAUDECODE`).
- A4. The release is the next CLI release after this plan lands; the spec names no version.

## Spec concept, what the repository has

| Spec | Repository |
| --- | --- |
| The local home | `localcfg.Config.Engines` and `.Engine` (`engines`, `engine`), validated by `config.ValidateEngines` at load |
| The repos-file home | `config.LayerDefaults.Engines` and `.Engine` (`defaults.engines`, `defaults.engine`) |
| The publish | `publishedEngines` (`internal/cli/project_cmd.go`), compared by `policyConfigDrift` (`internal/cli/init_policy_publish.go`) |
| The effort hold | `localcfg.Config.SetEffortHold`, `effortHeld`, `withoutEngineEffort`, `effortHeldInUpdate` |
| The writers | `runEnginesSet`, `runEnginesSetLayer`, `runEnginesRm`, `runEnginesWrite` (`engines_set.go`), `runEnginesUse` (`engines_use.go`), `craftEffortWrite` (`models_use.go`) |
| The agent refusal | `applySettingsEdit` (`settings_write.go`): a local-file edit with no `AgentWrite` is refused before the write |
| A move by `update` between the two files | `migrateGradesForPublish`, `fileGrades`, `settleGrades`, `cutKey` (`update_grades_migrate.go`) |
| A key the layer drops with a note | `dropEngineCraftKeys`, `IgnoredKeyNote` (`internal/config/layer.go`) |

## Findings

- **F1 (Exists).** The local config already carries `engines` and `engine`, and it is the only source the publish reads. Its own comment says the local file "is where the owner's own model choices live". → D5090.
- **F2 (Wrong, in the code).** No non-test code reads `LayerDefaults.Engines` or `.Engine` except `ParseProjectRepos`' own validation and the three writers. A probe test on `main` (`engines set deep --craft coder=M --effort coder=high`, then `project policy publish`) left the node's `deep` with the effort and no model. `TestCraftEffortEndToEnd` asserts the effort only, so nothing caught it. → D5090, T1.
- **F3 (Rule, corrected after review round 1).** Both files have the same writers. `<project>.yaml` is itself the runs bucket's project document (`localcfg.HomeProject`, `KeyHome`; `engines` and `engine` are project keys), published and merged back by the policy stage (`publishDocument`, `recordProjectConfig`), and only operators can write either object (D4102: operators are trusted equally). The first draft said the repos file was the weaker one; that was wrong, and D5090 and D5092 were asked again on the right fact. What is left in favour of the local file: the publish, the efforts and the grade migration already live there. → D5090, D5092.
- **F4 (Rule).** D4138 (2026-12-12) let an agent's session run `engines set` and `use` through the managed step, as `rigor set`. With the home in the local file that needs a new gated write into the owner's config. → D5091 reverses it.
- **F5 (Exists).** `applySettingsEdit` refuses a local-file edit in an agent's session before any byte is written. One edit of one file through it gives the up-front refusal and closes #6785 with no new fence. → D5091, T1.
- **F6 (Exists, corrected after review round 1).** The shared refusal sentence runs past 140 characters and prints the path and the diff first, and a write that changes nothing returns before it. A command can refuse earlier with its own short line: the session mark is `settingsEditConditions`' `Agent`. → D5093.
- **F7 (Gap).** `runEnginesWrite` runs the managed step and the layer gate, and `--ask` exists only for them. An owner's write to the local file has neither (`craftEffortWrite` has none). → D5094.
- **F8 (Gap).** Under the hold, `withoutEngineEffort` turns an effort-only engine into an engine with no member; the node does not carry it back and `policyConfigDrift` reports `engines`. An engine with efforts and no model stays legal (D4633). The effort stage does not help today: `effortsOnto` (`update_effort_publish_stage.go`) patches only engines the node already holds. → D5095, T2.
- **F9 (Exists).** `update` already rewrites keys of the local file in a stage before the policy stage and reloads the run's config (`modelPricesStage`, `renameModelPriceKeys`), and already read a block from both files with the local one winning and cut it (`fileGrades`, `cutKey`). A new stage is registered in `internal/initflow` (`stage.go`, `groups.go`); `db9e716836` shows every file that forces. The policy stage caches its plan in the preview pass (`policyMigrateStage.forget`). → T3.
- **F10 (Gap).** A pick written by `engines use` never reached the node. The first `update` after the move publishes it, and the next run of each repository it names starts on that engine. → D5096.
- **F11 (Gap).** The spec left "once or every time" open. → D5092.
- **F12 (Gap).** Retiring the layer keys means the decoded fields go too, with their rows in `meta_layer.go`, `internal/config/scope.go` and `settingsLayerDefaultsBlocks`, and the pinned row count (`cfmRegistryRows`): `TestRegistryCoversEveryConfigField` wants a row per field, and `ValidateEngines` on the layer must not refuse a leftover block. The drop is in the tree, before the decode (`dropEngineCraftKeys`' place). → D5097, T4.
- **F13 (Wrong, in the code).** Messages name `defaults.engines` for what is read from the local config or the node: `runCraftModels` (`claude_gate.go`), the engine path in `recipes_skew.go`, `resolveEngine`'s refusal (`internal/runner/engine.go`), the two `model_grades.*` entries of `internal/config/lifted.go` (copied in `scripts/live-checks/check-912-lift-refusal_test.sh`), and the exemption tables in `root.go` (`managedExemptCommands`) and `report_exempt.go`. The lifted rows' `Home` is pinned (`wantLifted` in `lifted_test.go`, `TestLiftedRowsAreProjectOnly`) and copied into `schemas/settings.schema.json`; `docs/engines/wire.md` says it twice. → T6, T5.
- **F14 (Gap).** `publishedEngines` keeps an engine only the node holds, and `localcfg.NodeRemovals` has no engines list. So `engines rm` then `update` leaves the engine on the node. The spec puts it out of scope. → open item O1.
- **F15 (Rule).** Docs tests pin the layer keys: `TestDocsEnginesNamesTheCommands` wants `` `defaults.engines` `` and `` `defaults.engine` `` in `docs/repo-settings.md`. → T5.
- **F17 (Gap).** `engines set NAME --craft ...` replaces the engine whole (`TestEnginesSetWritesTheLayer`), and today the efforts survive it only because they sit in the other file. → D5099.
- **F18 (Gap, review round 1).** An agent may run `update` (CLAUDE.md), and an agent can edit the repos file. A move there would write model choices into the owner's config from an agent's session, against D5091. D5100 fences the session, not the file: what an agent wrote into either file the owner's next `update` publishes, with the printed lines as the notice, as for every project key today. → D5100.
- **F19 (Gap, review round 1).** A second machine that moves an older repos-file copy meets a published project file that already states the engine, and `publishDocument`'s merge has no common base for it (`configmerge.Merge3` conflicts). → D5098.
- **F20 (Rule, review round 2).** `localcfg.Parse` also runs `config.CraftEffortProblems`, which refuses an effort on a craft whose own model a provider serves (D4636). With model and effort in one file the rule now bites at the write, as D4636 meant; today the two files hide it. `TestCraftEffortEndToEnd`'s fixture sets exactly that pair. `localcfg.WriteConfigFile` runs no such check. → T1, D5101.
- **F21 (Gap, review round 2).** The policy stage refuses a catalog with a model no routing entry matches (`policyNodeForPublish`, `EngineRoutingProblems`). `engines set` never checked routing, so a repos file can hold such an engine while `update` passes today; moved, it would fail every `update`. → D5102.
- **F22 (Gap, review round 2).** The layer stage runs after the policy stage, caches its plan in the preview pass (`layerStage.forget`, which `reposMoveStage` calls), and seeds a missing local repos file from the published bytes, engines included (`layerPlan.effortAnswer` reads the published object for the same case). → T3.
- **F23 (Gap, review round 2).** Adding an engine is a loosening (`unknownWidening`), so `effortPublishStage.read` skips it under `--json` or with no terminal. → D5095.
- **F24 (Exists, review round 2).** `plugin/skills/working/reference/escalation.md` names `fugaro engines set NAME --strength N` as the project's. It stays true; no edit.
- **F25 (Gap, review round 3).** The `update` that failed in #6790 had already published the effort-only engine to the bucket's project file: `policyMigrateStage.Apply` calls `publishDocument` before it writes the node. So "the published file already holds the engine" is the normal state, and a rule that skipped such an engine would lose its models. → D5098, per member.
- **F26 (Gap, review round 3).** Moved engines are new drift. Where the node has moved past this machine's `policy_generation`, `publishPlanFor` takes the D854 branch, and `reseedPolicyKeys` has no case for `engines` or `engine`, so `update` fails on every rerun. `migratesTheNodesOwnMap` is the existing exception of that shape. → D5103.
- **F27 (Exists, review round 3).** `EngineRoutingProblems` reports an unrouted model once, at the first engine that names it. The table the publish judges by is `modelRoutingForPublish` after `routingForPublish`, not the local file's alone. → D5102.
- **F28 (Rule, review round 3).** `TestEveryStageReadGoesThroughTheLoader` and `TestConfigReadsGoThroughTheSeam` (`agentview_sources_test.go`) allow-list every function that parses or reads a config raw; `TestDocsRigorModesReconciliationCountsTheConfigManagementPin` counts the docs test files. `layerPlanFor` fails the run for a local repos file that does not parse. → T1, T3, T5.
- **F16 (Rule).** `update` is safe with runs in flight: a run resolved its engine at bootstrap from the node (`engineConfig`, `internal/runner/engine.go`), so the move and the publish change nothing it holds. The pick's line (D5096) is the one a later run meets.

## Decisions

| # | Question | Answer |
| --- | --- | --- |
| D5090 | An engine's one home (F1–F3) | **`<project>.yaml`**: `engines` and `engine`. Owner, 2026-12-25 (the recommendation); **asked again the same day after review round 1** corrected F3, and kept. Amends D4128's file and the engines plan's T7. Alternative declined: keep the repos file and merge at publish, which leaves an engine in two files. |
| D5091 | An agent's session (F4, F5) | **Refused up front**: `engines set`, `rm` and `use` write nothing. Owner, 2026-12-25 (the recommendation). **Reverses D4138.** Alternative declined: a managed-gate write into the local config. |
| D5092 | When `update` may move the keys (F3, F11) | **Whenever the repos file holds them.** Owner, 2026-12-25 (the recommendation), **amended after review round 1**: the first answer, once per machine with a marker, rested on the wrong F3 and is withdrawn; no marker exists. Alternative declined: the marker, which protects nothing. |
| D5093 | The refusal line (F6) | Resolution, **amended after review round 1**: each of the three commands checks the session mark first, before any read of a file or the cloud, and refuses with its own line of at most 140 characters that says to run it at the owner's terminal and that nothing was written. Acceptance 4 stands as the spec wrote it. |
| D5094 | `--ask` and the managed step on the three commands (F7) | Resolution: both go. The owner's write to their own file is gated by nothing today. No line in the no-prompt policy names them (checked: `docs/no-prompt-policy/`). |
| D5095 | An effort-only engine under the hold (F8, F23) | Resolution (amended in T2's review, 2026-12-25): `publishedEngines` leaves out an engine the file states with efforts alone while the hold stands, and `effortsOnto` adds or patches it when the hold lifts, so one `update` at a terminal publishes it. Under `--json` or with no terminal the effort stage skips a loosening, as it does today, and says so. A pick or an `extends` that names it is published as written; between the two stages the resolver does not know the name, as for any unpublished engine. |
| D5096 | A pick that starts to apply (F10) | Resolution, as the spec: it is published, and `update` prints one line naming `engine.default` and each repository or area entry it now publishes. No hold, no question. |
| D5097 | The retired layer keys (F12) | Resolution: `defaults.engines` and `defaults.engine` are cut from the tree before the decode, one `IgnoredKeyNote` per block naming the local key; the fields, the registry rows, the labels and the schema entries go. The file is never refused for them. |
| D5099 | A second `engines set` with `--craft` or `--extends` (F17) | Resolution: it replaces `engines.NAME` whole, efforts included, as the help says; the diff the write prints shows what went. A bare `--effort` or a bare `--strength` still changes only that. |
| D5098 | The merge rule of the move (F19, F25) | Resolution: by engine, then by member (description, extends, strength, each craft's model). A member `<project>.yaml` states wins; else the one the bucket's project file states (`infra.ProjectConfigObject`, read as `publishProjectOnce` reads it), written into the local file so the policy stage's merge meets equal values; else the repos file's. A value that lost is named. If the bucket read fails the move goes on and says the read failed. An effort or an `access` in the repos file's block is named and not moved. The pick merges the same way: `default`, each `repos` entry by repository, and `areas` whole when neither file states any (the list's order is the answer, D4135). The merged bytes must load with `localcfg.Parse`; if they do not, nothing moves and the loader's line is the warning. Before either file is written the stage dry-runs the project file's merge on the moved config, and waits with the cause when that merge would refuse. |
| D5100 | `update` in an agent's session (F18) | Resolution: the move does nothing there and prints one line saying the owner's `update` moves them. |
| D5101 | A local effort on a craft whose moved model a provider serves (F20) | Resolution: the move drops that effort from `<project>.yaml` and names it. A run would drop it anyway (D4636), and leaving the engine unmoved would keep #6790's state for good. |
| D5102 | A moved engine with a model no routing entry matches (F21) | Resolution: that engine stays in the repos file, with every engine that extends it and every pick that names it, and `update` prints one line naming the model and `fugaro routing`. The rest moves. Exception: where the published layer holds no engines, the file is replaced by that layer or loses both blocks whole, and the line reads `is only in the backup`; with nothing to cut, the file is left and the line reads `is not moved`. The table is the publish's own (`modelRoutingForPublish` after `routingForPublish`), and `EngineRoutingProblems` is asked again until it reports nothing, since it names a model once (F27). |
| D5103 | The moved engines and the generation refusal (F26) | Resolution, **amended by the owner 2026-12-25 after T3's review** (was: only when the moved engines are the only drift): on a machine whose `policy_generation` is behind the node, `update` patches only `engines` and `engine` onto the node as it stands, whenever the local config's differ from the node's, reruns included (`policyMigrationForIn`, the `workflow_images` branch's shape). "The local config" is the file as merged with the bucket's project file. Every other member of the node is untouched and still judged by D854. |

D5104–D5109 are reserved and unused.

## Open items

- **O1.** `engines rm` does not take an engine off the node (F14). Out of this spec; it wants its own issue.

## Open tensions

None.

## UNVERIFIED

- **U1.** Why the node does not carry back an engine with no member (F8). The likely cause is the database dropping an empty object. T2's test settles it against the fake; Check 1730 settles it live.
- **U3.** What a teammate still on 0.48.0 meets when they edit `defaults.engines` after the keys were cut: probably a merge conflict in the layer stage (`layerToWrite`). Read only, not run; T3's builder checks it and says what happens.
- **U2.** Whether any installation but the owner's holds engines in a repos file. Nothing in the repository can tell.
