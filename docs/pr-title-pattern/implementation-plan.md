# Implementation plan: git.pr.title_pattern (#6151)

Builds `spec.md` as amended by `reconciliation.md`.

**Status: nothing is implemented; no task is approved, and each needs the owner's explicit go.** Answers that shaped the plan:
- D4900: only titles Fugaro writes are checked (open, placeholder swap, finalize's opening case); a follow-up leaves the title alone (T3, T4).
- D4901 (not the recommendation): with no pattern, today's behaviour; a prefix on its own changes nothing, and validate warns that it does nothing (the warning is my addition, not the owner's) (T2).
- D4902: the prefix check matches the pattern against the prefix followed by `Example title` (T2).
- D4903 (not the recommendation): a project layer's pattern is enforced and never shown to the agent; a repository's own pattern is shown (T4).
- R1–R8: matched before `[DRAFT] `; match → prefix → match → clip; no stripping; a title that still fails changes neither outcome nor draft state and gets one report note and one status line; the two non-run openers are out; all three title sources; the prompt line; the length, character and quoting limits (T2, T3, T4).

## Conventions

- `CLAUDE.md`, `.claude/rules/tests.md`. Neither `internal/config` nor `internal/runner` is opted in to test labels (`docs/test-labels/map.json` lists `internal/cli` only).
- A test name below that is not in the code today is a new test. Hermetic tests only, no secret-shaped literal; sample tickets are `ACME-1234`-shaped, as in the spec.
- Messages are one short line, under about 140 characters once filled, with no decision number or internal name.
- **Always:** run the named tests, plus `go build ./... && gofmt -l . && go vet ./...`, and `go test ./internal/cli/ -run Docs` when a doc changes. **Ask first:** a new dependency; any change to a `--json` or run-record field. **Never:** a `.github/workflows` edit, a live cloud action by an agent, a `*Since` launch gate for the new keys (F13), a confirmation prompt.
- The new fields carry `json:",omitempty"` so an absent key leaves `Config.SHA256` unchanged (F7).
- The decoupling pass is on (`planning.decoupling: true`); the repository's rigor is `pro` with no area rules.

## Global constraints and review focus

