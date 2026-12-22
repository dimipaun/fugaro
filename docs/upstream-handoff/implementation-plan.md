# Upstream hand-off: implementation plan

Builds [spec.md](spec.md) as amended by [reconciliation.md](reconciliation.md). **Status: plan only; nothing is implemented; no task is approved.** Each task needs the owner's own explicit go. Answers that shaped it: D4870 (the runner publishes, not the recommendation), D4871 (`@item` and `publications_from` edges unlock at `review`; D2705 otherwise stands), D4872 (a dead upstream blocks the dependent for a person), D4873 (names), D4874 (`version` first, skip a published one), D4875 and D4881 (documented residual; a cloud run whose agent ran unfenced does not publish), D4876 (`@item` on a merged upstream is its default branch), D4877 (the version in the agent's and the commands' environment), D4878 (`publications_from` on an item), D4879 (local publish allowed, not the recommendation), D4880 (`--publish` carries through follow-ups).

## Conventions

- Rules files: `.claude/rules/tests.md` (labels on new test files), `.claude/rules/credentials-service.md` (D1 edits `SECURITY.md` and `website/content/security.md`), `CLAUDE.md` ("Things that bite").
- **Build-system agnostic** (cross-repo-context): no code, test, doc or skill names a build tool or a registry; fixtures use neutral names and `echo` commands.
- Always: targeted tests only; no secret-shaped literal; hermetic fakes (`internal/gcpfake`, `internal/testutil`, `gitprov/fake`); a CLI flag change updates the plugin skill that names it in the same task.
- Ask first: any change to how `workflow_secrets` admits a name; any new field on the credentials service's routes.
- Never: a confirmation prompt; a launcher gate on the runner's release (an older runner refuses a task with the new fields at bootstrap, loudly, F19; the orchestrator state bumps its version, F7); an edit under `.github/workflows/`; a live registry or cloud action by an agent.
- **A field never changes meaning**: `publications` (record), `publish` and `publication_inputs` (task), `context`, `publish` and `publications_from` (work item) are new names.
- Release notes are written at the cut; `### For operators` is "run `fugaro update`" (it migrates the orchestrator state to schema 6). No task writes one.
- **Owner's word and independent review** (`fugaro review --pr N`, opus) before landing: P0 (a wire format the runner and the orchestrator both read, and the resident fence), P3 (a secret fetched and handed to a command), IC3 (the resident fence), D1 (`SECURITY.md`).

## Global constraints and review focus

| Constraint | Pinned by |
| --- | --- |
| A publish never changes a run's outcome | P3 |
| A run whose outcome is not recorded `ready` publishes nothing | P3 |
| A publication's secrets are fetched after the outcome and reach only the `build` commands' environment, never `r.d.Env` | P3 |
| A cloud run any of whose agent stages ran unfenced records each publication `failed`, naming why; a local run publishes | P3 |
| The resident fence refuses `publish` and `publication_inputs` from the first task on, then compares them and the `@item` pins with what the intent stores | P0, IC3, H3 |
| An `@item:<id>` entry's repository is item `<id>`'s repository | IC1 |
| `version` runs with no secret; an invalid or empty version fails the entry | P3 |
| A plain `depends_on` edge still waits for `done` | IC2 |
| An `@item` or `publications_from` edge waits for `review`, and for `published` or `reused` on the named publication | IC2, H3 |
| A dead upstream (PR closed unmerged, cancelled, `failed` with no attempt left, or the named publication `failed` or missing) gives the dependent a note and one decision, and moves it to `blocked` if still queued | IC2 |
| An orchestrator state at schema 5 migrates to 6 with no approval revoked | IC1 |
| A `--publication-from` naming a publication not `published` or `reused` is refused at launch | H1 |


## Slice 0: the shapes

