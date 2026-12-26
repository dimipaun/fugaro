# Test-level selection

**Status: plan only; nothing is implemented; no task approved.** Every decision is answered; one open item (O1).

**Spec owner:** Dimi Paun. Received, reconciled and planned on 2026-12-08, against `origin/main` at `d295758269`.

A run's verify step runs the tests its change can reach, not the whole package: first a launch-scoped `-run` filter (stage 1, the stopgap), then file-level test labels selected from the diff (stage 2).

**Overridden where `test_selection` is on** ([test-selector](../test-selector/README.md), the owner's decision of 2026-12-23): a run then tests what its change is likely to break within a time budget, the last verify included, and full CI is the backstop. The rule here that a selection never runs less than the change can break holds everywhere else.

| File | Role |
| --- | --- |
| [spec.md](spec.md) | The spec as received |
| [reconciliation.md](reconciliation.md) | Findings F1-F9, decisions D3830-D3835 and D3860, open item O1. It wins over the spec |
| [implementation-plan.md](implementation-plan.md) | Tasks S1-S5, I1, O1c, T1-T6, I2, O2c, O3c, O4c. Nothing in it is approved |
| [implementation-plan.graph.json](implementation-plan.graph.json) | The plan as `fugaro plan graph` reads it |

**Numbers taken:** decisions D3830-D3839 (D3830-D3835 used) and D3860-D3869 (D3860 used; D3850-D3859 are `docs/credsrv-on-exhausted`'s), Checks 1022, 1023 and 1024. No typo was fixed in the spec.
