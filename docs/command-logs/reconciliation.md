# Command logs: reconciliation

Checked against `origin/main` at `05b0f57b3a` on 2026-12-15. Where this disagrees with [spec.md](spec.md), this wins.

One capability (a log per invocation), so no capability map.

## Assumptions

- A1. "A log" is the existing store: `report.OpenLog` (`internal/report/logsink.go`), its directory, names, modes and retention. No second store.
- A2. "Retention can stay as it is" means D1352's rule: per command name, 14 days or the newest 50 files, whichever first.
- A3. The log is for this machine's own `fugaro` invocations. A command run inside a cloud job is out of scope (F9).
- A4. "The selected project" is what `selectedProjectConfigReadOnly` (`internal/cli/project.go`) resolves from the environment and the working directory, before flags are parsed, without recording the checkout; a `--project` flag shows in the argv line. A command that resolves none records `-`.

## What exists

| The spec asks for | The repository has |
| --- | --- |
| A log file per command | `report.OpenLog`: `<state>/fugaro/logs/<command>-<UTC stamp>-<pid>.log`, 0600 in a 0700 directory, link and owner checks, per-name pruning |
| Reading a log back | `internal/cmdlog` (`ParseID`, `Latest`), which `fugaro troubleshoot` uses |
| Which commands log | Every command that opens a reporter through `openReporter`, past its own gates: the `reporterCommands` of `internal/cli/report_exempt.go`, and the `exemptAnswers` chain doors whose chain applies a change (F6) |
| Redaction | `report.Redactor` (exact values from the command's live slots, line-buffered); `internal/redact.Text` (exact values plus the pattern pass, spelled `[REDACTED]`) |

## Findings

**F1. Exists.** The store, its reader and retention are all there (`report.OpenLog`, `cmdlog.Latest`, `pruneLogs`). *Consequence:* the work is a new writer at the root, not a new store.

**F2. Rule.** Ask 2 reverses D1352 (2026-11-06, `docs/cli-output-console-graph/reconciliation.md`): "no `--json` read and no console-spawned poll writes a log", restated in `docs/design/v1.md` ("**The log.**") and pinned by `internal/cli/docs_cli_output_test.go`. D1352's reasons were polls evicting the log a person wants, and a log being a new place for secrets. Per-name retention, adopted in the same answer, already keeps a poll from evicting another command's log. *Consequence:* D4320, D4321; the secrets reason is answered by D4322 and F7.

**F3. Gap.** `agentJSON` (D3437, `internal/cli/root.go` `PersistentPreRunE`) makes every command in a coding agent's session run as if `--json` were passed. Excluding `--json` would exclude the case the issue is written for. *Consequence:* D4321.

**F4. Wrong.** The spec's `accounts allow|deny` does not exist. The census lists `secrets allow` and `secrets deny` (they write a project secret's allow-list through the cloud, not the local config). Its line numbers have drifted: `project policy publish` and `project repos set` are now at 303 and 307. *Consequence:* none for the design; under D4320 every one of them logs.

**F5. Gap.** Five output-side terminal checks assert `w.(*os.File)`: `writerIsTerminal` (`internal/cli/initsecrets.go`), and the checks in `internal/cli/pair.go`, `internal/cli/report_flags.go`, `internal/cli/runs.go` and `internal/cli/updatewarn.go`. A tee set with `SetOut`/`SetErr` is not an `*os.File`, so each would answer "not a terminal": colour, the spinner, the doctor screen and the update nag would switch off. *Consequence:* the tee keeps the writer it wraps and those checks see through it (T1). The stdin checks are untouched: stdin is not teed.

**F6. Gap.** A reporter command opens its own sink (`openReporter` in `internal/cli/report_flags.go`) and writes into it through `loggedOut`/`streamOut`; some of its streams are shown and deliberately not kept (`managed_apply.go`: Terraform's raw stream, "this command has no redaction source"; `restore.go`'s `throughWriter`). It opens that log only past its gates: a refusal "keeps no log, not even an empty file" (`TestARefusedCommandKeepsNoLog`). Chain doors in `exemptAnswers` open one through `chainApply` → `stepRunFor` only when the chain applies a change: `image add` and `image rm` (and not on a dry run), `models add`, `models rm`, `workspace cap set`, `workspace share`, `workspace unshare`; `workspace add` and `workspace rm` pass no changes and never do (`chain.go` returns before `stepRunFor`). Which invocations open a reporter log is therefore known only at run time. A root log kept beside one would collide on the name in the same second (`O_EXCL`), give two files a second later, and tee the unkept streams to disk. *Consequence:* D4327, as amended: the root opens its log for these commands too, and `openReporter` closes and removes it just before it opens its own. A refusal before that point stays in the root log; a run that reaches its reporter has today's log and only that.

