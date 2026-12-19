# Local runs: reconciliation

The amended spec. Where it disagrees with [spec.md](spec.md), this document wins. Checked against `origin/main` at `6deda6ae99`, 2026-12-19. Owner: Dimi Paun. Decisions D4500–D4519 and Checks 1400–1409 are this work's block (the highest on `main` were D4489, reserved by one-project-file, and Check 1381).

## Capability map (approved 2026-12-19)

| Module | Responsibility | Depends on |
| --- | --- | --- |
| `local-identity` | A laptop container claims a run identity from the credentials service with no metadata server | none |
| `local-backend` | A `backend.Backend` that runs the job with `docker run` on the launching machine, and the interrupted-run path | `local-identity` (behaviour), contract `C-local-codec` |
| `placement` | Local first, cloud as overflow: the per-machine cap and the Docker memory check, per launch | `local-backend` (interface only) |
| `multi-arch` | An ARM half for every catalog image, built on an operator's ARM Mac and pushed under the same tag | none |

Build order: `local-identity` → `local-backend` → `placement`; `multi-arch` runs on its own. Until `multi-arch` lands, a local run on Apple Silicon runs the x86 image under Rosetta (the spec's fallback).

## Assumptions

- A1. "Local" means the machine that launches the run: `fugaro run`, `fugaro review --pr`, `fugaro resume`, the local orchestrator daemon and the console (which spawns `fugaro run`). It never means another person's laptop.
- A2. "VM" in the spec is the existing `cloud-batch` backend. Overflow goes to whichever cloud backend the installation selected.
- A3. A local job runs the same runner binary, in the same image, as a cloud job. Only where the container runs and how it proves its identity differ.
- A4. Docker means a Linux daemon: Docker Desktop's VM on macOS, or native Docker on Linux. Windows is out of scope.
- A5. "Marked failed" means the existing crashed outcome (`infra_error`), not a new status.

## What the repository already has

| Spec concept | What the repository has |
| --- | --- |
| Execution backend | `internal/backend.Backend` (Launch, Execution, List, Logs, Cancel, LongestTaskTimeout), `backend.Open`, `cli/cloud.go` `cloudOpeners`, conformance suite `backendtest.Run` |
| Local execution | `fugaro exec --task-file` (`cli/exec.go`, `backend.LocalPlatform`): in-process, the developer's own credentials, no fence, never the credentials service (D149) |
| Credentials through the service | ticket (`cli/launch_identity.go` `launchTicketFor`), claim (`runner/identity_claim.go`, `credsvc/identity_claim.go`), downscoped storage token, model forwarding |
| Egress fence | `internal/fence` (in-container `unshare -Urnpf`) plus the runner's `egress.sock` allow-list (`runner/egress.go`); no GCP network egress control exists |
| Multi-arch | the release base `fugaro-base` is already one index for linux/amd64 and linux/arm64, built natively (`.github/workflows/images.yml`, `images/build-base.sh`) |
| Local image build | `fugaro image build --local` (`internal/image/local.go` `BuildLocal`): builds and smoke-tests on the local daemon, never pushes |
| Concurrency cap | `max_parallel` (`localcfg.MaxParallel`, default 20, a project key) counted by `cli/run.go` `checkMaxParallelFor` over the cloud backend's `List` |
| Marking a vanished run failed | the sweeper (`internal/budget/sweep.go`): no live execution and a heartbeat older than 5 min → `crashed` and the outcome |

## Findings

- **F1 (Rule; identity).** The claim route admits only `ClassJobAccount`: a Google ID token for an installation job account from the metadata server (`credsvc/auth.go` `Authenticator.verifyJob`, `runner/gateway.go` `metadataIDToken`), plus a VM attestation for a Batch record (`credsvc/claim_attestation.go` `checkClaimVM`). A laptop container has neither. D149 (`docs/credentials-service/reconciliation.md` F9) kept laptop runs off the service on purpose. **Consequence:** the spec's "credentials come through the credential service" needs a new claim class and amends D149 (D4500).
- **F2 (Gap; identity).** After the claim, every call presents the run's Firebase token **and** a fresh job ID token (`auth.go` `Authenticator.Verify`, its `Request` argument). A local run has no second token. **Consequence:** for a record marked local, the service accepts the run token alone (D4500); the run token becomes a bearer for that run's life, bounded by the claim-once fence (`identity_record.go` `rtdbIssuanceStore.Claim`) and `RunEnded`.
- **F3 (Gap; runner mode).** `runner.Deps.Local` and `Platform.InCloud()` switch off the fence (`runner/isolation.go` `isolated`), the service upstream (`serviceUpstream`), self-upgrade and cascade (`cascadeLocalRefusal`). **Consequence:** a local-backend job is **not** `Local`: it needs its own platform codec (`backend/codec.go` `codecs`, modelled on `codec_batch.go`) so the runner takes the cloud path, fence included.
- **F4 (Wrong; backend selection).** The spec treats local as "one more backend" beside Cloud Run and VM. `backend:` is a project key (`localcfg/projectkeys.go`, `ClassProject`), published to every machine, and one backend is opened per command (`openCloudFor`). **Consequence:** local is a per-launch placement above `backend.Open`, holding the local backend and the installation's cloud backend, never a value of `backend:` (D4506).
- **F5 (Gap; fence on Docker Desktop).** The fence needs `CLONE_NEWUSER` and a fresh `/proc` mount inside the container. Cloud Run gen2 allows both. Docker's default seccomp profile and masked `/proc` paths may not (U1). `fence.Probe` fails the bootstrap closed. **Consequence:** the local backend's `docker run` flags are settled by Check 1400, not assumed.
- **F6 (Wrong; architectures).** "Cloud images are x86-64 only" is half true: the base is already x86+ARM. What is x86-only is the catalog images Cloud Build makes (`images/derived/cloudbuild.yaml`, plain `docker build`, no worker pool) and the credentials and history service images, which local runs do not need. **Consequence:** `multi-arch` covers catalog entries only.
- **F7 (Gap; digests).** Every stored catalog digest names the x86 image: the build record (`BuildResult.Digest`), `latest` promotion, smoke-by-digest, `HasManifest` (`cli/doctor.go`, `cli/init_images_catalog.go`, `cli/image_prune.go`) and `imagecheck`'s base comparison. An index under the tag changes what the tag resolves to. **Consequence:** D4502.
- **F8 (Rule; build identity).** The owner's ruling of 2026-12-08 ("catalog builds are the project's": one build identity, `fugaro update` rebuilds every entry) has no second builder. A Mac pushing the ARM half is one. **Consequence:** D4503 amends it: the second builder is an operator's own `fugaro update`.
- **F9 (Gap; placement scope).** `fugaro orchestrator serve` and `fugaro intake serve` launch from Cloud Run (`cli/orchestrator_serve.go`). **Consequence:** they always place in the cloud (D4507).
- **F10 (Gap; caps).** `max_parallel` counts the cloud backend's executions only; a local container is not in that list. **Consequence:** the local cap is separate (D4504) and `max_parallel` keeps its meaning: cloud executions.
- **F11 (Gap; memory).** "Docker's memory is nearly full" has no number. **Consequence:** D4508 makes it observable.
- **F12 (Exists; interrupted runs).** The sweeper already marks a run crashed when its heartbeat is 5 min stale and the cloud execution list does not show it; a local run is never in that list, so a stopped laptop's run is marked crashed with no new code in the cloud. **Gap:** macOS sleep freezes the Docker VM rather than killing it, so the container wakes after its outcome is written. **Consequence:** D4509.
- **F13 (Gap; logs).** `fugaro logs` reads Cloud Logging (`backend/gcp/logs.go`). A local container's logs are only on the launching machine. **Consequence:** D4510.
- **F14 (Gap; Docker workflows).** A `docker: true` workflow needs a Docker socket (Batch bind-mounts the VM's). Mounting the laptop's socket gives the agent root over the user's Docker VM. **Consequence:** D4511.
- **F15 (Gap; cost).** Runner compute prices are nil off Cloud Run (`cli/exec.go` `execPrices`, read by `runner/cost.go`). **Consequence:** a local run's compute is a known zero, shown as `$0`, not "unestimated" (D4512).
- **F16 (Rule; SECURITY.md).** "Cloud keys stay in the cloud", the per-repository identities and the job-account claim are stated for cloud jobs. **Consequence:** SECURITY.md gains a local-runs section in the same task as D4500's service change.
- **F18 (Wrong; found in review round 1).** The credentials service sits behind Cloud Run IAM (`modules/installation/credentials.tf`: no `allUsers` invoker, `invoker_iam_disabled = false`): every call needs an invoker's Google ID token at the door before `Authenticator.Verify` reads anything. A laptop container has no such token, and handing it the person's own token would give agent code the person's class. **Consequence:** D4500 alone cannot reach the service; D4513 adds the door.
- **F19 (Wrong; found in review round 1).** D4502 said cloud runs pin the x86 digest "as today". Catalog jobs run the moving tag `catalog-<entry>:latest` (`backend/gcp/catalog.go` `CatalogImageEntry`, `modules/profilejob/job.tf` `var.job.image`), and Batch runs `b.o.Image` (`batch/run.go`). **Consequence:** once M1 points `latest` at an index, cloud jobs resolve its amd64 child: the same image, provided M1 never writes an index over a stale x86 digest (M1's re-read) and the platforms pick amd64 from an index (U4). D4502 amended.
- **F20 (Gap; found in review round 1).** The `RunEnded` refusal reaches the runner as the same `ErrorUnverifiedRunIdentity` code as every unverified call (`credsvc/server.go` `refuse`). **Consequence:** D4509 needs a distinct wire code, in C1.
- **F21 (Gap; found in review round 1).** The fence's refused ranges (`runner/egress.go` `egressRefusedNets`) omit RFC 1918, `fc00::/7` and Docker Desktop's host address: nothing is there in the cloud, but on a laptop an allow-listed name can resolve into the LAN or the host. **Consequence:** a `docker-local` run refuses them too (T5).
- **F22 (Gap; found in review round 1).** `latest` readers compare the tag's digest with the recorded one (`cli/run.go` drift warning, `cli/imagecheck.go`), through `imagecheck.Registry.Digest`. **Consequence:** an index there reads as drift; M3 makes `Digest` resolve an index to its linux/amd64 child, in one place.
- **F17 (Gap; who sees it).** Teammates' `fugaro watch` and the console read the RTDB registry, so a local run's heartbeat makes it visible; `runview` cannot call `Execution` on a local name from another machine. **Consequence:** the local codec's names read as "on another machine" elsewhere, never as an error (D4510).

## Decisions

| # | Question | Answer | Mark |
| --- | --- | --- | --- |
| D4500 | How does a local run get its credentials? | 2026-12-19: **ticket-only claim.** Amended after review round 1 (F18): the service's door needs an invoker's token, which D4513 supplies through a host relay; the ticket and run token remain the run's only proof. The launcher (already a ticket caller) asks for a ticket marked `local`; the issuance record carries the mark and no job account; the container claims with the one-time ticket alone, and later calls of a local record present the run token alone. The model key never reaches the laptop and the budget is enforced as in the cloud. Amends D149 for the local backend; `fugaro exec` keeps D149. Security path: opus review and the owner's word to land. | recommendation; amended after review |
| D4501 | How do local runs get ARM images? | 2026-12-19: **the Mac pushes the ARM half** under the same tag, as the spec says. Until an entry has one, a local run on ARM uses the x86 image under Rosetta. | not the recommendation (was: Rosetta now, ARM later) |
| D4502 | Which digest do the stored records keep? | 2026-12-19: **the x86 digest**, unchanged everywhere. The tag's index is read only to resolve the ARM child for a local run. No migration. Amended after review round 1 (F19): cloud jobs run the moving `latest` tag, so after M1 they resolve the index's amd64 child, which M1 guarantees is the recorded digest; readers of the tag take that child (M3). | recommendation; amended after review |
| D4503 | When, and as whom, is the ARM half built? | 2026-12-19: **an operator's `fugaro update` on an ARM Mac**, as the operator, for every entry whose ARM half is missing or older than its x86 build. Amends the 2026-12-08 ruling. Not on ARM, or not an operator: one info line, nothing built. | recommendation |
| D4504 | On by default, or opt-in? | 2026-12-19: **opt-in.** Per-machine key `local.max_jobs` (a `localKeys` entry, default 0 = off). | recommendation |
| D4513 | How do a local container's calls get through the service's IAM door? (F18) | 2026-12-19: **a host relay.** A `fugaro` relay process on the launching machine forwards the container's calls, to the routes a local record may use only, and adds the person's own Google ID token at the door. The container holds only the ticket and the run token; the service binds the run to the person whose token the relay presents. The owner asked first why not own keys (D149); after the trade-off (own keys: no service change, PRs authored as the person, service-only model access goes to the cloud) the answer stayed the relay. | not the recommendation (the last one was own keys) |
| D4514 | What may a local run hold on the laptop? | 2026-12-19: **everything a cloud run gets**: the run-scoped git and storage tokens and the workflow's admitted secrets. `SECURITY.md` states that they reach the launching machine. | not the recommendation (was: no workflow secrets locally) |
| D4515 | May a coding agent's session set `local.max_jobs`? | 2026-12-19: **yes**, like any per-machine preference. | not the recommendation (was: the person only) |
| D4516 | The relay's life | Resolution (D4513): a hidden `fugaro local relay`, started by a local launch when none answers, listening on loopback only, exiting when no Fugaro container has run for 10 minutes. If it dies, a local run's calls fail and the run ends as any refused run does. | resolution |
| D4506 | Where does placement live? | Resolution (F4): a per-launch step in `launchRun`, before `be.Launch`; the cloud backend stays the one `backend:` names. | resolution |
| D4507 | Which launchers may place locally? | Resolution (F9, A1): those running on the person's machine. `orchestrator serve`, `intake serve` and any process on a backend's platform always place in the cloud. | resolution |
| D4508 | The memory check | Resolution (F11): each local container runs with `--memory` and `--cpus` set to the workflow's own resources. A launch places locally only if Docker's total memory (`docker info` `MemTotal`) minus the limits of the running Fugaro containers is at least the workflow's memory. No margin, no percentage. | resolution |
| D4509 | A local run that wakes after it was marked crashed | Resolution (F12): the runner exits non-zero on the service's `RunEnded` refusal, and the container is started with `--rm`. No failover, no rerun (the spec's own rule). | resolution |
| D4510 | Logs and status from another machine | Resolution (F13, F17): `fugaro logs` on the launching machine reads `docker logs`; elsewhere it prints one line naming the machine the run is on. `runview` reads a local name as running-elsewhere while the heartbeat is fresh. | resolution |
| D4511 | `docker: true` workflows | Resolution (F14): always placed in the cloud; the laptop's socket is never mounted. | resolution |
| D4512 | Cost | Resolution (F15): compute is a known `$0`; model spend through the gateway as in the cloud. | resolution |

The spec's own open points: CPU and battery signals are later work (declined here); automatic failover is declined, as the spec says.

## Open tensions and items

- O1. D4500 makes the run token a bearer for a local run's life (F2), bounded by claim-once, `RunEnded`, the record's own expiry pinned to the launch's timeout (T2) and the relay's person binding (D4513). The opus review of T1 and T2 confirms the bound.
- O3. The graph lists only consumers' edges on a contract, so `fugaro plan graph` puts the providers T1 and B1 at level 0. They compile against C1 and C2, so they launch after both contracts merge, as the plan says.
- O4. `docker-local` is a new value in the `--json` backend and execution fields the console reads. Follow-up: the console shows it as a local run, not an unknown backend.
- O2. D4501 with D4502: the tag and the records name different digests. A reader that resolves the tag rather than the recorded digest gets the index; every such reader must take the x86 child. Task M3 pins it.

## UNVERIFIED

- U1. Whether Docker Desktop's default seccomp profile and `/proc` masking allow the fence (`unshare -Urnpf --mount-proc`), on arm64 and under Rosetta. Settled by Check 1400 (owner-run).
- U2. Whether Docker Desktop freezes or kills containers on macOS sleep (F12). D4509 covers both; Check 1401 observes it.
- U4. Whether Cloud Run jobs and Batch pick the linux/amd64 child when the image is an index. Settled by Check 1402.
- U5. Whether a Docker Desktop container reaches a relay on the host's loopback through `host.docker.internal`. Settled by Check 1400.
- U3. Whether `docker buildx imagetools create` into the installation's STANDARD Artifact Registry repository works with an operator's ADC. Settled by Check 1402.
