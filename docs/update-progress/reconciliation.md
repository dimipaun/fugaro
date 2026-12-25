# Reconciliation: update progress

Checked against `main` at `1ec2601c36`, 2026-12-24. Where this disagrees with [spec.md](spec.md), this wins.

One capability, so no capability map.

## Assumptions

- A1. "Update" is the `fugaro update` door. `fugaro setup` and `fugaro apply` share the engine, not the new lines.
- A2. "A typical Bitbucket repository" has a `fugaro.yaml` and a `docs/` folder, no `docs/backlog/`, no `.fugaro/`, at most 100 names in its root, and either no `.claude/` or one with a `settings.json`.
- A3. The request log on the issue is right: about 10 calls a repository, 0.5s each, none overlapping.

## What the repository already has

| Spec concept | Already there |
| --- | --- |
| A spinner with elapsed time | `report.Step`, `startSpinner` (`internal/report`) |
| A line that leaves nothing behind | `Step.Abandon` |
| The once-a-minute line off a terminal | `Reporter.beat` |
| A warning or prompt over a spinner | `runWriter.Write`, `initRun.asking` (`init_run.go`) |
| One read per repository per run | `reposState.readOnce` (`update_repos.go`) |
| A listing of a repository's root | `gitprov.DirLister`, already used by `confirmedAbsent` (`internal/repofiles`) |

## Findings

| # | Class | Finding | Consequence |
| --- | --- | --- | --- |
| F1 | Wrong | The pass before the step list checks stages (`checkStage` in `loop.preview`); it plans one only under `--plan-only` | The line is `Checking: <stage>` (R1) |
| F2 | Wrong | The reporter opens after the lease and the config pin (`lockTheDoor`, `pinConfig`, then `convergeReporter` in `init_run.go`), so nothing can be drawn from the `project:` line on | The goal starts when the reporter opens (R2) |
| F3 | Gap | In a coding agent's session `readLiftRepositories` reads one repository at a time with its own opener and no memo, and `checkoutJobRepos` reads them again | D5051 |
| F4 | Gap | Each opened repository mints its own Google ID token (`personMintTokens` in `serviceReadProvider` and in `openRepoProvider`), which can run `gcloud`: 8 at once is 8 processes | One mint per opener, shared (R3) |
| F5 | Exists | `update --check`, `doctor` and `checkoutJobRepos` call `repofiles.Read` directly | The parallelism goes there, not in `readOnce` (R4) |
| F6 | Gap | `converge` is shared with `setup`, which asks questions in the same stretch | The new lines are `update`'s alone (R5) |
| F7 | Gap | A `.claude/` folder with no `settings.json` still costs 3 calls: `srcReadAnswer` confirms a 404 with two more | Such a repository costs up to 8 calls. The confirmation is a safety check and stays |
| F8 | Rule | The spec stops every Bitbucket read at the first throttle. `docs/update-reliability` (T4, merged) says only lift stops: stages plan from the enrolled reads, and another token may serve the next repository | Only lift stops (R4, amended after review) |
| F9 | Exists | `policyReadOnce` and `personMintTokens` lock, `borrowedAppID` copies | The openers need no lock of their own; the `-race` tests check it |
| F10 | Gap | Reads repeat inside stages and tail steps after `forget`, where a step is already drawn | The count is then a second line in the block (R6). `Step.Abandon` takes the whole block down and never redraws it, so T1 fixes that |
| F11 | Rule | A new test file in `internal/cli` needs `//fugaro:labels`; new screen text must pass `TestMessagesAreLaconic` | Plan conventions |
| F12 | Gap | `personMintTokens` caches neither its alternate nor a failure, so sharing it alone still allows 8 `gcloud` mints, or 8 timeouts in a row | R3 covers both, for the openers alone: `watch`, the local relay and `project_job.go` share that function and must keep retrying |
| F13 | Gap | Bitbucket's `Entries` answers an empty body as an empty listing, with no error | An empty root listing counts as a failed one (T2) |
| F14 | Gap | GitHub resolves the empty ref as `HEAD` in one call; a name there could also match a tag | Only Bitbucket is asked by name (T2) |
| F15 | Gap | The job-model migration can wait for image builds before the first stage (`startJobModelBuilds`) | The line then says `Building images` (R2) |
| F16 | Gap | Six stages print their plan straight to the command's stdout (`policyMigrateStage`, `copyStage`, `routeStage`, `workspaceStage`, `versionStampStage`, `imageMapRetireStage`), which takes no spinner down | T9 |
| F17 | Gap | After the runs-in-flight count, `inFlightSteps` and `holdUpdateLease` still read the cloud with no step open | T5 covers both |
| F18 | Gap | `project repos add` runs the same migration and read (`runsUpdatePreamble`) with a live reporter | The count is drawn at the `update` door alone (R5) |

## Decisions

| D | Question | Answer (2026-12-24, Dimi Paun) | Why |
| --- | --- | --- | --- |
| D5050 | Spinner only, spinner and faster reads, or also a cache by commit | **Spinner and faster reads, no cache** | A cache stores `fugaro.yaml`, which feeds security decisions |
| D5051 | Do the faster reads cover an agent's session | **Yes** | An agent may run `update`; what it may read does not change |

## Resolutions

Approved with this document on 2026-12-24.

- **R1.** The line before the step list is `Checking: <stage's display name>`, under `--plan-only` too.
- **R2.** From the moment the reporter opens until the first stage starts, a step is always in flight. After that the screen is as today. While the migration waits for image builds, the text is `Building images`.
- **R3.** An opener mints the person's token once per service address and shares it across the repositories it opens; its alternate and a failed mint are shared the same way. No token is kept past the opener, logged or written.
- **R4.** `repofiles.Read` reads 8 repositories at a time and reports progress to an optional callback. **Amended after review, confirmed by the owner (2026-12-24):** after a throttle the read goes on, as today, unless its caller asks it to stop, which only lift does. The spec's rule rested on not knowing the merged one (F8).
- **R5.** Every door but `update` (`setup`, `apply`, `project repos add`) draws what it draws today, the count included. Their reads get faster all the same.
- **R6.** While `Reading the installation` is in flight, the count replaces its text and then gives it back. Anywhere else in `update`, a read that fetches two or more repositories opens its own step.

## Limits

- A repository with files in `docs/backlog/` or `.fugaro/recipes/` still fetches up to 8 of them at once, so the worst case is 64 requests in flight.
- At a person's terminal lift keeps its own loop: the run's memo already holds what it reads. A repository the memo lacks is read alone.

## Open tensions

None.

## Open items

None.

## UNVERIFIED

- U1. How long the lease and the config pin take before the first line. A timed run settles it (Check 1703).
- U2. Whether 8 repositories at once, up to 64 requests, ever meet a Bitbucket or service limit. The total number of calls falls, so the hourly budget is safer than today. Check 1703.
- U3. Which step ran the three `terraform init`s the issue saw before the step list. Both stretches they could be in are covered (R2).
- U4. The time saved. Nobody has timed it.
