# Preflight Commands Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** A coding run executes the project's and the repository's preflight commands before its first agent stage, and ends there if one fails.

**Architecture:** `internal/config` decodes a repository list (`workflows.<name>.commands.preflight`) and a project list (top-level `preflight` in the project layer) and joins them in one function. `internal/runner` runs that union between the egress listener and the first stage. A failure is an `endClass` error with a new class, `preflight_failed`.

**Tech Stack:** Go (version in `go.mod`), JSON Schema. No new dependency.

**Spec:** [spec.md](spec.md)

## Global Constraints

- `fugaro.yaml` version 2 only; each item is one non-empty string, run as its own `sh -c`.
- Project commands first, then the workflow's; an exact repeat runs once; a repository can add and never remove.
- 5 minutes for the whole list, a constant, never past the finalize reserve.
- No launch gate, skip flag, timeout setting or prompt.
- Every item runs with the workflow's environment and `childFence()`; all printed text is redacted.
- Existing configs keep their `ConfigSHA256`.
- `CLAUDE.md` applies: hermetic tests, targeted runs, comments say why, no workflow edits, `git add <paths>`. A new test file in `internal/cli` carries `//fugaro:labels`.
- Run a step's test commands in parallel, one per package; `internal/cli` is slow, so split its `-run` filters too.
- Before each commit: `go build ./... && gofmt -l . && go vet ./...` (`gofmt` prints nothing).

## Review Focus

Each has its test in Task 4.

1. A command leaves a background process holding stdout (`sleep 60 &`): the run goes on, without waiting for it.
2. A command reads stdin (`cat`): it gets end of file and does not hang.
3. A command commits or switches branch: the branch, `HEAD` and index are put back.
4. A command fails with no output: the message ends at the exit code, with no trailing colon.
5. An item spans several lines, or prints a very long last line: the message stays one short line.

## Files

| File | Change |
| --- | --- |
| `internal/config/preflight.go` (new) | `PreflightCommand`, `(*Config).Preflight` |
| `internal/config/{config,commands,layer,scope}.go` | the two keys: decode, version rule, scope, executable list |
| `internal/settings/{meta_workflows,registry}.go`, `internal/cli/{settings_set,settings_write}.go` | the repository key in the settings registry |
| `internal/cli/{config_publish,run_layer}.go` | the publish guard; the launch's key classification |
| `internal/failure/failure.go`, `internal/stalled/decide.go` | the class |
| `internal/runner/preflight.go` (new), `runner.go`, `cachewarm.go` | the step, its call, the shared undo |
| `schemas/{fugaro,project-repos,result,run-summary}.schema.json` | keys and class |

---

### Task 1: The repository key

**Files:**
- Modify: `internal/config/config.go` (`Commands`), `internal/config/commands.go`, `internal/config/scope.go`, `internal/settings/meta_workflows.go`, `internal/settings/registry.go`, `internal/cli/settings_set.go`, `internal/cli/settings_write.go`, `internal/cli/config_publish.go` (`executableKeyValues`), `internal/cli/run_layer.go`, `schemas/fugaro.schema.json`, `docs/repo-settings.md` (scope table and executable-keys list)
- Test: `internal/config/commands_test.go`, `internal/config/scope_test.go`, `internal/cli/workflow_test.go`

**Interfaces:**
- Produces: `Commands.Preflight []string` with tags `yaml:"preflight" json:"Preflight,omitempty"`. `omitempty` keeps existing config hashes.

- [ ] **Step 1: Write the failing tests**

| Test | Asserts |
| --- | --- |
| `TestPreflightDecodesAsItems` | version 2, `preflight: [java -version, "a b"]` gives `[]string{"java -version", "a b"}`, not a joined string; `[]` and an absent key give length 0 |
| `TestPreflightNeedsVersion2` | in a version-1 file both a string and a list are refused, path `workflows.default.commands.preflight`, message `needs version: 2` |
| `TestPreflightRefusesBadItems` | version 2: a plain string, and a list with `"  "`, are each refused |
| `TestPreflightRefusedInProfile` | `ParseProjectRepos` with `profiles.p.commands.preflight` returns a problem at that path |
| `TestConfigHashUnchangedWithoutPreflight` | the JSON of a `Commands{}` does not contain `Preflight` |
| `TestSettingsSetRepoPreflightNeedsExecutableChanges` | writing the key with `settings set --layer repo` is refused without `--executable-changes` and written as a list with it |

