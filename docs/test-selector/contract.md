# Test selector: the contract

The shapes the tasks of [the plan](implementation-plan.md) build on: [`internal/testreg`](../../internal/testreg/testreg.go), whose field comments are the reference. `StubStore` and `StubSelector` return empty values until the integration task replaces them.

| Shape | Written by | Read by |
| --- | --- | --- |
| `RunResult` (`runs/<repo>/<run>/tests.json` and a pending copy) | a run | a later run's fold, the report |
| `Registry` (`cache2/<repo>/_tests/`) | a run's `Store.Fold` | the selector, the report |
| `Selection` | `Selector` | the runner, `RunResult` |

- Documents only gain fields. A reader skips a field it does not know.
- A fold by an older release rewrites the registry without the newer fields, so a later field must be one the history can rebuild or lose.
- `FUGARO_TEST_SELECTION` names a file of the selected test files' paths (D5013), not a `Selection` document.
- `Store.Fold` may call its edit more than once. An edit changes only the registry it is handed, and reports what it found on its last call.
- `CIRuns.MergedPRs` is answered from the run's clone, not by the CI host.
