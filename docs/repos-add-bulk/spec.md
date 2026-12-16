# repos add: enrol many repositories at once (several names, a workspace pattern, or update)

Source: issue #5780, by paulkore, 2026-12-16, with its comments as of 2026-12-16. Body and comments verbatim.

## Issue

On 0.42.1, a project whose `allow_repos` holds a workspace pattern (`bitbucket/ws/*`) already admits every repository in that workspace for the default catalog entry, and `fugaro project repos status bitbucket/ws/app` reports it `enrolled: true`. One row still fails:

> this machine's project config holds no entry for bitbucket/ws/app, so a launch of it from here has no workflows, base branch or accounts to read — `fugaro project repos add bitbucket/ws/app`

So onboarding N repositories is still N `repos add` commands, one name each. `fugaro update` enrols only repositories it already knows by name, never the ones a pattern admits.

## Options

1. **`repos add` takes several names or a pattern.** `fugaro project repos add 'ws/*'` (or `ws/a ws/b ws/c`) lists the workspace's repositories through the provider, keeps those with a `fugaro.yaml` on the base branch, and enrols each one as today: entry, `workflow_images`, publish. It reports one line per repository: enrolled, already enrolled, or skipped with the reason (no `fugaro.yaml`, not admitted). It is explicit and fits the existing command.
2. **`fugaro update` enrols them itself.** For each `allow_repos` pattern, the update's walk lists the workspace and enrols every repository that has a `fugaro.yaml` on the base branch and no entry yet. No command at all: committing `fugaro.yaml` is the whole of onboarding. The cost is that enrolment happens silently inside an update, and every update lists the workspace.

Either way, a repository with no `fugaro.yaml` is skipped, not given a starter pull request: a bulk action opening one pull request per repository in a workspace would be noise.

The owner decides which fits.

## Comment 1 (paulkore, 2026-12-16)

One more requirement, for either option: the listing must be scoped by Bitbucket project.

Bitbucket has no archive feature, so a common workaround is an archive project inside the workspace that holds many retired repositories. Bulk enrolment over `ws/*` would list all of them and read each one for a `fugaro.yaml` (with option 2, on every update), which wastes cycles on repositories nobody will ever run.

Suggested shape: the bulk enrolment takes the Bitbucket projects to include or exclude, the way `fugaro project sync --bitbucket ws --bitbucket-project KEY` already narrows to one project. With option 2, that becomes a project-level setting, e.g. a list of excluded project keys (stored by UUID, as project tokens are), so an update never lists them.

Related: `allow_repos` has no exclusion entry, so `ws/*` also admits the archived repositories. A run launched on one by mistake is allowed, and the only way to keep them out today is to drop the pattern and name every repository.

## Comment 2 (paulkore, 2026-12-16)

A stronger suggestion than an exclusion list: on Bitbucket, don't accept a wildcard over a whole workspace at all, and always expect a project in the pattern.

```
bitbucket/ws/*            refused
bitbucket/ws/core/*       every repository of project "core"
bitbucket/ws/partner/*    every repository of project "partner"
```

This matches how Bitbucket is organised (workspace > project > repository). It makes an archive project something you leave out rather than something you must remember to exclude. It also lines up with project access tokens, which already cover one project. A workspace that genuinely wants everything lists its projects, which is a short, explicit list.

What the owner would need to settle:
- **Which identifier names the project:** the key (what Bitbucket's own URLs use) or the name. Either can be renamed, so the stored form should resolve to the project's UUID, as project tokens already do.
- **Migration:** an existing `bitbucket/ws/*` entry would be rewritten by `fugaro update` into one entry per non-archive project, or refused with the fix named. Because a pattern's meaning changes, this needs the new form rather than a reinterpretation of the old one.
- **Enrolment:** bulk enrolment then lists only the named projects, so an excluded project is never read.
