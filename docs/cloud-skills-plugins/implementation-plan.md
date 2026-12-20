# Skills and plugins in cloud runs: implementation plan

Builds [spec.md](spec.md) as amended by [reconciliation.md](reconciliation.md). **Status: plan only; nothing is implemented; no task is approved.** Each task needs the owner's explicit go.

The answers that shape it: the five modules (D4540); no MCP in coding runs (D4541); one project skill set, published by an owner, in a store shared across runs (D4542, D4543); a follow-up takes the latest set (D4544); runs get read access to the store (D4545, amended after review: through the credentials service's grant), read-only (F4); hooks run on unfenced stages too (D4546); publish refuses secret-shaped files (D4547); an LFS cache at `cache2/<repo>/_lfs/<oid>` (D4548, F23); a `readonly_paths` key (D4549); a documented refresh launch (D4550); LFS uploads through the Bitbucket proxy when the run may push (D4551).

## Conventions

- `CLAUDE.md` and the path rules: `.claude/rules/terraform.md` (S3), `.claude/rules/credentials-service.md` (G3, S5, M1's `SECURITY.md` edit), `.claude/rules/website.md` (M1, D1), `.claude/rules/tests.md` (every task: a new or changed test file in an opted-in package carries its `//fugaro:labels`).
- Targeted tests only (`go test ./internal/<pkg>/ -run 'TestX' -count=1`), plus `go build ./... && gofmt -l . && go vet ./...`. A doc change runs `go test ./internal/cli/ -run Docs`; a website change runs `npm run check` in `website/`.
- Hermetic tests: `internal/gcpfake`, `internal/testutil`, `t.TempDir()`. No secret-shaped literal, not even in K1's tests: build the fixture at run time from parts.
- **Always**: a new task field is `omitempty` and classified in `TestResidentTaskFieldsAreAllClassified` (F5). Errors and info lines stay under 140 characters. Comments say why.
- **Ask first**: a new dependency (none is planned), a schema version bump (none is planned), any change to `.github/workflows/`.
- **Never**: a confirmation prompt, an agent publishing skills (F17), a job grant that writes `fugaro/skills/` (F4), a live cloud action by an agent. Live checks are the owner's.

## Global constraints and review focus

| Constraint | Pinned by |
| --- | --- |
| A run can read `fugaro/skills/` objects by name and never write or list them | S3 (credentials service grant test), S5 (token boundary test) |
| A pinned object whose bytes do not match its sha256 never reaches a plugin folder | S4 |
| A cached LFS object whose bytes do not match its oid is never restored or saved | LC1 |
| A task with no published skills and no read-only paths is byte-identical to today's | C1 |
| Review, triage, judge, diagnose and checkpoint stages get no `--plugin-dir` | S4 |
| No coding stage starts an MCP server, the repo's `.mcp.json` included | M1 |
| A publish naming `fugaro` as a plugin, or a secret-shaped file, publishes nothing | S1, K1 |
| An LFS upload batch passes the proxy only where a push to that branch would; no ref, no upload | G3 |
| An agent session never publishes skills | S1 |
| A pushed LFS pointer always has its object on the remote | G5 |
| No push of a coding run without `write_readonly` carries a change under `readonly_paths`, the agent's own commits included | G2 |

## Slices

1. **`mcp-off`** (M1): inert alone, ships first.
2. **`skill-slot`** (C1, S1–S5, I1, D1): useful once I1 lands and `fugaro update` applies S3.
3. **`skill-scan`** (K1).
4. **`lfs-cache`** (LC1): useful alone.
5. **`graph-refresh`** (G1–G5): G5 is useful alone (any LFS push from a run), and G3 with it on Bitbucket.

## Tasks

### C1: the skills and read-only contract
- Acceptance: `task.Spec` has `Skills *SkillsPin` (`json:"skills,omitempty"`: manifest sha256 plus `[]{plugin, path, sha256, size, mode}`) and `WriteReadonly bool` (`json:"write_readonly,omitempty"`), both validated, failing closed in `SkillsPin.Validate` and `ParseManifest` alike (path is relative and clean, `plugin` is one safe segment with no `/` or `..`, mode is 0644 or 0755, sha256 is 64 hex, size within the caps); `schemas/task.schema.json` admits both. The new package `internal/skillset` holds `Manifest` (version 1), `ParseManifest`, `ManifestKey = "fugaro/skills/manifest.json"`, `ObjectKey(sha)` (`fugaro/skills/objects/<sha>`), the caps (2,000 files, 64 MiB) and `PluginProject = "project"`. `contract.md` says what each side may rely on. A task without either field marshals byte-identical to today's.
- Files: `internal/task/task.go`, `schemas/task.schema.json`, `internal/skillset/skillset.go` (new), `internal/skillset/skillset_test.go` (new), `docs/cloud-skills-plugins/contract.md` (new), `internal/cli/orchestrator_launcher.go` (field classification only).
- Interfaces: produces the types and keys S1, S2, S4, G1 and G2 use. Every function is pure, so no stub is needed.
- Tests: `TestSkillsPinValidate`, `TestSkillsPinRefusesUnsafePluginAndMode`, `TestWriteReadonlyOmitted`, `TestParseManifest`, `TestResidentTaskFieldsAreAllClassified`, `TestTaskSchema`.
- Command: `go test ./internal/task/ ./internal/skillset/ ./schemas/ -run 'SkillsPin|WriteReadonly|ParseManifest|TaskSchema' -count=1 && go test ./internal/cli/ -run TestResidentTaskFieldsAreAllClassified -count=1`
- Red step: `TestWriteReadonlyOmitted` fails to compile before the field exists.
- Depends on: none.
- Commit: `feat(task): skills pin and write_readonly fields, skillset contract (cloud-skills-plugins C1)`
- Reviewer tier: opus, with an independent review (`fugaro review --pr N`) before S1, S2, S4 or G1 is written against it: a wire format read by a separately deployed runner.

### M1: no MCP server in coding runs
- Acceptance: every agent request the runner builds carries `StrictMCPConfig: true`, set in the one place every request passes (F21), so `rebaseResolve` and the artifact plan stage are covered. A repo `.mcp.json` in the checkout starts nothing. `SECURITY.md` and `website/content/security.md` no longer say a coding run loads `.mcp.json`. The pull request carries the release notes' `### For operators` line (`docs/releases/README.md`): coding runs no longer start the repo's MCP servers.
- Files: `internal/agent/agent.go`, `internal/agent/agent_test.go`, `internal/runner/mcp_off_test.go` (new), `SECURITY.md`, `website/content/security.md`.
- Interfaces: none.
- Tests: `TestArgsAlwaysStrictMCP`, `TestEveryRunnerRequestStrictMCP` (walks every `agent.Request` the runner builds: implement, a follow-up's implement, fix, in-run review, rebase and artifact plan); the Docs tests that pin the `SECURITY.md` and website sentences.
- Command: `go test ./internal/agent/ -run StrictMCP -count=1 && go test ./internal/runner/ -run TestEveryRunnerRequestStrictMCP -count=1 && go test ./internal/cli/ -run Docs -count=1`
- Red step: `TestArgsAlwaysStrictMCP` fails on an implement request with no `--strict-mcp-config`.
- Depends on: none.
- Commit: `feat(agent): no MCP server in any runner stage (cloud-skills-plugins M1, D4541)`
- Reviewer tier: opus (the agent's environment).

### S1: `fugaro skills publish` and `fugaro skills ls`
- Acceptance: `publish DIR` takes the layout of R2, refuses a plugin named `fugaro` (R3) and a set over the caps, uploads each file not already present to `ObjectKey(sha)`, then writes the manifest last. It is behind `settingsAccessGate` **and refuses an agent session** with its own refusal built on `initflow.AgentRefusal` (`agentMarker`, F17); `publishAgentRefusal` is taken and speaks of the policy, says in one line that MCP declarations will not start, and asks nothing. Publishing an empty folder empties the set. `ls [--json]` prints the set. A symlink or any non-regular file refuses the publish, naming it (R2). Nothing is written when any check fails. The command has its entries in `managedFencedCommands` and `internal/cli/report_exempt.go`.
- Files: `internal/cli/skills.go` (new), `internal/cli/skills_test.go` (new), `internal/cli/root.go`, `internal/cli/report_exempt.go`, `internal/cli/managed_require_test.go` (its table, beside `recipes publish`), `internal/skillset/publish.go` (new), `internal/skillset/publish_test.go` (new).
- Interfaces: consumes C1; produces the store S2 and S4 read.
- Tests: `TestSkillsPublishLayout`, `TestSkillsPublishRefusesFugaro`, `TestSkillsPublishCaps`, `TestSkillsPublishDedup`, `TestSkillsPublishGate`, `TestSkillsPublishRefusesAgentSession`, `TestSkillsPublishRefusesSymlink`, `TestSkillsLs`, `TestEveryWritingCommandIsClassified`.
- Command: `go test ./internal/skillset/ ./internal/cli/ -run 'SkillsPublish|SkillsLs|EveryWritingCommandIsClassified' -count=1`
- Red step: `TestSkillsPublishLayout` fails: no `skills` command.
- Depends on: C1 (it builds on C1's package; the producer side, see the graph note).
- Commit: `feat(cli): fugaro skills publish and ls (cloud-skills-plugins S1, D4543)`
- Reviewer tier: opus (a publish puts hooks in every repository's runs).

### S2: the launch pins the published set
- Acceptance: `embedProjectLayer` (F22) reads the manifest and writes `Spec.Skills` (R4) when it is nil, so the command line, a follow-up (latest set, D4544), the daemon, fan-out and troubleshoot launches all pin. `--retry` and `resume` never reach it and keep the stored pin (F22). No manifest or an empty one writes no field. An unreadable manifest refuses the launch, naming the read's cause.
- Files: `internal/cli/run_skills.go` (new), `internal/cli/run_skills_test.go` (new), `internal/cli/run_layer.go`.
- Interfaces: consumes C1 (`ParseManifest`, `ManifestKey`); produces `Spec.Skills`.
- Tests: `TestLaunchPinsSkills`, `TestLaunchNoManifestNoField`, `TestLaunchManifestUnreadableRefuses`, `TestFollowUpTakesLatestSkills`, `TestRetryKeepsSkillsPin` (through `retrySpec`), `TestResumeKeepsSkillsPin`, `TestDaemonLaunchPinsSkills`.
- Command: `go test ./internal/cli/ -run 'LaunchPinsSkills|LaunchNoManifest|LaunchManifestUnreadable|FollowUpTakesLatestSkills|RetryKeepsSkillsPin|ResumeKeepsSkillsPin|DaemonLaunchPinsSkills' -count=1`
- Red step: `TestLaunchPinsSkills` fails: the stored task has no `skills`.
- Depends on: C1 (the pin and manifest shape).
- Commit: `feat(cli): pin the project's skills in the task (cloud-skills-plugins S2)`
- Reviewer tier: standard.

### S3: the credentials service reads `fugaro/skills/`, read-only
- Acceptance: the credentials service account gains one objectViewer binding on the runs bucket for objects under `fugaro/skills/` (the object-name half only; nothing lists), and nothing else changes on that account. `tf.CredentialsSkillsCondition` sits beside `CredentialsConfigCondition` in `internal/infra/tf/cover.go`, and the cover judge picks the expected condition per resource, not per role, so neither objectViewer condition passes on the other's binding. The pull request carries the `### For operators` line: run `fugaro update`. The conditioned-binding allow-list in `deploy/terraform/terraform_test.go` goes from three to four on purpose, naming the new binding. `fugaro update` applies it with no other step, and an installation at the previous version converges. Lands on the owner's word, given 2026-12-19 (O1).
- Files: `deploy/terraform/gcp/modules/installation/credentials.tf`, `deploy/terraform/gcp/roots/installation/tests/installation.tftest.hcl`, `deploy/terraform/terraform_test.go`, `internal/infra/tf/cover.go`, `internal/infra/tf/cover_grants_test.go`.
- Interfaces: produces the grant S5's token rule narrows.
- Tests: `TestCredentialsServiceSkillsReadIsReadOnly` (beside `TestCredentialsServiceConfigReadIsTwoObjectsReadOnly`), the allow-list test, the tftest asserting role `roles/storage.objectViewer` and the prefix, `TestCredentialsSkillsCondition`, `TestCoverJudgeTellsConfigFromSkills`.
- Command: `go test -tags terraform ./deploy/terraform/ -run CredentialsService -count=1 && go test ./internal/infra/tf/ -run 'CredentialsSkills|CoverJudgeTellsConfigFromSkills' -count=1 && terraform fmt -check -recursive deploy/terraform`
- Red step: `TestCredentialsServiceSkillsReadIsReadOnly` fails: no such binding.
- Depends on: none (the prefix is fixed in R1).
- Commit: `feat(infra): read-only skills grant for the credentials service (cloud-skills-plugins S3, D4545)`
- Reviewer tier: opus, independent review (IAM, credentials service).

### S5: the run-scope token reads `fugaro/skills/`, read-only
- Acceptance: the storage token's Credential Access Boundary gains a second rule, `inRole:roles/storage.objectViewer` over `fugaro/skills/`. The objectAdmin rule still names only `identitywire.StoragePrefixes(repo)`. A write to `fugaro/skills/` with the token is outside the boundary. The new rule is the object-name half only, with no `objectListPrefix` half (the runner fetches by key).
- Files: `internal/credsvc/storagetoken.go`, `internal/credsvc/storagetoken_test.go`, `internal/identitywire/runscope.go`, `internal/identitywire/runscope_test.go`.
- Interfaces: produces the token S4's fetch uses on a run-scoped installation.
- Tests: `TestStorageTokenSkillsReadOnly`, `TestStoragePrefixesUnchanged`.
- Command: `go test ./internal/credsvc/ ./internal/identitywire/ -run 'StorageTokenSkills|StoragePrefixesUnchanged' -count=1`
- Red step: `TestStorageTokenSkillsReadOnly` fails: the boundary has one rule.
- Depends on: none.
- Owner-run: Check 1432 (U6).
- Commit: `feat(credsvc): read-only skills rule on the run's storage token (cloud-skills-plugins S5)`
- Reviewer tier: opus, independent review (credentials service).

### S4: the runner loads the pin with `--plugin-dir`
- Acceptance: `agent.Request.PluginDirs` adds one `--plugin-dir` per entry. With `Spec.Skills`, the runner downloads each object, checks sha256 and size, and lays plugins out under the runner's work area, outside the checkout and `~/.claude` (R5, F8). It passes them to implement, fix, in-run review and the rebase resolve only (R5). A mismatch fails the run naming the path; a refused read fails it with that cause and names `fugaro update`. The layout drops `.mcp.json` and `mcpServers` from each plugin (R5). No `Skills` means no flag and no folder. Hooks load on every coding stage, fenced or not (D4546). The image check (U1) is the `docker`-tagged smoke test, not a hermetic test.
- Files: `internal/runner/skills.go` (new), `internal/runner/skills_test.go` (new), `internal/agent/agent.go`, `internal/agent/agent_test.go`, `internal/runner/runner.go`, `images/smoke.sh`.
- Interfaces: consumes C1 (`Spec.Skills`, `ObjectKey`); its live read needs S3 and S5.
- Tests: `TestArgsPluginDirs`, `TestRunnerLaysOutPinnedSkills`, `TestRunnerRefusesMismatchedSkill`, `TestReviewStagesGetNoPluginDirs` (review mode, triage, judge, diagnose, checkpoint, artifact plan), `TestNoSkillsNoFlag`, `TestRefusedReadNamesUpdate`, `TestPluginMCPDropped`; `images/smoke.sh` gains `claude --plugin-dir` on a one-skill plugin.
- Command: `go test ./internal/agent/ ./internal/runner/ -run 'PluginDirs|PinnedSkills|MismatchedSkill|NoPluginDirs|NoSkillsNoFlag|RefusedReadNamesUpdate|PluginMCPDropped' -count=1 && go test -tags docker ./images/ -run Smoke -count=1`
- Red step: `TestArgsPluginDirs` fails: no field.
- Depends on: C1 (the pin shape).
- Commit: `feat(runner): load the pinned skills with --plugin-dir (cloud-skills-plugins S4)`
- Reviewer tier: opus (the agent's arguments and hooks).

### K1: publish refuses secret-shaped files
- Acceptance: `redact.Detect(text) []Match` reports each pattern that matched (name and line), never the matched text. `publish` runs it on every file and refuses the whole publish, naming the file, line and pattern (D4547).
- Files: `internal/redact/detect.go` (new), `internal/redact/detect_test.go` (new), `internal/skillset/publish.go`, `internal/skillset/publish_test.go`.
- Interfaces: consumes S1's publish.
- Tests: `TestDetectNamesPatternNotText`, `TestSkillsPublishRefusesSecret`.
- Command: `go test ./internal/redact/ ./internal/skillset/ -run 'Detect|RefusesSecret' -count=1`
- Red step: `TestSkillsPublishRefusesSecret` fails: the file is published.
- Depends on: S1 (kept: the same `publish.go`). Ships in the same release as S1, so no release has publish without the check.
- Commit: `feat(skillset): refuse a secret-shaped file on publish (cloud-skills-plugins K1)`
- Reviewer tier: standard.

### LC1: LFS objects cached at `cache2/<repo>/_lfs/<oid>`
- Acceptance: when the run has a cache root (an empty `CacheRoot` skips the cache with one log line) and the checkout's tree has LFS pointers (read from the tree before checkout, fetching the pointer blobs of the blobless clone), the runner fills `.git/lfs/objects` from `cache2/<repo>/_lfs/<oid>` (F23) before checkout and, after checkout, saves each object it did not restore. Both directions check sha256 against the oid and skip a mismatch with one log line. A cache read failure carries on (the forge serves the object). Review-mode paths are untouched.
- Files: `internal/runner/lfscache.go` (new), `internal/runner/lfscache_test.go` (new), `internal/runner/runner.go`.
- Interfaces: none; uses the run-scope token's existing `cache2/<repo>/`.
- Tests: `TestLFSCacheRestoresVerified`, `TestLFSCacheSkipsPoisoned`, `TestLFSCacheSavesNew`, `TestLFSCacheReadFailureCarriesOn`.
- Command: `go test ./internal/runner/ -run LFSCache -count=1`
- Red step: `TestLFSCacheRestoresVerified` fails: no restore.
- Depends on: none.
- Commit: `feat(runner): cache LFS objects by oid (cloud-skills-plugins LC1, D4548)`
- Reviewer tier: standard.

### G1: the `readonly_paths` key and `--write-readonly`
- Acceptance: `fugaro.yaml` accepts `readonly_paths: [glob, ...]`, validated (relative, no `..`) and in `schemas/fugaro.schema.json`. `fugaro run --write-readonly` sets `Spec.WriteReadonly`. A follow-up does not inherit it.
- Files: `internal/config/config.go`, `internal/config/readonly_test.go` (new), `schemas/fugaro.schema.json`, `internal/cli/run.go`, `internal/cli/run_readonly_test.go` (new).
- Interfaces: consumes C1 (`WriteReadonly`); produces `config.ReadonlyPaths` for G2.
- Tests: `TestReadonlyPathsParse`, `TestReadonlyPathsRejectsDotDot`, `TestRunWriteReadonlyFlag`, `TestFollowUpDropsWriteReadonly`.
- Command: `go test ./internal/config/ ./internal/cli/ -run 'ReadonlyPaths|WriteReadonly' -count=1`
- Red step: `TestReadonlyPathsParse` fails: unknown key.
- Depends on: C1 (the task field).
- Commit: `feat(config): readonly_paths and --write-readonly (cloud-skills-plugins G1, D4549)`
- Reviewer tier: standard.

### G2: coding runs restore read-only paths before every push
- Acceptance: in front of the finalize push (the follow-up push included) and `pushBranch` (early draft, verified tip) of a coding run without `WriteReadonly`, one helper reads the run's own commits from its start commit, restores every path matching the start commit's `readonly_paths` to its start-commit content (removes it if new) in one commit, logs one line naming them and lists them in the pull-request body (R6). The agent's own commits are covered. A follow-up on a refresh pull request keeps the refreshed graph. A base change the agent merged in is kept. A checkpoint carrying a read-only change is skipped, not restored; the rebase push is not guarded, because its range carries the base's changes (F20). With `WriteReadonly`, nothing is restored.
- Files: `internal/runner/readonly.go` (new), `internal/runner/readonly_test.go` (new), `internal/runner/runner.go`, `internal/runner/prflow.go`, `internal/runner/followup.go`, `internal/runner/rebase.go`, `internal/runner/checkpoint.go`.
- Interfaces: consumes C1 and G1's `config.ReadonlyPaths`.
- Tests: `TestReadonlyRestoredBeforePush`, `TestReadonlyAgentCommitRestored`, `TestReadonlyNewFileRemoved`, `TestReadonlyEveryPushPath` (names all five), `TestReadonlyFollowUpKeepsRefresh`, `TestReadonlyConfigFromStartCommit`, `TestWriteReadonlyKeepsChanges`, `TestReadonlyListedInPRBody`.
- Command: `go test ./internal/runner/ -run 'Readonly|WriteReadonly' -count=1`
- Red step: `TestReadonlyAgentCommitRestored` fails: the agent's change is pushed.
- Depends on: G1 (kept: it reads the config field G1 adds; a contract for one struct field would be most of G1).
- Commit: `feat(runner): keep coding runs off readonly_paths (cloud-skills-plugins G2)`
- Reviewer tier: standard.

### G3: LFS upload batches through the Bitbucket proxy when push is allowed
- Acceptance: an LFS batch naming `upload` passes exactly when a `git-receive-pack` to the batch's `ref` would pass. A batch with no `ref` is refused. Context-repository, review and person identities stay refused. Everything else still answers `ReasonCallNotAllowed`. Object PUTs and verify calls go to the hrefs as written and never pass the proxy (U4). `docs/gcp-live-checklist.md` gains Check 1431 (owner-run).
- Files: `internal/gitproxy/rules.go`, `internal/gitproxy/rules_test.go`, `internal/credsvc/bitbucketproxy.go`, `internal/credsvc/bitbucketproxy_test.go`, `docs/gcp-live-checklist.md`.
- Interfaces: none.
- Tests: `TestLFSUploadFollowsPushRule`, `TestLFSUploadRefusedWithoutPush`, `TestLFSUploadNoRefRefused`, `TestLFSUploadOtherBranchRefused`, `TestLFSUploadContextReviewPersonRefused`.
- Command: `go test ./internal/gitproxy/ ./internal/credsvc/ -run LFSUpload -count=1 && go test ./internal/cli/ -run Docs -count=1`
- Red step: `TestLFSUploadFollowsPushRule` fails with `call_not_allowed`.
- Depends on: none.
- Commit: `feat(credsvc): LFS upload batches where push is allowed (cloud-skills-plugins G3, D4551)`
- Reviewer tier: opus, independent review; lands only on the owner's word (security path).
- Owner-run: Check 1431, as written in the checklist.

### G5: the runner uploads LFS objects before it pushes
- Acceptance: `Repo.Push`, `Repo.PushExisting` and `Repo.PushFastForward` run `git lfs push` for the commits they send, with the same credential and `lfs.url` routing as the push, before the ref update (F19). A checkpoint push followed by the finalize push leaves every object on the remote. A tree with no LFS pointers runs nothing extra. A failed upload fails the push with git-lfs's cause in one line. Tests use a `file://` remote with git-lfs's standalone transfer agent and skip when `git-lfs` is missing.
- Files: `internal/gitops/gitops.go`, `internal/gitops/checkpoint.go`, `internal/gitops/lfs_push_test.go` (new).
- Interfaces: produces the batch G3 admits.
- Tests: `TestPushUploadsLFSObjects`, `TestPushNoLFSNoUpload`, `TestPushExistingUploadsLFS`, `TestCheckpointThenFinalizeUploadsAll`, `TestLFSPushFailureFailsPush`, `TestLFSPushSendsRemoteRef` (captures the batch body: `ref.name` is `refs/heads/<branch>`, U5).
- Command: `go test ./internal/gitops/ -run 'LFS|CheckpointThenFinalize' -count=1`
- Red step: `TestPushUploadsLFSObjects` fails: the remote holds a pointer and no object.
- Depends on: none.
- Commit: `feat(gitops): upload LFS objects before every push (cloud-skills-plugins G5)`
- Reviewer tier: standard.

### I1: skills end to end
- Acceptance: a hermetic test publishes a folder (S1), launches (S2), and runs the runner's skill fetch on `gcpfake` (S4), with the implement stage's arguments holding one `--plugin-dir` per plugin. `docs/how-to/project-skills.md` says how to publish, that baking into an image is the fallback (F10), and what never starts (MCP). `docs/gcp-live-checklist.md` gains Check 1430 (a run on a project with a published skill uses it; owner-run). The release notes carry `### For operators`: run `fugaro update`.
- Files: `internal/runner/skills_e2e_test.go` (new), `docs/how-to/project-skills.md` (new), `docs/gcp-live-checklist.md`.
- Interfaces: consumes C1, S1, S2, S4; the live check needs S3 and S5.
- Tests: `TestSkillsEndToEnd`; the Docs tests.
- Command: `go test ./internal/runner/ -run TestSkillsEndToEnd -count=1 && go test ./internal/cli/ -run Docs -count=1`
- Red step: `TestSkillsEndToEnd` fails before all sides are merged.
- Depends on: C1, S1, S2, S4 (the integration of the broken edges); S3, S5 (the live read).
- Commit: `test(skills): end to end, how-to and Check 1430 (cloud-skills-plugins I1)`
- Reviewer tier: standard.
- Owner-run: Check 1430.

### G4: the graph refresh how-to
- Acceptance: `docs/how-to/graph-refresh.md` gives the exact refresh line (R7), a sample brief, a cron example, the `readonly_paths` entry for the graph, and the Bitbucket note (G3).
- Files: `docs/how-to/graph-refresh.md` (new).
- Interfaces: names G1's flag and key.
- Tests: the Docs tests.
- Command: `go test ./internal/cli/ -run Docs -count=1`
- Red step: none (a document).
- Depends on: G2 (the documented behaviour), G3 (the Bitbucket note), G5 (the upload it documents).
- Commit: `docs(how-to): graph refresh launch (cloud-skills-plugins G4, D4550)`
- Reviewer tier: standard.

### D1: `SECURITY.md` for the new trust
- Acceptance: `SECURITY.md` and `website/content/security.md` say that whoever can publish skills runs hooks in every repository's runs; that published hooks have network on unfenced stages (Known limits, D4546); that runs read the whole published store; that the credentials service account gains one read-only sibling grant on `fugaro/skills/`; and that LFS uploads pass the Bitbucket proxy where a push would (the ref bounds who uploads; LFS storage itself is repository-wide).
- Files: `SECURITY.md`, `website/content/security.md`.
- Interfaces: none.
- Tests: the Docs tests (`docs_website_security_test.go` and the `SECURITY.md` pins).
- Command: `go test ./internal/cli/ -run Docs -count=1 && (cd website && npm run check)`
- Red step: none (a document).
- Depends on: S3, S4, S5, G3 (it documents their behaviour); M1 (the same files).
- Commit: `docs(security): published skills, hooks and the skills read (cloud-skills-plugins D1)`
- Reviewer tier: opus (credentials-service rule area).

## Parallel execution

**The level table is what gets dispatched**, not the graph's ready column (see the graph note below).

| Level | Tasks |
| --- | --- |
| 1 | C1, M1, S3, S5, G3, G5 |
| 2 | S1, S2, S4, G1 |
| 3 | K1, G2, I1, D1 |
| 4 | G4, LC1 |

LC1 waits only because it shares `internal/runner/runner.go` with S4 and G2. By the table the critical path is four levels: C1, G1, G2, G4. The skills chain C1, then S1, S2 or S4, then I1 is three. By edges alone it is C1, S2, I1 (the graph read below).

### Shared files

| File | Writers (level) |
| --- | --- |
| `internal/agent/agent.go`, `internal/agent/agent_test.go` | M1 (1), S4 (2) |
| `internal/runner/runner.go` | S4 (2), G2 (3), LC1 (4) |
| `internal/skillset/publish.go` | S1 (2), K1 (3) |
| `docs/gcp-live-checklist.md` | G3 (1), I1 (3) |
| `SECURITY.md`, `website/content/security.md` | M1 (1), D1 (3) |
| `internal/task/task.go`, `schemas/task.schema.json`, `internal/skillset/skillset.go`, `internal/cli/orchestrator_launcher.go` | C1 alone (contract) |

No level holds two writers of one file.

## Dependencies broken and kept

- **Broken** by C1, integrated by I1: S2 needed S1 (the manifest shape, not S1's code); S4 needed S2 (the pin's shape, not the launch).
- **Kept**: K1 after S1 (one file); G2 after G1 (the config field it reads); G4 after G2, G3 and G5 (it documents their behaviour); I1 after S3 and S5 (its live check needs the grants); D1 after M1, S3, S4, S5 and G3 (it documents them, and shares M1's files).
- **Contract changes anticipated**: R-pin-fields, if the pin needs another field (say a plugin version); it reaches S2, S4 and I1.

## The graph read

`fugaro plan graph --plan docs/cloud-skills-plugins/implementation-plan.md` (Fugaro 0.43.0) reads the graph with no refusal: 2 edges broken, 10 kept, 3 tasks added; the critical path goes from 4 tasks (weight 9) before the pass to 3 tasks (weight 5.5) after; the graph's critical path is C1, S2, I1, with C1 the bottleneck. This read printed no estimate line, so the plan quotes none; an estimate would be informational and reserve no budget.

**Where the graph and the level table differ.** The graph format records a contract's consumers only (the precedent is `docs/workspace-service` O5). S1 and G1 build on C1's types but carry no edge to it, so the graph shows them ready at once. **They are not:** each starts after C1 has merged, as its Depends-on line and the level table say. The table also puts LC1 later than the graph needs, to keep two writers off `runner.go`.

## Checks

Block Checks 1430–1439; 1430–1432 used, all both owner-run in the sandbox project:

- **Check 1430** (I1): after `fugaro skills publish` and `fugaro update` (with S3 and S5 deployed), a run whose brief asks for the published skill shows it invoked in the run log.
- **Check 1432** (S5): the run token reads `fugaro/skills/objects/<sha>`, and is refused a write there and a read of any other `fugaro/` object (U6).
- **Check 1431** (G3, G5): a `--write-readonly` refresh run on a proxied Bitbucket repository pushes a changed LFS object, and the pull request shows the new graph.

## After-deploy steps

The pull requests of S3 and M1 each carry a `### For operators` entry, following `docs/releases/README.md`: run `fugaro update` (it applies the read grant); coding runs no longer start the repo's MCP servers.
