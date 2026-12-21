# Implementation plan: the person clients send the identity header

Builds `spec.md` as amended by `reconciliation.md`.

**Status: nothing is implemented; both tasks approved by the owner on 2026-12-21.** The fix is in the 0.45.0 gate (D4721). Answers that shaped the plan:
- D4720: the person-act client is fixed with the person-check client, in one task (C1).
- D4722 (amended after review, O1): each client becomes one entry of the existing sweep `TestPersonCallsPresentTheTokenInBothHeaders`; no new sweep.
- D4723: Check 1500 is added, owner-run (D1).

## Conventions

- `CLAUDE.md`, `.claude/rules/credentials-service.md`, `.claude/rules/tests.md`. `internal/creds` and `internal/credsvc` are not opted in to test labels (`docs/test-labels/map.json`).
- Hermetic tests only (`httptest`); no secret-shaped literal: a token in a test is a plain word such as `id-token`.
- **Always:** run the named tests, plus `go build ./... && gofmt -l . && go vet ./...`, and `go test ./internal/cli/ -run Docs` when a doc changes. **Never:** a `.github/workflows` edit, a live cloud action by an agent, a change to `PersonBearerFromHTTP`.
- The decoupling pass is on (`planning.decoupling: true`). The two tasks share no file and no interface, so the plan has no edge to break.

## Global constraints and review focus

- Every request of `ServicePersonCheck` and `ServicePersonAct` carries `X-Fugaro-Person-Identity` equal to the token in `Authorization` (C1's two new sweep entries).
- `Authorization` still carries `Bearer <token>`: Cloud Run's invoker check needs it.
- On the creds/credsvc side the header is spelled once, in `internal/creds`; `credsvc.HeaderPersonIdentity` aliases it (R2).

## Slices and tasks

### Slice C: `clients`

#### C1: the two person clients send the identity header
- Acceptance: `internal/creds` declares `PersonIdentityHeader = "X-Fugaro-Person-Identity"` with a one-line why (a front end replaces `Authorization`). `ServicePersonCheck.call` and `ServicePersonAct.post` set it to the same token as `Authorization`, right after that line. `credsvc.HeaderPersonIdentity` becomes `= creds.PersonIdentityHeader`, keeping its comment; `wire.go` gains its first import of `internal/creds` (no cycle: `credsvc` already imports it elsewhere). No other behaviour changes.
- Files: `internal/creds/personcheck.go`, `internal/creds/personact.go`, `internal/credsvc/wire.go`, `internal/cli/person_identity_header_test.go`. `internal/cli` is opted in to test labels; the file is not new, so it keeps its labels.
- Tests (new entries): `"person check"` and `"person act"` in `TestPersonCallsPresentTheTokenInBothHeaders`, calling `ServicePersonCheck.BitbucketTokens` and `ServicePersonAct.ConfigMirror` against the test's server (`checkServiceURL` admits loopback http) (the sweep asserts `Authorization` is `Bearer <tok>` and `X-Fugaro-Person-Identity` is `<tok>`). Existing: `TestPersonCheck*`, `TestPersonAct*` in `internal/creds`; the person-route tests in `internal/credsvc`; `TestReposAddBulk*`, `TestConfigMirror*`, `TestGitHubApp*`, `TestDoctorBitbucketToken*`, `TestDoctorBrokering*` in `internal/cli`. Also `TestStateSave*` and `TestEnrolStarter*` (`internal/cli`, the act client through `newStarterService`) and `TestChainWireNames` (`internal/credsvc`, which pins `HeaderPersonIdentity`).
- Command: `go test ./internal/creds/ -run 'TestPersonCheck|TestPersonAct' -count=1 && go test ./internal/credsvc/ -run 'Person|TestChainWireNames' -count=1 && go test ./internal/cli/ -run 'TestPersonCallsPresent|TestStateSave|TestEnrolStarter|TestReposAddBulk|TestConfigMirror|TestGitHubApp|TestDoctorBitbucketToken|TestDoctorBrokering' -count=1`
- Red step: both new entries fail today: the header is absent.
- Depends on: none in code. Starts after the owner answers O1; if the answer is no, the entries become `TestPersonCheckClientSendsTheIdentityHeader` and `TestPersonActClientSendsTheIdentityHeader` in `internal/creds`.
- Commit: `creds: the person check and act clients send the identity header (#6121)`
- Reviewer tier: security reviewer (a credentials-service path); land only on the owner's word.

### Slice D: `docs`

#### D1: the release note and Check 1500
- Acceptance: `docs/releases/v0.45.0.md` gains one highlight line: `fugaro project repos add` with a pattern, `doctor --check-bitbucket-token`, the GitHub App check and the config mirror reach the credentials service. No `### For operators` line (R3). `docs/gcp-live-checklist.md` gains row 1500 in the table and a "Check 1500" section (below), NOT RUN, in the shape of Check 1490.
- Files: `docs/releases/v0.45.0.md`, `docs/gcp-live-checklist.md`.
- Tests: `go test ./internal/cli/ -run Docs -count=1`.
- Command: the same.
- Red step: none (documents).
- Depends on: none in code. Check 1500 is run on the release that carries C1.
- Commit: `docs(release): 0.45.0 notes the person-client header fix; Check 1500 (#6121)`
- Reviewer tier: light.

## Levels and critical path

| Level | Tasks |
| --- | --- |
| 0 | C1, D1 |

Critical path: C1 (one task). No edge was drawn, so none was broken or kept.

## Shared files

| File | Writer |
| --- | --- |
| `internal/creds/personcheck.go`, `personact.go`, `internal/credsvc/wire.go`, `internal/cli/person_identity_header_test.go` | C1 |
| `docs/releases/v0.45.0.md`, `docs/gcp-live-checklist.md` | D1 |

## Owner-run check

- **Check 1500** (owner-run, on the real 0.45.0, a sandbox project, never `belong`). The guard block of Check 1490 with its number changed, then:
  1. `fugaro project repos add 'bitbucket/<ws>/*' --allow-list-only --project <sandbox>`, then `fugaro project repos add 'bitbucket/<ws>/*' --project <sandbox>`. **FACT:** it prints `enrolling N repositories in project <sandbox>: this will change` and the list; no `not a bearer token` refusal.
  2. `fugaro doctor --check-bitbucket-token --all --project <sandbox>`. **FACT:** the `bundle-bitbucket-token` line names the tokens the bundle holds, and no `the credentials service did not check the Bitbucket tokens` warning appears.
  3. On a project with a config mirror repository: `fugaro config publish --project <sandbox>`. **FACT:** no `warning: the layer was published but not mirrored` line, and the mirror repository gains a commit for the new generation.
  - Passes when all three hold. Restore: `fugaro project repos rm` for each repository step 1 enrolled that the sandbox should not keep, and close any starter `fugaro.yaml` pull request it opened.

No agent runs any step of it.
