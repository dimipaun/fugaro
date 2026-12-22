# Fixes after 0.45.1: eight issues

Owner: Dimi Paun. Written 2026-12-21 from the owner's words: "create spec for issues 6109 6111 6113 6122 6126 6140 6148 6162", the issues below, as filed, unchanged.

## #6109: setup: the rigor question labels pro "(default)" although the question has no default

`fugaro setup --create-project` asks the rigor mode with no suggestion: Enter takes nothing, and the prompt says so ("type one of the modes above (this is the one question with no suggestion)"). Yet the list labels `pro` as `(default)` (`rigorChoices`, `internal/cli/setup.go`):

```go
{mode: rigor.Pro, note: "(default)"},
```

Next to a question that has no default, the label reads as "press Enter for pro", which is exactly what the prompt then refuses. It is true in another sense (`pro` is `rigor.Default`, what a project that states no mode runs), but that is not what the person at the prompt is being told.

A label that says why `pro` is listed first without promising a default answer, for example `(standard)`, `(common)` or `(what a project with no mode runs)`. The other three notes (`less spend`, `cheapest`, `most review`) stay.


## #6111: troubleshoot: accept --project like the other project commands

`fugaro troubleshoot RUN-ID` takes no `--project`:

```
$ fugaro troubleshoot setup-<id> --project <name>
fugaro: unknown flag: --project
```

On a machine with two project configs, run outside a checkout, the only way to select one is `FUGARO_PROJECT=<name> fugaro troubleshoot ...`. Every command a person runs next to it (`setup`, `update`, `doctor`, `image build`, `project repos add`) takes `--project`, and the run ID it is given is often a `setup --project <name>` run's, so the flag is the one the person just typed.

Expected: `troubleshoot` accepts `--project` (and `--config`) like the other project commands.


## #6113: setup --create-project: remove the default compute account's roles/editor

A project made by `fugaro setup --create-project` keeps GCP's default grant of `roles/editor` to the Compute Engine default service account (`<number>-compute@developer.gserviceaccount.com`). `fugaro doctor` then flags it (`default-service-accounts`) and prints a `gcloud projects remove-iam-policy-binding ... --role=roles/editor` line for the owner to run.

Setup created the project, so nothing else can depend on that grant yet. Expected: `--create-project` removes the default accounts' primitive roles as part of the project step (or the installation root does, for a project with `fugaro_created=true`), so a fresh project passes doctor's check without a manual `gcloud` step.


## #6122: repos add with a pattern: print the listed count and one progress line per repository

`fugaro project repos add 'bitbucket/<ws>/*'` prints nothing between the project line and the final plan. On a workspace of a hundred-odd repositories it reads each one through the credentials service (the base branch, then `fugaro.yaml`), about 5 seconds a repository, so the terminal and the command log stay silent for several minutes and look hung. The only way to see it is working is the credentials service's request log.

## Asked for

1. Once the pattern is listed, one line with the count: how many repositories the pattern listed, how many `exclude_repos` dropped, and how many will be read. For example:
   ```
   listed 118 repositories in bitbucket/<ws>/*: 21 excluded (@AR), 97 to read
   ```
2. One line per repository as it is read, with its position and its result, written to the screen and the log as it happens rather than collected for the end:
   ```
   [ 12/97] <ws>/payments-api           enrolled (default workflow)
   [ 13/97] <ws>/legacy-reports         skipped: no fugaro.yaml on the base branch
   ```

The final plan and summary stay as they are; under `--json` the per-repository lines go to stderr (or are left out) so the document is unchanged.


## #6126: catalog build: the context is read one file per request (whole repository for context: .), and .dockerignore is not honoured

A catalog entry whose `source.context` is the repository root (`.`) makes `fugaro image build <entry>` read every file of the repository through the credentials service's Bitbucket proxy, one request per file, before it submits the build. On a 255-file repository that is about 0.5 s a file, roughly two minutes of the command's 158 s, with no output while it happens; it grows with the repository, and the nightly check re-reads it the same way.

## Why it reads everything

`contextHash` (`internal/catalog/fetch.go`) reads the context tree with `TreeReader.Tree` and digests the bytes of every file (`contextDigest`, D1401), so the nightly check can tell a moved context from a still one. The digest needs every file's content, and the Bitbucket tree read fetches each file separately. The Cloud Build then clones the source again on its own (`catalog-clone`).

