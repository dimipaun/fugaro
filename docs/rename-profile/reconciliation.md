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
- **F2 Gap.** The project config is parsed strictly (`localcfg.Parse`), before any stage. `refuseUpdateBelowTheStamp` treats a config that does not load as no config, so an old key would also silently skip the version fence. `--check` and `--plan-only` read the file and may not write it → R2.
- **F3 Gap.** Publishing merges three texts: the last published one, this machine's and the bucket's. `checkProjectDocument` refuses the whole publish when the bucket's copy is invalid, and an old key makes it invalid. The repo settings merge does the same with `ParseProjectRepos`. Renaming only the local file therefore blocks the update → R2.
- **F4 Gap.** A repository whose `fugaro.yaml` does not parse is *unread* to `update` (`enrolledView`), and no stage may plan from one. `update` still succeeds, but refreshes none of that repository's jobs and images → D5490.
- **F5 Gap.** The credentials service reads the *default branch's* `fugaro.yaml` for a run's workflow secrets (`repoWorkflowSecrets`), once, while the run starts. A follow-up also reads its base branch's file. So the default branch has to be fixed before other branches → R3.
- **F6 Gap.** The policy step is not shape-free, so `ReadsVersion` is false for every node below 16. Between `brew upgrade` and `fugaro update`, every command that reads the policy is refused. That is the forced update the owner asked for → R4.
- **F7 Rule.** `fugaro settings --json` says `profile` in `layer` and `wins`, and `Profiles` as a group. CLAUDE.md bumps a format when a field is removed or retyped → D5491.
- **F8 Exists.** An installed console draws the new values without a release: `wins` is printed as text, and a group missing from `SETTINGS_GROUPS` is drawn after the known ones (`console/src/renderer/screens/projects.ts`).
- **F9 Wrong.** The spec's one-line refusals name one key. A file can hold several, and people would fix them one run at a time → R5.
- **F10 Gap.** `policyImageGate` is named in `version.go`'s comments and no longer exists. A job image of the release behind refuses the node itself, as the run starts (`unreadablePolicy`), as the spec says.
- **F11 Gap.** Live-check scripts write `fugaro.yaml` files and call `fugaro project profile`. Unrenamed, they would fail → task K1.
- **F12 Gap.** The word is all over the Go code for the kept cloud names too (`ProfileJob…`, `ClassProfileJob`, `LabelProfile`) → R6.

## Decisions

| # | Question | Answer (owner, 2026-12-29) |
| --- | --- | --- |
| D5492 | How deep does the rename go? | **The policy too.** Not the recommendation, which kept the policy's key as D4481 did. |
| D5493 | Compatibility? | **None; the update is forced.** First answered "new file versions, old ones still read", as recommended, then replaced by the owner the same day. |
| D5494 | The job half's name? | **`job_shape`.** Not the recommendation (`job_size`). |
| D5490 | May `update` read the old names in a repository's `fugaro.yaml`, to plan only? | **No, refuse everywhere.** Not the recommendation. Such a repository needs a second `fugaro update` after its file is fixed. |
| D5491 | How does `profile` change in `settings --json`? | **Renamed, with no version bump.** As recommended: a bump would blank the settings panel of every installed console. |

## Resolutions

- **R1.** Same window as every earlier policy bump, named by `update`'s existing in-flight line. The spec's "not affected" becomes: its record, ledger and counters are not touched; a model call or a proxied git call may be refused until the service is moved.
- **R2.** The project config and the repo settings are renamed as text, wherever `update` or `setup` reads one: this machine's file, the bucket's copy and the merge base. The rename happens in memory first, so the version fence, `--check` and `--plan-only` work; the file is written only where `rewriteLocalBudgetMode` writes today, with a backup and one printed line. A document holding both the old and the new key is refused, naming both. No other command renames: it refuses and says `run fugaro update`.
- **R3.** `update`'s list and the release notes say: fix the default branch first, then open branches, then run `fugaro update` again.
- **R4.** The refusal is the existing `CLISkewCarried` sentence, which already names `fugaro update`.
- **R5.** A `fugaro.yaml` with old keys is refused with one problem per key, all of them at once, each at its own line.
- **R6.** Identifiers for the two renamed things are renamed. Identifiers for the kept cloud names stay: `ProfileJob…`, `ClassProfileJob`, `LabelProfile`, `ProfileJobAxis` and the `profile` member of `internal/identitywire`. A naming test holds the split.
- **R7.** Go names: `config.Profile` becomes `config.Template`, `Workflow.Profile` and `Config.Profile` become `Template`, `ProjectRepos.Profiles` and `DefaultProfile` become `Templates` and `DefaultTemplate`. `config.JobProfile` becomes `config.JobShape`, `Workflow.JobProfile` becomes `JobShape`, `projectpolicy.Profile`, `Policy.Profiles` and `ProfileFor` become `JobShape`, `JobShapes` and `JobShapeFor`, and `localcfg.Config.Profiles` becomes `JobShapes`.
- **R8.** None of this may be released in part: a release is cut only with P1, T1, S1 and U1 all on `main`.

## Open tensions

- D5490 against CLAUDE.md's "`fugaro update` is the whole upgrade". The owner accepted that a repository's own file is edited by hand. The release notes say so.

## Open items

None.

## UNVERIFIED

- U1. That `update` leaves an unread repository's published workflow mapping, jobs and images exactly as they were, in every stage. The code read says so stage by stage (`forgeDefaultUsers`, `retireRootsOf`, `recheck`), not as a whole. U1's test settles it.
- U2. How long the service's window (F1) lasts, and whether every refused call is retried by the agent. Check 1820 shows it.
