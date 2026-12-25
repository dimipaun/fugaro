# Reconciliation: git.pr.title_pattern

Checked against `main` at `e91588d60b`, 2026-12-22. Where this disagrees with [spec.md](spec.md), this wins.

Since 2026-12-24 ([pr-description](../pr-description/README.md)) one function, `prTitle` (`internal/runner/prflow.go`), applies the rule to every title the runner writes. `rawPRText`, `earlyPRText`, `prText` and `descDigest` below are gone.

One capability (two config keys, used by one runner path, checked by one validator): no capability map.

## Assumptions

- A1. "Opens or updates the pull request" means the runner's own title writes. The two other places Fugaro opens a pull request, the workspace state commit (`internal/cli/workspace_state.go`) and a person's action through the credentials service (`internal/credsvc/personact.go`), are not runs and are out of scope (R5).
- A2. The two keys are defaults: the repository's value replaces the project layer's whole, like `git.pr.labels`. Neither is a policy that only tightens.
- A3. "The run's report" is the notes in the run's result (the list that already carries the no-drafts note), and "the status section" is the pull request's Fugaro section (`gitprov.ReplaceStatusWith`).
- A4. A pattern is matched with Go's `regexp.MatchString` against the whole title: not anchored unless the pattern anchors itself.

## What the repository already has

