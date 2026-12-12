# Implementation plan: fence egress and passwd

This plan builds `spec.md` as amended by `reconciliation.md`. Nothing is implemented, and **no task is approved**: each needs the owner's explicit go.

The answers it builds on (owner, 2026-12-11):
- `warm` runs with the job's network (D4054) and keeps the workflow's secrets (D4061). That is an amendment of cache-fallback-warm T5, T6 and T11, made in place in this pull request (D4057), not a task here.
- An owner-declared `egress` list on the catalog entry (D4051), which the runner reads from the published node itself (D4063), reached through a hosts file and a relay the runner checks (D4055).
- The fence's passwd agrees with `$HOME` (D4052), in 0.39.1 (D4059).
- A failure that looks like no network says so in the report and the log (D4053, D4058).
- `warm` and `mise install` keep the full network, and the cache-plant path is stated, not closed; moving them behind `egress` is a later spec (D4060, D4062).

## Conventions

- `CLAUDE.md` and `.claude/rules/tests.md` apply:
  - Hermetic tests: `t.TempDir()`, no network. A test that needs `unshare` skips where the kernel refuses it, as `internal/fence`'s do, so it is never a task's only red step.
  - No secret-shaped literal; no message over 140 characters.
  - A new or changed test file in `internal/cli`, which is opted in, carries its `//fugaro:labels` (E1, E2).
- Run only the named tests. Before each commit: `go build ./... && gofmt -l . && go vet ./...`.
- Always:
  - The runner enforces the list; the fence entry only relays (F9).
  - Only the published node sets the list (R7).
  - A run with no `egress` and no fence (local) behaves exactly as today.
- Ask first before:
  - wildcards, IP literals or a protocol beyond TCP in `egress` (R1);
  - `egress` reaching `mise install` or `warm` (D4060);
  - a change to the agent's prompt (D4058).
- Never:
  - an `egress` member inside the `image_catalog` node block (F6);
  - a policy version bump for `image_egress` (F6);
  - a launch stamp or environment variable that carries the list (D4063);
  - a dial to an address that was not checked (R2).

## Global constraints and review focus

