# Bitbucket context reads through the proxy: design

Settles U3 of [reconciliation.md](reconciliation.md). B1, B2, B3 and B4 build against this page. Where one disagrees, change this page first.

## Path

A run clones a context repository through the same loopback forwarder and the same service route as its own repository: `/v1/bitbucket/proxy/<workspace>/<repo>.git/<git tail>`. The tail is git's own (`info/refs?service=git-upload-pack`, `git-upload-pack`). `Classify` is unchanged; it already names any `<workspace>/<repo>`. There is no new route and no new prefix.

## Who decides

`Decide(req, id, repo, block)` keeps its meaning: `repo` is the run's own repository, and a request naming another is `other_repository`. B1 adds the context case in `Decide` itself, before that refusal, and only when `req.Repo` is in `Identity.ContextRepos`. `Identity.ContextRepos` holds the `fcr` claim's canonical names (`owner/name`, never a ref), filled by the service from the verified claim and never from the request.

Never hand a context repository to `Decide` as `repo`: that is the run's own repository, and a push to it would be allowed.

## Read-only is the rules' work, not the token's

The token the service attaches may be able to write; the run never holds it. What keeps a context repository read-only is `Decide`:

- allowed: `KindFetch`, including git-lfs download reads;
- refused `context_read_only`: a push, the receive-pack advertisement, an LFS upload, any other write;
- refused `call_not_allowed`: every REST call for a context repository (a `pr_read` included);
- refused `other_repository`: a repository not in `ContextRepos`;
- refused `not_admitted` / `proxy_off`: as for the own repository, against the published block (U4 is B2's to settle).

A push of any ref to a context repository is refused even where the run's own repository would allow that ref. The run's own repository's verdicts do not change.

## Exact names

A context path must equal an `fcr` entry byte for byte in canonical form. Case differences, a `.git` suffix on the repository segment beyond the one git's tail carries, and percent-encoding in any segment are refused (`path_malformed` or `other_repository`); the forwarder relays the escaped path untouched and the service rebuilds the upstream URL from the matched claim entry, never from the caller's text (G13).

## Callers

Only a run is served a context read. A build, person, coordinator, review job, verifier and orchestrator are refused, `call_not_allowed`; the orchestrator's `pr_read` exception does not extend to context reads. `Identity.ContextRepos` is empty for every class but a run.

## Reasons

New: `context_read_only`. Reused: `call_not_allowed`, `other_repository`, `not_admitted`, `proxy_off`. Each refusal writes one audit line naming the context repository, never the run's own, and no ref, header or token.

## Changes anticipated

If B1 finds a REST read of a context repository must be admitted, the reasons above change and reach B2, B3 and B4.
