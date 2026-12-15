# Cross-repository context: implementation plan

Builds [spec.md](spec.md) as amended by [reconciliation.md](reconciliation.md). **Status: plan only; nothing is implemented; no task is approved.** Each task needs the owner's own explicit go. Answers that shaped it: D4240 (`@<sha>` inside `context_repos`, not the recommendation), D4241 (pinned at launch), D4242 (Bitbucket through the proxy), D4243 (fan-out in core), D4244 (loud refusal on an old runner), D4245 (`--repo` plus `--repo-glob`, refuse above the parallel limit), D4246 (report only).

## Conventions

- Rules files: `.claude/rules/tests.md` (labels on new test files), `.claude/rules/credentials-service.md` (slice B), `CLAUDE.md` ("Things that bite").
- **Build-system agnostic**: no task, test, doc or skill names a build tool; fixtures use neutral repository names.
- Always: targeted tests only; no secret-shaped literal; hermetic fakes (`internal/gcpfake`, `gitprov/fake`); each CLI change updates the plugin skill that names the flag in the same task.
- Ask first: any change to `config.ProxiedGitSecretNames`, `allow_repos` semantics or the `fcr` claim's shape.
- Never: a write path to a context repository; a version gate in the launcher (D4244); a confirmation prompt; an edit under `.github/workflows/`.
- Release notes: each slice's last task adds a `docs/releases` entry whose `### For operators` is "run `fugaro update`" (images carry the runner).

## Global constraints and review focus

| Constraint | Pinned by |
| --- | --- |
| A context entry's ref is always a full 40-hex commit in the stored task; a branch name never reaches it | A0, A2 |
| The `fcr` claim and the policy admission carry `owner/name` only, never a ref | A2 |
| An older runner refuses an `@` entry loudly and names `fugaro update`, never reads the default branch | A0 (message), I-ref |
| A context repository is never pushed to, on either forge | A1, B1, I-bb |
| A Bitbucket context read is refused for a repository the claim does not name or the policy does not admit, one audit line each | B1, B2 |
| The run's own repository's proxy behaviour is unchanged | B1, B2 |
| A fan-out launches nothing if any member is refused or the set exceeds the parallel limit | F2 |

## Slice A: `context-ref` (GitHub)

### A0: the entry grammar
- Acceptance: `task.SplitContextRef(entry) (repo, sha string)` and `ContextReposProblem` accept `owner/name` and `owner/name@<40-hex>`, refuse any other `@` text, and `Validate` and the schema's `context_repos` items agree; the refusal for a bad ref names the entry. Claim and policy code use `repo` only.
- Files: `internal/task/task.go`, `internal/task/task_test.go`, `schemas/task.schema.json`, `schemas/schemas_test.go`, `docs/cross-repo-context/context-ref-grammar.md` (new).
- Interfaces: produces `SplitContextRef`; consumed by A1, A2.
- Tests: `TestContextRef*`, `TestTaskSchema*ContextRepos*`.
- Command: `go test ./internal/task/ ./schemas/ -run 'ContextRef|ContextRepos' -count=1`.
- Red step: an entry with a 40-hex ref is refused today by `ContextReposProblem`.
- Depends on: none.
- Commit: `feat(task): context repository entries may pin a commit (D4240)`.
- Reviewer tier: opus (a wire format over a security list, rigor `critical`; independent `fugaro review --pr N` before A1 and A2 launch).

### A1: the runner clones the pinned commit
- Acceptance: a run whose task holds `owner/name@<sha>` has `context/<owner>/<name>` checked out at that commit with push still disabled; an unreachable commit stops the run naming the entry and the cause; the system prompt names the commit.
- Files: `internal/runner/context_repos.go`, `internal/runner/context_repos_test.go`, `internal/runner/prompts.go`, `internal/runner/prompts_test.go`, `internal/gitops/gitops.go`.
- Interfaces: consumes `SplitContextRef`.
- Tests: `TestCloneContexts*Pinned*`, `TestContextRepoLines*`.
- Command: `go test ./internal/runner/ -run 'Pinned|ContextRepoLines|CloneContexts' -count=1`.
- Red step: a task with a pinned entry clones the default branch tip.
- Depends on: A0 (the grammar helper).
- Commit: `feat(runner): check a context repository out at its pinned commit`.
- Reviewer tier: standard.

