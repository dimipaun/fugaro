# Spec: `fugaro doctor` output a human can read

## Problem
`fugaro doctor` sits silent while it reads IAM, buckets and jobs, then prints in three different layouts: the default view (`!`/`○` lines grouped "Needs you" / "Yours to decide"), `--security` (the same block repeated, then `info x:` lines), and `--all` (a flat list of `info`/`warning` lines that repeats the warnings in other words). Many lines run 300–1000 characters and name design internals (a design section, decision numbers, Check numbers, spec paths). The default view cuts sentences mid-way with "…". The header count does not match the list (11 warnings, 8 shown). The same finding reads differently in two views (orchestrator-unit). Advice names a command the user just ran (`fugaro update`, "0.9.0 or later, in that repository's checkout"). `orchestrator-state-size:` prints empty. A stray `project:`/`secrets:` footer follows `--all`. "see: `fugaro doctor --all`" sends the user to a second command for two lines. Identical lines repeat (image-env ×7). Security findings and housekeeping are not ranked.

## Requirements
D1. Progress while it works: a spinner naming the check group and n/N; independent read-only checks run in parallel, each with a timeout.
D2. One layout for every mode (default, `--security`, `--all`): findings grouped (Security first, then Installation, Credentials, Orchestrator, Jobs & images, This repository), the mode only choosing which findings show.
D3. One line per finding: glyph (⚠ warning, ✖ failed, ○ to decide, · info), id, a statement of at most 140 characters, never cut mid-sentence; then at most one `fix:` line with one command, or none.
D4. The long explanation moves behind `fugaro doctor --explain <id>` and `--json`; no design-internal names (decision, Check or section numbers, spec paths) on screen.
D5. Info findings are hidden by default and counted ("· 19 checks OK"); repeats fold into one line ("7 jobs: image environment OK"); a finding's details print in place instead of "see: fugaro doctor --all".
D6. A summary at the end, as `fugaro update`'s: counts that match what is listed, a numbered To do list, the log path.
D7. Advice is re-checked against the installed version and state: never a command the user just ran or that no longer exists in that form.
D8. A test fails on a finding line over 140 characters or a fix line with more than one command; a test pins the default screen's line count for a healthy fake project.
D9. Off a terminal and in an agent session: the same structure, no ANSI; `--json` keeps its fields (add only).

## Bugs seen (file and fix)
E1. The header count does not match the findings listed.
E2. orchestrator-unit's headline and its `--all` line disagree.
E3. token-signers-2 and job-token-grant advise `fugaro update` in a form that is stale.
E4. `orchestrator-state-size:` prints with no value.
E5. A `project:`/`secrets:` footer prints after `--all`.

## Builds on
docs/update-output: S1 (no line for a no-op step) and S2 (the summary block).
