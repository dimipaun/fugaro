# Reconciliation: the coupling and rigidity audit agent

Checked against `origin/main` at `cf262c1a3` on 2026-12-05; re-checked at `f47ea63e8` after review
round 3 (`docs/credentials-identity-repo` landed, #4883). **Where this document disagrees with
[spec.md](spec.md), it wins.**

The spec is one capability (an agent that audits and reports), so there is no capability map.

## 1. Assumptions

- **A1.** The agent audits this repository, Fugaro. It is a contributor's tool, not a feature shipped
  to Fugaro users (D3750 confirms).
- **A2.** The agent writes nothing. The session that invokes it writes the report from what it
  returns.
- **A3.** The 25-finding cap is the report's. A partial pass (one class) may hold more candidates;
  the report keeps at most 25.
- **A4.** "No cloud calls" covers `fugaro` commands that read the cloud (`settings`, `runs ls`,
  `doctor`). The agent reads the checkout and `git` only.
- **A5.** "Launcher" is the launch path of `fugaro run` (`internal/cli/run.go`) and the launcher
  class the credentials service and intake admit (`FUGARO_LAUNCHER_ACCOUNTS`, read in
  `internal/cli/credentials_serve.go` and `internal/cli/intake_serve.go`). "Deployer" has two readings:
  the managed-deployer identity (`deploy/terraform/gcp/modules/installation/deployer.tf`, D75), and the
  code that derives and applies the installation (`internal/infra`: `tfvars.go`, `projectjobs.go`;
  the `setup` and `update` stages in `internal/cli/init_stages.go` and `internal/cli/update*.go`). The
  spec's "deployer refusal" is the second; the first pass covers both, the identity as a likely
  deliberate boundary.

## 2. Spec concept against what the repository already has

| Spec concept | What the repository has |
| --- | --- |
| Class C, coupling between independent concepts | CLAUDE.md's rule "The concepts stay orthogonal", with "A reviewer flags any change that couples them" (F1) |
| An audit of coupling | `docs/repo-coupling-audit/report.md`: RC1–RC107, coupling to one repository's identity, and B1–B19 with the owner's rulings (D3237) (F2) |
| The example: a table rendered into the environment, read once | `FUGARO_JOB_ACCOUNTS`, live on `main` (F3) |
| A read-only agent definition | None in the repository: `.claude/` holds `rules/`, `skills/` and `settings.json`. The two reviewer agents are the owner's own, outside the tree |
| A report in `docs/` | The repo-coupling audit's `report.md` is the precedent (D3751) |

## 3. Findings

- **F1. Exists.** CLAUDE.md "The concepts stay orthogonal" already states class C as a rule for jobs,
  credentials, models, repositories and images. Consequence: the agent's brief cites that rule, and a
  class C finding names the two concepts in its terms.
- **F2. Exists.** `docs/repo-coupling-audit/report.md` inventories coupling to a repository (RC1–RC107).
  Class C is wider (any pair of concepts) and class S is new. Consequence: a finding the old report
  already holds cites its RC id instead of re-deriving it (D3753). RC77 is the spec's example, filed
  there as "Owned: M2", and it is still on `main`; an "owned elsewhere" row is not a resolution, so
  the new report says who owns each finding and whether that owner has a plan.
- **F3. Exists (the calibration case).** The spec's example is live on `main`:
  - `infra.CredentialsJobAccounts` (`internal/infra/tfvars.go`) builds the table from the local
    config's repositories with a workflow and refuses an empty one;
  - the installation module's `credentials_service` validation
    (`deploy/terraform/gcp/modules/installation/variables.tf`) requires "at least one job";
  - `credentials.tf` in the same module renders it into `FUGARO_JOB_ACCOUNTS`, and `mobile_service.tf`
    renders the same value into the mobile service;
  - `serveCredentials` (`internal/cli/credentials_serve.go`) reads it once at start, and
    `credentialsServiceJobAccounts` in the same file refuses an empty one ("names no job");
  - `credsvc.NewServer` (`internal/credsvc/server.go`) refuses a service with "no repository table";
  - `credsvc.NewAuthenticator` (`internal/credsvc/auth.go`) refuses a configuration with no job
    account of any class;
  - the deployer skips the service: `deployCredentialsService` (`internal/cli/init_stages.go`) prints
    "the credentials service is not deployed" when `infra.CredentialsInstallationFacts` refuses;
  - the ordering message: `bundleNextStep` (`internal/cli/creds.go`) reads
    `infra.CredentialsNamesRepositoryJob` and answers "merge fugaro.yaml, run `fugaro setup`, then set
    the key", the spec's ordering signal word for word;
  - `doctor` reads the same facts (`internal/cli/doctor_brokering.go`).

  Consequence: the first pass must report this coupling with every guard above, or the agent's brief
  is defective (D3753). This is the report's acceptance test.
- **F4. Wrong (minor).** The spec quotes the refusal as `no repository job to bind the service to`. The
  text is "the installation has no repository job to bind the credentials service to (…)".
  Consequence: the signals are patterns to search for, not literal strings.
- **F5. Gap.** The spec's Rules call a deliberate boundary "class B"; its classes are C and S, and its
  Output calls it a verdict. B1–B19 are also taken by the repo-coupling audit. Resolution R1.
- **F6. Gap.** The code justifies the empty-table refusals as fail closed (D143): the guard comment in
  `NewAuthenticator` and the environment notes in `internal/cli/credentials_serve.go`, and `SECURITY.md` ("The
  credentials service") cites D143 for refusing callers on an empty shared table. A seed of documented boundaries (D3754) would exempt the calibration
  case if a document's say-so were enough. Resolution R2.
- **F7. Exists, elsewhere.** The table already has owners: `docs/job-model/spec.md` ("What goes": the
  repository comes from the run identity), `docs/provider-routes-onboarding` open item O2, and
  `docs/credentials-identity-repo` (#4883, on `main` since 2026-12-05), whose plan signs the repository
  into the run identity and removes the table; it replaces the owner's other drafts. Consequence: the
  report names it as the calibration finding's owner and proposes no design (spec, Scope and limits).
- **O3.** Confirm D3755's amendment: PC and PS run from a top-level session, not a subagent.
  Its tasks may remove the table before the first pass runs (R6).
- **F8. Rule.** `.claude/rules/credentials-service.md` says `update` deploys the service for every
  installation; the code refuses one whose config names no repository with a workflow (F3). This is
  the documents-against-code split the spec warns about. Consequence: the format gives every finding a
  "rests on" line, code or documents, with the commit it was read at.
- **F9. Exists (a class S candidate).** #4581 ("the credentials service's shared table only grows
  between machines", D3472) is a refresh that unions and never removes, the spec's own S signal.
  Consequence: a candidate the S pass must classify against D3472; this document gives no verdict.
- **F10. Gap.** The spec names the launcher and the deployer, not code. Resolution A5.
- **F11. Gap.** In workspace mode `serveCredentials` reads six of the seven names and deliberately
  skips `FUGARO_JOB_ACCOUNTS` (the note "FUGARO_JOB_ACCOUNTS is deliberately not here" in
  `internal/cli/credentials_serve.go`): the decoupled counterpart of the calibration case. The
  workspace service is outside the first pass (D3752), so the report lists it under "areas not
  covered" and cites it as the existing seam.
- **F12. Gap.** "No builds that write": `go build` and `go test` write caches. Consequence: the agent
  has no Edit or Write tool, runs no `go`, `npm` or `terraform` command, and checks tests by reading
  them (method step 4), never by running them.
- **F13. Gap.** Nothing tests an agent definition. Consequence: the agent file's acceptance is a
  frontmatter check, and the agent's real test is the calibration case (F3) in the report.
- **F14. Gap.** "Ranked by cost to a user" has no measure. Resolution R3.
- **F15. Rule.** `.claude/**` and an agent's prompt are security paths in the owner's reviewer routing
  (the `security-reviewer` agent, outside the tree).
  Consequence: the agent file is reviewed at opus. Once merged, every non-review run on this
  repository loads it, so its description says to use it only when an audit is asked for.
- **F16. Exists (a class C candidate).** `mobile_service.tf` renders `FUGARO_JOB_ACCOUNTS` into the
  mobile service, and `mobileServiceConfig` (`internal/cli/credentials_mobile.go`) refuses to start
  without it (it requires every name in `credentialsServiceEnvNames`) but never uses the value.
  Consequence: the mobile service is coupled to the repository table for nothing; PC classifies it,
  and it is part of the calibration case.
- **F17. Rule.** The repository is public, and `SECURITY.md` says to report a vulnerability through
  GitHub's private vulnerability reporting, never in public. Resolution R4.
- **F18. Gap.** The owner's checkout holds untracked files, and a Terraform plan file can hold secret
  values. Resolution R5.

## 4. Resolutions

- **R1.** "Deliberate" is a verdict, not a third class. Finding ids are `CR1`… (coupling and
  rigidity); no `B` id.
- **R2.** A seeded document is a claim, not an exemption. The verdict "deliberate boundary" stands only
  where the reason the document gives still holds for the code at the read commit; otherwise the
  finding says which part of the reason lapsed. This is the spec's method step 3 applied to the seed.
- **R3.** The ranking: first who hits it (every new project, then every repository change, then
  operators only), then how often, then how the user learns of it (a refusal that names the cause
  ranks below one that does not). The plan's Formats state it.
- **R4.** A real defect that weakens a trust boundary goes to private vulnerability reporting
  (`SECURITY.md`), and so does an "unclear" verdict on a credentials or IAM fence whose detail would show
  how to cross it. The executor screens the agent's findings before any commit or push: such a finding
  stays in the session's scratch space, never in a branch, and the executor hands it to the owner, who
  files the private report. The report keeps one line for it, with its class and area only. Each
  pass's reviewer re-checks before merge.
- **R5.** The auditor has Read, Grep and Glob, and no Bash: even scoped `git` can write or run
  (`git log --output`, `git grep -O`). It marks each finding whose documents may lag the code, and the
  executor runs those `git log` checks itself. It works in a clean worktree at a stated commit and is
  told to read tracked files only; Read and Glob can still reach absolute paths outside it, so that
  rests on the brief. After the agent returns and before the executor writes,
  `git status --porcelain --ignored` is empty. This enforces D3750's read-only, so it needs no new
  decision.
- **R6.** Each pass names its base commit. If the repository table is gone at that commit, RP records
  `Calibration: not applicable (removed at <commit>)` and the executor asks the owner for another known
  case before RP merges.
- **R7.** The executor's screen before any commit (P0 included): no absolute path, no `..` path, no
  secret-shaped string and no content from an untracked file in what it writes. A leak found after a
  push is disclosed: the owner files it privately, and a force-push does not undo it.

## 5. Decisions

| # | Question | Recommendation | Answer |
| --- | --- | --- | --- |
| D3750 | What is the agent? | A read-only `.claude/agents/coupling-auditor.md` in the repository, reviewed in a pull request and reused for the second pass. Alternatives: the owner's own agent outside the tree, a plugin skill for every user, or a one-off audit | 2026-12-05: as recommended. A reviewed file in the tree that a second pass reuses |
| D3751 | Where does the report live? (spec open question 3) | `docs/coupling-rigidity-audit/report.md`, as the repo-coupling audit did. Cost: the tree may be public | 2026-12-05: as recommended. Later specs cite finding ids by path |
| D3752 | Which areas first? (spec open question 1) | The spec's own: the credentials service, the launcher, installation Terraform, the deployer and the stages between (A5) | 2026-12-05: as recommended. The workspace service waits for a second pass (F11) |
| D3753 | How are known couplings treated? | Report them, each marked with its owner, and use the repository table as the calibration case | 2026-12-05: as recommended. The calibration case is the report's acceptance (F3) |
| D3754 | Deliberate statics not written down? (spec open question 2) | Seed from documents only: `.claude/rules/credentials-service.md`, `SECURITY.md`, `docs/ground-rules`, D3237's kept list; anything else is "unclear" | 2026-12-05: as recommended. Seeds are claims to check (R2) |
| D3755 | How are approved tasks executed? | Locally, by subagents in worktrees, one pull request per task, no cloud runs | 2026-12-05: as recommended. The auditor makes no cloud call anyway. Amended after review round 2: PC and PS run from a top-level session, since a subagent cannot call the auditor (O3) |

## 6. Open tensions

None. D3755's amendment is an open item (O3), not a tension.

## 7. Open items

- **O1.** The repository table's fix is `docs/credentials-identity-repo`'s (F7), not this plan's. The
  report points at it.
- **O2.** The second pass (the rest of the repository, the workspace service included) runs only when
  the owner asks (spec, Scope and limits).
- **O3.** Confirm D3755's amendment: PC and PS run from a top-level session, not a subagent.

## 8. UNVERIFIED

- **U1.** Settled after review round 3: `docs/credentials-identity-repo` is the live plan (F7).
- **U2.** Settled by review round 2: scoped `git` is not read-only either, so the auditor has no Bash
  (R5).
- **U3.** Settled by review rounds 1 and 2: it requires the name and never uses the value (F16).
