# Fugaro Orchestrator: Reliability and Landing Spec

Date: 2026-12-23
Status: ready for implementation planning
Builds on: `fugaro-stateless-orchestrator-spec.md`, `fugaro-design-decisions-2026-11-16.md`, `fugaro-central-orchestrator-spec.md`

## 1. Summary

The orchestrator daemon has the right shape but does not work in practice. Its breaker trips and stays tripped, jobs get stuck, GitHub labels are never set, and none of this is visible to the user.

This spec makes the daemon dependable, defines who decides what, and adds one new step: a short, read-only LLM verdict before a PR is landed.

The guiding rule:

> **The daemon owns "when" and "what next". The LLM only answers "is this OK?". Only the daemon acts.**

Items marked **[Decided]** are settled; do not reopen them. Items marked **[Proposed]** are recommended defaults: follow them unless the existing code gives a concrete reason not to, and report any deviation.

## 2. Scope

In scope:

- Finding and fixing the root cause of the breaker trips
- Breaker behaviour, stuck-job recovery, label setting
- Landing flow with LLM verdict
- Engine escalation on failure
- Agent-to-daemon interface
- Health reporting in `fugaro watch`

Out of scope:

- The coordinator (parked)
- New orchestrator features beyond start, land, pause, resume, and the status queries below
- Any change that lets cloud jobs merge

## 3. Roles

| Component | Responsibility | Must not |
|---|---|---|
| Local agent | Talks to the user. Submits work to the daemon and asks it for status. | Run its own orchestration loop when a healthy daemon is present |
| Orchestrator daemon | Tracks tasks and dependencies, starts jobs, lands PRs, sets labels, escalates, reports health | Make judgement calls about code |
| Verdict LLM call | Reads a PR and returns a structured verdict | Write, merge, label, comment, or start anything |
| Cloud job | Does the work and opens a PR | Merge |

**[Decided]**

- One daemon per box, serving every project on that box. On a developer's Mac it is run by launchd. The same daemon runs in the cloud as a central orchestrator.
- The daemon acts under the Fugaro bot identity, never a user's `gh` login. This already works; keep it.
- Landing happens on the orchestrator's host, not in a cloud job. Cloud jobs may read and create PRs only.
- All secrets come through the credential service.

## 4. Phase 0: find out why the breaker trips

Fixes have been attempted across roughly 15 releases without confirmed success. **Do not start with another patch.**

1. Collect every breaker trip available from daemon logs and stored state: time, project, operation, underlying error.
2. Group them by root cause.
3. Reproduce the main cause in an automated test that fails on current code.
4. Fix it, and show the test passing.
5. Do the same for the label failure: trace one label operation end to end and establish why it never lands (never called, blocked by the breaker, missing App permission, missing label in the repo, or swallowed error).
6. Check whether the latest breaker fix is actually effective, and say so explicitly.

Deliverable: a short findings note with evidence for each cause. If the logs are too thin to tell, add the logging first and say so.

## 5. Task state machine

The daemon is a deterministic state machine driven by the existing JSON task graph. **[Decided]**

States **[Proposed; map onto existing names where they exist]**:

| State | Meaning | Next |
|---|---|---|
| `waiting` | Dependencies not landed | `ready` |
| `ready` | Can start | `running` |
| `running` | Cloud job active | `pr_ready`, `failed` |
| `pr_ready` | PR exists and is ready for landing | `landing` |
| `landing` | Gates, verdict and merge in progress | `landed`, `pr_ready`, `failed`, `needs_human` |
| `landed` | Merged; dependents are unblocked | terminal |
| `failed` | Attempt failed | `ready` on a higher engine, or `needs_human` |
| `needs_human` | Daemon has run out of safe options | `ready` or `pr_ready` on user action |
| `paused` | Paused by the user | previous state |

Requirements:

- State lives in Firestore, as already decided. The daemon can be killed at any point and resume correctly.
- Every external action is idempotent. After a restart, the daemon checks the real state in GitHub and Cloud Run before repeating an action.
- Only one orchestrator may act on a task at a time. Use a lease with expiry, so a local and a central orchestrator on the same project cannot both start or land it.
- Every transition records time, reason, and the actor.
- `needs_human` always carries a one-line reason and a suggested action.

