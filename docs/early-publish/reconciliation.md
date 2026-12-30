# Early publish: reconciliation

Reconciles [spec.md](spec.md) (issue #7370, owner: paulkore, 2026-12-29) against `origin/main` at `d6ebbcbf39`, checked 2026-12-29. **Where this disagrees with `spec.md`, it wins.** It builds on [docs/upstream-handoff](../upstream-handoff/reconciliation.md) (D4870–D4881) and [docs/prerelease-wait](../prerelease-wait/reconciliation.md) (D4940–D4955). One capability, so no capability map.

**Done looks like:** an upstream run publishes a version while its agent is still working; a downstream run launched by hand or by the daemon starts on it before the upstream run ends; nothing changes for a publication that does not set `publish_at`. **It fails even if it works** when a downstream can land on a version whose upstream never merged, or when a failed early publish changes a run's outcome.

## Assumptions

- A1. The time to save is the upstream's first run. A follow-up starts from an API that has already settled once.
- A2. `version` derives the version from the commit alone (upstream-handoff A4), so two commits give two versions.
- A3. The registry side is the operator's: a prerelease-only deploy user, redeploy off (upstream-handoff A3).
- A4. The name "publications" stays until #7355 is decided. `publish_at` and `publish.json` hold under either name.

## Spec concepts and what exists

| Spec concept | What the repository has |
| --- | --- |
| "The checkpoint poll already pushes the agent's commits" | `checkpointTick`, `checkpointPush` (`internal/runner/checkpoint.go`): every 10 s, first runs only (`checkpointsOn`), with the secret scan, the workflow guard and the read-only paths check |
| "The agent hands things to the runner through files" | `pr.md`, and `discovered.json` read strictly from the state directory outside the checkout (`readDiscovered`, `internal/runner/discovered.go`) |
| Running `version` and `build` | `publishEntry`, `publicationVersion`, `buildPublication` (`internal/runner/publish.go`), once, in `r.d.WorkDir`, after the outcome |
| "A separate checkout of that commit" | `Repo.Worktree` (`internal/gitops/gitops.go`), which fetches from origin first |
| "Superseded" | Nothing names it. `waits_on` holds the version a downstream used (`runstore.WaitsOn`) |
| "Keeps it from landing" | The landing skill and the daemon refuse an unmerged or unbumped upstream (D4943), then the bump moves the pin to the released version (D4940) |
| The daemon's unlock | `dependenciesMet` (`internal/orchestrator/intent.go`) wants the upstream in `review` or `done`; `upstreamRecord` (`internal/cli/orchestrator_run.go`) returns only a record that ended `ready` |

## Findings

- **F1 (Exists).** A downstream on a superseded version cannot land on it: `waits_on` holds it until the upstream merges, and the bump then re-tests it against the release. *Consequence:* spec points 1 and 2 need visibility, not a new fence (D5502).
- **F2 (Gap).** `waits_on` is written only for an input with a `pr` (prerelease-wait R1). A version taken before the upstream's pull request exists would carry no `pr`, and nothing would stop the downstream landing. *Consequence:* R3.
- **F3 (Gap).** `checkpointsOn` is false in a follow-up, and with `git.pr.checkpoints` off; with `git.pr.early_draft` off no pull request opens before the end. *Consequence:* D5503, R3.
- **F4 (Gap).** A stage's transcript redactor takes `r.secretList()` once, when the stage starts (`internal/runner/runner.go`, `agent.NewRedactor`). A secret fetched mid-stage would not be redacted from that stage's transcript. *Consequence:* R5.
- **F5 (Wrong).** Spec point 5 asks for the fence to be shown to hold. It holds for processes and environment (`childFence` gives `build` its own PID namespace and `/proc`), not for files: the fence keeps the filesystem, and the agent's fence has the same `egress`. A script the agent wrote can hand it the secret, and a `file: true` secret is a file the live agent can open. *Consequence:* D5501.
- **F6 (Gap).** The poll stops, and is waited for, the moment the agent returns (`startCheckpoints`), so a build run inside it would die with the stage and hold up every checkpoint push meanwhile. *Consequence:* R4.
- **F7 (Rule).** Mid-stage, the poll is the only writer of the run's record, and `governanceHalt` relies on that (`stopStageCheckpointer`). *Consequence:* a build writes no record; the poll, the stage boundary or finalize does (R4).
- **F8 (Rule).** `FindPublication` refuses a name recorded twice. *Consequence:* one entry per name, replaced in place (R6).
- **F9 (Gap).** `upstreamState` marks a downstream dead when its upstream's record has no usable publication, launched items included. An end publish that failed and overwrote a good early entry would send a running downstream to a person. *Consequence:* R6 keeps the good entry.
- **F10 (Gap).** `Repo.Worktree` fetches from origin and turns LFS filters off, and a fresh checkout holds none of the working tree's installed dependencies. *Consequence:* a local variant of it (R4); `build` must work from a clean checkout, and LFS files are pointers there. The usage doc says both.
- **F11 (Exists).** An agent stage with no fence is known before it starts (`publishUnfenced`; `mixedStages` is resolved at bootstrap). *Consequence:* D4875's refusal applies to an early publish unchanged.
- **F12 (Rule).** `fugaro.yaml` decodes strictly, so an older runner or CLI refuses `publish_at` loudly, as it did `released`. *Consequence:* no gate; the usage doc says to add it after `fugaro update`.
- **F13 (Exists).** `--publication-from` already reads any run's record, running or not (`publicationInputs`, `internal/cli/publication_from.go`). *Consequence:* a hand launch needs no change.
- **F14 (Gap).** `upstreamRecord` is one seam used by the cycle, `Starter.pins`, the bump and the resident pass. *Consequence:* it falls back to the running record, and each caller keeps its own rule (R7), rather than a second seam wired into each.
- **F15 (Gap).** `clearStateDir` removes the agent's files by name. *Consequence:* the request file joins the list, or a reused directory replays an old request.

- **F16 (Gap, found by review).** The poll's push refreshes the git credentials and reassigns `r.env` and `r.repo.Env` with no lock (`refreshForPush`), and `publishEnv`, `failPublication` and `buildPublication` read or write `r.env`, `r.rec` and `r.secretBuild`. *Consequence:* a build that only skips the record still races; R4's snapshot.
- **F17 (Gap, found by review).** `finalize` ends some runs before the publish step (a gate that ended the run, a closed pull request, an error), and `publish` returns at once unless the outcome is `ready`. *Consequence:* R4 collects on every ending.
- **F18 (Gap, found by review).** `dependenciesMet` sees phases and a wait key, never records, and `Plan` and `dependenciesDone` pass it no map. Admitting `running` there would read every running upstream as met. *Consequence:* R7's positive key.
- **F19 (Gap, found by review).** `upstreamRecord` skips a record with no pull request, and a killed run can leave its record at `running`, so "the newest running record" may be a dead first attempt's. *Consequence:* R7 reads the item's newest run only.
- **F20 (Gap, found by review).** `PublicationLines` prints no reason, and `publishCommand` words every expired context as the finalize reserve. *Consequence:* R6, R4.

## Decisions

| # | Question | Recommendation | Answer (2026-12-29) |
| --- | --- | --- | --- |
| D5500 | Which publish points to build | `on_request` and `ready` only: a brief can say "when you finish coding", which covers `implemented`, and `verified` saves only the review | As recommended. |
| D5501 | A publication with `secrets` under `on_request` | Allow a secret passed as a variable; refuse `file: true`; state in `SECURITY.md` what stays open | As recommended. |
| D5502 | A downstream whose version is superseded | It keeps its pin and a note shows; no follow-up and no question, since the bump re-tests it at the merge | As recommended. |
| D5503 | How the agent asks, and where | A request file read by the checkpoint poll; first runs only, a follow-up publishes at the end | As recommended. |

## Resolutions

R3, R4's limit, R6 and R7's `@item` rule were put to the owner on 2026-12-29 as calls, with no objection.

- **R1. The key.** A publications entry may carry `publish_at`, `on_request` or `ready`; absent is `ready`. It merges as the entry's other keys do. `fugaro validate` refuses any other value, and `on_request` on an entry with a `file: true` secret (D5501). Publishing stays opt-in per launch, with `--publish`.
- **R2. The request.** The agent writes `publish.json` in the state directory: one JSON object, publication name to full commit ID (`{"client-lib": "<sha>"}`), at most 64 KiB, opened without following a link. A later write replaces it. An entry is ignored, with one log line, when the name is not one this launch publishes `on_request`, or the commit is not a full ID on the run branch. Asking for one name publishes every name of its entry. When its names ask for different commits, only the newest is built.
- **R3. When a request is taken.** At a poll or a stage boundary of an `implement` or `fix` stage, when no early build is going, no halt or cancel stands and the commit is not the one already published. The commit is pushed first through `checkpointPush` with every check it makes, exempt from the one-minute gap, unless the pushed head already holds it. At a boundary the request is read in `afterStage` after every branch, the one that has just opened the draft included. The pull request must exist; until it does, the request waits. With checkpoints or `early_draft` off, in a follow-up, or with an unfenced stage, nothing is taken early.
- **R4. The build.** In a detached worktree of that commit made without a fetch and with replacement refs ignored, outside the checkout and removed once its result is recorded, on a stop only after the last save; `version` then `build` under `childFence`, as at the end. It runs on its own goroutine under the run's context, not the stage's, for at most 15 minutes, one at a time. Before it starts, the poll snapshots what it needs (environment, repository handle, commit, pull request); the goroutine touches no mutable field of the run (F16). It hands its result to the next poll of any stage, stage boundary or finalize, which records and saves it, and collecting does not depend on whether a checkpoint may still be pushed. A halt, a cancel or a pause stops it. Every ending of the run stops and collects it before the last save (F17). A failure names its own cause: the 15 minutes, the stop, or the reserve. When the run reaches the publish step with a build still going, a build of the final commit is waited for within the reserve, and any other is stopped.
- **R5. The secret.** For a launch that publishes an `on_request` entry with secrets, the runner fetches them before the first agent stage and registers them for redaction, holding the values in memory only. A failed fetch fails the early publish, never the run. The end publish uses the same values.
- **R6. The record.** One entry per name. An early publish writes it `published` with its version and commit; a later one replaces it. At the end, a run that is `ready` runs `version` on the final commit: the same version leaves the entry as it is; a new one builds, and replaces the entry when it succeeds. When it fails, an earlier `published` entry stays, with `reason` saying the final commit was not published, which the run report and `runs show` print beside it. A failed early publish is recorded `failed` and tried again at the end, or sooner on a new request. A run that does not end `ready` publishes nothing more and keeps what it recorded.
- **R7. The daemon.** An upstream item in `running` satisfies a `publications_from` edge once its newest run's record, still running, shows every name asked for `published` or `reused` with a pull request. Missing or `failed` there means wait, never dead. An edge that also comes from `@item:` still waits for `review`, and `depends_on` alone for the merge. The cycle marks such an item with a key of its own, and no key or no map means wait (F18). `upstreamRecord` returns the newest ready record, else the running record of the item's newest run, or of a later run on that run's pull request that is no review; an earlier attempt's never (F19). Later runs come from the run index, which folds about every 15 minutes: until then an older ready run answers, and "no publication" is a wait, put to a person once the index is folded through the moment the daemon first missed it, a draft in `review` included; a follow-up still going there is waited for. An index that cannot be read, is still being built or stopped folding is a question of its own after 30 minutes. Outside `running`, a caller treats a record that is not ready as none, as today.
- **R8. The superseded note.** For a launched item in no final phase, when its upstream's record holds another version of a name the item's intent pinned, the daemon sets the item's note once to `<name> <old> is superseded by <new>; the release bump will replace it`. It replaces its own earlier note, and no other. `runs show` reads each `waits_on` upstream through `upstreamRecord`, so it names the same version; `--json` adds `superseded: [{publication, version, by}]`. A record it cannot read prints nothing.
- **R9. The prompt.** Only when R3 could take a request, the first run's coding stages get one line: when the task says to publish a name early, commit that part, write the file, and carry on without waiting; ask again after changing what was published. It lists the names.
- **R10. Dead or draft upstream (spec point 2).** Unchanged: a cancelled item, or one failed with no attempt left, goes to a person (D4872). A draft adds nothing. A retried upstream opens another pull request, so a downstream on the first attempt's version stays unlandable until bumped, or its bump ends with a person (D4944).

## Open tensions and items

None.

## UNVERIFIED

- U1. Whether a job has the memory and CPU for a build beside a working agent. Check 1830 shows it on a real repository; a team that runs short raises `resources`.
- U2. Whether a team's `released` command answers for a superseded prerelease, whose commit the release may hold only squashed. The usage doc tells the author; Check 1831 runs it.
