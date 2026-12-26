# Spec: preflight commands

Owner, 2026-12-24. Addresses ask 5 (preflight probes) of [#6700](https://github.com/dimipaun/fugaro/issues/6700); its other asks are not in scope here.

## Goal

A project and a repository each list commands that must all exit 0 inside the job before the agent starts. A run checks the union of the two. If one fails, the run ends there, with no model call.

```yaml
# project-repos.yaml: every coding run of the project
preflight:
  - git lfs version
```

```yaml
# fugaro.yaml: this workflow, added to the project's
workflows:
  default:
    commands:
      preflight:
        - java -version
        - FUGARO_SERVICES=postgres fugaro-services start && psql -h localhost -U postgres -c 'select 1'
```

## Why

A broken environment (a missing tool, a dead service, a bad secret) shows up today at the first verify, after the implement stage is paid for.

## Behaviour

- **Repository key.** `workflows.<name>.commands.preflight`, a list of non-empty strings, `fugaro.yaml` version 2 only. A profile may not set it: a repository's list replaces its profile's, which is not a union.
- **Project key.** `preflight`, a list of non-empty strings at the top level of the project layer, beside `security` and `governance`. Not under `defaults:`, where a repository's value would replace it.
- **Union.** The project's commands first, then the workflow's, each in its written order; an exact repeat runs once. A repository can add and never remove: an empty list leaves the project's in force. Both absent or empty: nothing runs.
- **Which repositories.** Every repository the project layer applies to. A command only some of them can pass belongs in those repositories' files.
- **Publishing.** The project key runs as shell in every repository, so a change to it needs `--executable-changes`, and an agent's session may not publish one, as for a profile's `commands.build`.
- **When.** After bootstrap and the egress listener; before the first stage. A resumed run runs it again.
- **Which runs.** Coding runs (`codingRun`): implement, hotfix, follow-up. Review, diagnose, artifact, evaluate and rebase runs skip it.
- **How.** One `sh -c` per item, in order, in the checkout, stopping at the first failure. `cd` and `export` do not carry over. The environment, secrets and fence are those of the workflow's other commands. A command starts the service it checks; there is no network beyond the image's `egress` hosts.
- **Timeout.** 5 minutes for the whole list, a constant, including starting the image's services for each command, and never past the finalize reserve.
- **Checkout.** Changes the commands make to the checkout are undone, except git-ignored files, pass or fail, with the cache warm's own undo; the git config is checked again after.
- **Failure.** A non-zero exit, a timeout or a command that cannot start ends the run with status `infra_error` (what every run stopped before its first stage records), outcome `none`, class `preflight_failed`: no agent, commit, push or new pull request. A cancel or a halt during it keeps its own ending.
- **Message.** One redacted line: whose list it is, the command, the exit code or timeout, the last output line. The log keeps the output's tail.
  `project preflight failed: "git lfs version" exited 1: git: 'lfs' is not a git command.` (`repo preflight failed: …` for the repository's)
- **Class.** `preflight_failed` is kind `infra`, retryable, and needs a person: the stalled-pull-request rule stops on it and does not relaunch. It stays apart from `environment`, the class of a fault a verify shows once the agent is working ([fatal-environment](../fatal-environment/spec.md)).

## Not in scope

- Tests or a build of the base branch. A list that holds the test suite would refuse a follow-up sent to fix those tests; the docs say so.
- A skip flag, a timeout setting, per-command options, a repository opt-out from the project's list.
- A check on the launching machine.

## Constraints

- An older CLI refuses either key; an older job image refuses it at bootstrap, before any model call. The project key reaches every repository at once, so one published early fails every run on an image not yet rebuilt. No launch gate is added. The docs say: upgrade every CLI, run `fugaro update`, let every job image rebuild, then add the key.
- A reader that does not know `preflight_failed` shows `unclassified`; no format version moves.
- The profile job has `max_retries = 0`: a failed preflight is not restarted.

## Approaches

- **A. `commands.preflight`, run in the job (chosen by the owner).** Checks the real image, services and network. Bootstrap is still paid for.
- **B. A check in the CLI before launch.** Sooner, but it sees the launching machine and not the job.
- **C. A recipe `check` step.** Reuses the gate, but it belongs to a recipe, so every recipe would carry it.

## Tests

- All pass: the first stage starts.
- The second of three fails: the third never runs, no agent call, no push, class and message as above.
- The union: project first, a repeat runs once, an empty repository list keeps the project's, a project layer that does not apply adds nothing.
- `preflight` in a profile or under `defaults:` is refused; publishing a changed project list without `--executable-changes` is refused.
- A timeout, and a cancel during a command.
- A follow-up runs it; a review run does not.
- A command that edits, adds and stages files leaves the checkout as it was.
- A secret in the output is redacted from the reason and the log.
- The stalled rule stops on the class.

## Left to the builder

File and function names, sharing the undo with `cachewarm.go`, and every list that names the `commands` keys (both schemas, scope, layer, settings, publish, docs).
