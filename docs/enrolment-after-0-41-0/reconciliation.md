# Reconciliation: enrolment after 0.41.0

Checked against `main` at `da47803dbe`, 2026-12-14. Amended after review round 1, the same day. Where this disagrees with `spec.md`, this wins.

## Capability map

Three modules, approved by the owner 2026-12-14.

| Module | Responsibility | Depends on |
| --- | --- | --- |
| `profile-lists` | What a profile's `allow_repos` and `claude_accounts` still mean at publish, update and launch (#5217, second comment) | none |
| `enrolment-guidance` | Enrolling a repository is one step: no account list to edit (#5528) | `profile-lists` |
| `launch-image` | Which job a launch lands on when a workflow has no `workflow_images` key, and the `base` job (#5530, #5217's first comment) | none |

#5529 (the stale `job-and-grant` row) is a separate issue and out of scope.

## Assumptions

- A1. "The account" in #5528 and #5217 is a named Claude account in `claude_accounts.<n>`. A profile names it in `profiles.<p>.claude_accounts`.
- A2. Making a workspace pattern a whole enrolment (#5217's goal) means one `fugaro update` after a repository appears under `ws/*`. No list is edited per repository.
- A3. Nothing in the spec asks to change the credentials service's own admission rule. The service reads `Policy.Admits`, `Policy.ProfileAllowRepos`, the shared rows the deployer writes, and the accounts block, and follows whatever those answer.
- A4. D4196 covers every Claude account, the default one included, so `project_secrets.claude-oauth-token.allow_data_to` goes too. Other `project_secrets` entries keep their lists. The owner should confirm this.

## Findings

### profile-lists

- **F1 (Rule).** A profile's `allow_repos` is half retired. `update`'s tail step (`removeRetiredProfileKeys`, `internal/cli/update_profile_keys.go`, job-model P2) deletes it from the published node, saying "no release reads them any more". But every publish writes it back (the `json:"allow_repos,omitempty"` tag on `config.JobProfile`, marshalled by `Profile.MarshalJSON`), and `project policy publish` runs no tail step. Several readers still use the list:
  - `Policy.Admits` and `Policy.ProfileAllowRepos` (`internal/projectpolicy/profiles.go`), which `infra.SharedRepo`, `internal/credsvc` and `doctor_bitbucket_shared.go` ask;
  - `infra.sharedJobRepos` (`internal/infra/tfvars.go`), which writes the credentials service's shared rows;
  - `infra.CredentialsServiceServesProfile` (`internal/infra/jobsurvivors.go`).
- **F2 (Wrong, #5528 step 1).** The note "add profiles.standard-bitbucket" comes from `noteUnservedRepo` (`internal/cli/init_retire.go`). It fires when `infra.SharedRepo` finds no profile that admits the repository. A default-named profile's list is already ignored (`DerivedProfileScope`), unless the profile names `claude_accounts` or mounts `bitbucket-token`. #5528's `standard` names an account, so its list gated the repository, and `ProfileToAdd` then named a new profile. Once the list is retired (D4190), the existing Bitbucket profile admits the repository and no note fires. The note stays right when no profile of that provider exists.
- **F3 (Rule, #5217 second comment).** Both refusals quoted in the comment come from the old subset rule (D3), still applied on the write side. `localcfg.Config.GateAccounts` unions `projectpolicy.DeriveAccounts` into the gate. The pattern refusal is in `DeriveAccounts`; the wildcard and coverage refusals are in `validProfileAccounts` when `strict`. no-repo-credential-tie D3805/R4b promised to remove it on the write side in N+1, and N+1 has shipped.
- **F4 (Exists).** #5442 handles patterns in `DeriveOwnAccountsAdmitting`, the derivation the publish uses. `DeriveAccounts` is reached only through `GateAccounts`.
- **F5 (Rule).** A profile's `claude_accounts` still selects per-account jobs (`projectJobAccountFor`, `internal/cli/project_job.go`; `config.ProjectJobAccounts`). Deleting the key is job-model J5d-b's work (D3805). This spec removes only the gate that reads it.
- **F6 (Exists).** `fugaro project repos set --job-profile P --allow-repos …` (`internal/cli/project_repos_set.go`) writes `profiles.P.allow_repos`, and `website/content/cli-reference.md` documents it.
- **F16 (Rule, review).** The policy decoder's Bitbucket-token rules (`validBitbucketProfile`, `validBitbucketProfileRepos`, run by `Decode` for every reader, including the release behind) require a profile that mounts `bitbucket-token` to write its own exact `allow_repos`. If the writer stopped writing the list, the release behind would refuse the whole node. So the writer keeps writing it unchanged, and the tail step keeps removing it; only this release's readers stop reading it (T1).
- **F17 (Gap, review).** With the profile's list ignored, a repository the project admits can select any profile of its provider through its own fugaro.yaml `profile:` (`internal/runner/project.go` says the list prevented that). This follows from D4190, and the release notes say so.

### enrolment-guidance

- **F7 (Exists, #5528 ask 2).** `project repos status`'s `allow-data-to` row (`reposStatusRowAllowDataToOf`, `internal/cli/project_status.go`) only informs. It never names a fix.
- **F8 (Gap).** `project repos add` (`reposEnrolmentReport`, `internal/cli/project_enroll_converge.go`) says `fugaro run --repo R is ready` even when no account reaches R. Under D4196 every account reaches R, so the sentence becomes true.
- **F9 (Rule).** If enrolling a repository widened a credential's reach as a side effect, it would tie repositories to credentials (the owner's 2026-12-08 ruling). D4196 removes the per-repository reach altogether, so no step remains to tie.
- **F18 (Exists).** An account's reach is read in five places today. Each reads the published `accounts.<n>.allow_data_to` (or its local source), so publishing every account's reach as the project's admission leaves all five correct with no change of their own:
  - local `ClaudeAccount.AllowsData` (`internal/config/claude_accounts.go`);
  - the publish derivation `DeriveOwnAccountsAdmitting` (`internal/projectpolicy/accounts_own.go`);
  - the launcher's `checkProjectJobAccountCovers` (`internal/cli/project_job.go`);
  - the runner's `checkProjectJobAccount` (`internal/runner/projectjob.go`);
  - the credentials service's `admittedAccounts`.
- **F19 (Exists).** An account with no `allow_data_to` serves nothing today (`AllowsData` matches listed entries only), and `accounts add` always writes a list (`--repos` defaults to the checkout's origin). Providers already work the other way round: no list, or `["*"]`, means every repository (`config.OpenProviders`).

### launch-image

- **F10 (Wrong, #5530).** With no `workflow_images` key, `launchProjectJob` (`internal/cli/project_job.go`) only checks that the workflow's image equals the `base` job's (`workflowRunsTheBaseJobImage`), then lands on `base`. `repo_images` reaches a launch only through `update`'s job-model step (`update_job_model_migrate.go`), which plans nothing for a repository it couldn't read.
- **F11 (Wrong).** Three surfaces describe a rule the launch doesn't apply: `image map set` (`internal/cli/image_map.go`), `repos add`'s "is ready", and status's `image-map` row (`reposStatusRowImageOf`).
- **F12 (Gap).** The `base` job's image is the catalog's marked default (`infra.projectJobImage`). When that default isn't `base`, there are two jobs for one image, and `base` is the misleading name. `ProfileJobEntries` (`internal/projectpolicy/workflowimages.go`) is `base` plus the `workflow_images` values, and the runner computes the same set (`profileJobCandidates`, `internal/runner/projectjob.go`).
- **F13 (Gap).** The deployer and the launcher can read different catalogs. `infra.profileJobImages` reads `lc.ImageCatalog`, while the launcher reads `ImageCatalogEffective(published)`.
- **F14 (Rule).** D3930 (workspace-pattern-enrolment) sends an unmapped workflow to "the default entry's job", which a review amended to mean `base`. D4195 amends D3930.
- **F15 (Exists, review).** `update` already retires a profile job nothing declares, and skips one with an execution running (`retireProjectJobs`, `internal/cli/update_retire_jobs.go`; `infra.JobInFlight`). This is pinned by `TestUpdateRetiresAProfileJobTheConfigStoppedDeclaring` and `TestUpdateKeepsAProfileJobARunIsInFlightOn`. T7 reuses it. A 0.41.x teammate's launch of an unmapped workflow targets the deleted `base` job, so the release notes name `brew upgrade` (D3931's precedent).
- **F20 (Wrong, review).** A computed entry set can't tell whether a job is deployed. After `brew upgrade` and before `fugaro update`, the new launcher would pass that check and fail at Cloud Run after the claim. And an entry a workflow pins with `image_name:` or `needs:` isn't in the default-plus-maps set, so "run fugaro update" alone would never clear it. D4194's refusal therefore asks whether the job exists, and its fix runs `update` in the repository's checkout, which records and deploys a pinned entry (T6).

## Decisions

| # | Question | Recommendation | Alternative | Answer |
| --- | --- | --- | --- | --- |
| D4190 | A profile's `allow_repos`: retire it fully, or keep it live? (F1, F2, F6, F16, F17) | Retire it: admission is the project's `allow_repos` plus the profile's provider, for every reader. The writer keeps writing the list for the release behind (F16) | Keep it live: stop deleting it from the node and allow patterns. Reverses job-model P2 | **Retire it**, 2026-12-14, owner: as recommended. *Amended after review:* the writer is unchanged (F16), and the credentials service's shared rows are covered too (F1) |
| D4191 | The write-side subset rule (D3805): remove it, or teach it patterns? (F3, F4) | Remove it now: N+1 has shipped, and the read side already dropped it | Qualify patterns as #5442 does | **Remove it now**, 2026-12-14, owner: as recommended |
| D4192 | `repos add` prints `fugaro accounts allow`, or writes `allow_data_to` itself? (F7–F9) | Print it | Write it | **Print**, 2026-12-14, owner: as recommended. **Superseded by D4196** the same day: no account list is left to name |
| D4193 | An unmapped workflow at launch: the launch resolves it, or `image map set` writes keys? (F10, F11, F13) | The launch resolves it: `repo_images`, then the marked default, landing on that entry's job. The deployer deploys a job for the default and every `repo_images` entry, from the effective catalog. Status uses the same resolver | `image map set` writes `workflow_images` keys | **The launch resolves it**, 2026-12-14, owner: as recommended |
| D4194 | The resolved entry's job isn't deployed: refuse, or run on `base`? | Refuse in one line before the claim | Run on `base` with an info line | **Refuse**, 2026-12-14, owner: as recommended. *Amended after review (F20):* the refusal asks whether the job exists, and names `update` in the repository's checkout |
| D4195 | The `base` job: drop it, or keep it and fix only the fallback? (F12, F14, F15) | Drop it: the marked default's own job is the fallback. `update` retires the old one | Keep `base` | **Drop it**, 2026-12-14, owner: as recommended |
| D4196 | Should an account serve every repository by default? (F7, F8, F18, F19) | Yes. No list, or `["*"]`, means every repository the project admits, and a written list still narrows (as for providers) | Retire `allow_data_to` for accounts altogether | **Retire the lists**, 2026-12-14, owner. *Not the recommendation.* Every Claude account serves every repository the project admits. `accounts allow` and `accounts deny` go, `accounts add` writes no list, and `update` removes the key from the local config. The published `accounts.<n>.allow_data_to` is the project's `allow_repos`, so every reader of this release and the release behind stays correct (F18). A4 extends this to the default account |
| D4197 | Should anything flag an account that serves every repository? | No: it is the normal state, so status says it as info | Warn, as for an open provider | **No warning**, 2026-12-14, owner: as recommended |

The spec's own asks, answered:

- #5528 "note names the existing profile": settled by D4190.
- #5528 "a status row for each list": the profile's list is retired (D4190) and the account's list is gone (D4196). The `allow-data-to` row says every account serves the repository.
- #5528 "`repos add` writes both, or prints both": neither is needed. Enrolling is one step (D4190, D4196).
- #5530's three asks: D4193, D4194 and D4195. The status row reports the launch's own answer.
- #5217's second comment: both refusals go (D4191). Neither list exists to block a pattern any more (D4190, D4196).

## Open tensions and open items

- **Confirm A4**: the default account's `project_secrets` list goes with D4196.
- **Follow-up, not in this plan:** a source-built catalog entry gets the default's image until it is first built (`infra.profileJobImages`' fallback). A `repo_images` value's new job (T5) could then run the default's image under its own name. This is how `workflow_images` entries already behave, so it is listed here rather than fixed.

## UNVERIFIED

- **U1.** Whether #5530's `fugaro-p-standard-base-…` job ran the plain base image (F13) or the team image under the `base` name (F12). The owner can settle it with `gcloud run jobs describe fugaro-p-standard-base-… --region <region> --format='value(spec.template.spec.template.spec.containers[0].image)'`. The plan fixes both causes either way.
- **U2.** Settled by review: see F15.
- **U3.** Whether a prebuilt catalog entry's image (`source: image`) carries a runner older than the release. Such a runner's `profileJobCandidates` wouldn't know the default entry's own job (F12), and its runs would halt. Settled by reading how a prebuilt entry's image gets the runner binary. T5 checks this and reports it.
