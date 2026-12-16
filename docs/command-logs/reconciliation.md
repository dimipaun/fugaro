# Command logs: reconciliation

Checked against `origin/main` at `05b0f57b3a` on 2026-12-15. Where this disagrees with [spec.md](spec.md), this wins.

One capability (a log per invocation), so no capability map.

## Assumptions

- A1. "A log" is the existing store: `report.OpenLog` (`internal/report/logsink.go`), its directory, names, modes and retention. No second store.
- A2. "Retention can stay as it is" means D1352's rule: per command name, 14 days or the newest 50 files, whichever first.
- A3. The log is for this machine's own `fugaro` invocations. A command run inside a cloud job is out of scope (F9).
- A4. "The selected project" is what `selectedProjectName` (`internal/cli/project.go`) resolves; a command that resolves none records `-`.

## What exists

| The spec asks for | The repository has |
| --- | --- |
| A log file per command | `report.OpenLog`: `<state>/fugaro/logs/<command>-<UTC stamp>-<pid>.log`, 0600 in a 0700 directory, link and owner checks, per-name pruning |
| Reading a log back | `internal/cmdlog` (`ParseID`, `Latest`), which `fugaro troubleshoot` uses |
| Which commands log | The census in `internal/cli/report_exempt.go`: `reporterCommands` log; `exemptListings` and `exemptAnswers` do not |
| Redaction | `report.Redactor` (exact values from the command's live slots, line-buffered); `internal/redact.Text` (exact plus the pattern pass) |

## Findings

**F1. Exists.** The store, its reader and retention are all there (`report.OpenLog`, `cmdlog.Latest`, `pruneLogs`). *Consequence:* the work is a new writer at the root, not a new store.

**F2. Rule.** Ask 2 reverses D1352 (2026-11-06, `docs/cli-output-console-graph/reconciliation.md`): "no `--json` read and no console-spawned poll writes a log", restated in `docs/design/v1.md` ("**The log.**") and pinned by `internal/cli/docs_cli_output_test.go`. D1352's reasons were polls evicting the log a person wants, and a log being a new place for secrets. Per-name retention, adopted in the same answer, already keeps a poll from evicting another command's log. *Consequence:* D4310, D4311; the secrets reason is answered by D4312 and F7.

**F3. Gap.** `agentJSON` (D3437, `internal/cli/root.go` `PersistentPreRunE`) makes every command in a coding agent's session run as if `--json` were passed. Excluding `--json` would exclude the case the issue is written for. *Consequence:* D4311.

**F4. Wrong.** The spec's `accounts allow|deny` does not exist. The census lists `secrets allow` and `secrets deny` (they write a project secret's allow-list through the cloud, not the local config). Its line numbers have drifted: `project policy publish` and `project repos set` are now at 303 and 307. *Consequence:* none for the design; under D4310 every one of them logs.

**F5. Gap.** Five output-side terminal checks assert `w.(*os.File)`: `writerIsTerminal` (`internal/cli/initsecrets.go`), and the checks in `internal/cli/pair.go`, `internal/cli/report_flags.go`, `internal/cli/runs.go` and `internal/cli/updatewarn.go`. A tee set with `SetOut`/`SetErr` is not an `*os.File`, so each would answer "not a terminal": colour, the spinner, the doctor screen and the update nag would switch off. *Consequence:* the tee keeps the file it wraps and those checks see through it (T1). The stdin checks are untouched: stdin is not teed.

**F6. Gap.** A reporter command already opens its own sink (`openReporter` in `internal/cli/report_flags.go`), and `loggedOut`/`streamOut` tee into it. A root log beside it gives two files per invocation and, where the reporter writes to a teed writer, each line twice. *Consequence:* D4313: one file per invocation; the reporter reuses the root's sink and writes the screen through the raw writers.

**F7. Gap.** `report.Redactor` hides only the exact values a command hands it. A root-opened log for an ordinary command has none. *Consequence:* the root log passes argv and every line through `internal/redact.Text` (exact values, when a reporter hands them, plus the pattern pass). The 0600 file mode and the directory checks are unchanged.

**F8. Gap.** Some commands print a secret on stdout: the hidden `git-credential` (`internal/cli/gitcred.go`) prints a token for Cloud Build; `pair` prints the code a phone types. *Consequence:* D4312: a closed no-log set in the census.

