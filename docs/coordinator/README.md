# The coordinator agent

*Amended by [docs/stateless-orchestrator](../stateless-orchestrator/README.md) (2026-11-04): its state store, auto-compact and Firestore text are superseded there; this folder's owner-verbatim spec is unchanged.*

**Status (2026-10-24): approved to build on the branch `coordinator`, target 0.11.0; partly implemented — P0, P1, P2, P3, P4 and P5 are on `coordinator`, and P6–P8 are not started.** P1 is `fugaro coordinator status` over the view in `ee/coordinator/`: the one-repository read, and the first part of this work that produces something a person can look at; P2 is that command's `--all` and the credential behind it — one read-only installation token per repository, minted by the coordinator and cached for the token's life, never the run's own two-write one. P3 is the state that view will be written into: the `coordinator/` subtree, an account of its own that writes it, and a read grant for the signed-in person. P4 is the report path: `fugaro coordinator report`, one intent record per declaration under `coordinator/repos/<slug>/intents/<id>` — the branch, the target release, the files and the services a caller is about to touch — and the same writer `launchRun` calls, so a launch declares itself without a second command. P5 is the aggregation job: a scheduled Cloud Run job in the installation root, on the history job's pattern, that re-reads each repository through P2's reader, recomputes P1's view and writes it into P3's nodes — recording what it could not reconcile as a `stale` marker rather than half a view. It is **off by default**: nothing of it exists until the owner opts in (the plan's P5, **For operators**). It is what makes P4's records readable rather than merely writable, and it is the identity that holds the Firebase project's database admin, so the fence around it is `ee/coordinator`'s own subtree check and not IAM. This directory holds the owner's spec for a **coordinator agent**, the
reconciliation of that spec against the code at `origin/main` `c6009b5f` (`release:
v0.8.6 (#637)`), the questions the reconciliation could not answer on its own, the
owner's answers to them, and the plan that turns those answers into ordered parts. What
follows from these documents is the Go above, the Terraform grant that gives the
coordinator's writer its one role (the account P5's aggregation job creates once the owner opts in with `fugaro update --firebase-project <id> --coordinator`, so the grant has a member; off by default), and the database rules change that admits the
signed-in reader — and no TypeScript and no live action: what is here lands on the
long-lived branch and not on `main`, and the owner deploys the grant and the rules. **Corrected
2026-11-07 (D434, D435; T10, T20):** that was the reading of 2026-10-21, and three things in it are
no longer true of the work — what has landed is on `main` and not on a long-lived branch, the parts
still ahead land behind `ee/register` rather than in the core, and P6 is a console part, so there is
TypeScript in it after all. The re-plan section below says what each becomes; the sentence is kept
here as the reading the folder was written to. **Owner: Dimi Paun. Date: 2026-10-19.** The plan's own date is **2026-10-21**,
written against `main` at `1e0953b7` (`docs(central-orchestrator): spec, reconciliation and plan
for central orchestrators (#775)`). The reconciliation was run against
`c6009b5f`, and every path and symbol in it was read at that commit; the citation check that
backs that claim, and the shape of citation it does not cover, are stated in
`internal/cli/docs_coordinator_test.go`'s own comment rather than left implied.
**The reconciliation's** citations into `docs/design/` and `docs/mobile/` name the document
and the phrase the citation turns on rather than a line number — those two trees gain
sections, rows and paragraphs while this work sits in review, and a line number into one of
them moves under the sentence it was written for without anything looking wrong.
`TestDocsCoordinatorFrequentCitationsAreAnchoredByContent` holds every one of those citations that names a file in this repository to the single line of that document which carries the phrase — and it reads the reconciliation and nothing else. The ones it does not hold name something other than a file here: the two designs that are only in open pull requests (PR #632's always-on orchestrator and PR #634's console styling) and the glob §0.3 quotes from the brief — each excused by name, with its reason, in `internal/cli/docs_coordinator_test.go`.
**This index's own citations into those two trees outside its numbers section name no phrase and are held by no anchor**: the Check 110 row below and the reading list at the end name a whole document each, and no sentence in one.

**All sixteen questions are answered, and none is approved.** The owner answered Q1–Q16 on
**2026-10-19**, each by taking **option (A)**, the recommended one; each answer is recorded
under its question in the reconciliation's §3, with what it means for the spec.
**An answer is not an approval**: an answer picks an option and approves no work. The five decisions the planning afterwards found — **D193–D197** ([reconciliation.md](reconciliation.md) §6) — are **answered 2026-10-21**: four took the recommendation and **D196 ruled the other way**, and the plan's owner gate is **passed for the parts that need only those decisions (P0–P6)**, on the long-lived branch **`coordinator`**, target **0.11.0**. **P7 and P8 do not start yet**: they wait on the front-door design review, and on nothing else — the two owner checks below stay open beside them.
The options that were not taken are left in place, unedited, so the answer can be
read against what it was choosing between. Two things the answers do not settle: **U2 stays
an owner check** (whether the GitHub App already has `pull_requests: read`, which Q3's answer
asks it for — P2's credential turns on it), and **U3 stays an owner check** (whether an
installation token may omit `repositories`, which D193's answer leaves the project-wide token
waiting on). **U6/U7 are still drafts** in open pull requests.

A coordinator is a **per-project service** that aggregates what every local orchestrator is
doing, owns project-level state, detects conflicts early and suggests sequencing — advisory,
never authoritative. The spec is the owner's own text; the reconciliation is what the
repository actually has against it.

**Added 2026-11-11: the roadmap record, parts P9a–P9g, written and not started.** At the owner's
request the plan gained the parts that make the coordinator's record carry plans, releases and
cross-plan edges — what the console dependency graph's GV3.1, GV3.2 and GV4.1 wait on: **P9a** the
record's shape and reader (plans, releases, assignments, edges), **P9b** its compare-and-set writers,
**P9c** `fugaro coordinator roadmap publish` (a plan pushed from any checkout, its repository kept as
provenance only), **P9d** the front door's `roadmap:write` scope and tools, dormant, **P9e** those
tools served, their queue and the non-public apply job that applies it as the coordinator's account,
**P9f** the CLI's front-door login and the `roadmap` commands, **P9g** `SECURITY.md` and the website
on the queue and the job. The owner answered **D2110–D2126** the same day — every write through the
front door's `roadmap:write` scope (D2110, not the recommendation), the push model with no repository
read (D2111, changed the same day), releases stored in the record (D2113, not the recommendation),
**the front door holding no database write: its requests are queued and applied by the apply job
(D2118, first answered with a database-wide role and then, after its blast radius was read under
D2124, back to the recommendation)**, the front door's wiring and the paired-phone delivery written by
the MCP plan as its **M12** and **M12b** (D2119, D2126), the rest as recommended. **D2127** was answered
the same day too: M12b binds the phone's approval by number matching, the recommendation. **D2110–D2129** is the block reserved for them; D2128–D2129 are
unused. With them the plan has 16 parts.

| File | What it is |
| --- | --- |
| [spec.md](spec.md) | **The owner's spec, verbatim** — *"Fugaro Coordinator Agent — Design Spec"*, sections 1–11, exactly as received. Committed alone, in its own commit, before anything else in this directory. |
| [reconciliation.md](reconciliation.md) | Corrections to the brief this work was written from (§0); the spec's concepts against what the repository has (§1); findings **#1–#30**, each classified **Wrong / Exists / Gap / Rule / Open**, each citing a path and a symbol and stating its consequence (§2); **Q1–Q16**, each with two or three options, the recommendation first, what it changes in the spec, and **the owner's answer of 2026-10-19** (§3); the **UNVERIFIED** table (§4); the glossary the spec's words need (§5); and the **five new decisions the planning found — D193–D197** (§6), each recommendation first, with the alternative, its cost and the part it blocks. |
| [implementation-plan.md](implementation-plan.md) | The plan: what it is written to and what changed since the reconciliation (§1); the order and the five dependencies that force it (§2); what is **deliberately not** in it (§3); **"What the owner must answer before any part starts"** (§4), a table naming every decision, what it blocks, the recommendation the plan is written to and **the owner's answer of 2026-10-21**; the parts **P0–P8** (§5), each mergeable on its own on the long-lived `coordinator` branch, each with its scope, the paths and symbols it touches, its **red step** and the mutation that proves it, its verification, what it depends on, its reviewer tier, whether it is security-sensitive, and its commit message; the critical path and the effort (§6); the **security-sensitive parts and what an independent review of each must cover** (§7); the test rules (§8); the owner-run live checks **proposed by name and not numbered** (§9); the numbers held (§10); and the **owner approval gate** (§11), **passed 2026-10-21 for P0–P6**. **P0–P6 may start; P7 and P8 wait on the front-door design review, and on nothing else** — the owner's U2/U3 checks stay open beside them. Target release **0.11.0**. |

## Typos fixed in `spec.md`

**None.** The spec is copied byte for byte from the text the owner supplied, and it needed
no correction. Nothing was reworded, reordered, re-headed or re-numbered, and no sentence
was added. If a later reader finds a difference between `spec.md` and the owner's copy, the
owner's copy is right and `spec.md` is the file to fix.

## The numbers this work holds

| Numbers | Whose | State |
| --- | --- | --- |
| **D1–D192** | the owner's allocation, block by block as the one table in this repository that lists every work's block reads it. **Every block is cited by content and not by line**: it is read from the one line of the document named after it that carries its label, written as that document writes it — the voice block's own label is **D39–D54, plus D54b** there. A line number here went stale the moment another work inserted a row above the table it pointed into, which is why these are content anchors now: **D1–D20** the console (`docs/mobile/README.md`), **D21–D38** console v2 (`docs/mobile/README.md`), **D39–D54b** voice, written there as **D39–D54, plus D54b** (`docs/mobile/README.md`), **D55–D78** managed projects (`docs/mobile/README.md`), **D90–D109** the website (`docs/mobile/README.md`), **D110–D129** mobile (`docs/mobile/README.md`), **D130–D159** the credentials service (`docs/mobile/README.md`), **D160–D179** the mobile functional spec (`docs/mobile/README.md`) and **D180–D192** the website redesign, proposed (`docs/website/redesign/README.md`) | **taken**, with two exceptions the allocation's own documents record: **D79–D89** is **deliberately unused** — *"an unused number is not a free number"* (`docs/website/redesign/implementation-plan.md`) — and **D180–D192** is **proposed, not yet confirmed by the owner**. The highest number written anywhere in `docs/` at `c6009b5f` is **D192**, and the row below is what this work wrote into the free block after it |
| **D193–D197** | **this work's**, taken from the **D193 onward** block the owner's register records as free, and written in [reconciliation.md](reconciliation.md) §6 | **answered 2026-10-21**, four by taking the recommendation and **D196 against it**. The owner's earlier answers took **no** decision number — its items were **Q1–Q16**, and an answer picks an option rather than allocating one. The planning found five decisions the answers do not settle, and they are numbered: **D193** the GitHub read reach — **one read-only installation token per repository**, cached per repository, the project-wide token waiting on U3; **D194** the writer identity — **the aggregation job's own account holds `roles/firebasedatabase.admin`** beside the history account's, and the rules change is the read grant only; **D195** the node layout — **a new top-level `coordinator/` subtree**, `coordinator/project/` and `coordinator/repos/<slug>/`, deterministic IDs, `GetETag` + `PutIfMatch`; **D196** which service is the front door's home — **the coordinator's own resident service, built by this work** (the recommendation was the central orchestrator plan's service, and the owner ruled the other way); **D197** the override log's retention — **the last 200 per project**, newest first, no expiry in v1. Each was written **recommendation first**, and the plan is written to the answers. **D198 onward was free at this reading and is not free any more**: two works took the numbers above it before this register moved again — `docs/mobile-auth/` took **D221–D236** on 2026-10-22, `docs/website/zoom-diagrams/` the numbers above them — so a later work reads the next block above the highest number this tree writes, which is what the row below records. |
| **D3380 onward** | **the rigor-modes work's** — the block is **D3380–D3411**, its own **D1–D32** in that order, taken as the next block above every decision number written on this tree and written in `docs/rigor-modes/reconciliation.md` §O7, its item O7 | **answered 2026-11-26**: the owner ruled O7 **one sequence**, so this work's thirty-two decisions sit in the one sequence rather than staying folder-local, which is what its own index asked. The block is read the way every block above is, and it is **not D221 onward, which that work's task T0.3 named**: D221 was the next block at that plan's 2026-10-20 base (`1d325928`), and `docs/mobile-auth/` took **D221–D236** on 2026-10-22, with `docs/website/zoom-diagrams/` taking **D237–D252** beside it — so every number after D220 is held by two other works, and the highest this tree writes is **D3379** (`docs/image-map-by-provider/`). The folder's own documents still label its decisions **D1–D32**; renumbering them is mechanical and is not this row's change |
| **Checks 1–109** | the live checklist (`docs/gcp-live-checklist.md`), block by block as its own register reads it, cited by content the same way — the register writes its own sections (`## Check 70a`), and the two blocks below are written **Checks 90–99** and **Checks 100–109** on the lines named beside them: **48–56** reserved by the project-centric plan (`docs/gcp-live-checklist.md`), **59a/59b** the desktop console's (`docs/gcp-live-checklist.md`), **60** the budget-token channel's (`docs/gcp-live-checklist.md`), **61** project-centric phase 6's (`docs/gcp-live-checklist.md`), **62–63** console v2, **64–66** voice and **67–68** managed projects, each reserved (`docs/gcp-live-checklist.md`), **69a–69c** the website's (`docs/gcp-live-checklist.md`), **70a–70c** the website redesign's, proposed (`docs/gcp-live-checklist.md`), **71–79** inside the website work's held range, with no check written in them (`docs/gcp-live-checklist.md`), **80–89** mobile's, carved out of that range (`docs/gcp-live-checklist.md`), **90–99** the credentials service, written **Checks 90–99** (`docs/credentials-service/README.md`) — of which the register writes **90**, **91**, **92**, **94**, **95**, **96** and **99** itself, so **93**, **97** and **98** are what it does not reach — and **100–109** the mobile functional spec, written **Checks 100–109** (`docs/mobile/README.md`), whose first five the register now writes (Task P6.11, below), and **170–179** the subscriptions work's, all ten written and **NOT RUN** (`docs/gcp-live-checklist.md`) | **taken or reserved**, each range's own state being the register's: **71–79** are **held but unused** — the website work holds *"69 and up"* (`docs/gcp-live-checklist.md`), and no document writes a check in them; **105–109** are **reserved and unused** (`docs/mobile/README.md`). The highest check *section written* is **1340** — **1340** is `docs/repos-add-bulk`' owner-run check that a bulk `repos add` of a Bitbucket workspace pattern never reads its archive project, written by that plan's task **T4** and **NOT RUN**, above this block — **1320** is `docs/hidden-prompt-echo`' owner-run check that the hidden prompts draw stars and a line count on real terminals and flush an unread paste tail, written by that plan's task **T3** and **NOT RUN**, above this block — **1270** is `docs/cache-shards`' owner-run check that a cache entry with shards is restored only when a verify runs one of its shards, written by that plan's task **T8** and **NOT RUN**, above this block — **1250** is `docs/cross-repo-context`'s owner-run check that a Bitbucket context repository is read at a pinned commit through the proxy and a push to it is refused, written by that plan's task **I-bb** and **NOT RUN**, above this block — **1212** is `docs/fixes-after-0-41-0`'s owner-run Checks 1210 to 1212 (a fenced service starts as the run user, a declined Bitbucket pull request leaves the ready list, a final verify reuses the agent's), written by that plan's task **T8** and **NOT RUN**, above this block — **1200** is `docs/update-after-0-41-0`'s owner-run check that the 0.41.x update reads every repository of a Bitbucket-served project (no `unread`, no `origin/main` warning on a `master` checkout, a listing past one page not refused), written by that plan's task **T6** as a summary row and a `## Check` section and **NOT RUN**, above this block — **1162** is `docs/fence-egress`'s owner-run check of the fence's egress (after the fence-egress work and `fugaro update`, with the Nexus host in the image's catalog `egress` and no `warm`, a run's `fugaro verify build` PASSES — it resolved from the Nexus through the runner's relay — a fenced `getent hosts metadata.google.internal` prints nothing, a fenced write of `metadata.google.internal:80` straight to `egress.sock` is refused and the runner logs it, and the runner's log carries no refusal for the Nexus host), written by that plan's task **K2** as a summary row and a `## Check` section and **NOT RUN**, above this block — **1160** is `docs/fence-egress`'s owner-run check of the fence's passwd (after 0.39.1 and `fugaro update`, with no `MAVEN_OPTS` override, a run's `fugaro verify build` gets past `Could not create local repository at /root/.m2/repository`), written by that plan's task **K1** as a summary row and a `## Check` section and **NOT RUN**, above this block — **1100** and **1101** are `docs/git-credentials-through-service`'s two owner-run checks of release 1 (git through the service on a Bitbucket repository that had `proxy: false`, and the starter pull request through the act route), written by that plan's task **G16b** as a `## Check` section each and **NOT RUN**, above this block — and **1040** is `docs/credsrv-on-exhausted`'s owner-run check of the extra-usage response (what Anthropic answers for a subscription account past its included usage with extra usage on: the HTTP status, every unified rate-limit header and the billed class), written by that work's task **T5** as a summary row and a `## Check` section and **NOT RUN**, above this block — and **1022** and **1023** are `docs/test-level-selection`'s two owner-run checks (stage 1's narrowing and misses over ten scoped runs, and whether narrowing by name flakes `internal/cli`'s update tests), written by that plan's task **I1** as a summary row and a `## Check` section each and **NOT RUN**, above this block — and **1010**, **1011** and **1012** are `docs/console-fixes-dec`'s three owner-run checks of the console fixes (the graph window's read and cold paint, the menu's Halt Fleet… end to end, and the Coordinator's daemon-less orchestrator), written by that plan's task **CK** as a summary row and a `## Check` section each and **NOT RUN**, above this block — and **1000** is `docs/mobile`'s owner-run check of the front agent, written by that plan's task **P5.4.9** as a summary row and a `## Check` section and **NOT RUN**, above this block — and **981** and **980** are `docs/job-model`'s two owner-run checks, written by that work's task **CK**, a summary row and a `## Check` section each: **981** is the fence one run identity draws (a run of one repository is answered its own bucket prefixes, its own git token and its own workflow secrets and no other repository's; no repository-controlled process reaches the job's token or the run's ticket; and a ticket naming a job the policy does not map is refused at issue), and **980** is the migration on a live installation (`fugaro update` from the release behind converges while a run is in flight, and the runs launched after it land on `fugaro-p-<profile>-<entry>`), and both are **NOT RUN**; **940**, `docs/image-map-by-provider`'s owner-run check of the repository-to-image map keyed by provider (a live installation's published node carries `repo_images` and no `image_map`, `fugaro image survey --json` prints version 2, and each provider's first repository runs the catalog image its own `provider/owner/name` key names), written by that work's task **K1** and **NOT RUN**; **930**, `docs/update-from-anywhere`'s owner-run check of where `fugaro update` reads each of its stages from after the release that carries **I1** (Check 891's own script run again on `fugaro`, each stage's mark read rather than the verdict alone), written by that work's task **K1** on 2026-11-26 and **NOT RUN**; **920** and **921**, `docs/secrets-brokering/image-secrets`'s two owner-run checks of the **workflow-secret class** and of the catalog build's identity (one script, `scripts/live-checks/check920.sh`, with `--catalog` for the second), written by that work's task **IS12** on 2026-11-24 and **NOT RUN**, above this block; **890** to **892**, `docs/repo-coupling-audit`'s three owner-run checks (the data layout of a real project, where `fugaro update` and a launch read repository context, and the IAM a member and an admin hold), written by that work's tasks **K1** to **K4** on 2026-11-23 and **NOT RUN**, above this block; **830**, `docs/batch-run-identity`'s own probe (what fact links a Batch VM to its job and which permission reads it, whether a second job can forge it through any launcher-written field, what the identity token in full format carries inside the task's container, where a job's variable reaches, and how soon a deleted job's name can be used again), written by that work's task **BR0** on 2026-11-20 and **NOT RUN**, above this block and owed to the owner before **BR3** starts; **840**, `docs/launcher-does-not-mint`'s owner-run check of what a Cloud Run execution can prove (the claims of the identity token an execution mints, whether `run.executions.get` returns an execution's override to a launcher, and whether one custom token exchanges twice: that work's reconciliation **U1**, **U2** and **U3**), written by that work's task **LM0** on 2026-11-21 and **NOT RUN**, above this block; **790** and **791**, `docs/always-a-budget`'s two owner-run checks (an installation at the previous release given its budget database, watched across a run already in flight, and the two refusals that release adds under `observe`: a model with no price, and a repository's committed file that says `off`), written by that work's task **AB14** on 2026-11-20 and **NOT RUN**, above this block; **780** and **781**, `docs/keys-through-service`'s two owner-run checks (one project owner's `fugaro update` across a run in flight, and a non-Claude provider model served through the credentials service end to end), written by that work's task **KS17** on 2026-11-20 and **NOT RUN**, above this block; **770** to **773**, `docs/workspace-service`'s four owner-run checks of the workspace's credentials service, written by that work's task **WS20** on 2026-11-21 (the load at 100 concurrent runs, a member's job account on a real deployment, the service cold and a run across a forced outage, and `fugaro update` with a run in flight), each a summary row and a `## Check` section and **NOT RUN**, above this block; **730** to **737**, `docs/mobile-identity-pairing`'s eight owner-run checks of the identity project, the provider consoles, the operator's own Claude Code session, two real phones, the store builds, the live sequence after `fugaro update`, the quotas and the root key project, written by that work's task **T0** on 2026-11-19 and **NOT RUN**, above this block; **660** to **663**, `docs/mobile`'s four owner-run checks of the always-on orchestrator, written by its task **P5.1h** on 2026-11-16 and **NOT RUN** (the service waking on its tick and holding nothing between wakes, a phone's message becoming a job execution with the laptop shut, the pairing key's cloud copy destroyed by `pair revoke`, and the `orch` account refused the grants its own identity table does not list), above this block; **620** to **627**, `docs/mobile-auth`'s eight owner-run checks of the pairing allowlist, written by that work's allocation of 2026-11-14 out of its plan's §9 and **NOT RUN**, above this block; **601**, `docs/c39-review-identity`'s own owner-run check of the review class (a review-only job that mounts no secret and whose account reads none, the verdict the credentials service signs for a review run, and the caller class its two routes refuse), written by that work's task **C3.9g2** and **NOT RUN**; and **600** — **600a** to **600d**, `docs/accounts-add`'s four owner-run checks of named Claude accounts (LC1 to LC4 of that work's spec §9: what `claude setup-token` prints and asks, twice — 600b is the register's own Check 35, closed — the command that gives the login the owner's own terminal and the hidden prompt behind it, and the deployment that follows, as one script), written by the task that implemented Check 600 out of that plan's handoff row and its **D870** and **NOT RUN**, above this block; **520** and **521**, `docs/vision-model`'s two owner-run checks (a coder priced without an image rate reading a screenshot on `agent.models.vision`, and the same repository with no slot refused at bootstrap before any stage), written by that work's task **V8** and **NOT RUN**; **510** (the name-prefix IAM condition, and the grants IAM may not be able to fence: U3 and F30 — its create half contradicted by the owner's run of 2026-11-11, whose outside-prefix create row is what DS2.2's create grant waits on) and **511** (a request every N seconds keeps one service instance up: U4), both `docs/secrets-brokering/dynamic-delivery`'s, written by that plan's task **DS0.2** and **NOT RUN**; **200** and **201**, `docs/ee-reorg`'s two owner-run checks of the first tagged release (200: a run whose `governance.stage_timeout.implement` is set tiny halting with `stage_budget` and a checkpoint report, the image's edition carrier saying `ee` where `fugaro version` cannot, and the digest running from a source build without the tag — `scripts/live-checks/check200.sh`, one script the owner runs; 201: the console's Spend and project views against the released 0.13.0 CLI showing data, with no notice of any kind on stderr, D523 — human, step by step in its section, no script), written by that plan's task **E3.4** and **NOT RUN**; **111** the setup wizard's billing picker, **112** and **113** the website's zoom levels and its phone page, **124a–124d** the Cloud Batch backend's own live check, **130** the licensing work's (the licence detectors: GitHub's MIT reading once the skeleton has put its licence statement beside an untouched licence file, and that statement file rendering), and **127** the rigor-modes work's (the eleven live steps of that plan's §9, read as **one** owner-run script, `scripts/live-checks/check127.sh`, with its own test: the modes off runs that **already exist** on a sandbox repository — a POC run against the same task at Critical, a Hotfix run over a sensitive path, `budget preview` against a finished run's own gateway figure, a merged Hotfix pull request's post-merge CI, two repositories of one project differing in their own `rigor.default`, a `--ref` run's revision, two matched areas, `fugaro watch` on a live run, and the two item pull requests, one flip with its regenerated index in one commit and two same-day items renamed — so it launches nothing; the number is the owner's ruling of **2026-11-17**, which moved the work out of **119** (the console-on-Windows work's) (`docs/rigor-modes/implementation-plan.md`), written by that plan's task **T8.1** and **NOT RUN**), **135**, **136**, **137**, **138** and **139** the task-governance work's (a per-repository job account's read of the runs bucket by impersonation, a report run's own pull request, and what an agent ID distinguishes in a gateway run's log — the block runs from **135** to **144**, and beside those three **137** and **138**, the stage budget stop and the fan-out stop, are written by task **T7.5** and **NOT RUN** while **140–144** stay reserved), and **145**, **146** and **149** the Bitbucket-credentials work's (the read consumer's facts, the coordinator sweep reading Bitbucket through the service, and the console showing the stored view on the owner's own machine), each written by its own work and **NOT RUN**, **160**, **161** and **162** the go-to-market work's (the four campaign pages' three key events in GA4 DebugView behind the site's analytics question and the campaign's separate marketing one, with the plain booking link and no frame drawn when only analytics is granted; a test booking carrying its `utm_source` into Calendly; and `fugaro estimate` repriced against a finished sandbox run's own recorded `model_usd`, the one of the three that waits for the estimate tasks to be released — written by that plan's task **G2.4** and its owner-run **G2.5** and registered by its **G6.1**, all three **OWNER-RUN** and **NOT RUN**), and **170** to **179** the subscriptions work's (the key service's own checks, the lapse state in the console and the app, and the coordinator's sweep job, all ten written by that plan's task **S3.6** and **NOT RUN**), **180** the Bitbucket workspace-token work's (one Bitbucket project or workspace access token serving many repositories, written by that work's task **T1.3**, which the register marks **NOT RUN** — the owner's Premium sandbox workspace, `dimi_bmb`, is known since 2026-11-23 and is the check's `--workspace` default, so what is left is the owner running it), and **181** the same work's (a Bitbucket shared project job end to end, and the allow-list refusal at publish, at deploy and at the proxy, written by that work's task **T2.6** and **NOT RUN**: the register's own section says what it cannot measure yet — the provider list that admits Bitbucket to a shared job is that work's I1 and the profile `fugaro update` would deploy a job from is its S5, so **no shared job serves a Bitbucket profile today**), and **190** the secrets-brokering work's (git fetch, a blobless clone and a >32 MiB push through a throwaway, IAM-only Cloud Run proxy, written by that work's task B0.4 and **RUN 2026-10-30: the >32 MiB push answered 413, so S1 serves h2c end to end**), and **290** the mixed-credentials work's (the mixed run's smoke test: an `api-key` run whose coder keeps its provider route through the budget gateway while its senior review runs inside the same loop on one stage-scoped Claude OAuth account, written by that work's task **B6** and **NOT RUN**), and **291** the image-`ENV` work's (what a catalog image's `ENV` does in a run: one catalog entry on the sandbox whose Dockerfile sets an ordinary marker and one reserved name, that job's `doctor --all` line read for the names a run drops, one run on the entry's image and one on the same workflow's repository-built image whose marker must not arrive, written by that work's task **IE4** and **NOT RUN**), and **340** the periodic-reviews work's (the prefix-limited listing grant that gates R12: which of the two candidate forms of the listing attribute a conditioned binding takes, the register's Check 340, written by the task that implemented it under §P8 of that plan and **NOT RUN**), and **360** the console-managed-screens work's (the managed screens show what the CLI says on a managed project: the Project tab's five later sections — the managed state, the retirements, the account keys, the credentials service and the policy panel — each drawn within its own read from the document that read answers with, with no control that writes anywhere, written by that work's task **CM12** and **NOT RUN**), **361** the workspaces work's (the project a workspace is named after carrying spec §3's provider pin — `google.com` and `password`, and neither `custom` nor `anonymous` — read by one owner-run script and **NOT RUN**: the installation path initializes that project with no provider, so the enablement is the owner's step and the script is how they see what it produced, written by that work's task **W3**), and **370** the security-classification work's (the security escalation: a run whose own diff touches a path the list in force calls security-sensitive turns review level 3 on and spends the adversarial step, the record naming the row that decided it, written by that work's task **SC6** and **NOT RUN**), above the block this row reads; inside it the highest is **99** — the credentials service's cascade end to end, written by that plan's Task C1.23 and **NOT RUN**, beside its **94** and **95** (the service deployed, and a run through it), also written by Task C1.23 and **NOT RUN**; **96**, GitHub tokens through the service, is written by that plan's Task C2.4 and **NOT RUN** too (and not runnable on this tree: its own section says why); **92**, the rules deploy and the live helper a run's own identity is put through, is written by that plan's Task C1.5 and **NOT RUN**; **91**, the Cloud Run streaming check, is written by Task C0.3 and **NOT RUN** too, and **90**, the header swap, is the one of them that has run: **2026-10-21, PASSED — TIER A VIABLE**. **93**, **97** and **98** are unused: no document writes a check in them, and the register carries no section there |
| **Check 110** | **claimed by the always-on orchestrator design** (`docs/design/always-on-orchestrator.md`, PR #632, its §7 and Q5) | **claimed, not merged.** This work takes **no check number**, and it must not take 110 while that claim is open: the repository's own rule is that whichever of two open claims merges *second* renumbers itself (`docs/gcp-live-checklist.md`) |

A reserved number is never reused and never renumbered, and that is the register's own rule and
not this work's — the numbering ruling of 2026-10-13, on the register's own line
(`docs/gcp-live-checklist.md`). Neither block above is derived by grep alone: the D-block is read
from the one table in this repository that lists every work's block, and the redesign's proposed
block and the unused gap beside it from that work's own documents; the check numbers from the
paragraphs that allocate them — `docs/gcp-live-checklist.md` for every range up to **70a–70c**,
for mobile's **80–89**, and now for **90**, **91**, **92**, **94**, **95**, **96** and **99** themselves,
whose rows and sections the register writes and whose block's own allocation paragraph it
carries — and `docs/mobile/README.md`, `docs/mobile/implementation-plan.md` and
`docs/credentials-service/README.md` for **90–99** and **100–109**: of **90–99**, the register
writes **90**, **91**, **92**, **94**, **95**, **96** and **99**, and **97** and **98** are not written while **93**
is reserved and unused. Every block
either row states names the document it is read from, and
both rows are held to the line that document carries it on by
`internal/cli/docs_coordinator_test.go` rather than trusted. One range is read differently by two
documents: **70–79**. `docs/mobile/README.md` records them as unused and not taken — the line
reading *"Checks 70–79 are unused and deliberately not taken"* — which is what that work did: it
took **80–89** instead. The register reads **70** as the website redesign's and **71–79** as
inside the website work's held range, and the row above follows the register, which is the
document that allocates. **100–104** are **approved 2026-10-18**
(`docs/mobile/implementation-plan.md`) and **written** (`docs/gcp-live-checklist.md`), and the
two documents around them still disagree in a smaller place: the plan approved all of Phase 6 —
those five checks with it — on 2026-10-18, `docs/mobile/README.md` still writes them *proposed*,
and Task P6.11 has written all five into the register since (`## Check 100`–`## Check 104`,
between check 99's section and 111's). The row above follows the register for their written state
and the plan for whose block they are, and its state cell leaves their numbers to that sentence
rather than repeating the range, because the pin over the row
(`internal/cli/docs_coordinator_test.go`) reads every range in a cell that calls anything in it
unused against the sections the register has written, and these five are no longer that.

## What this work collides with, in one paragraph

The spec is a good idea whose deployment section describes a surface Fugaro has never had.
**There is no Cloud Run service anywhere in this repository** — every workload is a Cloud
Run *job*, and the type is not even in `fugaro init`'s plan allowlist, so adding one is a
decision the code enforces rather than an accident. The spec's *"whoever can reach the
project's coordinator is in the project; no extra permission model in v1"* is the opposite
of the standing design, which refuses `allUsers`, `allAuthenticatedUsers` and `domain:`
members everywhere it can and puts the trust boundary at the repository and the task source.
Its *"reuses the project's existing key management and security service"* names a service
that does not exist — the credentials service is a document, not code — and its *"Firestore
transactions"* and *"Firestore's real-time listeners drive live updates in the console"* are
both unavailable: the Firestore client is a hand-written REST client with no transactions
and no listeners, and the console renderer's CSP is `connect-src 'none'`, so it never talks
to the network at all. Its *"daily token-spend cap that counts toward the project's existing
spend caps"* cannot be satisfied by configuration, because every existing cap is keyed to a
**run's** Firebase identity and a long-lived service has none. And its LLM half would decide
the mobile design's deferred phase-2 question (D115) implicitly — which is exactly what
that deferral was written to prevent. What the spec gets right is the part that needs no new
surface: the project-wide view, the PR records, the roadmap and the override log are all
greenfield, all deterministic, and all buildable from the two stores and the one GitHub
credential the repository already has.

## What still reads this register the old way

This table is the register, and three other works read it at **their own base commits** and
concluded, correctly for those commits, that **D193 onward was free**. Writing **D193–D197** into
that block on 2026-10-21 makes those readings stale, and their documents were **not** edited by
this change — they are dated readings of a register, and rewriting another work's base-commit
reading from here would be this folder quietly editing someone else's record. Recorded instead,
site by site, so a reader who finds one of them knows what changed:

- **`docs/central-orchestrator/README.md`** and its reconciliation: **D193 onward "is free"**, and
  the recommended alternative is *"move this work to D193–D218"*. That alternative overlapped
  this work's first five numbers, so **a move into the block had to start at D198**, and it can
  start nowhere now that later works hold the numbers above D220; its folder-local D1–D26
  recommendation is unaffected.
- **`docs/windows-cli/README.md`** and its reconciliation: the same free-block reading and the
  same *"move this work to D193 onward"* alternative (its O6). Same correction then: **D198
  onward**, which later works have since passed.
- **`docs/mobile/voice-session/README.md`** and its reconciliation: it reads the same label and
  **leaves D193–D200 alone deliberately**, taking **D201**. It does **not** collide with anything
  here, and nothing in it needs to change.
- **`docs/central-orchestrator/reconciliation.md`** also quotes **this index's previous status
  sentence** verbatim, twice (its C4 and its finding #51), as the state of this folder at
  `c6009b5f`. Both quotes were true of that commit; this folder's status line changed on
  2026-10-21, and the quotes are readings of it at an earlier date rather than claims about it
  now.

**The rule this records rather than repairs**: a document that reads another folder's register is
right about the commit it read it at, and a register that moves is what makes the reader stale.
This change moved the table once more — the rigor-modes work took **D3380 onward**, the row
above — and the D193–D197 cell's *"D198 onward is free"* left with it, so a document that
reads that sentence (`docs/mobile/telemetry-plan.md`) is a dated reading rather than a claim
about this table. When a later work moves above the block this note corrects, this note is the
thing to correct.

## How these documents are held

Thirteen tests pin everything above, and they are one command:
`go test ./internal/cli/ -run TestDocsCoordinator`. They are the reason a claim in this folder
can be trusted without re-reading the repository — the spec cannot stop being verbatim, a
citation cannot drift to a path that has moved, the numbers table cannot stop agreeing with the
documents it is read from, the plan cannot stop being an order rather than a list, and the five
decisions a reader has to weigh cannot be renumbered, nor their answers of 2026-10-21 drift —
the one answered against the recommendation least of all.
`TestDocsCoordinatorMutationRecordIsCounted` and `TestDocsCoordinatorSelfMapIsCounted` are the odd
ones out: they read `internal/cli/docs_coordinator_test.go` itself, holding that file's record of
its own planted mutations to the list under it, and its own count of the tests it declares to the
map it heads.

## Re-planned behind `ee/register` (2026-11-07)

The owner's rulings of 2026-10-27 put this work in the business-licensed folder — **D434/T10** moved
its **command and library** first (landed as the ee-reorg plan's E2.1b: `ee/coordinator/`, its
`ee/coordinator/cli/` package and its `ee/coordinator/testdata/` — and **not**
`ee/coordinator/mcpauth/`, which is the front door's own package, built by `docs/mcp-server/`), and
**D435/T20** re-targets what is still ahead: **P6–P8, the MCP front door included**, which is what
the plan's own re-plan note of 2026-11-07 records. In one place, what that means:

- The **Go half of each remaining part lands under `ee/coordinator/`**, reached only through
  `ee/register`; an untagged build's `fugaro coordinator` is the core's stub and says why (E1.1,
  D522), so the console's sidecar has to be the tagged binary.
- **The Terraform and the console do not move**: `deploy/terraform/` is embedded in the binary and
  applied by the MIT `fugaro update`, and the console half of P6 is `console/`, which is
  business-licensed already and still changes no credential, no network surface and no CSP.
- **The front door has moved on since P7 and P8 were written**, and its MCP half lives in
  `docs/mcp-server/` rather than here: that folder's front door serves this work's tools on one
  endpoint from `ee/coordinator/mcpauth/` (its tasks from M1 onward, and its M12 mounts the door on
  the service, dormant), and its **D920** answer of 2026-11-04 (a public endpoint whose gate is the
  bearer token) is the reading that replaced this plan's Cloud Run IAM invoker. **What the re-plan
  could not settle from the documents is recorded under the part rather than decided here** — the
  service's own Terraform layout and whose reading of the front door's authorization survives its
  build are the two P7 names.
- **#831 closes as superseded (T20), and that is OWNER-RUN.** The pull request is already closed —
  the census of 2026-11-07 (`docs/subscriptions/status-2026-11-07.md`) records it closed on
  2026-10-27 — but the comment T20 names, `gh pr close 831 --comment "Superseded: re-planned in ee/ (T20)"`,
  is a person's to post. It is recorded here as **unperformed**, not reported as done: no agent run
  comments on a pull request.

## Related

- [docs/design/v1.md](../design/v1.md) §1 — what a **Fugaro project** and an
  **installation** are (the spec's unit of deployment).
- [docs/project-centric/spec.md](../project-centric/spec.md) — the project as the unit
  of configuration, policy and credentials; the `project` Terraform module.
- `docs/design/always-on-orchestrator.md` — the close sibling: one resident service per
  installation, no model credential in it. **It is in open PR #632 and not on `main`**, so
  there is no link to it here. Reconciliation §2 #29 and **Q10**.
- [docs/central-orchestrator/](../central-orchestrator/README.md) — the sibling that landed as
  #775: the resident service per installation, to which every orchestrator reports, and whose
  **P9** records the coordinator's half as blocked on this folder's plan existing. **D196 was
  answered (B) on 2026-10-21**: the coordinator is **not** tied to that service, it gets **its
  own** (the plan's P7), and orchestrators reach it as clients — so P7 and P8 no longer wait on
  that plan's P4/P5. The two plans now share one thing: the allow-list admission of
  `google_cloud_run_v2_service`, and **whichever part lands first admits it and the other cites
  it** (§6 of the reconciliation, and §11 of the plan).
- [docs/credentials-service/](../credentials-service/README.md) — the "security service"
  the spec's §8 names. Plan only; D130–D154 answered 2026-10-17; nothing implemented.
- [docs/mobile/](../mobile/README.md) — the orchestrator, the phone, and D115 (phase 2
  deferred).
- [docs/desktop-console-v2/spec.md](../desktop-console-v2/spec.md) — the console's
  project-wide "Overview" (unbuilt) and D22, the one write (launch).
- [SECURITY.md](../../SECURITY.md) — the trust assumption the spec's §4 contradicts.
