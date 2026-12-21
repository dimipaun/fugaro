# Reconciliation: the person clients of `internal/creds` omit the identity header

Checked against `origin/main` at `d7ac9718e0`, 2026-12-21. Where this file and `spec.md` disagree, this file wins.

## Assumptions

- A1. "Behind Cloud Run" is every deployed credentials service: `fugaro update` deploys it on every installation, so the bug is on every installation, not one.
- A2. The fix is client-side only. The service's reader (`PersonBearerFromHTTP`) is right and stays as it is.

## Findings

- **F1 (confirmed).** `ServicePersonCheck.call` (`internal/creds/personcheck.go:179`) sets only `Authorization`. The route reads the token with `PersonBearerFromHTTP` (`internal/credsvc/personcheck.go:77`), which takes `X-Fugaro-Person-Identity` and falls back to `Authorization` only when the header is absent (`internal/credsvc/wire.go:1543`). Cloud Run's front end changes `Authorization` (`wire.go:65`), so the fallback refuses with `the Authorization header is not a bearer token`. The issue's diagnosis holds.
- **F2 (same bug, second client).** `ServicePersonAct.call` (`internal/creds/personact.go:136`) also sets only `Authorization`, and its route reads with `PersonBearerFromHTTP` (`internal/credsvc/personact.go:127`). Its callers are the config mirror (`internal/cli/config_mirror.go:75`) and the workspace state save (`internal/cli/workspace_state.go:1111`); both fail the same way on a deployed service. The issue does not name it.
- **F3 (every caller of the check client).** `ServicePersonCheck` is built in three places: the pattern listing (`internal/cli/project_enroll_bulk.go:315`), doctor's Bitbucket token check (`internal/cli/doctor_brokering.go:653`) and the GitHub App check (`internal/cli/githubapp.go:117`). One fix in `call` covers all three.
- **F4 (the issue's "Expected" cannot be written as stated).** `internal/creds` cannot import `internal/credsvc`: `credsvc` imports `creds` (`internal/credsvc/personcheck.go:49`). The codebase's pattern for a name both sides spell is a `creds` constant that `credsvc` aliases (`credsvc.PersonActPath = creds.PersonActPath`, `internal/credsvc/personact.go:44`).
- **F5 (the other `creds` clients are fine).** `issueclient.go`, `labelclient.go`, `mergemint.go` and `settleclient.go` also send only `Authorization`, but their routes read with `bearerFromHTTP` (`issueroute.go:364`, `labelroute.go:547`, `mergemint.go:362`, `settlemint.go:118`): their callers are service accounts, whose token Cloud Run passes intact. Out of scope.
- **F6 (why no test caught it).** `TestPersonCheckClientAsksEachCheck` and the act client's tests serve the request with `httptest` directly, where `Authorization` arrives unchanged and the fallback answers. Nothing asserts the identity header on these two clients.
- **F7 (other person clients already send both).** `internal/cli/run.go:6392`, `launch_batch.go:307`, `secrets_intake.go:519` and eight others, plus `gitprov/bitbucket/personproxy.go:86` and `gitprov/github/serviceread.go:358`. The two `creds` clients are the only person clients that do not.

## Decisions

| # | Question | Recommendation | Answer |
| --- | --- | --- | --- |
| D4720 | Fix the person-act client (F2) with the check client? | Yes, one task: same line, same test | Both clients, one task. 2026-12-21: the config mirror and state save break the same way |
| D4721 | Which release? | The 0.45.0 gate | 0.45.0 gate. 2026-12-21: pattern enrolment and doctor's token check are broken on every installation |
| D4722 | How is a regression caught (F6)? | One test per client that the request carries the header equal to the bearer; no sweep test | Per-client test. 2026-12-21 |
| D4723 | An owner-run live check? | Yes, Check 1500 | Yes, Check 1500. 2026-12-21 |

## Resolutions

- R1. Both clients set the identity header to the same token as `Authorization`, as the other person clients do. `Authorization` stays: Cloud Run's invoker check needs it.
- R2. The header name is declared once, in `internal/creds` (`PersonIdentityHeader`), and `credsvc.HeaderPersonIdentity` becomes `= creds.PersonIdentityHeader`, the `PersonActPath` pattern (F4). The compiler then holds the two spellings together; no pin test is needed.
- R3. No wire change: the header already exists and the service already reads it. No release-notes `### For operators` step; the fix ships in the CLI, so `brew upgrade` is the whole of it.

## Open tensions and items

None.

## UNVERIFIED

- U1. That Cloud Run is what changes `Authorization` for these calls: the issue's 403 and `wire.go:65`'s comment say so; Check 1500 confirms it live.
