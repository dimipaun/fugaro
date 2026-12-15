# Implementation plan: enrolment after 0.41.0

Builds `spec.md` as amended by `reconciliation.md`.

**Status: nothing is implemented, and no task is approved.** Each task needs the owner's explicit go. Answers that shaped the plan:
- D4190: a profile's `allow_repos` is retired for every reader. The writer keeps writing it for the release behind (F16).
- D4191: the write-side subset rule goes.
- D4196 (not the recommendation): every Claude account serves every repository the project admits. `allow_data_to` for accounts is retired, along with `accounts allow` and `accounts deny`. D4197: no warning for it. D4192 is superseded.
- D4193, D4194: a launch resolves an unmapped workflow through `repo_images`, then the marked default, and refuses before the claim if that entry's job doesn't exist.
- D4195: the `base` job goes. The marked default's own job is the fallback.

## Conventions

- `CLAUDE.md`; `.claude/rules/tests.md`; `.claude/rules/terraform.md` for `internal/infra/**`; `.claude/rules/credentials-service.md` for T8; `.claude/rules/website.md` for T2 and T9. A new or changed test file in `internal/cli` carries its `//fugaro:labels`.
- A test name below that is not in the code today is a new test.
- Hermetic tests only: `internal/gcpfake`, `internal/testutil`, `t.TempDir()`. No secret-shaped literal.
- Messages are one short line, under about 140 characters, with no decision number or internal name. A refusal names the command to run instead.
- **Always:** run the named tests, plus `go build ./... && gofmt -l . && go vet ./...`; run `go test ./internal/cli/ -run Docs` when a doc changes. **Ask first:** a change to a wire field's meaning, or to the credentials service's code beyond T8's row. **Never:** a `.github/workflows` edit, a live cloud call by an agent, or deleting the profile's `claude_accounts` key (job-model J5d-b, F5).
- Rigor is `pro`. The decoupling pass is on (`planning.decoupling: true`).

## Global constraints and review focus

- A shared job never serves a repository the project's `allow_repos` doesn't admit, nor one of another provider. Each of the following keeps refusing such a repository, pinned by a test in T1, T4 or T8:
  - `Policy.Admits`;
  - the launcher's `checkProjectJobAccountCovers`;
  - the runner's `checkProjectJobAccount`;
  - the credentials service's `admittedAccounts` and `pairShared`.
- An account's token reaches exactly the repositories the project admits (D4196), never more.
- The writer stays readable by the release behind: profile `allow_repos` is still written (F16), and `accounts.<n>.allow_data_to` is still published as an exact or provider-qualified list (F18).
- `fugaro update` stays safe with runs in flight (`TestUpdateLeavesARunInFlightRunning`, `TestUpdateKeepsAProfileJobARunIsInFlightOn`). An installation at 0.41.x converges in one `update` (T7, T9).
- The `allow-data-to` status row keeps its id. The status document's version doesn't change.

## Slices and tasks

### Slice A: `profile-lists`

#### T1: admission ignores a profile's allow_repos
- Acceptance:
  - `Policy.Admits`, `Policy.AdmissionRefusal` and `Policy.ProfileAllowRepos` (`internal/projectpolicy/profiles.go`) answer from the profile's provider and the project's `allow_repos` alone, whatever `profiles.<p>.allow_repos` holds (D4190). `DerivedProfileScope` goes if nothing else calls it.
  - `infra.CredentialsServiceServesProfile` (`internal/infra/jobsurvivors.go`) no longer reads the profile's list.
  - The writer is unchanged: `Profile.MarshalJSON` still writes the list, and the decoder's Bitbucket-token rules still pass (F16).
  - #5528's case: a `standard` Bitbucket profile that names an account and lists two repositories, with the project's `allow_repos` admitting `bitbucket/<ws>/*`. A third repository enrols with no `noteUnservedRepo` line (F2).
  - A repository of another provider, and one the project doesn't admit, are still refused.
