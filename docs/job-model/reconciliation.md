# Reconciliation: a job is a profile and an image

Checked against `origin/main` at `3dcf336fe`, 2026-11-29. **Where this file and [spec.md](spec.md)
disagree, this file wins.** Decisions D3600–D3614; checks 980–981 are reserved for this folder.

## Modules (D3600)

| Id | Responsibility | Depends on |
| --- | --- | --- |
| `run-scope` | The credentials service issues git tokens, review read-only tokens and runs-bucket access against the run's identity; the agent loses the job's own token | — |
| `profile` | A profile is cpu and memory; the published policy is migrated in place | — |
| `images` | Images come only from the catalog; per-repository images, builds, registries and check jobs go; the parked repo-image-removal plan resumes here | — |
| `jobs` | A job is (profile, catalog entry) on one service account; the launcher sets the timeout; old jobs retire | `run-scope`, `profile`, `images` |

## Assumptions

- A1. "Job" means a Cloud Run job of the GCP backend. The Cloud Batch backend (one Batch job per run) is out of scope.
- A2. The catalog's default entry always exists (`fugaro update` writes one on the pinned base image, D2305), so "the plain base image" is that entry.
- A3. A workflow's `secrets:` declarations stay: they name what a run may fetch, served by secrets-brokering.
- A4. `cache:` stays: it is the runtime cache, not an image.
- A5. The shared job's `env` keeps only what is the same for every run of every repository (no forge App ID).

## What the repository already has

| Spec concept | Already in the repository |
| --- | --- |
| A shared job per profile | `ProjectJobName(profile, provider, account)`, `internal/backend/gcp/names.go`; deployed by `ProjectJobs`, `internal/infra/projectjobs.go`; one image for all, `projectJobImage` |
| A run identity | launcher-does-not-mint: the ticket route `internal/credsvc/identity_ticket.go`, claims checked by `identity_scope.go` |
| Git tokens from the service | `internal/credsvc/github.go` (installation tokens), Bitbucket through `bitbucketproxy*` |
| A read-only review token | `internal/credsvc/review.go`: `ReviewServiceAccountID`, `ReviewJobAccountFor`, `ReviewVariantSuffix` |
| Workflow secrets from the service | secrets-brokering (51/65; its switch is owner-run) |
| Removing per-repository images | `docs/repo-image-removal/` R0–R10 (R0, R1 shipped; R2–R10 parked by D1900) |
| Baked through the catalog | D1191: `checkout: baked` takes its image from the catalog |
| Dropping per-account jobs | model-credentials-routing X6, X7, X9 |

## Findings

