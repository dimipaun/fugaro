# Command logs

Owner: Dimi Paun. Written 2026-12-15 from the owner's words: "create spec for issue 5661", the issue below, as filed, unchanged.

## Issue

### #5661: Every command that changes state writes a local log; consider logging all commands

## What happened

On 0.41.2, an onboarding session ran `project policy publish`, `project repos set` and `accounts allow`, and none left a file in `$XDG_STATE_HOME/fugaro/logs/`. Only commands on the reporter get one (`update`, `run`, `image build`, `config publish`, `project repos add`, `secrets set`, …); the rest are excused in `internal/cli/report_exempt.go`. Among those:

- `project policy publish` (line 297): "publishes the operator's policy, printing its own account of the write by hand". It writes the **published policy node**, which every run and the credentials service read. After the fact, `fugaro troubleshoot` cannot read it and nothing records what it wrote. The census itself calls this "the migration's remaining work rather than a design decision".
- `project repos set` (line 301) and `accounts allow|deny` (lines 241–242): they write the local config, which keeps a backup. They still leave no trace of the command, its arguments or its output.

## Asks

1. **Every command that changes state writes a log**, whether it changes the cloud, the published nodes or the local config. Start with `project policy publish`, then the other exempt writers. The fix can be the reporter migration, or `report.OpenLog` alone for a command that keeps its hand-printed output.
2. **For the owner to consider: log every command, reads included.** An agent working beside a person checks results after the fact: what a command printed, whether it was refused and why, which project and directory it resolved. Today a read (`policy show`, `repos status`, `doctor`, `diagnose`, `validate`) leaves nothing, so the agent re-runs the read, or asks the person to paste output they already saw. A log per invocation (argv with secrets redacted, cwd, the selected project, exit code, output) would make that verification a file read. Retention can stay as it is.

