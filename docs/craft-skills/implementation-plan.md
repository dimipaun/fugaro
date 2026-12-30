# Skills per craft: implementation plan

It builds [spec.md](spec.md) as amended by [reconciliation.md](reconciliation.md).

**Status: nothing is implemented. No task is approved; each needs the owner's explicit go.** One answer shaped the plan: the lists stay in `agent.crafts.<craft>.skills` (D5520), so R1 keeps them out of every other reader of a craft.

## Conventions every part follows

- **Always**: the targeted test before the commit; CLAUDE.md's rules on additive wire fields, comments, short messages and labelled test files (`.claude/rules/tests.md`).
- **Ask first**: a new dependency; any change to what a craft's model, access or effort means.
- **Never**: a `.github/workflows` edit, a secret-shaped literal, a live cloud action by an agent, a confirmation prompt.

## Global constraints and review focus

- With no list anywhere, every prompt, every record and the config hash are byte-identical to before (T1, T3).
- At most 10 skills per craft; names only (R2, T1).
- Skills are not inherited between crafts (T1).
- A message a person reads is under 140 characters.
- Review focus: a list written on `coder` that reaches a reviewer; a list in a review-only run (F3); a stage retried or resumed that says the sentence twice (T3); a missing `init` list read as every skill missing (R5, T3); a sub-agent's Skill call counted as the stage's (F7, T2); a fix round recorded as not using what implement loaded (F14, T3); a repository's `[]` clearing the project's list (T1).

## Slices

1. **Reading** (T1, T2): inert. The key is read and nothing acts on it.
2. **Use** (T3): stages load the listed skills and record it.
3. **Guidance** (T4), then **the owner's check** (O1).

Slices 1 to 3 ship in one release: a key that is accepted and ignored must not ship alone.

## Tasks

### T1: the key
- Acceptance: `agent.crafts.<craft>.skills` is read from `fugaro.yaml` and the project layer, joined project first, validated by R2 and left in `Agent.CraftSkills`; no resolved craft carries it; `fugaro config show` and the troubleshoot bundle print the joined list (F13); the local config refuses it; `fugaro settings set agent.crafts.senior-review.skills --add edge-review` writes it, and so does the `layer.defaults.` spelling.
- Files:
  - behaviour: `internal/config/craft.go`, `internal/config/craft_skills.go` (new), `internal/config/craft_skills_test.go` (new), `internal/config/config.go` (`Agent`, `decodeBytes`), `internal/config/lifted_drop.go` (`decodeTree`), `internal/config/resolve.go`, `internal/config/layer.go`, `internal/config/validate.go`, `internal/localcfg/localcfg.go`, `internal/localcfg/craft_skills_test.go` (new), `internal/projectpolicy/crafts_test.go`, `internal/cli/config_show.go`, `internal/cli/craft_skills_show_test.go` (new), `internal/cli/troubleshoot.go`, `internal/cli/troubleshoot_test.go`;
  - forced by the tests that pin every key (F12): `internal/config/scope.go`, `internal/config/scope_test.go`, `internal/settings/registry.go`, `internal/settings/meta_agent.go`, `internal/settings/meta_layer.go`, `internal/settings/registry_new_rows_test.go`, `internal/cli/settings_set.go` (`settingsHintListKeys`), `internal/cli/testdata/writer_gaps.golden` (if its test asks), `internal/cli/docs_config_management_test.go`, `schemas/fugaro.schema.json`, `schemas/project-repos.schema.json`, `schemas/settings.schema.json`, `docs/repo-settings.md`, `docs/config-management/README.md`, `docs/config-management/reconciliation.md`, `docs/desktop-console/spec.md`, `docs/rigor-modes/reconciliation.md`.
  - More than five files: the second group cannot land apart, because each is red without the scope rows.
- Reuses: `ModelList` for `SkillList`; `tightenFocus` for joining after the merge; `eachCraft` for the local config's refusal; `clearLocalCraftKeys` for the layer; the `git.pr.labels` rows for a list key in both layers.
- Interfaces: produces `config.SkillList`, `Craft.Skills`, and `Agent.CraftSkills map[string][]string`, tagged `yaml:"-" json:"craft_skills,omitempty"`: the joined, validated list by craft name (`config.CraftCoder` and so on). A craft with no list has no key.
- Scope rows: `skills` on `coder`, `review`, `senior-review` and `security-review` is `InProject | InRepo`; `merge-judge` and `test-selector` get no scope and no registry row, like `effort`: they, and the local config's `crafts.*.skills` and `engines.*.crafts.*.skills`, go in `registryFieldExemptions` and in the scope test's own exemptions.
- `docs/repo-settings.md` says a list is "replaced whole, never appended" and that `[]` clears the wider one: both lines gain this key as the exception.
- Tests: `TestCraftSkillsJoin` (project first, duplicate once, one side only, neither, a repository's `[]` keeps the project's), `TestCraftSkillsNotInherited`, `TestCraftSkillsRefused` (bad name, 11 in one file, 11 joined, merge judge, test selector), `TestCraftSkillsLeaveTheCraftEmpty` (a file with only a list resolves to `Crafts{}`), `TestCraftSkillsHashUnchangedWithNone`, `TestLocalConfigRefusesCraftSkills` (crafts and engines), `TestPolicyRefusesCraftSkills` (`DecodeStrict` refuses, `Decode` skips; crafts and engines), `TestConfigShowPrintsJoinedCraftSkills`, `TestTroubleshootPrintsCraftSkills`.
- Command: `go test ./internal/config/ ./internal/localcfg/ ./internal/projectpolicy/ ./internal/settings/ ./schemas/ -run 'CraftSkills|Scope|Schema|Registry|Meta|Row' -count=1 && go test ./internal/cli/ -run 'Docs|CraftSkills|SettingsAddHint|SettingsRowsNeverWrite|WriterConformance' -count=1`
- Red step: `TestCraftSkillsJoin` fails: the strict decode refuses `skills`.
- Depends on: none.
- Commit: `craft-skills T1: agent.crafts.<craft>.skills (D5520)`
- Reviewer tier: standard.