- Files: `internal/projectpolicy/profiles.go`, `internal/infra/jobsurvivors.go`, `internal/projectpolicy/profiles_admission_test.go` (new), `internal/cli/update_unserved_note_test.go` (new).
- Tests: `TestAdmitsIgnoresProfileAllowRepos`, `TestAdmitsStillGatesProviderAndProjectList`, `TestServesProfileIgnoresProfileAllowRepos`, `TestUpdateNotesNoUnservedRepoForAnExistingProviderProfile`, and the existing `TestLauncherRunnerInfraAgree`.
- Command: `go test ./internal/projectpolicy/ -run 'TestAdmits|TestProfile|TestDecode' -count=1 && go test ./internal/infra/ -run 'TestServesProfile|TestCredentialsService' -count=1 && go test ./internal/cli/ -run 'TestUpdateNotesNoUnservedRepo|TestLauncherRunnerInfraAgree' -count=1`
- Red step: `TestAdmitsIgnoresProfileAllowRepos` fails on main with "does not admit … its allow_repos is".
- Depends on: none.
- Commit: `fix(policy): a profile's allow_repos no longer narrows admission`
- Reviewer tier: opus, with an independent review (admission, read by the credentials service).

#### T8: the credentials service's shared rows stop carrying the profile's list
- Acceptance:
  - `infra.sharedJobRepos` (`internal/infra/tfvars.go`) no longer reads `pr.AllowRepos` (D4190, F1). A row admits every repository of the profile's provider, and the service's `Admits` gate, which checks the project's `allow_repos`, is what narrows it.
  - If the row's decoder (`internal/cli/credentials_serve.go`) refuses that row shape, the task reports this instead of widening the decoder.
  - A repository the project admits only by a pattern is served on a shared job's call. One it doesn't admit is refused.
- Files: `internal/infra/tfvars.go`, `internal/infra/tfvars_shared_rows_test.go` (new), `internal/credsvc/review_shared_admission_test.go` (new).
- Tests: `TestSharedJobReposIgnoreProfileList`, `TestPairSharedServesAPatternAdmittedRepo`, `TestPairSharedRefusesAnUnadmittedRepo`.
- Command: `go test ./internal/infra/ -run 'TestSharedJobRepos|TestCredentialsSharedJob' -count=1 && go test ./internal/credsvc/ -run 'TestPairShared' -count=1`
- Red step: `TestPairSharedServesAPatternAdmittedRepo` fails on main: the row carries the profile's exact names.
- Depends on: none.
- Commit: `fix(infra): a shared job's credentials row no longer carries the profile's list`
- Reviewer tier: opus, with an independent review (credentials service).

#### T2: the retired allow_repos is said, not written
- Acceptance:
  - `fugaro project repos set --job-profile P --allow-repos …` is refused before any write: `a profile's allow_repos is retired: admit repositories with fugaro project repos add` (D4190, F6). The flag leaves the help.
  - `fugaro update` prints one line when this machine's config still holds `profiles.<p>.allow_repos`: `profiles.<p>.allow_repos no longer limits which repositories the profile serves`. It never refuses over it.
  - `profileKeysLine` says what is true: `removed %s from the published policy: no run reads them`.
  - `website/content/cli-reference.md` drops the flag.
- Files: `internal/cli/project_repos_set.go`, `internal/cli/update_profile_keys.go`, `internal/cli/project_repos_set_test.go`, `internal/cli/update_profile_keys_test.go`, `website/content/cli-reference.md`.
- Tests: `TestProjectReposSetRefusesProfileAllowRepos`, `TestUpdateSaysProfileAllowReposNoLongerLimits`, the existing `TestUpdateRemovesRetiredProfileKeys` and `TestReleaseNReaderAfterRemoval`, plus the Docs tests.
- Command: `go test ./internal/cli/ -run 'TestProjectReposSet|TestUpdateSaysProfileAllowRepos|TestUpdateRemovesRetiredProfileKeys|TestReleaseNReaderAfterRemoval|Docs' -count=1 && (cd website && npm run check)`
- Red step: `TestProjectReposSetRefusesProfileAllowRepos` fails on main: the flag writes the key.
- Depends on: none.
- Commit: `fix(cli): say a profile's allow_repos is retired instead of writing it`
- Reviewer tier: standard.

#### T3: the write-side subset rule goes
- Acceptance:
  - `localcfg.Config.GateAccounts` is the accounts' own derivation, with no profile union (D4191, F3).
  - `validProfileAccounts` keeps its membership and Anthropic-key checks, and drops the exact-list, wildcard and coverage refusals.
  - `DeriveAccounts` and each helper only it called are deleted (F4).
  - #5217's case publishes: `profiles.standard.claude_accounts: [<a>]`, with and without `profiles.standard.allow_repos: [bitbucket/<ws>/*]`. `fugaro update` and `project policy publish` both succeed.
  - A profile naming an account declared with no repositories doesn't stall `update` (the reach is never empty after T4).
