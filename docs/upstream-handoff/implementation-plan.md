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
- **P3 ships in no release without IC3 and H3** (F20): until they land, the resident fence does not compare `publish` or `publication_inputs`.
- **Owner's word and independent review** (`fugaro review --pr N`, opus) before landing: C-pub (a wire format the runner and the orchestrator both read), P3 (a secret fetched and handed to a command), IC3 (the resident fence), D1 (`SECURITY.md`).

## Global constraints and review focus

| Constraint | Pinned by |
| --- | --- |
| A publish never changes a run's outcome | P3 |
| A run that ends a draft publishes nothing | P3 |
| A publication's secrets are fetched after the last agent stage and reach only the `build` commands | P3 |
| A cloud run any of whose agent stages ran unfenced records each publication `failed`, naming why; a local run publishes | P3 |
| The resident fence compares `publish` and `publication_inputs` with what the item resolves, and the `@item` pin with the one stored on the intent | IC3, H3 |
| An `@item:<id>` entry's repository is item `<id>`'s repository | IC1 |
| `version` runs with no secret; an invalid or empty version fails the entry | P3 |
| A plain `depends_on` edge still waits for `done` | IC2 |
| An `@item` or `publications_from` edge waits for `review`, and for `published` or `reused` on the named publication | IC2, H3 |
| A dead upstream (PR closed unmerged, cancelled, `failed` with no attempt left, or the named publication `failed` or missing) gives the dependent a note and one decision, and moves it to `blocked` if still queued | IC2 |
| The resident fence admits only the context entries the item resolves to | IC3 |
| An orchestrator state at schema 5 migrates to 6 with no approval revoked | IC1 |
| A `--publication-from` naming a publication not `published` or `reused` is refused at launch | H1 |

## Contract

### C-pub: the publication wire shapes
- Acceptance: `runstore.Publication{Name, Version, Commit, PublishedAt, Status, Reason}` with `Status` in `published`, `reused`, `failed`; `Record.Publications []Publication` (`json:"publications,omitempty"`); `task.Spec.Publish []string` (`publish`) and `task.Spec.PublicationInputs []PublicationInput{Name, Version, Run}` (`publication_inputs`), validated (names `[a-z0-9-]`, version per R2); both schemas carry the fields; `docs/upstream-handoff/publication-contract.md` (new) says what each side may rely on, including the environment name `FUGARO_PUBLICATION_<NAME>_VERSION` (upper-cased, `-` to `_`) and `runstore.PublicationEnvName(name)`, implemented here.
- Files: `internal/runstore/runstore.go`, `internal/task/task.go`, `schemas/task.schema.json`, `schemas/result.schema.json`, `docs/upstream-handoff/publication-contract.md` (new).
- Interfaces: produces the types and the name function; consumed by P2, P3, P4, H1, H2, H3.
- Tests: `TestPublicationEnvName`, `TestTaskPublish*`, `TestResultSchemaPublications`.
- Command: `go test ./internal/runstore/ ./internal/task/ ./schemas/ -run 'Publication|Publish' -count=1`.
- Red step: a task with `publish` is refused as an unknown field by `task.Validate`'s strict decode.
- Depends on: none.
- Commit: `feat(task,runstore): publication wire shapes (D4873)`.
- Reviewer tier: opus, independent review and the owner's word.

## Slice I: `item-context`

### IC1: item fields, schema 6
- Acceptance: `WorkItem` and `WorkItemOp` carry `context []string` (entries `owner/name`, `owner/name@<ref>` or `owner/name@item:<id>`), `publish []string` and `publications_from []string` (`<item>:<name>`); `Intent` carries `context []string`, the pinned entries a launch resolved (F21); `validate.go` refuses an `@item` or `publications_from` id that is not an item of the same state, a cross-orchestrator id, a self-reference, and an `@item:<id>` entry whose `owner/name` is not item `<id>`'s `repo`; `SchemaVersion` is 6 and `Migrate` re-digests v5 items so an approved item stays approved; both orchestrator schemas carry the fields. U2: grep `console/src` and `shared/` for a strict read of the state's version and record the answer in the PR.
- Files: `internal/orchestrator/state.go`, `internal/orchestrator/patch.go`, `internal/orchestrator/validate.go`, `schemas/orchestrator-state.schema.json`, `schemas/orchestrator-patch.schema.json`.
- Interfaces: produces the fields; consumed by IC2, IC3, H3.
- Tests: `TestWorkItemContext*`, `TestMigrateV5KeepsApprovals`, `TestValidateItemRefs*` (including the repository mismatch).
- Command: `go test ./internal/orchestrator/ ./schemas/ -run 'WorkItemContext|MigrateV5|ValidateItemRefs|OrchestratorState' -count=1`.
- Red step: a patch with `context` is refused as an unknown field (`decodeStrict`).
- Depends on: none.
- Commit: `feat(orchestrator): work items carry context, publish and publications_from (schema 6)`.
- Reviewer tier: standard.

