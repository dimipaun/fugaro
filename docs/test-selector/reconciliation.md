# Test selector: reconciliation

Checked against `origin/main` at `af605ab4a2` on 2026-12-23. **Where this disagrees with [spec.md](spec.md), this wins.** One capability with four phases, so no capability map.

## Assumptions

- A1. "Run" is a Fugaro run; "full CI" is the repository's own full suite on its base branch.
- A2. "In the loop" is every test verify before the run's last; "end" is the last verify, after review (`finalVerify`).
- A3. The budget is test time, summed per test file from history. Compile and build time are extra.
- A4. A repository with no `test_selection` key behaves exactly as today.

## What the repository already has

| Spec concept | Already there |
| --- | --- |
| Selection handed to the test command | `FUGARO_VERIFY_*` environment only; no file |
| Test names and `-run` lines | `internal/testlabels` (`Select`, `Selection.Line`) |
| Cheap model call without an agent | `(*run).DirectCall` (`internal/runner/directcall.go`) |
| Conditional writes | `internal/blobx` (`Create`, `ReplaceIf`) |
| Full-run timings and failures | `test-times-*` and `test-failed-*` TSV artifacts in `ci.yml` |
| Miss measurement | `scripts/test-miss-report` (labels only, this repository only) |

## Findings

**Results and history**

- **F1 (Gap).** No per-test data survives a run. `verify.Record` holds IDs only for failed, flaky and retried tests; `ParseJUnit` drops `time`; the JUnit XML is not uploaded. History must be captured in the run.
- **F2 (Gap).** A JUnit case names no file: `gotestjunit` emits no `file` attribute. For Go the file comes from parsing the checkout; other languages need `file` in the report.
- **F3 (Wrong).** The GitHub App has no Actions permission, and no minted token set includes one (`internal/credsvc`, `internal/gitprov/github`). The runner cannot read CI artifacts today. `fugaro update` cannot grant it.
- **F4 (Wrong).** CI uploads TSVs, not JUnit, and no file paths or flaky marks.
- **F5 (Wrong).** A run cannot write a new bucket prefix: its storage token covers `runs/`, `locks/`, `tokens/`, `cache2/` of its repository, and the runner refuses a token whose prefix list is not exactly `identitywire.StoragePrefixes`. A fifth prefix would break old and new components against each other.
- **F6 (Wrong).** No "scheduled job" can aggregate. The reports job reads `runs/`, writes only `reports/`, ships paused and has no git credential.
- **F7 (Gap).** Bitbucket: no Pipelines scope is requested and nothing reads pipelines.

**CI and release**

- **F8 (Exists).** A nightly full run exists (`ci.yml` `schedule`). **The last eight scheduled runs (16–23 December) failed**, so the backstop the spec relies on is red.
- **F9 (Exists).** A release already requires a full run (`scripts/release-gate.sh`), with exceptions: a bump-only commit, an identical tree, `--skip-gate`.
- **F10 (Wrong, rules file).** `CLAUDE.md` says CI runs on pushes to `main`; `ci.yml` runs on dispatch and nightly only.

**Selector and wiring**

- **F11 (Wrong).** "The budget refuses it → run 1–3" does not hold: in enforce mode a call over the run cap halts the whole run (`gateway` `reserve`, `run_cap`).
- **F12 (Gap).** `DirectCall` hardcodes the `judge` stage and no account; a mixed run gives a new stage no OAuth account; a local OAuth run has no gateway. Each case falls back to rules 1–3.
- **F13 (Gap).** Crafts are a closed set with no cheap built-in default. A new craft touches `config`, `craft`, `settings`, `engine`, `lift`, `schemas` and several CLI files. No release gate (`CLAUDE.md`).
- **F14 (Gap).** `fugaro.yaml` is decoded with `KnownFields`, so every older reader, the credentials service included, refuses a file with `test_selection`. A repository adds the key only after `fugaro update`.
- **F15 (Gap).** `testlabels` widens to the whole package over 300 names or 8 KiB, lists `Test*` only (no `Fuzz`), and its file-to-names function is unexported. It is `internal`, so another repository's command needs a `fugaro` subcommand.
- **F16 (Gap).** `gitops.ChangedFiles` sees committed changes only; a mid-stage verify needs worktree and untracked files too.
- **F17 (Gap).** `finalVerify` is skipped when earlier records cover the commit (`verifiedChainOn`, D3503). A passing loop selection does not cover the larger end selection.
- **F18 (Gap).** This repository's `commands.test` already narrows with `scripts/ci-affected`, `FUGARO_VERIFY_RUN` and `FUGARO_VERIFY_LABELS`. The selection must take over only when its file is present.
- **F19 (Gap).** The one digest section seam (`digest.SetSections`) is taken by `ee`. The core tests section needs its own place in `internal/digest`.
- **F20 (Gap).** The reports job cannot read `cache2/`, so the stored report must be computable from `runs/` alone.
- **F21 (Gap).** "Missed" needs flaky marks, which a CI run without reruns does not have.
- **F22 (Rule).** Stored reports render no record text (rule G1, `internal/digest`): they may be committed to public repositories. Miss names and test files cannot appear in them.
- **F23 (Gap).** Sharded `commands.test` runs through its own path (`internal/verify/shards.go`), and every shard would get the whole selection.

