# A person's commits are theirs: reconciliation

`spec.md` as amended here; where they disagree, this wins. Checked against `origin/main` at `9b081ff4e0`, 2026-12-29.

Two parts: `gate` (the daemon, ships in the CLI) and `push-check` (the runner, ships in the job image). Each ships alone.

## Assumptions

- A1. "A person's commit" is any commit no run's record accounts for, a bot's or another tool's included.
- A2. A first run is not covered: its branch is its own, and `Push` refuses a tip the run never had.
- A3. An agent session that runs `fugaro run --pr N "text"` launches as the person whose session it is.

## What the repository already has

| Spec concept | What the repository has |
| --- | --- |
| The pull request's head | `gitprov.PRInfo.HeadSHA`, compared with `gitprov.SameCommit`; the daemon opens a host with `orchestratorTriage.provider` |
| The newest run, and the newest that pushed | `resolvePR`: `prChain.Runs[0]` and `prChain.Previous` |
| Refused and busy | `ErrFollowUpRefused`, `ErrFollowUpBusy` and `followUpBusyLimit` (24 hours) |
| One place every push goes through | `run.push` (#7346) |
| Commits added since the last session | `restored.Moved`, shown only to a resumed session |
| "Never undone for being beyond the brief" | `scopeNotes`, which says it for `beyond` and not for `differs` |

## Findings

**gate**

- **F1 Gap.** `LaunchFollowUp` cannot tell a retry from a release bump or a new approval: `FollowUpRequest` holds the item, the run ID and the spec → R1.
- **F2 Gap.** A ladder run is not an attempt and leaves no intent. The item names its last one in `Escalation.RunID` → R1.
- **F3 Gap.** A resumed run has a new ID that no intent names. Without a rule, an attempt that paused and resumed would read as somebody else's run → R1.
- **F4 Gap.** The resident service re-issues follow-ups too (`residentLauncher.LaunchFollowUp`). It has no host to ask, and its refusal cannot reach the item → R2.
- **F5 Exists.** The spec's warning about `blocked` holds: `startable` admits it. A refusal in the launcher is safe, because committing the retry's intent already cleared the approval. For the ladder, a refusal asks the item's own question.
- **F6 Wrong.** `the orchestrator retries it once` is untrue where no daemon runs: `registerLaunchItem` records the item all the same → R3.

**push-check**

- **F7 Wrong.** A follow-up does not push only at its end. A pause pushes its work in progress (`pauseCheckpoint`) → R5.
- **F8 Wrong.** `endUnchanged`, the ending the spec's case resembles, records outcome `none` and class `branch_moved`; neither is true here → R6.
- **F9 Gap.** `fugaro run --pr N --review-run R` puts a review's findings into the task text, so the implement stage works on findings → R9.
- **F10 Gap.** R6 of the rigor table blocks a `differs` finding in every mode but Hotfix, and with no judge `fixable` hands the fixer every finding of the round. Leaving one out of the prompt alone would keep the run a draft → R7.
- **F11 Gap.** The task decoder is strict (D4827), but `launch.json`'s readers ignore a field they do not know. It is written after the execution starts, so it is read at the push and not at the start → R9.
- **F12 Exists.** A rebase keeps author, author date and subject. Tried in a scratch repository, through a conflict: all three were unchanged → R4.
- **F13 Gap.** An independent review run has no previous run and no list, so it can still call a person's commit out of scope. The fix round it feeds is a follow-up, and R5 covers that.
- **F14 Wrong.** Judging each commit alone, as the spec's rule reads, misses stacked commits. Tried: two commits on one line or on adjacent lines, or a file added and then edited, all reverted: none was flagged. Judging every run of consecutive commits as one change caught all of them, and #7345's shape (three of four undone), and left an edit that improves a stacked line alone → R5.
- **F15 Wrong.** The same rule cannot see a rebase that drops a commit in a conflict: the base changed the lines around it → R10.
- **F16 Wrong.** "The safe error is to protect a commit too many" holds for the push and not for the findings, where it hides a scope finding on a run's own work → R4, R7.
- **F17 Gap.** `fugaro followups --launch` starts runs from a record's deferrals. From a `person` one it would start a first run told to replace the person's change, which A2 leaves unchecked → R7.
- **F18 Gap.** A run killed during a push records `pushing_head` and maybe an older `pushed_head`; either may be the head → R1, R4.
- **F19 Exists.** #7352, which the spec waits for, is merged, and #7360 after it.

## Decisions

| # | Question | Answer (owner, 2026-12-29) |
| --- | --- | --- |
| D5490 | How does the runner know a person asked for an undo? | **A mark in `launch.json`.** As recommended. `fugaro run --pr` with the person's own text writes one optional field; absent or unreadable means no allowance. R9 has the details. |
| D5491 | Does a hand launch keep its automatic retry? | **Yes, only on an untouched pull request.** As recommended. It amends D3620, which stands otherwise. |
| D5492 | Gate the daemon only, add a check in the runner, or refuse such pull requests? | **The gate and the runner's check.** As recommended (approach B). |

## Resolutions

- **R1 (F1–F3). Untouched.** `FollowUpRequest` gains `Retry`, true for an attempt after the first under one approval and for the ladder's `escalate`, and `Own`, the item's runs: its intents' runs, `RunID` and `Escalation.RunID`. A run that resumes an own run is own. A run's head is its `pushed_head` or its `pushing_head`; with only a `pushing_head`, its `start_sha` too, since that push may not have landed. The gate refuses when the host's head is none of `Previous`'s, or when the newest launched run that is not a review or an evaluation is not own. A head that differs within 5 minutes of the last run's end is busy, not refused: a host can lag, and a refusal is final.
- **R2 (F4). Re-issue.** The daemon checks again on every re-issue. The resident service does not: it only starts a task the daemon stored after the gate passed, and R5 covers the rest.
- **R3 (F6). The line.** `If it fails, a running orchestrator retries it once, unless the pull request has moved on.` Printed on stderr, only when this launch was recorded as a work item.
- **R4 (F12). The list.** `follow_up.person_commits` in the run record: full commit names, oldest first. Built once at the start, for a follow-up and a resume alike, before any agent runs, and held in memory from then on. The rebase run matches old to new by author, author date and subject; several matches are all kept. A computed empty list is written as `[]`: only an absent one makes the next run walk back. A list that rests on a record that could not be read, or on a head no longer on the branch, is marked `person_commits_unsure`, and the mark is inherited.
- **R5 (F7). The check.** It sits in `run.push`, so a pause, a rebase and the last push all meet it. With an empty list it does nothing. It judges file by file, for each run of consecutive listed commits as one change (F14), on the commit to be pushed, in a temporary index, with the repository's own git settings that change how a patch applies switched off. A check that cannot run refuses the push.
- **R6 (F8). The ending.** Status `failed`, outcome `draft`, class `unclassified`, for a follow-up and a rebase alike; `endRebase` writes outcome `none` today and learns this one. The work is saved with `saveWork`; the pull request gets one note and keeps its state. A pause whose push is refused ends `halted`, as every pause that is not taken does, with the same note.
- **R7 (F10). The findings.** A `beyond` or `differs` finding on a file that only a person's commits changed is a deferral, in every mode, with or without a judge, unless its class is security or data loss or its impact is 5, or the list is unsure (F16). It is taken out where `triageRound` answers, which all three review levels read, and before both of the policy's splits, the one at the stop included. It is recorded in `deferred` alone, with a new source, `person`. `fugaro followups` skips that source (F17). A round left with nothing else ends as a round whose findings were all deferred.
- **R8. Fixing stays possible.** The allowance is what the implement stage undid, read from the working tree when that stage ends, or when it pauses: a stage may leave its edits uncommitted. Everything a later stage undoes is refused.
- **R9 (F9, F11). The mark.** `person_instructed: true`, written only by `fugaro run --pr` with text or `--task-file`, and never with `--review-run`. A resume copies the paused run's.
- **R10 (F15). A commit lost in a rebase.** In a rebase run, a listed commit with no counterpart refuses the push, unless its change is already on the base.

## Hard questions

- **Can the gate strand work?** It hands the item over with the reason. A new approval or `fugaro run --pr N` continues it.
- **Can an agent forge the mark?** It holds no bucket credential, and `launch.json` is written once. A forged mark would only bring back today's behaviour.
- **Does anything here make a pull request ready that was not?** R7 can: a run whose only blocking findings are about the scope of a person's commit now ends `ready`. The spec asks for that. A security or data-loss finding, or one of impact 5, still blocks whatever its scope.

## Open tensions and items

- A trusted comment that says "revert X" is not the launcher's own text. A follow-up launched with no text that acts on it is refused at the push, and the reason says why. Saying it in the launch text works.
- A person who force-pushes makes the list unsure for the rest of that pull request: their commits stay protected, and scope findings are handled as today.
- Older CLIs drop a deferral whose source they do not know, so they skip `person` ones too.

## UNVERIFIED

- **U1.** That #7345's fix stage was handed a `differs` finding. Its run record would say; the reporter has it. Nothing here depends on it.
