# Cross-repository context

**Status: plan only; nothing is implemented; no task is approved.** Answering a decision approves no task; each needs the owner's own go.

**Spec:** issue #5523, see spec.md for its title. **Spec owner:** paulkore (2026-12-14). Narrowed 2026-12-15 by the owner to Ask 1 in three slices, build-system agnostic. **Reconciled against** `origin/main` at `762e5d18d0`.

| File | Role |
| --- | --- |
| [spec.md](spec.md) | The issue as received (title and body); no typo fixed |
| [reconciliation.md](reconciliation.md) | Findings F1-F16, decisions D4250-D4258 (answered 2026-12-15), tension T1, UNVERIFIED U1-U5. **Wins over `spec.md`** |
| [implementation-plan.md](implementation-plan.md) | Slices A (`context-ref`), B (`bitbucket-context`), C (`fan-out`); 15 tasks, six levels, critical path A0, A1, B3, B4, I-bb, D1 |
| [implementation-plan.graph.json](implementation-plan.graph.json) | The plan's graph, read by `fugaro plan graph` |
| [context-ref-grammar.md](context-ref-grammar.md) | The context entry grammar and the launcher's ref resolution |
| [fence-note.md](fence-note.md) | What the verify fence does and does not confine for a context tree |
| [bitbucket-context-design.md](bitbucket-context-design.md) | Bitbucket context reads through the proxy |
| [usage.md](usage.md) | Fan-out, the pinned context ref and the report, one line each |

Numbers taken: decisions D4250-D4259 (D4250-D4258 used), Checks 1250-1259 (1250 planned).
