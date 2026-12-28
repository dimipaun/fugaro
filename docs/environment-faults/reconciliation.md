# Environment faults: reconciliation

`spec.md` as amended here; where they disagree, this wins. Checked against `origin/main` at `0613475e4f`, 2026-12-27.

Two parts: `unfinished-suite` ships alone; `out-of-memory` builds on it and waits for Check 1810.

## Assumptions

- A1. "The verify" is any test verify the runner makes. A build or a lint killed for memory is not covered.
- A2. "Failed by its own name" excludes a package's whole result: `[build failed]`, `[no test results]`, `[incomplete]`. It also excludes a failure in a package that reports `[incomplete]` too (F7).

## What the repository already has

| Spec concept | What the repository has |
| --- | --- |
| "The suite did not finish" | `verify.Record.Incomplete`, and a second whole attempt in `finalVerify` |
| The class of a verify | `failure.ClassForVerify`, with its reason in `Decide` |
| Stopping the run on a verify | `run.stopForDocker`, read at the points of fatal-environment R1 |
| A killed agent stage | class `crash` (#6890); not part of this |

## Findings

- **F1 Gap.** `ClassForVerify` never reads `Incomplete`, so today the class is `tests_failed`. `Incomplete` alone cannot decide it: a package that did not compile sets it too, and that is the change's failure → R1.
- **F2 Gap.** `unnamedFailure` is set only when an earlier failure is carried. A command that exits 1 with every test passed sets nothing, so `finalVerify` makes no second attempt → R1.
- **F3 Gap.** A build tool can exit 1 after its test process is killed and write no report. Nothing marks that verify incomplete, so it gets no second attempt either → R3.
- **F4 Wrong.** The message cannot take the memory from `wf.Resources.Memory`: a shared job's size is its profile's, and the workflow's value is only the default (`config.DefaultMemory`). The profile is `r.job.Profile`, its size `projectpolicy.Policy.ProfileFor` → R4.
- **F5 Gap.** Nothing in the repository reads memory. Cloud Run's documents say an instance over its limit is terminated and nothing about one process being killed, while #6700 saw single processes killed → U1, R5.
- **F6 Gap.** `docs/failure-classes/design.md` defines `environment` as a missing Docker daemon → R2.
- **F7 Wrong.** A killed Go test binary does leave a failed test: `gotestjunit` marks the tests still running as failed (`report.finish`), beside the package's `[incomplete]`. By the spec's words such a kill would never count → A2, R3.
- **F8 Gap.** `Record.Failed` can hold an earlier record's failures, and `Record.Tests` sums every shard. Neither says what this verify's own commands wrote → R1.
- **F9 Gap.** `rebaseStep` hard-codes `tests_failed` and never asks `ClassForVerify` → R1, R3.

## Decisions

| # | Question | Answer (owner, 2026-12-27) |
| --- | --- | --- |
| D5480 | Recognise a fault with no built-in rule, by rerunning failed tests on the base commit? | **No.** First answered yes, as recommended, then dropped in review: too fuzzy. The reviews had found several ways it could excuse a test the change broke. |
| D5481 | When does a memory kill stop the run? | **The second time.** As recommended; the first can be a one-off. |
| D5482 | A new class for a suite that did not finish? | **No, `unverified_final_commit`.** As recommended. |
| D5483 | Does a test cut off by a kill count as failing by its own name (F7)? | **No.** As recommended, amended after review; otherwise Go memory kills are never named. |

## Resolutions

- **R1 (F1, F2). Unfinished.** `Incomplete` is also set when the command failed, wrote results and named no failure, so the last verify gets its second attempt. The class is `unverified_final_commit`, with the spec's reason, when the record did not time out, its exit code is not 0, it names no failed test and no package result, and either it wrote results or a signal ended it. A package result, and a command that wrote no result and was not killed, stay `tests_failed`. "Names" and "wrote" are read from this verify's own reports, command by command: never a carried failure, and never another shard's results. The rebase step takes its class and reason from the same rule.
- **R2 (F6). Stop.** `stopForDocker`'s held fault becomes one either rule may set, with its reason; the points that read it do not move, and its error and log line name the environment, not Docker. The reason is redacted, printable and at most 140 characters. The class's definition names both causes.
- **R3 (F3). What counts.** A memory kill counts when the test verify failed and no test failed by its own name, package results and a missing report included: those are what a killed test process leaves. A reporter that fails a cut-off test by name and writes no `[incomplete]` hides the kill, and such a kill is not counted. After a counted kill the last verify is run again whole, whatever `Incomplete` says. If that attempt is killed too, it is the second. If it fails some other way, it is classed as today. The rebase step and a report run make one attempt, as today: a counted kill there ends the run with class `environment` at once.
- **R4 (F4). Profile.** The message names the profile's memory and, when the project has one, the smallest profile with more. A run on no profile job names no size. The run record keeps the limit beside the peak, so `diagnose` can print both once the execution is gone.
- **R5 (F5). Order.** No code of `out-of-memory` starts before Check 1810 has passed. If a job cannot read its memory kills, that part is dropped. If it can read kills and no peak, only the peak display is dropped.

## Hard questions

- **Can it stop a run that was fine?** Only after two failed verifies, each with a kill and no test failed by its own name. A rebase or report run has one verify and ends on its failure today too; only its class changes. A kill the agent caused itself, by a heavy process of its own, counts too. Accepted.
- **Does anything here make a pull request ready?** No. Both parts only change how a failed run ends and what it says.

## Open tensions and items

- The rest of #6700 (asks 2, 3, 4 and 6) is not built by this. Whether the issue closes is the owner's call.

## UNVERIFIED

- U1. That a process in a Cloud Run job can read the kernel's count of memory kills (`oom_kill` in `/proc/vmstat`, or the cgroup's `memory.events`) and a peak. Settled by Check 1810, owner-run.
