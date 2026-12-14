# Reconciliation: fixes after 0.41.0

Checked against `origin/main` at `2c20f2b8d3` on 2026-12-14. Where this document disagrees with `spec.md`, this document wins.

## Capability map (D4180)

Five independent fixes. No module needs another, so there are no arrows and no build order.

| Module | Issue | Responsibility |
| --- | --- | --- |
| `run-title` | #5498 | A title taken from a brief drops the `# Task:` marker on every surface |
| `settings-list` | #5502 | `settings set` refuses a plain value on a string-list key before it edits anything |
| `verify-reuse` | #5505 | The runner serves the agent's verify, and the final verify reuses a runner-held chain of passing verifies that covers the commit |
| `watch-bitbucket` | #5506 | Watch's ready list drops a merged or declined Bitbucket pull request |
| `fence-uid` | #5508 | Fenced commands run as the run user, not uid 0 |

## Assumptions

- A1. The fixes ship in a 0.41.x or 0.42.0 release. T4 and T9 add fields to the verify record and the run record (F8, F19). Adding a field changes no reader, so `fugaro update` needs no migration.
- A2. "The runner's own `fugaro verify test`" in #5505 means a verify whose record nothing in the agent's reach can forge. F4 shows the reported verify was not one.
- A3. "The image's run user" in #5508 is the uid the runner itself runs as: `fugaro`, uid 1000, in the base image and every image derived from it.

## Findings

### `run-title` (#5498)

- **F1 (Confirmed).** `task.Spec.TitleLine` (`internal/task/task.go:1107`) falls back to the prompt's first line as it stands. Every surface reads it: `runs ls` (`internal/runstore/summary.go`), watch (`internal/runview/runview.go`, `internal/cli/watch_queued.go`), the orchestrator's lister, the budget session and the runner's fallback pull-request title. The hand-back heading (`internal/runner/handback_part.go:226`) writes `# <title>`, so it prints `# # Task: …`. Only `chainTitle` (`internal/cli/followup.go:797`) and the mailbox front agent strip the marker.
- **F2 (Resolution).** Strip the marker inside `TitleLine`, from the prompt fallback only. That is one rule for every surface. A run listed from its task is fixed when it is read. A run summary (`internal/runstore/summary.go:271`) and the run index store the title computed when they were written, so runs already summarized keep the marker. A stored `Title` (`--title`) is left as given. A brief whose first line is `# Task:` with nothing after it has no title, and `createTask` refuses it with its existing sentence. A plan task's brief (`# Task: <plan> <node>: …`) reads `<plan> <node>: …`. `chainTitle` drops its own strip.

### `settings-list` (#5502)

- **F3 (Confirmed).** The scalar path edits the file and only the read-back fails (`internal/cli/settings_set.go:1339`).
- **F4 (Existing).** `settingsHintListKeys` (`settings_set.go`) already names every string-list key, and `TestSettingsAddHintListKeysAreTheKeysThatTakeAList` holds it to the loaders. **Resolution:** a write with no `--add` or `--remove` on a key in that table is refused after the row lookup and before the file is read, `--dry-run` included: `<key> is a list: use --add <value> or --remove <value>`. The console sends `settings set <key> -- <value>` for a list row too (`console/src/main/spawn.ts:1611`). After T2 it shows the refusal, which names `--add`, a form it can't offer. That write already failed, so this is no regression, and letting the console edit a list is outside the brief.

### `verify-reuse` (#5505)

