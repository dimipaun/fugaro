# Implementation plan: fence egress and passwd

This plan builds `spec.md` as amended by `reconciliation.md`. Nothing is implemented, and **no task is approved**: each needs the owner's explicit go.

The answers it builds on (owner, 2026-12-11):
- `warm` runs with the job's network (D4054). That is an amendment of cache-fallback-warm T5, made in place in this pull request (D4057), not a task here.
- An owner-declared `egress` list on the catalog entry (D4051), reached through a hosts file and a relay the runner checks (D4055).
- The fence's passwd agrees with `$HOME` (D4052), in 0.39.1 (D4059).
- A failure that looks like no network says so in the report and the log (D4053, D4058).
- `warm` and `mise install` keep the full network; moving them behind `egress` is a later spec (D4060).

## Conventions

- `CLAUDE.md` and `.claude/rules/tests.md` apply:
  - Hermetic tests: `t.TempDir()`, no network. A test that needs `unshare` skips where the kernel refuses it, as `internal/fence`'s do.
  - No secret-shaped literal; no message over 140 characters.
  - A new or changed test file in `internal/cli`, which is opted in, carries its `//fugaro:labels` (E3).
- Run only the named tests. Before each commit: `go build ./... && gofmt -l . && go vet ./...`.
- Always:
  - The runner enforces the list; the fence entry only relays (F9).
  - A run with no `egress` and no fence (local) behaves exactly as today.
- Ask first before:
  - wildcards, IP literals or a protocol beyond TCP in `egress` (R1);
  - `egress` reaching `mise install` or `warm` (D4060);
  - a change to the agent's prompt (D4058).
- Never:
  - an `egress` member inside the `image_catalog` node block (F6);
  - a policy version bump for `image_egress` (F6);
  - a dial to an address that was not checked (R2).

## Global constraints and review focus

- A name that resolves to link-local or loopback is refused, whatever the list says (F10). Pinned by E4's `TestEgressRefusesLinkLocal` and `TestEgressRefusesLoopback`.
- A fenced process writing straight to the socket gets only the list (F9). Pinned by E4's `TestEgressRefusesUnlisted`.
- The address dialled is the address checked (R2). Pinned by E4's `TestEgressDialsCheckedAddress`.
- An older reader of the published node reads the rest of it (F6). Pinned by E2's `TestImageEgressIsAnUnknownKeyToAnOlderReader`.
- The image's own `ENV` cannot set the list (F7). Pinned by E3's `TestEgressStampedOnEveryLaunch`.
- A passwd that cannot be bound never fails the fence (F17). Pinned by P1's `TestRewritePasswdLeavesItAlone`.
- A `KeepNetwork` fence gets no hosts file and no relay (R3). Pinned by E5's `TestEntryRefusesEgressWithKeepNetwork`.

## Slices

1. **passwd** (0.39.1): P1 and K1, then Check 1160.
2. **warm-network**: cache-fallback-warm T5, T6 and T11 as amended here. No task in this plan.
3. **egress**: E1–E7 and K2, then Check 1162.
4. **hint**: H1.

## Tasks

### P1: the fence's passwd agrees with `$HOME`

- Acceptance:
  - In every fence the entry starts, `KeepNetwork` included, `getent passwd 0` gives `$HOME` as the home directory (R4).
  - With `$HOME` unset or relative, no uid-0 line, or a bind that fails, the entry writes one line to stderr and runs the child with the passwd it has (F17).
