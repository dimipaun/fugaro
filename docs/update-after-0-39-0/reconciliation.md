# Reconciliation: the 0.39.0 update does not converge

Checked against `origin/main` at `a1e6869273` (2026-12-11). In `internal/credsvc`, `internal/gitproxy`, `internal/gitprov` and `internal/cli`, that commit matches tag `v0.39.0` (`e690f46722`). Evidence also comes from the owner's update log `update-20261211200847-66388.log` (0.38.3 → 0.39.0, project fugaro, GCP fugaro-dev), a read-only `gcloud secrets list` on fugaro-dev, and `fugaro doctor`. **Where this file disagrees with `spec.md`, this file wins.**

## Assumptions

- A1. "Converge" means the CLI HARD RULE: after `brew upgrade` the user runs only `fugaro update`, and every repository read, image, index and run works afterwards. The one exception is a value only the owner holds.
- A2. The fix ships in 0.39.1, a patch (D4002). It must converge both a 0.38.x installation and one already at 0.39.0.
- A3. D3900/D3903 still stand: no person's machine and no job holds a git credential. A fallback to the 0.38 direct read is out (D4000).

## Capability map

The spec bundles five fixes that can each be tested on their own. The map is one-way; build order is by id.

| Module | Responsibility | Depends on |
| --- | --- | --- |
| `git-copy` | The update copies the GitHub App key into the bundle from wherever 0.38.x kept it | — |
| `read-order` | No update stage replays a repository read made before the credentials service moved | — |
| `proxy-shapes` | Every request the Bitbucket client sends as a person is one the proxy admits, and a test proves it | — |
| `run-index` | The run index rebuilds whatever its size, and `runs ls` is right while it does not | — |
| `update-report` | A step that warned says so, and each read failure names its cause in one short line | — (it names the "service is behind" cause itself) |

## Findings

**Brief 1: GitHub mint (`git-copy`)**

- **F1 (spec wrong about the cause; confirmed launch blocker).** The git copy did run: it is the first act of the policy stage (`internal/cli/init_stages.go:410`, `gitCopyPolicyStage` in `internal/cli/update_git_copies.go`). For GitHub, though, it reads only the project-wide container `gcp.ProjectSecretID(lc.Name, "github-app-key")` (`update_git_copies.go:261-265`). Only Bitbucket gets a per-repository loop (`:271`). fugaro-dev holds the key only in per-repository containers (`fugaro-dimipaun-fugaro-github-app-key-…`, `fugaro-dimipaun-fugarosandbox-github-app-key-…`; verified with `gcloud secrets list`). A missing container is silently treated as nothing to copy (`:222-224`). So the bundle never got the key.
- **F2.** In 0.39.0 the service's GitHub read and run mints take the App key only from the bundle (`internal/credsvc/githubread.go:422-438`, `github.go:294-304`, `:636-646`, `buildtoken.go:534-539`). No job mounts it (G20). A run's provider has no key of its own (`internal/gitprov/providers/providers.go:107-113`). **So no GitHub run on such an installation can get a token today** (brief 1 d).
- **F3.** `credentials-copy` (`init_stages.go:427`) copies model keys only. Its line "5 already there" says nothing about git values. That answers brief 1 a's "no step that copies git values": the step exists (F1) but prints nothing when it finds nothing.
- **F4.** Each mint 503 carries a class (`stopped`, `bundle`, `app_key`, `policy`, `app_id`, `upstream`+status, …; `githubread.go:409-527`). The update collapses every class into "the credentials service could not mint this read: run `fugaro doctor`" (`internal/cli/update_repos_read.go:145`). The cause is lost.
- **F5.** "3 repositories: 3 unread" is the secrets stage's per-stage summary (`internal/initflow/loop.go:620-646`, `internal/cli/initsecrets.go:445-448`): no repository's secrets were checked, because the repository list could not be read (F7).

**Brief 2 and #5282: read order (`read-order`)**

