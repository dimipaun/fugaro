# Reconciliation: more fixes after 0.45.1

Checked against `main` at `2fac3d593b` on 2026-12-21, re-checked at `4906b927dc` after round 2. Where this document disagrees with [spec.md](spec.md), this document wins.

One capability per issue, and the eight are independent of each other: no capability map. Each issue is its own module, named by its number.

## Assumptions

- A1. Each issue ships alone; none waits on another, and none is in a release gate unless the owner says so.
- A2. "Setup created the project" (#6113) means the project carries `fugaro_created=true`; an adopted project (`fugaro_created=adopted`) is not one setup made.
- A3. #6122's per-repository result is the same wording the final list prints today (`bulkLineText`), not new text.
- A4. #6126's "the nightly check re-reads it" is the same `catalog.Resolve` path, so a faster read helps both.
- A5. #6140's "on a host with no drafts" is Bitbucket's existing `[DRAFT] ` title fallback (`internal/gitprov/bitbucket/bitbucket.go`).

## Findings

**#6109: the rigor label**

- F1. Exists, pinned. `rigorChoices` in `internal/cli/setup.go` holds `{mode: rigor.Pro, note: "(default)"}`. `TestSetupAsksTheRigorModeWithNoSilentDefault` in `internal/cli/setup_rigor_test.go` asserts `(default)` on the `pro` line (`rigorLine(printed, rigor.Pro)`). No doc pins the word. The comment above `rigorChoices` calls `pro` "the recommended answer"; it changes with the label.

**#6111: troubleshoot --project**

- F2. Exists, partly. `newTroubleshootCmd` (`internal/cli/troubleshoot.go`) takes `--json`, `--max-turns` and `--max-budget-usd` only. The project is read by `readTroubleshootResolution`, which calls `selectedProjectConfigReadOnly(ctx)`, which is `selectedProjectErr(ctx, cloudOptions{}, resolveCheckout)`. The cloud tier opens its project the same way (`openCloud(ctx, cloudOptions{})` in `internal/cli/troubleshoot_launch.go`). Both empty `cloudOptions` are where a `--project` / `--config` value goes in.
- F3. Gap. `troubleshootDoctor` runs `newDoctorCmd()` with `SetArgs([]string{})`. With `--project`, doctor must be given the same project, or the evidence explains a different project than the one named.

**#6113: the default compute account's roles/editor**

- F4. Exists. `infra.DefaultAccountRisks` (`internal/infra/firebase.go`) finds a default account (`defaultAccountRE`) holding `roles/editor` or `roles/owner`. `preflight.IAMPolicy` (`internal/preflight/google.go`) turns it into doctor's `default-service-accounts` check, and `init_firebase.go` warns with the same `gcloud` line.
- F5. Exists. `infra.ProjectInfo.CreatedByFugaro` reads the `fugaro_created=true` label (`CreatedLabelKey`, `internal/infra/projectcreate.go`).
- F6. Rule. `deploy/terraform/terraform_test.go` refuses `google_project_iam_binding` and `google_project_iam_policy` (authoritative project bindings). A removal must be an etag'd read-modify-write of the one member, never an authoritative binding. D4821 puts it in the CLI, so the Terraform rule is not reached.
- F7. Gap. The compute default account exists only once `compute.googleapis.com` is enabled, and in this tree only the Batch root enables it (`deploy/terraform/gcp/modules/compute/apis.tf`), applied behind `--provision-batch` and later converged by `update`. An account that appears at a later Batch provisioning is not cleaned under D4821, and doctor's check stays the backstop (U1). `defaultAccountRE` also matches the `@cloudbuild` and `@appspot` accounts. Catalog builds run as the dedicated build identity (`internal/backend/gcp/catalog.go`), so removing their primitive roles is safe.

**#6122: repos add progress**

- F8. Exists. `runProjectReposEnrollBulk` (`internal/cli/project_enroll_bulk.go`) builds `toRead`, then `bulkReadPlans` calls `repofiles.Read` once for the whole list and judges each repository afterwards. `repofiles.Read` (`internal/repofiles/reader.go`) is already sequential (`readOne` per repository), so reading one at a time and judging each as it arrives costs no speed.
- F9. Gap. The count line needs the listed, excluded and to-read counts. `bulkList` returns the listing and the exclude loop counts `matched`. Repositories dropped before reading (already enrolled, not admitted, own root) are a fourth figure the issue's example leaves out. The line names them as `skipped`, so the numbers add up.
- F10. Exists. `project repos add` has `--json` (`project_enroll.go`). D4822 sends the new lines to stderr, so stdout and the JSON document do not change.

**#6126: catalog context read**

- F11. Exists, as the issue says. `contextHash` (`internal/catalog/fetch.go`) calls `TreeReader.Tree` and digests every file (`contextDigest`, D1401). The Bitbucket `Tree` (`internal/gitprov/bitbucket/commits.go`) lists, then calls `srcFile` once per file in a loop. The GitHub `Tree` (`internal/gitprov/github/commits.go`) lists with `git/trees?recursive=1`, then calls `blob` once per file. Both are sequential.
- F12. Exists. The build already honours `.dockerignore`: the entry's step is a `docker build` over the checked-out context (`internal/backend/gcp/catalog_clone.go`, `catalog.go` `buildStepCwd`), and docker reads `.dockerignore` at the context root. Only the digest ignores it. D4823 leaves the digest unchanged.
- F13. Gap. `catalog.Resolve(ctx, open, kind, e)` has no writer. It is reached through `writeCatalogDockerfile` (`internal/cli/catalog_copy.go`), called from `image_build_catalog.go` (image build) and `update_catalog_head.go`, and directly from `update_catalog_guard.go`. A progress line needs a callback on `gitprov.TreeLimit`, threaded through `writeCatalogDockerfile`; only image build passes one.
- F14. Gap. Bounded parallel reads must keep `TreeLimit`'s byte ceiling exact. Today each `srcFile` read is capped at what the ceiling has left (`MaxBytes-total`). With eight reads in flight, each read reserves its listed size against a shared budget before it starts and is capped at the budget left, so in-flight reads together can never fetch past the ceiling. The first error or overrun cancels the rest, and a failure keeps naming the file that failed.

**#6140: run --draft**

- F15. Rule. CLAUDE.md: "the outcome `ready`, which the runner writes only for a pull request it really left ready". The issue's "records its outcome and verdict as it would" cannot record `ready`. D4824 settles it.
- F16. Exists. The change-set hold already ends a run `StatusSucceeded` + `OutcomeDraft` with a reason (`held` in `finalize`'s ending switch, `internal/runner/runner.go`), and reviewers and labels are applied only by `applyReady` (`internal/runner/prflow.go`). `--draft` takes the same path with its own reason.
- F17. Gap. `task.Spec.Branch` means "follow-up" (`IsFollowUp`), so the flag needs its own task field (`draft`), and the run record a field (`draft_on_request`). Both are added fields of wire formats (`schemas/task.schema.json`, `schemas/result.schema.json`); no version bump.
- F18. Rule. A follow-up carries `--draft` only when given again (issue). The `working` skill documents the flag, and `plugin/` tests check every flag a skill names.

**#6148: run branch slug**

- F19. Wrong. "The one parser (`internal/task/task.go`)" and "the push guard" are not the whole set. The branch `fugaro/<run-id>` is built or matched in about twenty places:
  - builders: `runner.go` (`CheckoutNewBranch`, `rec.Branch`), `run.go` (`launchResult.Branch`), `launch_budget.go` (the identity's branch), `credsvc/launch_start.go`, `diagnose.go`, `followups.go`, `resume_task.go` (falls back to it), `ee/coordinator/cli/declare.go`;
  - matchers on `task.BranchRE` / `BranchRunID`: `task.Validate`, `credsvc/auth.go`, `credsvc/identity_ticket.go`, `credsvc/launch_start.go`, `chain_continues.go`, `followup.go`, `followups.go`, `reviewspec.go`, `runner/digest.go`, `runner/followup.go`, `runner/taskspec.go`, `runview/runview.go`;
  - exact comparisons with the identity's branch: `gitproxy/rules.go` (`decidePush`, `CheckPRWrite`, `checkPRCreate`) and `credsvc/labelroute.go` (`labelCorroborate`: `info.SourceBranch != labelRunBranchPrefix+runID`).
- F20. Rule. The identity, the git proxy and the label route are security fences: a security path, landed only on the owner's word. `SECURITY.md` states "exactly `fugaro/<run id>`" and "the one ref a push may move", is pinned by `internal/cli/docs_forge_labels_test.go`, and is mirrored in `website/content/security.md` and `docs/git-providers.md`.
- F21. Gap. Under D4825 as amended, the launcher computes the branch and stores it in a new task field, `run_branch`, because `branch` already means "follow-up". The credentials service mints the identity's branch from it, so the run still owns exactly one ref and every fence keeps its exact comparison. Only the label route builds the branch from the run ID. It accepts a head branch whose `BranchRunID` is the route's run ID, in either form. Reading the run's `task.json` would add a dependency and no security, because a run can rewrite its own `task.json` (`SECURITY.md`). The label still lands only on a pull request whose branch carries the route's own run ID: no slug can name another run, because the ID is a fixed 20 characters before the separator (round 3).
- F22. Gap. A follow-up continues its parent's branch, which may be slugged. Its identity's branch is the parent's full branch (`launch_budget.go` returns `spec.Branch`), so `BranchRE` must accept the slugged form and `BranchRunID` must return the 20-character ID from it. Both widen in place and keep their names, so their dozen callers need no edit. A follow-up's `branch` may then name `fugaro/<earlier-id>--<slug>`, which is the trust a bare follow-up branch has today. A slug makes the `fb` claim up to 42 bytes longer (an open item for the claims-size error).
- F23. Rule. (Round 3) `resume_task.go` copies the paused task whole, `run_branch` included, onto a follow-up, which F1's rule refuses. It falls back to the bare branch, not to `run_branch`. B3 fixes both before B5 lands.
- F23a. Rule. `followups.go` derives a first run's branch from the run ID alone "so a forged task cannot point the lookup at a branch of somebody else's run (F30)". The run record is written by the job, inside the agent's container, so it must not replace that. The launcher-written task's `run_branch` can: readers (`diagnose.go`, `followups.go`) take the task's `run_branch`, and the bare form when it has none. `resume_task.go`'s trust in `rec.Branch` predates this plan; B3 removes it (D4830).
- F27. Rule. The runner decodes the task with `task.Parse` (`DisallowUnknownFields`), so a runner older than this release refuses any task carrying `draft` or `run_branch`. Since the launcher always writes `run_branch` on a first run (D4827), every launch from a CLI newer than its images fails loudly at bootstrap until `fugaro update`. *Amended after round 2:* the credentials service decodes the task leniently and never runs `task.Validate` (`internal/credsvc/launch.go`, "Lenient on purpose"). An older service ignores `run_branch` and mints the bare branch; that window is closed by U5. The service's own check carries the security rule, because a launcher, or a shared-job run, can rewrite a queued `task.json` (`SECURITY.md`): `run_branch` is admitted only on a first coding run, only in the slugged form (B5 writes none when the slug is empty), and only when its run ID is the task's own (B2).
- F28. Gap. Main must never produce a branch main refuses. The launcher starts writing `run_branch` only in the last code task, after the service, the label route, the runner and the readers all accept it.
- F29. Gap. #6113: `init_project.go` sets `resumedCreation` on every later setup over a `fugaro_created=true` project. Gating the removal on the label alone would take back, on a later `setup`, a grant the owner added on purpose, which D4821's own reason forbids. The signal that exists is `e.firstRun()` (`setup.go`, `SetupPending`), which main's `docs/fixes-after-0-45-1/` plan uses for the same reason. The `fugaro_created` label is forgeable (`init.go`, `markCreated`), and `firstRun()` also holds on a machine with no config. So the removal runs only when this run created the project (`r.res.Created == id`), or when this machine's own config records an unfinished setup (`e.lc != nil && e.lc.SetupPending != ""`) and the label says created. The project's policy carries conditional bindings, so the edit reads and writes IAM policy version 3, as `user_revoke.go` does. That plan's S1 and S3 also edit `init_project.go` and redefine the resume, so S1 here lands after them.
- F30. Exists. `ee/coordinator/cli/declare.go` builds the branch at launch from the spec, before any record exists. It takes the spec's `run_branch`.
- F32. Gap. #6140 (found after the PR opened): the orchestrator's stalled tick (`internal/orchestrator/stalled_tick.go`, deciding in `internal/stalled/decide.go`) follows up or lands a stalled pull request on its own. A `--draft` pull request is stalled (outcome `draft`), so the daemon would undo the request. D4831 settles it.
- F31. Gap. #6140: the change-set hold applies only when the run would have been ready (`r.spec.ChangeSet != nil && ready`). `--draft` keeps a failed, halted or unreviewed run's own ending.

**#6162: apply and unpublished config**

- F24. Exists. `config status` (`internal/cli/config_status.go`, `cfgSession.status`) computes `Unpublished` for the two documents (`docLayer`, `docProject`) by reading the published copy from the bucket. `apply`'s two "Nothing to apply." sites are `applyNothing` and `printApplyStatus` (`internal/cli/apply.go`), and both `--json` paths use `applyDocJSON` (`schemas/apply-status.schema.json`).
- F25. Exists. Whether a diff needs `--executable-changes` is `config publish`'s own test over `config.ExecutableKeys` (`internal/cli/config_publish.go`). The apply line reuses it rather than restating it.
- F26. Gap. `apply --status` is "the one read the console is admitted to" and today reads nothing remote. D4826 adds one bucket read. A failed read prints one line with its real cause (CLAUDE.md "A skip or refusal says its real cause"), and `--json` carries the reason.

## Decisions

| # | Question | Recommendation | Answer |
| --- | --- | --- | --- |
| D4820 | #6109: the word beside `pro` | `(standard)`: short, true, promises no Enter answer | `(standard)`. 2026-12-21, owner. |
| D4821 | #6113: where the default accounts' primitive roles are removed | Setup only: after the installation apply, on a `fugaro_created=true` project, with an etag'd IAM edit removing `roles/editor` and `roles/owner` from `defaultAccountRE` members | Setup only. 2026-12-21, owner: nothing can depend on the grant yet; an update must not take back a grant the owner added later. |
| D4822 | #6122: where the count and progress lines go | stderr and the command log, the final sorted list and plan kept on stdout, `--json` unchanged | As recommended. 2026-12-21, owner. |
| D4823 | #6126: which fix | Bounded parallel file reads in both providers' `Tree`, plus one progress line; digest, proxy and `.dockerignore` handling unchanged | As recommended. 2026-12-21, owner. The archive route and the `.dockerignore` digest are declined below. |
| D4824 | #6140: what a `--draft` run records | Outcome `draft` with the reason "kept a draft on request", plus the run-record field `draft_on_request`; in the five-state vocabulary it is stalled and the reason tells it apart | As recommended. 2026-12-21, owner. |
| D4825 | #6148: who decides the slug | The runner, from its title; the identity keeps `fugaro/<run-id>`; every fence accepts the bare form or `<id>--<slug>` through one shared function | **Pin one slug, stored in the task's `run_branch` and minted into the identity by the credentials service. Amended after review, not the recommendation** (2026-12-21, owner). History: the first answer took the recommendation; the round-1 review showed this lets a run push any number of `fugaro/<own-id>--*` branches. Asked again, the owner chose to **pin one slug**: the launcher computes `task.RunBranch(id, title)` into a new task field `run_branch`, and the credentials service mints the identity's branch from it. The run owns exactly one ref, and the fences keep exact comparison (F21). |
| D4827 | #6148: a CLI newer than its job images | Write `run_branch` only when the image's runner reads it (the `titlesSince` pattern), otherwise the bare branch | **Always write it and fail loudly** (2026-12-21, owner, not the recommendation): a run on an un-updated image fails at bootstrap naming the unknown field, until `fugaro update` (F27). |
| D4828 | #6140: an older runner and `draft: true` | No gate: the run fails loudly at bootstrap | As recommended. 2026-12-21, owner: a writer never judges a reader's release. |
| D4829 | #6148: the label route after round 3 | Accept a head branch whose run ID is the route's run, slug or bare; read no `task.json` | As recommended. 2026-12-22, owner. |
| D4830 | The follow-ups round 3 left outside the plan | File one issue | **Add them to this plan** (2026-12-22, owner, not the recommendation): `resume_task.go` stops trusting `rec.Branch` (B3), the claims-size error allows a longer `fb` (B2), and the three live-check scripts name the slugged branch (B8). |
| D4831 | #6140: the daemon and a draft kept on request | Skip it: no follow-up, no landing, one line saying why | As recommended. 2026-12-22, owner (D3). |
| D4826 | #6162: where the unpublished line shows | `apply` and `apply --status`, text and `--json`, for both config documents, best-effort | As recommended. 2026-12-21, owner. |
| D4832 | `repos rm` over a repository the allow-list does not admit (found on `belong` 2026-12-22: `edgeappinc/edgekioskapp` stayed in the local config) | Refuse: nothing to remove | **Remove what it finds** (its `repos:` entry, image mapping and jobs), leave the allow-list alone, say so in one line (2026-12-22, owner; RM1). |

## Resolutions

One defensible answer each; stated, not asked.

- R1 (#6111). `troubleshoot` takes `--project` and `--config` with the help text the other project commands use (`cloud.go`). It passes them to `selectedProjectErr` and to the doctor it runs. `FUGARO_PROJECT` keeps working.
- R2 (#6113). Removing the grant from an account that holds no primitive role is a no-op. A failed removal is a warning naming the `gcloud` line doctor prints today, never a failed setup.
- R3 (#6122). The count line: `listed <N> repositories in <patterns>: <E> excluded, <S> skipped, <R> to read`. A zero part is left out. The per-repository line: `[<i>/<R>] <owner/name>  <the line's detail>`, padded as in the issue.
- R4 (#6126). Eight reads at a time. The progress line is one line, rewritten in place on a terminal and printed every 25 files otherwise: `reading context <repo>@<short commit>: <done>/<total> files`.
- R5 (#6140). On a host with no drafts, the existing `[DRAFT] ` title path applies unchanged. The pull-request status section says "Kept a draft on request (`--draft`)."
- R6 (#6148). `task.RunBranch(runID, title)` is the one function, called only by the launcher. The slug rules are the issue's: lowercase, `[a-z0-9]` words joined by `-`, at most 40 characters cut at a word boundary, no leading or trailing `-`, empty means no suffix. The separator is `--`.
- R7 (#6162). The line: `The <layer|project file> has unpublished changes: fugaro config publish[ --executable-changes]`. After "Nothing to apply." it reads as the issue's example. With pending steps it comes after the table. `--json` adds `unpublished` (a list of document names) and `unpublished_unread` (the read's error, when it failed).

## Considered and declined

- #6126 item 1 (one-request archive, GitHub blob SHAs): it adds a proxy route on a security path, and a new digest scheme rebuilds every catalog entry once. Not needed once parallel reads cut the time about eightfold. Can come back as its own issue.
- #6126 item 2 (`.dockerignore` in the digest): the build already honours it (F12). The digest would need Docker's pattern semantics, which means a new dependency or a hand-written matcher.

## Open tensions and items

- D4825's amended text was confirmed by the owner on 2026-12-22.
- None left outside the plan: D4830 moved the follow-ups into B2, B3 and B8, and D4831 answers F32.

## UNVERIFIED

- U1. Whether the compute default account exists when setup's installation step ends, on a project `--create-project` made (F7). Check 1550 settles it; the owner runs it.
- U2. Whether the Bitbucket proxy and API rate limits accept eight concurrent `src` reads from one build without 429s. The read count is unchanged, only the rate. Check 1551 settles it; the owner runs it.
- U3. That a slugged branch pushed through the live Bitbucket proxy opens its pull request, and that a GitHub run's label route passes (F19, F21). Check 1552; the owner runs it.
- U4. Withdrawn after round 3: the label route no longer reads `task.json` (F21).
- U5. That `fugaro update` deploys the credentials service before it rebuilds the job images, so no new runner meets an older service. If it does not, B5 stops and raises it: a new runner pushing a slugged branch to an older service is refused at push, after the work.
