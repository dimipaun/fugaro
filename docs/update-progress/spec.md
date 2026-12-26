# `fugaro update` shows its progress from the start, and reads repositories faster

Issue [#6661](https://github.com/dimipaun/fugaro/issues/6661).

## Problem

With about 50 Bitbucket repositories, `fugaro update` prints its `project:` line and then nothing for minutes. It looks hung.

- **No spinner.** The first step on the screen is "Checking for runs in flight". Everything before it is silent, and so is the stages' planning pass after it (`openStep` draws only in the execution pass).
- **Slow reads.** The job-model migration reads every enrolled repository before that first step, one at a time, at about 10 calls of 0.5s each (paulkore's request log on the issue).

## Goals

- From the `project:` line to the summary, a terminal always shows what `update` is doing, with a count where it walks the repositories.
- Repositories are read 8 at a time, and a typical Bitbucket one costs 5 or 6 calls.

## Non-goals

- No cache between runs. It would put `fugaro.yaml`, which feeds security decisions, on disk. Revisit if this is still too slow.
- No change to `doctor`'s progress line, to `--json`, or to what any stage decides.
- No new flag or setting.

## Approaches

1. Spinner only. Smallest, but the wait stays at 5 to 6 minutes.
2. **Spinner, parallel reads, no repeated calls (chosen by the owner, 2026-12-24).**
3. The second plus a cache keyed by commit. Rejected for now, as above.

## Design

### The screen

`update`'s own reporter draws it (`internal/report`), not doctor's line: it already has the frames, the elapsed time and the once-a-minute "still ..." line off a terminal.

```
project: acme (GCP acme-prod)
/ Reading repositories 12/50 (14s)
```

| Phase | Line |
| --- | --- |
| The work in `converge` before the runs-in-flight step | `Reading the installation` |
| A repository read that fetches anything | `Reading repositories n/N` |
| The runs in flight | `Checking for runs in flight` (as today) |
| The planning pass | `Planning: <stage's display name>` |

- These lines are progress, not results: each ends with `Abandon`, so it leaves nothing on the screen and counts in no total. The line budgets of D4444 hold.
- One line at a time: the count replaces `Reading the installation` while repositories are read.
- N is the repositories this read will fetch, and n those answered, unread ones included. Nothing to fetch draws no line.
- `report.Step` gains one method that changes the shown text of a step in flight. The log keeps the step's name.
- A warning, a prompt or a `CONFIRM` line takes the spinner down first, as today (`Pause`).

### Reading in parallel

- `reposState.readOnce` fetches what its memo lacks 8 at a time, the number `doctor` and tree reads use. Answers keep the list's order.
- One unreadable repository is still only its own `Unread`. Cancellation still ends the whole read.
- Once Bitbucket's rate limit refuses one read, no further Bitbucket repository is started: each is answered with that same throttle. GitHub ones go on.
- The openers and the identity mint run concurrently, so any state they share must be safe for it.

### Fewer calls per repository (`internal/repofiles`)

1. Read the repository document, then resolve its default branch to a commit by name.
2. List the root at that commit, where the provider can (`gitprov.DirLister`; Bitbucket can, GitHub cannot).
3. Read `fugaro.yaml`, `.fugaro/recipes/` and the extra paths at that commit, skipping a path whose first segment the listing does not hold.

- A failed listing, or a provider without one, reads every path as today: absence is never guessed.
- Everything then comes from one commit. Today `fugaro.yaml` is read at the branch and may be newer than the rest.
- An empty repository, or one whose host names no default branch, ends as it does today.

### The second pass

When any workflow names a `dockerfile:`, `jobModelViews` asks for those paths in every repository, and the memo re-reads each one whole. Instead, only a repository that names a Dockerfile is asked for it, and only its missing paths are fetched, at the commit already held.

## Compatibility

No wire format, policy or stored state changes. Runs in flight are not touched. Operators run `fugaro update`, nothing else.

## Tests

- `internal/report`: the shown text of a step in flight changes; the log's name does not.
- `internal/repofiles`: a typical Bitbucket repository costs at most 6 calls; a path missing from the root is not requested; a failed listing reads every path; every read names the same commit.
- `internal/cli`, under `-race`: at most 8 reads at once, order kept, one failure isolated, cancellation returned, a throttle starts no further Bitbucket read; the Dockerfile pass fetches only missing paths; with a terminal, a step is in flight during the early work and the planning pass, and nothing of it is left on the final screen.
- Off a terminal and under `--json`: no frame is written.

## Left to the builder

The new method's name, and whether the planning pass draws its line in `internal/initflow` or through a callback.