### P0: publication shapes, fenced from the start
- Acceptance: `runstore.Publication{Name, Version, Commit, PublishedAt, Status, Reason}` with `Status` in `published`, `reused`, `failed`; `Record.Publications []Publication` (`json:"publications,omitempty"`); `task.Spec.Publish []string` (`publish`) and `task.Spec.PublicationInputs []PublicationInput{Name, Version, Run}` (`publication_inputs`), validated (names `[a-z0-9-]`, version per R2, `Run` a run-ID shape); `runstore.PublicationEnvName(name)` gives `FUGARO_PUBLICATION_<NAME>_VERSION` (upper-cased, `-` to `_`); both schemas carry the fields; the resident fence's presence list refuses a stored task carrying `publish` or `publication_inputs` (F20), so the fence fails closed until IC3 and H3 replace those entries with comparisons.
- Files: `internal/runstore/runstore.go`, `internal/task/task.go`, `schemas/task.schema.json`, `schemas/result.schema.json`, `internal/cli/orchestrator_launcher.go`.
- Interfaces: produces the types, the name function and the fence entries; consumed by every task below.
- Tests: `TestPublicationEnvName`, `TestTaskPublish*`, `TestResultSchemaPublications`, `TestResidentFenceRefusesPublish`.
- Command: `go test ./internal/runstore/ ./internal/task/ ./schemas/ -run 'Publication|Publish' -count=1 && go test ./internal/cli/ -run 'ResidentFenceRefusesPublish' -count=1`.
- Red step: a task with `publish` is refused as an unknown field by `task.Parse`'s strict decode.
- Depends on: none.
- Commit: `feat(task,runstore): publication shapes; the resident fence refuses them (D4873)`.
- Reviewer tier: opus, independent review and the owner's word (a wire format the runner and the orchestrator both read, and the resident fence).

## Slice I: `item-context`

### IC1: item fields, schema 6
- Acceptance: `WorkItem` and `WorkItemOp` carry `context []string` (entries `owner/name`, `owner/name@<ref>` or `owner/name@item:<id>`), `publish []string` and `publications_from []string` (`<item>:<name>`); `Intent` and `IntentOp` carry `context []string` and `publication_inputs`, the values a launch pinned (F21); `validate.go` refuses an `@item` or `publications_from` id that is not an item of the same state, a cross-orchestrator id, a self-reference, and an `@item:<id>` entry whose `owner/name` is not item `<id>`'s `repo`; `SchemaVersion` is 6 and `Migrate` re-digests v5 items so an approved item stays approved; both orchestrator schemas carry the fields. U2: grep `console/src` and `shared/` for a strict read of the state's version and record the answer in the PR.
- Files: `internal/orchestrator/state.go`, `internal/orchestrator/patch.go`, `internal/orchestrator/validate.go`, `schemas/orchestrator-state.schema.json`, `schemas/orchestrator-patch.schema.json`.
- Interfaces: produces the fields; consumed by IC2, IC3, H3.
- Tests: `TestWorkItemContext*`, `TestMigrateV5KeepsApprovals`, `TestValidateItemRefs*` (including the repository mismatch).
- Command: `go test ./internal/orchestrator/ ./schemas/ -run 'WorkItemContext|MigrateV5|ValidateItemRefs|OrchestratorState' -count=1`.
- Red step: a patch with `context` is refused as an unknown field (`decodeStrict`).
- Depends on: none.
- Commit: `feat(orchestrator): work items carry context, publish and publications_from (schema 6)`.
- Reviewer tier: standard.

