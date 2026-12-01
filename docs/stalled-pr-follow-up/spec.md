# Spec: the orchestrator pushes a stalled pull request forward

Owner 2026-12-01: "this is core behaviour that ANY user of fugaro should get". Nothing follows up a stalled pull request today; a night of runs ended failed or halted and nothing moved until a person looked.

## Behaviour

1. When a run ends and leaves its pull request stalled (outcome `draft`: failed, halted, timed out, review not converged, tests failing on the final commit) the orchestrator files one follow-up run on the same pull request by itself.
2. At most 2 automatic follow-ups per pull request. After the second, it stops and says why in `fugaro status` and the orchestrator document, with the failure class of each attempt.
3. A halt that needs a person (no credential, a budget cap, a policy refusal) is not retried; it is named with its fix. A budget cap still applies to every follow-up.
4. A failure class that repeats identically (the same verify timeout twice) is not retried a third time and names the setting to change.
5. A stalled pull request whose last verify passed on the final commit and whose review shipped is landed as-is (the `landing` rule), leftovers filed as follow-ups.
6. Never on a security path without the person's word; never while a run is going or paused; every launch has a title.
7. The plugin's `working` skill says the same, so a session with no daemon does it too.

## Out of scope
Changing a run's own retry logic inside a stage.
