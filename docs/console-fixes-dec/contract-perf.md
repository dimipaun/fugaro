# The stage-timing contract (C-PERF)

**Status: written with the plan's task C-PERF. The names, the record shape and the timer below are
frozen; the rest of the plan is still unapproved.**

This document is the contract [implementation-plan.md](implementation-plan.md) asks C-PERF for, and it
is what the tasks that follow read instead of each other's code. The types and the validator live in
[`console/src/shared/perf.ts`](../../console/src/shared/perf.ts), the timer is
[`console/src/renderer/perf.ts`](../../console/src/renderer/perf.ts), and
[`console/test/unit/perf.test.ts`](../../console/test/unit/perf.test.ts) holds the two to each other.
The decision behind it is **D3715** (stage timings go to an always-on local log, one line per graph
or coordinator load), and the finding it answers is **F31** (no stage timing exists).

Three tasks are written against it and import nothing from each other: **GF4** reports the Graph
screen's stages, **CL2** the Coordinator's, and **GF7** receives the record in the main process and
writes it to a rotated log file. **I-PERF** joins the three end to end.

## The operation and the member

| | |
| --- | --- |
| IPC operation | `perf.log` (`PERF_LOG_OPERATION`) |
| preload member | `logPerf(record): Promise<ConsoleReply>` (`PERF_LOG_METHOD`) |
| argument | one `PerfRecord` |
| reduced view | none — it answers in the reduced mode and during a lapse |

The operation and the member are added to the console's allow-lists by GF7, not here. This module
declares their names so GF7's `CONSOLE_OPERATIONS` row, its `ArgumentKind`, the preload row and the
timer all spell them the same way.

## The record

```ts
type PerfScreen = 'graph' | 'coordinator'
type PerfStage = 'fetch' | 'transform' | 'layout' | 'render'

interface PerfRecord {
  screen: PerfScreen
  stages: Partial<Record<PerfStage, number>>   // whole ms, 0 … 599999
  nodes: number                                // 0 … 99999
}
```

- **The two sets are closed.** A screen or a stage outside them is refused, not ignored: the log is
  read by a person looking for one screen's numbers, and a word this build does not place is a line
  nobody can use.
- **`stages` is partial.** A load runs the stages it runs: a cached paint lays nothing out, and a
  load that failed before render measures `fetch` alone. Every value it does carry is a non-negative
  integer under `PERF_STAGE_MAX_MS` (600000).
- **`nodes`** is a non-negative integer under `PERF_NODE_MAX` (100000), the graph this console draws.
- **The keys are exact.** `screen`, `stages` and `nodes`, and nothing else, at the record's top level
  and inside `stages`. Unlike a document between two separately deployed binaries, this payload
  crosses one channel of one app, so an unknown key is refused rather than ignored.

`isPerfRecord(value)` is the whole of the reading and answers a boolean. GF7's `ArgumentKind` runs
it in `validateArguments`, so a record the log accepts is a record this module admits and nothing
else; the renderer runs it too, before it sends, so what reaches the channel is always a record the
main process would accept.

## The timer

```ts
interface StageTimer {
  stage(name: PerfStage, milliseconds: number): void
  finish(nodes: number): void
}

function stageTimer(screen: PerfScreen): StageTimer
```

One load, one timer. A screen calls `stageTimer(screen)` once, records each stage as it finishes
(rounded to whole milliseconds), and calls `finish(nodes)` when the load is done. `screen` is fixed
at construction, so a caller cannot report another screen's load, and the stage map is copied at
`finish`, so a later `stage` call cannot change a record already sent.

`finish` does two things, in this order: it writes the record to DevTools (`console.debug`, under the
label `[fugaro perf]`), and, when the preload bridge carries `PERF_LOG_METHOD`, it hands the same
record to the main process. The bridge is read structurally off `globalThis.fugaro` at that moment —
the screens do not receive it — and a build whose bridge is missing, or has no such member, sends
nothing and is not an error. A record the validator refuses is written to DevTools and not sent: a
load never fails because a timing could not be reported.

## The one edit outside C-PERF's own files

`console/test/unit/screen-literals.test.ts` pins, as exact sets, the shared modules and the whole
renderer tree it scans, on purpose: "a module added to the renderer is a deliberate edit here".
`../../shared/perf.ts` joins the shared list and `perf.ts` joins the renderer list; those two entries
are the whole of the change to that file. C-PERF adds no dependency, no build step and no fixture.
