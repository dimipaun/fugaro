# Skills and plugins in cloud runs: reconciliation

Checked against `origin/main` at `6deda6ae99` on 2026-12-19. **Where this disagrees with [spec.md](spec.md), this wins.**

## Capability map (D4540)

| Module | Responsibility | Depends on |
| --- | --- | --- |
| `skill-slot` | An owner publishes the project's skill set; each launch pins it in the task; the runner loads it with `--plugin-dir` | none |
| `mcp-off` | No MCP server starts in a coding run | none |
| `skill-scan` | `fugaro skills publish` refuses a file with a secret-shaped literal | `skill-slot` |
| `lfs-cache` | LFS objects cached in the bucket by object id | none |
| `graph-refresh` | Coding runs leave read-only paths alone; a documented refresh launch rebuilds and pushes the graph, Bitbucket included | none (the cache helps but is not needed) |

Build order: `mcp-off` and the contract first, then `skill-slot`, then `skill-scan`; `lfs-cache` and `graph-refresh` run alongside.

## Assumptions

- A1. "User-level skills" means skills in the Claude Code format (`<name>/SKILL.md` and its files) and plugins in the Claude Code plugin format (a folder with `.claude-plugin/plugin.json`, `skills/`, `commands/`, `hooks/`). Superseded in scope by D4543: the set is the **project's**, not each user's.
- A2. "The Claude config location" means wherever Claude Code loads skills from at user level. The plan uses `--plugin-dir` (F6) rather than writing into `~/.claude`.
- A3. "Reruns" means `fugaro run --retry` and `fugaro resume`. No command re-runs a finished run (F9), and this spec does not add one.
- A4. "Coding run" means the stages that today pass no `--setting-sources`: implement, fix and the in-run review. Review mode, triage, the merge judge, diagnose and checkpoint keep their locked-down posture and get no published skills.
- A5. "The Graphify graph" is any LFS-tracked path a repository names; the engine stays generic (`fugaro.yaml` names the paths, D4549).

## Spec concept, what the repository already has

| Spec concept | Already there |
| --- | --- |
| Repo-level skills come with the clone | Yes. Coding stages load the repo's `.claude/` and `CLAUDE.md` (`internal/agent/agent.go` `Args`: no `--setting-sources` unless `Request.SettingSources` is set) |
| Mount a slot at run time | `claude --plugin-dir` exists (Claude Code 2.1.353 locally); `agent.Request` has no field for it |
| Content-addressed files in the bucket | `fugaro run --attach` stores files with their SHA-256 in `task.Spec.Inputs` (`internal/cli/run_attach.go`); no store keyed by hash across runs |
| A published project document read at launch | `fugaro recipes publish` writes `fugaro/recipes/NAME.yaml`; the launching CLI copies the resolved recipe into `task.Spec.Recipe` |
| A project-wide read-only job grant | `gcp.CatalogReadCondition` (`builds/catalog/`, objectViewer, "written by the operator alone") |
| LFS fetch in a clone | Yes: `git-lfs` in `images/base/Dockerfile`, `git lfs install --system` in `images/base/byproducts.sh`; checkout smudges real objects |
| LFS through the Bitbucket proxy | Yes, download only: `internal/gitproxy/rules.go` `LFSOperationDownload`; `routeLFSEndpoint` in `internal/runner/runner.go` |
| A cache keyed by hash | `internal/cache` (`cache/<slug>/<workflow>/<key>.tar.zst`, per-entry tarballs) and the run-scoped root `identitywire.StorageCacheRoot` (`cache2/`) |
| A path write guard | Only `workflowGuard` (GitHub `.github/workflows/`) in `internal/runner` |
| A scheduled generic run | None. Cloud Scheduler drives the catalog check, reports and history only |
| A secret detector | None. `internal/redact` rewrites text (`Text`), with no detect API |

## Findings

