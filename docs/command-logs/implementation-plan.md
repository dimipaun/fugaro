# Command logs: implementation plan

Builds [spec.md](spec.md) as amended by [reconciliation.md](reconciliation.md). Nothing is implemented. **No task is approved**: each needs the owner's explicit go.

Shaped by D4310 (every command logs, except a closed no-log set), D4311 (`--json` and console polls too), D4312 (the no-log set), and the resolutions D4313–D4316.

## Conventions

- `CLAUDE.md`, `.claude/rules/tests.md`. A new or changed test file in `internal/cli` carries its `//fugaro:labels` (`docs/test-labels/map.json`).
- Hermetic tests: `t.TempDir()` as `XDG_STATE_HOME`, no home directory, no network. No secret-shaped literal in a test: build a token shape at run time the way `internal/redact`'s tests do.
- A log never fails a command and never changes its exit code (D1352's rule, kept).
- **Always:** run the targeted tests named in the task, `gofmt -l .`, `go vet ./internal/cli/ ./internal/report/ ./internal/cmdlog/ ./cmd/fugaro/`. **Ask first:** any change to the log's directory, name rule, modes or retention. **Never:** log stdin; write a log from a hidden command or inside a job; add a confirmation.

## Global constraints and review focus

| Constraint | Pinned by |
| --- | --- |
| A terminal stays a terminal behind the tee: colour, spinner, update nag, doctor screen | T1 |
| A hidden command, `git-credential`, `pair` and the live screens never open a log | T2, T3 |
| A token shape in argv or output reaches the log as `[REDACTED]` | T3 |
| One file per invocation; a reporter run writes each line once | T3 |
| No log inside a job | T3 |
| A failed read is what `troubleshoot` takes with no ID | I1 |

## Slice A: the log for every command

### C1: the log's header and closing line
- Acceptance: `report.InvocationHeader(version string, argv []string, cwd, project string) string` returns the four `# ` lines of D4314 (`project` empty becomes `-`); `report.ExitLine(code int) string` returns `# exit N`; `report.ParseExitLine(line string) (int, bool)` reads it back and refuses anything else. Pure functions, no I/O, no redaction (the caller redacts argv).
- Files: `internal/report/invocation.go` (new), `internal/report/invocation_test.go` (new).
- Interfaces: produces the three functions; consumed by T3 and T5.
- Tests: `TestInvocationHeaderLines`, `TestExitLineRoundTrips`, `TestParseExitLineRefusesOtherLines`.
- Command: `go test ./internal/report/ -run 'TestInvocationHeader|TestExitLine|TestParseExitLine' -count=1`
- Red step: the tests fail to compile before the file exists.
- Depends on: none.
- Commit: `report: the command log's header and exit line`
- Reviewer tier: opus (T3, its strictest consumer, is).

### T1: a tee that stays a terminal
- Acceptance: `termTee` wraps an `*os.File` and a sink, writes to both, and exposes the file; a helper `outputFile(w io.Writer) (*os.File, bool)` sees through it; the five output-side checks (F5) use the helper. A terminal behind the tee is still a terminal; a pipe is still a pipe.
- Files: `internal/cli/termtee.go` (new), `internal/cli/termtee_test.go` (new), `internal/cli/initsecrets.go`, `internal/cli/pair.go`, `internal/cli/report_flags.go`, `internal/cli/runs.go`, `internal/cli/updatewarn.go` (one line each in the last five).
- Interfaces: produces `termTee`, `newTermTee`, `outputFile`; consumed by T3.
- Tests: `TestTermTeeWritesBoth`, `TestOutputFileSeesThroughTheTee`, `TestWriterIsTerminalThroughTheTee`.
- Command: `go test ./internal/cli/ -run 'TestTermTee|TestOutputFile|TestWriterIsTerminalThroughTheTee' -count=1`
- Red step: `TestWriterIsTerminalThroughTheTee` fails while `writerIsTerminal` still asserts `*os.File` directly.
- Depends on: none.
- Commit: `cli: a tee that keeps the terminal it writes to`
- Reviewer tier: standard.

### T2: the no-log set
- Acceptance: `report_exempt.go` holds `noLogCommands map[string]string`, one reason each: every hidden command (F9), `git-credential`, `pair`, `watch`, `orchestrator run`, `mailbox`. The census test fails a hidden command missing from it and an entry naming no command in the tree.
- Files: `internal/cli/report_exempt.go`, `internal/cli/report_census_test.go`.
- Interfaces: produces `noLogCommands`, keyed like the census (command path without `fugaro `); consumed by T3.
- Tests: `TestEveryHiddenCommandIsInTheNoLogSet`, `TestNoLogSetNamesRealCommands`.
- Command: `go test ./internal/cli/ -run 'TestEveryHiddenCommandIsInTheNoLogSet|TestNoLogSetNamesRealCommands|TestEveryCommandIsOnTheReporterOrExempt' -count=1`
- Red step: `TestEveryHiddenCommandIsInTheNoLogSet` fails before the map exists.
- Depends on: none.
- Commit: `cli: the commands that never write a log, and why`
- Reviewer tier: opus (it decides which output reaches disk).

### T3: the root opens one log per invocation
- Acceptance: in `PersistentPreRunE`, unless the command is in `noLogCommands` or `FUGARO_RUN` or `CLOUD_RUN_EXECUTION` is set, the root opens `report.OpenLog(<command path, dashes>)` with a sink that passes every line through `redact.Text`, writes `report.InvocationHeader` with argv redacted the same way, and sets the command's out and err to `termTee`s. `openReporter` reuses that sink and writes the screen through the raw files (D4313), so a reporter run gives one file with each line once. `main.go` prints the failure line through the tee, writes `report.ExitLine(cli.ExitCode(err))` and closes the log before exit. `TestEveryMutatingCommandWritesALog`'s "nothing else in the package opens a log" learns the root's one call. Settles U1 and U2 in the PR.
- Files: `internal/cli/invocation_log.go` (new), `internal/cli/invocation_log_test.go` (new), `internal/cli/root.go`, `cmd/fugaro/main.go`, `internal/cli/report_flags.go`, `internal/cli/report_census_test.go`.
- Interfaces: consumes C1, T1, T2; produces the log every command writes.
- Tests: `TestAReadWritesALogWithHeaderAndExit`, `TestAJSONReadWritesALog`, `TestARefusalWritesALogWithExitOne`, `TestNoLogSetCommandWritesNoLog`, `TestNoLogInsideAJob`, `TestReporterRunWritesOneLogEachLineOnce`, `TestTokenInArgvAndOutputIsRedacted`, `TestLogFailureNeverChangesTheExitCode`, plus `TestEveryMutatingCommandWritesALog`.
- Command: `GOFLAGS=-p=2 go test ./internal/cli/ -run 'TestAReadWritesALog|TestAJSONReadWritesALog|TestARefusalWritesALog|TestNoLogSetCommandWritesNoLog|TestNoLogInsideAJob|TestReporterRunWritesOneLog|TestTokenInArgvAndOutputIsRedacted|TestLogFailureNeverChangesTheExitCode|TestEveryMutatingCommandWritesALog' -count=1 && go build ./cmd/fugaro/`
- Red step: `TestAReadWritesALogWithHeaderAndExit` fails (no file under `fugaro/logs` after `project policy show`).
- Depends on: C1 (calls its functions), T1 (needs the tee, and both edit `report_flags.go`), T2 (reads the set, and both edit `report_census_test.go`).
- Commit: `cli: every command writes a log, reads included (D4310)`
- Reviewer tier: opus with a mandatory independent review (a new file that receives every command's output; a mutation check on the no-log gate and the redaction).

### T5: `cmdlog` reads the exit line
- Acceptance: `cmdlog.Latest(getenv, true)` counts a log whose last line `report.ParseExitLine` reads as non-zero as failed, beside the reporter's closing lines; a log ending `# exit 0` is not failed.
- Files: `internal/cmdlog/cmdlog.go`, `internal/cmdlog/cmdlog_test.go`.
- Interfaces: consumes C1.
- Tests: `TestLatestTakesANonZeroExitLine`, `TestLatestSkipsExitZero`, plus `TestLatestReadsTheWritersClosingLine`.
- Command: `go test ./internal/cmdlog/ -run 'TestLatest' -count=1`
- Red step: `TestLatestTakesANonZeroExitLine` fails while only `Failed in`/`Left for you in` count.
- Depends on: C1 (the line's format). Not on T3: it reads a file the test writes with C1's function.
- Commit: `cmdlog: a non-zero exit line is a failed run`
- Reviewer tier: standard.

### I1: a failed read is what `troubleshoot` takes
- Acceptance: through the real root, a read that fails leaves a log ending `# exit 1`, and `cmdlog.Latest(getenv, true)` returns its ID.
- Files: `internal/cli/invocation_troubleshoot_test.go` (new).
- Tests: `TestTroubleshootTakesAFailedRead`.
- Command: `go test ./internal/cli/ -run 'TestTroubleshootTakesAFailedRead' -count=1`
- Red step: fails on a tree without T5 (the read's log is skipped).
- Depends on: C1, T3, T5.
- Commit: `cli: a failed read's log is the one troubleshoot takes`
- Reviewer tier: standard.

### T6: the documents and the skill
- Acceptance: `docs/design/v1.md`'s "**The log.**" paragraph says every command logs except the no-log set, `--json` and polls included, with the header and `# exit N`; its pinned sentences in `docs_cli_output_test.go` move with it; D1352's row in `docs/cli-output-console-graph/reconciliation.md` gets a dated note "reads: superseded by D4310 (docs/command-logs)"; `logKeepPerCommand`'s comment in `internal/report/logsink.go` loses "they write no log at all"; `plugin/skills/working/SKILL.md` gets one sentence: read the newest `<state>/fugaro/logs/<command>-*.log` to check a command's output and its `# exit` line instead of running it again.
- Files: `docs/design/v1.md`, `internal/cli/docs_cli_output_test.go`, `docs/cli-output-console-graph/reconciliation.md`, `internal/report/logsink.go`, `plugin/skills/working/SKILL.md`.
- Tests: `go test ./internal/cli/ -run Docs`, the plugin tests.
- Command: `go test ./internal/cli/ -run Docs -count=1 && go test ./plugin/... -count=1`
- Red step: the pinned v1.md sentence test fails after the paragraph changes and before the test does.
- Depends on: T3 (the documents describe what it ships).
- Commit: `docs: every command keeps a log (D4310)`
- Reviewer tier: opus (a plugin skill).

## Parallel execution

| Level | Tasks |
| --- | --- |
| 0 | C1, T1, T2 |
| 1 | T3, T5 |
| 2 | I1, T6 |

Critical path, as `fugaro plan graph` reads it: C1 → T3 → I1 (three levels; T1 → T3 → T6 and T2 → T3 → T6 are as long).

The contract-first pass is on for this repository (`planning.decoupling` true; rigor `pro`).

**Edges kept:** T3 needs T1 and T2 (it calls their code, and shares a file with each); T3 and T5 need C1 (they call its functions); T6 needs T3 (the documents describe shipped behaviour); I1 needs T3 and T5 (it is the wiring test).

**Edge removed without a contract:** T5 needed T3 only for the exit line's format. Because T3 also calls that format, it is not a stub but a small real task, C1, that both sides need; T5 then runs beside T3 and I1 joins them. The graph therefore records no decoupling entry: no contract, no stub. Without C1 the path would be T1 → T3 → T5 → I1, four levels; with it, three.

### Shared files

| File | Tasks (level) |
| --- | --- |
| `internal/cli/report_flags.go` | T1 (0), T3 (1) |
| `internal/cli/report_census_test.go` | T2 (0), T3 (1) |
| `internal/report/invocation.go`, `logsink.go` | C1 (0, new file), T6 (2, `logsink.go` comment) |

No level holds two writers of one file.

## Considered and declined

- Migrating the ~90 hand-printing writers to the reporter (D4316): separate work the census already names.
- A size cap per log: retention bounds the count; no command's output was found to need one.
- Printing the log path in `PrintFailure` for every failed command: not asked; the `# exit` line and `troubleshoot` cover it.
- A console marker to skip poll logs (D4311).

## Checks

None. Everything is hermetic. Checks 1280–1289 stay reserved.

## After deploy

Nothing. No operator step; the next release's notes say commands now keep a log.