### IC2: the ready unlock and the dead upstream
- Acceptance: `dependenciesMet` treats an item named by an `@item:` entry or a `publications_from` entry as met at `review` (or `done`), and every other `depends_on` as today; the `@item`/`publications_from` id is an implicit dependency even if `depends_on` omits it; when that upstream is `cancelled`, `failed` with no attempt left under its approval (`ApprovalAttempts`), or `review`/`done` with the named publication `failed` or absent from its newest run record (read each cycle by the item's `run_id`, not from in-flight reports), a cycle pass adds a note and one `askPerson` decision to the dependent and moves it to `blocked` only while it is queued (D4872).
- Files: `internal/orchestrator/intent.go`, `internal/orchestrator/tick.go`, `internal/cli/orchestrator_run.go` (the record read the cycle is handed), `internal/orchestrator/intent_test.go`, `internal/orchestrator/tick_upstream_test.go` (new).
- Interfaces: consumes IC1's fields and C-pub's `Publication`.
- Tests: `TestReadyUnlock*`, `TestPlainDependsStillWaitsForMerge`, `TestDeadUpstreamBlocks*` (queued, launched, retry pending, publication missing).
- Command: `go test ./internal/orchestrator/ -run 'ReadyUnlock|PlainDepends|DeadUpstream' -count=1`.
- Red step: an item with `context: [x/y@item:a]` and `a` in `review` stays queued.
- Depends on: IC1 (fields), C-pub (`Publication`).
- Commit: `feat(orchestrator): @item edges unlock at review; a dead upstream blocks (D4871, D4872)`.
- Reviewer tier: standard.

### IC3: the launch resolves `@item`
- Acceptance: `Spec`/`SpecOf` carry `context` and `publish`; `orchestratorLauncher.prepare` sets `ts.ContextRepos` and `ts.Publish`: a bare or `@ref` entry resolves as `--context` does, an `@item:a` entry to `owner/name@<the newest PushedHead among the run records naming a's pull request>` while `a` is `review` (F21), and to the upstream's default-branch head while `a` is `done` (D4876); the pins are written on the intent in the write that declares it, and the resident fence compares the stored task's `ContextRepos` with the intent's pins and its `Publish` with the item's `publish` instead of refusing them (F20); `orchestrator state --json` shows each item's `context` and, once launched, the pinned entries.
- Files: `internal/orchestrator/launch.go`, `internal/cli/orchestrator_launcher.go`, `internal/cli/orchestrator_state.go`, `internal/cli/orchestrator_launcher_context_test.go` (new).
- Interfaces: consumes IC1's fields; reads the run record through `runstore`.
- Tests: `TestLauncherResolvesItemRef*` (including after a rebase run), `TestResidentFenceAdmitsItemContext`, `TestResidentFenceRefusesForeignContext`, `TestResidentFenceRefusesForeignPublish`.
- Command: `go test ./internal/cli/ -run 'LauncherResolvesItemRef|ResidentFence' -count=1`.
- Red step: a launch of an item with `context` produces a task without `context_repos`.
- Depends on: IC1 (fields).
- Commit: `feat(orchestrator): launch an item with its context, @item pinned from the upstream run (D4876)`.
- Reviewer tier: opus, independent review (the resident fence).

## Slice P: `publications`

### P1: the configuration
- Acceptance: `publications` under a workflow and a profile (R1), merged the way `commands` is; `fugaro validate` refuses a name in two entries, an empty `names`, `build` or `version`, and a name outside `[a-z0-9-]`; `schemas/fugaro.schema.json` carries it.
- Files: `internal/config/config.go`, `internal/config/layer.go`, `internal/config/publications_test.go` (new), `schemas/fugaro.schema.json`.
- Interfaces: produces `config.Publication`; consumed by P3.
- Tests: `TestPublications*`.
- Command: `go test ./internal/config/ ./schemas/ -run 'Publication' -count=1`.
- Red step: a `fugaro.yaml` with `publications:` fails strict decoding.
- Depends on: none.
- Commit: `feat(config): workflows and profiles declare publications`.
- Reviewer tier: standard.

### P2: `--publish`, and its carry
- Acceptance: `fugaro run --publish <name>` (repeatable) and `fugaro exec --publish <name>` write `task.Spec.Publish`; a name no publication of the resolved workflow declares is refused at launch naming the workflow; a follow-up's task (`followup.go`, and the production path that builds the daemon's follow-ups, named by this task per U4) inherits `Publish` (D4880); help text and `plugin/skills/working/SKILL.md` name the flag.
- Files: `internal/cli/run.go`, `internal/cli/exec.go`, `internal/cli/followup.go`, `internal/cli/run_publish_test.go` (new), `plugin/skills/working/SKILL.md`.
- Interfaces: consumes C-pub's `Publish` and P1's `config.Publication` (for the name check).
- Tests: `TestRunPublish*`, `TestFollowUpInheritsPublish`, the plugin flag test.
- Command: `go test ./internal/cli/ -run 'RunPublish|FollowUpInheritsPublish' -count=1 && go test ./plugin/... -count=1`.
- Red step: `--publish` is an unknown flag.
- Depends on: C-pub (field), P1 (the name check reads the config type).
- Commit: `feat(cli): run --publish, carried through follow-ups (D4880)`.
- Reviewer tier: standard.

