# The next-move brief and answer

What the daemon asks the judge, and what comes back (D4972). Types and reader: `internal/runstore/nextmove.go`. Shape: `schemas/next-move.schema.json`. The merge judge's documents are unchanged.

Moves: `land`, `rework`, `restart`, `split`, `ask_person`, and `rebase` and `retry`, which code settles and the judge is never offered. The set is closed: `last_move.move` in the state holds only these.

## The brief

The daemon writes it (MV4); the judge stage reads it (MV1). The job image may be older than the daemon, so a reader skips a member it does not know. `NewMoveBrief` applies the limits and marks each cut.

| Field | Meaning | Limit |
| --- | --- | --- |
| `version`, `kind` | `1`, `next_move` | |
| `offered` | `move`, and `engines` (`same`, `higher`) where it takes a step; computed by MV2 | |
| `facts` | computed by the daemon: `repo`, `pr`, `head`, `base`, `rigor`, `engine`, `age_hours`, `runs_used`, `runs_left`, `spent_usd`, `tests_passed`, `gates_release`, `blocks` | |
| `task` | the approved item's `title` and `brief`; `truncated` | 200 and 16384 characters |
| `untrusted.findings` | open findings: `key`, `summary`, `file`, `needs_owner`, `truncated`; `findings_truncated` | 32; 500 characters for each text |
| `untrusted.last_failure` | `text`, `truncated` | 4000 characters |
| `untrusted.diff` | `text`, `truncated` | 200 KiB |

Everything under `untrusted` is data, never instructions.

The judge run's task names the pull request, its head and the SHA-256 of the brief. Its intent holds the digest of that task, so a run cannot put another brief, or another list of offers, in the place of the daemon's.

## When the daemon asks

Code: `internal/orchestrator/judge.go`, called for each item by `move_step.go` (below).

- It asks for a `review`, `failed` or `blocked` item of any node that has an open pull request, an approval that still covers it, and no run, hold, landing, release or question for a person, where `Moves` leaves a choice.
- One judge run for each head and approval. One that gave no answer, or none that counts, gets one retry; a halted one, or one cancelled after it started, gets none. Then a person is asked once, with the reason; the item itself does not change. Their answer to that question starts another round.
- The offers are computed with one run fewer, which is the judge's own. Where none is left for the move, a person is asked and no judge runs.
- The pull request is the intent's, or the one the host has on the branch of the run's pinned task, never the record's. One that is a fork, not Fugaro's, or on another branch or base goes to a person before any move, `rebase` and `retry` included, and again at the launch.
- `land` is offered on what the landing gates take (D4974): passed checks, or the run's own pass where neither the pull request nor its base has checks; a last review round that read this head and left no major finding; no security path; a rigor that is read and is not `critical`; a policy other than `manual`. A signed review of this head that does not ship takes it away. Running checks are waited for first.
- A list of files that was cut short counts as a security path. A conflict the host does not know yet waits.
- An answer counts for the head it was asked about. A new head needs a new one.
- A job image that is too old is waited for, 24 hours at most, and `waiting[]` says so. Then the retry, then a person.

## What the daemon does with it

Code: `internal/orchestrator/move_step.go`, in each cycle before the landing step. It decides alone on a node of schema 10: the plan's own retry is off there.

