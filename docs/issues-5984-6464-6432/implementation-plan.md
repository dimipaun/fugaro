# Implementation plan: three issues (#5984, #6464; #6432 out)

Builds `spec.md` as amended by `reconciliation.md`.

**Status: nothing is implemented; no task is approved, and each needs the owner's explicit go.** The answers that shaped this plan:
- D4920: two modules (`craft-output`, `git-fence`) with no edge between them.
- D4921, D4922: a per-craft output limit. An unset one falls back to the parent craft's, then to the role's (K1–K8).
- D4928, D4929: an engine's craft limit is dropped (K1, K2); `fugaro validate` notes a repository limit a craft overrides (K6).
- D4930: a stage's limit is capped at its model's maximum (K4). D4931: a tool kept where the run's user can write refuses the run (G6), after the base image moves its tools (G6a).
- R8 (amended after review round 2): a craft limit set for the first time is a loosening (K7).
- R9 (amended after review round 1): the node member is held from the publish as effort is (K2).
- D4923 (not the recommendation): only the project sets it. It works like effort: written in the local config and carried by the node (K1, K2, K5, K8).
- D4924 (not the recommendation): a craft's value wins over a repository's tightening of the role key (K4).
- D4925: #6457 is retargeted to `main` and finished with follow-up runs on it (G1–G5, G7).
- D4926: this plan names the open review findings only as the issue does. The detail goes in the runs' briefs, never committed (G2).
- D4927: #6432 is out.

## Conventions

- `CLAUDE.md`, `.claude/rules/tests.md`, and `.claude/rules/credentials-service.md`, which G7 triggers by touching SECURITY.md and `website/content/security.md`. `internal/cli` is opted in to test labels: a new test file there carries its `//fugaro:labels`, and the task's command adds `go test ./internal/testlabels/ -run 'OptedIn|Unlabelled' -count=1`.
- A test name below that is not in the code today is a new test. Tests are hermetic. No secret-shaped literal; a planted token in a G test is an obvious fake.
- Messages are one short line, under about 140 characters once filled, naming the key or the tool and no internal name.
- **Always:** run the named tests and `go build ./... && gofmt -l . && go vet ./...`, plus `go test ./internal/cli/ -run Docs` when a doc changes. **Ask first:** a new dependency, a change to a field's meaning. **Never:** an edit under `.github/workflows`, a live cloud action by an agent, a confirmation prompt, or a commit of a #6464 brief's finding list (D4926).
- Wire formats: the run record gains one field (R7), and the node and the local config gain one member per craft (D4923), held from the publish like effort (R9). No field changes meaning.
- The decoupling pass is on (`planning.decoupling: true`). The repository's rigor is `pro`, with no area rules.
- **G1–G5 and G7 are follow-up runs on #6457, one at a time.** One pull request has one branch, so they cannot run side by side. G6 is its own pull request from `main`.

## Global constraints and review focus

- A craft's limit reaches the environment pin and the gateway's stage limit as the same number (K4's `TestCraftMaxOutputReachesTheGateway`, which asserts both).
- Two stages on one model, under two crafts with different limits, each get their own limit (K4's `TestTwoCraftsOnOneModelKeepTheirOwnLimits`).
- Raising a craft's limit, or removing one, is a loosening at the publish and never a grant; lowering it is not (K7's tests).
- A repository cannot set a craft's limit (K8's and K4's `Ignored` tests).
- An older runner or credentials service never reads a node that carries the member (K1's `TestPublishCarriesNoCraftMaxOutputYet`, then K2's `TestHeldPublishCarriesNoCraftMaxOutput`).
- A craft limit set for the first time is a loosening (K7's `TestCraftMaxOutputFirstSetIsALoosening`).
- With hardening on, no git the runner runs executes a command named by the checkout's config, hooks or `HOME` when the call starts (G2's regression tests, one per finding, plus #6457's `TestHardenedGitRunsNothingThePlantedConfigNames`). What a live stage can still change is G7's to close or to state in SECURITY.md.
- The runner's network git takes no transport or TLS setting from the checkout (G4's `TestHardenedPushIgnoresCheckoutTransportKeys`).
- A cloud run hardens with or without the job image's mark (G3's `TestExecRunHardensWithoutTheImageMark`).