- Files: `internal/fence/fence.go` (the call in `Entry`), `internal/fence/passwd.go` (new: the pure rewrite), `internal/fence/passwd_linux.go` (new: the bind), `internal/fence/passwd_other.go` (new), `internal/fence/passwd_test.go` (new).
- Interfaces: none consumed; produces nothing another task calls.
- Tests: `TestRewritePasswdHome`, `TestRewritePasswdLeavesItAlone` (the F17 cases), `TestPasswdBindInFence` (Linux, skips without `unshare`).
- Command: `go test ./internal/fence/ -run 'TestRewritePasswd|TestPasswdBind' -count=1`
- Red step: `TestPasswdBindInFence` fails because the fence's uid 0 has `/root` as its home.
- Depends on: none.
- Commit: `fence: passwd gives uid 0 the run's home (#5289)`
- Reviewer tier: opus (the fence is RS5's boundary).

### E1: the `egress` key

- Acceptance:
  - `config.CatalogEntry.Egress []string`, `yaml:"egress,omitempty" json:"-"` (F6).
  - Validation per R1: lower-case DNS names, optional `:port` 1–65535, no wildcard, no IP literal, at most 64; each refusal names the entry and the value.
  - `backend.EgressEnv = "FUGARO_EGRESS"` beside `ServicesEnv`, with its comment (F7).
- Files: `internal/config/catalog.go`, `internal/config/catalog_egress_test.go` (new), `internal/backend/launchenv.go`.
- Interfaces: produces `CatalogEntry.Egress` (E2, E3) and `backend.EgressEnv` (E3, E6).
- Tests: `TestCatalogEgressValid`, `TestCatalogEgressRefused` (table: wildcard, IP, port 0, upper case, 65 entries).
- Command: `go test ./internal/config/ -run 'TestCatalogEgress|TestCatalog' -count=1`
- Red step: `TestCatalogEgressValid` fails to decode the key.
- Depends on: none.
- Commit: `config: a catalog entry's egress list`
- Reviewer tier: standard.

### E2: `image_egress` in the published node

- Acceptance:
  - `projectpolicy.ImageEgress` (`map[string][]string`), the top-level `image_egress` key in the known-keys list, `ImageEgressFromCatalog` and `Policy.EgressFor`, mirroring `image_services`.
  - `config publish` (`init_policy_publish.go`), `project_cmd.go` and `image_allow.go` carry it exactly where they carry `image_services`.
  - A reader that does not know the key lists it as unknown and reads the rest (F6).
- Files: `internal/projectpolicy/policy.go`, `internal/projectpolicy/egress_test.go` (new), `internal/cli/init_policy_publish.go`, `internal/cli/project_cmd.go`, `internal/cli/image_allow.go`.
- Interfaces: consumes E1's `CatalogEntry.Egress`; produces `Policy.EgressFor` (E3).
- Tests: `TestImageEgressRoundTrip`, `TestImageEgressIsAnUnknownKeyToAnOlderReader`, `TestPublishCarriesImageEgress`.
- Command: `go test ./internal/projectpolicy/ -run TestImageEgress -count=1 && go test ./internal/cli/ -run TestPublishCarriesImageEgress -count=1`
- Red step: `TestImageEgressRoundTrip` fails: the key is dropped.
- Depends on: E1 (interface: the field; a contract would be most of E1).
- Commit: `projectpolicy: publish the catalog's egress lists`
- Reviewer tier: standard.

### E3: the launch stamps `FUGARO_EGRESS`

- Acceptance:
  - Both places `run.go` sets `entry.Services` from the policy set `entry.Egress` too.
  - Every launch carries `FUGARO_EGRESS=<list, space separated>`, the empty value included (F7).
  - `internal/backend/batch/env.go`'s comment names it beside `FUGARO_SERVICES`.
- Files: `internal/cli/run.go`, `internal/cli/run_egress_test.go` (new, labelled), `internal/backend/batch/env.go`.
- Interfaces: consumes E1's `backend.EgressEnv` and E2's `EgressFor`.
- Tests: `TestEgressStampedOnEveryLaunch`, `TestEgressStampFromThePolicy`.
- Command: `go test ./internal/cli/ -run 'TestEgressStamp' -count=1`
- Red step: `TestEgressStampedOnEveryLaunch` finds no stamp.
- Depends on: E2 (interface: `EgressFor`; no gain from a contract, E5 holds the path).
- Commit: `run: stamp the entry's egress on every launch`
- Reviewer tier: standard.

### E4: the runner's egress listener

- Acceptance, as R2:
  - `startEgress(ctx, socket, allow)` listens on the socket; each connection's first line is `host:port`.
  - Not on the list exactly: refused. Any resolved address loopback, link-local (v4 or v6), unspecified or multicast: refused. Otherwise the checked address is dialled (10-second connect timeout) and bytes are copied both ways.
  - Each refusal logs one line with the host and the reason, and closes the connection.
- Files: `internal/runner/egress.go` (new), `internal/runner/egress_test.go` (new).
- Interfaces: produces `startEgress` and the socket's line format (E5 writes it, E6 starts it). The resolver and dialer are seams for the test.
- Tests: `TestEgressRefusesUnlisted`, `TestEgressRefusesLinkLocal`, `TestEgressRefusesLoopback`, `TestEgressDialsCheckedAddress`, `TestEgressRelaysBytes`.
- Command: `go test ./internal/runner/ -run TestEgress -count=1`
- Red step: `TestEgressRefusesUnlisted` fails to compile until `startEgress` exists, then fails while it relays everything.
- Depends on: none.
- Commit: `runner: an egress listener that allows only the entry's hosts`
- Reviewer tier: opus (the boundary to the metadata server).

### E5: the fence's hosts file and relay

- Acceptance, as R3:
  - `fence.Options.Egress []string` and `Options.EgressSocket string`; `Argv` passes them to the entry, which refuses them with `KeepNetwork`.
  - With a non-empty list, the entry binds a copy of `/etc/hosts` with `127.1.0.N <host>` appended per distinct host, listens on `127.1.0.N:<port>` per declared port, and relays each connection to the socket after its `host:port` line.
- Files: `internal/fence/fence.go`, `internal/fence/egress.go` (new), `internal/fence/egress_linux.go` (new), `internal/fence/egress_other.go` (new), `internal/fence/egress_test.go` (new).
- Interfaces: writes E4's line format; produces `Options.Egress` and `Options.EgressSocket` (E6).
- Tests: `TestHostsFileMapsEachHost`, `TestArgvCarriesEgress`, `TestEntryRefusesEgressWithKeepNetwork`, `TestRelayWritesTargetLine`.
- Command: `go test ./internal/fence/ -run 'TestHostsFile|TestArgvCarriesEgress|TestEntryRefusesEgress|TestRelay' -count=1`
- Red step: `TestHostsFileMapsEachHost` fails: no mapping.
- Depends on: P1 (one file: `fence.go`'s `Entry`).
- Commit: `fence: allowed hosts resolve to a relay on the fence's loopback`
- Reviewer tier: opus.

### E6: the runner wires it

- Acceptance:
  - The runner reads `FUGARO_EGRESS` (an alias of `backend.EgressEnv` beside `ServicesEnv`).
  - An isolated run with a non-empty list starts E4's listener on `egress.sock` under the state directory before the first `childFence` command, and stops it at the end.
  - `childFence` passes the list and the socket; `miseFence` passes neither; a local run starts nothing.
  - End to end (Linux, skips without `unshare`): a fenced command connects to an allowed name and reaches a test server; an unlisted name does not resolve.
- Files: `internal/runner/isolation.go`, `internal/runner/runner.go` (the start), `internal/runner/provision.go` (the alias), `internal/runner/egress_wiring_test.go` (new).
- Interfaces: consumes E1's `EgressEnv`, E4's `startEgress`, E5's options.
- Tests: `TestChildFenceCarriesEgress`, `TestMiseFenceCarriesNoEgress`, `TestEgressListenerOnlyWithAList`, `TestLocalRunIgnoresEgress`, `TestFencedCommandReachesAllowedHost`.
- Command: `go test ./internal/runner/ -run 'TestChildFenceCarriesEgress|TestMiseFenceCarriesNoEgress|TestEgressListener|TestLocalRunIgnoresEgress|TestFencedCommandReachesAllowedHost' -count=1`
- Red step: `TestChildFenceCarriesEgress` finds no egress in the argv.
- Depends on: E4 and E5 (behaviour: the end-to-end test runs both); E1 (interface: `EgressEnv`, already merged by then).
- Commit: `runner: fenced commands reach the entry's egress hosts`
- Reviewer tier: opus.

### E7: docs

- Acceptance:
  - `docs/base-image.md`, beside "System packages and services": the `egress` key, R1's shape, that names resolve to a relay, and that a private registry's credentials stay in the image.
  - `SECURITY.md`: the `mise install` item says fenced commands now reach only the listed hosts through a runner that refuses link-local and loopback (F4), and that a listed host is reachable for writes with whatever credential the image carries (F11). `website/content/security.md` regenerated.
  - `docs/checkout.md`: the fence's passwd and hosts, in one line each.
- Files: `docs/base-image.md`, `SECURITY.md`, `website/content/security.md`, `docs/checkout.md`.
- Command: `go test ./internal/cli/ -run Docs -count=1`, then `npm run check` in `website/`.
- Red step: none (docs).
- Depends on: E3 and E6 (behaviour: it documents what ships).
- Commit: `docs: fence egress`
- Reviewer tier: opus (`SECURITY.md`).

### H1: the no-network hint

- Acceptance, as R6:
  - `LogTail.Hint`, rendered as one line before the tail's code block.
  - `logTail` sets it when the failed record's tail matches R6's list and the run is isolated; the runner logs the same line once.
  - No hint for an ordinary failure, or in a local run.
- Files: `internal/runner/report.go`, `internal/runner/runner.go` (`logTail`), `internal/runner/hint_test.go` (new).
- Tests: `TestNoNetworkHintOnResolveFailure`, `TestNoHintOnOrdinaryFailure`, `TestNoHintInALocalRun`, `TestHintRenderedBeforeTheTail`.
- Command: `go test ./internal/runner/ -run 'TestNoNetworkHint|TestNoHint|TestHintRendered' -count=1`
- Red step: `TestNoNetworkHintOnResolveFailure` finds no hint.
- Depends on: none (it names the key `egress`, a word, not code).
- Commit: `runner: a fenced failure with no network says so`
- Reviewer tier: standard.

### K1: Check 1160's script

- Acceptance:
  - `scripts/live-checks/check-1160-fence-passwd.sh` runs the owner's Check 1160 below, refuses `CLAUDECODE`, and prints one pass or fail line per step.
  - Its `_test.sh` drives it hermetically, as its neighbours' tests do; `docs/gcp-live-checklist.md` lists the check.
- Files: `scripts/live-checks/check-1160-fence-passwd.sh` (new), `scripts/live-checks/check-1160-fence-passwd_test.sh` (new), `docs/gcp-live-checklist.md`.
- Command: `bash scripts/live-checks/check-1160-fence-passwd_test.sh`
- Red step: the test fails while the script does not exist.
- Depends on: P1 (behaviour: the script asserts what P1 ships).
- Commit: `scripts: Check 1160, the fence's passwd`
- Reviewer tier: standard.
- Owner-run: the check itself, below.

### K2: Check 1162's script

- Acceptance: as K1, for Check 1162, in `scripts/live-checks/check-1162-fence-egress.sh` and its `_test.sh`.
- Files: `scripts/live-checks/check-1162-fence-egress.sh` (new), `scripts/live-checks/check-1162-fence-egress_test.sh` (new), `docs/gcp-live-checklist.md`.
- Command: `bash scripts/live-checks/check-1162-fence-egress_test.sh`
- Red step: the test fails while the script does not exist.
- Depends on: E6 (behaviour: the script asserts its log lines); K1 (one file, `docs/gcp-live-checklist.md`).
- Commit: `scripts: Check 1162, fence egress`
- Reviewer tier: standard.
- Owner-run: the check itself, below.

## Parallel execution

| Level | Tasks |
| --- | --- |
| 0 | P1, E1, E4, H1 |
| 1 | E2, E5, K1 |
| 2 | E3, E6 |
| 3 | E7, K2 |

Critical path: four levels, E1 → E2 → E3 → E7 (and P1 → E5 → E6 → E7 beside it).

Edges kept, each with its reason:
- E2 → E1, E3 → E2: interface only, but a contract would be most of E1, and E3 is not on a shorter path once E6 holds E7 at level 3.
- E5 → P1: one file, `fence.go`'s `Entry`. P1 ships first anyway (0.39.1).
- E6 → E4, E6 → E5: behaviour; the end-to-end test runs both.
- E6 → E1: interface (`EgressEnv`); E1 is at level 0, so it costs nothing.
- E7 → E3, E7 → E6: behaviour; it documents what ships.
- K1 → P1, K2 → E6: behaviour; each script asserts what its task ships.
- K2 → K1: one file, `docs/gcp-live-checklist.md`.

Edges broken: none. The decoupling pass is on (`planning.decoupling` is `true`, rigor `startup`). The interface-only edges (E2 → E1, E3 → E2, E6 → E1) would each need a contract owning `catalog.go` or `policy.go`, which E1 and E2 must also write; and a break of E1 → E2 → E3 leaves the P1 → E5 → E6 → E7 path at four levels, so the read shows no gain.

### Shared files

| File | Writers | Levels |
| --- | --- | --- |
| `internal/fence/fence.go` | P1, E5 | 0, 1 |
| `internal/runner/runner.go` | H1, E6 | 0, 2 |
| `SECURITY.md`, `website/content/security.md` | E7; cache-fallback-warm T11 | across plans, whichever merges second rebases |
| `docs/checkout.md` | E7; cache-fallback-warm T6 | as above |
| `docs/gcp-live-checklist.md` | K1, K2; cache-fallback-warm T7, command-lists T9 | 1, 3; across plans, whichever merges second rebases |
| `internal/cli/run.go` | E3 | 2 |

No level holds two writers of one file.

## Estimate

The installed `fugaro plan graph` (0.39.0) printed no estimate line for this plan. It reported the levels (4), the critical path (E1 → E2 → E3 → E7), the bottleneck (E1) and no refusal. Any estimate is informational and reserves no budget.

## Checks

Owner-run, on the reporter's repository (a Maven repository on a shared profile job, whose dependencies come from a private Nexus).
- **Check 1160** (after 0.39.1 and `fugaro update`): with no `MAVEN_OPTS` override, the run's `fugaro verify build` gets past "Could not create local repository at /root/.m2/repository". Settles P1.
- **Check 1161** (after cache-fallback-warm ships, with `warm: mvn -q -B dependency:go-offline` on the `~/.m2/repository` entry): the first run logs `cache written after warm`, and its build and tests pass with no network. Settles U2. It is cache-fallback-warm's Check 1130 run on this repository; no script of its own.
- **Check 1162** (after E1–E6, with the Nexus host in the image's catalog `egress` and no `warm`): the run's build resolves from Nexus; a fenced `getent hosts metadata.google.internal` prints nothing; the runner's log shows no refusal for the Nexus host. Settles U3.

Checks 1163–1169 are reserved and unused.

## After-deploy steps

None for P1. The release that carries E1–E6 adds under `### For operators`: "Run `fugaro update`. To let fenced builds reach a registry, list its host under the image's catalog `egress`." E1's pull-request body names the line for the release cut.

## Considered and declined

- A contract for E1 → E2 → E3: no gain (above).
- `egress` for the review job's mutation check (F13): `go test` only.
- An HTTP proxy with `HTTPS_PROXY` (D4055), `commands.prefetch` (D4054), a `fugaro validate` note (D4053), `JAVA_TOOL_OPTIONS` and uid mapping (D4052).
