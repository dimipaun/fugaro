# Bitbucket context reads through the proxy: design

Settles U3 of [reconciliation.md](reconciliation.md). B1, B2, B3 and B4 build against this page. Where one disagrees, change this page first.

## Path

A run clones a context repository through the same loopback forwarder and the same service route as its own repository: `/v1/bitbucket/proxy/<workspace>/<repo>.git/<git tail>`. The tail is git's own (`info/refs?service=git-upload-pack`, `git-upload-pack`). `Classify` is unchanged; it already names any `<workspace>/<repo>`. There is no new route and no new prefix.

## Who decides

`Decide(req, id, repo, block)` keeps its meaning: `repo` is the run's own repository. B1 adds the context case in `Decide` itself, replacing only the repository comparison: a request naming a repository in `Identity.ContextRepos` is a context request, any other is `other_repository`. The own-repository comparison is asked first: a request for `repo` is decided as the run's own even if `ContextRepos` lists it. A repository listed twice is one entry. `Identity.ContextRepos` is filled by the service from the verified `fcr` claim and never from the request; the claim's forge comes from `frp`'s provider (B2, F15).

Never hand a context repository to `Decide` as `repo`: that is the run's own repository, and a push to it would be allowed.

## Read-only is the rules' work, not the token's

The token the service attaches may be able to write; the run never holds it. What keeps a context repository read-only is `Decide`:

- allowed: a git fetch (`KindFetch` with no LFS), an `LFSObject` GET, and an `LFSBatch` whose operation is download. The context case replaces only the repository comparison: `Decide`'s later checks (the LFS batch operation, the kind switch) still run, and nothing returns Allow before them;
- refused `call_not_allowed`: an LFS upload batch (or one naming no operation) and every REST call for a context repository (a `pr_read` included);
- refused `context_read_only`: a push, and the receive-pack advertisement;
- refused `other_repository`: a repository not in `ContextRepos`;
- refused `not_admitted`: a context repository the published block's `allow_repos` does not admit (`AdmitRepo(block.AllowRepos, req.Repo)`), checked in `Decide` after the own repository's admission; `proxy_off` as today. B2 also re-reads the project's `allow_repos` on every call (claim first, then policy; a policy that is unpublished or unreadable refuses), as `admitContextRepos` does. The launcher signs into `fcr` only repositories the project's `allow_repos` admits (B4).

A push of any ref to a context repository is refused even where the run's own repository would allow that ref. The run's own repository's verdicts do not change.

## Exact names

`Identity.ContextRepos` holds `projectpolicy.Canonical("bitbucket", e)` for each `fcr` entry `e` (the provider-qualified form); an entry that does not canonicalise is dropped. A request is a context request only when `Classify`'s `req.Repo` equals one entry byte for byte. `Classify` folds ASCII case, strips one `.git` and decodes escapes; it refuses encoded separators, dot segments, backslashes, control bytes and non-ASCII names (`path_malformed`). The service rebuilds the upstream URL from the matched entry, never from the caller's text (G13).

## Callers

Only a run is served a context read. A build, person, coordinator, review job, verifier and orchestrator are refused. A build and a review-purpose run are served no context list, so the reason is `other_repository`; a person and the coordinator get `call_not_allowed` for a fetch, as for any repository, and the orchestrator gets it for anything but `pr_read`, whose exception does not extend to context reads. "Review job" means what `Identity.ReadOnly` covers: the review-only job, builds and review-purpose runs, not a review-mode run of a per-repository job. `Identity.ContextRepos` is empty for every class but a run.

## Reasons

New: `context_read_only`. Reused: `call_not_allowed`, `other_repository`, `not_admitted`, `proxy_off`. Each refusal writes one audit line naming the context repository, never the run's own, and no ref, header or token.

## B1's tests

An LFS upload batch; a context repository the block does not admit; the own repository listed in `ContextRepos`; a push to a context repository.

## Changes anticipated

If B1 finds a REST read of a context repository must be admitted, the reasons above change and reach B2, B3 and B4.
