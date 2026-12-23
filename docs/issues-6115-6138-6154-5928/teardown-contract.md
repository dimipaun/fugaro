# The teardown contract

Code: `internal/infra/teardown.go` and `teardown_apply.go`.

The command may rely on:

- `PlanTeardown` only reads. `Created` is true only on the `fugaro_created=true` label **and** the managed mark in the runs bucket; `adopted`, or either missing, is false (D4842). The one exception is `Pending`, below.
- On `Pending` (the GCP project is already pending deletion) the caller skips `Quiesce` and the in-flight reads, and `ApplyTeardown` counts the project done.
- An unreadable or disbelieved mark is a `PlanTeardown` error, never `Created=false`.
- `ApplyTeardown` reads the evidence again before a whole-project delete; a mismatch stops, and never falls back to the installed path.
- `Quiesce` pauses the cloud orchestrator's scheduler job and nothing else.
- `ApplyTeardown` runs in this order (R2, F9): when `Created`, a separate Firebase project's root and Fugaro's data, then the GCP project; otherwise the buckets are emptied, the roots destroyed, Fugaro's data deleted, then the secrets no state holds (R7), the state buckets last.
- A separate Firebase project is never deleted; it is in `OwnerSteps` (R4).
- A retry after a failure finishes the job: what is already gone counts as done.

The deleting side may rely on:

- The caller has refused runs in flight, members and agent sessions, and has read the owner's consent, before `Quiesce`.
- The caller re-reads the runs in flight between `Quiesce` and `ApplyTeardown`.
- The config file is still there, and stays there when `ApplyTeardown` fails.