### A2: the launcher resolves and records the ref
- Acceptance: `--context owner/name@ref` resolves `ref` with `git ls-remote` through `repourl.CloneURL` to a commit, stores `owner/name@<sha>`, prints `ref -> sha` in one info line, and mints the claim and admission from the name alone; an unresolvable ref refuses at launch naming the ref and the repository; the flag help and `docs/` name the `@`.
- Files: `internal/cli/run.go`, `internal/cli/launch_identity.go`, `internal/cli/run_context_ref_test.go` (new), `internal/cli/docs_context_test.go`, `plugin/skills/working/SKILL.md`.
- Interfaces: consumes `SplitContextRef`.
- Tests: `TestRunContextRef*`, `go test ./internal/cli/ -run Docs`, the plugin flag test.
- Command: `go test ./internal/cli/ -run 'ContextRef|Docs' -count=1 && go test ./plugin/... -count=1`.
- Red step: `--context a/b@main` is refused today as a bad entry.
- Depends on: A0 .
- Commit: `feat(cli): --context takes owner/name@ref, pinned at launch`.
- Reviewer tier: opus (writes the claim list).

### I-ref: end to end
- Acceptance: a fake-provider run launched with `--context` at a branch ends with the checkout at that branch's tip at launch time, after the branch moves; a runner built before A0 refuses the task with a line naming `fugaro update`; U1 (the fence's rule for commands in a context checkout) is read and recorded in `fence-note.md`.
- Files: `internal/cli/run_context_ref_e2e_test.go` (new), `internal/runner/context_ref_e2e_test.go` (new), `docs/cross-repo-context/fence-note.md` (new), `docs/releases/unreleased/context-ref.md` (new).
- Interfaces: consumes A1, A2.
- Tests: `TestContextRefEndToEnd`.
- Command: `go test ./internal/cli/ ./internal/runner/ -run ContextRefEndToEnd -count=1`.
- Red step: without A1's pinned checkout the test reads the default-branch tip.
- Depends on: A1, A2, A0.
- Commit: `test(context-ref): launch to clone at a pinned commit`.
- Reviewer tier: standard.

## Slice B: `bitbucket-context` (security path; owner's explicit word before any lands)

### B0: the proxy's context-read design
- Acceptance: a written design fixes (U3) the loopback path a run clones a context repository through, the refusal reason names, and that read-only is enforced by the rules and never by the token; `gitproxy.Identity` gains `ContextRepos` (a field, nothing reads it yet).
- Files: `docs/cross-repo-context/bitbucket-context-design.md` (new), `internal/gitproxy/identity.go`, `internal/gitproxy/identity_test.go`.
- Interfaces: produces the path shape, the identity field and the reasons.
- Tests: `TestIdentityContextRepos`.
- Command: `go test ./internal/gitproxy/ -run IdentityContextRepos -count=1`.
- Red step: the identity has no field today.
- Depends on: none.
- Commit: `feat(gitproxy): the context-read design and the identity field`.
- Reviewer tier: opus, independent review before B1 to B3 launch (it is the contract of the slice).

### B1: the rules serve a context read, read-only
- Acceptance: `Decide` admits git fetch and clone calls for a repository in `Identity.ContextRepos` and refuses every write, a repository outside the list, and the REST API for it; the run's own repository's verdicts are unchanged byte for byte.
- Files: `internal/gitproxy/rules.go`, `internal/gitproxy/rules_context_test.go` (new).
- Interfaces: consumes B0.
- Tests: `TestRulesContext*`, `TestRulesOwnRepoUnchanged`.
- Command: `go test ./internal/gitproxy/ -run 'RulesContext|OwnRepoUnchanged' -count=1`.
- Red step: a fetch of a listed repository is refused today (not a context repository).
- Depends on: B0 .
- Commit: `feat(gitproxy): read-only fetch of a named context repository`.
- Reviewer tier: opus, with a mutation check (drop the write refusal; a test must fail).

### B2: the service routes it and audits it
- Acceptance: the proxy resolves a context repository from the `fcr` claim, re-admits it against the published policy (U4), attaches the narrowest covering token for it, and writes exactly one audit line per refusal; a name not in the claim is refused.
- Files: `internal/credsvc/bitbucketproxy.go`, `internal/credsvc/bitbucketproxy_context_test.go` (new), `internal/credsvc/server.go`.
- Interfaces: consumes B0, `identitywire.RunScope.ContextRepos`.
- Tests: `TestBitbucketProxyContext*`.
- Command: `go test ./internal/credsvc/ -run BitbucketProxyContext -count=1`.
- Red step: a claim naming a second repository is served nothing today.
- Depends on: B0 .
- Commit: `feat(credsvc): serve a Bitbucket run's context repositories through the proxy`.
- Reviewer tier: opus; no token in any line or error.

### B3: the runner clones through the proxy
- Acceptance: on a Bitbucket run the runner clones each context entry (with its pinned commit) through the loopback forwarder with the push URL disabled; the GitHub-only runner check is replaced by a per-provider path; GitHub behaviour is unchanged.
- Files: `internal/runner/context_repos.go`, `internal/runner/context_repos_bitbucket_test.go` (new), `internal/runner/runner.go`.
- Interfaces: consumes B0's path and A1's pinned checkout.
- Tests: `TestCloneContextsBitbucket*`.
- Command: `go test ./internal/runner/ -run CloneContextsBitbucket -count=1`.
- Red step: the run stops at "is a GitHub repository" today.
- Depends on: B0 , A1 (same file, `context_repos.go`).
- Commit: `feat(runner): clone Bitbucket context repositories through the proxy`.
- Reviewer tier: opus.

