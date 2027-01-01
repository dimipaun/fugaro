# A person's commits are theirs: reconciliation

`spec.md` as amended here; where they disagree, this wins. Checked against `origin/main` at `d6ebbcbf39`, 2026-12-29.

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
- **F19 Wrong.** Judging a whole file misses one hunk undone out of two, and a change whose neighbourhood an earlier run edited. Judging each hunk with one line of context catches both, but not a function added mid-file, whose neighbours also meet at the end of the added block: its deletion is missed, or a fix inside it is flagged. Widening the context until the change is unmistakable settled all 22 cases tried, undone and honest alike → R5.
- **F20 Gap.** The ladder's rebase is the item's own run and pushes a head of its own, so a pull request a person pushed to would read as untouched right after it → R1.
- **F21 Gap.** An ordinary follow-up can rewrite history too: `PushExisting` pushes with a lease. The recorded names would then be on no branch → R4, R10.
- **F22 Exists.** #7352, which the spec waits for, is merged, and #7360 after it.

## Decisions

| # | Question | Answer (owner, 2026-12-29) |
| --- | --- | --- |
| D5510 | How does the runner know a person asked for an undo? | **A mark in `launch.json`.** As recommended. `fugaro run --pr` with the person's own text writes one optional field; absent or unreadable means no allowance. R9 has the details. |
| D5511 | Does a hand launch keep its automatic retry? | **Yes, only on an untouched pull request.** As recommended. It amends D3620, which stands otherwise. |
| D5512 | Gate the daemon only, add a check in the runner, or refuse such pull requests? | **The gate and the runner's check.** As recommended (approach B). |

## Resolutions