Narrowing `context` is often not possible: here the Dockerfile copies three separate top-level folders (its own folder plus two script folders), so the context has to be `.`, and about half the files it reads are never used by the image. Fugaro does not read `.dockerignore` (nothing in the tree does), so there is no way to leave them out.

## Asked for

Any of these would help; the first is the biggest win:

1. Read the context in one request: on Bitbucket, the repository archive at the commit (`/get/<commit>.tar.gz` style download through the proxy), digested in memory; on GitHub, the tree API's blob SHAs, which identify file content without downloading it.
2. Honour a `.dockerignore` at the context root, both for the digest and for the build, so a repository can keep unrelated folders out.
3. Print one progress line while the context is read (`reading context <repo>@<commit>: 120/255 files`), so the command does not look hung.


## #6140: run --draft: keep the pull request a draft whatever the verdict

A run ends its pull request `ready` whenever its tests pass and the senior review says ship. There is no way to ask for a draft instead, and sometimes that is the point of the run:

- an experiment or a spike whose pull request is not meant to merge;
- a change that depends on another repository's unmerged branch (`--context owner/name@branch`), which D4257 leaves `ready`, while the person would rather hold it until the upstream merges;
- work the person wants to look over before reviewers are requested (they are requested when the pull request becomes ready).

Today the only thing that leaves a pull request a draft is `--change-set`, as a side effect of its settle step.

## Asked for

`fugaro run --draft`: the run does everything as usual (tests, review rounds, fixes), records its outcome and verdict as it would, but leaves the pull request a draft and requests no reviewers. The status section says it was kept a draft on request, so it does not read as stalled. A follow-up (`--pr N`) carries the flag only when given again.

On a host with no drafts, it marks the title `[DRAFT]`, as a draft outcome does today.


## #6148: run branches: a subject slug after the run ID (fugaro/<run-id>--<slug>)

Every run pushes `fugaro/<run-id>` (`fugaro/20260105-093047-c21e`). With many runs on a repository, those branches are hard to tell apart wherever a person picks a branch by name: a CI system's "run pipeline on branch" drop-down, a branch list, a `git branch -r` listing. Only the time and a random suffix distinguish them.

## Asked for

A short subject suffix after the run ID, taken from the run's title:

```
fugaro/20260105-091522-7f3a--add-a-currency-rounding-helper
fugaro/20260105-093047-c21e--fix-the-retry-delay-in-the-poller
```

- A double dash separates the run ID from the slug, so the boundary reads at a glance and the slug, which never contains `--`, can never be mistaken for part of the ID.
- The slug is the title lowercased, reduced to `[a-z0-9]` words joined by single `-`, capped at about 40 characters (cut at a word boundary), with no leading or trailing `-`. A title that leaves nothing gives no suffix.
- Only new branches get it; a follow-up (`--pr N`) keeps pushing its pull request's existing branch.
- The run ID stays first and has a fixed shape (`YYYYMMDD-HHMMSS-xxxx`), so reading it back is unambiguous: the one parser (`internal/task/task.go`, which strips `fugaro/`) takes the first 20 characters after the prefix, and the push guard (`gitops.RunBranchPrefix` check in `internal/gitops/gitops.go`) accepts `fugaro/<run-id>` and `fugaro/<run-id>--<slug>`.
- The slug's character set leaves nothing in a title able to make an unsafe or invalid ref.


## #6162: apply: say when the project layer has unpublished changes, and name config publish

## What happens

After editing the project layer locally (a profile's `commands.test`), `fugaro config status` reports the layer as changed and not yet published:

```
{ "document": "layer", "published": true, "unpublished": true, ... }
```

`fugaro apply --project acme -m "..."` then prints only:

```
Nothing to apply.
```

and `fugaro apply --status` reports `"pending": []`. Nothing says the layer change is waiting, or which command publishes it (`fugaro config publish`, with `--executable-changes` for a profile's commands). An operator who reasonably expects `apply` to "apply what I changed" is left believing the change is live.

## Asked for

When the local layer has unpublished changes, `fugaro apply` (and `apply --status`, including its `--json`) says so in one line and names the command, for example:

```
Nothing to apply. The project layer has unpublished changes here: fugaro config publish --executable-changes
```

(`--executable-changes` only when the diff touches a key that runs as shell.) `apply` itself keeps not publishing the layer.

