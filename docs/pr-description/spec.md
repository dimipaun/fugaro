# The pull request description is Fugaro's

Issue [#6690](https://github.com/dimipaun/fugaro/issues/6690). Amends `docs/design/v1.md` §4.2a (Description, Follow-ups).

## Problem

A run's description holds the task brief, which anyone can edit. If anyone edits the title or description while the run works, finalize never publishes the agent's `pr.md`, and nothing else keeps it.

## Goals

- An edit to the description never costs the agent's account.
- The brief is on the pull request, outside the description.
- `pr.md` outlives the container.

## Non-goals

- No link to a brief tracked in the repository: every brief is a comment (owner, 2026-12-24; drops the link in the issue's asks 2 and 3).
- No new task field, flag, setting or provider method.
- A follow-up still never rewrites a finished description or a title: the pull request may be a person's.

## Approaches

How a run treats a brief that is a file in the repository:

1. **Always post it as a comment (chosen by the owner).** One path, least code. A committed brief is repeated on the pull request.
2. The runner matches the brief against the base commit's files by content hash and links the match. No new field, but a second path and a miss on small differences.
3. The launcher sends the path. Needs a task field that older job images refuse, and a check that the content matches.

## Design

### Description

Parts, in order:

1. `> Fugaro rewrites this description. Put notes in comments.`
2. `Brief: the "Task brief" comment below.` Left out when the run has no task text.
3. The account. Until finalize, the pending line: `The agent's account goes here when the run ends.`
4. The `Fixes` line, when the run has one.
5. The status section, as today.

- The draft always opens with the pending line, even if `pr.md` already exists, so a half-written account is never shown.
- Finalize replaces everything outside the status section with these parts and `pr.md`'s body, edited or not. This includes the endings that settle a stopped draft (`settleText`).
- With no `pr.md`, the account is `The agent wrote no pr.md.`
- With `git.pr.early_draft: false`, the pull request opens at finalize with parts 1 to 4.
- Part 3 is what gets clipped to fit the host's limit.

### Title

- The draft opens with the run's own title (`titleLine`). Finalize replaces it with `pr.md`'s title.
- **A person's rename stays** (owner, 2026-12-24). The record keeps a digest of the title the runner last wrote, in a new field `pr.title_digest`; finalize replaces the title only while it matches.
- `pr.desc` is no longer written or read. It stays in the schema, marked retired.

### Brief comment

```
### Task brief

<the brief>

_A copy. The run's task in the runs bucket is the original; editing this changes nothing._
<!-- fugaro:brief run=<run-id> -->
```

- **Text:** the task as stored, redacted, with forged markers removed, clipped to the host's limit with a note when cut.
- **First run:** posted right after the pull request opens.
- **Follow-up:** its own instructions, posted once at the start. No instructions, no comment.
- **Resume of a paused run:** posts nothing when the pull request exists, since the paused run posted the brief. A resume that opens the pull request posts it.
- **Challenger arms and review jobs:** post nothing.
- **Once per run:** before posting, look for this run's brief marker among Fugaro's own comments, as `reportPosted` does for reports. Finalize tries again if the first post failed. A failure warns and never fails the run.

The marker is a new kind, because reusing the report marker breaks follow-ups:

| Reader | Must |
| --- | --- |
| `ReportRun` | not match it, or a follow-up takes its brief for its report and never posts the report |
| `isFugaros` | match it, so a brief is never fed to a follow-up as a person's comment |
| `FugaroRuns` | not name a run from it, so a run that crashed before reporting does not become "the previous run" |
| `StripMarkers` | remove it from quoted text |

### Runs that never finalized

A paused run ends without finalize, and its resume is a follow-up, so today's rules would leave the pending line up for good. A crashed run leaves the same gap.

So a follow-up or resume that finds the pending line in the description at finalize replaces the text outside the status section as a first run does, title excepted. The account is its `followup.md`, or, if it wrote none, the previous run's stored `pr.md`. A description without the pending line is left alone.

### Storage and `diagnose`

- The runner stores `pr.md`, redacted and bounded, in the run's prefix at every ending it writes itself, a pause included. It is read as a regular file, never through a symlink. A failure warns.
- `followup.md` is already stored; no change.
- `diagnose` prints the account under **Agent's account**: the first 40 lines, then the object's path if cut. `--json` gains `account` (bounded text) and `account_path`. A run with neither file shows nothing.

## Constraints

- **Runs in flight during `fugaro update`** keep their old image and old behaviour. The new runner reads nothing they wrote differently.
- **Visibility:** the brief stays on the pull request for good. Today finalize replaces it, though the host's edit history keeps it.
- **Notifications:** one more comment per run notifies the pull request's watchers.
- **Bitbucket** shows the marker as text, as it does the report marker.

## Tests

- Description edited mid-run: `pr.md` is still published. Title edited mid-run: the title stays and `pr.md`'s body is published.
- `pr.md` exists when the draft opens: the draft shows the pending line.
- A follow-up with instructions posts both its brief and its report.
- A retried execution posts one brief.
- Pause then resume: the resumed run's account replaces the pending line.
- A follow-up on a person's pull request leaves the description alone.
- Each row of the marker table.
- `diagnose` shows a stored `pr.md`, and `followup.md` for a follow-up.

## Docs changed with it

`docs/design/v1.md` §4.2a and §4.4, `docs/git-providers.md` (early drafts, partial title and body, the marker), `schemas/result.schema.json`, `fugaro run --help` (what happens with no `pr.md`), and the release notes. No operator step beyond `fugaro update`.

## Left to the builder

Function names, where the brief-posting helper sits, and exact wording, if it stays as short as the text here.
