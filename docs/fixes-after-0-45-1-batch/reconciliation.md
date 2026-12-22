# Reconciliation: fixes after 0.45.1

Checked against `main` at `5556fae4a1` on 2026-12-21. Where this document disagrees with [spec.md](spec.md), this document wins.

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

- F2. Exists, partly. `newTroubleshootCmd` (`internal/cli/troubleshoot.go`) takes `--json`, `--max-turns` and `--max-budget-usd` only. The project is read by `readTroubleshootResolution`, which calls `selectedProjectConfigReadOnly(ctx)`, which is `selectedProjectErr(ctx, cloudOptions{}, resolveCheckout)`: the empty `cloudOptions` is where a `--project` / `--config` value goes in.
- F3. Gap. `troubleshootDoctor` runs `newDoctorCmd()` with `SetArgs([]string{})`. With `--project`, doctor must be given the same project, or the evidence explains a different project than the one named.

**#6113: the default compute account's roles/editor**

- F4. Exists. `infra.DefaultAccountRisks` (`internal/infra/firebase.go`) finds a default account (`defaultAccountRE`) holding `roles/editor` or `roles/owner`. `preflight.IAMPolicy` (`internal/preflight/google.go`) turns it into doctor's `default-service-accounts` check, and `init_firebase.go` warns with the same `gcloud` line.
- F5. Exists. `infra.ProjectInfo.CreatedByFugaro` reads the `fugaro_created=true` label (`CreatedLabelKey`, `internal/infra/projectcreate.go`).
- F6. Rule. `deploy/terraform/terraform_test.go` refuses `google_project_iam_binding` and `google_project_iam_policy` (authoritative project bindings). A removal must be an etag'd read-modify-write of the one member, never an authoritative binding. D4781 puts it in the CLI, so the Terraform rule is not reached.
- F7. Gap. The compute default account exists only once `compute.googleapis.com` is enabled. Which setup step first enables it is not established (U1). The removal runs after the last setup step that enables an API, and doctor's check stays as the backstop.

**#6122: repos add progress**

- F8. Exists. `runProjectReposEnrollBulk` (`internal/cli/project_enroll_bulk.go`) builds `toRead`, then `bulkReadPlans` calls `repofiles.Read` once for the whole list and judges each repository afterwards. `repofiles.Read` (`internal/repofiles/reader.go`) is already sequential (`readOne` per repository), so reading one at a time and judging each as it arrives costs no speed.
- F9. Gap. The count line needs the listed, excluded and to-read counts. `bulkList` returns the listing and the exclude loop counts `matched`. Repositories dropped before reading (already enrolled, not admitted, own root) are a fourth figure the issue's example leaves out. The line names them as `skipped`, so the numbers add up.
- F10. Exists. `project repos add` has `--json` (`project_enroll.go`). D4782 sends the new lines to stderr, so stdout and the JSON document do not change.

**#6126: catalog context read**

- F11. Exists, as the issue says. `contextHash` (`internal/catalog/fetch.go`) calls `TreeReader.Tree` and digests every file (`contextDigest`, D1401). The Bitbucket `Tree` (`internal/gitprov/bitbucket/commits.go`) lists, then calls `srcFile` once per file in a loop. The GitHub `Tree` (`internal/gitprov/github/commits.go`) lists with `git/trees?recursive=1`, then calls `blob` once per file. Both are sequential.
- F12. Exists. The build already honours `.dockerignore`: the entry's step is a `docker build` over the checked-out context (`internal/backend/gcp/catalog_clone.go`, `catalog.go` `buildStepCwd`), and docker reads `.dockerignore` at the context root. Only the digest ignores it. D4783 leaves the digest unchanged.
- F13. Gap. `catalog.Resolve(ctx, open, kind, e)` has no writer, and it is called by `catalog_copy.go` (image build) and `update_catalog_guard.go`. A progress line needs a callback. It goes on `gitprov.TreeLimit` as an optional field, so the other callers pass nothing and print nothing.
- F14. Gap. Bounded parallel reads must keep `TreeLimit`'s byte ceiling exact. The ceiling is checked against bytes as they arrive (`total`), so the parallel read keeps an atomic running total and cancels the rest on the first overrun. A failure keeps naming the file that failed.

