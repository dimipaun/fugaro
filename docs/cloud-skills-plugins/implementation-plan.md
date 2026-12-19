# Skills and plugins in cloud runs: implementation plan

Builds [spec.md](spec.md) as amended by [reconciliation.md](reconciliation.md). **Status: plan only; nothing is implemented; no task is approved.** Each task needs the owner's explicit go.

The answers that shape it: the five modules (D4520); no MCP in coding runs (D4521); one project skill set, published by an owner, in a store shared across runs (D4522, D4523); a follow-up takes the latest set (D4524); jobs get read access to the store (D4525), read-only (F4); hooks run on unfenced stages too (D4526); publish refuses secret-shaped files (D4527); an LFS cache at `cache2/<repo>/lfs/<oid>` (D4528); a `readonly_paths` key (D4529); a documented refresh launch (D4530); LFS uploads through the Bitbucket proxy when the run may push (D4531).

## Conventions

- `CLAUDE.md` and the path rules: `.claude/rules/terraform.md` (S3), `.claude/rules/credentials-service.md` (G3, S5, M1's `SECURITY.md` edit), `.claude/rules/website.md` (M1), `.claude/rules/tests.md` (every task: a new or changed test file in an opted-in package carries its `//fugaro:labels`).
- Targeted tests only (`go test ./internal/<pkg>/ -run 'TestX' -count=1`), plus `go build ./... && gofmt -l . && go vet ./...`. A doc change runs `go test ./internal/cli/ -run Docs`; a website change runs `npm run check` in `website/`.
- Hermetic tests: `internal/gcpfake`, `internal/testutil`, `t.TempDir()`. No secret-shaped literal, not even in K1's tests: build the fixture at run time from parts.
- **Always**: a new task field is `omitempty` and classified in `TestResidentTaskFieldsAreAllClassified` (F5). Errors and info lines stay under 140 characters. Comments say why.
- **Ask first**: a new dependency (none is planned), a schema version bump (none is planned), any change to `.github/workflows/`.
- **Never**: a confirmation prompt, an agent publishing skills (F17), a job grant that writes `fugaro/skills/` (F4), a live cloud action by an agent. Live checks are the owner's.

## Global constraints and review focus

| Constraint | Pinned by |
| --- | --- |
| A job can read `fugaro/skills/` and never write it | S3 (IAM condition test), S5 (token boundary test) |
| A pinned object whose bytes do not match its sha256 never reaches a plugin folder | S4 |
| A cached LFS object whose bytes do not match its oid is never restored or saved | LC1 |
| A task with no published skills and no read-only paths is byte-identical to today's | C1 |
| Review, triage, judge, diagnose and checkpoint stages get no `--plugin-dir` | S4 |
| No coding stage starts an MCP server, the repo's `.mcp.json` included | M1 |
| A publish naming `fugaro` as a plugin, or a secret-shaped file, publishes nothing | S1, K1 |
| An LFS upload batch passes the proxy only where a push to that branch would | G3 |

## Slices

1. **`mcp-off`** (M1): inert alone, ships first.
2. **`skill-slot`** (C1, S1–S5, I1): useful once I1 lands and `fugaro update` applies S3.
3. **`skill-scan`** (K1).
4. **`lfs-cache`** (LC1): useful alone.
5. **`graph-refresh`** (G1–G4): G3 is useful alone for any Bitbucket LFS push.

## Tasks

### C1: the skills and read-only contract
- Acceptance: `task.Spec` has `Skills *SkillsPin` (`json:"skills,omitempty"`: manifest sha256 plus `[]{plugin, path, sha256, size, mode}`) and `WriteReadonly bool` (`json:"write_readonly,omitempty"`), both validated (path is relative and clean, sha256 is 64 hex, size within the caps); `schemas/task.schema.json` admits both. The new package `internal/skillset` holds `Manifest` (version 1), `ParseManifest`, `ManifestKey = "fugaro/skills/manifest.json"`, `ObjectKey(sha)` (`fugaro/skills/objects/<sha>`), the caps (2,000 files, 64 MiB) and `PluginProject = "project"`. `contract.md` says what each side may rely on. A task without either field marshals byte-identical to today's.
- Files: `internal/task/task.go`, `schemas/task.schema.json`, `internal/skillset/skillset.go` (new), `internal/skillset/skillset_test.go` (new), `docs/cloud-skills-plugins/contract.md` (new), `internal/cli/orchestrator_launcher.go` (field classification only).
- Interfaces: produces the types and keys S1, S2, S4, G1 and G2 use. Every function is pure, so no stub is needed.
- Tests: `TestSkillsPinValidate`, `TestWriteReadonlyOmitted`, `TestParseManifest`, `TestResidentTaskFieldsAreAllClassified`, `TestTaskSchema`.
- Command: `go test ./internal/task/ ./internal/skillset/ ./schemas/ -run 'SkillsPin|WriteReadonly|ParseManifest|TaskSchema' -count=1 && go test ./internal/cli/ -run TestResidentTaskFieldsAreAllClassified -count=1`
- Red step: `TestWriteReadonlyOmitted` fails to compile before the field exists.
- Depends on: none.
- Commit: `feat(task): skills pin and write_readonly fields, skillset contract (cloud-skills-plugins C1)`
- Reviewer tier: opus, with an independent review (`fugaro review --pr N`) before S1, S2, S4 or G1 is written against it: a wire format read by a separately deployed runner.

### M1: no MCP server in coding runs
- Acceptance: implement, fix and in-run review requests set `StrictMCPConfig: true`. A repo `.mcp.json` in the checkout starts nothing. `SECURITY.md` and `website/content/security.md` no longer say a coding run loads `.mcp.json`. The release notes' `### For operators` entry says the repo's MCP servers no longer start.
- Files: `internal/runner/runner.go`, `internal/runner/mcp_off_test.go` (new), `SECURITY.md`, `website/content/security.md`.
- Interfaces: none.
- Tests: `TestCodingStagesStrictMCP`; the Docs tests that pin the `SECURITY.md` sentence.
- Command: `go test ./internal/runner/ -run TestCodingStagesStrictMCP -count=1 && go test ./internal/cli/ -run Docs -count=1`
- Red step: `TestCodingStagesStrictMCP` fails while the implement request carries no `--strict-mcp-config`.
- Depends on: none.
- Commit: `feat(runner): no MCP server in coding stages (cloud-skills-plugins M1, D4521)`
- Reviewer tier: opus (the agent's environment).

### S1: `fugaro skills publish` and `fugaro skills ls`
- Acceptance: `publish DIR` takes the layout of R2, refuses a plugin named `fugaro` (R3) and a set over the caps, uploads each file not already present to `ObjectKey(sha)`, then writes the manifest last. It is behind `settingsAccessGate`, says in one line that MCP declarations will not start, and asks nothing. Publishing an empty folder empties the set. `ls [--json]` prints the set. Nothing is written when any check fails.
- Files: `internal/cli/skills.go` (new), `internal/cli/skills_test.go` (new), `internal/cli/root.go`, `internal/skillset/publish.go` (new), `internal/skillset/publish_test.go` (new).
- Interfaces: consumes C1; produces the store S2 and S4 read.
- Tests: `TestSkillsPublishLayout`, `TestSkillsPublishRefusesFugaro`, `TestSkillsPublishCaps`, `TestSkillsPublishDedup`, `TestSkillsPublishGate`, `TestSkillsLs`.
- Command: `go test ./internal/skillset/ ./internal/cli/ -run 'SkillsPublish|SkillsLs' -count=1`
- Red step: `TestSkillsPublishLayout` fails: no `skills` command.
- Depends on: C1 (the manifest shape).
- Commit: `feat(cli): fugaro skills publish and ls (cloud-skills-plugins S1, D4523)`
- Reviewer tier: standard.

### S2: the launch pins the published set
- Acceptance: a first run reads the manifest and writes `Spec.Skills` (R4). So does a follow-up, which takes the latest set (D4524). No manifest or an empty one writes no field. An unreadable manifest refuses the launch, naming the read's cause. `--retry` and `resume` keep the stored pin.
- Files: `internal/cli/run_skills.go` (new), `internal/cli/run_skills_test.go` (new), `internal/cli/run.go`, `internal/cli/followup.go`.
- Interfaces: consumes C1 (`ParseManifest`, `ManifestKey`); produces `Spec.Skills`.
- Tests: `TestLaunchPinsSkills`, `TestLaunchNoManifestNoField`, `TestLaunchManifestUnreadableRefuses`, `TestFollowUpTakesLatestSkills`, `TestRetryKeepsSkillsPin`.
- Command: `go test ./internal/cli/ -run 'LaunchPinsSkills|LaunchNoManifest|LaunchManifestUnreadable|FollowUpTakesLatestSkills|RetryKeepsSkillsPin' -count=1`
- Red step: `TestLaunchPinsSkills` fails: the stored task has no `skills`.
- Depends on: C1 (the pin and manifest shape).
- Commit: `feat(cli): pin the project's skills in the task (cloud-skills-plugins S2)`
- Reviewer tier: standard.

### S3: job accounts read `fugaro/skills/`, read-only
- Acceptance: every job account (per repository and project) holds an objectViewer grant on the runs bucket conditioned to `fugaro/skills/` and nothing else, modelled on `CatalogReadCondition`. `JobBucketPrefixes` is unchanged. `internal/infra/hardening.go` recognises the new binding. `fugaro update` applies it with no other step, and an installation at the previous version converges.
- Files: `internal/backend/gcp/names.go`, `internal/infra/hardening.go`, the Terraform file that binds job grants (U2; under `deploy/terraform/gcp`), its `.tftest.hcl`, `internal/backend/gcp/names_test.go`.
- Interfaces: produces the read the runner's job identity uses.
- Tests: `TestSkillsReadCondition`, the root's tftest asserting role `roles/storage.objectViewer` and the prefix, `TestHardeningKnowsSkillsRead`.
- Command: `go test ./internal/backend/gcp/ ./internal/infra/ -run 'SkillsRead' -count=1 && go test -tags terraform ./internal/infra/... -run SkillsRead -count=1`
- Red step: `TestSkillsReadCondition` fails: no such condition.
- Depends on: none (the prefix is fixed in R1).
- Commit: `feat(infra): read-only job grant on fugaro/skills/ (cloud-skills-plugins S3, D4525)`
- Reviewer tier: opus, independent review (IAM).

### S5: the run-scope token reads `fugaro/skills/`, read-only
- Acceptance: the storage token's Credential Access Boundary gains a second rule, `inRole:roles/storage.objectViewer` over `fugaro/skills/`. The objectAdmin rule still names only `identitywire.StoragePrefixes(repo)`. A write to `fugaro/skills/` with the token is outside the boundary.
- Files: `internal/credsvc/storagetoken.go`, `internal/credsvc/storagetoken_test.go`, `internal/identitywire/runscope.go`, `internal/identitywire/runscope_test.go`.
- Interfaces: produces the token S4's fetch uses on a run-scoped installation.
- Tests: `TestStorageTokenSkillsReadOnly`, `TestStoragePrefixesUnchanged`.
- Command: `go test ./internal/credsvc/ ./internal/identitywire/ -run 'StorageTokenSkills|StoragePrefixesUnchanged' -count=1`
- Red step: `TestStorageTokenSkillsReadOnly` fails: the boundary has one rule.
- Depends on: none.
- Commit: `feat(credsvc): read-only skills rule on the run's storage token (cloud-skills-plugins S5)`
- Reviewer tier: opus, independent review (credentials service).

### S4: the runner loads the pin with `--plugin-dir`
- Acceptance: `agent.Request.PluginDirs` adds one `--plugin-dir` per entry. With `Spec.Skills`, the runner downloads each object, checks sha256 and size, and lays plugins out under the runner's work area, outside the checkout and `~/.claude` (R5, F8). It passes them to implement, fix and in-run review only. A mismatch or a missing object fails the run naming the path. No `Skills` means no flag and no folder. Hooks load on every coding stage, fenced or not (D4526). The red step runs against the image's Claude Code (U1).
- Files: `internal/runner/skills.go` (new), `internal/runner/skills_test.go` (new), `internal/agent/agent.go`, `internal/agent/agent_test.go`, `internal/runner/runner.go`.
- Interfaces: consumes C1 (`Spec.Skills`, `ObjectKey`); its live read needs S3 and S5.
- Tests: `TestArgsPluginDirs`, `TestRunnerLaysOutPinnedSkills`, `TestRunnerRefusesMismatchedSkill`, `TestReviewStagesGetNoPluginDirs`, `TestNoSkillsNoFlag`; `images/smoke.sh` gains `claude --plugin-dir` on a one-skill plugin.
- Command: `go test ./internal/agent/ ./internal/runner/ -run 'PluginDirs|PinnedSkills|MismatchedSkill|NoPluginDirs|NoSkillsNoFlag' -count=1`
- Red step: `TestArgsPluginDirs` fails: no field.
- Depends on: C1 (the pin shape).
- Commit: `feat(runner): load the pinned skills with --plugin-dir (cloud-skills-plugins S4)`
- Reviewer tier: opus (the agent's arguments and hooks).

### K1: publish refuses secret-shaped files
- Acceptance: `redact.Detect(text) []Match` reports each pattern that matched (name and line), never the matched text. `publish` runs it on every file and refuses the whole publish, naming the file, line and pattern (D4527).
- Files: `internal/redact/detect.go` (new), `internal/redact/detect_test.go` (new), `internal/skillset/publish.go`, `internal/skillset/publish_test.go`.
- Interfaces: consumes S1's publish.
- Tests: `TestDetectNamesPatternNotText`, `TestSkillsPublishRefusesSecret`.
- Command: `go test ./internal/redact/ ./internal/skillset/ -run 'Detect|RefusesSecret' -count=1`
- Red step: `TestSkillsPublishRefusesSecret` fails: the file is published.
- Depends on: S1 (kept: the same `publish.go`).
- Commit: `feat(skillset): refuse a secret-shaped file on publish (cloud-skills-plugins K1)`
- Reviewer tier: standard.

### LC1: LFS objects cached at `cache2/<repo>/lfs/<oid>`
- Acceptance: on a checkout whose tree has LFS pointers, the runner fills `.git/lfs/objects` from `cache2/<repo>/lfs/<oid>` before checkout and, after checkout, saves each object it did not restore. Both directions check sha256 against the oid and skip a mismatch with one log line. A cache read failure carries on (the forge serves the object). Review-mode paths are untouched.
- Files: `internal/runner/lfscache.go` (new), `internal/runner/lfscache_test.go` (new), `internal/runner/runner.go`.
- Interfaces: none; uses the run-scope token's existing `cache2/<repo>/`.
- Tests: `TestLFSCacheRestoresVerified`, `TestLFSCacheSkipsPoisoned`, `TestLFSCacheSavesNew`, `TestLFSCacheReadFailureCarriesOn`.
- Command: `go test ./internal/runner/ -run LFSCache -count=1`
- Red step: `TestLFSCacheRestoresVerified` fails: no restore.
- Depends on: none.
- Commit: `feat(runner): cache LFS objects by oid (cloud-skills-plugins LC1, D4528)`
- Reviewer tier: standard.

### G1: the `readonly_paths` key and `--write-readonly`
- Acceptance: `fugaro.yaml` accepts `readonly_paths: [glob, ...]`, validated (relative, no `..`) and in `schemas/fugaro.schema.json`. `fugaro run --write-readonly` sets `Spec.WriteReadonly`. A follow-up does not inherit it.
- Files: `internal/config/config.go`, `internal/config/readonly_test.go` (new), `schemas/fugaro.schema.json`, `internal/cli/run.go`, `internal/cli/run_readonly_test.go` (new).
- Interfaces: consumes C1 (`WriteReadonly`); produces `config.ReadonlyPaths` for G2.
- Tests: `TestReadonlyPathsParse`, `TestReadonlyPathsRejectsDotDot`, `TestRunWriteReadonlyFlag`, `TestFollowUpDropsWriteReadonly`.
- Command: `go test ./internal/config/ ./internal/cli/ -run 'ReadonlyPaths|WriteReadonly' -count=1`
- Red step: `TestReadonlyPathsParse` fails: unknown key.
- Depends on: C1 (the task field).
- Commit: `feat(config): readonly_paths and --write-readonly (cloud-skills-plugins G1, D4529)`
- Reviewer tier: standard.

### G2: coding runs restore read-only paths before commit
- Acceptance: before each commit of a coding run without `WriteReadonly`, every changed path matching `readonly_paths` is restored to the base branch's content (deleted if new). The run logs one line naming them and the pull-request body lists them (R6). With `WriteReadonly`, nothing is restored.
- Files: `internal/runner/readonly.go` (new), `internal/runner/readonly_test.go` (new), `internal/runner/prflow.go`.
- Interfaces: consumes C1 and G1's `config.ReadonlyPaths`.
- Tests: `TestReadonlyRestoredBeforeCommit`, `TestReadonlyNewFileRemoved`, `TestWriteReadonlyKeepsChanges`, `TestReadonlyListedInPRBody`.
- Command: `go test ./internal/runner/ -run 'Readonly|WriteReadonly' -count=1`
- Red step: `TestReadonlyRestoredBeforeCommit` fails: the change is committed.
- Depends on: G1 (kept: it reads the config field G1 adds; a contract for one struct field would be most of G1).
- Commit: `feat(runner): keep coding runs off readonly_paths (cloud-skills-plugins G2)`
- Reviewer tier: standard.

### G3: LFS uploads through the Bitbucket proxy when push is allowed
- Acceptance: an LFS batch naming `upload`, and the object PUTs it leads to, pass exactly when a `git-receive-pack` to the run's branch would pass. Everything else still answers `ReasonCallNotAllowed`. `docs/gcp-live-checklist.md` gains Check 1401 (a refresh run on a proxied Bitbucket repo pushes an LFS object; owner-run).
- Files: `internal/gitproxy/rules.go`, `internal/gitproxy/rules_test.go`, `internal/credsvc/bitbucketproxy.go`, `internal/credsvc/bitbucketproxy_test.go`, `docs/gcp-live-checklist.md`.
- Interfaces: none.
- Tests: `TestLFSUploadFollowsPushRule`, `TestLFSUploadRefusedWithoutPush`, `TestLFSUploadOtherBranchRefused`.
- Command: `go test ./internal/gitproxy/ ./internal/credsvc/ -run LFSUpload -count=1 && go test ./internal/cli/ -run Docs -count=1`
- Red step: `TestLFSUploadFollowsPushRule` fails with `call_not_allowed`.
- Depends on: none.
- Commit: `feat(credsvc): LFS uploads where push is allowed (cloud-skills-plugins G3, D4531)`
- Reviewer tier: opus, independent review; lands only on the owner's word (security path).
- Owner-run: Check 1401, as written in the checklist.

### I1: skills end to end
- Acceptance: a hermetic test publishes a folder (S1), launches (S2), and runs the runner's skill fetch on `gcpfake` (S4), with the implement stage's arguments holding one `--plugin-dir` per plugin. `docs/how-to/project-skills.md` says how to publish, that baking into an image is the fallback (F10), and what never starts (MCP). `docs/gcp-live-checklist.md` gains Check 1400 (a run on a project with a published skill uses it; owner-run). The release notes carry `### For operators`: run `fugaro update`.
- Files: `internal/runner/skills_e2e_test.go` (new), `docs/how-to/project-skills.md` (new), `docs/gcp-live-checklist.md`.
- Interfaces: consumes C1, S1, S2, S4; the live check needs S3 and S5.
- Tests: `TestSkillsEndToEnd`; the Docs tests.
- Command: `go test ./internal/runner/ -run TestSkillsEndToEnd -count=1 && go test ./internal/cli/ -run Docs -count=1`
- Red step: `TestSkillsEndToEnd` fails before all sides are merged.
- Depends on: C1, S1, S2, S4 (the integration of the broken edges); S3, S5 (the live read).
- Commit: `test(skills): end to end, how-to and Check 1400 (cloud-skills-plugins I1)`
- Reviewer tier: standard.
- Owner-run: Check 1400.

### G4: the graph refresh how-to
- Acceptance: `docs/how-to/graph-refresh.md` gives the exact refresh line (R7), a sample brief, a cron example, the `readonly_paths` entry for the graph, and the Bitbucket note (G3).
- Files: `docs/how-to/graph-refresh.md` (new).
- Interfaces: names G1's flag and key.
- Tests: the Docs tests.
- Command: `go test ./internal/cli/ -run Docs -count=1`
- Red step: none (a document).
- Depends on: G2 (the documented behaviour), G3 (the Bitbucket note).
- Commit: `docs(how-to): graph refresh launch (cloud-skills-plugins G4, D4530)`
- Reviewer tier: standard.

## Parallel execution

| Level | Tasks |
| --- | --- |
| 1 | C1, M1, S3, S5, G3 |
| 2 | S1, S4, G1 |
| 3 | S2, K1, G2, LC1 |
| 4 | I1, G4 |

S2 waits for level 3 only because it shares `internal/cli/run.go` with G1. LC1 waits only because it shares `internal/runner/runner.go` with M1 and S4. The critical path by the table is four levels: C1, then S1, S4 or G1, then S2, then I1. C1, G1, G2, G4 runs beside it. By edges alone it is C1, S2, I1 (the graph read below).

### Shared files

| File | Writers (level) |
| --- | --- |
| `internal/runner/runner.go` | M1 (1), S4 (2), LC1 (3) |
| `internal/cli/run.go` | G1 (2), S2 (3) |
| `internal/skillset/publish.go` | S1 (2), K1 (3) |
| `docs/gcp-live-checklist.md` | G3 (1), I1 (4) |
| `internal/task/task.go`, `schemas/task.schema.json`, `internal/skillset/skillset.go` | C1 alone (contract) |

No level holds two writers of one file.

## Dependencies broken and kept

- **Broken** by C1, integrated by I1: S2 needed S1 (the manifest shape, not S1's code); S4 needed S2 (the pin's shape, not the launch).
- **Kept**: K1 after S1 (one file); G2 after G1 (the config field it reads); G4 after G2 and G3 (it documents their behaviour); I1 after S3 and S5 (its live check needs the grants).
- **Gain**: see the graph read below.
- **Contract changes anticipated**: R-pin-fields, if the pin needs another field (say a plugin version); it reaches S2, S4 and I1.

## The graph read

`fugaro plan graph --plan docs/cloud-skills-plugins/implementation-plan.md` (Fugaro 0.43.0) reads the graph with no refusal: 2 edges broken, 4 kept, 3 tasks added; the weighted critical path goes from 8 before the pass to 5.5 after (3 tasks each way); the graph's critical path is C1, S2, I1, with C1 the bottleneck. This read printed no estimate line, so the plan quotes none; an estimate would be informational and reserve no budget.

**Where the graph and the level table differ.** The graph format records a contract's consumers only (the precedent is `docs/workspace-service` O5). S1 and G1 build on C1's types but carry no edge to it, so the graph shows them ready at once. **They are not:** each starts after C1 has merged, as its Depends-on line and the level table say. The table also spreads S2 and LC1 one level later than the graph needs, to keep two writers off one file.

## Checks

Block Checks 1400–1409; 1400 and 1401 used, both owner-run in the sandbox project:

- **Check 1400** (I1): after `fugaro skills publish` and `fugaro update`, a run whose brief asks for the published skill shows it invoked in the run log.
- **Check 1401** (G3): a `--write-readonly` refresh run on a proxied Bitbucket repository pushes a changed LFS object, and the pull request shows the new graph.

## After-deploy steps

The pull requests of S3 and M1 each add a `### For operators` entry, following `docs/releases/README.md`: run `fugaro update` (it applies the read grant); coding runs no longer start the repo's MCP servers.
