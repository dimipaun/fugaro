# Reconciliation: update reliability

Checked against `main` at `8dcd9f0b00` on 2026-12-22, re-checked at `524b2befac` (v0.46.0) after round 1. Where this document disagrees with [spec.md](spec.md), this document wins.

## Modules

Six modules, one per issue, none depending on another (D4840):

| Module | Issue | What it changes |
| --- | --- | --- |
| `gcloud-noninteractive` | #6252 | every gcloud child Fugaro starts, and the refusal when its login has expired |
| `bitbucket-throttle` | #6263 | the credentials service's person route, the CLI's reading of a refusal, the reads one update makes |
| `shared-config-publish` | #6264 | when and how `fugaro/config.yaml` is written during an update |
| `quiet-output` | #6262, #6267 | the retirement lines and the summary block's opening rule |
| `enrol-default` | #6197 | the default entry `repos add` compares against |
| `followups-0-46` | #6310 | twenty small fixes from the 0.46.0 reviews |

## Assumptions

- A1. Each module ships alone; none is in a release gate. The 0.47.0 scope puts this plan first (owner, 2026-12-22), which orders launches, not approvals.
- A2. #6252's "hang" is a gcloud child that waits (on a re-authentication prompt, or up to its 30-second timeout once per repository read), not a Go client call: `fugaro update` authenticates with ADC.
- A3. #6263's "layer step" means the enrolled-repository reads (`e.repos`) that many update steps share; the `layer` stage itself reads no repository (F12).
- A4. #6310 is one module of independent small fixes; each keeps its own id from the issue's grouping (S, E, R, K, M, O).

## Findings

**#6252: gcloud-noninteractive**