- **F1 (Exists).** Shared jobs already exist, keyed by (profile, provider, account): `ProjectJobName`. The spec narrows the key to (profile, catalog entry); the provider and account segments and the `-review` variant (`ReviewVariantSuffix` on the account segment) go. `ProjectJobOfPolicy` (`internal/runner/projectjob.go`) recomputes names from the policy to place a run; it must compute (profile, entry) instead.
- **F2 (Wrong).** Spec item 5 says the one service account holds "no bucket grant beyond what a run needs before it holds its identity". Today the shared job's grant spans every repository's `runs/`, `cache/` and `locks/` (`ProjectBucketCondition`), a widening SECURITY.md and `docs/bucket-iam/spec.md` (D4, D13) record. Nothing under `internal/` issues a downscoped storage token. Run-scoped bucket access is a new mechanism (D3601).
- **F3 (Gap).** The agent runs in the job's container and can reach the metadata server; the runner itself reads the job's identity there (`metadataIdentityPath`, `internal/runner/gateway.go`). With one account for every job, the job's own token reaches whatever that account can. D3601 requires the agent to be cut off from it; how is U1.
- **F4 (Exists, changes).** The ticket route admits a run's account through `ticketAccountAdmitted`: a per-repository job account, a `SharedAccounts` row naming the repository, or a `ReviewAccounts` row. With one job account, admission moves wholly to the ticket's claims (repository, forge, Claude account, purpose) checked by `identity_scope.go`; the job account proves only "a Fugaro job called".
- **F5 (Exists, changes).** `github.go` resolves the repository a token is minted for from the calling job account (`Scope.Repos`). Under the spec the repository and forge come from the run's claims; the token's permissions are `RunTokenPermissions()` for a coding run and the review set for a review run.
- **F6 (Exists, changes).** The review token is bound to the review job's account (`ReviewJobAccountFor`). It becomes bound to a run whose claims say `review` (spec item 7).
- **F7 (Gap).** The launcher sets a shared job's per-execution timeout from the profile's `timeout_class` (`launchProjectJobFor`, `internal/cli/project_job.go`; the override in `internal/backend/gcp/run.go`). It moves to the workflow's `timeouts.total` plus `backend.TaskTimeoutSlack`. The job is deployed with Cloud Run's maximum so the override is the only limit.
- **F8 (Rule, amended after review).** Removing profile keys removes fields a separately released reader consumes: `validTimeoutClass` refuses a profile with no `timeout_class`, so a release N−1 CLI would refuse the policy. Resolution: release N still writes the retired keys for every profile (F22); release N+1 removes them **with no version bump** — the version bumps only for a field a reader must enforce (`internal/projectpolicy/policy.go`, the P8 note), and a bump would refuse release N runners still in flight.
- **F9 (Gap, amended after review).** Refusing `image:`, `dockerfile:`, `checkout: shared`, `resources:` and `rebuild:` would refuse every unmigrated checkout and branch, and applying a diff is an operator step. Resolution: release N+1 decodes them and ignores them with one warning naming the entry and profile the workflow runs on; `update` records each workflow's entry in the project layer (D3606 as amended).
- **F10 (Exists, amended after review).** Catalog builds already bake several repositories: `bake_repos` and `repo_images` (`internal/cli/image_build_catalog.go`, `RepoImagesEffective`, `BakeReposEffective`), served by the build-token route's entry repository set (`internal/credsvc/buildtoken.go`), under `imagebake.Root` (`/work/baked`). D3607 needs only a pin that a baked run on a profile job finds its checkout (IM2).
- **F11 (Exists).** model-credentials-routing X6, X7 and X9 rename and retire jobs when the account axis goes. This plan takes them over whole as JX6, JX7 and JX9 at N+1 (X9 includes the Batch names, `internal/backend/batch/names.go`); that plan is marked so in this pull request. `ProjectJobName`'s triple has about 36 call sites in 11 non-test files, so the new name is `ProfileJobName` and the triple goes only with the per-account jobs (JX9).
- **F12 (Rule).** "`fugaro update` is safe while runs are in flight": deleting a job deletes its executions, and changing `modules/project` would strip grants from runs in flight on old jobs. D3602 retires old jobs one release later, and the new jobs live in a new module so release N changes nothing an old job holds.
- **F13 (Gap).** The catalog's default entry is the image of every workflow that names none (`projectJobImage`). The spec's `fugaro-p-<profile>` for the base image becomes `fugaro-p-<profile>-<default entry>`: every job name carries an entry.
- **F14 (Gap).** Per-repository machinery the spec lists as going, verified: `JobName`, `ServiceAccountID`, `BuildServiceAccountID`, `RegistryRepoID`, `CheckJobName` (`internal/backend/gcp/names.go`), the repository root `deploy/terraform/gcp/modules/repo/`, and `BucketCondition`'s per-slug grant.
- **F15 (Gap).** The ticket must reach the runner but never the agent; the agent's environment is an allow-list (`baseEnv`, `internal/agent/env.go`), and whether the agent can read the runner's process environment is U2.

