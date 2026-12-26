# Where the verify step's test time goes

Measured 2026-11-17 on the worker a run gets: the `go` workflow's image, 4 vCPU and 8 GiB, Go 1.27.1, 6 cores visible. The three `test` invocations `fugaro.yaml` names were run, the `go test -json` streams were kept, and `scripts/test-time-report.sh` turned them into the tables below. **This is a measurement and a price list: it changes nothing, and the options at the end are the owner's to pick.** Verify is not the merge gate — GitHub CI is — but it is what a run's own "the tests pass on the final commit" is read from, which is why every option here is a decision and not a cleanup.

Reproduce with:

```sh
go test -json -timeout 15m -skip '^TestLiveCheckScripts$' $(go list ./... | grep -v -e /internal/runner -e /internal/e2e -e /internal/image -e /fugaro/images -e '/internal/cli$') > tree.jsonl
go test -json -timeout 15m -run '^TestU'      ./internal/cli/ > cliU.jsonl
go test -json -timeout 15m -run '^Test[^U]'   ./internal/cli/ > cliRest.jsonl
bash scripts/test-time-report.sh tree.jsonl cliU.jsonl cliRest.jsonl
```

`scripts/test-time-report_test.sh` (and `scripts/test_time_report_test.go`, which runs it) pins the tables against fixture streams and a four-file tree, so a change to the script is caught without running a Go test.

## The step as it stands

| invocation | what it runs | wall | of which compile and link | tests | test seconds |
| --- | --- | --- | --- | --- | --- |
| `go test <tree>` | the tree without `internal/cli`, live-check bash tests skipped | 707.5 s | 157.8 s | 9073 | 851.9 |
| `go test -run '^TestU' ./internal/cli/` | the update and upgrade half | 124.0 s | 41.4 s | 542 | 75.9 |
| `go test -run '^Test[^U]' ./internal/cli/` | everything else in the package | 563.3 s | 3.4 s | 6624 | 558.3 |

- "compile and link" is the wall before the package's first `start` event, so it is the test binary's build with the same build cache the step uses.
- The three run at once, so the step's wall is the longest of them: **707.5 s, 11.8 minutes**. The `internal/cli` walls are from a pass that ran them one at a time, because the concurrent pass is where the memory runs out (below) and its streams are the ones a killed compile truncates.
- The container peaked at **7663 MiB of its 8192 MiB** and the cgroup's OOM killer fired (`oom_kill 2`), killing two `compile` processes. In the concurrent pass both `internal/cli` invocations came back non-zero for that reason. `resources.memory: 8Gi` is what the step is sized by, and the step's own comment already says the disk is memory on Cloud Run.
- 6 cores are visible to the container and `resources.cpu: 4` is the job's cap; `go test` defaults to `-p` = the number of cores, so the tree invocation runs up to six packages at once.

### 2026-11-20: the second half is past its cap, and only its bound moved

A run of this repository on that date ended its verify step red on one test, and the record
(`reports/cli-rest.xml`, JUnit) says what happened: `go test -run '^Test[^U]' ./internal/cli/`
**hit its own `-timeout 15m` cap at 900.7 s**, with
`TestWriterConformanceTheOwnerWritesTheKey` — the package's second-to-last test file — 33 s
into its run and `writers_labels_test.go` never reached. 7220 top-level tests and 864.3 s of
test time were in when the alarm fired, and two of the largest had grown since the table
above (`TestReleaseGateRequiresTheConsoleCheck` 13.7 s → 42.5 s,
`TestLiveInitCensusMatchesTheFrozenList` 7.1 s → 19.6 s).

The half therefore carries a raised `-timeout` in `fugaro.yaml` from then on — **`20m`**
from 2026-11-20, **`24m`** since 2026-11-29 (below): the bound moves and the selection does
not, so the tests that run are the same ones and the step still lands inside the 20 minutes
it targets. Nothing in the tables above changed, and the options below are still the owner's
to pick.

### 2026-11-29: the cli halves are serial and the compile is capped

The probe of 2026-11-28 (run 38ff; F6 and D3502 of
`docs/in-run-targeted-verify/reconciliation.md`) ran a documents-only change out of memory in
the 8Gi job even on one compile of `internal/cli`, so `fugaro.yaml` changed twice: the two
`internal/cli` invocations no longer overlap — the update half runs, then the rest half,
whose compile is the test binary the first half just built — and each of the three
invocations carries `-p 2`, with `GOGC=50` and `GOMAXPROCS=2` in the command's environment.
The tree invocation still runs beside whichever cli half is going. Nothing selects
differently: the same packages and the same 7166 cli tests run, so every table above still
describes what runs, and only how much memory it takes at once changed.

