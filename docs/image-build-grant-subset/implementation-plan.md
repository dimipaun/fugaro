# Implementation plan: Bitbucket build grant, request's subset

Builds `spec.md` as amended by `reconciliation.md` (D4260). **Nothing is implemented and no task is approved**; each needs the owner's explicit go.

## Conventions

- Rules: `.claude/rules/tests.md`, `.claude/rules/credentials-service.md` (the change is in `internal/credsvc`, so the reviewer tier is opus with an independent review).
- Always: targeted tests, `gofmt`, `go vet`, doc tests after the contract edit. Ask first: any wire or schema change (none planned). Never: a version gate, a loosening of the step's check, a secret-shaped literal in a test.
- Decoupling pass: on (`planning.decoupling` is `true`). One task, so there is no edge to break.

## Global constraints and review focus

- The pairing must be the request's subset and never wider: pinned by T1's two-repository test (grant and recorded `BuildPair`).
- The proxy admits the asked repository and refuses the other mapped one: pinned by T1.
- GitHub half untouched: its existing tests must pass unchanged.

## Slice 1: the fix

### T1: the grant pairs what the build asked for
- Acceptance: for an entry mapped onto A and B, a Bitbucket build asking for A is answered a grant pairing A alone, the recorded `BuildPair` holds A alone, and `writeBuildGrant` accepts it; a call through the proxy to B for that build is refused.
- Files: `internal/credsvc/buildtoken.go`, `internal/credsvc/buildtoken_test.go`, `internal/creds/buildpairs.go` and `internal/buildtoken/buildtoken.go` (comments, F7), `docs/shared-jobs-default/contract-build-token.md`, `docs/releases/v0.42.0.md`.
- Interfaces: consumes `BuildTokenRequest.Repositories` (already validated against the entry by `buildEntryRepos`); produces `ProxyGrant.Repositories` and `creds.BuildPair.Repositories` as the request's repositories. No signature changes.
- Tests: `TestBitbucketBuildGetsAProxyGrantAndNoToken` extended with a two-repository entry; a new `TestBuildProxyRefusesARepositoryTheBuildDidNotAsk` for the proxy refusing B; `TestTheBuildCallRefusesAnAnswerTheContractDoesNotHave`'s grant cases stay green.
- Command: `go test ./internal/credsvc/ -run 'BuildGrant|BitbucketBuild|BuildProxy' -count=1 && go test ./internal/cli/ -run 'TheBuildCall|GitCredential|Docs' -count=1`
- Red step: the two-repository test fails today with the grant pairing A and B.
- Depends on: none.
- Commit: `credsvc: a Bitbucket build's grant pairs the repositories it asked for (#5650)`
- Reviewer tier: opus, mandatory independent review (credentials service).
- Owner-run: the live multi-repository catalog build (U1), recorded in `docs/gcp-live-checklist.md`; no agent performs it.

## Parallel execution

One task, one level, critical path T1. Shared files: none shared.

## Dependencies broken and kept

None to break; none kept. The read of the graph reports no edges.

## After-deploy steps

The release notes' `### For operators`: "run `fugaro update`" (R4), added in T1's pull request.
