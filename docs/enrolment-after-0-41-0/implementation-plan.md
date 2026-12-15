# Implementation plan: enrolment after 0.41.0

Builds `spec.md` as amended by `reconciliation.md`.

**Status: nothing is implemented, and no task is approved.** Each task needs the owner's explicit go. Answers that shaped the plan:
- D4190: a profile's `allow_repos` is retired for every reader. The writer keeps writing it for the release behind (F16).
- D4191: the write-side subset rule goes.
- D4199: removing per-credential repository lists (D4196–D4198) is its own spec, `retire-allow-data-to`. Until it lands, one `fugaro accounts allow <a> '<ws>/*'` per account covers a workspace.
- D4193, D4194: a launch resolves an unmapped workflow through `repo_images`, then the marked default, and refuses before the claim if that entry's job doesn't exist.
- D4195: the `base` job goes. The marked default's own job is the fallback.

## Conventions

- `CLAUDE.md`; `.claude/rules/tests.md`; `.claude/rules/terraform.md` for `internal/infra/**`; `.claude/rules/credentials-service.md` for T8; `.claude/rules/website.md` for T2. A new or changed test file in `internal/cli` carries its `//fugaro:labels`.
- A test name below that is not in the code today is a new test.
- Hermetic tests only: `internal/gcpfake`, `internal/testutil`, `t.TempDir()`. No secret-shaped literal.
- Messages are one short line, under about 140 characters, with no decision number or internal name. A refusal names the command to run instead.
- **Always:** run the named tests, plus `go build ./... && gofmt -l . && go vet ./...`; run `go test ./internal/cli/ -run Docs` when a doc changes. **Ask first:** a change to a wire field's meaning, or to the credentials service's code beyond T8's row. **Never:** a `.github/workflows` edit, a live cloud call by an agent, or deleting the profile's `claude_accounts` key (job-model J5d-b, F5).
- Rigor is `pro`. The decoupling pass is on (`planning.decoupling: true`).

## Global constraints and review focus

- A shared job never serves a repository the project's `allow_repos` doesn't admit, nor one of another provider. `Policy.Admits` (T1) and the credentials service's `pairShared` (T8) keep refusing such a repository, each pinned by a test.
- An account's token still reaches only its own `allow_data_to` (unchanged here). The launcher's `checkProjectJobAccountCovers`, the runner's `checkProjectJobAccount` and the service's `admittedAccounts` keep passing as they are.
- The writer stays readable by the release behind: profile `allow_repos` is still written (F16).
- `fugaro update` stays safe with runs in flight (`TestUpdateLeavesARunInFlightRunning`, `TestUpdateKeepsAProfileJobARunIsInFlightOn`), and an installation at 0.41.x converges in one `update` (T3, T7).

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
  - `infra.sharedJobRepos` (`internal/infra/tfvars.go`) writes `[<provider>/*/*]` for every shared row, never the profile's list or this machine's recorded repositories (D4190, F22). The service's `pairShared` then ANDs `Admits`, the project's `allow_repos`, which is what narrows it.
  - `sharedRowReposComeFromTheMachine` and `unionSharedRepos` are deleted, or reduced to what the constant row needs. A refresh over a carried row converges in one `update`.
  - The tests' profile fixtures carry no `allow_repos`, so they don't depend on T1.
  - A repository the project admits only by a pattern is served on a shared job's call. One it doesn't admit is refused.
- Files: `internal/infra/tfvars.go`, `internal/infra/tfvars_shared_rows_test.go` (new), `internal/credsvc/review_shared_admission_test.go` (new), and the existing `internal/infra/credentialsvars_test.go`, `internal/infra/credentials_tables_test.go`, `internal/infra/installation_test.go`. Comments that say the row is the profile's list are corrected where they stand (`credsvc` `pairShared`, `credentialsServiceSharedJobAccounts`).
- Tests: `TestSharedJobReposIsProviderWide`, `TestSharedRowRefreshConverges`, `TestPairSharedServesAPatternAdmittedRepo`, `TestPairSharedRefusesAnUnadmittedRepo`.
- Command: `go test ./internal/infra/ -run 'TestSharedJobRepos|TestSharedRow|TestCredentialsSharedJob|TestRefreshCredentialsServiceJobAccounts|TestCredentialsTables' -count=1 && go test ./internal/credsvc/ -run 'TestPairShared' -count=1`
- Red step: `TestSharedJobReposIsProviderWide` fails on main: the row carries the profile's list or this machine's repositories. (`pairShared` already matches a pattern row, so the credsvc tests pin rather than fail.)
- Depends on: none.
- Commit: `fix(infra): a shared job's credentials row no longer carries the profile's list`
- Reviewer tier: opus, with an independent review (credentials service).

