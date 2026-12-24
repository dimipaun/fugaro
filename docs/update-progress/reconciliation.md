# Reconciliation: update progress

Checked against `main` at `1ec2601c36`, 2026-12-24. Where this disagrees with [spec.md](spec.md), this wins.

One capability, so no capability map.

## Assumptions

- A1. "Update" is the `fugaro update` door. `fugaro setup` and `fugaro apply` share the engine, not the new lines.
- A2. "A typical Bitbucket repository" has a `fugaro.yaml` and a `docs/` folder, no `.fugaro/`, and either no `.claude/` or one with a `settings.json`.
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
| F8 | Gap | Lift stops at the first throttle by itself and words it differently (`not read: rate limit`) | `Read` owns that rule for every caller (R4) |
| F9 | Exists | `policyReadOnce` and `personMintTokens` lock, `borrowedAppID` copies | The openers need no lock of their own; the `-race` tests prove it |
| F10 | Gap | Reads repeat inside stages and tail steps after `forget`, where a step is already drawn | The count is then a second line in the block, which `drawRunning` already draws (R6) |
| F11 | Rule | A new test file in `internal/cli` needs `//fugaro:labels`; new screen text must pass `TestMessagesAreLaconic` | Plan conventions |

## Decisions

| D | Question | Answer (2026-12-24, Dimi Paun) | Why |
| --- | --- | --- | --- |
| D5050 | Spinner only, spinner and faster reads, or also a cache by commit | **Spinner and faster reads, no cache** | A cache stores `fugaro.yaml`, which feeds security decisions |
| D5051 | Do the faster reads cover an agent's session | **Yes** | An agent may run `update`; what it may read does not change |

## Resolutions

Approved with this document on 2026-12-24.

- **R1.** The line before the step list is `Checking: <stage's display name>`, under `--plan-only` too.
- **R2.** From the moment the reporter opens until the first stage starts, a step is always in flight. After that the screen is as today.
- **R3.** An opener mints the person's token once per service address and shares it across the repositories it opens. No token is kept past the opener, logged or written.
- **R4.** `repofiles.Read` reads 8 at a time, reports progress to an optional callback, and after a Bitbucket throttle starts no other Bitbucket repository: each gets that throttle as its answer.
- **R5.** `setup` and `apply` draw what they draw today. Their reads get faster all the same.
- **R6.** While `Reading the installation` is in flight, the count replaces its text and then gives it back. Anywhere else, a read that fetches something opens its own step.

## Open tensions

None.

## UNVERIFIED

- U1. How long the lease and the config pin take before the first line. A timed run settles it (Check 1703).
- U2. Whether 8 parallel readers ever meet a Bitbucket or service limit. The total number of calls falls, so the hourly budget is safer than today. Check 1703.
- U3. Which step ran the three `terraform init`s the issue saw before the step list. Both stretches they could be in are covered (R2).
- U4. The time saved. Nobody has timed it.
