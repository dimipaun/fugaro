# Contract: Bitbucket project patterns

## Pattern

`bitbucket/<ws>/<KEY>/<repo>`: workspace and key literal, `<repo>` may carry `*`. `projectpolicy.ProjectPattern` splits it.

## Admission (`internal/projectpolicy`)

- `RepoProject{Key, UUID}`; zero is "in no project". Declared in `internal/config` (`project_secrets.go`), aliased in `projectpolicy`; it has no JSON tags, so the wire spells `key` and `uuid` itself.
- `ProjectResolver.RepoProject(ctx, canonical)`: a repository it cannot see is zero and no error; an error admits nothing.
- `AdmitRepoIn(ctx, r, patterns, pins, canonical)`: plain patterns first; `r` is asked only when a project pattern names the workspace. A nil `r` admits by no project pattern.
- `Policy.AdmitsIn` / `AdmissionRefusalIn`: the same over `allow_repos`.
- Node field `bitbucket_project_pins`: `"<ws>/<key>"` (lower-case) to project UUID (`projectpolicy.ProjectPins`; on the node the keys are escaped, `<ws>%2F<key>`, since RTDB refuses `/`). An empty pin matches nothing.
- Until the last wiring, `AdmitRepoIn` matches by key and ignores pins.

## Wire (`internal/creds/repoproject.go`)

Both are `POST`, JSON.

| Route | Caller | Request | Answer |
| --- | --- | --- | --- |
| `/v1/bitbucket/run-projects` | a verified run identity | `{}` | `{"repositories":[{"repository","key","uuid"}]}` |
| `/v1/bitbucket/projects` | a person | `{"repositories":[…],"pins":[{"project","repository"}]}` | `{"repositories":[…],"pins":{"<ws>/<key>":"<uuid>"}}` |

- Repositories are canonical (`bitbucket/<ws>/<slug>`).
- The run route's identity header is `X-Fugaro-Run-Identity`.
- A failed or unbudgeted lookup is never "none": that repository is left out of the answer, and a client's resolver returns an error for an asked repository that is missing.
- The person route takes at most 256 repositories and pins in one request.
- "None" is an entry with no `key` and `uuid`. A hidden and a missing repository answer alike.
- A pin is answered only when the named repository is in that project; otherwise it is absent.
- Clients: `creds.RunProjectsClient`, `creds.PersonProjectsClient`.
