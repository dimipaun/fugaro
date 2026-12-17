# The run-scope contract (C-RS)

Task **C-RS** of [implementation-plan.md](implementation-plan.md). The rule it states is **D3601**
(the service issues a per-run storage token and the agent cannot obtain the job's own token), with
**D3612** (the job a run lands on is the launcher's word), **D3613** (the credentials account gets
object access on the runs bucket) and the spec's items 4, 5 and 7 behind it. The findings it answers
are **F4** (admission moves to the claims), **F5** and **F6** (the git token's repository and
permission set), **F16** (the workflow), **F17** (context repositories), **F18** and **F20** (bucket
access and the cache root), **F25** (one account cannot prove which job called) and **F26** (the
claim set does not travel). The shapes are `internal/identitywire/runscope.go`: `RunScope`, `Purpose`,
`Forge`, `ProfileJobAccountID`, `ProfileJobAccount`, `StorageCacheRoot`, `StoragePrefixes`,
`StorageTokenRequest` and `StorageTokenAnswer`.

**RS1** (admission), **RS2a**, **RS2b** and **RS6** (the git mint, the Bitbucket proxy and the
workflow secrets), **RS3** (the storage route) and **RS7** (the launcher and the runner carry the
claims) are written against this document in parallel; **RS4** reads the storage answer's shape from
it. A side that finds this contract wrong or incomplete raises a change request
([docs/contract-first-decoupling](../contract-first-decoupling/spec.md)) rather than working around
it. The two change requests it anticipated are [settled](#what-a-change-request-may-amend).

## Why a run's scope is its identity

A job stops holding anything a run may reach. A job is (profile, catalog entry) and carries no forge,
no Claude account and no repository ([spec.md](spec.md) item 2), so every access a run has is decided
by the identity it claims and by nothing the job mounts (item 4). Four things must then be spelled
the same way on both sides of that decision, and each of them used to be a property of the job: the
claim set, the address of the one service account a profile job's runs claim from, the storage answer,
and the rule that the claim set and not a request body decides which repository a git token is for.

## The claim set

`identitywire.RunScope` is what the service reads off a run's verified identity. It carries no JSON
tags of its own: it is the ambient reading of an identity whose wire names belong to the two bodies
that carry them — the ticket (`internal/identitywire/wire.go`) and the identity's claims
(`internal/budget/token`) — and the names of the three new ones are **RS7**'s to write.

| Claim | Field | What it decides | Where it travels |
| --- | --- | --- | --- |
| `repo` | `Repo` | the repository of the run: its git token, its workflow secrets, its bucket prefixes | the ticket's `slug`, the identity's `fs` (the slug keys storage; the canonical name is the identity's `frp` claim) |
| `forge` | `Forge` | which forge credential is spent on that repository | new (RS7); `github` or `bitbucket` |
| `workflow` | `Workflow` | which of the repository's declared workflow secrets the run may fetch (F16) | new (RS7); the job account carries it today |
| `context_repos` | `ContextRepos` | the repositories the run may READ and never write (F17) | the ticket's `context_repos`, the identity's `fcr` |
| `claude_account` | `ClaudeAccount` | the Claude OAuth account the run's model access goes out on; empty on an api-key or Vertex repository | new (RS7) |
| `purpose` | `Purpose` | `code` or `review`: the git token's permission set, and whether the run may write at all (F5, F6) | new (RS7) |
| `job` | `Job` | the profile job the launcher ran the run on — the launcher's word (D3612) | new (RS7), as `profile_job`: the ticket's `job` is already a Cloud Batch job's resource name, and a field never changes meaning |

`RunScope.Validate` refuses a scope that names no repository, forge, workflow, purpose or job, or that
names an empty context repository. Each refusal names the field and never the value it read. What the
validation deliberately does not answer is anything only the service's own tables can: whether this
installation serves that repository, whether it is on that forge, whether the workflow exists, and
whether that profile job is the policy's mapping for the repository and workflow. Those are RS1's and
the service's own, and the repository is no longer one of them: the identity carries it.

**The zero scope is the fail-closed answer.** A reader that finds it serves nothing — no git token,
no storage token, no workflow secret — rather than serving the run its own repository by default.
"No identity, no token" is RS2a's acceptance, and it is a property of the type's zero value.

## The profile-job account

One service account serves every profile job (spec item 5; J2a), so the account proves that a Fugaro
job called and never which one (F25). What a call is admitted FOR comes wholly from the claim set.

- `ProfileJobAccountID` is `fugaro-profile-job`.
- `ProfileJobAccount(project)` is `<id>@<project>.iam.gserviceaccount.com`, the project being the
  installation's own GCP project and never the Fugaro project name. An empty project panics: the
  address is what a claim is admitted by, and an installation that could answer none is a wiring
  fault.

The ID is spelled in `internal/identitywire` because both sides need it and neither may hold the
other: the installation's root creates the account at this address (J2a) and the service admits a
claim by comparing the caller's verified address with `ProfileJobAccount` (RS1). Two spellings would
be a service that admits an account nobody deployed, or refuses the one that exists.

## The storage answer

A profile job's runner holds no bucket grant (F18). It claims its identity before any read and then
opens the bucket on a token of its own, answered by the credentials service against that identity:

| Shape | Fields |
| --- | --- |
| `StorageTokenRequest` | none: the identity is the whole of the ask, so it is sent as `{}` and a body naming anything is refused by the strict decoder |
| `StorageTokenAnswer` | `token`, `expires_at`, `prefixes` |

A run asks for it with its own run identity (`POST /v1/run/storage-token`, the constant RS3 declares
beside the route it mounts), and the answer is no-store: `token` is a credential's value and reaches
no log line, no error and no audit line.

`prefixes` is `StoragePrefixes(repo)` and nothing else: the run's own `runs/`, `locks/` and `tokens/`,
and its own path under `StorageCacheRoot` (`run-cache/`). The cache root is a root of its own because
release N's job accounts keep a grant on `cache/`, so a cache an old job can write is a cache a new
run would trust (F20). The service builds the downscoped boundary from that derivation (RS3, D3613)
and the runner can hold the answer it received to it (RS4).

The token's expiration is the provider's and is short: the runner refreshes this answer rather than
treating it as its run's own expiry. A service that does not serve the route at all is the
release-behind answer the identity wire already reads (a 404, `slipRouteAbsent`), and a run whose
identity names no scope is refused rather than served a boundary.

## The git answer

The git token's bodies do not change: `credsvc.MintRequest` carries the App's ID and nothing else, and
`credsvc.MintResponse` answers the token, its expiry and the repository it is for. There is no
repository field in the request and there never may be — a body that named one is refused by the
strict decoder rather than read for the fields it knows (`docs/git-providers.md`, Check 96) — and what
changes under this contract is only where the inputs come from:

- the repository is the identity's own `frp` claim, signed only where `allow_repos` admits it and
  re-checked per call; the service holds no repository table, and an identity with no claim is refused
  (F5);
- the forge is the claim set's too, not the calling job account's;
- the permission set is `Purpose`'s: a coding run gets the write set, a review run the read-only set
  (F6, RS2a);
- the context repositories are the claim set's list, and a request may only narrow it (F17).

A caller with no scope is answered nothing: no identity, no token.

## The stub

`internal/credsvc/runscope_stub.go` is the service's half of this contract until its implementations
land: `RunScopeSource` is the seam (the scope of a verified identity, and its storage token), and the
stub answers the zero scope and `ErrRunScopeUnserved`. It decides nothing and reads nothing — no
token, no policy, no repository, no database — so a side written against this document runs its own
tests against the real signature and no side can pass a credential out of a stub. **I-RS** deletes the
file and wires the real source, which is why the deletion is a deletion and not an edit.

## What a change request may amend

- **R-RS-claims** (raised by RS3, reaching RS3 and RS4) was not raised: RS0's spike passed on
  2026-11-29 ([spike-rs0.md](spike-rs0.md)), and RS3 and RS4 shipped `StorageTokenAnswer` with its
  four prefixes and no other field. A field added here is still an addition, never a change of meaning.
- **R-RS-review-names** is done: J5d-b14a3 (#5582) deleted `credsvc.ReviewJobName` and
  `ReviewServiceAccountID`, and `runscope.go`'s comment no longer names them.
- The route's path and its refusals are RS3's and are not part of this contract.
