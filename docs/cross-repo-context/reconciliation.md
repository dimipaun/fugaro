# Cross-repository context: reconciliation

Reconciles [spec.md](spec.md) (issue #5523, owner: paulkore, 2026-12-14) against `origin/main` at `762e5d18d0`, checked 2026-12-15. **Where this disagrees with `spec.md`, it wins.**

## Scope (the owner's narrowing, 2026-12-15)

The spec's Ask 1 is in; its Ask 2 (one run writing several repositories) stays declined (D613, `docs/forge-authorship-images/`), as does "build the upstream once into a run-scoped store". Three modules, built in this order:

| Module | Responsibility | Depends on |
| --- | --- | --- |
| `context-ref` | `--context <owner>/<name>@<ref>` on GitHub: the context repository is cloned at that commit | none |
| `bitbucket-context` | read-only context repositories on Bitbucket, with or without a ref | `context-ref` (the entry grammar) |
| `fan-out` | one brief, many consumer repositories, one independent run each, one report | none (it forwards `--context` as is) |

**Build-system agnostic.** Nothing in code, docs, skills or tests names a build tool. The engine only puts a repository at a commit beside the run's own checkout. What builds it is the repository's own `fugaro.yaml` commands (CLAUDE.md: repo-specific behaviour lives there).

## Assumptions

- "Unmerged branch" means any ref the launcher can read: a branch, a tag or a commit.
- A consumer's pull request staying a draft while it names an unreleased upstream is the existing draft behaviour; no new hold is built (see D4246).
- The launcher's terminal can read the context repository (it holds the user's own git credentials); an agent session on a managed project is the same.

## Findings

| # | Class | Finding | Consequence |
| --- | --- | --- | --- |
| F1 | Already built | GitHub read-only context repositories exist: `task.Spec.ContextRepos` (max `MaxContextRepos` = 5, `internal/task/task.go:1165`), `cloneContextRepos`/`cloneContexts` (`internal/runner/context_repos.go`), the service mint `ContextTokenPath` (`internal/credsvc/github.go:109`), the launcher gate `contextReposRefusal` (`internal/cli/run.go`). | The spec's "needs `--context` at a ref" is a delta on this, not a new feature. |
| F2 | Wrong | The spec says `--context` "clones only the default branch". True of the code: `cloneContexts` ends in `CheckoutRef(ctx, "HEAD")`. | `context-ref` changes that line; nothing else in the clone changes. |
| F3 | Gap | A context entry is a canonical `owner/name`, checked by `ContextReposProblem` and the schema's `context_repos` items (`schemas/schemas_test.go:4562`). No ref has a place in it. | D4240: the grammar grows to `owner/name@<sha>`. |
| F4 | Gap | The claim the service reads (`RunScope.ContextRepos`, the `fcr` claim, `internal/identitywire/runscope.go:142`) holds canonical names. The service never reads the task. | The ref lives in the task only; the launcher strips it for the claim. The service needs no change for refs and sees none. |
| F5 | Constraint | GitHub-only in three places: the launch refusal (`internal/cli/run.go`, "`--context needs a GitHub repository`"), the runner check (`cloneContextRepos`: `providerKind != GitHub`) and the mint route. | `bitbucket-context` lifts the first two and replaces the third with a proxy read (F6). |
| F6 | Design fact | A Bitbucket run holds no forge token: its git and API calls go through a loopback forwarder to the service's Bitbucket proxy, which rebuilds the upstream URL from the **one** canonical repository the run's claims name and applies `gitproxy` rules (`internal/credsvc/bitbucketproxy.go`, `internal/gitproxy/rules.go`; `Identity.ReadOnly` exists). | Read-only for Bitbucket context is **enforced by proxy rules**, not by a narrowed token: the token the proxy attaches may be able to write, the run never holds it. A context repository is a second repository the proxy may serve, for reads only, and only if the `fcr` claim names it and the policy admits it. This is a security path. |
| F7 | Gap | There is no read of another repository's ref. `gitprov.Provider` has none (only `HeadSHA` of a pull request). | D4241: the launcher resolves with `git ls-remote` on the user's machine, through `repourl.CloneURL`; no provider method is added. UNVERIFIED U2. |
| F8 | Name clash | `--ref` already means the run's own base branch. | The context ref rides on the `@` of `--context` only; `--ref` is unchanged. |
| F9 | Overlap | `--change-set` (`ee/`, Subscription Edition, 2 to `MaxChangeSetMembers` = 5, linked pull requests, `coordinator settle` GitHub-only) launches runs per repository, but links them. `--batch` is a label only. | The fan-out is independent runs, so it is core, with no link and no settle. It reuses the change set's launch shape (plan every member, `checkMaxParallelFor`, `budgetPrecheck`, then launch). |
| F10 | Existing | `runs ls --batch <label>` and `fugaro watch` already group runs by batch (`internal/cli/runs.go:399`). | The fan-out sets a batch label; the report is a view over it, not a new store. |
| F11 | Constraint | A launcher-resolved SHA, not a moving branch, is what makes a retry and a follow-up see the same upstream. | D4241. The task holds the 40-hex commit; the launch line prints `ref -> sha`. |
| F12 | Constraint | Plugin tests check every command and flag a skill names against the CLI; docs are pinned. | Each CLI change carries its skill and doc change (task D1). |
| F13 | Constraint | A context checkout is a normal directory on disk, read-only in the sense that no push can target it. Whether a run's fenced commands may run inside it is the fence's rule, not checked here. | U1. |