- **F1 (Wrong).** The spec says MCP is out, but coding runs load the repo's `.mcp.json` today. `StrictMCPConfig` is set only on review, triage, judge, diagnose and checkpoint requests, and `SECURITY.md` says so ("`.mcp.json` from the pull request's own branch"). Consequence: `mcp-off` must set `--strict-mcp-config` on coding stages, and that also stops a repo's own servers (D4541).
- **F2 (Exists).** Repo-level skills need nothing: the spec's "free" holds (`agent.Args`).
- **F3 (Gap).** The bucket has no per-user prefix. Launchers may write only `runs/`, `tokens/` and `issues/` (`gcp.LauncherBucketCondition`, the `runs_launcher` binding in `deploy/terraform/gcp/modules/installation/iam.tf`), and every project viewer can read the whole bucket (`runs_reader`). Per-user skills would be visible to the team. Settled by D4542/D4543: a project set published by an owner.
- **F4 (Gap; amended after review).** A run holds no bucket grant of its own: the profile job "holds nothing" (`deploy/terraform/gcp/modules/profilejob/job.tf`), and the per-repository job grants (`gcp.JobBucketPrefixes`) are read today only by `internal/infra/hardening.go`'s legacy check. A run opens the bucket on a storage token the credentials service mints, a Credential Access Boundary cut to `identitywire.StoragePrefixes` with one `inRole:roles/storage.objectAdmin` rule (`internal/credsvc/storagetoken.go`). Such a token is a subset of its subject's grants, and the credentials service account holds objectAdmin on `runs/`, `locks/`, `tokens/` and `cache2/` plus objectViewer on two config objects (`deploy/terraform/gcp/modules/installation/credentials.tf`). Reading `fugaro/skills/` therefore needs **two** changes (D4545): an objectViewer grant on `fugaro/skills/` for the credentials service account, the object-name half only (the runner fetches by key and never lists), and a second, objectViewer rule on the token. **Both must be read-only**: a run that could write the store could change the skills of every repository's runs. That is the property `CatalogReadCondition` holds for catalog definitions.
- **F5 (Rule).** `task.Parse` decodes with `DisallowUnknownFields`, so a runner older than the CLI refuses a task carrying a new field. Precedent: each new field is `omitempty` (a task without it is byte-identical), and `shard_env` (commit `2a3eef99a8`, D3975) accepted a loud failure at bootstrap. Every new task field must also be classified in `TestResidentTaskFieldsAreAllClassified` (`internal/cli/orchestrator_launcher.go` `residentRunIsTheItems`). Consequence: new fields stay absent when unused, so no launch changes until a project publishes skills or names read-only paths.
- **F6 (Exists, partly).** `claude --plugin-dir <path>` loads one plugin from a folder and can be repeated. Plugin skills, commands and hooks come with it, so a published plugin needs no merge into `~/.claude/settings.json` (which `checkSettingsRouting` scans) and `CLAUDE_CONFIG_DIR` stays reserved (`config/validate.go`). Loose skills are wrapped into one plugin folder by the runner. Whether the image's Claude Code 2.1.283 accepts the flag is U1.
- **F7 (Gap).** Plugin hooks run as children of `claude`. The fence (`internal/fence`, `agentFence`) cuts their network only on a fenced stage. An oauth stage with no gateway, or a stage account, runs unfenced (`warnAgentUnfenced`), and so does every local run. Settled by D4546: hooks run anyway. The spec's "no network" holds on fenced stages only.
- **F8 (Rule).** `docs/base-image.md` says each `graphify` call scans `$HOME` for skill folders and rewrites stale graphify skill copies. Keeping the plugin folders outside `~/.claude` (under the runner's work area) keeps graphify from rewriting published files.
- **F9 (Wrong).** "Reruns read the same lockfile": `--retry` (`retrySpec`, `internal/cli/run.go`) re-launches only a run whose task was stored but never started, and copies the task as it stands. `fugaro resume` derives from the stored task. A follow-up (`newFollowUpSpec`, `internal/cli/followup.go`) builds a new task. Consequence: a pin carried in the task is honoured by retry and resume for free. A follow-up takes the latest set (D4544). No rerun command is added.
- **F10 (Exists).** "Baking skills into an image still works": nothing refuses `~/.claude/skills` in a derived image (`internal/image/selftest.go` refuses only credential files and a non-empty `/etc/claude-code`). No work; the how-to says it is the fallback.
- **F11 (Exists).** "Clones must fetch LFS objects explicitly, including through the Bitbucket proxy" already holds for coding runs (see the table). Only review-mode paths turn the filters off (`lfsFiltersOff`). Object hrefs are not rewritten, so downloads go straight from the box, and egress is not restricted (`SECURITY.md`). No work.
- **F12 (Gap).** No LFS cache exists. `cache2/<repo>/` is already on the run-scope token, so a store at `cache2/<repo>/lfs/<oid>` needs no IAM change. The runner, not the agent, touches the bucket. **A cached object must be verified against its oid on restore and on save**, or one poisoned object reaches every later run of that repository.
- **F13 (Gap).** No per-path write guard exists. `workflowGuard` is GitHub-only and specific to workflow files. "Coding runs must not rebuild the graph" needs a generic guard (D4549).
- **F14 (Wrong).** The Bitbucket proxy refuses LFS upload batches (`ReasonCallNotAllowed` for anything but `LFSOperationDownload`), so a refresh run on a proxied Bitbucket repository cannot push a new graph. Settled by D4551.
- **F15 (Gap).** No scheduled generic run exists (D4550).
- **F16 (Gap).** No secret detector exists. `internal/redact`'s patterns (`patternPass`, `tokenShapes`, key blocks) can serve as one through a detect entry point that reports what matched without the matched text.
- **F17 (Rule; amended after review).** Publishing is a project-level surface. `fugaro recipes publish` takes `settingsAccessGate`, which checks only the role (`ActionManageProject`) and reads no agent marker; its `managedFencedCommands` entry fences only unmanaged projects. A published hook runs in every repository's runs, unfenced on some stages (D4546), so `fugaro skills publish` takes the gate **and** refuses an agent session (`agentMarker`, the posture of the owner's "no agent publish", D4090–D4105). It also needs entries in `managedFencedCommands` and `internal/cli/report_exempt.go`.
- **F19 (Wrong).** No runner push uploads LFS objects, on any forge: every runner git call carries `noHooks` (`-c core.hooksPath=/dev/null`, `internal/gitops/gitops.go`), so git-lfs's pre-push hook never runs in `Repo.Push`, `Repo.PushExisting` or `Repo.PushFastForward` (`internal/gitops/checkpoint.go`). git-lfs uploads only for commits the remote lacks, so a checkpoint that pushed pointer commits first would leave their objects behind for good unless every push uploads. A refresh run would push pointer commits with no objects. Consequence: `Push` and `PushExisting` run `git lfs push` for the commits they send (G5). D4551 alone fixes nothing.
- **F20 (Gap).** "Before each commit" misses the agent's own commits and the runner's other commits (gate, checkpoint, rebase). The runner pushes from five places: the finalize push in `internal/runner/runner.go`, `pushBranch` in `internal/runner/prflow.go`, the follow-up push in `internal/runner/followup.go`, the rebase push in `internal/runner/rebase.go`, and the checkpoint's `PushFastForward` in `internal/runner/checkpoint.go`. The read-only guard reads the run's own commits (the range `committedBinaries` reads) and restores in front of the finalize push (the follow-up push included) and `pushBranch`'s early draft and verified tip (R6). Two pushes deviate as built: a checkpoint carrying a read-only change is skipped, not restored, because it makes no commit while the agent may be mid-stage; and the rebase push is not guarded, because its range carries the base's own changes, which the guard must not revert.
- **F21 (Gap).** Two coding-stage requests are built outside the main stage path: `rebaseResolve` (`internal/runner/rebase.go`, stage `implement`) and the artifact plan stage (`internal/runner/artifact.go`). Both send no `StrictMCPConfig`. M1 sets it where every runner request passes, not stage by stage.
- **F22 (Gap).** The daemon (`orchestratorLauncher.prepare`), fan-out and troubleshoot launches build tasks outside `run.go`'s command path. All of them, and `run.go`, call `embedProjectLayer` (`internal/cli/run_layer.go`), so the pin goes there. `--retry` skips that call (`if o.retry == "" && !reused`) and `resume` calls `createTask` directly, so both keep a stored pin. `newFollowUpSpec` copies no `Skills`, so a follow-up takes the latest set (D4544). `residentRunIsTheItems` classifies `skills` as resolved and `write_readonly` as refused (the daemon never sets it).
- **F23 (Rule).** `cache2/<repo>/lfs/` would share a namespace with `internal/cache`'s `<root><slug>/<workflow>/`, and `WorkflowNameRE` admits a workflow named `lfs`. The LFS cache uses `cache2/<repo>/_lfs/<oid>`; no workflow name starts with `_`.
- **F18 (Rule).** "Concepts stay orthogonal": the skill set is independent of images, credentials and repositories. Nothing in Terraform scales with the number of skills; the one new grant is a fixed prefix.

