# State version 10

What landing and the next-move step store. The plan calls it version 8; the code was already at 9. Types: `internal/orchestrator/state.go`.

## Who raises it

- `fugaro update` writes `10` to `config/policy/orchestrator_state_version` once the same run has applied this release's image to the credentials service and the services that share its image (the intake, the voice service, the resident orchestrator), or found it applied. A recorded image alone is no proof. Otherwise it warns with the cause, and the next update tries again. The coordinator's front door reads the state too, and its image names no release, so an installation that has one is held; no flag deploys it yet. It writes no state node, and the number is never lowered.
- Until then every writer reads and writes version 9. A version 10 field in a version 9 node is refused before it is written, because the older service refuses the whole node.
- After it, each node goes to 10 on its next write. A new plan or queue starts at 10.
- A number that cannot be read counts as not raised; the next read asks again.
- A daemon of an older release stops at a version 10 node and says an update is due.

Only the version changes: no approval, run or digest moves.

## On an item

None is part of what a person approves, so none moves the approval digest.

| Field | Meaning | Written by | Read by |
| --- | --- | --- | --- |
| `landing` | `step`, and `at`, when it began | LD7 | LD7 after a restart |
| `last_move` | `move`, `at`, and `head_sha`, the head it was picked for | MV4, MV5, MV10 | MV2, the landing gate |
| `runs_left` | what is left of the limit the approval stored; 0 is spent, absent is below | MV3 | MV2, MV5, MV6 |
| `runs_kept` | what was left of the count when the approval came off, 0 once the runs are used up | RA1 | a session's approval, which goes on from it |
| `split_from` | the item this one is a piece of | `work_item_inherit`, sent by MV6 | MV3, MV6, the landing gate |
| `land` | a person's word: `by`, `at`, and `head_sha`, the only head it is good for | AI2 | LD6 |
| `footprint` | the plan's globs for the task; absent is unknown, never "nothing" | the plan import | MV6, the landing gate |

`move` is one of the names in [next-move.md](next-move.md). `step` is checked as a name only: a word this release does not know is one a newer release wrote.

`landing.step` is one of:

| `step` | Meaning |
| --- | --- |
| absent | the pull request is still at the gates |
| `merge` | the intent is committed and the merge may have been asked for: after a restart the host is asked first |
| `readying` | as `merge`, for a draft the judge lands: it may have been marked ready |
| `ready` | that pull request was seen ready, and is merged once every gate passes again |
| `person` | the gates need a person; the step still reads the pull request, and lands it once they pass |
| `called-off` | no intent is open; another daemon may have been marking the draft ready |
| `refused` | the host refused the merge; only a person's answer or a new word to land tries again |

A landing that ends in `readying` or `ready` without a merge names a person, or makes the pull request a draft again first. On Bitbucket the credentials service changes the draft, for the daemon only.

With two daemons, one may mark a draft ready while the other ends that landing. So a landing called off while `readying` leaves the step `called-off`: at its first cycle after 10 minutes a daemon looks once more, makes the pull request a draft again if it is ready, and clears the step. A person who marks it ready before that look has to do it again.

What the judge left to do is filed whoever merges the pull request, and at whatever commit. A merged item stays in review until it is filed.

One landing at a time goes into a base. The next one goes once the first is settled, or once a person has it: a question asked since it began is open, or it is past the landing deadline under a person's hold. Two daemons that begin at the same moment, for items of different nodes, can still land two: each reads the other nodes only at the start of its cycle.

A person's cancel of an item with an open `land` intent leaves the intent open. The daemon merges nothing more and asks the host: merged is `done`, and anything else stays cancelled. After a merge that may still be under way it waits first, for the landing deadline from when it saw the cancel. Until it has asked, the item can read cancelled with its pull request merged, and it cannot be archived.

An answer to a landing's question starts its deadline again: one that then still only waits asks once more after it.

A `land` intent needs a run ID like every other, so the daemon mints one. No run, task or record exists under it and it takes no run slot: it names the landing in the audit log.

A plan whose footprints would take its node over 24 KB is imported without them. A re-import that leaves a footprint out clears the old one; an item already launched keeps what it has.

An `archived` line carries `runs_kept` too, for an item filed again under the same id. One whose item used a run carries its `plan_task` as well, for another item of that task.

## On an intent

