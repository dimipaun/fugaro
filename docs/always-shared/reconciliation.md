# Reconciliation: every repository is shared

Owner: Dimi Paun. Date: 2026-12-02. Checked against `origin/main` at `8baa297b6`. **Where this disagrees with [spec.md](spec.md), this wins.** Numbers: decisions D3680–D3689 (the highest taken is D3679, one-provider-key's reserved block); findings F1–F14 and resolutions R1–R5 are numbered within this folder; no check number.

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
- **F5 (Gap; amended after review).** No update retires a root without a person. `retireSharedRoot` (`internal/cli/init_retire.go`) holds on `!r.canType()` before reading its `act` argument, then `retirePlan` asks two typed confirmations (`retireConsent`, `retireConfirm`, both `askTyped`); `act` only decides whether a failed listing or in-flight read is fatal. So the project-wide walk (`retireEnrolledRoots`) is held in an agent's session, under `--json` and `--non-interactive` exactly as the in-checkout door is. `retireByItself` also gates the unmanaged ordinary retirement (`init.go`, `!r.gateUnderway() && r.retireByItself()`), which this plan leaves alone. Settled by **D3682** as amended.
- **F6 (Exists).** Retirement keeps the secret containers (`infra.RootRetirements`, M1, D2313) and destroys the registry and the root's service accounts. D1551 (docs/no-prompt-policy) classes `google_artifact_registry_repository` and `google_service_account` as data-bearing; the retirement already lifts that refusal for its own deletes (`TestRetireAllowDeleteIsTheRetirementsOwnDeletes`) and puts the typed confirmations in its place. The registry holds derived images nothing builds any more (D1900); the accounts are recreated by any root that needs them. A job with an execution running is held (`rootRetireHolds`).
- **F7 (Gap).** Today a failed policy read makes `repoPolicyInput` answer nil, `SharedRepo` false, so `repoEngine` applies the root. With the mark gone, a failed read must neither apply the root nor retire it. "Unknown is not older" applies: name the failed read and carry on (R2).
- **F8 (Exists; amended after review).** The runner has no checkout gate of its own (`internal/runner` reads neither `CheckoutClone` nor `CheckoutBaked` to pick a job), and a baked run on a job whose image holds no tree of its repository clones it (`docs/checkout.md`, "When the baked copy is unusable"; job-model IM2). But on `main` the workflow map IM7 writes is published unconditionally (`init_policy_publish.go`, `workflow_images`) and J2b's profile jobs are deployed unconditionally (`ProfileJobs`), so without the launcher's gate a mapped workflow lands on its profile job before J4's prerequisites hold. J4 (#4684, open) is what drops the map until they do. So D3681's interim (the per-account shared job, default image) holds only once J4 has merged: AS1 waits for it.
- **F9 (Exists; amended after review).** The documents that say a baked workflow keeps its own job are `docs/checkout.md`, `docs/project-layer.md`, `SECURITY.md` and `website/content/security.md` ("a `baked` one keeps its own job for the image"), and the retirement row of `docs/design/update-in-flight.md` describes the terminal-only retirement. Stale comments say the same in `internal/cli/project_job.go`, `internal/cli/review.go`, `internal/cli/init_retire.go` and `internal/cli/init_policy_migrate.go`. No docs test pins the old sentences.
- **F10 (Rule).** S10's commit (#3186) did not flip `SharedJobBaked`, though the variable's comment says S10 does; the gate came later (#3699). shared-jobs-default is 32/32 merged, so this plan adopts the flip and no row there reopens.

- **F11 (Gap, found in review).** `launchProjectJobFor` answers `nil, nil` — the per-repository job — for no published policy or no profiles, no profile resolved, a provider no profile serves, a `ProfileFor` error, a workflow the document lacks, and a launch with no document in hand (`launchConfigWhereTheTreeGivesNone`). After a root is retired that job does not exist, and the launch fails at Cloud Run. Settled by R4.
- **F12 (Gap, found in review).** A per-repository job serves the Claude accounts `repos.<r>.claude_accounts` admits (`docs/project-layer.md`); a shared job serves only its profile's `claude_accounts` (`projectJobAccountFor`). `rootRetireHolds` checks the image and the Bitbucket proxy, not the account, so it can retire the only job that serves a repository's account. Settled by R5.
- **F13 (Gap, found in review).** IM1, which warns about the retired workflow keys, is gated on job-model's release N+1, so between AS1 and IM1 a baked workflow's `image.apt`, `image.tools`, `image.setup`, `image.key_files` and `dockerfile:` are dropped silently, against the owner's "warn and ignore". Settled by R3 as amended.
- **F14 (Gap, found in review).** `repoPolicyInput` (`internal/cli/init.go`) answers nil for a failed read and for a config with no `budget.rtdb_url`. Settled by R2 as amended.

## Decisions

| # | Question | Recommendation | Answer |
| --- | --- | --- | --- |
| D3680 | Which (profile, entry) job does a workflow with no IM7 mapping run on? | `catalog.JobImage`'s answer: the `image_name` pin, the `needs:` match or the repository map, else the default entry; IM7 maps every workflow, so J2b deploys a job for each entry in use. A clone workflow maps to the default entry | 2026-12-02: as recommended. The catalog chooses a workflow's image, and a job per entry in use is what the catalog is for |
| D3681 | What does an installation whose update skipped J4's switch do? | `spec.Shared` goes now: roots retire, and a baked workflow runs on the per-account shared job with the catalog default image until the switch | 2026-12-02: as recommended. Cost accepted: a workflow needing a non-default image's tools runs without them until the switch. Amends the spec's "Order". **Amended after review (2026-12-03):** the launcher change waits for job-model J4 (#4684) to merge, because until then `main` publishes the workflow map unconditionally (F8); the owner's intent, no per-installation gate, is unchanged |
| D3682 | Does every update retire a root, including one an agent, `--json` or `--non-interactive` runs? | Yes: the in-checkout door retires with `act` = not `--plan-only`, as the project-wide walk already does; the banner prints and nothing waits | 2026-12-02: as recommended. **Amended after review (2026-12-03):** the premise was wrong (F5): both doors hold without a person and ask two typed confirmations. Asked again: the owner chose to drop the confirmations (recommended): the retirement prints its banner and runs in every update but `--plan-only`, in both doors, and D1551's refusal stays lifted for a retired root's own deletes as it already is. Ruled against the alternatives "person only" and "an agent's update keeps the registry" |

D3683–D3689 are reserved and unused.

## Resolutions

- **R1 (rule 5).** A repository no profile admits is not left on a root: `enrolSharedRepo` writes the local config and publishes, and the default profile's derived scope is the project's `allow_repos` (`projectpolicy.DerivedProfileScope`), so the next read admits it. A repository whose provider no profile serves is named by `noteUnservedRepo`, the line it has today, and keeps whatever root it has; nothing new is applied to it.
- **R2 (F7, F14; amended after review).** When `repoPolicyInput` answers nil — a failed read, or a config with no `budget.rtdb_url` — `repoEngine` applies no root and `retireSharedRoot` retires nothing; one line names the cause. `enrolSharedRepo` still writes the local config entry, which reads no policy.
- **R3 (rule 3; amended after review).** The warning arrives with AS1, not with IM1: `fugaro validate` and `fugaro update` print one line per workflow naming its baked-only keys and `fugaro image add`. IM1 later replaces the line with its own; the keys are never refused.
- **R4 (F11, rule 5).** Where `launchProjectJobFor` would answer the per-repository job, it does so only while that job exists; otherwise it refuses with the fix (`fugaro update`). A root a retirement held keeps its jobs, and its launches keep working.
- **R5 (F12).** `rootRetireHolds` also holds a repository whose profile's job serves none of the Claude accounts `repos.<r>.claude_accounts` admits for it, naming the account and the profile to add it to.

## Open tensions and items

None. D3680 holds after the switch and D3681 before it; they do not conflict.

## UNVERIFIED

- **U1.** That no installation's per-repository job is the only job running some workflow kind this plan does not name (a review twin of a per-repository job, a check job a person launches by hand), beyond the launcher paths F11 lists. Settled by the owner reading `fugaro doctor` on project `fugaro` after the release carrying AS2.
