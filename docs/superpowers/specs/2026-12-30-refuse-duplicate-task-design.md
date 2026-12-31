# Refuse a launch whose task is already running (#7531)

## Why

The same `fugaro run --task-file …` was entered twice, 87 seconds apart. Both runs did all the work: two near-identical pull requests, two prereleases. The duplicate check covers only `--plan-task` launches.

## Behaviour

A launch with no `--plan-task` is refused, with nothing started, when a run still going has the same repository, ref, workflow, recipe and task text:

```
run a1b2, started 1 minute ago, is already doing this task; to launch it again: --allow-duplicate
```

- **Still going** is the plan-task check's own meaning: launching, pending, running, or paused with the pause standing. Whoever launched it.
- **The text** is compared whole, as stored. A shared title is not a match.
- **The ref** must match: the same brief on another branch is a backport.
- **The workflow and recipe** must match too: otherwise it is different work (owner, 2026-12-30, #7586).
- **An A/B shadow run** never refuses, with or without `--plan-task`: it opens no pull request.
- **A finished run never refuses**, even one that left a pull request.
- **`--attach` files** are not compared: the same text over other files is refused, and needs `--allow-duplicate`.
- **`--allow-duplicate`** launches anyway, with a one-line note naming the run.
- **Checked:** a plain launch, `--attempts`, `--change-set` and `--fan-out`, once and before any run starts. The attempts of one batch never refuse each other.
- **Not checked:** `--pr`, `--continues`, `--retry`, reviews, the orchestrator's own launches, and a repeated `--run-id`, which still reports its own launch.
- **A set names its member:** a refused `--change-set` or `--fan-out` names the repository and the run.
- **Unreadable run records:** one warning, and the launch goes ahead.

`--plan-task` launches otherwise keep their check unchanged.

## Approaches

1. **Refuse, with `--allow-duplicate`** (picked by the owner, 2026-12-30). Nothing is spent, the exit code reaches agents and scripts, and it matches `--plan-task`. A deliberate repeat costs one flag.
2. **Warn and launch** (the issue's proposal). The second run spends until someone reads the line and cancels, and it needs a new `--json` field.

## How

In `internal/cli/run_duplicate.go`, `refuseDuplicate` (was `planTaskDuplicate`) returned early when there is no plan task; the new check goes there, so its four callers are covered. They also pass the task text and ref. It reads the repository's runs through `loadRowsResumers` with `noCache`, over `runInFlightWindow` (about a day) rather than 90 days, then reads the stored task of the runs still going and compares. An older run a pause still holds is found from the repository's pause records, not from its history.

Known limit: a pause of such an older run, overdue by more than that window, is missed; `fugaro doctor` names it.

Known limit: two launches in the same few seconds can both pass, as with `--plan-task`.

## Also changes

- `fugaro run` help for `--allow-duplicate`, and the generated `website/content/cli-reference.md`.
- `plugin/skills/parallelism/SKILL.md`: `--allow-duplicate` on every redundant attempt after the first, with or without `--plan-task`.
- `plugin/skills/working/reference/launch.md`: a row for the new refusal.
- Existing tests that launch one text twice, where they now meet the refusal.

## Tests

Refused on the same text; launched on another ref, another text under the same title, a finished run, `--allow-duplicate`, and unreadable records; a paused run refuses; `--attempts` is refused by an outside run and not by its own.

## Not doing

No fuzzy matching, no `--json` field, no check against finished runs or open pull requests.