| Field | Meaning | Written by | Read by |
| --- | --- | --- | --- |
| `kind` | `run`, `follow-up`, `rebase`, `review`, `judge` or `land`; absent is from before version 10: a run, or a follow-up where `pr` is set | ST1 | ST2, LD7, LD8, MV3 |
| `engine` | the engine's name; absent is the project's default | ST1, MV5 | ST2, MV2 |
| `base` | the base branch | ST1 | ST2, LD6 |
| `task_digest` | `sha256:` and the digest of the task the daemon wrote | ST1 | ST2, LD8 |

`pr` was there already. An intent stores no recipe: it follows from the kind.

| Kind | Recipe | Starts from | One of the plan's two attempts | Spends a run | Its end moves the phase |
| --- | --- | --- | --- | --- | --- |
| `run`, `follow-up` | the item's | queued | yes | yes | yes |
| `follow-up` with `release_bump` | the item's | review | no | yes | only as a bump's does |
| `rebase` | `rebase` | review | no | yes | back to failed, unless it succeeded or the run before it did |
| `review` | `review-only` | review | no | yes | no |
| `judge` | `merge-judge` | review, failed or blocked | no | yes | no |
| `land` | none, it starts no run | review | no | no | no |

The task is stored first, and the intent is committed with its `base` and `task_digest`. A crash between the two leaves a stored task that nothing starts. A re-issue starts the stored task only while its bytes still have that digest. A `run` or `follow-up` whose task could not be stored is committed without them and takes them once, before its run starts; a `rebase`, `review` or `judge` is not committed at all.

## The landing step's review

Where the gates answer needs-review, the daemon starts one `review` of the pull request. It counts only once its signature is verified for the intent's own run and `task_digest`, this repository and pull request, and the head and base the host states.

| How the review ended | What follows |
| --- | --- |
| it ships, with no blocker and no major issue | the gates are asked again |
| it ships and lists one, asks for changes, was halted or stopped, or cannot be verified | a person, once |
| it failed, never started, or is of another commit or base | one more review, then a person |
| it cannot be checked now | nothing lands; it is checked again, and a person is asked after the review deadline |

It judges against the tasks of the pull request's runs as the daemon wrote them: every one must still have its intent's `task_digest`, and the run that opened the pull request must be one the daemon started for the same item. Otherwise no review starts, and a person is asked. The newest run's own text is shown beside the first one's wherever the two differ. So a pull request with a run from before version 10, which has no digest, goes to a person. The ladder's review checks the same digests, and reads a run with none as before.

Which run opened the pull request is read from its branch. The runs' records name that branch, and a run can rewrite its record, so a follow-up starts only while the host names the same branch.

Under `manual`, a person's word for this commit lands it whatever a review says: that policy asks for the word and for no review (D4980). The same word is asked under every policy for a change to the paths that always wait for a person (`sensitivity.MergeFloor`, the ruling of 2027-01-01), and no review starts for one. Every other gate still applies.

A review from before the item's newest run is not read. An answer or a new approval starts a new round, but a review of this commit that asked for changes stands. Committing a review clears `landing`.

## What the service holds a run to

The credentials service looks the run ID up in every node of the project: the state node and each imported plan of every orchestrator, and the backlog. Its launch and ticket routes then decide. The comparison is `Spec.Mismatch`, the resident launcher's own.

| The run ID's open intent | A person or a service account | The orchestrator |
| --- | --- | --- |
| none | starts: it is their own run | refused |
| states no kind and no digest (from before version 10) | starts, in the item's repository only | as before: the item and its approval still stand |
| states a kind or a digest | starts only as it says | the same |
| states a kind and no digest | refused until its daemon commits the digest | the same |
| could not be looked up | starts, and the service logs it | a 503: asked again |

A resume's new run ID is in no intent, so the orchestrator's `resumes` ask is judged as a person's is: one that a readable node names is held to that intent, whatever else is unreadable, and one that could not be looked up starts, and the service logs it. Otherwise one broken node would hold every paused run. The whole lookup has 8 seconds; what it has not read by then is unreadable.

"As it says" is: the item and its approval still stand, the stored task has the intent's digest, and its kind, pull request, recipe, engine and base agree. A repository's own copy of a recipe is that recipe; an item that names no recipe states none. A ticket's ask must also name the stored task's branch, pull requests, workflow and context.

A refusal carries one of the `intent-…` words of `internal/identitywire/launch.go`, in the answer's `reason` and in its audit line.

## Moves between phases

