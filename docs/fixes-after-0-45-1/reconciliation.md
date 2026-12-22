# Reconciliation: fixes after 0.45.1

Checked against `origin/main` at `34a084990c` (release: v0.45.1) on 2026-12-21. Where this document and `spec.md` disagree, this document wins.

## Scope

Eight independent bug reports, one module each; no module needs another's interface. #6116 and #6121 were named in the request and are already reconciled, planned and approved (`docs/catalog-build-converge-cycle/`, `docs/person-identity-header/`); they are not repeated here.

| Module | Issue | Responsibility |
| --- | --- | --- |
| `setup-resume` | #6108 | A rerun after a failed first apply resumes it |
| `budget-mode-drift` | #6110 | An empty local budget mode reads back as the `observe` it publishes |
| `not-managed-refusal` | #6112 | The "not managed" refusal is one short line with the fix |
| `iam-race` | #6114 | The root's profile-job service account waits for the API enablement |
| `intake-admin-list` | #6118 | Setup writes the intake's admin list; a missing list says so |
| `image-source` | #6119 | Setup records `image_source`, so the managed gate has an owner |
| `orchestrator-switch` | #6143 | One owner command writes `orchestrator_enabled` |
| `context-ref-bitbucket` | #6147 | `--context <repo>@<ref>` pins a private Bitbucket ref |

## Assumptions

- A1. "Setup" means `fugaro setup --create-project` on the owner's terminal; the agent-session paths keep their current refusals.
- A2. Every fix ships through `fugaro update` with no operator step (CLAUDE.md, "`fugaro update` is the whole upgrade").
- A3. The intake is a separately deployed binary (the released fugaro image, `fugaro intake serve`); a change to its wording reaches an installation at the next `fugaro update`.
- A4. "Absent" `orchestrator_enabled` means on (`(*projectpolicy.Policy).OrchestratorOn`), and stays so.

## Findings

### setup-resume (#6108)

