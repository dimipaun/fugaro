# Refreshing a code graph

A generated file every run reads but no run should rewrite, such as a code graph, is kept fresh by one scheduled refresh run. Every other coding run leaves it alone.

## Mark it read-only (**per repository**)

In `fugaro.yaml`:

```yaml
readonly_paths:
  - graphify-out/**
```

Before its final push, its early draft, a verified tip and a pause, a coding run puts any path it changed under these globs back to the content it started from, in one commit, and names them in its pull request. A checkpoint carrying such a change is skipped; a change merged in from the base branch is kept. It reads the list from its start commit, so an edit to `fugaro.yaml` in the same run does not switch it off. This guards against conflicts; it is not a security fence.

## The refresh run (**per repository**)

Write the brief to a file, for example `refresh-graph.md`:

```markdown
# Task: Refresh the code graph
Run `graphify update`, commit graphify-out/ and stop. Change nothing else.
```

Launch it:

```bash
fugaro run --repo <repo> --write-readonly --title "Refresh the code graph" --task-file refresh-graph.md
```

`--write-readonly` lets this one run change the read-only paths. A follow-up on its pull request starts from the refreshed graph, so it keeps it.

## Schedule it

With cron, nightly at 03:00:

```cron
0 3 * * * cd /path/to/checkout && fugaro run --repo <repo> --write-readonly --title "Refresh the code graph" --task-file refresh-graph.md
```

Or run it by hand.

## LFS and Bitbucket

A graph stored with Git LFS is uploaded before every push. On a Bitbucket repository behind the credentials service, the upload passes only for the run's own branch, as a push does.
