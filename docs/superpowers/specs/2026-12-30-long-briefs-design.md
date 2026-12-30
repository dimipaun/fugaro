# A work item's long brief lives in the runs bucket

Issue: #7546. Status: approved by the owner, 2026-12-30.

## Why

An item's brief holds at most 2,000 characters, so a real task (goal, where to look, acceptance criteria, what is out of scope) has to be cut before it can be queued. The same file works whole with `fugaro run --task-file`. All items of a node share 32 KB and the decision agent reads them, so a higher limit only moves the problem.

## Approaches

1. **Runs bucket, new folder: the owner's pick (2026-12-30).** Keeps long text out of the database. Costs a wider write permission for launchers and a clean-up rule.
2. Project database, in a node of its own. No permission change, but long text lands in the budget database.
3. A higher limit. Smallest change, but about four 8,000-character briefs fill a node.

## Design

**What is stored.** A brief over 2,000 characters goes to `briefs/<sha256 of the text>` in the runs bucket. The name is the hash, so there is no separate pointer, and the same text is stored once. Filing it again rewrites the same bytes, so the clean-up sees a fresh object.

**What the item holds.** A new field, `brief_sha256`, beside `brief`, which then holds a summary: the start of the text, cut to 300 characters. Short briefs stay inline as today.

**Approval.** `brief_sha256` is part of the digest a person approves, so an approval covers one exact text. Another text is another hash, and the approval is gone.

**Launch.** The launcher reads the object and hashes it. If it matches, the run is briefed with the whole text, as with `--task-file`. If it does not match, or the object is gone, nothing starts and the item is blocked with the reason on it. A read that merely failed is tried again on the next cycle.

**Limit.** 64 KB. `fugaro run` has no limit to copy.

**Commands.**

- `fugaro backlog add --brief-file FILE` takes a long file as it is.
- `fugaro orchestrator patch`: an item in the patch may name `brief_file` instead of `brief`. The CLI stores the text and replaces the name with the hash and the summary, so a path never reaches the state.
- `fugaro orchestrator state --item ID` prints one item with its whole brief, so the person approving can read what they approve.

**Permission.** The launchers' write condition on the runs bucket gains `briefs/`. The hosted orchestrator's account uses the same condition. Run accounts do not get it. `fugaro update` applies it. Before that update, a long brief is refused with "run fugaro update".

**Clean-up.** Once a day the daemon deletes the briefs that no item in any of the project's nodes names and that are over 7 days old. Deleted copies are purged after 7 more days, like the bucket's other folders. If any node cannot be read, nothing is deleted.

**Older versions.** An older daemon would skip the unknown field and launch the summary alone. So the state document goes from version 8 to 9, which older versions refuse. Migration keeps existing approvals, as the earlier steps do. Every CLI has to be upgraded, which the required-version check already enforces after `fugaro update`.

## Not included

- Briefs of plan tasks and of items from issues, which already point at text elsewhere.
- Editing a stored brief in place: a new text is a new brief.
- The console and mobile app: they show the summary.

## Tests

- A 2,695-character file is queued, approved and launched, and the run's task is the file's text.
- A changed or missing object starts nothing and blocks the item; a failed read is retried.
- A new text drops the approval.
- A version 8 document with an approved item is migrated with the approval still valid.
- An installation at the previous release converges with `fugaro update`, and launchers can write `briefs/` and nothing else new.
- Clean-up keeps a brief that any node names, and deletes nothing when a node cannot be read.

## Left to the builder

File layout, helper names and the exact error wording (one line, under 140 characters).
