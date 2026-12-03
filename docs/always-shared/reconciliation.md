# Reconciliation: every repository is shared

Owner: Dimi Paun. Date: 2026-12-02. Checked against `origin/main` at `8baa297b6`. **Where this disagrees with [spec.md](spec.md), this wins.** Numbers: decisions D3680–D3689 (the highest taken is D3679, one-provider-key's reserved block); findings and resolutions are numbered within this folder; no check number.

## Assumptions

- A1. "Remove `spec.Shared`" means `fugaro update` never applies a per-repository root again; `RepoSpec`'s other per-repository facts (secrets, accounts, the credentials-service records) stay.
- A2. Deleting `roots/repo` and `modules/repo` stays ground-rules UO6's; retiring per-repository *jobs* on the profile-job path stays job-model J5a's. This plan makes UO6's premise true and stops there.
- A3. `infra.SharedRepo` (the policy-admission walk) stays: rule 5 keeps it as an admission check.

## Findings

| Spec concept | What the repository already has |
| --- | --- |
| "Shared" mark | `RepoSpec.Shared` (`internal/infra/spec.go`), set from `repoCtx.sharedRepo`, which is `infra.SharedRepo` behind the `SharedJobBaked` gate |
| Admission | `infra.SharedRepo` over `projectpolicy.Policy.Admits`; a default-named profile with a derived scope admits what the project enrols (`projectpolicy.DerivedProfileScope`, `ProfileAllowRepos`) |
| A job per (profile, entry) | docs/job-model J2b (`internal/infra/profilejobs.go`, `gcp.ProfileJobName`), merged; the switch is J4 (#4684, open) |
| Root retirement | `retireSharedRoot` (M2) in the in-checkout door and `retireEnrolledRoots` (UO2) in the project-wide walk, `internal/cli/init_retire.go` |

- **F1 (Exists).** The readers of the mark are three: `repoCtx.sharedRepo` → `RepoSpec.Shared`, read by `repoEngine` (`internal/cli/init.go`, `if spec.Shared`) and by `retireEnrolledRoots` (`internal/cli/init_retire.go`, `if !spec.Shared`). `SharedJobBaked` has one more production reader, `launchProjectJobFor` (`internal/cli/project_job.go`), and test writers in `internal/infra/spec_test.go` (`bakedOnSharedJob`), `internal/cli/project_job_test.go` (`admitSharedJobBaked`), `init_repo_stage_test.go`, `init_retire_shared_test.go` and `update_retire_root_test.go`. The spec's list is complete.
- **F2 (Exists, confirms the spec).** The launcher's checkout gate (`w.Checkout != config.CheckoutClone && !infra.SharedJobBaked`) returns before the switched branch (`p.WorkflowImages[key]`), so a switched installation still keeps a baked workflow on its per-repository job.
- **F3 (Gap).** The spec's rule 2 says a baked workflow runs on "the (profile, catalog entry) job its mapping names". Most workflows have no mapping: IM7 maps only a workflow with `dockerfile:`, `image:` or `checkout: shared` (`jobModelWorkflow`, `internal/cli/update_job_model_migrate.go`), and J2b deploys jobs for the mapped entries plus the default entry (`profilejobs.go`). A plain baked or clone workflow, or one choosing by `image_name`/`needs`/the repository map, stays on the per-account shared job or its per-repository job after the switch. Settled by **D3680**.
- **F4 (Rule, amends the spec).** The spec orders this after job-model J4. J4 turns the switch on only once four pieces outside job-model are recorded (launcher-does-not-mint, secrets-brokering's switch, the App key served, model-credentials-routing release 2). Waiting on them keeps a gate under another name, against the owner's "true all the time". Settled by **D3681**: no wait.
- **F5 (Gap, narrower than first asked).** The project-wide walk retires with `act=true` in every update (`retireEnrolledRoots` → `retireSharedRoot(..., true)`). The in-checkout door does not: `repoEngine` passes `r.retireByItself()`, false under `--json`, `--non-interactive`, a pipe or an agent's session (`canType`). The no-prompt policy forbids waiting for a person anyway, and the HARD RULE has an agent's update run every stage. Settled by **D3682**, which changes that call alone. `retireByItself` also gates the unmanaged ordinary retirement (`init.go`, `!r.gateUnderway() && r.retireByItself()`), which this plan leaves as it is.
- **F6 (Exists).** Retirement destroys nothing irreplaceable: secret containers are Kept (`infra.RootRetirements`, M1, D2313); the registry is destroyed, and it holds derived images nothing builds any more (D1900). A job with an execution running is held (`rootRetireHolds`).
- **F7 (Gap).** Today a failed policy read makes `repoPolicyInput` answer nil, `SharedRepo` false, so `repoEngine` applies the root. With the mark gone, a failed read must neither apply the root nor retire it. "Unknown is not older" applies: name the failed read and carry on (R2).
- **F8 (Exists).** The runner has no checkout gate of its own (`internal/runner` reads neither `CheckoutClone` nor `CheckoutBaked` to pick a job), and a baked run on a job whose image holds no tree of its repository clones it (`docs/checkout.md`, "When the baked copy is unusable"; job-model IM2). So D3681's interim, a baked workflow on the per-account shared job with the catalog default image, starts and runs.
- **F9 (Exists).** The docs that say a baked workflow keeps its per-repository job are `docs/checkout.md` and `docs/project-layer.md`. No docs test pins those sentences (`internal/cli/docs_*_test.go`, `plugin/*_test.go`, `website/test`).
- **F10 (Rule).** S10's commit (#3186) did not flip `SharedJobBaked`, though the variable's comment says S10 does; the gate came later (#3699). shared-jobs-default is 32/32 merged, so this plan adopts the flip and no row there reopens.

## Decisions

| # | Question | Recommendation | Answer |
| --- | --- | --- | --- |
| D3680 | Which (profile, entry) job does a workflow with no IM7 mapping run on? | `catalog.JobImage`'s answer: the `image_name` pin, the `needs:` match or the repository map, else the default entry; IM7 maps every workflow, so J2b deploys a job for each entry in use. A clone workflow maps to the default entry | 2026-12-02: as recommended. The catalog chooses a workflow's image, and a job per entry in use is what the catalog is for |
| D3681 | What does an installation whose update skipped J4's switch do? | `spec.Shared` goes now: roots retire, and a baked workflow runs on the per-account shared job with the catalog default image until the switch | 2026-12-02: as recommended. Cost accepted: a workflow needing a non-default image's tools runs without them until the switch. Amends the spec's "Order" |
| D3682 | Does every update retire a root, including one an agent, `--json` or `--non-interactive` runs? | Yes: the in-checkout door retires with `act` = not `--plan-only`, as the project-wide walk already does; the banner prints and nothing waits | 2026-12-02: as recommended. Narrowed after verification (F5): only that call changes |

D3683–D3689 are reserved and unused.

## Resolutions

- **R1 (rule 5).** A repository no profile admits is not left on a root: `enrolSharedRepo` writes the local config and publishes, and the default profile's derived scope is the project's `allow_repos` (`projectpolicy.DerivedProfileScope`), so the next read admits it. A repository whose provider no profile serves is named by `noteUnservedRepo`, the line it has today, and keeps whatever root it has; nothing new is applied to it.
- **R2 (F7).** On a failed policy read `retireSharedRoot` retires nothing and names the read, in one line; `repoEngine` applies no root either way.
- **R3 (rule 3).** The baked-only keys stay job-model IM1's (warned about and ignored); this plan adds nothing for them.

## Open tensions and items

None. D3680 holds after the switch and D3681 before it; they do not conflict.

## UNVERIFIED

- **U1.** That no installation's per-repository job is the only job running some workflow kind this plan does not name (a review twin of a per-repository job, a check job a person launches by hand). Settled by the owner reading `fugaro doctor` on project `fugaro` after the release carrying AS2.
