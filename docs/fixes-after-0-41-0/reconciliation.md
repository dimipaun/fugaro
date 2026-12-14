# Reconciliation: fixes after 0.41.0

Checked against `origin/main` at `2c20f2b8d3` on 2026-12-14. Where this document disagrees with `spec.md`, this document wins.

## Capability map (D4180)

Five independent fixes. No module needs another, so there are no arrows and no build order.

| Module | Issue | Responsibility |
| --- | --- | --- |
| `run-title` | #5498 | A title taken from a brief drops the `# Task:` marker on every surface |
| `settings-list` | #5502 | `settings set` refuses a plain value on a string-list key before it edits anything |
| `verify-reuse` | #5505 | The final verify reuses a runner-held passing verify that already covers the commit |
| `watch-bitbucket` | #5506 | Watch's ready list drops a merged or declined Bitbucket pull request |
| `fence-uid` | #5508 | Fenced commands run as the run user, not uid 0 |

## Assumptions

- A1. The fixes ship in a 0.41.x or 0.42.0 release. No stored document changes shape, so `fugaro update` needs no migration.
- A2. "The runner's own `fugaro verify test`" in #5505 means a verify whose record nothing in the agent's reach can forge. F4 shows the reported verify was not one.
- A3. "The image's run user" in #5508 is the uid the runner itself runs as: `fugaro`, uid 1000, in the base image and every image derived from it.

## Findings

### `run-title` (#5498)

- **F1 (Confirmed).** `task.Spec.TitleLine` (`internal/task/task.go:1107`) falls back to the prompt's first line as it stands. Every surface reads it: `runs ls` (`internal/runstore/summary.go`), watch (`internal/runview/runview.go`, `internal/cli/watch_queued.go`), the orchestrator's lister, the budget session and the runner's fallback pull-request title. The hand-back heading (`internal/runner/handback_part.go:226`) writes `# <title>`, so it prints `# # Task: …`. Only `chainTitle` (`internal/cli/followup.go:797`) and the mailbox front agent strip the marker.
- **F2 (Resolution).** Strip the marker inside `TitleLine`, from the prompt fallback only. That is one rule for every surface, and it also fixes runs already stored, because the title is computed when it is read. A stored `Title` (`--title`) is left as given. A brief whose first line is `# Task:` with nothing after it has no title, and `createTask` refuses it with its existing sentence. A plan task's brief (`# Task: <plan> <node>: …`) reads `<plan> <node>: …`. `chainTitle` drops its own strip.

### `settings-list` (#5502)

- **F3 (Confirmed).** The scalar path edits the file and only the read-back fails (`internal/cli/settings_set.go:1339`).
- **F4 (Existing).** `settingsHintListKeys` (`settings_set.go`) already names every string-list key, and `TestSettingsAddHintListKeysAreTheKeysThatTakeAList` holds it to the loaders. **Resolution:** a write with no `--add` or `--remove` on a key in that table is refused after the row lookup and before the file is read, `--dry-run` included: `<key> is a list: use --add <value> or --remove <value>`. The console never writes a list key (`console/src/main/spawn.ts:1611`), so it does not change.

### `verify-reuse` (#5505)

- **F5 (Wrong premise).** Readiness counts only the records the runner's own verifies returned in its process: `runnerVerifyRecords` (`internal/runner/runner.go:1953`), R8 and D3980 of `docs/test-shards/`. The agent's `fugaro verify test` calls `verify.Run` inside the agent's own fence (`internal/cli/verify.go`) and writes a file the agent can also write. Verify 2 in the report was the agent's, so it can never count, and reuse as the issue words it would save nothing in the reported run. D4181.
- **F6 (Overlap).** TV6 of `docs/in-run-targeted-verify/` (D3503, planned, not approved) lets a chain of passing `since` records verify a commit. It reads runner records only, so it doesn't help without D4181 either. The issue's "same head, same command, same base" repeat is a chain of one. **Resolution:** TV6 moves into this plan as T4, amended by F7 and F8, and its plan marks it moved.
- **F7 (Gap).** A `since` verify with no earlier passing record is handed an empty `FUGARO_VERIFY_BASE` (`lastPassingHead` returns `""`, `internal/verify/verify.go:839`). Its command then measures from whatever it takes the base branch to be. The final verify is handed the base that bootstrap froze (D3981, `verify.go:442`). The two differ once origin's base branch moves, and TV6's chain end ("a record with no `base_sha`") would trust such a record. **Resolution:** that first `since` verify is handed the frozen base, and its record says so in `base_sha`. A chain ends only at a record whose `base_sha` is the frozen base.
- **F8 (Gap).** The issue asks the run to say the result was reused, and from which verify. TV6 only logs a line. **Resolution:** the pull request's verify table (`verifyTable`, `internal/runner/report.go:254`) gets a final row that reads `reused verify N`, and the runner logs the same line. No record field changes meaning.
- **F9 (Design, D4181).** The runner serves the agent's verify. When `fugaro verify` runs inside a run that offers it (an environment variable names the socket), the CLI sends the kind and its flags (`--rerun-failed`, `--shard`, `--final`) to a unix socket the runner serves in the state directory, as it already serves the egress socket (`r.egressSock`, `internal/runner/isolation.go:159`). The runner validates the request, runs `verify.Run` with its in-memory settings under `childFence()`, and keeps the record (`noteRunnerVerify`). It streams the command's output back and returns the summary and exit status. Consequences:
  - The command runs in a fresh fence, with the entry's services started in it, as the final verify does today. Today it runs inside the agent's own fence.
  - Requests run one at a time. A second request waits.
  - `timeouts.verify` bounds a served verify as it bounds the runner's own.
  - With no socket in the environment (a local run, an older runner), the CLI runs in-process as today, and the record informs the agent only.
  - A picked (`--shard`) record still never counts (`latestVerifiedTest`).
