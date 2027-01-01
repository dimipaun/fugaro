# CI selects tests from what changed

**Status: implemented. CS1-CS8 are on `main` and `.github/workflows/ci.yml` carries the selector (CS6's copy-in, 2026-11-22); CS8 wrote this paragraph and CS9 (Check 800, owner-run) is the change that writes this measurement note and check-800.md.** *The status as first written, kept:* **Status: plan only; nothing is implemented; no task approved.** See [docs/status.md](../status.md) for the current table. Spec owner: Dimi Paun (the owner). Date: 2026-11-20. Checked against `origin/main` at `38ce5c0e2`. Three rounds of independent review amended the reconciliation and replaced the contract-first shape of the plan (the round-3 remainder is under Open items of the pull request).

CI runs the whole suite on every dispatch: 27 shards, about 175 runner-minutes, 16 minutes of wall time. This plan makes it run what a change can reach: a selector maps the changed files to the packages that import them and, through a recorded read-map, to the tests that read them by path; the full suite stays as the release gate's requirement and as a nightly run.

| File | What it is |
| --- | --- |
| [spec.md](spec.md) | The brief, as received. Written by the coordinator from the owner's direction of 2026-11-20; no typo was fixed |
| [reconciliation.md](reconciliation.md) | The amended spec: assumptions A1-A4, findings F1-F15, decisions D3040-D3043 with the owner's answers, resolutions R1-R12 |
| [implementation-plan.md](implementation-plan.md) | Tasks CS1-CS9 (CS2 in two parts, CS6 with a companion CS6b, CS7 with a companion CS7b): 12 tasks, no contract (the pass was weighed and declined, §6), one of them owner-run |
| [implementation-plan.graph.json](implementation-plan.graph.json) | The plan's graph as `fugaro plan graph` reads it |

**Numbers reserved:** decisions **D3040-D3059** (D3040-D3043 used), checks **800-809** (800 used). Read on 2026-11-20: the highest decision on `main` and in the open pull requests was D3019; checks 780-789 are reserved by #3299 (keys-through-service, merged), 790-799 by #3302 (always-a-budget, merged), and the highest on `main` is 772; decisions D3020-D3026 and D3039 are #3302's.

**Owner answers of 2026-11-20** (given in this session through the structured question at the owner's terminal): D3040-D3043 all as recommended: the release gate requires a full run on the tag's commit; one scheduled nightly full run (a narrow exception to the dispatch-only ruling of 2026-11-07); the selector is a Go program with tests under `scripts/`; a recorded read-map refreshed by the full run.

**The one exception to the 2026-11-07 ruling, and the read-map's refresh.** CI is dispatch-only by the owner's ruling of 2026-11-07 (no run per push, no run per pull request), and D3041's nightly full run is the one exception to it: a `schedule:` trigger is neither a push nor a pull request, so what the ruling protected — a run for every push — stays out, and the nightly is what a selected run measures itself against and weighs its shards with. `ci.yml`'s `run-name` and its selector branch on `github.event_name == 'schedule'`, so the nightly names itself `ci (full)` and takes no input (R11). The committed read-map, `read-map.json`, is refreshed from that run's artifacts by a **normal pull request and never by a push from CI** (R10): download the run's `reads-*` artifacts and merge them in with `go run ./scripts/ci-readmap --from-artifact <dir>`.

**What the map still marks `any`, and why.** The scan answers a helper's file, directory or import path from its call sites, so a package is `any` only where nothing finite can be named: 56 of the 169 packages. Every one of them is named here with the site that keeps it open.

| `any` package | why the scan can name no finite list |
| --- | --- |
| `./deploy/terraform` | Walks one repository directory per table entry (`filepath.WalkDir(filepath.Join(root, dir))`), so no single tree is named. |
| `./ee/clidoc` | Reads `"../../" + name`; the only knowable part is the repository root. |
| `./ee/coordinator/cli` | Walks a tree a helper it calls was handed (`fileHolding(root)`, `coordinatorTree(dir)`), and a call site's argument is one the scan cannot read. |
| `./ee/keyservice` | Reads `../portal/schemas/` + a name built at run time. |
| `./ee/keyservice/terraform` | Walks a tree a helper it calls was handed (`tfTerraformFiles(root)`). |
| `./ee/register` | Walks the repository root itself: `filepath.WalkDir("../..")` in `governance_test.go` and `coordinator_test.go`. |
| `./ee/report/cli` | Reads `filepath.Join("../../..", cite)`, a citation named at run time. |
| `./images` | Walks a tree through two helpers' parameters: `repoFiles("..")` calls `walkFiles(root)`, and the scan answers one level of that. |
| `./internal/agent` | Lists or walks a directory named at run time — a `t.TempDir()`, a tree a helper returned, an embedded `fs.FS`. |
| `./internal/backend/gcp` | Walks a tree a helper it calls was handed (`dirPaths(root)`). |
| `./internal/backlog` | Lists or walks a directory named at run time. |
| `./internal/billing` | Walks the repository root itself: `filepath.WalkDir(root)` with `root := filepath.Join("..", "..")`. |
| `./internal/cli` | Writes the globs `*` and `**`, so it is selected for every change. |
| `./internal/clidoc` | Reads `"../../" + name`; the only knowable part is the repository root. |
| `./internal/cmdlog` | Lists or walks a directory named at run time. |
| `./internal/config` | Walks the repository root itself (`filepath.WalkDir(root)`). |
| `./internal/coordpath` | Walks the repository root itself: `filepath.WalkDir("../..")`. |
| `./internal/creds` | Walks the repository through a helper that returns the root: `eachGoFile(moduleRoot(t), …)`. |
| `./internal/credsvc` | Walks the repository root itself: `filepath.WalkDir(root)` with `root := filepath.Join("..", "..")`. |
| `./internal/diagnoseagent` | Walks a tree a helper it calls was handed (`evidenceRead(dir)`). |
| `./internal/digest` | Walks a tree a helper it calls was handed (`importsOf(dir)`). |
| `./internal/e2e` | Walks a tree a helper it calls was handed (`lgwBareRepos(dir)`). |
| `./internal/eeboundary` | Walks `filepath.Abs(root)` — a helper's parameter behind a call the scan does not read — so the tree stays unplaceable. |
| `./internal/gateway` | Walks the repository root itself: `filepath.WalkDir("../..")`. |
| `./internal/gitops` | Lists or walks a directory named at run time. |
| `./internal/gitprov` | Walks the repository through a helper handed `testutil.ModuleRoot()`. |
| `./internal/image` | Lists or walks a directory named at run time. |
| `./internal/imagecheck` | Walks a git tree under `<module root>/images/` built at run time. |
| `./internal/infra` | Reads a golden file under `internal/infra/testdata/` named at run time. |
| `./internal/infra/tf` | Reads files under `deploy/terraform/gcp/modules/` named at run time. |
| `./internal/issues` | Lists or walks a directory named at run time. |
| `./internal/localcfg` | Lists or walks a directory named at run time. |
| `./internal/mailbox` | Reads a file under `shared/` named at run time. |
| `./internal/orchestrator` | Runs `go list` with an argument list built by `append`, which the scan reads as naming no package. |
| `./internal/orchestrator/sensitivity` | Reads `filepath.Join("..", "..", "..", rel)`, a path a table names. |
| `./internal/personsession` | Lists a directory under a `t.TempDir()` (`os.ReadDir(cache + "/fugaro/sessions")`). |
| `./internal/plan` | Reads `filepath.Join("..", "..", ArtifactPath(plan))`, a plan the document names at run time. |
| `./internal/pluginwire` | Lists or walks a directory named at run time. |
| `./internal/policy` | Walks the repository through a helper handed `testutil.ModuleRoot()`. |
| `./internal/pricing/catalog/gencatalog` | Reads files under `internal/pricing/catalog/gencatalog/testdata/openrouter/` named at run time. |
| `./internal/report` | Walks a tree a helper it calls was handed (`logNames(dir)`). |
| `./internal/rigor` | Lists an embedded `fs.FS` (`fs.ReadDir(personaFS, "personas")`). |
| `./internal/runcache` | Walks a tree a helper it calls was handed (`entryFiles(dir)`). |
| `./internal/runner` | Walks a tree a helper it calls was handed (`secretRoots(dir)`). |
| `./internal/runstore` | Walks the repository root itself (`filepath.WalkDir(root)`). |
| `./internal/runview` | Walks the repository root itself (`filepath.WalkDir(root)`). |
| `./internal/selfupgrade` | Lists or walks a directory named at run time. |
| `./internal/srctree` | Walks a tree a helper it calls was handed (`treeNames(dir)`). |
| `./internal/testutil` | Lists a `t.TempDir()` its own helper returned: `os.ReadDir(filepath.Dir(calls))`. |
| `./internal/triage` | Lists an embedded `fs.FS` (`fs.ReadDir(personaFS, "personas")`). |
| `./internal/verify` | Lists or walks a directory named at run time. |
| `./internal/workspace` | Reads a file under `schemas/` named at run time. |
| `./plugin` | Walks the repository root itself: `os.ReadDir("..")` and `filepath.WalkDir("../..")`, with no stated skips. |
| `./schemas` | Reads `"../" + config.MigrationDoc`; the only knowable prefix is the repository root. |
| `./scripts` | Walks a tree a helper it calls was handed (`licenceFiles(dir)`), and reads paths under the module root built at run time. |
| `./scripts/runindexchecks` | Reads paths under `<module root>/scripts/` built at run time. |

A walker's own skips are the entry's `ignores` — `./ee/register` carries `.git`, `node_modules` and `testdata`, `./internal/creds` carries `_` and `testdata` — so a change inside one does not run that package, while a walker with no stated skips runs for any change.

**Already landed, and what it taught.** #3301 put the longest shards first and gated the live-script shards on what they read; the next run showed GitHub does not honour the matrix order and the slowest live shard (11m40) set the wall time. That gate is replaced by the selector (R9).

**The `strace -f` trace's cost, and the choice CS2b's flag follows.** The trace is CS2b's refinement of the read-map: `strace -f` records the files a test process and its children opened, and those paths are merged into the map as `reads`. It runs behind `ci.yml`'s `trace` output, which is the event name, so the trace is the nightly's alone — the safe default, every dispatch untraced. Check 800 measures whether it is worth its cost on `ubuntu-latest`: the newest successful nightly `ci (full)` (traced) against a full dispatch of the same workflow (untraced) are both full runs of the same legs, so the ratio of their wall times is the trace's cost, judged against 1.5. Under the bound, the trace is worth it; over it, the trace stays the nightly's, which is what the default already does.

Every task starts on the owner's word and not on a document: the owner says go by task name, and CS6 was copied into `.github/workflows/ci.yml` only by that word, given on 2026-11-22. CS9, the last task, is the owner-run Check 800.
