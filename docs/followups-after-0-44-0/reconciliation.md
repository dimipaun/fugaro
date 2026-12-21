# Reconciliation: follow-ups after 0.44.0

Checked against `main` at 4d6f61eaf8 on 2026-12-20. Where this document and [spec.md](spec.md) disagree, this document wins.

## Modules

Six modules, one per issue. Each one ships alone. The owner approved this map on 2026-12-20.

| Module | Issue | Responsibility | Depends on |
| --- | --- | --- | --- |
| `wi-keys` | #5901 | `update` and `repos add` write no `workflow_images` key the launch would resolve anyway | none |
| `create-project` | #5915 | `setup --create-project` reaches billing with no manual `gcloud services enable` | none |
| `entry-keys` | #5917 | a repository entry states only `provider` and `base_branch` values that differ from the project's | none |
| `project-default` | #5919 | `fugaro project use` sets a saved default project | none |
| `credsvc-workflow` | #5958 | the credentials service admits the job the launcher resolved for the run's workflow | none (see F23) |
| `judge-nits` | #5985 | the merge-judge follow-ups that grade-engines does not already cover | none |

## Assumptions

- A1. "The catalog's marked default" is `projectpolicy.(*Policy).DefaultEntry`: the entry marked `default`, else `base`.
- A2. "Its repository no longer declares" (#5901) means the workflow is missing from the `fugaro.yaml` that `update` read from the repository's default branch. A repository `update` could not read keeps all its keys.
- A3. "The project's provider" (#5917) is the layer's `defaults.git.provider`, read from the local layer file beside the project config (D4643, amended after review).
- A4. "Agent session" (#5919) means `agentenv.Session(getenv, true) != ""`: an agent-set marker. `agentenv.Present` would also count `IDEMarker`, which the owner's own IDE terminal sets (amended after review).
- A5. #5958's "the launcher's own resolver" means the published policy's half of `resolveProfileJob`. The credentials service never reads a checkout or a local config.

## Findings

### wi-keys (#5901)

- **F1 (Exists, confirmed).** The rule the issue quotes is still in `jobModelPlans` (`internal/cli/update_job_model_migrate.go`), inside the `!jobModelWorkflow(w)` branch. Its comment, and the doc comment on `dropRedundantMappings`, keep every key that does not name `base` "until ProfileJobEntries carries the catalog's marked default and repo_images (T5, D4195)". T5 has shipped: `(*Policy).ProfileJobEntries` (`internal/projectpolicy/workflowimages.go`) starts from `DefaultEntry()`, and `TestProfileJobEntriesIsTheDefaultNotBase` pins that. The rule can now compare against the marked default.
- **F2 (Gap).** A key that names the marked default is redundant only for an unpinned workflow whose repository has no other `repo_images` entry. `update` already rewrites an unpinned workflow's key to the entry it resolves to (`migrateJobModelImages`), so after `update` a key naming the default always matches the launch. Two kinds of key must stay: a `dockerfile:` or `image:` workflow's key (without it the launch refuses, `ownImageWorkflowRefusal`), and a pinned workflow's key (`jobModelPinsEntry`). The drop therefore stays inside the `!jobModelWorkflow` branch and keeps a pin.
- **F3 (Gap).** `jobModelPlans` compares against `jobModelDefaultEntry`, which goes through `catalog.JobImage`. The service's fallback (and W1's `JobEntryFor`) is `Policy.DefaultEntry`. If the two ever differ (U1), dropping a key would make W3 refuse the launch, `update` would drop the key again, and the two would loop. So a key is dropped only when its entry equals **both** values.
- **F4 (Exists).** `update` already reads each enrolled repository's workflows: `jobModelViews` → `enrolledRepos` reads `fugaro.yaml` at the default branch. `jobModelOrder` leaves out a repository it could not read, and `TestUpdateKeepsAPublishedWorkflowImageForAnUnreadRepository` pins that its keys survive. A stale key is one under a repository that was read whose workflow is not in that view's `Cfg.Workflows`.
- **F5 (Gap, risk).** `doctor_brokering.go` builds the jobs it checks from `lc.WorkflowImages` alone ("A workflow the mapping does not name has no profile job at all"). Once keys are dropped, that check looks at nothing and reports a false OK. The same is already true for dropped `base` keys. The doctor must read `ProfileJobEntries`, in the same task as the drop.
- **F6 (Exists).** `repos add` writes keys in `reposEnrolmentImage` (`internal/cli/project_enroll_converge.go`). It skips only `config.DefaultCatalogEntry` and shares no code with `jobModelPlans`. Its `plan.imageEntries` also feeds `unbuiltCatalogEntry`, so the entry is still recorded when the key is not written.
- **F7 (Rule).** D4271 (`docs/project-repos-add-shared-jobs/reconciliation.md`, "one key per workflow") is narrowed: `repos add` writes a key only when it is not redundant under F2. The help in `internal/cli/project_enroll.go`, `website/content/cli-reference.md` and `plugin/skills/working/reference/repos.md` say "one per workflow" and change with it.
- **F8.** Five tests pin the current behaviour and change with the tasks: `TestUpdateKeepsMarkedDefaultMapping` and `TestUpdateKeepsTheResolvedEntrysJobDeclared` (`update_base_mapping_test.go`), `TestCloneWorkflowMapsToTheDefaultEntry` (`update_job_model_migrate_test.go`), `TestReposAddWritesWorkflowImagesNotRepoImages` (`project_enroll_converge_test.go`) and `TestReposAddDoorMapsWorkflowImagesLikeUpdate` (`project_enroll_apply_parity_test.go`).

### create-project (#5915)

- **F9 (Wrong, minor).** The enable in failure 3 does not go through `internal/infra/discover.go`. It goes through `projectStage.billToProject` (`internal/cli/init_project.go`), which builds `infra.NewProjectClients` with `QuotaProject` set to the new project and then calls `infra.EnableForProject`. The effect is the one the issue describes.
- **F10 (Exists).** The order in `projectStage.Apply` is: `infra.ReadProject` (CRM `Get`, Firebase `Get`, `GetBillingInfo`, all on clients with no quota override, so the ADC quota project pays); `infra.CreateProject`; `infra.WaitReadable`; `billToProject`; Firebase; billing. Before the create, the ADC quota project therefore needs Cloud Resource Manager, Firebase and Cloud Billing on, and Service Usage too once the first enables bill to it (D4645). Check 27's prerequisite names only Cloud Billing.
- **F11 (Gap).** `infra.ProjectBillingAPIs` is `cloudresourcemanager`, `firebase`, `cloudbilling`. Service Usage is not on the list, and every enable bills to the new project, which cannot pay until Service Usage is on there.
- **F12 (Gap).** `EnableService` retries only a 400 "being deactivated" (`enableDeactivatingRetries`). Nothing retries `USER_PROJECT_DENIED`. `resourceManager` (`internal/cli/init.go`) retries `SERVICE_DISABLED` on `resourceManagerRetries` (5s, 10s, 15s, then 30s five times), and that is the schedule to reuse. There is no shared retry helper.
- **F13 (Exists).** Leaving `option.WithQuotaProject` out does not mean "no quota project": `google.golang.org/api` falls back to `GOOGLE_CLOUD_QUOTA_PROJECT`, then the ADC `quota_project_id`. Clients built with `newClients(ctx, "")` therefore bill to the ADC quota project, and that is the path D4645 uses.
- **F14.** All tests run on `gcpfake` with no authentication, so no quota header is ever sent. `TestCreatedProjectIsEnabledForItsOwnBilling` asserts that every enable path is under `/projects/<new>/`. That stays true: the target does not move, only who pays.

### entry-keys (#5917)

- **F15 (Gap).** `reposEnrolmentEntry` writes `row.BaseBranch`, the branch fully resolved by `config.EffectiveBaseBranch` (`fugaro.yaml`, then the entry, then the project, then `main`), so even the built-in `main` lands in every entry. Other writers: `project_enroll_bulk.go` assigns the entry directly, and `update`'s `writeRepoConfig` → `repoEntryFrom` (`internal/cli/init.go`) writes both keys unconditionally.
- **F16 (Exists).** Leaving `base_branch` out is safe. With the key absent, `launchBaseBranch`, `originCheckBase` and `reposViewRowWith` fall through to the project value. `localcfg.Shared` already strips a per-entry `base_branch` (`withoutRepoLocalKeys`).
- **F17 (Wrong).** The issue says an empty `provider` already falls back to the project. It does not. Nothing reads `defaults.git.provider` as a fallback, and `config_publish.go` refuses that guess on purpose ("guessing wrong would write a copy under the wrong slug"). About forty files in `internal/cli` and `internal/infra` read `Repo.Provider` directly, among them `cloudEnv.repoSlug`, `(*cloudEnv).repoProvider` (`project_job.go`), `repoProviderOf` (`update_repos.go`), `PolicyRepos`, `reposViewLocalOf`, `projectGitHubAppID`, `catalogcheck.go`, `firebase.go`, `creds.go`, `doctor*.go` and `budget.go`. Moving every reader onto a fallback cannot be done safely. The fallback is filled once instead, when `localcfg` loads the config, and every reader sees a filled entry (D4643, amended).
- **F18 (Gap, amended after review).** `allow_repos` lives only in the published policy node (`projectpolicy.Policy.AllowRepos`). An offline load cannot read it, so "the project's only forge" cannot be a load-time fallback. The layer's `defaults.git.provider` is in the local layer file beside the config (`localcfg.LayerFile`), so it can.
- **F19 (Rule).** `localcfg.Repo.Provider`'s doc ("Empty means the checkout's fugaro.yaml git.provider decides") changes with D4643. Every entry `repos add` and `update` wrote before this states `provider`, so no existing empty entry changes meaning. If an entry filled from the layer disagrees with a checkout's `git.provider`, `repoSlug` refuses it, as it does today for two disagreeing values.
- **F19a (Gap).** Many writers call `(*Config).Marshal` (`init.go`, `init_stages.go`, `projectcfg_publish.go`, `sharedcfg.go`, `restore.go` and others). Leaving the keys out in `Marshal`, for a config that `Load` filled, covers every writer in one place. A config built in memory and never loaded has nothing to compare against, so it is written in full.
- **F20.** One-project-file N1 to N3 are not approved or merged. N1 renames the layer file (`<project>.layer.yaml` to `<project>.repos.yaml`), and E1 reads it through `localcfg.LayerFile`, so the rename reaches E1 with no edit. C2 also edits `internal/cli/init.go`, which N1 lists; the two plans share no level, because N1 is not launched.

### project-default (#5919)

- **F21 (Rule).** D16 and D17 in `docs/m9-budget-and-dashboard/spec.md` say: "No `fugaro use` … Remembered state that silently points later commands at a project is the failure we're preventing." D4640 overturns D16 for the owner's own terminal and keeps it for agent sessions.
- **F22 (Wrong).** The order in `localcfg.(*selector).run` is: `--config`, `--project`, the checkout's `project:`, `$FUGARO_PROJECT`, `$FUGARO_CONFIG`, then the only config. With several configs, the checkout's origin listed by one project (`byOrigin`) decides before the refusal. The issue leaves out `$FUGARO_CONFIG` and `byOrigin`. The saved default is read only in the several-configs branch, after `byOrigin` and in place of the refusal, so nothing that selects a project today changes (amended after review: an earlier draft put it before `byOrigin`).
- **F22a (Gap).** There is no user-level settings file. The only user-level files are `state/checkouts.json` and `state/update.json` under `localcfg`'s config directory. `config.yaml` is the old config, which is refused with a pointer, and `Projects()` lists `projects/*.yaml`. The default is therefore saved in its own state file, `state/default-project.json` (`localcfg.DefaultProjectPath`, new).
- **F22b (Gap).** `printProjectHeader` (`internal/cli/project.go`) prints `project: <name> (GCP <id>)` without its source, and only through `selectProject`. The settings commands print no header. "The default stays visible on each call" is therefore partly true; `project use` with no name and `doctor` are where the source is shown.
- **F22c.** These artefacts change: the tail of the refusal in the selector's `default:` branch (its prefix, which `plugin/skills/setup/SKILL.md` quotes under "Which project.", stays, so the skill does not change); the `--project` help in `internal/cli/cloud.go`; `website/content/cli-reference.md` (`go run ./ee/clidoc`, `TestCliReferenceNamesEveryCommandAndFlag`); and `plugin/skillcli_test.go` for the plugin text. `selectSettingsProject` (`internal/cli/settings_set.go`) runs `Select` again and gets the new step for free.

### credsvc-workflow (#5958)

- **F23 (Exists).** The service already has what it needs. The published policy carries `WorkflowImages`, keyed by `projectpolicy.WorkflowImageKey(provider, repo, workflow)`, and the ask carries the workflow (`identitywire.TicketRequest.Workflow`, and `RunScope.Workflow` on run-scoped calls). `TicketRequest.ProfileJob`'s own doc already says the job "is checked against the (profile, entry) the published policy maps this repository and workflow to". The code does not do that yet: `repoEntriesFor` (`internal/credsvc/identity_scope.go`) returns the `repo_images` entry or `DefaultEntry()`, and its comment ("left to RS7 and IM7 … claims the ticket does not carry yet") is stale. Two callers reach it through `profileJobMapped`: the ticket (`identity_ticket.go`) and the run-scoped calls after `AdmitRepo` (`github.go`). Coupling with `wi-keys`: a key `update` dropped must fall through to today's rule, never count as a refusal. The workflow, like `profile_job`, is the launcher's word (D3612, `SECURITY.md` "The launcher chooses the job"): the exact rule stops an honest launcher's mistake, not a launcher that names another workflow. One account serves every job, so this is the boundary D3612 already accepts.
- **F23a (Rule).** `SECURITY.md` (and `website/content/security.md`) says the service refuses "a job that is not a (profile, entry) the policy gives that repository". It becomes "that repository and workflow" when W2 ships.
- **F24 (Gap).** The launcher reads the local `repo_images` and catalog first (`localcfg.RepoImagesEffective`, `ImageCatalogEffective`), and a workflow's `image_name:` or `needs:` beats the map (`catalog.JobImage`). Either can name an entry the published node does not map, which happens after `image map set` or a new pin and before `update`. Per D4644 the launcher refuses that launch itself, with a `fugaro update` fix line, instead of the service widening.
- **F25 (Gap).** One rule, in one place: `(*projectpolicy.Policy).JobEntryFor(provider, repo, workflow string) string` (new). It returns `WorkflowImages[key]` when the key is present, else the `repo_images` member, else `DefaultEntry()`. The service and the launcher both call it, so they cannot drift.
- **F26 (Gap).** The ticket's refusal is `requestRefused` plus "the account and profile job the ask names are not ones this repository's runs are launched on", about 150 characters with no fix line. The run-scope refusal in `github.go` has none either. Both get the text in D4647. Changing `profileJobsFor`'s signature also reaches `internal/credsvc/export_test.go`, `deployed_jobs_test.go` and `server_test.go`.
- **F27 (Exists).** The stale text is in `TestTicketRefusalPrintsTheServiceReason` (`internal/cli/launch_identity_test.go`).
- **F28 (Gap).** `rs1PolicyNode` (`internal/credsvc/identity_ticket_test.go`) already defines a profile `elsewhere` that does not admit `testRepo`, but no subtest asks for `elsewhere`'s job. No test covers `workflow_images` at all.
- **F29 (Rule).** `.claude/rules/credentials-service.md` applies: an independent review before merging, one audit line per refusal, a refusal that names the field and never its content, and fail-closed.

### judge-nits (#5985)

- **F30 (Exists elsewhere).** Item 1 (`EscalationMergeJudge` has no reader) is grade-engines task L1, which deletes it and keeps the key as a retired field, plus X1b, which deletes the settings rows. Item 4 (the launch judges the coder craft under a grade) is made moot by grade-engines R1 and U1. Neither has landed. D4646 leaves both to grade-engines.
- **F31 (Exists, confirmed).** Comments still name `mergeJudgeSince`, which no longer exists: in `internal/config/config.go` (above `RepoVisionSet` and `Agent.Crafts`), in `internal/config/layer.go` (`SetsMergeJudgeCraft`) and in `internal/config/resolve.go` (`mergeJudgeCraftKey`). Also in `internal/cli/recipes_skew_test.go`, in comment blocks that name `TestMergeJudgeSinceHasAReleaseBullet`, `TestMergeJudgeCraftSinceRefusesAnOlderImage` and `TestMergeJudgeCraftSinceAllowsTheReleaseItself`. No function has those names; the blocks describe tests that are gone (corrected after review).
- **F32 (Wrong, partly).** `config.PinWarnings` (`internal/config/pins.go`) already covers level models (`levelPins`, `TestPinWarningsCoverALevelModel`). Only the diagnose and judge models are missed. `catalogStale` (`internal/runner/spend.go`, called from the bootstrap in `gateway.go`) gets only `Agent.PinnedModels()`, so levels, diagnose and judge get no stale-catalog warning at bootstrap. `modelAgents` already gathers `levelAgents`, `diagnoseAgents` and `judgeAgents`.
- **F33 (Exists, confirmed).** `(*run).registryEntry` (`internal/runner/budget_session.go`) sets `Coder` from `Agent.ModelFor(config.RoleCoder)` even on a judge run (`recipe.UsesMergeJudge(r.rcp)`, where the model is `r.judgeModel`).

## Decisions

| # | Question | Recommendation | Answer (2026-12-20) |
| --- | --- | --- | --- |
| D4640 | #5919 against D16: is a saved default project allowed? | Keep D16 and show the source of `FUGARO_PROJECT` | **Overturn D16.** `fugaro project use` saves a default. In an agent session (A4) the default is never read: with nothing else selecting a project, the command refuses and names `--project <name>` or `FUGARO_PROJECT=<name>` (the form the setup skill gives an agent for commands with no `--project`). *Not the recommendation.* |
| D4641 | Can an agent session run `project use NAME`? | Refuse it | **Refuse.** A marked agent session is refused in one line and writes nothing. `project use` with no name still reads. |
| D4642 | #5917: leave out `base_branch` when it equals the project's? | Yes | **Yes.** It is left out when it equals the project config's own `base_branch`. *Amended after review:* the earlier "or `main` when the project names none" is dropped, because the project's branch can also come from the published node, which `Marshal` cannot see; leaving out `main` there could move an entry to another branch. |
| D4643 | #5917: leave out `provider` too? | No, `base_branch` only | **Yes, and the readers learn a fallback.** *Not the recommendation.* First answer: the entry, then the layer's `defaults.git.provider`, then the project's only forge. **Amended after review, and confirmed by the owner on 2026-12-20:** the layer default only. `localcfg` fills an empty `provider` from the local layer file when it loads, and `Marshal` leaves out a `provider` equal to it (F17, F18, F19a). A single-forge project that never set the default keeps `provider` on every entry. The no-guess comment in `config_publish.go` goes. |
| D4644 | #5958: which rule should the service use? | Exact per workflow | **Exact per workflow:** `JobEntryFor` (F25), shared by the service and the launcher. The launcher refuses a job the published node cannot back, with a `fugaro update` fix line. |
| D4645 | #5915: who pays for the first enables? | The ADC quota project, plus a preflight | **ADC quota project plus preflight.** Before anything is created, a preflight reads which of the APIs F10 names are off on the ADC quota project. If any is off it prints one `gcloud services enable … --project <quota>` line and stops. With no quota project at all, it names `gcloud auth application-default set-quota-project`. The quota project is read as the library reads it: `GOOGLE_CLOUD_QUOTA_PROJECT`, then the ADC file's `quota_project_id` (`adcInfo`, `adcQuotaProject`). The preflight's own read bills the quota project, so a `SERVICE_DISABLED` for Service Usage there counts as "off". `serviceusage` is enabled first, then `ProjectBillingAPIs`, all billed to the quota project, then the clients switch to the new project. `USER_PROJECT_DENIED` on a project this run created is retried on `resourceManagerRetries`. |
| D4646 | #5985: what does this plan take? | Items 2, 3 and 5 | **Items 2, 3 and 5.** Items 1 and 4 stay with grade-engines L1, X1b, R1 and U1. |
| D4647 | #5958: the refusal text | (resolution) | Ticket: `requestRefused` + "this repository's runs are not launched on that profile job: run fugaro update", under 140 characters in all. Run scope: "the run's profile job is not one its repository maps to: run fugaro update". |

The owner also answered on 2026-12-20: the module map was approved, and this plan is one pull request. These answers settle the reconciliation; they approve no task.

## Considered and declined

- #5985 items 1 and 4: grade-engines (D4646).
- #5958 option "any entry reachable for the repository": it lets one workflow borrow another workflow's job. Option "the service reads `fugaro.yaml`": the default branch can disagree with the launch ref, and repository writers could pick any catalog entry.
- #5915 option "no user project on the first enable": unverified platform behaviour, and it needs a custom transport.
- #5919: a `project:` header that names its source. The owner chose `use` and `doctor` as the places that show it.
- #5919: an exported `FUGARO_PROJECT` is still read in an agent session. It is explicit state the owner set, and D4640 aims at the saved default.
- #5919 residual: an agent can unset its markers or write `state/default-project.json` itself. That is the same limit as every other marker fence; D4640 and D4641 prevent an accident, not a hostile agent.
- #5917: "the project's only forge" as a fallback (F18), and teaching each of the forty readers a fallback (F17).

## Open tensions and open items

- D4642 is amended after review (the `main` clause is dropped). It has not been confirmed yet.

## UNVERIFIED

- U1. Whether `jobImageDefaultEntry` (through `catalog.JobImage`) and `Policy.DefaultEntry` can differ: a docker-tagged default on a backend with no Docker daemon. K1 drops a key only when both agree (F3), so the answer changes nothing.
- U2. Whether `serviceusage.services.enable` on a brand-new project, billed to the ADC quota project, succeeds before the owner binding propagates, and how long the propagation takes. Check 1470, owner-run, settles it.
- U3. Whether `internal/credsvc` can import what `JobEntryFor` needs without a cycle. `JobEntryFor` lives in `internal/projectpolicy`, which credsvc already imports, so this is expected; W1's build settles it.
- U4. Whether the console reads `provider` from the project config file directly rather than through the CLI's JSON. A grep found no reader; if one exists, it sees the key absent where the layer default applies.
