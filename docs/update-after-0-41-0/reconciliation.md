# Reconciliation: the 0.41.0 update reads every repository

Checked against `origin/main` at `51d5320cf6` on 2026-12-14. Where this document disagrees with `spec.md`, this document wins.

The spec is four independent bug fixes, each with its own test. They make one capability, so there is no capability map.

## Assumptions

- A1. "The checkout stage" in #5495 stands for every reader of the enrolled list. F1 confirms it.
- A2. The fixes ship in a 0.41.x patch release. Nothing stored changes shape, so `fugaro update` needs no migration.
- A3. "The update log" in #5496 is the terminal output of `fugaro update`. The command writes no log file.

## Findings

### #5495: profile-naming repositories are unread

- **F1 (Gap).** Every reader of the enrolled list parses `fugaro.yaml` with no layer, not only the checkout stage. `readEnrolledRepos` (`internal/cli/update_repos_read.go`) resolves over `enrolledLayer(in)`, which is `in.Layer` or the `--project-layer` file. No caller sets `Layer`: not the run's memoized read (`update_repos.go`), not `update_job_model_migrate.go`, and not `doctor.go`. So `config.Resolve` takes its `l == nil` branch, and `layerlessProblems` refuses every file that names a profile. Secrets, checkout, the backlog fold, the job-model migration and `doctor`'s per-repository checks all lose those repositories. The lift stage reads through its own opener and never resolves the file (`readLiftRepositories`, `update_lift.go`), which is why it reported nothing. A launch reads the layer through `findLayer` (`layer_resolve.go`, called from `run_layer.go`), anchored on the file's own `project:` and `gcp_project:`, which is why it works.
- **F2 (Gap).** The run reads the list through `Memo`, and reads it again after the credentials service moves (`serviceMoves` → `reposState.forget`). The layer stage may publish a new generation later in the same run. A list read before the publish resolves against the previous published layer. That is also the layer every run resolves against until the publish, so it is the right answer. Nothing changes here.
- **F3 (Rule).** `update --check` reads no bucket (R17 of `docs/update-from-anywhere`). Its only layer is the `--project-layer` file. The fix must not add a bucket read to the check.
- **F14 (Gap, found in review).** A layer applies only to a file anchored on the installation's project: `config.Resolve` refuses a file whose `project:` or `gcp_project:` differs from the layer's (`anchorProblems`), and a file with no `gcp_project:` takes no layer (L9). So one layer for every file would leave such a file unread, though it is read today. The layer is applied only to a file whose anchor (`anchorOf`) is the installation's `project` and `gcp_project`. Any other file resolves with no layer, as it does now.
- **F4 (Gap).** When the layer read fails, today every profile-naming file gets a message that blames the file. The reason must name the failed layer read instead.

### #5496: no `.fugaro/recipes/` leaves a repository unread

