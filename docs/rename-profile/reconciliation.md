# Nothing is called a "profile": reconciliation

`spec.md` as amended here; where they disagree, this wins. Checked against `origin/main` at `2e425cbe7f`, 2026-12-29.

One capability, so no capability map: neither half can ship without the other and the forced update.

## Assumptions

- A1. "Forced" means the existing required-CLI stamp plus the refusal of old names. Nothing new makes a person run `fugaro update`.
- A2. "No release reads both names" is about what a run or a command acts on. `fugaro update` must still recognise an old key in the project's own three documents in order to rename it (F2, F3).
- A3. Names people chose for their own templates and job shapes do not change.

## What the repository already has

| Spec concept | What the repository has |
| --- | --- |
| Rewriting a word in the local config before the first stage | `rewriteLocalBudgetMode` (`internal/cli/update_budget_off.go`): spliced, backed up, printed |
| Moving the repo settings | `reposMoveStage` (`internal/cli/update_repos_move.go`), `stripTheLayerFirst` |
| Moving the policy in place | `migrators` and `migrateV14ToV15` (`internal/projectpolicy/migrate.go`) |
| Forcing members to upgrade | the `version-stamp` stage, `config/policy/required_cli` |
| A retired command that names its successor | `newRetiredInitCmd` (`internal/cli/retired.go`) |
| "job profile" in `fugaro settings` | already `job_profiles.*`, while the file says `profiles:` |

## Findings

- **F1 Wrong.** The spec says a run past its start is not affected. The credentials service reads the policy on every call, and the service of the release behind refuses a version-16 node until its own stage applies. A running cascade or proxied Bitbucket run can have calls refused in that window. Every earlier version bump had the same window, and `update` already names it (`credentialsWindowOpens`) → R1.
- **F2 Wrong.** The spec expects an old `profiles:` in the project config to be refused. It is dropped with a warning: `localcfg.Load` sets aside a top-level key it does not know (`setAsideUnknown`), and the bucket's copy is read the same way (`withoutUnknownKeys` in `checkProjectDocument`). The project would silently have no job shapes, and the update would deploy and publish that. Writing the file back also restores the dropped key (`splitForWrite`, `withBaseUnknownKeys`) → R9.
- **F3 Gap.** The file is loaded before any stage, by the version fence (`refuseUpdateBelowTheStamp`, which takes a config that does not load as no config and lets the run pass), by the pin and by `localLayer`. `--check` and `--plan-only` read it and may not write. Publishing also reads the bucket's copy and the last published one, and skips the write when nothing differs. An old repo-settings copy is refused (`ParseProjectRepos`) → R2.
- **F4 Gap.** A repository whose `fugaro.yaml` does not parse is *unread* to `update` (`enrolledView`), and no stage may plan from one. `update` still succeeds, but refreshes none of that repository's jobs and images → D5490.
- **F5 Gap.** The credentials service reads the *default branch's* `fugaro.yaml` for a run's workflow secrets (`repoWorkflowSecrets`), once, while the run starts. A follow-up also reads its base branch's file. So the default branch has to be fixed before other branches → R3.
- **F6 Gap.** The policy step is not shape-free, so `ReadsVersion` is false for every node below 16. Between `brew upgrade` and `fugaro update`, every command that reads the policy is refused. That is the forced update the owner asked for → R4.
- **F7 Rule.** `fugaro settings --json` says `profile` in `layer` and `wins`, and `Profiles` as a group. CLAUDE.md bumps a format when a field is removed or retyped → D5491.
- **F8 Exists.** An installed console draws the new values without a release: `wins` is printed as text, and a group missing from `SETTINGS_GROUPS` is drawn after the known ones (`console/src/renderer/screens/projects.ts`).
- **F9 Wrong.** The spec's one-line refusals name one key. A file can hold several, and people would fix them one run at a time → R5.
- **F10 Gap.** `policyImageGate` is named in `version.go`'s comments and no longer exists. A job image of the release behind refuses the node itself, as the run starts (`unreadablePolicy`), as the spec says.
- **F11 Gap.** Live-check scripts write `fugaro.yaml` files and call `fugaro project profile`. Unrenamed, they would fail → task K1.
- **F12 Gap.** The word is all over the Go code for the kept cloud names too (`ProfileJob…`, `ClassProfileJob`, `LabelProfile`) → R6.
- **F13 Wrong.** The spec says an agent's session may run all of the update on a managed project. It cannot publish the project config or the repo settings (`publishProjectConfig`, `layerStage.Apply`) → D5495.
- **F14 Gap.** A person whose role cannot converge gets `runUpdateMachineOnly`, which touches only the plugin and the login unit. Their config would stay on the old name while every command says to run `fugaro update` → R10.
- **F15 Gap.** `enginesMoveStage.publishedNode` runs before the policy stage and decodes strictly, so it would refuse a version-15 node → R11.
- **F16 Gap.** `fugaro config rollback` and `restore` can bring back a document from before the rename, where "run fugaro update" is the wrong advice → R12.
- **F17 Gap.** Not only a paused run keeps its copy of the repo settings: any stored task that is started again does (`createTask` takes `have.ProjectLayer`) → R13.
- **F18 Gap.** The config is read again from disk many times after the door (`loadInitConfig`, `readReposFile`, `projectOurs`, `withMemoryChanges`, which ignores a failed load), so one rename at the door is not enough → R2.
- **F19 Gap.** A machine with no local config, in a checkout, reads the published config through `takeCheckoutInstallation` and `parseProjectDoc`. While the bucket is old it would be told to run the command it is running → R2.
- **F20 Gap.** Repo settings with no recorded generation go through `publishedLayerRefusal`, which advises a rollback → R12.
- **F21 Gap.** `config show` names its always-present keys in strings (`ensure("profile")`), which neither the compiler nor a search for a field name finds → T1.
- **F22 Gap.** The project config is published before the policy is raised and the required CLI stamped. If the update stops in between, someone still on 0.52 reads the new config as having no job shapes, and their own `update` or publish would drop them. The update lease covers the normal case; the release notes cover a stopped one (After-deploy steps, 2).
- **F23 Gap.** An installation from before 0.45.0 still has the repo settings under their old name, and `moveObject` merges that raw text → U1 covers `update_repos_move.go`.

