# The teardown contract

Code: `internal/infra/teardown.go`. `teardown_stub.go` plans and deletes nothing until the teardown is wired.

The command may rely on:

- `PlanTeardown` only reads. `Created` is true only on the `fugaro_created=true` label **and** the managed mark in the runs bucket; `adopted`, or either missing, is false (D4842).
- `Quiesce` pauses the cloud orchestrator's scheduler job and nothing else.
- `ApplyTeardown` runs in this order (R2, F9): when `Created`, a separate Firebase project's root, then the GCP project; otherwise the buckets are emptied, the roots destroyed, Fugaro's data deleted, the state buckets last.
- A separate Firebase project is never deleted; it is in `OwnerSteps` (R4).
- A retry after a failure finishes the job: what is already gone counts as done.

The deleting side may rely on:

- The caller has refused runs in flight, members and agent sessions, and has read the owner's consent, before `Quiesce`.
- The caller re-reads the runs in flight between `Quiesce` and `ApplyTeardown`.
- The config file is still there, and stays there when `ApplyTeardown` fails.