## Decisions

| # | Question | Recommendation | Answer (2026-12-19) |
| --- | --- | --- | --- |
| D4540 | Split the spec into the five modules above? | Yes | Approved as recommended |
| D4541 | Which MCP servers does a coding run start? | None: `--strict-mcp-config` on every coding stage, the repo's `.mcp.json` included | As recommended. Why: no fence holes, reproducible runs |
| D4542 | Where do skill files live? | Per run under `runs/<repo>/<run>/skills/`, no IAM change | **Not the recommendation**: a project-wide store. Refined by D4543 |
| D4543 | Who sends the files, and when? | The project's set, published once by an owner (like `recipes publish`); launches upload nothing | As recommended. Why: answered while clarifying D4542; the per-user upload-set question falls away |
| D4544 | Does a follow-up take the latest set or the parent's pin? | Latest; retry and resume keep the pin because they reuse the task | As recommended |
| D4545 | How does a run read the pinned files? | The launch copies them into `runs/<repo>/<run>/skills/`, no IAM change | **Not the recommendation**: widen the job's read to `fugaro/skills/`. **Amended after review (2026-12-19), confirmed by the owner the same day (O1):** no job account holds a bucket grant; a run reads on the credentials service's token, which can only narrow that service's own grants (F4). So a read-only grant (the object-name half only: the runner fetches by key and never lists) goes to the credentials service account, plus a read-only rule on the run's token |
| D4546 | Published hooks on an unfenced stage? | Drop them, one info line | **Not the recommendation**: run them anyway. The spec's "no network" holds on fenced stages only |
| D4547 | A published file matches a secret pattern? | Refuse the publish, naming the file and the pattern | As recommended |
| D4548 | Cache LFS objects in the bucket? | Yes, at `cache2/<repo>/lfs/<oid>`, verified by hash | As recommended. The prefix becomes `cache2/<repo>/_lfs/<oid>` (F23) |
| D4549 | How is "coding runs must not rebuild the graph" enforced? | A generic `fugaro.yaml` read-only paths key the runner enforces; a refresh launch is exempt | As recommended |
| D4550 | How is the refresh job scheduled? | A documented `fugaro run` line the owner schedules as they like; no Fugaro scheduler | As recommended |
| D4551 | Allow LFS uploads through the Bitbucket proxy? | Yes, exactly when the run may push that branch (the `git-receive-pack` rule); security path, lands on the owner's word | As recommended. It also needs the runner to upload at all (F19, G5) |

