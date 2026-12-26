# Reconciliation: reuse passed tests

Amends [spec.md](spec.md); where they disagree, this wins. Checked against `origin/main` at `dbd9ddb0fb` on 2026-12-25.

One capability, so no capability map.

## Assumptions

- A1. "The chain" is the runs reached from the task's `previous_run`, each through its own task's `previous_run`, and only while the task says `previous_run_newest` (F14).
- A2. A resumed run is a follow-up too, but its task leaves `previous_run_newest` out, so it inherits nothing (F14). Nothing is lost: a paused run stores no verify record (F1).

## What the repository already has

| Spec | Already there |
| --- | --- |
| A passed commit needs no last verify | `verifiedChainOn` and `recordChain` (`internal/runner/outcome.go`), read by `finalVerify` (`gate.go`), D3503: this run's own records only |
| Tests measure since the last pass | `lastPassingHead` (`internal/verify/verify.go`), over `Options.Held` |
| Reading the runs before this one | `publishedBefore` (`publish.go`) and `previousFailures` (`selection.go`), bounded by `publishChainDepth` |
| A record only the runner can mark | `verify.Record.Runner`, set in `verifyRecords` (`runner.go`) for records the runner made in its own process |

## Findings

| # | Class | Finding | Consequence |
| --- | --- | --- | --- |
| F1 | Wrong | The issue says each run stores its verify records. A rebase run stores none: `rebaseStep` hands its record to `storeEnded`, which uses it for the report's log tail alone. `Record.Verify` and `verify/<n>.json` are written by `finalize` and `shadowFinalize` only. | The rebase step stores its record (T1). Without it the reported case has nothing to inherit |
| F2 | Gap | The rebase verify measures from the wrong base. Its settings hold the merge base bootstrap froze, before the rebase; after it the branch's merge base is `baseSHA`. | The rebase verify runs as a final one, with scope `run`, from `baseSHA` (T1) |
| F3 | Gap | The rebase verify passes no `Options.Settings`, so `verify.Run` reads `workflow.json` from the state directory, which the conflict-resolving agent can write. A later run would trust a test command that agent chose. | The rebase verify takes the settings from memory, as every other runner verify does (T1). It ships before or with the inheritance |
| F4 | Wrong | The issue calls the repeat "the recipe's test run". It is the implement agent's own `fugaro verify test`, which the runner serves (`verifyServer.serve`) and never skips. | The served verify answers at once on a passed commit (T3, T5) |
| F5 | Gap | The check gate verifies the whole repository, not a change. Handed an inherited pass as its last passing head, a test command that reads `FUGARO_VERIFY_BASE` would run an empty selection. | The gate keeps this run's own records only, and always runs its command. Its failure is in no record readiness reads (`runGate` never calls `noteRunnerVerify`), so a red test gate drops what was inherited |
| F6 | Gap | Record numbers restart in every run, and `final_verify_reused` names one of this run's. | Inherited records stay out of `Record.Verify`. A new field names the run and the number |
| F7 | Gap | Readers of the published records (`verifyPart`, `testsLine`, `pushedVerified`, `diagnose`, `runs show`) would say no test ran on the commit. `pushedVerified` also decides a change-set member's `verified`, which a settle step acts on. | Each reads the inherited pass too (T2 for the change set, T4 for the text). `verifiedAtHead` (`ee/ab/score.go`) scores an A/B pair from `verify` alone, so a run of a pair inherits nothing. The budget registry's verify line (`noteVerify`) reads the state directory and stays empty on an inherited pass: accepted |
| F8 | Gap | A selected record says how many files it ran, not which: `RecordSelection.Files` is `json:"-"`. `coveredEnd` skips the last verify only when every file of its list passed; one missing file runs them all. A model ranks the list, so a follow-up's may differ for the same change. | The record stores its files, and a verify leaves out those already passed on the commit (D5144, T6) |
| F9 | Gap | `config_sha256` is the resolved `fugaro.yaml` before the launch's overrides. `task.Overrides` holds models, rounds, budgets and times, never a test command. | The digest covers the test commands. Any edit of the file, or a new Fugaro release that adds a key, ends the reuse: safe, and accepted |
| F10 | Gap | Whoever holds a job's identity or a launcher's grant can write any run's stored record, in any repository of the project (`SECURITY.md`). Today a run's readiness rests only on tests it made in its own process. | Accepted and stated (D5145) |
| F12 | Gap | `latestVerifiedTest` skips a failed test that was picked, of scope `failed`, a loop selection, or a `since` with no chain; a plain re-test of a passed commit makes the last. The older pass would then win over a newer failure. | Any test that failed on a clean tree is its commit's latest test (T2). A failed re-test then needs the whole suite, or the run ends a draft |
| F13 | Gap | A follow-up can take other upstream versions (`publication_inputs`), which reach every command's environment, and a release bump replaces them during the run. | Both must match, read from the stored task |
| F14 | Wrong | `previous_run` is the newest run that pushed (`resolvePR`), not the newest run. A run after it that failed on the same commit and pushed nothing is never read, so its failure would be missed. | The launcher writes `previous_run_newest` in the task when it read every run of the pull request and none is newer. A run inherits, and the walk goes one run further, only where the task says it (T2). A resume leaves it out. A stored task whose claim no longer holds is not launched |
| F11 | Exists | `Store.ReadRecord` skips an unknown field, so a run or CLI of the release behind reads a record with the new one. | No version gate, no migration, no operator step |