### IC2: the upstream read, the ready unlock and the dead upstream
- Acceptance: one read, `upstreamRecord`, gives each cycle the newest run record of item `a`'s repository that names `a`'s pull request in `a`'s chain with status succeeded and outcome `ready` (F21), and is the only source IC3 and H3 use; `dependenciesMet` treats an item named by an `@item:` entry or a `publications_from` entry as met at `review` (or `done`), and every other `depends_on` as today; the `@item`/`publications_from` id is an implicit dependency even if `depends_on` omits it; when that upstream is `cancelled`, `failed` with no attempt left under its approval (`ApprovalAttempts`), or `review`/`done` with the named publication `failed` or absent from `upstreamRecord`, a cycle adds a note and one `askPerson` decision to the dependent, and moves it to `blocked` only while it is queued (D4872).
- Files: `internal/orchestrator/intent.go`, `internal/orchestrator/tick.go`, `internal/cli/orchestrator_run.go`, `internal/orchestrator/upstream_test.go` (new), `internal/cli/orchestrator_run_upstream_test.go` (new).
- Interfaces: consumes IC1's fields and P0's `Publication`; produces `upstreamRecord`.
- Tests: `TestReadyUnlock*`, `TestPlainDependsStillWaitsForMerge`, `TestDeadUpstreamBlocks*` (queued, launched, retry pending, publication missing), `TestUpstreamRecordNewestOnPR`.
- Command: `go test ./internal/orchestrator/ -run 'ReadyUnlock|PlainDepends|DeadUpstream' -count=1 && go test ./internal/cli/ -run 'UpstreamRecord|DeadUpstream' -count=1`.
- Red step: an item with `context: [x/y@item:a]` and `a` in `review` stays queued.
- Depends on: IC1 (fields), P0 (`Publication`).
- Commit: `feat(orchestrator): @item edges unlock at review; a dead upstream goes to a person (D4871, D4872)`.
- Reviewer tier: standard.

### IC3: the launch pins `@item`
- Acceptance: `Starter.begin`, through IC4's seam, resolves the item's `context` before it commits the intent and writes the pins on the `IntentOp`: a bare or `@ref` entry as `--context` resolves it, an `@item:a` entry to `owner/name@<upstreamRecord's PushedHead>` while `a` is `review`, and to the bare entry `owner/name` while `a` is `done`, which the run clones at the default branch's head (D4876); `Spec` carries the intent's pins and the item's `publish` on both the fresh and the resident path; `prepare` copies them into `ts.ContextRepos` and `ts.Publish`; the resident fence compares `ContextRepos` with the intent's pins and `Publish` with the item's `publish`, replacing P0's presence entry for `publish` (F20); `orchestrator state --json` shows each item's `context` and each intent's pins.
- Files: `internal/orchestrator/launch.go`, `internal/cli/orchestrator_launcher.go`, `internal/cli/orchestrator_state.go`, `internal/cli/orchestrator_launcher_context_test.go` (new).
- Interfaces: consumes IC1's fields and IC2's `upstreamRecord`.
- Tests: `TestLauncherResolvesItemRef*` (including after a rebase run), `TestResidentFenceAdmitsItemContext`, `TestResidentFenceRefusesForeignContext`, `TestResidentFenceRefusesForeignPublish`.
- Command: `go test ./internal/cli/ -run 'LauncherResolvesItemRef|ResidentFence' -count=1`.
- Red step: a launch of an item with `context` produces a task without `context_repos`.
- Depends on: IC1 (fields), IC4 (the seam, and both write `launch.go`), P0 (writes `orchestrator_launcher.go` first).
- Commit: `feat(orchestrator): launch an item with its context, @item pinned on the intent (D4876)`.
- Reviewer tier: opus, independent review (the resident fence).

### IC4: the Starter's upstream seam
- Acceptance: `Starter` gains `Upstream`, a function giving `upstreamRecord` for an item id, wired where every `Starter` is built (the cycle, the stalled step, `orchestrator serve`); a `Starter` without it refuses an item carrying `context` or `publications_from`, naming the item.
- Files: `internal/orchestrator/launch.go`, `internal/orchestrator/tick.go`, `internal/orchestrator/stalled_tick.go`, `internal/cli/orchestrator_serve.go`, `internal/orchestrator/starter_upstream_test.go` (new).
- Interfaces: consumes IC2's `upstreamRecord`; produces `Starter.Upstream`, consumed by IC3 and H3.
- Tests: `TestStarterUpstream*`, `TestStarterWithoutUpstreamRefusesContext`.
- Command: `go test ./internal/orchestrator/ -run 'StarterUpstream|StarterWithoutUpstream' -count=1`.
- Red step: a `Starter` built by the cycle has no way to read an upstream record.
- Depends on: IC2 (`upstreamRecord`, and both write `tick.go`).
- Commit: `feat(orchestrator): the Starter reads an item's upstream record`.
- Reviewer tier: standard.

