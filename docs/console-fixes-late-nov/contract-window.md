# The window contract (C-WINDOW)

Task **C-WINDOW** of [implementation-plan.md](implementation-plan.md). What it fixes is the document
`fugaro plan status --window --json` prints and a paged `--expand` read returns (**D3533**,
**D3534**, **D3545**), the argv that asks for either, the argument the console's preload carries, and
the state words a drawn node is spelled with (**A3**). The spec's §2 is why the window exists at all:
the graph never finished loading because the read shipped every task of every plan, and the cut is
computed in the CLI rather than filtered in the renderer.

The Go is **GW2a** (`internal/plan/window.go`, the two pure functions) and **GW2b**
(`internal/cli/plan_status.go`, the flags and the read). The console side is
`console/src/shared/planwindow.ts` — the types, the decoder and the argv patterns — which **RW** puts
into the spawn and IPC allow-lists and **GW3** draws. The schema both sides validate against is
`schemas/plan-window.schema.json`, and the document the console's decoder is tested over is
`console/test/fixtures/plan-window.json`. A side that finds this contract wrong or incomplete raises
a change request ([docs/contract-first-decoupling](../contract-first-decoupling/spec.md)) rather than
working around it.

## The document

```json
{
  "plans": [
    {
      "plan": "console-fixes-late-nov",
      "nodes": [
        { "id": "C-WINDOW", "state": "running", "title": "The window contract" },
        { "id": "GW2a", "state": "ready", "title": "The window computed" },
        { "id": "GW2b", "state": "blocked", "title": "plan status --window and --expand" }
      ],
      "edges": [{ "from": "GW2b", "to": "GW2a" }],
      "done_count": 2,
      "more": [{ "after": "GW2a", "count": 3 }]
    }
  ],
  "warnings": []
}
```

| Member | Type | What it is |
| --- | --- | --- |
| `plans` | array | one entry per plan the read found, in the walk's own path order; `[]` when the checkout holds none |
| `warnings` | array of strings | the read's own lines — the sentences the plain read prints for an artifact it could not read — so a plan missing from `plans` is said rather than implied |
| `plan` | string | the plan's id as `plan.IDFromPath` gives it |
| `nodes` | array | the tasks this read hands a renderer, each `{id, state, title}` |
| `edges` | array | `{from, to}`, both ends ids of this plan's `nodes`: `from` is the task and `to` is what it needs, the direction the CLI's wire edges already carry (contract §6.22) |
| `done_count` | integer ≥ 0 | how many of the plan's tasks are closed: a task whose latest run's outcome is done counts whatever its merge mark, and a cancelled task counts (D3708, A3) |
| `more` | array | one entry per cut point, `{after, count}`: `after` is the drawn node the chain was cut after and `count` is how many nodes that cut hides, at least 1 |
| `next_page` | string or null | only on an expand: the token that reads the page after this one, `null` (or absent) when this answer is the last page |

**Which nodes a window holds.** Every open task of every plan — the four states below — and, behind
each of them, the tasks its chain reaches downstream up to three hops. What a chain reaches past the
third hop is not drawn: it is one `more` at that cut point, carrying the number of nodes it hides. No
done or cancelled task is drawn; the plan's closed work is its `done_count`, which is the "N done"
node (D3533) and pages in on demand. An edge is drawn only when both of its ends are drawn.

**The states.** The vocabulary is the plain read's own (`plan.State`'s six words, `PLAN_STATES` in
the console): `running`, `blocked`, `ready` and `not-started` for the open work A3 maps, and `done`
and `cancelled` on an expanded done page. A cancelled task counts in `done_count` (A3) and keeps its
own word, so the two words are never folded into one. A window's own `nodes` never carry a closed
word, and a page never carries one that belongs to the other page.

**Which read answers what.** `--window` is the first paint: every plan, its open window, no
`next_page`. `--expand` answers for **one** plan — the renderer already holds the rest — and its
`nodes` and `edges` are one page of that plan's closed or cut work:

- `--expand <plan>` — the done page: the plan's closed tasks, in the read's stable
  order.
- `--expand <plan> --node <after>` — the page behind the cut point whose `after` is that node: the
  nodes that cut hides, in the same stable order.
- `--page <token>` — the page after the one that answered with that `next_page`.