## Decisions

| # | Question | Recommended | Alternative | Answer |
| --- | --- | --- | --- | --- |
| D5140 | How far does an inherited pass reach? | The same commit, and as a base for later tests: extends D3503, least code | The same commit only: the first fix re-tests the whole change. Or rebase and review in one run: a bigger recipe change | **Owner, 2026-12-25:** the same commit, and as a base |
| D5141 | Where is it picked up? | Once, before any stage: one place to get right | At each test call: one can be missed. Or skip implement: wrong for a follow-up with comments | **Owner, 2026-12-25:** at the start |
| D5142 | Must the image build match? | The same build only, as the issue asks | Any build: saves next-day follow-ups; a toolchain change goes untested until CI | **Owner, 2026-12-25:** any build (not the recommendation). Images rebuild nightly, so a strict match would miss most next-day follow-ups. Replaces the issue's "the image is the same" |
| D5143 | Does a repeat within one run answer at once too? | Yes, one rule for both | Inherited passes only: two rules, and repeats still cost a suite | **Owner, 2026-12-25:** yes. The agent can no longer re-run a passing suite to look for flakes |
| D5144 | What does a workflow with `test_selection` inherit? (F8) | At first: nothing, its file list is not stored | By file: the list is stored, and only files not yet passed on the commit run | **Owner, 2026-12-25:** what was run is inherited. So by file, within one run too (D5143) |
| D5145 | A stored record can be forged by any launcher or job of the project, across repositories. Accept it? (F10) | Accept, and say so in `SECURITY.md`: nothing merges by itself, and CI runs | Sign the records: a new endpoint and key. Or test again before ready: saves nothing | **Owner, 2026-12-25:** accept, and say so |

## Resolutions

