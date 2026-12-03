# Check 800: the selected run is measured, and a broken pin breaks it

**Owner-run. No agent runs any step of it.** It dispatches three real CI runs
and pushes one throwaway branch.

The check proves the selector is real end to end: a selected run is faster than
a full one, and a selected run fails a change it can reach. It is the one
measurement of [`docs/ci-affected-tests/`](README.md) — CS9 of the
[implementation plan](implementation-plan.md).

## Run it

From a checkout of this repository, with `gh` authenticated for it:

```sh
bash scripts/live-checks/check800.sh --dry-run   # prints the plan, calls nothing
bash scripts/live-checks/check800.sh             # the check
```

`--dry-run` first: it names every read, write and dispatch and makes none. The
check itself needs `bash`, `mktemp`, `python3`, `git` and `gh`.

It refuses a coding agent's session and a traced shell (`bash -x`), and never
touches `.github/workflows/`.

## What it runs

1. **base** — the last successful `ci (full)` run on `main` (R2). The throwaway
   branch starts at that commit.
2. **selected-run** — `gh workflow run ci --ref <branch>` on a commit that
   changes nothing: the selector's own "nothing changed since `<base>`", an
   empty leg set and a skipped shard job. It must be titled `ci (selected)`,
   must succeed, and its wall time is read.
3. **full-run** — `gh workflow run ci --ref <branch> -f full=true` on the same
   branch. It must be titled `ci (full)`, must succeed, and its wall time is
   read.
4. **speedup** — the selected run against the full one. The selected run has to
   be the faster.
5. **strace** — the nightly's `strace -f` (traced) against the full dispatch
   (untraced): whether the trace is worth its cost on `ubuntu-latest`. This is
   the figure CS2b's flag follows; the [README](README.md) records the choice.
6. **pin-commit** — one Docs pin's sentence is broken on the branch. The
   sentence is `docs/ci-affected-tests/README.md`'s "one exception to the
   2026-11-07 ruling", pinned by `internal/cli`'s
   `TestCIDocsSayASelectedRunIsTheDefaultAndAFullRunPrecedesATag`. A change
   under `docs/` is a documents-only change, so the selector runs the Docs
   readers (R7).
7. **pin-fails** — `gh workflow run ci --ref <branch>` on the broken pin. The
   selected run must **fail**, and its failed log is read for the Docs test's
   name. A selected run that passed would be a selector that never ran the test
   the change can break, which is the one direction it may not fail in (R8).
8. **branch-removed** — the throwaway branch, on this checkout and on `origin`.

## Reading the result

One block on stdout, `CHECK 800 RESULT`, one `FACT <key>` line per row, then
`CHECK 800 RESULT END (exit N)`. A row reads **PASS**, **FAIL**, or **NOT
MEASURED** (a row that could not be measured for a reason that is not a
finding).

- exit **0**: every row PASS.
- exit **1**: a row FAIL.
- exit **2**: a row could not be measured, or a guard stopped the run.

The three runs are left where they are — they are the evidence the block reads
— and the throwaway branch is deleted on every way out.

## When it cannot measure

- **No successful `ci (full)` on `main`:** the base row is refused. Run one:
  `gh workflow run ci --ref main -f full=true`.
- **The base commit is not in this checkout:** fetch it (`git fetch origin
  <sha>`) or run the check from a full clone.
- **No nightly yet:** the `strace` row is NOT MEASURED. The nightly is the one
  traced run; wait for one, or name one with `CHECK800_NIGHTLY_RUN`.
- **The pinned sentence moved:** the `pin-commit` row is NOT MEASURED. Move the
  sentence in `check800.sh` (`PIN_SENTENCE`) with it.