- **F5 (Wrong premise).** The issue guesses a 404. The reader already treats a 404 as "no recipes": `absent` (`internal/repofiles/reader.go`) matches a typed `httpjson.StatusError` with status 404. The person proxy passes bitbucket.org's own status and body through (`forwardBitbucket`, `internal/credsvc/bitbucketproxy.go`). So the client got something other than a 404, and the cut line hid the status (U1).
- **F6 (Gap).** The reason is cut at 200 runes by `pluginwire.Printable` (`enrolledView`). Most of that space goes on the echoed request: `failed` writes the whole error chain, including the method and the URL with its sha and query. That is where the status got lost. D4173.
- **F7 (Gap).** Confirming absence (D4170) needs a listing-only read. `gitprov.TreeReader.Tree` reads the bytes of every file under the path, so a `Tree` of the root reads the whole repository. The plan adds an optional one-level listing to `gitprov` and implements it for Bitbucket only (GitHub's 404 is typed and already works). `enrolledReads` (`update_repos_read.go`) wraps the provider and forwards only three readers, so it must forward the new one too.

### #5497: the origin check fetches `main`

- **F8 (Confirmed).** `repoEngine` (`internal/cli/init.go`) calls `baseProjectWarning(ctx, root, cfg.Git.BaseBranch, …)`. That is the file's value or `main`. A launch resolves through `launchBaseBranch` (`internal/cli/basebranch.go`), which is `config.EffectiveBaseBranch`: the file, then `repos.<r>.base_branch`, then the project's `base_branch`, then `main`.
- **F9 (Same class, no caller).** `sharedTree` (`internal/cli/image_refresh_shared.go`) keys a shared image off `refs/remotes/origin/<cfg.Git.BaseBranch>`, with the same mistake. But review found it has no caller: `refreshSharedImages` returns nil (checkout mode retired). It is dead code and can run on no installation. D4172 is amended.

### #5499: the proxy refuses the second page of a listing

- **F10 (Confirmed).** `validParam` (`internal/gitproxy/rules.go`) accepts only digits for `page`. `allowedParams` allows `page` on four calls: `CallSrcRead`, `CallCommentList`, `CallBranchList` and `CallRefList`. D4171.
- **F11 (Confirmed).** `Classify`'s trailing-slash branch returns `ReasonPathMalformed` for any error from `classifyPath`. Resolution: pass `classifyPath`'s own refusal through. A failed `classifyPath` names no call, so a trailing-slash path on another route that is itself refused now reports that refusal's own reason (`call_not_allowed`, say). A route that classifies but is not a src read, and `//`, stay `path_malformed`. Nothing refused before is admitted, and only the reason string changes.
- **F12 (Rollout).** The #5499 fix is in the credentials service. An installation gets it when `fugaro update` redeploys the service, so there is no operator step. The client does not change.
- **F13 (Rule).** `internal/gitproxy` decides what a Bitbucket token may be used for. Its task is reviewed at opus, with an independent review.

## Decisions

| # | Question | Answer (2026-12-14) |
| --- | --- | --- |
| D4170 | #5496: how does a repository with no `.fugaro/recipes/` stay read? | **Confirm absence.** When the recipes listing fails with anything but a 404, list the root one level deep, then `.fugaro/`. The same confirmation covers the other directory the update reads, `docs/backlog/` (found in review round 3). If `recipes` is not there, the repository has no recipes. If the confirmation also fails, the original failure stands. Works whatever the status is; one extra read, only on failure. |
| D4171 | #5499: which calls accept a cursor for `page`? | **Every call that allows `page`**: one rule, a bounded token of `[A-Za-z0-9_-]`, up to 64 characters. Digits still fit. `pagelen` and `max_depth` stay digits. |
| D4172 | #5497: also fix `sharedTree`? | **Fix both** (2026-12-14). **Amended after review:** `sharedTree` has no caller (F9), so there is nothing to fix there. T4 fixes the update warning alone. Removing the dead function is a cleanup outside this brief. The intent (no read of `origin/main` on a `master` repository) is kept. Owner confirmed the amendment 2026-12-14. |
| D4173 | How does an unread repository's reason fit the line? | **Shorten at the source.** For an HTTP failure, the reason is what failed plus `HTTP <status>: <the host's message>`, with no echoed method or URL (the line already names the repository). The 200-rune cap stays. |

Every answer is the recommendation. Each one was given in this conversation, which also approves this reconciliation. D4172 was amended after review (F9).

## Considered and declined

- **Printing the credentials service's `message`** in a short reason (D4173). `WireError`'s rule is that a caller prints the class, never the message. T3 prints the class.
- **Shortening the layerless profile message** (`layerlessProblems`, `internal/config/resolve.go`). After F1's fix it prints only for a project that publishes no layer. There, the cut still leaves the cause readable ("names profile X, but profiles come from the project layer"). `fugaro validate` uses the same text, so it stays.

## Open tensions and open items

None.

## UNVERIFIED

- **U1.** The status Bitbucket, through the person proxy, gave for the missing `.fugaro/recipes/` listing. D4170 makes the fix independent of it. To settle it, an owner's run of the current `fugaro update` on a repository with no recipes folder, once T3 has made the reason short enough to show the status.
- **U2.** Whether Bitbucket's comment, branch and ref lists also page by cursor. D4171 covers either case.
- **U3.** The alphabet of Bitbucket's page cursor. The one seen is `67sER`. If Bitbucket ever uses a character outside `[A-Za-z0-9_-]` (`=` or `.`, say), the proxy refuses that page again. Check 1141's image build (a Bitbucket catalog entry over 100 context entries, still owed) settles the current shape.
