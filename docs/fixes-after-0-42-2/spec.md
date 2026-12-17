# Fixes after 0.42.2

Owner: Dimi Paun. Written 2026-12-17 from the owner's words: "let's create a spec for the following issues: 5783 5784 5786 5787 5789 5791 5803 5804 5805 5806 5810", the eleven issues below, as filed, unchanged.

## Issues

### #5783: config publish: refuses a non-default runs bucket, so an executable layer change has no door there

On an installation whose runs bucket is not `fugaro-runs-<gcp project>` (`fugaro setup --runs-bucket`), `fugaro config publish` refuses every publish (`projectRecipesNote`, `internal/cli/recipes_resolve.go`), while `fugaro update`'s layer stage publishes the layer there (`recordReadURL`).

So that installation has no way to publish an executable change (a profile's `commands`, `image.apt`, `image.setup`): `update` refuses it without `--executable-changes`, and the one command with that flag refuses the bucket.

**Expected.** `fugaro config publish` publishes the layer to the installation's own runs bucket, as the layer stage does.

Found while reconciling #5779 (docs/update-executable-changes, F8, D4363).



### #5784: update: the layer stage publishes without the project-admin check config publish asks

`fugaro config publish` asks `settingsAccessGate` (admin at project scope where the installation has roles) before it publishes the project layer. `fugaro update`'s layer stage (`layerStage.publish`, `internal/cli/init_layer_stage.go`) publishes the same object with no such check.

So an operator who is not a project admin can publish a layer edit through `fugaro update`, while `config publish` refuses them. They also cannot run `fugaro config publish --executable-changes`, the remedy #5779's fix names.

**Expected.** The two doors that publish the project layer ask the same access gate, or the difference is decided and documented.

Found while reconciling #5779 (docs/update-executable-changes, F9, D4364).



### #5786: creds: no way to remove a credential from the bundle (fugaro creds rm)

`fugaro creds` has `ls` and `set`, and nothing removes a credential from the bundle.

The case that hit us: before #5185 was fixed (0.39.0), a Bitbucket project needed its workspace token stored twice, as `bitbucket-token--<name>` and again as the untyped `bitbucket-token` (#5185's workaround). The token has now stopped working, and the new one only needs storing as `bitbucket-token--<name>`. But the untyped copy can't be removed, so it stays in the bundle with the old value: `fugaro creds ls` shows it, and the service falls back to it and marks it `broken`. The only way to tidy up is to keep a workaround copy alive by storing the new value in both.

Expected: `fugaro creds rm <name>`, the owner's command like `set`, which:
- removes the entry from the bundle in one guarded write;
- refuses, naming the reason, when the removal would leave a repository the allow-list admits with no covering Bitbucket token, or a pool or route with no credential;
- prints what was removed, and is safe while runs are in flight: a run that already chose the token keeps what it holds.



## #5786: the comment on the issue

### Comment by paulkore

This is worse than clutter: the leftover untyped copy still wins over the typed token in one reader.

`repoFiles.bitbucketToken` (`internal/credsvc/workflowsecrets.go`, the reader of a repository's own `fugaro.yaml` for its workflow secrets) uses `bitbucket-token` whenever that entry is present and non-empty, and only falls back to the coverage-chosen typed token when it is absent:

```go
// The legacy entry reads as it always did, with no coverage check: the
// token the typed family adds is chosen by coverage only when it is absent.
if entry, ok := b.BitbucketToken(); ok && entry.Value() != "" {
    return entry.Value(), nil
}
```

So after replacing an expired workspace token as `bitbucket-token--<name>`, the old untyped copy (#5185's workaround, which can't be removed) keeps the expired value, and every run's workflow-secret fetch fails at bootstrap. The only way out today is to store the new value under the untyped name as well, which keeps the workaround alive.

Two fixes, either of which would do:
- `fugaro creds rm bitbucket-token`, as this issue asks;
- the reader chooses the token the same way the git proxy does (`bundleTokensOf` plus the selector), with the untyped entry as one candidate among the others rather than an override, and skips an entry the service has marked broken.



### #5787: creds set: the step spinner overwrites its own prompts (type, coverage, expiry)

On 0.42.1, `fugaro creds set bitbucket-token--<name>` with no flags draws its step spinner over its own prompts. The terminal shows:

```
$ fugaro creds set bitbucket-token--<name>
project: <project> (GCP <gcp-project>)
| Writing fugaro-project-<project>-creds-bundle-<hash> (0s)Type the token's type (rep- Writing fugaro-project-<project>-creds-bundle-<hash> (3s)
```

The type prompt ("Type the token's type (repo, project or workspace)") is printed on the spinner's line and overwritten at the next redraw, so the person can't read what is being asked. The command is waiting for input, but it looks hung. The coverage and expiry prompts that follow fare the same way.

Also, the spinner says "Writing …" while the command is still reading its inputs, before anything is written.

Expected: no spinner while a prompt is on screen. Stop the step's live line before the first prompt, and start it only once every input has been read, when the write really begins.

Workaround: pass `--type`, `--coverage` and `--expires`, which leaves only the value's hidden prompt.



### #5789: repos add and run --repo each refuse the repository spelling the other asks for

On 0.42.1, `fugaro project repos add` and `fugaro run --repo` each refuse the spelling the other one asks for. Both were run outside a checkout, on a Bitbucket repository:

```
$ fugaro project repos add <ws>/<repo>
fugaro: cannot tell which git provider <ws>/<repo> is on: write it as provider/<ws>/<repo>, or run this from its checkout

$ fugaro project repos add bitbucket/<ws>/<repo>
(enrolled; the local config now has a repos entry <ws>/<repo> with provider: bitbucket)

$ fugaro run --repo bitbucket/<ws>/<repo> --task-file brief.md
fugaro: cannot tell the git provider of bitbucket/<ws>/<repo>: set provider in its repos entry of the local config, or run from its checkout

$ fugaro run --repo <ws>/<repo> --task-file brief.md
(works)
```

`run`'s message is also wrong for this case: the repos entry already has `provider: bitbucket`. The provider prefix is read as the owner, so the lookup misses the entry.

Expected: every command that takes a repository accepts both `owner/name` and `provider/owner/name`. `owner/name` is resolved through the repos entry's `provider`, as `run` does now, and `repos add` does the same where an entry or the allow-list already settles the provider.



### #5791: Documented run variables in the stage environment (like BITBUCKET_* / GITHUB_* in CI)

A repository's scripts can't tell, in a documented way, that they are running inside a Fugaro run, or which run.

CI systems give every step a set of variables for this: Bitbucket Pipelines has `BITBUCKET_BUILD_NUMBER`, `BITBUCKET_PIPELINE_UUID`, `BITBUCKET_BRANCH`, `BITBUCKET_PR_ID` and more, GitHub Actions has `GITHUB_RUN_ID`, `GITHUB_REF` and `CI=true`. Scripts use them to branch (skip a slow suite, use a different server setup), to name artifacts, and to log where they ran.

In a Fugaro run, the job has `FUGARO_RUN`, but the stage environment is an allow-list (`internal/agent/env.go`, `baseEnv`), and `FUGARO_*` names from the job are dropped. What a build or test command sees is `FUGARO_STATE_DIR` (an internal path), the git identity, the catalog image's own `ENV`, and `fugaro run --env` values. The workaround today is a variable in the catalog image, which says "this image", not "this run", and carries no run details.

Expected: a small, documented, read-only set of variables in every stage's environment (the agent's Bash tool, `commands.build`/`test`, the shards, and the gate's `lint`/`fix`), for example:

- `FUGARO=true`, plus `CI=true` unless the repository opts out, since many tools already branch on `CI`;
- `FUGARO_RUN_ID` and `FUGARO_RUN_URL` (or whatever names a person uses for the run);
- `FUGARO_REPO`, `FUGARO_WORKFLOW`;
- `FUGARO_BASE_BRANCH`, `FUGARO_BRANCH`, and `FUGARO_PR` once the pull request exists;
- `FUGARO_STAGE` (implement, fix, verify, final verify), so a script can do less in an intermediate verify than in the final one.

None of these is a credential, and none lets a script reach anything it couldn't before. Under "a field never changes meaning", these would be a contract: documented, and never renamed.



### #5803: accounts add leaves an ownerless pool of one that update cannot publish

## What happens

After `fugaro accounts add <name> --type claude-oauth --profile <p>` on a project whose other pools have owners or a principal, `fugaro update` stops at "Publishing the policy":

```
Error: the routing table this publish would write is not one a run can be served by, so nothing was written: model_routing the subscription token rkt is in no pool: put it in a pool, which may be a pool of one (D3176)
```

The config does hold the pool: `accounts add` wrote `pools: [{name: rkt, members: [rkt]}]`. Seen on 0.42.2; 13 update steps did not run.

## Cause

`accounts add` declares the pool of one with no owner and no principal. `publishedCraftPools` (internal/cli/project_cmd.go) leaves out an ownerless pool the node has no copy of, since `ValidatePublishedPools` would refuse it. The node then has the credential and no pool, and `routing.loneSubscriptionProblems` (internal/routing/checks.go) refuses the table. The update output carried no line saying the pool was dropped.

## Fix

Pick one:

- `accounts add` gives its pool of one an owner or a project principal, as the cascade pool has, so what it writes is publishable.
- Or `accounts add` and `update` say, in one line, that the pool needs `--owner` and the command to run, before the publish fails.

Workaround: `fugaro accounts pool add <name> <name> --owner <email>`, then `fugaro update`.

Add a test that a config written by `accounts add` publishes.



### #5804: Account and project-key launches onto a profile job are refused

After job-model P2 and P5, a launch with an OAuth account, `anthropic-api-key--project` or `provider-key--project` onto a profile job is refused at launch (`projectJobAccountFor`). Decide and build how such runs reach a profile job. Owner accepted landing P5 with this on 2026-12-16.

Follow-up from job-model P5 (#5800).


### #5805: Pin the managed gate's refusal of a changed profile

No test pins the managed gate refusing a profile change from an agent session: its only pin used profile `secrets`, now gone, and the mutation `out.Profiles = nil` in `policyWithoutJudgedMembers` survived. Add `TestPolicyPublishManagedRefusesAChangedProfile` (a cpu raise refused under `policyUnjudgedRule`).

Follow-up from job-model P5 (#5800).


### #5806: Cleanups after job-model P5

- Stale comments: `project_job.go:89`, `launch_budget.go:811`, `projectpolicy/version.go:26-36`, `accounts.go:79`, `profileJobsText`.
- `sharedjob`'s `TimeoutClass` field has no writer: remove it.
- `projectpolicy.RetiredProfileKeys` and `config.RetiredJobProfileKeys` are one list in two places: keep one.
- No test covers the retired-profile-keys update step's `--plan-only` branch or the flow-style profile path end to end.

Follow-up from job-model P5 (#5800).


### #5810: repos add still asks the owner to type the project name

## What happens

`fugaro project repos add <repo>` stops at `Type fugaro to confirm:` and waits for the project name. Seen on 0.42.2, at the owner's terminal, with no flag that skips it.

This is the typed confirmation the no-prompt policy removes: `docs/no-prompt-policy/spec.md` line 26 ("no typing the project name"), the plan's T6 lists `project_enroll.go`, and `docs/status.md` marks the policy Done. CLAUDE.md: "Fugaro asks for nothing".

## Where

`confirmTyped(cmd, ..., yes=false, ...)` at internal/cli/project_enroll_converge.go:202. `reconciliation.md` F1 lists `project_enroll.go` among the files holding one. The same run's second confirmation (rewriting the policy node) is answered by the run itself and does not wait.

## Fix

Replace the prompt with what the policy allows: a refusal printed with the fix, or the fence that keeps the raise to the owner's own session. Check the other callers of `confirmTyped` in `internal/cli` against the policy and its survey; only a documented fence may keep one.

Test: `repos add` asks nothing (`…AsksNothing`, as T6 names it) and a closed stdin does not hang it.


