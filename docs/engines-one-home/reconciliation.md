# Reconciliation: an engine has one home

Checked against `main` at `673b055b4d`, 2026-12-25. Where this disagrees with [spec.md](spec.md), this wins.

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
- **F3 (Rule).** The repos file is not the owner's alone: "Anyone holding objectAdmin on the runs bucket can write it" (`ParseProjectRepos`), and the layer stage writes the published file over the local one (`init_layer_stage.go`). `localcfg`'s shared copy drops `Engines` and `Engine` so a launcher cannot choose every teammate's models (D4130, D1628). A publish that read the repos file would reopen that. → D5090, D5092.
- **F4 (Rule).** D4138 (2026-12-12) let an agent's session run `engines set` and `use` through the managed step, as `rigor set`. With the home in the local file that needs a new gated write into the owner's config. → D5091 reverses it.
- **F5 (Exists).** `applySettingsEdit` refuses a local-file edit in an agent's session before any byte is written. One edit of one file through it gives the up-front refusal and closes #6785 with no new fence. → D5091, T1.
- **F6 (Rule).** The shared refusal sentence carries the path, the edit and the command, so it runs past 140 characters. The spec's acceptance 4 asks for 140. → D5093.
- **F7 (Gap).** `runEnginesWrite` runs the managed step and the layer gate, and `--ask` exists only for them. An owner's write to the local file has neither (`craftEffortWrite` has none). → D5094.
- **F8 (Gap).** Under the hold, `withoutEngineEffort` turns an effort-only engine into an engine with no member; the node does not carry it back and `policyConfigDrift` reports `engines`. After the move every engine written by the CLI has a model, but an engine with efforts and no model stays legal (D4633). → D5095, T2.
- **F9 (Exists).** `update` already moved a block from both files into engines and cut it from each (`fileGrades`, `settleGrades`). The engine move follows it: read raw YAML, the local file wins, cut after the write. → T3.
- **F10 (Gap).** A pick written by `engines use` never reached the node. The first `update` after the move publishes it, and the next run of each repository it names starts on that engine. → D5096.
- **F11 (Gap).** The spec left "once or every time" open. → D5092.
- **F12 (Gap).** Retiring the layer keys means the decoded fields go too: `TestRegistryCoversEveryConfigField` wants a row per field, and `ValidateEngines` on the layer must not refuse a leftover block. The drop is in the tree, before the decode (`dropEngineCraftKeys`' place). → D5097, T4.
- **F13 (Wrong, in the code).** Two launch messages name `defaults.engines.NAME.crafts...` for a model read from the local config (`runCraftModels` in `claude_gate.go`, the engine path in `recipes_skew.go`). → T4.
- **F14 (Gap).** `publishedEngines` keeps an engine only the node holds, and `localcfg.NodeRemovals` has no engines list. So `engines rm` then `update` leaves the engine on the node. The spec puts it out of scope. → open item O1.
- **F15 (Rule).** Docs tests pin the layer keys: `TestDocsEnginesNamesTheCommands` wants `` `defaults.engines` `` and `` `defaults.engine` `` in `docs/repo-settings.md`. → T5.
- **F17 (Gap).** `engines set NAME --craft ...` replaces the engine whole (`TestEnginesSetWritesTheLayer`), and today the efforts survive it only because they sit in the other file. → D5099.
- **F16 (Rule).** `update` is safe with runs in flight: a run resolved its engine at bootstrap from the node (`engineConfig`, `internal/runner/engine.go`), so the move and the publish change nothing it holds. The pick's line (D5096) is the one a later run meets.

## Decisions

| # | Question | Answer |
| --- | --- | --- |
| D5090 | An engine's one home (F1–F3) | **`<project>.yaml`**: `engines` and `engine`. Owner, 2026-12-25 (the recommendation). Amends D4128's file and the engines plan's T7. Alternative declined: keep the repos file and merge at publish, which leaves two files and the bucket path of F3. |
| D5091 | An agent's session (F4, F5) | **Refused up front**: `engines set`, `rm` and `use` write nothing. Owner, 2026-12-25 (the recommendation). **Reverses D4138.** Alternative declined: a managed-gate write into the local config. |
| D5092 | When `update` may move the keys (F3, F11) | **Once per machine.** Owner, 2026-12-25 (the recommendation). The first `update` or `setup` at the release moves what the file holds and records `engines_moved: true` in `<project>.yaml`, moved or not. After that the keys are only dropped with a note. The marker is this machine's: it is dropped from the shared copy with the engines. Alternatives declined: every update (reopens F3); never move, only name (an operator step). |
| D5093 | The refusal sentence (F6) | Resolution: the shared sentence of `applySettingsEdit`, unchanged. One line, the same every local write prints. Shortening it is every writer's change, not this one's. Acceptance 4's "140 characters" is dropped. |
| D5094 | `--ask` and the managed step on the three commands (F7) | Resolution: both go. The owner's write to their own file is gated by nothing today. No line in the no-prompt policy names them (checked: `docs/no-prompt-policy/`). |
| D5095 | An effort-only engine under the hold (F8) | Resolution: `publishedEngines` leaves out an engine the hold empties when the node holds none of that name. The effort stage publishes it. |
| D5096 | A pick that starts to apply (F10) | Resolution, as the spec: it is published, and `update` prints one line naming `engine.default` and each repository or area entry it now publishes. No hold, no question. |
| D5097 | The retired layer keys (F12) | Resolution: `defaults.engines` and `defaults.engine` are cut from the tree before the decode, one `IgnoredKeyNote` per block naming the local key; the fields, the registry rows, the labels and the schema entries go. The file is never refused for them. |
| D5099 | A second `engines set` with `--craft` or `--extends` (F17) | Resolution: it replaces `engines.NAME` whole, efforts included, as the help says; the diff the write prints shows what went. A bare `--effort` or a bare `--strength` still changes only that. |
| D5098 | The merge rule of the move | Resolution, as the spec: by engine, then by member (description, extends, strength, each craft's model); the local file's value wins and is named when the two differ. The pick merges by member; local `areas`, when stated, stand whole (the list's order is the answer, D4135). A merged catalog that breaks `ValidateEngines` moves nothing, with the rule's own line. |

## Open items

- **O1.** `engines rm` does not take an engine off the node (F14). Out of this spec; it wants its own issue.

## Open tensions

None.

## UNVERIFIED

- **U1.** Why the node does not carry back an engine with no member (F8). The likely cause is the database dropping an empty object. T2's test settles it against the fake; Check 1720 settles it live.
- **U2.** Whether any installation but the owner's holds engines in a repos file. Nothing in the repository can tell.
