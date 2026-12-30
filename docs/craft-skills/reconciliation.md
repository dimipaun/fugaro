# Skills per craft: reconciliation

Checked against `origin/main` at `2137af0e6e` on 2026-12-30. **Where this disagrees with [spec.md](spec.md), this wins.**

One capability: no capability map.

## Assumptions

- A1. "The in-run reviews" are the stages `review_first`, `review` and `adversarial` of a run that also codes. A run that only reviews (`run.review`) is not one.
- A2. "The project's list" is the project layer's `defaults.agent.crafts.<craft>.skills`. The local config, the policy node and engines carry none.
- A3. A skill's name is the one Claude Code lists: `name`, or `plugin:name`.

## Spec concept, what the repository already has

| Spec concept | Already there |
| --- | --- |
| A stage's craft | `stageCraft` (`internal/runner/routing.go`) |
| One place every stage passes | The runner's stage call in `internal/runner/runner.go`, where `StrictMCPConfig` and `PluginDirs` are set |
| A key whose layers add up | `agent.levels.*.focus`: `tightenFocus` (`internal/config/tighten.go`) |
| A list in a comparable struct | `ModelList` (`internal/config/model_list.go`) |
| A stage's figures read off its stream | `agent.Relay` (`SubAgents`, `Repeats`) into `runstore.StageTiming` |
| A line in the pull request from the record | `readonlyFooter` (`internal/runner/readonly.go`), called by `withFixes` |
| Writing a list from the command line | `fugaro settings set KEY --add VALUE`; the `agent.` prefix is already in `settingsGenericPrefixes` |

## Findings