## Decisions

| # | Question | Answer (owner, 2026-12-29) |
| --- | --- | --- |
| D5492 | How deep does the rename go? | **The policy too.** Not the recommendation, which kept the policy's key as D4481 did. |
| D5493 | Compatibility? | **None; the update is forced.** First answered "new file versions, old ones still read", as recommended, then replaced by the owner the same day. |
| D5494 | The job half's name? | **`job_shape`.** Not the recommendation (`job_size`). |
| D5490 | May `update` read the old names in a repository's `fugaro.yaml`, to plan only? | **No, refuse everywhere.** Not the recommendation. Such a repository needs a second `fugaro update` after its file is fixed. |
| D5491 | How does `profile` change in `settings --json`? | **Renamed, with no version bump.** As recommended: a bump would blank the settings panel of every installed console. |
| D5495 | May an agent's session publish the two documents when only the keys are renamed? | **No, the owner's terminal only.** Not the recommendation. An agent's update stops before changing anything while a published document has an old key, and says to run `fugaro update` in your own terminal. |
| D5496 | An update that stops before the policy is raised leaves F22's window open. Warn, or change the order? | **Warn in the release notes** (2026-12-29). As recommended: the window is short, and a rerun closes it. |
| D5497 | Should resume and `--retry` read the project's current settings, so that a run stored before the update survives it (R13)? | **No, keep the plan** (2026-12-29). Not the recommendation. Such a task is launched again. |
| D5498 | A key changed both here and in a bucket on the old names has no way out: `update` says `config pull`, which refuses old names. Should `config pull` read them? | **Yes, let `config pull` read them** (2026-12-30). As recommended. It publishes nothing; the next `update` does. A coding agent's session is still refused. |

## Resolutions

- **R1.** Same window as every earlier policy bump, named by `update`'s existing in-flight line. The spec's "not affected" becomes: its record, ledger and counters are not touched; a model call or a proxied git call may be refused until the service is moved.
- **R2.** `update`, `setup` and `restore` rename the project config and the repo settings as text, in three places:
  - **On read.** One switch, on for these three commands, `budget kill` and the owner's `config pull` (D5498), makes `localcfg`'s read of the config, the read of the repo settings file, and the reads of the two published documents rename in memory. Every later read in the command gets the new names, so the fence, `--check`, `--plan-only`, the pin and a checkout with no local config all work. For every other command the switch is off and an old key is refused.
  - **On disk.** After the fence and before the pin, with a backup and one printed line.
  - **On publish.** "Is there anything to publish" compares with the bucket's **original** bytes, so the renamed document is written.

  The repo settings' executable gate is not skipped: both sides are renamed, then the unchanged `executableChanges` compares them. A document holding both keys is refused, naming both and the file or bucket object to edit; for a published one it names `fugaro config rollback`.
