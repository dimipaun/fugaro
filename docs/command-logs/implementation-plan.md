# Command logs: implementation plan

Builds [spec.md](spec.md) as amended by [reconciliation.md](reconciliation.md). Nothing is implemented. **No task is approved**: each needs the owner's explicit go.

Shaped by D4320 (every command logs, except a closed no-log set), D4321 (`--json` and console polls too), D4322 (the no-log set), D4327 as amended after review and confirmed (a run that reaches its own reporter log keeps that log alone), D4328 (a bare `troubleshoot` skips console reads), and the resolutions D4323–D4326.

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
| A run that opens its own reporter log ends with that one file; a refusal before it stays in the root log | T3 |
| A token shape in argv or output, and a PEM key block, never reach the log, whatever the interleaving of out and err | T4 |
| A secret read from stdin never reaches the log | T3 |
| No log on a job platform; the header's project read records no checkout | T3 |
| `# exit N` is the last line, past the filter; a failed read is what `troubleshoot` takes with no ID | T3, I1 |
| `claude setup-token` keeps its terminal and writes nothing into a log | T8 |

Every new file in `internal/cli` is named `report_*.go`, so `docs/test-labels/map.json`'s `report` glob covers it (F24); every new test file carries `//fugaro:labels` with the `report` label and the label of the command it drives.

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
- Files: `internal/cli/report_termtee.go` (new), `internal/cli/report_termtee_test.go` (new), and one line each in `internal/cli/initsecrets.go`, `internal/cli/pair.go`, `internal/cli/report_flags.go`, `internal/cli/runs.go`, `internal/cli/updatewarn.go`. Seven files, five of them a one-line change.
- Interfaces: produces `termTee`, `newTermTee`, `outputFile`; consumed by T3 and T8.
- Tests: `TestTermTeeWritesBoth`, `TestOutputFileSeesThroughTheTee`, `TestWriterIsTerminalThroughTheTee`.
- Command: `go test ./internal/cli/ -run 'TestTermTee|TestOutputFile|TestWriterIsTerminalThroughTheTee' -count=1`
- Red step: `TestWriterIsTerminalThroughTheTee` fails while `writerIsTerminal` still asserts `*os.File` directly.
- Depends on: none.
- Commit: `cli: a tee that keeps the terminal it writes to`
- Reviewer tier: standard.

### T2: the no-log set
- Acceptance: `report_exempt.go` holds `noLogCommands map[string]string` (every hidden command, F9; `git-credential`, `pair`, `troubleshoot`, `watch`, `orchestrator run`, `mailbox`) and `noLogFlags map[string]string` (`runs ls` `--watch`, `logs` `--follow`), one reason each. The census test fails a hidden command missing from `noLogCommands` and an entry naming no command or flag in the tree.
- Files: `internal/cli/report_exempt.go`, `internal/cli/report_census_test.go`.
- Interfaces: produces the two maps, keyed like the census (command path without `fugaro `); consumed by T3.
- Tests: `TestEveryHiddenCommandIsInTheNoLogSet`, `TestNoLogSetNamesRealCommands`, `TestNoLogFlagsNameRealFlags`.
- Command: `go test ./internal/cli/ -run 'TestEveryHiddenCommandIsInTheNoLogSet|TestNoLogSetNamesRealCommands|TestNoLogFlagsNameRealFlags|TestEveryCommandIsOnTheReporterOrExempt' -count=1`
- Red step: with `noLogCommands` declared empty, `TestEveryHiddenCommandIsInTheNoLogSet` fails naming `git-credential`.
- Depends on: none.
- Commit: `cli: the commands that never write a log, and why`
- Reviewer tier: opus (it decides which output reaches disk).

### T4: the root log's redacting sink
- Acceptance: `newInvocationSink(f)` returns two writers, one per stream, each with its own line buffer, that pass every complete line through `redact.Text(line, nil)` and drop every line from a `-----BEGIN … PRIVATE KEY-----` line to its `-----END` line or to that stream's end; `Raw` writes a line past the filter (for the exit line); `Discard` closes and removes the file and turns every later write into a no-op; `Close` flushes each stream's partial line through the filter.
- Files: `internal/cli/report_invocation_sink.go` (new), `internal/cli/report_invocation_sink_test.go` (new).
- Interfaces: produces `newInvocationSink`; consumed by T3.
- Tests: `TestSinkRedactsATokenSplitAcrossWrites`, `TestSinkKeepsOutAndErrApart`, `TestSinkDropsAKeyBlock`, `TestSinkUnterminatedKeyBlockStopsAtStreamEnd`, `TestRawLinePassesTheFilter`, `TestDiscardRemovesTheFileAndSilencesWrites`.
- Command: `go test ./internal/cli/ -run 'TestSink|TestRawLinePassesTheFilter|TestDiscardRemovesTheFile' -count=1`
- Red step: `TestSinkKeepsOutAndErrApart` fails against a single shared buffer (the token split across an out write and an err write passes).
- Depends on: none.
- Commit: `cli: the invocation log's sink: per-stream lines, redacted, key blocks dropped`
- Reviewer tier: opus with a mandatory independent review (the redaction of every logged command).

