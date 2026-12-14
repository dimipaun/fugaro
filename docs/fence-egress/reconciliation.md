# Fence egress: reconciliation

Checked against `main` at `fd1b7686c7`, 2026-12-11. Where this disagrees with `spec.md`, this wins.

## Capability map (D4056)

| Module | Responsibility | Depends on |
| --- | --- | --- |
| `passwd` | The fence entry bind-mounts a passwd whose uid-0 home is `$HOME` (#5289) | nothing |
| `warm-network` | `warm` runs under the mise fence and environment (amends cache-fallback-warm T5) | cache-fallback-warm T5 itself, which this amends in place |
| `egress` | A catalog entry's `egress` list reaches every fence with a network of its own, as a hosts file and a relay the runner checks | nothing in this plan |
| `hint` | A fenced verify failure that looks like no network says so in the report | `egress` (its text names the catalog `egress` fix) |

Build order: `passwd` (in 0.39.1, D4059), then `warm-network` with cache-fallback-warm, `egress`, `hint`.

## Assumptions

- A1. "Shared profile job" means any job whose image is a catalog entry's: a profile job, or a per-repository workflow job on a catalog image. The fence is the same for all cloud runs; where each learns its entry is R7.
- A2. A registry is reached by host name over TCP (HTTPS, or HTTP when a port says so). IP-literal registries are out of scope.
- A3. A private registry's credentials stay in the image (its `settings.xml`, `.npmrc`) or in the workflow's secrets, as today. Fugaro adds none.
- A4. A local run (`fugaro exec`, no fence) changes in no way.

## Spec concepts and what exists

| Spec concept | What the repository has |
| --- | --- |
| A step with the network before the agent | `fence.Options.KeepNetwork`, the runner's `miseFence`, `provisionEnv` (`internal/runner/provision.go`) |
| A prefetch command | cache-fallback-warm's `warm` (T5, R5): planned, approved, not launched, under `childFence` and `r.env` |
| An owner-declared list on the image | `config.Entry.Services`: config-only (`json:"-"`), published as the top-level `image_services` key (`projectpolicy.ImageServicesFromCatalog`, `ServicesFor`), stamped on every launch (`servicesLaunchEnv`, `backend.ServicesEnv`), read by the runner (`imageServices`) into `fence.Options.Services` |
| An egress proxy refusing link-local | Named as the remedy in `SECURITY.md`'s `mise install` item; not built |
| A place the failure is explained | `LogTail` (`internal/runner/report.go`), filled by `logTail` from the failed verify record and shown in the pull request's report |

## Findings

- **F1 (Exists).** `KeepNetwork` and `provisionEnv` are the mechanism the spec's item 1 needs. `provisionEnv(env, token)` filters what it is given: `FUGARO_*`, `GITHUB_TOKEN`, `GH_TOKEN`, provider keys and model credentials go; the rest stays. Resolution R5.
- **F2 (Exists).** `warm` is cache-fallback-warm T5 (R5 there). It runs at the end of bootstrap, after the workflow's secrets are fetched, through `procgroup.Run` with `childFence` and `r.env`. Under `childFence` it cannot download, so on a first run it can never seed anything (#5288). D4054, D4057.
- **F3 (Gap).** `KeepNetwork` is refused with `Services` by the entry (`parseEntry`). `warm` under it starts no services of its own; the runner's bootstrap services are in the network it shares, so a `warm` that needs one finds it. Nothing to change.
- **F4 (Exists).** `SECURITY.md` already states the `mise install` residual (metadata server, the runner's loopback git forward and gateway) and names "an egress proxy that refuses link-local and loopback" as its remedy. `warm` joins that item; `egress` is that remedy for fenced commands, not yet for mise (D4060).
- **F5 (Gap).** Maven's resolver does not read `HTTPS_PROXY`; it takes a proxy from `settings.xml` or, depending on the transport, JVM properties (U1). A proxy driven by environment variables needs one setting per tool. D4055 takes the transparent route instead: the tools resolve and connect as if the network were there.
- **F6 (Rule).** The `image_catalog` node block decodes strictly (`catalogEntryMembers`, `DisallowUnknownFields`), and the credentials service re-reads the node per model call. An `egress` member inside it would make every older reader refuse the whole policy mid-run. `egress` therefore follows `services` exactly: `json:"-"` on the entry, published as a top-level `image_egress` key that older readers list as unknown and tolerate (P8). No policy version bump: an older reader ignoring it grants nothing.
- **F7 (Rule, amended after review).** A launch stamp like `ServicesEnv` would not hold the list to the owner: a run started without the CLI reads the image's own `ENV`, and a launcher's local catalog sets `entry.Services` from its own yaml (`run.go`, both `ServicesFor` sites). The runner already reads the published node (`r.projectPolicy`) and the stamp the deploy writes, `FUGARO_IMAGE_ENTRY`, which a launch may not set (`ReservedEnvNames`). R7.
- **F8 (Exists).** The fence entry lives for the whole command as the PID namespace's init (`waitChild`), runs in a mount namespace of its own (`--mount-proc`) and makes a temporary directory per fence (`Entry`). The passwd copy, the hosts copy and the relay goroutines live there.
- **F9 (Gap).** The relay's far side is a unix socket under the run's state directory, which a fenced process can open directly and write any target to. The allow-list is therefore enforced by the runner on the socket's far side, never by the entry alone. R2.
- **F10 (Gap).** A name the list allows may resolve to a link-local or loopback address (`metadata.google.internal` does; a hostile DNS answer can). The runner resolves, refuses the connection if any answer is in a refused range, and dials the address it checked. R2.
- **F11 (Gap, widened after review).** An allowed host is reachable for any request, a publish included. A host that accepts writes from anyone (a public registry, a git host) is a way out for what a fenced process holds: the workflow's secrets and the code. The runner checks the address, not the TLS name, so a listed host behind a shared CDN admits that CDN's other tenants; and private ranges are allowed. `SECURITY.md` says all three beside the `egress` paragraph.
- **F12 (Gap).** The agent's stage runs under `childFence` too, so it gets the hosts and the relay: a dependency the agent adds mid-run resolves. An agent stage run unfenced (oauth with no gateway, a stage account) keeps the job's network as today.
- **F13 (Exists).** The review job's mutation check uses `fence.Namespaces()` with no entry and runs `go test` only: no `user.home` reader and no registry. Neither `passwd` nor `egress` reaches it; declined.
- **F14 (Gap).** A derived per-repository image warms dependencies at build time (`docs/design/v1.md` §7.2); a catalog image does not, which is why shared-profile repositories hit #5288. `docs/checkout.md`'s "The dependency warm-up is the agent's job (or your `commands.build`)" is wrong for them; it changes in the `warm-network` docs task.
- **F15 (Gap).** `LogTail` carries `Source` and `Lines` and is rendered into the pull request's report; it has no slot for a hint. A `Hint` string on it, rendered as one line before the code block, is the report half of D4058. It is markdown, not a wire format: no schema changes.
- **F16 (Rule).** "`fugaro update` is the whole upgrade": `egress` is a new optional catalog key with no migration. An older runner ignores `image_egress`, so a mixed installation behaves as today until the runner is new. `update` needs no new step; the published node carries `image_egress` from the publish the update already performs (E2 pins it).
- **F17 (Gap).** `passwd` must not break a fence: with `$HOME` unset or not absolute, no uid-0 line, or a bind that fails, the entry writes one line to stderr and runs the child with the passwd it has. R4.
- **F18 (Rule).** `docs/checkout.md`, `SECURITY.md` and `docs/base-image.md` carry pinned sentences (`go test ./internal/cli/ -run Docs`); `website/content/security.md` is generated from `SECURITY.md` (`go run ./internal/clidoc`).

- **F19 (Wrong, found in review).** The spec's "the same accepted residual `mise install` carries" understates `warm`. Mise gets `provisionEnv(r.d.Env)`, with no workflow secrets; `warm` gets `r.env`, which holds them, and on a follow-up it runs build files the agent wrote (`.mvn/extensions.xml`, a `postinstall`). With the network, a hostile branch can send those secrets out and reach the metadata server. D4061.
- **F20 (Gap, found in review).** A fenced agent can plant a jar or plugin in a cache entry without `warm` (`~/.m2`); write-back saves it, and a later run's networked `warm` runs it, the default branch's included through a fallback (cache-fallback-warm D3972). D4062.
- **F21 (Gap, found in review).** A new catalog key needs its settings registry row (`internal/settings/registry.go`, beside `image_catalog.entries.*.services`), its `schemas/settings.schema.json` entry and the registry figure the config-management docs pin (`cfmRegistryRows` in `internal/cli/docs_config_management_test.go`, and `docs/config-management/`). It lands with the key itself in E1, or `main` is red between the two (round 2).

## Resolutions

- **R1. The `egress` key.** On a catalog entry (`config.Entry.Egress`): a list of `host` or `host:port`, lower-case DNS names, no wildcard, no IP literal, port default 443, at most 64 entries. Validated where `services` is (`validateCatalogServices`' neighbour), so a bad entry is refused where the owner wrote it.
- **R2. The runner's side.** A listener on `egress.sock` under the run's state directory. Each connection opens with one line, `host:port`, of at most 300 bytes, read within 5 seconds; at most 64 connections are open at once. The runner refuses a target that is not on the list exactly; resolves it; refuses when any answer is loopback, link-local (IPv4 and IPv6), unspecified (all of `0.0.0.0/8`), multicast, NAT64 (`64:ff9b::/96`) or GCP's IPv6 metadata address (`fd20:ce::254`); dials the checked address with a 10-second connect timeout; and copies both ways. Other private ranges are allowed (a private Nexus). A refusal closes the connection and logs one line with the reason and the host, passed through `safetext.OneLine` and clipped, since the fenced process chose it; after the first 20 refusals the runner logs only a count, once, at the end of the run. Only an isolated run with a non-empty list listens.
- **R3. The fence's side.** For a fence with a network of its own and a non-empty list, the entry copies `/etc/hosts`, appends `127.1.0.N <host>` for the Nth distinct host, bind-mounts the copy over `/etc/hosts`, and listens on `127.1.0.N:<port>` for each declared port, relaying each accepted connection to the socket with its `host:port` line. `KeepNetwork` fences get neither (they have the network). The list reaches the entry as an `Options.Egress` argument, like `Services`.
- **R4. passwd.** Every fence the entry starts, `KeepNetwork` included: copy `/etc/passwd`, set the home field of the uid-0 line to `$HOME`, bind-mount the copy over `/etc/passwd`. F17's cases, and a `$HOME` holding `:` or a newline, warn on stderr and carry on.
- **R5. `warm`'s fence and environment.** T5's "`childFence`, `r.env`" becomes "`miseFence`, `provisionEnv(r.env, "")`": no `GITHUB_TOKEN`, workflow secrets kept (they are not `FUGARO_`-named). Everything else in T5 and R5 there stands.
- **R6. The hint.** After a failed fenced verify command, if its log tail matches a fixed list of name-resolution and connection failures (`Temporary failure in name resolution`, `UnknownHostException`, `ENOTFOUND`, `EAI_AGAIN`, `Could not resolve host`, `Network is unreachable`; not `Could not transfer artifact`, which a registry's 401 also prints), the report's tail carries one hint and the runner logs it once. With no `egress` list and a catalog entry: `Fenced commands have no network: list the registry under the image's catalog egress.` With no entry: `Fenced commands have no network: this job has no catalog entry to list a registry under.` With a list: `Fenced commands reach only the image's catalog egress hosts: add the missing one there.` With a list and an address refusal of a listed host during the run (E4's listener records it): `A catalog egress host resolved to a blocked address: point it at a routable one.` (D4065; amended 2026-12-13, owner: the warm clause is a follow-up once cache-fallback-warm T5 merges.)
- **R7. Where the list comes from (D4063, corrected in round 2).** The runner looks it up itself, `EgressFor(<entry>)` on the published node it already reads, with no launch stamp and no environment variable of its own. The entry is the job's: whenever the run is on a project job (`r.projectJob()` reports true), that job's `Entry` (`ProfileJobOfPolicy` over the job's name; empty on a per-account or implicit review job, which then gets no egress), and never the environment, since a project job's environment carries no `FUGARO_IMAGE_ENTRY` (`infra/projectjobs.go`'s `projectJobEnv`) and an image `ENV` would then stand; otherwise, on a per-repository workflow job, the `FUGARO_IMAGE_ENTRY` the deploy writes (`infra/spec.go`). No published node means no egress. Residuals, stated in `SECURITY.md`: a workflow job not applied since D1371 can still carry an image-set stamp; and on Batch the launcher passes the job's environment through (`JobEnvNames`), so a modified launcher could name another entry of the owner's catalog.

## Decisions

| # | Question | Recommendation | Answer |
| --- | --- | --- | --- |
| D4050 | How fenced build commands reach a registry | An allow-list alone | **Both, phased**: `warm` with the network first, the allow-list after (not the recommendation). Owner, 2026-12-11. |
| D4051 | Who declares the allowed hosts | The catalog entry | **The catalog entry.** Owner, 2026-12-11. Repository text is code; a project-policy list widens, which the merge does not model. **Amended after review** (F7): a launch stamp did not hold it to the owner, so the runner reads the published node itself (D4063, confirmed by the owner the same day). |
| D4052 | #5289's fix | Bind a passwd file | **Bind a passwd file.** Owner, 2026-12-11. Every passwd reader is fixed, the entry keeps its capabilities. |
| D4053 | Saying up front that fenced commands have no network | Name it on failure | **Name it on failure.** Owner, 2026-12-11. A validate note would fire for every repository. |
| D4054 | Phase 1's step | `warm` with the network | **`warm` with the network**, no `commands.prefetch`. Owner, 2026-12-11. |
| D4055 | Phase 2's mechanism | Hosts file and relay | **Hosts file and relay** (amends the spec's HTTP proxy). Owner, 2026-12-11. Every tool works unchanged; exact names only. |
| D4056 | The capability map | Four modules | **Approved.** Owner, 2026-12-11. |
| D4057 | How T5's change lands | Amend T5 in place | **Amend T5 in place**: this pull request edits `docs/cache-fallback-warm`. Owner, 2026-12-11. |
| D4058 | Where the hint appears | Report and log | **Report and log**; the agent's prompt is unchanged. Owner, 2026-12-11. The report is the pull request's (F15), so no `result.json` field (amended after the check, same answer). |
| D4059 | `passwd`'s release | 0.39.1 | **0.39.1.** Owner, 2026-12-11. The rest follows cache-fallback-warm. |
| D4060 | `warm` and `mise` behind `egress` | No, a later spec | **No, a later spec.** Owner, 2026-12-11. They keep the network and the residual `SECURITY.md` states. |

| D4061 | `warm`'s workflow secrets, given F19 | Keep them and say so | **Keep them; `SECURITY.md` states that a networked `warm` can send them out.** Owner, 2026-12-11. A private registry's credentials are often those secrets. |
| D4062 | The cache-plant path, F20 | Accept and state it | **Accept and state it.** Owner, 2026-12-11. Moving `warm` behind `egress` (D4060's later spec) closes it. |
| D4063 | How the runner gets the list | Read the published node | **The runner reads the published node; the launch stamp (E3) is dropped.** Owner, 2026-12-11. |
| D4064 | H1's order after cache-fallback-warm T5, which crosses plans | A gate in H1's brief | **Superseded 2026-12-13 (owner): H1 ships without the gate.** H1 waits for no T5 and checks no warm path; its hints name no `warm` command. A follow-up adds the warm clause to R6 once T5 merges. |
| D4065 | The hint when a listed host is refused by address | A fourth hint text | **A fourth text (R6).** Owner, 2026-12-12. "Add the missing one" would send the owner the wrong way. |
| D4066 | An `egress` row in `docs/config-ownership/audit.md` | Add it in E1 | **Add it in E1.** Owner, 2026-12-12. Keeps the audit complete; E1 becomes eight files. |
| D4067 | Rename `FUGARO_IMAGE_ENTRY`, which reads like Docker's `ENTRYPOINT` | `FUGARO_CATALOG_ENTRY`, its own task | **`FUGARO_IMAGE_NAME`** (not the recommendation), as task N1 in this plan. Owner, 2026-12-12. It matches `fugaro.yaml`'s `image_name`. For one release the deploy writes both names and every reader falls back to the old one, so a run in flight and an image not yet rebuilt keep working. |

## Open tensions and items

None.

## UNVERIFIED

- **U1.** That Maven 3.9's default transport ignores `HTTPS_PROXY`. Moot under D4055; recorded because it is why D4055 was asked.
- **U2.** That Maven with a cache `warm` filled builds with no network and no `-o` (release dependencies and plugins resolve from `~/.m2`; a `SNAPSHOT` metadata check only warns). Settled by Check 1161 on the reporter's repository.
- **U3.** That a bind mount over `/etc/passwd` and `/etc/hosts`, and a listener on `127.1.0.N:443`, are allowed to the fence's uid 0 on Cloud Run gen 2. The fence already mounts `/proc` there, which is the same permission class. Settled by Checks 1160 and 1162.
