# Implementation plan: three issues (#5984, #6464; #6432 out)

Builds `spec.md` as amended by `reconciliation.md`.

**Status: nothing is implemented; no task is approved, and each needs the owner's explicit go.** The answers that shaped this plan:
- D4920: two modules (`craft-output`, `git-fence`) with no edge between them.
- D4921, D4922: a per-craft output limit. An unset one falls back to the parent craft's, then to the role's (K1–K6).
- D4923 (not the recommendation): only the project sets it. It works like effort: written in the local config and carried by the node (K1, K2, K5).
- D4924 (not the recommendation): a craft's value wins over a repository's tightening of the role key (K4).
- D4925: #6457 is retargeted to `main` and finished with follow-up runs on it (G1–G5, G7).
- D4926: this plan names the open review findings only as the issue does. The detail goes in the runs' briefs, never committed (G2).
- D4927: #6432 is out.

## Conventions

- `CLAUDE.md`, `.claude/rules/tests.md`, and `.claude/rules/credentials-service.md`, which G7 triggers by touching SECURITY.md and `website/content/security.md`. `internal/cli` is opted in to test labels: a new test file there carries its `//fugaro:labels`, and the task's command adds `go test ./internal/testlabels/ -run 'OptedIn|Unlabelled' -count=1`.
- A test name below that is not in the code today is a new test. Tests are hermetic. No secret-shaped literal; a planted token in a G test is an obvious fake.
- Messages are one short line, under about 140 characters once filled, naming the key or the tool and no internal name.
- **Always:** run the named tests and `go build ./... && gofmt -l . && go vet ./...`, plus `go test ./internal/cli/ -run Docs` when a doc changes. **Ask first:** a new dependency, a change to a field's meaning. **Never:** an edit under `.github/workflows`, a live cloud action by an agent, a confirmation prompt, or a commit of a #6464 brief's finding list (D4926).
- Wire formats: the run record gains one field (R7), and the node and the local config gain one member per craft (D4923). No field changes meaning.
- The decoupling pass is on (`planning.decoupling: true`). The repository's rigor is `pro`, with no area rules.
- **G1–G5 and G7 are follow-up runs on #6457, one at a time.** One pull request has one branch, so they cannot run side by side. G6 is its own pull request from `main`.

## Global constraints and review focus