#### T2: the retired allow_repos is said, not written
- Acceptance:
  - `fugaro project repos set --job-profile P --allow-repos …` is refused before any write: `a profile's allow_repos is retired: admit repositories with fugaro project repos add` (D4190, F6). The flag leaves the help.
  - `fugaro update` prints one line when this machine's config still holds `profiles.<p>.allow_repos`: `profiles.<p>.allow_repos no longer limits which repositories the profile serves`. It never refuses over it.
  - A profile that mounts `bitbucket-token` is exempt from the refusal and from the line, because the decoder still requires its own exact list (F16).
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
  - A profile naming an account whose own reach comes out empty (F21), either with every repository removed or with a pattern nothing qualifies, never stalls `update` or `project policy publish`. The writer leaves that account off the *published* profile's `claude_accounts` and off the jobs `infra.ProjectJobs` deploys, and prints one line: `account <a> serves no repository: run fugaro accounts allow <a> <repo>`. `validProfileAccounts`' membership check is unchanged: it runs on every reader's `Decode`, the release behind included.
  - `GateAccounts` derives through `DeriveOwnAccountsAdmitting` with the project's `allow_repos` when it is known, so the gate judges the block the publish writes.
- Files: `internal/localcfg/localcfg.go`, `internal/projectpolicy/accounts.go`, `internal/cli/project_cmd.go` (the published profile's account list), `internal/infra/projectjobs.go`, `internal/localcfg/gate_accounts_test.go` (new), `internal/cli/publish_pattern_reach_test.go`. Callers of the deleted `DeriveAccounts` in tests: `internal/projectpolicy/accounts_test.go`, `internal/cli/docs_project_named_oauth_tokens_test.go`, `internal/cli/project_job_test.go`, `internal/credsvc/review_test.go`, `internal/infra/projectjobs_test.go`.
- Tests: `TestGateAccountsReadsOwnRecordOnly`, `TestValidProfileAccountsAllowsPatterns`, `TestPublishProfileAccountWithWorkspacePattern`, `TestUpdateDoesNotStallOnAnAccountWithNoReach` (both cases), `TestReleaseBehindDecodesTheNodeWithAnUnservedAccount`, and the existing `TestPublishCarriesPatternReach`.
- Command: `go test ./internal/projectpolicy/ -run 'TestValidProfileAccounts|TestDerive' -count=1 && go test ./internal/localcfg/ -run 'TestGateAccounts' -count=1 && go test ./internal/cli/ -run 'TestPublish|TestProjectProfile|TestUpdateDoesNotStallOnAnAccount|TestReleaseBehindDecodes|Docs' -count=1 && go build ./... && go vet ./internal/credsvc/ ./internal/infra/`
- Red step: `TestPublishProfileAccountWithWorkspacePattern` fails on main with "holds \"<ws>/*\", a pattern".
- Depends on: none.
- Commit: `fix(policy): drop the publish-side subset rule a profile's accounts were held to`
- Reviewer tier: opus, with an independent review (credential reach).

### Slice B: `launch-image`

#### T5: a job for the default entry and every repo_images entry, and no `base` beside a default
- Acceptance:
  - `Policy.ProfileJobEntries` (`internal/projectpolicy/workflowimages.go`) is the marked default entry (`base` when the catalog marks none, or there is no catalog), every `repo_images` value and every `workflow_images` value, sorted and without repeats (D4195, F12). The runner's `profileJobCandidates` reads the same function.
  - `infra.profileJobImages` and `ProfileJobs` build from the effective catalog (F13).
  - A project with no catalog gets exactly the `base` job it gets today.
  - The task reads how a prebuilt entry's image gets the runner and reports U3's answer in its pull request.
- Files: `internal/projectpolicy/workflowimages.go`, `internal/infra/profilejobs.go`, `internal/projectpolicy/workflowimages_entries_test.go` (new), `internal/infra/profilejobs_entries_test.go` (new), `internal/runner/projectjob_entries_test.go` (new).
- Tests: `TestProfileJobEntriesIsTheDefaultNotBase`, `TestProfileJobEntriesCarriesRepoImages`, `TestProfileJobsBuildFromTheEffectiveCatalog`, `TestProfileJobsNoCatalogKeepsBase`, `TestProfileJobCandidatesIncludeTheDefaultEntry` (new), and the existing `TestLauncherRunnerInfraAgree`.
- Command: `go test ./internal/projectpolicy/ ./internal/infra/ -run 'TestProfileJob' -count=1 && go test ./internal/cli/ -run 'TestLauncherRunnerInfraAgree' -count=1 && go test ./internal/runner/ -run 'TestProfileJobCandidatesIncludeTheDefaultEntry' -count=1`
- Red step: `TestProfileJobEntriesIsTheDefaultNotBase` fails on main: the set is `[base, <entry>]`.
- Depends on: none.
- Commit: `feat(infra): deploy the default entry's job and every repo_images entry's`
- Reviewer tier: opus (the job set `update` deploys).

#### T6: the launch resolves an unmapped workflow, and every surface says the same
- Acceptance:
  - With no `workflow_images` key, `launchProjectJob` resolves the entry with `catalog.JobImage` over the effective catalog and `repo_images` (repository map, then tags or `image_name:`, then the marked default). It lands on `gcp.ProfileJobName(profile, entry)` (D4193, F10).
  - `workflowRunsTheBaseJobImage` goes. `update`'s drop of default-valued keys (`update_job_model_migrate.go`, D3931) uses the new rule.
  - Before the claim, the launch asks the backend whether that job exists. The backend has no such read today, so T6 adds one to `internal/backend` and its GCP implementation and fake. If it doesn't: `<repo> needs the <entry> job: run fugaro update in its checkout` (D4194, F20).
  - Status's `image-map` row reports the entry this same function returns. `image map set` says the repository runs the entry once `fugaro update` has deployed it (F11).
  - #5530's case (catalog entry `team` marked default, a fourth repository with no key) lands on `fugaro-p-standard-team-…`.
- Files: `internal/cli/project_job.go`, `internal/cli/project_status.go`, `internal/cli/image_map.go`, `internal/cli/update_job_model_migrate.go`, `internal/backend/backend.go`, `internal/backend/gcp/` (the job read), `internal/cli/project_job_default_test.go`, `internal/cli/launch_unmapped_entry_test.go` (new).
- Tests: `TestLaunchUnmappedWorkflowLandsOnTheDefaultEntry`, `TestLaunchUnmappedWorkflowReadsRepoImages`, `TestLaunchRefusesAMissingJobBeforeTheClaim`, `TestReposStatusImageMapIsTheLaunchAnswer`, the existing `TestBaseJobImageIsTheDeployedOne` (rewritten) and `TestLaunchProjectJob*`.
- Command: `go test ./internal/cli/ -run 'TestLaunchUnmapped|TestLaunchRefusesAMissingJob|TestReposStatusImageMap|TestLaunchProjectJob|TestBaseJobImage|TestImageMap|TestUpdateJobModel' -count=1`
- Red step: `TestLaunchUnmappedWorkflowLandsOnTheDefaultEntry` fails on main: the job is `fugaro-p-standard-base-…`.
- Depends on: none.
- Commit: `fix(launch): an unmapped workflow runs the entry repo_images or the default picks`
- Reviewer tier: standard.

#### T7: the old `base` job is retired, and the release says what changed
- Acceptance:
  - An installation at 0.41.x (a `base` job, a team entry marked default) converges in one `fugaro update`: the default entry's job is deployed, and `base` is retired by the existing `retireProjectJobs` (F15). With an execution running on it, `base` stays until a later update.
  - The next release's notes carry one `### For operators` section:
    - run `fugaro update`;
    - teammates run `brew upgrade` (an older CLI targets `base`);
    - a profile no longer limits which admitted repositories select it (F17).
- Also: `docs/workspace-pattern-enrolment/reconciliation.md`'s D3930 row gains a dated note: amended by D4195.
- Files: `internal/cli/update_base_job_test.go` (new), the next release's notes under `docs/releases/`, `docs/workspace-pattern-enrolment/reconciliation.md`.
- Tests: `TestUpdateRetiresBaseBesideADefault`, `TestUpdateKeepsBaseWithARunInFlight`, `TestUpdateLeavesARunInFlightRunning`.
- Command: `go test ./internal/cli/ -run 'TestUpdateRetiresBase|TestUpdateKeepsBase|TestUpdateLeavesARunInFlightRunning|TestUpdateRetiresAProfileJob|TestUpdateKeepsAProfileJob' -count=1`
- Red step: `TestUpdateRetiresBaseBesideADefault` fails on main: `base` stays.
- Depends on: T5 (behaviour: `base` leaves the entry set only with T5).
- Commit: `test(update): the base job is retired once the default entry has its own`
- Reviewer tier: standard.

## Parallel execution

| Level | Tasks |
| --- | --- |
| 1 | T1, T2, T3, T5, T6, T8 |
| 2 | T7 |

Critical path: two levels, T5 → T7.

### The dependencies the plan broke and kept

- No edge was broken; the decoupling pass is on. The one kept edge is behaviour: T7 needs T5, because `base` leaves the entry set only with T5.
- Round 1 dropped T6 → T5: T6 checks the deployed job itself, not T5's computed set. Round 2 dropped T3 → T4 and T6 → T4 when T4 moved to `retire-allow-data-to` (D4199). T8's fixtures carry no profile list, so T8 needs no edge to T1.

### Shared files

| File | Level 1 | Level 2 |
| --- | --- | --- |
| `internal/projectpolicy/profiles.go`, `internal/infra/jobsurvivors.go` | T1 | |
| `internal/infra/tfvars.go`, `internal/infra/credentialsvars_test.go`, `internal/infra/credentials_tables_test.go`, `internal/infra/installation_test.go` | T8 | |
| `internal/cli/project_repos_set.go`, `internal/cli/update_profile_keys.go`, `website/content/cli-reference.md` | T2 | |
| `internal/localcfg/localcfg.go`, `internal/projectpolicy/accounts.go`, `internal/cli/project_cmd.go`, `internal/infra/projectjobs.go`, `internal/cli/publish_pattern_reach_test.go`, and the `DeriveAccounts` test callers | T3 | |
| `internal/projectpolicy/workflowimages.go`, `internal/infra/profilejobs.go` | T5 | |
| `internal/cli/project_job.go`, `internal/cli/project_status.go`, `internal/cli/image_map.go`, `internal/cli/update_job_model_migrate.go` | T6 | |
| `internal/backend/` (the job read) | T6 | |
| `docs/releases/` (the next release's notes), `docs/workspace-pattern-enrolment/reconciliation.md` | | T7 |

No level holds two writers of one file.

### Contract changes anticipated

None.

## Checks

- **Check 1220 (owner-run, after the release and `fugaro update`).** On a project whose profile names an account, with the project's `allow_repos` holding `bitbucket/<ws>/*` and the account's `allow_data_to` holding `<ws>/*`:
  1. Create a new repository under `<ws>`.
  2. Run `fugaro update` once.
  3. Run `fugaro run --repo bitbucket/<ws>/<new>`.

  It passes when:
  - `update` refuses nothing and prints no unserved note;
  - no list was edited for the new repository;
  - the run's execution is on the default entry's job, not `…-base-…`;
  - `gcloud run jobs list` shows no `base` job beside a team default.

Checks 1221–1229 are reserved and unused.

## After-deploy steps

T7's `### For operators` section: `fugaro update`, and `brew upgrade` for every teammate.
