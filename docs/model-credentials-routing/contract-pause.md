# The pause contract

This is the document of **C3**: what a suspended run leaves behind, what the credentials service
records about it, and who may read or change either. Its shapes are declared once, in
`internal/runstore/pause.go`, because four sides already import that package and none of them
imports the others: the job that suspends itself, the credentials service that records the pause,
the resident orchestrator that resumes it, and the views that show it. It is written against
[reconciliation.md](reconciliation.md) R6, R8, R10 to R13, R18, R19, R24 and R26 (which wins over
[spec.md](spec.md) where the two disagree) and against D3184 to D3191, D3195 and D3197.

The pause is the answer to an exhausted chain that is not worth waiting out inside the job
(D3184). A job that meets it stops: it saves what a later run needs, says so, ends `paused` and
releases its lease, and a fresh run continues it later. Nothing is held open — no proxy call, no
container — which is the property the whole mechanism exists for (D138's rule, F28, R12).

## The shapes, and who writes each

| Shape | Where | Written by | Read by |
| --- | --- | --- | --- |
| `pause.json` (`runstore.PauseRecord`) | the run's own bucket prefix | **the suspended run, inside the job** | the run that resumes it, and nobody else |
| the paused node (`runstore.PauseNode`) | `paused/<slug>/<run>` in the Realtime Database (`runstore.PauseNodePath`) | **the credentials service alone** (R19, D3189) | the service, the orchestrator, and every launcher's view |
| `/pause` (`runstore.PausePath`) | a request to the service | the suspended run, once it has saved | — |
| `action`, `resume_at`, `why` (`runstore.PauseMemberAction`, `PauseMemberResumeAt`, `PauseMemberWhy`) | the service's exhausted answer | the credentials service | the gateway and the runner (PR2) |
| `resumes` (`runstore.PauseMemberResumes`) | the resuming run's task | the resident orchestrator (PR4) | the resuming run (PR5) |
| `resume_at`, `resumed_by` (`PauseMemberResumeAt`, `PauseMemberResumedBy`) | a run's row in `fugaro watch --json` and `runs ls --json` | the views (PR7) | people, the console and the mobile feed |

The record and the node are two halves of one pause and neither is derivable from the other. The
record is the run's own account of where it stopped, written inside the job and trusted exactly as
far as the run record a follow-up already trusts (R23, R26). The node is the service's account of
the grant — who launched the run, on what pool, until when, in what chain — and a job may not write
a word of it.

### `pause.json`

`runstore.PauseVersion` is the format version, `version: 1` today, and the record carries five
members:

| Member | What it is |
| --- | --- |
| `version` | the format version this record was written by |
| `stage` | the stage that was running: the resumed run enters **that** stage, not the first one |
| `session` | the name of the saved Claude Code session, which the resumed run restores (F34) |
| `checkpoint` | the commit the suspended run pushed before it exited, which the resumed run checks out: a full commit id and nothing else (`gitops.ValidCommitSHA`) |
| `why` | the cause the credentials service named for the suspension, when it named one: one short closed line (below) |

`why` is optional and absent for a pause whose answer carried none, which is every service of a
release behind this one. It is the cause the run was told (below, “The action the answer carries”),
recorded so the run's own report and `fugaro diagnose` read the same words the service decided by.

The session is saved and the work in progress is pushed as a checkpoint **before** the record is
written (R18, F34): uncommitted work is lost unless it is pushed first
([checkpoint pushes](../checkpoint-pushes/)), so a resume that finds its checkout at another commit
refuses the record rather than starting from what it finds.

A reader that does not know the version it finds **ends with a named outcome and never guesses**
(R18). The name is `runstore.ErrInvalidPause`, and the outcome is the resumed run's own: it ends,
saying which version it could not read, and starts no stage afresh. The same direction covers a
record whose shape this release does not know at all — it decodes strictly, so a member a release
cannot place is refused rather than dropped (R25's rule for the policy, applied to the pause) — and a
record whose members a reader acts on are not what the reader needs: no stage, no session, a
session name that is not one, or a checkpoint that is not a full
commit id (`runstore.PauseRecord`'s rule, asked by the writer and the reader alike). The
checkpoint is the one member of the record the job's own agent chooses that reaches a git call:
the resumed run checks that commit out, so a ref name, `HEAD` or an option-shaped value never
passes the record, however it got there.

`pause.json` is written for the run that resumes it **and for nobody else**: it is not a document
of the installation's state, no view reads it, and the console and the mobile feed draw a pause
from the node instead.

### The paused node

`paused/<slug>/<run>` — the slug and the run id escaped for the database exactly as
`internal/budget` escapes every other path segment (its `Key`, restated in `runstore` because
`internal/budget` imports that package and it cannot call back).

| Member | What it is |
| --- | --- |
| `launcher` | the verified principal the run's **slip** named (R7, R8): a person's Google subject, or a verified service account |
| `pool` | the pool the run's launch named (`fugaro run --pool`), empty when the launch named none |
| `resume_at` | the instant the run will be resumed at, in epoch milliseconds UTC |
| `chain` | the id of the chain the run belongs to: `runstore.Chain`'s root (D1045) |
| `paused_seconds` | the chain's paused time so far, this pause included, in seconds |
| `cancelled` | the mark that stops the pause ever being resumed |
| `why` | the cause the service named for the suspension, when it named one (optionally, below) |

A reader ignores a member it does not know, because the service that writes the node may be newer,
and refuses a node whose known member has a bad value.

**The launcher and the resume time are the service's own record and never the job's** (R8, D3189).
The service resolves the launcher from the verified owner of the run's slip and the pool from its
own record of the grant, and it computes the resume time from its own knowledge of the reset — not
from anything the run sent, not from `pause.json`, and not from the run's own launch record, which
is display text. This is the whole of the reason the node exists: a run that resumes a paused one
is launched by the orchestrator's service account but must draw on **the original launcher's
pool** (D3191), and a suspended job's own word about who launched it would let a hostile agent
name another person and spend their tokens (F37, D2976 as amended by D3191).

`resume_at` is the one instant the pause has, and it is named the same thing everywhere it appears
— in the answer, on the node and in a run's row — in each format's own unit: epoch milliseconds UTC
in the answer (as `reset_at` is) and on the node (as the database's instants are), and RFC 3339 UTC
in a run's row, which spells every instant that way (`waiting_until`). The job may read it and may
log it; it never chooses it, and `pause.json` does not carry it.

The node is **readable by every launcher** of the project and is **never an authorization input to
anything but the service and the orchestrator** (R26, F61): to a view it is display data, and the
fact that a launcher can read another run's node is not a permission to resume it, to cancel it or
to draw on its pool. It is not a secret, and nothing but a pause lives in it.

The node carries no "resumed" mark. Whether a pause has already been resumed is the service's
record — a pause is resumed by one run (below) — and a reader that wants the run that resumed a pause
finds it in the chain: the run whose task names `resumes` with the paused run's id.

### The action the answer carries

When every source a chain can reach is exhausted, the service's refusal body gains three members,
and it decides which action the run is to take (R19 — the job follows the action, and the runner
owns two rules: R10, a hotfix run treating `wait` and `pause` as `halt`, and R18's, a `pause` for a
stage this image cannot resume waited out in the job instead):

| `action` | What the run does |
| --- | --- |
| `wait` | the in-job wait, as the runner has always done it: the reset is nearer than `pause.wait_in_job` (D3184) |
| `pause` | suspends itself: saves, pushes, writes the record, posts `/pause`, ends `paused`, releases its lease — unless the stage in flight is one a resumed run cannot enter, which waits the reset out in the job (R18, below) |
| `halt` | ends at once with `HaltNoCredential`, the reset time in the reason |

A `pause` is taken only in a stage a resumed run can enter. The record names the stage a resume
must enter (R18), so a pause in a stage this image cannot enter — a plan, say — would leave a
record nothing could pick up: the run waits the answer's `reset_at` out in the job instead, the
same wait the `wait` action takes, and carries on. It is a failure of the action to be takeable and
not a second decision about time; the job still owns no choice between waiting, pausing and
halting (R19). The stages a resumed run can enter are implement, fix, the review stages and the
triage that follows one: triage's input is the review round's verdict and no record, so a pause
taken in it resumes into the review loop, which re-reads the branch and re-runs the triage on the
verdict it buys (`config.IsResumableStage`).

Which of the three it is, is the service's decision and is taken from its own knowledge (PR3): the
reset against `pause.wait_in_job`, `pause.min_pause` and `pause.max_pause` (R11, D3184, D3187), and
the chain's own history — a chain whose total paused time would pass `pause.max_pause` halts
instead of pausing again (D3190), and an installation with no resident orchestrator halts, because
nothing would ever resume what it recorded (D3186). The pause it names is never shorter than
`pause.min_pause`.

A project says what a run does past `pause.wait_in_job` with `pause.on_exhausted`, an ordered list
of steps ending in `halt` or `pause` (an absent list and a written `[pause]` are the behaviour
above): a project that writes `[halt]` makes the service answer `halt` where it would have answered
`pause`, so a run whose credential is exhausted beyond `pause.wait_in_job` ends at once with
`HaltNoCredential`, the reset in the reason, and nothing is recorded or resumed. The in-job wait is
unchanged, and `pause.min_pause` and `pause.max_pause` written beside `halt` are still held to
their order, though a halt reads neither.

`resume_at` rides with `action: pause`; a `wait` carries the reset it waits for (`reset_at`) and a
`halt` the reset it refused to wait for, and neither carries a resume time, because neither is a
pause.

`why` (`runstore.PauseMemberWhy`) is the cause of the exhaustion, one short closed line a person
reads, and rides with every action. It names a credential, never a value, and it has two shapes.
When the call that met the exhaustion wrote the mark itself, it carries that mark's own evidence:
the credential's name, the upstream status and error type, and the reset source — one of
`unified-header`, `retry-after`, `backoff` or `quota`. When the exhaustion was already marked —
every call after the first, the shape the pauses of 2026-12-08 came in — the call has no fresh
evidence to name, so the cause reads the class off the mark the earliest reset belongs to and
appends the credentials the selection tried: `usage limit on bmb until 2026-12-08T18:59Z; tried:
bmb, default`, where a mark held without a named reset reads `backoff` instead of `usage limit`.

It is optional and absent when the service has none to name; a reader that does not know it ignores
it. The runner keeps it in the pause record's own `why`, in the pause's reason, and in the sentence
a halted-for-credential run ends with; `fugaro diagnose --json` exposes it as `row.pause.cause` and
`runs show` prints it on a paused or halted-for-credential run, and the service logs the same
sentence on the one line it writes when it decides a pause.

**These members are sent only to a caller that sent the stage header** (R24, F57). The member is
added to the answer for a caller that declared its stage and is absent from the answer to one that
did not, so a gateway of a release behind — which decodes the refusal strictly — meets exactly
today's answer and never a member it would refuse. `why` rides the same gate and only ever
alongside an action. The header itself belongs to the chain's contract (`internal/credsvc`'s stage
header, C1) and not to this file.

### `/pause`

Once a run has saved, it tells the service so with `runstore.PausePath` (`/pause`). The request
carries no member of its own: the run is the identity the service already verified, and every
question of who launched it, on what pool, and until when is answered from the service's own
record, never from the request.

**The service honours it only for a run it last answered `pause`, and once per answer.** A run
whose last answer was `wait` or `halt`, or whose pause it has already recorded, is refused. A
refusal means no node is written and nothing will resume that run — so a run must never end
`paused` on a refused `/pause`: it ends the way a run whose credential ran out ends, naming the
refusal (PR2, PR3). A pause nothing would resume is the one failure this part of the contract
exists to prevent.

The order is fixed: save the session, push the checkpoint, write `pause.json`, ask, and only then
end `paused` and release the lease. A run that dies between the record and the ask leaves a
`pause.json` nothing will read, which costs a resumed run nothing: the record is read by a run that
is launched, and one that is never launched reads nothing.

## Resuming

A pause is resumed by the resident orchestrator (D3186, R13), which on each tick reads the nodes
under `paused/` whose resume time has passed, is not cancelled, and whose run really ended with the
status `paused`, and reissues each one **once** as a run that continues the paused chain (D3185):
the same chain, with the task member `resumes` naming the paused run.

* **Who may ask for the resume.** A slip that names `resumes` is granted to the orchestrator's class
  for any pause, and to a person for a pause of their own run (`fugaro resume`); a service account
  resumes none. It is granted only for a run of the **same repository and the same chain** as the
  node it names, and only for a node the credentials service itself wrote (D3189 — the one case this
  plan adds to launcher-does-not-mint's D3136, which otherwise serves the orchestrator an attempt on
  its own record alone).
* **What the resumed run may read.** The paused run's context repositories, from the service's record
  of that run and never from the task, on Cloud Run, Batch and local Docker alike (D5181 of
  [issue-6687](../issue-6687/reconciliation.md)). Each must still be in `allow_repos`, and a person's
  own resume needs their viewer role on it. **The limit:** on the orchestrator's resume nothing asks
  again whether the original launcher may still read them.
* **Once.** A pause is resumed by at most one run. A second ask for the same node by another run is
  refused, which is what makes two ticks of the same instant resume nothing twice. The run that holds
  the pause may ask again, under every rule here, so a start that failed is retried as the same run.
  An attempt the orchestrator began is not a person's to take over: their way out is `fugaro cancel`.
  If the pause's pool is gone or empty by then, that ask is refused with `no_pool`.
* **Not before the resume time.** An ask before `resume_at` is refused. The service computed that
  instant; a caller cannot move it.
* **Never a cancelled one.** An ask for a node carrying `cancelled` is refused.
* **Never a run that did not end `paused`.** A `/pause` posted by something that is not a
  suspended run's own job writes no node, and a node whose run has not ended `paused` is not
  reissued.

The resumed run draws on the **original launcher's pool**, from the node (D3191); it is launched by
the orchestrator's service account and is still, for the purpose of whose tokens it spends, the
person's run.

## Cancelling

Only the pause's **launcher** cancels it (D3197): the service has no admin surface (D143), so it
cannot tell a project admin from anyone else, and an admin does not cancel another person's pause
in this plan. The cancellation is a request to a route of the service that verifies the caller's
principal against the node's own `launcher` and marks the node `cancelled`. It is the launcher's
own act and nobody else's, and a cancelled pause is never resumed.

A pause a run already holds is cancelled too, while that run has not started
(D5188 of [issue-6687](../issue-6687/reconciliation.md)):

* **Refused, naming the run,** when its launch mark is `started` or its identity is claimed: cancel
  that run instead. An `ambiguous` launch is not a started one.
* **Else marked, then withdrawn.** The pause is marked first, then the holder's unclaimed issuance
  record is deleted. The holder is read from the record the mark was written on. If a claim won that
  race, the answer says the pause is cancelled and names the run that started.
* **Only this pause's resumer is touched.** A grant may name any run, so a record is the holder's only
  when the pause's launcher asked for it, or the orchestrator did for a resume. Any other record is left
  alone and nothing is said of that run. Where another pause names an orchestrator's run too, the record
  stays and the answer says to check that run.
* **A failed withdrawal** says to run the command again; a second cancel repeats it.
* **The launch route reads the pause again** after it wrote the run's record and before it starts
  anything. One that is cancelled, missing or unreadable is refused, and the record is withdrawn.

So a run whose pause was cancelled gets no identity, with two exceptions: it had claimed one already,
or two pauses name it and the person is told to check it. On the ticket route the grant comes before
the ticket for a run that reads context repositories and after it for any other; either order refuses
a cancelled pause.

`fugaro doctor` and `fugaro update` name the one command that works for a pause past its time:

| The pause | The command |
|---|---|
| nothing holds it, or the run `fugaro resume` asks for does | `fugaro resume` of the pause |
| nothing holds it, and the paused run reads context repositories | `fugaro update`: the updated orchestrator resumes it by itself |
| nothing holds it, and its task is not JSON | `fugaro cancel` of the pause |
| its task, or that of its resume that never started, is JSON this CLI cannot use | `brew upgrade dimipaun/tap/fugaro`; `fugaro cancel` of the pause only to give up |
| nothing holds it, and the read of its task failed | the same command again |
| another run holds it and never started | `fugaro cancel` of the pause, after `fugaro update` where a release up to 0.49.0 still serves it |
| the orchestrator began the attempt | none: the orchestrator retries by itself. The same `fugaro cancel` is only for giving up on it |
| the service started its resumer, and neither a launch record nor a result was written | `fugaro cancel` of the resumer |

A daemon up to 0.49.0 never resumes a context run's pause, and `fugaro resume` against a service that
old starts a run that cannot read its repositories, so the work is lost. `fugaro update` therefore does
not wait for such a pause once it is overdue, and names no `fugaro resume` for it, because another run
can still hold the service at the old release. A paused task that cannot be read is waited for, and the
cause is said. Where the service is held back, the update names the overdue pause that holds it.

**Before `fugaro update`,** a newer CLI beside a 0.49.0 daemon: a `fugaro resume` that fails leaves an
index entry and a task, and that daemon stops retrying the pause until `fugaro update` or another
`fugaro resume`.

## The status word

A run that suspends itself ends with `runstore.StatusPaused` — the word `paused`, a fifth status
and not a reuse of one (R15, D3185): `running` and `halted` are not reused, because a paused run is
in flight and will be resumed, where a halted one has stopped. It is terminal for the execution —
the container stops and the lease is released (R12) — and it is a word every reader of a status
must learn at once, which is PR1's work: the result schema, the budget rules' outcome words and the
console's set gain it together, so no reader draws a paused run as a failure or as a success.

A pull request whose chain is paused is in a fifth state of its own, `paused` (D3195): the chain is
still in flight to every guard that asks — a duplicate launch and a follow-up are refused while the
pause stands — and the pull request needs nothing from a person, is not landed and takes no
follow-up while it stands. That state is the views' and the guards' work (PR12, PR13) and is not a
status of a run.

## The stubs (C3)

C3 ships the contract and no behaviour. Two seams stand where the implementation will be, and each
decides nothing:

* `internal/runner/suspend_stub.go` — the seam a run suspends through, whose body is today's
  answer to an exhausted credential: it **waits in the job**. That is exactly the behaviour the
  pause replaces, and PR2 replaces the body (its own file sorts before the stub's, and the stub's
  guarded assignment stands only while nothing else has made one).
* `internal/orchestrator/resume_stub.go` — the seam the tick resumes through, which answers that
  nothing is due and **resumes nothing**. PR4 fills it, and I2 deletes both stubs.
