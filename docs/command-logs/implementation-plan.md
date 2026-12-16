# Command logs: implementation plan

Builds [spec.md](spec.md) as amended by [reconciliation.md](reconciliation.md). Nothing is implemented. **No task is approved**: each needs the owner's explicit go.

Shaped by D4320 (every command logs, except a closed no-log set), D4321 (`--json` and console polls too), D4322 (the no-log set), D4327 (commands with their own reporter log keep it), and the resolutions D4323–D4326.

## Conventions

- `CLAUDE.md`, `.claude/rules/tests.md`. A new or changed test file in `internal/cli` carries its `//fugaro:labels` (`docs/test-labels/map.json`).
- Hermetic tests: `t.TempDir()` as `XDG_STATE_HOME`, no home directory, no network. No secret-shaped literal in a test: build a token shape at run time the way `internal/redact`'s tests do.
- A log never fails a command and never changes its exit code (D1352's rule, kept).
- **Always:** run the targeted tests named in the task, `gofmt -l .`, `go vet ./internal/cli/ ./internal/report/ ./internal/cmdlog/ ./cmd/fugaro/`. **Ask first:** any change to the log's directory, name rule, modes or retention. **Never:** log stdin; write a log from a hidden command or inside a job; add a confirmation.

## Global constraints and review focus

| Constraint | Pinned by |
| --- | --- |
| A terminal stays a terminal behind the tee: colour, spinner, update nag, doctor screen | T1 |
| The no-log set never opens a log: hidden commands, `git-credential`, `pair`, `troubleshoot`, the live screens, `runs ls --watch`, `logs --follow` | T2, T3 |
| A command with its own reporter log gets no second file | T2, T3 |
| A token shape in argv or output, and a PEM key block, never reach the log | T3 |
| A secret read from stdin never reaches the log | T3 |
| No log on a job platform | T3 |
| `# exit N` is the last line; a failed read is what `troubleshoot` takes with no ID | T3, I1 |
| `claude setup-token` and `verify`'s children keep their terminal and write nothing into a log | T8 |

## Slice A: the log for every command

### C1: the log's header and closing line
- Acceptance: `report.InvocationHeader(version string, argv []string, cwd, project string) string` returns the four `# ` lines of D4324 (`project` empty becomes `-`); `report.ExitLine(code int) string` returns `# exit N`; `report.ParseExitLine(line string) (int, bool)` reads it back and refuses anything else, the header's lines included. Pure functions, no I/O, no redaction (the caller redacts argv).
- Files: `internal/report/invocation.go` (new), `internal/report/invocation_test.go` (new).
- Interfaces: produces the three functions; consumed by T3, T5 and I1.
- Tests: `TestInvocationHeaderLines`, `TestExitLineRoundTrips`, `TestParseExitLineRefusesOtherLines`.
- Command: `go test ./internal/report/ -run 'TestInvocationHeader|TestExitLine|TestParseExitLine' -count=1`
- Red step: `TestParseExitLineRefusesOtherLines` fails against a first `ParseExitLine` that only trims the `# exit ` prefix (it reads `# exit code` as 0).
- Depends on: none.
- Commit: `report: the command log's header and exit line`
- Reviewer tier: opus (T3, its strictest consumer, is).

### T1: a tee that stays a terminal
- Acceptance: `termTee` wraps any writer and a sink and writes to both; `outputFile(w io.Writer) (*os.File, bool)` returns the `*os.File` itself or the one under a `termTee`; the five output-side checks (F5) call it. A terminal behind the tee is still a terminal; a pipe or a `bytes.Buffer` behind it is not.
- Files: `internal/cli/termtee.go` (new), `internal/cli/termtee_test.go` (new), and one line each in `internal/cli/initsecrets.go`, `internal/cli/pair.go`, `internal/cli/report_flags.go`, `internal/cli/runs.go`, `internal/cli/updatewarn.go`. Seven files, five of them a one-line change.
- Interfaces: produces `termTee`, `newTermTee`, `outputFile`; consumed by T3 and T8.
- Tests: `TestTermTeeWritesBoth`, `TestOutputFileSeesThroughTheTee`, `TestWriterIsTerminalThroughTheTee`.
- Command: `go test ./internal/cli/ -run 'TestTermTee|TestOutputFile|TestWriterIsTerminalThroughTheTee' -count=1`
- Red step: `TestWriterIsTerminalThroughTheTee` fails while `writerIsTerminal` still asserts `*os.File` directly.
- Depends on: none.
- Commit: `cli: a tee that keeps the terminal it writes to`
- Reviewer tier: standard.

### T2: the no-log set and the own-log set
- Acceptance: `report_exempt.go` holds `noLogCommands map[string]string` (every hidden command, F9; `git-credential`, `pair`, `troubleshoot`, `watch`, `orchestrator run`, `mailbox`), `noLogFlags map[string]string` (`runs ls` `--watch`, `logs` `--follow`) and `chainDoorCommands map[string]string` (the seven of F6), one reason each. The census test fails a hidden command missing from `noLogCommands`, an entry naming no command or flag in the tree, and a command whose `RunE` reaches `chainApply` or `stepRunFor` that is in neither `reporterCommands` nor `chainDoorCommands`. `docs/test-labels/map.json` gains `internal/cli/termtee*.go` and `internal/cli/invocation_log*.go` under the `report` label (F24).
- Files: `internal/cli/report_exempt.go`, `internal/cli/report_census_test.go`, `docs/test-labels/map.json`.
- Interfaces: produces the three maps, keyed like the census (command path without `fugaro `); consumed by T3.
- Tests: `TestEveryHiddenCommandIsInTheNoLogSet`, `TestNoLogSetNamesRealCommands`, `TestNoLogFlagsNameRealFlags`, `TestEveryChainDoorIsListed`.
- Command: `go test ./internal/cli/ -run 'TestEveryHiddenCommandIsInTheNoLogSet|TestNoLogSetNamesRealCommands|TestNoLogFlagsNameRealFlags|TestEveryChainDoorIsListed|TestEveryCommandIsOnTheReporterOrExempt' -count=1 && go test ./internal/testlabels/ -count=1`
- Red step: with `noLogCommands` declared empty, `TestEveryHiddenCommandIsInTheNoLogSet` fails naming `git-credential`.
- Depends on: none.
- Commit: `cli: the commands that never write a log, and the ones that write their own`
- Reviewer tier: opus (it decides which output reaches disk).

### T3: the root opens one log per invocation
- Acceptance: `cli.OpenInvocationLog(root, args)`, called by `cmd/fugaro/main.go` before `ExecuteContextC`, resolves the command with `root.Find(args)` and opens nothing for the root itself, an unresolved command, `noLogCommands`, `reporterCommands`, `chainDoorCommands`, or when `backend.OnPlatform(os.Getenv)` is true. Otherwise it opens `report.OpenLog(<command path, dashes>)` with a sink that passes every line through `redact.Text` and drops every line of a PEM private-key block, writes `report.InvocationHeader` with argv redacted the same way, and sets the root's out and err to `termTee`s. The root's `PersistentPreRunE` drops the log (closes and removes it) when a `noLogFlags` flag is set, reading the parsed value. `main.go` calls the log's `Finish(err) int`, which prints the failure line and the update nag through the tee, writes `report.ExitLine` last, closes the log and returns the exit code. A flag error and an `Args` refusal are logged. `TestEveryMutatingCommandWritesALog`'s "nothing else in the package opens a log" learns the one new call; `TestJSONReadsWriteNoLog` becomes `TestJSONReadsWriteALog`. The PR settles U1 and U2.
- Files: `internal/cli/invocation_log.go` (new), `internal/cli/invocation_log_test.go` (new), `cmd/fugaro/main.go`, `internal/cli/root.go` (one call in `PersistentPreRunE`), `internal/cli/report_census_test.go`, `internal/cli/report_json_test.go`.
- Interfaces: consumes C1, T1, T2; produces `OpenInvocationLog` and `Finish`.
- Tests: `TestPolicyPublishWritesALog`, `TestAReadWritesALogWithHeaderAndExit`, `TestJSONReadsWriteALog`, `TestAnArgsRefusalWritesALogWithExitOne`, `TestNoLogSetCommandWritesNoLog`, `TestNoLogFlagDropsTheLog` (`-f`, `--follow`, `--follow=false`, `--watch`), `TestAReporterCommandGetsNoSecondLog`, `TestAChainDoorGetsNoSecondLog`, `TestNoLogOnAJobPlatform`, `TestTokenInArgvAndOutputIsRedacted`, `TestAKeyBlockNeverReachesTheLog`, `TestAValueReadFromStdinNeverReachesTheLog` (`secrets shared set`, `secrets user set`, `accounts pool contribute`), `TestFinishWritesExitLastAfterTheNag`, `TestLogFailureNeverChangesTheExitCode`, plus `TestEveryMutatingCommandWritesALog`.
- Command: `GOFLAGS=-p=2 go test ./internal/cli/ -run 'TestPolicyPublishWritesALog|TestAReadWritesALog|TestJSONReadsWriteALog|TestAnArgsRefusalWritesALog|TestNoLogSetCommandWritesNoLog|TestNoLogFlagDropsTheLog|TestAReporterCommandGetsNoSecondLog|TestAChainDoorGetsNoSecondLog|TestNoLogOnAJobPlatform|TestTokenInArgvAndOutputIsRedacted|TestAKeyBlockNeverReachesTheLog|TestAValueReadFromStdinNeverReachesTheLog|TestFinishWritesExitLast|TestLogFailureNeverChangesTheExitCode|TestEveryMutatingCommandWritesALog' -count=1 && go build ./cmd/fugaro/`
- Red step: `TestPolicyPublishWritesALog` fails (no file under `fugaro/logs` after `project policy publish`).
- Depends on: C1 (calls its functions), T1 (sets the tee), T2 (reads the sets, and both edit `report_census_test.go`).
- Commit: `cli: every command writes a log, reads included (D4320)`
- Reviewer tier: opus with a mandatory independent review (a new file that receives every command's output; a mutation check on the no-log gate and the redaction).

### T5: `cmdlog` reads the exit line
- Acceptance: `cmdlog.Latest(getenv, true)` counts a log whose last line is a non-zero `# exit N` as failed, beside the reporter's closing lines; a log ending `# exit 0` is not failed. Following `cmdlog`'s own pattern, the rule is spelled in `cmdlog` and held to the writer by a round-trip test through `report.ExitLine`.
- Files: `internal/cmdlog/cmdlog.go`, `internal/cmdlog/cmdlog_test.go`.
- Interfaces: consumes C1 (in its test).
- Tests: `TestLatestTakesANonZeroExitLine`, `TestLatestSkipsExitZero`, `TestExitLineRuleMatchesTheWriter`, plus `TestLatestReadsTheWritersClosingLine`.
- Command: `go test ./internal/cmdlog/ -run 'TestLatest|TestExitLineRuleMatchesTheWriter' -count=1`
- Red step: `TestLatestTakesANonZeroExitLine` fails while only `Failed in`/`Left for you in` count.
- Depends on: C1 (the line's format). Not on T3: it reads a file the test writes with C1's function.
- Commit: `cmdlog: a non-zero exit line is a failed run`
- Reviewer tier: standard.

### T8: children keep the terminal
- Acceptance: `runClaudeLoginBinary` and `verify` give their child `outputFile(w)` when there is one under the command's writer, never a `termTee`; the login's output never reaches a log, and a terminal stays a terminal for both children.
- Files: `internal/cli/accounts_add_login.go`, `internal/cli/verify.go`, `internal/cli/children_terminal_test.go` (new).
- Interfaces: consumes T1.
- Tests: `TestClaudeLoginChildGetsTheFileNotTheTee`, `TestVerifyChildGetsTheFileNotTheTee`.
- Command: `go test ./internal/cli/ -run 'TestClaudeLoginChildGetsTheFileNotTheTee|TestVerifyChildGetsTheFileNotTheTee' -count=1`
- Red step: `TestClaudeLoginChildGetsTheFileNotTheTee` fails while the child's `Stdout` is the writer it was handed.
- Depends on: T1 (`outputFile`).
- Commit: `cli: a child process gets the terminal, never the log's tee`
- Reviewer tier: opus (a child that prints a token).

### T9: warnings go through the command's writer
- Acceptance: the direct `os.Stderr` writes of F18 go through the command's err writer where one is in reach; a source test fails a new direct `os.Stderr` write in `internal/cli` outside a named allow-list (the one left, `main`'s own).
- Files: `internal/cli/run.go`, `internal/cli/managed_require.go`, `internal/cli/managed_apply.go`, `internal/cli/projectcfg_publish.go`, `internal/cli/cloud.go`, `internal/cli/project.go`, `internal/cli/stderr_census_test.go` (new). Seven files, six of them a one-line change.
- Tests: `TestNoCommandWritesStraightToStderr`.
- Command: `go test ./internal/cli/ -run 'TestNoCommandWritesStraightToStderr' -count=1`
- Red step: the test fails naming the six sites before they change.
- Depends on: none.
- Commit: `cli: warnings print through the command's own writer`
- Reviewer tier: standard.

### I1: a failed read is what `troubleshoot` takes
- Acceptance: through `OpenInvocationLog`, the real root and `Finish`, a read that fails leaves a log ending `# exit 1`, and `cmdlog.Latest(getenv, true)` returns its ID.
- Files: `internal/cli/invocation_troubleshoot_test.go` (new).
- Tests: `TestTroubleshootTakesAFailedRead`.
- Command: `go test ./internal/cli/ -run 'TestTroubleshootTakesAFailedRead' -count=1`
- Red step: with T5's exit-line clause removed (a mutation), the test fails.
- Depends on: T3, T5.
- Commit: `cli: a failed read's log is the one troubleshoot takes`
- Reviewer tier: standard.

### T7: Check 310's G7 reads the new rule
- Acceptance: `scripts/live-checks/check310.sh`'s G7 asserts that `fugaro doctor --json` files one log with the header and `# exit 0`, not that it files none; its sibling test drives the new assertion against its fake `fugaro`; the Check 310 row and section in `docs/gcp-live-checklist.md` say so and record that the change was not run live. Re-running Check 310 is the owner's; no agent runs any step of it.
- Files: `scripts/live-checks/check310.sh`, `scripts/live-checks/check310_test.sh`, `docs/gcp-live-checklist.md`.
- Tests: `bash scripts/live-checks/check310_test.sh`.
- Command: `bash scripts/live-checks/check310_test.sh && go test ./internal/cli/ -run Docs -count=1`
- Red step: the sibling test's G7 case fails against a fake `fugaro` that files a log, before the script changes.
- Depends on: T3 (the behaviour G7 reads).
- Commit: `check310: G7 expects a read to file its log (D4320)`
- Reviewer tier: standard.
- Owner-run: optional, `bash scripts/live-checks/check310.sh` after the release that ships T3.

### T6: the documents and the skill
- Acceptance: `docs/design/v1.md`'s "**The log.**" paragraph says every command logs except the no-log set, `--json` and polls included, with the header and `# exit N`, and that a command with its own reporter log keeps it; its pinned sentences in `docs_cli_output_test.go` move with it; D1352's row in `docs/cli-output-console-graph/reconciliation.md` gets a dated note "reads: superseded by D4320 (docs/command-logs)"; `logKeepPerCommand`'s comment in `internal/report/logsink.go` loses "they write no log at all"; `plugin/skills/working/SKILL.md` gets one sentence: to check a command's output, read the newest `<state>/fugaro/logs/<command>-*.log` and its `# exit` line instead of running it again.
- Files: `docs/design/v1.md`, `internal/cli/docs_cli_output_test.go`, `docs/cli-output-console-graph/reconciliation.md`, `internal/report/logsink.go`, `plugin/skills/working/SKILL.md`.
- Tests: `go test ./internal/cli/ -run Docs`, the plugin tests.
- Command: `go test ./internal/cli/ -run Docs -count=1 && go test ./plugin/ -count=1`
- Red step: the pinned v1.md sentence test fails after the paragraph changes and before the test does.
- Depends on: T3 (the documents describe what it ships).
- Commit: `docs: every command keeps a log (D4320)`
- Reviewer tier: opus (a plugin skill).

## Parallel execution

| Level | Tasks |
| --- | --- |
| 0 | C1, T1, T2, T9 |
| 1 | T3, T5, T8 |
| 2 | I1, T7, T6 |

Critical path, as `fugaro plan graph` reads it: C1 (or T1, T2) → T3 → I1 (or T6, T7), three levels.

The contract-first pass is on for this repository (`planning.decoupling` true; rigor `pro`).

**Edges kept:** T3 needs C1, T1 and T2 (it calls their code; it shares a file with T2); T5 needs C1 (its round-trip test calls `report.ExitLine`); T8 needs T1 (`outputFile`); I1 needs T3 and T5 (it is the wiring test); T7 and T6 need T3 (they describe what it ships).

**Edge removed without a contract:** T5 needed T3 only for the exit line's format. Because T3 also calls that format, it is not a stub but a small real task, C1, that both sides need; T5 then runs beside T3 and I1 joins them. The graph records no decoupling entry: no contract, no stub. Without C1, T5 and I1 would trail T3 by a level each.

### Shared files

| File | Tasks (level) |
| --- | --- |
| `internal/cli/report_census_test.go` | T2 (0), T3 (1) |

No other file has two writers, so no level holds two writers of one file.

## Considered and declined

- Migrating the ~90 hand-printing writers to the reporter (D4326): separate work the census already names.
- One log for reporter commands too, with the header and `# exit` line (D4327): a later task, after this plan.
- A size cap per log: retention bounds the count, and the two unbounded streams (`runs ls --watch`, `logs --follow`) are in the no-log set (F22).
- An exit line after a panic or a second signal (F21): such a log stays "not known to have failed", as today.
- Skipping console polls in `troubleshoot`'s choice (O1).
- Printing the log path in `PrintFailure` for every failed command: not asked; the `# exit` line and `troubleshoot` cover it.
- A console marker to skip poll logs (D4321).

## Checks

No new check; Checks 1290–1299 stay reserved. T7 updates Check 310's G7, which the owner may re-run.

## After deploy

Nothing. No operator step; the next release's notes say commands now keep a log.