**F9. Gap.** The hidden commands run in the cloud or forever: `exec` (the job's entrypoint), `history`, `git-credential`, `image gate` and `image record` (Cloud Build steps), `image selftest` (inside a freshly built image), `credentials serve`, `intake serve`, `voice serve`, `orchestrator serve` and the hidden mailbox sweep, plus the retired names `internal/cli/retired.go` still answers. A Cloud Run file system is memory. A visible command can also run inside a job (`fugaro verify`, called by the agent). *Consequence:* hidden commands are in the no-log set, and no log opens when `FUGARO_RUN` or `CLOUD_RUN_EXECUTION` is set (D4315; U1).

**F10. Gap.** The exit code is decided in `cmd/fugaro/main.go` (`cli.ExitCode(err)`), after `cli.PrintFailure(os.Stderr, err)`, outside the command. `cmdlog.Latest(failedOnly)` knows a failed run only by the reporter's closing line (`Failed in …`, `Left for you in …`). *Consequence:* `main.go` prints the failure line through the log's tee and writes a closing `exit N` line (D4314); `cmdlog` reads that line, so `fugaro troubleshoot` with no ID can take a failed read.

**F11. Gap.** The header the spec asks for (argv, cwd, selected project) is known only at the root: argv after `NormalizeArgs`, `os.Getwd`, `selectedProjectName(ctx)`. *Consequence:* the root writes it when it opens the log (D4314).

**F12. Gap.** `reporterOpener` (`internal/cli/report_flags.go`) opens a reporter late on purpose, so "a refusal made before that point keeps no log" (D1352, D1354). *Consequence:* superseded by D4310: the log opens in the pre-run, so a refusal is logged too.

**F13. Gap.** `PersistentPreRunE` runs only after cobra resolves a command and parses its flags. An unknown command, a flag error, `--help` and `--version` never reach it. *Consequence:* those leave no log. Accepted: none of them ran anything.

**F14. Gap.** Cost per invocation: one `OpenLog` (directory checks, one directory read, a prune of the same name). At 50 files per name the directory can hold several thousand names. *Consequence:* accepted; T3's test measures nothing, but the PR notes the timing on a full directory (U2).

**F15. Gap.** An agent has to know where to look. *Consequence:* one sentence in `plugin/skills/working/SKILL.md` naming the directory and the `exit N` line (T6).

**F16. Exists.** Ask 1's two named fixes ("the reporter migration, or `report.OpenLog` alone") are both per-command. The root log covers every command at once; the reporter migration stays the census's own remaining work. *Consequence:* D4316.

## Decisions

| # | Question | Recommendation | Alternative and its cost | Answer |
| --- | --- | --- | --- | --- |
| **D4310** | How wide does command logging go? | Every command: one log per invocation, opened at the root, except a closed no-log set. Reverses D1352's "reads write no log". | Writers only (D1352 stands; an agent still re-runs reads), or migrate each of ~90 writers one by one (no header, many PRs). | **2026-12-15: the recommendation.** Why: one mechanism covers both asks; per-name retention already bounds reads. |
| **D4311** | Are `--json` invocations and console polls logged? | Yes, all of them. | Exclude console spawns (needs a console marker env var on every spawn). | **2026-12-15: the recommendation.** Why: an agent's commands are `--json` (F3); a poll evicts only its own name's logs. |
| **D4312** | How are commands that print a secret handled? | A closed no-log set in the census, one reason per command: hidden commands, `git-credential`, `pair`, the live screens (`watch`, `orchestrator run`, `mailbox`). Every other log gets the pattern pass. A test fails a hidden command missing from it. | Log everything and rely on redaction: a missed shape keeps a credential on disk for 14 days. | **2026-12-15: the recommendation.** Why: fail closed on the commands known to print secrets. |
| **D4313** | One file or two for a reporter command? | Resolution: one. The root opens the log under the command path with dashes (the value `reporterCommands` and `builtLogNames` already hold); `openReporter` reuses it and writes the screen through the raw writers, so each byte lands once. | — | Resolution, no question. |
| **D4314** | What does a log hold beyond the output? | Resolution: a header (`# fugaro <version>`, `# argv: …` redacted, `# cwd: …`, `# project: …` or `-`) and a closing `# exit N` line written by `main.go`. The format is one small task (C1) both the writer and `cmdlog` call. | — | Resolution, no question. |
| **D4315** | Does a command inside a cloud job log? | Resolution: no. No log when `FUGARO_RUN` or `CLOUD_RUN_EXECUTION` is set. | — | Resolution, no question. |
| **D4316** | Are the hand-printing writers moved to the reporter? | Resolution: not by this plan. The root log meets ask 1; the reporter migration stays the census's remaining work. | — | Resolution, no question. |

D4317–D4319 and Checks 1280–1289 are reserved and unused.

## Open tensions and open items

None.

## UNVERIFIED

- **U1.** Whether every `fugaro` a job's agent runs sees `FUGARO_RUN` or `CLOUD_RUN_EXECUTION` (the agent's environment is filtered, docs/agent-env). Settled by T3's implementer reading `internal/runner` and `internal/agent`'s environment builder; if neither reaches the agent, T3 adds the marker the runner already sets for its children, or names the gap in its PR.
- **U2.** The cost of `OpenLog` on a directory near its retention ceiling. Settled by a timing the T3 implementer takes on a directory of 10,000 names and puts in the PR.