- **F5 (Wrong premise).** Readiness counts only the records the runner's own verifies returned in its process: `runnerVerifyRecords` (`internal/runner/runner.go:1953`), R8 and D3980 of `docs/test-shards/`. The agent's `fugaro verify test` calls `verify.Run` inside the agent's own fence (`internal/cli/verify.go`) and writes a file the agent can also write. Verify 2 in the report was the agent's, so it can never count, and reuse as the issue words it would save nothing in the reported run. D4181.
- **F6 (Overlap; D4185).** TV6 of `docs/in-run-targeted-verify/` (D3503) lets a chain of passing `since` records verify a commit, and adds `base_sha` to the record. The owner approved it on 2026-12-14, and it is running (run 5538). It reads runner records only, so it doesn't help without D4181 either. The issue's "same head, same command, same base" repeat is a chain of one. **Resolution (D4185):** TV6 stays in its plan and finishes as approved. T4 and T9 build on it: T4 fixes what `base_sha` means and where a base comes from (F7, F19), and T9 hardens TV6's chain rule and adds the reused row (F8). T4 is built on TV6's branch, and the two merge back to back into one release (D4185, amended after review). Once TV6 counts `since` records, F19's forged base would make a commit verified, and T4 also changes what TV6's `base_sha` means on a re-run.
- **F7 (Gap).** On the non-sharded path, a `since` verify with no earlier passing record is handed an empty `FUGARO_VERIFY_BASE` (`lastPassingHead` returns `""`, `internal/verify/verify.go:839`). The sharded path already falls back to the frozen base (`internal/verify/shards.go:147`). Its command then measures from whatever it takes the base branch to be. The final verify is handed the base that bootstrap froze (D3981, `verify.go:442`). The two differ once origin's base branch moves, and TV6's chain end ("a record with no `base_sha`") would trust such a record. **Resolution:** that first `since` verify is handed the frozen base, and its record says so in `base_sha`. A chain ends only at a record whose `base_sha` is the frozen base. A failure re-run (`--rerun-failed`, same head, clean tree: `verify.go:596`) measures on its previous record's head, so its `base_sha` is that record's own `base_sha`. A between-rounds `failed`-scope record ran only the failures on a new head: its `base_sha` is the commit `FUGARO_VERIFY_BASE` named, and it is never a link. An empty frozen base (`Settings.BaseSHA` unresolved, `verify.go:70`) ends no chain.
- **F8 (Gap).** The issue asks the run to say the result was reused, and from which verify. TV6 only logs a line. **Resolution:** the run record gains `final_verify_reused` (the reused record's `n`). The pull request's verify table (`verifyTable`, `internal/runner/report.go:254`, which reads only the run record) gets a final row that reads `reused verify N`, and the runner logs the same line. `base_sha` and `final_verify_reused` are added to `schemas/result.schema.json`, whose verify item is `additionalProperties: false` (line 79). No existing field changes meaning.
- **F9 (Design, D4181).** The runner serves the agent's verify, to a fenced agent stage only. `agentFence` (`internal/runner/isolation.go:90`) is nil for a stage served by a stage account, and a local run has no fence either. Such a stage gets no socket, and its verify runs in-process as today and counts for nothing (F10). When `fugaro verify` runs inside a run that offers it (an environment variable names the socket), the CLI sends the kind and its flags (`--rerun-failed`, `--shard`, `--final`) to a unix socket the runner serves in the state directory, as it already serves the egress socket (`r.egressSock`, `internal/runner/isolation.go:159`). The runner validates the request, runs `verify.Run` with its in-memory settings under `childFence()`, and keeps the record (`noteRunnerVerify`). It streams the command's output back and returns the summary and exit status. Consequences:
  - The command runs in a fresh fence, with the entry's services started in it, as the final verify does today. Today it runs inside the agent's own fence.
  - `timeouts.verify` bounds a served verify as it bounds the runner's own.
  - With no socket in the environment (a local run, an older runner), the CLI runs in-process as today, and the record informs the agent only.
  - A picked (`--shard`) record still never counts (`latestVerifiedTest`).
  - The request carries only the kind, `--rerun-failed`, `--final` and `--shard`. The server takes nothing else from it.
  - The socket's variable is removed from the served command's environment, and a request made while a served verify runs is refused. Otherwise a test that calls `fugaro verify` would wait on its own parent.
  - A served verify is bounded by the stage's context and the finalize reserve, as `verifyAttempt` bounds the runner's own (`gate.go:511`). At the end of a stage, the runner cancels any in-flight served verify and waits for it before it commits, runs the gate or runs the final verify.
  - A served record is kept with `final` false, even for `--final`: T3 calls `verify.Run` and `noteRunnerVerify(rec, false)` itself, not `verifyRecord`, which would mark the final verify as run and swallow the error the CLI must see. Only the runner's own last verify sets `finalVerifyRan` (`runner.go:1943`). A passing served `--final` is a whole-change record on its head, so it already satisfies `latestVerifiedTest` (`outcome.go:38`) when the finalize reserve skips the final verify. That follows D4181: it is a runner-held whole-change record.
- **F10 (Gap, found in review; D4184).** A served verify is the first runner verify that runs while the agent is alive. The runner's own verifies run between stages (`gate.go:484`, `gate.go:556`). From a background shell, the agent could edit the tests while the verify runs and restore them before any after-check, so a before-and-after comparison alone does not hold. **Resolution (D4184):** the runner stops every process in the agent's fence (SIGSTOP) for the length of a served verify and resumes them afterwards. How (found in review round 2):
  - **Enumeration.** The runner takes the descendants of the agent's `unshare` process, walked from its own `/proc`. A process group misses a `setsid` child. A PID-namespace match misses a nested namespace, which the agent can make as root of its user namespace. The uid matches everything once T7 lands. `procgroup.Run` exposes no PID today (`internal/procgroup/procgroup.go:61`, `internal/agent/agent.go:259`), so it gains a way to report the one it started.
  - **Fixpoint.** The scan repeats until every process found is stopped (state `T` or `t`). One pass loses to a fork race, or to a process that sends SIGCONT.
  - **Order.** Freeze before reading the head and cleanliness, and resume only after the second read.
  - **Fail closed.** A freeze that fails or never settles runs no verify.
  - **Residual.** Kernel-side I/O queued before the freeze (io_uring) is not stopped by SIGSTOP. An agent that builds it on purpose could still race the verify. That is accepted as beyond this fix. The command's output is delivered once the verify ends, not streamed. The before-and-after check of head and cleanliness stays as a second guard: a record whose head or cleanliness changed is kept as unclean, so it never counts.
- **F20 (Gap, found in review round 2).** `TestASinceRecordDoesNotMakeAPullRequestReady` (`internal/runner/outcome_test.go:1184`) pins the rule T9 changes. T9 rewrites it on purpose, to the chain rule.
- **F19 (Gap, found in review).** A `since` verify takes its base from `lastPassingHead`, which reads the record files in the state directory (`verify.go:821`). The agent can write those files. A forged file naming the head H gives base H, an empty selection and a pass, with `head_sha` equal to `base_sha`. **Resolution:** `verify.Options` gains `Held`, the runner's own records. A runner or served verify takes its previous passing record from `Held`, never from the files, even when `Held` is still empty (keyed on `Options.Runner`, not on its length). The chain walk keeps a visited set, and a record whose `base_sha` is its own `head_sha` is never a link.

### `watch-bitbucket` (#5506)

- **F11 (Confirmed).** `PRState` asks `gh` only, and `parseGHPRURL` (`internal/watch/prstate.go:110`) accepts only `https://github.com/…/pull/<n>`. `plan status` uses the same resolver (`internal/cli/plan_status.go:1282`). The help (`internal/cli/watch.go:227`), the generated `website/content/cli-reference.md` and the working skill (`plugin/skills/working/reference/status.md:78`) say the list drops a merged or closed pull request, with no host named.
- **F12 (Existing).** The CLI already reads a Bitbucket pull request as a person: `personProxyProvider` (`internal/cli/reviewverify.go:451`) opens `bitbucket.PersonProxy`, and the provider maps `OPEN`, `MERGED`, `DECLINED` and `SUPERSEDED` to open, merged and closed (`internal/gitprov/bitbucket/bitbucket.go:497`). **Resolution:** `PRState` takes a second lookup for Bitbucket pull-request URLs and calls it, with the same cache, backoff, concurrency bound and failure note as `gh`. A failed lookup leaves the row listed. The help and the two documents name both hosts.
- **F13 (Declined, D4182).** No write-back to the run record. Watch stays read-only.

### `fence-uid` (#5508)

- **F14 (Confirmed).** The fence is `unshare -Urnpf --mount-proc` (`internal/fence/fence.go:44`). `-r` maps the runner's uid to 0, and both `runChild` and `startServices` run their commands as that uid 0. The base image runs as `fugaro`, uid 1000 (`images/base/Dockerfile`: the header, `useradd`, `USER fugaro`).
- **F15 (Design, D4183).** The entry still needs uid 0 for its own setup: binding the passwd copy, raising loopback, and starting the egress relays. So `-r` stays, and the change comes after setup. `runChild` and `startServices` start their process in a nested user namespace. The entry writes the child's map from inside the fence, where the runner's uid shows as 0. So the map is `ContainerID: <the runner's real uid>` (the second column of `/proc/self/uid_map`), `HostID: 0`, `Size: 1`, and the same for the gid, with setgroups denied. Inside, the child sees its real uid. Go's `SysProcAttr` does this (`CLONE_NEWUSER`, `UidMappings`, `GidMappings`). It needs no new dependency and no particular util-linux. The network, PID and mount namespaces are shared, so the tests reach the services on loopback, as the issue's workaround showed.
- **F16 (Gap).** `bindPasswdHome` (`internal/fence/passwd_linux.go:23`) binds a copy whose uid-0 line carries `$HOME` (`rewritePasswdHome`, `internal/fence/passwd.go`). The child is now the run user, so that user's line must carry `$HOME` instead.
- **F17 (Consequence).** The child loses what being root in the namespace gives it today: mounting, chowning, binding a port below 1024, and writing a file mapped to the namespace's root but not to the run user. `sudo`, which the base image carries, no longer works inside a fence. A fenced command that relied on any of these fails. No repository in this project is known to (U2). The release notes name the change in one line.
- **F18 (Unchanged).** A local run has no fence (`childFence` is nil), so it is not affected. Provisioning's `mise` (the `KeepNetwork` fence) also runs as the run user, and it installs into the run user's own directories.

## Decisions

| # | Question | Answer (2026-12-14) |
| --- | --- | --- |
| D4180 | One spec, or split? | **One spec, five independent modules** (the map above). |
| D4181 | #5505: what may the final verify reuse? | **The runner serves the agent's verify** (F9). The agent's `fugaro verify` asks the runner over a socket, the runner runs it and holds the record, and T4's chain rule decides reuse. D3980 stands: only runner-held records count. |
| D4182 | #5506: write the read state back into the run record? | **No.** Watch stays read-only. Write-back would be its own spec. |
| D4183 | #5508: what runs as the run user? | **Every fenced child and the fence's services**, after the entry's own root-only setup (F15). |
| D4184 | #5505 (found in review): how is a served verify kept from an agent that is still running? | **Freeze the agent's fence** for the length of the verify (F10). The alternatives were to accept the limit, which reopens the hole D3980 closed, and to let served records skip no final verify, which saves nothing. |
| D4185 | #5505 (found after review round 2): TV6 was approved and is running. Move it here, or build on it? | **Let run 5538 finish. T4 and T9 build on TV6.** **Amended after review round 3:** "TV6 holds until T4 lands" and "T4 depends on TV6" deadlock. So T4 is built on TV6's branch (stacked), and the two merge back to back into the same release. No release ships TV6 without T4. The alternative was to cancel the run and build the chain once, here. |

Every answer is the recommendation. D4180–D4183 were given before the plan, and that approves this reconciliation. D4184 was asked after review round 1, and D4185 after round 2.

## Considered and declined

- **Trusting the agent's record files** (reversing D3980). An agent could forge a passing record.
- **Exact-repeat reuse only** (D3503's own declined alternative). With F7, it is a chain of one, so T4 covers it.
- **Nested namespace for `fugaro-services` only.** A repository script that starts PostgreSQL itself would still fail (D4183).
- **`unshare --map-user` in the argv.** It needs util-linux 2.38 or later in every image. Go's own mapping needs nothing.

## Open tensions and open items

None. Both items were confirmed by the owner on 2026-12-14:
- O1. D4185 as amended after review round 3: T4 is stacked on TV6's branch, and the two merge back to back into one release. **Confirmed.**
- O2. T3 merges only after T9 (a merge hold, not a graph edge). **Confirmed.**

## UNVERIFIED

- **U1.** The exact URL a Bitbucket run records for its pull request (`Links.HTML.Href`). The expected form is `https://bitbucket.org/<ws>/<repo>/pull-requests/<n>`. T5's parser is tested against that form, and Check 1211 confirms it live.
- **U2.** Whether any repository's fenced command needs root in the namespace (F17). Check 1210 runs a real one, and the first cloud runs after the release show the rest.
- **U3.** Whether a socket in the state directory is reachable from the agent's fence. The egress socket is reached the same way, so this is expected. T3's hermetic test runs the client and server in one process, and Check 1212 proves it live.