### P3: the runner publishes
- Acceptance: R5's order, in a new `internal/runner/publish.go` called once from finalize after `PushedHead` is saved and before `ensurePR`, only for an outcome `ready` and a non-empty `task.Spec.Publish`: per entry named, `version` under `childFence` with no publication secret (R2); `reused` when this run's chain's last record holds that version for that commit (D4874); else the entry's secrets fetched through `fetchMissingWorkflowSecrets` into the `build` commands' environment only, `build` under `childFence` with the catalog `egress`, each name recorded; a cloud run on which any agent stage ran unfenced (`agentFence` nil on an isolated run, recorded when the stage starts) records every entry `failed` with that reason (D4875, D4881); a failure records `failed` with its reason and leaves the outcome alone. U1: a test that a `setsid` sleeper started in a fenced stage is gone before `publish` runs.
- Files: `internal/runner/publish.go` (new), `internal/runner/publish_test.go` (new), `internal/runner/runner.go`, `internal/runner/workflowsecrets.go`.
- Interfaces: consumes C-pub's types, P1's `config.Publication`.
- Tests: `TestPublish*` (ready only, draft none, reused, failed keeps ready, unfenced refused, local allowed, secret absent from `version` and the agent env), `TestFencedStageLeavesNoProcess`.
- Command: `go test ./internal/runner/ -run 'Publish|FencedStageLeavesNoProcess' -count=1`.
- Red step: a ready run with `publish` records no `publications`.
- Depends on: P1 (config type). It builds on C-pub's types as the producer side of the contract: the graph records no edge, and P1 already places it after C-pub's level.
- Commit: `feat(runner): publish after the final verify, secrets for that step only (D4870, D4874, D4875)`.
- Reviewer tier: opus, independent review and the owner's word.

### P4: showing a publication
- Acceptance: `runs show --json` adds `publications` (a new field, no version bump); `runs show` prints one line per name (`name version status`); the PR body built in `prflow.go` gets one line per name from the record P3 saved before `ensurePR`.
- Files: `internal/cli/runs_show.go`, `schemas/runs-show.schema.json`, `internal/runner/prflow.go`, `internal/cli/runs_show_publications_test.go` (new).
- Interfaces: consumes C-pub's `Publication`.
- Tests: `TestRunsShowPublications`, `TestPRBodyPublicationLines`.
- Command: `go test ./internal/cli/ ./internal/runner/ -run 'RunsShowPublications|PRBodyPublicationLines' -count=1`.
- Red step: a record with `publications` shows none.
- Depends on: C-pub (types).
- Commit: `feat: runs show and the PR body name each publication`.
- Reviewer tier: standard.

## Slice H: `publication-handoff`

### H1: `--publication-from`
- Acceptance: `fugaro run --publication-from <run-id>:<name>` (repeatable) reads that run's record and writes `task.Spec.PublicationInputs` and leaves the task text alone (D4877 amended); a name not `published` or `reused` is refused naming the run and the status (R6); help text and the skill name the flag.
- Files: `internal/cli/run.go`, `internal/cli/publication_from.go` (new), `internal/cli/publication_from_test.go` (new), `plugin/skills/working/SKILL.md`.
- Interfaces: consumes C-pub.
- Tests: `TestPublicationFrom*`.
- Command: `go test ./internal/cli/ -run 'PublicationFrom' -count=1 && go test ./plugin/... -count=1`.
- Red step: the flag is unknown.
- Depends on: C-pub (shape); P2 (both write `run.go` and the skill: the order is the file).
- Commit: `feat(cli): run --publication-from hands an upstream version in (D4877)`.
- Reviewer tier: standard.