- **R1 (F1–F3). Untouched.** `FollowUpRequest` gains `Retry`, true for an attempt after the first under one approval and for the ladder's `escalate`, and `Own`, the item's runs: its intents' runs, `RunID` and `Escalation.RunID`. A run that resumes an own run is own. A run's head is its `pushed_head` or its `pushing_head`; with only a `pushing_head`, its `start_sha` too, since that push may not have landed. The gate refuses when the host's head is none of `Previous`'s, or when the newest launched run that is not a review or an evaluation is not own. Where `Previous` is a rebase run, its `start_sha` must in turn be a head of the run that pushed before it, back to a run that is not a rebase (F20). A head that differs within 5 minutes of the last run's `finished_at` is busy, not refused: a host can lag, and a refusal is final. A run with no `finished_at` has no such window. **Amended by the owner, 2026-12-29 (#7394):** a retry also accepts the `start_sha` of the first attempt under its approval, when that attempt pushed nothing: the person approved the item over that commit. Nothing wider: a resume's or a rebase's start does not count, and a later push by a person still stops the retry. **Amended for #7395:** a release bump's start is judged as a rebase's is, for it too starts on whatever it finds; a resume's needs no judging, since it runs only on the commit its pause left. The item's ladder runs are those the audit log names as well. A run's head is also its `cut_head`, or one of its `cut_heads` (#7474), a push that may have landed after the run stopped looking. A run cancelled before it wrote a record is passed over, unless it reads as pushed (#7459).
- **R2 (F4). Re-issue.** The daemon checks again on every re-issue. The resident service does not: it only starts a task the daemon stored after the gate passed, and R5 covers the rest.
- **R3 (F6). The line.** `If it fails, a running orchestrator retries it once, unless the pull request has moved on.` Printed on stderr, only when this launch was recorded as a work item whose approval has an attempt left (#7392).
- **R4 (F12). The list.** `follow_up.person_commits` in the run record: full commit names, oldest first. Built once at the start, for a follow-up and a resume alike, before any agent runs, and held in memory from then on. A run whose commit to push does not descend from the one it started on, a rebase or not, matches old to new by author, author date and subject before it pushes, and records the new names beside the old, since the push may not land; several matches are all kept. In memory the starting names stand, because the check compares against the start. The list built at a start holds only commits on the branch. A computed empty list is written as `[]`: only an absent one makes the next run walk back. A list that rests on a record that could not be read, or on a head no longer on the branch, is marked `person_commits_unsure`, and the mark is inherited. **Amended for #7459:** the walk starts from the newest later run on the branch whose `cut_head`, or one of `cut_heads` (#7474), landed, when there is one. The runner finds it by listing the runs since `previous_run`, only when the branch has moved past that run's head and the task does not say `previous_run_newest`. It reads at most 200 records, newest first; past that the list is marked unsure (#7474).
- **R5 (F7). The check.** It sits in `run.push`, so a pause, a rebase and the last push all meet it. With an empty list it does nothing. It judges hunk by hunk, each alone. The context starts at one line and widens until the hunk applies in reverse and not forward to the start commit: that is "in place", and a hunk no context places is skipped. With the same context, a hunk that applies forward and not in reverse to the commit to be pushed is undone (F19). A file with no hunks, a binary one, is judged whole. Beside each commit it judges every range of the list in which each commit is the next one's first parent, as one change (F14). Only files that differ between the start and the commit to be pushed are read, and in each only the listed commits that touched it, so a run that left them alone costs nothing. It works in a temporary index, with the repository's own git settings that change how a patch applies switched off. A check that cannot run refuses the push. **Amended (#7429):**
  - A hunk an earlier run edited is judged by what is left in its place, while the start still has the lines at or beside both its ends. If it only added lines, half of them must still be the person's.
  - Each of several identical hunks is told apart by up to 200 lines around it, and judged alone.
  - Added lines that are as often in the file as at the start were moved, not undone, where one of them at least is nowhere else in the file, and none such is now under a line of the start it was not under: a function's first, a loop's, an else, a TOML or INI section's (#7492). Of such lines that are alike, each is told apart where the lines beside it are unchanged.
  - A path the person deleted is an undo only when half of what they deleted, or more, is back.
  - A file that is gone undoes every change that was in place in it, unless a merge of the base took it away, or the change lives on in another file the run added or changed (a rename, a split, a join). A changed file must have gained it since the start, or gained another change of the same gone file (#7492). A new file is a rename where each has half of the other's lines, and the new one half of those no other file has (#7492).
- **R6 (F8). The ending.** Status `failed`, outcome `draft`, class `unclassified`, for a follow-up and a rebase alike; `endRebase` writes outcome `none` today and learns this one. The work is saved with `saveWork`; the pull request gets one note and keeps its state. A pause whose push is refused ends `halted`, as every pause that is not taken does. The note and the ending are written once, at the last push; a halt or a cancel outranks `failed`, as in `endUnchanged`.
- **R7 (F10). The findings.** A `beyond` or `differs` finding on a file that only a person's commits changed is a deferral, in every mode, with or without a judge, unless it needs the owner, is unscored, has class security or data loss or impact 5, or the list is unsure (F16). It is taken out where `triageRound` answers, which all three review levels read, and before both of the policy's splits, the one at the stop included. It is recorded in `deferred` alone, with a new source, `person`. `fugaro followups` skips that source (F17). `findings.json` keeps the finding, once and with the highest severity a round gave it, so an unattended merge still sees it and stops on it as before; such a merge files no work item for it either, reading the same `deferred` entry (owner, 2026-12-29, #7415). A copy or a rename of a file a run changed, at 25% alike or more, in one commit or across the branch, counts as the run's where git names that file as the source. A finding set aside that a later round repeats, once the run changed its file too, is the run's: its entry takes the source `table`, so work is filed for it. A merge of the base or a rewrite of the branch is no such change. A read of git that fails, or takes over a minute, sets nothing aside and takes nothing back (#7507). **Amended (#7608):** a finding this rule covers that stays in its round after one of those three, repeated or new, is weighed and fixed as today, but its entry has the source `person` whoever deferred it, and one still open when the run ends gets such an entry too. So no work is filed for it, and the report and the pull request list it apart. Whose the file is goes by the branch as the run found it and by the run's own commits since, which carry its `Fugaro-Run` trailer: a commit without it, pulled in during the run, is a person's, unless the run is its committer and did not rewrite the branch: its hooks were bypassed. An edit in a merge counts where the merge differs from git's own merge of its sides. A rewrite puts the trailer on the commits it carries over, so there a listed commit is known by its author, date and subject, and the run's amend of one counts where its parent stayed; a late commit is known by its author, so one by the person the run commits as reads as the run's. Where a read fails, it is a person's, and git is asked again when the run ends; with no person's commit on the branch, or with a merge of more than two heads on it at the start, findings are filed as before. A finding set aside that a later round scores as one of the exceptions above is handled as today. Where that round ships, its entry takes the source `table`, so work is filed for it, but for one that needs the owner, which keeps its entry (#7645). Where that round blocks, the entry goes: the finding is the run's to fix. Where the record dropped such entries past its cap, a merge files only the findings the record names under another source, and says how many it left out. A round left with nothing else ends as a round whose findings were all deferred.
- **R8. Fixing stays possible.** The allowance is what the implement stage undid, read from the working tree when that stage ends, or when it pauses, untracked files included: a stage may leave its edits uncommitted. For a marked run that tree is the check's start, so a later stage may not undo another hunk of the same file. It also covers a commit that stage dropped from the branch (R10). A rebase run has no allowance, though its conflict stage is named `implement` too. Everything a later stage undoes is refused.
- **R9 (F9, F11). The mark.** `person_instructed: true`, written only by `fugaro run --pr` with text, `--task-file` or `--owner-ruled`, which are all the person's own words, and never with `--review-run`, even beside such text: the runner cannot tell the two apart in one brief. A resume copies the paused run's.
- **R10 (F15, F21). A commit lost in a rewrite.** In a run that rewrote the branch, a listed commit with no counterpart refuses the push, unless its change is already on the base. **Amended (#7429):** so does a listed commit that kept its name and lost a hunk to the base's side of a conflict. It passes where the commit's new form changed anything in that place, where that place is now empty although the hunk replaced or removed lines there, and where the branch has the hunk in the end. The base is not read there, so its side taken is refused.

## Hard questions

- **Can the gate strand work?** It hands the item over with the reason. A new approval or `fugaro run --pr N` continues it.
- **Can an agent forge the mark?** Repository code that reaches the job's token can write a run's records (`SECURITY.md`). A forged mark, or a forged list, only brings back today's behaviour.
- **Does anything here make a pull request ready that was not?** R7 can: a run whose only blocking findings are marked `beyond` or `differs` on a person's commit now ends `ready`, as the spec asks. That includes a lesser bug a reviewer marked `beyond`; the pull request lists it. The review prompt says these commits are in scope, so a bug in one should carry no such mark. The exceptions in R7 still block.

## Open tensions and items

- A trusted comment that says "revert X" is not the launcher's own text. A follow-up launched with no text that acts on it is refused at the push, and the reason says why. Saying it in the launch text works.
- A person who force-pushes makes the list unsure for the rest of that pull request. Every commit no record explains is then protected, the runs' own earlier ones included, so a later run that restores code one of them replaced is refused. Scope findings are handled as today.
- An undo is missed when the undoing edit changes a neighbouring line as well.
- Blank lines, trailing spaces and line endings are not protected, on purpose: a formatter must pass.
- Also missed (#7429): a hunk whose lines and neighbours an earlier run both rewrote; added lines an earlier run replaced for the most part, since deleting a run's own work is honest; a line the file has once, dropped while the same is added elsewhere under no other function or section; a change in a file an earlier run renamed.
- Also missed (#7492), lines moved: under another Markdown heading; to a function whose header the run changed too; into a block comment; under a header that is in the file twice, where the lines beside that header changed too.
- Also missed (#7492), files: a small file replaced by one with the same boilerplate, where no third file has it; a file deleted while another that had its lines is renamed; a change of a deleted file that another file already had, where that one gained another of its changes.
- Also missed (#7492): a text file the person deleted, back with CRLF line endings; a binary file they deleted, back with one byte changed.
- A person's edit lost in a merge of a base that renamed or deleted the file is missed: the check cannot tell it from the base's own removal.
- A hunk lost in a rebase is missed where the base rewrote the lines beside it too. Refusing it would refuse a rebase onto a base that rewrote that code and made the change moot.
- Moving a person's added lines to another file, while theirs stays, is refused.
- Moving a person's added lines to another function that was there, or lines the file has elsewhere too, is refused (#7492): the check cannot tell it from a guard taken away. Lines moved to a new function pass, called or not.
- Moving a person's key to another TOML or INI section, or their lines to another branch of an if, is refused, even when it is an improvement (#7492).
- Two files with the same change of the person's, joined with that change once, in a helper, are refused: the file that stays had the lines already (#7492).
- A key moved past a row of a nested array is refused where the row ends in no comma and the array's first line does not end in `[` (#7492), or where the row is one bare word, as `[true]` is (#7608).
- A key moved to a `[section]` whose name is quoted, a number or has a comma is missed after an array that ends behind its last item or in an indented `]`, or a line that ends in a stray `[` (#7608).
- Git names one source for a copied file, the closest. So a copy of a run's file that is closer to another file of the branch reads as the person's while the run's file still exists (#7507).
- A finding set aside that no later round repeats stays a person's, even when the run then edits its file (#7507).
- A commit of the run's own that lost its trailer, or another run's pulled in, reads as a person's, so no work is filed for a scope finding on it; the pull request lists it (#7608).
- An entry made because a read failed stays when no later round repeats the finding (#7608).
- An edit the run makes in a person's file while it merges a base that changed that file too, or by amending the person's commit, reads as no change of the run's. A person's late commit that the run rebased reads as the run's (#7608).
- A finding on a commit a person pushed during a branch's first run or on a branch that had none at the start, or during a run whose list is unsure, is filed as today. So is a lesser bug in a person's commit, and what the merge ladder's own review finds there: R7 covers scope findings, and that review states no scope (#7608).
- Renaming a person's file and changing most of what only it had is refused (#7492).
- The check has the push's own time limit. On a very long list of commits it can run out, and the push is refused.
- A fix that restores the old code of a person's change is refused, even when it is a good fix. The prompts say so (T3).
- A version a person bumped, and the base bumped further, is refused where a rebase keeps the base's (#7492): the check cannot tell a newer value from a lost edit.
- Older CLIs drop a deferral whose source they do not know, so they skip `person` ones too.

## UNVERIFIED

- **U1.** That #7345's fix stage was handed a `differs` finding. Its run record would say; the reporter has it. Nothing here depends on it.