**The peak after the change is owed, and it is an owner-run measurement.** It is a run of
this repository against a documents-only change — the change that reaches `internal/cli` and
little else — read out of the `peak memory:` line the command prints at its own end and the
cgroup's `oom_kill` count beside it. The second row below is filled by that run; a row with
no figure is not a measurement.

| change | invocations at once | peak of the 8192 MiB | `oom_kill` |
| --- | --- | --- | --- |
| a documents-only change, before (2026-11-17, three invocations at once) | 3 | 7663 MiB | 2 |
| a documents-only change, after, owner-run | 2 | owed | owed |

What the caps are worth, measured on 2026-11-29 in the 8Gi worker this task's run (run 2817)
got, on `internal/cli`'s test compile with everything else cached and nothing else going: with
`GOGC=50 GOMAXPROCS=2 -p 2` it finished in 111 s and one process peaked at 4011 MiB, the
container's whole process tree at 4394 MiB; the same compile with the defaults — `GOGC=100`,
`GOMAXPROCS` from the cgroup, `-p` = the cores — was OOM-killed in the same container. That is
one compile and not the row above: the row is a whole step's peak on a documents-only change,
and it is still the owner's to fill.

The caps buy headroom with wall, and `timeouts.verify: 45m` is the wall the step has to stay
inside: the tree invocation beside the update half, then the rest half with its own `24m`
bound.

### 2026-12-02: the bounds the container needs are taken

The job runs this step at 4 vCPU and 8 GiB, and there the rest half needs about 1465 s — past
the `24m` bound above, so it was killed with `TestWriterConformanceTheOwnerWritesTheKey` still
going, which is what ended runs of this repository as drafts however little they changed.
`fugaro.yaml` takes the bounds that fit it: the rest half's `-timeout 30m`, and
`timeouts.verify: 60m` above the two halves' own bounds and the script's overhead. The `build`
command gains the test command's `GOGC=50`, `GOMAXPROCS=2` and one package at a time, for the
reason below: a run of it in the container was killed in the middle of `internal/cli`, which
fails the whole step and names no test.

**Option (f) is not a repository's to take.** `workflows.*.resources` is a key a repository's
file may no longer decide (D3421, `internal/config/retired.go`): `fugaro validate` prints
`workflows.go.resources is ignored: Fugaro's defaults size this workflow`, and the profile the
workflow starts from sizes the job — so raising the limit is an owner step in the project
layer, not a line here, and the recommended order's "(f) more memory, one line in
`fugaro.yaml`" below is wrong about where the line goes. What a repository has is the trade
above and the bounds, and they are enough: a run of this repository on 2026-12-02 reached
**zero failures — 41688 tests, 0 failures** — peaking at 7617 MiB of the job's 8192, and that
was against the base branch's own `commands.test`, whose rest half still carried the `24m`
bound. The peak row above is still owed, and it is a measurement against whatever limit the
profile sets.

### 2026-12-05: the cli compile gets an absolute ceiling, not just a GC ratio

`GOGC=50`, `GOMAXPROCS=2` and `-p 2` (2026-11-29, 2026-12-02) trade wall for headroom, but
all three are relative knobs. `GOGC=50` still lets one compile of `internal/cli`'s test
binary reach about 3.9 GiB, and a bigger live set grows past the 8 GiB job whatever the
ratio; `-p` caps how many *packages* build at once and one package's own compile is a single
`compile` process, so `-p 1` barely moves it. That compile — the one the rerun of a
package-level `[build failed]` id makes — is what still ended runs as drafts.

A probe of 2026-12-05, on a local Linux worker without a container (Go 1.27.1, 5 cores,
7.9 GiB, about 3 GiB free under the probe, the package's dependency cache warm so only the
test variant was rebuilt), measured one `go test -c ./internal/cli/`. `peak` is the whole
process tree's high-water resident set (`ru_maxrss`), `wall` the command's.

