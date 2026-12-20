# `fugaro update` output

**Status: plan only; nothing is implemented; no task approved.** Every decision is answered (D4444's amendment confirmed 2026-12-18).

**Spec owner:** Dimi Paun. Received, reconciled and planned on 2026-12-18, against `origin/main` at `c3250f7a74`.

`fugaro update` prints a screen a person can read: a line only for a step that did something, short image names,
a warning once, nested commands kept quiet, every line in the log, and a summary at the end with a To do list and
the log's path. Two bugs seen in the same run are fixed (a false `image build` advice, the project config
generation going back), and the runs-in-flight check gets faster.

| File | Role |
| --- | --- |
| [spec.md](spec.md) | The spec as received |
| [reconciliation.md](reconciliation.md) | Modules, findings F1–F17, decisions D4440–D4444 with the owner's answers, resolutions D4445–D4454, open items O1–O2, UNVERIFIED U1–U5. **It wins over the spec** |
| [implementation-plan.md](implementation-plan.md) | 18 tasks in three slices and five levels, the critical path, the shared files and Checks 1410–1411. Nothing in it is approved |
| [implementation-plan.graph.json](implementation-plan.graph.json) | The plan as `fugaro plan graph` reads it |

**Numbers taken:**
- decisions D4440–D4459: D4440–D4454 used, D4455–D4459 reserved and unused;
- Checks 1410–1419: 1410–1411 used, 1412–1419 reserved and unused.

The blocks start above D4439 and the Checks 1370–1379 that docs/fixes-after-0-43-0 reserves, the highest on `main`; no pull request was open.

**What this amends.** D3474 (the `=` unchanged mark): no longer drawn on the update screen (D4441). D3477 (re-plans of
the installation root): the notice is log-only now, and P2b plans the root twice on a version change, once before the policy node and once for
the credentials image after it (D4443, amended 2026-12-20).

No spec typo was fixed.
