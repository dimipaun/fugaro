# The pull request description is Fugaro's: implementation plan

**Status: all seven tasks are built. The owner approved them on 2026-12-24.**

Builds [spec.md](spec.md) as amended by [reconciliation.md](reconciliation.md) (issue #6690): the brief becomes a comment, finalize always publishes the agent's account, and `pr.md` outlives the container. Answers that shaped it: D5070 (a rename stays), D5071 (always a comment), D5072 (a follow-up swaps the pending line only), D5073 (the account survives several pauses), D5075 (a summary with a link to the comment), D5076 (mentions in the brief are disarmed), D5077 (a person's pull request keeps its description).

## Conventions

- `CLAUDE.md` and `.claude/rules/tests.md` apply.
- **Always:** the failing test first; targeted tests (T2 and T4 also run `internal/runner` whole once, as they say); hermetic tests.
- **Ask first:** a new config key, flag, task field or provider method. This plan has none.
- **Never:** a secret-shaped literal; an edit to `.github/workflows/`; a failed comment, store or description write that fails the run.
- Exact text, used by more than one task:

| Name | Text |
| --- | --- |
| notice | `> Fugaro rewrites this description. Put notes in comments.` |
| task line | `**Task:** <summary> · [full brief](<comment URL>)`; with no URL, `**Task:** <summary> · full brief in the "Task brief" comment` |
| summary heading in `pr.md` | `## Task` |
| pending line | `The agent's account goes here when the run ends.` |
| no account | `The agent wrote no pr.md.` |
| brief comment heading | `### Task brief` |
| brief comment footer (above the brief, F19) | `_A copy. The run's task in the runs bucket is the original; editing this changes nothing._` |
| brief marker | `<!-- fugaro:brief run=<run-id> -->` |

## Review focus

- A follow-up with instructions posts both its brief and its report (T2).
- A brief whose text holds a Fugaro marker or a known secret: marker removed, secret redacted (T2).
- `pr.md` planted as a symlink: neither published nor stored (T3).
- A person deletes the pending line, or uses CRLF line endings, before a resume finishes (T4).
- A `pr.md` longer than the host's limit: the account is cut; the notice, task line and footers are not (T4).
- A `## Task` section that is empty, very long, or holds markup or a mention: one bounded line, or the title (T7).

## Slice 1: ships alone, changes no pull request

### T1: the brief marker

- Acceptance: a comment ending in the brief marker is recognised as Fugaro's, is not a report, and names no run to `FugaroRuns`.
- Files: `internal/gitprov/marker.go`, `internal/gitprov/status.go`, `internal/followup/select.go`, `internal/gitprov/marker_test.go`, `internal/followup/select_test.go`.
- Interfaces: produces `gitprov.BriefMarker(runID string) string` and `gitprov.BriefRun(body string) (runID string, ok bool)` (last marker wins). `FugaroRun` and `ReportRun` do not change; `isFugaros` also accepts `BriefRun`. `anyMarkerRE` and `openReportRE` match `brief` (F8).
- Tests: `TestBriefMarker` (round trip; `ReportRun` and `FugaroRun` answer false; `StripMarkers` removes it), `TestStatusSectionCannotForgeABriefMarker`, `TestSelectDropsABriefWhenTheAuthorIsUnknown` (F7), `TestFugaroRunsIgnoresBriefs` (F1).
- Command: `go test ./internal/gitprov/ ./internal/followup/ -count=1`
- Red step: `TestSelectDropsABriefWhenTheAuthorIsUnknown` selects the brief as a person's comment.
- Depends on: none.
- Commit: `gitprov: a marker for the task brief comment (#6690)`
- Reviewer tier: standard.

### T3: `pr.md` is stored, and read one safe way

- Acceptance: however a run ends, short of a killed container, its prefix holds the agent's `pr.md`, redacted and at most `maxBodyBytes`; a symlinked `pr.md` is neither stored nor published.
- Files: `internal/runner/account.go` (new), `internal/runner/account_test.go` (new), `internal/runner/handback_part.go`, `internal/runner/runner.go` (`rawPRText`, `Run`'s deferred ending), `internal/runner/followup.go` (`followState`, `prepareFollowUp`), `internal/runner/session.go` (`prepareResume`).
- Interfaces: produces
  - `(*run).agentPRFile() (text string, ok bool)`, moved out of `handBackText` and used by it, by `rawPRText` and by the store (F6);
  - `followState.prevAccount string` and `prevAccountFile string`: the previous run's stored `followup.md`, else its `pr.md`, and which of the two it was (F16). Read in both `prepareFollowUp` and `prepareResume` (F15).
- The store runs once, in `Run`'s deferred ending, before the final record write, on a detached and bounded context (F14), and only once `clearStateDir` has run in this execution (F25). A first run stores its `pr.md`. A follow-up or resume stores its `followup.md` when `storeReport` has not. A resume that wrote none stores `prevAccount` under `prevAccountFile` (D5073). A failed store or read warns.
- Tests: `TestPRFileIsStored` (finalize, pause, refused push, plain push failure, a pull request that could not be opened, a stage error), `TestPRFileSymlinkIsNeitherStoredNorPublished`, `TestPRFileIsStoredRedacted`, `TestAResumeCarriesTheEarlierAccount` (A pauses, B writes nothing and pauses, C reads A's; B writes `followup.md` and pauses, C reads B's; B's finalize fails, C reads B's), `TestAPlainFollowUpStoresNoPRFile`, `TestAStalePRFileIsNotStored`.
- Command: `go test ./internal/runner/ -run 'PRFile|EarlierAccount|HandBack|PRTitle|Resume|Pause' -count=1`
- Red step: `TestPRFileIsStored` finds no `pr.md` in the prefix.
- Depends on: none.
- Commit: `runner: store pr.md with the run's records (#6690)`
- Reviewer tier: opus, independent review (reads a file the agent controls).

### T5: `diagnose` shows the account

- Acceptance: `fugaro diagnose` prints **Agent's account** from the run's `followup.md`, else its `pr.md`: the first 40 lines, then `… full text: <object path>` when cut. With neither object it prints nothing about it.
- Files: `internal/cli/diagnose.go`, `internal/cli/diagnose_test.go`, `plugin/skills/working/reference/diagnose.md`, `console/docs/json-contract.md` (both list the JSON's fields).
- Interfaces: consumes the object names `pr.md` and `followup.md` in the run's prefix. Produces `account` (redacted, at most 60,000 bytes) and `account_path` in `--json`, both `omitempty`.
- Tests: `TestDiagnoseShowsTheAccount` (first run; follow-up holding both files shows `followup.md`; 41 lines is cut; terminal escapes neutralised by `multiLine`), `TestDiagnoseWithoutAnAccount` (no heading, no JSON members), `TestDiagnoseAccountUnreadable` (a warning; the rest still prints).
- Command: `go test ./internal/cli/ -run 'TestDiagnose|Docs.*(Diagnose|Contract)' -count=1 && go test ./plugin/... -count=1`
- Red step: `TestDiagnoseShowsTheAccount` finds no heading.
- Depends on: none. The tests write the objects themselves.
- Commit: `diagnose: show the agent's account (#6690)`
- Reviewer tier: standard.

### T7: the agent's summary of the task

- Acceptance: a first run's prompt asks for a two-sentence summary of what was asked, under `## Task`, first in `pr.md`'s description; the runner can split it from the account.
- Files: `internal/runner/task_summary.go` (new), `internal/runner/task_summary_test.go` (new), `internal/runner/prompts.go` (the `pr.md` line), `internal/runner/prompts_test.go`, `internal/runner/prflow.go` (`inlineText`'s cut becomes a parameter of a helper it calls; its own 200 stays, F21).
- Interfaces: produces `splitTaskSummary(body string) (summary, rest string)`: the first paragraph of the first `## Task` section, as one line cleaned as `inlineText` does, at most 400 runes; `rest` is the body without that heading and paragraph, so prose after it stays in the account (F29). No section or an empty one: `"", body`. A heading inside a code fence is not one.
- A follow-up's prompt does not change: it swaps the pending line only (D5072).
- Tests: `TestSplitTaskSummary` (table: present, absent, empty, 250 runes kept whole, over 400 cut, fenced, hand-back sections after it kept, prose after it with no heading kept), `TestThePromptAsksForATaskSummary`, `TestAFollowUpPromptAsksForNoTaskSummary`.
- Command: `go test ./internal/runner/ -run 'TaskSummary|Prompt' -count=1`
- Red step: `TestThePromptAsksForATaskSummary` finds no `## Task`.
- Depends on: none. Landed alone, `pr.md` only gains a short section.
- Commit: `runner: ask the agent for a summary of the task (#6690)`
- Reviewer tier: opus, independent review (an agent's prompt).

## Slice 2: the brief is a comment

### T2: post the brief

- Acceptance: a run with a task has exactly one brief comment on its pull request, a retried execution included, wherever the host can tell Fugaro's comments apart (F20). A follow-up that ends before its first agent stage posts nothing, unless finalize updates the pull request.
- Files: `internal/runner/brief.go` (new), `internal/runner/brief_test.go` (new), `internal/runner/prflow.go` (end of `openDraftPR`; `prFlow` fields), `internal/runner/runner.go` (before the first agent stage; finalize), and the tests that count or index comments (F11), `internal/e2e/bitbucket_test.go`, `internal/e2e/cloud_test.go` and `internal/cli/shared_job_e2e_test.go` included. The Bitbucket stand-ins in the first and last must answer `GET /user` and a comment listing (F28).
- Interfaces: consumes `gitprov.BriefMarker`. Produces `(*run).postBrief(ctx context.Context, pr gitprov.PR)`, best effort, and on `prFlow` `briefDone bool` and `briefURL string` (the comment's `gitprov.Comment.URL`, empty when unknown, F13).
- **The comment:** heading, footer, blank line, brief, marker, in that order (F19). The brief goes through `StripMarkers` and `redact`, gets a zero-width space after each `@` (D5076), and is cut to the host's body limit with a note of its own: `*(Cut by Fugaro: the brief is longer than a comment allows.)*`
- **Finding it:** a `Self` comment whose text equals the rendered one, line endings and surrounding space aside (F9). A resume ignores the marker's run ID when it compares, since its paused run posted the same brief (F3, F27).
- **`postBrief`** does nothing for a challenger arm, an empty task or `briefDone`. Otherwise it looks for the comment, posts when there is none, lists once more for the URL, and sets `briefDone`. When the listing fails or the host cannot tell `Self`, a resume whose pull request existed at bootstrap posts nothing and any other run posts. Each provider call is bounded by `statusCallTimeout`.
- **Called:** when the draft opens; for a follow-up or resume with a pull request, just before its first agent stage (F17, F23), so a release bump, a rebase or a failed preflight posts nothing there; and at finalize, after the pull request is known to be open and **before** `settlePR`, so the description can link it.
- Tests: `TestTheDraftCarriesTheBriefAsAComment`, `TestAFollowUpPostsItsBriefAndItsReport`, `TestAFollowUpWithNoInstructionsPostsNoBrief`, `TestARefusedFollowUpPostsNoBrief` (bootstrap, preflight), `TestARebaseRunPostsNoEarlyBrief`, `TestARetriedExecutionPostsOneBrief`, `TestAFailedBriefIsRetriedAtFinalize`, `TestAResumePostsNoSecondBrief`, `TestAResumePostsTheBriefItsPausedRunCouldNot`, `TestAResumeThatOpensThePullRequestPostsTheBrief`, `TestAChallengerArmPostsNoBrief`, `TestAForgedBriefIsNotTakenForTheBrief`, `TestTheBriefIsRedactedAndDefused` (marker, secret, mention, unclosed fence), `TestALongBriefIsCut` (GitHub and Bitbucket limits), `TestTheBriefsURLIsKnownAfterPosting`, `TestABriefWithoutSelfHasNoURL`.
- `TestReleasePendingTouchesNoPR` must pass **unchanged**.
- Command: `go test ./internal/runner/ -run 'Brief|ReleasePending' -count=1`; then, because the extra comment reaches tests across the package, once before the push: `go test -timeout 40m ./internal/runner/ -count=1`, `go test ./internal/e2e/ -count=1` and `go test ./internal/cli/ -run 'TestSharedJobEndToEnd|TestPublicationEndToEnd|TestPauseEndToEnd' -count=1`.
- Red step: `TestTheDraftCarriesTheBriefAsAComment` finds no comment.
- Depends on: T1 (the marker: without it a follow-up's brief suppresses its report).
- Commit: `runner: post the task brief as a comment (#6690)`
- Reviewer tier: opus, independent review (publishes the task text; redaction).

## Slice 3: the description is Fugaro's

### T4: the description and the title

- Acceptance: whatever a person did to the description during the run, finalize publishes the agent's account; a title a person changed stays.
- Files: `internal/runner/prflow.go`, `internal/runner/runner.go` (`rawPRText`, `prText`), `internal/runstore/runstore.go` (`PRRef`), `schemas/result.schema.json`, `schemas/run-summary.schema.json` with the field set in `TestSummarySchemaRoundTrip`'s fixture (F24), and the tests in F11 with the `prbody_*.md` and `spend_accuracy_result.golden.json` goldens, `internal/e2e/bitbucket_test.go` included.
- Interfaces: consumes `agentPRFile`, `prevAccount`, `postBrief`, `briefURL`, `splitTaskSummary`. Produces `PRRef.TitleDigest string` (`json:"title_digest,omitempty"`). `pr.desc` stays declared, marked retired, and is not written (F10).
- **Draft:** title `titleLine` (with the title rule); body notice, task line with the title as its summary, cleaned by T7's helper (only with a task), pending line, the four `withFixes` footers (F18), status section. The pull request opens before the comment exists, so once `briefURL` is known the runner replaces the task line with the linked one, once. With no URL the unlinked line stays (F20).
- **First run's finalize,** and every `settleText` ending: the same body, with the agent's summary in the task line (the title when it wrote none) and the rest of `pr.md`, or the no-account sentence, in place of the pending line. The title becomes `pr.md`'s only while the current one matches `TitleDigest`, compared as `descDigest` does today (draft prefix removed, trimmed).
- **`git.pr.early_draft: false`:** the final body with no status section, then the same one replacement of the task line.
- **Follow-up or resume (D5072):** when a whole line outside the status section is the pending line (surrounding whitespace and a CR ignored), replace that line and nothing else, even when the description has no status section (F26). Never the title.
- **A resume that opens the pull request** uses the draft's title and the full body.
- **Account of a follow-up or resume:** its `followup.md`, else `prevAccount`, without its title line when that came from `pr.md` and without its `## Task` summary (T7's helper), else the no-account sentence.
- Only the account is cut to fit the limit. It is scrubbed as today (`scrubDescription`).
- Tests: `TestAnEditedDescriptionStillGetsTheAccount`, `TestARenamedPullRequestKeepsItsTitle`, `TestTheDraftNeverShowsAPartialAccount`, `TestTheTaskLineLinksTheBrief` (draft, finalize, URL unknown), `TestTheTaskLineUsesTheAgentsSummary` (and the title without one), `TestNoPRFileSaysSo`, `TestAStoppedDraftGetsTheAccount`, `TestAResumeSwapsThePendingLine` (person's edits kept, CRLF, line deleted, status section deleted, account from `prevAccount` with no title or `## Task` left in it), `TestAFollowUpLeavesAPersonsDescriptionAlone`, `TestAResumeThatOpensThePullRequestWritesTheAccount`, `TestALongAccountIsCutAlone`, `TestTheFootersStay`, `TestEarlyDraftOffHasTheNoticeAndTheTaskLine`.
- Command: `go test ./internal/runner/ -run 'Account|TaskLine|Renamed|PendingLine|Description|PRTitle|OpenedBy|EarlyDraft|HandBack|NoPRFile|OpensThePullRequest|Footers|DescDigest|Draft|ResumeNoPR' -count=1 && go test ./internal/runstore/ ./schemas/ -count=1`; then once before the push: `go test -timeout 40m ./internal/runner/ -count=1`, `go test ./internal/e2e/ -count=1` and `go test ./internal/cli/ -run 'TestSharedJobEndToEnd|TestPublicationEndToEnd|TestPauseEndToEnd' -count=1`.
- Red step: `TestAnEditedDescriptionStillGetsTheAccount` finds the edited text and no account.
- Depends on: T2 (the description points at the comment and drops the brief), T3 (the account's reader and `prevAccount`), T7 (the summary).
- Commit: `runner: always publish the agent's account in the description (#6690)`
- Reviewer tier: opus, independent review.

### T6: documents and help

- Acceptance: no document says an edited description is kept, or that the whole brief is in the description.
- Files: `docs/design/v1.md` (§3.3's bucket layout; §4.1's finalize steps 4 and 6 and "Finalize for a follow-up"; §4.2a Description and Follow-ups; §4.4's marker list), `docs/git-providers.md` (early drafts, partial title and body, the marker), `docs/gcp-live-checklist.md` (Check 24, which expects an edit to be kept), `internal/cli/run.go` (`--title` and the text on a missing `pr.md`), `website/content/cli-reference.md` (generated), and the next release's `docs/releases/` notes: the file if it exists, else the text in the pull request's body for the release to take.
- Tests: the Docs tests that pin these sentences, changed with them.
- Command: `go run ./ee/clidoc && go test ./ee/clidoc/ -count=1 && go test ./internal/cli/ -run 'Docs|RunTitle' -count=1`, then `npm run check` in `website/`.
- Red step: none; the check is that no pinned sentence states the old behaviour.
- Depends on: T4 (it describes what T4 ships).
- Commit: `docs: the pull request description is Fugaro's (#6690)`
- Reviewer tier: standard.

## Parallel execution

| Level | Tasks |
| --- | --- |
| 1 | T1, T3, T5, T7 |
| 2 | T2 |
| 3 | T4 |
| 4 | T6 |

Critical path: T1 → T2 → T4 → T6.

**Edges kept**

- T2 needs T1: T1 is already the small shared shape, so a contract would repeat it.
- T4 needs T2: behaviour. Landing T4 first would leave runs with no brief on the pull request.
- T4 needs T3 and T7: interfaces, but both are in level 1 and off the critical path, so a contract gains nothing.
- T6 needs T4: documents must not describe what has not shipped.

**Edges broken:** T5 needed T3 only for an object name that is fixed here, so it waits for nothing; no contract task is needed.

| Shared file | Writers | Levels |
| --- | --- | --- |
| `internal/runner/runner.go` | T3, T2, T4 | 1, 2, 3 |
| `internal/runner/prflow.go` | T7, T2, T4 | 1, 2, 3 |
| `internal/e2e/bitbucket_test.go` | T2, T4 | 2, 3 |

## Checks and after-deploy steps

No live check. U1 (Bitbucket's comment limit) is settled by any Bitbucket run with a long brief; a refusal there is a warning. After deploy: `fugaro update`, nothing else. Runs in flight keep their old image and behaviour. T6 writes the release note.

## Considered and declined

- Linking a brief tracked in the repository (D5071).
- Rebuilding the whole description from a follow-up (D5072).
- A summary cut from the brief by the runner, or a separate model call for one (F12).
- Hiding the marker on Bitbucket: the report marker has the same known cosmetic issue.
