# repos add with a pattern: the listing is refused (person-check client omits X-Fugaro-Person-Identity behind Cloud Run)

Owner: Dimi Paun. Written 2026-12-21 from the owner's words: "create spec for issue 6121", the issue below, as filed, unchanged.

## #6121: repos add with a pattern: the listing is refused (person-check client omits X-Fugaro-Person-Identity behind Cloud Run)

**Blocks bulk enrolment by pattern; workaround below.**

On 0.43.0, a pattern enrolment fails at the listing:

```
$ fugaro project repos add 'bitbucket/<ws>/*' --project <project>
fugaro: the repositories were not listed: credsvc: the Authorization header is not a bearer token
```

The credentials service logs a 403 on `POST /v1/git/check`. The allow-list entry for the pattern was already in place (`--allow-list-only` run first).

## Why

- The person-check client (`internal/creds/personcheck.go`, the `httpReq.Header.Set("Authorization", "Bearer "+id)` line) sends the person's Google ID token **only** in `Authorization`.
- Behind Cloud Run that header does not arrive as the caller's bearer: `internal/credsvc/wire.go` says so where it declares `HeaderPersonIdentity` ("Cloud Run's front end consumes a valid ID token in Authorization for the invoker check and hands the service that header changed").
- `PersonBearerFromHTTP` reads `X-Fugaro-Person-Identity` first and falls back to `Authorization` only when it is absent, so the check route refuses the call.
- The other person clients send both headers (for example `internal/cli/run.go` and `internal/cli/launch_batch.go`). The person-check client is the one that does not, and it is unchanged in v0.44.0 and on `main`.

Every caller of `ServicePersonCheck` is affected, so the bulk listing is one symptom; the GitHub App check (`checkGitHubApp`) goes through the same client.

## Workaround

Name the repositories instead of a pattern: named repositories are not listed through this route.

## Expected

`ServicePersonCheck` sets `credsvc.HeaderPersonIdentity` to the same token as `Authorization`, as the other person clients do, and a test pins that the check request carries it.

