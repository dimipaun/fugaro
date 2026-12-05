# Provider routes onboarding

**Status: plan only; nothing is implemented; no task approved.** Every decision is answered.

**Owner:** Dimi Paun (the spec's header names none). Reconciled and planned 2026-12-04 against
`origin/main` at `2b8b73234`.

A user who wants a model served through OpenRouter, in a project set up with `fugaro setup`, should
not have to learn a config block or discover an ordering by failing. The spec came from one such
session. By the time it was reconciled, `models add` (#4658) already creates the OpenRouter route, so
the plan covers what is left: the first-key ordering, a stale help paragraph, and the setup guidance.

| File | What it is |
| --- | --- |
| [spec.md](spec.md) | The spec as received. No typo was fixed |
| [reconciliation.md](reconciliation.md) | Assumptions A1–A4, findings F1–F10, decisions D3730–D3737 with the owner's answers (D3730–D3733 amended after review), open items O1–O3, UNVERIFIED U1–U3. **Where it disagrees with the spec, it wins** |
| [implementation-plan.md](implementation-plan.md) | Three independent tasks (T1, T2, T3), one level, no edges. Nothing in it is approved |
| [implementation-plan.graph.json](implementation-plan.graph.json) | The plan's graph, as `fugaro plan graph` reads it |

**The owner's answers:**
- **D3730:** four modules and drop spec item 5, as recommended; the map later reduced to three (D3736).
- **D3731–D3733 (amended after review: moot):** the `provider add` verb, a built-in preset, refused
  in an agent session. Answered as recommended before F1 was found; superseded by D3736.
- **D3734:** reword the `accounts add` help and closing line.
- **D3735:** name the credentials-service ordering in messages and docs only.
- **D3736:** drop `provider add` and keep three small modules.
- **D3737:** the `allow_data_to: *` default of `models add` is an open item, not a task.

**Numbers reserved:**
- Decisions **D3730–D3739**: D3730–D3737 used, D3738–D3739 unused.
- Checks **1000–1009**: none used.

Both blocks were checked free on `main` and in every open pull request's documents (highest seen:
D3719 and Check 991).

**What waits on something external:**
- the owner's go for each task;
- U1, an owner-run `fugaro run`, before T2 writes its paragraph;
- O1 (the route's default breadth) and O3 (an undiagnosed Cloud Build `credential` step failure) are
  the owner's and need no task here.