**F7. Gap.** `report.Redactor` hides only the exact values a command hands it. A root-opened log for an ordinary command has none. *Consequence:* the root log passes argv and every line through `redact.Text` with no exact values, so the pattern pass, spelled `[REDACTED]`. The pass is line by line, so a PEM private key's body would pass; the root sink drops every line from a `-----BEGIN … PRIVATE KEY-----` line to its `-----END` line (T4). The 0600 file mode and the directory checks are unchanged.

**F8. Gap.** Some commands print a secret on stdout: the hidden `git-credential` (`internal/cli/gitcred.go`) prints a token for Cloud Build; `pair` prints the code a phone types. *Consequence:* D4322: a closed no-log set in the census.

**F9. Gap.** The hidden commands run in the cloud or forever: `exec` (the job's entrypoint), `history`, `git-credential`, `image gate` and `image record` (Cloud Build steps), `image selftest` (inside a freshly built image), `credentials serve`, `intake serve`, `voice serve`, `orchestrator serve` and the hidden mailbox sweep, plus the retired names `internal/cli/retired.go` still answers. A Cloud Run file system is memory. A visible command can also run inside a job (`fugaro verify`, called by the agent). *Consequence:* hidden commands are in the no-log set, and no log opens when `backend.OnPlatform` says the process runs on a job platform (D4325, F23; U1).

**F10. Gap.** The exit code is decided in `cmd/fugaro/main.go` (`cli.ExitCode(err)`), after `cli.PrintFailure(os.Stderr, err)`, outside the command. `cmdlog.Latest(failedOnly)` knows a failed run only by the reporter's closing line (`Failed in …`, `Left for you in …`). *Consequence:* the root log's `Finish(err)`, which `main.go` calls, prints the failure line through the tee and writes a closing `# exit N` line (D4324); `cmdlog` reads that line, so `fugaro troubleshoot` with no ID can take a failed read.

**F11. Gap.** The header the spec asks for (argv, cwd, selected project) is known only at the root: argv after `NormalizeArgs`, `os.Getwd`, and the project. `selectedProjectName` records the checkout (`selectedProjectErr`), which a console read must not do (`TestTheUpdateCheckLookupRemembersNothing`), and the console-read mark is set later, in the pre-run. *Consequence:* the root writes it when it opens the log, reading the project with `selectedProjectConfigReadOnly` (D4324, A4).

**F12. Gap.** Three tests and one owner check pin "a read writes no log": `TestJSONReadsWriteNoLog` (`report_json_test.go`), and Check 310's G7 ("`fugaro doctor --json` files no log", `scripts/live-checks/check310.sh`, its rows in `docs/gcp-live-checklist.md`). `TestARefusedCommandKeepsNoLog` and `TestARefusedFamilyCommandKeepsNoLogAndNoStep` pin that a refused reporter command opens no reporter log, which stays true; the refusal now lands in the root log. Stale wording also sits in `report_failure_line_test.go` and the `apply.go` comment. *Consequence:* T3 changes `TestJSONReadsWriteNoLog` and re-reads the other two; T6 changes the wording; T7 changes Check 310, auditing every before-and-after diff of the log directory it takes, not only G7.

**F13. Gap.** `PersistentPreRunE` runs only after cobra parses the flags and validates the arguments (cobra v1.10.2), and inside it `warnStaleSkills` prints and `fenceCommand` may refuse. A flag error and an `Args` refusal never reach it, and they are the "refused and why" ask 2 names. *Consequence:* the log opens in `cmd/fugaro/main.go`, before `ExecuteContextC`, for the command `root.Find(args)` resolves (D4323). An unknown command and the root itself (`fugaro`, `fugaro --version`, `fugaro help`) leave no log.

**F14. Gap.** Cost and turnover. One `OpenLog` per invocation (directory checks, one directory read, a prune of the same name); the directory can hold several thousand names. The console polls `plan status` about once a minute, so that name's logs turn over in under an hour, and an agent's own `plan status` log can be gone by then. A poll that fails every minute (offline, expired sign-in) becomes the newest failed log, so a bare `fugaro troubleshoot` takes it rather than the person's failed `update`. *Consequence:* D4328: a bare `troubleshoot` passes over the logs of the console's read commands (`consoleReadPaths`, `internal/cli/project.go`) when it picks the newest failure (T5). The PR notes the open timing on a full directory (U2).

**F15. Gap.** An agent has to know where to look. *Consequence:* one sentence in `plugin/skills/working/SKILL.md` naming the directory and the `# exit N` line (T6).

**F16. Exists.** Ask 1's two named fixes ("the reporter migration, or `report.OpenLog` alone") are both per-command. The root log covers every hand-printing command at once; the reporter migration stays the census's own remaining work. *Consequence:* D4326.

**F17. Gap.** `runClaudeLoginBinary` (`internal/cli/accounts_add_login.go`, reached from `accounts pool contribute` through `accounts_pool_personal.go`) gives `claude setup-token` `cmd.OutOrStdout()`. Behind a tee `exec` inserts a pipe: the child loses its terminal, and what the login prints, the token included, reaches the log. `fugaro verify`'s children never had a terminal (`internal/verify` pipes them through `procgroup`), and their output in the log is what an agent wants to read. *Consequence:* the login hands its child the file under the tee (`outputFile`), never the tee (T8); `verify` is unchanged.

**F18. Gap.** Two writes go straight to a process stream inside a command the root logs: `mirrorPublished(ctx, os.Stderr, …)` in `projectcfg_publish.go`, and `openWorkspaceOwner(name, os.Stdout)` in `workspace_wiring.go`. Neither has the command's writer in reach without threading it through. The other direct `os.Stderr` writes are fallbacks for an unset writer (`cloud.go`, `project.go`, `managed_require.go`) or sit in reporter or no-log paths (`managed_apply.go`, `launchWarn`). *Consequence:* accepted: those two lines are missing from the log. Declined in the plan.

**F19. Gap.** Three exempt commands read a secret value from stdin or a prompt: `secrets shared set`, `secrets user set` and `accounts pool contribute` (`secrets_intake.go`). Stdin is never teed, so the value reaches the log only if the command prints it. *Consequence:* a guard test that the root log of each holds no byte of the value read (T3).

**F20. Gap.** A bare `fugaro troubleshoot` that finds nothing exits 1. Logged, it would be the next bare `troubleshoot`'s newest failure. *Consequence:* `troubleshoot` is in the no-log set (T2).

**F21. Gap.** `main.go` calls `WarnUpdateAvailable` after `PrintFailure`; `cmdlog` reads a log's last line. *Consequence:* `Finish` writes the failure line, the update nag, then `# exit N` last (T3). A panic or a second signal (`signalContext` restores the default handler) leaves no exit line; such a log is not known to have failed, as today. Accepted.

**F22. Gap.** Two live flags stream without bound: `runs ls --watch` redraws until every run settles, `logs --follow` follows an execution to its end. The log opens before flags are parsed, and parsing them a second time would double a repeated flag's values. *Consequence:* the no-log set names those two flags (T2), and the root's `PersistentPreRunE`, which sees the parsed values, discards the log when one is set (T3). Cobra's `help` and `completion` resolve to the root at `root.Find` time and open nothing.

**F23. Exists.** `backend.OnPlatform(getenv)` (`internal/backend/platform.go`) already says whether the process runs on a job platform, Batch included. *Consequence:* D4325 uses it, not a second list of variables.

**F24. Exists.** `docs/test-labels/map.json` labels `internal/cli/report*.go` as `report`, and refuses a glob that matches no file. *Consequence:* the new files are named `report_*.go`, so the existing glob covers them and no map edit is needed; each new test file carries its `//fugaro:labels`.

**F25. Gap.** One line buffer shared by stdout and stderr would let interleaved partial writes split a token across two "lines", so the pattern pass misses it, and would confuse the key-block drop. An unterminated `-----BEGIN … PRIVATE KEY-----` line would drop the rest of the log, the exit line included. *Consequence:* the sink keeps one line buffer per stream; the key-block drop ends at its `-----END` line or at the stream's end; `Finish` writes the exit line past the filter (T4, T3).

**F26. Gap.** `fugaro troubleshoot` hands a log to a model as evidence through `redact.Text`, which does not mask home paths; the new header adds `# cwd:` and `# argv:`. *Consequence:* accepted: the model call is the person's own, on their own machine, and already reads the log's output, which holds the same paths. An issue report goes through `redact.Report`, which masks them.

## Decisions

| # | Question | Recommendation | Alternative and its cost | Answer |
| --- | --- | --- | --- | --- |
| **D4320** | How wide does command logging go? | Every command: one log per invocation, opened at the root, except a closed no-log set. Reverses D1352's "reads write no log". | Writers only (D1352 stands; an agent still re-runs reads), or migrate each of ~90 writers one by one (no header, many PRs). | **2026-12-15: the recommendation.** Why: one mechanism covers both asks; per-name retention already bounds reads. Narrowed by D4327. |
| **D4321** | Are `--json` invocations and console polls logged? | Yes, all of them. | Exclude console spawns (needs a console marker env var on every spawn). | **2026-12-15: the recommendation.** Why: an agent's commands are `--json` (F3); a poll evicts only its own name's logs. |
| **D4322** | How are commands that print a secret handled? | A closed no-log set in the census, one reason per command: hidden commands, `git-credential`, `pair`, the live screens (`watch`, `orchestrator run`, `mailbox`). Every other log gets the pattern pass. A test fails a hidden command missing from it. | Log everything and rely on redaction: a missed shape keeps a credential on disk for 14 days. | **2026-12-15: the recommendation.** Why: fail closed on the commands known to print secrets. **Amended after review:** also `troubleshoot` (F20) and the flags `runs ls --watch`, `logs --follow` (F22). |
| **D4323** | Where does the log open? | Resolution: in `main.go`, before `ExecuteContextC`, for the command `root.Find` resolves, named by its command path with dashes. | — | Resolution, no question; amended after review (F13). |
| **D4324** | What does a log hold beyond the output? | Resolution: a header (`# fugaro <version>`, `# argv: …` redacted, `# cwd: …`, `# project: …` or `-`) and a closing `# exit N` line written by `Finish`. The format is one small task (C1) both the writer and `cmdlog` use. | — | Resolution, no question. |
| **D4325** | Does a command inside a cloud job log? | Resolution: no. No log when `backend.OnPlatform(os.Getenv)` is true (F23). | — | Resolution, no question; amended after review. |
| **D4326** | Are the hand-printing writers moved to the reporter? | Resolution: not by this plan. The root log meets ask 1; the reporter migration stays the census's remaining work. | — | Resolution, no question. |
| **D4327** | What happens to commands that already open their own reporter log? | They keep it as today, and the root opens nothing for them: the `reporterCommands` and the seven chain doors (F6). Their log has no header and no `# exit` line; its closing line already says how it ended. A header for them can be a later task. **Amended after review:** the chain-door list was wrong and a static list cannot be right (F6), and opening nothing left their refusals unlogged. The root now opens its log for them too and `openReporter` removes it just before opening its own, so a run that reaches its reporter still has today's one file, and a refusal before that is logged. | One log for all: the reporter reuses the root sink through a non-closing view with live redaction, Terraform's unkept stream rerouted, `loggedOut` de-duplicated; about 12 more files and the riskiest task in the plan. | **2026-12-15: the recommendation.** Why: removes the name collision, the double lines and the unkept streams reaching disk. **Amended text confirmed by the owner 2026-12-15.** |

| **D4328** | Which failure does a bare `troubleshoot` take once polls are logged? | The newest failed log that is not a console read: `cmdlog.Latest` takes a filter, and `troubleshoot` passes one built from `consoleReadPaths`. `troubleshoot <id>` still takes any log. | Accept it: `troubleshoot` prints the ID it took, but its first answer offline is about a poll. | **2026-12-15: the recommendation** (open item O1). |

D4329 and Checks 1290–1299 are reserved and unused.

## Open tensions and open items

None. O1 became D4328; O2 (D4327's amended text) was confirmed by the owner on 2026-12-15.

## UNVERIFIED

- **U1.** Whether every `fugaro` a job's agent runs sees what `backend.OnPlatform` reads (the agent's environment is filtered, docs/agent-env). Settled by T3's implementer reading `internal/runner` and `internal/agent`'s environment builder; if it does not reach the agent, T3 names the gap in its PR (the cost is a log in the job's memory, not a leak).
- **U2.** The cost of `OpenLog` on a directory near its retention ceiling. Settled by a timing the T3 implementer takes on a directory of 10,000 names and puts in the PR.
