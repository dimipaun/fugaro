# Spec: a workflow's test is a list of shards

Owner, 2026-12-11. From issue #5265 and the owner's answers the same day.

## Goal

A workflow's `commands.test` may be a list of named shards. Each shard runs only when its conditions match, so a run mirrors a CI pipeline whose checks run per changed area.

```yaml
version: 2
workflows:
  default:
    commands:
      build: [make build]
      test:
        - name: cli
          when:
            changed: ["cli/**"]
          run: [bash -n cli/main.sh]
        - name: sync
          when:
            changed: ["sync/**"]
          run:
            - python3 -m venv /tmp/venv
            - /tmp/venv/bin/pip install -r sync/requirements.txt
            - /tmp/venv/bin/python -m pytest sync/tests
        - name: e2e
          when:
            changed: ["src/api/**"]
            env: [RUN_E2E]
          run: [make e2e]
        - name: unit          # no when: always runs
          run: [make test]
```

## Why

A repository whose CI runs each check only when its paths changed (Bitbucket's `condition.changesets.includePaths`, GitHub's `paths:`) has to fold every check into one `test` command for Fugaro. Every verify then runs all of them: slow suites run for an unrelated one-line change, and each fix round pays for all of them again.

## Scope

1. **Shape.** Shards arrive in `fugaro.yaml` version 2, the version `docs/command-lists` introduces. There `test` is either a list of lines (strings, as command-lists defines) or a list of shards (mappings). A list that mixes the two is refused. A shard has:
   - `name`: required, unique in the workflow, a short identifier (letters, digits, `-`, `_`).
   - `run`: required, a list of lines, joined as command-lists joins any command.
   - `when`: optional; `changed` (globs) and `env` (variable names), each a non-empty list.
   - `reports` and `rerun_failed`: optional, the workflow's keys of the same name, per shard, since each suite has its own output and rerun syntax. A shard without them takes the workflow's.

   A project-layer profile's `commands.test` takes the same shapes.
2. **Conditions.** A shard runs when any of its conditions matches; a shard with no `when` always runs.
   - **`changed`**: doublestar globs, as cache keys use, matched against the pull request's whole change against its base branch (`diffBase`), never the run's own delta: a follow-up must not skip a shard whose paths an earlier run of the same pull request changed.
   - **`env`**: variable names; the shard runs when one of them is set and non-empty. The launcher sets them: `fugaro run --env NAME=VALUE` (repeatable), carried in the task. A follow-up keeps its chain's variables unless it names its own. The variables reach every shard's command environment and nothing else: not the agent's environment, not build or lint.
3. **The agent's pick.** The working agent narrows an intermediate verify by name: `fugaro verify test --shard cli,sync`. Without `--shard`, a verify runs the selection below. An unknown name is refused, listing the workflow's shards.
4. **Which shards run.**
   - **Intermediate verifies** (after implement, each fix round, the check gate's): the agent's `--shard` pick when it gives one, otherwise the final verify's selection.
   - **The final verify before ready** runs the shards `changed` selects, every shard without `when`, and every shard a launcher variable selects. The agent cannot remove a shard from it.
   - **Nothing selected** at the final verify (a change outside every shard's paths, such as docs only): nothing runs, as in CI, and the pull request may still end ready. The report says no shard was selected.
   - Shards run in sequence. A failing shard does not stop the next: the verify fails when any shard failed, and the record has each shard's result.
5. **Reporting.** The verify record, `fugaro runs show`, the run's report and the pull request's status section name each shard that ran at each verify and why (path, variable, always, picked), and each shard skipped.
6. **Failed tests.** A failed test is recorded with its shard. `--rerun-failed`, and a verify after a failed one that re-runs only the failures, run each shard's own `rerun_failed` on that shard's failures.
7. **Image checks.** The checks that run a workflow's commands (`internal/image/local.go`, the catalog build's smoke test) run every shard.
8. **Docs.** The schema, the `setup` skill (which turns a CI pipeline's per-path checks into shards), `docs/` and the website show the shard form beside the list form.

## Constraints

- `fugaro update` is the whole upgrade (CLAUDE.md hard rule). Shards are opt-in: a file that does not use them changes nothing, and version 2 is reached as `docs/command-lists` already plans.
- Order across binaries: a repository whose file uses shards must not reach a reader that would refuse or mis-run them (command-lists F2's readers, the project layer embedded in the task). Reconciliation finds what enforces that order.
- A field never changes meaning: the verify record, the task, `runs show --json` and the report gain fields; none changes.
- `--env` values live in the task in the runs bucket: they are not secrets, and the docs and the flag's help say so.
- CI on the pull request stays the merge gate; shards shape only what the run verifies.
- Runs in flight are untouched. No prompt anywhere (no-prompt-policy).

## Out of scope

- Running shards in parallel in the container.
- Tying a cache entry's `warm` (#5264) to a shard.
- Shards for `build`, `lint` or other commands.
- The agent setting variables (it picks shards by name instead).
- Conditions beyond `changed` and `env` (branch, author, file contents).
