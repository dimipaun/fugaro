# Follow-ups after 0.44.0

Owner: Dimi Paun. Written 2026-12-20 from the owner's words: "create spec for issues 5901 5915 5917 5919 5958 5985", the six issues below, as filed, unchanged.

## Issues

### #5901: update: workflow_images keeps keys that name the catalog's marked default, and keys of removed workflows

## What happens

On a project whose catalog has one entry, marked `default`, `fugaro update` (0.43.0) still writes a `workflow_images` key for every workflow, each naming that entry:

```yaml
workflow_images:
    bitbucket/acme/app-a/default: team-image
    bitbucket/acme/app-b/custom: team-image
    bitbucket/acme/app-b/default: team-image
```

Every key repeats what the launch resolves anyway: an unmapped workflow runs `repo_images`, then the catalog's marked default (D4193, #5566), and `ProfileJobEntries` always declares the marked default's job (T5, D4195). Deleting the keys by hand does not hold: the next `update`, or a `repos add`, writes them back.

Keys of a workflow that no longer exists are never removed either: after renaming a workflow (`default` → `custom`) in a repository's `fugaro.yaml`, `update` adds the `…/custom` key and keeps the `…/default` one.

## Where

`internal/cli/update_job_model_migrate.go` (`jobModelPlans`), at v0.43.0:

```go
if !jobModelPinsEntry(w) && entry == config.DefaultCatalogEntry {
    baseKeys = append(baseKeys, m)
    continue
}
```

A key is dropped as redundant only when it names the built-in `base` entry. The comment above it keeps every other key "until ProfileJobEntries carries the catalog's marked default and repo_images (T5, D4195)". T5 has shipped (`ProfileJobEntries` starts from `p.DefaultEntry()`), so the condition can compare against the marked default instead.

## Expected

- `update` drops a key whose workflow pins no entry and resolves to the catalog's marked default (the same rule `dropRedundantMappings` applies to `base` today), and `repos add` does not write one.
- `update` drops the key of a workflow its repository no longer declares, when it read that repository's `fugaro.yaml`.

A project with one image then publishes no `workflow_images` at all.



### #5915: setup --create-project: fails three times before billing when ADC names a quota project

## What happened

`fugaro setup --project <name> --gcp-project <new-id> --create-project` (0.43.0), from an account whose Application Default Credentials name a quota project (`gcloud auth application-default set-quota-project <quota-project>`). That quota project is an ordinary project with billing and a few APIs on. Setup failed three times in a row before it reached billing, each time on a different call, and each rerun got one step further only after a manual fix:

1. **Before creating the project:**
   ```
   ! left for you project  reading project <new-id>: googleapi: Error 403: Cloud Resource Manager API has not been used in project <quota-project> before or it is disabled.
   ```
   The read of the not-yet-existing project is billed to the ADC quota project, which had Cloud Resource Manager off. Fixed by `gcloud services enable cloudresourcemanager.googleapis.com firebase.googleapis.com --project <quota-project>`.

2. **Three seconds after creating it** (the project was created, with the caller as owner):
   ```
   Error: enabling cloudresourcemanager.googleapis.com in project <new-id>: googleapi: Error 403: Caller does not have required permission to use project <new-id>. Grant the caller the roles/serviceusage.serviceUsageConsumer role ... (USER_PROJECT_DENIED)
   ```
   The owner binding had not propagated yet; a rerun a minute later got past it with no change.

3. **On the rerun:**
   ```
   Error: enabling cloudresourcemanager.googleapis.com in project <new-id>: googleapi: Error 403: Service Usage API has not been used in project <new-id> before or it is disabled. (SERVICE_DISABLED)
   ```
   The `services enable` call is billed to the new project itself (`internal/infra/discover.go` sets `option.WithQuotaProject(o.GCPProject)` on every client), and a brand-new project has Service Usage off. Fixed by `gcloud services enable serviceusage.googleapis.com cloudresourcemanager.googleapis.com --project <new-id>` (gcloud does not bill the call to the target), after which the next rerun created Firebase and paused at billing as expected.

## Expected

A first `setup --create-project` gets to the billing step with no manual `gcloud services enable`:

- Calls made before the new project can carry its own quota (the existence read, the create, the first enables) do not depend on which APIs the ADC quota project has on; or, if they must, preflight names the one `gcloud services enable … --project <quota-project>` line before anything is created.
- The first enable on a new project (Service Usage, then Cloud Resource Manager) is not billed to that project, since it cannot be until Service Usage is on.
- A `USER_PROJECT_DENIED` on a project this run just created is retried with backoff while the creator's binding propagates, as `resourceManager` already retries a `SERVICE_DISABLED` while an enable propagates (`internal/cli/init.go`).