- [ ] **Step 2: Run them and see them fail**

Run: `go test ./internal/config/ -run 'Preflight' -count=1` and `go test ./internal/cli/ -run 'RepoPreflight' -count=1`
Expected: FAIL, unknown field `preflight`.

- [ ] **Step 3: Implement**

- Add `preflight` to `commandsKeys` and `commandKeys`, and a `commandValue` to `commandsWire`. Copy its items to `Commands.Preflight`; never pass them to `joinCommand`.
- In `commandShapeProblems`, refuse the key at any shape below version 2.
- `Scopes` row: `{Key: "workflows.*.commands.preflight", In: InRepo, Why: "a repository's list replaces its profile's, so a profile's checks could be dropped; the project's own list is the top-level preflight"}`.
- Add the key to `ExecutableKeys`, which is what gates a repository write. Give it a case in `executableKeyValues` (`%q` of the list) and an entry in `layerAnnounceKeys`.
- Add it to the settings registry, `settingsGenericKeys` and `settingsCommandKeys`, beside `lint`. Add no `layer.profiles.*` row.
- `schemas/fugaro.schema.json`: `preflight` in `commandsV2` only, `$ref: #/$defs/commandListOptional`.

- [ ] **Step 4: Run the tests and the guards that enumerate these lists**

Run together: `go test ./internal/config/ ./internal/settings/ ./schemas/ -count=1` and `go test ./internal/cli/ -run 'Preflight|Executable|Settings|Docs' -count=1`
Expected: PASS. A guard that pins a count or list of keys is updated to include this one.

- [ ] **Step 5: Commit**: `feat(config): commands.preflight in a repository`

### Task 2: The project key and the union

**Files:**
- Create: `internal/config/preflight.go`, `internal/config/preflight_test.go`
- Modify: `internal/config/layer.go` (`ProjectRepos`, `layerTopKeys`, `validateLayer`), `internal/cli/config_publish.go` (`executableChanges`, `executableChangesBanner`), `schemas/project-repos.schema.json`, `docs/repo-settings.md` (§6 and §8)
- Test: also `internal/cli/config_publish_executable_test.go`

**Interfaces:**
- Consumes: `Commands.Preflight` (Task 1); `Config.Layer`, which `Resolve` sets only when the layer applies.
- Produces:

```go
// Source is SourceProject ("project") or SourceRepo ("repo").
type PreflightCommand struct{ Source, Run string }

func (c *Config) Preflight(w Workflow) []PreflightCommand
```

- [ ] **Step 1: Write the failing tests**

`TestPreflightUnion`, a table over project list, repository list and result:

| Project | Repository | Result |
| --- | --- | --- |
| `a, b` | `c` | `project a, project b, repo c` |
| `a, b` | `b, c` | `project a, project b, repo c` |
| `a, a` | none | `project a` |
| `a` | `[]` | `project a` |
| none | `c` | `repo c` |
| no layer | none | empty |

| Test | Asserts |
| --- | --- |
| `TestPreflightLayerKey` | `ParseProjectRepos` reads a top-level `preflight: [git lfs version]`; a string, a `"  "` item and `defaults.preflight` are each refused at their own path |
| `TestExecutableChangesProjectPreflight` | none to `["a"]` gives exactly one line, `project: preflight: [] -> ["a"]`; a reorder is a change; the same list is none |
| `TestManagedPublishRefusesProjectPreflightChange` | the managed gate (`config_publish_managed.go`) refuses the change, `--executable-changes` or not |

- [ ] **Step 2: Run them and see them fail**

Run: `go test ./internal/config/ -run Preflight -count=1` and `go test ./internal/cli/ -run ProjectPreflight -count=1`
Expected: FAIL, `Preflight` undefined and "is not a project layer key".

- [ ] **Step 3: Implement**

- `ProjectRepos.Preflight []string` with tag `yaml:"preflight"`; its comment says why it is not under `defaults:`. A layer of either version takes the list.
- `executableChanges` appends the project line after the profile lines, with `%q` of each list. Nil and empty are equal.
- The banner says "in every repository that takes the profile", which is wrong for this key. Change it to `=== EXECUTABLE CHANGES: these run as shell in every repository they apply to ===`, with its tests and docs.
- Schema: top-level `preflight`, an array of strings with at least one non-space character.

