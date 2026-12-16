# Cross-repository context: implementation plan

Builds [spec.md](spec.md) as amended by [reconciliation.md](reconciliation.md). **Status: plan only; nothing is implemented; no task is approved.** Each task needs the owner's own explicit go. Answers that shaped it: D4250 (`@<sha>` inside `context_repos`, not the recommendation), D4251 (pinned at launch), D4252 (Bitbucket through the proxy), D4253 (fan-out in core), D4254 (loud refusal on an old runner), D4255 (`--repo` plus `--repo-glob`, refuse above the parallel limit), D4256 (report only), D4257 (a pinned run still ends `ready`, not the recommendation), D4258 (the runner's `Context:` footer line).

## Conventions

- Rules files: `.claude/rules/tests.md` (labels on new test files), `.claude/rules/credentials-service.md` (slice B), `CLAUDE.md` ("Things that bite").
- **Build-system agnostic**: no task, test, doc or skill names a build tool; fixtures use neutral repository names.
- Always: targeted tests only; no secret-shaped literal; hermetic fakes (`internal/gcpfake`, `gitprov/fake`); each CLI change updates the plugin skill that names the flag in the same task.
- Ask first: any change to `config.ProxiedGitSecretNames`, `allow_repos` semantics or the `fcr` claim's shape.
- Never: a write path to a context repository; a version gate in the launcher (D4254); a confirmation prompt; an edit under `.github/workflows/`.
- Release notes are written at the release cut (`docs/releases/README.md`); `### For operators` is "run `fugaro update`" (images carry the runner). No task here writes one.
- Every new test file in an opted-in package carries `//fugaro:labels` (`.claude/rules/tests.md`).
- **Owner's word and independent review** (`fugaro review --pr N`, opus) before landing: A0, A2, B0, B1, B2, B3, B4 and I-bb, which sit on the claim, the service or the proxy.

## Global constraints and review focus

| Constraint | Pinned by |
| --- | --- |
| A context entry's ref is always a full 40-hex commit in the stored task; a branch name never reaches it | A0, A2 |
| The `fcr` claim and the policy admission carry `owner/name` only, never a ref | A2 |
| `ContextReposProblem` stays names-only, so the service never accepts a ref-bearing claim and an older reader refuses an `@` entry rather than read the default branch | A0 |
| Each credentials-service context route refuses the other forge's claim | B2 |
| A fan-out resolves each context ref once, so every consumer gets the same commit | F2 |
| A context repository is never pushed to, on either forge | A1, B1, I-bb |
| A Bitbucket context read is refused for a repository the claim does not name or the policy does not admit, one audit line each | B1, B2 |
| The run's own repository's proxy behaviour is unchanged | B1, B2 |
| A fan-out launches nothing if any member is refused or the set exceeds the parallel limit | F2 |

## Slice A: `context-ref` (GitHub)

### A0: the entry grammar
- Acceptance: a new `task.SplitContextEntry(entry) (repo, sha string)` and `task.ContextEntryProblem` accept `owner/name` and `owner/name@<40 lowercase hex>` and refuse any other `@` text; `Validate` and the schema's `context_repos` items use them, and `Validate` de-duplicates on the bare name (`a/b` and `a/b@x` are one entry twice). `ContextReposProblem` is unchanged and still refuses `@`; the credentials service's claim check keeps using it.
- Files: `internal/task/task.go`, `internal/task/task_test.go`, `schemas/task.schema.json`, `schemas/schemas_test.go`, `docs/cross-repo-context/context-ref-grammar.md` (new).
- Interfaces: produces the two functions; consumed by A1, A2, A3.
- Tests: `TestContextEntry*`, `TestContextReposProblemRefusesRef`, `TestTaskSchema*ContextRepos*`.
- Command: `go test ./internal/task/ ./schemas/ -run 'ContextEntry|ContextRepos' -count=1`.
- Red step: an entry with a 40-hex ref is refused today.
- Depends on: none.
- Commit: `feat(task): context repository entries may pin a commit (D4250)`.
- Reviewer tier: opus, independent review and the owner's word (a wire format over a security list).