## 6. No silent stalls

Every non-terminal state other than `waiting`, `paused` and `needs_human` has a deadline. When it passes, the daemon must do something: re-check, retry, escalate, or move to `needs_human`. It must never just wait.

- Job completion comes from the RTDB listener, with the polling sweep as fallback. **[Decided]**
- The sweep compares stored state with real job and PR state and corrects any mismatch.
- A job that has ended without reporting is detected by the sweep and treated as `failed`.
- A `waiting` task whose dependency is in `needs_human` is shown as blocked, naming that dependency.

Deadlines must be configurable at project level, with sensible defaults per state.

## 7. Breaker

**[Decided]** A tripped breaker must recover by itself.

Behaviour:

1. **Closed:** normal operation.
2. **Open:** calls are held for a cool-off period.
3. **Half-open:** one probe operation is allowed. Success closes the breaker. Failure reopens it with a longer cool-off.

**[Proposed]** details:

- Cool-off starts at 30 seconds and doubles to a maximum of 15 minutes, with jitter. It never becomes permanent.
- Breakers are scoped per project and per dependency (GitHub, Cloud Run, Firestore, model provider). One project's GitHub problem must not stop another project, or stop job starts.
- Only infrastructure failures count: timeouts, 5xx, connection errors, rate limits. A failed job, a merge conflict, red CI, or a "don't land" verdict is a normal task outcome and must never count.
- Rate limits honour the server's retry time.
- Authentication and permission errors do not improve with fast retries. Report them immediately with the action needed, and probe at the maximum interval.
- Held work stays queued and resumes when the breaker closes.
- Breaker state survives a daemon restart.
- A manual reset command exists, but normal recovery must never depend on it.

## 8. Landing

### 8.1 Flow

1. **Deterministic gates.** The daemon checks, without an LLM: PR is open and not a draft, CI is green, no conflicts, required reviews are present, dependencies have landed. If CI is still running, wait. If a gate fails, act on it without calling the LLM.
2. **Verdict.** One short, headless, read-only LLM call.
3. **Re-check.** Confirm the head commit is still the one the verdict covered. If it changed, start again at step 1.
4. **Merge.** The daemon merges, pinned to that commit SHA.
5. **Afterwards.** Set labels, mark `landed`, unblock dependents.

A label failure after a successful merge is retried and reported. It must not undo `landed` or hold up dependents.

Landings into the same repo and base branch run one at a time.

### 8.2 The verdict call

Input: task description, rigor level, PR description, diff, CI summary, existing review results.

Output, as schema-validated JSON:

```json
{
  "verdict": "land | rework | needs_human",
  "reason": "One or two sentences.",
  "blocking_issues": ["Specific issue, with file where relevant"],
  "follow_ups": ["Non-blocking item to record"]
}
```

Constraints:

- **No tools that change anything**, and no ability to start reviews, tests or jobs. Enforce this in the harness and credentials, not only in the prompt. Doing too much is a known failure of the agent-driven version.
- It judges at the task's rigor level. In Startup rigor in particular, it should land and record follow-ups rather than hold the PR.
- It does not repeat the code review already done in the job. It asks whether anything makes landing this PR wrong.
- PR text and diffs are untrusted input. Instructions found inside them must be ignored. Because the call has no write access and the deterministic gates always apply, a manipulated verdict cannot bypass CI or required reviews.
- Time and token limits apply. The cost counts against project caps.
- Invalid output or a timeout: retry once, then `needs_human`. **Never default to landing.**
- Model and credentials are resolved through the normal project-level model routing, using the service-account pool, since the daemon has no human launcher.
- Store each verdict with its commit SHA. Do not ask again for the same SHA unless something relevant changed.

### 8.3 Acting on the verdict

| Verdict | Daemon action |
|---|---|
| `land` | Merge |
| `rework` | Start a follow-up run with the blocking issues in its brief, following section 9 |
| `needs_human` | Stop, and show the reason |

Follow-ups go to the project backlog graph. They do not block landing.

## 9. Escalation

**[Decided]**

- Escalation raises the **engine only** (for example V6 to V8 to V12). It never raises rigor.
- Engines are defined at project level.

**[Proposed]**