- **F6 (confirmed: an older service).** The update reads repositories before the `credentials-service` stage (`init_stages.go:379-485`). The reads come from the catalog guard (called once, before the first stage, at `init_stages.go:624`; its reads at `update_catalog_guard.go:128,189`), the images stage (`init_images.go:317`), the secrets stage (`initsecrets.go:432`) and the lift preview. A 0.38.3 service has no person-proxy branch. It parses the call as a run's and fails on the bearer, so the answer is `unverified_run_identity` "credsvc: the Authorization header is not a bearer token" (v0.38.3 `scope_installation.go:54-60`, `wire.go:1541`). The client sends no run or build header (`internal/gitprov/bitbucket/personproxy.go:69-79`), and the 0.39.0 refusals carry other messages. That answers brief 2: neither the person's identity nor a header is at fault.
- **F7 (confirmed).** The repository list is memoised once per update (`internal/cli/update_repos.go:171-184`), and nothing resets it. Lift plans once in the preview pass (`update_lift.go:171-177`). So checkout, the backlog fold, the job-image check and lift replay the pre-deploy refusal after the service has moved. That is why the log shows the same 403 after "credentials-service applied".
- **F8 (spec wrong).** The catalog image was not stale *because of* the 403. `catalog-images` resubmits the bucket's Dockerfile copy, pinned to the commit the entry's record names, and reads no repository by design (`image_build_catalog_resubmit.go:26-31`, D3811). A clean read would have given the same image. Only `fugaro image build` refreshes the copy. The stale-source gap is real but separate (D4003).
- **F9.** The guard's warning adds "edit image_catalog.entries[…], or remove the entry" to every error, including a transport refusal (`update_catalog_guard.go:222-225`). For a refusal that is the wrong fix.

**#5283, #5284 and an audit: proxy shapes (`proxy-shapes`)**