- A repository with neither key resolves to the same `Config.SHA256` as today (T1's `TestTitleKeysAbsentKeepTheHash`).
- No key, no change: with no pattern, every title the runner writes is byte for byte what it writes today, prefix or not (T3's `TestTitleRuleAbsentChangesNothing`).
- A bad pattern or prefix never reaches title enforcement: the runner's bootstrap runs the same validators and refuses it like any invalid key (F16; T2's `TestLayerTitleRuleRefused` covers the validator that bootstrap calls).
- The prefix survives the 200-rune clip (T3's `TestTitleRulePrefixSurvivesTheClip`).
- A follow-up on an existing pull request sends no title; one with no pull request to resume (`noPRResume`) opens one under the rule (T3's `TestTitleRuleFollowUpSendsNoTitle`, `TestTitleRuleFollowUpWithNoPRApplies`).
- The report note and status line name the key and never quote the pattern (T3's `TestTitleRuleNoteNamesTheKey`).
- No project layer text reaches any prompt: neither its pattern nor its prefix (T4's `TestTitlePatternFromTheLayerIsNotInThePrompt`, `TestTitlePrefixFromTheLayerIsNotInThePrompt`).

## Slices and tasks

One slice: the keys are inert until T3, and each task ships alone without harm.

### T1: the two keys
- Acceptance: `git.pr.title_pattern` and `git.pr.title_fallback_prefix` decode from `fugaro.yaml` and from the project layer's `defaults.git.pr`, resolve with the repository's value winning, appear in the schemas, the settings registry and `docs/repo-settings.md`, and leave the hash of a file without them unchanged. `PRSettings.TitleRule()` returns the compiled pattern (nil with no pattern) or the compile error.
- Files: `internal/config/config.go` (`PRSettings` fields and `TitleRule`), `internal/config/layer.go` (`LayerPR` fields), `internal/config/scope.go` (two rows, `InProject | InRepo`, `whyKept`), `internal/config/resolve_test.go`, `schemas/fugaro.schema.json`, `schemas/settings.schema.json`, `schemas/project-repos.schema.json`, `internal/settings/meta_git.go`, `internal/settings/meta_layer.go`, `internal/settings/registry.go` (rows as `git.pr.early_draft`'s), `docs/repo-settings.md` (the two keys, RE2 syntax named, F8).
- Size: eleven files, past the five-file guide on purpose. The schema and registry tests walk the struct, so a split would leave `main` red between the halves (F17). Every file past the first three is a mechanical row.
- Interfaces: produces the fields and `TitleRule()`, used by T2, T3 and T4.
- Tests: `TestTitleKeysResolveRepoOverLayer`, `TestTitleKeysAbsentKeepTheHash` (in `internal/config/resolve_test.go`), and the existing `TestScopeTableMatchesDocs`, `TestSchemaMatchesDecoder`, `TestRegistryCoversEveryConfigField`, `TestRegistryHasARowForEveryRealConfigField`, `go test ./schemas/`.
- Command: `go test ./internal/config/ -run 'TitleKeys|ScopeTableMatchesDocs|SchemaMatchesDecoder' -count=1 && go test ./internal/settings/ ./schemas/ -count=1 && go test ./internal/cli/ -run Docs -count=1`
- Red step: `TestTitleKeysResolveRepoOverLayer` fails on the unknown key until the fields exist.
- Depends on: none.
- Commit: `config: git.pr.title_pattern and title_fallback_prefix keys`
- Reviewer tier: standard.
- Also: the author records the answer to U1 (how the runner binary reaches a job image after `fugaro update`) in the pull request body.

### T2: checked when written
- Acceptance: `fugaro validate` and the layer publish (and so the runner's bootstrap, F16) refuse a pattern that does not compile (one line naming the key, without the compiler's fragment, R8), a prefix the pattern rejects when followed by `Example title` (D4902), and R8's limits: a pattern over 200 characters, a prefix over 64, a control character or line break in either, a prefix starting `[DRAFT]`, a prefix `scrubDescription` would change apart from trimming. The spec's `[NO TICKET] ` passes. A prefix with no pattern passes; R8's one warning line comes only when the repository's own file sets the prefix (D4901, through `CheckWarnings`, reading a new `RepoTitlePrefixSet` flag set at resolve time as `RepoGitAuthorSet` is). Each message is one line under about 140 characters.
- Files: `internal/config/prtitle.go` (new: `titleRuleProblems`, `titleRuleWarnings`), `internal/config/prtitle_test.go` (new), `internal/config/validate.go` (the calls in `Validate` and `CheckWarnings`), `internal/config/layer.go` (the call in `validateLayer`), `internal/config/config.go` and `internal/config/resolve.go` (`RepoTitlePrefixSet`).
- Interfaces: consumes T1's fields and `TitleRule()`.
- Tests: `TestTitleRuleBadPatternRefused`, `TestTitleRulePrefixMustMatch`, `TestTitleRulePrefixNeedsSampleText` (the `^\[NO TICKET\] \S` case passes), `TestTitleRuleLimits` (table: lengths, control characters, `[DRAFT]`, a scrubbed marker), `TestTitleRuleSpecExamplePasses`, `TestTitleRulePrefixAloneWarns`, `TestTitleRuleLayerPrefixAloneIsSilent`, `TestLayerTitleRuleRefused`.
- Command: `go test ./internal/config/ -run 'TitleRule|LayerTitleRule' -count=1`
- Red step: `TestTitleRuleBadPatternRefused` finds no problem until the check exists.
- Depends on: T1 (it reads the fields and `TitleRule`; and both write `internal/config/layer.go` and `internal/config/config.go`).
- Commit: `config: validate git.pr.title_pattern and its fallback prefix`
- Reviewer tier: standard.

### T3: the runner enforces it
- Acceptance: every title `prText` and `earlyPRText` return goes through `applyTitleRule` in R2's order: kept when it matches, prefixed when not, opened as written when it still fails. Whether the last title sent matched is held in the run's memory, set at the three send sites and worked out for the swap before finalize's status section is built (R4); when it did not, the report and the status section each get R4's line, and neither outcome nor draft state changes. The rule applies to pr.md, `titleLine` and the `Fugaro run` fallback alike (R6), before `DraftTitle` (R1). A follow-up on an existing pull request sends no title (D4900); one with no pull request to resume opens one under the rule (F3). With no pattern nothing changes.
- Files: `internal/runner/prtitle.go` (new: `applyTitleRule`), `internal/runner/prtitle_test.go` (new, `package runner_test`, on the harness in `runner_test.go`), `internal/runner/runner.go` (`prText`, the report note in the notes list), `internal/runner/prflow.go` (`earlyPRText`, the status-section line).
- Interfaces: consumes T1's fields and `TitleRule()`.
- Tests: `TestTitleRuleKeepsAMatch`, `TestTitleRulePrefixesAMiss`, `TestTitleRuleStillFailingIsANote`, `TestTitleRuleNoteNamesTheKey`, `TestTitleRuleLastWriteWins` (a placeholder that missed, then a pr.md title that matches: no note in the report or the status section), `TestTitleRuleAbsentChangesNothing`, `TestTitleRulePrefixSurvivesTheClip`, `TestTitleRuleFallbackTitles`, `TestTitleRuleBeforeDraftMarker`, `TestTitleRuleFollowUpSendsNoTitle`, `TestTitleRuleFollowUpWithNoPRApplies` (in the runner's own harness, `internal/runner/runner_test.go`, against the fake provider).
- Command: `go test ./internal/runner/ -run 'TitleRule' -count=1`
- Red step: `TestTitleRulePrefixesAMiss` sees the bare title until `applyTitleRule` is wired.
- Depends on: T1 (it reads the fields and `TitleRule`).
- Commit: `runner: hold pull request titles to git.pr.title_pattern`
- Reviewer tier: standard.

### T4: the agent is told a repository's pattern
- Acceptance: when `git.pr.title_pattern` comes from the repository's own `fugaro.yaml` (`res.SourceOf("git.pr.title_pattern") == config.SourceRepo`, the `projectFollowup` test), the implementing agent's system prompt carries one line beside the pr.md line, with the pattern Go-quoted, and the prefix only when it also comes from the repository (R7). A pattern from the project layer is never in any prompt (D4903). A follow-up's prompt carries no such line (R7).
- Files: `internal/runner/prompts.go` (`PromptData` fields, the line), `internal/runner/prompts_test.go`, `internal/runner/runner.go` (record the source at bootstrap beside `projectFollowup`; fill `systemPromptData`).
- Interfaces: consumes T1's fields.
- Tests: `TestTitlePatternFromTheRepoIsInThePrompt`, `TestTitlePatternFromTheLayerIsNotInThePrompt`, `TestTitlePrefixFromTheLayerIsNotInThePrompt` (repository pattern, layer prefix), `TestTitlePatternNotInAFollowUpPrompt`.
- Command: `go test ./internal/runner/ -run 'TitlePattern|TitlePrefix' -count=1`
- Red step: `TestTitlePatternFromTheRepoIsInThePrompt` finds no line until it is added.
- Depends on: T1 (the fields); T3 (one file: `internal/runner/runner.go`).
- Commit: `runner: tell the agent the repository's title pattern`
- Reviewer tier: opus, with a mandatory independent review: it changes an agent prompt.

## Parallel execution

### The dependencies broken and kept

- **None broken.** The pass is on and was run on every edge. T2, T3 and T4 need only T1's interface (two fields and `TitleRule()`), but a contract holding that interface would be nearly all of T1, which is a loss.
- **Kept:** T2 on T1 (interface, and two files: `internal/config/layer.go`, `internal/config/config.go`); T3 on T1 (interface; the contract would be T1); T4 on T1 (the same); T4 on T3 (one file: `internal/runner/runner.go`).

`fugaro plan graph` reads four tasks, four edges, nothing broken, and a critical path of T1 → T3 → T4 (weight 4).

### Levels

| Level | Tasks |
| --- | --- |
| 0 | T1 |
| 1 | T2, T3 |
| 2 | T4 |

Critical path: T1 → T3 → T4. T4 waits on T3 for one shared file only.

### Shared files

| File | Tasks (in order) |
| --- | --- |
| `internal/config/layer.go` | T1 → T2 |
| `internal/config/config.go` | T1 → T2 |
| `internal/runner/runner.go` | T3 → T4 |

No other file is written by two tasks.

### Contract changes anticipated

None: there is no contract.

## Checks the plan takes

- **Check 1580** (owner-run): on a test repository, set `git.pr.title_pattern: '^\[(ACME-\d+|NO TICKET)\] '` and `title_fallback_prefix: '[NO TICKET] '` in its `fugaro.yaml`, and launch one run whose brief names no ticket. Its pull request opens titled `[NO TICKET] …`. Then launch one whose brief names `ACME-1234`: its title starts `[ACME-1234] ` with no prefix added. No agent runs any step of it.

## After-deploy steps

None. The keys are opt-in, `fugaro update` has nothing to migrate, and the release's `### For operators` stays "run `fugaro update`".

## Considered and declined

- A `*Since` launch gate for the keys (F13): an old reader refuses loudly, and CLAUDE.md allows a gate only against silent misbehaviour.
- Runner-side checks of the pattern and prefix: bootstrap already runs the validators (F16).
- Keeping the title check's result in the run record: it would be a new wire field for a note (R4).
- Enforcing on follow-ups (D4900), always prepending a prefix with no pattern (D4901), showing a layer pattern to the agent (D4903).
- The workspace state and credentials-service pull requests (R5).
