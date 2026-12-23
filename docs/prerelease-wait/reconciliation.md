# Waiting on an upstream release: reconciliation

Reconciles [spec.md](spec.md) (issue #6160, owner: paulkore) against `origin/main` at `75711599c8`, checked 2026-12-23. **Where this disagrees with `spec.md`, it wins.** It builds on [docs/upstream-handoff](../upstream-handoff/reconciliation.md) (D4870–D4881), whose names it keeps: a *publication*, not an artifact (D4873).

## Capability map (approved 2026-12-23)

| Module | Responsibility | Depends on |
| --- | --- | --- |
| `waits-on` | Spec points 1 and 2: the run record and the pull request name the upstream a run builds on; the agent is told the pin is intentional; nothing lands while the upstream pull request is open; the usage doc says how a team keeps its prerelease gate out of a run | none |
| `daemon-followup` | The prerequisite spec point 3 needs: a production launcher for a follow-up on an item's own pull request (the seam the stalled step defines and nothing implements) | none |
| `release-bump` | Spec point 3: a `released` command list on the publications entry; once the upstream merges, the daemon starts the downstream item's bump, which reads the released version and replaces the pin | `waits-on` (the input's repo and PR), `daemon-followup` (the launch) |

Build order: `waits-on` and `daemon-followup` side by side, then `release-bump`.

## Assumptions

- A1. "Prerelease" is the team's word. Fugaro knows a run took a publication from an upstream run whose pull request may be unmerged; it never reads the version string for meaning (R2 of upstream-handoff validates its characters only).
- A2. A run's upstream is open, merged or closed as its host reports it now. The record states what the run built on; whether that upstream has since merged is read live by whoever needs it.
- A3. The upstream's default branch holds its reviewed `fugaro.yaml` and the scripts its `released` list calls (F11 of upstream-handoff: config is read from the base branch).
- A4. The registry the `released` commands query is on the downstream job's catalog `egress`, since the downstream already resolves the dependency from it (upstream-handoff A2).
- A5. Spec point 3 is orchestrator-only: a run launched with `--publication-from` by hand gets points 1 and 2 and no bump (nothing watches its upstream).

## Spec concepts and what exists

| Spec concept | What the repository has |
| --- | --- |
| "consumes an artifact through `--artifact-from`" | `--publication-from <run>:<name>` (`publicationInputs`, `internal/cli/publication_from.go`); an item's `publications_from`, pinned by `Starter.pins` (`internal/orchestrator/launch.go`) |
| "knows where it came from" | `task.PublicationInput` is `{name, version, run}` only; `orchestrator.PublicationInput` the same. No repo, no PR (F1) |
| The status section of the PR | `finalSection` and `sectionLines` (`internal/runner/prflow.go`); the footer `withFixes` appends `contextFooter` (`internal/runner/context_repos.go`) |
| "Tell the agent" | One prompt line per input (`internal/runner/prompts.go`): "Where this task depends on it, use exactly that version." |
| `waits_on` in `runs show --json` | `runsShowDoc` (`internal/cli/runs_show.go`) and `runstore.Record`; nothing names an upstream |
| "When the upstream pull request merges" | The merge read (`mergeOp`, `internal/orchestrator/mergeread.go`) moves an item in `review` to `done` on a merge, every `mergeReadEvery` (60s) per repository; no hook fires on the change |
| "the orchestrator queues a follow-up on the downstream pull request" | `newItemOp` (`internal/orchestrator/tick.go`) files items, but an item has no field naming a pull request to follow. The only follow-up route is the item's own next attempt: `StalledLauncher` (`internal/orchestrator/stalled_tick.go`), unimplemented (F3) |
| A version handed to a run | `FUGARO_PUBLICATION_<NAME>_VERSION` (`runstore.PublicationEnvName`) in every stage and command, and the prompt line |
| Running a repository command with egress before the agent | Nothing: bootstrap runs `mise` through its own fence, services and cache warm-up; the publish step (`publishCommand`, `internal/runner/publish.go`) runs only after the outcome |
| Cloning another repository's default branch | A bare `--context owner/name` entry, cloned at `HEAD` by `cloneContexts` into `ContextRepoDir`; admitted by `allow_repos` |

## Findings

