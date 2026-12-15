# More fixes after 0.41.0

Owner: Dimi Paun. Written 2026-12-15 from the owner's words: "write a spec for 5512 5516 5519", the three issues below, as filed, unchanged.

## Issues

### #5512: Shared profile jobs carry no FUGARO_IMAGE_ENTRY stamp, so a catalog image's ENV never reaches the run

**0.41.0, a shared profile job running a catalog entry** (`fugaro-p-standard-<entry>-…`, image `…/catalog-<entry>:latest`). None of the catalog image's `ENV` lines reach the run's agent or its `fugaro verify` commands.

`run.imageEnv` (`internal/runner/agentenv.go`, docs/image-env, D1370–D1374) passes the image's own variables only when the job carries the stamp `FUGARO_IMAGE_ENTRY`. The profile job has no such variable, in either the job template or the execution. Its `FUGARO_*` variables are `BUCKET BUDGET_MODE CREDENTIALS_SERVICE_URL FIREBASE_API_KEY GCP_PROJECT IDENTITY_TICKET PROJECT PROVIDER_KEYS_SERVED REGION RTDB_URL RUN SERVICES SLIP`. So `imageEnv` returns nil, and the feature is off on every shared job. (0.41.0 is also partway through renaming the stamp to `FUGARO_IMAGE_NAME`, N1, which may be where it got lost.)

What happens as a result: the catalog image sets `ENV <TESTS_USE_LOCAL_SERVICES>="true"`, which switches the repository's integration tests to the servers the test command starts instead of Testcontainers. The tests never see it, fall back to Testcontainers, and fail with `Could not find a valid Docker environment`. The workaround is to repeat every such variable as an `export` in the profile's commands. That defeats the point of image-env, and it puts the operator's image settings in two places.

**Expected:** a profile job deployed for a catalog entry carries the entry's stamp (under both names, for the release the rename spans), so its runs get the image's `ENV` as docs/image-env describes. `fugaro doctor --all` should also say when a catalog-backed job carries no stamp, since today nothing reports that the image's variables are being dropped wholesale.




### #5516: A finished run's credential lease blocks the next run for 10 min, reported as 'exhausted' and paused for 30 min

**0.41.0. A run launched within 10 minutes of the previous run's last model call is paused for 30 minutes, though the subscription has plenty of usage left.**

Setup: one Claude subscription token in a pool, with `concurrency_per_token` at its default of 1 and the pause settings at their defaults.

1. Run A makes its last model call at T and fails at T+2m (test verify).
2. Run B is launched at T+3m and makes its first model call at T+4m.
3. The credentials service refuses it with `exhausted_until`, `tried: claude (exhausted)`, `no credential usable until T+10m`.
4. The reset is 6 minutes away, beyond `pause.wait_in_job` (5m), so the run pauses. `pause.min_pause` raises that to 30 minutes, so B resumes at T+34m.

The account is not exhausted: Claude Code's usage panel showed 58% of the session and 60% of the week used. The T+10m is run A's lease (`DefaultLeaseTTL`, 10 minutes from its last call), which nothing releases when a run ends (`internal/creds/leases.go`: "deleting a placement at a run's end is a task still owed to C1.10"). Earlier the same day, a gap of 9 min 28 s produced a 32-second in-job wait. That case is harmless, but it is the same cause.

Three problems:

1. **A finished run keeps its credential slot for up to 10 minutes.** With one token and a concurrency of 1, the next run in a sequential workflow (launch, read the result, fix the config, relaunch) is blocked. Release the lease when the run reaches a terminal status, or when it posts `/pause`.
2. **The refusal and the pause reason name the wrong cause.** They say the credential is `exhausted`, so the owner looks for a usage limit that isn't there. A slot held by another run's lease should say so and name the holder (`claude: held by run <id> until <time>`), per "a skip or refusal says its real cause".
3. **A wait caused only by a lease becomes a 30-minute pause.** A lease is at most `LeaseTTL` away, so `pause.wait_in_job` below the lease TTL turns every short wait into a `min_pause`. Either wait in the job for a lease-only reset no farther than the lease TTL, or default `pause.wait_in_job` above `DefaultLeaseTTL`.

Workaround: `fugaro settings set pause.wait_in_job 11m --layer local`.



### #5519: Resident orchestrator service never resumes a due pause (ResidentResumes is never called)

**0.41.0: the resident orchestrator service never resumes a due pause, so a paused run stays paused until someone runs `fugaro resume`.**

A run was paused by the credentials service (`action: pause`, `resume_at` T). The pause record says "the service resumes it then". The project's orchestrator is deployed (`fugaro-orchestrator` on Cloud Run) and ticks every minute. Each tick logs `tick read the node and carried the re-issues it read` with `carried: 0`, and nothing else. More than 20 minutes after T, the run is still `paused` and no continuing run has started.

In the code, `orchestrator.ResidentResumes` (`internal/orchestrator/resident_launch.go`) is defined as "the resident pass's other half" and called nowhere. `residentOrchestrator.tick` (`internal/cli/orchestrator_serve.go`) runs only `carry` and `consume`. Only the local daemon's cycle (`tick.go`, `cycle.resume`) calls `ResumePauses`, so a project whose only orchestrator is the cloud service never has a pause resumed.

This turns every pause into a stuck run. The pause reason, `fugaro diagnose` and `runs ls` all say the service will resume it, and nothing tells the owner to run `fugaro resume`.

**Expected:** the resident tick calls `ResidentResumes` (with the pass's caps and kill switch), and `TestResidentTick…` pins it. Until then, `fugaro watch` and `doctor` should name a pause past its `resume_at` with the `fugaro resume <run>` line.



## #5519: the comment on the issue

### Comment by paulkore

**`fugaro resume` doesn't work either when the run paused before opening its pull request.**

The run here paused on its first model call (implement stage), before its first checkpoint push, so no early draft existed. `fugaro resume <run>` refuses:

```
fugaro: run <repo-slug>/<run> paused with no pull request, so there is no chain for a resume to continue; the pause is left standing
```

The orchestrator never resumes it (above), the manual resume refuses, and the pause record still says the service resumes it. The run stays `paused` forever, and the only way out is `fugaro cancel` plus a fresh launch.

A pause before the pull request exists is the common case for a credential that is exhausted when a run starts. Expected: a resume of such a run continues from its pushed branch and stored task (the pause record already holds the checkpoint commit), or the credentials service waits in the job / halts instead of pausing a run that has no chain to resume.