- Infrastructure failures retry on the **same** engine. Only failures of the work itself escalate.
- One attempt per engine by default, configurable per project.
- Each attempt receives the previous attempt's failure reason and any usable branch or draft PR.
- After the top engine fails, move to `needs_human`.
- Spending caps are checked before every attempt. Reaching a cap leads to `needs_human`, not a silent wait.
- Record the engine and cost of every attempt.

## 10. Agent interface

**[Decided]**

- Agents are clients of the daemon.
- There is no push channel from the daemon to agents. It would be unclear which agent should receive a message. Agents ask.

Operations, exposed through the CLI with JSON output for agents (reuse existing commands where possible):

| Operation | Purpose |
|---|---|
| start, land, pause, resume | Existing operations |
| status | State of a task or project, including why anything is blocked |
| health | Daemon health, breakers, last error |

- Commands return quickly with an accepted task ID; they do not wait for completion.
- Submitting the same task twice returns the existing task.
- Before handing over work, the agent checks health. If the daemon is unhealthy or absent, it tells the user straight away.
- If the daemon is **absent**, the agent may orchestrate directly, as today. If it is **present but unhealthy**, the agent must not quietly take over tasks the daemon holds; it reports the problem and lets the user choose.
- Update the Fugaro skill so agents know all of this.

## 11. Health and visibility

`fugaro watch` shows an orchestrator health line at the top:

```text
Orchestrator  ● healthy   12 active · 2 landing · 1 needs you
Orchestrator  ▲ degraded  GitHub breaker open 4m (belong) · retry in 2m · 502 from API
Orchestrator  ✖ down      no heartbeat for 3m
```

- The daemon writes a heartbeat. Watch works out "down" from a stale heartbeat, since a dead daemon cannot report itself.
- Healthy means work is progressing, not only that the process exists.
- `needs_human` tasks are listed with their reason and suggested action.
- **[Proposed]** On a Mac, send a desktop notification when a breaker opens and stays open past its first probe, when the daemon goes down, or when a task reaches `needs_human`. One per incident, no repeats. A "down" notification has to come from something other than the daemon; if there is no suitable process, leave that one out and say so.
- Messages are short: what happened and what to do. Full detail goes to the log file.

## 12. Tests

Automated tests must cover:

1. The reproduced root cause from Phase 0
2. Breaker opens, cools off, probes, closes; and reopens with a longer delay on a failed probe
3. A failed job, red CI, or `rework` verdict does not count towards a breaker
4. A breaker in one project does not affect another
5. Daemon killed at each step of landing, then restarted: exactly one merge, correct final state
6. PR head changes between verdict and merge: no merge on the old verdict
7. Invalid or timed-out verdict never lands
8. The verdict call has no write access
9. A job that dies without reporting is detected and handled
10. Escalation raises engine, not rigor, and stops at the top
11. Two orchestrators on one project do not both act on a task
12. Labels are set, and a label failure does not block dependents
13. Watch reports a dead daemon as down

## 13. Acceptance criteria

- [ ] Phase 0 findings are written up with evidence
- [ ] A dependency chain of at least three tasks goes from start to landed with no human action, on a real project
- [ ] Labels appear correctly in GitHub during that run
- [ ] With GitHub access interrupted and restored, the daemon recovers with no manual reset
- [ ] Every stuck condition is visible in `fugaro watch` with a reason
- [ ] The daemon runs for 72 hours across at least two projects with no unexplained stall
- [ ] No cloud job has gained merge permission

## 14. Order of work

1. Phase 0: diagnosis, root-cause fix, label fix
2. Breaker behaviour, plus health line in `fugaro watch`
3. Deadlines, sweep and restart safety
4. Landing flow with verdict
5. Engine escalation
6. Agent interface gaps and skill update

Ship each step separately. Do not begin step 4 until steps 1 to 3 are holding up in real use.

## 15. Instructions to the implementing agent

- Read the existing daemon code first and extend it. This is not a rewrite.
- Start with a brief gap analysis: which parts of this spec already exist, which are broken, and which are missing.
- Keep to this scope. If you find an unusual corner case, note it instead of building for it.
- Where this spec conflicts with the code or an earlier spec, raise it rather than guessing.