- **F1 (Gap).** `PublicationInput` carries no repository and no pull request: `publicationInputs` resolves the upstream's slug and record, then drops both. *Consequence:* D4922.
- **F2 (Wrong).** The spec's "draft that reads like a real failure" assumes Fugaro can tell a prerelease gate's failure from any other. `Decide` (`internal/runner/outcome.go`) knows only that the final verify failed. *Consequence:* Fugaro never reclassifies an outcome (owner's direction, 2026-12-23); R4 documents how the repository keeps the gate out of a run.
- **F3 (Gap).** No production code implements `StalledLauncher`, `StalledLander` or `LadderLauncher`; `Tick.Stalled` says "No production caller sets it yet". The daemon cannot start a follow-up today. *Consequence:* module `daemon-followup`.
- **F4 (Rule).** The resident fence (`residentRunIsTheItems`, `internal/cli/orchestrator_launcher.go`) refuses a stored task that has `Branch`, `PR` or `PreviousRun`, so a CLI-shaped follow-up fails it. *Consequence:* `daemon-followup` adds the fence's own branch for a follow-up, bound to the item's intent and the pull request the daemon read.
- **F5 (Gap).** The stalled step's follow-up is `unpinned` ("a follow-up's task carries no context", `Starter` in `internal/orchestrator/launch.go`), but a bump needs the upstream as a context entry and its publication inputs. *Consequence:* the bump's intent records both, and the fence compares them (R6).
- **F6 (Exists).** The CLI follow-up already carries `publish` and `publication_inputs` through a chain (`publishOf`, `inputsOf`, `internal/cli/followup.go`, D4880). *Consequence:* a follow-up of a downstream run keeps its `waits_on` with no new code there.
- **F7 (Gap).** The daemon never merges in production: `orchestratorTriage.Merge` returns `ErrTriageUncorroborated`, and the stalled and rung-3 landers are unwired. *Consequence:* D4923.
- **F8 (Rule).** The five pull-request states (CLAUDE.md) read the last run's outcome. A bump try that ends because the release is not out yet would turn a `ready` pull request `stalled`. *Consequence:* R7, and CLAUDE.md's pull-request paragraph and the `working` skill name the new outcome beside `reviewed`.
- **F9 (Gap).** No `timeouts` key bounds anything before the agent; `config.Timeouts` has `total`, `finalize_reserve`, `stage`, `verify` and `render`. *Consequence:* D4921 keeps the check short instead, under a fixed cap (R5).
- **F10 (Rule).** The task decodes strictly, and so does the orchestrator state (`SchemaVersion = 6`, `Migrate` in `internal/orchestrator/state.go`). *Consequence:* new task fields are refused loudly by an older runner, as upstream-handoff F19 accepted; the state moves to 7 with a migration step.
- **F11 (Exists).** The console's decoders skip unknown keys (`console/src/shared/schema.ts`); `RECORD_KEYS` is pinned to the Go struct by `schema.test.ts`. *Consequence:* the console task adds the new record keys to the pin.
- **F12 (Gap).** The `released` commands live in the upstream's `fugaro.yaml`, but the bump runs in the downstream's job and reads only its own config. *Consequence:* R3.
- **F13 (Gap).** Running the upstream's scripts in the downstream's job is a new reach: code from another repository, run with the downstream's egress. *Consequence:* R3 bounds it (default branch, `childFence`, no secret) and `SECURITY.md` says so.

## Decisions

| # | Question | Recommendation | Answer (2026-12-23) |
| --- | --- | --- | --- |
| D4920 | How the daemon starts the bump | The downstream item's own next attempt on its pull request, under its existing approval, as the stalled step does | As recommended. The spec's "queues (unapproved)" is dropped: an item cannot name a pull request to follow (F3). |
| D4921 | How long the bump waits for the release | `timeouts.release_wait` (30m), then halt to a person | **Halt fast, the daemon retries.** *Not the recommendation.* One short check; a release not out yet ends the try and the daemon launches it again later (D4924). |
| D4922 | Where `waits_on` gets the upstream repo and PR | The launcher writes `repo` and `pr` into the publication input | As recommended. An older runner refuses the task (F10); the state moves 6 → 7. |
| D4923 | Where "no landing while the upstream is open" is enforced | The `landing` skill now, and one shared predicate in the daemon's landing rules (stalled decision, triage gate, rung-3 gate) | As recommended. |
| D4924 | Retry cadence and cap (follows D4921) | Every 15 minutes, at most 8 tries, then the item goes to a person with a note naming the release | As recommended. |
| D4925 | Do bump tries count against the item's attempts (`stalled.MaxAttempts`) | No; D4924's cap bounds them | As recommended. |
| D4926 | The upstream declares no `released` | The bump still runs; its prompt asks the agent to find the released version in the registry | As recommended. One try, no retry. |

The owner's direction of 2026-12-23, before reconciling, settles the rest: `waits_on` comes from the inputs and never from the version string; the pull request stays in the five states (`ready` with `waits_on`), with no sixth; the prompt forbids changing the pin; the bump's `released` check runs in the bump run, not in the daemon and not pushed by the team's CI.

## Resolutions

- **R1. `waits_on`.** `task.PublicationInput` and `orchestrator.PublicationInput` gain `repo` (canonical `owner/name`) and `pr` (number, 0 when the upstream run left none). `publicationInputs` and `Starter.pins` fill them from the upstream record they already read. The runner writes `waits_on: [{repo, pr, publication, version, run}]` on the record for every input with a `pr`; `runs show --json` shows it; the PR footer gets one line per entry beside `Context:`, `Waits on: owner/name#N (publication <name> <version>)`. It is what the run built on, not a live state (A2). A new field, so no format version bump.
- **R2. The prompt.** The input line adds: "Never change this version or work around a check that refuses it; it is replaced once the upstream is released."
- **R3. `released`.** A publications entry may carry `released`, a non-empty command list whose last command prints the released version on its last non-empty stdout line, or prints nothing while there is none. The bump task carries the upstream as a bare context entry; the runner reads the upstream's `fugaro.yaml` from that checkout, takes the one `released` list among its workflows and profiles whose entry names the publication (none: D4926; two that differ: the try fails naming both), and runs it with the context checkout as its directory, under `childFence` with the catalog `egress`, with no secret, `FUGARO_PUBLICATION_<NAME>_VERSION` set to the pinned version, and `FUGARO_PUBLICATION_<NAME>_COMMIT` set to the upstream pull request's merge commit. Output is checked as R2 of upstream-handoff checks `version`. `fugaro validate` checks the list as it checks `build` and `version`.
- **R4. The prerelease gate.** `docs/upstream-handoff/usage.md` gets one paragraph: a check that refuses a prerelease dependency stays the merge gate on the host; to keep it out of a run, leave it out of the workflow's `test`, or have it skip when `FUGARO_PUBLICATION_<NAME>_VERSION` is set. Fugaro does not change an outcome for it (F2).
- **R5. The bump try.** After bootstrap and before the first agent stage, the runner runs `released` once, capped at 2 minutes. A version: it replaces the input's version in the environment and the prompt ("the upstream released `<name>` as `<v>`; replace the pin `<old>` with it"), and the run goes on as a follow-up. Nothing printed: the run ends with outcome `release_pending`, before any write to the pull request. A failed or invalid command: the run halts naming it, and the item goes to a person.
- **R6. The trigger.** On the cycle a merge read moves an upstream item to `done`, every item whose `publications_from` names it, in `review` with an open pull request, gets a bump: a follow-up on its pull request (D4920) whose intent records the upstream context entry and the inputs, compared by the fence (F4, F5). The item keeps `bump: {tries, next_at}` in the state; a `release_pending` try sets `next_at` 15 minutes on; the eighth such try blocks the item with a note (D4924). Bump tries are not counted by `stalled.Decide` (D4925). A downstream already merged or closed gets nothing.
- **R7. `release_pending` changes nothing.** The five-state reading (`markPRStates`, `prVerdict`, `internal/cli/runs_prstate.go`) and `stalled.Decide` skip a run with outcome `release_pending`, as they skip `reviewed`. CLAUDE.md's pull-request paragraph and the `working` skill say so.
- **R8. The landing fence.** One predicate, "every `waits_on` entry's pull request is merged", read live from the host. The `landing` skill checks it before landing and stops naming the open upstream; `stalled.Decide`, the triage merge gate and `BeyondSeams.land` take it as a refusal reason, so each holds once it is wired (D4923).

## Open tensions and items

None.

## UNVERIFIED

- U1. Whether a pull request host reports the merge commit for a squash merge in the read the merge read already makes (`MergeWaitReader`), for R3's `FUGARO_PUBLICATION_<NAME>_COMMIT`. A read of `gitprov`'s pull request state for GitHub and Bitbucket settles it; `release-bump`'s trigger task checks it, and without it the variable is left unset.
- U2. Whether every image a downstream uses can run the upstream's `released` scripts (a different language toolchain). Check 1600 runs a Maven upstream and an npm downstream; until then the usage doc says `released` should need only a shell and an HTTP client.