- **F10 (Gap).** The agent can edit files while its served verify runs. The runner reads the head and the tree's cleanliness before and after. A record whose head or tree changed during the run is kept, but marked unclean, so it never counts.

### `watch-bitbucket` (#5506)

- **F11 (Confirmed).** `PRState` asks `gh` only, and `parseGHPRURL` (`internal/watch/prstate.go:110`) accepts only `https://github.com/…/pull/<n>`. `plan status` uses the same resolver (`internal/cli/plan_status.go:1282`). The help (`internal/cli/watch.go:227`), the generated `website/content/cli-reference.md` and the working skill (`plugin/skills/working/reference/status.md:78`) say the list drops a merged or closed pull request, with no host named.
- **F12 (Existing).** The CLI already reads a Bitbucket pull request as a person: `personProxyProvider` (`internal/cli/reviewverify.go:451`) opens `bitbucket.PersonProxy`, and the provider maps `OPEN`, `MERGED`, `DECLINED` and `SUPERSEDED` to open, merged and closed (`internal/gitprov/bitbucket/bitbucket.go:497`). **Resolution:** `PRState` takes a second lookup for Bitbucket pull-request URLs and calls it, with the same cache, backoff, concurrency bound and failure note as `gh`. A failed lookup leaves the row listed. The help and the two documents name both hosts.
- **F13 (Declined, D4182).** No write-back to the run record. Watch stays read-only.

### `fence-uid` (#5508)

- **F14 (Confirmed).** The fence is `unshare -Urnpf --mount-proc` (`internal/fence/fence.go:44`). `-r` maps the runner's uid to 0, and both `runChild` and `startServices` run their commands as that uid 0. The base image runs as `fugaro`, uid 1000 (`images/base/Dockerfile`: the header, `useradd`, `USER fugaro`).
- **F15 (Design, D4183).** The entry still needs uid 0 for its own setup: binding the passwd copy, raising loopback, and starting the egress relays. So `-r` stays, and the change comes after setup. `runChild` and `startServices` start their process in a nested user namespace. In it, the runner's real uid (the outer column of `/proc/self/uid_map`) maps to itself, and the gid likewise, with setgroups denied. Go's `SysProcAttr` does this (`CLONE_NEWUSER`, `UidMappings`, `GidMappings`). It needs no new dependency and no particular util-linux. The network, PID and mount namespaces are shared, so the tests reach the services on loopback, as the issue's workaround showed.
- **F16 (Gap).** `bindPasswdHome` (`internal/fence/passwd.go`) puts `$HOME` on the uid-0 line. The child is now the run user, so that user's line must carry `$HOME` instead.
- **F17 (Consequence).** The child loses what being root in the namespace gives it today: mounting, chowning, binding a port below 1024, and writing a file mapped to the namespace's root but not to the run user. `sudo`, which the base image carries, no longer works inside a fence. A fenced command that relied on any of these fails. No repository in this project is known to (U2). The release notes name the change in one line.
- **F18 (Unchanged).** A local run has no fence (`childFence` is nil), so it is not affected. Provisioning's `mise` (the `KeepNetwork` fence) also runs as the run user, and it installs into the run user's own directories.

## Decisions

| # | Question | Answer (2026-12-14) |
| --- | --- | --- |
| D4180 | One spec, or split? | **One spec, five independent modules** (the map above). |
| D4181 | #5505: what may the final verify reuse? | **The runner serves the agent's verify** (F9). The agent's `fugaro verify` asks the runner over a socket, the runner runs it and holds the record, and T4's chain rule decides reuse. D3980 stands: only runner-held records count. |
| D4182 | #5506: write the read state back into the run record? | **No.** Watch stays read-only. Write-back would be its own spec. |
| D4183 | #5508: what runs as the run user? | **Every fenced child and the fence's services**, after the entry's own root-only setup (F15). |

Every answer is the recommendation. Each one was given in this conversation, which also approves this reconciliation.

## Considered and declined

- **Trusting the agent's record files** (reversing D3980). An agent could forge a passing record.
- **Exact-repeat reuse only** (D3503's own declined alternative). With F7, it is a chain of one, so T4 covers it.
- **Nested namespace for `fugaro-services` only.** A repository script that starts PostgreSQL itself would still fail (D4183).
- **`unshare --map-user` in the argv.** It needs util-linux 2.38 or later in every image. Go's own mapping needs nothing.

## Open tensions and open items

None.

## UNVERIFIED

- **U1.** The exact URL a Bitbucket run records for its pull request (`Links.HTML.Href`). The expected form is `https://bitbucket.org/<ws>/<repo>/pull-requests/<n>`. T5's parser is tested against that form, and Check 1211 confirms it live.
- **U2.** Whether any repository's fenced command needs root in the namespace (F17). Check 1210 runs a real one, and the first cloud runs after the release show the rest.
- **U3.** Whether a socket in the state directory is reachable from the agent's fence. The egress socket is reached the same way, so this is expected. T3's hermetic test runs the client and server in one process, and Check 1212 proves it live.
