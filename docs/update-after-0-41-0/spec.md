# The 0.41.0 update reads every repository

Owner: Dimi Paun. Written 2026-12-14 from the owner's words: "let's do a spec that covers these issues", and the four issues below as filed, unchanged.

## Issues

### #5495: 0.41.0 update: the checkout stage resolves fugaro.yaml without the project layer, so every profile-naming repository is unread

**0.41.0, `fugaro update`, Bitbucket repositories whose `fugaro.yaml` names a profile from the published project layer.** The checkout stage rejects every such file, so it leaves every repository unread:

```
= layer the local layer file …/<project>.layer.yaml is the published project layer (generation …)
– checkout 3 repositories: 3 unread; skipped here: <ws>/<a>, <ws>/<b>, <ws>/<c>: cloud (the repository could not be read)
<ws>/<a>: unread: its fugaro.yaml is not valid: workflows.default.profile: names profile "maven-service", but profiles come from the project layer (fugaro/project-layer.yaml in the runs bucket of gcp_project), and none... (truncated)
```

The file has `gcp_project:`, and the layer the same update just confirmed as published defines the profile. `fugaro validate` in the checkout passes, and a launch applies the layer (`commands: from profile maven-service`). The message comes from `layerlessProblems` (`internal/config/resolve.go`), so this stage seems to resolve the remote `fugaro.yaml` with no layer.

**Expected:** the checkout stage resolves each repository's file with the project's published layer, as `validate` and the launch do.


### #5496: 0.41.0 update: a repository with no .fugaro/recipes/ is left unread by the secrets stage (Bitbucket listing error)

**0.41.0, `fugaro update`, Bitbucket repositories with no `.fugaro/recipes/` directory.** The secrets stage leaves every repository unread:

```
– secrets 3 repositories: 3 unread
<ws>/<a>: unread: its .fugaro/recipes/ could not be read: reading .fugaro/recipes: listing the directory at <sha>: GET /2.0/repositories/<ws>/<a>/src/<sha>... (truncated)
```

None of the repositories has a `.fugaro/recipes/` directory. The same update's lift stage says so: "no repository this project lists still writes a lifted key or keeps .fugaro/recipes/". So the listing probably gets a 404 for the missing directory, and the stage treats it as an error rather than as "no recipes". The cause is cut off in the update log as well (`... (truncated)`), so I can't confirm the status code.

**Expected:**
- A missing `.fugaro/recipes/` is an empty list, not an unread repository.
- The update log keeps the whole error line.


### #5497: update: the origin fugaro.yaml check fetches main, ignoring the project's base_branch

**0.41.0, `fugaro update` from a checkout of a repository whose base branch is `master`.** The base branch is set project-wide (`fugaro settings set base_branch master --layer local`), not in the repository's `fugaro.yaml`. The update warns:

```
Warning: couldn't check origin/main's fugaro.yaml for project: <project> (git fetch --quiet origin +refs/heads/main:refs/remotes/origin/main: exit status 128: fatal: couldn't find remote ref refs/heads/main); runs read it from there
```

`baseProjectWarning` is called with `cfg.Git.BaseBranch` (`internal/cli/init.go`), which is the file's value or `main`. It isn't the effective base a launch computes (file, then `repos.<r>.base_branch`, then the project's `base_branch`, then `main`). Launches use `master` correctly.

**Expected:** the check fetches the effective base branch, the one runs read `fugaro.yaml` from.


### #5499: Person proxy: a src listing's second page is refused (Bitbucket's page cursor isn't digits), reported as path_malformed

**0.41.0, `fugaro image build <entry>`, where the entry's context is the root of a Bitbucket repository with more than 100 files.** #5293 fixed the root listing, and the first page now returns 200. The second page is refused:

```
GET /v1/bitbucket/proxy/2.0/repositories/<ws>/<repo>/src/<sha>/?pagelen=100&max_depth=100            200
GET /v1/bitbucket/proxy/2.0/repositories/<ws>/<repo>/src/<sha>/?max_depth=100&pagelen=100&page=67sER 400
{"error":"request_refused","message":"the request is refused before any credential is read: path_malformed"}
```

There are two problems:

1. **Bitbucket's page token is refused.** Bitbucket pages a `src` listing with an opaque cursor (`page=67sER`, taken from the body's `next`), not a page number. `validParam` (`internal/gitproxy/rules.go`) accepts only digits for `page`, so any listing longer than one page fails. Other reads that follow `next` may have the same problem.
2. **The refusal gives the wrong reason.** On the trailing-slash branch, `Classify` replaces any error from `classifyPath` with `ReasonPathMalformed`: `if err != nil || req.Call != CallSrcRead { return …PathMalformed }`. So the real reason (`call_not_allowed`, a query value) shows up as a malformed path.

**Expected:**
- `page` on a `CallSrcRead` accepts Bitbucket's cursor shape. For example, a bounded token of `[A-Za-z0-9_-]` (it is opaque to Bitbucket's clients too).
- The listing branch passes `classifyPath`'s own refusal through unchanged.