- **F16 (Gap).** The workflow-secrets route takes the workflow from the job account (`internal/credsvc/workflowsecrets.go`: "the workflow is the job account's"). One account cannot carry it: the claims need `workflow` (RS6).
- **F17 (Exists, changes).** Context repositories are already identity claims (`TicketRequest.ContextRepos` in `internal/identitywire/wire.go`, the claim read in `internal/credsvc/github.go`). The gap is the cross-check against the job account's repository table (`admitMintRepository`), which RS2a moves to the claims.
- **F18 (Gap).** The shared account today also reads `tokens/` (`deploy/terraform/gcp/modules/project/sa.tf`). With no bucket grant, the runner claims its identity before any read and reads `task.json`, `tokens/` and the rest on the run's storage token (RS3, RS4).
- **F19 (Gap).** Not only the agent runs repository-controlled code: the verify commands, `mise` and setup steps run as the runner's user (`docs/checkout.md`). The isolation of D3601 covers every such process (RS5).
- **F20 (Gap).** In release N old jobs keep their wide `cache/` grant and could write a cache a new run trusts. New runs use a new cache root old jobs hold no grant on (RS3).
- **F21 (Exists).** `JobInFlight` refuses to retire a job with an execution running (`internal/infra/retirejobs.go`); J5 keeps that and names the skip.
- **F22 (Gap).** A profile created in release N must also be written with the retired keys at default values, or a release N−1 reader refuses it (P1).
- **F23 (Gap).** The no-secret-grant account needs the App key served by the service (`ServiceHeldSecretNames` in `internal/config/providers.go`, #907, owner-gated) and the profile mounts gone (KS16): D3604's gate is amended to name both.

- **F24 (Gap).** Dropping `timeout_class` drops the owner's per-profile ceiling; a workflow's `timeouts.total` can then reach Cloud Run's 168h. This follows the owner's ruling that the timeout is the run's; the budget cap still bounds spend.
- **F25 (Gap, amended after review).** An entry's image controls every process in its jobs, the runner included, and a migrated entry keeps tracking a repository's Dockerfile (D3610), so a repository's runs trust the writers of their entry's Dockerfiles. With one account for every job the service cannot see which job calls (the claim proves the account, not the execution: `ticketAccountAdmitted`), so the job a run lands on is the launcher's word (D3612); RS1 refuses a ticket whose named job is not the policy's mapping, which stops an honest launcher's mistake, not a dishonest one. Confirmed by the owner 2026-11-29, then amended by D3612.
- **F28 (Gap).** Downscoping needs a source credential holding the bucket rights; the credentials account holds none (`deploy/terraform/gcp/modules/installation/credentials.tf`) and `.claude/rules/credentials-service.md` limits its grants (D3613).
- **F29 (Gap).** Today's selector reads `repo_images` (`catalog.JobImage`, `internal/catalog/select.go`), so recording migrated entries there would move release N's launches before the switch; IM7 records under a new per-workflow key only profile-job launches read (settles U4).
- **F30 (Gap).** No task removed the per-repository job planning (`RepoSpec`, `modules/repo/workflows.tf`, `secrets.tf`) or the old name functions and `modules/project` (J5c, J5d). The owner split J5d on 2026-12-07 into J5d-a (the switch-off path goes) and J5d-b (the four names and `modules/project` go): the old names have 61 call sites in 29 shipping files and 395 references in 123 test files, all of them the path J5a keeps (run `10e9`, `fugaro diagnose`); the ratchet slice merged as #5003.
- **F26 (Gap).** Nothing carries `workflow`, `purpose` or `job` from the launcher to the service and back (`TicketRequest`, `internal/cli/launch_identity.go`, `internal/budget/token`, `internal/runner/identity_claim.go`), and nothing refuses `purpose: code` to a read-only launcher (RS7).
- **F27 (Rule).** In release N the old shared accounts keep D4's write on every repository's `runs/` and `locks/` (`docs/bucket-iam/spec.md`), so a hostile run on an old job could rewrite a new run's records until N+1 (D3611).
- **F31 (Gap, owner 2026-12-06).** P2 kept `provider` because release N's readers require it (`validProfiles`, the credentials service) and job names carried it until JX9, and no task took it out after: the per-forge defaults of D2310 (`standard-<provider>`) would have outlived the spec's item 1. P3 was to make every reader ignore it in N+1, and did not: it stopped validation requiring it, while `Admits` and `ProjectJobDefaultProfile` kept matching a profile's provider to the repository's forge in 0.42.x. P4 removes it in 0.43.0 all the same, and the owner accepted the window that leaves (2026-12-16): a run that bootstraps on a job image an earlier release built, or that a 0.42.x launcher starts, is refused at admission until the catalog rebuild or the upgrade (docs/design/update-in-flight.md).
- **F32 (Gap, owner 2026-12-16).** P2 took the four retired keys out of the published policy only: the local config kept `timeout_class`, `secrets`, `allow_repos` and `claude_accounts`, `JobProfile` kept the fields and their readers, and P3 kept an existing `standard-<provider>` as an ordinary profile, so an installation still shows two profiles where the spec has one. P5 takes the keys out of the local config and the struct; removing a per-forge default no workflow names moved to P4 (owner, 2026-12-16), since P3's forge-aware default still needs it until the provider goes.

## Decisions

| # | Question | Answer (2026-11-29) |
| --- | --- | --- |
| D3600 | Split into modules? | Four modules: `run-scope`, `profile`, `images`, then `jobs`. As recommended. |
| D3601 | How is a run kept to its repository's bucket prefix under one account? | The credentials service issues a per-run storage token cut down to the run's repository prefix, and the agent cannot obtain the job's own token. As recommended. |
| D3602 | When are old jobs retired? | One release after the switch: the switch deploys the new jobs and moves launches; the next `fugaro update` retires per-repository jobs, per-account jobs and review twins. As recommended. |
| D3603 | What happens to `checkout: baked`? | Kept, through the catalog; **catalog entries are never per-repository** — one entry may bake every repository of the project. Not the recommendation (which was to drop baked). Note: an entry migrated from one repository's Dockerfile (D3606, D3610) is still built from that repository; it is named by content and any repository may be mapped to it, which is how this answer and D3606 meet. |
| D3604 | Order against the credential plans? | Ship after launcher-does-not-mint, secrets-brokering's switch and model-credentials-routing release 2 are released; until then `update` skips the job switch for that installation and names the missing piece. As recommended. **Amended after review (F11, F23):** the gate also names the App key served by the service (#907) and KS16, and model-credentials-routing release 2 is taken without X6, X7 and X9, which move here; otherwise the per-account jobs would be renamed twice. Confirmed by the owner 2026-11-29. |
| D3605 | repo-image-removal? | Un-parked and resumed here as the `images` module, adjusted to jobs per catalog entry; its answered D1190–D1208 carry over. As recommended. |
| D3606 | Migrating `image:` and `checkout: shared`? | Into catalog entries built with the repository as context; `shared` becomes `baked` on that entry; offered as a `fugaro.yaml` diff, asking nothing. As recommended. **Amended after review (F9):** applying a diff is an operator step, so `update` also records each workflow's entry in the published project layer's `repo_images`, and runs work without the diff; the diff stays as optional cleanup. Confirmed by the owner 2026-11-29. |
| D3607 | One image holding several repositories? | In this plan: a `dockerfile` entry may name several repositories; its build gets each checkout; a baked run of any of them uses it. As recommended. |
| D3608 | Name of a migrated entry? | By content: identical sources fold into one entry, named after the Dockerfile path or the workflow; never after the repository. As recommended. |
| D3609 | A workflow's own `resources:`? | Dropped; the workflow runs on the project's default profile unless it names one. Not the recommendation (which was to map to a profile by size). |
| D3610 | Migrated entries: snapshot or track the repository's Dockerfile? | Keep tracking it: the Dockerfile may reach other files of the repository. Not the recommendation. Consequence (F25): the boundary is the policy's mapping, enforced by RS1; listed in O4 for the owner to confirm. |
| D3611 | Accept release N's old-account write on `runs/` and `locks/`? | Accepted for one release, documented in SECURITY.md and the notes (J6a). As recommended. |
| D3612 | One account for all jobs means the service cannot check the running job; close it? | Trust the launcher: the job a run lands on is the launcher's choice; SECURITY.md says so. Not the recommendation (one account per entry). |
| D3613 | Give the credentials account object access on the runs bucket for downscoping, amending its rule? | Yes, in RS3. As recommended. |
| D3614 | Fold identical Dockerfiles across repositories? | Yes: the folded entry tracks the first repository's file and the others trust its writers. Not the recommendation (fold within one repository). |

Earlier rulings of the same day (in [spec.md](spec.md)): a profile is cpu and memory; a job is
(profile, catalog entry); one service account with no secret grant (owner-approved); a review is a
run; the timeout is the run's; the job naming of X6/X7/X9 moves here.

## Open tensions

- **T1. D3609 against "update is the whole upgrade".** A repository whose `resources:` sized a larger machine runs on the default profile and may run out of memory; the update's diff and N+1's warning name the dropped values and the profile it runs on. Recorded as the cost of D3609, answered.

## Open items


- **O1.** The live checks: Check 980 (an installation at the previous release converges, runs in flight finish, on installation `fugaro`) and Check 981 (a run cannot read another repository's prefixes or secrets or mint a token for another repository, and no repository-controlled process reaches the job's token). Owner-run.

## UNVERIFIED

- **U1.** How the agent is cut off from the metadata server inside a Cloud Run container (gen2): a separate user with a network rule, a loopback proxy the runner owns, or an execution environment option. Settled by a spike task (RS0) run against the sandbox installation by the owner.
- **U2.** Whether the agent process can read the runner's environment (`/proc/<pid>/environ`) and so the ticket. Settled by RS0.
- **U3.** Whether GCS downscoped tokens (Credential Access Boundary, `golang.org/x/oauth2/google/downscope`, already a dependency through `golang.org/x/oauth2`) express the `runs/`, `locks/`, `tokens/` and new cache prefixes of one repository that the runner uses, including listing. Settled by RS0.

- **U4.** Whether `repo_images` can map per workflow, or only per repository; IM7 adds a per-workflow key if it cannot. Settled by IM7's first read.