- **F1 (Gap).** `config.Craft` is one type shared by `fugaro.yaml`, the project layer, the local config (`localcfg.Config.Crafts`), the policy node (`projectpolicy.Policy.Crafts`) and engines, and many readers take any craft unequal to `config.Craft{}` as one that sets a model or access. A list on it could be accepted where it means nothing, or change model settings. Settled by D5520 and R1.
- **F2 (Exists).** The runner needs no per-stage wiring: one call where `PluginDirs` is set covers every craft (R3).
- **F3 (Gap).** That place tells coding stages from the rest by `SettingSources == nil && name != "plan"`. It does not name review-only, artifact and evaluate runs, which `layOutSkills` excludes separately. The same three must be excluded here.
- **F4 (Gap).** A rebase's conflict resolution runs as stage `implement` (`rebaseResolve`), so the coder's list reaches it. The spec names implement and fix only (R3).
- **F5 (Exists; settles most of U1).** Claude Code 2.1.358's `init` event has a `skills` list with repository skills by name and plugin skills as `plugin:name`, probed locally on 2026-12-29 with no model call. The base image pins 2.1.283.
- **F6 (Gap).** `init` also lists a skill marked `disable-model-invocation`, which the agent cannot load itself. It is not missing, and will never be loaded (R5).
- **F7 (Gap).** The relay counts a sub-agent's tool calls with the main session's. The spec's `loaded` means the main session, so the relay must read `parent_tool_use_id`.
- **F8 (Rule).** The retired-key drops re-decode a repository's tree (`decodeTree`), and `overlay` replaces a list whole. Joining the two lists therefore runs after the merge, as `tightenFocus` does.
- **F9 (Rule).** `config.Config.SHA256` marshals JSON. A field with no `omitempty` would move every repository's config hash.
- **F10 (Exists, amends the spec's rollout).** `upgradeToStamp` upgrades a cloud runner to the launching release. Only an older CLI and a credentials service not yet updated (`config.RepoOf` in `internal/credsvc/workflowsecrets.go`) refuse the key. The spec already says so.
- **F11 (Gap).** Nothing stops a reviewer from editing files: the brief says "Do not modify any files" and no in-run review is denied the edit tools. `/edge-review` fixes what it finds on its own change, so the added sentence is the only guard (R4, U2).
- **F12 (Rule).** The settings registry, its schema, the scope table and several documents are pinned row by row by tests. A new key moves them all in one pull request (`#6067` repaired `main` after one that did not).
- **F13 (Gap; from review).** `showValues` (`internal/cli/config_show.go`) and `troubleshootResolution` (`internal/cli/troubleshoot.go`) run `yaml.Marshal` on the resolved config. Under R1 neither would show the lists, and `config show` is where people are told to look.
- **F14 (Gap; from review).** `fix` resumes the implement session, and yields and retries resume too, each with its own relay and row. Read alone, every fix row would say the coder's skills went unused.
- **F15 (Gap; from review).** A repository's skill is read from the branch being worked on, so a pull request that edits a listed skill changes what its own in-run reviewer is told to follow. That is not new (those skills load today, and `agent.review: /name` runs one), but listing makes it an order. A published `project:` skill comes from the pinned set and cannot be changed that way. `SECURITY.md` says so (T4).

## Decisions

| # | Question | Recommendation | Answer (2026-12-30) |
| --- | --- | --- | --- |
| D5520 | Where do the lists live? | A block of its own, `agent.skills.<craft>`: `config.Craft` is shared (F1), so a list on it needs a refusal in each other reader | **Not the recommendation**: `agent.crafts.<craft>.skills`, as the spec has it. Why: everything about a craft in one place. R1 keeps the cost down |

## Resolutions (one defensible answer each)

- **R1. The list never travels inside a craft past the decode.** `config.Craft` gains `Skills SkillList`, tagged `yaml:"skills,omitempty" json:"-"`; `SkillList` is a string like `ModelList`, so `==` still works. The policy node's writer (`projectpolicy.DecodeStrict`) then refuses `skills` in its crafts and engines, and its readers skip it, with no new code. `decodeBytes` and `decodeTree` move the lists to `Agent.CraftSkills` and clear them from the crafts, so no reader of a craft ever sees one; `ParseProjectRepos` clears them after validation, as `clearLocalCraftKeys` does. The local config refuses `crafts.*.skills` and `engines.*.crafts.*.skills`, naming the project layer. `fugaro config show` and the troubleshoot bundle marshal the resolved config as YAML, so each adds the joined lists back under `agent.crafts.<craft>.skills` (F13).
- **R2. Validation.** An entry matches `^[A-Za-z0-9][A-Za-z0-9._-]{0,63}(:[A-Za-z0-9][A-Za-z0-9._-]{0,63})?$`. At most 10 in one file's list, and at most 10 after joining; the joined refusal names both files' counts. `merge-judge` and `test-selector` refuse the key: "is not read: this craft makes one narrow call". They have no scope row, as a craft's `effort` has none, and that sentence is given before the scope check in both files. Duplicates join to one, the project's place kept. The join starts from the layer's own tree, so a repository's `skills: []` adds nothing and removes nothing (F8). A joined list's source reads `repo` when the repository wrote one, as `focus` does.
- **R3. Where it applies.** Every stage whose craft has a list, where the session loads the checkout's own settings and the run is not a review-only, artifact or evaluate run. The artifact plan and triage are excluded. A rebase's conflict resolution is included: it is the coder writing code.
- **R4. The words.** Coder, appended to the system prompt: `Before anything else, load these skills with the Skill tool, unless this conversation already has them, and follow them: <names>. If one is not available, go on without it.` Reviewers, appended to the end of the prompt: the same sentence, then `Use them to review only: change no file, start no fix loop, and give your answer in the format asked for above, whatever a skill says.` Reviewer enforcement stays the prompt's, as for every review today.
- **R5. The record.** `StageTiming.Skills` (`skills`, omitted when the craft has no list) holds `listed`, `loaded` and `missing`. `missing` is a listed name absent from `init`'s `skills`. When `init` carries no such list, nothing is called missing: unknown is not absent. The stage row carries it; a retried attempt is a row of its own. **A skill loaded earlier in the same session counts as loaded** (F14): the runner keeps the loaded names by session ID. A listed skill neither loaded nor missing gets one log line, except in a session resumed from another process, whose earlier loads are unknown.
- **R6. The pull request's line** is built from the record's stage rows, one per craft and skill, through `withFixes`. The name is printed as it is: R2's pattern makes it safe, and `inlineText` would escape its underscores inside the code span. Text: `` Skill `edge-review` (senior-review) was not found; the stage ran without it. `` A follow-up run, which leaves the description alone, shows it only where `readonlyFooter` would.
- **R7. The console and mobile app** show nothing new. The field is additive.

## Open tensions and open items

None.

## UNVERIFIED

- **U1.** That Claude Code 2.1.283, the image's pin, lists `skills` in `init` as 2.1.358 does (F5). Settled by T2's fixture from the pinned version, and by Check 1840.
- **U2.** That `/edge-review` finishes inside a senior review and edits nothing (F11). It starts several agents and first runs `git fetch`, which may have no credential there. Settled by Check 1840.
- **U3.** What `/edge-review` adds to a review's cost and time. Read off Check 1840's record.
- **U4.** Check 1430 (a run uses a published skill) has not been run. The owner runs it before Check 1840.
