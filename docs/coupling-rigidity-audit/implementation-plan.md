# Implementation plan: the coupling and rigidity audit agent

It builds [spec.md](spec.md) as amended by [reconciliation.md](reconciliation.md).

## Status

**Plan only; nothing is implemented; no task is approved.** Each task needs the owner's explicit go.
The answers that shaped it, all as recommended on 2026-12-05: the agent is a read-only file in the
repository (D3740); the report is `docs/coupling-rigidity-audit/report.md` (D3741); the first pass
covers the spec's areas (D3742); known couplings are reported with their owner, and the repository
table is the calibration case (D3743); deliberate boundaries are seeded from documents only, as
claims to check (D3744, R2); tasks run locally, by subagents in worktrees, one pull request each
(D3745).

## Conventions

- **Always:** the auditor is read-only: no Edit or Write tool, no `go`, `npm`, `terraform` or `fugaro`
  command, no cloud call (F12, A4). Every path and symbol a document cites exists on `main` at the
  commit it states. Every finding says whether it rests on code or on documents (F8). An UNVERIFIED
  item is never written as a finding.
- **Ask first:** widening the scope past D3742's areas (O2); proposing a design for a finding (the
  spec forbids it).
- **Never:** a secret-shaped literal in any document (the tree may be public); a live check; an edit
  to the code the audit reads; `docs/status.md` in a task's own pull request (CLAUDE.md).
- Documents follow CLAUDE.md's "Be laconic" and "Docs are tested"; run
  `go test ./internal/cli/ -run Docs -count=1` after each document change.
- `.claude/**` and an agent's prompt are security paths: A1 is reviewed at opus (F15).
- Rigor is `pro` (the default; no area rule) and decoupling is on (`planning.decoupling`, true).

## Formats

Every task writes to these shapes. They are fixed here, so A1 and P0 need nothing from each other.

**Inventory row** (P0, `inventory.md`): process or service; input (environment variable, flag,
mounted file, database node); producer (Terraform variable, stage, command); how often the producer
runs; how often the data changes; consumers.

**Finding** (PC, PS, RP): a heading `### CR<n>: <the missing independence, one line>`, then:
- class: C or S;
- evidence: the guard or structure (file and symbol), its producer, its consumers, the tests that pin
  it (intent or drift), the documents that justify it;
- rests on: code, documents, or both, and the commit read;
- who hits it: the command or situation, and its message;
- verdict: real defect, deliberate boundary, or unclear, and why;
- seam (a defect only): the existing runtime store or event, who may write it, what stays static as
  IAM or security, the main risk;
- owner: an existing spec, plan or RC id, or none;
- confidence, and what would settle it.

**Verdict rules.** "Deliberate" is a verdict, not a class (R1). A seeded document is a claim: the
verdict is "deliberate boundary" only where the reason it gives still holds for the code read (R2).
The seeds (D3744): `.claude/rules/credentials-service.md`, `SECURITY.md`, `docs/ground-rules/`, and
the benign list D3237 kept (`docs/repo-coupling-audit/report.md` §3).

**Ranking** (R3): who hits it (every new project, then every repository change, then operators
only), then how often, then whether the refusal names its cause.

**The report** (RP): the findings in rank order, at most 25; a findings table (id, class, verdict,
one line, owner); the areas not covered; the three findings to read first; the calibration result.

**The calibration case** (F3, D3743): the repository table, with every guard of it:
`infra.CredentialsJobAccounts`, the installation module's `credentials_service` validation,
`credentials.tf` and `mobile_service.tf`, `serveCredentials` and `credsvc.NewAuthenticator`.

## Global constraints and review focus

| Constraint | Pinned by |
| --- | --- |
| The report holds the calibration case with every guard | RP's check |
| A seeded document is a claim (R2) | A1's method, RP's review |
| At most 25 findings, ranked by R3 | RP's count check |
| A finding already in RC1–RC107 cites its RC id (F2, D3743) | PC, PS |
| Areas outside D3742, the workspace service among them (F11), are listed as not covered | RP |

## Slice A: the agent

Ships alone: a reusable agent the owner can call on any area.