### A1: the runner clones the pinned commit
- Acceptance: first, the verify fence's rule for commands run in and against `context/<owner>/<name>` is read and written to `docs/cross-repo-context/fence-note.md` (U1); if the fence refuses them, stop and raise it. Then a run whose task holds `owner/name@<sha>` has `context/<owner>/<name>` checked out at that commit with push still disabled; an unreachable commit stops the run naming the entry and the cause; the system prompt names the commit; the mint request to the service and `contextClonePlan` use the bare name, tested through `cloneContextRepos`; the runner appends one footer line `Context: owner/name@<sha>` per pinned entry to the pull-request body (D4257, D4258).
- Files: `internal/runner/context_repos.go`, `internal/runner/context_repos_test.go`, `internal/runner/prompts.go`, `internal/runner/prflow.go`, `docs/cross-repo-context/fence-note.md` (new).
- Interfaces: consumes `SplitContextEntry`.
- Tests: `TestCloneContexts*Pinned*`, `TestContextRepoLines*`, `TestPRBodyNamesPinnedContext`.
- Command: `go test ./internal/runner/ -run 'Pinned|ContextRepoLines|CloneContexts|PRBodyNamesPinned' -count=1`.
- Red step: a task with a pinned entry clones the default branch tip.
- Depends on: A0 (the grammar helper).
- Commit: `feat(runner): check a context repository out at its pinned commit`.
- Reviewer tier: standard.

### A2: the launcher resolves and records the ref
- Acceptance: `--context owner/name@ref` resolves `ref` with `git ls-remote` through `repourl.CloneURL` to a commit: the exact `refs/heads/<ref>`, else a peeled `refs/tags/<ref>`, and a name matching both or neither is refused naming the cause; a raw or abbreviated SHA is refused (only a branch or tag resolves, U2). It stores `owner/name@<sha>`, prints `ref -> sha` in one info line, and the claim, the policy admission and `run_allowlist.go`'s canonicalisation use the bare name; an unresolvable ref refuses at launch naming the ref and the repository. `ls-remote` runs with `GIT_TERMINAL_PROMPT=0`, a time limit (so a rewritten ssh URL or a credential helper cannot hang the launch) and `--` before the URL, and the ref text must pass `git check-ref-format` (no glob character, no leading `-`). `--retry` of a pinned task replays the stored commit (`run.go`'s stored-list path accepts `@`); a repeated `--run-id` after the branch moved resolves a new commit and is refused as a different task. The flag help (`run.go`, which says Bitbucket is refused) and `docs/` name the `@`.
- Files: `internal/cli/run.go`, `internal/cli/launch_identity.go`, `internal/cli/run_allowlist.go`, `internal/cli/run_context_ref_test.go` (new), `internal/cli/docs_context_test.go` (new), `plugin/skills/working/SKILL.md`.
- Interfaces: consumes `SplitContextEntry`; the resolver is an injectable function so tests point it at a `testutil` remote.
- Tests: `TestRunContextRef*` (resolve, ambiguity, retry), `go test ./internal/cli/ -run Docs`, the plugin flag test. New test files carry `//fugaro:labels`.
- Command: `go test ./internal/cli/ -run 'ContextRef|Docs' -count=1 && go test ./plugin/... -count=1`.
- Red step: `--context a/b@main` is refused today as a bad entry.
- Depends on: A0.
- Commit: `feat(cli): --context takes owner/name@ref, pinned at launch`.
- Reviewer tier: opus, independent review and the owner's word (it writes the claim list).

### A3: readers keep seeing repository names
- Acceptance: with `owner/name@<sha>` entries in a task, the budget registry entry (`internal/runner/budget_session.go`) and the run views' `all_repos` (`internal/runview/runview.go`, `internal/watch/build.go`, `internal/watch/finished.go`) carry the bare name; no `--json` field changes meaning.
- Files: `internal/runner/budget_session.go`, `internal/runview/runview.go`, `internal/watch/build.go`, `internal/watch/finished.go`, `internal/runview/runview_context_test.go` (new).
- Interfaces: consumes `SplitContextEntry`.
- Tests: `TestRunviewAllReposBareNames`, `TestBudgetSessionContextBareName`. New test files carry `//fugaro:labels`.
- Command: `go test ./internal/runview/ ./internal/watch/ ./internal/runner/ -run 'BareName' -count=1`.
- Red step: an `@` entry shows in `all_repos` today.
- Depends on: A0.
- Commit: `fix(runview): context repositories show their bare names`.
- Reviewer tier: standard.