`done_count` and `more` are the plan's own facts and are repeated unchanged on every page, so a page
never moves the "N done" count or drops a "+N more". `next_page` is non-null exactly while a further
page exists. **A page's size is the read's own** (`plan.Expand`'s `size`, GW2a, 100 nodes), and
nothing on this side holds a document to it: an answer the read made too big is a CLI defect rather
than a document a console refuses, and an `--expand` asks for the plan it already knows (GW2b).

## The argv

`plan status --window --json` prints the document above. `--expand` is the paged read of one plan:

| Word | Grammar | What it is |
| --- | --- | --- |
| `--window` | a flag | the window of every plan |
| `--expand <plan>` | the plan word | the paged read of that plan |
| `--node <node>` | the node word | the cut point to page, for `--expand` |
| `--page <token>` | the page word | the page to answer, from a previous `next_page` |

- `--window` and `--expand` are alternatives: naming both is refused in one line, and naming neither
  prints what `plan status --json` prints today, unchanged (D3534's amendment).
- **A plan word** is one or more `[a-z0-9][a-z0-9-]*` segments joined by `/`: no segment is empty, so
  there is no `..`, no leading `/` and no `//`, and the first character of a segment is never `-`. A
  plan's id nests (`secrets-brokering/image-secrets`, GW1a's own example), which is why the plan and the node are two words
  rather than one `<plan>/<node>` — a node id is read as the plan-task half of a plan task id, with
  no `/` of its own.
- **A node word** matches `^[A-Za-z0-9][A-Za-z0-9._-]*$` — one element of a plan task id, the rule
  the launcher already applies to `--plan-task` (`task.PlanTaskElemRE`), so every id a launch could
  have named is one this read can be asked to page.
- **A page word** matches `^[A-Za-z0-9_=]{1,256}$`. It is **opaque**: nobody parses it, and it is
  passed back with the same `--expand` and `--node` words that answered with it. A token this read
  never minted, or one handed to a different plan or cut point, is refused in one line.
- An unknown plan word is refused in one line **against the plans the read discovered**: it is never
  joined into a path and never read as one (GW2b). A `--node` naming no cut point of that plan, and a
  `--page` the read cannot place, are refused the same way — one line each, naming the word.
- These three patterns live in `console/src/shared/planwindow.ts` (`PLAN_WINDOW_PLAN_RE`,
  `PLAN_WINDOW_NODE_RE`, `PLAN_WINDOW_PAGE_RE`), beside `planWindowRequestProblem(request)`, which
  answers `''` for a request the grammar admits and one line naming the word it refuses — so RW
  checks a request **before any child is spawned** with the same function the request's own type is
  written from, and a word outside this grammar never reaches a spawned child.

## The preload argument

The renderer asks through the preload's own `planStatus`:

```ts
planStatus({ window: true })
planStatus({ expand: 'console-fixes-late-nov', node: 'GW2a', page: 'page3' })
```

`node` and `page` are optional and are carried only by an expand. `all` and `noMerges` are the
surface's own, and a request naming none of the four window words is the plain `plan status --json`
read the console has always asked for (what I-WINDOW sends when the CLI behind the window floor
answers): `planWindowRequestProblem` admits it rather than refusing a word it does not own. The
console's cache key for `plan.status` covers all four members, so a page is never answered from the
window's cache entry (RW).

## The decoder

`console/src/shared/planwindow.ts` holds the types and the decoder the renderer reads the document
through: `decodePlanWindow(raw, where)` answers `Decoded<PlanWindowDocument>` — a value, or the skew
every other document's refusal becomes.

It refuses **by name**, with the wire path of the field, exactly what `schema.ts` refuses: a document
that is not an object (`not-an-object`), a missing or wrongly typed member (`missing`, `not-a-string`,
`not-an-array`, `not-a-number`), a `state` outside the vocabulary (`unknown-value`), a `next_page`
outside the page grammar (`unknown-value`), a `done_count` below 0 or a `count` below 1
(`not-a-number`), a node id carried twice in one plan (`wrong-shape`, the name for a document that is
not the shape this door admits), and an edge end naming a node that plan's `nodes`
does not carry (`unknown-value`, the name for a value that is not a member of the closed set it
belongs to). A member it does not know is **skipped**, never refused ("Independent components ignore
what they do not know", `CLAUDE.md`): a document from a newer CLI must draw in an older console.

The spelling of a **plan id** and of a **node id** is not checked here. They are a plan's own names —
text out of a repository's artifact, the same way a task's title is — and a window that vanished
whole because one task id carried a character the argv grammar does not take would hide a graph to
protect a control. What the grammar governs is the argv, where a word is checked before a spawn; the
fixture's own ids are held to the node word's pattern in `planwindow.test.ts`, which is where "every
id this document carries is one `--node` can name" is pinned for the tree's real plans.

## What the document does not carry

Releases, the streams catalogue, estimates and the read's totals stay `plan status --json`'s: the
console already reads that document for the graph's chrome, and a box or a figure carried twice is
two places it could disagree. The window is the tasks, the edges between them, the count of what is
closed and the cut points — nothing that a renderer could have derived from the full read anyway.
