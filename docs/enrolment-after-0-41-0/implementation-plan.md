# Implementation plan: enrolment after 0.41.0

Builds `spec.md` as amended by `reconciliation.md`.

**Status: nothing is implemented, and no task is approved.** Each task needs the owner's explicit go. Answers that shaped the plan:
- D4190: a profile's `allow_repos` is retired. Admission is the project's `allow_repos` plus the profile's provider.
- D4191: the write-side subset rule goes now.
- D4192: `repos add`, `update` and status print `fugaro accounts allow`; nothing writes an account's list.
- D4193, D4194: a launch resolves an unmapped workflow through `repo_images`, then the marked default, and refuses if that entry's job isn't deployed.
- D4195: the `base` job goes. The marked default's own job is the fallback.

## Conventions

- `CLAUDE.md`, `.claude/rules/tests.md`, and `.claude/rules/terraform.md` for T5 and T7 (`internal/infra/**`). A new or changed test file in an opted-in package carries its `//fugaro:labels`.
- A test name below that is not in the code today is a new test.
- Hermetic tests only: `internal/gcpfake`, `internal/testutil`, `t.TempDir()`. No secret-shaped literal.
- Messages are one short line, under about 140 characters, with no decision number or internal name.
- **Always:** run the named tests, plus `go build ./... && gofmt -l . && go vet ./...`; run `go test ./internal/cli/ -run Docs` when a doc changes. **Ask first:** a change to a wire field's meaning, or to the credentials service's code. **Never:** a `.github/workflows` edit, a live cloud call by an agent, or deleting the profile's `claude_accounts` key (job-model J5d-b owns that, F5).
- Rigor is `pro`. The decoupling pass is on (`planning.decoupling: true`).

## Global constraints and review focus