### B4: lift the launch refusal
- Acceptance: `contextReposRefusal` no longer refuses Bitbucket; it refuses a repository the policy does not admit, a run on a job whose proxy is not switched on, and a mixed-provider list with the cause; the refusal text is under 140 characters.
- Files: `internal/cli/run.go`, `internal/cli/run_context_bitbucket_test.go` (new), `internal/cli/docs_context_test.go`.
- Interfaces: consumes B1 to B3 behaviour.
- Tests: `TestContextReposRefusalBitbucket*`, `go test ./internal/cli/ -run Docs`.
- Command: `go test ./internal/cli/ -run 'ContextReposRefusal|Docs' -count=1`.
- Red step: the current line "needs a GitHub repository" appears.
- Depends on: B1, B2, B3 (behaviour: a launch that passes must find a run that clones), A2 (same file, `run.go`).
- Commit: `feat(cli): --context on Bitbucket`.
- Reviewer tier: opus.

### I-bb: end to end, and the live check
- Acceptance: a Bitbucket fake run reads a context repository at a pinned commit through the proxy and a push attempt to it is refused with one audit line; `SECURITY.md` says Bitbucket context is proxy-enforced read-only, `website/content/security.md` regenerated; notes added.
- Files: `internal/cli/run_context_bitbucket_e2e_test.go` (new), `SECURITY.md`, `website/content/security.md`, `docs/gcp-live-checklist.md`, `docs/releases/unreleased/bitbucket-context.md` (new).
- Interfaces: consumes B1 to B4.
- Tests: `TestBitbucketContextEndToEnd`, the security docs tests.
- Command: `go test ./internal/cli/ -run 'BitbucketContextEndToEnd|DocsWebsiteSecurity' -count=1`.
- Red step: the end-to-end test fails on the refusal.
- Depends on: B1, B2, B3, B4.
- Commit: `test(bitbucket-context): launch to a read-only clone, and the security text`.
- Reviewer tier: opus.
- Owner-run: **Check 1250**, on the sandbox Bitbucket workspace and two of its repositories only, never `belong`: a run launched with one context repository clones it, a push to it through the proxy is refused, and a name outside the claim is refused; the owner types the command the checklist entry gives. No agent runs it.

## Slice C: `fan-out`

### F1: selecting consumers
- Acceptance: a pure function turns repeated `--repo` and `--repo-glob` values into a sorted, de-duplicated list of the project's known repositories; a glob matching nothing, a name the project does not know, and an empty result each refuse with the cause.
- Files: `internal/cli/fanout_select.go` (new), `internal/cli/fanout_select_test.go` (new).
- Interfaces: produces `selectFanOut`.
- Tests: `TestFanOutSelect*`.
- Command: `go test ./internal/cli/ -run FanOutSelect -count=1`.
- Red step: the function does not exist.
- Depends on: none.
- Commit: `feat(cli): select the repositories of a fan-out`.
- Reviewer tier: standard.

### F2: the launch
- Acceptance: `fugaro run --fan-out --repo-glob 'x/*' --context a/b@ref <brief>` plans every member, refuses above the project's parallel limit naming it, checks every budget, then launches one independent run per repository under one batch label with no link between them; any refused member stops the launch before the first run; the flag refuses with `--change-set`, `--pr`, `--attempts`; the launch prints the label.
- Files: `internal/cli/run.go`, `internal/cli/fanout.go` (new), `internal/cli/fanout_test.go` (new), `plugin/skills/parallelism/SKILL.md`, `internal/cli/docs_fanout_test.go` (new).
- Interfaces: consumes `selectFanOut`; reuses `checkMaxParallelFor` and `budgetPrecheck`.
- Tests: `TestFanOut*`, the plugin flag test, `go test ./internal/cli/ -run Docs`.
- Command: `go test ./internal/cli/ -run 'FanOut|Docs' -count=1 && go test ./plugin/... -count=1`.
- Red step: `--fan-out` is an unknown flag.
- Depends on: F1 (behaviour), A2 (same file, `run.go`).
- Commit: `feat(cli): fugaro run --fan-out`.
- Reviewer tier: standard; every stored task asserts a title (CLAUDE.md "every run has a title").