- F1 (Exists). `(*initEngine).firstRun` (`internal/cli/setup.go`) is `e.old == nil || (e.lc != nil && e.lc.SetupPending != "")`: true with no config file as well as while `setup_pending` is set. Only `writeConfig` (`internal/cli/init.go`) clears it, after a successful apply.
- F2 (Exists). `installationExists` (`internal/cli/init_new_machine.go`) is `infra.CheckStateBucket` plus `infra.InstallationStateExists`: any object under the `installation/` state prefix answers yes, so a half-applied state does.
- F3 (Wrong, in the code). `newMachineConfig` refuses when the config file exists, while its own comment says the one setup run that reaches it is "the creator's own resume". It also applies nothing (`r.res.Applied = false`; `newMachineGuard` stops the later cloud stages). The issue is accurate.
- F4 (Gap). With billing already linked there is no pause, so no config exists when the first apply fails; the rerun takes the new-machine path, writes a config from a partial state's outputs and applies nothing. The issue does not cover this case (D4801).
- F5 (Exists). `projectStage.read` (`internal/cli/init_project.go`) sets `r.resumedCreation` from the `fugaro_created` label (`infra.CreatedLabelKey`) before the installation stage; a project that holds Fugaro's objects without the label is refused earlier (`freshOnly`). This is the signal the resume keys on.
- F6 (Exists). The managed marks are written only by `(*initEngine).markCreated` (`internal/cli/init.go`), at the end of the converge and only once `r.res.Outputs.RunsBucket` is set by `writeConfig`. A failed first apply leaves no marks (the issue's comment). Once the resume applies, the existing `markCreated` writes them, through `confirmResumedMark`: only at a real terminal without `--yes` (review round 3); elsewhere the resume applies and leaves the project unmarked with today's warning. No early mark is needed (D4800).
- F7 (Exists). The wizard re-asks by design: `wizardStage.askRigor`/`askBudget` (`internal/cli/setup.go`) skip only on `--rigor`/`--budget`. `projectStage.pauseBecause` carries only the bake answer (`carryBakeAnswer`); `carryRigorAnswer` (writes `RigorPending`) runs only in `writeConfig`; no local-config member holds the budget answer (D4802).
- F8 (Exists). `defaultMembers` (`internal/cli/init_members.go`) defaults `--operator`/`--admin` to the caller only on a first run and only when the run names none; the resume stays a first run.
- F32 (Gap, review round 1). The members a first run applied reach the file only in `writeConfig`; a pending config written before the apply holds none, so a resume without the same flags would apply the caller alone and drop the first run's `--operator`/`--admin`. The same holds for a complete installation whose `writeConfig` failed. S1 therefore carries the run's member lists into the pending write, and refuses the resume when the project already carries the managed marker (the installation was finished).
- F33 (Gap, review round 1). With `--firebase-project` the installation stage is skipped and the Firebase stage does the first apply; its first-run branch (`newInstallationStage`'s Firebase twin in `init_stages.go`) also asks `installationExists` and then skips `defaultMembers`. The resume rule covers both sites.

### budget-mode-drift (#6110)

- F9 (Wrong, in the code; the issue cites the wrong file). `policyConfigDrift` lives in `internal/cli/init_policy_publish.go` (`init_policy_migrate.go` only calls it). Publish writes `publishedMode(lc.BudgetMode())` (`internal/cli/project_cmd.go`), and `(*localcfg.Config).BudgetMode` maps `""` to `observe`; the read-back compares `publishedMode(lc.Budget.Mode)`, the raw field. The two sides normalise differently.
- F10 (Exists). `""` is an intended local state (`localcfg.Budget.Mode`: `"" is observe`); setup writes it (`init_firebase.go`, `init_new_machine.go`). The fix is the read-back, not setup's write (R1).

### not-managed-refusal (#6112)

- F11 (Exists). The refusal is `managedRequired` (`internal/cli/managed_require.go`); the reason comes from `readFact` (`internal/infra/managed/read.go`). The refusal is a line of `internal/cli/testdata/laconic_allowlist.txt`; `laconicAllowlistMax` (`laconic_census_test.go`) must come down with it.
- F12a (Rule, review round 1). `managedFlagCommand` prints the command with nothing after it (D2213: the project it flags is the installation's own), and `checkFenceRefusal` pins that. The short refusal therefore names no project after the command, and the short reason is capped at 45 characters so the line stays under 140 with a 30-character project ID.
- F12 (Gap). The reason has many cases (no label, a label of another value, the bucket missing or another project's, no `fugaro=managed` bucket label, no marker, a marker naming another project, refused version and budget shapes). A failed read never reaches the refusal (`managedWriteAllowed` fails open with a warning). The short form must still tell the cases apart (D4805).
- F13 (Rule). `TestTheNoLabelReasonNamesNoCommand` (`internal/infra/managed/read_test.go`, decisions §5 of `docs/managed-projects/task-3.0-decisions.md`, marked vetoable) keeps the *reason* free of a command. The short refusal names the command and the reason does not, so the rule holds.
- F14 (Exists). Tests pin "run by its owner at their own terminal": `managed_require_test.go` (`checkFenceRefusal`), `image_build_managed_test.go`, `update_budget_mode_test.go`, `update_selfflag_test.go`. The plugin describes the refusal in prose only (`plugin/skills/update/SKILL.md`, `reference/states.md`, `plugin/skills/setup/reference/managed.md`): "the project, which of the two marks is missing, and the one command" still holds.
- F15 (Exists). `fugaro managed status --json` carries the long reason (`managed_status.go`, `reason`); it stays.

### iam-race (#6114)

- F16 (Exists). In `deploy/terraform/gcp/roots/installation/main.tf`, `google_service_account.profile_job` is the one resource outside the module with no `depends_on`; `module "profile_job"` and `google_cloud_run_v2_service_iam_member.profile_job_invoker` depend on `module.installation`. Inside the module every resource orders itself on `google_project_service.this` (`modules/installation/apis.tf`).
- F17 (Exists). No module output exposes the enablement and no `time_sleep` exists anywhere under `deploy/terraform`. `internal/infra/installation_test.go` already reads the root's `main.tf` text, so a text pin there is the test (R3).

### intake-admin-list (#6118)

- F18 (Exists). `adminOnly` → `isAdmin` (`internal/intake/handlers.go`) reads `BucketAdminList.Admins` (`internal/intake/gcp.go`), which wraps any read error; a missing object is `blobx.ErrNotExist` (a 403 folds into it too). `(*call).fail` (`internal/intake/server.go`) maps it to the catch-all `state_unavailable`.
- F19 (Exists; corrected in review round 1). `(*initEngine).writeAdminList` (`internal/cli/update.go`) returns at once unless the door is `update`, and its comment says a project setup just created "has no admins to derive from". That is true today: `syncAccess` (`internal/cli/update_access.go`) returns before any seed when `lc.Budget.RTDBURL` is empty, which it is on a creating first run (the Firebase stage creates the database later in the run), and `migrateAccess` says "the node is written by the next converge". Dropping the door check alone would publish an empty list and turn `state_unavailable` into `not_admin`. The fix seeds the roster from the run's own lists once the Firebase stage has made the database, then derives the list (R4). `TestSetupWritesNoAdminList` (`update_adminlist_test.go`, a setup over an existing installation) keeps holding: only a creating first run writes.
- F20 (Exists). The CLI already maps `state_unavailable` to a remote error carrying the intake's message (`internal/cli/secrets_intake.go`). Changing the message, not the code, needs no wire change and reads on every CLI (R4).

### image-source (#6119)

- F21 (Exists). `baseOwner` (`internal/cli/init_images.go`) is the owner half of `lc.ImageSource`, empty when none is recorded, by design (design §3.6). `Cover.pinOK` (`internal/infra/tf/cover.go`) refuses an empty owner, and the refusal prints the expected path with it (`fugaro-ghcr//fugaro-<kind>`).
- F22 (Gap). `ImageSource` is written in one place, `imagesStage.record`, after an early return when the run pins no base kind; `pinBaseFirst` pins the base before the loop and "writes nothing". The copy source falls back to `mirror.DefaultSources` (`imagesStage.allow`), so a setup can copy from the default owner and record none. Which path the reporter's run took is U1; the fix covers both (D4803).
- F34 (Gap, review round 1). The stage order is installation, firebase, images (`initStages`), and the cover refusal fires in the installation stage, so a write in `imagesStage.record` alone never runs on an installation already broken this way: `fugaro update` would stop before it. The owner is set in memory before the gate instead (`pinBaseFirst`, `internal/cli/init_images.go`, which the installation stage calls before its apply) and persisted by `record`; on `update`, which refuses `--image-source`, `allow()[0]` is `mirror.DefaultSources[0]`, the source such an installation was copied from. No new owner source is added (D4803, amended). Review round 2: `pinBaseFirst` returns before any fill in exactly the broken state (an agent session, or a recorded base pin `pinsBase` cannot read with an empty owner) and works on a copy of the config, so the fill sits in the engine's per-stage `setup` (`init_stages.go`) on `e.lc`, ahead of every guard, where `e.cover()` reads it.
- F23 (Exists). `sharedcfg.go` already falls back to `mirror.DefaultSources[0]` for its own owner; the gate deliberately does not (D4803 keeps it so).

### orchestrator-switch (#6143)

- F24 (Exists). `Policy.OrchestratorEnabled *bool` (`internal/projectpolicy/policy.go`), a top-level key so older readers ignore it; absent is on. Readers: the daemon (`internal/cli/orchestrator_run.go`), `internal/orchestrator/caps.go`, the credentials service's pause (`internal/credsvc/pause.go`).
- F25 (Exists). `project policy publish` copies it forward (`internal/cli/project_cmd.go`); `fugaro settings orchestrator_enabled` reads it (`settings_cloud.go`); no command writes it. The settings registry row has `Layers: [policy]` and no local key.
- F26 (Exists). `settings set`'s refusal names a writer when a `settings.RegisterWriter` row exists (`settingsRefusalNamesTheWriter`, `internal/cli/settings_set.go`); naming the new command is one row.
- F27 (Gap). `fugaro orchestrator` is already a top-level command family; the new subcommand sits under `fugaro project` (D4806), where the switch's other owner writes live.
- F35 (Gap, review round 1). `runProjectPolicyPublish` (`internal/cli/project_cmd.go`) rebuilds the whole node from the local config, so the new command reads the live node, changes the one key and writes it conditionally on the read. On a managed project the deterministic gate (`internal/cli/project_policy_managed.go`) refuses an agent's change to any member no rule judges; `orchestrator_enabled` is one, so D4806 (a session may turn it on or off) needs a rule there that admits both values.
- F36 (Exists). `internal/cli/testdata/writer_gaps.golden` lists `orchestrator_enabled open:no-writer`, checked by `writer_conformance_test.go`; the new writer row changes that line. The new command needs its `website/content/cli-reference.md` entry (`docs_website_cliref_test`).

### context-ref-bitbucket (#6147)

- F28 (Exists). `resolveContextRef` (`internal/cli/context_ref.go`) runs an anonymous `git ls-remote` on `repourl.CloneURL`; on Bitbucket the failure becomes "a private Bitbucket repository takes no @ref".
- F29 (Wrong, in the spec). The person proxy does not admit `refs/branches/<ref>` or `refs/tags/<ref>`; the classifier (`internal/gitproxy/rules.go`) admits `refs/branches?q=` (`CallBranchList`) and `refs` (`CallRefList`), both person-only. `/refs?q=name="X"` answers branch and tag in one call, so ambiguity (a branch and a tag of one name) is still detected (D4807).
- F30 (Exists). The client is `bitbucket.PersonProxy` (`internal/gitprov/bitbucket/personproxy.go`); `(*Provider).branchHash` resolves branches only; no method lists refs. `openBitbucketRead` (`internal/cli/catalog_provider.go`) is the seam that opens it.
- F31 (Exists). D4251 (`docs/cross-repo-context/reconciliation.md`) pins at launch to a 40-hex SHA and said "no provider method is added"; this amends that for Bitbucket only. GitHub keeps `ls-remote`, which works on a private repository only through the user's own credential helper (that plan's U2).

## Decisions

| # | Question | Recommendation | Answer (2026-12-21) |
| --- | --- | --- | --- |
| D4800 | #6108: a rerun with `setup_pending`, installation state and this project's `fugaro_created` label | Resume as a first run: plan and apply the installation with the same default members; `markCreated` marks the project at the end as today; `newMachineConfig` stays for a true new machine | Recommendation. The fix the issue asks for, and the marks follow with no second write |
| D4801 | #6108: the no-pause case (F4) | A creating first run writes its config with `setup_pending: installation` and the carried answers just before the first apply | Recommendation. One rule covers both cases |
| D4802 | #6108: what the pause carries | Rigor (existing `rigor_pending`) and budget (a new `budget_pending` local member, read by `askBudget`, cleared by `writeConfig` beside `setup_pending`; corrected in review round 3, `markCreated` writes no local config) | Recommendation. No question is asked twice |
| D4803 | #6119: which fix | Setup records `image_source` (the source it copied from) whenever the config has none, even with no base pin changed; a gate refusal with no `image_source` says so in one line. `baseOwner` stays fail-closed | Recommendation. Keeps the trust rule of design §3.6. **Amended after review (round 1, F34):** the owner is filled before the gate, in the installation stage, on setup and update alike, so an installation already broken this way converges with `fugaro update`; `record` persists it. Confirm (O1) |
| D4805 | #6112: how short | The managed read gains a short reason per case; refusal is `<project> is not managed (<short>): run fugaro managed flag <project> at your own terminal`; the long reason stays in `managed status --json` and the log | Recommendation. **Amended after review (round 1, F12a):** no project after the command (D2213): `<project> is not managed (<short>): run fugaro managed flag at your own terminal` |
| D4806 | #6143: the writer | `fugaro project orchestrator off|on --project P` writes the published node through the publish path; `off` (tightening) works anywhere; `on` (widening, clears the field) is refused in a coding agent's session; a `RegisterWriter` row makes `settings set` name it | Recommendation, then **changed by the owner (2026-12-21, open item O2): a session may turn it on or off.** Both values are admitted in an agent's session and by the managed gate; the command, its guards and the one-key write are unchanged |
| D4807 | #6147: the route | Resolve through the person proxy with `/refs?q=name="X"` (`CallRefList`, already admitted); no proxy rule change; GitHub unchanged | Recommendation. No allow-list is widened |
| D4808 | Release | Join the confirmed 0.46.0 list; not in a gate | Recommendation |
| D4809 | Owner-run checks | Check 1540 (fresh `--create-project` bring-up, including a forced failed first apply, then `secrets set` and `update`) and Check 1541 (`--context <repo>@<ref>` on a private Bitbucket repository) | Recommendation |

## Resolutions (one defensible answer)

- R1 (#6110). The read-back compares `publishedMode(lc.BudgetMode())`, the value publish writes. Setup keeps writing `""`.
- R2 (#6108). The resume routes on `firstRun() && lc.SetupPending != "" && resumedCreation != ""`; with no config file the path is unchanged (a second person's machine), since D4801 makes the creator always hold one.
- R3 (#6114). `google_service_account.profile_job` gains `depends_on = [module.installation]`, as its two siblings have; a text pin in `internal/infra/installation_test.go` fails any resource outside the module in that root that lacks it. No `time_sleep` and no new module output.
- R4 (#6118, corrected in review rounds 1 and 3). On setup's creating first run (or the resume of one, with `firstRun()` true: `resumedCreation` alone is set by any `--create-project` rerun over a labelled project), once the Firebase stage has made the database, the roster is seeded from the run's own member lists (`seedNode`/`landSeed`, as a migration would) and `writeAdminList` then runs as on update's (its other guards unchanged), so a new project's first `secrets set` works. A setup over an existing installation still writes no list. The intake answers a missing list with the same `state_unavailable` code and a message naming it: `the intake's admin list (admin/intake-admins.json) is missing or unreadable: run fugaro update`. No wire change (F20).
- R5 (#6143). `on` clears the field rather than writing `true` (absent is on, A4), so an older reader sees what it always did.

## Open tensions

None.

## Open items

- O1. Settled 2026-12-21: the owner confirmed D4803 as amended after review (the empty `image_source` is filled before the gate on `update` too, from `mirror.DefaultSources[0]`).
- O2. Review round 1 notes that D4806 lets a coding agent's session turn a project's orchestrator off (a tightening, but it stops the owner's daemon). Review round 2 adds that the field's own doc (`projectpolicy.Policy.OrchestratorEnabled`, `credsvc/pause.go`) calls it "the half a person writes", which argues against a session writing it. Settled 2026-12-21: the owner ruled that a session may turn it on or off (D4806 changed); the gate rule of plan task O2 admits both.

## UNVERIFIED

- U1. Which path left the reporter's config with no `image_source`: `record`'s early return, or the images stage skipped. The D4803 fix covers both; Check 1540 settles it on a real project (owner).
- U2. Whether Bitbucket's `/refs?q=name="X"` answers an annotated tag with the commit or the tag object's hash. C1's test fixture states the shape it assumes; Check 1541 settles it (owner).
- U4. Whether an interrupted first apply leaves the GCS state lock held, so the resume first meets a lock. Check 1540 step 2 settles it (owner).
- U3. That seeding the roster after the Firebase stage, in the same run, is admitted by the database rules the Firebase stage just deployed. A1's test pins the order hermetically; Check 1540 confirms it live.
