# Test selector

**Status: all 20 tasks are merged; Checks 1700 and 1701 passed 2026-12-26 and Check 1702 passed 2026-12-27 ([docs/status.md](../status.md)).**

**Spec owner:** Dimi Paun. Received, reconciled and planned on 2026-12-23, against `origin/main` at `af605ab4a2`.

A run tests what is likely to break, within a time budget (10m in the loop, 30m at the end); full CI catches the rest.

| File | Role |
| --- | --- |
| [spec.md](spec.md) | The spec as received |
| [reconciliation.md](reconciliation.md) | Findings F1-F23, decisions D5000-D5017. It wins over the spec |
| [implementation-plan.md](implementation-plan.md) | Tasks C1, T1-T18, I1 |
| [contract.md](contract.md) | The shapes the tasks build on (C1) |
| [implementation-plan.graph.json](implementation-plan.graph.json) | The plan as `fugaro plan graph` reads it |

**Numbers taken:** decisions D5000-D5029 (D5000-D5017 used), Checks 1700-1709 (1700-1702 used). The only change to the pasted spec: its leading `document:` label is not part of it and was left out.
