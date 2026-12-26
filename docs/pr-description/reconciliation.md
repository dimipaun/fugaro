# The pull request description is Fugaro's: reconciliation

Checked against `main` at 386e7cc5b3 and again at 409837e53c, 2026-12-24. Findings F1–F30, decisions D5070–D5077. Where this document and [spec.md](spec.md) disagree, this one wins.

## Assumptions

- A1. "The run's ending" is any ending the runner writes itself. A killed container writes nothing, as today.
- A2. The brief is `task.Spec.Task` as stored, with whatever the launcher added to it.
- A3. One capability, no capability map: no part is useful to ship alone except storing `pr.md`.

## What the repository already has

| Spec concept | Already in the repository |
| --- | --- |
| Post once per run | `(*run).reportPosted` (`internal/runner/followup.go`): Fugaro's own comments only, and "post anyway" when the listing fails |
| A second marker kind | `TransitionMarker` and `ReportRun` (`internal/gitprov/marker.go`): a Fugaro comment that is not a report |
| Storing `followup.md` | `(*run).storeReport` (`internal/runner/runner.go`), which most endings go through, a pause included (`suspendRun` → `storeEnded`), but not all (F14) |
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
- **F8 (Gap).** `anyMarkerRE` and `openReportRE` (the latter in `internal/gitprov/status.go`) sanitise the status section; both must learn the new marker (`anyMarkerRE` is in `internal/gitprov/marker.go`).
- **F9 (Gap, corrected in review round 1).** A first run's agent on GitHub holds a token that can comment as Fugaro, so it could post a false brief that suppresses the real one or is linked in its place. `docs/design/v1.md` §4.2a accepts only an agent opening a ready pull request, not this. A comment therefore counts as the brief only when its text is the brief's own.
- **F10 (Rule).** `pr.desc` is in `schemas/result.schema.json`. CLAUDE.md, "A field never changes meaning": removing it bumps the version, so it stays declared and unwritten, and the title digest gets a new name.
- **F11 (Gap).** Tests pin today's text: `TestOpenedByLineShortID` and its neighbours (`pr_title_internal_test.go`), the digest assertions in `prflow_test.go`, the `prbody_*.md` goldens, and about two dozen comment counts in `internal/runner`. The `fucomment_*` goldens index the comments by position (`posted[1]`).
- **F12 (Gap, from D5075).** The runner cannot cut a summary out of a brief: committed briefs (`docs/runs-ls-speed/briefs/`) open with "Build task RL1 of …". The agent writes it, in `pr.md`, under a heading the runner reads.
- **F13 (Exists, from D5075).** `Provider.Comment` returns no URL, but `Provider.Comments` fills `gitprov.Comment.URL`. The link needs no provider change, only a listing after the post.
- **F14 (Wrong, review round 1).** A first run's plain push failure, a pull request that could not be opened, and any error or panic that reaches `Run`'s deferred ending store no report. These are the endings that lose `pr.md`. It is stored once, from `Run`'s deferred ending, instead of in `storeReport`.
- **F15 (Wrong, review round 1).** A resume runs `prepareResume` (`internal/runner/session.go`), not `prepareFollowUp`, and reads no previous account today. Both must.
- **F16 (Gap, review round 1).** After pause, resume and pause again, the newest account can be the middle run's `followup.md`. The previous account is that file, else `pr.md`.
- **F17 (Gap, review round 1).** Bootstrap can still refuse a follow-up after its comments are selected, and a refused follow-up must leave the pull request as it was. The brief is posted later (F23).
- **F18 (Gap, review round 1).** `withFixes` appends four footers: the closing line, the context repositories, `Waits on` and the read-only paths. The spec names only the first; all four stay.
- **F19 (Gap, review round 1).** The spec's comment ends with its footer, which an unclosed code fence in the brief would swallow. The footer goes above the brief.
- **F20 (Gap, review round 1).** Where the host cannot tell Fugaro's comments apart (a Bitbucket repository access token), no URL can be trusted and a retried execution cannot see its first brief. The task line then names the comment without a link, and a retry may post twice, as `reportPosted` already accepts.
- **F21 (Gap, review round 1).** `inlineText` cuts at `maxStatusText` (200 runes), too short for two sentences: its cut becomes a parameter.
- **F22 (Gap, review round 1).** Follow-up instructions were never a comment before, so an `@name` in them would start to notify. → D5076
- **F23 (Gap, review round 2).** Even after bootstrap a follow-up can end with nothing written to its pull request: a release bump still waiting (`releaseBump`, retried every 15 minutes with the item's whole brief), a failed preflight, a rebase run. A follow-up's brief is posted just before its first agent stage; a run with none leaves it to finalize.
- **F24 (Gap, review round 2).** `runstore.Summary` carries the same `PRRef`, and `schemas/run-summary.schema.json` allows no unknown field in it. The new digest goes in both schemas. `DecodeSummary` is strict, so an older CLI falls back to reading the run's own objects: slower, still correct.
- **F25 (Gap, review round 2).** `pr.md` from an earlier run can sit in a reused `--state-dir` until `clearStateDir`. Nothing is stored before that.
- **F26 (Gap, review round 2).** `settleWith` returns early for a follow-up whose description has no status section. The pending line is swapped before that return.
- **F27 (amends the spec, review round 2).** The spec says a resume whose pull request exists posts no brief. If the paused run's post failed, nobody would ever post it, so a resume posts when it can see that the brief is missing.
- **F28 (Gap, review round 3).** On Bitbucket a comment listing calls `GET /user` first, which the stand-in API in `internal/cli/shared_job_e2e_test.go` refuses. T2 changes it and runs that package's end-to-end tests.
- **F29 (Gap, review round 3).** An agent may write its account right after the summary with no heading between them. Only the first paragraph under `## Task` is the summary; the rest stays in the account.
- **F30 (Gap, review of T7).** A summary over 400 runes is cut in the task line, and the account then keeps the whole paragraph, so nothing the agent wrote is lost.

## Decisions

| # | Question | Answer |
| --- | --- | --- |
| D5070 | Does finalize replace a title a person changed during the run? | **Owner, 2026-12-24:** no, the rename stays; the description is replaced either way. |
| D5071 | How does a run treat a brief that is a file in the repository? | **Owner, 2026-12-24 (not the recommendation):** always a comment, never a link. The recommendation was to match the text against the base commit and link it. |
| D5072 | A follow-up that finds the pending line: rebuild the description, or swap that line for the account? | **Owner, 2026-12-24:** swap only that line and leave the rest, a person's edits included. Amends the spec's "Runs that never finalized". If the line is gone, the account is in the report and the bucket only. |
| D5073 | Is the account kept across several pauses in a row? | **Owner, 2026-12-24:** yes. A resume that read an earlier `pr.md` stores it again in its own prefix. |
| D5074 | The other calls in the spec: the pending line in place of a partial `pr.md`; follow-ups otherwise leave the description alone; 40 lines in `diagnose` | **Owner, 2026-12-24:** approved with the spec. |
| D5075 | What does the description say about the brief? | **Owner, 2026-12-24 (amends the spec's part 2):** a compact summary with a link to the comment, then the account. While the run works the summary is the run's title; at finalize it is the agent's two sentences, or the title when it wrote none. |
| D5076 | Does an `@name` in the brief comment notify? | **Owner, 2026-12-24:** no. Each `@` is followed by a zero-width space, as in `inlineText`. |
| D5077 | A person opens a pull request by hand on the branch a first run is about to use, and the run adopts it. Whose description stands when the run ends? | **Owner, 2026-12-24:** the person's. Fugaro replaces only a description it wrote. The question named the description only; that the title stays too is the implementer's extension of it, not the owner's answer. The account is then in the bucket and `fugaro diagnose` only. |

## Open tensions and items

None.

## UNVERIFIED

- U1. That Bitbucket's comment limit equals its description limit (32768). The plan clips to `BitbucketBodyLimit`; a refused comment is a warning, not a failed run. Settled by one live Bitbucket run with a long brief.
