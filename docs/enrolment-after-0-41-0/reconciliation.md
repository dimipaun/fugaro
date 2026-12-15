# Reconciliation: enrolment after 0.41.0

Checked against `main` at `da47803dbe`, 2026-12-14. Where this disagrees with `spec.md`, this wins.

## Capability map

Three modules, approved by the owner 2026-12-14.

| Module | Responsibility | Depends on |
| --- | --- | --- |
| `profile-lists` | What a profile's `allow_repos` and `claude_accounts` still mean at publish, update and launch (#5217, second comment) | none |
| `enrolment-guidance` | When a new repository is short a list entry, the command that names it (#5528) | `profile-lists` |
| `launch-image` | Which job a launch lands on when a workflow has no `workflow_images` key, and the `base` job (#5530, #5217's first comment) | none |

#5529 (the stale `job-and-grant` row) is a separate issue and out of scope.

## Assumptions

- A1. "The account" in #5528 and #5217 is a named Claude account in `claude_accounts.<n>`, which a profile names in `profiles.<p>.claude_accounts`.
- A2. Making a workspace pattern a whole enrolment (#5217's goal) means one `fugaro update` after a repository appears under `ws/*` is enough. No list is edited per repository.
- A3. Nothing in the spec asks to change the credentials service's own admission rule. The service reads `Policy.Admits` and `Policy.ProfileAllowRepos`, and follows whatever those answer.

## Findings

### profile-lists

- **F1 (Rule).** A profile's `allow_repos` is half retired. `update`'s tail step (`removeRetiredProfileKeys`, `internal/cli/update_profile_keys.go`, job-model P2) deletes `allow_repos` and `claude_accounts` from the published node, saying "no release reads them any more". But every publish puts them back (`Profile.MarshalJSON`), and `project policy publish` runs no tail step. Meanwhile `Policy.Admits` and `Policy.ProfileAllowRepos` (`internal/projectpolicy/profiles.go`) still read the list when the node holds it. Those two are what `infra.SharedRepo`, `internal/credsvc` (`server.go`, `identity_scope.go`, `review.go`) and `doctor_bitbucket_shared.go` all ask. So whether the list counts depends on which publish wrote the node last.
- **F2 (Wrong, #5528 step 1).** The note "add profiles.standard-bitbucket" comes from `noteUnservedRepo` (`internal/cli/init_retire.go`). It fires when `infra.SharedRepo` finds no profile that admits the repository, and that check runs mid-update, against a node still holding the profile's list (F1). `ProfileToAdd` then names a new profile, because `standard` already exists. Once the list is retired (D4190), the existing Bitbucket profile admits the repository and the note doesn't fire. The note stays right for its other case: no profile of that provider exists at all.
- **F3 (Rule, #5217 second comment).** The two refusals quoted in the comment both come from the old subset rule (D3), still applied on the write side. `localcfg.Config.GateAccounts` unions `projectpolicy.DeriveAccounts` (the profile-derived accounts) into the gate. The pattern refusal is in `DeriveAccounts`. The wildcard and coverage refusals are in `validProfileAccounts` when `strict`. no-repo-credential-tie D3805/R4b kept the rule on the write side "one more release" and set its removal for N+1. The read side dropped it then, and N+1 has long shipped.
- **F4 (Exists).** #5442 handles workspace patterns in `DeriveOwnAccountsAdmitting`, which is the derivation the publish uses. `DeriveAccounts` is now reached only through `GateAccounts`. Once the gate drops it (D4191), `DeriveAccounts` and its own helpers have no caller left.
- **F5 (Rule).** A profile's `claude_accounts` still selects per-account jobs (`projectJobAccountFor`, `internal/cli/project_job.go`; `config.ProjectJobAccounts`). Deleting the key is job-model J5d-b's work (D3805). This spec removes only the gate that reads the key, not the key itself.
- **F6 (Exists).** `fugaro project repos set --job-profile P --allow-repos …` (`internal/cli/project_repos_set.go`) writes `profiles.P.allow_repos`, and `website/content/cli-reference.md` documents it. After D4190 it would write a key nothing reads.

### enrolment-guidance

- **F7 (Exists, #5528 ask 2).** `project repos status` already has an `allow-data-to` row (`reposStatusRowAllowDataToOf`, `internal/cli/project_status.go`), but it only informs. It passes even when no account reaches the repository, so it never names `fugaro accounts allow`.
- **F8 (Gap).** `project repos add` reports the image map, allow-list, publish, job and repository (`reposEnrolmentReport`, `internal/cli/project_enroll_converge.go`), then says `fugaro run --repo R is ready` even when none of the project's accounts reaches R.
- **F9 (Rule).** If `repos add` edited an account's `allow_data_to`, enrolling a repository would widen a credential's reach. That ties repositories to credentials, which the owner's 2026-12-08 ruling and CLAUDE.md's "concepts stay orthogonal" forbid. Hence D4192.

### launch-image

- **F10 (Wrong, #5530).** With no `workflow_images` key, `launchProjectJob` (`internal/cli/project_job.go`) checks only whether the workflow's image equals the `base` job's (`workflowRunsTheBaseJobImage`), then lands on `base`. `repo_images` reaches a launch only through `update`'s job-model step (`update_job_model_migrate.go`), which plans nothing for a repository it couldn't read.
- **F11 (Wrong).** Three surfaces describe a rule the launch doesn't apply: `image map set` ("runs the catalog entry E from now on", `internal/cli/image_map.go`), `repos add`'s "is ready", and status's `image-map` row ("chosen by the catalog's default entry", `reposStatusRowImageOf`, from RE0's resolution).
- **F12 (Gap).** The `base` job's image is whatever the catalog's marked default resolves to (`infra.projectJobImage`, `catalog.JobImage` with no workflow). When that default isn't `base`, `base` and the default's own job run one image under two names, and `base` is the misleading one. `ProfileJobEntries` (`internal/projectpolicy/workflowimages.go`) is `base` plus the values in `workflow_images`. There is no job for the marked default or a `repo_images` value unless some workflow key maps it.
- **F13 (Gap).** The deployer and the launcher can read different catalogs. `infra.profileJobImages` reads `lc.ImageCatalog` (this machine's), while the launcher's `baseJobImage` reads `ImageCatalogEffective(published)`. When this machine's config holds no catalog, the deployer builds `base` on the plain base image while the launch judges against the published default. That would explain #5530's "plain base image" (U1).
- **F14 (Rule).** D3930 (workspace-pattern-enrolment) sends an unmapped workflow to "the default entry's job", and a review amended that to mean `base`, "the job that always exists" (A3). D3931 then dropped the `workflow_images` keys whose value is the default. D4195 amends D3930: the fallback is the marked default's own job.
- **F15 (Gap).** Migration. An installation at 0.41.x has a `base` job and launchers that send unmapped workflows there. If `update` deletes `base`, a teammate's 0.41.x launch fails at Cloud Run. Resolution, following D3931's precedent (the owner chose "stop and delete" over keeping an older launcher working): retire `base` in the same release. The release notes name `brew upgrade` for teammates. `update` deletes the job only when no execution is running on it, and otherwise leaves it for a later update (the in-flight rule, `docs/design/update-in-flight.md`).

## Decisions

| # | Question | Recommendation | Alternative | Answer |
| --- | --- | --- | --- | --- |
| D4190 | A profile's `allow_repos`: retire it fully, or keep it live? (F1, F2, F6) | Retire it: admission is the project's `allow_repos` plus the profile's provider. The local key is reported as ignored, and `repos set --allow-repos` is refused with the fix | Keep it live: stop deleting it from the node and allow patterns in it. Reverses job-model P2 | **Retire it**, 2026-12-14, owner: as recommended |
| D4191 | The write-side subset rule (D3805): remove it, or teach it patterns? (F3, F4) | Remove it now: N+1 has shipped and the read side already dropped it, so no version gate | Qualify patterns as #5442 does. Keeps a rule nothing enforces at launch | **Remove it now**, 2026-12-14, owner: as recommended |
| D4192 | Should `repos add` print `fugaro accounts allow`, or write `allow_data_to` itself? (F7–F9) | Print: status fails the row, and `repos add` and `update` print the line | Write it: one fewer step, but ties repositories to credentials | **Print**, 2026-12-14, owner: as recommended |
| D4193 | An unmapped workflow at launch: the launch resolves it, or `image map set` writes keys? (F10, F11, F13) | The launch resolves it: `repo_images`, then the catalog's marked default, landing on that entry's job. The deployer deploys a job for every entry the resolver can pick, from the effective catalog. Status uses the same resolver | `image map set` writes `workflow_images` keys. Misses a repository `update` can't read, and every pattern-admitted one | **The launch resolves it**, 2026-12-14, owner: as recommended |
| D4194 | The resolved entry's job isn't deployed: refuse, or run on `base`? | Refuse in one line: `entry E's job is not deployed: run fugaro update` | Run on `base` with an info line: what #5530 asked, but a run can use the wrong image | **Refuse**, 2026-12-14, owner: as recommended |
| D4195 | The `base` job: drop it, or keep it and fix only the fallback? (F12, F14, F15) | Drop it: the marked default's own job is the fallback, and `base` exists only where it is the default (no catalog, or `base` marked default). `update` retires the old job. Amends D3930 | Keep `base` and only fix the fallback. The duplicate job and its misleading name stay | **Drop it**, 2026-12-14, owner: as recommended |

The spec's own asks, answered:

- #5528 "note names the existing profile": settled by D4190. The note no longer fires for a repository an existing profile of its provider serves.
- #5528 "a status row for each list": the profile's `allow_repos` is retired (D4190), which leaves one list. The `allow-data-to` row fails, with its fix (D4192).
- #5528 "`repos add` writes both, or prints both": prints (D4192).
- #5530's three asks: D4193 and D4194. The status row reports the launch's own answer (D4193).
- #5217's second comment: both refusals go (D4191). The profile's `allow_repos` stops being read (D4190), so neither list blocks a pattern any more.

## Open tensions and open items

None.

## UNVERIFIED

- **U1.** Whether #5530's `fugaro-p-standard-base-…` job ran the plain base image (F13) or the team image under the `base` name (F12). Settled by the owner: `gcloud run jobs describe fugaro-p-standard-base-… --region <region> --format='value(spec.template.spec.template.spec.containers[0].image)'` on that project. The plan fixes both causes either way.
- **U2.** Whether taking an entry out of `ProfileJobEntries` deletes its job through Terraform even while an execution is running on it. T7 checks this, and adds the in-flight guard if it's missing (F15).