### H2: the version in the environment
- Acceptance: each `PublicationInputs` entry sets `PublicationEnvName(name)=version` in the environment of setup, `build`, every `test` shard (`ShardEnv`), `lint`, `fix` and the agent (`agent.BuildEnv`), and the prompt carries one line per input (D4877 amended).
- Files: `internal/runner/runner.go`, `internal/runner/prompts.go`, `internal/runner/publication_env_test.go` (new).
- Interfaces: consumes C-pub's `PublicationInputs` and `PublicationEnvName`.
- Tests: `TestPublicationEnv*`, one per target named above, and `TestPublicationPromptLine`.
- Command: `go test ./internal/runner/ -run 'PublicationEnv' -count=1`.
- Red step: a task with an input leaves the variable unset.
- Depends on: C-pub (shape); P3 (both write `runner.go`: the file).
- Commit: `feat(runner): an upstream publication's version reaches the agent and the commands`.
- Reviewer tier: standard.

### H3: an item takes a publication
- Acceptance: `Spec`/`SpecOf` carry `publications_from`; `prepare` turns each entry into a `PublicationInputs` entry from the upstream's newest run record, and refuses a `publish` name the workflow does not declare (P2's check); the resident fence compares the stored `PublicationInputs` with what `prepare` resolves (F20); IC2's rule already holds the item until the name is `published` or `reused`.
- Files: `internal/orchestrator/launch.go`, `internal/cli/orchestrator_launcher.go`, `internal/cli/orchestrator_launcher_publication_test.go` (new).
- Interfaces: consumes IC1's field and C-pub.
- Tests: `TestLauncherPublicationsFrom*`, `TestResidentFenceRefusesForeignInputs`, `TestLauncherRefusesUndeclaredPublish`.
- Command: `go test ./internal/cli/ -run 'LauncherPublicationsFrom' -count=1`.
- Red step: an item with `publications_from` launches with no input.
- Depends on: IC3 (both write `orchestrator_launcher.go` and `launch.go`: the file), P2 (its name check), C-pub.
- Commit: `feat(orchestrator): an item takes its upstream's publication (D4878)`.
- Reviewer tier: standard.

## Integration and documents

### I-pub: end to end
- Acceptance: a hermetic test launches A with `--publish` (an `echo` build and version), reads its record, launches B with `--publication-from`, and sees the variable in B's command environment; an orchestrator state with A and B (`publications_from` and `@item`) unlocks B at A's `review` and launches it with both the pinned context and the input.
- Files: `internal/cli/publication_e2e_test.go` (new), `internal/cli/orchestrator_item_context_e2e_test.go` (new).
- Interfaces: wires C-pub's two sides.
- Tests: `TestPublicationEndToEnd`, `TestItemContextEndToEnd`.
- Command: `go test ./internal/cli/ -run 'PublicationEndToEnd|ItemContextEndToEnd' -count=1`.
- Red step: fails until P2, P3, H1, H2, IC2, IC3, H3 are in.
- Depends on: C-pub, P2, P3, P4, H1, H2, H3, IC2, IC3.
- Commit: `test: publication and item-context end to end`.
- Reviewer tier: standard.

### D1: documents
- Acceptance: `SECURITY.md` and `website/content/security.md` add the publication residual (F10, F17, D4875, D4881) beside D4061's item, saying an unfenced cloud agent can fetch the publication's secret itself; `docs/upstream-handoff/usage.md` (new) shows a workflow's `publications`, `--publish`, `--publication-from` and an item with `@item:`, in neutral names; `plugin/skills/orchestrator/SKILL.md` names the three item fields; `go test ./internal/cli/ -run Docs` and `website` `npm run check` pass.
- Files: `SECURITY.md`, `website/content/security.md`, `docs/upstream-handoff/usage.md` (new), `docs/upstream-handoff/README.md`, `plugin/skills/orchestrator/SKILL.md`.
- Tests: the Docs filter, the website check, the plugin test.
- Command: `go test ./internal/cli/ -run Docs -count=1 && go test ./plugin/... -count=1 && (cd website && npm run check)`.
- Red step: none (documents).
- Depends on: P3, H1, H2, H3, IC2, IC3 (it documents their behaviour).
- Commit: `docs(upstream-handoff): usage and the publication residual`.
- Reviewer tier: opus, independent review (`SECURITY.md`).