| Spec concept | What the repository has |
| --- | --- |
| The run's title | `rawPRText` (`internal/runner/runner.go`): pr.md's first line, redacted, leading `#` and spaces stripped; else `titleLine` (`task.Spec.TitleLine`: the stored `--title`, else the brief's first line) |
| Where a title is written | `openDraftPR` (early draft, `earlyPRText`); the placeholder swap in the final status update (`prflow.go`, when `descDigest` still matches); finalize's default case (`prText`, or `earlyPRText` when a section follows) |
| `git.pr` keys | `config.PRSettings`, `config.LayerPR`, the `git.pr.*` rows of `config.Scopes`, `schemas/fugaro.schema.json`, `docs/repo-settings.md` |
| Checked when written | `config.Validate` (`fugaro validate`) and `validateLayer` (layer publish) |
| Telling the agent | the pr.md line in `internal/runner/prompts.go` |
| Saying so | the `notes` list in `runner.go` (the no-drafts note) and the status section lines in `prflow.go` |

## Findings

- **F1 Wrong (minor).** The spec says the fallback title is the brief's `# Task:` line. It is `task.Spec.TitleLine`: the stored `--title` first, else the brief's first line. When the agent's title is only forged markers, `earlyPRText` falls back to `Fugaro run <short ID>`. The rule applies to all three alike (R6).
- **F2 Exists.** Every title the runner writes goes through `prText` or `earlyPRText`, both built on `rawPRText`. That gives one place to apply the rule: in those two functions, before the `maxTitleRunes` clip. Only `earlyPRText` calls `scrubDescription`; `prText` does not.
- **F3 Gap.** A follow-up run on an existing pull request never writes the title (finalize's follow-up case sends only the draft state: "its title and description stay as people may have edited them"). A follow-up with no pull request to resume (`noPRResume`, `internal/runner/followup.go`) takes finalize's opening case and writes a title through `prText`/`earlyPRText`. An early PR at finalize is settled by number and the title is not sent again. The spec's "every time it opens or updates" needs a ruling → D4900.
- **F4 Gap.** The spec says nothing about `title_fallback_prefix` when no `title_pattern` is set → D4901.
- **F5 Gap.** "A fallback prefix that the pattern would not accept" is ambiguous: a pattern such as `^\[NO TICKET\] \S` never matches the bare prefix → D4902.
- **F6 Rule (hard question).** The spec puts the pattern into the agent's prompt from both layers. `config.LayerAgent`'s comments note that the layer file is writable by anyone who can write the runs bucket, which is why `config.Scopes` keeps some keys out of it. A layer string in the prompt is an injection channel → D4903.
- **F7 Rule.** `Config.SHA256` (`internal/config/resolve.go`) hashes the JSON encoding of the whole resolved config. New `PRSettings` fields without a `json:",omitempty"` tag would change every repository's hash and rebuild every derived image. `Git.Author` is the precedent. The new fields carry `yaml:"…,omitempty" json:"…,omitempty"`.
- **F8 Gap.** Go regexps are RE2: no lookaround, no backreferences. A pattern copied from a host's merge check may not compile. Validate and layer publish refuse it with the compile error, and `docs/repo-settings.md` says the syntax is RE2.
- **F9 Gap.** On a host with no drafts, `gitprov.DraftTitle` adds `[DRAFT] ` to a draft's title. Such a title never matches a `^`-anchored pattern → R1.
- **F10 Gap.** `maxTitleRunes` (200) clips the title. A prefix added after the clip could push it past the limit; a clip after the prefix keeps the prefix → R2.
- **F11 Gap.** A title that is partly right (`[ACME] Fix the poller`, the ticket number missing) gets the prefix in front: `[NO TICKET] [ACME] Fix the poller` → R3.
- **F12 Gap.** The spec says a title that still fails is "opened anyway" but not whether the run's outcome changes → R4.
- **F13 Rule.** `fugaro.yaml` is decoded with `KnownFields` (`internal/config/config.go`) and so is the layer (`internal/config/layer.go`). A runner or CLI older than the release refuses a file or layer that writes the new keys, loudly. By CLAUDE.md ("A writer never judges a reader's release"), no launch gate is added: an old reader refuses, it does not do the wrong thing silently. The layer case reaches further than a repository's: one layer write reaches every repository's runs until their images know the keys. Older layer keys were gated for that reason (the comments on `LayerAgent.WorkspaceBeat` and `ReviewStopFraction` name `workspaceBeatSince` and `stopFractionSince`), but `internal/cli` no longer has those gates. How long the gap lasts is U1.
- **F14 Exists.** The prompt line is in `internal/runner/prompts.go`, and a follow-up's `FollowUp` lines replace it. Changing an agent prompt puts the task under the security-reviewer tier.
- **F15 Exists.** `config.Resolution.SourceOf` gives the layer a resolved key came from, and the runner already holds it at bootstrap: `projectFollowup` (`internal/runner/followup.go`) reads `res.SourceOf("followup.trusted") != config.SourceRepo`. D4903 uses the same test on `git.pr.title_pattern`.
- **F16 Exists.** The runner runs the same validators at bootstrap: `ParseProjectRepos` (→ `validateLayer`) and `ResolveDefaultBranch` (→ `Validate`) in `internal/runner/runner.go`. A check added there refuses a bad pattern or prefix at bootstrap, for every repository of a layer that carries it, as for any invalid key. That also makes runner-side checks of the same values unnecessary. `Validate` runs on the merged config, so a layer pattern that rejects a repository's own prefix is refused at that repository's bootstrap, which the layer publish cannot see. That is accepted: the refusal names the key, and the repository's file or the layer is the fix.
- **F17 Exists.** The settings registry and two more schemas describe every `git.pr` key: `internal/settings/meta_git.go`, `meta_layer.go` and `registry.go` (as `git.pr.early_draft` is), `schemas/settings.schema.json` and `schemas/project-repos.schema.json`. `TestRegistryCoversEveryConfigField`, `TestRegistryHasARowForEveryRealConfigField` and `TestSchemaMatchesDecoder` fail on a struct field without them, so they are one change with the fields.
- **F18 Gap.** The published status section and the report quote the pattern, and the agent's prompt quotes a repository's pattern. Both keys are free text from a file (and the layer is writable with runs-bucket access). See R8.

## Decisions

| # | Question | Recommendation | Answer |
| --- | --- | --- | --- |
| D4900 | Does a follow-up run enforce the pattern on an existing title? (F3) | No: only titles Fugaro writes (open, placeholder swap, finalize's opening case). A person's title is left alone, and so is a PR opened before the pattern | **Only titles Fugaro writes.** 2026-12-22: a person's edit stands |
| D4901 | `title_fallback_prefix` with no `title_pattern`? (F4) | Validate refuses it | **Not the recommendation: today's behaviour.** 2026-12-22, owner: "not all projects need a title_pattern". With no pattern nothing is checked or prefixed, and a prefix on its own changes nothing. Validate prints one warning line saying so. The warning is my addition, not the owner's: it follows "a skip says its real cause" |
| D4902 | What does the prefix check test? (F5) | The pattern must match the prefix followed by a fixed sample title | **Prefix plus a sample title.** 2026-12-22. The sample is `Example title` |
| D4903 | Does a pattern from the project layer reach the agent's prompt? (F6) | Both layers, quoted and capped at 200 characters | **Not the recommendation: the layer enforces, the prompt never shows it.** 2026-12-22. A pattern from the repository's `fugaro.yaml` is shown to the agent; one from the project layer is enforced by the runner and never put in the prompt. Both keys stay `InProject | InRepo` |

## Resolutions (one defensible answer)

- **R1.** The pattern is matched against the title before `DraftTitle` adds `[DRAFT] `. A draft on a host with no drafts can fail the host's merge check while it is a draft. That does no harm, since a draft is not merged, and the marker is removed when the PR is made ready.
- **R2.** Order: (scrub, on `earlyPRText`'s path only) → match → prefix → match again → clip at `maxTitleRunes`. The clip cuts the end, so the prefix survives. A `$`-anchored or length-bound pattern that matched before the clip can fail after it: accepted, since a 200-rune title is already an outlier.
- **R3.** The prefix goes in front of the title as it is; nothing is stripped or rewritten. A title that still fails is opened as written (spec item 2).
- **R4.** A title that fails changes neither the outcome nor the draft state. The run adds one report note and one status-section line naming the pattern (the host's merge check is the gate). Whether the last title Fugaro sent matched is kept in the run's memory, not the run record. It is set where a title is sent (`openDraftPR`, the placeholder swap, finalize's opening case), never where one is only computed. The swap also happens on the stopped path (`runner.go`) and the refused path (`refused.go`): those stay silent on purpose, since their report already leads with why the run stopped, and the swap's title is worked out before finalize builds its status section. A person's later edit is not seen, and neither is a resume after a crash; both are accepted. Wording, the same in both places and naming the key, never the pattern: `the pull request title does not match git.pr.title_pattern; it was opened as written`.
- **R5.** `workspace_state.go` and `credsvc/personact.go` are out of scope (A1).
- **R6.** The rule applies to every runner title source: pr.md, `TitleLine`, and the `Fugaro run <short ID>` fallback.
- **R7.** A `fugaro.yaml` pattern goes into the prompt as one added line beside the pr.md line, the pattern as a Go-quoted string (`%q`). The prefix is named only when it too comes from the repository's own file: the two keys resolve separately, so a repository pattern with a layer prefix shows the pattern alone (D4903). A follow-up's prompt does not get it: that agent writes followup.md, not pr.md.
- **R8.** Validate and layer publish also refuse a pattern over 200 characters or a prefix over 64, a control character or line break in either, a prefix that starts with `[DRAFT]` (`gitprov.DraftPrefix`, which `DraftTitle` strips), and a prefix that `scrubDescription` would change apart from trimming its surrounding space (the prefix is added after the scrub; the spec's `[NO TICKET] ` passes). The length and character checks run first. A pattern that does not compile is refused as `git.pr.title_pattern is not a valid RE2 pattern`, without the compiler's fragment, so the line stays short and echoes no layer text. The runner runs the same check at bootstrap (F16), so it needs no copy. No published text quotes the pattern (R4). The D4901 warning reads `git.pr.title_fallback_prefix does nothing without git.pr.title_pattern`, and only when the repository's own file sets the prefix (a `RepoTitlePrefixSet` flag set at resolve time, as `RepoGitAuthorSet` is): a layer prefix over repositories with no pattern is the owner's case and stays silent.

## Open tensions and items

None.

## UNVERIFIED

- **U1.** How long after `fugaro update` a project's job images run a runner that knows the keys, since images rebuild eagerly only when the base changes, otherwise nightly. Until then a run on an older image refuses a config or layer that writes them (F13). T1's author checks how the runner binary reaches the job image and records the answer in the task's pull request; the owner rules if the gap turns out to last longer than a nightly rebuild.
