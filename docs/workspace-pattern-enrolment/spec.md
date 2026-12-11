# Spec: a workspace pattern is a whole enrolment

Owner, 2026-12-10. From issue #5217.

## Goal

A project whose repositories all live in one Bitbucket workspace, all run the catalog's default image and all share one Claude account admits them with one pattern:

```
fugaro project repos add 'bitbucket/<ws>/*' --allow-list-only
```

Adding a repository to that workspace is then: push a `fugaro.yaml`, then launch. No project config change, no enrolment step, no `fugaro update`.

## Why

The workflow-secret and project-secret lists already take `<ws>/*`. A repository the pattern admits still cannot run until the project config names it in three places, so every new repository is a config change, an enrolment step and an update.

## Scope

1. **An unmapped workflow runs on the default entry's profile job.** Today a workflow with no `<provider>/<owner>/<name>/<workflow>` key in `workflow_images` is refused at launch ("has no profile job", J5d-a, 0.38.0); on 0.37 it falls back to the per-account job, which refuses every workflow secret. The default catalog entry's profile job already exists (`ProfileJobEntries` includes it). A workflow that names no image, or names the default entry, in a repository the allow-list admits, launches on that job. A mapping is needed only for a non-default entry.
2. **`repos:` entries are optional.** An entry holds `base_branch`, `workflows`, `provider_keys_served` and `stage_account_served`.
   - The base branch and the workflows are in the repository's own `fugaro.yaml`, which `update` reads once a Bitbucket read consumer is stored.
   - "Served by the credentials service" is the same for every repository of an installation (`serves && providerEntries`). Recorded per repository it bites: once `update` could read a second repository, it mapped that repository's workflow, found its `provider_keys_served: false`, judged the job switch off and dropped every mapping, including the one already working (`jobModelUnservedRepo`). The served fact becomes the installation's.
   - A repository the pattern admits needs no entry.
3. **`claude_accounts.<name>.allow_data_to` accepts a workspace pattern**, with the same grammar as `workflow_secrets` and `project_secrets` (`invalidAllowDataToEntry`: literal owner, `*` inside a segment). Today it refuses `<ws>/*` ("must be a repository as owner/name"), so an account serving a whole workspace lists every repository.

## Constraints

- `fugaro update` is the whole upgrade, safe with runs in flight (CLAUDE.md hard rule).
- No prompt anywhere (no-prompt-policy).
- No tie between repositories and credentials (owner ruling 2026-12-08); the concepts stay orthogonal.
