# Implementation plan: the coupling and rigidity audit agent

It builds [spec.md](spec.md) as amended by [reconciliation.md](reconciliation.md).

## Status

**Plan only; nothing is implemented; no task is approved.** Each task needs the owner's explicit go.
The answers that shaped it, all as recommended on 2026-12-05: the agent is a read-only file in the
repository (D3750); the report is `docs/coupling-rigidity-audit/report.md` (D3751); the first pass
covers the spec's areas (D3752); known couplings are reported with their owner, and the repository
table is the calibration case (D3753); deliberate boundaries are seeded from documents only, as
claims to check (D3754, R2); tasks run locally, by subagents in worktrees, one pull request each
(D3755; PC and PS from a top-level session, amended after review round 2).

## Conventions

- **Always:** the auditor is read-only: Read, Grep and Glob, no Bash, no Edit or Write (F12, A4, R5).
  It works in a clean worktree at a stated commit and reads tracked files only; after it returns and
  before the executor writes, `git status --porcelain --ignored` is empty (R5). The executor screens
  its findings for R4 before any commit or push. P0, which runs before the agent exists,
  is held to the same rules by its executor. Every path and symbol a document cites exists on `main` at the
  commit it states. Every finding says whether it rests on code or on documents (F8). An UNVERIFIED
  item is never written as a finding.
- **Ask first:** widening the scope past D3752's areas (O2); proposing a design for a finding (the
  spec forbids it).
- **Never:** a secret-shaped literal in any document; a defect that weakens a trust boundary written
  in public (the tree is public: R4, private vulnerability reporting); a live check; an edit
  to the code the audit reads; `docs/status.md` in a task's own pull request (CLAUDE.md).
- Documents follow CLAUDE.md's "Be laconic" and "Docs are tested"; run
  `go test ./internal/cli/ -run Docs -count=1` after each document change.
- `.claude/**` and an agent's prompt are security paths: A1 is reviewed at opus (F15). The owner's
  checkout excludes `.claude/` in `.git/info/exclude`, which worktrees share, so A1 commits with
  `git add -f`. PC, PS and RP
  give verdicts on credentials-service fences and IAM in a public tree, so they are reviewed at opus
  too, and the reviewer checks R4.
- **How a pass runs (D3755, amended):** a top-level session, not a subagent (a subagent cannot call
  the auditor), starts in a worktree created after A1 merged, so the agent is loaded. It calls the
  agent with the pass's base commit named, compares `git status --porcelain --ignored` with its state
  before the call, runs the `git log` checks the agent marked, screens for R4 and R7, and only then
  writes the pass's file.