- Files: `internal/localcfg/localcfg.go`, `internal/projectpolicy/accounts.go`, `internal/projectpolicy/accounts_test.go`, `internal/localcfg/gate_accounts_test.go` (new), `internal/cli/publish_pattern_reach_test.go`.
- Tests: `TestGateAccountsReadsOwnRecordOnly`, `TestValidProfileAccountsAllowsPatterns`, `TestPublishProfileAccountWithWorkspacePattern`, `TestUpdateDoesNotStallOnAnAccountWithNoList`, and the existing `TestPublishCarriesPatternReach`.
- Command: `go test ./internal/projectpolicy/ -run 'TestValidProfileAccounts|TestDerive' -count=1 && go test ./internal/localcfg/ -run 'TestGateAccounts' -count=1 && go test ./internal/cli/ -run 'TestPublish|TestProjectProfile|TestUpdateDoesNotStallOnAnAccount' -count=1`
- Red step: `TestPublishProfileAccountWithWorkspacePattern` fails on main with "holds \"<ws>/*\", a pattern".
- Depends on: T4 (behaviour: without T4, an account whose own list is empty drops out of the block and `update` stalls).
- Commit: `fix(policy): drop the publish-side subset rule a profile's accounts were held to`
- Reviewer tier: opus, with an independent review (credential reach).

### Slice B: `enrolment-guidance`

#### T4: every Claude account serves every repository the project admits
- Acceptance:
  - `config.ClaudeAccount.AllowsData` admits every repository, and a written `allow_data_to` is read and ignored, never refused (D4196).
  - `DeriveOwnAccountsAdmitting` publishes each named account's `allow_data_to` as the project's `allow_repos`, the entries the account's profile provider qualifies, in the shape #5442 publishes. With no allow-list (the `nil` path), it publishes the repositories the config enrolls. An account is never left out for an empty list.
  - Per A4, the default account's reach is the same, whatever `project_secrets.claude-oauth-token.allow_data_to` says.
  - Status's `allow-data-to` row says, as info, `every Claude account serves <repo>` (D4197).
  - A repository the project doesn't admit is still refused by the launcher's `checkProjectJobAccountCovers`, the runner's `checkProjectJobAccount` and the credentials service's `admittedAccounts`.
- Files: `internal/config/claude_accounts.go`, `internal/projectpolicy/accounts_own.go`, `internal/cli/project_status.go`, `internal/projectpolicy/accounts_open_test.go` (new), `internal/cli/accounts_open_test.go` (new).
- Tests: `TestAccountAllowsEveryRepo`, `TestDeriveOwnAccountsPublishesTheProjectList`, `TestDefaultAccountServesEveryAdmittedRepo`, `TestReposStatusAllowDataToSaysEveryAccount`, `TestAccountTokenRefusedForAnUnadmittedRepo`, and the existing `TestPublishCarriesPatternReach`.
- Command: `go test ./internal/config/ -run 'TestAccount|TestClaudeAccount' -count=1 && go test ./internal/projectpolicy/ -run 'TestDeriveOwn|TestDefaultAccount' -count=1 && go test ./internal/cli/ -run 'TestReposStatusAllowDataTo|TestAccountTokenRefused|TestPublishCarriesPatternReach|TestCheckProjectJobAccount' -count=1`
- Red step: `TestAccountAllowsEveryRepo` fails on main: a repository off the list is refused.
- Depends on: none.
- Commit: `feat(accounts): every Claude account serves every repository the project admits`
- Reviewer tier: opus, with an independent review (credential reach).

