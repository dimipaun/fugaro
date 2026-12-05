# The per-plan summary and quiet-fold contract (C-PLANSUM)

Task **C-PLANSUM** of [implementation-plan.md](implementation-plan.md). It fixes two things the
graph window's source read needs: the per-plan summary document the index's fold keeps and the
window reads (**D3710**), and the one `quiet` node a window folds dormant plans into (**D3709**). The
spec's §4 is why: `plan status --window` took 33 s over this repository's 42 plans because it made one
query per plan, each returning every run of that plan with its whole launch and record attached (F26).

The Go is `internal/runindex/plansum.go` — the shapes, the document path and the reader interface —
and `internal/runindex/plansum_stub.go`, the reader the window compiles against until the fold's real
one lands. The fold that writes summaries is **GF2** (`internal/runindex/fold.go`,
`firestore.go`, `reindex.go`); the window that reads them, and the `quiet` field, is **GF3**
(`internal/cli/plan_status.go`, `internal/plan/window.go`); **I-PLANSUM** wires the real reader in and
deletes the stub. The console side is `console/src/shared/planwindow.ts` and its fixture,
`console/test/fixtures/plan-window.json`; the schema both sides validate against is
`schemas/plan-window.schema.json`. A side that finds this contract wrong or incomplete raises a
change request rather than working around it.

## What each side may rely on

- **The fold is the summary's only writer** (D3710). It writes a plan's summary in the same leased
  write that folds one of its runs, and backfills a plan with no summary on its next pass; `runs
  reindex` rebuilds them all. `plan status` **reads** summaries and never writes one — a reader that
  wrote the index would be a second, unleased writer — so an index the fold has not reached answers
  no summary for a plan, and the window reads that plan the old way and writes nothing.
- **A summary is derived from runs and nothing else.** The fold reads the runs bucket, not a plan's
  graph, so a task's `state` is the run's own `runstore.Status` and the graph-derived states
  (`blocked`, `ready`, `not-started`) are the window's to compute from the plan and these summaries.
  The fold never invents one.
- **A plan with no summary is absent, not an error.** `Summaries` returns one entry per plan it could
  read; a plan it has none for is simply not in the map.
- **The window's recent-entries query covers the gap.** After the summaries, the window makes one
  range query for index entries with a `plan_task` whose `updated_at` is after the oldest summary's
  `updated_at`, and lays those over the summaries, so a run launched since the last fold shows and a
  plan with one is never quiet. The RTDB overlay carries no plan task, so it cannot be the source of
  that gap.
- **`quiet` is optional on the wire.** A read that folded no dormant plan omits it, and a console
  that predates it (or one reading a document without it) draws its window without the node — the
  rule "independent components ignore what they do not know".
- **A reader skips a field it does not know.** The summary carries no version of its own: a field the
  fold gains later is a field an older reader ignores, and only a field this contract names with a
  value outside its shape is refused.

## The per-plan summary document

One document per plan the index's entries name, `planSummary/<id>`, as `runindex.PlanSummary`.

| Field | Firestore type | Meaning |
| --- | --- | --- |
| `plan` | string | the plan's id, as `plan.IDFromPath` gives it, and the key the reader's answer is returned under |
| `updated_at` | timestamp | when the summary was last written; the moment the window's recent-entries query is measured from |
| `tasks` | map | one entry per plan task a run worked on, keyed by the plan task id the run's launch recorded, each a `TaskLatest` (below) |

`TaskLatest` is one task's latest run:

| Field | Firestore type | Meaning |
| --- | --- | --- |
| `run_id` | string | the latest run's id |
| `state` | string, absent when the record settled no status | the run's `runstore.Status` (`running`, `succeeded`, `failed`, `unreviewed`, `infra_error`, `cancelled`, `halted`) |
| `outcome` | string, absent when the run recorded none | the run's `runstore.Outcome` (`ready`, `draft`, `none`, `reviewed`, `artifacts`) |
| `pr` | integer, absent when the run recorded none | the pull request the run recorded |
| `at` | timestamp | when the run last changed: the index entry's own `updated_at` |

A task with no run has **no entry** in `tasks`: the window computes its graph-derived state from the
plan. `state` and `outcome` are the run's two own facts, not a task state the fold decides: what the
window makes of them — a task whose latest run's outcome is `ready` counts closed, whatever its merge
mark (D3708) — is the window's rule.

### The document path

A Firestore document id may not contain `/`, and a plan id nests (`plans/<stem>`,
`<dir>/<subdir>`), so `runindex.PlanSummaryDocumentID` spells each `/` as `_`. The segments of a plan
id are `[a-z0-9][a-z0-9-]*`, so `_` never occurs in one and two plan ids cannot land on one document.

### The reader

```go
type PlanSummaryReader interface {
    Summaries(ctx context.Context, plans []string) (map[string]PlanSummary, error)
}
```

`Summaries` reads one summary per plan in `plans` and returns them keyed by plan id. It answers a
plan it has none for by leaving it out, and returns an error only for a read that could not be made
at all. Until the fold's real reader lands, `runindex.NoPlanSummaries` answers no summary for every
plan, which is exactly what an index that has folded no plan looks like — so a build between
C-PLANSUM and GF2 behaves as one whose fold has not reached any plan, and the window reads the old
way. I-PLANSUM deletes that stub.

## The window's `quiet` node

```json
{
  "plans": [ { "plan": "graph-fast", "nodes": [], "edges": [], "done_count": 3, "more": [] } ],
  "warnings": [],
  "quiet": { "count": 2, "plans": ["plans/2026-08-01-abandoned", "legacy-console"] }
}
```

| Member | Type | Meaning |
| --- | --- | --- |
| `quiet` | object, optional | the one "N quiet plans" node (D3709); omitted when the read folded no plan |
| `quiet.count` | integer ≥ 1 | how many plans are folded into the node |
| `quiet.plans` | array of strings | the folded plans' ids, in the walk's own path order; its length is `count` |

A plan is quiet when it has no running or ready task and no run in 14 days. A quiet plan is folded
out of `plans` and into this one node rather than drawn; the node expands on demand, reading the
folded plans by id. The member is optional on the wire and omitted when nothing is quiet, so a
document from a CLI without the node — or one whose fold found no dormant plan — decodes and draws as
it always has (`console/src/shared/planwindow.ts`, `decodePlanWindow`).
