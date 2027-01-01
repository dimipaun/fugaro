# The stateless orchestrator: the spec against the code

**Status (2026-11-08): six of the plan's tasks are built, all merged on `main`.** **Task O0, the state schema, the typed patch and the validator** — pull request
#1823, commit `36abeffc`. **Task O1, the deterministic security-sensitive classifier the owner approved as part of the 0.22.0 scope** — #1822, commit `405dae8b`,
its own files in `internal/orchestrator/sensitivity/` (the package also holds SC1's `floor` and `pattern` files). **O2**, the `orchestrator/` subtree, its rules and the
`fugaro update` convergence (#1945, `5053cbce`), **O3**, the state store, the daemon lease and the audit log (#1954, `70ec7800`), **O4**, the guardrail policy fields
(#1825, `8e534f5d`) and **O6**, the dependency-driven launcher (#1950, `6145e445`). **Nothing else of the plan is built and no other task is approved** — **BF2 (2026-11-08) adds one task, O14, the long-run triage rule (D1244-D1247 below); it is plan only, like every task but those six.**
F15's reviewer-routing rule is what O1 is code for; the findings below are the reading of the code as it was before that package existed, and they are kept as written.

*The status as first written, kept:* **Status: reconciliation answered by the owner — D1220-D1243 in full, not only the first draft's D1220-D1240: the round-1 questions D1241, D1242 and D1243 were answered on 2026-11-04, and the last tension the answers left open, T7 (the daemon-unit carve-out of the HARD RULE), was ruled on 2026-11-05, so nothing in this section is still put to the owner. Plan in [implementation-plan.md](implementation-plan.md). Nothing implemented, no task approved.**
Checked against `origin/main` at `5998d67c7` (`feat(config): the workflow_secrets block ... (W0) (#1710)`), merged into this branch,
on **2026-11-04**. The open pull requests were read with `gh pr list` and `gh pr diff` the same day. Every path and symbol below was
re-read at that commit; a citation by symbol is held where a line would move.

[spec.md](spec.md) is the owner's spec verbatim (the base spec plus its "Orchestrator daemon" addendum). It needed no typo fixes; it was
only renamed from `fugaro-stateless-orchestrator-spec.md`. Two of its own cross-references are to documents that are not in this repo under
those names ("fugaro-coordinator-spec", "fugaro-mcp-server-spec"); they are `docs/coordinator/spec.md` and `docs/mcp-server/spec.md`.

## 0. The number block

The block this folder uses is **D1220-D1249**, confirmed by the owner on 2026-11-04. Reading:

- `git grep` over `origin/main` for `D13[1-9][0-9]` finds nothing, and `D1310` is the highest number any open pull request writes (#1711,
  workspaces). `D1320-D1349`, the block the brief named, is therefore free.
- **But `D1220-D1259` is already named for this work** on `origin/main` in about ten places, the first six of which are: `docs/mcp-server/README.md` (the census table),
  `docs/mcp-server/reconciliation.md`, `docs/workspaces/README.md`, `docs/plugin-user-scope/README.md`, `docs/binary-allow-rule/README.md`
  and `docs/periodic-reviews/README.md`. No file on `main` writes a decision in that range, and the only open pull request touching it,
  #1712, writes `D1260`/`D1261` (workflow secrets), i.e. above it. Taking `D1320` would leave 40 numbers permanently unused and make the
  census tables wrong. **This design takes D1220-D1249**; the owner confirmed it (section 4).

## 1. Headline table: spec concept to what the repo already has

| Spec concept | What the repo has | Class |
| --- | --- | --- |
| State in **Firestore** (agent doc, task docs, events, transactions, TTL, listeners) | Firestore exists but is **deny-all**, holds only `spendDaily` history, and its REST client has **no transactions**. Live state, CAS, streaming and the whole Watch feed are in the **Realtime Database** (F1-F4) | Wrong / Gap |
| Single-writer via Firestore transactions | `rtdb.GetETag` + `PutIfMatch` (HTTP if-match) is the repo's CAS, in production in the kill switch and the mailbox lease (F5) | Exists (other store) |
| Append-only event log with ULID ids and a cursor | None as a log. Run progress is level state: `/agents/<slug>/<run>` heartbeat entries in RTDB plus `result.json`, `launch.json` and the claim in the runs bucket (F6) | Gap |
| Worker heartbeats and "started/progress/completed/failed" events | Runs already write a heartbeat registry entry under their own run-scoped RTDB identity (`budget/registry.go`, rules `RUN` macro) (F7) | Exists |
| Task-scoped token for a job, issued by the credentials service | The run's RTDB write grant is already scoped to its own `$slug/$run`; the credentials service ships dormant and is about model and git credentials (F7) | Exists (different mechanism) |
| Eventarc / Pub-Sub / Firestore trigger to wake the loop | None: no Eventarc or Pub/Sub API in any Terraform module; Cloud Run jobs run on Scheduler or an API call (F8) | Gap |
| Fugaro MCP server with a state tool group | Hosted MCP server is **designed** (`docs/mcp-server`, M1-M10), six tools, **not on `main`**: no `mcpauth` code at `5998d67c7` (F9, F10) | Gap |
| `spawn_task` as "the single launch path" with caps | Decided already as D931: one pre-launch path shared with `fugaro run` (claim + `budget.Precheck`) (F11) | Exists (design) |
| Spawn guardrails: spend, concurrency, rate, idempotency, kill switch | Spend and kill switch: `budget.Precheck`, `budget.SetKill`, enforced by the DB rules. Idempotency: the launch claim. Per-person `max_parallel`. No per-project running cap, no spawn-rate cap, no batch cap (F12) | Exists / Gap |
| Coordinator writes Firestore directly; deterministic code + LLM only for judgement | The coordinator exists as `ee/coordinator` with its **RTDB** `coordinator/` subtree (D195) and a sweep; P7/P8 (the resident service) are not started (F13) | Exists (other store) |
| Mirror task events into RTDB for Watch | Watch already reads RTDB directly (`watch.Start` over four streams); there is nothing to mirror if state is in RTDB (F3) | Wrong premise |
| Decision agents, model pinned per decision type | Reviewer routing by changed path is an owner rule (security-sensitive paths always Opus); the cloud senior reviewer design (`docs/cloud-senior-review`) is the nearest mechanism (F15) | Rule / Exists (design) |
| Local daemon under launchd | No daemon, launchd unit, systemd unit or service installer in the CLI (git grep of `launchd` finds only console and docs text) (F16) | Gap |
| Session-start hook that injects state | The plugin has no `SessionStart` hook (`git grep SessionStart -- plugin internal/claudeplugin` is empty); one is designed in `docs/plugin-user-scope` (F17) | Gap |
| Replaces "cron sweep + monitors", launcher agents | Those scripts are in the owner's scratchpad and memory, **not in the repo** (F18) | UNVERIFIED |
| Supersedes the coordinator spec's auto-compact | The coordinator spec text says so (`docs/coordinator/spec.md` section 9); the central-orchestrator spec says the same under "Session memory" (F19) | Open |

## 2. Findings

### Store and transactions

**F1. Wrong. "State lives in Firestore" is not what the installation has been built around.** The installation's live store is the Realtime
Database (`internal/budget/model.go` package doc; node paths in the same file). Firestore is a second store whose database is created by
`fugaro update`'s REST step, not Terraform (`deploy/terraform/terraform_test.go:1194` `TestNoFirestoreDatabaseResource` forbids a
`google_firestore_*` resource); `internal/cli/init_firebase.go:638` `firestoreStep` creates it in `us-east5` (permanent, never
changeable: the confirmation text asserted in `internal/cli/init_firestore_test.go:56`), with **deny-all rules**
(`init_firestore_test.go:43` `denyAllReformatted`) and a `meta/installation` mark. `docs/coordinator/reconciliation.md` #6 and #7 already
corrected the same assumption for the coordinator spec, and `docs/central-orchestrator/spec.md` ("Session memory") repeats it.
*Consequence:* choosing Firestore means a second store gains a writer, a rules change (today deny-all, and the shared safety property that
no client can read it), an IAM grant, a Firestore client with transactions and a fake. Choosing RTDB reuses what exists (D1220).

**F2. Gap. The Firestore client cannot do what the spec leans on.** `internal/firestore/client.go` package doc lists `Get`, `Patch` (an
upsert with an updateMask), `Delete`, a one-field range `Query`, `GetDatabase` and `CreateDatabase`; one attempt per call, 30 s bound, no
retry, **no transaction, no listener, no batch commit, no multi-document write**. Preconditions it does have are per-document
(`MustNotExist`, `IfUpdateTime`, used at `internal/budget/rollover.go:511` and `:526`). The spec's step 8 ("one transaction: patch, action
ids, cursor") is multi-document in its own storage layout (tasks and decisions are subcollection docs), so it cannot be built on this
client without new REST work (UNVERIFIED that the REST `documents:commit` with preconditions would suffice: see U1).

**F3. Wrong premise. There is nothing to mirror for Watch.** The spec says Watch "stays on Realtime Database for now; the coordinator
mirrors task events into it". `internal/watch/source.go` `Start` supervises four streams of the project's RTDB and
`internal/watch/json.go` defines `fugaro watch --json`; runs already write their own state to `/agents/<slug>/<run>` (F7). A mirror is only
needed if task state is moved out of RTDB. Under D1220's recommendation the mirror, spec Next step 6's last clause and step 9's "retire the
mirror" all disappear.

**F4. Exists. The shared writer and rules.** `ee/coordinator/state.go` already documents the rule the spec wants: a new top-level
subtree (`coordinator/project/`, `coordinator/repos/<slug>/`), deterministic IDs, written only by one account, rules scoped so a signed-in
person reads and nobody else writes (D195, answered 2026-10-21). **The precedent does not carry to a person-written subtree.** The coordinator's
subtree is `.write: false` with **one** service-account writer (the admin IAM bypasses the rules for it); the rules do not bind that writer,
the account's identity does. An orchestrator state node written by a person's own credential has no such single identity: see the bound below
(trust boundary) and D1241. Rules are generated in
`internal/budget/rules/rules.go` (macros `RUN`, `USER`, ...), with emulator tests under `internal/budget/rules/`.

**F5. Exists. Single-writer is compare-and-swap, not transactions.** `internal/rtdb/client.go:178` `GetETag`, `:209` `PutIfMatch` (a 412 is
`ErrPrecondition`, retried a bounded number of times, never forced), used by `budget.SetKill` (`internal/budget/kill.go:189`) and by the
mailbox heartbeat lease (`internal/mailbox/lease.go`, ruling M1: "the lease IS the heartbeat ... no fourth node"). A single node holding
`{rev, cursor, state}` and written with `PutIfMatch` gives the spec's `base_rev` check atomically. *Limit:* one RTDB node is one atomic
unit; per-task documents are separate nodes and cannot be committed with the cursor together except through RTDB's multi-path `Patch`
(`rtdb.Client.Patch`, `client.go:234`), which is atomic for the paths it updates but has no if-match. See F23.

### Events and the cursor

**F6. Gap, and probably unnecessary. There is no event log; what exists is level state.** A run's facts are: the launch claim
(`runstore.Store.ClaimKey`, `ClaimTTL = 10 min`), `launch.json`, the registry entry under `/agents`, `result.json` (read by
`watch/finished.go` `FinishedRun`) and the queued scan (`watch/queued.go`). `fugaro runs ls` and `watch --json` already fold these into one
view. A level-triggered daemon ("compare desired state to the view, act on the difference") needs **no cursor, no replay and no event
ordering**, and is idempotent by construction. The spec's event log earns its place for two things level state cannot give: a human-written
`user.message` and an audit of the daemon's own decisions. Both are small. *Consequence:* the ordering and crash questions of section 3
mostly vanish in the first slice (D1229).

**F7. Exists. Worker reporting and scoped identity.** The run registry's heartbeat lives in `internal/budget/registry.go` (`goSafely(bctx,
"heartbeat", ...)`), the path is `budget.PathAgent` (`internal/budget/model.go:133`), and the rules' `RUN` macro (`rules.go:19`, "TOKEN of the
run that owns $slug/$run") is exactly "a job can post only about its own task". Nothing needs the credentials service for this; that
service's scope is model and forge credentials (`.claude/rules/credentials-service.md`).

**F8. Gap. Event-triggered Cloud Run is not provisioned.** `git grep` over `deploy/terraform/gcp` for `eventarc` and `pubsub` finds only the
custom-role permission list; the installation's API list names `run`, `cloudscheduler`, `storage`, `secretmanager`, `artifactregistry`,
`cloudbuild`, `logging`, `monitoring`. The only scheduled job is the history sweep (`modules/installation/history.tf`: Cloud Scheduler
calling the job, an own service account, no credential). Event-driven wake-up means a new API surface, Eventarc triggers, IAM and Terraform
tests (and `fugaro update` convergence for an installed project: the hard rule). Scheduler polling is the existing pattern. A *local*
daemon needs none of this: it reads RTDB over SSE (`rtdb.Client.Stream`, which resumes with a full `put` of the current value, so a missed
change is never lost).

### The MCP server and the tools

**F9. Gap. The hosted MCP server is not built.** `docs/mcp-server` is the design (answered 2026-11-04, plan M1-M10, recommended slot
0.20.0). At `5998d67c7` there is no `mcpauth`, no tool registry, no public coordinator service: the only matches for `mcpauth` outside
`docs/` are the docs test. Whether M1-M10 are being built in open work was not visible as merged code; see U2. The state tool group
therefore has no home to land in yet, and it **cannot be demonstrated end to end before M7 (registry), M9 (spawn)**.

**F10. Conflict. The spec's tool table collides with the MCP design's six tools.** Side by side:

| Spec tool | MCP design (`docs/mcp-server/spec.md` section 5) | Reading |
| --- | --- | --- |
| `spawn_task(spec)` | `spawn_task`, scope `tasks:write`, one launch path (D931) | Same tool; the MCP version's rules win (idempotency claim, `Precheck`, no ceiling widening) |
| `cancel_task(id)` | `cancel_task`, writes the same cancel marker as `fugaro cancel` | Same |
| `list_tasks(filter)` | `list_tasks` (recent runs of the project) | Same name, **different meaning**: the spec's tasks are orchestrator work items (`t-042`), the MCP's are runs. A tool whose name is shared and whose subject differs is the "field changes meaning" trap in CLAUDE.md |
| `get_task(id)` | `get_task_status`, `get_result` | Different names for runs |
| `retry_task(id)` | none (a retry is a new `spawn_task`, or `fugaro run --pr N`) | Spec-only |
| `get_events`, `get_state`, `apply_patch` | none | The state group |
| `get_artifact(path)` | `stream_logs` (recorded progress) | Overlap, different shapes |

The MCP design also states the scope rule: **two scopes in v1** (`tasks:read`, `tasks:write`; D927 refuses more), and its section 11
explicitly leaves the state group's names and whether it needs a scope "to that design's to say". `apply_patch` is not a task write: it
changes goal, facts and decisions. *Consequence:* the state group needs its own scopes (reopening D927) and a rename of the work-item
"task" (D1224).

**F11. Exists (design). One launch path.** `docs/mcp-server/spec.md` section 5 and D931: `spawn_task` takes the launch claim
(`internal/runstore/launch.go`, `ClaimKey`) and runs `budget.Precheck` (`internal/budget/precheck.go:58`, called from
`internal/cli/launch_budget.go`) before it starts anything. The spec's "`spawn_task` is the single launch path, so caps are enforced in one
place" is already that decision; only the spec's extra guardrails are new (F12).

**F12. Exists / Gap. The guardrail table, row by row.**

| Spec guardrail | Today |
| --- | --- |
| Spend, project and token caps | **Exists**: RTDB caps and `config/mode`, `Precheck`, rules-enforced; MCP tokens carry limits (M1) |
| Kill switch | **Exists**: `budget.SetKill` over `config/kill/global` and per scope. The spec's "admin command" is the existing command |
| Idempotency key on every spawn | **Exists for runs**: the launch claim makes one launch one run; `ClaimTTL` 10 min bounds it. Per-action keys are new (D1231) |
| Concurrency per project and per agent | **Gap**: `max_parallel` is the CLI's per-person limit (referenced in `internal/backend/backend.go:40` and `internal/backend/batch/reap.go`); no per-project running cap found. `projectpolicy.ConcurrencyPerToken` (`internal/projectpolicy/policy.go:574`) counts runs sharing a *credential*, a different thing |
| Max spawns per cycle / per minute | **Gap** |
| Batch approval (default 50) | **Gap**; the repo's governance work (`docs/task-governance`) is the nearest and lives in `ee/` |

**F13. Exists (other store). The coordinator.** `ee/coordinator` (`state.go`, `sweep.go`, `project.go`, `intent.go`) is the deterministic
coordinator the spec describes, writing RTDB; the resident service (P7/P8) is not started. The spec's "deterministic code is the coordinator,
the LLM only for judgement" is already the coordinator's posture. The only new part is the LLM decision call on top.

### Hosting, placement, rules

**F14. Rule. Placement under `ee/`.** `.claude/rules/ee.md`: nothing outside `ee/` imports `ee/`; `ee/` carries the Subscription licence;
governance, report and the coordinator already live there. The local single-user daemon replaces what the owner runs by hand and is a
person-level convenience, so it belongs in core (MIT) unless the owner wants it licensed; the **shared** pieces (multi-developer handoff,
central orchestrators, batch approval, workspace caps) are ee (D1222). Whichever side, the state-schema package is a core package only if
nothing in it needs `ee/`; it must not import it.

**F15. Rule / Exists (design). Decision agents.** The owner's routing rule (documented for reviewers: docs/tests/design to the light
reviewer, anything touching credentials, writes, guards, the managed gate, Terraform/IAM, the agent environment, prompts, recipes,
CLAUDE.md, AGENTS.md, `.claude/**`, plugin skills or CI is security-sensitive) is the addendum's "changes to agent prompts, recipes,
CLAUDE.md, AGENTS.md or CI workflows always count as security-sensitive" and is decided **by changed paths, never by how the change
describes itself**. That classifier is deterministic code and must be implemented as code, not as an instruction to the model. The cloud
senior review design (`docs/cloud-senior-review`, answered, not built) is the existing mechanism for "a fresh Opus agent reads a pushed
branch and writes a versioned verdict artifact the coordinator acts on" and is the template for a cloud decision agent.

**Amended 2026-11-07 (O1's landing review).** The rule this finding documents sends **docs, tests and design** to the light reviewer and does not name the
website; the website is on the classifier's allowlist because the plan's O1 puts it there. A review of that task found the tree carries paths that are not copy a
reader is sent to, and O1 now classes them Sensitive: the npm manifest and its lock (the install scripts CI and the owner's machine run),
`website/data/install.yaml` (the install commands a reader pastes), `website/content/downloads.json` and `website/data/console-sha256sums.txt` (the URLs and
checksums a reader checks a build against), and `website/content/security.md` (**`SECURITY.md`** byte for byte **below a generated header**, the one website path
`.claude/rules/credentials-service.md` scopes as security-sensitive). **The same sweep was owed to `docs/**`, which the rule does put on the light side**, and a
later round of the same review found it: `docs/release-streams.yaml` is the release gate's own catalogue (read by `internal/streams`, `scripts/release.sh` and the
CI guard on a bump), the plan graph artifacts — `docs/**/*.graph.json`, the class and not the one file, because a graph is drawn beside its plan at any depth and
`internal/cli/plan_status.go` walks the tree for the suffix — are what a tool reads rather than what a reader reads, and
`docs/website/redesign/capture-screenshots.mjs` and `docs/website/redesign/sample-logo-hue.py` are scripts committed to be re-runnable. They are exceptions now, on
the plan's own line that a file in a routine tree which is not reading matter is Sensitive. **A later round found the folding half of the same boundary**: the exception match
folds case with `strings.ToLower`, which folds the ASCII range and leaves the case variants Unicode case folding maps to it (`ſ` to `s`) alone, so a guard path spelled that
way answered Routine while a case-insensitive filesystem resolves it into the guard — and one name in two normal forms is one file on HFS+ as well. A path carrying a byte
outside ASCII is now Sensitive rather than folded, which is a narrowing like the rest. The rest of `website/**` stays routine as the plan states it. **Still the owner's to
rule:** whether the site's *code* — its layouts, its client scripts and its build config — is Sensitive too, which would take the whole tree off the allowlist. The
CSP is not part of that question: the deployed policy is the repository root's `firebase.json`, outside `website/**` and Sensitive already.

**F16. Gap. A local daemon.** There is no background process, service installer or `launchd`/`systemd` unit in the CLI. The closest
long-running local pieces are `fugaro watch` (a TUI, foreground) and the mailbox consumer (`internal/mailbox`, foreground, with an RTDB
heartbeat lease that is the right single-instance fence for a daemon). The Windows CLI work (`docs/windows-cli`) means a macOS-only daemon is
a stated platform limit.

**F17. Gap. Session-start hook.** No `SessionStart` hook ships in the plugin (`git grep SessionStart -- plugin internal/claudeplugin`
returns nothing), and **`docs/plugin-user-scope` designs no hook either** (`git grep -i hook -- docs/plugin-user-scope` is empty): its nudge is a
**skill sentence** that runs `doctor --offline` (D945-D947, D952: "the session-start check never reaches the network"). So there is no hook slot
to share: a hook is a new surface, defined by Claude Code's plugin hook configuration (to be confirmed against the Claude Code plugin reference by
O10's red step; **not** `plugin/skills/hooks/session-start`, which is not where plugin hooks live), and D1237's "one slot shared" is read as "one
printer: the same skill sentence or hook, ordered after the update nudge". And `state --brief` **reads the RTDB**, a network read that D952
forbids for the nudge: **D1243 answered it on 2026-11-04 — the session-start print reads a local cache the daemon writes (no network, D952
holds), and `state --brief` stays the explicit command that reads the node**. Note
the plugin's tests check every command and flag a skill names against the CLI: a new `fugaro orchestrator ...` command is a plugin-test
change in the same PR.

**F18. UNVERIFIED. The scripts the daemon replaces are not in the repo.** The "never idle" rule, its Monitor watcher
(`watch-pipeline.sh`, polling `fugaro ls` and `gh pr list`) and the hourly sweep exist in the owner's scratchpad and memory
(`pipeline-keepalive.md`, `feedback-token-cost-cuts-2026-11-03.md`); `git grep` finds `finished.sh` and `queue.txt` nowhere in the tree
except an unrelated fixture scrubber. What the daemon must replace is therefore known from the owner's description only (U3).

**F19. Open. "Supersedes fugaro-coordinator-spec's auto-compact."** The text lives in `docs/coordinator/spec.md` section 9 and
`docs/central-orchestrator/spec.md` "Session memory", both owner-verbatim files. The coordinator reconciliation already rules them
`Wrong` on the store; auto-compact is a safety net in a session, which this design removes only if the resident coordinator becomes a
per-event cycle (D1236 asks who amends them).

**F20. Rule. No agent handles a credential, and an agent never judges its own gate.** `docs/mcp-server/spec.md` section 9 (a tool never
returns a credential), `docs/managed-agent-converge` (the gate is deterministic; "no judgment calls by the agent"), and
`initflow.AgentRefusal` / `CanConfirm` (`internal/initflow/stage.go:440`, `:617`: a coding agent's session applies nothing).
*Consequence:* a decision agent's patch must never be able to widen a ceiling, answer a decision addressed to a person, or turn a refusal
into a launch.

**F21. Rule. A field never changes meaning.** The spec's `task` (work item), `status`, `rigor` and `owner` fields would be new wire
shapes read by the console, mobile and the plugin. They need new names where an existing run-record or MCP field is similar (`status` is
the run record's, `owner` is a person-class concept in task governance) and a schema in `schemas/` (CLAUDE.md: wire formats decode
strictly and have JSON Schemas).

**F22. Rule. `fugaro update` is the whole upgrade.** A new RTDB subtree, rules change or Firestore collection is a rules/Terraform change
that `fugaro update` must converge on its own with a test for an installation at the previous version, and a release's `### For operators`
is "run `fugaro update`". This is a cost line for any store choice and a small one for RTDB (the rules generator already owns the
subtrees) versus Firestore (rules deploy plus an IAM grant).

**F23. Gap. The spec's atomic "apply patch + action ids + cursor" has no RTDB analogue for per-task docs.** If tasks are separate nodes
the commit is not atomic with the rev. Two honest shapes: (a) one node per orchestrator holding the whole structured state (it is capped by
design at about 4k tokens, so it is small: well under any RTDB node limit) and written with `PutIfMatch`; (b) per-task nodes plus a
multi-path `Patch` with the rev check done in a read-then-check, which has a race. (a) is recommended (D1220).

## 3. The hard questions

### Trust boundary: who writes state, and what a hostile writer reaches

The spec's rule is "the LLM never writes state directly; code validates and applies a typed patch". That is right and incomplete. The
people and processes that can reach the state:

| Writer | Reaches through | What a compromised one can do |
| --- | --- | --- |
| The local daemon (a person's laptop process) | its ADC / person credentials to RTDB (an OAuth Bearer, which is IAM and **bypasses the rules**) | Everything the person can: that is the ceiling. A compromised **laptop session** = the person; state integrity cannot exceed it, so the cloud-side checks (kill switch, `Precheck`, per-run cap, rules) must be the real bound, not the daemon's own validation |
| An interactive Claude session | the same tools, via MCP or a CLI | `apply_patch` with attacker text from a PR title, log line or a pasted page. The text reaches `facts`, `summary` and `decisions`, which re-enter every later cycle's prompt: **stored prompt injection**, persistent across cycles |
| A decision agent | its structured output | The same as the above plus `spawn_task` actions: a loop of spawns |
| A cloud job | its own run-scoped RTDB entry only (F7) | Falsify its own heartbeat and status; it cannot touch other runs or the state doc |
| A token holder via hosted MCP | the front door's scopes | Bounded by M1's narrowing token limits; read-all/write-own is stricter than the two existing scopes |

Design rules this implies (carried to the decisions): (1) typed ops only, **no free text field that is later treated as an instruction**:
`facts` and `summary` are data, shown to the model fenced as untrusted, never above the system prompt; (2) **a decision addressed to a person
(`waiting_on: user`) is resolvable only by a person-class identity** (paired device / console), never by an agent token or by `apply_patch`
from a session that could be a hostile model: otherwise a prompt-injected agent approves its own merge (D1225); (3) **`goal_set` and any op
that widens a ceiling is person-only**; (4) **spawn from a cycle is capped by code** (count per cycle, per hour, per day, plus the existing
spend caps), and a cycle's `spawn_task` may only launch a repository and recipe already named in a task the person approved, never a new
destination (D1226); (5) the state document carries a per-field provenance (`by`: person id, session, daemon, decision-agent) so an audit can
say who wrote a fact; (6) untrusted string values are length-capped and stripped of control characters (the repo's `internal/safetext`
exists for this, and `watch/finished.go` already cleans bucket text before display).

**What the rules do and do not bind (corrected after the round-1 security review).** The first draft said the RTDB rules bind the writer; they do
not. People reach the database with an OAuth Bearer: launchers and operators hold only `roles/firebasedatabase.viewer`, admins
`roles/firebasedatabase.admin` (`deploy/terraform/gcp/modules/firebase/iam.tf`, the `viewer` and `admin` grants), and **IAM bypasses `.write` and
`.validate`** (`internal/mailbox/lease.go`'s own comment: the writer "runs on the operator's ADC, which the store does not hold to the mailbox's
`.write` claims or `.validate` lists"). The rules macro `USER` is the **paired phone's `mu` claim**, not a CLI person, and any launcher can mint a
custom token through `signJwt` (`iam.tf`, the `minter` grant), so a claim-based "write own" rule can be forged by a launcher. Consequences:
(a) **validation of the state's shape is client-side** (O0's validator, the same code in the daemon and the CLI); the rules do not validate shape at
all — they refuse a job or a minted token identity outright, and bind a person's CLI not at all; (b) **write-own is not enforceable by the rules** for a CLI person; (c) the real
bounds on money are outside the state node: the launch claim, `Precheck`, the kill switch and the spend caps; (d) a viewer-role person cannot
write the node by Bearer at all, so the node needed a writer identity before O2: **D1241 was answered on 2026-11-04 as (a), the recommendation — the
person's own credential writes `orchestrator/`, validation is client-side only, and the rules refuse a job identity *and* a token identity — every
identity the rules evaluate; O2 claims no write-own guarantee and its gate is lifted.** What the rules *can* still do:
refuse a run-scoped job token, refuse a token the launcher's `signJwt` minter made, and refuse the phone's `mu` claim — the `.write` is `false` for
all of them, not a denylist of run-scoped jobs behind a shape check. **Shape and size are not the rules' business**: a value that validates is still
refused, so O0's validator (and its oversize and malformed tests) is the whole shape check, client-side.

**Person-only is a mitigation, not a barrier.** `internal/initflow/stage.go` (`AgentAdvice`) and `internal/cli/init.go` both say the agent check is
"a mitigation, not a barrier": `env -u CLAUDECODE fugaro orchestrator patch` or a direct node write (Bearer, no rules) passes it. So G2's CLI
half (D1225) is **not enforced by an agent-session check**; **P1 is resolved as negative**. The honest bound: person-only ops (approve, `goal_set`,
resolving a `waiting_on: person` decision) require at least a **Typed confirmation at a real terminal** (`initflow.CanConfirm(Typed)`, the control
the repo's other person-only steps use), which stops the accident and most sessions; it is itself beatable by a pty wrapper (`script`, `expect`), so "a session that cannot type" is overstated; the **residual** is stated: an adversary running
as the person at a terminal is the person. **D1242 was answered on 2026-11-04: the terminal Typed confirmation stands for now, and a paired-device
channel comes later** (the recommendation). The later channel may reshape O0's `Approval`, so nothing here fixes that shape: no task and no test is
gated on it, and no task builds the paired-device channel. **Amended 2026-11-29 (D1225's amendment): the Typed confirmation is removed as well — a
session lands every op, the CLI asks nothing, and what keeps an approval honest is the spec digest it carries.**

**Single-writer.** In RTDB, `PutIfMatch` on one state node plus a daemon lease (the mailbox heartbeat-lease pattern, F5/F16) gives one
daemon per orchestrator id and a rejected write for any stale one. The spec's "Both modes coexist; transactions keep them from
clobbering each other" is correct for state and silent about **side effects**: two cycles can each decide the same spawn from the same
stale read; only the committed intent (a compare-and-swap of the state) and the per-run-id launch claim stop the second. The lease and the state ETag
are separate nodes: **the state compare-and-swap, not the lease, is what serialises intents**, and a daemon that lost its lease can still win a
`PutIfMatch` after a re-read, so `Save` re-checks the lease before each retry (plan O3, G9). Idempotency keys must therefore be derived, not generated
(D1231).

**One approval covers the first attempt and at most one automatic retry (round-2 M1, M2; owner ruling 2026-11-04, the recommendation not taken).** A
session's `work_item_upsert` must not be able to turn one approval into many launches. `Phase`, `RunID`, `Attempts` and the `Intents` are written only by
the **Daemon** actor; a session's upsert that carries them is refused. `Approved` is written only by `work_item_approve`, never by an upsert, because the
digest is unkeyed, and **it carries the attempts it covers**: the attempt the person approved, and after a first `failed` at most **one** automatic retry
of that same approved spec, which reuses the approval only while `SpecDigest(item)` still equals the approval's digest. Committing the retry's intent
spends the allowance, and only then is `Approved` cleared in the same `PutIfMatch` (the first intent clears nothing). A **second** failure needs a
person's new approval, and an approval never outlives its item: the same write that moves a `Phase` to `done` or `cancelled` clears it, so a finished item
cannot be relaunched by a standing approval. What this widens is one approval's reach: from one run to two, which is what the spec's own table wanted ("Task failed, first
time: Code retries"). The caps, `Precheck` and the kill switch still bound it — the retry counts toward the per-cycle, per-minute, per-hour, per-day and
running caps like any other launch — and a failure whose cause is a **refusal** (a failed `Precheck`, the kill switch, a spend cap, a validation refusal)
is not retried at all — and **it burns no attempt only when the `Launcher` refuses before the start** (no `launch.json` under the intent's run id): a
started run that reports a refusal is an attempt like any other, or the item would relaunch every tick until a cap stopped it. The digest is one
`SpecDigest(WorkItem)` over every
field except a named bookkeeping list (`Phase`, `RunID`, `SpentApprovalAt`, `Attempts`, `Note`, `Approved`), so a field added later is digested by default (a reflective
test pins the list). The approve op carries the digest the person saw and is refused if it no longer equals the current one; **D1225's amendment of 2026-11-29 removes the Typed confirmation this sentence once named — the digest alone is the fence, and the CLI asks nothing.** State size: the ~4k-token target needs a retention rule, so finished items, resolved decisions and old `Intents`/briefs are
archived out of the state node past a cap (O0), except that an `Intent` younger than the longest cap window is never archived (the caps are derived from intents), nor is one of an item whose approval still stands or was spent by that intent (or an item paused past the window would come back with its retry unspent), and a node still over the cap then stops the daemon spawning.

### Cost of the cycle loop

Not measurable from the repo; what is known:

- The owner's own measurement (memory, 2026-11-03): the long coordinator session plus a half-hourly sweep cost about **396.5M tokens in 7
  days (about 1.4M per sweep)**, because each sweep re-read a huge context, and general-purpose subagents were 71% of spend. That is the
  baseline the design is arguing against.
- A stateless cycle's input is bounded by design: system prompt + state (target under 4k tokens) + events (batch cap 50, payloads short),
  so a cycle should be of the order of **10k input tokens, 1k output** (a design target, **UNVERIFIED**: the real size depends on the
  system prompt, which is unwritten, and on whether the cycle uses tools; U4).
- Prompt caching helps only the fixed prefix; a cycle every few minutes outlives the cache TTL, so assume uncached reads of the prefix
  (not verified for the model in use).
- **Most cycles should not call the model at all.** The coordinator spec's own table (heartbeat, progress, first failure, normal
  completion handled by code) says so. A daemon that wakes the LLM on every tick re-creates the sweep's cost at a smaller constant.

Runaway protection, in order: (1) a deterministic gate decides whether a model call is needed at all (D1221); (2) a **count cap** on model
calls per hour and per day and a **circuit breaker** after K consecutive failed or empty-diff cycles, which pauses the daemon and writes a
`pending_decisions` item for the person (owner lesson 22: a "hard $5" wording made a coder stop with no commits and an empty diff got a
"ship" review; a cycle's failure must be a visible state, not a silent no-op); (3) the existing spend caps and kill switch (cloud runs a
cycle spawns are bounded by `Precheck`); (4) a `max_output_tokens` pin per decision model (owner lesson 21: a model whose maximum output is
under 32000 broke every review until `agent.max_output_tokens.reviewer` was set). A local daemon uses the person's own Claude login: Fugaro's
gateway budget does not cover it, so (2) is the only dollar control there; this is a decision (D1228).

### Event-log ordering and idempotency

If an event log exists (D1229): ULIDs from independent writers are not totally ordered (millisecond resolution plus a random part, and
laptop clocks disagree), so **order is by the server-assigned sequence**, not by id; RTDB gives `ServerNow` (`rtdb.Client.ServerNow`) and a
push key whose prefix is a server timestamp. At-least-once delivery means the handler is keyed by event id; a **deterministic id** (run id
plus transition, e.g. `<run>:finished`) makes a producer's retry a write to the same key rather than a duplicate. The mailbox ledger
(`internal/mailbox/ledger.go`) is this repository's worked example of dedupe-before-act with a persisted record.

### The cursor, and a crash between apply and cursor advance

The spec's step 7-8 executes actions, then commits patch + action ids + cursor. A crash after the launch and before the commit re-runs the
cycle, re-issues the action, and the action id is "recorded in state" only on commit, so the id does not yet exist to dedupe. For a spawn
that is **money**. Two repairs:

1. **Intent first, at-most-once** (mailbox rule: "the record of a delivery is on disk before the action it asked for runs"): commit the
   intent `{action id, minted run id, launch-spec digest}` with a `PutIfMatch` of state, then launch **under that recorded run id**, then commit
   the result. **Correction after the round-1 and round-2 security reviews (what `launchRun` in `internal/cli/run.go` does):**
   `runstore.Store.ClaimKey()` is `<run prefix>launching`, one claim **per run id**, and run ids are random (`task.NewRunID`). `launchRun` starts a
   run **at most once, however many CLIs race on the same run id**: it returns "already-launched" if `launch.json` (or `result.json`'s execution)
   exists; otherwise it takes the claim with create-if-absent; the claim "is never deleted after a launch" (only a definitive `backend.ErrRejected`,
   a cancel or a refusal before the start releases it); a stale claim (older than `ClaimTTL`, 10 minutes) is taken over by an overwrite matched to
   the generation read, so two takers cannot both win; a fresh claim held by someone else makes the loser wait for `launch.json` or fail "still in
   flight". `--run-id` ("repeating one reports its launch instead of starting another"), `createTask` ("a repeated run ID must repeat its task") and
   `--retry` ("launches the stored task that never started") already make a launch idempotent per run id. **So the per-run-id claim IS the
   concurrency fence** (two daemons, a stale claim, a retry), and the corrected recipe is **re-issue, never mint again**: the intent records the minted run id before the
   start; recovery **re-issues the same launch under that recorded run id through `launchRun` (the `--retry` path when `task.json` exists)**, which reports
   "already-launched" if the start happened or launches exactly once if it did not. An "adopt only, never issue" recovery would leave an item stuck
   in `running` forever (and holding a running-cap slot) if the crash fell between `task.json` and the start. It never mints a second run id. **Before `task.json` exists `--retry` cannot be used** (`retrySpec` in `internal/cli/run.go` refuses "has no task.json"), and rebuilding the task from the item's *current* spec is a check-then-write hole: a session edit after the intent was committed would launch an unapproved spec under the old intent. So recovery recreates the task under the recorded run id only when `SpecDigest(item)` equals the intent's digest **and either the approval still stands or the intent is the retry that spent it** (`intent.ApprovalAt` equals the item's `SpentApprovalAt`; committing a retry's intent clears `Approved`, so the first test alone would abandon every crashed retry); otherwise the intent is marked abandoned (nothing started).
2. **Level-triggered**: no cursor at all; the next cycle re-derives "task t-042 has no run" and acts again, with the per-run-id claim as the fence
   and the committed intent as the record that a run id was already minted for that attempt.

The cursor is then only a performance device (skip events already folded) and its advance can be the same `PutIfMatch` as the state
write. A cursor that moved without the effect (the reverse crash) loses an event, which is why dead-lettering and a periodic full
reconciliation against the run view must exist even in the event model (D1229).

### Cloud Run job timeouts and quotas

Known in the repo: the job's per-task timeout is a Terraform variable (`modules/workflow/job.tf:31`, `workflow.task_timeout_s`, whole
seconds, at least 1), and the backends add `TaskTimeoutSlack = 2 min` (`internal/backend/backend.go:29`) to account for it. The launch
claim lasts 10 minutes (`runstore.ClaimTTL`). The Firestore client bounds each call at 30 s with no retry.
**UNVERIFIED** (not testable from this container): Cloud Run's current maximum job task timeout; the per-project and per-region job and
execution quotas; Eventarc and Pub/Sub trigger latency and delivery guarantees for a job target; the Firestore per-document sustained write
rate the spec cites ("about one write per second per object" is the spec's figure for GCS, the Firestore document limit is similar but not
confirmed here); RTDB write throughput for one node. A cycle that runs as a Cloud Run job also pays cold start and the repo's container
image pull; it must be given a timeout shorter than the cycle interval. See U5.

### Managed-mode fit

`docs/managed-agent-converge` is built (0.18.0): in a managed project the agent itself runs converge and publish commands behind a fixed
deterministic gate, with no judgment calls. The daemon is a second kind of "agent that acts without a prompt". Rules that follow: it must not
call any gated converge command; decision agents run with the same deny rules a coding agent's session has (`initflow.AgentRefusal`); and
it must not be used to supply the "go" a managed gate withholds. A cycle may *report* "an update is due" and nothing more. Managed mode also
shows the owner's tolerance: the answer to "the agent should not prompt me" was a **fixed gate**, not agent discretion, and a state-patch
design that lets an agent decide what to approve is on the wrong side of that precedent.

### ee/ placement

See F14. A practical split: core holds the state schema, the typed patch validator and the single-user local daemon (no dependency on
`ee/`); `ee/` holds the shared parts that need identity and governance (an agent owned by the project, handoff between developers, batch
approval, per-workspace caps). Nothing in core may import `ee/`; the daemon's optional ee features must be registered through
`ee/register` the way the coordinator's CLI is.

### Migration of the owner's current scripts

What exists today (from memory, not the repo): a Monitor watcher polling `fugaro ls` and `gh pr list` every 150 s; an hourly sweep prompt
that re-reads the session; `queue.txt` and `finished.sh` (not found in the tree); launcher agents (planner, console launcher) that are
resumed. The daemon replaces the polling (code) and the re-reading (state), not the **judgement** of "which task next, which review model,
merge or fix". A safe migration: (1) the daemon runs **observe-only** (shadow) for a week, printing what it would do next to what the
sweep did; (2) the first thing it takes over is the pure bookkeeping (launch queued tasks whose dependencies merged, mark finished runs,
nudge on stuck); (3) merge decisions stay with the person or the orchestrator session until the decision agents have a measured record;
(4) the owner's existing session migration (spec "Migration") is one patch dump through `apply_patch`, and **that dump is the first
stored-prompt-injection surface**: validate it with the same code, cap it.

### Smallest useful first slice

No model call, no Firestore, no MCP, no cloud: a `fugaro orchestrator` local daemon (core, launchd/systemd user unit, DB lease) that (1)
reads the project's run view the way `watch --json` does, (2) keeps a small structured state file/node (tasks, dependencies, decisions) in
RTDB written with `PutIfMatch`, (3) launches queued tasks through the same path as `fugaro run` when dependencies are met and capacity is
free, with a per-hour spawn cap and the kill switch, (4) writes a notification when a run finishes or a decision is needed, (5) prints a
compact `get_state` for a session-start hook. That alone retires the Monitor watcher and the sweep's *polling*, which is the cost driver
the owner named, and defers every question that needs a model or a new public surface. Decision agents, the hosted MCP state group, event
log, summary versioning and the cloud daemon are later slices.

### Overlap with MCP's tools and with Watch

MCP: the state group is additive to the six tools only if its names do not collide (F10), it needs scopes D927 refused (so D927 is reopened
for it), and it cannot ship before M7/M9. Until then the same operations exist as CLI commands with `--json`, which is how the plugin's
skills drive Fugaro today. Watch: with RTDB state, Watch and the orchestrator share one database and one SSE stream; Watch can render the
orchestrator's `pending_decisions` with no mirror (F3). With Firestore state there are two stores and a mirror to build, own and retire.

## 4. DECISIONS

Numbers **D1220-D1249** (section 0). Recommendation first; the cost of the alternative is stated; the answer column is the owner's.

| # | Question | Recommendation and reason | Alternative and its cost | Answer |
| --- | --- | --- | --- | --- |
| D1220 | Where does orchestrator state live: the existing **Realtime Database** or the spec's **Firestore**? | **RTDB**, one state node per orchestrator under a new top-level `orchestrator/` subtree (like D195's `coordinator/`), written with `PutIfMatch`. Reuses CAS, SSE and Watch, the rules generator and emulator tests; no mirror, no new IAM, no new store to converge (F1-F5, F22, F23). | Firestore: needs a transaction-capable client (the present one has none), a rules change from deny-all, an IAM grant, a fake, and a Watch mirror to build and later retire; buys TTL policies, richer queries and per-document scaling. Reversible later only by a migration. | **Answered 2026-11-04.** RTDB, new `orchestrator/` subtree written with `PutIfMatch`: the recommendation. Why: reuses CAS, SSE, Watch and the rules generator; no second store to converge. |
| D1221 | What is the first slice? | A **local, deterministic daemon with no model call**: run-view reader, small structured state, dependency-driven launch through the `fugaro run` path with a spawn cap, notifications, a `get_state` print (section 3, "Smallest useful first slice"). It retires the sweep and the Monitor, the owner's named cost. | Build the spec's full cycle (model + event log + MCP tools) first: weeks more before the first saving, and every unsolved question below blocks it. | **Answered 2026-11-04.** First slice is the local deterministic daemon, no model call: the recommendation. Why: it retires the sweep and the Monitor, the cost the owner named. |
| D1222 | Core (MIT) or `ee/`? | **Core** for the state schema, patch validator and single-user local daemon; **`ee/`** for shared agents, handoff between developers, batch approval and workspace caps, registered through `ee/register` (F14). | All in `ee/`: one licence line, but the single-user convenience the owner wants today would need the Subscription build, and the core could not test it with `ee/` deleted. | **Answered 2026-11-04.** Core for schema, validator and the single-user daemon; `ee/` for shared agents, handoff, batch approval and workspace caps: the recommendation. Why: the single-user convenience must test with `ee/` deleted. |
| D1223 | Until the hosted MCP server exists, how does a session reach the state? | **CLI commands with `--json`** (`fugaro orchestrator state / events / patch`) taught by the plugin skill, as every other Fugaro operation is; the MCP state group follows the MCP plan's M7/M9. | Wait for MCP: nothing usable for months (F9). Or build a local stdio MCP server: a second surface the MCP design deliberately avoided (D931). | **Answered 2026-11-04.** CLI commands with `--json` (`fugaro orchestrator state / events / patch`) before MCP: the recommendation. Why: how every other Fugaro operation is driven, and MCP is unbuilt. |
| D1224 | Tool and field naming against the MCP design | Adopt the MCP names for runs (`spawn_task`, `cancel_task`, `list_tasks`, `get_task_status`) and **rename the spec's work item** (e.g. `item`/`work_item`) so "task" stays a run; state group `get_state`, `get_events`, `apply_patch`; `retry_task` becomes a `spawn_task` with the same idempotency key family (F10, F21). | Keep the spec's names: two `list_tasks` with different subjects, a field-meaning collision CLAUDE.md forbids. | **Answered 2026-11-04.** Adopt the MCP run tool names, rename the work item, state group `get_state` / `get_events` / `apply_patch`: the recommendation. Why: one name must keep one meaning (F21). |
| D1225 | Who may resolve a decision addressed to a person, and who may call `goal_set`? | **Only a person-class identity** (paired device, console, the CLI as the signed-in person); an agent token or a session's `apply_patch` may **add** decisions and propose resolutions but never close a `waiting_on: user` item or set the goal. | Agent may resolve any decision: a prompt-injected session approves its own merge; fixing that later changes the wire shape. | **Answered 2026-11-04.** Only a person-class identity resolves a person's decisions and sets `goal_set`: the recommendation. Why: a prompt-injected session must not approve its own merge. **Amended 2026-11-29 by the owner's ruling: a session lands every op a person may.** Fugaro is to be transparent and an agent in the owner's session invokes things on the owner's behalf, so the CLI's Typed confirmation at a real terminal — the fence this row's answer took at the command line (G2) — is **removed**: a session approves a work item or a plan's items, sets the goal and closes a decision that waits on a person, and a coding agent's session, `--json` and a pipe work like any other command. What keeps an approval honest is not the class of the actor but the **spec digest** it carries: an approval whose digest is not the item's now is refused, and an edit to the spec revokes an approval already given. The rest of this row's answer is unchanged — a decision is closed only by the class it waits on, or by a person or a session acting for one — and the daemon's own bookkeeping (a phase, a run id, an attempt count, a spent approval, an intent, an escalation, an external id, an adoption mark) stays the daemon's, refused to a session as before. **Amended 2027-01-01 by the owner's ruling: only a person's approval of an item starts a new count of runs; a session's goes on with what is left, and once that is used up only the owner approves it again** (`docs/orchestrator-reliability/state-v10.md`). |
| D1226 | What may a cycle spawn? | Only a repository, recipe and rigor **already named in an approved work item**, through the single launch path, capped per cycle, per hour and per day by code, plus the existing spend caps; a new destination needs a person. | Free-form `spawn_task` from a model: one injected log line reaches money. Cost of the cap: legitimate fan-out is slower. | **Answered 2026-11-04.** A cycle spawns only already-approved work items through the single launch path, capped: the recommendation. Why: one injected log line must not reach money. **Amended 2026-11-10 by D2042 of `docs/outer-loop-escalation`:** one item's approval also covers the runs that plan's ladder launches — R0 at most twice per item, R1 runs beyond the two an approval already covers, one R2, one `review-only` per rebased head, one judge — bounded by those counts and by `escalation.cost_ceiling` where a person sets it, and nothing the ladder files is approved, so this row's "a new destination needs a person" stands. That amendment is that plan's own open item **T4** — the owner has not yet confirmed the amended text — so it is recorded here as that plan's answer of 2026-11-10 rather than as a settled ruling. |
| D1227 | New scopes for the state group (reopens D927's two-scope rule)? | **Yes: `state:read` and `state:write`**, `write` also gated by D1225; every token read-all/write-own as the spec says, but a token holding only `tasks:*` cannot touch state. | Reuse `tasks:write` for `apply_patch`: a spawn-capable token silently becomes a state-editing token and cannot be narrowed later without breaking it. | **Answered 2026-11-04.** New scopes `state:read` and `state:write`, write gated by D1225: the recommendation. Why: a `tasks:write` token must not silently become a state editor. |
| D1228 | What runs a decision agent, and what bounds its cost? | **Local `claude -p` first** on the person's own login, each call with a fixed brief, `--max-turns`, a pinned `max_output_tokens`, a **count cap** (proposal: 6 calls per hour, 40 per day) and a circuit breaker after 3 consecutive empty or failed cycles that pauses the daemon and raises a decision for the person. Cloud variant later on the cloud senior reviewer's pattern. | A Fugaro cloud run per decision: gateway-budgeted and isolated, but each cycle pays container start and a job slot; do it only for the security-sensitive class. Numbers are proposals, not measured (U4). | **Answered 2026-11-04.** Local `claude -p` with hard bounds (max-turns, pinned `max_output_tokens`, 6 per hour and 40 per day, circuit breaker after 3 failed or empty cycles): the recommendation. Why: the only dollar control on a person's own login. Numbers are proposals (U4). |
| D1229 | Event log or level-triggered reconciliation? | **Level-triggered in v1**: each tick derives actions from state vs the run view (idempotent, no cursor, no replay). Keep a small append-only **decision/audit log** (deterministic ids) only for the daemon's decisions and `user.message`; add a cursor when a producer needs one. | The spec's full event stream with ULIDs and a cursor: more machinery, an ordering problem across clocks, a dead-letter path, and the crash window below. | **Answered 2026-11-04.** Level-triggered v1 plus a small audit log with deterministic ids: the recommendation. Why: no cursor, no replay, no ordering problem in the first slice. |
| D1230 | Event ordering key, if a log exists | **Server-assigned** (RTDB push key / `ServerNow`), **deterministic ids** (`<run>:<transition>`) for producer retries; the cursor is a performance device, never the source of truth. | ULIDs minted by writers: laptop clocks make order ambiguous. | **Answered 2026-11-04.** Deterministic ids and a server-assigned order: the recommendation. Why: laptop clocks make writer-minted ULIDs ambiguous. |
| D1231 | Order of effect and commit | **Intent first**: commit the action intent (derived id: work item + attempt, **plus the minted run id and the launch-spec digest**) with `PutIfMatch`, then launch under that recorded run id, then commit the outcome. At-most-once for money; recovery re-issues the same launch under the recorded run id through `launchRun`/`--retry` (it reports an existing launch or launches once; it never mints a second run id), and the per-run-id launch claim is the concurrency fence (round-1 finding 3, corrected by round-2 W1). | The spec's act-then-commit: a crash between spawns twice because the id is not recorded yet. | **Answered 2026-11-04.** Intent first, launch under the derived id, then commit: the recommendation. Why: at-most-once for money across a crash. |
| D1232 | Platforms for the local daemon | **macOS launchd and Linux systemd user unit** installed by `fugaro orchestrator install`, one instance by an RTDB heartbeat lease (the mailbox lease pattern); Windows out of v1 (`docs/windows-cli`). A sleeping laptop is fine: cloud runs continue and the next tick catches up (level state). | macOS only (cheapest, matches the owner's machine); or all three (a service-manager abstraction to test per OS). | **Answered 2026-11-04.** macOS launchd and Linux systemd user unit, one instance by an RTDB heartbeat lease, Windows out of v1: the recommendation. Why: the mailbox lease is the existing fence; `docs/windows-cli` is not ready. |
| D1233 | Keep `summary_replace`? | **No in v1.** State is structured (items, decisions, facts); the human-readable summary is **generated** from them on read, never written by a model. Removes the narrative field a hostile or confused cycle can drift or poison, and the whole summary-versioning chain (spec Next step 7). | Keep it with version history and a periodic rebuild: more code, and a persistent prompt-injection carrier that re-enters every later prompt. | **Answered 2026-11-04.** Drop `summary_replace`: the recommendation. Why: no model-written narrative that re-enters every later prompt. |
| D1234 | Where is the model pinned per decision type, and who classifies "security-sensitive"? | The classifier is **deterministic code over changed paths** (the owner's reviewer-routing rule, F15), not model judgement and not configurable downward; the model name per class is a local config key, tightening-only against any project layer. | Model picks its own tier or a project may lower it: a security change reviewed by Sonnet because the description said "docs". | **Answered 2026-11-04.** Security-sensitive is deterministic code over changed paths, never configurable downward; the model per class is a tightening-only local key: the recommendation. Why: the class must not depend on how a change describes itself. |
| D1235 | Migration of the owner's scripts | **Shadow mode for about a week** (daemon prints what it would do beside the sweep), then it takes over bookkeeping only (launch when dependencies merged, mark finished, stuck nudge); merge and review-model choices stay with the person until decision agents have a record. The one-time session dump goes through the same validated, capped `apply_patch`. | Cut over at once: no comparison, and a bad rule launches real runs on the owner's installation (`project belong` must not be touched in live steps). | **Answered 2026-11-04.** **NOT THE RECOMMENDATION: the owner chose to cut over at once, with no shadow week.** The daemon replaces the owner's sweep, watcher and queue scripts immediately. Why: the owner chose it; no further reason was given. The consequence is under OPEN TENSIONS (section 6). |
| D1236 | Amending the owner-verbatim coordinator and central-orchestrator specs (auto-compact, Firestore) | **Do not edit them.** Add an "amended by `docs/stateless-orchestrator`" note to each design's README, as other designs do. Whether the coordinator's resident service becomes a per-event cycle is a P7/P8 question for its own design. | The owner edits the originals: authoritative but loses the record of what was asked. | **Answered 2026-11-04.** Do not edit the owner-verbatim coordinator and central-orchestrator specs; add an "amended by" note to each README: the recommendation. Why: keeps the record of what was asked. |
| D1237 | Session-start hook (F17: `docs/plugin-user-scope` has no hook; read as one printer, not a shared slot) | **One hook slot shared with `docs/plugin-user-scope`'s session-start nudge**: print a short `get_state` summary and any pending decision; `CLAUDE.md` instruction alone for v1 is the fallback. | A second hook: two things that print at start and must be ordered; or no hook: the session starts blind to state, the problem this design is for. | **Answered 2026-11-04.** One session-start hook slot shared with `docs/plugin-user-scope`'s nudge: the recommendation. Why: two printers at start would need ordering. |
| D1238 | Managed projects | The daemon and its decision agents **never run a gated converge or publish command**; they may report "an update is due" and nothing else. | Let a managed project's daemon call the gate: ties the agent's judgment to the converge gate the owner deliberately made deterministic. | **Answered 2026-11-04.** The daemon and its decision agents never run a gated converge or publish command and report "update due" only: the recommendation. Why: the managed gate stays deterministic. |
| D1239 | Spawn-guardrail defaults not in the repo (project running cap, per-minute spawn rate, batch size) | Put them in the **project policy as tightening-only** fields with conservative defaults (proposal: running cap = the person's `max_parallel`, batch 10 rather than the spec's 50); decided in the plan's slice that needs them. | The spec's 50: a looping cycle can launch 50 real runs before any person is asked. | **Answered 2026-11-04.** Project-policy fields, tightening-only, conservative defaults (running cap = `max_parallel`, batch 10, a per-minute spawn rate): the recommendation. Why: a looping cycle must not launch 50 runs before anyone is asked. |
| D1240 | Release slot | **0.21.0 or later**, after the MCP chain (0.20.0 slot) for anything that needs the hosted tools; the local deterministic daemon (D1221) is independent of MCP and can ship earlier if the owner wants the saving first. | Same window as MCP: both are security-heavy and both touch the rules and `fugaro update`. | **Answered 2026-11-04.** The local daemon may ship earlier; the MCP-dependent parts are 0.21.0 or later: the recommendation. Why: the daemon is independent of the MCP chain. |
| D1241 | Who writes the `orchestrator/` state node, before O2? | **The person's own credential** (option (a)): the CLI and the daemon write it with the person's ADC, O0's validator is the only shape check, and the rules refuse every identity they evaluate — a run-scoped job token and a `signJwt`-minted custom token alike. Reason: the rules do not bind a person's OAuth write at all (IAM bypasses `.write`), so the honest design claims no write-own guarantee rather than buying one that cannot be given (F4, trust boundary). | (b) A service-account writer behind the person's CLI — the coordinator's shape: a new identity to provision, grant and converge through `fugaro update`, and a new place the credential is read from, for a guarantee the rules still would not give a person's own CLI. (c) A custom-token claim the rules check: any launcher can mint it through `signJwt`, so it is a mitigation only. | **Answered 2026-11-04.** (a), the person's own credential, validation client-side, the rules refusing every identity they evaluate (a job token and a minted token alike), no write-own guarantee claimed: the recommendation. Why: write-own is not enforceable by the rules for a CLI person. O2's gate is lifted (section 6). |
| D1242 | A paired-device channel for person decisions: are approval, `goal_set` and a person decision resolved only from the paired phone or console? | **Not in v1: the Typed confirmation at a real terminal stands**, and a paired-device channel comes later as work of its own. Reason: the Typed confirmation stops the accident and most sessions, and no task in this plan needs the device channel, so requiring it would gate all of slice 1 on a surface nothing builds. | Require the paired device from v1: every person-only op (approve, `goal_set`, resolving a `waiting_on: person` decision) waits on a new channel — pairing, MAC, a prompt on the phone — and its shape fixes O0's `Approval` before slice 1 ships. The cost of deferring is the residual already stated: an adversary running as the person at a terminal is the person. | **Answered 2026-11-04.** The terminal Typed confirmation for now, a paired-device channel later: the recommendation. Why: it stops the accident, and no task here needs the device channel. The later channel may reshape O0's `Approval`; **no task is gated on it** (section 6). **Amended 2026-11-29: the Typed confirmation this row takes is removed by D1225's amendment — a session lands every op, and a paired-device channel is not built.** |
| D1243 | The session-start print versus D952's no-network rule: what does the print read? | **A local cache the daemon writes**: the print reads that file, shows its freshness stamp, and reaches no network, so D952 holds for the one check it governs. `state --brief` stays the explicit command that reads the node. Reason: the alternative changes a standing no-network rule for a print that runs at the start of every session, on the person's behalf, unasked (F17). | Amend D952 for this one read: the session-start check reaches the RTDB on the person's behalf at the start of every session, which is the thing D952 refuses, and a check that fails offline — the state a nudge must survive. The cost of the cache is staleness, which the freshness stamp makes visible, and a writer in the daemon (O8 gains it). | **Answered 2026-11-04.** The local cache the daemon writes: the recommendation. Why: D952's no-network rule holds at session start. **O8 gains the cache writer; O10 depends on O8 (level 4)** (section 6). |

| D1244 | What makes a run "long", and from what is its triage decided (BF2)? | **Deterministic code, never a model** (the D1221/D1234 pattern), fired by **age alone**: a run whose record shows a `StartedAt` older than the threshold is triaged, and the threshold is the **local** key `orchestrator.triage_after`, **default `2h`**, refused at load when it is not **under the run's own budget** (the default budget is 3h), so the triage fires while the run can still be ended by a decision rather than by the deadline. The triage reads **three things and nothing else**: the run's record (`runstore.Record`: status, outcome, `PushedHead`, `HeadSHA`, `ChangedFiles`, `Reviews`, `Tolerated`, `OwnerDecisions`, `StartedAt`/`Deadline`), the **pull request's state and its CI state** (draft or ready; green, red or pending), read from the provider through the same seam the merge uses — **and this CI read does not exist yet**: nothing in the tree reads a pull request's checks (`gitprov.PRInfo` carries no checks field, and neither `fugaro watch` nor `runs ls` reads one), so **O14 adds it**, and an answer that cannot be read is `CIUnknown` and reads as an absent answer (fail closed, D1245) — and **BF1's open-findings file** (the findings a run finalizes with at 80% of the budget, so it ends "completed with open findings"). The threshold is the person's patience with their own runs, so the **project layer cannot set it**: it is local-only, not a tightening-only policy field — O14 adds the field to the block's own struct (`policy.Orchestrator`, decoded strictly, so an unlisted member there is refused) and refuses it **by name** on the project path (`internal/projectpolicy`'s member check), with a local-only registry row and its `$defs.keyDefaults` entry in the settings schema, so a published layer that writes it is refused rather than ignored. **The four outcomes below are tried in one fixed order, and the first that matches is the one taken — escalate, then recommend-only, then merge-as-is, then restart** — because the two outcomes that act on the run are merge-as-is and restart, and an input nobody could read is a print and never a cancel (D1247), while escalate stays first because it acts on a finding the triage **did** read; so a run that two of the readings could cover is never resolved by the order a tick happens to check. | A model decides the triage (O12's decision agent): the class is code by the owner's own rule (D1234), and a long run is exactly the case that must not depend on a model call. Or no triage at all: the long run just sits until a person notices it, which is the cost D1221 exists to cut. Or a project-policy key: a project could make the person's own daemon act sooner or later than the person wants, on the person's own machine. | **Answered 2026-11-08.** Deterministic code, a local threshold (`orchestrator.triage_after`, default `2h`, under the run's budget), decided from the run record, the pull request's state and BF1's open-findings file: the recommendation. Why: the rule is code (D1234), the threshold is the person's own, and the run record and the pull request's state are reads the daemon already makes — the CI read is the one this task adds, and BF1's file is the one BF1 writes. **Amended 2026-11-10: replaced by D2032 of `docs/outer-loop-escalation`.** That plan's per-mode ladder table is the threshold — local-only in the same way, one set per rigor mode, halved on the critical path — and **`orchestrator.triage_after` was never built**: the key lived in these documents alone, so nothing shipped is retired. The rule above stands as written and is read by that plan rather than replaced by it — that plan's rung 3 is D1245's merge-as-is and its rung 4 D1246's split, and its rungs 0 to 2 run before this rule is read — and the CI read it adds stays this rule's, or that plan's SHA-bound `Checks` where it lands first. That amendment is that plan's own open item **T1** — the owner has not yet confirmed that it, not the older text, stands — so it is recorded here as that plan's answer of 2026-11-10 rather than as a settled ruling. |
| D1245 | What happens to a long run that has commits, green CI and no serious finding (BF2)? | **Merge as-is and file a follow-up task from the open findings** — the default outcome. It is chosen only on **positive evidence**, and **only for a run that is over**: the record's status is **terminal** (anything but `running`, so the triage never merges a run still in flight) and the pull request is **ready for review, not a draft** (`gitprov.PRInfo.Draft` false — a draft is what a failed run, a cancelled one and one still in flight all leave behind) — and then: the record shows **commits** (`PushedHead` set and `ChangedFiles` non-empty and **not truncated**), the pull request's **CI is green** — from the `gitprov.Provider` CI read **O14 adds** (D1244), never from a command's own idea of CI, so a red CI, a pending one and one that could not be read at all are all no merge — **the whole changed-path set is `Routine`** (`sensitivity.Classify(record.ChangedFiles.Paths) == sensitivity.Routine`: **one** path outside the routine allowlist — a workflow under `.github/`, `internal/creds`, `CLAUDE.md`, a prompt, Terraform, a tree nobody classified — means no merge, because the diff is the one input the run cannot describe away and the CI that judges it is a file it can write) — **no finding is critical**, and **none is high in a security path** — "security path" is O1's `Classify` over the finding's own file, never a word the finding uses about itself. The merge is **the one outcome that lands work without a person**, and only in exactly that case; with **any** input missing or ambiguous (no CI answer, an absent or unreadable findings file, a severity the triage does not know, an unreadable record, a truncated path set) the rule **fails closed** into the **recommend-only** outcome (D1247), which the fixed order above tries **before** the two outcomes that act: it merges nothing, cancels nothing and restarts nothing, and prints the input it could not read. The follow-up is a **new work item built from the open findings**, waiting for a person's approval like every other work item: the rule never approves one (D1226). | Always recommend and let a person merge: the owner's time, the cost D1221 exists to cut. Or merge on a model's judgement of the diff: a prompt-injected run merges itself. Or approve the follow-up too: a cycle that files and approves its own next attempt (D1226 forbids it). | **Answered 2026-11-08, and it is the owner's ruling: merge as-is with follow-ups is the default**, and it is the recommendation. Why: with CI green and no critical finding the work is good enough to land, and what is left becomes a follow-up rather than more rounds of the same run — once the run is **over** and its pull request is **ready**: a run still in flight past the threshold is never merged, it is D1246's or D1247's to read. **Amended 2026-11-10 by D2041 of `docs/outer-loop-escalation`:** the daemon may mark a stalled draft ready and then merge it, behind the local switch `escalation.ready_drafts` (default on, D2046), so "the pull request is ready for review" no longer excludes a draft the daemon readies. The gate above is unchanged, and it is evaluated at the exact head SHA that is readied, judged and merged, so a push in between refuses the merge. **The switch's default is ruled on:** that plan recommended **off** in its open item **T3** (`D2046`), and the owner ruled it **on** (2026-11-13, re-confirmed 2026-11-18), so the default is read from that plan. That plan's open items **T1**, **T3** and **T4** — the owner's confirmation of these amendments and of that default — were E0's gate and are the owner's to answer, not this page's. |
| D1246 | What happens to a long run that produced nothing usable (BF2)? | **Restart as a fresh follow-up with a smaller scope, split into sub-tasks.** Chosen when **every input was read** — an input the triage could not read is D1247's recommend-only, which the fixed order above tries before this outcome, so an absent findings file blocks this cancel as much as it blocks the merge — and the record shows **no commits** (`PushedHead` unset or `ChangedFiles` empty), **no progress** (the recorded stage, head and pushed head unchanged across the ticks the run has been past the threshold — a signal that counts only while the run is still in flight, because a finished run has no progress left to make and is D1245's to judge, not this rule's), or **the same finding looping across rounds** (the same file and class in two or more of the record's `Reviews`). The long run is **cancelled through the `fugaro cancel` path** (the cancel marker the runner sees, so it finalizes a draft PR) and the work is **filed as smaller work items** — sub-tasks, each its own item, each waiting for a person's approval; **the rule never re-launches the same spec**, because a spec that made no progress is exactly what spending G4's one automatic retry would waste. | Retry the same spec: the retry is spent and the daemon relaunches into the same loop. Or stop and ask the person: the owner's time on a case code can settle (no commits, no movement, a finding that keeps coming back). | **Answered 2026-11-08, and it is the owner's ruling: split the work into follow-up sub-tasks**, and it is the recommendation. Why: a run that made no progress will not make progress on the same spec, and smaller scopes are what a person can approve and what the daemon can then launch. **Amended 2026-11-10 by D2036 of `docs/outer-loop-escalation`:** the same finding repeating goes to that plan's rung 2 once and to this row's split if rung 2 repeats it, and new minor findings in every round go straight to D1245's merge-as-is. The split, its scope and this row's never-relaunch rule are unchanged. This amendment is the same **T1** confirmation D1244's carries, and it is recorded here as that plan's answer of 2026-11-10 rather than as a settled ruling. |
| D1247 | What stops the rule and asks the owner, where the decision is recorded, and how the owner reads it (BF2)? | **Escalate**: **a finding the triage read as critical, or a high one in a security path** (O1's `Classify` over the finding's file) stops the run — it is cancelled (the `fugaro cancel` path), nothing is merged and nothing is restarted — and raises a **`waiting_on: person` decision** (O0; only a person-class identity resolves it, D1225), which is where the owner's answer lands. **An input the triage cannot read is not critical and never cancels**: a severity that is missing or is not one the triage knows, a findings file that is absent, unreadable or not the runner's own finalize artifact, an unreadable record, a truncated path set and `CIUnknown` all take the fourth outcome, **recommend-only** — tried **before** the two outcomes that act on the run, so nothing is merged, cancelled or restarted, and the print names what could not be read, because a cancel is an action and an input nobody read is not evidence that the run is bad. **Every triage — its inputs, the threshold, its reasons and its outcome — is appended to the orchestrator audit log (O3)** under the deterministic id `<run>:triage`, so a repeated tick appends nothing and what the daemon decided survives the run. **`fugaro runs watch` is a read-only command that prints the same triage for the owner** — the same function, no writes, no merge, no flag that acts — so the owner sees what the daemon did and what it recommends without reading the audit log by hand. | A critical or security-high finding merged or restarted by code: the one case where a person's judgement is the whole point. Or no read-only view: the owner reads the audit log by hand, or never learns what the daemon decided. | **Answered 2026-11-08.** Escalate — cancel and a `waiting_on: person` decision — on a finding **read as** critical or a security-path one at high; **recommend only**, merging, cancelling and restarting nothing, on an input that cannot be read (an unknown severity, an absent or unattributable findings file, `CIUnknown`, a truncated path set); every triage in the audit log under `<run>:triage`, and a read-only `fugaro runs watch` printing the same triage: the recommendation. Why: a critical or security-high finding is never code's to land, and a decision the owner cannot read is not a decision. |

D1244-D1247 are written (BF2, 2026-11-08); **D1248-D1249 are reserved and unused.** The owner confirmed the block D1220-D1249 on 2026-11-04.

**The owner answered all of D1220-D1243 on 2026-11-04.** Twenty-three of the twenty-four are the recommendation; **D1235 is not** (cut over at once instead of a shadow week), and the plan's own questions carry one more owner ruling that is not the recommendation: **the retry rule (one automatic retry under the same approval)**, in the plan's section 6. **Q2 was ruled twice:** the answer this pull request first recorded (`fugaro update` offers the install) is superseded by **the owner's answer, 2026-11-04** — `fugaro setup` installs the daemon and `fugaro orchestrator install` upgrades it — which closes **T6** and opened **T7** (the carve-out of the HARD RULE the answer left behind). **T7 was then ruled on 2026-11-05, and the ruling is not the recommendation: `fugaro update` re-renders an installed unit when the rendered template changed, so the HARD RULE is literally true**, which amends Q2's "`fugaro update` never touches the unit" to "never installs a unit; it re-renders an installed one". All of it is in section 6 below.

**BF2's long-run triage rule (2026-11-08, D1244-D1247).** A run may outlive its usefulness without failing: BF1 (the runner finalizes with its open
findings at 80% of the budget, so such a run ends "completed with open findings" rather than failed) is exactly the case, and a finished run that nobody
triages costs the person the time D1221 exists to save. The rule is **code, never a model**; the threshold is the person's own key
(`orchestrator.triage_after`, default `2h`, under the 3h default budget) — **amended 2026-11-10: the threshold is the per-mode ladder table of
`docs/outer-loop-escalation` (D2032), and `orchestrator.triage_after` was never built**; the three reads are the run's record, the pull request's state **and its CI
state**, and **BF1's findings file** — of which the CI read is new code, because nothing in the tree reads a pull request's checks today (D1244); the
merge needs positive evidence (commits, a green CI, **a whole changed-path set inside the routine allowlist**, no critical finding, none high in a
security path) and **fails closed** without it — into the **recommend-only** outcome, tried before the two outcomes that act, which merges, cancels and restarts nothing, so an input nobody could
read is a print and never a cancel (D1245, D1247); and every triage is readable twice — in the audit log (O3) and in the read-only `fugaro runs watch`. All four decisions are the recommendation;
what the owner ruled on 2026-11-08 are the two defaults the rule rests on: **merge as-is with follow-ups** (D1245) and **split the work into follow-up
sub-tasks** (D1246). One input was external to this repository and is not any more: **BF1's writer landed 2026-11-25** (U10, `internal/runner/findings.go`), so the triage's third read is a read for every run from that release on, and the fail-closed path is left to the run that finalized before it, to one whose write did not land, and to a finding whose severity word the triage does not know.

## 5. UNVERIFIED

- **U1.** Whether the Firestore REST `documents:commit` and `beginTransaction`, with the per-document preconditions the client already
  wraps, would give the spec's multi-document atomic commit. Known from Google's public API, not exercised here; the repo's client does not
  call them.
- **U2.** Whether M1-M10 of the MCP plan are in flight on a branch: `origin/main` has no `mcpauth` code and none of the open pull requests
  listed on 2026-11-04 carries it. The brief says it is being built; the first tasks may sit on a long-lived branch not checked out here.
- **U3.** The owner's current scripts: `watch-pipeline.sh`, `queue.txt`, `finished.sh`, the sweep text. They are described in memory only
  and are not in the repository; what the daemon must replace is taken from that description.
- **U4.** The token and dollar cost of a cycle and of a decision call (about 10k in, 1k out is a design target, not a measurement); prompt
  cache behaviour at a cycle interval; the proposed call-count caps.
- **U5.** Cloud Run limits: the current maximum job task timeout, per-project and per-region execution quotas, Eventarc or Pub/Sub trigger
  latency and delivery guarantee for a Cloud Run job, and Firestore and RTDB sustained write rates. This container cannot reach the public
  documentation (the limitation `docs/coordinator/reconciliation.md` records as U1).
- **U6.** Whether the owner wants the single-user daemon under the Subscription licence (D1222's alternative); counsel's reading of what is
  "business" is not in the repo for this feature.
- **U7.** Whether the "hosted" and "cloud orchestrator" in the addendum are meant to be the central orchestrator (`docs/central-orchestrator`,
  plan only, D1-D26 open) or the coordinator's resident service (`ee/coordinator`, P7/P8 not started); the addendum treats them as one
  ("like the coordinator").
- **U8.** Live behaviour: nothing in this reconciliation was run against a real installation (RTDB, Firestore or Cloud Run). No owner check
  number is claimed. **Check 300 has since run — PASSED 2026-11-10, installation `fugaro`** (the register's row and section): the
  `orchestrator/` subtree, its marker and the person-write against the credential-less refusal are now read live, and the rest of the live
  behaviour this list carries stays open.
- **U9.** Which surface would deliver a push (Q3). Verified against `main`: the repository carries **no** push implementation. The phone's push is
  design-only (`docs/mobile/design/push-notifications.md`, Task P5.2, Phase 5 unscheduled; D121's "no push in v1", answered 2026-10-17), and the
  app depends only on Firebase analytics and crash reporting. The console's notification is a design gap (`docs/desktop-console-v2/spec.md` F27)
  whose D33 answer — derived from the watch feed by the console's own reader, off by default — is unbuilt (V2.7.3), and nothing under `console/src`
  uses Electron's `Notification` API. What does exist is the RTDB **mailbox** the phone polls (`mailbox/<mb>/{inbox,outbox,heartbeat}`, every write
  MAC-checked by the rules; pairing D165/D166): a foreground channel, not a push. So "the mobile push the owner already has" is not verifiable from
  this tree and is read as a setup outside it, the way F18 reads the owner's scripts.
- **U10.** BF1 (D1244's third input): the rule that ends a run "completed with open findings" at 80% of the budget, and the file it writes them to.
  `git grep` over this branch's `main` on 2026-11-08 found neither, and the brief named BF1 as work in flight beside this one. **The file half landed
  2026-11-25**: `internal/runner/findings.go` writes it at finalize, beside the run's record, from the deciding review round the run ended on, so the
  triage's third read is a read of a file this repository writes — the shape is pinned from both ends by `TestWriteFindingsPinsTheArtifact` (the bytes the
  runner writes) and `TestTriageReadsTheArtifactTheRunnerWrites` (the daemon's own reader over them). **The triage still fails closed on the file it cannot
  read** — no file, no merge, no cancel and no restart: the recommend-only outcome (D1247), which the fixed order tries before the two outcomes that act —
  and the run it cannot read is a run that finalized before that release or whose write did not land, which is why the writer names its own run id and writes
  an empty list rather than nothing when it has no finding. What stays unverified is the rest of BF1: **no run ends at 80% of its budget with open
  findings** — there is no such outcome in `internal/runstore` and no budget rule for it in `internal/runner` or `internal/config` — so the file is written
  by every finalize and read by the triage, but nothing yet produces the long run the rule was designed around. And the task that reads it (O14) still says
  **where the file comes from**: the runner's own finalize artifact for that run, never a path inside the checkout the run can write (open item (7)).

## 6. OPEN TENSIONS (reported, not resolved)

**T1. D1235 cut-over at once, and the rollback the owner ruled (answered 2026-11-04).** The owner chose no shadow week, so the daemon replaces
the sweep, the Monitor watcher and the queue scripts the day it is switched on. A bad launch rule then launches real runs with no comparison
period against the sweep. The mitigations that remain are D1226's approved-items-only spawn, D1239's caps (running cap, batch, per-minute
rate), the existing spend caps and the kill switch. **The owner ruled the rollback on 2026-11-04, and it is not the plan's open item any more:
the old scripts are kept 14 days and the rollback is documented and run by hand — stop the daemon, re-arm the sweep, the watcher and the queue
scripts. No rollback command is built** (the recommendation). The plan carries the manual steps as an owner-run item (O11) and Check 302's "scripts
still in place" never means both launching at once: the per-run-id claim is the daemon's own — a queue script launching the same work would double-launch
it, because nothing outside the daemon takes the claim — so the scripts' launching stops before the daemon starts.

**T2. D1224 against the hosted MCP design's deferral of `spawn_task`.** D1224 renames `retry_task` to `spawn_task`, but the hosted MCP design
was amended the same day to defer `spawn_task` out of its first slice (H2: it needs `signJwt`, a runs-bucket write and
`runWithOverrides`). The orchestrator's launch in v1 is therefore the **local single launch path** (`fugaro run`), not an MCP tool, and
the MCP state group must not depend on `spawn_task`.

**T3. D1227's new scopes need the MCP design to add them** (D927 amended). That edit belongs to the `docs/mcp-server` folder and is a
later task, not this one. **Written 2026-11-10** (section 8): the amendment is in `docs/mcp-server/spec.md` §5 and §11 and as a dated note
on D927 in `docs/mcp-server/reconciliation.md` §4a; the code half is task O16a.

**T4. The MCP server is unbuilt and its threat model was just re-reviewed** (an amendment to `docs/mcp-server` is in flight, run
20261104-224808-fe80). The MCP-dependent slice (slice 3 of the plan) waits for it. **Overtaken 2026-11-10** (section 8): that review
merged as `docs/mcp-server/reconciliation.md` §4a, the registry it waited for is on `main` (`ee/coordinator/mcpauth/tools.go`), and the
state group's own threat-model paragraph is now `docs/mcp-server/spec.md` §8; what still waits is the front door's reach into the
database (D2020 and D2021, answered (a) on 2026-11-10: a read-only role, no `apply_patch`) and its wiring, not the review.

**T5. The workspaces design reuses the MCP server** and was amended the same day; anything this design says about workspace caps
(D1222's `ee/` part) waits on that design as well. **Re-read 2026-11-10** (section 8, F29): W0-W6 and W8 are on `main` and W7 is open as
#2275; what O19 can be is D2022 (answered (a) on 2026-11-10: a workspace's refusal pauses the queue), and what it waits on, W7, is
named there.

**T6. Q2, ruled a second time: the install moves to `fugaro setup` (CLOSED — the owner ruled it on 2026-11-04).** The answer this pull request first
recorded put an **offer** in `fugaro update` behind a Typed confirmation, and that collided with the owner's standing **no prompts on a managed
project** rule (terminal included): the two readings it left — install silently on a human's machine, or never offer it there — were both about a
prompt. **The owner's answer, 2026-11-04 (a different answer from the one this PR first recorded, which is superseded):** the **first
install belongs to `fugaro setup`** — one of its listed steps, shown in its plan, at a real terminal only, **refused under a coding agent's marker**
(the unit is installed by the person's own run, never by an agent), and in a managed project the step follows the no-prompt rule: **no extra
confirmation, and the plan line names the unit and its path**. **Upgrades move out of `fugaro update`** and into **`fugaro orchestrator install`**,
which installs, re-renders and restarts the unit; **`fugaro update` never touches the unit** — amended on 2026-11-05 by **T7** to *never installs one,
and re-renders an installed one when the template changed* (below). The collision is gone rather than decided: nothing
asks a question the no-prompt rule forbids, and the install is a line of a plan the person already reads before it is applied. What the answer
leaves behind is not a question about prompts but about the HARD RULE, which is **T7**.

**T7. The daemon-unit carve-out of the HARD RULE (ANSWERED 2026-11-05 — and the answer is NOT the recommendation; it amends Q2's "never touches the
unit").** `CLAUDE.md`'s HARD RULE is that **`fugaro update` is the whole upgrade**, with no other operator step: one missed or broken update loses the
user's trust. Q2's answer takes the unit *out* of `update`, so after `brew upgrade` an installed daemon would keep running the old binary until
somebody ran `fugaro orchestrator install` — exactly the hole the HARD RULE exists to close. The plan read that as a deliberate carve-out; **the owner
refused the carve-out and ruled the HARD RULE literally true: `fugaro update` re-renders the daemon's unit when the rendered template changed**, so no
release asks the person for a second command. The boundaries the answer keeps:
**`fugaro setup` still installs the daemon first** (Q2, unchanged — the plan line names the unit and its path); **`update` only ever re-renders and
reloads a unit that is ALREADY installed: it never installs one, and never creates one for a project that did not choose it** (a machine that skipped
`setup` stays without a daemon until a person asks for one); and the re-render sits **behind the same plan-and-confirm rules as every other `update`
step** — a managed project's gate stays as it is, a terminal asks as it already does for that step's class — because it is a write to the person's own
home and their own service manager (launchd at login level, systemd `--user`), not a cloud write. **`fugaro orchestrator install` stays as the explicit
command** (the first install on a machine that skipped `setup`, and repair), but **no release's `### For operators` ever needs it**. What the plan had
already closed stays closed: **the daemon checks the binary the unit names (the stable path it rendered into the run, never `os.Executable()`, which
after a Linuxbrew upgrade is the deleted versioned path) each tick and, when that binary's version differs from the running process's, exits cleanly, so
launchd (`KeepAlive`) or systemd (`Restart=always`) starts the new binary from the stable path it already points at**, and **the state node's
`schema_version` migration runs in the daemon's start-up** (O0's `Migrate`). Check 301 has the owner exercise both halves on a real machine: a
brew-style upgrade with the daemon running, and a release that changes the unit's template converging under `fugaro update` alone. **The tension is
closed: nothing here is left for the owner to rule.**

**Open items T7's ruling leaves (reported, not decided).** (1) An `update` that cannot confirm the unit step writes no unit — an agent-marker run, a run
with no terminal, a managed gate that declines — so the unit stays out of date until the person runs `fugaro update` where they can answer. The drift is
visible (`doctor`, the session-start nudge) and the ruling keeps the managed gate as it is; **whether that consequence is right for a managed project,
where Q2 gave the setup step its no-prompt reading, is reported rather than decided**. (2) A hand-edited unit is reverted: the comparison is the rendered
template against the file on disk, so an edit a person made by hand is overwritten by the next `fugaro update` — which is what `fugaro orchestrator
install` already does — and telling such an edit from an old template would need a second stamp. **Reported, not decided** (O9).

**T8. The unit step's confirmation, ruled on 2026-11-10 (ANSWERED 2026-11-10 — and the answer is NOT the recommendation; it supersedes T7's "a terminal
asks for that step's class").** This is open item (1) above, closed by the owner. The owner's complaint of **2026-11-10** is that `fugaro update` stays
the whole upgrade **with no extra confirmation prompt**: a step `update` runs by itself may not add a question to the one command the person types, which
is the same objection Q2's ruling raised for a managed project and the reason T6 is closed. **The ruling: the re-render step asks nothing at a terminal
either.** `fugaro update` prints the step as a line of the plan it shows — the file it re-renders and where it lives — and re-renders it, which is the
standing Q2 gave the setup step's line ("no extra confirmation, because the step is a line of a plan the person already reads before it is applied").
What stays exactly as T7 left it, and is not widened by this answer: **`--yes` never covers the step**, so a run that cannot ask a person leaves it for
the person and names `fugaro update`; **a coding agent's session writes no unit** (the G2 marker rule), and the drift stays visible through `doctor` and
the session-start nudge; **a run with nobody at it writes no unit**; **the managed gate stays as it is** (the implementation plan's O9: no new exemption, and
`gatedStages` is untouched); and **`update` still never installs a unit** — a machine that did not choose the daemon still gets none from `update`, and
the setup door is the door that writes the first one. The consequence, stated rather than hidden: **a release that changes only the unit's template asks
the person nothing.** No covered stage has anything to change in that release, so the run's single confirmation — asked lazily, only when a stage in
front of it has something to do — is never printed, and the unit is re-rendered and the service reloaded on the strength of the plan line alone. That is
the trade the ruling makes: one command, no questions, on a write to the person's own file under their own home that names the same program it already
named. **Where this comes from, because the record has to say so rather than leave a reader to guess**: it is not this plan's reading and not the
implementing task's — the owner's instruction of **2026-11-10** carried it into task O9 as one of that task's hard rules (`fugaro update` stays the
whole upgrade **with no extra confirmation prompt**), which is the same objection Q2's answer raised for a managed project. The plan's `Typed` sentence
above is therefore **left standing rather than deleted**: the amendment below it is the ruling, and a reader who disagrees with the ruling reverses it in
the one place named here rather than hunting for the text that was removed. The reversal is one place — `internal/cli/update_unit_stage.go`'s `Apply` —
plus this document and the pin that holds the ruling; `TestDocsStatelessOrchestratorUnitRerenderAsksNothing` is that pin, and
`TestUpdateRerendersAnInstalledUnitWhenTheTemplateChanged` holds the behavior (`askedSomething` fails the test if the step ever prints a question).
**What an owner who does not confirm T8 restores, exactly**: the `askTyped` call in that `Apply` — the word `install`, the class T7 named and `install`
already takes — with `TestUpdateUnitStepNeedsATypedConfirmation` beside the tests above, which is the pin a branch that puts the ask back writes with it.
Until that ruling comes, the provenance above is what the record stands on: the task's hard rules carry the owner's instruction of 2026-11-10, and this
document says which sentence of the plan it supersedes rather than deleting it.

**Open items T8's ruling leaves (reported, not decided).** (1) `fugaro setup`'s first install and T8's re-render are the same stage under one name and now
answer a plan line the same way, so the class T7 asked for exists nowhere: a unit is code that runs at every login, and the step that writes or
re-renders one is fenced by the session (no marker, a person at the terminal, no `--yes`) rather than by a typed word. **Reported** (O9); the fence is
what the security review of the write path was given, and **whether the typed word comes back is the owner's to rule, not this task's**. (2) The update
door's step and the setup door's step are one name in `initflow`'s order and two implementations (`initStages` picks by door), so a rule that has to hold
for both — the fence above — is stated twice. **Reported** (O9).

**The program a re-render writes (the implementation's own narrowing, 2026-11-11; reported, NOT an owner ruling).** T7's re-render and T8's no-prompt
reading both compare the file on disk with the text this release renders, and that text carries **one binary path: the one this process is running**. Both
of them say "the same program it already named" (T8, above) — and the code did not: an `update` run from a checkout's `go build` or from `go run`'s
temporary binary re-pointed the installed unit at that path, silently, with nothing asking and the plan line naming only the unit's file. A unit runs its program at every login and restarts it whenever it stops (the template's keep-alive), so the unit would then
restart a program a `go clean`, a reboot or a deleted checkout takes away — and since both doors compare the file's **text**, the next `update` would find
it current and nothing would ever repair it. **The narrowing: the update door re-points an installed unit only at a fugaro a release installed** — a
versioned build (`internal/cli.Version`, which the release's ldflags stamp and a checkout's `go build`, `go run` and every test leave as `dev`) in a
directory that is not the system's temporary directory. Anything else writes nothing, prints **both paths** (the one the unit names, read back out of the
file, and the one this run is) and names `fugaro orchestrator install`, which is the command that points a unit at another program deliberately. What is
**not** narrowed: a re-render that keeps the program the unit already names still happens from any build, so a release that changes the template still
converges under one `fugaro update` (the HARD RULE), and the `setup` door keeps the re-point — the person is at a terminal, the plan line names both
paths, and the run they confirmed is the run that asked for the unit. **The residual, stated rather than hidden**: the rule reads two things — the version the
release stamped into the binary and the system's temporary directory — so a *versioned* fugaro copied into an ordinary directory (a scratch folder, a build
server's output directory) **is** written, because nothing this code can read tells it from an installation; what it catches is the two shapes an `update` is
run *from* without installing one, a `dev` build wherever it sits and any build inside the temporary directory. The pins are `TestUpdateNeverRepointsAUnitAtABuildThatWillNotBeThereTomorrow` and
`TestUpdateRerendersAUnitThatNamesAnotherPathOfTheSameInstall`, with `TestDocsStatelessOrchestratorUnitRepointRule` holding this paragraph. **The reversal
is one place**: `unitMayNameThisBinary` in `internal/cli/init_orchestrator_stage.go`, plus this paragraph and that pin.

**Open items BF2's triage rule leaves (2026-11-08; reported, not decided).** (1) **The findings file is BF1's, and the writer half of BF1 landed 2026-11-25**
(U10, `internal/runner/findings.go`): the rule's third input is a read for every run from that release on, so what remains fail-closed is the run that
finalized before it, one whose write did not land, and a finding whose severity word the triage does not know — nothing merged, cancelled or restarted,
which is the rule's own fourth outcome (D1247), tried before the two outcomes that act on the run — so the fail-closed reading is the fixed order's, not a promise about them. That is the safe reading, and no longer the only one. The other half of BF1 is still missing: **no run ends at 80% of its budget with open findings**, so no run reaches the file by the route the rule was designed around. (2) **The automatic merge is the first merge this design takes away from a person.** It is bounded
to a **finished** run (the record's status terminal, never one still in flight) with **a ready pull request** (not a draft), commits, green CI, **a diff wholly inside the routine allowlist**, no critical finding and none high in a security path, but the CI it reads is the check that ran, not the
review a person would have given: a green build over a diff nobody read is merged by code. That residual is why the escalation cases are code, why the
diff gate does not rest on the findings file at all (item (6)), and why the audit log carries the reasons. (3) **Two ticks, or two daemons, must not merge twice.** The pull request's own merged state and the `<run>:triage`
audit id are the fences: a second tick over a merged pull request appends nothing and acts on nothing (D1247, G12). (4) **`fugaro runs watch` prints a
recommendation for runs the daemon may have acted on already**, so the print must say which outcome was *taken* and which is only recommended — a
reader who cannot tell them apart would read a recommendation as a merge that happened. (5) **The CI read is new code and it is the merge's only
gate that a host can refuse to answer**: `gitprov.Provider` gains it in O14 (`PRInfo` carries no checks field today, and no command reads CI), the
daemon reads it with the person's own credential on the person's own machine, and a host that answers nothing — a rate limit, a token without the
checks scope, a network that is down — leaves the triage at `CIUnknown`, which is no merge and the **recommend-only** outcome, never a cancel. The
consequence is honest but it is a consequence: a person whose token cannot read checks gets a triage that never merges anything and only recommends,
and the print is where they find out why. (6) **The diff gate is an allowlist, so it makes the automatic merge rarer than the owner's answer sounds**:
`sensitivity.Classify` is `Routine` only for `docs/` and `website/` (minus the exceptions that carry what a reader installs or runs), and D1234 makes
everything it cannot place Sensitive, so a code change — however small, however green — is never merged by code, and neither is a diff that touches
`CLAUDE.md` or a workflow. That is deliberate: a denylist of "security paths" would be the guess D1234 refuses, and a run can write the CI
configuration that judges it. The cost is the owner's time on diffs a person would have merged, and it is **reported, not decided**. (7) **The
findings file must come from the runner, not from the checkout**: the run being judged shares its container with the coding agent, so a findings file
at a path in the working tree (or a claim in the pull request's own description) is not evidence — the triage reads **BF1's finalize artifact for that
run** from the run's own storage, and anything it cannot attribute to the runner's finalize is an unreadable input and so the recommend-only outcome.
BF1's writer is in this tree as of 2026-11-25 (U10, `internal/runner/findings.go`), so this is now a shape the runner writes and O14's reader is written against, with the round trip pinned in `internal/cli/orchestrator_triage_test.go`.

**Round-3 open items (reported; two of the three are now ruled).** (1) **Answered 2026-11-04 (D1242): no task is gated on the paired-device channel.** It names no gated task because approvals are consumed in O6 and O8 and the terminal Typed confirmation stands for now; the later channel may reshape O0's `Approval`, and nothing here fixes that shape. **Amended 2026-11-29: D1225's amendment removes the Typed confirmation, and nothing is gated on the channel either way.** (2) **Answered 2026-11-04, not the recommendation: the spec's retry row stands — an approval covers the first attempt and at most one automatic retry of the same approved spec.** The owner allowed the retry the spec's table wanted ("Task failed, first time: Code retries"); the plan had made one approval cover one attempt. `spec.md` is not edited; the correction is that one approval can now launch two runs, bounded by the caps, `Precheck` and the kill switch (section 3, "One approval covers the first attempt and at most one automatic retry"). (3) An ambiguous launch error stays in flight up to `ClaimTTL` (10 minutes, `launchRun`'s contract; the runner's `ErrDuplicateExecution` is the second fence), and a daemon's repeated "still in flight" ticks must not count toward the circuit breaker.

**Round-1 owner questions (all three answered 2026-11-04; the plan's gates on them are lifted).**

- **D1241. Who writes the state node, before O2?** **Answered as (a), the recommendation:** the person's own credential, validation client-side only, the rules refusing every identity they evaluate (a job token and a minted token alike), and O2 claiming no write-own guarantee. Why: the rules do not bind a person's OAuth write (IAM bypasses `.write`), so (b) a service-account writer buys a guarantee the rules still would not give, at the price of an identity to provision and converge, and (c) a claim-checked custom token is mintable by any launcher through `signJwt`, so a mitigation only. **O2's gate is lifted** (the plan's O2 no longer waits on this answer).
- **D1242. A paired-device channel for person decisions.** **Answered, the recommendation:** the terminal Typed confirmation stands for now and a paired-device channel comes later. **Amended 2026-11-29: D1225's amendment removes the Typed confirmation; no paired-device channel is built and nothing is gated on one.** Why: it stops the accident and most sessions, and no task here needs the device channel; requiring it would gate all of slice 1 on a surface nothing builds. The residual stays stated: the Typed confirmation is beatable by a pty wrapper and `env -u CLAUDECODE` passes the agent check, so it stops an accident, not an adversary running as the person. The later channel may reshape O0's `Approval`; **no task and no test is gated on it**.
- **D1243. The session-start print versus D952.** **Answered, the recommendation:** the print reads a **local cache the daemon wrote**, so D952's no-network rule holds at session start and the cache's freshness stamp is what tells the person how stale it is. Why: the alternative changes a standing no-network rule for a check that runs at every session start. **O8 gains the cache writer and O10 depends on O8 (level 4)**; `state --brief` stays the explicit read of the node.

## 7. What this reconciliation does not do

It writes no code, no Terraform and no rules change, and it does not approve any task. It keeps one rule from the folders it
reads: **no agent handles a credential**, and the daemon is not allowed to turn a refusal into an action.

## 8. The pass of 2026-11-10: O16 and O19 made tasks

Checked against `origin/main` at `d51ada6d5` on 2026-11-10, with the pull requests open that day. It makes O16 and O19 of the plan launchable
or says exactly what they wait on, writes the two MCP amendments T3 and T4 asked for into `docs/mcp-server`, and puts three new questions to
the owner. **It approved no task and answered none of its own questions; the owner answered D2020-D2022 as recommended and approved all
tasks on 2026-11-10** (the answer cells below).

**Numbers.** The highest decision number on `main` is D2019; the open #2285 holds D2030-D2069. This pass takes **D2020-D2029**: it uses
**D2020-D2022** and **D2023-D2029 are reserved**. Findings continue at **F24** and the UNVERIFIED list at **U11**; the resolutions are
**R1-R3**.

### Findings

**F24. Exists. The registry O16 waited for is on `main`, and so is the review T4 waited for.** The catalogue is
`ee/coordinator/mcpauth/tools.go:74-96`: `Register` refuses a name it does not map, and `Call` (`tools.go:303`) checks the token's scope
before a handler runs. The read tools M8 built are registered by `RegisterReadTools` (`ee/coordinator/mcpauth/tool_status.go:112`), which
**no binary called** until the owner assigned the wiring on 2026-11-11 and **M12** built it
(`ee/coordinator/cli/coordinator_serve.go`, registering the four tools on the front door's own
registry). The threat-model amendment T4 named is `docs/mcp-server/reconciliation.md` §4a. *Consequence:* F9's
"no registry" is overtaken; O16's files can be named, and it lands the way M8 did, built and registered by a function nothing calls yet
(the plan's O16a), with the serving half (O16b) waiting.

**F25. Rule. The scope vocabulary is closed, and every door refuses a name outside it.** `ScopeVocabulary` is `tasks:read, tasks:write`
(`ee/coordinator/mcpauth/limits.go:65-79`); an unknown scope is refused at the mint (`limits.go:182-189`), at the authorize step
(`authorize.go:504-519`), on the audit line (`audit.go:369`) and at the door, where `CheckScopes` refuses the **whole token**
(`scopes.go:38-48`); `limits_test.go:414` pins the two names. *Consequence:* D1227's two scopes are an additive change to one list and its
pin, and no stored record changes shape. During a rollout of a turned-on front door, an older revision refuses a token carrying a state scope
whole: a refusal, never a wrong answer.

**F26. Gap. An authorization that names no scope gets the whole vocabulary.** `requestedScopes` answers `slices.Clone(ScopeVocabulary)`
when the request carries none (`authorize.go:504-507`). With the state scopes in the vocabulary, every default sign-in would hold
`state:write`. *Resolution R1:* the default stays `tasks:read tasks:write`; a state scope is held only when asked for by name. This has one
defensible reading — D1227's own reason, "a `tasks:write` token must not silently become a state editor" — so it is stated, not asked.

**F27. Gap. The front door cannot reach the `orchestrator/` node, by design.** Its account `mcp_server` holds two grants, the runs bucket's
read and its own store, "and nothing else in this tree or the Firebase root grants it anything: no secret, no database, no actAs"
(`deploy/terraform/gcp/modules/installation/coordinator.tf:315-337`, the account at `:339`); the owner's D935 answer keeps database admin off
the public service (`docs/mcp-server/README.md`, finding H3); the Realtime Database has no path-level IAM, so any database grant reaches every
node (`docs/workspaces/implementation-plan.md` W7, citing `credentials.tf`); and O2's rules refuse every token writer, with the person's own
credential writing the node (D1241). *Consequence:* the state group's handlers can be built and tested against a fake, but **serving them
needs a grant nobody has decided** — D2020 for the read, D2021 for the write.

**F28. Gap. A call through the front door is never a person at a terminal.** D1225 lets only a person-class identity approve a work item,
set the goal or close a person's decision, and the CLI's person class is a Typed confirmation at a real terminal (G2) — **amended 2026-11-29: D1225's amendment removes that CLI confirmation; a session lands every op.** An MCP token is held
by a client program; the sign-in's paired-device approval carries the accepted residual H1 (any launcher can mint a device token,
`docs/mcp-server/README.md`), and D1242 put the stronger device channel later. *Resolution R2:* a state-group call is
`Actor{Class: Session}`, always; the person-only ops are refused through the front door, and only D1242's later channel could raise that.
Separately, the state node carries no owner (`internal/orchestrator/state.go:352-353`: `agent_id` and `role`; the `Owner` of
`internal/orchestrator/hooks.go:36-58` is a value the handoff takes, not a field it persists), so the spec's "write only to its own agent"
cannot be checked from the node — a cost carried by D2021's option (b).

**F29. Gap. Nothing gives the daemon a read of the workspace's stop or room.** The workspace's stop is `budget.PathKillGlobal` in the
workspace's own database (`internal/cli/budget_kill_workspace.go:7-12`), whose rules close every node to every reader
(`internal/budget/rules/workspace.json.tmpl`); W7 (open as #2275) delivers the headroom to a member's **job service account** only; the
daemon runs on the person's credential and reads its own project's kill switch (`internal/cli/orchestrator_run.go:351-378`). A run the daemon
starts into a stopped workspace is a started run, so its refusal counts as an attempt (G4) and spends its approval's allowance; the breaker
pauses the daemon only after `BreakerThreshold`, three cycles (`internal/orchestrator/breaker.go`). *Consequence:* "workspace caps" (D1222)
has no defined content that the tree can carry without a choice — D2022.
**Read 2026-11-13, after W7 merged (`d3b7613f`, #2275):** the fallback D2022 (a) rests on does not hold either — a run the workspace
refused is not distinguishable in the run record, and the cap's own refusal is on no call path at all (**U12**, resolved). O19 stays
blocked, and what unblocks it is a W-side record change rather than an O19 decision.

### Resolutions with one defensible answer

- **R1** (F26): the no-scope default stays the task pair.
- **R2** (F28): a front-door call is a `Session` actor; person-only ops are refused there.
- **R3:** `get_events` has **no cursor** (D1229, level-triggered) and takes `since` as `fugaro orchestrator events --since` does
  (`internal/cli/orchestrator_state.go:241-290`); both tools answer the CLI's `--json` fields with the same meanings
  (`orchestrator_state.go:61-72`, `:233-239`), and stored free text is cleaned on the way out (G3).

### DECISIONS (answered 2026-11-10)

| # | Question | Recommendation and reason | Alternatives and their cost | Answer |
| --- | --- | --- | --- | --- |
| D2020 | When the state group is served (O16b), how does the front door read the `orchestrator/` node? (F27) | **(a) A custom role holding `firebasedatabase.instances.get` and nothing else**, bound to `mcp_server` under the same `var.mcp_server` switch, a `cover.go` row added on purpose, applied by `fugaro update`. Why: it is the spec's MCP surface for the state, the account still holds no write and no admin (D935's line holds), and the role is the read half the credentials service's own custom role already holds (`deploy/terraform/gcp/modules/installation/credentials.tf:242-246`, as W7 reads it). **Cost:** the public service gains a read of **the whole database** — `pairing/`, `mailbox/`, `config/`, `spend/`, `runs/` and the rest of the rules' top-level nodes — because IAM has no path scope; a compromised front door reads all of it (U11). | **(b) No grant:** the state group stays registered by nothing and the CLI (D1223) is the only surface. Cost: MCP clients (the phone, hosted agents) never see orchestrator state. **(c) The coordinator's sweep copies** each orchestrator's fenced brief and event tail into an object the front door reads: the sweep's account already holds `firebasedatabase.admin` (`coordinator.tf:10-24`). Cost: a new object writer and grant, a copy as stale as the sweep's schedule, and the mirror the spec wants to retire. | Owner, 2026-11-10: as recommended |
| D2021 | Is `apply_patch` served through the front door? (F27, F28) | **(a) Not in this plan:** catalogued under `state:write` and registered by nothing, the way `spawn_task` is (D936); `fugaro orchestrator patch` (D1223) stays the write, revisited with D1242's paired-device channel. Why: serving it needs a database write on the public service, and under R2 what it would add is a session's ops, which the CLI already gives a local session. **Cost:** a remote MCP client can read the state and cannot change it. | **(b) Serve it with a custom write role (`instances.update`):** a whole-database write from a public endpoint, the shape D935 answered against, and write-own needs an owner field on the state node (a `schema_version` bump and a `Migrate` step, converged at the daemon's start-up and proved from the previous version). **(c) A relay** the person's daemon applies: a store both the front door and the person reach, which D935's single-member store refuses, so a second store and a queue to own. | Owner, 2026-11-10: as recommended |
| D2022 | What does O19 ("workspace caps", D1222's `ee/` part) deliver? (F29) | **(a) A workspace's refusal pauses the queue:** when a run the daemon launched ends refused by the workspace (its stop or its cap), the daemon trips its breaker at once — the existing `breaker-tripped` decision, `waiting_on: person` — so no further item is launched into the same refusal. No new read, no new cap number; W7 and W8 stay the money fence. **Cost:** it reacts after one wasted start, and it needs W7's run record to say the workspace refused (U12). | **(b) A pre-spawn read** of the workspace's stop and headroom: needs a read path that does not exist (a W-side route answering a person, or IAM on the workspace project for every member's person) — a `docs/workspaces` design change. **(c) Workspace-wide spawn caps** (running, rate) in the workspace node: a new published shape (a version bump and an `update` migration) and counting across projects a per-project daemon cannot see. **(d) Retire O19:** W7 and W8 are the whole fence; cost up to three starts into a stopped workspace per orchestrator, each spending an approval's allowance, before the breaker pauses. | Owner, 2026-11-10: as recommended. **Read 2026-11-13: the record W7 merged does not say it (U12, resolved NO), so O19's trigger fired and its precondition did not; the gap is reported, and O19 waits on a W-side record change.** |

**D2023-D2029 are reserved.** No tension between answers arises: D2020 was answered (a) and D2021 (a), so the public service gains a
whole-database read and no write; the compounding case (D2020 (a) with D2021 (b), a whole-database read and write) was not chosen.

### UNVERIFIED

- **U11.** What a whole-database read exposes, node by node: `pairing/<uid>` holds a payload sealed to the phone
  (`internal/budget/token/device.go:253`, its additional data) and the mailbox is MACed on the phone's side (`mobile/src/mailbox/mac.js`), but no node-by-node reading that no
  credential sits in the clear was done here. O16b's review reads it before D2020's grant is bound.
- **U12 (RESOLVED 2026-11-13 — the answer is NO).** Whether a run the workspace refused (its stop, its cap, or a failed settle) is
  distinguishable in the run record once W7 merges. #2275 is a draft; its diff names the refusals inside the credentials service, and how
  they reach the run's record was not established. O19's first act after the trigger is this reading. **The reading was made on 2026-11-13,
  W7 merged as `d3b7613f` ("workspaces: the workspace cap's meter, its alarm and the member's binding (W7)", 2026-11-11), and it answers NO.**
  W7 added no workspace marker to the halt vocabulary and no run-record field: its gateway hunks are the headroom read in
  `serviceAnswer` (`internal/gateway/service.go:697-706`), the header dropped from the agent's answer
  (`internal/gateway/forward.go:1445`) and the reader's own two fields (`internal/gateway/gateway.go:333-334`, the comment above them being
  `:327-332`), so the reason, scope and
  detail every halt is written with are the ones they were (`internal/gateway/service.go:145`, `:871-881`) and its 34 files touch no
  run-record or task file. Nothing in `internal/runstore`, `internal/task` or
  `internal/orchestrator` names a workspace at all either: `Record` carries no workspace field, `Halt.Scope` is `run | repo | global`
  (`internal/runstore/runstore.go:145`), and the halt reasons have no workspace member (`:74-129`). The two refusals read as follows.
  **The stop.** The workspace's kill switch is read by the workspace's own credentials service, which refuses the call with
  `state_unavailable` (`internal/credsvc/server.go:887-900`), and the member's gateway records the halt as
  `reason: "budget_unavailable"`, `scope: "run"`, `detail: "the credentials service cannot read the state it must read (state_unavailable)"`
  (`internal/gateway/service.go:792`, `:844-847`, `:871-881`: the detail is a constant, D143, so the service's own sentence — the one that
  names which switch stopped it — is never relayed). That is what a member's **own** project service answers when *it* cannot read its state,
  so the record says a credentials service refused and never which one. **The cap and a failed settle.**
  `WorkspaceMeter.Reserve`, `Settle`, `Room` and `SetWorkspaceHeadroom` have no non-test caller
  (`internal/credsvc/workspace_cap.go:20-44` states the deferral; `internal/credsvc/forward.go`'s paid-call path reserves nothing, settles
  nothing and writes no headroom; `docs/workspaces/implementation-plan.md` W7 names the wiring as a task no W-task owns), so no call is
  refused at a workspace ceiling and no run's call can fail to settle. **Consequence:** **D2022 (a)**'s stated cost — "it needs W7's run
  record to say the workspace refused" — is unmet, so O19 cannot be built as written and is reported to the owner rather than worked around
  (`docs/stateless-orchestrator/implementation-plan.md`, O19's "What waits, exactly, and the trigger"). Working around it is not open: an
  O19 classifier over the record it can read would have to claim every `budget_unavailable`/`run` halt — pausing the queue at once on any
  member's own credentials-service outage, and making `TestAnOrdinaryRefusalStillCountsTowardTheBreaker` assert the opposite of the rule it
  is named for. **One consideration for whoever writes that field** (it is a W-side change and not O19's): the halt is written into the
  run's own record, which the O7 join already treats as the run's to write (`internal/orchestrator/runview.go:3-11`), and the pause it
  triggers is `waiting_on: person` — so the field's writer owes the reason a run cannot claim it, or the daemon a bound on the pause, before
  a claimed refusal can stop a queue until a person answers.
  **Follow-up, 2026-11-15: the W-side change this unit asked for has landed, and it is the field's reader — not the consideration above.**
  `runstore.Halt` carries `workspace_refusal` (`internal/runstore/runstore.go`), one of `stop`, `cap` or `settle`
  (`internal/gateway/workspace_refusal.go`), absent for every run no workspace refused — so a record no longer reads the same for a
  workspace's refusal and a member's own service outage. What the field buys is that the honest writer cannot write it by accident: it is
  **never inferred** from the reason, the scope or the detail, only copied from the header a workspace's service puts on a refusal
  (`gateway.WorkspaceRefusalHeader`, read in `internal/gateway/service.go`'s `serviceAnswer`; `credsvc.SetWorkspaceRefusal` is its writer and
  has no caller yet, so no refusal of this release carries it). **It does not answer the consideration above, and its landing must not be read
  as if it did.** The halt is written into the run's own record by the run's own job account, and a run is the untrusted party here: a hostile
  run reaches that account's token from the metadata server, so it can write `halt.workspace_refusal` into its own record — or another run's —
  with no workspace's service involved at all (`SECURITY.md`, "Runs of one repository can see each other"). The gateway's read decides what the
  honest path writes and bounds nothing else. **So O19 still owes exactly what this unit asked for: a bound on the pause, or a source a run
  cannot write, before a claimed refusal stops a queue until a person answers.** The field names the refusal; it does not authenticate it, and
  a daemon that pauses on the record alone pauses on a claim any run can make. What is still true from the reading above is the second half:
  `WorkspaceMeter.Reserve` and `Settle` have no non-test caller, so no call is refused at a workspace ceiling and none fails to settle yet —
  the `cap` and `settle` markers are the wire's and the record's, and the calls that would write them arrive with the meter's wiring. O19
  remains a task of its own.
  **Follow-up, 2026-11-16: the bound is written, and the owner chose its shape.** Put the question this unit left open — a source a run cannot
  write is not available, so what bound does the pause owe — and the owner ruled **corroborate and auto-expire**, the recommendation.
  *Corroborate:* `ee/orchestrator.WorkspaceRefused` answers true only for a marker that is one of the three **and** a halt that is the shape
  that path writes — `budget_unavailable` / `run` / `the credentials service cannot read the state it must read (state_unavailable)`, the one
  shape `gateway.ValidWorkspaceRefusalHalt` states, which all three markers share because all three reach a member's gateway as the same typed
  refusal. A marker with another reason, another scope, another sentence, or no halt at all is an ordinary refusal: it counts toward the
  breaker exactly as O6's rule says, which is what `TestWorkspaceRefusedReadsOnlyTheRunRecord`'s table pins row by row.
  *Auto-expire:* the trip raises the breaker's own question — `breaker-tripped-workspace-<stamp>`, `waiting_on: person`, the id only the daemon
  may write — and it lifts itself after `orchestrator.WorkspacePauseWindow`, one hour (`internal/orchestrator/breaker.go`), unless a person
  answers it first. `BreakerOpen` reads the pause off the unanswered, unexpired questions of the prefix, so nothing retires the decision: a
  person may still answer it after the window, and the answer then changes nothing. What a forger reaches is therefore bounded, and the two
  ends are pinned together: a record whose halt is not that shape raises no pause at all, and one that is holds the queue for at most one
  window (`TestAForgedMarkerPausesAtMostTheWindow`, `TestAWorkspacePauseExpires`). A person who wants the queue stopped for longer stops it
  the way the other stops work, with the kill switch. The trip also leaves the audit line `<run>:workspace-refused` (D1230), and a log that
  cannot be written costs the evidence and not the stop. What this unit said is still true of the field: `credsvc.SetWorkspaceRefusal` has no
  caller, so no record of this release carries a marker for an honest path to corroborate.