## Slice P: `publications`

### P1: the configuration
- Acceptance: `publications` under a workflow and a profile (R1), merged the way `commands` is; `fugaro validate` refuses a name in two entries, an empty `names`, `build` or `version`, and a name outside `[a-z0-9-]`; `schemas/fugaro.schema.json` carries it.
- Files: `internal/config/config.go`, `internal/config/layer.go`, `internal/config/publications_test.go` (new), `schemas/fugaro.schema.json`.
- Interfaces: produces `config.Publication`; consumed by P2, P3.
- Tests: `TestPublications*`.
- Command: `go test ./internal/config/ ./schemas/ -run 'Publication' -count=1`.
- Red step: a `fugaro.yaml` with `publications:` fails strict decoding.
- Depends on: none.
- Commit: `feat(config): workflows and profiles declare publications`.
- Reviewer tier: standard.

### P2: `--publish`, and its carry
- Acceptance: `fugaro run --publish <name>` (repeatable) and `fugaro exec --publish <name>` write `task.Spec.Publish`; a name no publication of the resolved workflow declares is refused at launch naming the workflow, by a check H3 reuses; `--publish` with a review, an artifact-mode or a change-set launch is refused (A5); a follow-up's task (`followup.go`, and the production path that builds the daemon's follow-ups, named by this task per U4) inherits `Publish` (D4880), and carries `PublicationInputs` the way it carries `ShardEnv`, so a downstream fix round keeps its versions; `publish` joins `taskFlags`, so `--retry` refuses it; help text and `plugin/skills/working/SKILL.md` name the flag.
- Files: `internal/cli/run.go`, `internal/cli/exec.go`, `internal/cli/followup.go`, `internal/cli/run_publish_test.go` (new), `plugin/skills/working/SKILL.md`.
- Interfaces: consumes P0's `Publish` and P1's `config.Publication`.
- Tests: `TestRunPublish*`, `TestFollowUpInheritsPublish`, `TestFollowUpInheritsPublicationInputs`, the plugin flag test.
- Command: `go test ./internal/cli/ -run 'RunPublish|FollowUpInherits' -count=1 && go test ./plugin/... -count=1`.
- Red step: `--publish` is an unknown flag.
- Depends on: P0 (field), P1 (config type).
- Commit: `feat(cli): run --publish, carried through follow-ups (D4880)`.
- Reviewer tier: standard.

### P3: the runner publishes
- Acceptance: R5's order, in a new `internal/runner/publish.go` called once from finalize after the outcome `ready` is recorded and before `settlePR`, only for a non-empty `task.Spec.Publish`: per entry named, `version` under `childFence` with no publication secret (R2); `reused` when this run's chain's previous record holds that version, `published`, for that commit (D4874); else the entry's secrets fetched into the `build` commands' environment only, never through `keepWorkflowSecret` and never into `r.d.Env`; `build` under `childFence` with the catalog `egress`, inside the finalize reserve (U5); each name recorded; a cloud run on which any agent stage would run unfenced (`agentFence` nil on an isolated run, recomputed at publish time for every agent stage, so a resumed run cannot lose it) records every entry `failed` with that reason (D4875, D4881); every publication is saved in the one record write that carries the end status, so no reader sees `succeeded` with an entry missing; a failure records `failed` with a runner sentence passed through `r.redact`, never the build's output, and leaves the outcome alone. U1: a test that a `setsid` sleeper started in a fenced stage is gone before `publish` runs.
- Files: `internal/runner/publish.go` (new), `internal/runner/publish_test.go` (new), `internal/runner/runner.go`, `internal/runner/workflowsecrets.go`.
- Interfaces: consumes P0's types, P1's `config.Publication`.
- Tests: `TestPublish*` (ready only, draft none, reused, failed keeps ready, unfenced refused, local allowed, one save with the end status, secret absent from `version`, the agent env and `r.d.Env`, reason redacted), `TestFencedStageLeavesNoProcess`.
- Command: `go test ./internal/runner/ -run 'Publish|FencedStageLeavesNoProcess' -count=1`.
- Red step: a ready run with `publish` records no `publications`.
- Depends on: P0 (types), P1 (config type).
- Commit: `feat(runner): publish after the outcome, secrets for that step only (D4870, D4874, D4875)`.
- Reviewer tier: opus, independent review and the owner's word.

