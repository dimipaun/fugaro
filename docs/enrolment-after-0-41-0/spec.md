# Enrolment after 0.41.0

Owner: Dimi Paun. Written 2026-12-14 from the owner's words: "let's create a spec for" #5528, #5530 and #5442, and "look at the last two comments in issue 5217". The issues and comments are below as filed, unchanged. #5442 is a merged pull request, not an issue: the second #5217 comment names it as the path this spec extends, and its title and link stand for it here.

## Issues

### #5528: enrolment: neither update, repos add nor status names the profile's allow_repos or the account's allow_data_to

**0.41.0, enrolling a new Bitbucket repository on a project whose launches run on profile jobs.** The project has one profile, `standard`, whose `allow_repos` names two repositories, and one Claude account whose `allow_data_to` names the same two. The published allow-list admits `bitbucket/<ws>/*`.

Enrolling a third repository took four rounds, and no command named the two lists that had to change:

1. `fugaro update` enrolled it, then warned:
   ```
   note: <ws>/<repo> runs on no shared profile: add profiles.standard-bitbucket (its resources and image) to the project's settings and update again
   ```
   The fix it names is wrong: the project already has a Bitbucket profile. What was missing was the repository in `profiles.standard.allow_repos`. `noteUnservedRepo` (`internal/cli/init_retire.go`) asks `ProfileToAdd` for a name, which returns a new name whenever `standard` exists, without checking whether an existing profile of that provider would admit the repository once it was on its list.
2. `fugaro project repos status <repo>` passed every row but `job-and-grant` (stale, separate issue), so it said nothing about `allow_repos` either.
3. After `fugaro project repos set --job-profile standard --allow-repos …`, the next `fugaro update` refused:
   ```
   projectpolicy: profiles.standard.claude_accounts: the profile admits bitbucket/<ws>/<repo>, and the account "<account>" does not: accounts.<account>.allow_data_to is …
   ```
   This is the first mention of `allow_data_to`.
4. `fugaro accounts allow <account> <ws>/<repo>`, then `fugaro update` again.

**Ask**

- When an existing profile of the repository's provider would serve it but its `allow_repos` doesn't list it, `update`'s note names that, with the line: `fugaro project repos set --job-profile standard --allow-repos <current list>,<repo>`.
- `fugaro project repos status` gets a row for each of the two lists: the profile's `allow_repos` and the profile's accounts' `allow_data_to`. Each failing row names its command, as the others do.
- `fugaro project repos add` either writes both, or prints both commands in its plan.


### #5530: launch: a workflow missing from workflow_images runs on the base job, though image map set and status say repo_images decides

**0.41.0, a project whose launches run on profile jobs.** The project's catalog has one entry, its default, and `workflow_images` maps the three existing repositories' `default` workflows to it. A fourth repository was enrolled.

1. Its first run landed on `fugaro-p-standard-base-…`, the job of the plain base image, not on the catalog entry the project maps everything else to. Nothing at launch said so. The run then failed for an unrelated reason, so the wrong image only showed in the execution's job name.
2. `fugaro image map set bitbucket/<ws>/<repo> <entry>` printed "the repository … runs the catalog entry <entry> from now on", and `fugaro update` published it to `repo_images`.
3. The launch still reads only `workflow_images` (`entry, switched := p.WorkflowImages[key]` in `internal/cli/project_job.go`). A workflow missing there runs on the base job. The `repo_images` entry would only become a `workflow_images` one through `update`'s job-model step, and that step plans nothing for a repository the update couldn't read (`4 repositories: 4 unread` here). So `image map set` reported success, and the next launch would still have run on the base image.

The workaround was adding `bitbucket/<ws>/<repo>/default: <entry>` to `workflow_images` by hand.

`project repos status` agreed with `image map set`: its `image-map` row said the repository "runs the project image catalog's entry <entry>, chosen by the catalog's default entry". That's not what a launch did.

**Ask**

- The launch resolves a workflow missing from `workflow_images` the way `image map set` and `status` describe: first `repo_images`, then the catalog's default. Alternatively, `image map set` writes the `workflow_images` keys for the repository's workflows itself.
- A launch that lands on the base job while the project has a default catalog entry says so in one line.
- `status`'s `image-map` row reports the entry a launch would use.


## #5217: the last two comments

Issue: A workspace pattern should be a whole enrolment.

### Comment by paulkore, 2026-12-14T22:14:48Z

**On 0.41.0, point 1 still fails when the default catalog entry isn't the base image.**

The project's catalog has one entry, a team image, marked `default: true`. A new repository admitted by `bitbucket/<ws>/*`, with no `workflow_images` key, launched on `fugaro-p-standard-base-…`, the plain base image's job, and not on the default entry's job. `project_job.go` treats a missing key as the base job (`entry = config.DefaultCatalogEntry` once `workflowRunsTheBaseJobImage` passes), so "runs on the default entry" holds only when the default entry is the base image itself. Details and the ask: #5530.

Two steps were still needed even with the pattern in the allow-list, because the profile's `allow_repos` and the account's `allow_data_to` listed repositories by name. Nothing pointed at those lists: #5528.


### Comment by paulkore, 2026-12-14T22:16:51Z

**On 0.41.0, an account's list still can't be a pattern when a profile names the account.**

With `profiles.standard.claude_accounts: [<account>]` and `claude_accounts.<account>.allow_data_to: [<ws>/*]`, `fugaro update` refuses:

```
projectpolicy: profiles.standard.claude_accounts: claude_accounts.<account>.allow_data_to holds "<ws>/*", a pattern, and this account's list is published as accounts.<account>.allow_data_to, which is exact: a wildcard admits every repository at a stroke, …
```

The refusal is in `internal/projectpolicy/accounts.go`, on the path that derives a profile's accounts, and it is still on `main`. #5442 lets a workspace pattern through `DeriveOwnAccountsAdmitting`, but not this path. So on a project whose profile names its account, every new repository still needs `fugaro accounts allow <account> <ws>/<repo>` plus an update. That is the per-repository step this issue set out to remove.

The same `update` also prints `removed allow_repos, claude_accounts, timeout_class from every policy profile: no release reads them any more`. Yet the local `profiles.<name>.claude_accounts` is what triggers this refusal. Either the key is retired and shouldn't block a publish, or it is live and the line shouldn't call it retired.

**Ask:** on this path, publish an account's workspace pattern the way #5442 does elsewhere (qualified with the profile's provider and bounded by the allow-list), or stop reading the retired `profiles.<name>.claude_accounts`.

**Update:** with the account's list back to exact names, the profile's own `allow_repos: [bitbucket/<ws>/*]` is refused next:

```
projectpolicy: profiles.standard.allow_repos[0]: "bitbucket/<ws>/*" carries a wildcard, and a profile that lists accounts must write exact repositories: … a wildcard makes the subset rule undecidable. Write the repositories themselves
```

So a project whose profile lists an account can't use a pattern in either list. Every new repository needs both lists edited, then an update.


## Context: #5442

Merged pull request "publish: an account's reach carries workspace patterns" (https://github.com/dimipaun/fugaro/pull/5442), merged 2026-12-13T21:31:58Z: plan task T8 of `workspace-pattern-enrolment`. It hands the project's `allow_repos` to `DeriveOwnAccountsAdmitting`, so an account whose `allow_data_to` is a workspace pattern is published as a provider-qualified pattern.