### T2: the relay reads skills off the stream
- Acceptance: after a stage, `Relay.SkillsKnown`, `Relay.Skills` and `Relay.SkillsLoaded` say whether `init` listed skills, which, and which the main session loaded, in order and once each.
- Files: `internal/agent/relay.go`, `internal/agent/relay_test.go`, `internal/agent/testdata/stream-skills.jsonl` (new).
- Reuses: the `init` and `tool_use` arms of `Relay.line`.
- Interfaces: produces `SkillsKnown bool`, `Skills []string`, `SkillsLoaded []string` on `agent.Relay`. A Skill call is a `tool_use` named `Skill` whose input's `skill` is a string, in an event with no `parent_tool_use_id`.
- Fixture: the `init` line taken from the Claude Code version `images/base/Dockerfile` pins, run with a dummy key so no model is called (U1). If that version lists no `skills`, stop and report: R5 then needs the owner.
- Tests: `TestRelaySkills` (repository and plugin names, a repeated call, a sub-agent's call ignored, an `init` with no list leaves `SkillsKnown` false).
- Command: `go test ./internal/agent/ -run 'Relay' -count=1`
- Red step: `TestRelaySkills` fails to compile with no fields.
- Depends on: none.
- Commit: `craft-skills T2: the relay reads a stage's skills`
- Reviewer tier: standard.

### T3: stages load the skills and record it
- Acceptance: a stage whose craft has a list is told R4's words once; its row records R5's three lists; a missing skill is one warning in the log and R6's line in the pull request; the run still ends ready.
- Files: `internal/runner/craftskills.go` (new), `internal/runner/craftskills_test.go` (new), `internal/runner/runner.go`, `internal/runner/prflow.go` (`withFixes`), `internal/runstore/runstore.go`, `internal/runstore/runstore_test.go`, `schemas/result.schema.json`, `schemas/schemas_test.go`. More than five files: the record's field, its schema and their tests cannot land apart.
- Reuses: `stageCraft`; the `PluginDirs` condition in the stage call, with `layOutSkills`'s three run kinds (F3); `readonlyFooter` as the footer's pattern; `StageTiming.Repeats` for an optional stage field; the harness of `internal/runner/skills_e2e_test.go`; names printed as they are (R6).
- Interfaces: consumes `Agent.CraftSkills` (T1) and `SkillsKnown`, `Skills` and `SkillsLoaded` (T2). Produces `StageTiming.Skills *StageSkills`, tagged `json:"skills,omitempty"`, with `StageSkills{Listed, Loaded, Missing []string}` tagged `listed`, `loaded,omitempty` and `missing,omitempty`.
- Placement: the words are added to the attempt's own copy of the request, beside `PluginDirs`, so a retry or a resume never doubles them; the coder's go on `AppendSystemPrompt`, a reviewer's at the end of `Prompt`.
- Tests: `TestCraftSkillsReachTheirStage` (each of the four crafts gets its own list and no other's; triage and the artifact plan get none), `TestCraftSkillsKeepTheReviewCommandFirst` (`agent.review: /x` still leads), `TestCraftSkillsNotInAReviewRun`, `TestCraftSkillsRecorded` (loaded, missing, `init` with no list), `TestCraftSkillsLoadedOncePerSession` (implement loads, the resumed fix row still says loaded and logs nothing), `TestCraftSkillsMissingStillReady` (the footer's line, outcome `ready`), `TestCraftSkillsNoneChangesNothing` (prompts identical), `TestCraftSkillsOnceOnRetry`, `TestStageSkillsAbsentWhenNil` (runstore), and `TestCraftSkillsFromConfigToPrompt`: a layer listing `project:go-style` for `coder` and a `fugaro.yaml` listing `edge-review` for `senior-review`, each reaching its own stage and neither the first-line nor the security review.
- Command: `go test ./internal/runner/ ./internal/runstore/ ./schemas/ -run 'CraftSkills|StageSkills|Result' -count=1`
- Red step: `TestCraftSkillsReachTheirStage` finds no sentence in the implement request.
- Depends on: T1 (the resolved list, end to end), T2 (it records what the relay really read off a stream).
- Commit: `craft-skills T3: a stage loads its craft's skills and records it`
- Reviewer tier: opus with an independent review: it changes agent prompts.

### T4: tell people
- Acceptance: the how-to has "Make a craft use a skill" with both examples; the `setup` skill proposes lists from the repository's own skills; the live checklist holds Check 1840, marked owner-run and not run; `SECURITY.md` says which skills a pull request can change (F15); the release notes carry the line under "After-deploy steps".
- Files: `docs/how-to/project-skills.md`, `plugin/skills/setup/SKILL.md`, `plugin/skills/setup/reference/decisions.md`, `plugin/setup_skill_test.go`, `docs/gcp-live-checklist.md`, `SECURITY.md`, `website/content/security.md`, `internal/cli/docs_howto_test.go`, and the notes of the next unreleased version in `docs/releases/`. More than five files: each is a few lines of the same guidance, and a command's docs and skill change together.
- Reuses: none: documents.
- `SECURITY.md` and its website copy: one sentence beside "A follow-up's configuration can be stale". The how-to says the same in one line.
- The how-to stays within 80 lines and labels its commands **Per installation** or **Per repository**, as its test asks. It says: what each layer adds; name few skills; one that asks the user questions does not suit a run; a skill marked `disable-model-invocation` cannot be listed usefully (F6); do not list what `agent.review` already runs; a heavy review skill goes in `senior-review`, and why; run `fugaro update` and upgrade every CLI before writing the key. It gives the `fugaro settings set ... --add` line for each layer.
- The setup skill gains one topic in "Decisions, one topic at a time": look in `.claude/skills` for coding and review skills, propose the lines with the reason, write only what the user picks.
- Tests: `TestSetupSkillProposesCraftSkills` (plugin); `TestDocsProjectSkillsExamplesResolve` (the how-to's two YAML examples parse and resolve to the joined lists).
- Command: `go test ./plugin/ -run 'Setup|Lint' -count=1 && go test ./internal/cli/ -run Docs -count=1`, then `npm run check` in `website/`
- Red step: `TestSetupSkillProposesCraftSkills` finds no `skills` topic.
- Depends on: T1 (`TestDocsProjectSkillsExamplesResolve` needs the real key).
- Commit: `craft-skills T4: how to make a craft use a skill`
- Reviewer tier: opus with an independent review: a plugin skill is an agent's prompt.

### O1: Check 1840, owner-run
- Acceptance: the result is recorded in `docs/gcp-live-checklist.md`.
- Owner-run: after the release, `fugaro update` and Check 1430, the owner adds `senior-review: { skills: [edge-review] }` to EdgeServer's `fugaro.yaml` and launches one small run at their own terminal. No agent performs any step. T4 writes the exact lines.
- Depends on: T3, T4 and the release.

## Parallel execution

| Level | Tasks |
| --- | --- |
| 0 | T1, T2 |
| 1 | T3, T4 |
| after the release | O1 |

`fugaro plan graph` reads the graph with no refusal: two levels, critical path T1 → T3, bottleneck T1. Its estimate line is not quoted: an agent's session gets the JSON form, which carries none. Run it at a terminal to see one; it is informational and reserves no budget.

**Broken**: none. The decoupling pass is on, and the project's default rigor mode is `startup`.

**Kept**
- T3 on T1: T3 needs only the shape of the resolved list, so a contract was tried. Its field sits in `internal/config/config.go`, which T1 must also edit, and `fugaro plan graph` refuses a contract that does not own its files. It would have taken the path from 5 to 4.5 for two more runs.
- T3 on T2: its record test runs on what the relay really reads off a stream.
- T4 on T1: its test resolves the how-to's examples with the real key.

### Shared files

`schemas/schemas_test.go` is T3's; T1 edits it only if a key's own test there turns red, and T3 runs a level later. No other file has two writers, and no level holds two writers of one file.

## Checks the plan takes

- **Check 1840** (owner-run, one paid run, after Check 1430): a senior review loads `/edge-review`. It passes when the record's `review` stage has `edge-review` in `skills.loaded`, the review changed no file, and its verdict was read. It also settles U1 to U3: note the stage's cost and time.

## After-deploy steps

None beyond the release's usual `fugaro update`. T4 writes it: the release notes' `### For operators` says: run `fugaro update` and upgrade every CLI before anyone writes `agent.crafts.<craft>.skills`; an older CLI refuses the key.

## Considered and declined

- `agent.skills.<craft>`: recommended, and the owner chose the craft's own block (D5520).
- Denying a reviewer the edit tools (F11): no review has it today, and Check 1840 says whether it is needed.
- Showing skills in the console and mobile app (R7).
