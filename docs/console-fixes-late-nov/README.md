# Console fixes (late Nov 2026): halt menu, graph window, edit dialogs, Coordinator floor, active listings

**Status (2026-11-28): plan only; nothing is implemented; no task approved.** Every decision is answered by the owner (D3500–D3511) or stated as a resolution the owner approved at the gate (D3512–D3517). Each task still needs the owner's explicit go.

**Spec owner: the owner (Dimi Paun). Date: 2026-11-28.** Checked against `origin/main` at `c5f777f72`.

| File | What it is |
| --- | --- |
| [spec.md](spec.md) | The spec as received |
| [reconciliation.md](reconciliation.md) | Five modules, assumptions A1–A7, findings F1–F30, decisions D3500–D3517 with the answers (D3504 amended at planning), open items O1–O2, UNVERIFIED U1–U4. Wins where it disagrees with the spec |
| [implementation-plan.md](implementation-plan.md) | 21 tasks in five modules and four levels, two contracts, two anticipated contract changes, owner Checks 970 and 971. Nothing in it is approved |
| [implementation-plan.graph.json](implementation-plan.graph.json) | The plan's graph, as `fugaro plan graph` reads it |

## In one paragraph

Three of the spec's five diagnoses are wrong in ways that change the work:

- **Coordinator tab.** It compares versions numerically already. It refuses because its floor was never set after `orchestrator map` shipped (v0.28.0, wired in v0.29.0). Fourteen other floors are null too.
- **Halt button.** It does nothing at all: console writes are refused by design. Moving it means making the kill a real, allow-listed write.
- **Graph.** It reads every plan task (about 892, in 35 plans) with one index query each, every 60 s, then lays out all of them.

The rest holds. The `runs ls` flood is fixed (#3721, #3726), but Cloud Run offers no server-side "running" filter, so active listings are bounded by `backend.MaxRunTime` instead. The licence key and the model and image add forms are the last inline edit boxes.

## Modules

`halt-menu`, `graph-window`, `edit-dialogs`, `coordinator-floor`, `active-listing`: independent of each other. They share only console allow-list files, sequenced by level.

## Numbers

Decisions **D3500–D3517** are taken and **D3518–D3529** are reserved. **Checks 970 and 971** are taken and **972–979** are reserved. Findings (`F`), assumptions (`A`), open items (`O`) and unverified items (`U`) are numbered within this folder.

## Typos fixed in spec.md

None.