- A shared job never serves a repository the project's `allow_repos` does not admit, and never one of another provider (`Policy.Admits`' first two gates stay). Pinned by T1.
- `fugaro update` stays safe with runs in flight. No job with an execution running is deleted (T7). `TestUpdateLeavesARunInFlightRunning` keeps passing.
- An installation at 0.41.x converges in one `fugaro update` (T7's migration test).
- The `allow-data-to` row keeps its id. Only its OK and severity change (F7). The status document's version doesn't change.

## Slices and tasks

### Slice A: `profile-lists`

#### T1: admission ignores a profile's allow_repos
- Acceptance:
  - `Policy.Admits`, `Policy.AdmissionRefusal` and `Policy.ProfileAllowRepos` (`internal/projectpolicy/profiles.go`) answer from the profile's provider and the project's `allow_repos` alone, whatever `profiles.<p>.allow_repos` the node or the local config holds (D4190). `DerivedProfileScope` goes if nothing else calls it.
  - `Profile.MarshalJSON` (through `config.JobProfile.WithRetiredDefaults`) no longer writes `allow_repos`, so no publish door puts it back in the node (F1).
  - #5528's case: a project whose `standard` Bitbucket profile lists two repositories, and whose project `allow_repos` admits `bitbucket/<ws>/*`, enrols a third repository with no `noteUnservedRepo` line (F2).
  - A repository of another provider, and one the project's `allow_repos` doesn't admit, are still refused.
- Files: `internal/projectpolicy/profiles.go`, `internal/config/config.go`, `internal/projectpolicy/profiles_admission_test.go` (new), `internal/cli/update_unserved_note_test.go` (new).
- Tests: `TestAdmitsIgnoresProfileAllowRepos`, `TestAdmitsStillGatesProviderAndProjectList`, `TestProfileMarshalOmitsAllowRepos`, `TestUpdateNotesNoUnservedRepoForAnExistingProviderProfile`. The existing `internal/credsvc` admission tests keep passing.
- Command: `go test ./internal/projectpolicy/ ./internal/credsvc/ ./internal/infra/ -count=1 && go test ./internal/cli/ -run 'TestUpdateNotesNoUnservedRepo' -count=1`
- Red step: `TestAdmitsIgnoresProfileAllowRepos` fails on main with the "does not admit … its allow_repos is" refusal.
- Depends on: none.
- Commit: `fix(policy): a profile's allow_repos no longer narrows admission`
- Reviewer tier: opus, independent review (admission, read by the credentials service).

#### T2: the retired allow_repos is said, not written
- Acceptance:
  - `fugaro project repos set --job-profile P --allow-repos …` is refused before any write: `profiles.P.allow_repos is retired: the project's allow_repos admits repositories` (D4190, F6). The flag is gone from the help and from `website/content/cli-reference.md`.
  - `fugaro update` prints one line when this machine's config still holds a `profiles.<p>.allow_repos`: `profiles.<p>.allow_repos is ignored: delete it from your local config`. It never refuses over it.
  - `profileKeysLine` (`internal/cli/update_profile_keys.go`) says what is true: `removed %s from the published policy: no run reads them`.
- Files: `internal/cli/project_repos_set.go`, `internal/cli/update_profile_keys.go`, `internal/cli/project_repos_set_test.go`, `internal/cli/update_profile_keys_test.go`, `website/content/cli-reference.md`.
- Tests: `TestProjectReposSetRefusesProfileAllowRepos`, `TestUpdateSaysProfileAllowReposIsIgnored`, the existing `TestUpdateRemovesRetiredProfileKeys` and `TestReleaseNReaderAfterRemoval`, plus the Docs tests.
- Command: `go test ./internal/cli/ -run 'TestProjectReposSet|TestUpdateSaysProfileAllowRepos|TestUpdateRemovesRetiredProfileKeys|TestReleaseNReaderAfterRemoval|Docs' -count=1 && (cd website && npm run check)`
- Red step: `TestProjectReposSetRefusesProfileAllowRepos` fails on main: the flag writes the key.
- Depends on: none.
- Commit: `fix(cli): say a profile's allow_repos is retired instead of writing it`
- Reviewer tier: standard.

#### T3: the write-side subset rule goes
- Acceptance:
  - `localcfg.Config.GateAccounts` is the accounts' own derivation (`DeriveOwnAccounts`), with no profile union (D4191, F3).
  - `validProfileAccounts` keeps its membership and Anthropic-key checks, and drops the exact-list, wildcard and coverage refusals on the write side.
  - `DeriveAccounts` and each helper only it called are deleted (F4).
  - #5217's case publishes: `profiles.standard.claude_accounts: [<a>]` with `claude_accounts.<a>.allow_data_to: [<ws>/*]`, and also with `profiles.standard.allow_repos: [bitbucket/<ws>/*]`. `fugaro update` and `project policy publish` succeed, and the account is published as #5442 publishes a pattern.
- Files: `internal/localcfg/localcfg.go`, `internal/projectpolicy/accounts.go`, `internal/projectpolicy/accounts_test.go`, `internal/localcfg/gate_accounts_test.go` (new), `internal/cli/publish_pattern_reach_test.go`.
- Tests: `TestGateAccountsReadsOwnRecordOnly`, `TestValidProfileAccountsAllowsPatterns`, `TestPublishProfileAccountWithWorkspacePattern`. The existing `TestPublishCarriesPatternReach` keeps passing.
- Command: `go test ./internal/projectpolicy/ ./internal/localcfg/ -count=1 && go test ./internal/cli/ -run 'TestPublish|TestProjectProfile|TestAccountsAdd' -count=1`
- Red step: `TestPublishProfileAccountWithWorkspacePattern` fails on main with "holds \"<ws>/*\", a pattern".
- Depends on: none.
- Commit: `fix(policy): drop the publish-side subset rule a profile's accounts were held to`
- Reviewer tier: opus, independent review (credential reach).

### Slice B: `enrolment-guidance`

#### T4: the account a new repository is missing from is named
- Acceptance:
  - Status's `allow-data-to` row fails when the project has named Claude accounts and none of their `allow_data_to` admits the repository (patterns included, `AdmitRepo`). Its fix is `fugaro accounts allow <account> <repo>`, naming the profile's account when exactly one profile serves the repository and lists one, and `<account>` otherwise (D4192, F7). A project with no named account keeps the info row.
  - `project repos add` prints that same line before its last sentence and doesn't say `is ready` while it holds (F8).
  - `fugaro update`, enrolling a repository that hits the same case, prints the same line once.
  - Nothing writes an account's `allow_data_to` (F9).
- Files: `internal/cli/project_status.go`, `internal/cli/project_enroll_converge.go`, `internal/cli/init_retire.go`, `internal/cli/enrol_account_reach_test.go` (new).
- Tests: `TestReposStatusAllowDataToFailsWithTheFix`, `TestReposStatusAllowDataToPassesOnAPattern`, `TestReposAddNamesTheAccountLine`, `TestUpdateNamesTheAccountLine`.
- Command: `go test ./internal/cli/ -run 'TestReposStatusAllowDataTo|TestReposAddNamesTheAccount|TestUpdateNamesTheAccount|TestReposStatus' -count=1`
- Red step: `TestReposStatusAllowDataToFailsWithTheFix` fails on main: the row is OK.
- Depends on: none.
- Commit: `fix(cli): name the account a new repository is missing from`
- Reviewer tier: standard.

### Slice C: `launch-image`

#### T5: a job for every entry a launch can resolve, and no `base` beside a default
- Acceptance:
  - `ProfileJobEntries` (`internal/projectpolicy/workflowimages.go`) is the marked default entry (`base` when the catalog has none, or has no catalog), every `repo_images` value and every `workflow_images` value, sorted and without repeats. `base` is in it only as the default or as a mapped value (D4195, F12).
  - `infra.profileJobImages` and `ProfileJobs` build from the effective catalog (`ImageCatalogEffective` over the published node), the one the launcher reads (F13).
  - A project with no catalog still gets exactly the `base` job it gets today.
- Files: `internal/projectpolicy/workflowimages.go`, `internal/infra/profilejobs.go`, `internal/projectpolicy/workflowimages_entries_test.go` (new), `internal/infra/profilejobs_entries_test.go` (new).
- Tests: `TestProfileJobEntriesIsTheDefaultNotBase`, `TestProfileJobEntriesCarriesRepoImages`, `TestProfileJobsBuildFromTheEffectiveCatalog`, `TestProfileJobsNoCatalogKeepsBase`.
- Command: `go test ./internal/projectpolicy/ ./internal/infra/ -run 'TestProfileJob' -count=1`
- Red step: `TestProfileJobEntriesIsTheDefaultNotBase` fails on main: the set is `[base, <entry>]`.
- Depends on: none.
- Commit: `feat(infra): deploy the default entry's job and every repo_images entry's`
- Reviewer tier: opus (the job set `fugaro update` deploys).

#### T6: the launch resolves an unmapped workflow, and every surface says the same
- Acceptance:
  - With no `workflow_images` key, `launchProjectJob` resolves the entry with `catalog.JobImage` over the effective catalog and `repo_images` (repository map, then tags, then the marked default), and lands on `gcp.ProfileJobName(profile, entry)` (D4193, F10). `workflowRunsTheBaseJobImage` goes if nothing else calls it; `update`'s drop of default-valued keys (D3931) uses the new rule.
  - When the entry isn't in `ProfileJobEntries`, the launch is refused before any execution: `entry <e>'s job is not deployed: run fugaro update` (D4194).
  - A workflow that states its own image or Dockerfile is refused as it is today.
  - Status's `image-map` row reports the entry this same function returns. `image map set`'s sentence says the repository runs the entry once `fugaro update` has deployed its job (F11).
  - #5530's case: catalog of one entry `team` marked default, three repositories mapped, a fourth with no key and no `repo_images` entry. It lands on `fugaro-p-standard-team-…`.
- Files: `internal/cli/project_job.go`, `internal/cli/project_status.go`, `internal/cli/image_map.go`, `internal/cli/launch_unmapped_entry_test.go` (new).
- Tests: `TestLaunchUnmappedWorkflowLandsOnTheDefaultEntry`, `TestLaunchUnmappedWorkflowReadsRepoImages`, `TestLaunchRefusesAnUndeployedEntry`, `TestReposStatusImageMapIsTheLaunchAnswer`, and the existing `TestLaunchProjectJob*`.
- Command: `go test ./internal/cli/ -run 'TestLaunchUnmapped|TestLaunchRefusesAnUndeployed|TestReposStatusImageMap|TestLaunchProjectJob|TestImageMap' -count=1`
- Red step: `TestLaunchUnmappedWorkflowLandsOnTheDefaultEntry` fails on main: the job is `fugaro-p-standard-base-…`.
- Depends on: T5 (reads `ProfileJobEntries`' new answer), T4 (both write `project_status.go`).
- Commit: `fix(launch): an unmapped workflow runs the entry repo_images or the default picks`
- Reviewer tier: standard.

#### T7: update retires the old `base` job
- Acceptance:
  - An installation at 0.41.x (a `base` job, a team entry marked default) converges in one `fugaro update`: the default entry's job is deployed and `base` is deleted (D4195, F15).
  - A `base` job with an execution running is not deleted. `update` says so in one line and the next `update` retires it. Settle U2 first: if Terraform would delete the job anyway, add the guard here.
  - `TestUpdateLeavesARunInFlightRunning` keeps passing.
  - The release notes' `### For operators` entry: run `fugaro update`; teammates `brew upgrade`, since an older CLI's launch of an unmapped workflow targets the deleted `base` job.
- Files: `internal/infra/profilejobs.go`, `internal/infra/profilejobs_retire_test.go` (new), `internal/cli/update_base_job_test.go` (new), the release's notes under `docs/releases/`.
- Tests: `TestUpdateRetiresBaseBesideADefault`, `TestUpdateKeepsBaseWithARunInFlight`, `TestUpdateLeavesARunInFlightRunning`.
- Command: `go test ./internal/infra/ -run 'TestProfileJob|TestRetire' -count=1 && go test ./internal/cli/ -run 'TestUpdateRetiresBase|TestUpdateKeepsBase|TestUpdateLeavesARunInFlightRunning' -count=1`
- Red step: `TestUpdateRetiresBaseBesideADefault` fails on main: `base` stays.
- Depends on: T5 (both write `internal/infra/profilejobs.go`, and the retirement reads T5's entry set).
- Commit: `feat(update): retire the base job once the default entry has its own`
- Reviewer tier: opus (deletes a deployed job; in-flight rule).

## Parallel execution

| Level | Tasks |
| --- | --- |
| 1 | T1, T2, T3, T4, T5 |
| 2 | T6, T7 |

Critical path: two levels. `fugaro plan graph` names T4 → T6 (T5 → T6 and T5 → T7 are as long). No edge is broken, so the path is the same before and after the pass.

### The dependencies the plan broke and kept

- No edge was broken. The decoupling pass is on, and each kept edge has its reason below.
- T6 needs T5: kept. T6 needs `ProfileJobEntries`' new answer at test time (behaviour), and a contract would add two tasks without shortening a two-level path.
- T6 needs T4: kept, for one file (`project_status.go`).
- T7 needs T5: kept, for one file (`internal/infra/profilejobs.go`) and because the retirement reads T5's entry set.
- The module edge `enrolment-guidance` → `profile-lists` carries no task edge. D4190 settled what the lists mean, and T4 reads only the accounts' own lists.

### Shared files

| File | Level 1 | Level 2 |
| --- | --- | --- |
| `internal/projectpolicy/profiles.go` | T1 | |
| `internal/config/config.go` | T1 | |
| `internal/cli/project_repos_set.go`, `update_profile_keys.go`, `website/content/cli-reference.md` | T2 | |
| `internal/localcfg/localcfg.go`, `internal/projectpolicy/accounts.go` | T3 | |
| `internal/cli/project_enroll_converge.go`, `internal/cli/init_retire.go` | T4 | |
| `internal/cli/project_status.go` | T4 | T6 |
| `internal/projectpolicy/workflowimages.go` | T5 | |
| `internal/infra/profilejobs.go` | T5 | T7 |
| `internal/cli/project_job.go`, `internal/cli/image_map.go` | | T6 |

No level holds two writers of one file.

### Contract changes anticipated

None.

## Checks

- **Check 1220 (owner-run, after the release and `fugaro update`).** On a project whose profile names an account: set the account's `allow_data_to` to `[<ws>/*]` and the project's `allow_repos` to `bitbucket/<ws>/*`, create a new repository under `<ws>`, run `fugaro update` once, then `fugaro run --repo bitbucket/<ws>/<new>`. Passes when `update` refuses nothing and prints no unserved note, the run's execution is on the default entry's job (not `…-base-…`), and `gcloud run jobs list` shows no `base` job beside a team default.

Checks 1221–1229 are reserved and unused.

## After-deploy steps

T7's release notes carry the `### For operators` entry: `fugaro update`, and `brew upgrade` for every teammate.
