# Upstream hand-off: reconciliation

Reconciles [spec.md](spec.md) (issues #6142 and #6154, owner: paulkore, 2026-12-21) against `origin/main` at `924775ae13`, checked 2026-12-22. **Where this disagrees with `spec.md`, it wins.**

## Capability map (approved 2026-12-22)

| Module | Responsibility | Depends on |
| --- | --- | --- |
| `item-context` | #6142: a work item's `context` list; `@item:<id>` resolved from the upstream item's run record; an `@item` edge unlocks at `review`; a dead upstream blocks the dependent for a person | none |
| `publications` | #6154 points 1, 2, 4–7: a workflow or profile declares what it publishes; the runner builds and publishes after the final verify, with secrets fetched for that step only; the run record holds each name | none |
| `publication-handoff` | #6154 point 3: a downstream launch takes a recorded version (`--publication-from`, or an item's `publications_from`) into its task text and environment | `publications` (record shape), `item-context` (the `review` unlock) |

Build order: `item-context` and `publications` side by side, then `publication-handoff`.

## Assumptions

- A1. "A's run ended `ready`" is the item phase `review`: `foldPhase` (`internal/orchestrator/runview.go`) moves an item whose run succeeded with a pull request there, and a succeeded run is one that left a ready pull request (`runstore.StatusSucceeded`).
- A2. A publication's registry is reached by host name and is on the job's catalog entry's `egress` list (fence-egress A2, R7). Fugaro adds no registry host of its own.
- A3. The registry side is the operator's: a deploy user for a prerelease repository only, with redeploy off (spec point 1). Fugaro neither creates nor checks it.
- A4. `version` derives the version from the commit alone, so it needs no build output and no secret (spec's example: date, time and short SHA of the commit).
- A5. Publications are an outcome of a coding run only. A review run, an artifact-mode run and a change-set member publish nothing.

## Spec concepts and what exists

| Spec concept | What the repository has |
| --- | --- |
| `--context owner/name@ref`, pinned at launch | `pinContextRefs`, `resolveContextRef` (`internal/cli/context_ref.go`); the task keeps `owner/name@<40 hex>` (`task.ContextEntryProblem`, D4250, D4251) |
| Context checkout in the run | `cloneContexts` (`internal/runner/context_repos.go`), a sibling of the workdir, push disabled; the PR's `Context:` footer (D4258) |
| "A ended ready" | Item phase `review` (`orchestrator.PhaseReview`, D2705) |
| A's branch and commit, known after launch | The run record's `Branch`, `PushedHead`, `PR` (`internal/runstore`) |
| "Goes to a person" | Phase `blocked` with a `note` (`blockCycles`, `internal/orchestrator/tick.go`) and a decision (`askPerson`) |
| Fetching a secret later than bootstrap | `fetchMissingWorkflowSecrets` (`internal/runner/workflowsecrets.go`), admitted by `workflow_secrets.<name>.allow_data_to` |
| A runner command with a network under the fence | `childFence` with the catalog entry's `egress` list (`internal/runner/isolation.go`, fence-egress 11/11) |
| A run's output resolved into another run's task | `--review-run` (`internal/cli/run.go`, `reviewFindings`): resolved by the launcher, written into the task text |
| Linked repositories in one change | `--change-set` (EE): siblings run side by side, none builds against another's branch. Not this |

## Findings

- **F1 (Rule).** #6154 is the declined "build the upstream once" (`docs/cross-repo-context/reconciliation.md`, Scope). *Consequence:* D4870 reopens it.
- **F2 (Rule).** #6142's "start B when A is ready" reverses D2705 (`docs/orchestrator-graph-estimates/reconciliation.md`): a dependent starts only on a merge. *Consequence:* D4871 amends it for `@item` and `publications_from` edges only; `depends_on` alone stays merge-gated.
- **F3 (Exists).** The daemon can resolve `@item:<id>` from A's run record (`PushedHead`), with no `git ls-remote` and no git credentials of its own. *Consequence:* an `@item` entry is resolved from the record and never through `resolveContextRef`; a bare or `@ref` entry on an item still resolves as `--context` does.
- **F4 (Gap).** After a squash merge and a branch delete, A's pushed commit is reachable from no branch, and `cloneContexts` clones branches and then checks out the commit. *Consequence:* D4876.
- **F5 (Rule).** The resident fence in `internal/cli/orchestrator_launcher.go` refuses a stored task with `ContextRepos`: "a field no item can express is a field no approval covers". *Consequence:* once the item carries `context`, the fence compares the task's entries with the item's resolved ones instead of refusing them.
- **F6 (Exists).** The daemon's launch goes through `freshLaunchGates`, whose first gate is `contextReposRefusal`. *Consequence:* an item's context is admitted exactly as a typed `--context`; nothing new.
- **F7 (Rule).** The orchestrator state and patch decode strictly (`decodeStrict`, `additionalProperties: false`), and `SpecDigest` digests every non-bookkeeping field. *Consequence:* `context`, `publish` and `publications_from` move `SchemaVersion` 5 → 6 with a `Migrate` step that re-digests existing items (the `redigestV4` pattern), so no approval is revoked by the bump.
- **F8 (Gap).** Today a `cancelled` dependency counts as done (`Phase.Done`). *Consequence:* for an `@item` or `publications_from` edge it is a dead upstream (D4872); a plain `depends_on` edge is unchanged.
- **F9 (Gap).** Nothing watches a dependency that never finishes: the dependent stays `queued`. *Consequence:* D4872 blocks the dependent of a dead upstream; a moved branch is not acted on.
- **F10 (Wrong).** The spec puts the agent's write-credential risk only on the agent session. The publish step runs the checkout's own build files, which the agent may have edited, with the secret and egress to the allowed hosts. A process the agent left behind outside the fence sits in the parent PID namespace and can read the publish command's `/proc`. SECURITY.md's D4061 item names the same shape for `warm`. *Consequence:* D4875, D4881.
- **F11 (Exists).** `fugaro.yaml` is read from the base branch (SECURITY.md, "A follow-up's configuration can be stale"), so the agent cannot rewrite the `build` and `version` lists; it can rewrite the scripts they call (F10).
- **F12 (Rule).** "artifact" is taken: the run record's `artifacts`, recipes' `mode: artifact`, `--attach`, `fugaro artifacts`. "package" clashes with `--verify-packages`. *Consequence:* D4873.
- **F13 (Gap).** `--env` reaches test shards only, never the agent, build or lint. *Consequence:* D4877 sets the version in the agent's environment and every runner command's environment.
- **F14 (Exists; amended after review).** Finalize pushes, saves `PushedHead`, calls `ensurePR`, records the outcome, then calls `settlePR` (`internal/runner/runner.go`); `ready` can still turn draft between `ensurePR` and the recorded outcome, and a follow-up or an early-draft run passes `ensurePR` no body. *Consequence:* the publish step runs after the outcome `ready` is recorded and before `settlePR`, and the versions go in the run report, not the PR body (spec point 5).
- **F15 (Gap).** The spec names no place for an orchestrator item to ask for a publish. *Consequence:* resolution R4.
- **F17 (Gap, found by review).** An unfenced cloud agent keeps the metadata server and so the job's token (SECURITY.md, `mise install` item); the credentials service serves a secret to the verified job, so that agent can fetch a publication's secret during its own session. *Consequence:* D4875 amended.
- **F18 (Wrong, found by review).** The resident fence compares the item's brief with the stored task's text (`internal/cli/orchestrator_launcher.go`), so a task-text line per input would make the daemon refuse its own re-issue. *Consequence:* D4877 amended.
- **F19 (Wrong, found by review).** The task decodes strictly (`task.Parse`, `DisallowUnknownFields`): a runner older than P0 refuses a task with `publish` or `publication_inputs` at bootstrap. *Consequence:* as D4254 chose for context pins, that loud refusal stands and no launcher gate is added (CLAUDE.md: a gate only where an old reader would be silently wrong).
- **F20 (Gap, found by review).** The resident fence refuses listed fields when present; new task fields pass it unexamined unless listed. *Consequence:* P0 adds both fields to the fence's presence list, so it fails closed from the first task; IC3 and H3 then replace those entries with comparisons against the intent.
- **F21 (Gap, found by review).** A ladder rebase is another run that force-pushes A's branch, and `contextCloneAt` makes a blobless `--single-branch` clone of the default branch, so a commit on A's branch arrives only through git's on-demand fetch by commit ID, which works only while the host still serves it (U3). *Consequence:* one read (`upstreamRecord`, IC2) gives the newest record of A's repository naming A's pull request in A's chain whose status is succeeded with the outcome `ready` (an in-flight or draft follow-up is skipped); `Starter.begin` pins from it and stores the pins on the intent before the commit, so both launch paths and the fence use the same values. A B pinned before a rebase and retried after the host dropped the commit fails at clone naming it, and reaches a person by the ordinary failed path (D4872 keeps the pin).
- **F16 (Exists).** A workflow and a project profile both carry `commands` and `secrets` (`config.Workflow`, `config.Profile`). *Consequence:* R1.

## Decisions

| # | Question | Recommendation | Answer (2026-12-22) |
| --- | --- | --- | --- |
| D4870 | Who publishes | Fugaro publishes nothing: the team's CI publishes from A's branch, and B derives the version from the pinned context | **The runner publishes, as in the issue**: reopens F1. *Not the recommendation.* |
| D4871 | When B may start on A's unmerged work | Only `@item` edges unlock at `review`; plain `depends_on` stays merge-gated | As recommended. `publications_from` edges join it (D4878). |
| D4872 | A moves or dies after B launched | B keeps its pin; if A's PR closes unmerged or A is cancelled, B goes to a person; a moved branch is not acted on | As recommended. A launched B gets a note and one decision and keeps the phase its run gives it, so its run's outcome still folds into it; a queued B moves to `blocked` with the note and the decision. |
| D4873 | Names | `publications:`, `fugaro run --publish <name>`, `--publication-from <run>:<name>`, record field `publications` | As recommended. |
| D4874 | Same commit, same version | The runner runs `version` first and skips `build` when this run's chain already recorded that version for that commit (recorded `reused`) | As recommended. |
| D4875 | Agent-written build code with the write secret | Accept and document in SECURITY.md; refuse a publish (recorded `failed`) when the run's agent ran unfenced; document a prerelease-only deploy user | As recommended, scoped by D4881. **Amended after review (F17):** an unfenced cloud agent can fetch the secret itself, so the refusal keeps it from being used by the runner's publish, not from the agent; `SECURITY.md` says so. Confirmed by the owner 2026-12-22. |
| D4876 | `@item:a` when A is already `done` | The upstream's default-branch head at launch, as a bare `owner/name` entry is | As recommended. **Reworded after review:** a bare entry is not pinned at launch; the run clones the default branch's head when it starts, as `--context owner/name` does. |
| D4877 | Where the downstream version shows | `FUGARO_PUBLICATION_<NAME>_VERSION` in the agent's and every runner command's environment, plus one line in the task text | As recommended. **Amended after review (F18):** the line goes in the prompt, written by the runner from `publication_inputs`; the task text stays the item's brief. Confirmed by the owner 2026-12-22. |
| D4878 | How an item takes a publication | `publications_from: ["<item>:<name>"]`, unlocking at A's `review` once A's record shows the name `published` or `reused`; a `failed` publication blocks B as D4872 does | As recommended. |
| D4879 | `--publish` on a local run (`fugaro exec`) | Cloud runs only | **Allowed locally**, with the local environment's secrets. *Not the recommendation.* |
| D4880 | Follow-ups | `--publish` carries through the chain, so a ladder or stalled follow-up publishes its new head | As recommended. Amends spec point 2. **Amended after review (U4):** the daemon builds no follow-up task in production today, so the carry is `followup.go`'s; a daemon follow-up path added later carries it the same way. Confirmed by the owner 2026-12-22. |
| D4881 | Open tension D4875 × D4879 | The fenced-agent rule applies to cloud runs only; a local run publishes on the person's own machine (D149's trust model) | As recommended. |

## Resolutions

- **R1.** `publications` is a list under a workflow or a profile, merged the way `commands` is. Each entry: `names` (at least one, each in one entry only, `[a-z0-9-]`), `build` and `version` (non-empty command lists), `secrets` (a list of `{name, env, file}`, as a workflow's `secrets`). `fugaro validate` refuses a duplicate name, a publication secret that a `secrets` list also gives the agent (the same `name` in any workflow, or the same `env` in its own; `file` makes no difference), checked on the merged config and across all of a project layer's profiles (one profile's publication secret is in no profile's `secrets`), and a model provider's key name. Owner ruling 2026-12-22.
- **R2.** Spec point 4 stands except its order (D4874 runs `version` before `build`): the version is the last non-empty stdout line of the last `version` command, trimmed, matching `^[0-9A-Za-z][0-9A-Za-z.+_-]{0,127}$`; anything else fails the entry.
- **R3.** Spec point 5 stands: a failed publish never changes the outcome. The run record holds `publications.<name>: {version, commit, published_at, status, reason}` with `status` in `published`, `reused` and `failed`, and `reason` a redacted runner sentence; `runs show --json` and `result.json` add the field (a new field, so no version bump); the run report gets one line per name (F14).
- **R4.** An item carries `publish: [<name>]`, copied into the launch as `--publish` is; with D4880 it carries through the item's follow-ups.
- **R5.** Accepted edge: `settlePR` can still find the pull request gone and end the run unchanged after a publish; the record keeps the publication. Order inside finalize: the outcome `ready` is recorded (F14), `version` runs (no secrets, `childFence`), then D4874's skip, then the late secret fetch into the `build` commands' environment only, then `build` under `childFence` with the catalog `egress`, then `settlePR`. A run whose outcome is not `ready` publishes nothing (spec point 2).
- **R6.** A `publication-from` that names a run whose record does not show the name `published` or `reused` is refused at launch, naming the run and the status.

## Open tensions and items

None. D4881 settled the one tension.

## UNVERIFIED

- U1. Whether a fenced agent's leftover processes always die with its stage (the fence's PID namespace ending with its init). Settles with a runner test that backgrounds a `setsid` sleeper in a fenced stage; task P3 adds it.
- U2. Whether the console or the mobile app reads the orchestrator state strictly enough to refuse schema 6. A grep of `console/src` and `shared/` for the state's schema version settles it; `item-context`'s schema task checks it.
- U4. Resolved in review: neither `LadderLauncher` nor `StalledLauncher` has a production implementer, so the daemon builds no follow-up task today (D4880 amended).
- U3. Whether GitHub and Bitbucket serve, by commit ID, a commit that a force-push left on no branch while its pull request is open (F21). Check 1572 settles it (owner's choice, 2026-12-22), before IC3 lands.
- U5. Whether the finalize reserve fits a `build` that publishes. P3 measures it against the sandbox repository's build in Check 1570 and names the timeout the step runs under.