### P4: showing a publication
- Acceptance: `runs show --json` adds `publications` (a new field, no version bump); `runs show` prints one line per name (`name version status`); the run's report (`Report`, from the record) gets one line per name.
- Files: `internal/cli/runs_show.go`, `schemas/runs-show.schema.json`, `internal/runner/report.go`, `internal/cli/runs_show_publications_test.go` (new), `internal/runner/report_publications_test.go` (new).
- Interfaces: consumes P0's `Publication`.
- Tests: `TestRunsShowPublications`, `TestReportPublicationLines`.
- Command: `go test ./internal/cli/ ./internal/runner/ -run 'RunsShowPublications|ReportPublicationLines' -count=1`.
- Red step: a record with `publications` shows none.
- Depends on: P0 (types).
- Commit: `feat: runs show and the run report name each publication`.
- Reviewer tier: standard.

## Slice H: `publication-handoff`

### H1: `--publication-from`
- Acceptance: `fugaro run --publication-from <run-id>:<name>` (repeatable) reads that run's record and writes `task.Spec.PublicationInputs`, leaving the task text alone (D4877 amended); `publication-from` joins `taskFlags`; a name not `published` or `reused` is refused naming the run and the status (R6); help text and the skill name the flag.
- Files: `internal/cli/run.go`, `internal/cli/publication_from.go` (new), `internal/cli/publication_from_test.go` (new), `plugin/skills/working/SKILL.md`.
- Interfaces: consumes P0.
- Tests: `TestPublicationFrom*`.
- Command: `go test ./internal/cli/ -run 'PublicationFrom' -count=1 && go test ./plugin/... -count=1`.
- Red step: the flag is unknown.
- Depends on: P0 (shape), P2 (both write `run.go` and the skill: the file).
- Commit: `feat(cli): run --publication-from hands an upstream version in (D4877)`.
- Reviewer tier: standard.

### H2: the version in the environment and the prompt
- Acceptance: each `PublicationInputs` entry sets `PublicationEnvName(name)=version` in the environment of `build`, every `test` shard (`ShardEnv`), `lint`, `fix` and the agent (`stageVars`, since `provisionEnv` strips `FUGARO_` names and setup gets none), and the prompt carries one line per input (D4877 amended).
- Files: `internal/runner/runner.go`, `internal/runner/agentenv.go`, `internal/runner/prompts.go`, `internal/runner/publication_env_test.go` (new).
- Interfaces: consumes P0's `PublicationInputs` and `PublicationEnvName`.
- Tests: `TestPublicationEnv*` (one per target named above), `TestPublicationPromptLine`.
- Command: `go test ./internal/runner/ -run 'PublicationEnv|PublicationPromptLine' -count=1`.
- Red step: a task with an input leaves the variable unset.
- Depends on: P0 (shape), P3 (both write `runner.go`: the file).
- Commit: `feat(runner): an upstream publication's version reaches the agent and the commands`.
- Reviewer tier: standard.

