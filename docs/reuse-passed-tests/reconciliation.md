# Reconciliation: reuse passed tests

Amends [spec.md](spec.md); where they disagree, this wins. Checked against `origin/main` at `dbd9ddb0fb` on 2026-12-25.

One capability, so no capability map.

## Assumptions

- A1. "The chain" is the runs reached from the task's `previous_run`, each through its record's `follow_up.previous_run`.
- A2. A resumed run is a follow-up too, and inherits by the same rule. A paused run stores no verify record (F1), so its resume inherits nothing.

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
| F7 | Gap | Readers of the published records (`verifyPart`, `testsLine`, `pushedVerified`, `diagnose`, `runs show`) would say no test ran on the commit. `pushedVerified` also decides a change-set member's `verified`, which a settle step acts on. | Each reads the inherited pass too (T2 for the change set, T4 for the text). `verifiedAtHead` (`ee/ab/score.go`) scores an A/B pair from `verify` alone, so a run of a pair inherits nothing |
| F8 | Gap | A selected record's file list is never stored (`RecordSelection.Files` is `json:"-"`), and `linkRecord` refuses a selected record. | A selected record is never inherited. So a workflow with `test_selection`, this repository's included, rarely inherits anything. Its verifies are time-budgeted already |
| F9 | Gap | `config_sha256` is the resolved `fugaro.yaml` before the launch's overrides. `task.Overrides` holds models, rounds, budgets and times, never a test command. | The digest covers the test commands. Any edit of the file, or a new Fugaro release that adds a key, ends the reuse: safe, and accepted |
| F10 | Gap | An agent with no fence can reach the job's identity, and so write stored records. The risk is in the earlier run, and in any of its stages: `publishUnfenced` (`publish.go`) already refuses a publication for it. | Every run records whether all its agents were fenced. A pass is inherited only from, and by, a run that says so. A local run never does |
| F12 | Gap | `latestVerifiedTest` skips a failed `since` record, and a plain re-test of a passed commit makes exactly that one. The older pass would then win over a newer failure. | A failed `since` record counts as the commit's latest test (T2) |
| F13 | Gap | A follow-up can take other upstream versions (`publication_inputs`), which reach every command's environment, and a release bump replaces them during the run. | Both must match, read from the stored task |
| F11 | Exists | `Store.ReadRecord` skips an unknown field, so a run or CLI of the release behind reads a record with the new one. | No version gate, no migration, no operator step |

## Decisions

| # | Question | Recommended | Alternative | Answer |
| --- | --- | --- | --- | --- |
| D5140 | How far does an inherited pass reach? | The same commit, and as a base for later tests: extends D3503, least code | The same commit only: the first fix re-tests the whole change. Or rebase and review in one run: a bigger recipe change | **Owner, 2026-12-25:** the same commit, and as a base |
| D5141 | Where is it picked up? | Once, before any stage: one place to get right | At each test call: one can be missed. Or skip implement: wrong for a follow-up with comments | **Owner, 2026-12-25:** at the start |
| D5142 | Must the image build match? | The same build only, as the issue asks | Any build: saves next-day follow-ups; a toolchain change goes untested until CI | **Owner, 2026-12-25:** any build (not the recommendation). Images rebuild nightly, so a strict match would miss most next-day follow-ups. Replaces the issue's "the image is the same" |
| D5143 | Does a repeat within one run answer at once too? | Yes, one rule for both | Inherited passes only: two rules, and repeats still cost a suite | **Owner, 2026-12-25:** yes. The agent can no longer re-run a passing suite to look for flakes |

## Resolutions

- **Which records.** Only those marked `runner`. The runs are read newest first, at most `publishChainDepth` of them. The walk ends when a chain is found, or when the newest test of the starting commit failed. It also ends at the first run that does not match, cannot be read, or stores neither a test of its own nor `inherited_verify`: such a run was paused, crashed or red at its gate, and may hide a failure.
- **The rule.** After each run read, the records so far, oldest first, go through `verifiedChainOn` for the starting commit and this run's frozen base. The chain it returns is what the run inherits, all of it or nothing. Its last record must also have `base_sha` equal to this run's frozen base, whatever its scope. An empty frozen base inherits nothing.
- **A newer failure wins.** In `latestVerifiedTest`, a `since` record that failed is the commit's latest test, as a failed `run` one is. The load, the served answer, the last verify and readiness all read it there.
- **What matches.** `workflow`, `config_sha256`, `scope_filter` and `shard_env` from the record; `publication_inputs` from the stored task. A run with no `config_sha256` matches nothing. This run's `scope_filter` and `shard_env` are redacted before the comparison, and a value redaction changed matches nothing. A run with a `release_bump`, on either side, matches nothing.
- **Who never inherits.** A first run, a review or evaluate run, a run of an A/B pair, a local run, and a run with an unfenced agent stage.
- **The fence mark.** `agents_fenced: true` on the record, set before the first stage when the run is not local and `publishUnfenced` answers "". Absent means no.
- **Who reads inherited records.** Readiness (`Decide`, champion and shadow), the last verify, the change-set verdict, and the base of every test but the gate's and the rebase step's. They are held oldest first, before this run's own.
- **A red test gate** drops the inherited chain and `inherited_verify`, for the rest of the run.
- **The served answer.** For `fugaro verify test`, `--final` included, on a clean HEAD with a passing chain. `--rerun-failed`, `--shard`, build and lint run as today. It runs nothing, freezes nothing and writes no record. Its line: `fugaro verify test: already passed on abc1234 (verify #2); not run again`, or `(from run <id>)`.
- **The record.** `inherited_verify`: `run_id`, `n`, `head_sha`, `tests` and `flaky` of the chain's newest record. Absent when nothing was inherited or a red gate dropped it.
- **The text.** The status section, the report, `diagnose` and `runs show` name the inherited pass when the run made no test of its own on the head it reports. A newer test of this run's always wins.

## The trust boundary

An earlier run's stored record can now make a pull request ready. Who can write one:

- **A fenced agent:** no. F3 closes the one way it could choose the command behind a record.
- **An unfenced agent, on its own run:** its run carries no fence mark, so nothing is inherited from it.
- **An unfenced agent, on another run's record:** yes. Runs share the bucket's prefixes (`SECURITY.md`). Such an agent already holds the job's identity and can mark a pull request ready itself, so this is stated in `SECURITY.md`, not closed.
- **A launcher:** yes, with write on `runs/`. The same holds: they can already mark the pull request ready.

## Open tensions and items

None.

## UNVERIFIED

None.