## Parallel execution

| Level | Tasks | Why together |
| --- | --- | --- |
| L0 | C-pub, IC1, P1 | no dependencies, no shared file |
| L1 | IC2, IC3, P2, P3, P4 | each needs only an L0 interface; no shared file |
| L2 | H1, H2, H3 | each follows an L1 writer of the same file (`run.go`, `runner.go`, `orchestrator_launcher.go`) |
| L3 | I-pub, D1 | I-pub wires both slices; D1 documents the L1 and L2 behaviour; no shared file |

**Critical path:** C-pub, P2, H1, D1 by task count (the read's path; P3, the heaviest task, runs beside P2 at L1), then the owner's Checks 1570 and 1571. Before the pass it was six tasks, weight 9; after it, four tasks, weight 6 (`fugaro plan graph`: 6 edges broken, 15 kept, 3 tasks added).

### Shared files

| File | Writers, by level |
| --- | --- |
| `internal/cli/run.go` | P2 (L1), H1 (L2) |
| `plugin/skills/working/SKILL.md` | P2 (L1), H1 (L2) |
| `internal/runner/runner.go` | P3 (L1), H2 (L2) |
| `internal/cli/orchestrator_launcher.go` | IC3 (L1), H3 (L2) |
| `internal/orchestrator/launch.go` | IC3 (L1), H3 (L2) |
| `internal/runner/prompts.go` | H2 (L2) |
| `internal/cli/orchestrator_run.go` | IC2 (L1) |
| `docs/upstream-handoff/README.md` | D1 (L3) |

No level holds two writers of one file. C-pub's files belong to C-pub alone.

## The dependencies broken and kept

Decoupling is on (`planning.decoupling` = true; rigor `pro`).

- **Broken by C-pub.** P2, P4, H1, H3 and IC2 need P3's record or task field as shapes only, and H2 needs H1's inputs as a shape only. Without C-pub they wait on P3, the heaviest task; with it they wait on a one-patch contract, and P3 builds against the same types as the producer. I-pub re-joins all six edges.
- **Kept, with the reason.** P2 and P3 on P1: P1 is small and real (the config type and its validation), a contract would duplicate it. IC2 and IC3 on IC1: the same. H1 on P2, H2 on P3, H3 on IC3: one file each, the order is the file. H3 on P2: it reuses P2's name check (behaviour). I-pub on all its sides (it wires them); D1 on the tasks whose behaviour it documents (the graph refuses a wait on an integration task).

## Contract changes anticipated

If P3 finds the record needs a field (for example the registry's answer), `R-pub` amends `publication-contract.md` and the types; it reaches P4, H1, H3 and IC2, and a launched one is reached by a follow-up run naming `docs/upstream-handoff/publication-contract.md` by path.

## Checks the plan takes

Block reserved: Checks 1570 to 1574.

| Check | What | Who |
| --- | --- | --- |
| 1570 | A sandbox repository publishes a prerelease to a sandbox registry with a prerelease-only deploy user; a follow-up on the same commit records `reused`; a downstream `--publication-from` run reads the version | the owner |
| 1571 | Two orchestrator items, B with `@item:a` and `publications_from`, start in order on the live daemon; closing A's PR unmerged blocks a queued B, and gives a launched B one decision | the owner |
| 1572 | U3: a pushed commit stays fetchable after a force-push while its PR is open, on GitHub and Bitbucket | the owner |

## After-deploy steps

None beyond `fugaro update`. The orchestrator state moves to schema 6 the first time a binary of this release reads it (`Migrate`), and an older binary refuses a schema-6 node, as on every state bump; `update` deploys the daemon of the same release. A publication's secrets are admitted like any workflow secret (`workflow_secrets.<name>.allow_data_to`); the registry's egress host is on the catalog entry's `egress` list. Each slice's release note says so.

## Considered and declined

- Fugaro publishing nothing, the team's CI publishing from A's branch (D4870 chose the runner).
- A per-publication `protect:` glob refusing a publish when build files changed (D4875).
- `--publish` only when given again on a follow-up (D4880).
- A separate `depends_on` condition for a ready unlock (D4871).
- Re-pinning or following up B when A's branch moves (D4872).
- Build scripts that treat "already exists" as success as the only answer to a re-run (D4874).
