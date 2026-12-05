# Coupling and rigidity audit

**Status: plan only; nothing is implemented; no task approved.** Every decision is answered. See
[docs/status.md](../status.md) for the current table.

**Owner:** Dimi Paun. Received, reconciled and planned on 2026-12-05, against `origin/main` at
`cf262c1a3`.

A read-only agent that audits the repository for two design defects: concepts that should be
independent but are coupled (class C), and data fixed at deploy or start time that changes at the pace
of user actions (class S). Its first pass covers the credentials service, the launcher, installation
Terraform, the deployer and the stages between them, and writes one ranked report.

| File | What it is |
| --- | --- |
| [spec.md](spec.md) | The spec as received. No typo was fixed |
| [reconciliation.md](reconciliation.md) | Assumptions A1–A5, findings F1–F18, resolutions R1–R5, decisions D3740–D3745 with the owner’s answers, open items O1–O3, UNVERIFIED U1–U3 (U2 and U3 settled). **Where it disagrees with the spec, it wins** |
| [implementation-plan.md](implementation-plan.md) | The formats every task writes to, and five tasks (A1, P0, PC, PS, RP) in three levels. Nothing in it is approved |
| [implementation-plan.graph.json](implementation-plan.graph.json) | The plan's graph, as `fugaro plan graph` reads it |

**Headline findings:**
- The spec's example is live on `main`: the repository table is built by `infra.CredentialsJobAccounts`,
  validated by the installation module, rendered into `FUGARO_JOB_ACCOUNTS` and read once at start. It
  is the first pass's calibration case (F3).
- Class C is already a CLAUDE.md rule ("The concepts stay orthogonal"), and the repo-coupling audit
  already lists coupling to a repository (RC1–RC107). The new report cites them (F1, F2).
- `SECURITY.md` cites fail-closed (D143) for the empty-table refusal, so a seeded document is a claim
  to check, not an exemption (F6, R2).
- The repository is public, so a defect that weakens a trust boundary goes to private vulnerability
  reporting, and the report keeps one line for it (F17, R4).

**The owner's answers (2026-12-05, all as recommended):** D3740 a read-only
`.claude/agents/coupling-auditor.md`; D3741 the report in this folder; D3742 the spec's areas first;
D3743 known couplings reported with their owner, the repository table as calibration; D3744 seeds from
documents only; D3745 tasks run locally, one pull request each (amended after review round 2: PC and PS
run from a top-level session; O3 asks the owner to confirm).

**Numbers reserved:** decisions **D3740–D3749** (D3740–D3745 used). `main`'s highest was D3739
(provider-routes-onboarding), and the open pull requests carry none higher than D3715. No check number
is reserved.

**What waits on something external:** nothing. The repository table's fix belongs to the owner's own
drafts (O1, U1).
