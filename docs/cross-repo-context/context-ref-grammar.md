# Context entry grammar

An entry of a task's `context_repos` is one of:

- `owner/name`: the default branch.
- `owner/name@<sha>`: `<sha>` is a full 40-character lowercase hex commit.

Any other `@` text is refused, and so is a repository named twice, bare or pinned. A branch or tag never reaches a stored task: the launcher resolves it to a commit first (D4251).

`task.SplitContextEntry` splits an entry; `task.ContextEntryProblem` checks it. `task.ContextReposProblem` stays names-only: the credentials service validates the `fcr` claim with it, so it never accepts a ref, and an older reader refuses an `@` entry instead of reading the default branch (D4254).

`fugaro run --context owner/name@ref` takes a branch or tag: the launcher reads it with `git ls-remote` (the exact branch, else the tag, peeled when annotated; both or neither is refused; a commit is refused), stores `owner/name@<sha>` and prints `ref -> sha`. The claim and the policy admission carry `owner/name` only.
