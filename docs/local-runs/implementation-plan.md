# Local runs: implementation plan

Builds [spec.md](spec.md) as amended by [reconciliation.md](reconciliation.md). **Nothing is implemented, and no task is approved:** each needs the owner's explicit go. The answers that shaped it: D4500 (ticket-only claim), D4501 (the Mac pushes the ARM half), D4502 (records keep the x86 digest), D4503 (an operator's `fugaro update` builds it), D4504 (opt-in, `local.max_jobs`), and resolutions D4506–D4512.

## Conventions

- `CLAUDE.md` and the rules the paths load: `.claude/rules/credentials-service.md` (T1, T2, C1, `SECURITY.md`), `.claude/rules/tests.md` (every test file).
- A new or changed test file in an opted-in package carries its `//fugaro:labels` (`docs/test-labels/map.json`).
- Hermetic tests: Docker is faked by a command runner; anything needing a real daemon sits behind `//go:build docker`; no live cloud.
- No secret-shaped literal in a test or fixture. Live checks are the owner's (Checks 1400–1402).
- Fugaro asks for nothing: a refused local placement falls back to the cloud with one info line, never a question.
- `fugaro update` is the whole upgrade: `local.max_jobs` defaults to 0, so an installation that updates changes nothing until a person sets it; the ARM build is a stage of `update`, never a separate command.
- Always: targeted tests before each commit. Ask first: a new dependency (none planned; the Docker CLI is called, not linked). Never: mount the host's Docker socket (D4511), make `backend: local` a value, or touch `fugaro exec`'s D149 path.

## Global constraints and review focus

| Constraint | Pinned by |
| --- | --- |
| A local-marked ticket's claim needs no job token, and a non-local record still does | T1 |
| A local record's later calls accept the run token alone; a cloud record's still need both | T2 |
| A process on a backend's platform (serve, intake) never places locally | P1 |
| A local job runs the fence; `fence.Probe` failing fails the run closed | B1 (docker-tagged test), Check 1400 |
| A run marked crashed while frozen exits on wake | T4, Check 1401 |
| The stored catalog digests stay the x86 child's | M1, M3 |

## Slices

1. **Identity** (inert alone): C1, T1, T2, T3, T4. The service accepts a local claim; nothing launches one yet.
2. **Backend and placement**: C2, B1, B2, B3, P1, P2, I1. With `local.max_jobs` set, `fugaro run` places locally; x86 under Rosetta on an ARM Mac.
3. **ARM images** (useful alone, after slice 2 for a local run to use it): M1, M2, M3; I1 wires M2.

## Tasks