- **R3.** `update`'s list and the release notes say: fix the default branch first, then open branches, then run `fugaro update` again.
- **R4.** The refusal is the existing `CLISkewCarried` sentence, which already names `fugaro update`.
- **R5.** A `fugaro.yaml` with old keys is refused with one problem per key, all of them at once, each at its own line.
- **R6.** Identifiers for the two renamed things are renamed. Identifiers for the kept cloud names stay: `ProfileJob…`, `ClassProfileJob`, `LabelProfile`, `ProfileJobAxis` and the `profile` member of `internal/identitywire`. A naming test holds the split.
- **R7.** Go names: `config.Profile` becomes `config.Template`, `Workflow.Profile` and `Config.Profile` become `Template`, `ProjectRepos.Profiles` and `DefaultProfile` become `Templates` and `DefaultTemplate`. `config.JobProfile` becomes `config.JobShape`, `Workflow.JobProfile` becomes `JobShape`, `projectpolicy.Profile`, `Policy.Profiles` and `ProfileFor` become `JobShape`, `JobShapes` and `JobShapeFor`, and `localcfg.Config.Profiles` becomes `JobShapes`.
- **R8.** None of this may be released in part: a release is cut only with P1, T1, S1, U1 and U2 all on `main`. U2 is needed because with U1 alone a machine with no repo settings file needs two updates, an unpublished executable change over an old bucket leaves no way out, and an update that stopped early leaves the per-repository copies on the old names (#7496).
- **R9.** `profiles` is refused by name in the project config, never set aside and never cut. `retiredTopLevel` names it, `withoutUnknownKeys` keeps it for the parse to refuse, and `splitForWrite` and `withBaseUnknownKeys` never carry it back. **`retiredProjectKey` does not name it:** that predicate cuts a key in silence, so a rollback or a merge would publish a config with no job shapes.
- **R10.** The machine-only path renames this machine's two files too. So does an agent's session once the published documents are already renamed: the files are this machine's own, as for `rewriteLocalBudgetMode`.
- **R11.** Every read of the policy node that `update` makes before its policy stage carries the node forward (`DecodeCarriedForward`).
- **R12.** `restore` renames like `update`. `config rollback` to a generation of either document with an old key is refused: `generation N is from before the rename: choose a later one`. When no later one exists the way out is `fugaro update`, and the messages that advise a rollback over an old key say that instead.
- **R13.** A task stored before the update and started after it ends `config_invalid` if its repo settings hold an old key, and is launched again. The spec accepts this for paused runs; it holds for every stored task.
- **R14.** The merge base is history, not a config in use: `cfgSession.base` and the publish's own base read always rename it in memory, in every command. The rename sits in `cfgSession.base` and `readBaseGeneration`, never in `cfgReadGeneration`, which `config rollback` reads through (R12). Otherwise a second machine sees both keys added on both sides, and a one-sided change becomes a conflict.
- **R15.** The agent's check of the published documents reads the default bucket of the GCP project, never the file's own `bucket_url`, which the agent can edit (as `readAgentView` does).

## Open tensions

- D5490 against CLAUDE.md's "`fugaro update` is the whole upgrade". The owner accepted that a repository's own file is edited by hand. The release notes say so.
- D5495 against CLAUDE.md's "an agent may run it: on a managed project every stage of it runs in that session". For this release it does not. The release notes say so.
- D5497 against CLAUDE.md's "safe while runs are in flight". A run paused before the update is refused on resume and is launched again. The release notes say so.

## Open items

None.

## UNVERIFIED

- U1. That `update` leaves an unread repository's published workflow mapping, jobs and images exactly as they were, in every stage. The code read says so stage by stage (`forgeDefaultUsers`, `retireRootsOf`, `recheck`), not as a whole. U1's test settles it.
- U2. How long the service's window (F1) lasts, and whether every refused call is retried by the agent. Check 1820 shows it.
