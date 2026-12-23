# Reconciliation: git.pr.title_pattern

Checked against `main` at `e91588d60b`, 2026-12-22. Where this disagrees with [spec.md](spec.md), this wins.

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
- **F2 Exists.** Every title the runner writes goes through `prText` or `earlyPRText`, both built on `rawPRText`. That gives one place to apply the rule: in those two functions, after `scrubDescription` and before the `maxTitleRunes` clip.
- **F3 Gap.** A follow-up run never writes the title (finalize's follow-up case sends only the draft state: "its title and description stay as people may have edited them"). An early PR at finalize is settled by number and the title is not sent again. The spec's "every time it opens or updates" needs a ruling → D4900.
- **F4 Gap.** The spec says nothing about `title_fallback_prefix` when no `title_pattern` is set → D4901.
- **F5 Gap.** "A fallback prefix that the pattern would not accept" is ambiguous: a pattern such as `^\[NO TICKET\] \S` never matches the bare prefix → D4902.
- **F6 Rule (hard question).** The spec puts the pattern into the agent's prompt from both layers. `config.LayerAgent`'s comments note that the layer file is writable by anyone who can write the runs bucket, which is why `config.Scopes` keeps some keys out of it. A layer string in the prompt is an injection channel → D4903.
- **F7 Rule.** `Config.SHA256` (`internal/config/resolve.go`) hashes the JSON encoding of the whole resolved config. New `PRSettings` fields without a `json:",omitempty"` tag would change every repository's hash and rebuild every derived image. `Git.Author` is the precedent. The new fields carry `yaml:"…,omitempty" json:"…,omitempty"`.
- **F8 Gap.** Go regexps are RE2: no lookaround, no backreferences. A pattern copied from a host's merge check may not compile. Validate and layer publish refuse it with the compile error, and `docs/repo-settings.md` says the syntax is RE2.
- **F9 Gap.** On a host with no drafts, `gitprov.DraftTitle` adds `[DRAFT] ` to a draft's title. Such a title never matches a `^`-anchored pattern → R1.
- **F10 Gap.** `maxTitleRunes` (200) clips the title. A prefix added after the clip could push it past the limit; a clip after the prefix keeps the prefix → R2.
- **F11 Gap.** A title that is partly right (`[ACME] Fix the poller`, the ticket number missing) gets the prefix in front: `[NO TICKET] [ACME] Fix the poller` → R3.
- **F12 Gap.** The spec says a title that still fails is "opened anyway" but not whether the run's outcome changes → R4.
- **F13 Rule.** `fugaro.yaml` is decoded with `KnownFields` (`internal/config/config.go`) and so is the layer (`internal/config/layer.go`). A runner or CLI older than the release refuses a file or layer that writes the new keys, loudly. By CLAUDE.md ("A writer never judges a reader's release"), no launch gate is added: an old reader refuses, it does not do the wrong thing silently. How long the gap lasts is U1.
- **F14 Exists.** The prompt line is in `internal/runner/prompts.go`, and a follow-up's `FollowUp` lines replace it. Changing an agent prompt puts the task under the security-reviewer tier.
- **F15 Exists.** `config.Resolution.SourceOf` gives the layer a resolved key came from. D4903 needs it in the runner; whether the runner has it is U2.

## Decisions

| # | Question | Recommendation | Answer |
| --- | --- | --- | --- |
| D4900 | Does a follow-up run enforce the pattern on an existing title? (F3) | No: only titles Fugaro writes (open, placeholder swap, finalize's opening case). A person's title is left alone, and so is a PR opened before the pattern | **Only titles Fugaro writes.** 2026-12-22: a person's edit stands |
| D4901 | `title_fallback_prefix` with no `title_pattern`? (F4) | Validate refuses it | **Not the recommendation: today's behaviour.** 2026-12-22, owner: "not all projects need a title_pattern". With no pattern nothing is checked or prefixed, and a prefix on its own changes nothing. Validate prints one warning line saying so (`(default)`: the warning follows "a skip says its real cause") |
| D4902 | What does the prefix check test? (F5) | The pattern must match the prefix followed by a fixed sample title | **Prefix plus a sample title.** 2026-12-22. The sample is `Example title` |
| D4903 | Does a pattern from the project layer reach the agent's prompt? (F6) | Both layers, quoted and capped at 200 characters | **Not the recommendation: the layer enforces, the prompt never shows it.** 2026-12-22. A pattern from the repository's `fugaro.yaml` is shown to the agent; one from the project layer is enforced by the runner and never put in the prompt. Both keys stay `InProject | InRepo` |

## Resolutions (one defensible answer)

- **R1.** The pattern is matched against the title before `DraftTitle` adds `[DRAFT] `. A draft on a host with no drafts can fail the host's merge check while it is a draft. That does no harm, since a draft is not merged, and the marker is removed when the PR is made ready.
- **R2.** Order: scrub → match → prefix → match again → clip at `maxTitleRunes`. The clip cuts the end, so the prefix survives.
- **R3.** The prefix goes in front of the title as it is; nothing is stripped or rewritten. A title that still fails is opened as written (spec item 2).
- **R4.** A title that fails changes neither the outcome nor the draft state. The run adds one report note and one status-section line, naming the pattern (the host's merge check is the gate).
- **R5.** `workspace_state.go` and `credsvc/personact.go` are out of scope (A1).
- **R6.** The rule applies to every runner title source: pr.md, `TitleLine`, and the `Fugaro run <short ID>` fallback.
- **R7.** A `fugaro.yaml` pattern goes into the prompt as one added line beside the pr.md line, the pattern in backticks and the prefix named. A follow-up's prompt does not get it (D4900: a follow-up writes no title).

## Open tensions and items

None.

## UNVERIFIED

- **U1.** How long after `fugaro update` a project's job images run a runner that knows the keys, since images rebuild eagerly only when the base changes, otherwise nightly. Until then a run on an older image refuses a config or layer that writes them (F13). T1's author checks how the runner binary reaches the job image and records the answer in the task's pull request; the owner rules if the gap turns out to last longer than a nightly rebuild.
- **U2.** Whether the runner holds the `Resolution` (or another record of where a key came from), which D4903 needs to tell a repository's pattern from the layer's. T3's author settles it. If it does not, the CLI writes the repository's own pattern into the task alongside the config.
