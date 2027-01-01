# Letting the ladder merge

**This page is for 0.54.0 and before.** A later daemon has no ladder: it lands by the project's `landing_policy` ([SECURITY.md](../../SECURITY.md)), and reads neither `merge:` nor `escalation.merge_rules`.

The escalation ladder can merge a stalled GitHub pull request that your rules allow. It is off by default. A judge model reads the rules and can only block; code checks the rest.

## Turn it on (**per installation**)

At your own terminal, on the machine that runs the orchestrator daemon (`fugaro update` sets the daemon up):

```bash
fugaro settings set escalation.enabled true
fugaro orchestrator install   # restarts the daemon, which reads the switch at start
```

To turn it off, set `false`: the daemon stops on its next cycle. Rules every repository shares go in `escalation.merge_rules` (`fugaro settings set`).

Grant the GitHub App **Checks**, **Commit statuses** and **Administration** (all read), then accept the change on each installation ([git providers](../git-providers.md)). `fugaro doctor --check-github-app` names what is missing.

## Write the rules (**per repository**)

Add `merge:` to `fugaro.yaml` once the repository's job image is on this release: an older one refuses the file. It is read at the base branch. With no rules here or shared, nothing merges. Keys: [repo settings](../repo-settings.md#merge-rules).

A library:

```yaml
merge:
  rules:
    - A bug fix with a test and no change to the public API may merge.
    - Ask a person about any change to the public API or to dependencies.
  method: squash
```

A web app:

```yaml
merge:
  rules:
    - A change to copy, styling or documentation may merge.
    - Ask a person about authentication, payments or personal data.
```

A service with migrations:

```yaml
merge:
  rules:
    - A change to request handling with a test may merge.
    - Ask a person about any migration, schema or deployment change.
```

## Tests

`tests: ci` (default) needs the host's checks, at least one of them succeeded. `tests: run` is for a repository with no CI on pull requests: the run's own final test must have passed on that exact commit. Where the host has checks, they must pass too. A draft with no checks asks. The run's test record is written by its job, so a hostile run could forge it; the signed review and verdict must still pass. A follow-up or rebase that ran only selected tests asks.

## What always asks a person

- A binary file, a cut diff, another base branch. A renamed file with no text diff goes to the judge, even a binary whose content changed.
- Agent instructions, `fugaro.yaml`, `.fugaro/`, `.github/` and other `.git*` files, at any depth.
- `SECURITY.md` and the other CI files (`Jenkinsfile`, `.travis.yml`, `.circleci/` and the like), at the repository root only. Name deeper ones in `security.patterns`, whose paths always ask.
- A blocker or major finding, and the Critical mode.
- Every stalled draft, in a repository whose CI skips drafts.

`security.always_level_3` changes how hard a review is, not who merges.