- [ ] **Step 4: Run the tests**

Run: `go test ./internal/config/ ./schemas/ -count=1` and `go test ./internal/cli/ -run 'Preflight|Executable|Publish|Docs' -count=1`
Expected: PASS.

- [ ] **Step 5: Commit**: `feat(config): a project preflight list, joined to the repository's`

### Task 3: The failure class

**Files:**
- Modify: `internal/failure/failure.go`, `internal/stalled/decide.go` (`needsAPerson`), `schemas/result.schema.json`, `schemas/run-summary.schema.json`, `docs/failure-classes/design.md` (the §3 table and its live counts)
- Test: `internal/failure/failure_test.go`, `internal/stalled/decide_test.go`

**Interfaces:**
- Produces: `failure.PreflightFailed Class = "preflight_failed"`, with `{Kind: KindInfra, Retryable: true, NeedsOwner: true}`, listed after `ConfigInvalid`.

- [ ] **Step 1: Write the failing tests**: a `TestDecideTable` row where one run with `failure.PreflightFailed` gives `Decision{Kind: Stop, Reason: ReasonNeedsAPerson, Class: failure.PreflightFailed}`, and `TestPreflightFailedProperties` for the properties above.
- [ ] **Step 2: Run** `go test ./internal/failure/ ./internal/stalled/ -count=1`. Expected: FAIL, `PreflightFailed` undefined.
- [ ] **Step 3: Implement.** "Twenty-five" becomes "twenty-six" where it states today's vocabulary; a dated decision keeps its number.
- [ ] **Step 4: Run** `go test ./internal/failure/ ./internal/stalled/ ./internal/runview/ ./schemas/ -count=1` and `go test ./internal/cli/ -run 'Docs|Stalled|Class' -count=1`. Expected: PASS.
- [ ] **Step 5: Commit**: `feat(failure): the preflight_failed class`

### Task 4: Run the preflight

**Files:**
- Create: `internal/runner/preflight.go`, `internal/runner/preflight_test.go`
- Modify: `internal/runner/runner.go` (`Run`), `internal/runner/cachewarm.go`

**Interfaces:**
- Consumes: `(*config.Config).Preflight` (Task 2), `failure.PreflightFailed` (Task 3); existing `codingRun`, `stageVars`, `childFence`, `budget.StepDeadline`, `haltedErr`, `probeLastLine`, `endClass`, `repo.CheckConfig`.
- Produces:

```go
var preflightTimeout = 5 * time.Minute // a var so a test can shorten it

func (r *run) preflight(ctx context.Context) error
```

- [ ] **Step 1: Write the failing tests**, on `newHarnessFiles` and the `step` helpers. "Stops" means: no agent step ran, nothing was pushed, no pull request, status `infra_error`, outcome `none`, class `preflight_failed`.

| Test | Asserts |
| --- | --- |
| `TestPreflightPassesThenStarts` | both lists ran, project first, before the first agent step |
| `TestPreflightStopsAtFirstFailure` | `true`, `echo no daemon; exit 3`, `touch ran`: stops; `ran` is absent; reason is `repo preflight failed: "echo no daemon; exit 3" exited 3: no daemon` |
| `TestPreflightProjectFailureNamesProject` | reason starts `project preflight failed: ` |
| `TestPreflightLayerNotApplied` | a layer for another project adds nothing |
| `TestPreflightTimeout` | limit 1s, `sleep 30`: stops within 10s; reason is `repo preflight failed: "sleep 30" timed out after 1s` |
| `TestPreflightLimitIsShared` | limit 3s, `sleep 2` twice: the second times out |
| `TestPreflightCancelled` | a cancel during a command ends `cancelled`, not `preflight_failed` |
| `TestPreflightHalted` | a halt recorded during a command ends `halted` with the halt's class |
| `TestPreflightRunsInFollowUp`, `TestPreflightSkippedInReview` | it runs in the first and not in the second |
| `TestPreflightLeavesCheckoutAsItWas` | edit, `git add`, new file, commit and `git switch -c x`: branch, `HEAD`, index and `git status --porcelain` are unchanged, on success and on failure |
| `TestPreflightRedactsSecrets` | a failing command that echoes a declared secret: its value is in neither the reason nor the log |
| `TestPreflightBadGitConfigStops` | a command that writes a config key `CheckConfig` refuses ends the run before the first agent step |
| `TestPreflightBackgroundProcess` | `sleep 60 &` passes and the first step starts within 10s |
| `TestPreflightStdinIsEmpty` | `cat` passes |
| `TestPreflightSilentFailure` | `exit 4` gives a reason ending `exited 4` |
| `TestPreflightMessageIsOneLine` | a three-line item printing a 5000-character line gives a reason with no newline, at most 200 characters |

