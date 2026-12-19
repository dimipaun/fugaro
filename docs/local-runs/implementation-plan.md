# Local runs: implementation plan

Builds [spec.md](spec.md) as amended by [reconciliation.md](reconciliation.md). **Nothing is implemented, and no task is approved:** each needs the owner's explicit go. The answers that shaped it: D4500 (ticket-only claim, amended), D4513 (a host relay at the service's door), D4514 (local runs get what cloud runs get, stated), D4501 (the Mac pushes the ARM half), D4502 (records keep the x86 digest, amended), D4503 (an operator's `fugaro update` builds it), D4504 (opt-in, `local.max_jobs`), D4515 (an agent may set it), and resolutions D4506–D4512 and D4516.

## Conventions

- `CLAUDE.md` and the rules the paths load: `.claude/rules/credentials-service.md` (C1, T1, T2, `SECURITY.md`), `.claude/rules/tests.md` (every test file).
- A new or changed test file in an opted-in package carries its `//fugaro:labels` (`docs/test-labels/map.json`).
- Hermetic tests: Docker and the relay's upstream are faked; anything needing a real daemon sits behind `//go:build docker`; no live cloud.
- No secret-shaped literal in a test or fixture. Live checks are the owner's (Checks 1400–1402).
- Fugaro asks for nothing: a refused local placement falls back to the cloud with one info line, never a question.
- `fugaro update` is the whole upgrade: `local.max_jobs` defaults to 0, so an installation that updates changes nothing until someone sets it; the ARM build is a stage of `update`, never a separate command, and it skips with its cause rather than failing.
- A field never changes meaning: `placement` and the `run_ended` code are new names; a reader that does not know them ignores them.
- Always: targeted tests before each commit. Ask first: a new dependency (none planned; the Docker CLI is called, not linked). Never: mount the host's Docker socket or a host path (D4511), pass a secret in `docker run`'s argv, put the person's token in the container, make `backend: local` a value, or touch `fugaro exec`'s D149 path.

## Global constraints and review focus

| Constraint | Pinned by |
| --- | --- |
| Only a person may ask a local ticket; its claim needs no job token but the relay's person must be the ticket's caller | T1 |
| A local record's calls: the run token plus the same person at the door, on the local routes only; every other route refused | T2 |
| A local record's expiry is the launch's own timeout | T2 |
| The relay forwards the local routes only and never logs or hands on a token | L1 |
| No secret in a `docker run` argv; the flags are an allow-list | B1 |
| A process on a backend's platform (serve, intake) never places locally | P1 |
| The fence refuses the LAN and the host on a local run | T5 |
| A run marked crashed while frozen exits on wake | T4, Check 1401 |
| `latest` is never written over an x86 digest other than the one just read; stored digests stay the x86 child's | M1, M3 |

## Slices

1. **Identity** (inert alone): C1, T1, T2, T3, T4, T5, L1. The service accepts a local claim through a relay; nothing launches one yet.
2. **Backend and placement**: C2, B1, B2, B3, P1, P2, I1. With `local.max_jobs` set, `fugaro run` places locally; x86 under Rosetta on an ARM Mac.
3. **ARM images** (useful alone, after slice 2 for a local run to use it): M1, M2, M3; I1 wires M2.

## Tasks

### C1: the local claim contract (`local-identity`)
- Acceptance: `identitywire.TicketRequest` and `identitywire.Record` carry `placement` (`""` = cloud, `"local"`); the class `ClassLocalRun` is named; the contract lists the routes a local record may call (claim, storage token, git mint, workflow secrets, model forwarding, slip) and says every other route refuses it; the wire code `run_ended` is defined in `credsvc/wire.go` and mirrored in `gateway/service.go`; the document says what the service, the relay, the launcher and the runner may each rely on.
- Files: `internal/identitywire/wire.go`, `internal/identitywire/wire_test.go`, `internal/credsvc/wire.go`, `internal/gateway/service.go`, `docs/local-runs/contract-local-claim.md` (new).
- Interfaces: consumed by T1, T2, T3, T4, B2, L1.
- Tests: `TestTicketRequestPlacementRoundTrip`, `TestRecordPlacementBadValueRefused`, `TestRunEndedCodeMirrored`.
- Command: `go test ./internal/identitywire/ ./internal/credsvc/ ./internal/gateway/ -run 'Placement|RunEndedCode' -count=1`
- Red step: the round trip fails to compile until the field exists.
- Depends on: none.
- Commit: `identitywire: a local placement, its routes and the run_ended code (D4500, D4513)`
- Reviewer tier: opus, critical; an independent `fugaro review --pr N` before any consumer launches.

### C2: the local backend contract (`local-backend`)
- Acceptance: `backend.DockerLocal = "docker-local"` and its codec (Parse, Format, FromEnv on `FUGARO_LOCAL_EXECUTION`, On) are in `codecs()`; `backend.LocalCapacity` (`Free(ctx) (memBytes int64, running int, err error)`) is declared; `local.max_jobs` is a `localKeys` entry, a `localcfg` field (default 0) and a settings row an agent's session may write (D4515); the stub `openLocal` returns no backend, so every launch stays in the cloud.
- Files: `internal/backend/codec_local.go` (new), `internal/backend/codec.go`, `internal/backend/local.go` (new), `internal/localcfg/keyhome.go`, `internal/localcfg/localcfg.go`, `internal/settings/registry.go`, `internal/cli/local_open_stub.go` (new, stub), `docs/local-runs/contract-local-backend.md` (new).
- Interfaces: consumed by T3, T5, B1, B3, P1, P2.
- Tests: `TestDockerLocalCodecRoundTrip`, `TestDockerLocalCodecOn`, `TestLocalMaxJobsDefaultZero`.
- Command: `go test ./internal/backend/ ./internal/localcfg/ ./internal/settings/ -run 'DockerLocal|LocalMaxJobs' -count=1`
- Red step: the codec test fails until the codec is registered.
- Depends on: none.
- Commit: `backend: the docker-local codec, the capacity contract and local.max_jobs (D4504, D4506)`
- Reviewer tier: opus (T3 consumes it on the identity path).

### T1: the service issues and admits a local ticket (`local-identity`)
- Acceptance: a `ClassPerson` caller's ticket request with `placement: local` yields a record with the mark, the caller and no account; any other class asking one is refused (D4507); a claim on that record is admitted once with the ticket alone when the door's bearer is the record's caller, and refused when it is anyone else; a claim on a cloud record without a job token is refused as today.
- Files: `internal/credsvc/identity_ticket.go`, `internal/credsvc/identity_claim.go`, `internal/credsvc/identity_ticket_test.go`, `internal/credsvc/identity_claim_test.go`.
- Interfaces: consumes C1.
- Tests: `TestLocalTicketPersonOnly`, `TestLocalClaimSamePerson`, `TestLocalClaimOtherPersonRefused`, `TestCloudClaimStillNeedsJobToken`.
- Command: `go test ./internal/credsvc/ -run 'LocalTicket|LocalClaim|CloudClaimStill' -count=1`
- Red step: `TestLocalClaimSamePerson` fails with today's `ClassJobAccount` refusal.
- Depends on: C1, launched after it merges (O3).
- Commit: `credsvc: a local ticket and its claim through the person's relay (D4500, D4513)`
- Reviewer tier: opus, mandatory independent review; lands on the owner's word.

### T2: later calls of a local record, and SECURITY.md (`local-identity`)
- Acceptance: for a record marked local, `Authenticator.Verify` returns `ClassLocalRun` for the run token plus the record's person at the door, on C1's routes only, and refuses every other route; the record expires at the launch's own timeout; after `RunEnded` it refuses with `run_ended` (for every record); a cloud record without the job token is refused as today. `SECURITY.md` and `website/content/security.md` gain a "Local runs" paragraph: the relay, the run token's bound, and that the run's git and storage tokens and the workflow's admitted secrets reach the launching machine (D4514), while `fugaro exec` keeps D149.
- Files: `internal/credsvc/auth.go`, `internal/credsvc/auth_test.go`, `internal/credsvc/server.go`, `SECURITY.md`, `website/content/security.md`.
- Interfaces: consumes C1.
- Tests: `TestLocalRecordRoutesOnly`, `TestLocalRecordOtherPersonRefused`, `TestLocalRecordExpiresAtTimeout`, `TestRunEndedCode`, `TestCloudRecordNeedsJobToken`; `go test ./internal/cli/ -run Docs`.
- Command: `go test ./internal/credsvc/ -run 'LocalRecord|RunEndedCode|CloudRecordNeeds' -count=1 && go test ./internal/cli/ -run Docs -count=1`
- Red step: `TestLocalRecordRoutesOnly` fails on the missing job token.
- Depends on: C1.
- Commit: `credsvc: a local record's calls, its routes and its end (D4500, D4509, D4514)`
- Reviewer tier: opus, mandatory independent review; lands on the owner's word.

### T3: the runner claims and calls without a metadata server (`local-identity`)
- Acceptance: on the `docker-local` platform, no caller of `metadataIDToken` (the claim, the gateway's service upstream, the storage token, the git mint, the slip, the review artifact) reaches a metadata server or attaches a job token, and each still works against a fake service; every other runner path is the cloud path, fence included, not `Deps.Local`.
- Files: `internal/runner/gateway.go`, `internal/runner/identity_claim.go`, `internal/runner/runner.go`, `internal/runner/budget_session.go`, `internal/runner/reviewartifact.go`, `internal/runner/gateway_test.go`.
- Interfaces: consumes C1 and C2.
- Tests: `TestDockerLocalNoMetadataCalls` (a fake metadata host that fails the test when dialled), `TestDockerLocalServiceUpstream`.
- Command: `go test ./internal/runner/ -run 'DockerLocal' -count=1`
- Red step: the claim dials the fake metadata host.
- Depends on: C1, C2.
- Commit: `runner: a local run claims and calls with no metadata server (D4500)`
- Reviewer tier: opus, mandatory independent review.

### T4: a run whose outcome is written exits (`local-backend`)
- Acceptance: when a service call returns `run_ended`, the runner stops its stages and exits non-zero with one line, writing nothing further (D4509).
- Files: `internal/runner/runended.go` (new), `internal/runner/runended_test.go` (new), `internal/runner/runner.go`.
- Interfaces: consumes C1's code.
- Tests: `TestRunnerExitsOnRunEnded`.
- Command: `go test ./internal/runner/ -run RunEnded -count=1`
- Red step: today the refusal is the generic unverified one and the runner retries.
- Depends on: C1 (the code); T3 (one file, `runner.go`).
- Commit: `runner: exit on a run_ended refusal (D4509)`
- Reviewer tier: standard.

### T5: the fence refuses the LAN and the host on a local run (`local-identity`)
- Acceptance: on `docker-local`, the runner's egress allow-list also refuses RFC 1918, `fc00::/7` and the address `host.docker.internal` resolves to; the relay is dialled only by the runner, outside the fence.
- Files: `internal/runner/egress.go`, `internal/runner/egress_test.go`.
- Interfaces: consumes C2's codec.
- Tests: `TestEgressDockerLocalRefusesPrivate`, `TestEgressCloudUnchanged`.
- Command: `go test ./internal/runner/ -run 'EgressDockerLocal|EgressCloudUnchanged' -count=1`
- Red step: a host resolving to 192.168.1.10 is allowed.
- Depends on: C2.
- Commit: `runner: a local run's fence refuses the LAN and the host (F21)`
- Reviewer tier: opus.

### L1: the host relay (`local-identity`)
- Acceptance: `fugaro local relay` (hidden) listens on loopback, forwards C1's routes to the service with the person's own Google ID token (their ADC) at the door and the caller's headers otherwise untouched, answers every other path 404, never logs a token, and exits after 10 minutes with no Fugaro container running; `localrelay.Ensure` starts it detached when none answers and returns its address (D4513, D4516).
- Files: `internal/localrelay/relay.go` (new), `internal/localrelay/relay_test.go` (new), `internal/cli/local_relay.go` (new), `internal/cli/local_relay_test.go` (new).
- Interfaces: consumes C1's route list; produces `Ensure` for I1.
- Tests: `TestRelayForwardsLocalRoutes`, `TestRelayRefusesOtherRoutes`, `TestRelayLoopbackOnly`, `TestRelayIdleExit`.
- Command: `go test ./internal/localrelay/ ./internal/cli/ -run 'Relay' -count=1`
- Red step: the package does not exist.
- Depends on: C1.
- Commit: `localrelay: the person's door to the credentials service for local runs (D4513, D4516)`
- Reviewer tier: opus, mandatory independent review.

### B1: the docker-local backend (`local-backend`)
- Acceptance: `internal/backend/docker` implements `backend.Backend` and `backend.LocalCapacity` over the `docker` CLI and passes `backendtest.Run` on a fake command runner. Launch is `docker run -d --rm --name <codec name> --label fugaro.run=<run>` with `--memory`/`--cpus` from the workflow (D4508), the run's environment as `batch/env.go` builds it with the service URL set to the relay's address, the x86 image by its recorded digest with `--platform linux/amd64`, and only the flags on an explicit allow-list (no `--privileged`, `--cap-add`, host network, socket or host mount); a secret value (the ticket included) is passed as `-e NAME` with the value in the docker CLI's own environment, never in argv. Execution/List read `docker inspect`/`docker ps` on the label; Logs reads `docker logs`; Cancel is `docker stop`; Free is `docker info` `MemTotal` minus the running Fugaro containers' limits.
- Files: `internal/backend/docker/docker.go` (new), `internal/backend/docker/capacity.go` (new), `internal/backend/docker/docker_test.go` (new), `internal/backend/docker/capacity_test.go` (new), `internal/backend/docker/fence_docker_test.go` (new, `//go:build docker`: `fence.Probe` passes in the base image with the allow-listed flags).
- Interfaces: consumes C2; produces the backend I1 opens.
- Tests: `TestDockerLocalConformance`, `TestLaunchArgsAllowList`, `TestLaunchArgvCarriesNoSecret`, `TestFreeSubtractsRunning`, `TestFenceProbeUnderDocker` (docker tag).
- Command: `go test ./internal/backend/docker/ -count=1`; on a machine with Docker, `go test -tags docker ./internal/backend/docker/ -run FenceProbe -count=1`
- Red step: the conformance suite fails on the empty package.
- Depends on: C2, launched after it merges (O3).
- Commit: `backend/docker: run a job on the local Docker daemon (D4506, D4508, D4511)`
- Reviewer tier: opus.

### B2: the launcher asks a local ticket (`local-backend`)
- Acceptance: `launchTicketFor` sends `placement: local` when the placement is local and nothing new otherwise.
- Files: `internal/cli/launch_identity.go`, `internal/cli/launch_identity_test.go`.
- Interfaces: consumes C1.
- Tests: `TestLaunchTicketLocalPlacement`, `TestLaunchTicketCloudUnchanged`.
- Command: `go test ./internal/cli/ -run 'LaunchTicket(Local|Cloud)' -count=1`
- Red step: the request carries no placement.
- Depends on: C1.
- Commit: `cli: a local launch asks a local ticket (D4500)`
- Reviewer tier: opus.

### B3: reading a local run from anywhere (`local-backend`)
- Acceptance: `runview` reads a `docker-local` execution name it cannot inspect as running on another machine while the heartbeat is fresh, never an error; `execPrices` gives a `docker-local` run zero compute prices, so its compute is a known `$0`; `fugaro logs` on another machine prints one line naming the launching machine (D4510, D4512).
- Files: `internal/runview/runview.go`, `internal/runview/runview_test.go`, `internal/cli/logs.go`, `internal/cli/logs_test.go`, `internal/cli/exec.go`.
- Interfaces: consumes C2's codec.
- Tests: `TestRunviewDockerLocalElsewhere`, `TestRunviewDockerLocalCostZero`, `TestLogsDockerLocalElsewhere`, `TestExecPricesDockerLocalZero`.
- Command: `go test ./internal/runview/ ./internal/cli/ -run 'DockerLocal' -count=1`
- Red step: runview reports `infra_error` for the unknown name.
- Depends on: C2.
- Commit: `runview, logs: a local run seen from another machine (D4510, D4512)`
- Reviewer tier: standard.

### P1: the placement step (`placement`)
- Acceptance: `placeLaunch` returns local when `local.max_jobs` > running local jobs, the backend's free memory ≥ the workflow's memory, the workflow is not `docker: true` and the process is on no backend's platform; otherwise cloud, with one info line naming the reason.
- Files: `internal/cli/placement.go` (new), `internal/cli/placement_test.go` (new).
- Interfaces: consumes C2's `LocalCapacity` and key, against a fake.
- Tests: `TestPlaceLocalUnderCap`, `TestPlaceCloudAtCap`, `TestPlaceCloudShortOfMemory`, `TestPlaceCloudDockerWorkflow`, `TestPlaceCloudOnPlatform`, `TestPlaceCloudWhenOff`.
- Command: `go test ./internal/cli/ -run 'TestPlace' -count=1`
- Red step: the package has no `placeLaunch`.
- Depends on: C2.
- Commit: `cli: place a launch locally first, the cloud as overflow (D4504, D4506–D4508, D4511)`
- Reviewer tier: standard.

### P2: the documents (`placement`)
- Acceptance: `docs/backends.md` gains a "Local runs" section; the `working` skill says a run may be local, how to turn it on (`fugaro settings set local.max_jobs N`) and that a local run's logs are on its machine. Plugin and docs tests pass.
- Files: `docs/backends.md`, `plugin/skills/working/SKILL.md`.
- Interfaces: consumes C2's key.
- Tests: `go test ./plugin/... -count=1`, `go test ./internal/cli/ -run Docs -count=1`.
- Command: `go test ./plugin/... -count=1 && go test ./internal/cli/ -run Docs -count=1`
- Red step: the plugin test fails on a key the CLI does not know, until C2 merges.
- Depends on: C2.
- Commit: `docs: local runs`
- Reviewer tier: opus (plugin skill).

### I1: wire local placement into the launch (`local-backend`, `placement`)
- Acceptance: the stub is deleted; `launchRun` calls `placeLaunch` and, for a local placement, calls `localrelay.Ensure`, asks a local ticket and launches on the docker-local backend with the image M2 resolves; otherwise it launches on the cloud backend as today. End to end on fakes: with `local.max_jobs: 1`, the first of two launches is local and the second cloud; a `docker: true` workflow is cloud; a run with no title is still refused.
- Files: `internal/cli/local_open_stub.go` (deleted), `internal/cli/run.go`, `internal/cli/cloud.go`, `internal/backend/docker/docker.go`, `internal/cli/placement_e2e_test.go` (new).
- Interfaces: consumes every side it wires.
- Tests: `TestLocalPlacementEndToEnd`.
- Command: `go test ./internal/cli/ -run 'LocalPlacementEndToEnd|TestPlace' -count=1 && go test ./internal/backend/docker/ -count=1`
- Red step: with the stub, the first launch goes to the cloud.
- Depends on: C1, C2, T1, T2, T3, T4, T5, L1, B1, B2, B3, P1, P2, M2.
- Commit: `cli: launch locally when there is room (D4500, D4506, D4513)`
- Reviewer tier: opus.

### M1: an operator's update builds the ARM half (`multi-arch`)
- Acceptance: on an arm64 host, as an operator, `fugaro update`'s images stage takes each catalog entry whose `latest` is not an index holding its recorded x86 digest, builds `linux/arm64` from the same source the x86 record names, smoke-tests it, pushes it, re-reads `latest` and, only if it still resolves to the recorded x86 digest, points it at an index of that digest and the arm64 one; otherwise it skips the entry with one line. No stored digest changes (D4502). Not arm64, not an operator, no Docker or buildx, or a refused push: one line naming the cause, nothing built, the update goes on. Runs in flight are untouched.
- Files: `internal/image/arm.go` (new), `internal/image/arm_test.go` (new), `internal/cli/init_images_catalog.go`, `internal/cli/update_catalog_arm_test.go` (new).
- Interfaces: produces the index M2 and M3 read.
- Tests: `TestArmHalfBuiltForStaleEntry`, `TestArmHalfKeepsRecordedDigest`, `TestArmHalfSkipsWhenLatestMoved`, `TestArmHalfSmokeFailureSkips`, `TestArmHalfSkippedOffArm`, `TestArmHalfSkippedForNonOperator`, `TestArmHalfNoBuildxSkips`.
- Command: `go test ./internal/image/ ./internal/cli/ -run 'ArmHalf' -count=1`
- Red step: no ARM build exists.
- Depends on: none.
- Commit: `update: build the ARM half of each catalog image on an operator's ARM Mac (D4501, D4503)`
- Reviewer tier: opus (it writes the tag cloud jobs run).

### M2: resolve the image for this machine (`multi-arch`)
- Acceptance: `image.ResolveLocal(tag, x86Digest, arch)` returns the arm64 child when the tag is an index holding `x86Digest` and the host is arm64, else `x86Digest` with `linux/amd64`.
- Files: `internal/image/resolve.go` (new), `internal/image/resolve_test.go` (new).
- Interfaces: consumed by I1.
- Tests: `TestResolveArmChild`, `TestResolveStaleIndexFallsBackToX86`, `TestResolveAmd64Host`.
- Command: `go test ./internal/image/ -run Resolve -count=1`
- Red step: no resolver.
- Depends on: none.
- Commit: `image: pick the local platform's image from the catalog tag (D4501, D4502)`
- Reviewer tier: standard.

### M3: tag readers take the x86 child (`multi-arch`)
- Acceptance: `imagecheck.Registry.Digest` resolves an index to its linux/amd64 child, so the launch's drift warning (`cli/run.go`) and `cli/imagecheck.go` read an index over the recorded digest as current (F22).
- Files: `internal/imagecheck/registry.go`, `internal/imagecheck/registry_test.go`.
- Interfaces: reads M1's index shape, settled by D4502.
- Tests: `TestDigestOfIndexIsAmd64Child`, `TestDigestOfSingleManifestUnchanged`.
- Command: `go test ./internal/imagecheck/ -run 'DigestOf' -count=1`
- Red step: the index's own digest is returned.
- Depends on: none.
- Commit: `imagecheck: a tag's digest is its amd64 child's (D4502)`
- Reviewer tier: standard.

## Parallel execution

Edges kept:

- T2, T4, B2, L1 → C1: the field, routes or code they read.
- T3 → C1, C2: the claim's shape and the platform codec.
- T5, B3, P1, P2 → C2: the codec, the capacity interface and the key.
- T4 → T3: one file, `internal/runner/runner.go`.
- I1 → every side it wires: behaviour, no contract would do.

The providers T1 and B1 compile against C1 and C2 too; the graph lists only consumers' edges, so they are launched after their contract merges (O3).

Edges broken:

- T3 → T1, B2 → T1, T2 → T1 by C1: the runner, the launcher and the later-call check need the record's shape, not the ticket route.
- L1 → T2, T4 → T2 by C1: the relay needs the route list and the runner the code, not the service.
- P1 → B1, B3 → B1, T3 → B1, T5 → B1 by C2: they need the codec, the capacity interface or the key, not Docker.
- P2 → P1 by C2: the documents need the key, not the placement code.

Levels:

| Level | Tasks |
| --- | --- |
| 0 | C1, C2, M1, M2, M3 |
| 1 | T1, T2, T3, T5, L1, B1, B2, B3, P1, P2 |
| 2 | T4 |
| 3 | I1 |

Shared files: no level holds two writers of one file.

| File | Writers (level) |
| --- | --- |
| `internal/runner/runner.go` | T3 (1), T4 (2) |
| `internal/runner/gateway.go` | T3 (1) |
| `internal/runner/egress.go` | T5 (1) |
| `internal/credsvc/wire.go`, `internal/gateway/service.go` | C1 (0) |
| `internal/credsvc/server.go`, `auth.go` | T2 (1) |
| `internal/cli/exec.go`, `logs.go` | B3 (1) |
| `internal/cli/run.go`, `cloud.go` | I1 (3) |
| `internal/backend/docker/docker.go` | B1 (1), I1 (3) |
| `internal/cli/init_images_catalog.go` | M1 (0) |
| `internal/localcfg/*.go`, `internal/settings/registry.go` | C2 (0) |
| `SECURITY.md`, `website/content/security.md` | T2 (1) |

Contract changes anticipated: `R-placement-values` (C1) if a third placement appears, reaching T1, T2, T3, B2, L1; `R-capacity` (C2) if the capacity check needs CPU, reaching B1, P1.

## The graph read

`fugaro plan graph --plan docs/local-runs/implementation-plan.md` (0.43.0) reads the graph with no refusal: 10 edges broken, 1 kept (T4 → T3, one file), 5 tasks added (two contracts, one integration, two anticipated contract changes), 4 levels, critical path C1 → T3 → T4 → I1 (bottleneck C1), weight 6 → 5.5. The gain in weight is small; the gain in width is that ten tasks run at once at level 1. The read printed no estimate line, so this plan quotes none; any estimate is informational and reserves no budget.

## Checks (owner-run, after the release)

- **Check 1400.** On an ARM Mac with Docker Desktop: `fugaro settings set local.max_jobs 2`, then `fugaro run` a small task twice; both reach `ready` locally (`docker ps` shows them), their logs show the fence probe passed, and `ps` shows one `fugaro local relay`. Repeat with an entry that has no ARM half (Rosetta).
- **Check 1401.** Launch a local run, sleep the Mac for 30 minutes (the sweep runs every 15 and waits out a 5-minute stale heartbeat), wake it: `fugaro runs ls` shows it crashed, and no Fugaro container remains a minute later.
- **Check 1402.** As an operator on an ARM Mac: `fugaro update`; `docker buildx imagetools inspect <entry>:latest` lists linux/amd64 (the recorded digest) and linux/arm64; a following local run pulls arm64, and a following cloud run of the same entry still runs.

## After-deploy steps

None for operators beyond `fugaro update`: `local.max_jobs` defaults to 0 and the ARM build is one of `update`'s stages. I1's release notes say how to turn local runs on.
