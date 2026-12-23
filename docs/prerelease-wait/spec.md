# #6160 — A run on an upstream prerelease: say it waits on the release, and queue the bump once it ships

Builds on #6154 (workflow artifacts).

## Use case

A downstream run pins an upstream **prerelease** version (published by an upstream run, #6154) and passes every test. Many teams keep a check in their build that refuses a prerelease dependency, because a pull request must not merge on one. When that check is part of the repository's test command, the downstream run's verify fails, and its pull request ends a **draft**: it reads exactly like a real failure.

That is the wrong signal. The code is done; what it waits on is the upstream's release. A draft invites a follow-up run to "fix" it, and the agent tends to fight the check (change the version, work around the gate), which is the one thing it must not do.

## Asked for

When a run consumes an artifact through `--artifact-from` (or an orchestrator item's `@item:`), Fugaro knows the version it pinned is a prerelease and where it came from. Use that:

1. **Say it in the pull request.** The status section names the dependency: "waits on the release of `acme/payments-api` (prerelease `2.4.0-20260105-091522-7f3a1c2`, PR #118)". The run's record carries the same as data (`waits_on: [{repo, artifact, version, run, pr}]`) for `runs show --json`, the console and the orchestrator.
2. **Tell the agent.** Its prompt says the prerelease pin is intentional and must not be changed or worked around.
3. **Once the upstream is released, queue the bump.** When the upstream pull request merges and its release publishes the final version, the orchestrator queues (unapproved, like any item) a follow-up on the downstream pull request that replaces the prerelease with the released version and runs verify again.

The check that refuses prerelease versions stays the team's merge gate on the host; whether it also runs inside a Fugaro run is the repository's choice. This issue is only about Fugaro reporting the state truthfully and closing the loop when the upstream ships.