| env on the compile | peak | wall |
| --- | --- | --- |
| defaults (`GOGC=100`, `GOMAXPROCS` from the cgroup) | 5068 MiB | 64.5 s |
| `GOGC=50` | 3968 MiB | 71.3 s |
| `GOMEMLIMIT=6GiB` | 5267 MiB | 65.7 s |
| `GOGC=50 GOMEMLIMIT=6GiB` | 3872 MiB | 70.9 s |
| `-p 1` | 4890 MiB | 74.9 s |
| `GOGC=50 -p 1` | 3891 MiB | 76.6 s |
| `-gcflags='-N -l'` | 3633 MiB | 53.0 s |
| `GOMEMLIMIT=3GiB` | 3255 MiB | 76.6 s |
| `GOGC=50 GOMEMLIMIT=3GiB` | 3171 MiB | 80.5 s |
| `GOGC=50 GOMAXPROCS=2 -p 2` (before this change) | killed (3235 MiB, `compile: signal: killed`) | 77.7 s |
| `GOGC=50 GOMAXPROCS=2 GOMEMLIMIT=3GiB -p 2` (after) | 3208 MiB | 125.2 s |

- `GOMEMLIMIT=6GiB` — 80% of the container, the usual advice for one long-lived service — is
  above the compile's peak, so the runtime's target stays `GOGC`'s and the figure does not
  move (5267 MiB, the default `GOGC`). It buys nothing here.
- `GOMEMLIMIT=3GiB` binds: at the default `GOMAXPROCS` it takes the compile from 3968 MiB to
  about 3.2 GiB. The step's own `GOMAXPROCS=2` already keeps the peak near 3.2 GiB, so the
  before/after pair moves little (3235 → 3208 MiB) — but the before-run was *killed*, its
  peak truncated at 3235 MiB, and the capped run finished. That is what the line adds:
  `GOGC` is a ratio, so a bigger live set grows past the job whatever the ratio, and only
  the absolute ceiling keeps the compile under it. It costs wall — 78 s → 125 s beside
  `GOGC=50` and `-p 2` — which the 60m `timeouts.verify` has.
- `-p 1` and `-gcflags='-N -l'` are not the fix. `-p 1` barely moves the peak (the compile is
  one process); `-N -l` is the lightest compile but drops optimization and inlining from the
  *tests'* binary too, and the rest half already runs 1465 s in the container.

The empty run and `go vet` show the same shape. `go test -run XXX -count=1 ./internal/cli/`
at the defaults was killed in the compiler (`compile: signal: killed`, the
`[build failed]` the runs saw), and completed at `GOGC=50 GOMEMLIMIT=3GiB` (3183 MiB, 83.8 s).
`go vet ./internal/cli/` is small either way (1891 MiB default, 1899 MiB capped): it analyzes
the package without the test variant.

`fugaro.yaml`'s `commands.test` therefore exports `GOMEMLIMIT=3GiB` beside `GOGC=50` and
`GOMAXPROCS=2`, and so does `scripts/verify-rerun.sh`, which builds its own environment for
the retry and is the path that rebuilds a `[build failed]` package. The peak row above is
still owed — now a documents-only change's peak under this line, an owner-run measurement —
and it is still a measurement against whatever limit the profile sets, not a line in
`fugaro.yaml`.

### 2026-12-25: a review agent's own compile gets the same ceiling

