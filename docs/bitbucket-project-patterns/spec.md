# Spec: Bitbucket project patterns

Owner, 2026-12-21. Written in session from the owner's request.

## Goal

Wherever a repository pattern accepts a whole Bitbucket workspace (`<ws>/*`), it also accepts one project of that workspace:

```
bitbucket/<ws>/*           every repository of the workspace (unchanged)
bitbucket/<ws>/<KEY>/*     every repository of project KEY
```

## Why

Bitbucket organises a workspace into projects, and a common way to retire repositories is to move them into an archive project. Today the only patterns are the whole workspace or named repositories. `bitbucket/<ws>/*` admits the archive project too, and `exclude_repos` (repos-add-bulk, D4371–D4373) keeps it out of a bulk enrolment only, never out of admission. A project pattern lets a project admit exactly the projects it works in, and it lines up with Bitbucket project access tokens, which already cover one project.

## Scope

1. **Admission.** A project pattern is accepted and honoured everywhere a workspace pattern is: the project's `allow_repos`, the Bitbucket token's coverage, `claude_accounts.<name>.allow_data_to` and account reach, and the `allow_data_to` lists of `project_secrets` and `workflow_secrets`. A repository is admitted by it while it is in that project.
2. **Spelling.** No marker: on Bitbucket, a third path segment is the project. Bitbucket has no nested repositories (every repository is `<ws>/<slug>`), so the reading is unambiguous on that provider.
3. **`exclude_repos`.** The plain form is accepted there too. The `@KEY` form that shipped keeps working, and `fugaro update` rewrites it to the plain form.
4. **Workspace patterns stay.** `bitbucket/<ws>/*` is still accepted; nothing is migrated.

## Constraints

- Project membership is not in a repository's name, so a match needs the repository's project from Bitbucket. The credentials service already has a cached project lookup (`bbtokens.ProjectLookup`).
- `fugaro update` is the whole upgrade, safe with runs in flight.
- No prompt anywhere.
- The concepts stay orthogonal: no infrastructure that scales with the number of projects.