- F1. Wrong in issue. `fugaro update` authenticates with ADC through the Go client libraries (`google.DefaultTokenSource` in `internal/cli/init_firebase.go`, `internal/cli/managed_apply.go`; Terraform with ADC). No update stage shells out to gcloud as its job.
- F2. Exists. Update reaches gcloud only through the person identity token: `personIdentity` (`internal/cli/personid.go`) mints from the ADC file first, and runs `personGcloudIdentity` (`gcloud auth print-identity-token`) when there is no ADC user document, when ADC is a service, impersonated or external account, or as `personMint.Gcloud` after the credentials service refuses the ADC token's identity. Callers on the update path: `catalogGuard.openRepo` (`update_catalog_guard.go`), `liftOpener` (`update_lift.go`), `runImageBuildCatalog` (`image_build_catalog.go`), the enrolled read (`update_repos_read.go`), `config_mirror.go`. Each is reached once per repository, and each gcloud call waits up to `reviewIdentityTimeout` (30 s).
- F3. Exists, partly. Three places exec gcloud, with no shared runner: `billing.ExecRunner` (`internal/billing/gcloud.go`, setup's billing question only; sets `CLOUDSDK_CORE_SHOULD_PROMPT_TO_ENABLE_API=false` through `gcloudEnv`), `reviewGcloudRun` (`internal/cli/reviewverify.go`, used by `personGcloudAccount` and `personGcloudIdentity`), and `execRunner` in `ee/licence/mint/kms.go` (the owner's signing tool). None sets `CLOUDSDK_CORE_DISABLE_PROMPTS`. None sets `cmd.Stdin`, so every child already gets `/dev/null` (wrong in issue: no child inherits the terminal's stdin).
- F4. Gap. No child is started in a session of its own (`internal/procgroup` uses `Setpgid` only). gcloud's re-authentication reads the password from the controlling terminal, not stdin (U1), so a closed stdin alone may not stop the wait.
- F5a. Exists, and it narrows the cause. `personIdentity`'s doc comment records (verified 2026-11-30) that `print-identity-token` with fresh ADC and an expired login fails at once with "Reauthentication failed", and an update whose ADC is a person's never reaches gcloud. So the reported wait may be another child: git or docker reaching gcloud through a credential helper (`init_repo_target.go`, `context_ref.go`), which G1 does not cover (U5). `reviewGcloudRun` drops gcloud's stderr on purpose, so no refusal quotes a child's words. G1 classifies stderr into a sentinel and does not carry the text.
- F5. Wrong in the code. `personGcloudIdentity`'s refusal names `gcloud auth application-default login`. With ADC valid and the gcloud user login expired, the fix is `gcloud auth login`.
- F6. Gap. No up-front gcloud check exists (`internal/preflight` checks the environment, Terraform, Docker and billing). A blanket one would refuse updates that never reach gcloud (F2); declined (D4841).
- F7. Rule. `docs/no-prompt-policy/spec.md` says calls to underlying tools are non-interactive, "gcloud with the quiet flag"; D1547 covers Fugaro's own stdin only. No decision says what a child gets. This plan's G1 states it in the reconciliation of that policy's sense, without a new policy decision.
- F8. Exists. Tests fake gcloud two ways: function seams (`reviewGcloudRun`, `billing.Gcloud{Run}`) and fake binaries on `PATH` (`internal/testutil/fakecmd.go`). Only a fake binary tests the real exec settings, so G1's test uses one.

**#6263: bitbucket-throttle**

- F9. Exists. A throttle is classified by `internal/bbtokens/select.go`, using `ClassThrottled = "token_throttled"` from `bbtokens.go`; `reactToBitbucket` (`internal/credsvc/bitbucketproxy.go`) stores each token's hold (`bbtokens.Status{State, Until}`) from Bitbucket's reset header, and `throttledHold` gives the earliest end.
- F10. Wrong in the code: the cause of the issue's 400. The run and build route (`bitbucketProxy`) answers a throttle with `refuseThrottled`: 429, `Retry-After`, body `exhausted_until`. The person route (`personProxy`, `internal/credsvc/bitbucketproxy_person.go`) sends every `*bbtokens.Refusal`, throttle included, through `refuseProxyReason`: 400 `request_refused`, message "the request is refused before any credential is read: token_throttled", which is untrue for a throttle. No test covers a throttle on the person route.
- F11a. Rule. `WireError.class` is a closed set: `ValidRefusalClass` (`wire.go`) admits only the mint classes, and `ReadWireError` refuses a body carrying any other. `wire.go` also says a refusal whose type already names what happened carries no class. `exhausted_until` is such a type. So D4844's `class: token_throttled` would break every `ReadWireError` reader, and is dropped (D4844, amended after review). `refuseThrottled` sends no `Retry-After` when no hold is known, and `throttledHold` takes the earliest hold across the bundle, so a wait can be early, never late.
- F11. Gap. The CLI drops the cause. `httpjson.Client.do` (`internal/gitprov/httpjson/httpjson.go`) keeps the status and 512 bytes of body in `StatusError` and discards the headers; `statusMessage` (`internal/repofiles/reader.go`) keeps only the body's `error` field. `WireError` (`internal/credsvc/wire.go`) already has `Class` and `ResetAt`; the 429 answer fills neither.
- F12. Wrong in issue. The `layer` stage (`init_layer_stage.go`) reads no repository. The repeated reads are lift's own pass and the shared memo's.
- F13. Exists, partly. `reposState` (`internal/cli/update_repos.go`) memoises the enrolled reads for one run, but `serviceMoves` forgets it and `rereadStage` reads every repository again. Lift (`update_lift.go`, `readLiftRepositories` through `liftOpener`) has its own pass, and re-plans when `Held` changes or the service moves. One update reads each repository two to three times, at about 4–6 calls each (`repofiles.readOne`), with no pacing.
- F14. Exists. The catalog guard (`guardCatalogEntries`) runs before the first stage and caches an opener per repository. The rebuild resolves its source branch in `catalogTarget.commit` (`image_build_catalog.go`). The Cloud Build clone step (`catalogCloneStepID`, `internal/backend/gcp/catalog_clone.go`) goes through the same service and token pool, and already gets 429 there.
- F15. Exists, by design. `CatalogImages` is the last stage (`internal/initflow/stage.go` `order`, comment: "being last leaves every other step done when a rebuild fails"). D4845 keeps it there.
- F16. Gap. Nothing carries a wait to the to-do: `imagesStage.catalogOutcome` ends a failed rebuild with "run fugaro update again", and the build result records only `FailedStep`.
- F17. Exists. Lift migrates nothing except local `agent.auth` edits; `offerRetiredKeyRemoval` only prints. Both are advisory. The `e.repos` reads are not: images, secrets, policy migration and checkout plan from them.
- F18. Wrong in the code. `initflow.Lift`'s doc comment still says the stage writes edits, recipe objects and cap nodes. T3 corrects it while it is in the file.
- F19. Rule. `.claude/rules/credentials-service.md`: an independent review before merge; exactly one audit line per refusal (`audit.go`, whose vocabulary already holds `exhausted_until`); no token named in a class; the person routes stay fail-closed, audited and read-only. A 429 answer for a refusal the route already makes does not widen it.

**#6264: shared-config-publish**

- F20. Exists. Every publish goes through `publishSharedConfig` (`internal/cli/init.go`) → `publishSharedWarn` → `publishSharedValue` (`internal/cli/sharedcfg.go`). Callers during update: `writeConfig`, `imagesStage.record`, `computeStage.recordBatchBlock`, `writeRepoConfig` (once per served repository through `convergeSharedEnrolments` → `enrolSharedRepo`) and `forgetSharedRepo`. The per-repository writes are the ×12.
- F21. Gap. `publishProjectOnce` (`projectcfg_publish.go`) skips an unchanged `fugaro/project-config.yaml`, but `publishSharedValue` always `Put`s `fugaro/config.yaml`, even when the merged bytes equal what it just read.
- F22. Gap. `blobx.Bucket.Put` does not retry. The closest helper, `retryRead` (`internal/backend/gcp/read_retry.go`), retries reads only and is unexported.
- F23. Gap. The summary does not say whether the shared config ended published; a failure is one warning, success a `stageDetail` line.
- F24. Rule. `docs/update-output/reconciliation.md` D4453: `publishSharedConfig` records the new project-config generation into the engine's `r.lc`, and `refreshLocalOptIn` (R15) runs after it. A single end publish keeps both.

**#6262, #6267: quiet-output**

- F25. Exists, the cause. `retireSharedRoot` (`internal/cli/init_retire.go`) writes "Nothing to retire: …" to `r.w`. Update already diverts `r.w` lines to the log (`logOnly`, D4448) unless `screenLine` keeps them, and `screenKeeps` (`update_screen_summary.go`) keeps every line containing "retire". Dropping the word would hide real retirements; the line moves to `stageDetail()` instead (log always, terminal with `-v`).
- F26. Exists. `retireRootsOf` already sets a count (`enrolmentNote`: "retired the own roots of N of the project's M enrolled …") and adds a per-repository ledger line for each retired one.
- F27. Gap. Per-repository notes that repeat one cause for every repository: `noteRootRetireHold` (when the policy cannot be read), `noteUnservedRepo`, and `convergeSharedEnrolments`'s "was not enrolled here" notes. The D4449 dedupe in `warn` keys on the full text, which holds the repository name, so none collapses. Resolved in R2.
- F28. Rule. `docs/update-output/reconciliation.md` D4441: a no-op step leaves no line. #6262 follows it.
- F29. Exists, with a twist. `SummaryBlock.Render` (`internal/report/summary.go`) draws the two rules (60 `─`, or `-` in ASCII). Under the opening rule are the optional rerun line, then the header: update's `summaryHeader` or doctor's literal `Summary`. `update` and `doctor` draw the block; `setup` does not.
- F30. Rule. Tests pin the rules: `TestSummaryBlockFencedByRules` (`internal/report/summary_test.go`: first line equals last), `isRule` in `update_screen_budget_test.go` (keeps the rules out of D4444's line budget, as D4444's 2026-12-21 amendment says), and `doctor_render_test.go` (`lines[2] == "Summary"`). No docs test pins the block.

**#6197: enrol-default**

- F31. Exists, mostly fixed. #6237 (`6dbf13ceb6`, followups-after-0-44-0 K2) made `reposEnrolmentImage` (`project_enroll_converge.go`, shared with the bulk path) call `workflowKeyRedundant` (`update_job_model_migrate.go`), the same predicate update's K1 drops keys with.
- F32. Gap, the rest of the bug. `reposEnrolmentImage` passes both `planDefault` and `node.DefaultEntry()`, and the predicate needs them equal; the node's default is read before this run publishes. On a first enrolment the node has no catalog, so its default is `base`, while the catalog this run publishes marks `team`: the predicate is false and the key is written; the next run drops it.
- F33. Wrong in issue (line numbers). The tests that assert the redundant key are `TestReposAddConvergesAHalfDoneEnrolment`, `TestReposAddPublishesOverTheGenerationItsAllowListWriteLanded`, `TestReposAddWritesWorkflowImagesNotRepoImages` and a fourth, `TestReposAddKeepsAnEmptyRepoImagesEmpty`. `TestReposAddIsIdempotentOverACompletedEnrolment` pins `image_name: team`; it keeps the pin as the pinned-key case.

**#6310: followups-0-46.** Every item was checked against `main`; all are open, except O3, which is partly done.

- F34. S1 open: `askRigor` and `askBudget` (`internal/cli/setup.go`) take `rigor_pending` and `budget_pending` and print nothing.
- F35. S2 open: `askRigor` refuses an invalid saved mode with `--rigor <mode>: …`, naming a flag never passed.
- F36. S3 open: when `settleGrades` (`update_grades_migrate.go`) cannot drop `model_grades`, the policy publish's `gradesRemain` refusal (`project_cmd.go`) still says to run `fugaro update`.
- F37. S4 open: `resumesFirstApply` (`init_new_machine.go`) ends on `resumedCreation != ""`, and every case in `setup_resume_test.go` sets it, so nothing tests the empty label.
- F38. E1 open: `metaAgentEffort` (`internal/settings/meta_agent.go`) is `TypeEnum` and the layer row (`meta_layer.go`) is `TypeString`. Neither names `crafts.<craft>.effort`. `whyLevelEffort` and `whyKept` (`internal/config/scope.go`) generate `docs/repo-settings.md` rows saying both "ignored" and "settable".
- F39. E2 open: `settingsRefuseRow` (`settings_set.go`) points a level effort at `fugaro models`, whose `runModelsUse` then refuses with `levelEffortCraft`. This is a security path (floor `settings-writes`).
- F40. E3 open: `plugin/skills/setup/reference/decisions.md`, `docs/multi-model.md` and `accounts_add.go`'s help name a plain `fugaro accounts pool add`, which now makes a personal pool; a project pool needs `--shared`.
- F41. R1 open: `budgetBranch` (`launch_budget.go`) and `launchBranch` (`internal/credsvc/launch_start.go`) do not exclude `recipe.ModeReview`; `task.Validate` does. No launch path reaches it today.
- F42. R2 open: `run_context_bitbucket_test.go` has `TestContextRefBitbucketUsesTheProxy` but no fan-out test through the proxy.
- F43. R3 open: `plugin/skills/working/SKILL.md` and `docs/status.md` lack the kept-draft clause. The skill is 24572 bytes against `maxSkillBytes` 24576 (`plugin/skills_lint_test.go`), so the clause needs a trim elsewhere in the file.
- F44. R4 open: `docs/config-management/reconciliation.md`'s X1b history sentence reads 585 rows, where the historical figure was 583. #6294 (fixes-after-0-45-1 S2) overwrote it and added no sentence of its own. `cfmRegistryRows` is 585.
- F45. K1–K4 open (`catalog_copy.go` `contextProgress`, `catalog_copy_progress_test.go`, `image_build_catalog.go`):
  - K1: the tee is unwrapped off a terminal too.
  - K2: the progress test passes on empty output.
  - K3: nothing pins the wiring.
  - K4: a failed read leaves the frame without a newline.
- F46. M1 open, by reading: `redactArgv` (`report_invocation_log.go`) runs `RedactURLsIn(RedactURLIn(a))`. `schemelessUserinfo` (`internal/config/providers.go`) skips userinfo containing a space, and `RedactURLsIn` splits on spaces, so `user:pa ss:x@host` keeps `pa`.
- F47. M2 open: `credentials_mobile.go` echoes the raw RTDB URL value in two refusals; `internal/firestore/client.go` `ValidateURL` echoes `raw`. `internal/rtdb/client.go` already says "the value is not a URL".
- F48. O1 open: `writeManagedSettings` (`internal/runner/agentenv.go`) writes nothing when the gateway is off, the stage is not a review and no account serves it, and with an account it writes no pins. The stage effort then lives only in the process env, which a checkout's `.claude/settings.json` `env` block overrides. The owner ruled 2026-12-22: effort comes from the node only. The path is `/etc/claude-code/managed-settings.json` inside the job container (`agent.ManagedSettingsPath`). Security path (`agent-environment-runner`).
- F49. O2 open, code against ruling: D4762 (`docs/personal-pools-default/reconciliation.md`) refuses a two-pool launch at launch. `runSlipEnv` (`internal/cli/run.go`) warns and launches with no slip, and `TestPersonalPoolsByDefaultEndToEnd` pins the warning.
- F49a. Rule. The service answers a grant from a person with two or more personal pools as 400 `request_refused`. The error is `errTwoPersonalPools` (`internal/credsvc/launcherpool.go`), which holds only a count, and its message says "you have N pools of your own: choose one with fugaro accounts pool designate POOL". It is raised in `slip.go` at grant time and in `chain.go` at call time. The orchestrator's "no grant" refusal has the same type, and must stay a warning. `fugaro run` tells the two apart today only by matching the message (`twoPoolsRefusal` in `run.go`), which `wire.go` forbids: callers must not read the message. The owner chose a type of its own that names the pools (D4846, amended after review). FO2b deletes the message match.
- F50. O3, partly done:
  - The craft-effort T7 paragraph is already in `docs/releases/v0.46.0.md`.
  - The personal-pools S2 pin window (a grant pins its pool for the slip's life, across pause and resume) is in no release notes.
  - `docs/job-launch-grant/README.md` still says "plan only", though the release lines shipped in v0.45.0.
- F51. Rule. Test labels: only `internal/cli` is opted in (`docs/test-labels/map.json`); a new or changed test file there carries `//fugaro:labels`.

## Decisions

| # | Question | Recommendation | Answer |
| --- | --- | --- | --- |
| D4840 | How to split the seven issues | Six modules in one spec, one per issue (#6262 and #6267 together) | As recommended. 2026-12-22, owner. |
| D4841 | #6252: the fix | One gcloud runner (no prompts, no stdin, its own session, a short timeout). The first re-authentication failure is remembered for the run and refuses once, naming `gcloud auth login`. No up-front check. | As recommended. 2026-12-22, owner: an update that never reaches gcloud is never refused for it. |
| D4842 | #6264: when `fugaro/config.yaml` is written | Once, at the end of the update (also when it fails), skipped when the bytes match, a 429 retried with backoff. The summary says published, unchanged or not published. | As recommended. 2026-12-22, owner. |
| D4843 | #6263: how far to cut the reads | One read per repository per run: lift reads through the shared memo, and the reread fetches only repositories whose first read was refused. No cross-update cache. | As recommended. 2026-12-22, owner. |
| D4844 | #6263: the person route's throttle answer | The same 429 as the run route, with `Retry-After`, class `token_throttled` and `reset_at`. The CLI keeps the header and prints one line: `Bitbucket rate limit reached; retry after HH:MM`. | As recommended, 2026-12-22, owner. **Amended after review** (round 1, 2026-12-22): no `class` field, because `WireError.class` is a closed set that `ReadWireError` enforces (F11a). The 429 carries `exhausted_until`, `reset_at` and `Retry-After`, which say the same thing. The owner's intent holds: one answer for both routes, and the wait reaches the CLI. Security path: independent review. |
| D4845 | #6263: the rebuild and the advisory reads | The rebuild stays last. Advisory reads stop at the first throttle with one line. A rebuild that meets a throttle ends with `the Bitbucket token is rate-limited until HH:MM; then fugaro update`. | As recommended. 2026-12-22, owner. |
| D4846 | #6310 O2: a two-pool launch | Refuse it, as D4762 says; the e2e test changes | As recommended. 2026-12-22, owner. **Amended after review** (round 2, 2026-12-22, owner's own answer, F49a): the service answers a grant whose credentials resolve to several personal pools with its own error type, naming the pools, and `fugaro run` refuses on that type only (FO2a, FO2b). |
| D4847 | #6267: the label | `SUMMARY` inside the opening rule, the same in `update` and `doctor`; doctor's separate `Summary` line goes; the rules stay outside the line budget | As recommended. 2026-12-22, owner. |

## Resolutions

One defensible answer each; stated, not asked.

- R1 (#6262). "Nothing to retire" goes to `stageDetail()`. A retirement that did something keeps its ledger line and count. A run that retires nothing prints no retirement line.
- R2 (#6262, "any other per-repository step"). A per-repository note whose cause is the same for every repository prints once, with the count and up to three names, and the full list goes to the log. This covers `noteRootRetireHold` when the policy cannot be read, `noteUnservedRepo` and the "was not enrolled here" notes. It is done in `warn`'s D4449 grouping, keyed on the text with the repository name taken out, not in each caller.
- R3 (#6197). `reposEnrolmentImage` compares against the default the node will have after this run publishes. When the run publishes the local catalog (every path but `--no-apply`), that is `planDefault`; otherwise it is `node.DefaultEntry()`. The four tests change to expect no key, and a new test checks that a first enrolment followed by a second `repos add` writes nothing.
- R4 (#6263). Lift is the advisory read, and it stops at the first throttle. The enrolled reads are not advisory (F17), so they go on and their throttled repositories share one line. T4 prints the throttle line itself, once for the whole update, with the count of repositories it left unread; it does not rely on R2's grouping.
- R5 (#6310 E2). `settings set` on a level effort refuses with `levelEffortCraft`'s own line (`fugaro models use crafts.<craft>.effort`), one hop.
- R6 (#6310 R3). The kept-draft clause goes into the working skill's stalled definition, paid for by moving a `--draft` sentence the skill already shares with `reference/launch.md`.
- R7 (#6310 O1). The owner's 2026-12-22 ruling is implemented in the job container: the stage's effort pin is written into managed settings in the two named cases too, and only the pin. Once the file exists, every later stage rewrites it, so no pin carries over. A local run with no gateway stays out, left to the local-runs plan.
- R8 (#6310 O3). The S2 pin-window line goes into `docs/releases/v0.47.0.md`, since v0.46.0 shipped on 2026-12-22; `docs/job-launch-grant/README.md` gets the status line of a shipped plan.
- R9 (#6310 M1). `redactArgv` treats each argv element as one token: userinfo from a `user:` up to the last `@` before a host is redacted even when it holds a space.

## Considered and declined

- An up-front gcloud check in every update (#6252 ask 2): refuses updates that need only ADC (D4841).
- A cross-update read cache keyed on each repository's head (#6263 ask 2, third part): it adds stored state and still costs a head call per repository (D4843).
- Moving the catalog rebuild earlier (#6263 ask 3): loses "every other step is done when it fails" (D4845).
- Per-step publishes with skip and retry (#6264): still several writes whenever the bytes change (D4842).
- Making every 400 grant refusal fatal in `fugaro run` (#6310 O2): it would also stop the orchestrator's launches, whose "no grant" refusal must stay a warning (F49a).
- Dropping `retire` from `screenKeeps` (#6262): it would hide real retirements (F25).

## Open tensions and items

- O2. Round 3 left these for the tasks, not the plan:
  - N1: whether the catalog and the mapping settle in one policy write (`project_enroll_converge.go`'s policy stage). If they do, `TestFailedCatalogPublishKeepsTheKey` is dropped as vacuous.
  - T1: `ReadExhaustedUntil` refuses a 429 with no `reset_at`, which the run route already sends when no hold is known. T1 says so in its pull request.
  - FO2a: whether `SECURITY.md` or `docs/credentials-service/runbook.md` lists the error types.

- O1. D4844 as amended (no `class` field on the 429, F11a): confirmed by the owner, 2026-12-22.

## UNVERIFIED

- U1. That gcloud's re-authentication reads from `/dev/tty` when stdin is `/dev/null`. G1's test settles it: a fake gcloud that opens `/dev/tty` must fail at once rather than block.
- U2. That the issue's 429 came from the `fugaro/config.yaml` write and not the project-config write. Either way, D4842 covers both. Check 1561 settles it.
- U3. Whether the gocloud GCS driver already retries an unconditional `Put` on 429 (its default policy retries idempotent calls only). S1's test fakes the 429 at the bucket seam, so the answer changes nothing in the plan.
- U4. Which call produced the issue's `/refs/branches` line: `branchHash` in `bitbucket/commits.go`, or the guard's path. T2's refusal reading covers both.
- U5. Which child waited in #6252. F5a makes `personGcloudIdentity` unlikely, and git or docker reaching gcloud through a credential helper is not covered by G1. Check 1560 names the waiting child if one remains, and that child gets its own task.
