# Spec: a person's commits are theirs

Owner: Dimi Paun, 2026-12-29. For [#7345](https://github.com/dimipaun/fugaro/issues/7345). Design only: not reconciled, no plan, nothing approved to build.

## Goal

1. The daemon does not retry on a pull request that has moved on since the failed run.
2. No run undoes a person's commit unless a person asked it to.

## Why

The daemon retried a failed run on a pull request its author had since finished. The retry changed nothing, its review judged the author's commits against the old brief, and its fix stage reverted 6 of the 7 and pushed.

Three gaps in the code let it:

- The retry asks the host only whether the pull request is open (`continuePR`).
- A follow-up launched by hand is not a work item (`registerLaunchItem` runs for first runs only), so the item still reads `failed` after a person's follow-up ended `ready`.
- The fix prompt says never to undo a `beyond` finding, but tells the fixer to replace what a `differs` finding names. Nothing says which commits are a person's.

## Approaches

| | What | Trade-off |
| --- | --- | --- |
| A | Gate the daemon's retry | Smallest. A follow-up launched by hand can still revert a colleague's commits |
| **B** | A, and the runner checks before it pushes | More code. **The owner's pick, 2026-12-29:** the gate stops the unwanted launch, the check protects the commits when a launch is wanted |
| C | A, and runs refuse any pull request a person pushed to | Simple, but breaks "push a small commit, then ask Fugaro to continue" |

## 1. The daemon's gate

A retry starts on a pull request only while it is **untouched**, which needs both:

- its head is the commit that the newest run to push there recorded (`pushed_head`);
- its newest launched run is one of the item's own attempts, the ladder's included. A review run does not count: it pushes nothing.

| Reading | What happens |
| --- | --- |
| Untouched | the retry starts, as today |
| Moved on | nothing starts; the item goes to a person with the reason |
| Unreadable, or no `pushed_head` | nothing starts; asked again, and after the existing 24 hours the item goes to a person |

- **It covers** the automatic retry, its re-issue after a daemon restart, and the ladder's stronger pass (`escalate`). It does not cover the ladder's rebase or a release bump, which keep every commit.
- **A person's new approval passes it.** That is the way to continue such an item, with `fugaro run --pr N`.
- **It lives in the follow-up launcher** (`LaunchFollowUp`), which already reads the pull request's runs and has the two answers needed: refused and busy. It cannot be only a `blocked` phase written before the attempt is recorded: a blocked item with a standing approval is planned again the next cycle.
- **The item's note**, for example: `PR #12 has commits no run pushed; continue it with fugaro run --pr 12`, or `run ab12 on PR #12 is newer than this item's`.

**After an upgrade** there is no special first cycle. An old failed item meets the same gate, so one on an untouched pull request still retries.

## 2. The hand launch keeps its retry

D3620 stands: a hand launch approves two attempts. `fugaro run` now says so in one line when the launch is recorded as a work item: `If it fails, the orchestrator retries it once, unless the pull request has moved on.` It goes where the launch's other notes go, and never into the `--json` document.

## 3. Which commits are a person's

A commit on the branch is a person's when no run's record accounts for it. **Author names do not decide it:** a run can commit under the name of the person who launched it.

- At its start a follow-up takes the previous run's list and adds the commits between that run's `pushed_head` and the head it starts from. It records the result, a new optional field of the run record.
- Commits that came from the base branch are not on the list, and neither are merge commits.
- When the previous record has no list, the runner builds one by walking back through `previous_run`.
- When a record on the way cannot be read, or its `pushed_head` is no longer on the branch, every commit it leaves unexplained is a person's.
- A rebase gives commits new names. The rebase run carries the list across; a commit it cannot match is a person's.

The safe error is to protect a commit too many.

## 4. Review and fix

- The implement, review and fix prompts name the person's commits: they are part of the change now, made after the brief was written, and are not judged against its scope.
- A finding of scope `beyond` or `differs` about a person's commit is reported on the pull request and never handed to the fixer. It does not hold the run back from `ready`.
- A bug in a person's commit is an ordinary finding, and the fixer may fix it.

A finding names a file, not a commit. Where the file was changed by a person's commits and by a run's, the prompt and the check in section 5 are what protect it.

## 5. The check before the push

A follow-up pushes once, at the end (`pushFollowUp`); a rebase run has its own push. Both check first.

**Undone.** A commit's change to a file is undone when the change applies again to the run's result and no longer applies in reverse. Files the commit did not leave in place when the run started are skipped. The check runs on the commit to be pushed, in a temporary index, and never touches the working tree.

Tried in a scratch repository on 2026-12-29:

| The run's change | Caught |
| --- | --- |
| `git revert`, the same edit by hand, a deleted file, a dropped last line | yes |
| An edit elsewhere in the file, a better version of the same line | no, rightly |
| The line put back **and** its neighbour edited in one go | **no: the known limit** |

**When one is undone:**

- Nothing is pushed. The branch stays as the person left it, and so does the pull request, draft or ready.
- The run's outcome is `draft`. The reason names the commit: `the run undid a person's commit 1a2b3c4 (app.go), so nothing was pushed`.
- The work is saved as it is for a push the host refuses, and the pull request gets one short note.

**A person's word wins.** In a follow-up that a person launched, what the implement stage undid is allowed, so "revert X" works. What a review or fix stage undoes never is. An automatic launch has no such allowance, and neither does a launch the runner cannot tell apart.

## Constraints

- **The task format stays as it is.** Its decoder refuses a member it does not know (D4827), so a new one would fail every follow-up on an older image.
- New record fields are optional; no format version moves.
- No new configuration key, no question asked.
- The gate ships in the CLI, and sections 3 to 5 in the job image. An older image keeps today's behaviour until it is rebuilt.
- #7352 changes the same push code; build on it once it lands.

## Not in scope

- Refusing to run on a pull request a person pushed to (approach C).
- Catching every partial rewrite of a person's lines.
- Registering a follow-up launched by hand as a work item. The gate reads the pull request's runs instead.
- Why the 0.48.0 daemon did not retry these items.

## Unverified

- That the fix stage in #7345 was handed a `differs` finding. The run's record would say; the design does not depend on it.
- How the runner tells a person's launch from an automatic one without a new task member. Settle it at reconciliation; if nothing does, section 5's allowance waits.
- That a rebase leaves enough to match each commit to its old name.

## Tests

- **Gate:** head moved; a later follow-up by hand, ended `ready` or `draft`; a later review run only; head unreadable; re-issue after a restart; a new approval on a moved pull request; the ladder's rebase then a retry. Each on GitHub's full commit names and Bitbucket's short ones.
- **The issue, end to end:** a failed hand launch, seven pushed commits, a daemon restart: no launch, and the item says why.
- **List:** two follow-ups with a person's commits before each; a base merge; a record with no list; a force-push; a rebase.
- **Check:** every row of the table above; a fix-stage revert under a person's launch is stopped; an implement-stage revert the person asked for is pushed.
- **Launch line:** present on a first run, absent from `--json`.
