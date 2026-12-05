# Console fixes (December 2026): native menu, flat Live and watch, one scroll, fast graph, live Coordinator

**Status (2026-12-04): plan only; nothing is implemented; no task approved.** Every decision is answered by the owner (D3700–D3715) or stated as a resolution (D3716–D3719). D3704, D3705, D3710 and D3714 were amended after review and wait on the owner's confirmation (O3). Each task still needs the owner's explicit go.

**Spec owner: the owner (Dimi Paun). Date: 2026-12-04.** Checked against `origin/main` at `14e17d797`, with live reads on project `fugaro`.

| File | What it is |
| --- | --- |
| [spec.md](spec.md) | The spec as received |
| [reconciliation.md](reconciliation.md) | Five modules, assumptions A1–A6, findings F1–F41, decisions D3700–D3719 with the answers, open items O1–O3, UNVERIFIED U1–U3. Wins where it disagrees with the spec |
| [implementation-plan.md](implementation-plan.md) | 39 tasks plus one contract change held in reserve, in five modules and five levels, with three contracts and owner Checks 1010–1012. Nothing in it is approved |
| [implementation-plan.graph.json](implementation-plan.graph.json) | The plan's graph, as `fugaro plan graph` reads it |

## In one paragraph

Three of the spec's diagnoses are wrong in ways that change the work:

- **Graph.** No call is synchronous, and layout already runs in a worker. The late-November window shipped in v0.32.0 but is never used, because its console floor is still null. Turned on, it would not help as built: it took 33 s and returned 951 of 1003 nodes. A task counts as done only when its merge is known, and the read fetches every run of every plan, one plan at a time.
- **Coordinator.** It is not blank on console 0.129.0. It lists only orchestrators whose daemon holds a lease, and none does.
- **Multi-repo runs.** A run writes one repository. Its other repositories are read-only context.

The rest holds. The More button, the repo grouping and the inner scrollers all exist as described.

## Modules

`app-menu`, `flat-live`, `one-scroll`, `graph-fast`, `coordinator-live`: independent of each other. They share only console files (`entry.ts`, `flight-deck.css`, `base.css`, `version.ts`, `schema.ts`), which are sequenced by level.

## Numbers

Decisions **D3700–D3719** are taken (main's highest was D3689, and the open pull requests carry none higher). **Checks 1010–1012** are taken and **1013–1019** are reserved (main's highest is 1000). Findings (`F`), assumptions (`A`), open items (`O`) and unverified items (`U`) are numbered within this folder.

## Typos fixed in spec.md

None.
