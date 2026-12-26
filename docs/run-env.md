# The variables a run's stages see

Every stage of a run carries these variables, so a repository's own commands can tell they run under Fugaro and where: the agent's Bash, `commands.*`, verify, gate and shard commands, and the render. Names and values are a contract: never renamed, never given a new meaning.

| Name | Value | Unset when |
| --- | --- | --- |
| `FUGARO` | `true` | never |
| `FUGARO_RUN_ID` | the run's ID | never |
| `FUGARO_REPO` | the repository, `owner/name` | never |
| `FUGARO_WORKFLOW` | the workflow's name | never |
| `FUGARO_BASE_BRANCH` | the branch the pull request targets | never |
| `FUGARO_BRANCH` | the branch the run works on | a review or evaluate run, which pushes none |
| `FUGARO_PR` | the pull request's number | until the run's record holds one: a first run's stages run before it opens it |
| `FUGARO_STAGE` | `implement`, `fix`, `review`, `plan` or `render` | a stage outside that set, such as `diagnose` or `checkpoint`; verify, gate and shard commands |
| `FUGARO_VERIFY` | `intermediate` or `final` | everywhere but verify, gate, autofix and shard commands |
| `CI` | `true` | unless the repository's `fugaro.yaml` sets `agent.ci: true`; an image's `ENV` or a launch `--env` may also set it |

- **Quote the branch variables.** `FUGARO_BRANCH` and `FUGARO_BASE_BRANCH` are text: on a follow-up of someone else's pull request another person chose them, and a branch name may hold `$`, `;` or a backtick. Write `"$FUGARO_BRANCH"` and pass it after `--`, never an unquoted expansion or an `eval`.
- **They hold no credential** and no bucket name or `gs://` path.
- **Nothing shadows them.** Fugaro sets them after an image's `ENV`, and a launch `--env` cannot name `FUGARO` or a `FUGARO_` name. `CI` is not reserved: a launch `--env CI=…` still wins inside shard commands, where launch variables are applied last.
- **An intermediate verify may stand for the final one.** When the run's own intermediate verifies already cover the commit the pull request carries, the run's last verify does not run. On a follow-up, an earlier run's pass on that commit may stand for it too ([reuse passed tests](reuse-passed-tests/README.md)). A check that must run on it runs in both scopes.
- **`agent.ci: true` reaches every stage**, `claude` and the in-job `fugaro` included. Package managers and test runners change behaviour under `CI` (a lockfile edit refused, retries on), which is why it is off by default.
- Tool provisioning and the cache warm are not stages: provisioning gets no `FUGARO` variable, and the cache warm gets only `FUGARO=true` (and `CI` when opted in).