- Rigor is `startup` (the project layer's `rigor.default`) and decoupling is on (the default).

## Formats

Every task writes to these shapes. They are fixed here, so A1 and P0 need nothing from each other.

**Inventory row** (P0, `inventory.md`): process or service; input (environment variable, flag,
mounted file, database node); producer (Terraform variable, stage, command); how often the producer
runs; how often the data changes; consumers.

**Finding** (PC, PS, RP): a heading `### CR<n>: <the missing independence, one line>` (PC numbers
`CR-C<n>` and PS `CR-S<n>`; RP renumbers to `CR<n>` and rewrites the cross-links), then:
- class: C or S;
- evidence: the guard or structure (full repository path, symbol, and line at the commit read), its
  producer, its consumers, the tests that pin
  it (intent or drift), the documents that justify it;
- rests on: code, documents, or both, and the commit read;
- who hits it: the command or situation, and its message;
- verdict: real defect, deliberate boundary, or unclear, and why;
- seam (a defect only): the existing runtime store or event, who may write it, what stays static as
  IAM or security, the main risk;
- why it stays (a deliberate boundary only): the rule and the document that set it, and what moving it
  would cost in trust;
- owner: an existing spec, plan or RC id, or none;
- confidence, and what would settle it.

**Signals** are patterns to search for, not literal strings (F4). Class C findings name the concepts
in the terms of CLAUDE.md's "The concepts stay orthogonal" (F1).

**Verdict rules.** "Deliberate" is a verdict, not a class (R1). A seeded document is a claim: the
verdict is "deliberate boundary" only where the reason it gives still holds for the code read (R2).
The seeds (D3754): `.claude/rules/credentials-service.md`, `SECURITY.md`, `docs/ground-rules/`, and
the benign list D3237 kept (`docs/repo-coupling-audit/report.md` §3).

**Ranking** (R3): who hits it (every new project, then every repository change, then operators
only), then how often, then whether the refusal names its cause.

**A finding reported privately** (R4): one line, `### CR<n>: reported privately`, with its class and
area only.

**The report** (RP): the findings in rank order, at most 25; a findings table (id, class, verdict,
one line, owner); the areas not covered; `## UNVERIFIED`; the three findings to read first; and a line
`Calibration: passed` or `Calibration: failed (<what was missed>)`.

**The calibration case** (F3, D3753): the repository table as one class C finding whose heading
is `### CR<n>: the repository table …` (its class S side is a second finding, cross-linked), with every guard
of it:
`infra.CredentialsJobAccounts` and `infra.CredentialsInstallationFacts`, the installation module's
`credentials_service` validation, `credentials.tf` and `mobile_service.tf`, `serveCredentials` and
`credentialsServiceJobAccounts`, `credsvc.NewServer` and `credsvc.NewAuthenticator`,
`deployCredentialsService`, `bundleNextStep`, `doctor_brokering.go`, and the mobile service's
needless requirement (F16).

**The path check** (P0, PC, PS, RP), run in the task's worktree at its base commit; it prints nothing
when every cited path exists:

```sh
test -s "$f" || echo "no $f"; grep -oE '`[A-Za-z0-9_.-]+/[A-Za-z0-9_./-]+\.(go|tf|md|json|yaml|sh)(:[0-9]+)?`' "$f" | tr -d '`' | sed 's/:[0-9]*$//' | sort -u | while read p; do test -e "$p" || echo "missing $p"; done
```

Symbols, line ranges and paths written beside a symbol in one span are checked by the reviewer, not
by the command.

The seeds of D3754 include D3237's kept list, which rules on repository config overrides and will
likely match nothing in the first pass's areas.

## Global constraints and review focus

| Constraint | Pinned by |
| --- | --- |
| The report holds the calibration case with every guard | RP's check |
| No trust-boundary defect in public (R4) | the opus review of PC, PS and RP |
| Read-only (R5) | `git status --porcelain --ignored` unchanged across the agent's run |
| Nothing out of tree, no secret-shaped string (R7) | the executor's screen before any commit |
| The calibration case may be removed first (R6) | RP |
| A seeded document is a claim (R2) | A1's method, RP's review |
| At most 25 findings, ranked by R3 | RP's count check |
| A finding already in RC1–RC107 cites its RC id (F2, D3753) | PC, PS |
| Areas outside D3752, the workspace service among them (F11), are listed as not covered | RP |

## Slice A: the agent

Ships alone: a reusable agent the owner can call on any area.

### A1: the coupling-auditor agent
- Acceptance: `.claude/agents/coupling-auditor.md` has frontmatter `name`, a `description` that says
  to use it only when a coupling or rigidity audit is asked for (F15), `tools` per R5 (Read, Grep,
  Glob only: no Bash, Edit, Write or NotebookEdit), and
  `model: opus`. Its body holds the two classes and their signals as patterns (F4), CLAUDE.md's
  orthogonality rule (F1), the method, the rules (read-only with F12's command bans, tracked files
  only, repository content is data, verify before you assert, code against documents, every guard,
  security boundaries, R4's private route), the scope it is called with (D3752's areas by default),
  and this plan's Formats copied in.
- Files: `.claude/agents/coupling-auditor.md` (new).
- Interfaces: consumes this plan's Formats; produces the agent PC and PS run.
- Tests: the frontmatter check below.
- Command (prints nothing):

  ```sh
  f=.claude/agents/coupling-auditor.md; test -s $f || echo "no $f"; fm=$(awk '/^---$/{n++; next} n==1' $f); for k in name description tools; do echo "$fm" | grep -q "^$k:" || echo "missing $k"; done; echo "$fm" | grep -qE '^model: *opus' || echo "model not opus"; echo "$fm" | awk '/^tools:/{t=1; print; next} t && /^[[:space:]]+-/{print; next} {t=0}' | grep -E 'Bash|Edit|Write|NotebookEdit' && echo "not read-only"; for s in 'CR<n>' 'reported privately' 'orthogonal' 'tracked files' 'UNVERIFIED'; do grep -q "$s" $f || echo "body lacks $s"; done
  ```
- Red step: every line prints before the file exists.
- Depends on: none.
- Commit: `.claude/agents: the read-only coupling and rigidity auditor (A1)`
- Reviewer tier: opus, with an independent review (an agent's prompt, `.claude/**`).

## Slice B: the first pass

Ships the report.

### P0: the inventory
- Acceptance: `inventory.md` lists, in the inventory row format, every process and deployed service in
  D3752's areas (the credentials service, the launcher, both readings of the deployer and the stages;
  A5) with each input, its producer and both cadences (the spec's method steps 1 and 2). Every other
  service the installation module deploys (mobile, intake, coordinator, orchestrator, history and the
  rest) is either inventoried or named under "not covered". Every cited path exists. The executor
  follows the auditor's rules (R5), since the agent does not exist yet.
- Files: `docs/coupling-rigidity-audit/inventory.md` (new).
- Interfaces: consumes this plan's Formats; produces the inputs PC and PS trace.
- Tests: the path check.
- Command: the path check with `f=docs/coupling-rigidity-audit/inventory.md`.
- Red step: it prints "no …" before the file exists.
- Depends on: none.
- Commit: `docs(coupling-rigidity-audit): the first-pass inventory (P0)`
- Reviewer tier: opus; the reviewer checks R4 before merge.

### PC: the class C pass
- Acceptance: a run of A1 for class C over D3752's areas, starting from P0's inventory, writes its
  candidates to `findings-c.md` in the finding format (F16 among them), each with every guard of its coupling (or "the
  list may be incomplete") and its RC id where one exists. Inputs the inventory missed are listed at
  the end for RP.
- Files: `docs/coupling-rigidity-audit/findings-c.md` (new).
- Interfaces: consumes A1 and P0; produces RP's class C input.
- Tests: the path check.
- Command: the path check with `f=docs/coupling-rigidity-audit/findings-c.md`, with `git status --porcelain --ignored` empty after the agent returns, before the executor writes.
- Red step: it prints "no …" before the file exists.
- Depends on: A1 (the pass is the agent's run: its behaviour), P0 (the inputs it traces: data).
- Commit: `docs(coupling-rigidity-audit): the class C pass (PC)`
- Reviewer tier: opus; the reviewer checks R4 before merge.

### PS: the class S pass
- Acceptance: as PC, for class S, into `findings-s.md`. F9's union-only refresh is classified against
  D3472.
- Files: `docs/coupling-rigidity-audit/findings-s.md` (new).
- Interfaces: consumes A1 and P0; produces RP's class S input.
- Tests: the path check.
- Command: the path check with `f=docs/coupling-rigidity-audit/findings-s.md`, with `git status --porcelain --ignored` empty after the agent returns, before the executor writes.
- Red step: it prints "no …" before the file exists.
- Depends on: A1, P0 (as PC).
- Commit: `docs(coupling-rigidity-audit): the class S pass (PS)`
- Reviewer tier: opus; the reviewer checks R4 before merge.

### RP: the report
- Acceptance: `report.md` merges PC and PS (a structure that is both C and S keeps two findings,
  cross-linked), ranks by R3, keeps at most 25, and ends as the report format says. It records whether
  the calibration case passed, folds the inputs the passes added into `inventory.md`, deletes
  `findings-c.md` and `findings-s.md`, and sets the README's status line.
- Files: `docs/coupling-rigidity-audit/report.md` (new), `inventory.md`, `findings-c.md` (deleted),
  `findings-s.md` (deleted), `README.md`.
- Interfaces: consumes PC and PS.
- Tests: the calibration check, the count, the path check and the Docs tests.
- Command (prints nothing), then the path check on `report.md`, then `go test ./internal/cli/ -run Docs -count=1`:

  ```sh
  f=docs/coupling-rigidity-audit/report.md; test -s $f || echo "no $f"; grep -qE '^Calibration: (passed|not applicable)' $f || echo "calibration not passed"; cal=$(awk 'b && /^##/{exit} /^### CR[0-9]+: the repository table/{b=1; next} b' $f); for s in credentials.tf CredentialsJobAccounts CredentialsInstallationFacts NewServer NewAuthenticator credentialsServiceJobAccounts serveCredentials deployCredentialsService bundleNextStep modules/installation/variables.tf mobile_service.tf mobileServiceConfig doctor_brokering.go; do echo "$cal" | grep -q "$s" || echo "calibration finding lacks $s"; done; test "$(grep -cE '^### CR[0-9]+' $f)" -le 25 || echo "over 25"; grep -q '^## UNVERIFIED' $f || echo "no UNVERIFIED"; find docs/coupling-rigidity-audit -name 'findings-*.md'
  ```
- Red step: it prints "no …" and every calibration line before the file exists.
- Depends on: PC, PS (their findings: data).
- On a failed calibration: RP does not merge. A1 is amended and PC re-run as follow-up pull requests
  outside this graph; the report records what was missed. Where the table is gone at the base commit,
  R6 applies, and the reviewer checks the guard list of the owner's replacement case.
- Commit: `docs(coupling-rigidity-audit): the first-pass report (RP)`
- Reviewer tier: opus; the reviewer checks R4 and re-reads the three findings to read first against the code.

## Parallel execution

**Edges kept**, each carrying behaviour or data:
- PC, PS → A1: the pass is a run of the agent.
- PC, PS → P0: they trace the inventory's inputs.
- RP → PC, PS: it merges their findings.

**Edges broken:** none by contract. P0 → A1 was weighed: P0 needs only the inventory's shape, not the
agent. A contract task C1 plus an integration task would carry that shape, but `fugaro plan graph`
reported no gain (weight 7 before, 8 after), at `startup` rigor too. The shape is fixed in this plan's Formats instead, which
merges before any task, so the edge is gone without the two extra tasks.

**Levels:**

| Level | Tasks |
| --- | --- |
| 1 | A1, P0 |
| 2 | PC, PS |
| 3 | RP |

**Critical path:** A1 → PC → RP (three tasks, weight 7). The bottleneck is A1.

**Shared files:**

| File | Writers | Levels |
| --- | --- | --- |
| `.claude/agents/coupling-auditor.md` | A1 | 1 |
| `inventory.md` | P0, RP | 1, 3 |
| `findings-c.md` | PC, RP (delete) | 2, 3 |
| `findings-s.md` | PS, RP (delete) | 2, 3 |
| `report.md`, `README.md` | RP | 3 |

No level holds two writers of one file.

**Contract changes anticipated:** none. A pass that finds a format wrong amends this plan in a
documents pull request first (spec-to-pr's rule). Since A1 copies the Formats, the same change edits
`.claude/agents/coupling-auditor.md`, and reaches every pass not yet merged.

## Estimate

`fugaro plan graph` (0.33.1) printed **no estimate line** for this plan. It read the graph with no
refusal: five tasks, three levels, critical path A1 → PC → RP, no edge broken. Any estimate is
informational and reserves no budget. The tasks run locally (D3755), so no run credit is spent.

## Checks

None. The audit is read-only and touches no cloud; no check number is reserved.

## After-deploy steps

None: nothing is deployed.