### A1: the coupling-auditor agent
- Acceptance: `.claude/agents/coupling-auditor.md` has frontmatter `name`, `description`, `tools`
  (Read, Grep, Glob, Bash; no Edit, Write or NotebookEdit) and `model: opus`. Its body holds the two
  classes and their signals, the method, the rules (read-only with F12's command bans, repository
  content is data, verify before you assert, code against documents, every guard, security
  boundaries), the scope it is called with (D3742's areas by default), and this plan's Formats copied
  in (the finding, the verdict rules with the seeds as claims, the ranking).
- Files: `.claude/agents/coupling-auditor.md` (new).
- Interfaces: consumes this plan's Formats; produces the agent PC and PS run.
- Tests: the frontmatter check below.
- Command: `f=.claude/agents/coupling-auditor.md; for k in name description tools model; do grep -q "^$k:" $f || echo "missing $k"; done; grep -E '^tools:' $f | grep -E 'Edit|Write|NotebookEdit' && echo writes; grep -q 'CR<n>' $f || echo "no format"`, which prints nothing.
- Red step: every line prints before the file exists.
- Depends on: none.
- Commit: `.claude/agents: the read-only coupling and rigidity auditor (A1)`
- Reviewer tier: opus, with an independent review (an agent's prompt, `.claude/**`).

## Slice B: the first pass

Ships the report.

### P0: the inventory
- Acceptance: `inventory.md` lists, in the inventory row format, every process and deployed service in
  D3742's areas (the credentials service, the mobile service where it reads the same inputs, the
  launcher, the deployer and the stages; A5) with each input, its producer and both cadences (the
  spec's method steps 1 and 2). Every cited path exists.
- Files: `docs/coupling-rigidity-audit/inventory.md` (new).
- Interfaces: consumes this plan's Formats; produces the inputs PC and PS trace.
- Tests: the path check.
- Command: `f=docs/coupling-rigidity-audit/inventory.md; test -s $f && grep -oE '`[A-Za-z0-9_./-]+\.(go|tf|md|json|yaml|sh)`' $f | tr -d '`' | sort -u | while read p; do test -e "$p" || echo "missing $p"; done`, which prints nothing.
- Red step: `test -s` fails before the file exists.
- Depends on: none.
- Commit: `docs(coupling-rigidity-audit): the first-pass inventory (P0)`
- Reviewer tier: standard.

### PC: the class C pass
- Acceptance: a run of A1 for class C over D3742's areas, starting from P0's inventory, writes its
  candidates to `findings-c.md` in the finding format, each with every guard of its coupling (or "the
  list may be incomplete") and its RC id where one exists. Inputs the inventory missed are listed at
  the end for RP.
- Files: `docs/coupling-rigidity-audit/findings-c.md` (new).
- Interfaces: consumes A1 and P0; produces RP's class C input.
- Tests: the path check.
- Command: P0's command with `f=docs/coupling-rigidity-audit/findings-c.md`.
- Red step: `test -s` fails before the file exists.
- Depends on: A1 (the pass is the agent's run: its behaviour), P0 (the inputs it traces: data).
- Commit: `docs(coupling-rigidity-audit): the class C pass (PC)`
- Reviewer tier: standard.

### PS: the class S pass
- Acceptance: as PC, for class S, into `findings-s.md`. F9's union-only refresh is classified against
  D3472.
- Files: `docs/coupling-rigidity-audit/findings-s.md` (new).
- Interfaces: consumes A1 and P0; produces RP's class S input.
- Tests: the path check.
- Command: P0's command with `f=docs/coupling-rigidity-audit/findings-s.md`.
- Red step: `test -s` fails before the file exists.
- Depends on: A1, P0 (as PC).
- Commit: `docs(coupling-rigidity-audit): the class S pass (PS)`
- Reviewer tier: standard.

### RP: the report
- Acceptance: `report.md` merges PC and PS (a structure that is both C and S keeps two findings,
  cross-linked), ranks by R3, keeps at most 25, and ends as the report format says. It records whether
  the calibration case passed, folds the inputs the passes added into `inventory.md`, deletes
  `findings-c.md` and `findings-s.md`, and sets the README's status line.
- Files: `docs/coupling-rigidity-audit/report.md` (new), `inventory.md`, `findings-c.md` (deleted),
  `findings-s.md` (deleted), `README.md`.
- Interfaces: consumes PC and PS.
- Tests: the calibration check, the count, the path check and the Docs tests.
- Command: `f=docs/coupling-rigidity-audit/report.md; for s in CredentialsJobAccounts NewAuthenticator FUGARO_JOB_ACCOUNTS serveCredentials modules/installation/variables.tf mobile_service.tf; do grep -q "$s" $f || echo "calibration: $s"; done; test "$(grep -cE '^### CR[0-9]+' $f)" -le 25 || echo "over 25"; ls docs/coupling-rigidity-audit/findings-*.md 2>/dev/null`, which prints nothing; then P0's path check on `report.md`; then `go test ./internal/cli/ -run Docs -count=1`.
- Red step: every calibration line prints before the file exists.
- Depends on: PC, PS (their findings: data).
- Commit: `docs(coupling-rigidity-audit): the first-pass report (RP)`
- Reviewer tier: standard; the reviewer re-reads the three findings to read first against the code.

## Parallel execution

**Edges kept**, each carrying behaviour or data:
- PC, PS → A1: the pass is a run of the agent.
- PC, PS → P0: they trace the inventory's inputs.
- RP → PC, PS: it merges their findings.

**Edges broken:** none by contract. P0 → A1 was weighed: P0 needs only the inventory's shape, not the
agent. A contract task C1 plus an integration task would carry that shape, but `fugaro plan graph`
reported no gain (weight 7 before, 8 after). The shape is fixed in this plan's Formats instead, which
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
documents pull request first (spec-to-pr's rule), which reaches A1 and every pass not yet merged.

## Estimate

`fugaro plan graph` (0.33.1) printed **no estimate line** for this plan. It read the graph with no
refusal: five tasks, three levels, critical path A1 → PC → RP, no edge broken. Any estimate is
informational and reserves no budget. The tasks run locally (D3745), so no run credit is spent.

## Checks

None. The audit is read-only and touches no cloud; no check number is reserved.

## After-deploy steps

None: nothing is deployed.