#### T9: account lists leave the commands and the config
- Acceptance:
  - `fugaro accounts allow` and `fugaro accounts deny` are removed. `fugaro accounts add` writes no `allow_data_to`, and its `--repos` is gone (D4196).
  - `fugaro update` deletes `claude_accounts.<n>.allow_data_to` (and, per A4, the default account's `project_secrets` list) from this machine's config, with one line: `removed allow_data_to from N accounts: every account serves every admitted repository`. A config at 0.41.x converges in one `update`.
  - `docs/project-claude-accounts.md` and `website/content/cli-reference.md` describe the new rule. No plugin skill names the removed commands (the plugin tests pass).
- Files: `internal/cli/accounts_allow.go` (deleted), `internal/cli/accounts_add.go`, the update step that migrates the local config, `internal/cli/accounts_lists_gone_test.go` (new), `docs/project-claude-accounts.md`, `website/content/cli-reference.md`.
- Tests: `TestAccountsAllowIsGone`, `TestAccountsAddWritesNoList`, `TestUpdateRemovesAccountLists`, the plugin's command tests, and the Docs tests. The removed commands' tests are deleted.
- Command: `go test ./internal/cli/ -run 'TestAccountsAllowIsGone|TestAccountsAdd|TestUpdateRemovesAccountLists|Docs' -count=1 && go test ./plugin/... -count=1 && (cd website && npm run check)`
- Red step: `TestUpdateRemovesAccountLists` fails on main: the key stays.
- Depends on: T4 (behaviour: the list must already be ignored before `update` removes it), T2 (both write `website/content/cli-reference.md`).
- Commit: `feat(accounts): retire per-account repository lists`
- Reviewer tier: opus (credential configuration).

### Slice C: `launch-image`

#### T5: a job for the default entry and every repo_images entry, and no `base` beside a default
- Acceptance:
  - `Policy.ProfileJobEntries` (`internal/projectpolicy/workflowimages.go`) is the marked default entry (`base` when the catalog marks none, or there is no catalog), every `repo_images` value and every `workflow_images` value, sorted and without repeats (D4195, F12). The runner's `profileJobCandidates` reads the same function.
  - `infra.profileJobImages` and `ProfileJobs` build from the effective catalog (F13).
  - A project with no catalog gets exactly the `base` job it gets today.
  - The task reads how a prebuilt entry's image gets the runner and reports U3's answer in its pull request.
- Files: `internal/projectpolicy/workflowimages.go`, `internal/infra/profilejobs.go`, `internal/projectpolicy/workflowimages_entries_test.go` (new), `internal/infra/profilejobs_entries_test.go` (new).
- Tests: `TestProfileJobEntriesIsTheDefaultNotBase`, `TestProfileJobEntriesCarriesRepoImages`, `TestProfileJobsBuildFromTheEffectiveCatalog`, `TestProfileJobsNoCatalogKeepsBase`, and the existing `TestLauncherRunnerInfraAgree`.
- Command: `go test ./internal/projectpolicy/ ./internal/infra/ -run 'TestProfileJob' -count=1 && go test ./internal/cli/ -run 'TestLauncherRunnerInfraAgree' -count=1 && go test ./internal/runner/ -run 'TestProfileJobCandidates' -count=1`
- Red step: `TestProfileJobEntriesIsTheDefaultNotBase` fails on main: the set is `[base, <entry>]`.
- Depends on: none.
- Commit: `feat(infra): deploy the default entry's job and every repo_images entry's`
- Reviewer tier: opus (the job set `update` deploys).

#### T6: the launch resolves an unmapped workflow, and every surface says the same
- Acceptance:
  - With no `workflow_images` key, `launchProjectJob` resolves the entry with `catalog.JobImage` over the effective catalog and `repo_images` (repository map, then tags or `image_name:`, then the marked default). It lands on `gcp.ProfileJobName(profile, entry)` (D4193, F10).
  - `workflowRunsTheBaseJobImage` goes. `update`'s drop of default-valued keys (`update_job_model_migrate.go`, D3931) uses the new rule.
  - Before the claim, the launch asks the backend whether that job exists. If it doesn't: `<repo> needs the <entry> job: run fugaro update in its checkout` (D4194, F20).
  - Status's `image-map` row reports the entry this same function returns. `image map set` says the repository runs the entry once `fugaro update` has deployed it (F11).
  - #5530's case (catalog entry `team` marked default, a fourth repository with no key) lands on `fugaro-p-standard-team-…`.
- Files: `internal/cli/project_job.go`, `internal/cli/project_status.go`, `internal/cli/image_map.go`, `internal/cli/update_job_model_migrate.go`, `internal/cli/project_job_default_test.go`, `internal/cli/launch_unmapped_entry_test.go` (new).
- Tests: `TestLaunchUnmappedWorkflowLandsOnTheDefaultEntry`, `TestLaunchUnmappedWorkflowReadsRepoImages`, `TestLaunchRefusesAMissingJobBeforeTheClaim`, `TestReposStatusImageMapIsTheLaunchAnswer`, the existing `TestBaseJobImageIsTheDeployedOne` (rewritten) and `TestLaunchProjectJob*`.
- Command: `go test ./internal/cli/ -run 'TestLaunchUnmapped|TestLaunchRefusesAMissingJob|TestReposStatusImageMap|TestLaunchProjectJob|TestBaseJobImage|TestImageMap|TestUpdateJobModel' -count=1`
- Red step: `TestLaunchUnmappedWorkflowLandsOnTheDefaultEntry` fails on main: the job is `fugaro-p-standard-base-…`.
- Depends on: T4 (both write `internal/cli/project_status.go`).
- Commit: `fix(launch): an unmapped workflow runs the entry repo_images or the default picks`
- Reviewer tier: standard.

#### T7: the old `base` job is retired, and the release says what changed
- Acceptance:
  - An installation at 0.41.x (a `base` job, a team entry marked default) converges in one `fugaro update`: the default entry's job is deployed, and `base` is retired by the existing `retireProjectJobs` (F15). With an execution running on it, `base` stays until a later update.
  - The next release's notes carry one `### For operators` section:
    - run `fugaro update`;
    - teammates run `brew upgrade` (an older CLI targets `base`);
    - every Claude account now serves every repository the project admits (D4196);
    - a profile no longer limits which admitted repositories select it (F17).
- Files: `internal/cli/update_base_job_test.go` (new), the next release's notes under `docs/releases/`.
- Tests: `TestUpdateRetiresBaseBesideADefault`, `TestUpdateKeepsBaseWithARunInFlight`, `TestUpdateLeavesARunInFlightRunning`.
- Command: `go test ./internal/cli/ -run 'TestUpdateRetiresBase|TestUpdateKeepsBase|TestUpdateLeavesARunInFlightRunning|TestUpdateRetiresAProfileJob|TestUpdateKeepsAProfileJob' -count=1`
- Red step: `TestUpdateRetiresBaseBesideADefault` fails on main: `base` stays.
- Depends on: T5 (behaviour: `base` leaves the entry set only with T5).
- Commit: `test(update): the base job is retired once the default entry has its own`
- Reviewer tier: standard.

## Parallel execution

| Level | Tasks |
| --- | --- |
| 1 | T1, T2, T4, T5, T8 |
| 2 | T3, T6, T7, T9 |

Critical path: two levels.

### The dependencies the plan broke and kept

- No edge was broken. The decoupling pass is on. Every kept edge is either behaviour or a shared file:
  - T3 needs T4 (behaviour: the stall).
  - T9 needs T4 (behaviour: the list must already be ignored before `update` removes it) and T2 (file: `cli-reference.md`).
  - T6 needs T4 (file: `project_status.go`).
  - T7 needs T5 (behaviour: the entry set).
- Round 1 dropped T6 → T5. T6 checks the deployed job itself, not T5's computed set.

### Shared files

| File | Level 1 | Level 2 |
| --- | --- | --- |
| `internal/projectpolicy/profiles.go`, `internal/infra/jobsurvivors.go` | T1 | |
| `internal/infra/tfvars.go` | T8 | |
| `internal/cli/project_repos_set.go`, `internal/cli/update_profile_keys.go` | T2 | |
| `website/content/cli-reference.md` | T2 | T9 |
| `internal/config/claude_accounts.go`, `internal/projectpolicy/accounts_own.go` | T4 | |
| `internal/cli/project_status.go` | T4 | T6 |
| `internal/projectpolicy/workflowimages.go`, `internal/infra/profilejobs.go` | T5 | |
| `internal/localcfg/localcfg.go`, `internal/projectpolicy/accounts.go` | | T3 |
| `internal/cli/project_job.go`, `internal/cli/image_map.go`, `internal/cli/update_job_model_migrate.go` | | T6 |
| `internal/cli/accounts_allow.go`, `internal/cli/accounts_add.go`, `docs/project-claude-accounts.md` | | T9 |
| `docs/releases/` (next release's notes) | | T7 |

No level holds two writers of one file.

### Contract changes anticipated

None.

## Checks

- **Check 1220 (owner-run, after the release and `fugaro update`).** On a project whose profile names an account, with the project's `allow_repos` holding `bitbucket/<ws>/*`:
  1. Create a new repository under `<ws>`.
  2. Run `fugaro update` once.
  3. Run `fugaro run --repo bitbucket/<ws>/<new>`.

  It passes when:
  - `update` refuses nothing and prints no unserved note;
  - no account list was edited;
  - the run's execution is on the default entry's job, not `…-base-…`;
  - `gcloud run jobs list` shows no `base` job beside a team default.

Checks 1221–1229 are reserved and unused.

## After-deploy steps

T7's `### For operators` section: `fugaro update`, and `brew upgrade` for every teammate.
