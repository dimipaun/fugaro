# Long briefs implementation plan

> **For agentic workers:** REQUIRED SUB-SKILL: superpowers:executing-plans, task by task.

**Goal:** a work item can carry a brief of up to 64 KB, stored in the runs bucket and bound to the approval by its hash.

**Architecture:** the item keeps `brief_sha256` and a summary in `brief`; the text is the object `briefs/<sha256>`. The CLI writes it before the item, the launcher reads and checks it, the daemon sweeps what no item names.

**Spec:** `docs/superpowers/specs/2026-12-30-long-briefs-design.md`

## Global constraints

- An approval covers one exact text. Nothing starts on a missing or different one.
- State schema 8 to 9; a standing approval survives the migration.
- `fugaro update` is the only operator step.
- No confirmation prompt. A message is one line, at most 140 characters.
- One pull request: the parts are of no use alone.

## Review focus

- A patch that writes `brief` alone on an item with a stored brief: the hash goes, and the approval with it.
- The same file added again while the sweep runs: the object is refreshed, not deleted under the new item.
- A daemon that restarts between storing the task and starting the run: the stored task's text is used.
- An installation that has not run `fugaro update`: a long brief is refused with that command.
- A named orchestrator or plan node the sweep cannot read: nothing is deleted.

## Task 1: the state (`internal/orchestrator`, `schemas/`)

- `WorkItem.BriefSHA256 string` (`brief_sha256,omitempty`), after `Brief`; `WorkItemOp.BriefSHA256 *string`; `Spec.BriefSHA256`, set by `SpecOf`.
- `MaxStoredBriefBytes = 64 << 10`, `BriefSummaryRunes = 300`.
- An op with `Brief` and no `BriefSHA256` clears the hash. An op with `BriefSHA256` and no `Brief` is refused. The shape is lower-case hex SHA-256. `outcomesOnly` refuses both.
- `SchemaVersion = 9`; step 8 redigests, leaving out `brief_sha256` (`digestSkippedV8`, which every older list includes).
- Tests: the digest moves with the hash; the clear and refuse rules; a version 8 document's approval and intent digests still match after `Migrate`.

## Task 2: the permission (`internal/backend/gcp`, `internal/infra`, `deploy/terraform`)

- `gcp.BriefsBucketPrefix = "briefs"`, added to `LauncherBucketCondition`; the new title is `fugaro-launchers-runs-tokens-issues-briefs`.
- The present form becomes a historical one that doctor, the plan guard and `LauncherGrantUpgrade` recognize, as they do the two before it.
- The bucket's noncurrent rule gains `briefs/`. Job accounts get nothing.
- Tests: existing condition, hardening, cover and Terraform tests at the new form; an installation with the present form is upgraded and not called a stranger's.

## Task 3: store and commands (`internal/cli`)

- New `work_item_brief.go`: `storeBrief(ctx, bucket, text) (sha, summary string, err error)` and `readBrief(ctx, bucket, sha) (string, error)`, with `errBriefGone` for a missing or different text.
- `backlog add --brief-file`: over 2,000 characters is stored; over 64 KB is refused.
- `orchestrator patch`: `brief_file` in a `work_item_upsert`, replaced before `DecodePatch`; refused beside `brief`. The path is relative to the patch file, or to the working directory for stdin.
- `orchestrator state --item ID`, with `--plan`, `--backlog`, `--name` and `--json`.
- Tests: a 2,695-character file round trip; the limits; the refusal without the permission.

## Task 4: launch (`internal/cli/orchestrator_launcher*.go`)

- `briefFor` starts from the stored text when the spec names a hash; `errBriefGone` blocks the item through `blockUnreadableTicket`'s write; another failure is retried.
- The resident pass compares the stored task with the hash rather than with the summary.
- Tests: the run's task is the file's text; missing and changed objects start nothing and block; a failed read leaves the item; the crash case.

## Task 5: clean-up (the daemon)

- Once a day: list `briefs/`, collect the hashes in every node of the project, delete what none names and is over 7 days old. A node that cannot be read ends the sweep with nothing deleted.
- Tests: a brief named only by a plan node or a named orchestrator stays; an old unnamed one goes; a young one stays.

## Task 6: docs

- The orchestrator docs, the `orchestrator` skill, `docs/bucket-iam/spec.md`, `SECURITY.md` where it lists the launchers' reach, the CLI reference (`go run ./ee/clidoc`), and `docs/releases/v0.54.0.md` with its operator line.