## Slice 1: the per-craft output limit (`craft-output`, #5984)

### K1: the shape, published by nobody yet
- Acceptance: `config.Craft` gains `MaxOutputTokens int64` (`max_output_tokens,omitempty`), 0 to `MaxOutputTokensLimit`. The settings registry and meta gain the rows of the local config's `crafts.<craft>.max_output_tokens`, as effort has them (`internal/settings/registry.go`), because the registry's reflection test needs a row for every field. `publishedCrafts` and the engines' copy (beside `withoutEngineEffort`) leave the member out of every publish until K2 replaces that with the hold, so nothing set after K1 reaches the node unheld and unjudged. No scope row and no `LiftedKeys` entry: effort has neither.
- Files: `internal/config/craft.go`, `internal/settings/registry.go`, `internal/settings/meta_layer.go`, `internal/settings/registry_new_rows_test.go` (the exemptions effort has), `schemas/settings.schema.json`, `internal/cli/project_cmd.go`, `internal/config/craft_max_output_test.go` (new), `internal/cli/craft_max_output_fence_test.go` (new, labelled). Eight small files the registry tests tie together.
- Interfaces: produces the field.
- Tests: `TestRegistryCoversEveryConfigField` (unchanged, must pass); `TestCraftMaxOutputRange`, `TestPublishCarriesNoCraftMaxOutputYet` (new; K2 replaces the second), covering a local engine craft too.
- Command: `go test ./internal/config/ ./internal/settings/ ./internal/cli/ ./internal/testlabels/ ./schemas/ -run 'TestRegistry|CraftMaxOutput|Schema|OptedIn|Unlabelled' -count=1`
- Red step: `TestCraftMaxOutputRange` fails to compile: there is no such field.
- Depends on: none.
- Commit: `config: a craft's own output limit, shape only (#5984)`
- Reviewer tier: opus (it fences a node member).

### K9: the run record's field
- Acceptance: `runstore.Record` gains `StageMaxOutput map[string]int64` (`stage_max_output,omitempty`) beside `StageEfforts`, with its schemas. No writer yet.
- Files: `internal/runstore/runstore.go`, `schemas/result.schema.json`, `schemas/runs-show.schema.json`.
- Interfaces: produces the record field, which K4 writes.
- Tests: the schema tests (`go test ./schemas/`), which check every record field.
- Command: `go test ./internal/runstore/ ./schemas/ -count=1`
- Red step: the schema test fails on a field the schema lacks, until both are added.
- Depends on: none.
- Commit: `runstore: each stage's output limit, field only (#5984)`
- Reviewer tier: standard.

### K2: the node carries it, held like effort
- Acceptance: the node's crafts read and validate `max_output_tokens` (0 to the limit; a bad value refuses the node, as a bad effort does). The publish holds it exactly as it holds effort (R9): `publishedCrafts` (replacing K1's blanket drop) and the effort publish stage leave it out while `effortHeld` holds, and `statesEffort` counts it, so the effort stage publishes it once no job image predates the release. The publish never copies a local engine craft's limit (as `withoutEngineEffort` strips effort) and prints one line naming the key it left out; the node's reader drops an engine craft's value without a word, since the node is not the owner's file (D4928).
- Files: `internal/projectpolicy/policy.go`, `internal/cli/project_cmd.go`, `internal/cli/update_effort_publish_stage.go`, `internal/projectpolicy/craft_max_output_test.go` (new), `internal/cli/craft_max_output_hold_test.go` (new, labelled).
- Interfaces: consumes K1's field.
- Tests: `TestNodeCraftMaxOutputReadsAndValidates`, `TestEngineCraftMaxOutputIsDropped`, `TestPublishCarriesNoEngineCraftMaxOutput`, `TestHeldPublishCarriesNoCraftMaxOutput`, `TestEffortStagePublishesCraftMaxOutput`.
- Command: `go test ./internal/projectpolicy/ ./internal/cli/ ./internal/testlabels/ -run 'CraftMaxOutput|OptedIn|Unlabelled' -count=1`
- Red step: `TestHeldPublishCarriesNoCraftMaxOutput` finds the member in a held publish.
- Depends on: K1 (the field; one file, `internal/cli/project_cmd.go`); K7 (the hold lifts only once the publish judges a raise, or a release could publish one unjudged).
- Commit: `policy node: carry a craft's output limit, held like effort (#5984)`
- Reviewer tier: opus (a node member older readers refuse).

