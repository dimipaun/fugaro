# Periodic run reviews: the reports, the patterns, the practice and the learnings

**Status: design answered by the owner 2026-11-04, ruled on again 2026-11-05, and put in 0.22.0 on
2026-11-07; its decisions D1430–D1449 are answered 2026-11-07 and all tasks are approved 2026-11-07
(owner: "All tasks approved. Jobmax").** **Part of Part I has landed — R0–R4, R6 and R13 — and the
reports job has not.** D960–D971 are written, **D972–D979** are reserved and unused, and the plan is
written to the owner's answers
([reconciliation.md](reconciliation.md) §3) **and to the rulings of 2026-11-05 (§5, E1–E8)**, which
take no decision number and move the reports out of the repositories and into the project's runs
bucket. **On 2026-11-07 the owner put this work in 0.22.0 "Sloth"**, and the release plan for that
slot — this folder's work together with the failures report's own design
(`docs/failure-classes/design.md`) — is **Part II of
[implementation-plan.md](implementation-plan.md)**, reconciled in
[reconciliation.md](reconciliation.md) **§6** (findings F25–F34 and the decisions **D1430–D1449**,
each answered as recommended on 2026-11-07). **On 2026-11-17 the owner answered E6, the designated
repository or folder — Open item 1 — all four parts as recommended, and R9 is no longer blocked by
it**: the shape (one repository plus an optional folder), the key (the published project layer's own
`reports_commit`, which no `fugaro.yaml` may name), the answer on public repositories (allowed) and
the way the stored reports reach the run (the launcher reads them and hands the bytes in) are
[reconciliation.md](reconciliation.md) **§7**, decisions **D2750–D2754**, and three tasks come with
them — **R14** (the key and its version), **R15** (its `settings` surface) and **R16** (the
launcher's read and the task's `reports` member).

