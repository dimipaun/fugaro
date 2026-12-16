# Command logs: implementation plan

Builds [spec.md](spec.md) as amended by [reconciliation.md](reconciliation.md). Nothing is implemented. **No task is approved**: each needs the owner's explicit go.

Shaped by D4310 (every command logs, except a closed no-log set), D4311 (`--json` and console polls too), D4312 (the no-log set), the resolutions D4313–D4316, and findings F17–F23 from the first review round.

## Conventions

- `CLAUDE.md`, `.claude/rules/tests.md`. A new or changed test file in `internal/cli` carries its `//fugaro:labels` (`docs/test-labels/map.json`).
- Hermetic tests: `t.TempDir()` as `XDG_STATE_HOME`, no home directory, no network. No secret-shaped literal in a test: build a token shape at run time the way `internal/redact`'s tests do.
- A log never fails a command and never changes its exit code (D1352's rule, kept).
- **Always:** run the targeted tests named in the task, `gofmt -l .`, `go vet ./internal/cli/ ./internal/report/ ./internal/cmdlog/ ./cmd/fugaro/`. **Ask first:** any change to the log's directory, name rule, modes or retention. **Never:** log stdin; write a log from a hidden command or inside a job; add a confirmation.

## Global constraints and review focus

| Constraint | Pinned by |
| --- | --- |
| A terminal stays a terminal behind the tee: colour, spinner, update nag, doctor screen | T1 |
| The no-log set never opens a log: hidden commands, `git-credential`, `pair`, `troubleshoot`, the live screens and flags, cobra's own commands | T2, T3a |
| A token shape in argv or output reaches the log as `[redacted]` (`report.Redacted`) | T3a |
| A converge's held values stay out of the log (F18) | T3b |
| One file per invocation; a reporter run writes each line once and keeps its exit line (F17) | T3b |
| `claude setup-token` keeps its terminal and never writes into a log (F19) | T3b |
| No log on a job platform | T3a |
| `# exit N` is the last line; a failed read is what `troubleshoot` takes with no ID | T3a, I1 |

## Slice A: the log for every command

### C1: the log's header and closing line
- Acceptance: `report.InvocationHeader(version string, argv []string, cwd, project string) string` returns the four `# ` lines of D4314 (`project` empty becomes `-`); `report.ExitLine(code int) string` returns `# exit N`; `report.ParseExitLine(line string) (int, bool)` reads it back and refuses anything else, the header's lines included. Pure functions, no I/O, no redaction (the caller redacts argv).
- Files: `internal/report/invocation.go` (new), `internal/report/invocation_test.go` (new).
- Interfaces: produces the three functions; consumed by T3a, T5 and I1.
- Tests: `TestInvocationHeaderLines`, `TestExitLineRoundTrips`, `TestParseExitLineRefusesOtherLines`.
- Command: `go test ./internal/report/ -run 'TestInvocationHeader|TestExitLine|TestParseExitLine' -count=1`
- Red step: `TestParseExitLineRefusesOtherLines` fails against a first `ParseExitLine` that only trims the `# exit ` prefix (it takes `# exit code` as 0).
- Depends on: none.
- Commit: `report: the command log's header and exit line`
- Reviewer tier: opus (T3a, its strictest consumer, is).

### T1: a tee that stays a terminal
- Acceptance: `termTee` wraps any writer and a sink and writes to both; `outputFile(w io.Writer) (*os.File, bool)` returns the `*os.File` itself or the one under a `termTee`; the five output-side checks (F5) call it. A terminal behind the tee is still a terminal; a pipe or a `bytes.Buffer` behind it is not.
- Files: `internal/cli/termtee.go` (new), `internal/cli/termtee_test.go` (new), and one line each in `internal/cli/initsecrets.go`, `internal/cli/pair.go`, `internal/cli/report_flags.go`, `internal/cli/runs.go`, `internal/cli/updatewarn.go`. Seven files, five of them a one-line change.
- Interfaces: produces `termTee`, `newTermTee`, `outputFile`; consumed by T3a and T3b.
- Tests: `TestTermTeeWritesBoth`, `TestOutputFileSeesThroughTheTee`, `TestWriterIsTerminalThroughTheTee`.
- Command: `go test ./internal/cli/ -run 'TestTermTee|TestOutputFile|TestWriterIsTerminalThroughTheTee' -count=1`
- Red step: `TestWriterIsTerminalThroughTheTee` fails while `writerIsTerminal` still asserts `*os.File` directly.
- Depends on: none.
- Commit: `cli: a tee that keeps the terminal it writes to`
- Reviewer tier: standard.

### T2: the no-log set
- Acceptance: `report_exempt.go` holds `noLogCommands map[string]string` (every hidden command, F9; `git-credential`, `pair`, `troubleshoot`, `watch`, `orchestrator run`, `mailbox`; cobra's `completion`, `help`, `__complete`) and `noLogFlags map[string]string` (`runs ls` with `--watch`, `logs` with `--follow`), one reason each. The census test fails a hidden command missing from the set and an entry naming no command or flag in the tree; cobra's three are checked by name, since a static walk does not see them.
- Files: `internal/cli/report_exempt.go`, `internal/cli/report_census_test.go`.
- Interfaces: produces the two maps, keyed like the census (command path without `fugaro `); consumed by T3a.
- Tests: `TestEveryHiddenCommandIsInTheNoLogSet`, `TestNoLogSetNamesRealCommands`, `TestNoLogFlagsNameRealFlags`.
- Command: `go test ./internal/cli/ -run 'TestEveryHiddenCommandIsInTheNoLogSet|TestNoLogSetNamesRealCommands|TestNoLogFlagsNameRealFlags|TestEveryCommandIsOnTheReporterOrExempt' -count=1`
- Red step: `TestEveryHiddenCommandIsInTheNoLogSet` fails before the map exists.
- Depends on: none.
- Commit: `cli: the commands that never write a log, and why`
- Reviewer tier: opus (it decides which output reaches disk).

### T3a: every command that is not on the reporter writes a log
- Acceptance: `cli.OpenInvocationLog(root, args)`, called by `cmd/fugaro/main.go` before `ExecuteContextC`, resolves the command with `root.Find(args)` and opens nothing for the root itself, an unresolved command, the no-log set, a no-log flag, a command on the reporter (until T3b) or when `backend.OnPlatform(os.Getenv)` is true. Otherwise it opens `report.OpenLog(<command path, dashes>)` with a sink that redacts each line (exact values it holds, then `internal/redact`'s pattern pass, spelled `report.Redacted`), writes `report.InvocationHeader` with argv redacted the same way, and sets the root's out and err to `termTee`s. `main.go` then prints the failure line and the update nag through the tee, writes `report.ExitLine(cli.ExitCode(err))` last and closes the log. A flag error and an `Args` refusal are logged. `TestEveryMutatingCommandWritesALog`'s "nothing else in the package opens a log" learns the one new call. The PR settles U1 and U2.
- Files: `internal/cli/invocation_log.go` (new), `internal/cli/invocation_log_test.go` (new), `cmd/fugaro/main.go`, `internal/cli/report_census_test.go`, `internal/cli/report_json_test.go` (`TestJSONReadsWriteNoLog` becomes `TestJSONReadsWriteALog`).
- Interfaces: consumes C1, T1, T2; produces `OpenInvocationLog` and its sink.
- Tests: `TestAReadWritesALogWithHeaderAndExit`, `TestJSONReadsWriteALog`, `TestAnArgsRefusalWritesALogWithExitOne`, `TestNoLogSetCommandWritesNoLog`, `TestNoLogFlagWritesNoLog`, `TestNoLogOnAJobPlatform`, `TestTokenInArgvAndOutputIsRedacted`, `TestExitLineIsLastAfterTheNag`, `TestLogFailureNeverChangesTheExitCode`, plus `TestEveryMutatingCommandWritesALog`.
- Command: `GOFLAGS=-p=2 go test ./internal/cli/ -run 'TestAReadWritesALog|TestJSONReadsWriteALog|TestAnArgsRefusalWritesALog|TestNoLogSetCommandWritesNoLog|TestNoLogFlagWritesNoLog|TestNoLogOnAJobPlatform|TestTokenInArgvAndOutputIsRedacted|TestExitLineIsLastAfterTheNag|TestLogFailureNeverChangesTheExitCode|TestEveryMutatingCommandWritesALog' -count=1 && go build ./cmd/fugaro/`
- Red step: `TestAReadWritesALogWithHeaderAndExit` fails (no file under `fugaro/logs` after `project policy show`).
- Depends on: C1 (calls its functions), T1 (sets the tee), T2 (reads the set, and both edit `report_census_test.go`).
- Commit: `cli: every command writes a log, reads included (D4310)`
- Reviewer tier: opus with a mandatory independent review (a new file that receives every command's output; a mutation check on the no-log gate and the redaction).

### T3b: reporter commands join the root log
- Acceptance: `OpenInvocationLog` stops skipping reporter commands. `openReporter` takes the root's sink when there is one: through a view whose `Close` only flushes (F17), adding the command's own exact-value source to the sink (F18), and writing the screen through the raw writers, so a reporter run gives one file with each line once and the root still writes its failure and exit lines. `runClaudeLoginBinary` gives the child `outputFile(out)`, never the tee (F19). A refused reporter command now logs its refusal.
- Files: `internal/report/logsink.go` (`AddSecrets`, the non-closing view), `internal/cli/invocation_log.go`, `internal/cli/report_flags.go`, `internal/cli/accounts_add_login.go`, `internal/cli/report_run_test.go` (`TestARefusedCommandKeepsNoLog` becomes `TestARefusedCommandLogsItsRefusal`), `internal/cli/family_report_test.go` (the same for `TestARefusedFamilyCommandKeepsNoLogAndNoStep`).
- Interfaces: consumes T3a, T1.
- Tests: `TestReporterRunWritesOneLogEachLineOnce`, `TestReporterRunKeepsItsExitLine`, `TestConvergeHeldValueNeverReachesTheRootLog`, `TestClaudeLoginChildGetsTheTerminal`, `TestARefusedCommandLogsItsRefusal`, `TestARefusedFamilyCommandLogsItsRefusal`, plus `TestAccountsAddLogHoldsNoValueTheRunRead`, `TestCredsCommandsNeverLogAValue`, `TestCredsCommandsNeverLogTheConsumerKey`.
- Command: `GOFLAGS=-p=2 go test ./internal/cli/ ./internal/report/ -run 'TestReporterRunWritesOneLog|TestReporterRunKeepsItsExitLine|TestConvergeHeldValueNeverReachesTheRootLog|TestClaudeLoginChildGetsTheTerminal|TestARefusedCommandLogsItsRefusal|TestARefusedFamilyCommandLogsItsRefusal|TestAccountsAddLogHoldsNoValueTheRunRead|TestCredsCommandsNeverLog|TestSink' -count=1`
- Red step: `TestReporterRunKeepsItsExitLine` fails while the reporter closes the root's sink.
- Depends on: T3a (the root sink it reuses, and both edit `invocation_log.go`).
- Commit: `cli: a reporter run writes into the invocation's one log`
- Reviewer tier: opus with a mandatory independent review (redaction of a converge's held values; a child that prints a token).

### T5: `cmdlog` reads the exit line
- Acceptance: `cmdlog.Latest(getenv, true)` counts a log whose last line `report.ParseExitLine` reads as non-zero as failed, beside the reporter's closing lines; a log ending `# exit 0` is not failed.
- Files: `internal/cmdlog/cmdlog.go`, `internal/cmdlog/cmdlog_test.go`.
- Interfaces: consumes C1.
- Tests: `TestLatestTakesANonZeroExitLine`, `TestLatestSkipsExitZero`, plus `TestLatestReadsTheWritersClosingLine`.
- Command: `go test ./internal/cmdlog/ -run 'TestLatest' -count=1`
- Red step: `TestLatestTakesANonZeroExitLine` fails while only `Failed in`/`Left for you in` count.
- Depends on: C1 (the line's format). Not on T3a: it reads a file the test writes with C1's function.
- Commit: `cmdlog: a non-zero exit line is a failed run`
- Reviewer tier: standard.

### I1: a failed read is what `troubleshoot` takes
- Acceptance: through `OpenInvocationLog` and the real root, a read that fails leaves a log ending `# exit 1`, and `cmdlog.Latest(getenv, true)` returns its ID.
- Files: `internal/cli/invocation_troubleshoot_test.go` (new).
- Tests: `TestTroubleshootTakesAFailedRead`.
- Command: `go test ./internal/cli/ -run 'TestTroubleshootTakesAFailedRead' -count=1`
- Red step: with T5's exit-line clause removed (a mutation), the test fails.
- Depends on: C1, T3a, T5.
- Commit: `cli: a failed read's log is the one troubleshoot takes`
- Reviewer tier: standard.

### T7: Check 310's G7 reads the new rule
- Acceptance: `scripts/live-checks/check310.sh`'s G7 asserts that `fugaro doctor --json` files one log with the header and `# exit 0`, not that it files none; its sibling test drives the new assertion against its fake `fugaro`; the Check 310 row and section in `docs/gcp-live-checklist.md` say so and record that the change was not run live. Re-running Check 310 is the owner's; no agent runs any step of it.
- Files: `scripts/live-checks/check310.sh`, `scripts/live-checks/check310_test.sh`, `docs/gcp-live-checklist.md`.
- Tests: `bash scripts/live-checks/check310_test.sh`.
- Command: `bash scripts/live-checks/check310_test.sh && go test ./internal/cli/ -run Docs -count=1`
- Red step: the sibling test's G7 case fails against a fake `fugaro` that files a log, before the script changes.
- Depends on: T3a (the behaviour G7 reads).
- Commit: `check310: G7 expects a read to file its log (D4310)`
- Reviewer tier: standard.
- Owner-run: optional, `bash scripts/live-checks/check310.sh` after the release that ships T3a.

### T6: the documents and the skill
- Acceptance: `docs/design/v1.md`'s "**The log.**" paragraph says every command logs except the no-log set, `--json` and polls included, with the header and `# exit N`; its pinned sentences in `docs_cli_output_test.go` move with it; D1352's row in `docs/cli-output-console-graph/reconciliation.md` gets a dated note "reads: superseded by D4310 (docs/command-logs)"; `logKeepPerCommand`'s comment in `internal/report/logsink.go` loses "they write no log at all", and `reporterOpener`'s comment in `internal/cli/report_flags.go` loses "a refusal … keeps no log"; `plugin/skills/working/SKILL.md` gets one sentence: to check a command's output, read the newest `<state>/fugaro/logs/<command>-*.log` and its `# exit` line instead of running it again.
- Files: `docs/design/v1.md`, `internal/cli/docs_cli_output_test.go`, `docs/cli-output-console-graph/reconciliation.md`, `internal/report/logsink.go`, `internal/cli/report_flags.go`, `plugin/skills/working/SKILL.md`. Six files, two of them a comment.
- Tests: `go test ./internal/cli/ -run Docs`, the plugin tests.
- Command: `go test ./internal/cli/ -run Docs -count=1 && go test ./plugin/ -count=1`
- Red step: the pinned v1.md sentence test fails after the paragraph changes and before the test does.
- Depends on: T3b (the documents describe what it ships, and both edit `logsink.go` and `report_flags.go`).
- Commit: `docs: every command keeps a log (D4310)`
- Reviewer tier: opus (a plugin skill).

## Parallel execution

| Level | Tasks |
| --- | --- |
| 0 | C1, T1, T2 |
| 1 | T3a, T5 |
| 2 | T3b, I1, T7 |
| 3 | T6 |

Critical path, as `fugaro plan graph` reads it: C1 (or T1, T2) → T3a → T3b → T6, four levels.

The contract-first pass is on for this repository (`planning.decoupling` true; rigor `pro`).

**Edges kept:** T3a needs C1, T1 and T2 (it calls their code; it shares a file with T2); T3b needs T3a (it reuses the root sink and edits the same file); T5 needs C1 (it calls `ParseExitLine`); I1 needs T3a and T5 (it is the wiring test); T7 needs T3a (G7 reads its behaviour); T6 needs T3b (documents describe shipped behaviour; shared files).

**Edge removed without a contract:** T5 needed T3a only for the exit line's format. Because T3a also calls that format, it is not a stub but a small real task, C1, that both sides need; T5 then runs beside T3a and I1 joins them. The graph records no decoupling entry: no contract, no stub. Without C1, T5 and I1 would trail T3a by a level each.

### Shared files

| File | Tasks (level) |
| --- | --- |
| `internal/cli/report_flags.go` | T1 (0), T3b (2), T6 (3) |
| `internal/cli/report_census_test.go` | T2 (0), T3a (1) |
| `internal/cli/invocation_log.go` | T3a (1), T3b (2) |
| `internal/report/logsink.go` | T3b (2), T6 (3) |

No level holds two writers of one file.

## Considered and declined

- Migrating the ~90 hand-printing writers to the reporter (D4316): separate work the census already names.
- A size cap per log: retention bounds the count, and the two unbounded streams (`runs ls --watch`, `logs --follow`) are in the no-log set (F22).
- An exit line after a panic or a second signal (F21): such a log stays "not known to have failed", as today.
- Printing the log path in `PrintFailure` for every failed command: not asked; the `# exit` line and `troubleshoot` cover it.
- A console marker to skip poll logs (D4311).

## Checks

No new check; Checks 1280–1289 stay reserved. T7 updates Check 310's G7, which the owner may re-run.

## After deploy

Nothing. No operator step; the next release's notes say commands now keep a log.
