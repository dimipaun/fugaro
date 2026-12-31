# `fugaro watch` shows your own work (#7547)

Issue: #7547. Status: approved by the owner, 2026-12-30.

## Why

On a project with several people, `watch` mixes everyone's runs. A person's own are hard to find, and they cannot act on the rest. The ready list under the runs is slow and duplicates what the git host shows better.

## Goals

- `watch` shows your own work by default. `e` in the screen, or `--everyone`, shows all.
- The ready list is gone from the screen and from text output.
- `--json` does not change: every row, and `ready[]`, which the console's review inbox reads.

Not goals: `runs ls`, the console, the mobile app, a per-person spend total, and moving queue items to their approver (the owner kept the simple move, 2026-12-30).

Must not happen: your own run hidden, or a project-wide kill that looks as if it stops only your runs.

## Approaches

- **Filter what is read (the owner's choice).** The bucket scan stops at another person's `task.json`. Fewer reads; `e` needs a rescan.
- **Filter what is drawn.** Read everything, hide rows. `e` is instant; the scan costs what it does today.

## Design

**Who is "me".** The names the daemon accepts as its person (`approvers`): the config's `user` or git email, the queue's person, the Google login. Compared without case. With none of them known, `watch` shows everyone and says why in one line.

**The scan.** `task.json` is read first and names the launcher (`requested_by`, the value `launch.json` copies). When it names somebody else, the scan reads nothing more of that run and remembers its ID, so later scans read nothing for it. That saves two to four reads per run on the first scan and all of them after it. A task that is unreadable or names nobody is read and shown as today.

**Running rows.** They come from the database, not the scan, and the registry entry already names the launcher (`requestedBy`). `watch` starts reading that field and filters on it when drawing. An entry with no name stays visible.

**`e`.** It shows everyone's running rows at once and starts a scan that reads the runs it had skipped. Until that scan lands, the header says `everyone · loading`. Going back to `mine` is immediate.

**Header.** `mine · e: everyone · 3 running by others`, or `everyone · e: mine`. The count is of running rows only, because the scan no longer knows the state of other people's queued and finished runs. Text output prints the same without the key.

**Flags.** `--launched-by` replaces the default, so there is no "mine" and `e` does nothing. `--everyone` with `--launched-by` is refused. `--json` scans everything, and `--everyone` changes nothing there. The view for a project with no budget backend filters its rows the same way.

**Totals and `K`.** Totals and caps stay the project's. The `K` prompt already says WHOLE PROJECT; it gains the count, `4 running, 3 by others`.

**Orchestrator lines.** An item another person approved is hidden under `mine`, by matching its ID to the approval on the item. An item nobody approved, or whose approval is unknown, stays. The headline counts stay the daemon's own. Under `everyone`, held items read `2 for alex's orchestrator to start`.

**Ready list.** Removed: the section, `watch`'s `gh` and Bitbucket lookups, `--no-pr-state` and their tests. The lookup itself stays, because `fugaro plan status` asks it whether a pull request merged; only the half that serves a screen goes (`Filter`, `Note`, `Version`, `Settle`, the retry clock). A finished run keeps its pull request link for as long as its row shows. `fugaro runs ls` and the git host answer "what is ready".

## Tests

- The scan reads only `task.json` for another person's run, and nothing for it on the next scan.
- After `e`, a scan returns those runs.
- Your own run shows under each of your names; a run with no launcher shows.
- `--json` output is the same with and without another person's runs filtered.
- The `K` prompt counts the hidden runs.
- An item approved by another person is hidden, and an unapproved one is not.

## Left to the builder

Exact wording, where the header sits, and the docs that name the flag or the list: the CLI reference, the `working` skill's `status.md`, `scripts/live-checks/lib/fugaro-surface.tsv` and the release notes.

One pull request: the ready list goes first, then the default, a commit per task.