### C1: the local claim contract (`local-identity`)
- Acceptance: `identitywire.TicketRequest` and `identitywire.Record` carry a `placement` field (`""` = cloud, `"local"`); the contract document says what the service, the launcher and the runner may each rely on: a local ticket names no job account, its claim carries no job token, its later calls carry the run token alone.
- Files: `internal/identitywire/wire.go`, `internal/identitywire/wire_test.go`, `docs/local-runs/contract-local-claim.md` (new).
- Interfaces: produces the field and its two values; consumed by T1, T2, T3, B2.
- Tests: `TestTicketRequestPlacementRoundTrip`, `TestRecordPlacementUnknownIgnored` (a reader skips an unknown value's neighbours, refuses a bad `placement` value).
- Command: `go test ./internal/identitywire/ -run 'Placement' -count=1`
- Red step: the round trip fails to compile until the field exists.
- Depends on: none.
- Commit: `identitywire: a placement on the ticket and the record (D4500)`
- Reviewer tier: opus, critical; an independent `fugaro review --pr N` before T1, T2, T3 or B2 launch.

### C2: the local backend contract (`local-backend`)
- Acceptance: `backend.DockerLocal = "docker-local"` and its codec (Parse, Format, FromEnv on `FUGARO_LOCAL_EXECUTION`, On) are in `codecs()`; `backend.LocalCapacity` (`Free(ctx) (memBytes int64, running int, err error)`) is declared; the key name `local.max_jobs` is a constant; the stub `openLocal` returns no backend, so every launch stays in the cloud.
- Files: `internal/backend/codec_local.go` (new), `internal/backend/codec.go`, `internal/backend/local.go` (new), `internal/cli/local_open_stub.go` (new, stub), `docs/local-runs/contract-local-backend.md` (new).
- Interfaces: produces the codec, the capacity interface, the key name, the stub; consumed by T3, B1, B3, P1, P2.
- Tests: `TestDockerLocalCodecRoundTrip`, `TestDockerLocalCodecOn`.
- Command: `go test ./internal/backend/ -run 'DockerLocal' -count=1`
- Red step: the codec test fails until the codec is registered.
- Depends on: none.
- Commit: `backend: the docker-local codec and the capacity contract (D4506)`
- Reviewer tier: opus (T3 consumes it on the identity path).

### T1: the service issues and admits a local ticket (`local-identity`)
- Acceptance: a ticket caller's request with `placement: local` yields a record with the mark and no account; a claim on that record with the ticket and no job token is admitted once; the same claim on a cloud record is refused as today; a local ticket asked by the orchestrator's account is refused (D4507).
- Files: `internal/credsvc/identity_ticket.go`, `internal/credsvc/identity_claim.go`, `internal/credsvc/identity_ticket_test.go`, `internal/credsvc/identity_claim_test.go`.
- Interfaces: consumes C1; produces the admitted claim T3 makes.
- Tests: `TestLocalTicketHasNoAccount`, `TestLocalClaimWithoutJobToken`, `TestCloudClaimStillNeedsJobToken`, `TestLocalTicketRefusedForOrchestrator`.
- Command: `go test ./internal/credsvc/ -run 'LocalTicket|LocalClaim|CloudClaimStill' -count=1`
- Red step: `TestLocalClaimWithoutJobToken` fails with today's `ClassJobAccount` refusal.
- Depends on: C1 (the field's shape).
- Commit: `credsvc: a local ticket and its ticket-only claim (D4500)`
- Reviewer tier: opus, mandatory independent review; lands on the owner's word.

### T2: later calls of a local record, and SECURITY.md (`local-identity`)
- Acceptance: for a record marked local, `Authenticator.Request` accepts the run's Firebase token alone and still refuses after `RunEnded`; a cloud record without the job token is refused as today; `SECURITY.md` and `website/content/security.md` gain one "Local runs" paragraph: where the run token lives, its bound, and that `fugaro exec` keeps D149.
- Files: `internal/credsvc/auth.go`, `internal/credsvc/auth_test.go`, `SECURITY.md`, `website/content/security.md`.
- Interfaces: consumes C1.
- Tests: `TestLocalRecordRunTokenAlone`, `TestLocalRecordRefusedAfterOutcome`, `TestCloudRecordNeedsJobToken`; docs: `go test ./internal/cli/ -run Docs`.
- Command: `go test ./internal/credsvc/ -run 'LocalRecord|CloudRecordNeeds' -count=1 && go test ./internal/cli/ -run Docs -count=1`
- Red step: `TestLocalRecordRunTokenAlone` fails on the missing job token.
- Depends on: C1.
- Commit: `credsvc: a local record's calls carry the run token alone (D4500)`
- Reviewer tier: opus, mandatory independent review; lands on the owner's word.

### T3: the runner claims and calls without a metadata server (`local-identity`)
- Acceptance: on the `docker-local` platform the runner claims with the ticket alone (no `metadataIDToken`), its gateway's service upstream attaches no job token and names the run by its codec name, and every other runner path (fence, cascade, no self-upgrade refusal) is the cloud path, not `Deps.Local`.
- Files: `internal/runner/identity_claim.go`, `internal/runner/gateway.go`, `internal/runner/identity_claim_test.go`, `internal/runner/gateway_test.go`.
- Interfaces: consumes C1 and C2.
- Tests: `TestClaimOnDockerLocalSkipsMetadata`, `TestServiceUpstreamDockerLocalNoJobToken`.
- Command: `go test ./internal/runner/ -run 'DockerLocal' -count=1`
- Red step: the claim test fails dialling the fake metadata host it must not reach.
- Depends on: C1, C2.
- Commit: `runner: claim and call as a local run (D4500)`
- Reviewer tier: opus, mandatory independent review.

### T4: a run whose outcome is written exits (`local-backend`)
- Acceptance: when any service call returns the `RunEnded` refusal, the runner stops its stages and exits non-zero with one line, writing nothing further (D4509).
- Files: `internal/runner/runended.go` (new), `internal/runner/runended_test.go` (new), `internal/runner/runner.go`.
- Interfaces: consumes the existing `credsvc.RunEnded` refusal.
- Tests: `TestRunnerExitsOnRunEnded`.
- Command: `go test ./internal/runner/ -run RunEnded -count=1`
- Red step: today the runner retries the refused call.
- Depends on: none.
- Commit: `runner: exit on a run-ended refusal (D4509)`
- Reviewer tier: standard.

### B1: the docker-local backend (`local-backend`)
- Acceptance: `internal/backend/docker` implements `backend.Backend` and `backend.LocalCapacity` over the `docker` CLI and passes `backendtest.Run` on a fake command runner. Launch is `docker run -d --rm --name <codec name>` with `--memory`/`--cpus` from the workflow (D4508), the run's environment as `batch/env.go` builds it, the ticket, the x86 image by its recorded digest with `--platform linux/amd64`, and the fewest security options the fence needs; it never mounts a Docker socket. Execution/List read `docker inspect`/`docker ps` filtered on a `fugaro.run` label; Logs reads `docker logs`; Cancel is `docker stop`; Free is `docker info` `MemTotal` minus the running Fugaro containers' limits.
- Files: `internal/backend/docker/docker.go` (new), `internal/backend/docker/capacity.go` (new), `internal/backend/docker/docker_test.go` (new), `internal/backend/docker/capacity_test.go` (new), `internal/backend/docker/fence_docker_test.go` (new, `//go:build docker`: `fence.Probe` passes in the base image with the chosen options).
- Interfaces: consumes C2; produces the backend I1 opens.
- Tests: `TestDockerLocalConformance`, `TestLaunchArgsNoSocket`, `TestFreeSubtractsRunning`, `TestFenceProbeUnderDocker` (docker tag).
- Command: `go test ./internal/backend/docker/ -count=1` and, on a machine with Docker, `go test -tags docker ./internal/backend/docker/ -run FenceProbe -count=1`
- Red step: the conformance suite fails on the empty package.
- Depends on: C2.
- Commit: `backend/docker: run a job on the local Docker daemon (D4506, D4508, D4511)`
- Reviewer tier: opus (the security options and the environment it hands the job).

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
- Acceptance: `runview` reads a `docker-local` execution name it cannot inspect as running on another machine while the heartbeat is fresh, never an error; a local run's compute is `$0`, known; `fugaro logs` on another machine prints one line naming the launching machine (D4510, D4512).
- Files: `internal/runview/runview.go`, `internal/runview/runview_test.go`, `internal/cli/logs.go`, `internal/cli/logs_test.go`.
- Interfaces: consumes C2's codec.
- Tests: `TestRunviewDockerLocalElsewhere`, `TestRunviewDockerLocalCostZero`, `TestLogsDockerLocalElsewhere`.
- Command: `go test ./internal/runview/ ./internal/cli/ -run 'DockerLocal' -count=1`
- Red step: runview reports `infra_error` for the unknown name.
- Depends on: C2.
- Commit: `runview, logs: a local run seen from another machine (D4510, D4512)`
- Reviewer tier: standard.

### P1: the placement step (`placement`)
- Acceptance: `placeLaunch` returns local when `local.max_jobs` > running local jobs, the backend's free memory ≥ the workflow's memory, the workflow is not `docker: true` and the process is on no backend's platform; otherwise cloud, with one info line naming the reason. `local.max_jobs` is a `localKeys` entry, default 0, with a settings row.
- Files: `internal/cli/placement.go` (new), `internal/cli/placement_test.go` (new), `internal/localcfg/keyhome.go`, `internal/localcfg/localcfg.go`, `internal/settings/registry.go`.
- Interfaces: consumes C2's `LocalCapacity` and key name, against a fake.
- Tests: `TestPlaceLocalUnderCap`, `TestPlaceCloudAtCap`, `TestPlaceCloudShortOfMemory`, `TestPlaceCloudDockerWorkflow`, `TestPlaceCloudOnPlatform`, `TestPlaceCloudWhenOff`.
- Command: `go test ./internal/cli/ -run 'TestPlace' -count=1 && go test ./internal/localcfg/ ./internal/settings/ -run 'LocalMaxJobs' -count=1`
- Red step: the package has no `placeLaunch`.
- Depends on: C2.
- Commit: `cli: place a launch locally first, the cloud as overflow (D4504, D4506–D4508, D4511)`
- Reviewer tier: standard.

### P2: the documents (`placement`)
- Acceptance: `docs/backends.md` gains a "Local runs" section; the `working` skill says a run may be local, how to turn it on (`fugaro settings set local.max_jobs N`) and that a local run's logs are on its machine. Plugin and docs tests pass.
- Files: `docs/backends.md`, `plugin/skills/working/SKILL.md`.
- Interfaces: consumes C2's key name.
- Tests: `go test ./plugin/... -count=1`, `go test ./internal/cli/ -run Docs -count=1`.
- Command: `go test ./plugin/... -count=1 && go test ./internal/cli/ -run Docs -count=1`
- Red step: the skill names `local.max_jobs`, which the plugin test fails until P1's key exists; P2 rebases on P1 before it lands (I1 depends on both).
- Depends on: C2.
- Commit: `docs: local runs`
- Reviewer tier: opus (plugin skill).

### I1: wire local placement into the launch (`local-backend`, `placement`)
- Acceptance: the stub is deleted; `launchRun` calls `placeLaunch` and launches on the docker-local backend with a local ticket, or on the cloud backend as today; the docker backend resolves the image through M2. End to end on fakes: with `local.max_jobs: 1`, the first of two launches is local and the second cloud; a `docker: true` workflow is cloud; a run with no title is still refused.
- Files: `internal/cli/local_open_stub.go` (deleted), `internal/cli/run.go`, `internal/cli/cloud.go`, `internal/backend/docker/docker.go`, `internal/cli/placement_e2e_test.go` (new).
- Interfaces: consumes C1, C2, B1, B2, B3, P1, P2, T1, T2, T3, M2.
- Tests: `TestLocalPlacementEndToEnd`.
- Command: `go test ./internal/cli/ -run 'LocalPlacementEndToEnd|TestPlace' -count=1 && go test ./internal/backend/docker/ -count=1`
- Red step: with the stub, the first launch goes to the cloud.
- Depends on: C1, C2, B1, B2, B3, P1, P2, T1, T2, T3, M2 (each the side it wires).
- Commit: `cli: launch locally when there is room (D4500, D4506)`
- Reviewer tier: opus.

### M1: an operator's update builds the ARM half (`multi-arch`)
- Acceptance: on an arm64 host, as an operator, `fugaro update`'s images stage builds every catalog entry whose `latest` is not an index holding its recorded x86 digest, for `linux/arm64`, pushes it, and points `latest` at an index of the recorded x86 digest and the new arm64 digest; no stored record's digest changes (D4502). Elsewhere it prints one info line and builds nothing. With runs in flight it changes nothing they hold.
- Files: `internal/image/arm.go` (new), `internal/image/arm_test.go` (new), `internal/cli/init_images_catalog.go`, `internal/cli/update_catalog_arm_test.go` (new).
- Interfaces: produces the index M2 and M3 read.
- Tests: `TestArmHalfBuiltForStaleEntry`, `TestArmHalfKeepsRecordedDigest`, `TestArmHalfSkippedOffArm`, `TestArmHalfSkippedForNonOperator`.
- Command: `go test ./internal/image/ ./internal/cli/ -run 'ArmHalf' -count=1`
- Red step: no ARM build exists.
- Depends on: none.
- Commit: `update: build the ARM half of each catalog image on an operator's ARM Mac (D4501, D4503)`
- Reviewer tier: opus (pushes to the registry cloud jobs pull from).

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
- Acceptance: every reader of a catalog tag (`imagecheck`'s registry read and any other the task finds) treats an index whose amd64 child is the recorded digest as current, not stale and not rebuilt (O2).
- Files: `internal/imagecheck/registry.go`, `internal/imagecheck/registry_test.go`, `internal/imagecheck/triggers.go`.
- Interfaces: reads M1's index shape, settled by D4502.
- Tests: `TestIndexWithRecordedChildIsCurrent`.
- Command: `go test ./internal/imagecheck/ -run IndexWithRecordedChild -count=1`
- Red step: the index digest differs from the record and reads as stale.
- Depends on: none.
- Commit: `imagecheck: an ARM index over the recorded digest is current (D4502)`
- Reviewer tier: standard.

## Parallel execution

Edges kept:

- T2, B2 → C1: the field they read. T1 and B1, the providers, are written against the contract too; the graph lists only the consumers' edges.
- T3 → C1, C2: the claim shape and the platform codec.
- B3, P1, P2 → C2: the codec, capacity interface and key name.
- I1 → C1, C2, B1, B2, B3, P1, P2, T1, T2, T3, M2: it wires them; behaviour, no contract would do.

Edges broken:

- P1 → B1 by C2: placement needs the capacity interface, not Docker.
- T3 → T1 by C1: the runner needs the claim's shape, not the service.
- B2 → T1 by C1: the launcher needs the field, not the service.
- B3 → B1 by C2: readers need the codec's names, not the backend.
- T2 → T1 by C1: the later-call check needs the record's mark, not the ticket route.
- T3 → B1 by C2: the runner needs the platform codec, not the backend.
- P2 → P1 by C2: the documents need the key name, not the placement code.

Levels:

| Level | Tasks |
| --- | --- |
| 0 | C1, C2, T4, M1, M2, M3 |
| 1 | T1, T2, T3, B1, B2, B3, P1, P2 |
| 2 | I1 |

Critical path, as `fugaro plan graph` reads it: C1 → B2 → I1, three tasks, weight 5 (bottleneck C1). Without the breaks it is three tasks of weight 6. The gain is small in weight but real in width: eight tasks run at once at level 1 instead of waiting on T1 and B1. The providers T1 and B1 also compile against C1 and C2, so every level-1 task launches after both contracts merge.

Shared files: no level holds two writers of one file.

| File | Writers (level) |
| --- | --- |
| `internal/runner/gateway.go` | T3 (1) |
| `internal/runner/runner.go` | T4 (0) |
| `internal/cli/run.go`, `internal/cli/cloud.go` | I1 (2) |
| `internal/backend/docker/docker.go` | B1 (1), I1 (2) |
| `internal/cli/init_images_catalog.go` | M1 (0) |
| `internal/localcfg/localcfg.go`, `keyhome.go` | P1 (1) |
| `SECURITY.md`, `website/content/security.md` | T2 (1) |
| contract files | C1, C2 only |

Contract changes anticipated: `R-placement-values` (C1) if a third placement appears, reaching T1, T2, T3, B2; `R-capacity` (C2) if the capacity check needs CPU, reaching B1, P1.

## The graph read

`fugaro plan graph --plan docs/local-runs/implementation-plan.md` (0.43.0) reads the graph with no refusal: 7 edges broken, 0 kept, 5 tasks added (two contracts, one integration, two anticipated contract changes), 3 levels, critical path C1 → B2 → I1, weight 6 → 5. It printed no estimate line, so this plan quotes none; any estimate is informational and reserves no budget.

## Checks (owner-run, after the release)

- **Check 1400.** On an ARM Mac with Docker Desktop: `fugaro settings set local.max_jobs 2`, then `fugaro run` a small task twice; both reach `ready` locally (`docker ps` shows them), and the run logs show the fence probe passed. Repeat with an x86-only entry (Rosetta).
- **Check 1401.** Launch a local run, sleep the Mac for 10 minutes, wake it: `fugaro runs ls` shows it crashed, and no Fugaro container remains after a minute.
- **Check 1402.** As an operator on an ARM Mac: `fugaro update`; `docker buildx imagetools inspect <entry>:latest` lists linux/amd64 (the recorded digest) and linux/arm64; a following local run pulls arm64.

## After-deploy steps

None for operators beyond `fugaro update`: `local.max_jobs` defaults to 0, and the ARM build is one of `update`'s stages. I1's release notes say how to turn local runs on.