### F3: the report
- Acceptance: `fugaro runs ls --batch <label> --report` groups the batch's runs under **passed** (a pull request in the `ready` state) and **needs attention** (stalled, a failed run, a halted one), one line each, and `--json` carries the same with a new field; nothing in a stored record changes.
- Files: `internal/cli/runs.go`, `internal/cli/runs_report.go` (new), `internal/cli/runs_report_test.go` (new), `plugin/skills/working/SKILL.md`.
- Interfaces: reads the run records and the pull-request states CLAUDE.md names.
- Tests: `TestRunsReport*`.
- Command: `go test ./internal/cli/ -run 'RunsReport|Docs' -count=1 && go test ./plugin/... -count=1`.
- Red step: `--report` is an unknown flag.
- Depends on: F2 (behaviour: it reads what F2 labels), A2 (`SKILL.md` is shared with A2 and lands later).
- Commit: `feat(cli): a batch report of passed and needing attention`.
- Reviewer tier: standard.

### D1: docs and notes for slice C
- Acceptance: one short doc page and the release note name the fan-out, the pinned context ref and the report in one line each; `go test ./internal/cli/ -run Docs` passes.
- Files: `docs/cross-repo-context/usage.md` (new), `docs/releases/unreleased/fan-out.md` (new), `website/data/release-summaries.yaml`.
- Interfaces: none.
- Tests: the Docs filter and `npm run check` in `website/` only if website content changed.
- Command: `go test ./internal/cli/ -run Docs -count=1`.
- Red step: none (documents).
- Depends on: F2, F3, I-ref, I-bb (it describes them).
- Commit: `docs(cross-repo-context): usage and release notes`.
- Reviewer tier: standard (light-reviewer).

## Parallel execution

| Level | Tasks | Why together |
| --- | --- | --- |
| L0 | A0, B0, F1 | no dependencies, no shared file |
| L1 | A1, A2, B1, B2 | each needs only the L0 task's interface; A1 and A2 share no file; B1 and B2 share no file |
| L2 | B3, F2, I-ref | B3 follows A1 (`context_repos.go`); F2 follows A2 (`run.go`); I-ref follows A1 and A2 |
| L3 | B4, F3 | B4 follows A2, B3 (`run.go`); F3 follows F2 |
| L4 | I-bb | needs B1 to B4 |
| L5 | D1 | describes all |

**Critical path:** A0, A1, B3, B4, I-bb, D1, then the owner's Check 1250 (B1 and B2 run beside it; B4 waits on them).

### Shared files

| File | Writers, by level |
| --- | --- |
| `internal/cli/run.go` | A2 (L1), F2 (L2), B4 (L3) |
| `internal/runner/context_repos.go` | A1 (L1), B3 (L2) |
| `plugin/skills/working/SKILL.md` | A2 (L1), F3 (L3) |
| `internal/cli/docs_context_test.go` | A2 (L1), B4 (L3) |

No level holds two writers of one file.

## The dependencies broken and kept

Decoupling is on (`planning.decoupling` = true).

- **Interface-only edges, and why no contract task stands on them.** A1 and A2 need only A0's grammar; B1, B2 and B3 need only B0's path shape, identity field and reason names. Each is already a small first task (A0 is real code, B0 a document and one field) and nothing is stubbed, so a separate contract plus an integration task would add two tasks and shorten no path: the dependents already run side by side at L1. `fugaro plan graph` also refuses a contract whose consumer is the root of the chain it replaced, which B1 would be. The graph therefore records no decoupling entry and the read reports no gain to claim.
- **Kept**, with the reason: B3 on A1 (both write `context_repos.go`) and F2 and B4 on A2 (all write `run.go`): the order is the file, not a result; B4 on B1 to B3 (a launch that passes must meet a run that clones: behaviour); F3 on F2 (it reads the label F2 writes: data); D1 on everything (it documents behaviour); I-ref and I-bb on their sides (they wire them).

## Changes to B0 anticipated

If B1 finds that the REST read of a context repository must be admitted (for example a pull-request lookup), B0's reason names change; the change reaches B2, B3 and B4, and a launched one is reached by a follow-up run on its pull request naming `bitbucket-context-design.md` by path. A tag that resolves to a non-commit object would likewise amend A0's grammar and reach A1 and A2.

## Checks the plan takes

Block reserved: Checks 1250 to 1259.

| Check | What | Who |
| --- | --- | --- |
| 1250 | Bitbucket context read and refused push through the proxy, sandbox workspace only | the owner |

## After-deploy steps

None beyond `fugaro update`: images carry the runner, the service is deployed by `update`. Each slice's release note says so. A Bitbucket installation's context reads need the proxy switched on for the repository, which the refusal names.

## Considered and declined

- A `context_refs` map (D4240 chose the inline form; its cost is T1, accepted by D4244).
- A launcher version gate (D4244).
- Orchestrator items for bumps (D4246); a queue for fan-outs over the parallel limit (D4245).
- One run writing several repositories and a run-scoped artifact store (out of scope; D613 stands).
