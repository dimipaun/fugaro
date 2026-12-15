# Reconciliation: enrolment after 0.41.0

Checked against `main` at `da47803dbe`, 2026-12-14. Amended after review rounds 1 and 2, the same day. Where this disagrees with `spec.md`, this wins.

## Capability map

Approved by the owner 2026-12-14. After round 2 the owner moved the removal of per-credential repository lists to its own spec (D4199).

| Module | Responsibility | Depends on |
| --- | --- | --- |
| `profile-lists` | A profile's `allow_repos` stops narrowing admission, and the write-side subset rule goes (#5217, second comment; #5528) | none |
| `launch-image` | Which job a launch lands on when a workflow has no `workflow_images` key, and the `base` job (#5530, #5217's first comment) | none |
| ~~`enrolment-guidance`~~ | Moved to `retire-allow-data-to` (D4199): once no credential carries a repository list, enrolling has no list to name | — |

#5529 (the stale `job-and-grant` row) is a separate issue and out of scope.

## Assumptions

- A1. "The account" in #5528 and #5217 is a named Claude account in `claude_accounts.<n>`. A profile names it in `profiles.<p>.claude_accounts`.
- A2. Making a workspace pattern a whole enrolment (#5217's goal) means that, after this spec, one `fugaro accounts allow <a> '<ws>/*'` per account is enough, done once. No list is edited per repository. `retire-allow-data-to` removes even that step.
- A3. Nothing here changes the credentials service's own admission rule. The service reads `Policy.Admits`, `Policy.ProfileAllowRepos`, the shared rows the deployer writes, and the accounts block, and follows them.

## Findings

### profile-lists

- **F1 (Rule).** A profile's `allow_repos` is half retired. `update`'s tail step (`removeRetiredProfileKeys`, `internal/cli/update_profile_keys.go`, job-model P2) deletes it from the published node, saying "no release reads them any more". But every publish writes it back (the `json:"allow_repos,omitempty"` tag on `config.JobProfile`, marshalled by `Profile.MarshalJSON`), and `project policy publish` runs no tail step. Several readers still use the list:
  - `Policy.Admits` and `Policy.ProfileAllowRepos` (`internal/projectpolicy/profiles.go`), which `infra.SharedRepo`, `internal/credsvc` and `doctor_bitbucket_shared.go` ask;
  - `infra.sharedJobRepos` (`internal/infra/tfvars.go`), which writes the credentials service's shared rows;
  - `infra.CredentialsServiceServesProfile` (`internal/infra/jobsurvivors.go`).
- **F2 (Wrong, #5528 step 1).** The note "add profiles.standard-bitbucket" comes from `noteUnservedRepo` (`internal/cli/init_retire.go`), which fires when `infra.SharedRepo` finds no profile that admits the repository. A default-named profile's list is already ignored (`DerivedProfileScope`), unless the profile names `claude_accounts` or mounts `bitbucket-token`. #5528's `standard` names an account, so its list gated the repository, and `ProfileToAdd` then named a new profile. Once the list is retired (D4190), no note fires. The note stays right when no profile of that provider exists.
- **F3 (Rule, #5217 second comment).** Both refusals quoted in the comment come from the old subset rule (D3), still applied on the write side:
  - `localcfg.Config.GateAccounts` unions `projectpolicy.DeriveAccounts` into the gate;
  - the pattern refusal is in `DeriveAccounts`;
  - the wildcard and coverage refusals are in `validProfileAccounts` when `strict`.

  no-repo-credential-tie D3805/R4b promised to remove it on the write side in N+1, and N+1 has shipped.
- **F4 (Exists).** #5442 handles patterns in `DeriveOwnAccountsAdmitting`, the derivation the publish uses. The release behind accepts provider-qualified reach patterns (`accountPatternVersion` is 14 in both v0.40.0 and v0.41.0). `DeriveAccounts` is reached only through `GateAccounts`.
- **F5 (Rule).** A profile's `claude_accounts` still selects per-account jobs (`projectJobAccountFor`, `internal/cli/project_job.go`; `config.ProjectJobAccounts`). Deleting the key is job-model J5d-b's work (D3805). This spec removes only the gate that reads it.
- **F6 (Exists).** `fugaro project repos set --job-profile P --allow-repos …` (`internal/cli/project_repos_set.go`) writes `profiles.P.allow_repos`. `website/content/cli-reference.md` documents it.
- **F16 (Rule, review 1).** The decoder's Bitbucket-token rules (`validBitbucketProfile`, `validBitbucketProfileRepos`, run by `Decode` for every reader, the release behind included) require a profile that mounts `bitbucket-token` to write its own exact `allow_repos`. So the writer keeps writing the list unchanged, and only this release's readers stop reading it (T1). `CheckSharedJobProfile` already keeps a token-mounting profile off shared jobs, so T1 widens no mounted token.
- **F17 (Gap, review 1).** With the profile's list ignored, a repository the project admits can select any profile of its provider through its own fugaro.yaml `profile:` (`internal/runner/project.go` says the list prevented that). This follows from D4190, and the release notes say so.
- **F21 (Gap, review 1–3).** Without `DeriveAccounts`' union, an account a profile names whose own reach is empty (every repository removed, or a pattern no allow-list entry qualifies) drops out of the published block. `validProfileAccounts`' membership check, which runs on every reader's `Decode`, would then refuse the node. With every repository removed, `projectSecretContainers` also makes no token copy, and `projectAccountMount` refuses the deploy. The union existed for this case (`GateAccounts`' comment). So T3 leaves such an account off the published profile and off the deployed jobs, with a warning, and the membership check stays as it is.
- **F22 (Wrong, review 2).** Dropping `sharedJobRepos`' profile branch leaves its fallback: the repositories this machine's config records. That is narrower than the project's admission, so a repository admitted only by a pattern stays unserved. The row must state the provider-wide value `<provider>/*/*`. `pairShared` (`internal/credsvc/review.go`) matches it with `AdmitRepo` and then ANDs `p.Admits` (the project's `allow_repos`), failing closed on an unreadable policy. The shared-row decoder (`credentialsServiceSharedJobAccounts`) accepts any non-empty entry. `sharedRowReposComeFromTheMachine` and `unionSharedRepos` then become dead or constant.

### launch-image

- **F10 (Wrong, #5530).** With no `workflow_images` key, `launchProjectJob` (`internal/cli/project_job.go`) only checks that the workflow's image equals the `base` job's (`workflowRunsTheBaseJobImage`), then lands on `base`. `repo_images` reaches a launch only through `update`'s job-model step (`update_job_model_migrate.go`), which plans nothing for a repository it couldn't read.
- **F11 (Wrong).** Three surfaces describe a rule the launch doesn't apply: `image map set` (`internal/cli/image_map.go`), `repos add`'s "is ready", and status's `image-map` row (`reposStatusRowImageOf`).
- **F12 (Gap).** The `base` job's image is the catalog's marked default (`infra.projectJobImage`). When that default isn't `base`, two jobs run one image, and `base` is the misleading name. `ProfileJobEntries` (`internal/projectpolicy/workflowimages.go`) is `base` plus the `workflow_images` values. The runner computes the same set (`profileJobCandidates`, `internal/runner/projectjob.go`).
- **F13 (Gap).** The deployer and the launcher can read different catalogs: `infra.profileJobImages` reads `lc.ImageCatalog`, while the launcher reads `ImageCatalogEffective(published)`.
- **F14 (Rule).** D3930 (workspace-pattern-enrolment) sends an unmapped workflow to "the default entry's job", which a review amended to mean `base`. D4195 amends D3930.
- **F15 (Exists, review 1).** `update` already retires a profile job nothing declares, and skips one with an execution running (`retireProjectJobs`, `internal/cli/update_retire_jobs.go`; `infra.JobInFlight`). This is pinned by `TestUpdateRetiresAProfileJobTheConfigStoppedDeclaring` and `TestUpdateKeepsAProfileJobARunIsInFlightOn`. A 0.41.x teammate's launch of an unmapped workflow targets the deleted `base` job, so the release notes name `brew upgrade` (D3931's precedent).
- **F20 (Wrong, review 1).** A computed entry set can't tell whether a job is deployed. After `brew upgrade` and before `fugaro update`, such a check would pass and the launch would fail at Cloud Run after the claim. An entry pinned by `image_name:` or `needs:` isn't in the default-plus-maps set either. So D4194's refusal asks whether the job exists, and its fix runs `update` in the repository's checkout, which records and deploys a pinned entry (T6).

### Moved to `retire-allow-data-to`

These findings belong to removing per-credential repository lists and go into that spec's reconciliation:
- F7 (status's `allow-data-to` row only informs);
- F8 (`repos add` says "is ready" with no account reaching the repository);
- F9 (repositories and credentials stay independent);
- F18 (the readers of an account's reach);
- F19 (an account with no list serves nothing today; providers are open).

Round 2 also found these readers keyed on a non-empty list, not on `AllowsData`:
- `infra.projectSecretContainers` and `projectAccountMount` (the project-wide token copy);
- `secrets.go`: `projectScopeName`, `projectWideAccepted`, `projectSecretAllowed`;
- `internal/routing/migrate.go` (its own matcher);
- the managed fence `accountsAdd*` (`accounts_managed.go`);
- key credentials (`keyCredentialBySecret`);
- `validReachPattern`'s refusals of `*` and `bitbucket/*/*`;
- the surfaces that name `accounts allow`, `--repos` or the lists: `doctor.go`, `settings_set.go`, `report_exempt.go`, `root.go`, `accounts_add_converge.go`, `accounts_rm.go`, and the plugin's `setup` skill and its references.

## Decisions

| # | Question | Recommendation | Alternative | Answer |
| --- | --- | --- | --- | --- |
| D4190 | A profile's `allow_repos`: retire it fully, or keep it live? (F1, F2, F6, F16, F17) | Retire it: admission is the project's `allow_repos` plus the profile's provider, for every reader | Keep it live: stop deleting it from the node and allow patterns. Reverses job-model P2 | **Retire it**, 2026-12-14, owner: as recommended. *Amended after review:* the writer is unchanged (F16), and the credentials service's shared rows are covered (F22) |
| D4191 | The write-side subset rule (D3805): remove it, or teach it patterns? (F3, F4, F21) | Remove it now: N+1 has shipped | Qualify patterns as #5442 does | **Remove it now**, 2026-12-14, owner: as recommended |
| D4192 | `repos add` prints `fugaro accounts allow`, or writes `allow_data_to`? | Print it | Write it | **Print**, 2026-12-14, owner. **Superseded by D4196**, which moves to `retire-allow-data-to` (D4199). This spec adds no account guidance |
| D4193 | An unmapped workflow at launch: the launch resolves it, or `image map set` writes keys? (F10, F11, F13) | The launch resolves it: `repo_images`, then the marked default, landing on that entry's job. The deployer deploys a job for the default and every `repo_images` entry, from the effective catalog. Status uses the same resolver | `image map set` writes `workflow_images` keys | **The launch resolves it**, 2026-12-14, owner: as recommended |
| D4194 | The resolved entry's job isn't deployed: refuse, or run on `base`? | Refuse in one line before the claim | Run on `base` with an info line | **Refuse**, 2026-12-14, owner: as recommended. *Amended after review (F20):* the refusal asks whether the job exists, and names `update` in the repository's checkout |
| D4195 | The `base` job: drop it, or keep it and fix only the fallback? (F12, F14, F15) | Drop it: the marked default's own job is the fallback | Keep `base` | **Drop it**, 2026-12-14, owner: as recommended |
| D4196 | Should an account serve every repository by default? | Yes. No list, or `["*"]`, means every repository the project admits, and a written list narrows | Retire `allow_data_to` for accounts | **Retire the lists**, 2026-12-14, owner. *Not the recommendation.* **Moved to `retire-allow-data-to`** (D4199) |
| D4197 | Should anything flag an account that serves every repository? | No | Warn, as for an open provider | **No warning**, 2026-12-14, owner: as recommended. Moved with D4196 |
| D4198 | Providers' `allow_data_to`? | — (the owner's own call) | — | **Retire it too**, 2026-12-14, owner: every model provider serves every repository the project admits, and the "open provider" warnings go. Moved with D4196 |
| D4199 | Where does the list removal live? | Its own spec, `retire-allow-data-to`: this spec ships the enrolment and launch-image fixes, and the credential-scope change gets its own reconciliation and review | Keep it here: about 12–14 tasks, and the enrolment fixes wait | **Its own spec**, 2026-12-14, owner: as recommended |

The owner also answered three questions for `retire-allow-data-to`, to be numbered there:
- the default account (`project_secrets.claude-oauth-token`) follows the same rule;
- key credentials (`--type anthropic|openrouter`) serve every admitted repository, as providers do;
- on a managed project, only the owner's terminal may declare or store an account, and an agent session is refused with the line to run.

The spec's own asks, answered:

- #5528 "note names the existing profile": D4190. No note fires.
- #5528 "a status row for each list": the profile's list is retired (D4190), and the account's list goes in `retire-allow-data-to`.
- #5528 "`repos add` writes both, or prints both": the profile list needs nothing (D4190). The account list is removed by `retire-allow-data-to`. Until then, one `fugaro accounts allow <a> '<ws>/*'` per account covers a workspace (D4191, #5442).
- #5530's three asks: D4193, D4194 and D4195.
- #5217's second comment: both refusals go (D4191).

## Open tensions and open items

- **Follow-up, not in this plan:** a source-built catalog entry gets the default's image until it is first built (`infra.profileJobImages`' fallback). A `repo_images` value's new job (T5) could then run the default's image under its own name. `workflow_images` entries already behave this way.
- **Next:** write and reconcile `retire-allow-data-to` (D4196–D4199 and the three answers above).
- **For T1's reviewer (round 3, not settled):** confirm that no profile job outside the shared jobs still mounts `bitbucket-token`. F16 relies on `CheckSharedJobProfile`, which covers shared jobs only, and with F17 a repository could select such a profile through `profile:`.
- **T3 is large (round 3):** deleting `DeriveAccounts` reaches five test files beyond its four code files. If the run finds it too big, it splits the deletion into a follow-up task.

## UNVERIFIED

- **U1.** Whether #5530's `fugaro-p-standard-base-…` job ran the plain base image (F13) or the team image under the `base` name (F12). The owner can settle it with `gcloud run jobs describe fugaro-p-standard-base-… --region <region> --format='value(spec.template.spec.template.spec.containers[0].image)'`. The plan fixes both causes either way.
- **U2.** Settled by review: see F15.
- **U3.** Whether a prebuilt catalog entry's image (`source: image`) carries a runner older than the release. Such a runner's `profileJobCandidates` wouldn't know the default entry's own job (F12), and its runs would halt. T5 reads how a prebuilt entry gets the runner and reports what it finds.