### T3: the root opens one log per invocation
- Acceptance: `cli.OpenInvocationLog(root, args)`, called by `cmd/fugaro/main.go` before `ExecuteContextC`, resolves the command with `root.Find(args)` and opens nothing for the root itself, an unresolved command, `noLogCommands`, or when `backend.OnPlatform(os.Getenv)` is true. Otherwise it opens `report.OpenLog(<command path, dashes>)` behind T4's sink, writes `report.InvocationHeader` (argv through `redact.Text`, the project from `selectedProjectConfigReadOnly`), and sets the root's out and err to `termTee`s. The root's `PersistentPreRunE` discards the log when a `noLogFlags` flag is set, reading the parsed value. `openReporter` discards the invocation log just before it calls `report.OpenLog` (idempotent, so a nested or parallel reporter is harmless): a run that reaches its reporter ends with its own log alone, and a refusal before that stays in the root log (D4327 as amended). `main.go` calls `Finish(err) int`, which prints the failure line and the update nag through the tee, writes `report.ExitLine` through `Raw`, closes the log and returns the exit code. `TestEveryMutatingCommandWritesALog`'s "nothing else in the package opens a log" learns the one new call; `TestJSONReadsWriteNoLog` becomes `TestJSONReadsWriteALog`; `TestARefusedCommandKeepsNoLog` and `TestARefusedFamilyCommandKeepsNoLogAndNoStep` still pass. Every log test drives `OpenInvocationLog` and `Finish`, not the in-process root alone. The PR settles U1 and U2.
- Files: `internal/cli/report_invocation_log.go` (new), `internal/cli/report_invocation_log_test.go` (new), `cmd/fugaro/main.go`, `internal/cli/root.go` (one call), `internal/cli/report_flags.go` (one call), `internal/cli/report_census_test.go`, `internal/cli/report_json_test.go` (a rename and its assertion). Seven files, three of them a line or two.
- Interfaces: consumes C1, T1, T2, T4; produces `OpenInvocationLog` and `Finish`.
- Tests: `TestPolicyPublishWritesALog`, `TestAReadWritesALogWithHeaderAndExit`, `TestJSONReadsWriteALog`, `TestAnArgsRefusalWritesALogWithExitOne`, `TestNoLogSetCommandWritesNoLog`, `TestNoLogFlagDiscardsTheLog` (`-f`, `--follow`, `--follow=false`, `--watch`), `TestAReporterRunEndsWithItsOwnLogAlone`, `TestAChainDoorThatAppliesEndsWithItsOwnLogAlone`, `TestARefusedReporterCommandIsInTheRootLog`, `TestNoLogOnAJobPlatform`, `TestHeaderProjectReadRemembersNoCheckout`, `TestTokenInArgvIsRedacted`, `TestAValueReadFromStdinNeverReachesTheLog` (`secrets shared set`, `secrets user set`, `accounts pool contribute`), `TestFinishWritesExitLastAfterTheNag`, `TestLogFailureNeverChangesTheExitCode`, plus `TestEveryMutatingCommandWritesALog`, `TestARefusedCommandKeepsNoLog`, `TestARefusedFamilyCommandKeepsNoLogAndNoStep`.
- Command: `GOFLAGS=-p=2 go test ./internal/cli/ -run 'TestPolicyPublishWritesALog|TestAReadWritesALog|TestJSONReadsWriteALog|TestAnArgsRefusalWritesALog|TestNoLogSetCommandWritesNoLog|TestNoLogFlagDiscardsTheLog|TestAReporterRunEndsWithItsOwnLogAlone|TestAChainDoorThatAppliesEndsWithItsOwnLogAlone|TestARefusedReporterCommandIsInTheRootLog|TestNoLogOnAJobPlatform|TestHeaderProjectReadRemembersNoCheckout|TestTokenInArgvIsRedacted|TestAValueReadFromStdinNeverReachesTheLog|TestFinishWritesExitLast|TestLogFailureNeverChangesTheExitCode|TestEveryMutatingCommandWritesALog|TestARefusedCommandKeepsNoLog|TestARefusedFamilyCommandKeepsNoLogAndNoStep' -count=1 && go build ./cmd/fugaro/`
- Red step: `TestPolicyPublishWritesALog` fails (no file under `fugaro/logs` after `project policy publish`).
- Depends on: C1 (calls its functions), T1 (the tee, and both edit `report_flags.go`), T2 (reads the sets, and both edit `report_census_test.go`), T4 (the sink).
- Commit: `cli: every command writes a log, reads included (D4320)`
- Reviewer tier: opus with a mandatory independent review (a new file that receives every command's output; a mutation check on the no-log gate and the reporter's discard).