- [ ] **Step 2: Run** `go test ./internal/runner/ -run Preflight -count=1`. Expected: FAIL.
- [ ] **Step 3: Share the undo.** In `cachewarm.go`, move the reading of head, ref and untracked paths into `checkoutState(ctx) (head, ref string, untracked []string, err error)`. Rename `undoWarmChanges` to `undoChanges(ctx, what, head, ref string, before []string)`, where `what` replaces "cache warm" in its two log lines. Run `go test ./internal/runner/ -run Warm -count=1`. Expected: PASS, with no test edited.
- [ ] **Step 4: Implement `preflight`**
  - Return nil when `!r.codingRun()` or the union is empty.
  - One deadline for the list, from `r.budget.StepDeadline(preflightTimeout)`. When the reserve cut it, the reason says `cut at the finalize reserve`, not a timeout.
  - Per item: `procgroup.Run` with `sh -c`, `r.childFence()`, `r.stageVars(r.env, "preflight", "")` and a redacted `logtail`, as `runProbe` does. Log each item's pass or failure; on failure log the tail.
  - After the last item run, pass or fail: `undoChanges`, then `CheckConfig`.
  - A cancel or a halt wins over the command's own result.
  - The reason clips the command to 60 characters and the last line to 100, each through `safetext.OneLine` first.
  - Return `endClass{failure.PreflightFailed, err}`. A checkout state that cannot be read is a plain error.
- [ ] **Step 5: Call it in `Run`**, right after `startEgressListener`. Move the halt and cancel handling that follows `bootstrap` into one helper both calls use, so the two endings cannot drift. The preflight error carries no `bootstrap:` prefix.
- [ ] **Step 6: Run** `go test -race ./internal/runner/ -run 'Preflight|Warm|Bootstrap|Cancel|Halt|Egress' -count=1`. Expected: PASS. If `TestPreflightBackgroundProcess` or `TestPreflightStdinIsEmpty` fails on `procgroup`'s behaviour, fix it in `preflight.go`: every verify shares `procgroup`.
- [ ] **Step 7: Commit**: `feat(runner): run the preflight before the first stage`

### Task 5: Documentation

**Files:**
- Modify: `docs/repo-settings.md`, `docs/design/v1.md` (the run's steps), `plugin/skills/setup/SKILL.md`, the release notes and, for a new notes file, `website/data/release-summaries.yaml`
- Release notes: `docs/releases/v0.49.0.md` while `v0.49.0` has no tag, else the next version's file

- [ ] **Step 1: Write the text.** `docs/repo-settings.md` gets one short section with the spec's two examples and these facts: the union and its order; add, never remove; which runs; 5 minutes; list only what every run needs; no test suite, because a follow-up sent to fix those tests would be refused; `cd` and `export` do not carry over.
- [ ] **Step 2: The setup skill** gets two sentences: offer `commands.preflight` when the repository's build or tests need a service, a daemon or a secret, and keep each check to seconds.
- [ ] **Step 3: Release notes.** One user bullet. Under `### For operators`: run `fugaro update`; add either key only after every job image is rebuilt, because an older image refuses it at bootstrap, and the project key reaches every repository at once.
- [ ] **Step 4: Run together** `go test ./internal/cli/ -run Docs -count=1`, `go test ./plugin/... -count=1` and `npm run check` in `website/`. Expected: PASS.
- [ ] **Step 5: Commit**: `docs: preflight commands`

## Order

Tasks 1 and 3 are independent. Task 2 needs 1; Task 4 needs 2 and 3; Task 5 needs 4.

After Task 4, before merging: `go test -race -timeout 40m ./internal/runner/...`, once, because `Run`'s ending changed.

`docs/status.md` gets its row from whoever merges, not from a task.