### K3: the limit resolves per craft
- Acceptance: `craft.Resolve` gives each craft `MaxOutput` and `MaxOutputFrom`: the craft's own value, else its parent's (`config.CraftParent`), else unset (D4922). `craft.MaxOutputFor(crafts, stage) (int64, string)` answers a stage, as `EffortFor` does.
- Files: `internal/craft/resolve.go`, `internal/craft/model.go`, `internal/craft/max_output_test.go` (new).
- Interfaces: consumes K1. Produces `MaxOutputFor`, which K4 calls.
- Tests: `TestCraftMaxOutputInheritsFromItsParent`, `TestCraftMaxOutputUnsetIsZero`.
- Command: `go test ./internal/craft/ -run CraftMaxOutput -count=1`
- Red step: `MaxOutputFor` does not exist.
- Depends on: K1 (the field).
- Commit: `craft: resolve a craft's output limit from its parent (#5984)`
- Reviewer tier: standard.

### K7: the publish judges a raise
- Acceptance: a classifier beside `effortWidening`, inside `policyCraftWidening`, judges each craft's limit against the old node's value for it, inherited (R8). A first value, a raise and a removal are each a loosening; only a cut of a value already set is not. `grantOnly` is false when it reports anything.
- Files: `internal/cli/init_policy_publish.go`, `internal/cli/craft_max_output_publish_test.go` (new, labelled).
- Interfaces: consumes K1's field.
- Tests: `TestCraftMaxOutputFirstSetIsALoosening`, `TestCraftMaxOutputRaiseIsALoosening`, `TestCraftMaxOutputRemovalIsALoosening`, `TestCraftMaxOutputCutIsNoLoosening`, `TestGrantOnlyIsFalseForACraftMaxOutputRaise`.
- Command: `go test ./internal/cli/ ./internal/testlabels/ -run 'CraftMaxOutput|GrantOnly|OptedIn|Unlabelled' -count=1`
- Red step: the raise is published unattended as a grant.
- Depends on: K1 (the field).
- Commit: `policy publish: a raised craft output limit is a loosening (#5984)`
- Reviewer tier: opus (a write guard).
- Note: if #5928's P1 is redone first, K7 merges `main` before it starts; the two touch the same file.

### K8: a repository's and the layer's copy is dropped
- Acceptance: a repository's `agent.crafts.<craft>.max_output_tokens`, the project layer's `defaults.agent.crafts.<craft>.max_output_tokens` and its `defaults.engines.<engine>.crafts.<craft>.max_output_tokens` are dropped with one ignored-key note each, as effort's are (`internal/config/retired.go`, `clearEffort`, `dropEngineEffort`), and none is refused (R10).
- Files: `internal/config/retired.go`, `internal/config/layer.go`, `schemas/fugaro.schema.json`, `schemas/project-repos.schema.json`, `internal/config/craft_max_output_ignored_test.go` (new).
- Interfaces: consumes K1's field.
- Tests: `TestRepoCraftMaxOutputIsIgnored`, `TestLayerCraftMaxOutputIsIgnored`, `TestLayerEngineCraftMaxOutputIsIgnored`.
- Command: `go test ./internal/config/ ./schemas/ -run 'CraftMaxOutput|Schema' -count=1`
- Red step: the repository's value survives the read.
- Depends on: K1 (the field).
- Commit: `config: a repository's craft output limit is ignored (#5984)`
- Reviewer tier: opus (the project-only fence, D4923).