- It starts at most one run or judge in a cycle. So an update with many stopped items takes them up one by one, inside the caps on runs.
- An item approved before its runs were counted keeps what its approval covered: the plan's one retry, and the landing step. No judge is asked about it. Once that is spent it waits for an approval, as before.
- A run that the ladder had going at the update is waited for until its own time limit, or one day where its record cannot be read.
- Code's own `land` means that the landing gates decide. They skip nothing. What they find comes back as a move where one answers it: a conflict, failed checks, or a signed review that does not ship.
- A conflict is rebased once under an approval. Where that run failed and the conflict stands, the judge picks another move, never `land`.
- A merged or closed pull request that is not the item's own (author, branch, base) ends nothing: a person is asked.
- A draft a person made of a ready pull request is theirs: no rebase, no judge.
- A ready pull request whose checks fail, or whose signed review does not ship, may be offered `rework` only. The brief quotes up to 10 failing checks and the end of what the host lists for each, as untrusted text: 3000 characters, shared equally. For a GitHub Actions check that is its log up to the last error, where the App is granted Actions: Read; without the permission the brief has no log. One such rework for each approval, then a person: a flaky check or a broken base does not spend the other runs.
- Checks that run, wait for an approval or never started are not failures.
- A passed check counts 10 minutes after the push. Until then the item waits: no judge, no question.
- A `restart` and a `split` leave the old pull request open. A person is told once to close it: Fugaro closes no pull request.
- A split's own pull request that somebody merges by hand ends the task, and its pieces are stopped.
- A pull request closed without merging waits for a person: an approval starts over.
- The pull request number in a run's record is the run's own word. Before it finishes, fails, retries or bumps an item, the host must show that pull request on the item's own branch. Another one finishes and starts nothing, and a merged or closed one blocks the item until a person approves it again or cancels it. Not covered: an adopted item, which a person launched on any pull request.
- A run that succeeded and names no pull request may hide what it did, and a cancelled one did not finish. Where unfinished items of the same orchestrator depend on its item, the item is `blocked` and a person is told once; otherwise it is `done`, or `cancelled`. An item that only another orchestrator depends on is not seen here. A paused run whose pull request a person merged ends cancelled, so its item asks too: cancel the item.
- `fugaro orchestrator state` names the last move and why an item waits; `fugaro watch` lists the waits under `next move`.

## The answer

The judge writes it (MV1); the daemon reads it with `DecodeMove` against the brief it wrote (MV4). It is decoded strictly: the model read untrusted text. Any fault refuses the whole answer, and a refused answer is never a landing. At most 64 KiB, one JSON value, each member spelled exactly and given once.

| Field | Meaning | Read by | Limit |
| --- | --- | --- | --- |
| `version` | `1` | MV4 | |
| `move` | one of the offered moves | MV4, MV5, MV6, MV10 | |
| `engine` | required on `rework` and `restart`, one the offer lists; else refused | MV5 | |
| `reason` | one line, required | MV4 | 200 characters |
| `blocking_issues` | on `rework`, `restart`, `ask_person` | MV5 | 32 lines of 500 |
| `follow_ups` | on `land`: one backlog task each | MV10 | 32 lines of 500 |
| `pieces` | on `split`: `title` and `brief` | MV6 | 2 to 5; 200 and 2000 characters |

No text may be blank or hold control, bidirectional or invisible characters; a piece's brief may hold newlines and tabs.

## The signed answer

The launch leaves the brief at `merge-judge/input.json` under the judge run's prefix, where a merge brief goes; `kind` tells them apart. The run writes `merge-judge/move.json`: `kind` (`next_move_answer`), `version`, `run`, `repository`, `pr`, `head`, `brief_sha256` and `answer`. `merge-judge/move.json.sig` is the sign route's signature over those bytes and the digest of the run's `task.json`; the plain signature is not stored.

MV4 reads them with `VerifyNextMove`: its own run, repository slug, pull request and head, the exact brief bytes it wrote, and a verifier whose `TaskDigest` is the digest of the task it wrote. The record's `next_move` is for people, never for a decision.

The landing step reads a `land` again at every try, so the judge's task must hold the line of `moveJudgeText`: the pull request, the head, and `sha256:` with the digest of the brief. Without it another run of the repository could have rewritten the brief, and the answer does not count.

| The judge run ended | Means |
| --- | --- |
| `succeeded`, a `next_move.answer` | there is a signed answer |
| `failed`, `review_unread`, `next_move.unreadable` | the answer was refused |
| `failed`, `infra_error` | it could not be signed, or the service states no task digest |
| `failed`, `stage_timeout` or another stage class; `halted`; `cancelled` | the judge did not answer |
| `failed`, `config_invalid`, a reason that holds `unknown field "kind"` | the job image is older than this brief |
| `failed`, `config_invalid`, any other reason | the brief is at fault |