**Which tasks are in the tree, and which are not.** **R0** — the due computation moved into
`internal/digest`, where a report run and a CLI read cannot disagree — is `e0c44bbc` (#1856);
**R1** — `fugaro runs digest --due [--json]`, the offline reading of a checkout's report folder — is
`991d58e4` (#1868); **R2** — `doctor`'s `reviews-due` line, in the classes `doctor` prints — is
`5ae50f4a` (#1903); **R3** — the setup skill's cadence step, the due signal and the fifth rule's
name in the working skill — is `c852912c` (#1939); **R4** — `cost_per_run_rising`, the fifth rule —
is `e7193fde` (#1904); **R13** — `jobs.reports.paused` and `jobs.catalog_check.paused` in the
project layer — is `1ad2d314` (#1858); and **R6** — the two ends of a learning, in `CONTRIBUTING.md`
and §7 of the working skill's reference — lands with this change. **R5 is the owner's**, at their
terminal, and has not been run (Check 136, **NOT RUN**). **R7, R10, R11, R12, R8, R9, R14, R15 and
R16 are written and not built**, and two of them are held rather than unstarted: **R12's
Terraform waited on Check 340**, whose script is in the tree (`scripts/live-checks/check340.sh`,
`88c02cdd`, #1866) — the check ran four times and **PASSED on 2026-11-13**, the fourth run holding
every criterion with a clean Restore, so its `list-prefix` string (`runs/` and `reports/`) is what
R12's builder writes and neither the job's Terraform nor its Schedules is held by it any longer
(`docs/gcp-live-checklist.md`, its row **340** and its `## Check 340` section); **R9 waits on R11 and on R14** — the stored reader it commits and the
designation it reads, both of which the 2026-11-17 answer settled, so nothing about it is open any
more ([implementation-plan.md](implementation-plan.md), `## R9`); and **R10 is held in one half** —
its
write into `reports/` waits on **Open item 5**, the grant that would make a launcher a second writer
([implementation-plan.md](implementation-plan.md), `## R10`), while its
`--dir` path, its stored read and its wording wait on nothing. **So nothing of the reports job is in
force**: no job, no `reports/` prefix, no aggregate, no stored reader and no change to where a report
is written — what is in force is the shipped loop plus the due signal, the doctor line, the fifth
rule, the two paused settings, and the two sentences R6 documents.

**Asked by:** the owner, 2026-10-25: "daily, weekly, monthly and yearly run-review reports, each
committed to the tree; the official skills updated so every Fugaro user does the periodic reviews;
and a skill that encourages submitting valuable learnings centrally, to enter the official skills."
The owner agreed the shape the same day, approved a design pull request on 2026-10-31, **answered
the design on 2026-11-04** and **ruled again on 2026-11-05** (the reports are not committed per
repository; they are written into the project's runs bucket, and committing one anywhere is opt-in).
**The verbatim original of the request was not recovered by this run**:
[spec.md](spec.md) §1 holds the recorded request, copied as the spec, and every organisation and
person in it and in these documents is a placeholder (`owner/fugaro`, `owner/repo-a`, `person-1`) —
this design is written for a tree that may be public.

**Reconciled against** `origin/main` at `b41709ea`, and **refreshed on 2026-11-04** against the tree
that commit carries and the work streams the launcher names: the managed gate, the person-class
reads, the `settings`/`rigor`/`accounts` commands, the project image catalog, `fugaro upgrade` and
`internal/runner/stray.go`. What the refresh found, and what it changed, is
[reconciliation.md](reconciliation.md) §4. **A second refresh, the owner's rulings of 2026-11-05, is
[reconciliation.md](reconciliation.md) §5**: the reports move to the project's runs bucket, the
project-level reports job and the opt-in commit are the plan's new tasks, and `spec.md` is not
rewritten for it.

## What it is

**Most of the request already shipped, under `task-governance` D320–D328** (answered 2026-10-26; the
recipe and the digest step landed in 0.13.0 and every release since carries them — **0.20.3** is the
current one at this folder's 2026-11-07 reading — [reconciliation.md](reconciliation.md) §6, F32).
That work shipped the whole loop: `fugaro runs digest` writes one closed period's report of one
repository — day, week, month or year — with a generated index
(`internal/digest/layout.go:23`); the fixed pattern rules read the reports over time
(`internal/digest/patterns.go:91`); the `run-digest` recipe has a run write, commit and open the pull
request (`internal/recipe/catalog/run-digest.yaml`); `--submit-draft` prints a redacted learning draft
and sends nothing (`internal/cli/runs_digest_submit.go`); and the `working` skill carries the cadence,
the reading and the submission step (`plugin/skills/working/reference/periodic-reviews.md`), pinned
by `plugin/periodic_reviews_skill_test.go`. **Where it writes is what the 2026-11-05 rulings change:**
the shipped command writes into the repository's own `docs/fugaro-reviews/<YYYY>/<key>.md`, and the
plan moves the product's default to the project's runs bucket under `reports/`, with committing a
report anywhere an opt-in run aimed at the project's designated repository or folder
([reconciliation.md](reconciliation.md) §5, E1, E5, E8). **What is missing is the part that makes a
user who is not asking keep the cadence**, and a handful of smaller gaps. This design reconciles each
claim of the request against the tree and settles those.

| File | Role |
| --- | --- |
| [spec.md](spec.md) | The recorded request (§1), what the periodic review is (§2–§7), what this design adds (§8–§9). The commands are written to the owner's answers of 2026-11-04, **and this run does not rewrite it**: §3, §5 and §6 keep their 2026-11-04 text and are read through [reconciliation.md](reconciliation.md) §5 |
| [reconciliation.md](reconciliation.md) | Each spec claim against the code on `main`: what exists (F1–F13), what is missing or conflicts (F14–F24), the decisions **D960–D971** with the owner's answers (§3), what the 2026-11-04 refresh found (§4), **the owner's rulings of 2026-11-05 (§5, E1–E8)**, which amend D321, D322 and G2, and **the 2026-11-07 reconciliation (§6)**, which reads the folder against the failures report's design and holds F25–F34 and the decisions **D1430–D1449**, and **the 2026-11-17 reconciliation (§7)**, which answers E6 (Open item 1) and holds the decisions **D2750–D2754**: the designated repository, the `reports_commit` key, policy version 10, the answer on public repositories and the launcher handing the stored bytes in. **Where it disagrees with `spec.md`, it wins** |
| [implementation-plan.md](implementation-plan.md) | **Part I** — tasks R0–R16 (the reports job's module and grants, its paused setting, the plan and the command, the aggregate, the opt-in commit and the `runs digest` default among them, and the 2026-11-17 designation's own R14–R16) with the shared-files table, the levels, **Open items** and the release slot. **Part II** — the 0.22.0 release plan over Part I's reports job and `docs/failure-classes/design.md`'s FC1–FC8: the two works' one leveling, the shared-files table over the union, every task with its commit and reviewer tier, the critical path, the release slot with its `### For operators` text, and the owner-run checks **340–343**. **Plan only when this was written; not now** — every task in both parts is approved (2026-11-07, and the 2026-11-17 designation's three with them), and what has landed since is Part I's R0–R4, R6 and R13, named with their commits in the status line above, and Part II's FC3 |

## The owner's answers, 2026-11-04

Three decisions were answered in words, **each as recommended, so nothing here is "not the
recommendation"**; the other nine were not singled out and the recommendation stands for each
([reconciliation.md](reconciliation.md) §3).

- **D965 — the user installs the cadence; Fugaro writes no workflow and no crontab.** *Why:* a
  schedule Fugaro wrote would commit into a repository it does not own, under the user's identity,
  for a choice that is cheap for the user to make and expensive for Fugaro to get wrong.
- **D968 — yes, one longer window: `cost_per_run_rising`, over five months.** *Why:* the four rules
  read at most four weeks and one month against the month before, so a slow rise across a quarter and
  a half is invisible to every one of them.
- **D969 — the committed report keeps run IDs, stages, recipes and figures and carries no person,
  address, task text or log line; the outgoing draft renumbers the runs and drops the repository
  name.** *Why:* the report's reader is the repository's own agent and reviewer, who acts on a
  flagged row by running `fugaro diagnose RUN`, while the draft's reader is a public issue that needs
  the figures and none of the identifiers.

## The owner's rulings, 2026-11-05

The owner ruled again the next day, and **the rulings amend D321, D322 and G2 of the 2026-11-04
reconciliation** ([reconciliation.md](reconciliation.md) §5, E1–E8). They take **no decision number**
— an answer that amends one takes none — so D960–D971 stay written and D972–D979 stay reserved.

- **E1 — the reports are not committed per repository.** Every report, each repository's and a
  project-level aggregate, is generated into the project's runs bucket under a `reports/` prefix; a
  report may be committed afterwards, but only to the project's **designated repository or folder**,
  never into a code repository's own docs tree by default. **Not the recommendation**: the earlier
  answer was the repository's own tree. *Why:* the writer is one project-level job with no git
  credential, and a commit decides a branch, an identity and a message in a repository it does not
  own.
- **E2 — D322 is restated and G2's absolute rule is relaxed.** D322's own answer already read "by
  default … committed only with an explicit flag into a repository the person names", so what the
  ruling amends is **G2's hard line** ("one repository per report; the digest reads only the
  repository it is pointed at"): the aggregate names every repository and may be committed into a
  repository the user chose, and public or private is theirs to weigh. **Not the recommendation**,
  as D322's record reads. *Why:* the aggregate is the one document that answers what the project
  spent.
- **E3 — retention.** The `reports/` prefix gets its own bucket lifecycle, **18 months** — the
  bucket's **fifth** rule; run records keep their 90 days (F24) untouched. *Why:* a yearly report
  rolls twelve stored monthly reports up, and they must outlive the records by more than a year.
- **E4 — one project-level writer, no per-orchestrator scheduler.** A single scheduled Cloud Run job
  in the project's GCP, on the 0.18.0 catalog check job's pattern: its own narrowly granted account,
  **created paused behind a setting**, planned by `fugaro update`, with `objectViewer` on `runs/`
  **through the prefix-limited listing grant** and `objectUser` on `reports/` — each grant carrying
  the two clause halves **joined by `||`, never by `&&`**, since one half alone grants no listing and
  the other alone reads no object — and **no git credential, no model credential and no secret**, and
  **no launcher write on `reports/`**: the job is its one writer and a person only reads it. D965 is
  not reopened — what it refused is a schedule written into a repository Fugaro does not own. The
  listing mechanism (`objectListPrefix`) was unverified in this repo, so **an owner-run check proves it
  before the job's Terraform lands** — in fact it proves the four prefixes the job lists
  (`runs/<slug>/`, `reports/<slug>/`, `reports/<slug>/<YYYY>/` and `reports/<YYYY>/`) and the
  refusals that go with them (the root listing and `tokens/` and `cache/`) — and it is also what
  settled the attribute's own value form: its third run (2026-11-13) listed under the relative form
  and was refused every listing under the full-path one, so the value is the request's own prefix. If
  a listing the job makes fails, the plan stops and asks.
- **E5 — committing is opt-in and separate.** One normal Fugaro run, on the push path and identity
  runs already have, pulls the stored reports into the designated repository or folder and opens a
  pull request; the read of `reports/` is the **starting person's launcher account**, since no job
  account holds that prefix. Nothing else needs a git credential.
- **E6 — the designated project repo or folder is a separate design item**, listed under Open items;
  the committing task depends on it and no config key is invented for it here. **So the ruling read
  when it was made; answered by the owner on 2026-11-17, all four as recommended**
  ([reconciliation.md](reconciliation.md) §7,
  D2750–D2754): one repository plus an optional folder, set by the owner in the published project
  layer alone (`reports_commit`), public allowed, and the launcher handing the stored bytes to the
  run. R9 is unblocked and R14, R15 and R16 are the tasks it adds.
- **E7 — the pattern rules read the stored reports** in the bucket, and the committed ones if they
  are there, so the patterns work whether or not anything is committed. A project-level aggregate has
  no rules in the first slice.
- **E8 — `fugaro runs digest` generates to the bucket by default**; `--dir` still writes locally for
  a person who wants the files. **How the command writes there at all is left open**: E4's answer
  makes the job the only writer of `reports/` and every launcher a reader, so the command has no
  grant to write `reports/` with the caller's own credentials (Open items).

## The 2026-11-07 plan: this work in 0.22.0 "Sloth"

**The owner put the periodic reviews/reports in 0.22.0 on 2026-11-07** and asked for the release plan
as a docs-only change. `docs/release-streams.yaml` has the CLI stream's `current` at `0.20.3` and its
`next` at `Rhino`, so 0.21.0 is Rhino's and 0.22.0 is Sloth's.

**The plan is a release plan over two works that are already cut, and it re-cuts neither.**
[implementation-plan.md](implementation-plan.md) **Part II** is that plan:

- **The reports job** is this folder's own cut — Part I's **R12, R13, R7, R11, R8, R10, R9**, with
  R9's designation design's own **R14, R15, R16** (2026-11-17) and R0–R4, R6 as its prerequisites.
- **The failures report** is `docs/failure-classes/design.md`'s own cut — its **FC1–FC8**, with its
  D1–D9, its O1–O6 and its own levels and shared-files table. **That document is not edited.**
- **What Part II adds is what neither can state alone:** the union's leveling (Part II §P3), the
  twenty-six files the two meet in (§P4) — twenty-seven with the table's one conditional row — every
  task's commit and reviewer tier (§P5), the critical path
  (§P6), the release slot and its `### For operators` text (§P7), and the owner-run checks (§P8).
  **Three file lists are wrong and Part II corrects them** (F27): `website/content/cli-reference.md`
  is generated, four tasks of the release change it — R1 (its `--due` flag), R11 (`fugaro runs
  reports`), FC6 (`runs ls --group-by`) and R10 (the command's rewritten text) — and R1's, R11's and
  R10's own lists do not name it.

**The reconciliation behind it is [reconciliation.md](reconciliation.md) §6**: findings **F25–F34** and
the decisions **D1430–D1449**, read against `main` at `56c91f66` on 2026-11-07 and **answered the
same day, each as recommended** — each is a row with the recommendation, the alternative with its
cost, and the owner's dated answer, put to him through `AskUserQuestion` with every option the
recommended one. **Every task
in the plan is approved** (2026-11-07, owner: "All tasks approved. Jobmax"). **[spec.md](spec.md) is
not rewritten**: it keeps its
2026-11-04 text and is read through §5 and §6 of the reconciliation, exactly as the 2026-11-05 rulings
left it.

## Numbers this work holds

| Block | Use |
| --- | --- |
| **D960–D979** | this work's block, **kept at the launcher's 2026-11-04 reading**: D960–D971 written here and **every one answered**; **D972–D979** reserved and unused. **The owner's rulings of 2026-11-05 take no number of their own** — they amend D321, D322 and G2 rather than allocating one, the shape `docs/cloud-senior-review/README.md:67` records for the same situation — so the block is unchanged. **It collides with nothing on `main`**: grepping `main`'s `docs/` for D960–D979 returns only other designs **naming** this block — `docs/managed-agent-converge/reconciliation.md:253` (and its README's inventory at `:40`), `docs/run-limit-carry-over/README.md:54`, `docs/c39-review-identity/README.md:81` and `docs/run-without-checkout/README.md:101` — and never a decision written in it. Main's own highest block is `docs/config-management`'s **D1160–D1189** (D1160–D1183 written, D1184–D1189 reserved), and the launcher's 2026-11-04 reading takes, above it, **#1676** D1190–D1219, **the stateless-orchestrator work** D1220–D1259, **#1678**'s design D1260–D1289 and **#1492**'s new block D1290–D1309. Those branches are not in this checkout, so the reading is the launcher's and a merger re-reads it. **D1310** is the first number free above all of them; this work keeps its own block rather than renumbering into it, which is what the two census tables that name it already expect |
| **Checks** | **none taken, and two are named.** The **2026-11-05 rulings add the first behaviour here that cannot be tested hermetically** — the reports job, its grants and its paused schedule (E4) — so R12 and R7 name **two** owner-run live checks, the listing grant (`storage.googleapis.com/objectListPrefix`, which the bucket-IAM design records as unverified — V7 — and which R12's Terraform depends on: the check lists the four prefixes the job lists (`runs/<slug>/`, `reports/<slug>/`, `reports/<slug>/<YYYY>/` and `reports/<YYYY>/`), reads one `runs/` object, is refused the root listing and a `tokens/` read and a `tokens/` or `cache/` listing, and has since settled the attribute's own value form — the request's own **relative** prefix, under which every one of those listings holds while the full-path form is refused everywhere, and which the owner's run of **2026-11-13 PASSED** with a clean Restore, so the check now answers R12 rather than holding it) and the job's own firing, and **numbers neither from a block**: this folder reserved none, and the register's own rule is that a work which reserved none takes the number free at the merge of the task that writes it (`docs/gcp-live-checklist.md:586`, the register's own statement of it; `docs/run-limit-carry-over/README.md:55` and `docs/project-image-catalog/README.md:132` are the same shape). The one live check in this area that already exists and is registered stays what it is: **Check 136**, the report run's own pull request (`docs/gcp-live-checklist.md:785`), **NOT RUN** and the owner's (`docs/gcp-live-checklist.md:10643`). **The register was not touched by this design at this row's reading** — the row below records what the 2026-11-07 round takes, and what it has since written |
| **D1430–D1449** | the **2026-11-07** round's block, read on 2026-11-07 over `main` at `56c91f66` and the open pull request heads this checkout carries. A `git grep` for `D143x` and `D144x` finds **no writer of D1430–D1449**, with positive controls: **D1409** is written (`docs/catalog-build-context/`, the highest on `main` at this reading) and **D1410–D1429** are written by `docs/api-key-review`, read as an open head at `c3562215` (the commit that also records the census below) and **merged to `main` since as `0dd2b5f2` (#1819)**. **The other work in flight beside this one has merged too, and it does not move the reading:** `docs/console-managed-screens` (`7d617d27`, #1830) holds **D1470–D1489** and reserves D1490–D1499, so the highest number written on `main` now is D1489, and its §8 sentence naming **D1430** as the number it took its own block above is the one `D143x` occurrence on `main` — a name, not a decision. All twenty are written in [reconciliation.md](reconciliation.md) §6.4 and **every one of them is answered, as recommended, on 2026-11-07**; none is reserved unused. **This block is not D960–D979, and the reason is not renumbering:** the 2026-11-05 rulings *amended* decisions and so took none, while the 2026-11-07 round raises **new** questions about the release — and it does not move into D972–D979 either, because four documents on `main` name that block as this folder's and the census reads it as reserved |
| **D2750–D2769** | the **2026-11-17** round's block, read over `main` at `a03cdbc3`. A `git grep -E 'D27(5\|6\|7\|8\|9)[0-9]'` finds **nothing writing D2750 or any number above it**, and the positive control is the block below it: the highest number written on `main` is **D2747**, and its own row says the block it sits in is taken — "Number blocks taken: decisions **D2700–D2749** (D2700–D2747 used, D2748–D2749 reserved)" (`docs/orchestrator-graph-estimates/README.md:14`), so the numbers above a *taken* block are the ones a later work takes rather than the ones it reserves inside it. **D2750–D2754 are written in [reconciliation.md](reconciliation.md) §7.1** — the designation design's five answers, all the owner's of 2026-11-17 and each as recommended — and **D2755–D2769 are reserved and unused**. This round raises new questions rather than amending decisions, and it does not move into D972–D979 for §6.3's reason: that block is written and reserved as this work's, and four documents on `main` name it |
| **Checks 340–349** | **this row supersedes the Checks row above for the 2026-11-07 round, and the row above still stands for the 2026-11-04/05 one: 340, 341, 342 and 343 are taken**, written in [implementation-plan.md](implementation-plan.md) Part II §P8 — **343 is R9's, claimed by the designation design of 2026-11-17 ([reconciliation.md](reconciliation.md) §7.3), and its check is one `fugaro run --recipe commit-reports --commit-reports "commit the stored reports"` per launch, run as ONE command by `scripts/live-checks/check343.sh` with its own test beside it** — and **344–349 are reserved and unused**. The register's highest **written** `## Check` section is **1880** — **1880** is `docs/orchestrator-reliability`'s owner-run check of what GitHub tells the App's own token about a ruleset, written for task **LD14**, **NOT RUN**; **1870** is the [sign-in spec](../superpowers/specs/2026-12-31-login-without-gcloud-design.md)'s owner-run check that a person with no gcloud signs in, runs and is refused once removed, **NOT RUN**; **1860** is the [plain env spec](../superpowers/specs/2026-12-30-plain-env-design.md)'s owner-run check that a plain `env:` value reaches a run's build command (#7549), **NOT RUN**; **1840** is `docs/craft-skills`'s owner-run check that a senior review loads the skill its craft lists, written for task **O1**, **NOT RUN**; **1831** and **1830** are `docs/early-publish`'s owner-run checks of an early publish and of what depends on it, **NOT RUN**; **1820** is `docs/rename-profile`'s owner-run check that `fugaro update` renames the profiles and a run in flight outlives it, written for task **K1**, **NOT RUN**; **1810** is `docs/environment-faults`'s owner-run check that a job can see a memory kill, written for task **T2**, **NOT RUN**; **1800** is `docs/known-failing-tests`'s owner-run check that a run leaves the tests already failing in CI alone and its pull request names them, written for task **T8**, **NOT RUN**; **1770** is `docs/issue-6687`'s owner-run check that a paused run that reads another repository resumes and still reads it, written for task **T6**, **NOT RUN**; **1760** is `docs/craft-model-lists`'s owner-run check that a run picks the cheaper model of a coder's list, written for task **T9**, **NOT RUN**; **1750** is `docs/engines-default`'s owner-run check that `fugaro engines use --none` clears the default and `fugaro update` removes an engine from the published policy, written for task **CK1**, **NOT RUN**; **1740** is `docs/pool-management`'s owner-run check of moving, emptying, refilling and renaming pools, **NOT RUN**; **1730** is `docs/engines-one-home`'s owner-run check that `fugaro update` moves the repos file's engines, written for task **CK1**, **NOT RUN**; **1710** is `docs/issue-6668`'s owner-run check that a teammate stores and lists their own token, written for task **T2**, **NOT RUN**; **1700**, **1701** and **1702** are `docs/test-selector`'s owner-run checks, written for tasks **I1** and **T18**, **NOT RUN**; **1620**–**1625** are `docs/orchestrator-reliability`'s owner-run checks, written for task **CK1**, **NOT RUN**, at the end of the register; before them, **1600** is `docs/issues-5984-6464-6432`' owner-run check of the runner's git fence, written for task **G8**, **NOT RUN**, at the end of the register — **1591** and **1590** are `docs/issues-6115-6138-6154-5928`' owner-run checks of `fugaro project destroy`, on a project Fugaro was installed into and on one it created, written for task **I-teardown**, **NOT RUN**, at the end of the register — **1552** is `docs/more-fixes-after-0-45-1`' owner-run check that a run's branch may carry a subject slug, written for task **B7**, **NOT RUN**, above this block — **1551** is `docs/more-fixes-after-0-45-1`' owner-run check that `image build` reads a context in parallel and prints its progress, written for task **K2**, **NOT RUN**, above this block — **1550** is `docs/more-fixes-after-0-45-1`' owner-run check that setup removes the default accounts' primitive roles on a project it creates, written for task **S1**, **NOT RUN**, above this block — **1541** is `docs/fixes-after-0-45-1`' owner-run check that a `--context` ref resolves on a private Bitbucket repository, written for task **D1**, **NOT RUN**, above this block — **1530** is `docs/own-pool-grant`' owner-run check that `--pool` names your own personal pool, written for task **G1**, **NOT RUN**, above this block — **1500** is `docs/person-identity-header`' owner-run check that the person calls reach the credentials service, written for task **D1**, **NOT RUN**, above this block — **1490** is `docs/catalog-build-converge-cycle`' owner-run check that a catalog image built from a project's own repository comes up in three commands, written for task **D1**, **NOT RUN**, above this block — **1452** is `docs/job-launch-grant`' owner-run check that the resident orchestrator starts a queued attempt with no hand grant, the plan's own check, **NOT RUN**, above this block — **1451** is `docs/job-launch-grant`' owner-run check that a launcher who is not an owner starts a run through the credentials service, the plan's own check, **PARTLY RUN** (steps 1–2 passed on 2026-12-22, step 3 and a non-owner launcher owed), above this block — **1450** is `docs/merge-judge-slot`' owner-run check that the merge judge runs the model its craft names, written for tasks **J1** to **J3**, **NOT RUN**, above this block — **1440** is `docs/write-output`' owner-run check that a one-key model write prints three lines, the plan's own check, **NOT RUN**, above this block — **1432** is `docs/cloud-skills-plugins`' owner-run check that the run token reads published skills and nothing else of `fugaro/`, task **S5**'s, **NOT RUN**, above this block — **1411** is `docs/update-output`' owner-run check that runs in flight are read fast and the project config generation is recorded, the plan's own check, **NOT RUN**, above this block — **1410** is `docs/update-output`' owner-run check of the update screen's length, the plan's own check, **NOT RUN**, above this block — **1401** is `docs/doctor-output`' owner-run check of the doctor screen's time and shape, the plan's own check, **NOT RUN**, above this block — **1400** is `docs/doctor-output`' owner-run check that doctor no longer flags what `fugaro update` fixes, task **UB**'s, **NOT RUN**, above this block — **1380** is `docs/one-project-file`'s owner-run check that the project file is the bucket's document byte for byte and at most 10 backups remain, written by that plan's task **O5** and **NOT RUN**, above this block — **1340** is `docs/repos-add-bulk`' owner-run check that a bulk `repos add` of a Bitbucket workspace pattern never reads its archive project, written by that plan's task **T4** and **NOT RUN**, above this block — **1320** is `docs/hidden-prompt-echo`' owner-run check that the hidden prompts draw stars and a line count on real terminals and flush an unread paste tail, written by that plan's task **T3** and **NOT RUN**, above this block — **1270** is `docs/cache-shards`' owner-run check that a cache entry with shards is restored only when a verify runs one of its shards, written by that plan's task **T8** and **NOT RUN**, above this block — **1250** is `docs/cross-repo-context`'s owner-run check that a Bitbucket context repository is read at a pinned commit through the proxy and a push to it is refused, written by that plan's task **I-bb** and **NOT RUN**, above this block — **1212** is `docs/fixes-after-0-41-0`'s owner-run Checks 1210 to 1212 (a fenced service starts as the run user, a declined Bitbucket pull request leaves the ready list, a final verify reuses the agent's), written by that plan's task **T8** and **NOT RUN**, above this block — **1200** is `docs/update-after-0-41-0`'s owner-run check that the 0.41.x update reads every repository of a Bitbucket-served project (no `unread`, no `origin/main` warning on a `master` checkout, a listing past one page not refused), written by that plan's task **T6** as a summary row and a `## Check` section and **NOT RUN**, above this block — **1162** is `docs/fence-egress`'s owner-run check of the fence's egress (after the fence-egress work and `fugaro update`, with the Nexus host in the image's catalog `egress` and no `warm`, a run's `fugaro verify build` PASSES — it resolved from the Nexus through the runner's relay — a fenced `getent hosts metadata.google.internal` prints nothing, a fenced write of `metadata.google.internal:80` straight to `egress.sock` is refused and the runner logs it, and the runner's log carries no refusal for the Nexus host), written by that plan's task **K2** as a summary row and a `## Check` section and **NOT RUN**, above this block — **1160** is `docs/fence-egress`'s owner-run check of the fence's passwd (after 0.39.1 and `fugaro update`, with no `MAVEN_OPTS` override, a run's `fugaro verify build` gets past `Could not create local repository at /root/.m2/repository`), written by that plan's task **K1** as a summary row and a `## Check` section and **NOT RUN**, above this block — **1100** and **1101** are `docs/git-credentials-through-service`'s two owner-run checks of release 1 (git through the service on a Bitbucket repository that had `proxy: false`, and the starter pull request through the act route), written by that plan's task **G16b** as a `## Check` section each and **NOT RUN**, above this block — and **1040** is `docs/credsrv-on-exhausted`'s owner-run check of the extra-usage response (what Anthropic answers for a subscription account past its included usage with extra usage on: the HTTP status, every unified rate-limit header and the billed class), written by that work's task **T5** as a summary row and a `## Check` section and **NOT RUN**, above this block — and **1022** and **1023** are `docs/test-level-selection`'s two owner-run checks (stage 1's narrowing and misses over ten scoped runs, and whether narrowing by name flakes `internal/cli`'s update tests), written by that plan's task **I1** as a summary row and a `## Check` section each and **NOT RUN**, above this block — and **1010**, **1011** and **1012** are `docs/console-fixes-dec`'s three owner-run checks of the console fixes (the graph window's read and cold paint, the menu's Halt Fleet… end to end, and the Coordinator's daemon-less orchestrator), written by that plan's task **CK** as a summary row and a `## Check` section each and **NOT RUN**, above this block — and **1000** is `docs/mobile`'s owner-run check of the front agent, written by that plan's task **P5.4.9** as a summary row and a `## Check` section and **NOT RUN**, above this block — and **981** and **980** are `docs/job-model`'s two owner-run checks, written by that work's task **CK**, a summary row and a `## Check` section each: **981** is the fence one run identity draws (a run of one repository is answered its own bucket prefixes, its own git token and its own workflow secrets and no other repository's; no repository-controlled process reaches the job's token or the run's ticket; and a ticket naming a job the policy does not map is refused at issue), and **980** is the migration on a live installation (`fugaro update` from the release behind converges while a run is in flight, and the runs launched after it land on `fugaro-p-<profile>-<entry>`), and both are **NOT RUN**, above this block; **940** is `docs/image-map-by-provider`'s owner-run check of the repository-to-image map keyed by provider (a live installation's published node carries `repo_images` and no `image_map`, `fugaro image survey --json` prints version 2, and each provider's first repository runs the catalog image its own `provider/owner/name` key names), written by that work's task **K1**, a summary row and a `## Check` section and **NOT RUN**, above this block; **930** is `docs/update-from-anywhere`'s owner-run check of where `fugaro update` reads each of its stages from after the release that carries **I1** (Check 891's own script run again on `fugaro`, each stage's mark read rather than the verdict alone), written by that work's task **K1** on 2026-11-26, a summary row and a `## Check` section and **NOT RUN**, above this block; **920** and **921** are `docs/secrets-brokering/image-secrets`'s two owner-run checks of the **workflow-secret class** and of the catalog build's identity (one script, `scripts/live-checks/check920.sh`, with `--catalog` for the second), written by that work's task **IS12** on 2026-11-24, each a summary row and a `## Check` section and **NOT RUN**, above this block; **890** to **892** are `docs/repo-coupling-audit`'s three owner-run checks (the data layout of a real project, where `fugaro update` and a launch read repository context, and the IAM a member and an admin hold), each only a read, written by that work's tasks **K1** to **K4** on 2026-11-23, each a summary row and a `## Check` section and **NOT RUN**, above this block; **830** is `docs/batch-run-identity`'s own probe, written by that work's task **BR0** on 2026-11-20 and **NOT RUN**, and owed to the owner before **BR3** starts: what fact links a Batch VM to its job and which permission reads it, whether a second job can forge it through any launcher-written field, what the identity token in full format carries inside the task's container, where a job's variable reaches, and how soon a deleted job's name can be used again; **840** is `docs/launcher-does-not-mint`'s owner-run check of what a Cloud Run execution can prove (its identity token's claims, whether `run.executions.get` returns an execution's override to a launcher, and whether one custom token exchanges twice: the reconciliation's **U1**, **U2** and **U3**), written by that work's task **LM0** on 2026-11-21 as a summary row and a `## Check` section, **NOT RUN**, above this block; **790** and **791** are `docs/always-a-budget`'s two owner-run checks of that work's own upgrade (an installation at the previous release given its budget database, watched across a run already in flight) and of the two refusals the release adds under `observe` (a model with no price, and a repository's committed file that says `off`), written by its task **AB14** on 2026-11-20, each a summary row and a `## Check` section and **NOT RUN**, above this block; **780** and **781** are `docs/keys-through-service`'s two owner-run checks (one project owner's `fugaro update` across a run in flight, and a non-Claude provider model served through the credentials service end to end), written by that work's task **KS17** on 2026-11-20, each a summary row and a `## Check` section and **NOT RUN**, above this block; **770** to **773** are `docs/workspace-service`'s four owner-run checks of the workspace's credentials service, written by that work's task **WS20** on 2026-11-21 (the load at 100 concurrent runs, a member's job account on a real deployment, the service cold and a run across a forced outage, and `fugaro update` with a run in flight), each a summary row and a `## Check` section and **NOT RUN**, above this block; **730** to **737** are `docs/mobile-identity-pairing`'s eight owner-run checks of the identity project, the provider consoles, the operator's own Claude Code session, two real phones, the store builds, the live sequence after `fugaro update`, the quotas and the root key project, written by that work's task **T0** on 2026-11-19, each a summary row and a `## Check` section and **NOT RUN**, above this block; **660** to **663** are `docs/mobile`'s four owner-run checks of the always-on orchestrator, written by that work's task **P5.1h** on 2026-11-16 (the service waking on its tick and holding nothing between wakes, a phone's message becoming a job execution with the laptop shut, the pairing key's cloud copy destroyed by `pair revoke` and the messages stopping in the cloud, and the `orch` account refused the grants its own identity table does not list), each on a sandbox installation and its own project, **never `belong`**, each a summary row and a `## Check` section and **NOT RUN**, above this block; **620** to **627** are `docs/mobile-auth`'s eight owner-run checks of the pairing allowlist, written by that work's allocation of 2026-11-14 out of its plan's §9 (the pairing that refuses an address it cannot attribute, the paired phone that cannot read its own entry, a revocation read on the next request, a publish that must not re-add a revoked entry, a declared entry the node does not carry admitting nobody, the QR that carries no identity, the first screen with no account, and the refusal of a public sign-up with a provider on), each a summary row and a `## Check` section and **NOT RUN**, above this block; **601** is `docs/c39-review-identity`'s, that work's owner-run check of the review class (a review-only job that mounts no secret and whose account reads none, the verdict the credentials service signs for a review run, and the caller class its two routes refuse), written by its task **C3.9g2** and **NOT RUN**; and **600** — **600a** to **600d** — are `docs/accounts-add`'s four owner-run checks of **named Claude accounts**, LC1 to LC4 of that work's [spec.md](../accounts-add/spec.md) §9, written by the task that implemented Check 600 out of its handoff row and its **D870** — 600a and 600b are what `claude setup-token` prints and asks (600b is the register's own Check 35, closed), 600c is the command that gives the login the owner's own terminal and the hidden prompt behind it, and 600d is the deployment that follows, as one script — and **NOT RUN**, above this block; **520** and **521** are `docs/vision-model`'s, the two owner-run checks of that work (a coder priced without an image rate reading a screenshot on `agent.models.vision`, and the same repository with no slot refused at bootstrap before any stage), written by that plan's task **V8** and **NOT RUN**, above this block; **510** (the name-prefix IAM condition and the grants IAM may not be able to fence: U3 and F30 — its create half contradicted by the owner's run of 2026-11-11, whose outside-prefix create row is what DS2.2's create grant waits on) and **511** (a request every N seconds keeps one service instance up: U4) are `docs/secrets-brokering/dynamic-delivery`'s, written by that plan's task **DS0.2** and **NOT RUN**, above this block; **340** is this design's own check, written by the task that implemented it under §P8, registered while the 2026-11-07 round was being planned, and **PASSED on 2026-11-13** (four runs; the fourth held every criterion with a clean Restore, so the `list-prefix` string R12's builder writes — `runs/` and `reports/` — is recorded in its section); **360** is `docs/console-managed-screens`', written by its CM12, above this block rather than inside it; and **361** is `docs/workspaces`' — the project a workspace is named after carrying spec §3's provider pin, written by that work's task **W3** — and **370** is `docs/security-classification`'s, written above this block by its task **SC6**; the claims beside them are unchanged — **291** (`docs/image-env`), **292** (`docs/catalog-build-context`), **300–309** (`docs/stateless-orchestrator`), **310–314** (`docs/cli-output-console-graph`) and **330** (`docs/api-key-review`, an open head at this reading and on `main` since as `0dd2b5f2`) are **claims and not sections**, and **nothing writes 315–329, 331–339 or 344–349**. Like every claim in that list these are **claimed, not reserved** — a claim is settled at its merge, and the register's own row and section are written by the task that implements the check, under the number free at that merge. **The register is touched by this design now, by all four of its checks**: **340** — the one that **PASSED on 2026-11-13** — and **341**, **342** and **343** each have a summary row and a `## Check N` section, written by the task that registers the check under the register's own rule ([reconciliation.md](reconciliation.md) §7.3 for 343's number). **341, 342 and 343 are NOT RUN**, and each of their sections says so. Each now ships as ONE owner-run script under `scripts/live-checks/` with a hermetic test beside it and a `--preflight` that launches nothing: `check341.sh`, `check342.sh` and `check343.sh` (whose one command makes three launches of `fugaro run --recipe commit-reports --commit-reports "commit the stored reports"` and reads the pull requests between them) |

## What this design does not own

`plugin/**` (the skills), `website/**` (the figures the reports feed), `internal/runner/runner.go`
and `internal/cli/root.go` are each owned by another work stream or an open pull request. **#1488
(`docs/plugin-user-scope`) moves `plugin/**` to user scope and rewrites the setup skill**, so the
tasks that touch it — R3's rule list and R6's §7 sentence — are sequenced after it
([implementation-plan.md](implementation-plan.md), "Order"). R3 names the borrowed files and waits
for the owner's go on them; R5 is the owner's own task at their terminal, and R5 and R6 name the
`website/**` line they do not write. `docs/models-commands` does the same for its own borrowed
files. **The 2026-11-05 rulings add three of the same kind, and the third of them is settled now:**
`docs/gcp-live-checklist.md` is another
work stream's file, so R12's and R7's live checks are named and not written here; the **designated
project repository or folder** was a separate design item (E6) that R9 depended on, and **the owner
answered it on 2026-11-17** — the design is §7 of the reconciliation, with the key it adds named
there (`reports_commit`, the published project layer's own) rather than invented in a task, so
nothing about it is open; and the `budget`-database read the aggregate's figures need is a question
about R12's grants that is listed under Open items rather than decided.

**The 2026-11-07 plan adds a fourth of the same kind, and it is the failures report's own.**
`internal/runner/runner.go` and the package's other FC2–FC4 files, `internal/runstore/runstore.go`,
`internal/runview/runview.go`, `schemas/result.schema.json` and the two documents that describe the
record are `docs/failure-classes/design.md`'s to change — **not the whole package:
`internal/runner/digest.go` and `internal/runner/digest_test.go` are this folder's own R0, which
moves the due computation out of them** — and this folder's plan cites its **FC1–FC8** rather than
restating them ([implementation-plan.md](implementation-plan.md) Part II §P1). **The two plans meet
in twenty-six files — twenty-seven with the table's one conditional row — and Part II §P4 is where
that is
checked**, so neither folder becomes a second plan for the other's feature.