**#6140: run --draft**

- F15. Rule. CLAUDE.md: "the outcome `ready`, which the runner writes only for a pull request it really left ready". The issue's "records its outcome and verdict as it would" cannot record `ready`. D4784 settles it.
- F16. Exists. The change-set hold already ends a run `StatusSucceeded` + `OutcomeDraft` with a reason (`held` in `finalize`'s ending switch, `internal/runner/runner.go`), and reviewers and labels are applied only by `applyReady` (`internal/runner/prflow.go`). `--draft` takes the same path with its own reason.
- F17. Gap. `task.Spec.Branch` means "follow-up" (`IsFollowUp`), so the flag needs its own task field (`draft`), and the run record a field (`draft_on_request`). Both are added fields of wire formats (`schemas/task.schema.json`, `schemas/result.schema.json`); no version bump.
- F18. Rule. A follow-up carries `--draft` only when given again (issue). The `working` skill documents the flag, and `plugin/` tests check every flag a skill names.

**#6148: run branch slug**

- F19. Wrong. "The one parser (`internal/task/task.go`)" and "the push guard" are not the whole set. The branch `fugaro/<run-id>` is built or matched exactly in about fifteen places:
  - builders: `runner.go` (`CheckoutNewBranch`, `rec.Branch`), `run.go` (`launchResult.Branch`), `launch_budget.go` (the identity's branch), `credsvc/launch_start.go`, `diagnose.go`, `followups.go`, `resume_task.go` (falls back to it), `ee/coordinator/cli/declare.go`;
  - matchers: `task.BranchRE` (used by `task.Validate`, `credsvc/auth.go`, `credsvc/identity_ticket.go`, `chain_continues.go`, `followup.go`, `followups.go`, `reviewspec.go`), `credsvc/labelroute.go` (`info.SourceBranch != labelRunBranchPrefix+runID`), `gitproxy/rules.go` (`source.branch != id.Branch`, `pr.SourceBranch == id.Branch`), `orchestrator/labelplan.go` (documented exact match).
- F20. Rule. Several matchers are security fences (credentials service, git proxy, label route): a security path, landed only on the owner's word.
- F21. Gap. Who decides the slug decides the rollout. If the launcher put the slugged branch into the run identity, a runner from an older image would push the bare branch and be refused. D4785: the runner derives the slug from its own title. The identity keeps `fugaro/<run-id>` as the authority, and each fence accepts the bare branch or `<authority>--<slug>`. An old runner pushes the bare branch and still passes.
- F22. Gap. A follow-up continues its parent's branch, which may be slugged. Its identity's branch is the parent's full branch (`launch_budget.go` returns `spec.Branch`), so `BranchRE` must accept the slugged form and `BranchRunID` must return the 20-character ID from it.
- F23. Gap. Readers that rebuild the branch from the run ID (`diagnose.go`, `followups.go`) must read `rec.Branch` and fall back to the bare form only when the record has none.

**#6162: apply and unpublished config**

- F24. Exists. `config status` (`internal/cli/config_status.go`, `cfgSession.status`) computes `Unpublished` for the two documents (`docLayer`, `docProject`) by reading the published copy from the bucket. `apply`'s two "Nothing to apply." sites are `applyNothing` and `printApplyStatus` (`internal/cli/apply.go`), and both `--json` paths use `applyDocJSON` (`schemas/apply-status.schema.json`).
- F25. Exists. Whether a diff needs `--executable-changes` is `config publish`'s own test over `config.ExecutableKeys` (`internal/cli/config_publish.go`). The apply line reuses it rather than restating it.
- F26. Gap. `apply --status` is "the one read the console is admitted to" and today reads nothing remote. D4786 adds one bucket read. A failed read prints one line with its real cause (CLAUDE.md "A skip or refusal says its real cause"), and `--json` carries the reason.

## Decisions

| # | Question | Recommendation | Answer |
| --- | --- | --- | --- |
| D4780 | #6109: the word beside `pro` | `(standard)`: short, true, promises no Enter answer | `(standard)`. 2026-12-21, owner. |
| D4781 | #6113: where the default accounts' primitive roles are removed | Setup only: after the installation apply, on a `fugaro_created=true` project, with an etag'd IAM edit removing `roles/editor` and `roles/owner` from `defaultAccountRE` members | Setup only. 2026-12-21, owner: nothing can depend on the grant yet; an update must not take back a grant the owner added later. |
| D4782 | #6122: where the count and progress lines go | stderr and the command log, the final sorted list and plan kept on stdout, `--json` unchanged | As recommended. 2026-12-21, owner. |
| D4783 | #6126: which fix | Bounded parallel file reads in both providers' `Tree`, plus one progress line; digest, proxy and `.dockerignore` handling unchanged | As recommended. 2026-12-21, owner. The archive route and the `.dockerignore` digest are declined below. |
| D4784 | #6140: what a `--draft` run records | Outcome `draft` with the reason "kept a draft on request", plus the run-record field `draft_on_request`; in the five-state vocabulary it is stalled and the reason tells it apart | As recommended. 2026-12-21, owner. |
| D4785 | #6148: who decides the slug | The runner, from its title; the identity keeps `fugaro/<run-id>`; every fence accepts the bare form or `<id>--<slug>` through one shared function | As recommended. 2026-12-21, owner. |
| D4786 | #6162: where the unpublished line shows | `apply` and `apply --status`, text and `--json`, for both config documents, best-effort | As recommended. 2026-12-21, owner. |

## Resolutions

One defensible answer each; stated, not asked.

- R1 (#6111). `troubleshoot` takes `--project` and `--config` with the help text the other project commands use (`cloud.go`). It passes them to `selectedProjectErr` and to the doctor it runs. `FUGARO_PROJECT` keeps working.
- R2 (#6113). Removing the grant from an account that holds no primitive role is a no-op. A failed removal is a warning naming the `gcloud` line doctor prints today, never a failed setup.
- R3 (#6122). The count line: `listed <N> repositories in <patterns>: <E> excluded, <S> skipped, <R> to read`. A zero part is left out. The per-repository line: `[<i>/<R>] <owner/name>  <the line's detail>`, padded as in the issue.
- R4 (#6126). Eight reads at a time. The progress line is one line, rewritten in place on a terminal and printed every 25 files otherwise: `reading context <repo>@<short commit>: <done>/<total> files`.
- R5 (#6140). On a host with no drafts, the existing `[DRAFT] ` title path applies unchanged. The pull-request status section says "Kept a draft on request (`--draft`)."
- R6 (#6148). The slug rules are the issue's: lowercase, `[a-z0-9]` words joined by `-`, at most 40 characters cut at a word boundary, no leading or trailing `-`, empty means no suffix. The separator is `--`.
- R7 (#6162). The line: `The <layer|project file> has unpublished changes: fugaro config publish[ --executable-changes]`. After "Nothing to apply." it reads as the issue's example. With pending steps it comes after the table. `--json` adds `unpublished` (a list of document names) and `unpublished_unread` (the read's error, when it failed).

## Considered and declined

- #6126 item 1 (one-request archive, GitHub blob SHAs): it adds a proxy route on a security path, and a new digest scheme rebuilds every catalog entry once. Not needed once parallel reads cut the time about eightfold. Can come back as its own issue.
- #6126 item 2 (`.dockerignore` in the digest): the build already honours it (F12). The digest would need Docker's pattern semantics, which means a new dependency or a hand-written matcher.

## Open tensions and items

None.

## UNVERIFIED

- U1. Whether the compute default account exists when setup's installation step ends, on a project `--create-project` made (F7). Check 1530 settles it; the owner runs it.
- U2. Whether the Bitbucket proxy and API rate limits accept eight concurrent `src` reads from one build without 429s. The read count is unchanged, only the rate. Check 1531 settles it; the owner runs it.
- U3. That a slugged branch pushed through the live Bitbucket proxy opens its pull request and passes the label route (F19, F21). Check 1532; the owner runs it.
