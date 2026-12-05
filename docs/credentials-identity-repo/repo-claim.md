# The repository claim, and the readers that move to it

T1 of [implementation-plan.md](implementation-plan.md). It is the one place a
reader of a run's repository asks: `token.ClaimRepo` (`frp`) carries the
canonical `<provider>/<owner>/<name>` the issuer validated and signed, and
`ResolveRepo` answers a route's repository from it, falling back to the scope's
table and refusing where neither answers.

## What the claim is

- **`token.ClaimRepo` (`frp`) and `token.Claims.Repo`** — the wire name and the
  field. It is `omitempty`, so an identity that carries no name is the record
  every earlier release wrote and an old reader still decodes it.
- **`ValidateRepoClaim(slug, name)`** — the form is `projectpolicy.Canonical`'s
  (a provider-qualified canonical name, no `*`) and the name must hash to the
  run's own slug (`task.Slug`). The issuer applies it before it signs; a
  verifier applies it again on read.
- **`ResolveRepo(claimed, slug, table, fence)`** — the claim first, the scope's
  table where the claim is absent, `ErrRepoUnresolved` where neither answers,
  and the claim held to the table (`ErrRepoFence`) where that table is the
  owner's own fence (R7).

## Readers that must move to it

| Reader | Where | Today |
| --- | --- | --- |
| the global gate | `server.go` | `sc.Repos()[id.Slug]` |
| review pairing: `pairReview`, `pairProfileJob`, `pairShared` | `review.go` | the table |
| vertex | `vertex.go` | the table |
| the provider route | `forward.go` | the table |
| the git mint: `admitMintRepository`, `profileJobScope` | `github.go` | the table |
| the scope seam: `claimedRepository` | `scope.go` | the table |
| the Bitbucket proxy, its run branch | `bitbucketproxy.go` | the table |
| `serverRunScope.forge` | `server.go` | the table |
| the verifier, `verifyRun` | `auth.go` | reads the claim and re-validates it (T3) |
| the ticket route and the launch scope | `identity_ticket.go`, `identity_scope.go` | the table (the issuer's own answer, T2 and T7) |

`identitywire.RunScope.Repo` stays the slug, by contract: the name is the
service's to resolve, never a caller's.

## Readers that do NOT move to the claim

The routes with no run identity — a request that names a repository in its body,
the build class and the workspace fence — check the name with
`projectpolicy.AdmitRepo` per call instead (D3741, T5 and T6). They read no
claim, because there is none to read, and they need no `ResolveRepo`.

T1 changes no route: T2 signs the claim, T3 reads it and resolves through
`ResolveRepo`, and T4 moves the run routes to it.