## Resolutions (one defensible answer each)

- **R1. The store.** `fugaro/skills/objects/<sha256>` holds file bytes, written once and never deleted by a publish, so old pins stay readable. `fugaro/skills/manifest.json` (version 1) lists the set: each plugin by name, each file by path within its plugin, sha256, size and mode. Writers: operators (objectAdmin), behind `settingsAccessGate`, never an agent session (F17). Readers: launchers (`runs_reader`, already) and runs, through the credentials service's read-only grant and token rule (D4545, F4). `skillset.ParseManifest` skips a key it does not know, and a version it does not know is read for the fields it knows, with a warning (CLAUDE.md, "Independent components ignore what they do not know", "Unknown is not older"). Garbage collection of unreferenced objects is out of scope.
- **R2. The publish layout.** `fugaro skills publish DIR`: each immediate subfolder of `DIR` with `.claude-plugin/plugin.json` is a plugin; each with `SKILL.md` is a loose skill; a top-level `commands/` holds loose commands. Loose skills and commands form one plugin named `project`. Nothing else is published: a symlink or any other non-regular file refuses the publish, naming it, so a link to a credentials file is never followed. A plugin name is one safe path segment, and a file mode is 0644 or 0755. Publishing an empty folder empties the set. MCP declarations (`.mcp.json`, `mcpServers` in `plugin.json`) are published as files but never start (D4541); publish prints one line saying so. `fugaro skills ls [--json]` prints the published set.
- **R3. Fugaro's own plugin is never in the set.** Publish refuses a plugin named `fugaro`: a run cannot launch runs.
- **R4. The pin.** At launch, inside `embedProjectLayer` (F22), the CLI reads the manifest and writes `task.Spec.Skills` (`omitempty`) when it is nil: the manifest's sha256 and the list of `{plugin, path, sha256, size, mode}`. No manifest, or an empty one, means no field. An unreadable manifest refuses the launch with the read's cause (a launch that silently ran without the project's skills would break D4543's promise). Caps: 2,000 files and 64 MiB in total, refused at publish; the task stays well under `runstore.MaxRecordBytes` (1 MiB).
- **R5. The runner.** Before the first coding stage, the runner downloads each pinned object, checks its sha256 and size, lays the plugins out in a folder outside the checkout and outside `~/.claude` (F8), and passes one `--plugin-dir` per plugin to coding stages only (A4: implement, fix, in-run review and the rebase resolve; not the artifact plan). A mismatched object fails the run naming the path. A read the bucket refuses fails it with that cause and names `fugaro update` (the grant of D4545 may not be applied yet). When it lays out a plugin it drops `.mcp.json` and the `mcpServers` key of `plugin.json`, so no plugin MCP server can start even if a flag regresses (fail closed). With no `Skills`, nothing changes.
- **R6. The read-only paths key.** `fugaro.yaml` gains `readonly_paths: [glob, ...]`. In front of the pushes F20 names for a coding run, the runner reads the run's own commits (from the commit the run started at, up to the commit pushed), restores every matching path to its content at that start commit in one commit, and names the restored paths in one log line and in the pull-request body. It reads `readonly_paths` from the start commit's `fugaro.yaml`, so an agent's edit to that file does not switch the guard off. A follow-up on a refresh pull request therefore keeps the graph the refresh pushed. A path whose content is a base tip's (read from the remote) that changed it since the start is the base's, merged in, and is kept. A run launched with `fugaro run --write-readonly` (task field `write_readonly`, `omitempty`) is exempt. That is a conflict guard, not a security fence: an agent may pass the flag.
- **R7. The refresh launch.** A how-to gives the exact line: `fugaro run --repo <repo> --write-readonly --title "Refresh the code graph" --task-file <file>`, where the brief runs `graphify update` and commits. The owner schedules it with cron or runs it by hand: the orchestrator refuses `write_readonly` (F22).
- **R8. Upgrade.** `fugaro update` applies the new grant with the rest of Terraform; no other step. Runs in flight are unaffected: the grant only adds, and a task without the new fields is unchanged. The release's `### For operators` says: run `fugaro update`; coding runs no longer start the repo's MCP servers.