### K4: the runner gives each stage its craft's limit
- Acceptance: `stageMaxOutput` returns the craft's resolved limit when it is set, and the role's otherwise. `craftLayers` clears the repository's and the layer's copy before `craft.Resolve`, as it clears effort (R10). A repository's role tightening does not lower a craft value the project set (D4924). The recipe caps (kept apart from the role values `recipe.go` rewrites, so a craft value cannot lift them) and the checkpoint's own limit still win where they are lower, and the evaluate step keeps the role's limit (R6). A stage's limit is capped at its model's maximum from the price table when that is lower (R12). The run record writes `stage_max_output` for each stage (R7).
- Files: `internal/runner/agentenv.go`, `internal/runner/poolchoice.go`, `internal/runner/recipe.go`, `internal/runner/runner.go`, `internal/runner/stage_max_output_test.go` (new).
- Interfaces: consumes K3's `MaxOutputFor`, the node's crafts (K2) and K9's record field.
- Tests: `TestCraftMaxOutputReachesTheGateway`, `TestTwoCraftsOnOneModelKeepTheirOwnLimits`, `TestCraftMaxOutputBeatsARepositoryRoleTightening`, `TestRecipeCapStillWinsOverACraftLimit`, `TestRunnerIgnoresARepositoryCraftMaxOutput`, `TestStageMaxOutputCappedAtTheModelsMax`; `TestCheckpointStageKeepsItsOwnOutputLimit` and `TestMaxOutputLimitReachesTheGateway` (unchanged, must pass).
- Command: `go test ./internal/runner/ -run 'MaxOutput|OutputLimit|RecipeCap|TwoCrafts' -count=1`
- Red step: `TestTwoCraftsOnOneModelKeepTheirOwnLimits` gets the role's limit for both.
- Depends on: K3 (the resolver's behaviour, which its tests exercise); K2 (the runner reads the node's value); K9 (the field it writes); K7 and K8 (a craft limit takes effect only once the publish judges it and a repository cannot set it).
- Commit: `runner: a stage runs at its craft's output limit (#5984)`
- Reviewer tier: opus (it sets the gateway's stage limit and the lease's reservation).

### K5: the writer and `craft ls`
- Acceptance: `fugaro settings set crafts.<craft>.max_output_tokens N` writes the local config. `fugaro craft ls` (with `--json`) shows each craft's limit and where it came from, and `craftNoEffort` clears a repository's and the layer's limit as it clears their effort (R10).
- Files: `internal/cli/craft.go`, `schemas/craft-ls.schema.json`, `internal/cli/craft_max_output_test.go` (new, labelled), `website/content/cli-reference.md`.
- Interfaces: consumes K1's rows and K3's `MaxOutputFrom`.
- Tests: `TestSettingsSetCraftMaxOutput`, `TestCraftLsShowsMaxOutput`, `TestCraftLsIgnoresARepositoryMaxOutput`.
- Command: `go test ./internal/cli/ ./internal/testlabels/ -run 'CraftMaxOutput|CraftLs|OptedIn|Unlabelled|Docs' -count=1`
- Red step: `craft ls` has no such column.
- Depends on: K3 (`MaxOutputFrom`).
- Commit: `craft ls and settings: a craft's output limit (#5984)`
- Reviewer tier: standard.

### K6: the documents and the validate note
- Acceptance: CLAUDE.md's "A model swap is not config-only" names the craft's key. `docs/multi-model.md` says the limit is per craft and falls back to the parent craft, then the role, and that only the local config sets it. `reviewJobNotes` warns with the review craft's own limit. `fugaro validate` prints one line when a repository's role limit is overridden by a craft's, naming the craft, reading the craft values from the local config and printing nothing when there are none (R11). The release notes say so in one line.
- Files: `CLAUDE.md`, `docs/multi-model.md`, `internal/cli/validate.go`, `internal/cli/validate_test.go`, `internal/config/example.yaml` (shows the key), `docs/releases/vX.Y.Z.md`.
- Interfaces: K1's key name, K4's behaviour.
- Tests: `TestReviewJobNotesUsesTheCraftLimit`, `TestValidateNotesAnOverriddenRoleLimit` (new, in `internal/cli/validate_test.go`); `go test ./internal/cli/ -run Docs`.
- Command: `go test ./internal/cli/ -run 'ReviewJobNotes|ValidateNotes|Docs' -count=1`
- Red step: the notes test warns on the role's limit.
- Depends on: K4 (the documents describe its behaviour).
- Commit: `docs: the output limit is per craft (#5984)`
- Reviewer tier: opus (CLAUDE.md).

## Slice 2: the runner's git fence (`git-fence`, #6464)

Each G task's brief is a file the owner hands to `fugaro run --pr 6457` (G6: a new run). G2's brief carries the review findings from the owner's own notes, and no brief is committed (D4926).

