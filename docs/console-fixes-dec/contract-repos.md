# The repos contract (C-REPOS)

Task **C-REPOS** of [implementation-plan.md](implementation-plan.md). What it fixes is how a run's
repositories are named (D3705, F10, F13): the field the runner writes, the row field the console and
the CLI read, and the shortening rule both sides answer with. The rule lives in
[`internal/watch/repos.go`](../../internal/watch/repos.go) (`ShortRepos`) and in
[`console/src/shared/repos.ts`](../../console/src/shared/repos.ts) (`shortRepos`), each with its test
(`internal/watch/repos_test.go`'s `TestShortRepos`, `console/test/unit/repos.test.ts`) running the
same table.

**What this contract is not.** It is the field, the name and the rule, not the wiring. The rules
that admit the child are **FL1**'s, the runner that writes it is **FL2a**'s, the `--json` rows are
**FL3b**'s and **FL2b**'s, the Live screen is **FL6**'s, and **I-REPOS** joins them end to end. Each
reads this document and none reads another's code.

## The field

A run writes exactly one repository. The others it **reads and never writes** are its *context
repositories* (F10). The launcher records them on the task, and the runner writes them on the live
registry entry as `contextRepos` (U2):

| Field | Kind | Where | Reading |
| --- | --- | --- | --- |
| `contextRepos` | array of string | `/agents/<slug>/<run>`, `budget.AgentEntry.ContextRepos` | the run's read-only repositories, in the task's own order, exactly as the token's `fcr` claim carries them (`budget/token`). Absent when the run recorded none. |

The key is camelCase, like the entry's other children (`repo`, `prUrl`, `requestedBy`); the rules
that admit it are FL1's. Rules deployed before the child refuse it; Start then drops it and registers
the run, as it does for `recipe` (FL2a). **Absent is "the run recorded none"**, never "this run may
write them": a run with no context repository and a run whose rules dropped the child read the same,
and neither is a claim about what it may write.

## The row field

`watch --json` and `runs ls --json` rows carry the run's repositories as **`all_repos`**, beside the
existing `repo` (D3705 as amended):

| Field | Kind | Reading |
| --- | --- | --- |
| `all_repos` | array of string | the written repository first, then the context repositories, in the order the cell shortens them. |

The name is `all_repos` and not `repos` because `watch --json` already has a top-level `repos[]` —
the per-repository budget objects — and the console classes a key by its bare name
(`WIRE_TEXT_CLASSES`). One name carrying two meanings would draw a budget object as a repository. A
field never changes meaning (CLAUDE.md): `repo`, `slug` and the top-level `repos[]` keep theirs, and
this is a new name beside them. The rows are FL3b's (`watch --json`) and FL2b's (`runs ls --json`);
the console classes the value as repository names.

## The shortening rule

One repository is `owner/name`; **its segment** is the text after the last `/`, or the whole name when
it has none. `ShortRepos(repo, context, max)` and `shortRepos(repo, context, max)` answer one string:

1. The names are the written repository first, then the context repositories in order, without
   duplicates and without empty names.
2. A name is written as its segment, **unless another name of the same run shares that segment** —
   then it keeps its owner, so two repositories never read as one.
3. The first `max` names are written, joined by `", "`; when more names remain, they are the count
   after `" +"`. `max <= 0` writes them all.
4. A run with no repositories is `""`.

| `repo` | `context` | `max` | cell |
| --- | --- | --- | --- |
| `o/api` | `o/web`, `o/db`, `o/ui` | 2 | `api, web +2` |
| `o/api` | `o/web` | 2 | `api, web` |
| `o/api` | `o/db`, `o/web`, `o/ui` | 2 | `api, db +2` |
| `o/api` | `o2/api`, `o/web` | 2 | `o/api, o2/api +1` |
| `o/api` | `o/web`, `o2/api` | 2 | `o/api, web +1` |
| `o/api` | `x/web`, `y/web` | 2 | `api, x/web +1` |
| `o/api` | `o/api`, `o/web` | 2 | `api, web` |
| `api` | `web`, `db` | 2 | `api, web +1` |

The owner is what tells two same-named repositories apart, so it stays where it is needed and nowhere
else; the first name is the one the run writes and the rest are read-only, which the cell does not
spell — a viewer that has to know reads `all_repos`, where the order is the same.

## What each side may rely on

These are readings, not conveniences: each is a case in both tests.

1. **The first name is the repository the run writes.** The rest are read-only context repositories.
   A consumer must not read a later name as written, and the server side must put the written
   repository first.
2. **`all_repos` is the row field's name, and the order is the cell's order.** `watch --json` and
   `runs ls --json` agree on it; the console reads it when present and draws the run's `repo` when it
   is absent (an older CLI's row).
3. **The collision rule reads every name of the run, not only the ones written before `+N`.** A
   segment shared with a name after the cut still keeps the owner on the name before it, so a name
   is spelled the same way at any `max`.
4. **The two implementations are held value for value.** `ShortRepos` and `shortRepos` run the same
   table (`internal/watch/repos_test.go`, `console/test/unit/repos.test.ts`); a cell that reads one
   way in Live and another in `fugaro watch` is the F13 defect this contract closes.
5. **The cell is display text.** A repository name reaches the console as untrusted CLI output and is
   drawn through a `TEXT_CLASSES` class (FL6); the shortening rule is not a sanitiser and refuses no
   name.
