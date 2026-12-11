# The 0.39.0 update does not converge

Owner: Dimi Paun. Written 2026-12-11 from the owner's words: "release 0.39.0 is out, but unfortunately the `update` command is still broken. Let's work out a spec addressing these issues", the three issues below as filed, and the four briefs the owner pasted, both unchanged.

## Issues

### #5282: 0.39.0 update: person Bitbucket reads run before the credentials service is upgraded (403 unverified_run_identity), and the catalog image is rebuilt from the stale copy

**Upgrade 0.38.3 → 0.39.0, Bitbucket installation, catalog entry with `source.kind: dockerfile`.** `fugaro update` finishes with no error, but every Bitbucket read it makes as the person is refused, and the catalog image is rebuilt from the stale Dockerfile copy.

**What happens**

0.39.0 moves a person's Bitbucket reads behind the credentials service's person proxy (`X-Fugaro-Person-Proxy`, D3903: #5225, #5230, #5257). The update makes those reads before the `credentials-service` stage moves the service onto the release that serves that route. The deployed 0.38.3 service doesn't know the header, takes the call for a run's, and refuses it:

```
GET /v1/bitbucket/proxy/2.0/repositories/<ws>/<repo>: HTTP 403: {"error":"unverified_run_identity","message":"credsvc: the Authorizat... (truncated)
```

In the update log:
- First, before any stage: `Warning: image catalog: the catalog entry <entry>: resolving <branch> in <ws>/<repo>: … /v1/bitbucket/proxy/2.0/repositories/… (truncated); edit image_catalog.entries[…] …, or remove the entry`.
- The `secrets` stage (`3 repositories: 3 unread`) refused all three enrolled repositories in the same way.
- Later, `✔ credentials-service applied: 0 imports, 0 creates, 3 updates`. The service's new revision is on `fugaro-credentials:0.39.0`.
- After that, the `lift:` lines and the `checkout` stage report the same three refusals. The walk's read seems memoized, so they repeat the pre-upgrade failure instead of reading again.

Right after the update, the same person reads through the 0.39.0 service succeed (`fugaro settings … --repo <ws>/<repo>`).

**Consequences**

1. **The catalog image is rebuilt from the old copy, silently.** Because the branch could not be resolved, the copy in `builds/catalog/<entry>/Dockerfile` was not refreshed. The `catalog-images` stage rebuilt the entry on the new base from the copy and context of the previous build: `catalog-pin` pinned the same object generation as the build before it. Commits pushed to the entry's branch since then are missing from the image. Only the one-line warning at the top says so, and it suggests editing or removing the entry, which is the wrong fix. The image is promoted as this release's, and nothing marks it stale.
2. **The per-repository steps don't run:** `secrets` (unread), `checkout` (skipped: cloud), and the lift/migration check ("cannot name what its default branch still writes"). The update still ends ✔.

**Expected**

- The update's person reads go through a credentials service that serves them. Either the `credentials-service` stage (or the installation apply that moves the service) runs before the first person-proxy read, or those reads fall back to the 0.38 path when the deployed service is older and can't serve the route.
- A catalog entry whose source can't be resolved is not rebuilt from a stale copy under a ✔. Either the stage refuses that entry and names the cause (an older service refused the read), or it reads the source again once the service is updated.
- The walk reads the repositories again after the `credentials-service` stage rather than replaying a refusal from before it.
- The warning names its real cause ("the deployed credentials service is older than this release and refused the read"), not "edit or remove the entry".

**Workaround:** run `fugaro image build <entry>` after the update, then a second `fugaro update`.


### #5283: 0.39.0: the person proxy refuses Bitbucket's root listing (src/<sha>/ is path_malformed), so a root-context catalog image can't be built

**0.39.0, Bitbucket.** `fugaro image build <entry>` fails for a catalog entry whose `source.context` is the repository root (`.`):

```
Error: the catalog entry <entry>: reading the context . from <ws>/<repo>: reading .: listing the directory at <sha>:
GET /v1/bitbucket/proxy/2.0/repositories/<ws>/<repo>/src/<sha>/: HTTP 400:
{"error":"request_refused","message":"the request is refused before any credential is read: path_malformed"}
```

**Cause.** The client (`internal/gitprov/bitbucket/commits.go`, `Tree` → `srcListing`) lists the root as `/2.0/repositories/<ws>/<repo>/src/<sha>/`. The person proxy's `gitproxy.pathSegments` (`internal/gitproxy/rules.go:468`) refuses any empty segment, and the trailing slash leaves one at the end.

Bitbucket needs that slash for the root. Checked on a public repository:

| Request | Status |
|---|---|
| `GET …/src/<sha>/` | 200, the root listing |
| `GET …/src/<sha>` | 404 |
| `GET …/src/<sha>/<dir>/` | 200 |
| `GET …/src/<sha>/<dir>` | 200 |

So the root of a repository can't be listed through the proxy at all. Before 0.39.0 the CLI read Bitbucket directly with the token, so this is new with the person proxy (D3903).

**Impact.** No root-context catalog entry on Bitbucket can be built, either from `fugaro image build` or, presumably, from `update`'s `catalog-images` once it reads the source (see #5282, where that read failed earlier for another reason and the stage silently rebuilt the stale copy). A Dockerfile that copies from several top-level directories has no other context to use. The fix is in the deployed credentials service, so a local workaround isn't possible.

**Expected:** the proxy accepts exactly one trailing slash after the `src/<commit>` (or `src/<commit>/<path>`) segments of a GET listing, so `…/src/<sha>/` classifies as a listing. Every other empty segment (`//`) stays refused. A test lists a root context through the person proxy.


### #5284: 0.39.0: the person proxy refuses commit/<branch>, so update can't resolve a default branch like master on Bitbucket

**0.39.0, Bitbucket.** After the credentials service is on 0.39.0, every `fugaro update` step that reads an enrolled repository at its default branch is refused by the person proxy:

```
lift: <ws>/<repo> could not be read (its default branch could not be resolved:
GET /v1/bitbucket/proxy/2.0/repositories/<ws>/<repo>/commit/master: HTTP 400:
{"error":"request_refused","message":"the request is refused before any... (truncated)
```

**Cause.** The client resolves a branch name without a slash through `GET …/commit/{rev}` (`internal/gitprov/bitbucket/bitbucket.go:605`; a name with a slash goes through `refs/branches?q=name=…`, #5135). The proxy classifies `commit/{rev}` only when `rev` is a commit hash (`internal/gitproxy/rules.go:628`, `validHash(tail[1])`), so `commit/master` falls through to `call_not_allowed`. A branch with a slash resolves, and `master` doesn't.

**Affected in one update** (it still ends ✔, "Done … 39 steps"):
- `lift`: cannot name what the default branch still writes;
- `checkout`: `3 repositories: 3 unread`;
- the backlog fold: `docs/backlog was not folded into the backlog`;
- the job-image check: `3 of 3 repositories were not checked: a job of theirs may still run an image this project no longer maps to it`.

Presumably also `catalog_provider` reads for an entry on a branch without a slash, and `reviewverify`.

**Expected:** a person's read can resolve a branch name. Either the client resolves every branch through `refs/branches?q=name="<branch>"` (which the proxy already allows as `CallBranchList`), or the proxy admits `commit/{rev}` for a valid branch name as a read. A test resolves a default branch named `master` through the person proxy.

Related: #5282 (the update's person reads run before the service is upgraded) and #5283 (the root listing `src/<sha>/` is refused as `path_malformed`). All three are new with the person proxy (D3903).


## Briefs

Brief 1: GitHub read mint is refused after the 0.39.0 update (possible launch blocker)
- Goal: find why the credentials service refuses to mint GitHub read tokens on an installation upgraded from 0.38.x to 0.39.0, and make fugaro update converge it.
- Evidence: fugaro update on project fugaro (GCP fugaro-dev) prints, for dimipaun/fugaro and dimipaun/fugarosandbox: github: the credentials service did not mint a read token: the service answered 503, refused: state... (truncated). This surfaces as warnings for the image catalog entries go and sandbox-web-gh, for lift, and for the backlog fold. Earlier in the same output: Collecting the secrets: 3 repositories: 3 unread, and no step that copies git values into the bundle.
- What the code says: the client prints refused: state_unavailable (upstream, answered N). internal/gitprov/github/serviceread.go:303 says that class tells "a service that cannot read its bundle" from a host refusing the App. In 0.39.0 no job mounts github-app-key (G20), so the bundle is the only source.
- Hypothesis, unconfirmed: the copy step did not run, so the bundle has no App key and every GitHub token mint fails. If true, no GitHub run can get a token.
- Decide:
  a. What "3 unread" means and why the copy was skipped.
  b. Whether an installation reaches 0.39.0 with update alone.
  c. The fix.
  d. Whether a run launched now can mint a token.
- Rule: CLAUDE.md's HARD RULE says update is the whole upgrade, and an owner step is allowed only for what is truly the owner's.

Brief 2: Bitbucket person proxy answers 403 unverified_run_identity
- Goal: find why GET /v1/bitbucket/proxy/2.0/repositories/edgeappinc/fugarosandbox/commit/master is refused with HTTP 403 {"error":"unverified_run_identity","message":"credsvc: the Author... (truncated).
- Where: during fugaro update: lift, the sandbox-web catalog entry, and the backlog fold.
- What the code says: the error is emitted when the person's token verification fails (refuseVerifier), or when the call carries a run or build identity header on the person route (internal/credsvc/bitbucketproxy_person.go:61). The owner previously saw 404 "may not have access" for this repository.
- Decide: which of the two paths fired, whether the cause is the person's identity, the deployed service image being older than the CLI at that moment in the update, or a header the client sends, and the fix.
- Reproduce: with the fake service in internal/e2e (liftRepoAPI rig).

Brief 3: the run index is not rebuilt
- Evidence: run index: rebuilding from the runs bucket: 6487 run(s) to walk, then the run index was not rebuilt (firestore: QUERY runIndex: 200: response too large). Afterwards fugaro runs ls --json --since 1d shows 0 runs and index_complete: false.
- Decide: how to chunk the query so update rebuilds it without a hand step. fugaro runs reindex is the manual fallback.
- Rule: the HARD RULE applies.

Brief 4: the update's own messages
- Evidence: about five warnings truncated at roughly 140 characters, ending in ... (truncated), plus 3 of 3 repositories were not checked: a job of theirs may still run an image this project no longer maps to it.
- Decide: after briefs 1–3, which of these remain, and how to say each in one short line. CLAUDE.md requires laconic messages and bans a decision number or an internal name.

Not verified: the 503's full text, the 403's message, the update log (it should be under ~/.local/state/fugaro/logs; fugaro troubleshoot may help), and whether the git copy ran. The planner should confirm these first.