### G1: #6457 on `main`
- Acceptance: #6457's base is `main`, it merges with no conflict, its own tests pass, and its release-note lines have moved from `docs/releases/v0.47.0.md` to the next release's notes (R5).
- Files: #6457's own files: `internal/gitops/harden.go`, `harden_test.go`, `gitops.go`, `rebase.go`, `rejected.go`; `internal/runner/abreplay.go`, `lfscache.go`, `session.go`, `shadow.go`, `runner.go`, `harden_test.go`; `internal/cli/exec.go`, `exec_harden_test.go`; `SECURITY.md`, `website/content/security.md`; and `docs/releases/vX.Y.Z.md`. A rebase, not new work: the many files are the pull request's own.
- Tests: `go test ./internal/gitops/ ./internal/runner/ ./internal/cli/ ./internal/testlabels/ -run 'Harden|ExecRun|OptedIn|Unlabelled' -count=1`.
- Command: as above.
- Red step: none (a rebase).
- Depends on: none.
- Commit: `gitops: rebase the hardened runner git onto main (#6464)`
- Reviewer tier: opus.

### G2: the reviews' open findings
- Acceptance: each finding in the brief has a named regression test that fails on #6457's head and passes after. Every such test's name contains `Harden`, so the command selects it. This task's acceptance rests on a brief that is not committed (D4926), so G7's independent review is its public gate.
- Files: `internal/gitops/harden.go`, `internal/gitops/harden_test.go`, `internal/runner/abreplay.go`, `internal/runner/session.go`, `internal/runner/shadow.go`.
- Tests: one per finding, named in the brief; `TestHardenedGitRunsNothingThePlantedConfigNames` (must still pass).
- Command: `go test ./internal/gitops/ ./internal/runner/ -run 'Harden' -count=1`
- Red step: each new test fails on G1's head.
- Depends on: G1 (one branch).
- Commit: `gitops: close the reviews' open findings on the hardened git (#6464)`
- Reviewer tier: opus, with an independent review.

### G3: hardening follows the run, not a file in the image
- Acceptance: hardening is keyed on the run being a cloud run, as well as on the image's mark (R2).
- Files: `internal/cli/exec.go`, `internal/cli/exec_harden_test.go`.
- Tests: `TestExecRunHardensWithoutTheImageMark` (new); `TestExecRunHardensInAJobImage` (must pass).
- Command: `go test ./internal/cli/ ./internal/testlabels/ -run 'ExecRunHardens|OptedIn|Unlabelled' -count=1`
- Red step: a cloud run with no mark runs unhardened.
- Depends on: G2 (one branch).
- Commit: `exec: harden every cloud run's git, mark or not (#6464)`
- Reviewer tier: opus.

### G4: the network git takes no transport or TLS key from the checkout
- Acceptance: the runner's fetch, push and ls-remote set every transport and TLS key the brief lists themselves, per-URL and per-remote forms included. Values in the checkout are ignored (R4).
- Files: `internal/gitops/harden.go`, `internal/gitops/harden_test.go`.
- Tests: `TestHardenedPushIgnoresCheckoutTransportKeys` (new, table over the keys).
- Command: `go test ./internal/gitops/ -run 'Harden' -count=1`
- Red step: a checkout proxy key reaches the push.
- Depends on: G3 (one branch).
- Commit: `gitops: the runner's network git ignores the checkout's transport keys (#6464)`
- Reviewer tier: opus.

