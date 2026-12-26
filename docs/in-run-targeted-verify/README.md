# In-run targeted verification

**Status:** TV1-TV8 merged. Every decision is answered.

**Spec owner:** Dimi Paun. Received, reconciled and planned on 2026-11-28, against `origin/main` at `c5f777f72`.

A run's stages verify only what changed since the last passing verify; the last verify before the outcome runs the whole run's selection. The memory peak that stalled a probe is cut first.

**Overridden where `test_selection` is on** ([test-selector](../test-selector/README.md), the owner's decision of 2026-12-23): a run then tests what its change is likely to break within a time budget, the last verify included, and full CI is the backstop. The rule here that the last verify runs the whole run's selection holds everywhere else.

**Extended across runs** by [reuse passed tests](../reuse-passed-tests/README.md): a follow-up may inherit an earlier run's passed test.

| File | Role |
| --- | --- |
| [spec.md](spec.md) | The spec as received |
| [reconciliation.md](reconciliation.md) | Findings F1-F9, decisions D3500-D3505, open item O1. It wins over the spec |
| [implementation-plan.md](implementation-plan.md) | Tasks TV1-TV8 |
| [implementation-plan.graph.json](implementation-plan.graph.json) | The plan as `fugaro plan graph` reads it |

**Numbers taken:** decisions D3500-D3519 (D3500-D3505 used). No typo was fixed in the spec.