### #5917: repos add: write provider and base_branch into a repository entry only when they differ from the project's

## What happens

On a project where every repository is on one provider and one base branch, `fugaro project repos add` (0.43.0) writes both into every repository's entry of the project config, even when the project already states them once:

```yaml
base_branch: master          # the project's own default
repos:
    acme/app-a:
        provider: bitbucket
        base_branch: master
        workflows:
            - default
    acme/app-b:
        provider: bitbucket
        base_branch: master
        workflows:
            - custom
```

- `base_branch`: the top-level key is documented as the project-wide value ("a project that uses master everywhere sets it once here", `internal/localcfg/localcfg.go`), yet `reposEntryMerge` (`internal/cli/project_enroll_converge.go`) states the branch it read on every entry.
- `provider`: an empty value already means "the checkout's `fugaro.yaml` `git.provider` decides" (`localcfg.Repo`), and the project layer's `defaults.git.provider` names it for every repository, yet every entry gets it spelled out.

## Expected

`repos add` (and `update`, where it rewrites an entry) leaves a key out of a repository's entry when it equals what the entry would resolve to without it:

- `base_branch` when it equals the project's top-level `base_branch`;
- `provider` when it equals the project's only provider (every allow-list entry and enrolled repository on one forge) or the layer's `defaults.git.provider`.

A repository that differs keeps its own value, so the entry says only what is particular to it.



### #5919: project use: a persistent default project, so commands outside a checkout need no --project or FUGARO_PROJECT

## The need

With more than one project config on a machine, a command run outside a checkout refuses with `several project configs (…) and nothing selects one`, and the only standing answer is `export FUGARO_PROJECT=<name>` in a shell profile. That works, but it is state Fugaro cannot see: `doctor` does not report it, it is easy to forget which profile sets it, and a project's owner who runs most commands from a folder above their checkouts (with `--repo`) has to carry either the variable or `--project` on every call.

## Proposal

`fugaro project use <name>`, as `gcloud config set project` and `kubectl config use-context` do:

- writes the default to Fugaro's own user config (beside the project configs), refusing a name with no project config;
- `fugaro project use` with no name prints the current default and where it comes from;
- ranks last in `internal/localcfg/select.go`'s order: `--project`, then the checkout's `fugaro.yaml`, then `$FUGARO_PROJECT`, then this default, then the single config. Nothing that selects a project today changes;
- `doctor` names it when it is set, and a default naming a project config that no longer exists is reported, not silently skipped.

Every command already prints `project: <name> (GCP <id>)`, so the default stays visible on each call.



### #5958: credsvc: follow-ups from #5957 (workflow image entries, refusal fix line, tests)

Follow-ups from #5957 (credsvc ticket holds `profile_job` to the policy's mapping), found by its security review.

1. **Service ignores workflow image entries (correctness, likely live).** `repoEntriesFor` (`internal/credsvc/identity_scope.go`) reads only `repo_images`/`image_map` and the default entry. The launcher (`internal/cli/project_job.go` ~445-468) also resolves from `workflow_images` (IM7) and a workflow's `image_name:`/tags, and reads local `repo_images` before the published map. A run resolved that way names a job the service refuses: at the ticket since #5957, at the first storage-token call before it. Build the service's set from the published `workflow_images` and the launcher's own resolver.
2. **Refusal has no fix line.** "the account and profile job the ask names are not ones this repository's runs are launched on" names no next step; add one (e.g. run `fugaro update`, then launch again).
3. **Stale fixture text.** `internal/cli/launch_identity_test.go:949` still uses the old refusal wording.
4. **Test gap.** No subtest asks for profile B's job where profile A admits the repository and B does not (refused today via `Admits`, not pinned per profile).



### #5985: Merge-judge slot follow-ups

Follow-ups from reconciling docs/merge-judge-slot (2026-12-19), out of that plan's scope:

- `escalation.merge_judge` (`localcfg.EscalationMergeJudge`) has no reader outside a test.
- Comments in `internal/config/config.go`, `layer.go` and `resolve.go` name `mergeJudgeSince`, which no longer exists.
- `config.PinWarnings` and `catalogStale` (`internal/runner/gateway.go`) read only the agent's pins, so review-level, diagnose and (after J1) judge models get no pin warning or stale-catalog warning.
- The launch judges the coder craft's model even when a task grade replaces it (`WriteCraftRoles` is not grade-aware), so a graded launch can be refused over a model the run never uses.
- The live budget row (`internal/runner/budget_session.go`) names the coder model on a judge run.

🤖 Generated with [Claude Code](https://claude.com/claude-code)

Comment (owner, 2026-12-19):

> Also: the Claude gates (`claude_gate.go`, `run_attach.go`) read only the pins and levels, so a judge model (after J1) skips them.


