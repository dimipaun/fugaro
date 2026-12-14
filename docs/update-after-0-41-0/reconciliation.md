# Reconciliation: the 0.41.0 update reads every repository

Checked against `origin/main` at `51d5320cf6` on 2026-12-14. Where this document disagrees with `spec.md`, this document wins.

The spec is four independent bug fixes, each with its own test. They make one capability, so there is no capability map.

## Assumptions

- A1. "The checkout stage" in #5495 stands for every reader of the enrolled list. F1 confirms it.
- A2. The fixes ship in a 0.41.x patch release. Nothing stored changes shape, so `fugaro update` needs no migration.
- A3. "The update log" in #5496 is the terminal output of `fugaro update`. The command writes no log file.

## Findings

### #5495: profile-naming repositories are unread

- **F1 (Gap).** Every reader of the enrolled list parses `fugaro.yaml` with no layer, not only the checkout stage. `readEnrolledRepos` (`internal/cli/update_repos_read.go`) resolves over `enrolledLayer(in)`, which is `in.Layer` or the `--project-layer` file. No caller sets `Layer`: not the run's memoized read (`update_repos.go`), not `update_job_model_migrate.go`, and not `doctor.go`. So `config.Resolve` takes its `l == nil` branch, and `layerlessProblems` refuses every file that names a profile. Secrets, lift, checkout, the backlog fold, the job-model migration and `doctor`'s per-repository checks all lose those repositories. A launch reads the layer through `projectLayerOf` (`internal/cli/layer_resolve.go`), which is why it works.
- **F2 (Gap).** The run reads the list once (`Memo`), and the layer stage may publish a new generation later in the same run. A list read before the publish resolves against the previous published layer. That is also the layer every run resolves against until the publish, so it is the right answer. Nothing changes here.
- **F3 (Rule).** `update --check` reads no bucket (R17 of `docs/update-from-anywhere`). Its only layer is the `--project-layer` file. The fix must not add a bucket read to the check.
- **F4 (Gap).** When the layer read fails, today every profile-naming file gets a message that blames the file. The reason must name the failed layer read instead.

### #5496: no `.fugaro/recipes/` leaves a repository unread

- **F5 (Wrong premise).** The issue guesses a 404. The reader already treats a 404 as "no recipes": `absent` (`internal/repofiles/reader.go`) matches a typed `httpjson.StatusError` with status 404. The person proxy passes bitbucket.org's own status and body through (`forwardBitbucket`, `internal/credsvc/bitbucketproxy.go`). So the client got something other than a 404, and the cut line hid the status (U1).
- **F6 (Gap).** The reason is cut at 200 runes by `pluginwire.Printable` (`enrolledView`). Most of that space goes on the echoed request: `failed` writes the whole error chain, including the method and the URL with its sha and query. That is where the status got lost. D4173.
- **F7 (Gap).** Confirming absence (D4170) needs a listing-only read. `gitprov.TreeReader.Tree` reads the bytes of every file under the path, so a `Tree` of the root reads the whole repository. The plan adds an optional one-level listing to `gitprov` and implements it for Bitbucket only (GitHub's 404 is typed and already works). `enrolledReads` (`update_repos_read.go`) wraps the provider and forwards only three readers, so it must forward the new one too.

### #5497: the origin check fetches `main`

- **F8 (Confirmed).** `repoEngine` (`internal/cli/init.go`) calls `baseProjectWarning(ctx, root, cfg.Git.BaseBranch, …)`. That is the file's value or `main`. A launch resolves through `launchBaseBranch` (`internal/cli/basebranch.go`), which is `config.EffectiveBaseBranch`: the file, then `repos.<r>.base_branch`, then the project's `base_branch`, then `main`.
- **F9 (Same class).** `sharedTree` (`internal/cli/image_refresh_shared.go`) keys a shared image off `refs/remotes/origin/<cfg.Git.BaseBranch>`, with the same mistake. `image.go` already does it right, through `config.EffectiveBaseBranch` and `fileSetsBaseBranch`. D4172.

### #5499: the proxy refuses the second page of a listing

- **F10 (Confirmed).** `validParam` (`internal/gitproxy/rules.go`) accepts only digits for `page`. `allowedParams` allows `page` on four calls: `CallSrcRead`, `CallCommentList`, `CallBranchList` and `CallRefList`. D4171.
- **F11 (Confirmed).** `Classify`'s trailing-slash branch returns `ReasonPathMalformed` for any error from `classifyPath`. Resolution: pass `classifyPath`'s own refusal through. A trailing slash on any route other than a src read is still `path_malformed`, and so is `//`.
- **F12 (Rollout).** The #5499 fix is in the credentials service. An installation gets it when `fugaro update` redeploys the service, so there is no operator step. The client does not change.
- **F13 (Rule).** `internal/gitproxy` decides what a Bitbucket token may be used for. Its task is reviewed at opus, with an independent review.

## Decisions

| # | Question | Answer (2026-12-14) |
| --- | --- | --- |
| D4170 | #5496: how does a repository with no `.fugaro/recipes/` stay read? | **Confirm absence.** When the recipes listing fails with anything but a 404, list the root one level deep, then `.fugaro/`. If `recipes` is not there, the repository has no recipes. If the confirmation also fails, the original failure stands. Works whatever the status is; one extra read, only on failure. |
| D4171 | #5499: which calls accept a cursor for `page`? | **Every call that allows `page`**: one rule, a bounded token of `[A-Za-z0-9_-]`, up to 64 characters. Digits still fit. `pagelen` and `max_depth` stay digits. |
| D4172 | #5497: also fix `sharedTree`? | **Fix both.** Both call sites resolve the effective base branch, as a launch does. |
| D4173 | How does an unread repository's reason fit the line? | **Shorten at the source.** For an HTTP failure, the reason is what failed plus `HTTP <status>: <the host's message>`, with no echoed method or URL (the line already names the repository). The 200-rune cap stays. |

Every answer is the recommendation. Each one was given in this conversation, which also approves this reconciliation.

## Considered and declined

- **Shortening the layerless profile message** (`layerlessProblems`, `internal/config/resolve.go`). After F1's fix it prints only for a project that publishes no layer. There, the cut still leaves the cause readable ("names profile X, but profiles come from the project layer"). `fugaro validate` uses the same text, so it stays.

## Open tensions and open items

None.

## UNVERIFIED

- **U1.** The status Bitbucket, through the person proxy, gave for the missing `.fugaro/recipes/` listing. D4170 makes the fix independent of it. To settle it, an owner's run of the current `fugaro update` on a repository with no recipes folder, once T3 has made the reason short enough to show the status.
- **U2.** Whether Bitbucket's comment, branch and ref lists also page by cursor. D4171 covers either case.
- **U3.** The alphabet of Bitbucket's page cursor. The one seen is `67sER`. If Bitbucket ever uses a character outside `[A-Za-z0-9_-]` (`=` or `.`, say), the proxy refuses that page again. Check 1200's image build on a repository with more than 100 files settles the current shape.