From version 10, `State.CanMove` also allows failed or blocked to review, review to queued, blocked to done, and cancelled to done, which only a landing that had merged makes. `Phase.CanMoveTo` does not, so the report of a late run never reopens a stopped item.

## A split

One write files the 2 to 5 pieces and blocks the parent. A piece has the parent's repository, base, recipe, rigor, context and spec; only its title and brief are the judge's. They are quoted, and no run or review is told a person wrote them: a piece's run gets the parent's approved brief first, and its review reads that brief alone.

Nothing is filed, and a person is asked, when the answer does not name 2 to 5 pieces with text, fewer runs are left than pieces, the item publishes or waits for a release, or the node has no room for all of them.

| What happens | The parent |
| --- | --- |
| pieces run | `blocked`, and its note says so; nothing of its own starts |
| every piece is done | `done`, so what depends on it starts, under its own approval |
| a piece is blocked, or failed with no run left | `blocked`; its note names the piece, and a person is told |
| a piece is cancelled | `blocked`; a person approves the parent again to run it whole, or cancels it |
| it is edited, cancelled, loses its approval or is approved again | as for any item; a piece with no run is cancelled, and one with a run ends it, starts nothing more and lands only by hand |
| it is paused | its pieces are held with it, and resume with it |

- It cannot be approved again while a piece has a run. A piece of a split that ended cannot be approved at all.
- The parent's pull request stays open. While the split stands the daemon neither pushes to it nor lands it, and the pieces start from the base.
- A piece lands only when every file it changes, old names included, is inside the parent's `footprint`. That is the plan's globs, whatever the parent's own pull request changed. An unread or cut-short list is outside. Only a person's `land` passes it, and only a person may change the footprint while the split stands.

## How many runs an approval covers

An approval stores the project's published `orchestrator_runs_per_task` in `runs_left`: 5 where it is unset or cannot be read. A later change of the setting does not reach it. The approval's own `attempts` stays 2, the first run and the one blind retry, whatever the limit: every reader takes only 2 there, and one that does not know the limit ignores `runs_left` and starts no more than those.

| The approval | Covers |
| --- | --- |
| given at version 10 | `runs_left` runs |
| given at version 9, or before this release, also after the node is raised | 2 runs; a release bump is beside them, as before |
| a piece's, passed on by the split | its parent's `runs_left`; the piece has none of its own |
| a piece's own, given by a person | its own `runs_left` |

- The write that commits the intent takes the run off the count, so a crash, a re-issue and a new run ID for a stale task spend nothing more. A run of the old ladder takes one too.
- The retry spends the approval (`spent_approval_at`), so no plan starts a third run. What `runs_left` still holds is committed under the spent approval, by MV5's moves.
- The last run spends every approval on the same count. Two pieces started in one cycle cannot both take it.
- An edit, `clear_approval` and the end of the item set `runs_left` to 0, for its pieces too.
- An item that waits for a run with none left is blocked once, with the count and what to do.
- Only a person's approval starts a new count (owner, 2027-01-01, amending D1225 as amended 2026-11-29). An agent's session gives the first approval of a new item, which starts one. Its later approvals, after an edit, a clear or a failed run, go on with the runs left, never more than the project's limit now, and the answer names them. Once the runs are used up a session is refused, and its `plan_approve` skips the item and names it.
- `runs_left` is 0 once the approval is off, so `runs_kept` holds the rest. An edit, `clear_approval`, a hold, a queue's move, and an archive followed by the same id all keep it; only a person's approval clears it. A piece a session approves again stays on its task's count. An item of the same plan task that nobody approved waits for the owner once another one of that task has used a run, also after that one is archived.
- An approval from before the limit is used up once `spent_approval_at` is set. A version 9 node has no room for `runs_kept`: there a session's approval after an edit, or of an item filed again, still starts two new runs.
- The limits. Two items of one plan task that a session approves before either has run have a count each. The same work under a new id and with no plan task is a new item, and so is an id the node has forgotten: it keeps an intent for a day and a short archive. The CLI tells a person from an agent by the session's environment markers, as `fugaro orchestrator land` does, so an agent that removes them reads as the person.
- `work_item_inherit` is the daemon's alone. The piece must be new, in the parent's repository, recipe and rigor, and read and publish nothing more. It spends the parent's approval.
- A piece takes runs only while its parent is split, so the pieces never start more together than the parent had left.
- The credentials service counts nothing: it admits the run of an intent that is committed, and no intent is committed past the limit.
