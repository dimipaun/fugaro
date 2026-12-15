# Reconciliation: Bitbucket build grant, request's subset

Checked against `origin/main` at ffd3c7d551 (fetched 2026-12-15). Where this disagrees with `spec.md`, this wins.

## Assumptions

- A1. "The entry" is a catalog entry; `repo_images` is `EffectiveRepoImages` (`internal/projectpolicy`).
- A2. A GitHub entry mapped onto several repositories already builds: its token covers the request's repositories (`answerBuildToken`). Only the Bitbucket half is broken.
- A3. What the build asks for is the Dockerfile's source repository, as the issue says ("The build asks for A alone").

## Findings

- F1 (Wrong, the spec's cause holds). `answerBuildGrant` (`internal/credsvc/buildtoken.go`) records and answers the entry's whole set. `writeBuildGrant` (`internal/cli/gitcred.go`) refuses unless the grant equals the request. Any entry mapped onto 2+ repositories whose build asks for fewer fails at `credential`.
- F2 (Rule). The contract `docs/shared-jobs-default/contract-build-token.md` contradicts itself: the answer section says the service pairs "the entry's repositories", while "How the build spends it" says the step checks "exactly the ones the request named". The GitHub half's own words are "covering exactly the request's repositories".
- F3 (Exists). The service already holds the request to the entry's set (`buildEntryRepos`: a repository outside the entry is refused by name), so pairing the request's subset needs no new check. `readBuildRequest` guarantees a non-empty request.
- F4 (Gap, consequence). The pairing record (`creds.BuildPair`, written by `PutBuildPair`) is what the proxy's admission reads (`bitbucketproxy.go`, `id.BuildRepositories = pair.Repositories`). A subset pairing therefore also narrows what the build's git can reach through the proxy: a build of A cannot clone B.
- F5 (Gap, tests). `TestBitbucketBuildGetsAProxyGrantAndNoToken` (`internal/credsvc/buildtoken_test.go`) asserts the pairing equals the entry's repositories, but only for a one-repository entry, so it cannot tell "entry" from "request". The step's `a wider repository set` case (`internal/cli/gitcred_test.go`) pins the strict equality and stays.
- F6 (Gap, docs). No test pins the contract sentence, but older docs repeat it: `docs/shared-jobs-default/implementation-plan.md` and its `reconciliation.md` (R6) say "the entry's repositories paired". They are history and stay; the contract is the live text.
- F7 (Gap, comments). After the fix these comments say the opposite of the code: `internal/credsvc/buildtoken.go` ("the grant names the whole set"), `internal/creds/buildpairs.go` (`Repositories` "are the entry's repositories"), `internal/buildtoken/buildtoken.go` (the grant described as the entry's repositories).
- F8 (Gap, out of scope). `buildEntryRepos` still checks every repository of the entry against the policy, so a build of A can fail while B is not admitted. Unchanged by this fix.

## Decisions

| # | Question | Recommendation | Answer |
|---|---|---|---|
| D4260 | Which side moves: the service pairs the request's subset, or the step accepts a superset? | Service pairs the subset: least privilege, same as GitHub, step and its test unchanged | 2026-12-15: service pairs the request's subset (the recommendation). |

Resolutions (one defensible answer, no question asked):

- R1. The step keeps its exact-equality check; it is the fence on a service answering wider than asked.
- R2. `answerBuildGrant` and the contract's two sentences are amended together; the "ENTRY's repositories and not the request's subset" comment is rewritten, since it is the cause.
- R3. No wire change: `ProxyGrant.Repositories` keeps its meaning (the repositories paired), so no format version bumps.
- R4. A service older than the fix still pairs the entry; the new step keeps refusing it. The build route is deployed by `fugaro update`, which is the whole upgrade, so the release notes' `### For operators` says "run `fugaro update`" and nothing else. No `*Since` gate (the writer never judges a reader's release).

## Open tensions and items

None.

## UNVERIFIED

- U1. That a live Bitbucket catalog build over a multi-repository entry passes after the change. Only an owner-run live check settles it (`docs/gcp-live-checklist.md`); no agent runs it.