- A craft's limit reaches the environment pin and the gateway's stage limit as the same number (K4's `TestCraftMaxOutputReachesTheGateway`, which asserts both).
- Two stages on one model, under two crafts with different limits, each get their own limit (K4's `TestTwoCraftsOnOneModelKeepTheirOwnLimits`).
- Raising a craft's limit is a loosening at the publish, and lowering it is not (K2's `TestCraftMaxOutputRaiseIsALoosening`).
- With hardening on, no git the runner runs executes a command named by the checkout's config, hooks or `HOME` (G2's regression tests, one per finding, plus #6457's `TestHardenedGitRunsNothingThePlantedConfigNames`).
- The push token never travels on a transport or TLS setting the checkout chose (G4's `TestHardenedPushIgnoresCheckoutTransportKeys`).
- A cloud run hardens with or without the job image's mark (G3's `TestExecRunHardensWithoutTheImageMark`).

## Slice 1: the per-craft output limit (`craft-output`, #5984)

### K1: the shape
- Acceptance: `config.Craft` gains `MaxOutputTokens int64` (`max_output_tokens,omitempty`), 0 to `MaxOutputTokensLimit`. `internal/config/scope.go` gains one project-only row per craft for `agent.crafts.<craft>.max_output_tokens`, and `LiftedKeys` the five entries, as effort has them. The settings registry and meta gain their rows. `runstore.Record` gains `StageMaxOutput map[string]int64` (`stage_max_output,omitempty`). The schemas follow. No behaviour.
- Files: `internal/config/craft.go`, `internal/config/scope.go`, `internal/config/lifted.go`, `internal/runstore/runstore.go`, `internal/settings/registry.go`, `internal/settings/meta_layer.go`, `schemas/project-repos.schema.json`, `schemas/result.schema.json`, `schemas/settings.schema.json`. Nine small additions that the registry's reflection tests tie together.
- Interfaces: produces the field and the record field.
- Tests: `TestRegistryCoversEveryConfigField`, `TestRegistryFugaroYAMLKeysMatchConfigScopes` (unchanged, must pass); `TestCraftMaxOutputIsProjectOnly` (new).
- Command: `go test ./internal/config/ ./internal/settings/ ./internal/runstore/ ./schemas/ -run 'TestRegistry|TestCraftMaxOutput|Schema' -count=1`
- Red step: `TestCraftMaxOutputIsProjectOnly` fails: there is no such key.
- Depends on: none.
- Commit: `config: a craft's own output limit, shape only (#5984)`
- Reviewer tier: standard.

### K2: the node carries it
- Acceptance: the node's crafts read and validate `max_output_tokens` (0 to the limit; above it is refused on write and dropped on read, as effort is). A repository's file that sets it is an ignored key, never refused. The publish's classifier judges it (R8): a value above the limit the stage resolved to before is a loosening, and a lower one is not.
- Files: `internal/projectpolicy/policy.go`, `internal/config/craft.go` (validation), `internal/cli/init_policy_publish.go`, `internal/projectpolicy/craft_max_output_test.go` (new), `internal/cli/craft_max_output_publish_test.go` (new, labelled).
- Interfaces: consumes K1's field.
- Tests: `TestNodeCraftMaxOutputReadsAndValidates`, `TestCraftMaxOutputRaiseIsALoosening`, `TestCraftMaxOutputCutIsNoLoosening`, `TestRepoCraftMaxOutputIsIgnored`.
- Command: `go test ./internal/projectpolicy/ ./internal/cli/ ./internal/testlabels/ -run 'CraftMaxOutput|OptedIn|Unlabelled' -count=1`
- Red step: the loosening test publishes a raise unattended.
- Depends on: K1 (the field).
- Commit: `policy node: carry and classify a craft's output limit (#5984)`
- Reviewer tier: opus (a write guard: the publish classifier).
- Note: `internal/cli/init_policy_publish.go` is also written by P1 and P2 of docs/issues-6115-6138-6154-5928. K2 launches after whichever of those is open has landed.

### K3: the limit resolves per craft
- Acceptance: `craft.Resolve` gives each craft `MaxOutput` and `MaxOutputFrom`: the craft's own value, else its parent's (`craftParent`), else unset (D4922). `craft.MaxOutputFor(crafts, stage) (int64, string)` answers a stage, the way `EffortFor` does.
- Files: `internal/craft/resolve.go`, `internal/craft/model.go`, `internal/craft/max_output_test.go` (new).
- Interfaces: consumes K1. Produces `MaxOutputFor`, which K4 calls.
- Tests: `TestCraftMaxOutputInheritsFromItsParent`, `TestCraftMaxOutputUnsetIsZero`.
- Command: `go test ./internal/craft/ -run CraftMaxOutput -count=1`
- Red step: `MaxOutputFor` does not exist.
- Depends on: K1 (the field).
- Commit: `craft: resolve a craft's output limit from its parent (#5984)`
- Reviewer tier: standard.

### K4: the runner gives each stage its craft's limit
- Acceptance: `stageMaxOutput` and `DirectCall`'s bound return the craft's resolved limit when it is set, and the role's otherwise. A repository's role tightening does not lower a craft value the project set (D4924). The recipe caps and the checkpoint's own limit still win where they are lower (R6). The run record writes `stage_max_output` for each stage (R7).
- Files: `internal/runner/agentenv.go`, `internal/runner/directcall.go`, `internal/runner/runner.go`, `internal/runner/stage_max_output_test.go` (new).
- Interfaces: consumes K3's `MaxOutputFor` and the node's crafts (K2).
- Tests: `TestCraftMaxOutputReachesTheGateway`, `TestTwoCraftsOnOneModelKeepTheirOwnLimits`, `TestCraftMaxOutputBeatsARepositoryRoleTightening`, `TestRecipeCapStillWinsOverACraftLimit`; `TestCheckpointStageKeepsItsOwnOutputLimit` and `TestMaxOutputLimitReachesTheGateway` (unchanged, must pass).
- Command: `go test ./internal/runner/ -run 'MaxOutput|OutputLimit|RecipeCap' -count=1`
- Red step: `TestTwoCraftsOnOneModelKeepTheirOwnLimits` gets the role's limit for both.
- Depends on: K3 (the resolver's behaviour, which its tests exercise); K2 (the runner reads the node's value).
- Commit: `runner: a stage runs at its craft's output limit (#5984)`
- Reviewer tier: opus (it sets the gateway's stage limit and the lease's reservation).

### K5: the writer and `craft ls`
- Acceptance: `fugaro settings set crafts.<craft>.max_output_tokens N` writes the local config and the node's next publish carries it. `fugaro craft ls` (with `--json`) shows each craft's limit and where it came from.
- Files: `internal/cli/craft.go`, `schemas/craft-ls.schema.json`, `internal/cli/craft_max_output_test.go` (new, labelled), `website/content/cli-reference.md`.
- Interfaces: consumes K1's rows and K3's `MaxOutputFrom`.
- Tests: `TestSettingsSetCraftMaxOutput`, `TestCraftLsShowsMaxOutput`.
- Command: `go test ./internal/cli/ ./internal/testlabels/ -run 'CraftMaxOutput|CraftLs|OptedIn|Unlabelled|Docs' -count=1`
- Red step: `craft ls` has no such column.
- Depends on: K3 (`MaxOutputFrom`).
- Commit: `craft ls and settings: a craft's output limit (#5984)`
- Reviewer tier: standard.

### K6: the documents
- Acceptance: CLAUDE.md's "A model swap is not config-only" names the craft's key. `docs/multi-model.md` says the limit is per craft and falls back to the parent craft, then the role. `reviewJobNotes` warns with the review craft's own limit. `internal/config/example.yaml` shows the key. The release notes say so in one line.
- Files: `CLAUDE.md`, `docs/multi-model.md`, `internal/cli/validate.go`, `internal/config/example.yaml`, `docs/releases/vX.Y.Z.md`.
- Interfaces: K1's key name, K4's behaviour.
- Tests: `TestReviewJobNotesUsesTheCraftLimit` (new, in the existing `internal/cli/validate_test.go`); `go test ./internal/cli/ -run Docs`.
- Command: `go test ./internal/cli/ -run 'ReviewJobNotes|Docs' -count=1`
- Red step: the notes test warns on the role's limit.
- Depends on: K4 (the documents describe its behaviour).
- Commit: `docs: the output limit is per craft (#5984)`
- Reviewer tier: opus (CLAUDE.md).

## Slice 2: the runner's git fence (`git-fence`, #6464)

Each G task's brief is a file the owner hands to `fugaro run --pr 6457` (G6: a new run). G2's brief carries the review findings from the owner's own notes, and no brief is committed (D4926).

### G1: #6457 on `main`
- Acceptance: #6457's base is `main`, it merges with no conflict, its own tests pass, and its release-note lines have moved from `docs/releases/v0.47.0.md` to the next release's notes (R5).
- Files: #6457's own files; `docs/releases/vX.Y.Z.md`.
- Tests: `go test ./internal/gitops/ ./internal/runner/ ./internal/cli/ -run 'Harden|ExecRun' -count=1`.
- Command: as above.
- Red step: none (a rebase).
- Depends on: none.
- Commit: `gitops: rebase the hardened runner git onto main (#6464)`
- Reviewer tier: opus.

### G2: the reviews' open findings
- Acceptance: each finding in the brief has a named regression test that fails on #6457's head and passes after. Failure paths refuse rather than skip, and every runner git call runs no hook from the checkout.
- Files: `internal/gitops/harden.go`, `internal/gitops/harden_test.go`, `internal/runner/abreplay.go`, `internal/runner/session.go`, `internal/runner/shadow.go`.
- Tests: one per finding, named in the brief; `TestHardenedGitRunsNothingThePlantedConfigNames` (must still pass).
- Command: `go test ./internal/gitops/ ./internal/runner/ -run 'Harden' -count=1`
- Red step: each new test fails on G1's head.
- Depends on: G1 (one branch).
- Commit: `gitops: close the reviews' open findings on the hardened git (#6464)`
- Reviewer tier: opus, with an independent review.

### G3: a cloud run hardens without the image's mark
- Acceptance: hardening is on for every run that is not local, and wherever the job image's mark exists (R2).
- Files: `internal/cli/exec.go`, `internal/cli/exec_harden_test.go`.
- Tests: `TestExecRunHardensWithoutTheImageMark` (new); `TestExecRunHardensInAJobImage` (must pass).
- Command: `go test ./internal/cli/ -run 'ExecRunHardens' -count=1`
- Red step: a cloud run with no mark runs unhardened.
- Depends on: G2 (one branch).
- Commit: `exec: harden every cloud run's git, mark or not (#6464)`
- Reviewer tier: opus.

### G4: the network git takes no transport or TLS key from the checkout
- Acceptance: the runner's fetch, push and ls-remote set TLS verification on and clear the proxy and CA keys, `http.<url>.*` included. Values in the checkout are ignored (R4).
- Files: `internal/gitops/harden.go`, `internal/gitops/harden_test.go`.
- Tests: `TestHardenedPushIgnoresCheckoutTransportKeys` (new, table over the keys).
- Command: `go test ./internal/gitops/ -run 'Harden' -count=1`
- Red step: a checkout proxy key reaches the push.
- Depends on: G3 (one branch).
- Commit: `gitops: the runner's network git ignores the checkout's transport keys (#6464)`
- Reviewer tier: opus (the push token).

### G5: a filter or merge driver the runner would drop refuses the run
- Acceptance: after the checkout and before the agent, a config naming a filter (other than git-lfs's), a merge driver or a textconv command ends the run as `failure.ConfigInvalid`, with one line naming the key. Such a key written later refuses the git call that meets it, naming the key. Nothing is dropped silently (R1).
- Files: `internal/runner/runner.go`, `internal/gitops/harden.go`, `internal/gitops/harden_test.go`, `internal/runner/harden_test.go`.
- Tests: `TestRunRefusesAForeignMergeDriverAtBootstrap`, `TestRunRefusesAForeignFilterAtBootstrap`, `TestHardenedGitRefusesALateMergeDriver` (new).
- Command: `go test ./internal/gitops/ ./internal/runner/ -run 'Harden|Refuses' -count=1`
- Red step: a merge driver is unset silently and the run goes on.
- Depends on: G4 (one branch).
- Commit: `runner: refuse a run whose git config names a driver Fugaro drops (#6464)`
- Reviewer tier: opus.

### G6: the runner's tools come from paths the agent cannot write (its own pull request)
- Acceptance: the first step reads, from a built job image, where `claude` sits (U1). At start the runner resolves `unshare`, `mise` and `claude` from PATH with every directory under `HOME` or the checkout removed. A missing tool refuses the run, naming it (R3).
- Files: `internal/fence/fence.go`, `internal/runner/provision.go`, `internal/agent/agent.go`, `internal/runner/toolpath.go` (new), `internal/runner/toolpath_test.go` (new).
- Tests: `TestRunnerToolsSkipAgentWritableDirs`, `TestMissingToolRefusesTheRun`; `go test ./internal/fence/` (must pass).
- Command: `go test ./internal/runner/ ./internal/fence/ ./internal/agent/ -run 'Tool|Fence|Probe' -count=1`
- Red step: a planted `unshare` under `HOME` is the one used.
- Depends on: none.
- Commit: `runner: resolve its own tools outside the agent's reach (#6464)`
- Reviewer tier: opus, with an independent review.

### G7: SECURITY.md, the full package run and the last review
- Acceptance: SECURITY.md's sentence on the runner's git says what the fence now holds, the website mirror is regenerated, and the full `internal/gitops` and `internal/runner` suites pass. An independent review (`fugaro review --pr 6457`) finds no open security finding before merge.
- Files: `SECURITY.md`, `website/content/security.md` (generated), `docs/releases/vX.Y.Z.md`.
- Tests: `go test ./internal/cli/ -run Docs`; `npm run check` in `website/`.
- Command: `go test -race -timeout 40m ./internal/gitops/... ./internal/runner/...`
- Red step: the docs test fails until the mirror is regenerated.
- Depends on: G5 (one branch); G6 (the sentence covers the tools).
- Commit: `security: the runner's git no longer obeys the agent's config (#6464)`
- Reviewer tier: opus, with an independent review (`.claude/rules/credentials-service.md`).

### G8: Check 1600, its steps and script
- Acceptance: `docs/gcp-live-checklist.md` gains Check 1600, and `scripts/live-checks/check1600.sh` has a `--dry-run` that calls nothing and a refusal in a coding agent's session. Arm 1 is a sandbox run whose brief plants a `core.fsmonitor` command and a proxy key in the checkout's config: its push lands on the real host and the planted command never runs. Arm 2 plants a merge driver: the run ends naming the key.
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
  - K2, K3 and K5 on K1 (the field and its rows);
  - K4 on K3 and K2 (the resolved values its tests read);
  - K6 on K4 (documents the behaviour);
  - G1 → G2 → G3 → G4 → G5 → G7 (one branch: follow-up runs on one pull request cannot run side by side, D4925);
  - G7 on G6 (SECURITY.md describes both).
- Nothing was broken. The plan's width comes from its two independent modules, from G6 as its own pull request, and from G8.

The gain, as `fugaro plan graph` reads it: no edge broken. The critical path is G1 → G2 → G3 → G4 → G5 → G7.

### Levels

| Level | Tasks |
| --- | --- |
| 0 | K1, G1, G6, G8 |
| 1 | K2, K3, G2 |
| 2 | K4, K5, G3 |
| 3 | K6, G4 |
| 4 | G5 |
| 5 | G7 |

### Shared files

| File | Tasks (in order) |
| --- | --- |
| `internal/config/craft.go` | K1 → K2 |
| `internal/gitops/harden.go`, `internal/gitops/harden_test.go` | G1 → G2 → G4 → G5 (one branch) |
| `internal/runner/runner.go` | K4, G5: two pull requests in different levels; the second merges `main` first |
| `docs/releases/vX.Y.Z.md` | K6, G1, G7: each adds its own lines |

No level holds two writers of one file.

### Contract changes anticipated

None: the plan has no contract.

## Checks the plan takes

- **Check 1600** (owner-run, G8): the fence holds on a real job image. Arm 1: a planted fsmonitor command and proxy key do nothing, and the push lands. Arm 2: a planted merge driver ends the run naming the key.

Numbers 1601–1609 stay reserved.

## After-deploy steps

None beyond `fugaro update`. The craft key is new and unset until the owner sets it, and the git hardening ships in the job image.

## Considered and declined

- Clamping a stage's limit to its model's maximum, with no key: it does not answer D4921's starvation.
- A tighten-only policy key for the craft limit (D4923), and a repository's role tightening capping a craft's value (D4924).
- #6432 (D4927).