### G5: a filter or merge driver the runner would drop refuses the run
- Acceptance: immediately before the first agent stage (after the tool install, the warm step and the cache restore), a config naming a filter (other than git-lfs's own commands, matched by value, as #6457 does), a merge driver or a textconv command ends the run as `failure.ConfigInvalid`, with one line naming the key. Such a key written later refuses the git call that meets it, naming the key. Nothing is dropped silently (R1).
- Files: `internal/runner/runner.go`, `internal/gitops/harden.go`, `internal/gitops/harden_test.go`, `internal/runner/harden_test.go`.
- Tests: `TestRunRefusesAForeignMergeDriverAtBootstrap`, `TestRunRefusesAForeignFilterAtBootstrap`, `TestHardenedGitRefusesALateMergeDriver` (new).
- Command: `go test ./internal/gitops/ ./internal/runner/ -run 'Harden|Refuses' -count=1`
- Red step: a merge driver is unset silently and the run goes on.
- Depends on: G4 (one branch).
- Commit: `runner: refuse a run whose git config names a driver Fugaro drops (#6464)`
- Reviewer tier: opus.

### G6a: the base image installs the runner's tools in root-owned directories
- Acceptance: every tool the runner starts is installed in a directory owned by root and writable by no group or other user, and the image's tests check it. Nothing else changes, and the job images pick it up through `update`'s eager rebuild after a base image change.
- Files: `images/base/Dockerfile`, `images/base_test.go`. G7's release note covers it.
- Tests: `TestBaseImageRunnerToolsAreRootOwned` (new, in `images/base_test.go`).
- Command: `go test ./images/ -run 'TestBase' -count=1`
- Red step: the new test fails on today's Dockerfile.
- Depends on: none.
- Commit: `images: install the runner's tools in root-owned directories (#6464)`
- Reviewer tier: opus.

### G6: the runner's tools come from paths the agent cannot write (its own pull request)
- Acceptance: a new package `internal/toolpath` resolves a tool only where the file (after symlinks), its directory and every ancestor are owned by root and writable by no group or other user, and gives the filtered PATH. Its ownership check is an injected stat, so a hermetic test runs as an ordinary user. `fence`, `provision` and `agent` resolve `unshare`, `mise` and `claude` through it where they first use them. A tool found only where the run's user can write refuses the run with one line naming the tool and its path (R3, D4931).
- Files: `internal/toolpath/toolpath.go` (new), `internal/toolpath/toolpath_test.go` (new), `internal/fence/fence.go`, `internal/runner/provision.go`, `internal/agent/agent.go`.
- Tests: `TestToolpathSkipsAUserWritableDir`, `TestToolpathSkipsAGroupWritableDir`, `TestToolpathChecksEveryAncestorAndTheFile`, `TestToolpathFollowsSymlinks` (in `internal/toolpath`), `TestFenceRefusesAToolOutsideRootOwnedPaths` (in `internal/fence`); `go test ./internal/fence/` (must pass).
- Command: `go test ./internal/toolpath/ ./internal/runner/ ./internal/fence/ ./internal/agent/ -run 'Toolpath|Tool|Fence|Probe' -count=1`
- Red step: the resolver returns a directory the run's user can write.
- Depends on: G6a (with the base image unchanged, every run on it would be refused).
- Commit: `runner: resolve its own tools outside the agent's reach (#6464)`
- Reviewer tier: opus, with an independent review.

### G9: the runner's git, and what git starts, come from the same paths
- Acceptance: the runner's git is resolved through `internal/toolpath`, and the PATH it runs with is the filtered one, so the programs git starts come from the same directories (R3).
- Files: `internal/gitops/harden.go`, `internal/gitops/harden_test.go`.
- Tests: `TestHardenedGitResolvesFromRootOwnedPath`, `TestHardenedGitChildPathIsFiltered` (new, through `internal/toolpath`'s injected stat).
- Command: `go test ./internal/gitops/ -run 'Harden' -count=1`
- Red step: git's child PATH keeps a directory the run's user can write.
- Depends on: G5 (one branch); G6 (`internal/toolpath`, merged to `main` and merged into the branch first).
- Commit: `gitops: the runner's git and its children resolve outside the agent's reach (#6464)`
- Reviewer tier: opus.

### G7: SECURITY.md, the full package run and the last review
- Acceptance: SECURITY.md's sentence on the runner's git says what the fence now holds, and still names anything the review leaves open, such as what a live stage can write back. The website mirror is regenerated, and the full `internal/gitops` and `internal/runner` suites pass. An independent review (`fugaro review --pr 6457`) finds no open security finding before merge.
- Files: `SECURITY.md`, `website/content/security.md` (generated), `docs/releases/vX.Y.Z.md`.
- Tests: `go test ./internal/cli/ -run Docs`; `npm run check` in `website/`.
- Command: `go test -race -timeout 40m ./internal/gitops/... ./internal/runner/...`
- Red step: the docs test fails until the mirror is regenerated.
- Depends on: G9 (one branch).
- Commit: `security: the runner's git no longer obeys the agent's config (#6464)`
- Reviewer tier: opus, with an independent review (`.claude/rules/credentials-service.md`).

### G8: Check 1600, its steps and script
- Acceptance: `docs/gcp-live-checklist.md` gains Check 1600, and `scripts/live-checks/check1600.sh` has a `--dry-run` that calls nothing and a refusal in a coding agent's session. Arm 1 is a sandbox run whose brief plants a `core.fsmonitor` command that writes a marker file, and a proxy key, in the checkout's config: its push lands on the real host, and neither the pushed commit nor the run's log holds the marker. Arm 2 plants a merge driver: the run ends naming the key.
- Files: `docs/gcp-live-checklist.md`, `scripts/live-checks/check1600.sh` (new), `scripts/live-checks/check1600_test.sh` (new).
- Tests: `bash scripts/live-checks/check1600_test.sh`; `go test ./internal/cli/ -run Docs`.
- Command: as above.
- Red step: the script's test fails on a missing script.
- Depends on: none.
- Commit: `checklist: Check 1600, the runner's git fence live (#6464)`
- Reviewer tier: standard.
- Owner-run: after a release carrying G7 and G6, `bash scripts/live-checks/check1600.sh` against the sandbox installation only. No agent runs any step of it.

## Parallel execution

### The dependencies broken and kept

- **Considered and kept:** K4 needs only `MaxOutputFor`'s signature from K3. Breaking that edge would add a contract and an integration task to separate K3, whose size is 1, so it gains nothing.
- **Kept:**
  - K2, K3, K7 and K8 on K1 (the field); K2 on K7 (the hold lifts only once a raise is judged);
  - K5 on K3 (`MaxOutputFrom`);
  - K4 on K3 and K2 (the resolved values its tests read), on K9 (the field it writes), and on K7 and K8 (a limit takes effect only once it is judged and fenced);
  - K6 on K4 (documents the behaviour);
  - G1 → G2 → G3 → G4 → G5 → G9 → G7 (one branch: follow-up runs on one pull request cannot run side by side, D4925);
  - G9 on G6 (`internal/toolpath`); G6 on G6a (the image moves the tools before the runner refuses them).
- Nothing was broken. The plan's width comes from its two independent modules, from K3, K7, K8 and K9 side by side, from G6 as its own pull request, and from G8.

`fugaro plan graph` reads no edge broken. Its critical path is G1 → G2 → G3 → G4 → G5 → G9 → G7.

### Levels

| Level | Tasks |
| --- | --- |
| 0 | K1, K9, G1, G6a, G8 |
| 1 | K3, K7, K8, G2, G6 |
| 2 | K2, K5, G3 |
| 3 | K4, G4 |
| 4 | K6, G5 |
| 5 | G9 |
| 6 | G7 |

### Shared files

| File | Tasks (in order) |
| --- | --- |
| `internal/config/craft.go` | K1 |
| `internal/cli/project_cmd.go` | K1 → K2 |
| `internal/gitops/harden.go`, `internal/gitops/harden_test.go` | G1 → G2 → G4 → G5 → G9 (one branch) |
| `internal/runner/runner.go` | G1 (level 0), K4 (level 3), G5 (level 4): separate pull requests in separate levels; each merges `main` first |
| `internal/runner/session.go`, `abreplay.go`, `shadow.go` | G1 → G2 (one branch) |
| `internal/cli/exec.go` | G1 → G3 (one branch) |
| `SECURITY.md`, `website/content/security.md` | G1 → G7 (one branch) |
| `docs/releases/vX.Y.Z.md` | G1 (level 0), K6 (level 4), G7 (level 6): each adds its own lines |

No level holds two writers of one file.

### Contract changes anticipated

None: the plan has no contract.

## Checks the plan takes

- **Check 1600** (owner-run, G8, after a release carrying G7): the fence holds on a real job image. Arm 1: a planted fsmonitor command and proxy key do nothing, and the push lands. Arm 2: a planted merge driver ends the run naming the key.

Numbers 1601–1609 stay reserved.

## After-deploy steps

None beyond `fugaro update`. The craft key is new and unset until the owner sets it, and the git hardening ships in the job image.

## Considered and declined

- Clamping a stage's limit to its model's maximum, with no key: it does not answer D4921's starvation.
- A tighten-only policy key for the craft limit (D4923), and a repository's role tightening capping a craft's value (D4924).
- An engine craft's own limit (D4928).
- #6432 (D4927).