### T5: `cmdlog` reads the exit line
- Acceptance: `cmdlog.Latest(getenv, true, skip)` counts a log whose last line is a non-zero `# exit N` as failed, beside the reporter's closing lines; a log ending `# exit 0` is not failed; a log whose command `skip` names is passed over. `troubleshoot` with no ID passes a `skip` built from `consoleReadPaths` (D4328); `troubleshoot <id>` is unchanged. Following `cmdlog`'s own pattern, the rule is spelled in `cmdlog` and held to the writer by a round-trip test through `report.ExitLine`.
- Files: `internal/cmdlog/cmdlog.go`, `internal/cmdlog/cmdlog_test.go`, `internal/cli/troubleshoot.go`, `internal/cli/troubleshoot_test.go`.
- Interfaces: consumes C1 (in its test).
- Tests: `TestLatestTakesANonZeroExitLine`, `TestLatestSkipsExitZero`, `TestLatestPassesOverSkippedCommands`, `TestExitLineRuleMatchesTheWriter`, `TestBareTroubleshootSkipsAFailedConsoleRead`, plus `TestLatestReadsTheWritersClosingLine`.
- Command: `go test ./internal/cmdlog/ -run 'TestLatest|TestExitLineRuleMatchesTheWriter' -count=1 && go test ./internal/cli/ -run 'TestBareTroubleshootSkipsAFailedConsoleRead|TestTroubleshoot' -count=1`
- Red step: `TestLatestTakesANonZeroExitLine` fails while only `Failed in`/`Left for you in` count.
- Depends on: C1 (the line's format). Not on T3: it reads a file the test writes with C1's function.
- Commit: `cmdlog: a non-zero exit line is a failed run`
- Reviewer tier: standard.

### T8: the login child keeps the terminal
- Acceptance: `runClaudeLoginBinary` gives `claude setup-token` `outputFile(w)` when there is one under the command's writer, never a `termTee`; the login's output never reaches a log, and a terminal stays a terminal for the child.
- Files: `internal/cli/accounts_add_login.go`, `internal/cli/report_login_child_test.go` (new).
- Interfaces: consumes T1.
- Tests: `TestClaudeLoginChildGetsTheFileNotTheTee`.
- Command: `go test ./internal/cli/ -run 'TestClaudeLoginChildGetsTheFileNotTheTee' -count=1`
- Red step: the test fails while the child's `Stdout` is the writer it was handed.
- Depends on: T1 (`outputFile`).
- Commit: `cli: the claude login child gets the terminal, never the log's tee`
- Reviewer tier: opus (a child that prints a token).

### I1: a failed read is what `troubleshoot` takes
- Acceptance: through `OpenInvocationLog`, the real root and `Finish`, a read that fails leaves a log ending `# exit 1`, and `cmdlog.Latest(getenv, true)` returns its ID.
- Files: `internal/cli/report_invocation_troubleshoot_test.go` (new).
- Tests: `TestTroubleshootTakesAFailedRead`.
- Command: `go test ./internal/cli/ -run 'TestTroubleshootTakesAFailedRead' -count=1`
- Red step: with T5's exit-line clause removed (a mutation), the test fails.
- Depends on: T3, T5.
- Commit: `cli: a failed read's log is the one troubleshoot takes`
- Reviewer tier: standard.

### T7: Check 310 reads the new rule
- Acceptance: `scripts/live-checks/check310.sh`'s G7 asserts that `fugaro doctor --json` files one log with the header and `# exit 0`, not that it files none; every other before-and-after diff of the log directory in the script (the read step, the retention judge) is audited and ignores the logs the check's own reads now file; its sibling test drives the new assertions against its fake `fugaro`; the Check 310 row, its section and the section's G7 bullet in `docs/gcp-live-checklist.md` say so and record that the change was not run live. Re-running Check 310 is the owner's; no agent runs any step of it.
- Files: `scripts/live-checks/check310.sh`, `scripts/live-checks/check310_test.sh`, `docs/gcp-live-checklist.md`.
- Tests: `bash scripts/live-checks/check310_test.sh`.
- Command: `bash scripts/live-checks/check310_test.sh && go test ./internal/cli/ -run Docs -count=1`
- Red step: the sibling test's G7 case fails against a fake `fugaro` that files a log, before the script changes.
- Depends on: T3 (the behaviour G7 reads).
- Commit: `check310: a read files its log (D4320)`
- Reviewer tier: standard.
- Owner-run: optional, `bash scripts/live-checks/check310.sh` after the release that ships T3.

### T6: the documents and the skill
- Acceptance: `docs/design/v1.md`'s "**The log.**" paragraph says every command logs except the no-log set, `--json` and polls included, with the header and `# exit N`, that a run reaching its reporter keeps that log alone, and that the root log passes the pattern redaction (replacing "passed through the same redaction as the terminal" for it); its pinned sentences in `docs_cli_output_test.go` move with it; D1352's row in `docs/cli-output-console-graph/reconciliation.md` gets a dated note "reads: superseded by D4320 (docs/command-logs)"; the "a read keeps no log" wording goes from `logKeepPerCommand`'s comment in `internal/report/logsink.go`, from `report_failure_line_test.go`'s comment and message, and from the `apply.go` comment; `plugin/skills/working/SKILL.md` gets one sentence: to check a command's output, read the newest `<state>/fugaro/logs/<command>-*.log` and its `# exit` line instead of running it again.
- Files: `docs/design/v1.md`, `internal/cli/docs_cli_output_test.go`, `docs/cli-output-console-graph/reconciliation.md`, `internal/report/logsink.go`, `internal/cli/report_failure_line_test.go`, `internal/cli/apply.go`, `plugin/skills/working/SKILL.md`. Seven files, three of them a comment or a message.
- Tests: `go test ./internal/cli/ -run Docs`, the plugin tests.
- Command: `go test ./internal/cli/ -run 'Docs|TestFailureLine' -count=1 && go test ./plugin/ -count=1`
- Red step: the pinned v1.md sentence test fails after the paragraph changes and before the test does.
- Depends on: T3 (the documents describe what it ships).
- Commit: `docs: every command keeps a log (D4320)`
- Reviewer tier: opus (a plugin skill).

## Parallel execution

| Level | Tasks |
| --- | --- |
| 0 | C1, T1, T2, T4 |
| 1 | T3, T5, T8 |
| 2 | I1, T7, T6 |

Critical path, as `fugaro plan graph` reads it: C1 (or T1, T2, T4) → T3 → I1 (or T6, T7), three levels.

The contract-first pass is on for this repository (`planning.decoupling` true; rigor `pro`).

**Edges kept:** T3 needs C1, T1, T2 and T4 (it calls their code; it shares a file with T1 and with T2); T5 needs C1 (its round-trip test calls `report.ExitLine`); T8 needs T1 (`outputFile`); I1 needs T3 and T5 (it is the wiring test); T7 and T6 need T3 (they describe what it ships).

**Edge removed without a contract:** T5 needed T3 only for the exit line's format. Because T3 also calls that format, it is not a stub but a small real task, C1, that both sides need; T5 then runs beside T3 and I1 joins them. The graph records no decoupling entry: no contract, no stub. Without C1, T5 and I1 would trail T3 by a level each. The sink (T4) is split from T3 the same way, so its review is its own.

### Shared files

| File | Tasks (level) |
| --- | --- |
| `internal/cli/report_flags.go` | T1 (0), T3 (1) |
| `internal/cli/report_census_test.go` | T2 (0), T3 (1) |

No level holds two writers of one file.

## Considered and declined

- Migrating the ~90 hand-printing writers to the reporter (D4326): separate work the census already names.
- One log for reporter commands too, with the header and `# exit` line (D4327): a later task, after this plan.
- A size cap per log: retention bounds the count, and the two unbounded streams (`runs ls --watch`, `logs --follow`) are in the no-log set (F22).
- An exit line after a panic or a second signal (F21): such a log stays "not known to have failed", as today.
- Threading the command's writer to `mirrorPublished` in `projectcfg_publish.go` and to `openWorkspaceOwner` in `workspace_wiring.go` (F18): two lines missing from the log, not worth the plumbing now.
- Masking home paths in the header before `troubleshoot` hands a log to a model (F26).
- Handing `verify`'s children the raw terminal (F17): they never had one.
- Printing the log path in `PrintFailure` for every failed command: not asked; the `# exit` line and `troubleshoot` cover it.
- A console marker to skip poll logs (D4321).

## Checks

No new check; Checks 1290–1299 stay reserved. T7 updates Check 310's G7, which the owner may re-run.

## After deploy

Nothing. No operator step; the next release's notes say commands now keep a log.