Two runs lost their review to exit 137 (#6852) while the reviewer compiled `internal/cli` in a
scratch copy of the tree; the caps above are the verify command's, and an agent's own `go` had
none. What one build of the test binary adds to the memory-backed disk, on a Mac with an empty
cache of its own (the sizes are the point, not the wall):

| step | adds |
| --- | --- |
| `go build ./...`, what the image bakes | 1253 MiB |
| the test binary, in the checkout | 490 MiB |
| the same with one file changed, in a copy of the tree | 598 MiB, plus 214 MiB for the copy |
| the same with one file changed, through `go test -overlay` | 336 MiB |

The first uncapped compile peaked at 5917 MiB. So `mise.toml` gives every `go` an agent starts
`GOGC=50` and `GOMEMLIMIT=3GiB` unless the caller set its own, and `.fugaro/review.md` has a
reviewer free the cache the job wrote (`scripts/verify-rerun.sh --free-cache`) and mutate a Go
file through an overlay. The peak in the 8 GiB job after this is owed.

### 2026-12-05: the flake retry rebuilds on the cache, and it does not re-run the suite

The run that made the final verify retry a flake (#4809) measured what the retry's own
rebuild costs in the job's 8 GiB container, on `internal/cli` alone, with everything else
cached and nothing else going:

| the retry's rebuild of `internal/cli` | wall | outcome |
| --- | --- | --- |
| on the cache the first attempt left | 98 s | the test binary builds |
| after `go clean -cache` | 327 s | `compile: signal: killed` |

- The retry the run shipped rebuilds on the cache the first attempt left; it does not wipe it. Emptying it compiles the whole dependency graph afresh, and the container's page cache with it, which is the killed row above — so 98 s is the figure that describes the step, and the 327 s row is a re-measure to take only if the retry ever stops keeping the cache.
- `internal/cli` whole at `-p 1` does not finish inside 30m: measured at 1800 s, where the test timeout fired. That is why a package the first attempt named `[build failed]` is rebuilt with no test selected (`-run '^$'`) rather than re-run, and why `commands.test` shards the package three ways.

### 2026-12-14: a build-failure re-run frees this job's own cache first

The retry's rebuild is killed by the job's own disk as much as by its wall. In run f51b (#5416) the build cache the first verify wrote had grown to 3.7 GiB of the job's 8 GiB memory-backed disk, both re-runs of an `internal/cli` `[build failed]` id were killed again, and only deleting the entries that job itself had written -- the cache the image baked kept -- let the compile through. `scripts/verify-rerun.sh` therefore frees them before it rebuilds a `[build failed]` package (D3505), and `go clean -cache` stays out of it: that takes the baked graph too, which is the killed 327 s row above.

- What is freed is decided by when an entry was **stored**, not by its mtime. Go rewrites a cache file's mtime to the time the entry was last *read*, at most hourly (`cmd/go/internal/cache`, `markUsed`), so the baked objects the first verify reused look as fresh as the ones it wrote, and a deletion by mtime would take the baked graph with it. An entry's own index file carries the time it was stored, in the last field of its `v1 <action> <output> <size> <nanos>` line.
- The job's own start is the verify settings the runner writes once at bootstrap, `$FUGARO_STATE_DIR/workflow.json` -- minutes after the image baked its cache, hours before the first verify writes anything.
- An entry's output data file goes with it, unless a kept entry names that same output: the empty output alone is named by about a thousand actions that produce nothing.
- A re-run with no `[build failed]` id compiles nothing new and frees nothing, and a re-run that cannot read the cache or find the job's start frees nothing: a heavier rebuild, never a broken one.

## The two packages that are the step

| package | tests | test seconds | share of the step's test time |
| --- | --- | --- | --- |
| `github.com/dimipaun/fugaro/scripts` | 130 | 371.2 | 25% |
| `github.com/dimipaun/fugaro/internal/cli` | 7166 | 634.2 | 43% |
| every other package (136 of them) | 8943 | 480.7 | 32% |

The tree invocation's own critical path is one package: `scripts` at 374.1 s of its 707.5 s wall, and 371.2 s of that is tests — `release_test.go`'s fake gh and fake-clone cases (`TestIdenticalTreeNotAccepted` 32.4 s, `TestPreconditionFailures` 16.1 s, `TestPostMergeCheckStillPendingTimesOut` 13.2 s, `TestTimeoutMinutesEdgeCases` 12.6 s). Those are real work, not sleeps: none of them holds a wait primitive.

## Where `internal/cli`'s 634 seconds go

7166 tests over 606 test files, every one of them `package cli`, in 642.4 s of package time — the two invocations' own runs summed, which is the figure the report's summary prints.

| size of test | tests | seconds | share |
| --- | --- | --- | --- |
| ≥ 1 s | 71 | 253.5 | 40.0% |
| 0.5–1 s | 110 | 70.9 | 11.2% |
| 0.1–0.5 s | 1040 | 196.9 | 31.0% |
| < 0.1 s | 5945 | 113.0 | 17.8% |

| slice | seconds | share |
| --- | --- | --- |
| the 30 slowest tests | 196.7 | 31.0% |
| the 100 slowest | 276.3 | 43.6% |
| the 53 tests whose body holds a wall-clock wait | 36.4 | 5.7% |

**It is not a few slow tests and not a pile of sleeps.** The thirty slowest are under a third, and the ~1150 tests between 0.1 s and 1 s are another 42%: the length is a broad middle of end-to-end tests that each build a rig, run a command through the whole command tree and assert on what landed.

The twenty slowest, and what makes each long (`scripts/test-time-report.sh` prints thirty):

| seconds | test | why |
| --- | --- | --- |
| 46.17 | `TestWriterConformanceTheOwnerWritesTheKey` | runs every registry row that names a writer: each is a `fugaro` command in its own rig, and the table is the registry's size |
| 20.01 | `TestNoRealGCSFromTests` | the whole test is a 20 s context deadline: it waits for the GCS client to give up on a bucket that does not exist |
| 13.65 | `TestReleaseGateRequiresTheConsoleCheck` | two subtests (8.5 s and 5.1 s) reading the console's own checks |
| 11.19 | `TestNoFixedRunIDsInRecencyTests` | parses the AST of every file in a directory of test files |
| 9.11 | `TestUpdateRunsThePluginAndImages` | an update end to end against fake tools |
| 9.02 | `TestDaemonDoesNotDependOnGatedCommands` | walks the command tree |
| 7.08 | `TestLiveInitCensusMatchesTheFrozenList` | the census over the frozen list |
| 6.00 | `TestEveryWizardQuestionHasAFlag` | one command per wizard question |
| 5.59 | `TestAccountsAddRefusesInAnAgentSession` | one command per agent marker, 5.5 s of it in the `CLAUDECODE` subtest |
| 5.01 | `TestSettingsCloudLayersAreBoundedInTime` | a bounded read, measured against the wait an unbounded one would take |
| 5.01 | `TestAccountsLsStateReadIsBounded` | the same shape: its own comment says it waits out `internal/rtdb`'s 30 s per-call timeout |
| 4.03 | `TestPlanTestListsNamesOnlyTestsThatExist` | the plan documents read and parsed |
| 4.01 | `TestWaitPassesOverTheSnapshotAReconnectOpensWith` | a reconnect wait, "about a second in, with an interval of four" |
| 4.00 | `TestPickerPicksByNumberAndReasksOnNonsense` | a picker command in a rig |
| 3.99 | `TestWatchChildExitsZeroOnSIGTERM` | a child process and a signal |
| 3.96 | `TestWizardResumesAtTheUnansweredQuestion` | a wizard answer in a rig |
| 3.93 | `TestEnablingIsTheRunsOwnConfirmationAndNothingStandsInForIt` | a billing confirmation in a rig |
| 3.92 | `TestEnableOfferedOnlyWhenTheQuotaProjectIsTheProject` | the same |
| 3.69 | `TestNothingIsEnabledWithoutAnAnswer` | the same |
| 3.56 | `TestPickerStoresNothing` | the same |

The waits worth naming: `TestNoRealGCSFromTests` 20.0 s, `TestWaitPassesOverTheSnapshotAReconnectOpensWith` 4.0 s, `TestWatchChildDiesBySIGPIPEWhenItsReaderGoesAway` 2.2 s, `TestPtyFirstRunPrompts` 1.5 s. In the tree, `TestSignalsLeaveMain` 8.1 s is the largest.

## Is the build cache warm at run start?

The image bakes `go mod download && go build ./...` (`images/catalog/go/Dockerfile`, the workflow's own setup verb; there is no `image.setup` in `fugaro.yaml` any more, and the base image sets no `GOCACHE`). So at run start the cache is warm for **everything a build needs and nothing a test needs**:

| | packages |
| --- | --- |
| `go build ./...` bakes | 972 |
| the verify step's `go test` needs | 1313 |
| the bake never compiled | 342 (this repository's own test variants, `testing`, `golang.org/x/text`, `jsonschema`) |

That gap is what the step pays 157.8 s (tree) and 41.4 s (cli) for. Warm, the same link is **4.8 s** — `go test -c ./internal/cli` produces a 137 MB binary in under five seconds once its objects are cached. Cold it does not finish at any parallelism in this container: `compile` is killed after 95 s at `-p=6`, 102 s at `-p=2` and 183 s at `-p=1`, with one `compile` process peaking at 2872 MiB and 820 MiB of cache written into the container's memory-backed disk by then.

## The options, priced

Time saved is against the invocation it applies to — the step's 707.5 s wall, which is the tree's, or the cli invocation's 563.3 s where the option is inside that package. "Coverage given up" is per PR, against the 7166 cli tests and 9073 tree tests.

| option | time saved | coverage given up | a failure it would not catch |
| --- | --- | --- | --- |
| (a) inject the clock into the tests that wait | ~12 s today: that is the tree's waits inside `scripts` (12.2 s), the step's critical path. The cli's 36 s sit in an invocation that is not the critical path and start to count only once the tree is under 563 s | none | a product deadline that regressed, if the test now injects a clock that never fires — keep one test per real deadline |
| (b) run only the affected packages (`go list -deps`) | the tree's longest package falls from 374 s to 66 s at the median, and 99 of the last 100 merged PRs would run no package over 300 s; the invocation's wall (707.5 s, 157.8 s of it build) follows that path down, so the step lands near 400 s | every package outside the changed packages' closure, 58% of the tree's test time at the median | a cross-PR interaction: package A changes what package B's tests assert, and the PR touches only A. The three red mains of 2026-11-16 were that shape |
| (c) run only the tests of the files a change touches, plus the Docs filter, writer conformance and census | ~500 s of the cli invocation's 563 s: the median PR would run 709 of 7167 tests (9.9%) and 65 s of 634 s. It does not move the step's wall until the tree is under 563 s | everything else in `internal/cli` | the same shape inside one package: `internal/cli`'s tests are end-to-end over the whole command tree, so a change to `internal/config` that one command's test asserts is not caught by that command's file |
| (d) bake a warm *test* build cache into the image | most of 157.8 s (tree) + 41.4 s (cli), less what the PR's own packages must recompile | none | none: the same tests run. It is the one option that removes work instead of coverage |
| (e) split `internal/cli` into packages | none by itself. It is what would let (b) and (c) work at package granularity and let `-timeout` and `-p` apply per package | none | the cuts are the cycles that hold the package together, so a split can leave behaviour asserted only through a narrower surface |
| (f) a larger container | none by itself; it removes the failure that ends runs rather than shortening it | none | none |

**On (b)'s saving.** A Go-import rule alone would skip `internal/cli` for **21 of the last 100 merged PRs** (`git log` on `main`, each PR's changed files against the package's test-import closure). Adding the paths the cli tests read — `docs/`, `website/`, `schemas/`, `console/`, `plugin/`, `scripts/`, `images/`, `deploy/`, `mobile/`, `shared/`, `ee/`, `internal/`, `.github/`, `go.mod`, `go.sum`, `fugaro.yaml`, `README.md` — skips it for **0 of 100**. The 21% is a real saving and it is exactly the class of change the docs, census and writer-conformance tests exist for.

**On (c)'s saving.** The always-run set is 689 tests and 64.2 s of the 634 s on its own, 46.2 s of that in `TestWriterConformanceTheOwnerWritesTheKey` alone. That test's cost is the registry's size, so (c) is also where that test would become affordable to keep honest — today it is 7% of the package for one table.

**On (e)'s size.** 287 non-test files and 613 test files, all `package cli`. Grouping files by the identifier prefix they share gives 101 areas and 730 edges between them, and those edges form **one strongly connected component of 86 areas** — there is no seam that does not cut a cycle. 209 helpers are called from three or more files; `userErr` alone is reached from 181 files across 89 areas; `root.go`'s `AddCommand` list names about 46 constructors. Priced from the imports only; no work was done.

**On (f).** `resources.memory: 8Gi` and a 7663 MiB peak is not headroom, it is a coin toss that came up heads on a warm cache; with a colder one the killed compile fails the package and the step. On Cloud Run the writable layer is memory, so the Go build cache written during a run is charged to the same 8 GiB the compilers use — a bigger limit buys cache room as well as compiler room.

## Recommended order

1. **(f) more memory.** One line in `fugaro.yaml`, no coverage lost, and it is the only option that addresses the failure that *ends* runs.
2. **(d) bake the test build.** The largest saving that costs no coverage, and it is invisible to every rule that reads "the tests pass".
3. **(b) with (c) inside `internal/cli`.** One idea at two granularities, and the two that change what a run's own "tests pass on the final commit" means — see below. It is also the pair with no pre-merge net: CI runs on pushes to `main` only, so a PR judged by a subset is checked against the whole tree *after* it lands, which is how the red mains of 2026-11-16 were found.
4. **(a) the waits.** ~12 s, no coverage, a dozen tests.
5. **(e) the split.** Only if (b) and (c) prove too coarse; the largest change of the six and the least saving of its own.

## What this changes about the landing rule

The landing rule refuses to land a pull request whose final commit has failing tests, and the tests it means are the ones the run's own verify step ran. Every option above except (a), (d), (e) and (f) — that is, the two that select tests, (b) and (c) — changes *which* tests that is — so a green verify on a final commit would stop meaning "this tree's tests pass" and start meaning "the tests this PR was judged by pass". That is a different sentence, and it is the owner's to say, not this measurement's.