- **Which records.** Only those marked `runner`. The runs are read newest first, at most `publishChainDepth` of them, and each only when the task that names it says `previous_run_newest`: absent, the suite runs. The walk ends when a chain is found. It ends at a test that failed on the starting commit, on a clean tree or not, marked `runner` or not, before anything of that run is taken: only a pass needs the mark, and a red gate's test has none. A passed rerun of failures is left out, so a commit that passed only that way is not inherited, as a link either. It also ends at the first run that does not match or cannot be read. With no chain yet, a run with no `inherited_verify` ends it too: it inherited nothing, or dropped it. So does one that stores no test marked `runner` and whose outcome is not `ready` or `draft`: it was paused or crashed, and may hide a failure.
- **The rule for a whole pass.** After each run read, the records so far, oldest first, go through `verifiedChainOn` for the starting commit and this run's frozen base. The chain it returns is inherited whole or not at all. Its last record must also have `base_sha` equal to this run's frozen base, whatever its scope. An empty frozen base inherits no chain.
- **The rule for a selection.** With no chain, the selected passes on the starting commit are inherited, each for the files it lists. The base does not matter: a file passed on the commit. The load clears `end` and `covered` on them, so an inherited selection alone never makes a commit ready: only this run's own check of its list does. They stay out of `Options.Held`, so none is a base for a later commit.
- **Files already passed.** With `test_selection` on, a test's list leaves out every file that a passed, clean, unpicked selected record on HEAD lists, with no failed test on HEAD since. The whole list runs when no passed record was used. The files are taken out in `finalVerify` and in the served verify, never in `selectTests`, which the rebase step calls too. A retry after a timeout keeps the shortened list: the rest passed on this commit. None left means the test is not run: the served one answers at once, and the last one is skipped as `coveredEnd` does today, with `covered` on the newest record used, an inherited one too. The record keeps `selected` as the files handed to the command, and gains `files` and `passed_before`, the count left out. A covered record keeps today's meaning, `selected` the whole list, and has no `passed_before`. The report reads `Tests: 3 of 900 selected, 39 passed before`.
- **The size of the lists.** `ReadRecord` refuses a record over 1 MiB (`MaxRecordBytes`). A run's stored lists total at most 256 KiB; a record past that stores no `files`, and is not inherited.
- **A newer failure wins.** `latestVerifiedTest` reads any failed test on a clean tree as its commit's latest. The load, the served answer, the last verify and readiness all read it there.
- **What matches.** `workflow`, `config_sha256`, `scope_filter` and `shard_env` from the record; `publication_inputs` from the stored task. A run with no `config_sha256` matches nothing. This run's `scope_filter` and `shard_env` are redacted before the comparison, and a value redaction changed matches nothing. A run with a `release_bump`, on either side, matches nothing.
- **An accepted race.** Two launches at the same moment are not ordered. This is accepted.
- **Who never inherits.** A first run, a resumed run, a review or evaluate run, and a run of an A/B pair.
- **Who reads inherited records.** Readiness (`Decide` in `finalize`), the last verify, the change-set verdict, the files already passed, and the base of every test but the gate's and the rebase step's. They are held oldest first, before this run's own.
- **A red test gate** drops the inherited records and `inherited_verify`, for the rest of the run. So does a served test that started on a clean HEAD and failed, even one that left the tree dirty, and one that ended in an error and left no record. So does a failed test the agent ran in its own process on an inherited commit, read at each served verify and before the last one. A served or gate test that is excused (D5409) drops nothing.
- **The served answer.** For `fugaro verify test`, `--final` included, on a clean HEAD with a passing chain or no file left to run. `--rerun-failed`, `--shard`, build and lint run as today. It runs nothing, freezes nothing and writes no record. Its line: `fugaro verify test: already passed on abc1234 (verify #2); not run again`, or `(from run <short id>)`.
- **The record.** `inherited_verify`: `run_id`, `n`, `head_sha`, `tests`, `flaky`, and for a selection `selected` and `total`, of the newest record inherited. Absent when nothing was inherited or a red gate dropped it.
- **The text.** The status section, the report, `diagnose` and `runs show` name the inherited pass when the run made no test of its own on the head it reports. A test of this run's own always wins.

## The trust boundary

An earlier run's stored record can now make a pull request ready, and it is the base of later commits' tests, which then measure only what changed since. A `check: test` gate still runs. The owner accepted who can write one (D5145); `SECURITY.md` says so:

- **An agent in its own run:** an agent that defeats its own run's tests now has that pass inherited by later runs on the same commit.
- **An agent with no fence, and any job on a shared project account:** yes, for every repository of the project.
- **A launcher:** yes, for every repository, with write on `runs/`.

## Open tensions and items

None.

## UNVERIFIED

None.