## Open tensions and open items

- **O1 (settled 2026-12-19).** The owner confirmed the amended D4545: an objectViewer grant on `fugaro/skills/` for the credentials service account, plus a read-only rule on the run's token.

No open item or tension. D4546 departs from the spec's "hooks run with no network access" on unfenced stages; that is the owner's answer and is recorded as such.

## UNVERIFIED

- U1. Whether Claude Code 2.1.283 (the image's `CLAUDE_CODE_VERSION`) accepts `--plugin-dir` and loads hooks from it. The local 2.1.353 does. Settled by `TestBaseImageSmoke` (docker tag) in S4. If it fails, a base-image bump of `CLAUDE_CODE_VERSION` is raised as its own task, with the owner's go, before S4 lands.
- U2. Settled by review: no job binding exists (F4).
- U3. Whether git-lfs re-hashes an object already in `.git/lfs/objects` before checkout. L1 verifies on restore either way.
- U5. Whether `git lfs push` sends the remote ref (`refs/heads/<branch>`) in its batch body. G3 refuses a batch with no ref. Settled by G5's `TestLFSPushSendsRemoteRef`.
- U6. Whether the token's second rule is enforced as written (`storagetoken.go`: a boundary is trusted only as GCS was measured to enforce it). Settled by Check 1432 (owner-run).
- U4. What Bitbucket returns as upload hrefs. The proxy rewrites no href, so object PUTs and verify calls go straight from the box; only the batch passes the proxy. Settled by Check 1431 (owner-run).