### H3: an item takes a publication
- Acceptance: `Starter.begin` turns each `publications_from` entry into a `publication_inputs` entry on the `IntentOp` from `upstreamRecord`; `Spec` carries them on both paths and `prepare` copies them into `ts.PublicationInputs`; `prepare` refuses a `publish` name the workflow does not declare (P2's check); the resident fence compares the stored `PublicationInputs` with the intent's, replacing P0's presence entry (F20); IC2's rule already holds the item until the name is `published` or `reused`.
- Files: `internal/orchestrator/launch.go`, `internal/cli/orchestrator_launcher.go`, `internal/cli/orchestrator_launcher_publication_test.go` (new).
- Interfaces: consumes IC1's fields, IC2's `upstreamRecord`, P0.
- Tests: `TestLauncherPublicationsFrom*`, `TestResidentFenceRefusesForeignInputs`, `TestLauncherRefusesUndeclaredPublish`.
- Command: `go test ./internal/cli/ -run 'LauncherPublicationsFrom|ResidentFenceRefusesForeignInputs|LauncherRefusesUndeclaredPublish' -count=1`.
- Red step: an item with `publications_from` launches with no input.
- Depends on: IC3 (both write `launch.go` and `orchestrator_launcher.go`: the file), IC2 (`upstreamRecord`), P2 (its name check: behaviour), P0.
- Commit: `feat(orchestrator): an item takes its upstream's publication (D4878)`.
- Reviewer tier: standard.

## End to end and documents

### E1: end to end
- Acceptance: a hermetic test launches A with `--publish` (an `echo` build and version), reads its record, launches B with `--publication-from`, and sees the variable in B's command environment; an orchestrator state with A and B (`publications_from` and `@item`) unlocks B at A's `review` and launches it with the pinned context and the input, both stored on the intent.
- Files: `internal/cli/publication_e2e_test.go` (new), `internal/cli/orchestrator_item_context_e2e_test.go` (new), `internal/runner/context_pin_branch_test.go` (new: a pinned commit on a non-default branch checks out).
- Tests: `TestPublicationEndToEnd`, `TestItemContextEndToEnd`, `TestContextPinOnFeatureBranch`.
- Command: `go test ./internal/cli/ -run 'PublicationEndToEnd|ItemContextEndToEnd' -count=1 && go test ./internal/runner/ -run 'ContextPinOnFeatureBranch' -count=1`.
- Red step: fails until the tasks it depends on are in.
- Depends on: P2, P3, P4, H1, H2, H3, IC2, IC3, IC4 (it exercises them).
- Commit: `test: publication and item-context end to end`.
- Reviewer tier: standard.

### D1: documents
- Acceptance: `SECURITY.md` and `website/content/security.md` add the publication residual (F10, F17, D4875, D4881) beside D4061's item, saying that an unfenced cloud agent, and code the agent wrote that runs with the job's network (`mise install`, `warm`), can fetch the publication's secret, so the fenced-agent rule protects the runner's publish and not the secret; `docs/upstream-handoff/usage.md` (new) shows a workflow's `publications`, `--publish`, `--publication-from` and an item with `@item:`, in neutral names; `plugin/skills/orchestrator/SKILL.md` names the three item fields; `go test ./internal/cli/ -run Docs` and `website` `npm run check` pass.
- Files: `SECURITY.md`, `website/content/security.md`, `docs/upstream-handoff/usage.md` (new), `docs/upstream-handoff/README.md`, `plugin/skills/orchestrator/SKILL.md`.
- Tests: the Docs filter, the website check, the plugin test.
- Command: `go test ./internal/cli/ -run Docs -count=1 && go test ./plugin/... -count=1 && (cd website && npm run check)`.
- Red step: none (documents).
- Depends on: P3, H1, H2, H3, IC2, IC3, IC4 (it documents their behaviour).
- Commit: `docs(upstream-handoff): usage and the publication residual`.
- Reviewer tier: opus, independent review (`SECURITY.md`).

## Parallel execution

| Level | Tasks | Why together |
| --- | --- | --- |
| L0 | P0, IC1, P1 | no dependencies, no shared file |
| L1 | IC2, P2, P3, P4 | each needs only L0; no shared file |
| L2 | IC4, H1, H2 | IC4 needs IC2's read; H1 and H2 follow the L1 writer of their file |
| L3 | IC3 | follows IC4 (the seam, `launch.go`) |
| L4 | H3 | follows IC3 (same files) and P2 (its check) |
| L5 | E1, D1 | E1 exercises everything; D1 documents it; no shared file |

**Critical path:** IC1, IC2, IC4, IC3, H3, then E1 or D1 (six tasks, as `fugaro plan graph` reads it), then the owner's Checks 1570 and 1571. P3, the heaviest task, sits at L1 off the path.

### Shared files

| File | Writers, by level |
| --- | --- |
| `internal/cli/orchestrator_launcher.go` | P0 (L0), IC3 (L3), H3 (L4) |
| `internal/orchestrator/launch.go` | IC4 (L2), IC3 (L3), H3 (L4) |
| `internal/orchestrator/tick.go` | IC2 (L1), IC4 (L2) |
| `internal/cli/run.go` | P2 (L1), H1 (L2) |
| `plugin/skills/working/SKILL.md` | P2 (L1), H1 (L2) |
| `internal/runner/runner.go` | P3 (L1), H2 (L2) |
| `internal/cli/orchestrator_run.go` | IC2 (L1) |
| `docs/upstream-handoff/README.md` | D1 (L5) |

No level holds two writers of one file.

## The dependencies broken and kept

Decoupling is on (`planning.decoupling` = true; rigor `pro`). No edge is broken by a contract. P0 is the shared interface, but it is real code (types, validation, a fence entry) and small, like cross-repo-context's A0: a contract plus an integration task around it would add two tasks and stub nothing. Round 2 of the review showed the contract form also hid the producer's own wait on the types.

Kept, with the reason:
- Every task on P0 or IC1: the types it builds on.
- P2 and P3 on P1: the config type.
- IC4 on IC2, and IC3 on IC4: `upstreamRecord` and the seam, behaviour; IC4 and IC2 also share `tick.go`.
- H3 on P2: its name check, behaviour.
- H1 on P2, H2 on P3, IC3 on P0, H3 on IC3: one file each, the order is the file.
- E1 and D1 on the tasks they exercise or describe.

## Checks the plan takes

Block reserved: Checks 1570 to 1574.

| Check | What | Who |
| --- | --- | --- |
| 1570 | A sandbox repository publishes a prerelease to a sandbox registry with a prerelease-only deploy user; a follow-up on the same commit records `reused`; a downstream `--publication-from` run reads the version | the owner |
| 1571 | Two orchestrator items, B with `@item:a` and `publications_from`, start in order on the live daemon; closing A's PR unmerged blocks a queued B, and gives a launched B one decision | the owner |
| 1572 | U3: a commit a force-push left on no branch, its pull request open, is still served by commit ID on GitHub and Bitbucket | the owner |

## After-deploy steps

None beyond `fugaro update`. The orchestrator state moves to schema 6 the first time a binary of this release reads it (`Migrate`), and an older binary refuses a schema-6 node, as on every state bump; `update` deploys the daemon of the same release. A publication's secrets are admitted like any workflow secret (`workflow_secrets.<name>.allow_data_to`); the registry's egress host is on the catalog entry's `egress` list. Each slice's release note says so.

## Considered and declined

- Fugaro publishing nothing, the team's CI publishing from A's branch (D4870 chose the runner).
- A per-publication `protect:` glob refusing a publish when build files changed (D4875).
- `--publish` only when given again on a follow-up (D4880).
- A separate `depends_on` condition for a ready unlock (D4871).
- Re-pinning or following up B when A's branch moves (D4872).
- Build scripts that treat "already exists" as success as the only answer to a re-run (D4874).
- A contract task for the shapes (round 2: no gain, and it hid the producer's wait).
- Publication lines in the pull-request body (round 2: a follow-up and an early-draft run pass no body; the run report carries them).