### I-ref: end to end
- Acceptance: two tests, because a fake-provider run never clones a context repository (`cloneContextRepos` is GitHub-only): the launcher test resolves a branch on a `testutil` remote and stores the pinned entry after the branch moves; the runner test drives `cloneContextRepos` with a fake `ServiceTokens` of the GitHub kind against the same remote and finds the checkout at the pinned commit; the pull-request body names the commit; `SECURITY.md` says a pinned context checkout's code may be run by the repository's own commands (the checkout is `../context/<owner>/<name>`, `ContextRepoDir`), the website page regenerated with `go run ./internal/clidoc`; `ContextReposProblem` still refuses an `@` entry, which is what an older reader does (pinned by A0's test, so no old runner is built here).
- Files: `internal/cli/run_context_ref_e2e_test.go` (new), `internal/runner/context_ref_e2e_test.go` (new), `SECURITY.md`, `website/content/security.md`.
- Interfaces: consumes A1, A2, A3.
- Tests: `TestContextRefEndToEnd`, the security docs tests. New test files carry `//fugaro:labels`.
- Command: `go test ./internal/cli/ ./internal/runner/ -run 'ContextRefEndToEnd|DocsWebsiteSecurity' -count=1`.
- Red step: without A1's pinned checkout the test reads the default-branch tip.
- Depends on: A1, A2, A3.
- Commit: `test(context-ref): launch to clone at a pinned commit`.
- Reviewer tier: standard.

## Slice B: `bitbucket-context` (security path; owner's explicit word before any lands)

### B0: the proxy's context-read design
- Acceptance: a written design fixes (U3) the loopback path a run clones a context repository through, the refusal reason names, and that read-only is enforced by the rules and never by the token; `gitproxy.Identity` (`internal/gitproxy/rules.go:293`) gains `ContextRepos` (a field, nothing reads it yet). The design also fixes who is refused: every caller class except a run (build, person, coordinator, review, verifier, orchestrator, whose `pr_read` exception does not extend to context reads); and that a context path must equal an `fcr` entry byte for byte in canonical form (a request is a context request only when `Classify`'s folded, decoded `req.Repo` equals one entry; `Classify` refuses encoded separators, dot segments and non-ASCII names, and the service rebuilds the upstream URL from the entry).
- Files: `docs/cross-repo-context/bitbucket-context-design.md` (new), `internal/gitproxy/rules.go` (the `Identity` type), `internal/gitproxy/rules_identity_test.go` (new).
- Interfaces: produces the path shape, the identity field and the reasons.
- Tests: `TestIdentityContextRepos`. New test files carry `//fugaro:labels`.
- Command: `go test ./internal/gitproxy/ -run IdentityContextRepos -count=1`.
- Red step: the identity has no field today.
- Depends on: none.
- Commit: `feat(gitproxy): the context-read design and the identity field`.
- Reviewer tier: opus, independent review before B1 to B3 launch (it is the contract of the slice).

### B1: the rules serve a context read, read-only
- Acceptance: `Decide` admits git fetch and clone calls for a repository in `Identity.ContextRepos` and refuses every write (including the receive-pack advertisement), a repository outside the list, and the REST API for it; a push of any ref to a context repository is refused even where the run's own repository would allow it; the run's own repository's verdicts are unchanged byte for byte.
- Files: `internal/gitproxy/rules.go`, `internal/gitproxy/rules_context_test.go` (new).
- Interfaces: consumes B0.
- Tests: `TestRulesContext*`, `TestRulesContextPushRefused`, `TestRulesOwnRepoUnchanged`. New test files carry `//fugaro:labels`.
- Command: `go test ./internal/gitproxy/ -run 'RulesContext|OwnRepoUnchanged' -count=1`.
- Red step: a fetch of a listed repository is refused today (not a context repository).
- Depends on: B0.
- Commit: `feat(gitproxy): read-only fetch of a named context repository`.
- Reviewer tier: opus, independent review and a mutation check (drop the write refusal; a test must fail).

### B2: the service routes it and audits it
- Acceptance: the proxy resolves a context repository from the `fcr` claim, re-admits it against the published policy (U4; on a workspace scope the member's policy and the owner's coverage apply to it too), attaches the narrowest covering token for it, and writes exactly one audit line per request, served or refused, naming the context repository and not the run's own; a name not in the claim is refused; every caller class except a run is refused; the Bitbucket proxy refuses a GitHub claim and the GitHub context route (`admitContextRepos`) refuses a Bitbucket one.
- Files: `internal/credsvc/bitbucketproxy.go`, `internal/credsvc/bitbucketproxy_context_test.go` (new), `internal/credsvc/github.go`, `internal/credsvc/server.go`.
- Interfaces: consumes B0, `identitywire.RunScope.ContextRepos`.
- Tests: `TestBitbucketProxyContext*`. New test files carry `//fugaro:labels`.
- Command: `go test ./internal/credsvc/ -run BitbucketProxyContext -count=1`.
- Red step: a claim naming a second repository is served nothing today.
- Depends on: B0, B1 (the rules decide what the service may serve; a context repository handed to today's `Decide` as the run's own would allow a push).
- Commit: `feat(credsvc): serve a Bitbucket run's context repositories through the proxy`.
- Reviewer tier: opus; no token in any line or error.

### B3: the runner clones through the proxy
- Acceptance: on a Bitbucket run the runner clones each context entry (with its pinned commit) through the loopback forwarder with the push URL disabled; the GitHub-only runner check is replaced by a per-provider path; GitHub behaviour is unchanged.
- Files: `internal/runner/context_repos.go`, `internal/runner/context_repos_bitbucket_test.go` (new), `internal/runner/runner.go`.
- Interfaces: consumes B0's path, A0's `SplitContextEntry` and A1's pinned checkout.
- Tests: `TestCloneContextsBitbucket*`. New test files carry `//fugaro:labels`.
- Command: `go test ./internal/runner/ -run CloneContextsBitbucket -count=1`.
- Red step: the run stops at "is a GitHub repository" today.
- Depends on: B0, A1 (same file, `context_repos.go`).
- Commit: `feat(runner): clone Bitbucket context repositories through the proxy`.
- Reviewer tier: opus.

### B4: lift the launch refusal
- Acceptance: `contextReposRefusal` no longer refuses Bitbucket; it refuses a repository the policy does not admit and a run on a job whose proxy is not switched on, each with the cause in under 140 characters; the `--context` flag help no longer says Bitbucket is refused; the old line is removed from `internal/cli/testdata/laconic_allowlist.txt`.
- Files: `internal/cli/run.go`, `internal/cli/run_context_bitbucket_test.go` (new), `internal/cli/docs_context_test.go`, `internal/cli/testdata/laconic_allowlist.txt`.
- Interfaces: consumes B1 to B3 behaviour.
- Tests: `TestContextReposRefusalBitbucket*`, `go test ./internal/cli/ -run Docs`. New test files carry `//fugaro:labels`.
- Command: `go test ./internal/cli/ -run 'ContextReposRefusal|Docs' -count=1`.
- Red step: the current line "needs a GitHub repository" appears.
- Depends on: B1, B2, B3 (behaviour: a launch that passes must find a run that clones), A2 (same file, `run.go`).
- Commit: `feat(cli): --context on Bitbucket`.
- Reviewer tier: opus.

### I-bb: end to end, and the live check
- Acceptance: a Bitbucket fake run reads a context repository at a pinned commit through the proxy, a push attempt to it is refused, and each read and each refusal writes one audit line naming the context repository; `SECURITY.md` says Bitbucket context is proxy-enforced read-only, `website/content/security.md` regenerated; 
- Files: `internal/cli/run_context_bitbucket_e2e_test.go` (new), `SECURITY.md`, `website/content/security.md`, `docs/gcp-live-checklist.md`.
- Interfaces: consumes B1 to B4.
- Tests: `TestBitbucketContextEndToEnd`, the security docs tests. New test files carry `//fugaro:labels`.
- Command: `go test ./internal/cli/ -run 'BitbucketContextEndToEnd|DocsWebsiteSecurity' -count=1`.
- Red step: the end-to-end test fails on the refusal.
- Depends on: B1, B2, B3, B4.
- Commit: `test(bitbucket-context): launch to a read-only clone, and the security text`.
- Reviewer tier: opus.
- Owner-run: **Check 1250**, on the sandbox Bitbucket workspace and two of its repositories only, never `belong`: a run launched with one context repository at a branch pinned to a commit only that branch holds clones it at that commit (this also settles U2 for Bitbucket), a push to it through the proxy is refused, and a name outside the claim is refused; the same launch against a private GitHub repository proves `git ls-remote` with the launcher's credentials (U2); the owner types the command the checklist entry gives. No agent runs it.

## Slice C: `fan-out`

### F1: selecting consumers
- Acceptance: a pure function turns repeated `--repo` and `--repo-glob` values into a sorted, de-duplicated list of the repositories the project's repository view (`newReposView`, `internal/cli/repos_view.go`) holds, never `allow_repos`, which may be `*` (U5, unverified); a glob matching nothing, a name the project does not know, and an empty result each refuse with the cause.
- Files: `internal/cli/run_fanout_select.go` (new), `internal/cli/run_fanout_select_test.go` (new).
- Interfaces: produces `selectFanOut`.
- Tests: `TestFanOutSelect*`. New test files carry `//fugaro:labels`.
- Command: `go test ./internal/cli/ -run FanOutSelect -count=1`.
- Red step: the function does not exist.
- Depends on: none.
- Commit: `feat(cli): select the repositories of a fan-out`.
- Reviewer tier: standard.

### F2: the launch
- Acceptance: `fugaro run --fan-out --repo-glob 'x/*' --context a/b@ref <brief>` plans every member, refuses above the project's parallel limit naming it, checks every budget, then launches one independent run per repository under one batch label with no link between them; any refused member stops the launch before the first run; each `--context` ref is resolved once with A2's resolver, a user `--batch` is honoured as the label (else one is minted), a consumer equal to a `--context` repository is refused, and `--repo` takes the same forms as a single launch (F1 normalises them); so every consumer gets the same commit; every member passes each per-repository gate a single launch passes (access, `allow_repos`, image, duplicate); a failure after the first run started names what launched and cancels nothing (as `--change-set` does); the flag refuses with `--change-set`, `--pr`, `--attempts`, `--run-id`, `--retry`, `--continues` and `--plan-task`; the launch prints the label.
- Files: `internal/cli/run.go`, `internal/cli/run_fanout.go` (new), `internal/cli/run_fanout_test.go` (new), `plugin/skills/parallelism/SKILL.md`, `internal/cli/docs_run_fanout_test.go` (new).
- Interfaces: consumes `selectFanOut`; reuses `checkMaxParallelFor` and `budgetPrecheck`.
- Tests: `TestFanOut*`, the plugin flag test, `go test ./internal/cli/ -run Docs`. New test files carry `//fugaro:labels`.
- Command: `go test ./internal/cli/ -run 'FanOut|Docs' -count=1 && go test ./plugin/... -count=1`.
- Red step: `--fan-out` is an unknown flag.
- Depends on: F1 (behaviour), A2 (behaviour: it reuses the ref resolver; and the same file, `run.go`).
- Commit: `feat(cli): fugaro run --fan-out`.
- Reviewer tier: standard; every stored task asserts a title (CLAUDE.md "every run has a title").

### F3: the report
- Acceptance: `fugaro runs ls --batch <label> --report` groups the batch's runs under **running** (live or paused), **passed** (a pull request in the `ready` state) and **needs attention** (stalled, a failed run, a halted one), one line each, and `--json` carries the same with a new field; nothing in a stored record changes.
- Files: `internal/cli/runs.go`, `internal/cli/runs_report.go` (new), `internal/cli/runs_report_test.go` (new), `plugin/skills/working/SKILL.md`.
- Interfaces: reads the run records and the pull-request states CLAUDE.md names.
- Tests: `TestRunsReport*`. New test files carry `//fugaro:labels`.
- Command: `go test ./internal/cli/ -run 'RunsReport|Docs' -count=1 && go test ./plugin/... -count=1`.
- Red step: `--report` is an unknown flag.
- Depends on: F2 (behaviour: it reads what F2 labels), A2 (`SKILL.md` is shared with A2 and lands later).
- Commit: `feat(cli): a batch report of passed and needing attention`.
- Reviewer tier: standard.

### D1: usage doc for all three slices
- Acceptance: one short doc page names the fan-out, the pinned context ref (and that a follow-up passes `--context` again, F11) and the report in one line each, with no build tool named; `go test ./internal/cli/ -run Docs` passes. The release note and its website line are the release cut's (`docs/releases/README.md`).
- Files: `docs/cross-repo-context/usage.md` (new), `docs/cross-repo-context/README.md`.
- Interfaces: none.
- Tests: the Docs filter.
- Command: `go test ./internal/cli/ -run Docs -count=1`.
- Red step: none (documents).
- Depends on: F2, F3, I-ref, I-bb (it describes them).
- Note: the file table in `README.md` gains the four new documents (`context-ref-grammar.md`, `fence-note.md`, `bitbucket-context-design.md`, `usage.md`) in this task.
- Commit: `docs(cross-repo-context): usage`.
- Reviewer tier: standard (light-reviewer).

## Parallel execution

| Level | Tasks | Why together |
| --- | --- | --- |
| L0 | A0, B0, F1 | no dependencies, no shared file |
| L1 | A1, A2, A3, B1 | each needs only A0's or B0's interface; A1, A2, A3 share no file |
| L2 | B2, B3, F2, I-ref | B2 follows B1 (the rules decide what it serves); B3 follows A1 (`context_repos.go`); F2 follows A2 (`run.go`); I-ref follows A1, A2, A3 |
| L3 | B4, F3 | B4 follows A2, B2, B3 (`run.go`); F3 follows F2 |
| L4 | I-bb | needs B1 to B4 |
| L5 | D1 | describes all |

**Critical path:** A0, A1, B3, B4, I-bb, D1, then the owner's Check 1250 (B0, B1 and B2 run beside it; B4 waits on them).

### Shared files

| File | Writers, by level |
| --- | --- |
| `internal/cli/run.go` | A2 (L1), F2 (L2), B4 (L3) |
| `internal/runner/context_repos.go` | A1 (L1), B3 (L2) |
| `plugin/skills/working/SKILL.md` | A2 (L1), F3 (L3) |
| `internal/cli/docs_context_test.go` | A2 (L1), B4 (L3) |
| `internal/gitproxy/rules.go` | B0 (L0), B1 (L1) |
| `SECURITY.md`, `website/content/security.md` | I-ref (L2), I-bb (L4) |
| `docs/cross-repo-context/README.md` | D1 (L5) |

No level holds two writers of one file.

## The dependencies broken and kept

Decoupling is on (`planning.decoupling` = true).

- **Interface-only edges, and why no contract task stands on them.** A1, A2 and A3 need only A0's grammar; B1, B2 and B3 need only B0's path shape, identity field and reason names. Each is already a small first task (A0 is real code, B0 a document and one field) and nothing is stubbed, so a separate contract plus an integration task would add two tasks and shorten no path: the dependents already run side by side at L1. `fugaro plan graph` also refuses a contract whose consumer is the root of the chain it replaced, which B1 would be. The graph therefore records no decoupling entry and the read reports no gain to claim.
- **Kept**, with the reason: B2 on B1 (the service passes the rules' verdict through: behaviour, and a context repository handed to today's `Decide` as the run's own would allow a push); B3 on A1 (both write `context_repos.go`) and F2 and B4 on A2 (all write `run.go`): the order is the file, not a result; B4 on B1 to B3 (a launch that passes must meet a run that clones: behaviour); F3 on F2 (it reads the label F2 writes: data); D1 on everything (it documents behaviour); I-ref and I-bb on their sides (they wire them).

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

- A `context_refs` map (D4250 chose the inline form; its cost is T1, accepted by D4254).
- A launcher version gate (D4254).
- Orchestrator items for bumps (D4256); a queue for fan-outs over the parallel limit (D4255).
- One run writing several repositories and a run-scoped artifact store (out of scope; D613 stands).