## Decisions

| # | Question | Answer (2026-12-23) |
| --- | --- | --- |
| **D5000** | One budget or two? | **Two, raised by the owner:** loop default **10m**, end default **30m**, both per workflow. Replaces the spec's 5m. |
| **D5001** | How do full CI results arrive? (F3, F4) | **Add `actions: read`** as its own read-only token set, never handed to the agent; CI uploads JUnit. As recommended. The one-time approval and workflow edit are part of turning the feature on, not of upgrading. |
| **D5002** | Where is history stored and who merges it? (F5, F6) | **Runs merge it**, under `cache2/<repo>/_tests/`, with generation-matched writes. No new prefix, grant or job. As recommended; replaces the spec's one writer. |
| **D5003** | The end run still fails after the rerun of failed tests. | **Leave the PR a draft**, as today. **Not the recommendation** (one fix round). |
| **D5004** | The selector's model when none is set? (F13) | **The coder's**: `test-selector` inherits `coder`. As recommended. |

## Resolutions

- **D5005. Budgets.** The model ranks once per set of changed files; the loop takes the list to `loop_budget`, the end goes to `final_budget`. A mid-stage selector call runs beside the stage and never ends it. The end list is the loop list plus further fill; a file that does not fit is skipped. Added or edited test files run in both, over budget or not. A file with no history costs the repository's median, or 5s before there is any.
- **D5006. End run (F17).** It is skipped only if every file in its selection already passed on the same commit. Selected records never stand for the whole change outside their selection. A verify also leaves out the files that already passed on the commit, in an earlier run of the chain too: [reuse passed tests](../reuse-passed-tests/reconciliation.md), D5144.
- **D5007. Budget refusal (F11, F12).** The selector call checks headroom and is refused without halting the run. Any failure runs rules 1–3.
- **D5008. Per-run file.** Each run writes `runs/<repo>/<run>/tests.json` (results, selection, cost, time saved, misses it found) and a copy under `cache2/<repo>/_tests/pending/`. A later run folds pending files into the registry and deletes them. Reports read `runs/` only (F20).
- **D5009. CI ingest (F4, F7).** `test_selection.full_ci.workflow` names the workflow. Only its runs on the base branch count, from this repository (never a fork) by schedule, dispatch or push, and only those with `fugaro-junit*` artifacts, which mean "full". GitHub only for now; Bitbucket gets history from runs.
- **D5010. Misses (F21).** A miss is a test that passed in the previous full run, fails in this one, has no flaky result in history, and was selected by no run whose PR merged in between (matched by PR number in the commits). Counted once against the range.
- **D5011. Flaky.** A file is known flaky if it has a flaky result in its last 20. Only rule 1 picks it (spec: "picked only under 1").
- **D5012. Languages (F2).** Go maps cases to files by parsing; others by JUnit `file`. A file with no history is still selectable by rules 1, 2 and 4.
- **D5013. Hand-off (F15, F18).** The runner sets `FUGARO_TEST_SELECTION` to a file of paths. `fugaro tests filter` turns it into Go package and `-run` lines, split rather than widened. An explicit `--verify-run` wins over the selection.
- **D5014. Summaries.** Lazy, at most 200 files a run, by the selector craft, under the run's budget. An area is a top-level directory; a long directory is ranked 200 files at a time.
- **D5015. Release and nightly** (spec's questions 3 and 4): unchanged.
- **D5016. Shards (F23).** `test_selection` with sharded `commands.test` is refused for now. Confirmed by the owner 2026-12-23.
- **D5017. Stored reports (F22).** Counts only. Names are in `fugaro tests report`. Confirmed by the owner 2026-12-23.

## Open tensions

None.

## Open items

- O1. The nightly is red (F8). Misses are still counted per test, but someone has to make it green.
- O2. History includes runs of unmerged branches, and the agent writes the tests that produce it: a forged duration or flaky mark can keep a file out of later selections. Rules 1 and 2 (rule 2 unless flaky) and the nightly bound it.
- O3. `cache2/` expires (180 days), so a quiet repository loses its registry and rebuilds it. Accepted unless the owner says otherwise.

## UNVERIFIED

- U1. That `actions: read` alone lists workflow runs and downloads artifacts with an installation token. Settled by Check 1700, passed 2026-12-26.
- U2. That a run's downscoped token may delete and overwrite under `cache2/<repo>/`. Settled by a `gcpfake` test and Check 1701, passed 2026-12-26.
- U3. That `fugaro update` redeploys the credentials service whenever its binary changes (F14). Settled before the key is added here.
- U4. Whether the agent's process can reach the run's storage token. If it can, an agent can also write the registry directly, including summaries that later reach a selector prompt, PR text and reports. Selector output is matched against the checkout.