- A name that resolves to a refused range is refused, whatever the list says (F10, R2). Pinned by E4's `TestEgressRefusedRanges`.
- A fenced process writing straight to the socket gets only the list (F9). Pinned by E4's `TestEgressRefusesUnlisted` and E6's `TestFencedUnlistedTargetRefused`.
- The address dialled is the address checked (R2). Pinned by E4's `TestEgressDialsCheckedAddress`.
- The socket cannot be held open or flooded (R2's limits). Pinned by E4's `TestEgressFirstLineBounded` and `TestEgressConnectionCap`.
- Only the published node sets the list, for the job's own entry: a profile job's entry comes from its identity, never from an image `ENV` `FUGARO_IMAGE_ENTRY`, and a launcher's local catalog plays no part (R7). Pinned by E6's `TestEgressEntryFromTheProfileJob` and `TestEgressEntryFromTheWorkflowStamp`.
- An older reader of the published node reads the rest of it (F6). Pinned by E2's `TestImageEgressIsAnUnknownKeyToAnOlderReader`.
- A passwd that cannot be bound never fails the fence (F17). Pinned by P1's `TestRewritePasswdLeavesItAlone`.
- A `KeepNetwork` fence gets no hosts file and no relay (R3). Pinned by E5's `TestEntryRefusesEgressWithKeepNetwork`.

## Slices

1. **passwd** (0.39.1): P1 and K1, then Check 1160.
2. **warm-network**: cache-fallback-warm T5, T6 and T11 as amended here. No task in this plan.
3. **egress**: E1, E2, E4–E7 and K2, then Check 1162. E3, the launch stamp, was dropped in round 1 (D4063), and E8, the settings row, folded into E1 in round 2; neither number is reused.
4. **hint**: H1.

## Tasks

### P1: the fence's passwd agrees with `$HOME`

- Acceptance:
  - In every fence the entry starts, `KeepNetwork` included, `getent passwd 0` gives `$HOME` as the home directory (R4).
  - With `$HOME` unset, relative, or holding `:` or a newline, no uid-0 line, or a bind that fails, the entry writes one line to stderr and runs the child with the passwd it has (F17).
  - `docs/checkout.md` says, in one line, that a fenced command's passwd home is `$HOME` (#5289 asks the docs to say it).
- Files: `internal/fence/fence.go` (the call in `Entry`), `internal/fence/passwd.go` (new: the pure rewrite), `internal/fence/passwd_linux.go` (new: the bind), `internal/fence/passwd_other.go` (new), `internal/fence/passwd_test.go` (new), `docs/checkout.md`.
- Interfaces: none consumed; produces nothing another task calls.
- Tests: `TestRewritePasswdHome`, `TestRewritePasswdLeavesItAlone` (the F17 cases), `TestPasswdBindInFence` (Linux, skips without `unshare`).
- Command: `go test ./internal/fence/ -run 'TestRewritePasswd|TestPasswdBind' -count=1 && go test ./internal/cli/ -run Docs -count=1`
- Red step: `TestRewritePasswdHome` fails to compile until the rewrite exists, then fails while it leaves `/root`.
- Depends on: none.
- Commit: `fence: passwd gives uid 0 the run's home (#5289)`
- Reviewer tier: opus (the fence is RS5's boundary).

### E1: the `egress` key

- Acceptance:
  - `config.Entry.Egress []string`, `yaml:"egress,omitempty" json:"-"` (F6).
  - Validation per R1: lower-case DNS names, optional `:port` 1–65535, no wildcard, no IP literal, at most 64; each refusal names the entry and the value.
  - In the same change, so `main` never goes red between them (F21): a registry row `image_catalog.entries.*.egress` beside `image_catalog.entries.*.services`, its `schemas/settings.schema.json` entry, and `cfmRegistryRows` with the figure in `docs/config-management/` moved by one together.
- Files: `internal/config/catalog.go`, `internal/config/catalog_egress_test.go` (new), `internal/settings/registry.go`, `schemas/settings.schema.json`, `internal/cli/docs_config_management_test.go`, `docs/config-management/README.md`, `docs/config-management/reconciliation.md`, `docs/config-ownership/audit.md` (a row beside `image_catalog.entries.*.services`, D4066). Eight, past the five-file guide: the last six are one row and one figure, and splitting them leaves `main` red.
- Interfaces: produces `config.Entry.Egress` (E2).
- Tests: `TestCatalogEgressValid`, `TestCatalogEgressRefused` (table: wildcard, IP, port 0, upper case, 65 entries), `TestRegistryCoversEveryConfigField`, the config-management Docs tests.
- Command: `go test ./internal/config/ -run 'TestCatalogEgress|TestCatalog|TestSchemaMatchesDecoder' -count=1 && go test ./internal/settings/ -count=1 && go test ./internal/cli/ -run Docs -count=1 && go test ./schemas/ -count=1`
- Red step: `TestCatalogEgressValid` fails to decode the key.
- Depends on: none.
- Commit: `config: a catalog entry's egress list`
- Reviewer tier: standard.

### E2: `image_egress` in the published node

- Acceptance:
  - `projectpolicy.ImageEgress` (`map[string][]string`), the top-level `image_egress` key in the known-keys list, `ImageEgressFromCatalog` and `Policy.EgressFor`, mirroring `image_services`.
  - `config publish` (`init_policy_publish.go`), `project_cmd.go` and `image_allow.go` carry it exactly where they carry `image_services`.
  - A reader that does not know the key lists it as unknown and reads the rest (F6).
  - An installation at the previous version converges: after `fugaro update`, the published node carries `image_egress` for an entry that declares it (F16).
- Files: `internal/projectpolicy/policy.go`, `internal/projectpolicy/egress_test.go` (new), `internal/cli/init_policy_publish.go`, `internal/cli/project_cmd.go`, `internal/cli/image_allow.go`, `internal/cli/publish_egress_test.go` (new, labelled).
- Interfaces: consumes E1's `config.Entry.Egress`; produces `Policy.EgressFor` (E6).
- Tests: `TestImageEgressRoundTrip`, `TestImageEgressIsAnUnknownKeyToAnOlderReader`, `TestPublishCarriesImageEgress`, `TestUpdateConvergesImageEgress`.
- Command: `go test ./internal/projectpolicy/ -run TestImageEgress -count=1 && go test ./internal/cli/ -run 'TestPublishCarriesImageEgress|TestUpdateConvergesImageEgress' -count=1`
- Red step: `TestImageEgressRoundTrip` fails: the key is dropped.
- Depends on: E1 (interface: the field; a contract would be most of E1).
- Commit: `projectpolicy: publish the catalog's egress lists`
- Reviewer tier: standard.

### E4: the runner's egress listener

- Acceptance, as R2:
  - `startEgress(ctx, socket, allow)` listens on the socket; each connection's first line is `host:port`, at most 300 bytes, read within 5 seconds; at most 64 connections at once.
  - Not on the list exactly: refused. Any resolved address in R2's refused ranges: refused. Otherwise the checked address is dialled (10-second connect timeout) and bytes are copied both ways.
  - Each refusal logs one line with the reason and the host through `safetext.OneLine`, clipped, and closes the connection; after 20 refusals only a count is logged, once, at the end.
- Files: `internal/runner/egress.go` (new), `internal/runner/egress_test.go` (new).
- Interfaces: produces `startEgress`, which also reports whether a listed host was refused by address (H1, D4065), and the socket's line format (E5 writes it, E6 starts it). The resolver and dialer are seams for the test.
- Tests: `TestEgressRefusesUnlisted`, `TestEgressRefusedRanges` (loopback, `169.254.169.254`, `::ffff:169.254.169.254`, `0.1.2.3`, `64:ff9b::a9fe:a9fe`, `fd20:ce::254`, `fe80::1`, multicast), `TestEgressAllowsPrivate`, `TestEgressDialsCheckedAddress`, `TestEgressFirstLineBounded`, `TestEgressConnectionCap`, `TestEgressLogsSafeHost`, `TestEgressRefusalLogBounded`, `TestEgressReportsAnAddressRefusal`, `TestEgressRelaysBytes`.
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
  - The runner takes the list from `EgressFor(<entry>)` on the published node it reads (`r.projectPolicy`), and from nowhere else (R7). The entry is the job triple's `Entry` whenever `r.projectJob()` reports true (empty, so no egress, on a per-account or implicit review job), and the deploy-written `FUGARO_IMAGE_ENTRY` only when it is false; no node means no egress.
  - An isolated run with a non-empty list starts E4's listener on `egress.sock` under the state directory before the first `childFence` command, and stops it at the end.
  - `childFence` passes the list and the socket; `miseFence` passes neither; a local run starts nothing.
  - End to end (Linux, skips without `unshare`): a fenced command connects to an allowed name and reaches a test server; a target written straight to the socket that is not on the list is refused, and the runner logs the refusal.
- Files: `internal/runner/isolation.go`, `internal/runner/runner.go` (the start), `internal/runner/egress_wiring_test.go` (new).
- Interfaces: consumes E2's `EgressFor`, E4's `startEgress`, E5's options.
- Tests: `TestEgressEntryFromTheProfileJob` (an image `ENV` `FUGARO_IMAGE_ENTRY` naming another entry changes nothing), `TestEgressEntryFromTheWorkflowStamp`, `TestEgressNoneOnAPerAccountJob` (an image `ENV` stamp with a profile and no entry gives no egress), `TestChildFenceCarriesEgress`, `TestMiseFenceCarriesNoEgress`, `TestEgressListenerOnlyWithAList`, `TestLocalRunIgnoresEgress`, `TestFencedCommandReachesAllowedHost`, `TestFencedUnlistedTargetRefused`.
- Command: `go test ./internal/runner/ -run 'TestEgressEntryFrom|TestEgressNoneOn|TestChildFenceCarriesEgress|TestMiseFenceCarriesNoEgress|TestEgressListener|TestLocalRunIgnoresEgress|TestFenced' -count=1`
- Red step: `TestChildFenceCarriesEgress` finds no egress in the argv.
- Depends on: E4 and E5 (behaviour: the end-to-end test runs both); E2 (interface: `EgressFor`).
- Commit: `runner: fenced commands reach the entry's egress hosts`
- Reviewer tier: opus.

### E7: docs

- Acceptance:
  - `docs/base-image.md`, beside "System packages and services": the `egress` key, R1's shape, that names resolve to a relay, that a private registry's credentials stay in the image, that a redirect to a host off the list fails, and that only a job on a catalog image has a list.
  - `SECURITY.md`: the `mise install` item says fenced commands now reach only the listed hosts through a runner that refuses link-local and loopback (F4); and, per F11, that a listed host that accepts writes from anyone is a way out for the workflow's secrets and the code, that a listed host behind a shared CDN admits its other tenants, and that private ranges are allowed; and R7's two residuals: a workflow job not applied since D1371 can still carry an image-set entry stamp, and on Batch a modified launcher could name another entry of the owner's catalog. `website/content/security.md` regenerated.
  - `docs/checkout.md`: the fence's hosts file, in one line.
- Files: `docs/base-image.md`, `SECURITY.md`, `website/content/security.md`, `docs/checkout.md`.
- Command: `go test ./internal/cli/ -run Docs -count=1`, then `npm run check` in `website/`.
- Red step: none (docs).
- Depends on: E2 and E6 (behaviour: it documents what ships).
- Commit: `docs: fence egress`
- Reviewer tier: opus (`SECURITY.md`).

### H1: the no-network hint

- Acceptance, as R6:
  - `LogTail.Hint`, rendered as one line before the tail's code block.
  - Before any change, the run checks that `main`'s warm path calls `provisionEnv(r.env, "")` (cache-fallback-warm T5); if not, it stops and says T5 must merge first (D4064).
  - `logTail` sets it when the failed record's tail matches R6's list and the run is isolated; the runner logs the same line once. Its text is R6's four, chosen by whether the job has an entry (R7), a list, and whether E4's listener refused a listed host by address (D4065).
  - No hint for an ordinary failure, or in a local run.
- Files: `internal/runner/report.go`, `internal/runner/runner.go` (`logTail`), `internal/runner/hint_test.go` (new).
- Tests: `TestNoNetworkHintOnResolveFailure`, `TestNoNetworkHintWithoutAnEntry`, `TestNoNetworkHintWithAList`, `TestNoNetworkHintOnAnAddressRefusal`, `TestNoHintOnARegistry401`, `TestNoHintOnOrdinaryFailure`, `TestNoHintInALocalRun`, `TestHintRenderedBeforeTheTail`.
- Command: `go test ./internal/runner/ -run 'TestNoNetworkHint|TestNoHint|TestHintRendered' -count=1`
- Red step: `TestNoNetworkHintOnResolveFailure` finds no hint.
- Depends on: E6 (order: the hint names `egress`, which must work first). It must also not merge before cache-fallback-warm T5, whose `warm` it names; that plan is outside the graph, so H1's first acceptance line checks it (D4064).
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

### N1: `FUGARO_IMAGE_ENTRY` becomes `FUGARO_IMAGE_NAME`

The variable names the job image's catalog entry, and it reads like Docker's `ENTRYPOINT` (D4067). The new name matches `fugaro.yaml`'s `image_name`, which already names a catalog entry.

- Acceptance:
  - `backend.ImageNameEnv = "FUGARO_IMAGE_NAME"` replaces `ImageEntryEnv`, with its aliases `runner.ImageNameEnv` and `infra.ImageNameEnv`. `backend.LegacyImageEntryEnv = "FUGARO_IMAGE_ENTRY"` stays for one release, and its comment says when it goes.
  - For one release the deploy writes both names with the same value (`infra/spec.go`). A job image the nightly rebuild has not reached yet still runs the old runner, which reads only the old name. Without it, `imageEnv` returns nothing and the image's environment is lost.
  - Every reader takes the new name and falls back to the old one: the runner's `imageEnv`, E6's entry read (R7) and `fugaro doctor`'s image-env check. A job deployed before this release carries only the old name, and runs on it keep working through `fugaro update`.
  - Both names stay reserved at launch (`gcp/run.go`, `batch/env.go`), stripped from the agent's environment (`imageenv_names.go`), and left out of `update`'s job comparison (`upgrade_cloud.go`). The fallback must never read a name a launcher could set.
  - The Terraform golden files and tfvars test data carry both names; `docs/base-image.md` and `docs/gcp-live-checklist.md` use the new name.
  - The release notes' `### For operators` stays "run `fugaro update`". Removing the old name is one line in the next release's notes and needs no step.
- Files: `internal/backend/launchenv.go`, `internal/backend/gcp/run.go`, `internal/backend/gcp/run_test.go`, `internal/backend/batch/env.go`, `internal/backend/batch/batch_test.go`, `internal/infra/spec.go`, `internal/infra/spec_test.go`, `internal/infra/testdata/repo-root-bitbucket-oauth.tfvars.json`, `internal/infra/testdata/repo-root-github-vertex.tfvars.json`, `internal/infra/tf/testdata/golden/repo-adopt.plan.json`, `internal/infra/tf/testdata/golden/repo-scope-move.plan.json`, `internal/infra/tf/testdata/golden/repo.plan.json`, `internal/runner/agentenv.go`, `internal/runner/agentenv_test.go`, `internal/runner/agentenv_internal_test.go`, `internal/runner/imageenv_names.go`, `internal/runner/imageenv_names_test.go`, `internal/runner/provision.go`, `internal/runner/workflowsecrets_test.go`, `internal/cli/doctor_imageenv.go`, `internal/cli/doctor_imageenv_test.go`, `internal/cli/doctor_job_mounts_test.go`, `internal/cli/services_test.go`, `internal/cli/upgrade_cloud.go`, `internal/cli/upgrade_cloud_step_test.go`, `internal/cli/docs_base_test.go`, `docs/base-image.md`, `docs/gcp-live-checklist.md`, plus any file E6 or H1 added that names the old constant. About thirty, far past the five-file guide: a rename split across tasks leaves `main` red between them.
- Tests: `TestImageNameEnvWrittenWithTheLegacyName` (infra), `TestImageEnvReadsTheLegacyName` (runner), `TestEgressEntryFromTheLegacyStamp` (runner, E6's read), `TestLaunchReservesBothImageNames` (gcp and Batch), `TestAgentNeverSeesEitherImageName`, `TestUpdateIgnoresBothImageNames`, the Docs tests, and the golden-file tests.
- Command: `go test ./internal/backend/... ./internal/infra/ -count=1 && go test -timeout 40m ./internal/runner/ -run 'TestImageEnv|TestEgressEntry|TestAgentNeverSees|TestImageName' -count=1 && go test ./internal/cli/ -run 'Docs|TestUpdateIgnoresBothImageNames|TestDoctorImageEnv|TestUpgradeCloud' -count=1 && go test -tags terraform ./internal/infra/... -count=1`
- Red step: `TestImageNameEnvWrittenWithTheLegacyName` finds no `FUGARO_IMAGE_NAME` on the job.
- Depends on: E6 and H1 (order: both add readers of the constant, and E6 also edits `runner.go`). A rename across the whole repository runs alone, after everything that names the variable has merged.
- Commit: `runner: FUGARO_IMAGE_ENTRY becomes FUGARO_IMAGE_NAME`
- Reviewer tier: opus (a launch-reserved name, and what the agent may see).

## Parallel execution

| Level | Tasks |
| --- | --- |
| 0 | P1, E1, E4 |
| 1 | E2, E5, K1 |
| 2 | E6 |
| 3 | E7, H1, K2 |
| 4 | N1 |

Critical path: five levels, E1 → E2 → E6 → H1 → N1, with P1 → E5 → E6 → H1 → N1 as long beside it.

Edges kept, each with its reason:
- E2 → E1: E2 needs only the field, but a contract would be most of E1.
- E5 → P1: one file, `fence.go`'s `Entry`. P1 ships first anyway (0.39.1).
- E6 → E4, E6 → E5: behaviour; the end-to-end test runs both.
- E6 → E2: interface (`EgressFor`), but E5 holds E6 at level 2 already, so a contract gains nothing.
- E7 → E2, E7 → E6: behaviour; it documents what ships.
- H1 → E6: order; the hint names a key that must work.
- K1 → P1, K2 → E6: behaviour; each script asserts what its task ships.
- K2 → K1: one file, `docs/gcp-live-checklist.md`.
- N1 → E6, N1 → H1: order; a rename runs after every task that names the variable.

Edges broken: none. The decoupling pass is on (`planning.decoupling` is `true`, rigor `startup`). The interface-only edges (E2 → E1, E6 → E2) sit beside behaviour edges that hold the same levels, so a contract would shorten nothing.

### Shared files

| File | Writers | Levels |
| --- | --- | --- |
| `internal/fence/fence.go` | P1, E5 | 0, 1 |
| `docs/checkout.md` | P1, E7; cache-fallback-warm T6 | 0, 3; across plans, whichever merges second rebases |
| `internal/runner/runner.go` | E6, H1; cache-fallback-warm T5 | 2, 3; across plans, as above |
| `internal/settings/registry.go`, `schemas/settings.schema.json`, `internal/cli/docs_config_management_test.go` | E1; cache-fallback-warm T1 | across plans; the registry figure moves by each plan's rows, whichever merges second rebases |
| `SECURITY.md`, `website/content/security.md` | E7; cache-fallback-warm T11 | across plans, as above |
| `docs/gcp-live-checklist.md` | K1, K2, N1; cache-fallback-warm T7, command-lists T9 | 1, 3, 4; across plans, as above |
| `internal/runner/agentenv.go`, `internal/infra/spec.go`, `internal/cli/upgrade_cloud.go` and the rest of N1's list | N1; whatever other plan names the variable | 4; across plans, whichever merges second rebases and renames what it added |

No level holds two writers of one file.

## Estimate

The installed `fugaro plan graph` (0.39.0) printed no estimate line for this plan. It reported the levels (5), the critical path (E1 → E2 → E6 → H1 → N1), the bottleneck (E1) and no refusal. Any estimate is informational and reserves no budget.

## Checks

Owner-run, on the reporter's repository (a Maven repository on a shared profile job, whose dependencies come from a private Nexus).
- **Check 1160** (after 0.39.1 and `fugaro update`): with no `MAVEN_OPTS` override, the run's `fugaro verify build` gets past "Could not create local repository at /root/.m2/repository". Settles P1.
- **Check 1161** (after cache-fallback-warm ships, with `warm: mvn -q -B dependency:go-offline` on the `~/.m2/repository` entry): the first run logs `cache written after warm`, and its build and tests pass with no network. Settles U2. It is cache-fallback-warm's Check 1130 run on this repository; no script of its own.
- **Check 1162** (after E1, E2 and E4–E7, with the Nexus host in the image's catalog `egress`, `fugaro update`, and no `warm`): the run's build resolves from Nexus; a fenced `getent hosts metadata.google.internal` prints nothing; a fenced write of `metadata.google.internal:80` straight to `egress.sock` is refused and the runner logs it; the runner's log shows no refusal for the Nexus host. Settles U3.

Checks 1163–1169 are reserved and unused.

## After-deploy steps

None for P1. The release that carries E1–E7 adds under `### For operators`: "Run `fugaro update`. To let fenced builds reach a registry, list its host under the image's catalog `egress`, then run `fugaro update` again." E2's pull-request body names the line for the release cut.

## Considered and declined

- A contract for E2 → E1 or E6 → E2: no gain (above).
- E3, a launch stamp `FUGARO_EGRESS`: dropped in round 1 (F7, D4063). E8, a separate settings-row task: folded into E1 in round 2 (F21).
- `egress` for the review job's mutation check (F13): `go test` only.
- An HTTP proxy with `HTTPS_PROXY` (D4055), `commands.prefetch` (D4054), a `fugaro validate` note (D4053), `JAVA_TOOL_OPTIONS` and uid mapping (D4052).
- Closing the cache-plant path now (D4062) and moving `warm` and `mise install` behind `egress` (D4060): a later spec.
