# Skills per craft

## Why

Many people guide their agents with skills, and some have their own review skills (EdgeServer's `/edge-review`). Cloud runs can load skills ([cloud-skills-plugins](../cloud-skills-plugins/README.md)), but nothing makes a run use one: that rests on the model matching a skill's description, or on every brief naming it. Fugaro should give people one clear way to say "this craft works with these skills".

## Goals

- Name skills per craft, for the whole project and per repository.
- Work the same for a published skill, a skill in the repository and one baked into the image.
- Show whether the named skills were loaded.

## Non-goals

- The merge judge and the test selector: narrow decisions that skills would only make dearer and less steady.
- The independent review job. It ignores the reviewed branch's skills on purpose; loading any there is its own decision.
- Refusing edits until a skill is loaded. Revisit if the record shows listed skills going unused.
- Free text per craft: `agent.instructions`, `agent.review` and `agent.levels.*.focus` stay as they are.
- Commands that write hooks. Nobody needs a hook to load a skill.

It fails if a list slows every run without changing its work, or if a skill is skipped and nobody can tell.

## Today

| Craft | Stages | Skills it can load | Text a person can add |
| --- | --- | --- | --- |
| `coder` | implement, fix | published, repository, image | `agent.instructions` (repository); a published plugin's `SessionStart` hook |
| `review`, `senior-review`, `security-review` | the in-run reviews | the same | `agent.review` (repository, all three levels at once); `agent.levels.*.focus`, quoted as data; the same hook |
| any review craft | the independent review job | none published, none from the reviewed branch | `agent.review`, read from the base branch |
| `merge-judge`, `test-selector` | one narrow call each | none | none |

- `agent.review: /name` leads the prompt of the first two levels. In security review the adversarial preamble comes first (`AdversarialPrompt`), so the command is probably read as text.
- A hook cannot tell the review levels apart: `FUGARO_STAGE` is `review` for all three.

## Approaches

| | What people do | Trade-off |
| --- | --- | --- |
| A. Document what exists | Write a hook for coding; use `agent.review` or `focus` for reviews | No code, but three mechanisms, and hooks are easy to get wrong |
| B. Text files in the published folder | Write `before/coder.md`; `skills publish` makes the hook | Free text, but project-wide only and blind to the review level |
| **C. A list per craft (chosen)** | Name the skills in config; Fugaro writes the instruction | One mechanism for every case; costs a new config key |

The owner chose C on 2026-12-29: the most flexible across crafts, repositories and the project.

## Design

### The key

```yaml
# project layer
defaults:
  agent:
    crafts:
      coder: { skills: [project:go-style] }
```

```yaml
# a repository's fugaro.yaml
agent:
  crafts:
    senior-review: { skills: [edge-review] }
```

- `skills` is accepted on `coder`, `review`, `senior-review` and `security-review`. On the other two crafts it is refused, saying why.
- An entry is a skill's name as Claude Code knows it: `name`, or `plugin:name` for a plugin's. A loose published skill is `project:name`. Anything else is refused, so an entry can never carry prose into a prompt.
- At most 10 per craft after merging: each one costs tokens in every stage that loads it.

### Merging

- The run's list is the project's, then the repository's, without duplicates. A repository adds and never removes.
- **Skills are not inherited between crafts**, unlike model and access. Otherwise the coder's skills would reach first-line review, and the senior review's would run again in security review.

### What the agent reads

- **Coder:** the system prompt of implement and fix, follow-ups included, says to load these skills with the Skill tool before anything else. The system prompt survives compaction.
- **Reviewers:** the level's prompt says the same at its end, because a configured `/command` must stay first. It adds: report only, change no file, start no fix loop, and answer in the verdict format asked for. This wins over a skill, such as `/edge-review`, that fixes what it finds.
- With no list, every prompt is byte-identical to today's.

### A skill that is not there

A listed skill the session does not have never stops the run. The run log and the pull request each get one line: `Skill edge-review (senior-review) was not found; the review ran without it.`

A local run loads no published skills, so it warns about those.

### What the run records

Each stage's record gains an optional field with the skills listed, those loaded and those not found. `loaded` means the stage's main session called the Skill tool with that name. A listed skill that was there and never loaded is recorded and logged, not put in the pull request.

### Rollout

- A cloud run upgrades itself to the release that launched it, so an old job image needs nothing.
- An older CLI, and a credentials service not yet updated, refuse the unknown key. People run `fugaro update` and upgrade their CLI before writing it, and the how-to says so.
- Nothing changes until someone writes the key, so `fugaro update` migrates nothing.

### Guidance

- `docs/how-to/project-skills.md` gains "Make a craft use a skill", with both examples above. It says to name few skills, avoid ones that ask the user questions, and not to list a skill that `agent.review` already runs.
- The `setup` skill looks in the repository's `.claude/skills` for coding and review skills and proposes the lines. The user decides.
- Suggested place for a heavy review skill: `senior-review`. By default first-line review runs only when a provider serves the coder and not the reviewer, so a skill listed there may never run; it is also the cheap, repeated loop.

## Unverified

- **U1.** Whether Claude Code's `init` event lists the session's skills, plugin and repository ones included. The missing-skill warning rests on it. If it does not, the runner looks in the skill folders itself.
- **U2.** Whether `/edge-review` finishes inside a senior review. It starts several agents and runs `git fetch` first, which may have no credential there.
- **U3.** What `/edge-review` adds to a review's cost and time, against the stage's limits.
- **U4.** Check 1430 (a run uses a published skill) has not been run. It comes first.

## Acceptance

- Each of the four crafts gets its own merged list and no other's, tested at the prompt.
- With no list, prompts and the config hash are unchanged.
- A missing skill warns in the log and the pull request, and the run still ends ready.
- The record tells listed, loaded and not found apart.
- **Owner-run:** one EdgeServer run with `senior-review: { skills: [edge-review] }` loads the skill, changes no file during the review and returns a verdict Fugaro reads.

## Left to the builder

The record field's name, the exact wording of the two instructions, and how the list is stored in `Craft`, which must stay comparable with `==` (see `ModelList`).