- **F10 (#5284 confirmed).** `Commit("")` resolves the default branch through `GET …/commit/<branch>` (`internal/gitprov/bitbucket/bitbucket.go:605`). The proxy classifies `commit/<x>` only when `validHash(x)` holds (`internal/gitproxy/rules.go:628`). `refs/branches?q=` is already admitted (`rules.go:716`).
- **F11 (#5283 confirmed, wider than filed).** `srcListingURL` ends every listing with `/`, subdirectories included (`internal/gitprov/bitbucket/commits.go:315-326`). `pathSegments` refuses any empty segment (`rules.go:466-470`). So every `Tree` call fails, not only the root: catalog contexts, `.fugaro/recipes/` and `docs/backlog/` too. A second bug sits behind it: the upstream rebuild drops the trailing slash (`internal/credsvc/bitbucketproxy.go:1787-1795`). The root would then be `src/<sha>`, which Bitbucket answers 404.
- **F12 (new).** `PullRequestByBranch` sends `sort=-created_on` (`bitbucket.go:638-645`). The PR list admits only `q` (`rules.go:710-711`). `fugaro followups` on Bitbucket is refused.
- **F12, amended after review.** Admitting `sort` would widen a person-route allow-list, which `.claude/rules/credentials-service.md` keeps to the owner's go. The owner chose the client-side fix instead (D4008).
- **F13 (new).** `Comments` calls `GET /user` to find its own comments (`internal/gitprov/bitbucket/comments.go:131`), and the proxy refuses it for a person. It degrades quietly: own comments are not recognised.
- **F14 (new).** On a 404, `Contents` calls `Commit(rev)` with a branch name to type the error. That call is refused (F10), so callers get a raw error instead of `ErrFileNotFound` or `ErrRefNotFound`.
- **F15.** The tests missed all of this. The e2e rig `liftRepoAPI` (`internal/e2e/update_test.go:733-779`) strips the proxy prefix and answers the client without `gitproxy.Classify`. The only real client-through-handler test (`internal/credsvc/bitbucketproxy_person_test.go:237`) calls `Contents` with a 40-hex ref only.
- **F16.** GitHub has no person proxy: person reads use a minted token against the host (`internal/cli/reviewverify.go:277,342-354`). It has no counterpart of F10–F14.

**Found in review (round 1)**

- **F24.** The images stage reads the repositories before the deploy (`internal/cli/init_images.go:317`). It builds its list of base kinds only from the repositories it could read (`:318-320`), so a kind used only by a refused repository is never pinned in that update.
- **F25.** The catalog guard runs once, before every stage (`init_stages.go:624`). On an update from 0.38.x it is always refused by the old service, so the D4003 warning could never fire there.
- **F26.** The git copy's repository loop keeps only repositories whose `Provider` is `"bitbucket"` (`update_git_copies.go:198-200`). A repository's provider may be empty ("the checkout's fugaro.yaml decides", `internal/localcfg/localcfg.go:2425-2430`).
- **F27.** The git copy is skipped in an agent session (`update_git_copies.go:171`, `gitCopySessionReason`). That is by design: a secret's value is the owner's (CLAUDE.md, HARD RULE). An agent-run update therefore leaves GitHub mints unconverged until the owner's own `fugaro update`.
- **F28.** The Firestore fake does not model a `select` projection or a response cap (`internal/gcpfake/firestore.go:20-33`), so I2's large-index test needs the fake extended.
- **F30 (round 2).** Two more stages read through the memo before the deploy and never run again. The repository stage's `retireEnrolledRoots` skips each unread repository silently (`internal/cli/init_retire.go:2142,2157-2161`). The policy stage's default catalog entry is withheld for an unread repository (`internal/cli/init_policy_migrate.go:2792-2798`).
- **F31 (round 2).** Updates run their stages once, in order (`SharedState: true`, `init_stages.go:318`). A re-read therefore needs a hook that runs after the credentials-service stage, not a second pass of the stages. The catalog guard also writes the owner's local config before the first stage plans (`init_stages.go:615-623`), so a second run must only read.
- **F32 (round 3).** An agent session skips the credentials-service stage (`init_stages.go:3325-3327`, `credentialsSessionHeld`) and the git copy (F27). So only the owner's own `fugaro update` converges the reads; an agent-run update from 0.38.3 leaves the old service in place.
- **F33 (round 3).** The credentials-service stage's run closure (`newCredentialsStage`, `init_stages.go:3318`) is skipped when the recorded image is already this release's. A hook inside it would miss a git copy that wrote a value while the service did not move. The re-checks therefore get their own slot: a stage right after `credentials-copy` and before `catalog-images`, which runs when either one changed anything.
- **F29.** App IDs are per repository (`internal/credsvc/githubread.go:500-509`), but the bundle holds one App key (`internal/credsvc/github.go:294`). Under D4004, when per-repository keys differ, the repositories of the other Apps still cannot mint, and the bundle-wins rule keeps that state.

**Brief 3: run index (`run-index`)**

- **F17 (confirmed; our own cap).** `Client.do` reads at most `maxBody = 16 << 20` and answers "response too large" with Firestore's 200 status (`internal/firestore/client.go:95`, `:559-564`). `recompute` pages the whole `runIndex` collection, 300 per page, with no field mask (`internal/runindex/reindex.go:384-400`). Each entry carries its full launch and record, so one page crosses 16 MiB. `Fold.estimate` asks for 5000 full documents in one request (`internal/runindex/fold.go:1202-1206`).
- **F18.** `fugaro runs reindex` runs the same walk and fails the same way, from the top (`internal/cli/runs_reindex.go:89-120`). It is no fallback.
- **F19.** A failed completion releases the lease and its cursor (`reindex.go:166-173`, `:240-243`). Every later sweep walks again from the top, and the incremental fold never runs while that lasts.
- **F20.** `runs ls` trusts any index with `folded_through` set, complete or not (`internal/cli/runs.go:1083-1085`). That explains "0 runs, index_complete: false".

**Brief 4: the update's own report (`update-report`)**

- **F21.** `tailStep` records a step that warned as `Unchanged` (`internal/cli/init_stages.go:785-807`). The log shows "= Rebuilding the run index (34s)", and the closing line counts it as unchanged ("39 steps (9 changed, 30 unchanged)").
- **F22.** The "… (truncated)" endings come from `pluginwire.Printable` (200 runes, `internal/pluginwire/wire.go:13,32`), applied through `oneLineCLI` to raw upstream error text. The cause (the class, the service's message) is what gets cut.
- **F23.** Which of brief 4's lines remain after the fixes: every "unread" line and the "3 of 3 repositories were not checked" line (`internal/cli/update_jobimages.go:119`) disappear on a healthy installation. On a broken one they stay, and each needs its cause in one line (D4005, task U2).

## Decisions

Numbers D4000–D4029 are reserved for this spec. Each answer is the owner's, given 2026-12-11.

| # | Question | Recommendation | Answer |
| --- | --- | --- | --- |
| D4000 | How the update orders repository reads around the credentials-service deploy (F6, F7) | Drop the repository memo and lift's plan once the credentials-service stage changes anything, and read again after it. A read refused before the deploy prints one line: the service is behind and is read again after it moves. Alternatives: reorder the stages (bigger reshuffle), or fall back to the 0.38 direct read (against D3903) | **Re-read after deploy**, as recommended. Keeps the stage order; no token on a person's machine. After review round 2 (F31): each stage that reads before the deploy registers a re-check, which runs once after the credentials-service stage or the git copy changed anything |
| D4001 | Where #5284 is fixed (F10, F14) | Client: resolve any non-hex ref through `refs/branches?q=name="…"`, which works against an already-deployed 0.39.0 service | **Client via refs/branches**, as recommended. No service change needed |
| D4002 | How the fix ships | 0.39.1 patch, cut once the tasks land | **0.39.1 as soon as possible**, as recommended. GitHub runs cannot mint until then |
| D4003 | Catalog rebuild from a stale copy (F8) | Keep D3811 (resubmit reads no source); the update says in one line when an entry's branch has moved past its copy, naming `fugaro image build <entry>` | **Out of scope, warn**, as recommended |
| D4004 | GitHub App key in per-repository containers only (F1) | Copy when every repository holds the same value; if they differ, copy none and name `fugaro creds set github-app-key` | **Copy the first found**: not the recommendation. A project-wide container still wins over the per-repository ones. In canonical repository order the first container that holds a value is copied, and when another repository's value differs the update prints one line naming the repository whose key it copied. The bundle-wins rule stays: a key already in the bundle is never replaced. Confirmed after review round 1 (F29): the line also names the repositories that still cannot mint, judged by a recorded `github_app_id` that differs from the copied repository's (two keys of one App both mint), and `fugaro creds set github-app-key` |
| D4005 | How a step that warned shows (F21) | A new `warned` state (⚠) in the log and the tally, and the closing line counts warnings. Exit 0 | **⚠ state, exit 0**, as recommended |
| D4006 | `runs ls` on an incomplete index (F20) | While the index is incomplete, read the window from the bucket. With it: field mask, shrink the page on "too large", keep the cursor when completion fails | **Read the bucket**, as recommended |
| D4007 | Interim step until 0.39.1 (F2) | Document it: the owner runs `fugaro creds set github-app-key` from their own terminal; 0.39.1's update makes it unneeded | **Yes, note it**, as recommended |
| D4008 | `PullRequestByBranch` sends `sort`, which the person proxy refuses (F12) | The client drops `sort`, asks with `q` only and picks the newest itself: no allow-list change, and it works against the deployed 0.39.0 service | **Client drops sort**, as recommended (asked in review round 1) |

### Resolutions (one defensible answer, no question)

- **R1 (F11; the owner's go is P2's approval, per `.claude/rules/credentials-service.md`: a person route is never widened without it).** The proxy admits exactly one trailing `/` after `src/<rev>` or `src/<rev>/<path>` on a GET and keeps it upstream. Every other empty segment stays refused.
- **R2 (F12).** Replaced by D4008: the proxy's allow-list is not widened for `sort`.
- **R3 (F13).** Under a person proxy the client does not call `/user`. Its own comments are recognised by the person's identity, or not recognised at all, which is what happens today.
- **R4 (F15).** A contract test runs every Bitbucket provider method a person uses through `gitproxy.Classify` and `Decide`, and `liftRepoAPI` classifies before it answers. The class of bug in F10–F14 then fails a test, not an update.
- **R7 (F24, F25, F30, F31).** The re-read after the deploy (D4000) also covers the images stage's base kinds, the secrets check, the retirement of enrolled roots, the default catalog entry and the catalog guard. The guard's second pass only reads, and only the entries its first pass could not read.
- **R8 (F26).** The git copy treats a repository with an empty provider as GitHub when it records a GitHub App ID.
- **R9 (F3).** When the git copy finds no App key anywhere and the bundle holds none, it says so in one line, naming `fugaro creds set github-app-key`.
- **R5 (F17–F19).** Firestore queries take a field projection. A paged reader halves its page and retries the same cursor on "too large", down to one document. A failed completion keeps the end cursor, so the next pass retries only the completion.
- **R6 (F4, F9, F22).** A read failure the update prints is the update's own sentence: the cause (service behind, the mint's class and status, a refused request shape), never a raw upstream body cut at 200 runes. The guard says "edit or remove the entry" only for an error in the entry's definition.

## Open tensions

None.

## Open items

- **OI1.** Bitbucket's paged listings through the proxy. Its `next` links are absolute `api.bitbucket.org` URLs, the client's `PagePath` refuses another host (`internal/gitprov/httpjson/httpjson.go:85`), and the proxy's `page` must be digits while a src listing's page may be opaque. Whether a listing over one page breaks is Check 1141. If it breaks, it becomes a task under `proxy-shapes`.

- **OI3 (round 3).** A base kind pinned by O2's re-check comes after the stages that deploy from the pins (`init_stages.go:3553`). O2 must deploy it in the same update. The plan's answer is one more apply of the installation root in the re-check slot, only when a pin was added; confirm it, or accept that the kind waits for the next update.
- **OI2 (follow-ups from review round 2, not blocking).** With D4008, the newest pull request is chosen from the first page only, since the PR list admits no `pagelen`. A branch named with 7–64 lowercase hex characters still goes through `commit/`, which Bitbucket also resolves as a branch. F18 wants a test that `fugaro runs reindex` itself completes; I2's tests cover the shared walk.

## UNVERIFIED

- The class of the GitHub 503 on fugaro (`app_key` if the bundle has no key, or `upstream` with a status if it holds a stale one). The log has only the collapsed line (F4). F1 explains either way, since no step put the per-repository key into the bundle.
- That the walk failed at `recompute` rather than mid-walk (the step took 34 s, so a history-job pass had likely left the cursor near the end).
- Why runs from the last day are missing from `runIndex`: most likely the walk-and-restart loop of F19, which stops the incremental fold.
- The 0.38.3 service's exact text: inferred from v0.38.3 source; the log shows only "credsvc: the Author… (truncated)".