## Decisions

| # | Question | Recommendation | Answer |
| --- | --- | --- | --- |
| **D4240** | How does a context ref travel in the task? | A new `context_refs` map beside `context_repos`; old runners ignore it. | **2026-12-15: NOT THE RECOMMENDATION.** `owner/name@<sha>` inside `context_repos`. Why: one list, one place to read. Follow-through: `ContextReposProblem`, `Validate`, the schema pattern and the claim's name-stripping change together (tasks C-ref, A2); an older runner refuses such a task (T1, D4244). |
| **D4241** | Is the ref pinned at launch? | Resolve to a SHA at launch. | **2026-12-15: as recommended.** The stored entry's ref is always a full 40-hex commit; a branch name never reaches the task. |
| **D4242** | How does a Bitbucket run read context repositories? | The existing proxy, read-only. | **2026-12-15: as recommended.** F6. Plan slice B; security path, opus review, and the owner's explicit word before it lands. |
| **D4243** | Where does the fan-out live? | Core, a flag next to `--change-set`. | **2026-12-15: as recommended.** No `ee/` coordinator. |
| **D4244** | An older runner meets an `@` entry. | Accept its loud refusal; no launch-side version gate. | **2026-12-15: as recommended.** The refusal is the one case the rules allow a gate for (an old reader would otherwise silently read the default branch). The runner's message names `fugaro update`. No `*Since` gate code. |
| **D4245** | How does a fan-out name its consumers, and its size limit? | Repeated `--repo` plus `--repo-glob` over the project's known repositories; refuse above the project's parallel limit, naming it. | **2026-12-15: as recommended** (both). Nothing waits, nothing partial launches. |
| **D4246** | Does the fan-out file orchestrator items for the later dependency-bump follow-ups? | No; report only. | **2026-12-15: as recommended.** A bump is an ordinary follow-up run. "Upstream released" is forge and build-system specific and stays out of Fugaro. |

## Open tensions

| # | Tension |
| --- | --- |
| **T1** | D4240 (a ref inside a list every reader validates) pulls against "independent components ignore what they do not know". Resolved by D4244: the refusal is loud, never a silent default-branch read. Confirm at implementation that the refusal text names the update. |

## Open items

None.

## UNVERIFIED

| # | Claim not checked |
| --- | --- |
| U1 | Whether the verify stage's command fence allows a command to run in a context checkout and to write build output there. Task I-ref reads the fence's code and records it. |
| U2 | That `git ls-remote` with the launcher's credentials reaches both forges for a private repository (an agent session's credentials in particular), and that `git fetch <sha>` of an unreferenced-by-branch commit works on both forges. |
| U3 | The exact Bitbucket proxy path and rule shape for a second repository's read: settled by contract task C-bb against `gitproxy.Classify`, not here. |
| U4 | Whether the policy's admission (`runRepoAdmission`) already covers a context repository on Bitbucket or only the run's own repository. |
