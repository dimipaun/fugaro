# The pull request description is Fugaro's: reconciliation

Checked against `main` at 386e7cc5b3, 2026-12-24. Findings F1–F13, decisions D5070–D5075. Where this document and [spec.md](spec.md) disagree, this one wins.

## Assumptions

- A1. "The run's ending" is any ending the runner writes itself. A killed container writes nothing, as today.
- A2. The brief is `task.Spec.Task` as stored, with whatever the launcher added to it.
- A3. One capability, no capability map: no part is useful to ship alone except storing `pr.md`.

## What the repository already has

| Spec concept | Already in the repository |
| --- | --- |
| Post once per run | `(*run).reportPosted` (`internal/runner/followup.go`): Fugaro's own comments only, and "post anyway" when the listing fails |
| A second marker kind | `TransitionMarker` and `ReportRun` (`internal/gitprov/marker.go`): a Fugaro comment that is not a report |
| Storing `followup.md` | `(*run).storeReport` (`internal/runner/runner.go`), which every ending the runner writes goes through, a pause included (`suspendRun` → `storeEnded`) |
| Reading `pr.md` safely | `(*run).handBackText` (`internal/runner/handback_part.go`): regular file, no symlink, bounded, redacted |
| Run title | `(*run).titleLine` (`internal/runner/runner.go`) |

## Findings

- **F1 (Wrong).** The spec says `FugaroRuns` must not name a run from the brief marker, or a crashed run becomes "the previous run". `FugaroRuns` does not choose the previous run: the launcher does. It feeds `checkStale`, which refuses a follow-up when another run named on the pull request pushed after the previous run started. The rule stands for another reason: naming a run from its brief would change which follow-ups are refused.
- **F2 (Exists).** `followup.md` is stored already, as `followup.QuoteAnswer` returns it (8 KiB at most). Only `pr.md` is missing.
- **F3 (Gap).** `resumeTask` (`internal/cli/resume_task.go`) copies the paused run's whole task, so a resume carries the same brief and would post it again. The spec's rule (post only when the resume opens the pull request) is needed, not optional.
- **F4 (Gap).** A pause can follow a pause. The second resume reads only the run just before it, so an account stored by the first run is lost to it. → D5073
- **F5 (Gap).** The spec has a follow-up rebuild the whole description when it finds the pending line. It would have to rebuild the brief line and the `Fixes` line from a task that may carry neither. → D5072
- **F6 (Wrong).** `rawPRText` reads `pr.md` with `os.ReadFile`, which follows a symlink the agent could plant. The spec's storage rule (regular file only) must cover publishing too: one reader for both.
- **F7 (Gap).** `followup.Select` drops Fugaro's own comments by author (`isSelf`) only when the host names the author. When it cannot, only the marker tells a brief apart, so `isFugaros` must know the new marker.
- **F8 (Gap).** `anyMarkerRE` and `openReportRE` (`internal/gitprov/status.go`) sanitise the status section; both must learn the new marker.
- **F9 (Exists).** A first run's agent on GitHub holds a token that can comment as Fugaro, so it could post a brief marker first and suppress the real one. This is the accepted residual gap in `docs/design/v1.md` §4.2a; the original brief is in the runs bucket.
- **F10 (Rule).** `pr.desc` is in `schemas/result.schema.json`. CLAUDE.md, "A field never changes meaning": removing it bumps the version, so it stays declared and unwritten, and the title digest gets a new name.
- **F11 (Gap).** Tests pin today's text: `TestOpenedByLineShortID` and its neighbours (`pr_title_internal_test.go`), the digest assertions in `prflow_test.go`, the `prbody_*.md` goldens, and about two dozen comment counts in `internal/runner`. The `fucomment_*` goldens index the comments by position (`posted[1]`).
- **F12 (Gap, from D5075).** The runner cannot cut a summary out of a brief: committed briefs (`docs/runs-ls-speed/briefs/`) open with "Build task RL1 of …". The agent writes it, in `pr.md`, under a heading the runner reads.
- **F13 (Exists, from D5075).** `Provider.Comment` returns no URL, but `Provider.Comments` fills `gitprov.Comment.URL`. The link needs no provider change, only a listing after the post.

## Decisions

| # | Question | Answer |
| --- | --- | --- |
| D5070 | Does finalize replace a title a person changed during the run? | **Owner, 2026-12-24:** no, the rename stays; the description is replaced either way. |
| D5071 | How does a run treat a brief that is a file in the repository? | **Owner, 2026-12-24 (not the recommendation):** always a comment, never a link. The recommendation was to match the text against the base commit and link it. |
| D5072 | A follow-up that finds the pending line: rebuild the description, or swap that line for the account? | **Owner, 2026-12-24:** swap only that line and leave the rest, a person's edits included. Amends the spec's "Runs that never finalized". If the line is gone, the account is in the report and the bucket only. |
| D5073 | Is the account kept across several pauses in a row? | **Owner, 2026-12-24:** yes. A resume that read an earlier `pr.md` stores it again in its own prefix. |
| D5074 | The other calls in the spec: the pending line in place of a partial `pr.md`; follow-ups otherwise leave the description alone; 40 lines in `diagnose` | **Owner, 2026-12-24:** approved with the spec. |
| D5075 | What does the description say about the brief? | **Owner, 2026-12-24 (amends the spec's part 2):** a compact summary with a link to the comment, then the account. While the run works the summary is the run's title; at finalize it is the agent's two sentences, or the title when it wrote none. |

## Open tensions and items

None.

## UNVERIFIED

- U1. That Bitbucket's comment limit equals its description limit (32768). The plan clips to `BitbucketBodyLimit`; a refused comment is a warning, not a failed run. Settled by one live Bitbucket run with a long brief.
