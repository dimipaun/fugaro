# Nothing is called a "profile": implementation plan

Builds [spec.md](spec.md) as amended by [reconciliation.md](reconciliation.md). Nothing is implemented. **No task is approved; each needs the owner's explicit go.**

Shaped by: the policy is renamed too (D5492), no compatibility (D5493), `job_shape` (D5494), old names refused everywhere, `update`'s read of a repository included (D5490), no version bump for `settings --json` (D5491), and no publish from an agent's session (D5495).

## Conventions

- CLAUDE.md and `.claude/rules/` hold. A new test file in `internal/cli` carries its `//fugaro:labels`.
- Always: name the tests run, never a whole package. Regenerate the CLI reference with `go run ./ee/clidoc` in the change that alters a command.
- Ask first: a new behaviour beyond the rename.
- Never: rename a kept cloud name (R6), edit `.github/workflows/`, rewrite a historical spec or release note, or change a test's meaning while renaming its fixture.
- P1, T1 and S1 are wide because a renamed key or type forces its edits together. Each is mechanical outside the files listed first.

## Global constraints and review focus

- Old key, command or flag: refused, and the message names the new one, in at most about 140 characters.
- An old key is never read as an empty block: no reader may see "no job shapes" where the document says `profiles`.
- A user-made template or job-shape name is never changed.
- Review focus, each with the task that pins it: a template or job shape a person named `profiles` or `profile` (H1); a comment or a string value holding the word (H1); a file with both keys (H1, U1); a config with no `profiles:` (U1); an old key dropped as unknown, or carried back by a write (S1, U1); the bucket's copy still old while the local file is new, and the reverse (U2); a file with several old keys (T1, S1).

## Slices and tasks

### Slice A: groundwork, inert alone

### H1: rename a top-level key in a YAML text
- Acceptance: `RenameKey` renames one top-level key and changes no other byte. It leaves nested keys, values and comments alone, does nothing when the key is absent, and errors when both keys are present.
- Files: internal/yamledit/rename.go (new), internal/yamledit/rename_test.go (new)
- Reuses: the splice style and `ErrUnreadable` of `internal/yamledit/yamledit.go`.
- Interfaces: produces `func RenameKey(src []byte, from, to string) ([]byte, error)`; `Changed` tells whether it did anything.
- Tests: `TestRenameKey` (table: comment, flow mapping, quoted key, nested same name, absent, both present).
- Command: `go test ./internal/yamledit/ -run TestRenameKey -count=1`
- Red step: `TestRenameKey` does not compile, because `RenameKey` does not exist.
- Depends on: none.
- Commit: `yamledit: rename a top-level key in place`
- Reviewer tier: standard

### C1: the console's settings groups say Templates
- Acceptance: the settings screen draws a `Templates` group in the place `Profiles` had, draws `wins: template`, and still draws a `Profiles` group from an older CLI, after the known ones.
- Files: console/src/renderer/screens/projects.ts, console/src/renderer/screens/accountkeys.ts (a comment), console/docs/json-contract.md, console/test/unit/projects.test.ts
- Reuses: `SETTINGS_GROUPS`.
- Interfaces: consumes the group name `Templates` and layer value `template` (D5491).
- Tests: two cases in the settings-group tests: a new CLI's document and an old one's.
- Command: `cd console && npm run typecheck && npm run test:unit -- --maxWorkers=2 projects`
- Red step: the new document's `Templates` group is drawn after `This machine`.
- Depends on: none.
- Commit: `console: the settings group is Templates`
- Reviewer tier: standard

