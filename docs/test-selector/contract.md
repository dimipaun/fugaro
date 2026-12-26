# Test selector: the contract

The shapes the tasks of [the plan](implementation-plan.md) build on: [`internal/testreg`](../../internal/testreg/testreg.go), whose field comments are the reference.

| Shape | Written by | Read by |
| --- | --- | --- |
| `RunResult` (`runs/<repo>/<run>/tests.json` and a pending copy) | a run | a later run's fold, the report |
| `Registry` (`cache2/<repo>/_tests/`) | a run's `Store.Fold` | the selector, the report |
| `Selection` | `Selector` | the runner, `RunResult` |

- Documents only gain fields. A reader skips a field it does not know.
- A fold by an older release rewrites the registry without the newer fields, so a later field must be one the history can rebuild or lose.
- `FUGARO_TEST_SELECTION` names a file of the selected test files' paths, one per line, relative to the checkout root (D5013). It is not a `Selection` document.
- The test command runs every listed file or names on stderr the ones it cannot run, and leaves out the same ones each time: D5006 skips the last verify on that. What is never listed is in [repo-settings](../repo-settings.md).
- The runner reads `test_selection` from the base branch's `fugaro.yaml`, never the branch's.
- A verify record that carries `test_selection` ran those files only: it never stands for the whole change. A verify leaves out the files such records passed on the same commit, and is skipped only when they passed every file of its list.
- `Store.Fold` may call its edit more than once. An edit changes only the registry it is handed, and reports what it found on its last call.
- `CIRuns.Artifacts` wraps `ErrBadArtifact` when a retry would fail the same way; ingest then remembers the run. A run with some of its reports expired is one of these.
- `CIRuns.MergedPRs` and `CIRuns.ChangedFiles` are answered from the run's clone, not by the CI host.
- `ChangedFiles` amends the plan: T10 fills `LastFailure.Changed` from it for full CI failures, T11 takes the clone's answer by injection, and I1 wires it.
- A run folds and ingests once, before its first stage, and summarizes once, beside its stages. Every failure of these warns; none fails the run.
- A follow-up runs again every test file an earlier run of its chain last failed, whatever the budget or a flaky mark says. If one of those results cannot be read, or a run ended on a failure that is in no known test file, it does not end ready.
- A model's unusable answer (`ErrUnusableAnswer`) costs its own batch; any other model error leaves rules 1-3.