### P1: the policy's member is `job_shapes`, version 16
- Acceptance: a version-15 node migrates to 16 with `profiles` renamed `job_shapes` and every other byte kept; a node with no `profiles` moves its number only; a version-16 node that holds `profiles` is refused naming `job_shapes`; `ReadsVersion(15)` is false; the engines move reads a version-15 node.
- Files: internal/projectpolicy/version.go (`VersionSince[16]` is the next release to be cut, `0.53.0` when this was written), docs/release.md (its list of policy versions), docs/repo-settings.md and internal/cli/docs_project_layer_test.go (the pinned sentence that names the policy's version), internal/cli/update_in_flight.go (`profileProviderGoes` hands the raw node to `RemoveRetiredProfileKeys`: carry it forward first, or the in-flight warning is lost), internal/projectpolicy/migrate.go, internal/projectpolicy/policy.go, internal/projectpolicy/migrate_test.go, internal/projectpolicy/version_test.go, internal/cli/project_cmd.go (`project policy show`), internal/cli/update_engines_move.go (R11: `publishedNode` alone; `repo_images_retire.go` and `update_effort_publish_stage.go` skip an older node on purpose, so leave them); and every test and fixture that writes a policy node's `"profiles"`, among those `git grep -lE '"profiles\\?"' -- internal ee` lists. **Only policy nodes change.** The same grep finds the project config and the repo settings, which are T1's and S1's and would be switched off with no compile error: leave `internal/config/`, `project_profile.go`, `project_repos_set.go`, `unadmitted_repos.go`, `settings_read.go`, `settings_write.go` and `update_profile_keys.go` alone. `internal/projectpolicy/testdata/policy-v3-hand-edited.json` keeps the old key: it is an old node.
- Reuses: `migrateV14ToV15`, `memberBytes`, `writeVersionField`.
- Interfaces: produces the wire member `job_shapes` and `Version = 16`. Go identifiers stay until S1.
- Tests: `TestMigrateV15ToV16RenamesProfiles`, `TestVersion16RefusesProfiles`, `TestEnginesMoveReadsAVersion15Node`, `TestProfileProviderGoesOnAVersion15Node`, and the existing `TestEveryOlderVersionHasAMigratorOrARefusal`, `TestVersionSinceCoversEveryVersion`, `TestShapeFreeStepsOnlyMoveTheNumber`.
- Command: `go test ./internal/projectpolicy/ -count=1 && go vet ./... && go test ./internal/cli/ -run 'Docs|EnginesMoveReadsAVersion15Node|ProfileProviderGoes' -count=1`, then the renamed tests in `internal/cli`, `internal/credsvc`, `internal/runner`, `internal/infra` and `ee/ab` by name.
- Red step: `TestMigrateV15ToV16RenamesProfiles` gets version 15 back.
- Depends on: none.
- Commit: `policy: version 16 says job_shapes`
- Reviewer tier: opus, with a mandatory independent review: the credentials service admits runs from this node.

### Slice B: the two names

### T1: the workflow template
- Acceptance: `fugaro.yaml` reads `template` and `workflows.<n>.template`; the repo settings read `templates` and `default_template`; each old key is refused as R5 says; `fugaro config init --template` writes `template:`, and `--profile` is refused naming it; `settings` keys, `--layer`, scopes and the group say template.
- Files: internal/config/config.go, internal/config/layer.go, internal/config/resolve.go, internal/config/scope.go, internal/config/validate.go, internal/config/retired.go, internal/settings/registry.go, internal/settings/meta.go, internal/settings/meta_layer.go, internal/cli/config_init.go, internal/cli/run_layer.go, internal/cli/config_show.go (F21: `ensure("profile")` and `".profile"`), internal/cli/settings_read.go, internal/cli/settings_write.go, schemas/fugaro.schema.json, schemas/project-repos.schema.json, schemas/settings.schema.json, schemas/schemas_test.go, plugin/skills/setup/SKILL.md, plugin/skills/setup/reference/discovery.md, plugin/skills/setup/reference/decisions.md, docs/repo-settings.md (its scope table and pinned sentences), website/content/cli-reference.md and scripts/live-checks/lib/fugaro-surface.tsv (generated); every fixture `grep -rlE '^ *(profile|profiles|default_profile):' testdata` lists, 34 files, where the project config's `profiles:` waits for S1; every inline fixture `git grep -lE '[{ ]profile: ' -- internal ee schemas plugin` lists that is a workflow or repo-settings key; an invalid fixture must still fail for its own reason and not for the old key; then every caller, test and fixture the compiler and `git grep -lE 'default_profile|InProfile|LayerProfile|SourceProfile|GroupProfiles|layer\.profiles' -- internal ee schemas testdata plugin` name.
- Reuses: `yamlProblems`' line numbers in `internal/config/config.go`; `newRetiredInitCmd`'s pattern for the flag.
- Interfaces: produces the names of R7's first sentence.
- Tests: `TestOldTemplateKeysAreRefusedByName` (config: every key at once), `TestOldRepoSettingsKeysAreRefusedByName`, `TestConfigInitProfileFlagNamesTemplate`, `TestInvalidRepoSettingsFixturesFailForTheirOwnReason`, `TestConfigShowNamesTemplate`, `TestEveryConsumerResolvesTheSameBytes`, the Docs filter.
- Command: `go vet ./... && go test ./internal/config/ ./internal/settings/ ./schemas/ -count=1 && go test ./internal/cli/ -run 'OldRepoSettings|ConfigInit|ConfigShow|EveryConsumer|Docs' -count=1 && go test ./scripts -run TestLiveCheckCLISurface -count=1`
- Red step: `TestOldTemplateKeysAreRefusedByName` parses the old file without a problem.
- Depends on: P1 (shared files: `internal/cli/project_cmd.go`, `ee/ab/launch_test.go` and the `internal/credsvc` and `internal/runner` policy fixtures).
- Commit: `config: a workflow starts from a template`
- Reviewer tier: standard

### S1: the job shape
- Acceptance: `workflows.<n>.job_shape` and the project config's `job_shapes` are read, and the old keys are refused by name, the project config's saying `run fugaro update`, through `localcfg.Load` and through the bucket's read, never set aside as unknown; no write puts `profiles` back; a rollback of either document to an old generation is refused as R12 says; `retiredProjectKey` is unchanged (R9); `config pull`, `status` and `diff` over an old file say `run fugaro update`, not "no project selected"; `fugaro project job-shape ls, show, add, set, rm` work; `fugaro project profile` with any arguments exits 1 naming the new command; `--job-shape` replaces `--job-profile`, which is refused by name; `settings` keys are `job_shapes.*`; R7's second sentence holds.
- Files: internal/config/config.go, internal/config/validate.go, internal/config/scope.go, internal/config/claude_accounts.go, internal/localcfg/localcfg.go, internal/localcfg/configfile.go and internal/cli/projectcfg_publish.go (R9), internal/projectpolicy/policy.go, internal/projectpolicy/profiles.go (renamed jobshapes.go), internal/cli/project_profile.go (renamed project_job_shape.go), internal/cli/project_repos_set.go, internal/cli/unadmitted_repos.go, internal/cli/update_profile_keys.go, internal/cli/settings_read.go, internal/cli/settings_write.go, internal/cli/config_rollback.go (R12), internal/cli/project.go (`selectedProjectConfigReadOnly` drops the load error), internal/cli/config_status.go, internal/cli/retired.go, internal/runner/project.go, internal/runner/memory.go, internal/infra/spec.go, internal/settings/registry.go, internal/settings/meta_workflows.go, schemas/fugaro.schema.json, schemas/settings.schema.json, plugin/skills/setup/reference/discovery.md ("Machine size", which also wrongly calls it a repo-settings setting), plugin/skills/setup/reference/services-and-images.md, plugin/skills/working/reference/review.md, plugin/setup_skill_test.go, website/content/cli-reference.md and scripts/live-checks/lib/fugaro-surface.tsv (generated); then every caller, test, message and fixture the compiler and `git grep -lE 'job.profile|JobProfile|project profile|profiles:' -- internal ee schemas testdata plugin` name.
- Reuses: `newRetiredInitCmd`.
- Interfaces: consumes P1's member and T1's refusal; produces the names of R7's second sentence.
- Tests: `TestOldJobProfileKeyIsRefusedByName`, `TestOldProjectConfigProfilesSaysRunUpdate` (through `Load`), `TestOldBucketProjectConfigIsRefused`, `TestWriteConfigFileNeverCarriesProfiles`, `TestRollbackBeforeTheRenameIsRefused` (both documents), `TestConfigPullOverAnOldFileSaysRunUpdate`, `TestRetiredProjectProfileNamesJobShape`, `TestJobProfileFlagNamesJobShape`, and the renamed `project_job_shape_test.go`.
- Command: `go vet ./... && go test ./internal/config/ ./internal/localcfg/ ./internal/projectpolicy/ ./internal/settings/ ./schemas/ ./plugin/ -count=1 && go test ./internal/cli/ -run 'JobShape|ProjectProfile|JobProfileFlag|OldBucketProjectConfig|RollbackBeforeTheRename|ConfigPullOverAnOldFile|Laconic|Docs' -count=1 && go test ./scripts -run TestLiveCheckCLISurface -count=1`
- Red step: `TestOldJobProfileKeyIsRefusedByName` parses the old file without a problem.
- Depends on: T1 (one refusal mechanism, and shared files: `config.go`, `scope.go`, `registry.go`, the schemas, the skills).
- Commit: `project job-shape: a job's CPU and memory is its shape`
- Reviewer tier: opus, with a mandatory independent review: admission and the credentials service's scope read these names.

### Slice C: the upgrade

### U1: `fugaro update` renames this machine's files
- Acceptance: the project config and the repo settings on this machine are renamed after the version fence and before the pin, with a backup, one line each, and no old key left; a second run writes nothing. `--check` and `--plan-only` succeed and write nothing. The fence still refuses an older binary when the file holds an old key. A person whose role cannot converge gets their files renamed. An agent's session stops before any change, naming the owner's terminal, while a published document has an old key or cannot be read; once none has, it renames this machine's files. This rule comes before the machine-only path: an agent whose person cannot converge also stops, and is told that someone who can converge runs the update. An installation still on the repo settings' old file name (before 0.45.0) updates too. A file with both keys is refused as R2 says. `restore` renames too. The pin accepts old published documents in memory; a second machine whose merge base is old and whose teammate changed one shape updates and pulls with no conflict (R14). A checkout with no local config updates while the bucket is old (F19). Repo settings with no recorded generation, against an old published copy, update (F20). Outside `update`, `setup` and `restore` an old key is still refused.
- Files: internal/cli/update_rename_profiles.go (new), internal/cli/update_rename_profiles_test.go (new), internal/cli/init.go, internal/cli/update.go, internal/cli/update_stamp_guard.go, internal/cli/update_pin.go, internal/cli/update_check.go, internal/cli/init_stages.go, internal/cli/restore.go, internal/localcfg/configfile.go and internal/localcfg/localcfg.go (the switch, R2), internal/cli/project.go, internal/cli/init_install.go, internal/cli/init_inputs.go, internal/cli/sharedcfg.go, internal/cli/agentview.go (R15), internal/cli/config_status.go (R14), internal/cli/update_layer_routing.go (F20), internal/cli/update_repos_move.go (F23). Past five because each is a place that reads one of the two documents before a stage runs (F3, F14, F18, F19).
- Reuses: H1's `RenameKey`, `backupConfigFile`, `localcfg.WriteConfigFile` (safe after S1's R9), the shape of `rewriteLocalBudgetMode`.
- Interfaces: consumes H1, T1, S1. Produces `func renamedProjectConfig(data []byte) (out []byte, changed bool, err error)` and `func renamedReposSettings(data []byte) (out []byte, changed bool, err error)`, and the switch of R2, off by default, which U2 calls.
- Tests: `TestUpdateRenamesThisMachinesFiles`, `TestUpdateRenamesOnce`, `TestUpdateCheckReadsOldNamesAndWritesNothing`, `TestStampGuardReadsAnOldConfig`, `TestMachineOnlyUpdateRenames`, `TestAgentUpdateStopsOnOldPublishedNames`, `TestAgentUpdateRenamesLocalFilesOnceThePublishedOnesAre`, `TestRestoreRenames`, `TestPinAcceptsOldPublishedDocuments`, `TestPullWithAnOldMergeBaseHasNoConflict`, `TestUpdateFromACheckoutWithAnOldBucket`, `TestUpdateUnrecordedRepoSettingsOldBucket`, `TestOtherCommandsStillRefuseOldNames`, `TestAgentCheckIgnoresTheFilesBucketURL`, `TestAgentUpdateStopsBeforeTheMachineOnlyPath`, `TestUpdateRenamesUnderTheOldRepoSettingsName`.
- Command: `go test ./internal/cli/ -run 'UpdateRenames|UpdateCheckReadsOldNames|StampGuardReads|MachineOnlyUpdateRenames|AgentUpdate|RestoreRenames|PinAcceptsOld|PullWithAnOldMergeBase|UpdateFromACheckout|UpdateUnrecorded|OtherCommandsStillRefuse|AgentCheckIgnores' -count=1`
- Red step: `TestUpdateRenamesThisMachinesFiles` stops at the config load.
- Depends on: H1 (it calls `RenameKey`), S1 (the readers must refuse the old names before the update can be proved to clear them).
- Commit: `update: rename profiles in this machine's files`
- Reviewer tier: opus, with a mandatory independent review: it touches the version fence and the agent's refusal.

### U2: `fugaro update` publishes the renamed documents
- Acceptance: an installation at 0.52.0 with templates and two job shapes converges in one `fugaro update`: the bytes in the bucket hold only the new keys, both job shapes are still deployed and published, and a second update writes nothing. It converges when the bucket's copy is old and the local file new, the reverse, and when the merge base is old. The repo settings publish needs no flag when only the keys change, and still needs one when a command changes with them (R2: both sides renamed, the gate itself unchanged). The next release's notes hold the `### For operators` entry: run `fugaro update` in your own terminal, then rename the keys in each repository's `fugaro.yaml` it lists. A repository on old names is listed with every line to change, and its published mapping, jobs and images are unchanged. The in-flight line names stored tasks (R13).
- Files: internal/cli/projectcfg_publish.go, internal/cli/config_publish.go, internal/cli/config_publish_managed.go, internal/cli/init_layer_stage.go, internal/cli/update_layer_routing.go, internal/cli/update_repos_read.go, internal/cli/update_in_flight.go, internal/cli/update_in_flight_test.go, internal/cli/update_publish_renamed_test.go (new), internal/cli/update_engines_move.go (`publishedProject` answers nothing, in silence, for a document it cannot parse), docs/design/update-in-flight.md, docs/releases/v0.53.0.md (or the next release to be cut). Past five because the two documents have separate publish paths.
- Reuses: U1's two functions; `credentialsWindowOpens`; the unread reason of `enrolledView`.
- Interfaces: consumes U1 and P1.
- Tests: `TestUpdateConvergesFrom052Profiles`, `TestPublishOverAnOldBucketCopy` (asserts the bucket's bytes), `TestPublishWithAnOldMergeBase`, `TestRepoSettingsRenameNeedsNoExecutableFlag`, `TestRepoSettingsRenameWithACommandChangeIsRefused`, `TestEnginesMoveReadsAnOldPublishedConfig`, `TestUpdateListsRepositoriesOnOldNames`, `TestUpdateLeavesAnUnreadRepositoryAsItWas`, `TestUpdateLeavesARunInFlightRunning` (extended).
- Command: `go test ./internal/cli/ -run 'ConvergesFrom052Profiles|PublishOverAnOldBucketCopy|PublishWithAnOldMergeBase|RepoSettingsRename|EnginesMoveReadsAnOldPublished|UpdateListsRepositories|UnreadRepositoryAsItWas|RunInFlightRunning$' -count=1`
- Red step: `TestPublishOverAnOldBucketCopy` finds `profiles:` still in the bucket.
- Depends on: U1 (it calls its functions and starts from its renamed files).
- Commit: `update: publish the renamed project documents`
- Reviewer tier: opus, with a mandatory independent review: two publish paths and the executable-change gate.

### D1: the documents
- Acceptance: no current document calls either thing a profile, except where it names a kept cloud name.
- Files: README.md, docs/artifact-runs.md, website/src/pages/docs.astro, website/data/compatibility.yaml, docs/repo-settings.md, docs/base-image.md, docs/checkout.md, docs/git-providers.md, docs/multi-model.md, docs/backends.md, docs/policy-migration.md, docs/project-claude-accounts.md, docs/recipes.md, docs/design/v1.md, and the `internal/cli/docs_*_test.go` files that pin a changed sentence of these. Past five files because one word changes in each.
- Reuses: none, a documents task.
- Interfaces: the names of the spec's table.
- Tests: the Docs filter.
- Command: `go test ./internal/cli/ -run Docs -count=1`
- Red step: none; N1 holds the result.
- Depends on: S1 (T1 also edits `docs/repo-settings.md`, and the documents tests check commands that must exist).
- Commit: `docs: templates and job shapes`
- Reviewer tier: standard

### D2: SECURITY.md
- Acceptance: `SECURITY.md` says job shape or template for each, no claim changes its meaning, and `website/content/security.md` is its generated copy.
- Files: SECURITY.md, website/content/security.md (generated), and every `internal/cli/docs_*_test.go` (docs_project_wide_git_test.go among them) and `website/test/*.mjs` files that pin a changed sentence.
- Reuses: the regeneration step in `.claude/rules/credentials-service.md`.
- Interfaces: the names of the spec's table.
- Tests: the Docs filter; the website's own check.
- Command: `go test ./internal/cli/ -run Docs -count=1` and `cd website && npm run check`
- Red step: none; N1 holds the result.
- Depends on: D1 (`docs_project_wide_git_test.go` pins sentences of both `docs/git-providers.md` and `SECURITY.md`).
- Commit: `security: the job shape is the boundary's name`
- Reviewer tier: opus: it states the security boundary.

### K1: the live-check scripts, and Check 1820
- Acceptance: no script writes or reads an old key, in a file or in a policy node, or calls an old command (checks 580, 582, 197, 330, 610 and 611 read a missing `profiles` as an empty one, so an unrenamed read passes silently); `check1820.sh --dry-run` prints its steps and calls nothing; it refuses `belong`.
- Files: scripts/live-checks/check-1120-command-lists.sh, check-580.sh, check-582.sh, check-lc4.sh, check191.sh, check197.sh, check330.sh, check610.sh, check611.sh and their `_test.sh` files, scripts/live-checks/check1820.sh (new), scripts/live-checks/check1820_test.sh (new), scripts/live-checks/lib/allow/check1820.* (new: `strict.sh` refuses a script without one), scripts/live-checks/lib/test-selector.sh, scripts/live_checks_test.go (`liveCheckScripts`: an unlisted script never runs), docs/gcp-live-checklist.md, docs/periodic-reviews/README.md (its highest check number is tested), docs/coordinator/README.md
- Reuses: `scripts/live-checks/check1810.sh` for the shape, the refusals and the restore.
- Interfaces: consumes the commands of T1 and S1.
- Tests: the scripts' own `_test.sh`, run by Go.
- Command: `go test ./scripts -timeout 30m -count=1 && go test ./internal/cli/ -run Docs -count=1`
- Red step: `check1820_test.sh` finds no script.
- Depends on: S1 (the scripts call its commands).
- Commit: `live-checks: the new names, and Check 1820`
- Reviewer tier: standard

### N1: a test that keeps the word out
- Acceptance: a test fails when a Go string, schema, skill, current document (README.md, SECURITY.md, `docs/*.md`, `docs/how-to/`, `docs/design/`, `website/content/`, `website/src/pages/`, `website/data/compatibility.yaml`; never a spec folder, a release note or docs/gcp-live-checklist.md, which are history) or console label calls either thing a profile. Its allow-list is R6's kept names, U1's migration file, P1's migration step, the retired command and flags, and history that names a retired key, unrelated uses (a shell, browser or EAS profile), each with a reason.
- Files: internal/cli/docs_no_profile_test.go (new), and any straggler it finds.
- Reuses: the census pattern of `internal/cli/docs_live_init_census_test.go`.
- Interfaces: none.
- Tests: `TestDocsNothingIsCalledAProfile`, and a case proving it fails on a planted line.
- Command: `go test ./internal/cli/ -run TestDocsNothingIsCalledAProfile -count=1`
- Red step: the planted line passes before the matcher exists.
- Depends on: C1, U2, D1, D2, K1 (it reads what each of them changes).
- Commit: `test: nothing is called a profile`
- Reviewer tier: standard

## Parallel execution

| Level | Tasks |
| --- | --- |
| 1 | H1, C1, P1 |
| 2 | T1 |
| 3 | S1 |
| 4 | U1, D1, K1 |
| 5 | U2, D2 |
| 6 | N1 |

Critical path: P1, T1, S1, U1, U2, N1 (D1, D2 in place of U1, U2 is as long).

P1, T1 and S1 are a chain because they edit the same files, not because they need each other's results. By the owner's rule of 2026-12-04 the later one may be launched early and its conflicts resolved, at the price of a wide rebase. I advise against it here: the three share dozens of files.

### Shared files

| File | Writers | Levels |
| --- | --- | --- |
| internal/cli/project_cmd.go and the policy fixtures | P1, T1, S1 | 1, 2, 3 |
| internal/config/config.go, scope.go, validate.go; internal/settings/registry.go; schemas/fugaro.schema.json, settings.schema.json | T1, S1 | 2, 3 |
| plugin/skills/setup/reference/discovery.md, website/content/cli-reference.md, scripts/live-checks/lib/fugaro-surface.tsv | T1, S1 | 2, 3 |
| docs/repo-settings.md | P1, T1, D1 | 1, 2, 4 |
| internal/cli/docs_project_wide_git_test.go | D1, D2 | 4, 5 |
| internal/cli/update_in_flight.go | P1, U2 | 1, 5 |
| internal/cli/projectcfg_publish.go | S1, U2 | 3, 5 |
| internal/localcfg/configfile.go, localcfg.go; internal/cli/project.go, config_status.go | S1, U1 | 3, 4 |
| internal/cli/update_layer_routing.go | U1, U2 | 4, 5 |
| internal/cli/update_engines_move.go | P1, U2 | 1, 5 |
| internal/cli/settings_read.go, settings_write.go | T1, S1 | 2, 3 |

No level holds two writers of one file.

## Dependencies broken and kept

The contract-first pass is on (`planning.decoupling`), and this repository's mode is `startup`.

Broken: none. The interface every task needs is the spec's table of names, already settled, so a contract task would hold nothing. That is what lets C1 and H1 start at once.

Kept: P1 to T1 and T1 to S1 (shared files); H1 to U1 and S1 to U1 (it calls the helper, and proves the old names are refused and then gone); S1 to D1 and K1 (tests that check the commands exist); D1 to D2 (one test file pins both); U1 to U2 (it calls its functions); C1, U2, D1, D2 and K1 to N1 (it reads their results).

## Estimate

Not quoted: in an agent's session `fugaro plan graph` prints only JSON, which leaves the estimate out. In your own terminal, `fugaro plan graph --plan docs/rename-profile/implementation-plan.md` prints it. It is informational and reserves no budget.

## Checks

- **Check 1820** (owner-run, project `sandbox`, never `belong`; one paid run). From 0.52.0 with a custom job shape and a template: `brew upgrade`, `fugaro update`, a second `fugaro update` that changes nothing, then one run on a repository whose `fugaro.yaml` sets both `template` and `job_shape`. It also starts a run before the update and records any refused call and the length of the window (U2). The exact commands are K1's script.

## After-deploy steps

For the release notes' `### For operators`:

1. Everyone upgrades the CLI, and one operator runs `fugaro update` **in their own terminal**: an agent's session cannot do this one.
2. If it stops halfway, run it again before anyone still on 0.52 updates or publishes (F22, D5496).
3. In each repository it lists, change the lines it prints: the default branch first, then open branches. Until then that repository's runs are refused.
4. Run `fugaro update` again, to refresh those repositories' jobs and images.
5. A run paused or stored before the update may end `config_invalid` on resume: launch it again (D5497).

## Considered and declined

- `update` reading old names in a repository's file, to plan (D5490).
- An agent's session publishing a pure rename (D5495).
- New file versions for `fugaro.yaml` and the repo settings (D5493).
- Pull requests opened by `update` in each repository (spec, not in scope).
- Renaming the Cloud Run jobs, label, account and Terraform variables (spec, "Kept").
