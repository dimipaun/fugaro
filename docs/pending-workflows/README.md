# Pending workflow changes

**Two files are pending: `portal-tests.yml` (the portal's own tests in CI -- the
SPA's vitest suite, the key service's Go suite with the deploy script's test, and
the document store's Firestore suite against the emulator -- staged on
**2026-11-14** by the portal plan's P9.2) and `website-preview.yml` (the website's
preview workflow with the F40 gate added: a `firebase.json` naming a
`.hosting.site` or a `.hosting.target` is refused as well as one naming another
public dir or a lifecycle hook, staged the same day).** The `shard`
job's matrix and steps (`ci.yml`), so that every `test-shard` runner finishes in under
seven minutes, were staged from 2026-11-15, copied in on 2026-11-16 and the staged
copy removed; `## ci.yml` below keeps the record. `images.yml` (the images workflow with
the nightly's republish of an unchanged base skipped, 2026-11-05, issue #1745)
was copied in on 2026-11-11 and its staged copy
removed; see `## images.yml` below.
The console's Windows installer pack,
`console-windows.yml`, was copied in on **2026-11-10** and its staged copy
removed; it was a release-time job rather than a pull-request check (see
`## console-windows.yml` below, which is the record of that change).
**Eight further files here are not workflows at all: `website-promote-comments.md`, `mobile-release-comments.md`, `console-release-comments.md`, `console-linux-comments.md`, `console-tests-comments.md`, `console-windows-comments.md`, `ci-hygiene.yml.snippet` and `ci-test-miss-report.yml.snippet`.** Six of them are comment-only corrections. Three were staged on **2026-11-07**, for three workflow files whose comments still say a reviewer approves a release; `console-linux-comments.md`, staged on **2026-11-09**, corrects a comment of `.github/workflows/console-linux.yml` whose count of pinned Electron hashes went stale when the `win32-x64` hash landed; and the comment `#3566`'s Node range invalidated, on **2026-11-22**, is staged in `console-tests-comments.md` and `console-windows-comments.md`, and as a second correction inside `console-release-comments.md` and `console-linux-comments.md`. The two `.yml.snippet` files are a step each for a job of `.github/workflows/ci.yml`: `ci-hygiene.yml.snippet` is the `hygiene` step for its `check` job, and `ci-test-miss-report.yml.snippet` is the miss report for its full run. The six are `.md` and the two are `.yml.snippet` for the same reason: none of the eight is a pending workflow, none is enumerated as such by the docs tests or by `website/test/readme.mjs` (both walk this directory for `.ya?ml` alone), and neither count above moves. See `## The comment-only fragments` below — which maintains the six remaining names in the list above, and only those — and `## ci-hygiene.yml.snippet` and `## ci-test-miss-report.yml.snippet` for the two.
**Two other files stay staged here by design: `console-tests.yml` and `console-release.yml`.** Both were copied into `.github/workflows/` by the owner, and unlike every other file here their staged copies are kept, because their tests assert the copy under `.github/workflows/` is byte-identical to the staged one (see their sections below). Nothing else is pending: the shared package's test job, `shared-tests.yml` (mobile plan Task P4.3), was copied into `.github/workflows/` by the owner on 2026-10-22 (its staged copy is removed; see `## shared-tests.yml` below); Dependabot's watch over `console/`'s npm dependencies, `dependabot-console.yml`, was copied over `.github/dependabot.yml` on the owner's approval of 2026-10-23 (its staged copy is removed; see `## dependabot-console.yml` below); the mobile app's release workflow, `mobile-release.yml`, was copied into `.github/workflows/` on the owner's approval of 2026-10-23 (its staged copy is removed; see `## mobile-release.yml` below); the website's two manual deploy workflows, `website-preview.yml` and `website-promote.yml` (#566), were copied into `.github/workflows/` by the owner (their staged copies are removed); `ci.yml` was copied in on 2026-10-17 (#504, staged copy removed in #508) and staged
again on 2026-11-08 for the workspaces work's `workspace` root and the longer test timeout,
which entered the tree after that copy; that staging was copied in on **2026-11-11** (#2350) and
its staged copy removed; it was staged a third time from **2026-11-15** for the
`shard` job's timings, copied in on 2026-11-16, and written out a fourth time on **2026-11-22**
for the selector (CS6) and copied in the same day, with nothing of it left pending (see `## ci.yml` below, the record of all four);
and `images.yml` was copied in and its staged copy removed in `6b57ba9`, staged again by C1.14 for the credentials service's image leg, and that copy was applied and removed on 2026-10-30 (see `## images.yml` below). A future workflow change that a run needs is staged here as the real file plus the change, and the owner copies it in.

**2026-11-07: the three release environments no longer require a reviewer.** The owner removed the approval click from `website-live`, `console-release` and `mobile-release` — the three GitHub environments the website's promote, the console's signing and the mobile app's build-and-submit read their material through. The environments themselves stay: they are what carries each deployment branch policy, each environment secret and each set of repository variables. What holds a job to a reviewed commit is now stated in one place — `docs/release.md`, "What fences a release now": the deployment branch policy (`main` only for `website-live` and `mobile-release`, `console-v*` tags for `console-release`, plus `mobile-v*` for the app's own tags), the Workload Identity Federation provider's `refs/heads/main` and `workflow_dispatch` condition for the website's two workflows, the **"protect release tags"** ruleset over `v*`, `console-v*` and `mobile-v*` (which restricts updates and deletions — its **creation** rule is an owner step that page gives, still owed), and `scripts/release-gate.sh`, which each publishing workflow runs first — a script read from the tagged tree, so it catches a tag on an off-main or red commit rather than someone who controls that tree. **A second step is owed on that same page, and it is not a setting that exists yet either**: a guard on the mobile workflow's manual dispatch, whose trigger carries none where `website-promote.yml`'s job carries `github.actor`. That page also gives the one `gh api` call that puts a click back, with no id written down. **Every sentence below that says a person approves a deployment, or that the owner is an environment's only required reviewer, is the record of what was true before that date** — including the ones about `console-release` and `website-live`, which are applied files whose comments still carry the old text; `## The comment-only fragments` below holds the corrections for those comments.

- **`shared-tests.yml`** — the whole CI job for `shared/`'s tests, mobile plan Task **P4.3**: a `main`-filtered push and pull request under `shared/**`, `contents: read`, `npm ci` and `npm test` on Node 22 and Node 26, and every `shared/*/mutation-proof.sh` in the package, every action pinned by full commit SHA. `shared/` is outside the Go module, so no job in `ci.yml` runs it. **Applied, not pending:** it was staged by a Fugaro run that cannot push a `.github/workflows/**` change, copied into `.github/workflows/shared-tests.yml` on 2026-10-22 and its staged copy removed; see `## shared-tests.yml` below, which also records what the job will report on `main`.
- **`website-preview.yml`** and **`website-promote.yml`** — the website's two new workflows, both `workflow_dispatch`-only: one builds a chosen ref and deploys it to a Firebase Hosting preview channel of the site's own project and prints the preview URL, the other promotes an existing preview channel to live and is the owner's alone (`environment: website-live` plus a guard on `github.actor`). Staged by a Fugaro run that cannot push a `.github/workflows/**` change. **Read `docs/website/preview-promote.md` first**: it carries the owner-only one-time setup (the Workload Identity Federation pool and provider, the deployer service account and its Firebase Hosting roles, the `website-live` environment and the three repository variables) that both files need before they can run at all.
- **`console-linux.yml`** — the console's **Linux build check**: one job on `ubuntu-latest` that packs the AppImage and the `.deb` on every pull request and every push to `main` and uploads them, holding no secret at all. Staged by the 2026-10-20 run that packages the console for Linux (the owner's ruling: Linux for 0.10.0, unsigned). It is its own workflow rather than a second job in `console-tests.yml` because the release gate's required-check list is derived from that file's job set; see `## console-linux.yml` below.
- **`console-release-linux.yml`** — the console's signing, notarisation and publishing pipeline **with the Linux legs added**: a third job that builds and verifies the unsigned AppImage and `.deb`, and a `publish` that merges both legs, signs one merged `console-sha256sums.txt` keyless with cosign and attaches everything to `console-vX.Y.Z`. It runs on the release tag and **never on a pull request**, so it is the first of the three files here that are not pull-request checks. It supersedes the staged `console-release.yml`, so its copy-in is three commands; see `## console-release-linux.yml` below.
- **`console-release-feed.yml`** — the console's signing, notarisation and publishing pipeline **with the console's update feed added**: the macOS `release` job writes electron-updater's `latest-mac.yml` beside the `.zip` it has just verified, sums it into the job's `console-sha256sums.txt` and uploads it with the other assets, and `publish` requires it, checks it against the sums and attaches it — so the release carries the feed under the one keyless cosign signature over the merged sums file. It runs on the release tag and **never on a pull request**. It supersedes the staged `console-release.yml`, so its copy-in is three commands; see `## console-release-feed.yml` below.
- **`console-release-symbols.yml`** — the console's signing, notarisation and publishing pipeline **with the crash reporter's symbols stamped into the build and then uploaded**: two steps — a build with no secret in its environment, then the stamp that writes `dist/main`'s debug id **before** the signing step packs it — which is why the signing step's first pack changes from `npm run package` to the same packer without its build, `npm run package:targets -- --dir` — and, after the artifacts have been verified and before they are uploaded, a step that pushes the packaged app's native debug files and the main process's JavaScript and source maps to Sentry (org `fugaro`, project `fugaro-console`, the EU region) — the maps under the console's own version, which every event now names as its release, and the native debug files keyed by the debug id inside each one, so `debug-files upload` takes no release at all. **One piece is still missing**: the pinned SDK fills an event's debug images from `globalThis._sentryDebugIds`, which the bundler shims write into a *bundle*, and the console's main process is unbundled `tsc` output — so an event carries the release and no image yet, and the four things now true (and the one that is not) are in `## console-release-symbols.yml` below. It carries the running file's text plus those three steps and the one changed pack line, and **it is the file that adds `SENTRY_AUTH_TOKEN` to the `console-release` environment**; each step prints one line and exits 0 while that secret does not exist, so the copy-in is inert until the owner adds it. It runs on the release tag and **never on a pull request**. It supersedes the staged `console-release.yml`, so its copy-in is three commands; see `## console-release-symbols.yml` below.
- **`console-windows.yml`** — the console's **Windows pack**, and the second of the three files here that are **not** a pull-request check (`console-release-linux.yml` above is the first and `mobile-release.yml` below is the third): one job on `windows-latest` that typechecks, runs the unit suite and packs the unsigned NSIS installer **at release time only** — the release tag, or a `workflow_dispatch` before one, and **never on a pull request**, not even path-filtered — and uploads it, holding no secret at all. Staged by the 2026-10-20 run that plans the console's Windows build (the owner's ruling of that date: the console drives the **Linux** `fugaro` inside WSL, unsigned), and re-cut the same day for the owner's answer to that plan's decision D7, whose words were *"a waste of resources; if there are problems we will fix them then"*. **Every edit it once asked for has landed** — the `package:win` script and the `win32` fuse row, the `win` block that names the Windows target, the POSIX repairs that let the unit suite run on a Windows runner, and the `win32-x64` Electron checksum pin (**2026-11-09**, implementation-plan.md T-B3: `build.electronDownload.checksums` pins the fourth hash and `console/test/unit/fuses.test.ts` holds it to the lockfile's own `checksums.json`) — so what is left is that the job has never run, and the file's own header says so first. It is its own workflow rather than a second job in `console-tests.yml` for the reason `console-linux.yml` gives below; see `## console-windows.yml` below.
- **`mobile-release.yml`** — **applied on 2026-10-23, not pending** (copied into `.github/workflows/` and its staged copy removed; what follows is the record). The **mobile app's release**, staged on 2026-10-20 on the owner's rulings of 2026-10-19/20 and reworked on 2026-10-21 after the security review of #777 (the build runs from GitHub Actions on each release tag, and by hand). On every `mobile-v[0-9]+.[0-9]+.[0-9]+` tag (the app's own stream since the owner's ruling of 2026-10-22) and on a manual dispatch, **one job per platform** builds on EAS and submits the finished build to TestFlight's internal testers and to Play's internal-testing track, behind the `mobile-release` GitHub environment — whose required reviewer, the owner, was removed on 2026-11-07, as `console-release`'s and `website-live`'s were, so what fences the jobs now is that environment's deployment branch policy, the release gate each job runs (the tagged tree's own copy of it) and the tag ruleset — whose **creation** rule is still owed, which is what `docs/release.md`, "What fences a release now", gives as the owner step that stops a `mobile-v*` tag being created on an unreviewed commit. **On this stream alone there is a second one**: the workflow's `workflow_dispatch` — the dry run, and the re-submit after a rejection — carries no actor guard where `website-promote.yml`'s job carries `if: github.actor == 'dimipaun'`, so anyone with write access can start a manual submission, and that page gives the owner both steps that close it (the environment section below says the same under its own note about putting a reviewer back). The two jobs are independent, **both are enabled**, and one repository variable (`MOBILE_RELEASE_DISABLED_PLATFORMS`) can turn either off; see `## mobile-release.yml` below, which carries the Android first-release checklist.
- **`console-release-tag.yml`** — the console's **own release stream**: the staged `console-release.yml` with its trigger moved from the CLI's `vX.Y.Z` tag to the console's own `console-vX.Y.Z` tag, a step that refuses a tag whose X.Y.Z is not `console/package.json`'s own `version`, a step that refuses a version whose notes file `docs/releases/console/vX.Y.Z.md` is missing, and a `publish` whose release body is that notes file rather than the string it used to inline. The three release streams are independent (owner addendum 2026-10-22: CLI = animals, Console = fruits, Mobile = birds); nothing else in the file moved, and `scripts/release.sh` and `scripts/release-gate.sh` stay CLI-only. **Applied on 2026-10-23**: it was copied over the staged `console-release.yml` and into `.github/workflows/console-release.yml`, and its own staged copy is gone, so the byte-identity clause in `TestDocsConsoleReleaseWorkflowIsStagedAndPinned` holds on the new text; see `## console-release-tag.yml` below, which is now the record.
- **`dependabot-console.yml`** — **applied on 2026-10-23, not pending** (copied over `.github/dependabot.yml` and its staged copy removed; what follows is the record). **Dependabot's watch over the console's npm dependencies**, staged on 2026-10-23 on the owner's ruling of 2026-10-22. It is **not a workflow and not a file of its own**: it is the whole of `.github/dependabot.yml` as it should read once the console is watched -- the `github-actions` entry that runs today, unchanged, plus one `npm` entry for `/console`, weekly and **grouped** so that minor and patch bumps arrive as one pull request a week (a major, Electron's included, stays outside the group and arrives on its own for a deliberate look). **A staging file is not strictly forced here** -- `.github/dependabot.yml` is not under `.github/workflows/`, so an agent run may write it -- which is exactly why this plan stages it: `docs/desktop-console/implementation-plan.md`'s open item 5 reserved the decision for the owner, and the ruling of 2026-10-22 is "stage it, with the copy-in step, and let them apply it". See `## dependabot-console.yml` below for the copy-in commands and for the two sentences that copy-in has to update.
- **`images.yml` — applied on 2026-10-30, not pending** (copied into `.github/workflows/` and its staged copy removed; what follows is the record). The staged copy was the running `.github/workflows/images.yml` plus the credentials service's image leg (credentials-service plan, task **C1.14**): the `credentials` job that builds `images/credentials/Dockerfile`, smoke-tests it, holds it to a size budget and secret-scans it on every run, the `credentials` kind in the `version` job's list, the `publish-credentials` job that publishes it and gives it the same signed `<version>-pinned` tag the base has (which `fugaro update`'s credentials stage resolves and verifies), and the `credentials` image in `verify-public`'s pull-back loop. Staged by a Fugaro run that cannot push a `.github/workflows/**` change; see `## images.yml` below for the diff, the one command that applies it and the steps that have to go with it. **The two earlier `images.yml` changes are records, not requests:** the signing of the pushed base image by its OCI digest (cosign, keyless) and the nightly-immune `<version>-pinned` tag (plan Task 1 of `docs/retire-image-mirror/implementation-plan.md`) was copied in and `git rm`'d from here in `6b57ba9`, and the 0.7.0 hard cut (`838e0b0`) before it.

**`console-tests.yml`** — the desktop console's own tests in CI, staged by Task 1.4 of `docs/desktop-console/implementation-plan.md` and applied by the owner as Task 1.5. **It holds no secret of any kind**, its only trigger is `workflow_dispatch` — it ran on every pull request and every push to `main` until the owner's ruling of 2026-11-07 moved every workflow that ran on push to a hand dispatch (`e5d6ba7c`, #1960) — and unlike `images.yml` **its staged copy is kept after the copy-in** (`TestConsoleTestsWorkflowIsStagedAndPinned` asserts the two files are byte-identical from then on): see `## console-tests.yml` below.

**`console-release.yml`** — the desktop console's signing, notarisation and stapling pipeline, staged by Task 4.2 of the same plan and applied by the owner as Task 4.5, together with the protected GitHub environment its secrets live in. **It is a separate file from the tests workflow on purpose, and the split is a security boundary rather than tidiness**: this job reads the Apple signing certificate and the App Store Connect key, and a branch of this repository can open a pull request, so a job holding that material must never sit in a file that runs on every pull request. Its staged copy is kept after the copy-in too: see `## console-release.yml` below.

The two `images.yml` changes that *were* applied — the 0.7.0 hard cut (`838e0b0`, which is why the file has no legacy per-kind `base` job) and the signing change (`6b57ba9`) — are the file's history, and so is the third staging (C1.14's credentials leg, below), applied on 2026-10-30. Each time it is staged again, the `## images.yml` section's older text is replaced by the newer one.

Fugaro refuses to push a commit that touches `.github/workflows/**`
(GitHub rejects the push). When a Fugaro run needs to change a workflow
file, it writes the file's full intended new content here instead, under
the same name, for a human to copy in by hand after reviewing it.

**Copying a file in:**

```sh
cp docs/pending-workflows/website-preview.yml .github/workflows/website-preview.yml
cp docs/pending-workflows/website-promote.yml .github/workflows/website-promote.yml
git add .github/workflows/website-preview.yml .github/workflows/website-promote.yml
git rm docs/pending-workflows/website-preview.yml docs/pending-workflows/website-promote.yml
git commit -m "..."
```

**`images.yml`'s copy-in steps for the C1.14 staging that applied them, in order**
(kept as the record of that copy-in; the staging pending today is
`## `images.yml` — staged again` below, which carries its own copy-in block and its own
pair of sentences to rewrite. What follows describes the **credentials** copy-in: its
(3) and (5) are about images and secrets this staging does not touch). (1) Copy the file
in with

```sh
cp docs/pending-workflows/images.yml .github/workflows/images.yml
git rm docs/pending-workflows/images.yml
git commit -m "..."
```

(2) The `git rm` is load-bearing here for the reason it is for the website
pair and `shared-tests.yml`: while a staged copy exists, `images/base_workflow_test.go`'s
`readWorkflow` reads *it*, so leaving it in place would freeze those checks on
its bytes and hide a later edit or deletion of the real file's jobs.
(3) Update the sentence at the end of `website/README.md` that says what
`docs/pending-workflows/` holds: it says "now holds **four** pending workflows"
and names `docs/pending-workflows/images.yml` among them; after this copy it
holds three (fewer if another has been copied in by then), and
`website/test/readme.mjs` checks the count, the names and the directory in both
directions (it reads the whole flattened page, so the name has to go from
every backticked mention on it, not only from that sentence). (4) Update **this
document**, which would otherwise go on describing a staged copy that is gone:
the opening line's count and this section's status line. (5) Update
**`docs/release.md`**, whose `## What a tag does` section enumerates the images
`images.yml` builds, smoke-tests, scans and publishes and which of them carries
the signed `<version>-pinned` tag: once this copy is in and the credentials
image ships, that sentence is stale in the way `.goreleaser.yaml`'s release
notes and `website/README.md` were already updated for, so it has to name
`fugaro-credentials` too — built and scanned on every run, published with the
others, and **signed and pinned the way `fugaro-base` is** (the `-pinned` tag
`fugaro update`'s credentials stage resolves), with `verify-public` pulling it
back. Nothing holds that sentence to the workflow — unlike `website/README.md`'s
count, which `website/test/readme.mjs` checks in both directions — so this step
is for the reader rather than for a red test. (6) Compare the action
pins with the other workflows' first — Dependabot does not watch
`docs/pending-workflows/`, so nothing else will (see `## Before you copy: check
the action pins` at the end).

The website pair's two commands are above; **the other files' sections are below, and each carries its own copy-in
block**: `console-windows.yml`, `mobile-release.yml` (both 2026-10-20),
`dependabot-console.yml` (2026-10-23), `core-without-ee.yml` (2026-10-24,
licensing plan task L1.7), `ee-edition.yml` (2026-10-29, ee-reorg plan task
E1.6) and — as the record of changes the owner has since applied — the five
release supersessions `console-release-linux.yml`, `console-release-tag.yml`,
`console-release-feed.yml`, `console-release-symbols.yml`, `console-linux.yml`,
each supersession with an extra command because it also replaces the staged
`console-release.yml`. **`console-linux.yml`, `console-release-linux.yml`,
`console-release-tag.yml`, `mobile-release.yml`, `dependabot-console.yml` and
`shared-tests.yml` are applied and their staged copies are gone**; what is
pending today is the opening line's two files, and the directory is the
authority for that.

**The website pair's own copy-in steps, in order.** (1) Do the one-time setup
in `docs/website/preview-promote.md` first — the workflows refuse to run
without the three repository variables, and the promote job needs the
`website-live` environment to exist before it can deploy at all — since 2026-11-07 that environment requires no reviewer, so what it holds the job to is its `main`-only deployment branch policy.
(2) Copy both files in with the two commands above, in **one** commit: they
are a pair (a preview that cannot be promoted is not the feature), and the
`git rm` is load-bearing for the same reason it was for `images.yml` — while a
staged copy exists, `internal/cli/docs_website_deploy_test.go` reads *it*, so
leaving one in place would freeze those checks on a file nobody deploys from.
(3) Start `website-preview` by hand for a ref and a channel, open the URL it
prints in the run summary, and only then start `website-promote`.

**The `git rm` is for `images.yml` and the website pair, and it is not the rule for every file here.**
`console-tests.yml` and `console-release.yml` below are copied in **without** removing the staged copy,
because their tests assert the two files are byte-identical while both exist — see
those sections for the command and the reason.

The `git rm` is not cleanup, it's load-bearing, and `images.yml` is where that
has been paid twice and is being paid a third time: its staged copy is back
(C1.14), so the static Go
tests that pin that workflow's shape (`images/base_workflow_test.go`'s
`readWorkflow`,
used by `TestImagesWorkflowPublishesAMultiArchBase`,
`TestOnlyPublishJobsHoldPackagesWrite`,
`TestVerifyPublicRunsEvenWhenPublishBaseIsSkipped`,
`TestImagesWorkflowBuildsTheBaseAndHistory`,
`TestPublishBaseSignsByOCIDigestOnPushOnly` and its companion
`TestSigningProblemsFindEveryMutation` — the two that pin the base image's
signing chain — plus
`images/verify_public_test.go`'s `TestImagesWorkflowPublishesAndVerifiesEveryImage`)
read the pending file **while it exists** — which it does again now, so what
they judge today is the staged copy — and fall back to the real
`.github/workflows/images.yml` once it is gone, as they did between `6b57ba9`
and this staging. If the pending file were
left in place after the copy, those tests would keep reading its frozen
content forever and would never notice a later edit — including an
accidental deletion — to the real file's `fugaro-base`/`publish-base`/
`credentials` jobs. Once the pending file is removed, the real file is read on
its own and *must* contain the base jobs, so deleting them (by hand, by a bad
merge, anything) fails the tests immediately.
`TestReadWorkflowFallsBackOnlyWhilePending` pins this fallback directly,
against temp files, independent of the real repository state.
`images/cloudbuild_test.go`'s `TestCIWorkflowTestsEveryTerraformRoot` reads
`ci.yml` the same way, through the same `readWorkflow`: while the pending
copy exists it is what the root loop is checked against, and once it is gone
the real `ci.yml` must name every root under `deploy/terraform/gcp/roots/`
on its own, so a copy that dropped `compute` (or a later deletion of it)
fails that test rather than leaving the root untested.
`internal/cli/docs_website_deploy_test.go`, the checker for the two website
files below, is written the same way: it reads a staged copy **while it
exists** and falls back to the real `.github/workflows/website-*.yml` once it is
gone. (It used to fail when both existed, on the assumption that a copy-in is
one commit that adds the real file and removes the staged one. The F40 staging
below is the case where that assumption does not hold: `website-preview.yml`
already runs, and what is staged is the change to it, so both files are in the
tree at once and the staged one is the file under review.)

## `portal-tests.yml`

**Status: `portal-tests.yml` is staged and pending (2026-11-14, portal plan P9.2).**
It is the portal's own tests in CI, and none of the three runs anywhere today:
`ee/portal/` is an npm package outside the Go module, so no job in `ci.yml`
reaches the SPA at all, and `ee/keyservice/docstore/firestore_test.go` is a
`//go:build firestore` file that skips without `FIRESTORE_EMULATOR_HOST`, which
no workflow provides. Its only trigger is `workflow_dispatch`, like every other
workflow here that used to run on push (the owner's ruling of 2026-11-07).

Three jobs, none of which holds a secret or authenticates to anything:

- **`portal`** — the SPA: `npm ci` from `ee/portal/package-lock.json`, npm
  pinned to 11.19.0 (the version that wrote that lockfile, as `ci.yml`'s rules
  job and `website-preview.yml` pin it), and `npx vitest run` over the whole
  suite. `ee/portal/test/hosting.test.ts` is the file that makes the portal's
  hosting configuration load-bearing: it reads `ee/portal/firebase.json`
  directive by directive and holds its rewrite to the service P1.7's Terraform
  deploys and to the region `scripts/deploy-portal.sh` deploys it to. The
  script reads that configuration too — it is the file it deploys — so what
  this suite is alone in holding is the file's own shape, directive by
  directive, rather than the agreement between it and the two files it has to
  match.
- **`keyservice`** — `go test ./ee/keyservice/...`, and
  `bash scripts/deploy-portal_test.sh`, which runs the owner-run deploy script
  with node, npm, gcloud, firebase, git and go stubbed on PATH: it builds
  nothing, deploys nothing and reaches no network. **The Terraform-tagged suite
  is deliberately not run here** — it needs the `terraform` tag, and the job
  that hands the go tool that tag is the change the `## ci.yml` section below
  writes down for the owner to apply by hand; no `ci.yml` is staged in this
  directory.
- **`firestore`** — Java 21, the `firebase-tools` pinned in
  `internal/budget/rules/emulator/package.json`, installed **from that tree**
  rather than by version, exactly as `ci.yml`'s rules job installs it: the
  emulator runs the version that tree pins — the rules tests' own — rather than
  a second one named in this job. (The website's two workflows do install
  `firebase-tools@15.19.0` by version, so the tree does hold a second one; this
  job is not the place to unify them.) The emulator jar is cached under this
  job's **own** key,
  `firebase-emulators-firestore-${{ hashFiles('internal/budget/rules/emulator/package-lock.json') }}`
  — not `ci.yml`'s, which caches the Realtime Database emulator's jar: a
  different jar under the same key would be a key one job saves and the other
  then restores or, on an exact hit, never saves at all, so each job downloads
  its own jar on every run. The job runs
  `firebase emulators:exec --only firestore --project fugaro-portal-test
  --config ee/portal/firebase.json`, which exports `FIRESTORE_EMULATOR_HOST` to
  the child and runs `go test -tags firestore ./ee/keyservice/docstore/...`
  under it.

  **What that does and does not test.** It tests the **store backend**: the same
  conformance suite the in-memory store passes, run against Firestore, so the
  two answers are the same answers. It does **not** test
  `ee/portal/firestore.rules`. The suite builds its client with
  `firestore.NewClient` — the server SDK, which reaches the emulator as an owner
  and is not subject to rules at all — and against the project
  `fugaro-portal-test`, which is the `(default)` database, while the rules in
  `ee/portal/firebase.json` belong to the named database `portal`. So the denial
  the deploy uploads is never evaluated by this job. What holds it today is
  static: `TestFirestoreRulesDenyClients` (P1.5) reads the file and refuses
  anything but the denial, and it runs under the `terraform` tag. A test that
  really exercises the rules — a client SDK, or the emulator's REST API, against
  the `portal` database — is owed a task of its own; until then the denial's
  shape is checked and its behaviour is not.

It deploys nothing and runs no Fugaro command: the portal's deploy is
`scripts/deploy-portal.sh`, which is OWNER-RUN and refuses a coding agent's
session (R5 as amended by D440).

**The copy-in, from the repository root:**

```sh
cp docs/pending-workflows/portal-tests.yml .github/workflows/portal-tests.yml
git rm docs/pending-workflows/portal-tests.yml
git commit -m "ci: the portal's own tests (P9.2)"
```

**The two sentences that same commit writes**, which say what the directory is
left holding once this file is applied — `website-preview.yml` alone, unless it
has been applied first, in which case **that** copy-in's pair is the one to
write, and it is printed in `## website-preview.yml and website-promote.yml`
below. The first goes in this file's opening line, in place of the one naming
`portal-tests.yml`; the second replaces the sentence at the end of
`website/README.md` that counts the same files:

```text
**One file is pending: `website-preview.yml` (the website's preview workflow with the F40 gate).**
```

```text
`docs/pending-workflows/` now holds one pending workflow, `docs/pending-workflows/website-preview.yml`.
```

## `shared-tests.yml`

**Status: `shared-tests.yml` is applied, not pending.** The copy was made on 2026-10-22 by the commit "ci: apply the shared package tests workflow (P4.3)" — `.github/workflows/shared-tests.yml` is the file that runs, the staged copy is gone — and this document's opening line no longer names it. `internal/cli/docs_shared_tests_workflow_test.go`'s **`TestSharedTestsWorkflowStagingStateIsWhatTheReadmeSays`** reads this line, the opening line and the tree together and fails if any two of them disagree, in either direction: while the staged copy exists this line must read `staged and pending`, and once the owner has copied the file in and removed the staged copy it must read `applied, not pending`. Naming that test is checked as well, so the name cannot drift out of the document that depends on it.

**A new file**, so nothing is replaced: it stages `.github/workflows/shared-tests.yml` entire, the CI job for `shared/`'s tests (mobile plan Task **P4.3**). The plan describes that job as a change to `ci.yml`, and it is a file of its own here because the brief for this run asked for the job "as a whole new workflow file"; the job's content is the plan's either way.

**Why `shared/` needs a job of its own.** `shared/` (P0.1-P1.5) is a second artifact outside the Go module, like `console/` and `website/`: `go build ./...`, `go vet ./...`, `gofmt -l .` and every job in `ci.yml` take no notice of it, so until this file exists the package's tests run **only where someone runs them**. That is the gap `docs/mobile/implementation-plan.md` records as open item 4 and `shared/README.md` states under "Two honest gaps". The package has no dependencies at all, so `npm ci` here is the check that the committed `package-lock.json` is installable rather than a download.

What the job is, in one line: on a push or pull request to `main` that touches `shared/**` or this workflow's own path, run `npm ci` then `npm test` in `shared/` on **Node 22 and Node 26**, then run **every `shared/*/mutation-proof.sh` the package carries** — the step globs for them rather than listing them, so a module that adds one is covered without an edit to the job; `contents: read`, one cancelling run per ref, every action pinned by full commit SHA, no secret anywhere. The scripts in the tree today, and the check that keeps this list true, are in the section below.

**The owner's steps, exactly:**

```sh
# 1. Review this file, then copy it in.
cp docs/pending-workflows/shared-tests.yml .github/workflows/shared-tests.yml
git add .github/workflows/shared-tests.yml
# 2. The git rm is load-bearing, not cleanup: while this file exists,
#    internal/cli/docs_shared_tests_workflow_test.go reads IT, so leaving it
#    in place would freeze those assertions on its bytes and hide a later edit
#    or deletion of the real file's job.
git rm docs/pending-workflows/shared-tests.yml
# 3. Say so where the site says what this directory holds -- the last section
#    of website/README.md says "... docs/pending-workflows/ now holds one
#    pending workflow, docs/pending-workflows/shared-tests.yml -- the shared
#    package's test job (mobile plan Task P4.3), which is not this site's: the
#    website's two manual workflows ...". With the staged copy gone, the
#    directory holds none and that sentence is false; website/test/readme.mjs
#    holds it to the directory in both directions, so BOTH the count and the
#    file name have to go: "docs/pending-workflows/ now holds no pending
#    workflow: the website's two manual workflows ...". (A name the README
#    keeps while the directory no longer holds it fails the check even with
#    the word corrected -- and the check scans the WHOLE document, so the last
#    backticked `docs/pending-workflows/shared-tests.yml` anywhere on the page
#    has to go, not only the one in that sentence.)
$EDITOR website/README.md
git add website/README.md
# 4. Update THIS document, which says what is still pending and would
#    otherwise go on describing a staged copy that is gone -- the same thing
#    `images.yml`'s bullet had to do when it was applied:
#      - the opening line: "One file is pending: `shared-tests.yml`" stops
#        being true of this directory;
#      - the `## shared-tests.yml` section: its Status line becomes
#        "**Status: `shared-tests.yml` is applied, not pending.**", with the
#        commit that applied it, and the bullet above the section stops saying
#        it was staged for the owner to copy.
#    TestSharedTestsWorkflowStagingStateIsWhatTheReadmeSays fails while the
#    tree and those two lines say different things, in either direction, so
#    copying the file in without this step leaves `main`'s Go tests red.
$EDITOR docs/pending-workflows/README.md
git add docs/pending-workflows/README.md
git commit -m "shared: run the shared package's tests"
```

**Steps 3 and 4 are not decoration, and they are the two steps someone copying `images.yml` before did not have to take for `images.yml` itself** (`images.yml`'s own bullet in this document was edited when it was applied; that is step 4, and it is the step nobody wrote down until now). `website/test/readme.mjs`'s **last** test — the file's closing `test(...)`, "the README claims about docs/pending-workflows/, firebase.json and the deploy script are literally true" — is what compares the page with `docs/pending-workflows/`, and it does so over the **whole** document rather than over that one sentence: it collapses every run of whitespace in `website/README.md` to a single space and then collects **every backticked `docs/pending-workflows/<name>.yml` the document prints anywhere**, which must be exactly the `*.yml` files the directory holds apart from the console's two kept-by-design copies (in both directions — a staged file nobody named, and a name with nothing staged, both fail), while its count word (`no`/`one`/`two`/`three`/`four`) must be that number; the console's two are excluded from that set and held instead to being byte-identical, each to the file of the same name under `.github/workflows/`. **So every backticked `docs/pending-workflows/<name>.yml` anywhere on the page is a claim that the file is pending, and the sentences that carry the claim are not the only place it can appear**: writing the path for an applied workflow in some other paragraph — the console's two, say, which the page names bare today — fails the check even when this sentence is right, so a cross-reference to a copied-in file has to be written without it. Copying this file in and `git rm`-ing it without step 3 leaves the sentence naming a file that is no longer there, and the site's own `npm run check` goes red on `main`. The test reads the count as a word and compares it as a number, so the sentence is the only thing to update — but it is the sentence, name and count together, that has to match.

**Step 4 is the same idea one level up: this document is itself a claim about the tree, and it goes stale the moment the copy lands.** The `images.yml` bullet above shows what "applied" looks like in it (`**`images.yml` — applied, not pending.**`, with the commit that did it), and `TestSharedTestsWorkflowStagingStateIsWhatTheReadmeSays` is what makes the difference load-bearing rather than a matter of tidiness: it reads this section's `**Status: `shared-tests.yml` is …**` line, the document's opening line and the state of `docs/pending-workflows/shared-tests.yml`, and fails if they disagree — `staged and pending` while the staged file is gone, or `applied, not pending` while it is still there, are both red. It also fails if this document stops naming that test, so the name cannot drift away from the paragraph that points at it.

There is no timing constraint, unlike `images.yml` below: the job is not part of any release path, nothing else reads it, and steps 3 and 4 can land in the same commit as the copy.

**Before copying: check the pins.** Dependabot does not watch this directory, so the two pins here can lag `main`'s. The file uses the SHAs `main` had on 2026-10-18 — `actions/checkout@3d3c42e5aac5ba805825da76410c181273ba90b1` (v7.0.1, `ci.yml`'s pin) and `actions/setup-node@949feb2413d6458794dcd2491c4babbbce0c15c1` (v7.1.0, `ci.yml`'s pin) — both verified against their tags with `gh api repos/<owner>/<repo>/git/ref/tags/<tag>` when the file was staged. Compare them with `grep -h 'uses:' docs/pending-workflows/shared-tests.yml .github/workflows/*.yml | sort -u` and keep the newer SHA. Once the staged copy is gone, `internal/cli/docs_shared_tests_workflow_test.go`'s `TestSharedTestsWorkflowPinsAgreeWithTheOtherWorkflows` enforces that agreement itself; while it is pending, that test skips and says so.

### What this job will report on `main` today

**This section states no test count, and that is deliberate.** An earlier version of it said the suite was 289 tests and that four mutation proofs would run; both were true when the job was staged and both were wrong by the time anyone read them again (the suite is past 470, and the package carries a proof for every module that declares one). A number in a document is a claim with no test under it, so what follows is **the shape of what the two legs report**, which does not move as the package grows, and a measurement that says when it was taken and how to retake it. The one list that *is* kept here — which scripts the proof step runs — is held to the tree by `TestSharedTestsWorkflowReadmeNamesEveryProofScript` rather than by hand.

**Both legs are green since 2026-10-24.** Until then the Node 22 leg was red, and not because of this job: `shared/url/index.test.js`'s hostile-string sweep used the fixture `https://xn--github-9d0c.com/a`, which is not valid punycode. Node 22's host parser throws on it, so the module answered `not-a-url` before its own punycode rule was reached; Node 26 parses it and the case passed:

```console
$ node -e 'try { console.log("ok", new URL("https://xn--github-9d0c.com/a").hostname) } catch (e) { console.log("throws:", e.message) }'
# node 22.23.3:  throws: Invalid URL
# node 26.12.0:  ok xn--github-9d0c.com
```

The fixture is now `https://xn--gthub-n2e.com/a` (`gіthub.com` with a Cyrillic і), valid punycode that both lines parse, so the case reaches the punycode rule on both. It still tests that rule: with the module's `xn--` check removed, the case answers `host-not-allowed` and fails on both lines. The fix is in the test and not in the workflow: no file is skipped, no step is softened, and both Node lines stay.

**What the two legs report, step by step:** a leg stops at its first failing step and GitHub skips the rest. With the suite passing on both lines, each leg runs `npm test` and then the proofs step, including the proofs of `shared/confirm/`, `shared/lease/`, `shared/mailbox-schema/` and `shared/voice-switch/`, which run the **whole package's** `npm test` as their positive control and used to refuse on Node 22 (exit 2) because of the punycode case. The other five (`shared/command/`, `shared/front-agent/`, `shared/mailbox/`, `shared/mailbox-sim/` and `shared/prompts/`) run their own module's tests.

**What the proof step runs**, which is the package's own list and not this document's: one script per module that declares one, run by a glob over `shared/*/mutation-proof.sh`. In the tree today that is `shared/command/mutation-proof.sh`, `shared/confirm/mutation-proof.sh`, `shared/front-agent/mutation-proof.sh`, `shared/lease/mutation-proof.sh`, `shared/mailbox/mutation-proof.sh`, `shared/mailbox-schema/mutation-proof.sh`, `shared/mailbox-sim/mutation-proof.sh`, `shared/prompts/mutation-proof.sh` and `shared/voice-switch/mutation-proof.sh`. Each script breaks one guard in its module and requires the module's tests to catch it, prints its own `N guards: N killed, N survived` line, and exits non-zero unless every mutation it applies is caught, so the step fails on a survivor rather than on a summary nobody reads. `TestSharedTestsWorkflowReadmeNamesEveryProofScript` globs that pattern in the tree and requires this paragraph to name exactly the modules that carry one, in both directions: a module that adds a proof script fails this document until it is named here, and a name here whose script is gone fails too. Because the step globs rather than listing, the **job** never needs an edit for either case — only this list does.

Measured on **2026-10-24**, on Node 22.23.3 and Node 26.8.1, from `shared/`: `npm ci`, then `npm test` reported **480 tests, 480 pass, 0 fail on both lines**, and on Node 22 the seven proofs reported **448 guards, 448 killed, 0 survived, 0 not applied**. Those figures are a record of that run, not a standing claim about the tree — re-run the commands rather than trusting them, and note that nothing goes stale in the *job* when they change, only in this sentence.

One further honest note: `shared/package.json`'s `engines` is `>=22 <23`, so the Node 26 leg makes npm print an `EBADENGINE` **warning** on `npm ci` (npm 11.20.0) and nothing else — the install and the suite both succeed. Widening `engines` would be a change to P0.1's manifest, not to this file, and is not made here.

### Not verified

**This file has never run in GitHub Actions.** No workflow was dispatched and no job was executed; what is verified is the YAML's shape, through `internal/cli/docs_shared_tests_workflow_test.go` (the triggers, the permissions, the pins and their version comments, both Node lines, the path filter, the two runner commands, the proof step, the absence of a secret and of the dangerous trigger events and permission grants), and the two `run:` steps by hand, in this container, on both Node lines — the same commands, from `shared/`, with Node 22.23.3 and 26.12.0 installed through `mise`, which is what produced the measurement dated above.

What that cannot show: that GitHub's own event filtering and matrix behave as the YAML says, that `actions/setup-node` resolves `"22"` and `"26"` to the lines used here, or that the job's runtime, caching and permissions behave in a hosted runner. Those are CI's to show, once the file is copied in.

## `console-tests.yml`

The desktop console's own tests in CI, staged by Task 1.4 of
`docs/desktop-console/implementation-plan.md` and applied by the owner as Task 1.5.
One job named exactly `console`, on `macos-latest` and on `ubuntu-latest` with
the end-to-end pass under `xvfb-run`: `actions/setup-node` with the version read
from `console/package.json`'s `engines.node`, `npm ci --ignore-scripts
--no-audit --no-fund`, `npm run test:unit` and `npm run test:e2e` (which builds
the app first and passes on a tree with no spec). **It holds no secret at all**,
and its only trigger is `workflow_dispatch` — it ran on every pull request and
every push to `main` until the owner's ruling of 2026-11-07 moved the workflows
that ran on push to a hand dispatch (`e5d6ba7c`, #1960; the `pull_request`
trigger went with the push one) — **with no `paths:` filter and no job-level
`if:`** — and that is a correctness requirement rather
than taste. **Task 4.6 (#600) added the job's two matrix legs to
`scripts/release-gate.sh`'s `names` array** — `console (ubuntu-latest)` and
`console (macos-latest)`, the names GitHub gives each leg's check run — so the
gate requires both on a tag's commit and, in its `identical_tree_checks`
fallback, the same names on the pull request head whose tree matches. **A check a filter
skipped is not a success**, so a `console` job filtered to `console/**` would
then refuse **every** release tag in this repository, including the releases that
never touch the console (plan Task 4.6, design section 9.4). The signing,
notarising and stapling job and the Apple material it reads are Task 4.2's
**separate** `console-release.yml`, precisely so that this file — which anyone
with write access can dispatch — never sits next to them.

The owner applies it with one command, from the repository root:

```sh
cp docs/pending-workflows/console-tests.yml .github/workflows/console-tests.yml
git add .github/workflows/console-tests.yml
git commit -m "console: run the console's tests in CI (plan Task 1.5)"
```

**Unlike `images.yml`, the staged copy is not deleted after the copy-in.** While
both files exist, `TestConsoleTestsWorkflowIsStagedAndPinned` (in
`internal/cli/docs_desktop_console_test.go`) reads the staged file and asserts
the one under `.github/workflows/` is **byte-identical** to it: absence would say
only that nobody wrote a file, while identity says the file that exists is the
reviewed one, and the staged copy is what makes that assertable before *and*
after the copy-in. Deleting it would remove the check, so this file's procedure
has no `git rm` in it.

After the copy-in, `console/README.md` gains a line naming the applying commit
(plan Task 1.5), which is the only way a later reader can tell which console
commits had CI and which did not: **Tasks 1.0 to 1.4 merged with no console CI
at all**, and that gap is a fact about this repository's history rather than
something the plan claims away.

## `console-release.yml`

The desktop console's signing, notarisation and stapling pipeline, staged by
Task 4.2 of `docs/desktop-console/implementation-plan.md` and applied by the owner
as Task 4.5. Triggered by a **`push` of a strict `vX.Y.Z` tag and nothing
else** — never a pull request, never a `pull_request_target`, never a
`workflow_run`, never a `workflow_dispatch`. **Two jobs, and the write token is
never in the job that runs the packer:** `release`, on the pinned `macos-15`
runner (never `macos-latest`: the runner image is the signing toolchain), holds
the protected environment, the Apple secrets and `contents: read` +
`checks: read` only; `publish`, on `ubuntu-24.04`, holds `contents: write` and
nothing else — no environment, no Apple secret, no checkout, no packer.
`GH_TOKEN` is in two steps' `env:`: the gate's (read-only) and the publish
step's. The `release` job, in order:

1. checks the tagged commit is reachable from `origin/main`, refuses any tag
   that is not a strict `vX.Y.Z` (its X.Y.Z becomes the app's version), then
   runs `scripts/release-gate.sh`, exactly as `release.yml` and `images.yml` do;
2. with **no secret placed in any step's environment or on disk** (the runner
   process receives the environment's secrets at job start; what the file
   controls is where they are exposed): setup-node (no `cache:`: a restored
   cache is written by other runs), `npm ci --ignore-scripts
   --no-audit --no-fund` from the lockfile (the packer is the pinned
   `electron-builder` devDependency), Electron's own download
   (`node node_modules/electron/install.js`) and an unsigned warm-up
   `npm run package` whose output is deleted (stamped with the tag's version
   like the signed one), so the two Electron archives and
   the packer's DMG and zip toolsets are downloaded here and not later;
3. **one step holds all six secrets** and does everything that needs them:
   the fail-closed check, a temporary keychain, the `.p8` key file (both
   created under `umask 077`), the certificate's team checked against
   `APPLE_TEAM_ID` before anything is signed, the packer (Task 4.1's script:
   `--mac --universal --publish never`, the hardened runtime,
   `console/entitlements.mac.plist`, `-c.extraMetadata.version=X.Y.Z` from the
   tag, and `-c.mac.notarize=false` plus `--dir` on the bundle-only pack:
   electron-builder signs the `.app` and notarises nothing, because its own
   notarise-and-staple is inside `npm run package` and its staple cannot be
   retried on its own — `console/scripts/notarize-and-staple.sh` submits, staples
   and validates the bundle instead, refusing unless `notarytool` exited 0 *and*
   Apple's status is `Accepted`), the second pack building the `.dmg` and the
   `.zip` **from the stapled bundle** as `npm run package:targets --
   --prepackaged "$APP"` — the same pinned packer without the `npm run build`
   the other packs start with, since `--prepackaged` packs a bundle that is
   already built and the rebuild would only be spent again in the step holding
   the unlocked keychain — the
   signature's TeamIdentifier checked, then the `.dmg` signed with
   `codesign --timestamp`, submitted, stapled and validated by the same script;
   its exit trap removes the key material;
4. verifies what ships — the SHA-256 of the `.dmg` and the `.zip`, the bundle
   inside the mounted `.dmg` and the extracted `.zip` (`codesign --verify
   --deep --strict`, `spctl --assess --type execute`, `xcrun stapler
   validate`), and the disk image itself (`spctl --assess --type open`) — into
   `console-verification.txt`, and uploads the `.dmg`, the `.zip`, the record
   and `console-sha256sums.txt` as the workflow artifact
   `console-release-assets` (upload-artifact at the pin `release.yml` and
   `images.yml` use).

**Re-copy required: the staged file changed on 2026-10-19 and the copy under
`.github/workflows/` did not.** Release run 39163351646 was attempted five
times, and the last two of those attempts failed at Apple's ticket-delivery
lookup — `NSURLErrorDomain Code=-1005 "The network connection was lost"`
against `.../com.apple.gk.ticket-delivery/production/public/records/lookup`,
error 68: the **fourth attempt** died in **the packer's own staple, inside
`npm run package`** (`@electron/notarize`, "Failed to staple your application
with code: 68"), and the **fifth** in a `xcrun stapler validate` on the bundle,
which the signing step then refused with "carries no stapled ticket: refusing
to publish artifacts that would carry it unstapled". A network failure to
Apple, not a rejection: the notarisation itself had been accepted. The three
earlier attempts never reached Apple at all — the first failed within about a
second with no step having started (its cause is not recorded, and this
document does not guess one), the second on missing `APPLE_API_*`
secrets, the third on a certificate import with the wrong password. That is why the
packer's notarisation is now off in the workflow and the staple, the validation
**and the submission** are the staged file's own: the packer's staple is one
call inside its process, where nothing can retry it. The staged file retries
the two `xcrun stapler` calls;
**the applied copy is the older text, so until the owner re-copies the staged
file in, `TestDocsConsoleReleaseWorkflowIsStagedAndPinned`'s byte-identity
clause fails** (its last assertion compares the two files and says they
differ). That red test is the intended state of this change: the fix cannot be
delivered by an agent, because GitHub rejects a Fugaro push that touches
`.github/workflows/**`. **So do not merge a staged change before the copy-in.**
While the two files differ, CI's `test` job is red on every push to `main`, and
`scripts/release-gate.sh` requires a check run named `test` — so every tag is
refused, **the CLI's releases included**, until the owner copies the staged
file in. The PR carrying this change is a draft for exactly that reason, and
its own CI is red until then.

**Every `xcrun stapler` call in the pipeline is retried, bounded — and no
other call is.** The signing step does its notarising, stapling and validating
through `console/scripts/notarize-and-staple.sh`, which holds one shell
function, `retry_apple_network` — defined once more, character for character
the same, in the verification step. It wraps every `xcrun stapler staple` and
`xcrun stapler validate` on the way to a release: the bundle's and the disk
image's in the script, and the bundle inside the mounted `.dmg`, the one inside
the extracted `.zip` and the disk image itself in the verification step. It
makes up to **five** attempts with a growing pause between them (**15, 30, 60,
90** seconds), prints each attempt's number and exit code (`apple-network
attempt 2 of 5: … exited 68`), and returns the failure only after the fifth —
so a ticket that is genuinely absent still refuses to publish. In the
verification step each call is inside `record`, so the attempts land in
`console-verification.txt` with the rest of the evidence. The test also runs
the helper: `TestDocsConsoleReleaseRetryHelperIsBounded`.

**The submission is deliberately not retried, and that is not an
oversight.** `xcrun notarytool submit --wait` *is* the submission: a rejection
is final and re-submitting is not this file's business. The script reads
Apple's answer as JSON (`--output-format json`) and refuses at once — with the
answer printed and no staple — unless the status is exactly `Accepted`, so a
rejected notarisation cannot be stapled over. A test runs the script with a
fake `xcrun` and proves that too: a status that is not `Accepted` exits
non-zero with no `stapler` call at all and no pause.

**Nothing else is retried at all**: `codesign`, the TeamIdentifier checks,
`scripts/release-gate.sh`, the fail-closed secret check and the
`spctl`/`hdiutil`/`ditto` assessments all fail at once, exactly as before, and
the helper is called nowhere else in either job. The test reads this both ways
over the script and over every step: every line naming the helper is one of the
retried calls, and **every line that calls `xcrun stapler` names it**, so a
fresh, un-retried `xcrun stapler validate` added anywhere fails the test rather
than quietly missing the retry.

The `publish` job (`needs: release`) downloads that artifact (download-artifact
at the pin `images.yml` uses), re-checks every asset with `sha256sum --strict
--check` and that the `.dmg` and `.zip` are named for the tag's version, and
publishes the console's **own release, `console-vX.Y.Z`**, never touching the
CLI's.

**The version is the tag's.** `console/package.json` says `0.0.0` and nothing
in it is a release version, so every pack is stamped with
`-c.extraMetadata.version=X.Y.Z` (through `env:`, never an inlined `${{ }}`):
the `.dmg` and `.zip` file names carry the real version (`Fugaro
Console-X.Y.Z-universal.dmg`), the app's version is it, the job refuses
artifacts not named for it, and the update feed of plan Tasks 4.3/4.4 depends
on it.

**Its own release, never the CLI's (the owner's ruling of 2026-10-17,
"Separate console release").** GoReleaser publishes the CLI's `vX.Y.Z` release
from the same tag push, and with immutable releases on (`docs/release.md`,
"Before you tag") nothing can be added to a release once it is published. So
the `publish` job creates `console-vX.Y.Z` — X.Y.Z from the CLI tag that triggered it,
the same commit and the same gate (D11) — as a **draft**, uploads the `.dmg`,
the `.zip`, `console-verification.txt` and `console-sha256sums.txt` to it, and
publishes it (`gh release edit --draft=false`) in the same step, with
`--latest=false` so the CLI's release stays the repository's latest. A re-run
never clobbers: an existing `console-vX.Y.Z` release (published, or a draft
left by an earlier attempt, which the owner deletes before re-running) or tag
stops the job with a message. The tag ruleset must let the workflow create
`console-v*` tags. The console's Homebrew cask, when it exists, points at this
release (a later task).

**The real control is the environment's branch policy and a tag ruleset, not the
file's own gate — and the ruleset's creation rule is still owed.** A tag push
runs this file as the tagged commit holds it, so a tag on a branch whose copy of
the workflow or of `scripts/release-gate.sh` was edited runs the edited copy.
The `console-release` environment's deployment branch policy, which admits
`console-v*` tags and nothing else, is what keeps the file from being reached
from any other ref. The other half is **not** in place: the **"protect release
tags"** ruleset restricts updates and deletions of `v*`, `console-v*` and
`mobile-v*`, and **not creations**, so since 2026-11-07 anyone who can push tags
can create a `console-v*` (or `mobile-v*`) tag on a commit of their own, whose
tree supplies both this file and the gate. `docs/release.md`, "What fences a
release now", gives that owner step — **Restrict creations** on the ruleset,
with the owner in its bypass actors, or the ruleset refuses the owner's own
release tags too. **The environment's required reviewer, which until 2026-11-07
held the deployment until a person confirmed the tag's commit was on `main`, was
removed by the owner on that date** (the dated note above). The in-job ancestry
check catches a mistake, not an attacker.

**It reads its secrets through a job-level `environment: console-release`** —
the protected GitHub environment the owner creates in the same step: deployment
branches restricted to tags, and, until the reviewer was removed on 2026-11-07,
the owner as its required reviewer. A staging file
cannot create an environment, so the copy-in and the environment have to be done
together. The environment holds exactly these six, and the workflow names them
and nothing else:

| Secret | What it is |
|---|---|
| `APPLE_CERTIFICATE` | base64 of the Developer ID Application `.p12`, one line (the G2 Sub-CA certificate) |
| `APPLE_CERTIFICATE_PASSWORD` | that `.p12`'s password |
| `APPLE_TEAM_ID` | the team identifier (`ZM8Y2LC7JL`); the workflow checks the certificate names it before packing, and the signature after |
| `APPLE_API_KEY` | the App Store Connect API key's `.p8` contents |
| `APPLE_API_KEY_ID` | the key's id |
| `APPLE_API_ISSUER` | the issuer uuid |

**The notarisation credential is the App Store Connect API key, not an
app-specific password.** D4 settles that signing is required and that the
pipeline is tag-only behind the gate and a protected environment, but it does not
choose between the API key and an app-specific password; the decision recorded
here is the API key, so `APPLE_ID` and `APPLE_APP_PASSWORD` are deliberately
absent, and a row naming either of them is a defect.

**It fails closed.** The signing step's first act is to refuse to continue
unless all six are non-empty, naming the missing one, so an absent secret stops
the job rather than silently skipping the signing — an unsigned console
published under a signed release's name is the worst outcome this file can
produce. No step carries an `if:` except the cleanup's `always()`, nothing
carries `continue-on-error`, and `|| true` is the cleanup's alone. No value of
any secret appears in the file: each is referenced as `${{ secrets.NAME }}` in
the `env:` of **exactly one step**, bound to a variable of the same name — never
a workflow- or job-level `env:` — which is what
`TestDocsConsoleReleaseWorkflowIsStagedAndPinned` parses. The certificate goes
into a keychain the step creates (a random password from `openssl rand`,
`security create-keychain`, `security import -T /usr/bin/codesign` — and not
`-T /usr/bin/security`, which would let any later command export the key —
and `security set-key-partition-list -S apple-tool:,apple:`); the notarisation
key file is handed on as a *path* (`APPLE_API_KEY` is a file to
electron-builder, `--key` is a file to notarytool), never as a value; the
step's exit trap removes both, and an `if: always()` step at the end is the
backstop.

The owner applies it with one command, from the repository root:

```sh
cp docs/pending-workflows/console-release.yml .github/workflows/console-release.yml
git add .github/workflows/console-release.yml
git commit -m "console: sign and notarise the console on a version tag (plan Task 4.5)"
```

and, in Settings, Environments, creates `console-release` with its deployment
branches restricted to tags (it was created with the owner as a required
reviewer; the owner removed that reviewer on 2026-11-07). **Both are
required before the first tag that ships the console**: a tag push runs the
workflow exactly as the tagged commit holds it, and the workflow is only as safe
as the environment its secrets live in.

**Unlike `images.yml`, the staged copy is not deleted after the copy-in.**
`TestDocsConsoleReleaseWorkflowIsStagedAndPinned` reads the staged file and asserts
the one under `.github/workflows/` is byte-identical to it, so a hand-edited or
hand-written workflow there is a red test rather than something nobody reads.

### Not verified

This file has never run, and no signing step under it has ever run either: no
certificate, no App Store Connect key, no notary submission and no Mac were
available or permitted in the run that wrote it, and no agent run in this
repository builds, signs, notarises or verifies a bundle. What *is* verified is
its text,
through `TestDocsConsoleReleaseWorkflowIsStagedAndPinned` and
`TestDocsConsoleReleaseWorkflowHoldsNoPullRequestTrigger`, `TestDocsConsoleReleasePublishRefusesToClobber`,
`TestDocsConsoleReleaseTagStepStampsOnlyStrictVersions` (both run the staged scripts under bash with a faked `gh`),
`TestDocsConsoleReleaseRetryHelperIsBounded` (which runs the Apple-network retry
helper under bash with a fake `sleep` and a command that fails a set number of
times) and `TestDocsConsoleNotarizeAndStapleScript` (which runs
`console/scripts/notarize-and-staple.sh` end to end with fake `xcrun`, `ditto`
and `sleep` binaries on `PATH`: it recovers after lost connections, gives up
after five attempts, and refuses a submission whose status is not `Accepted`
without making a single `stapler` call) in
`internal/cli/docs_desktop_console_test.go` (both picked up by the
`-run 'Docs|Lint'` filter): the trigger surface, the ancestry check and the
gate first, every install and download before the one step that holds the
secrets, the secret names and their bindings, the fail-closed check, no `if:`,
`continue-on-error`, stray `|| true`, inlined `${{ }}` or shell tracing, no
line that prints the key material, the keychain and its trust list, the team
checks, the bundle-only pack with the packer's notarisation off, the script's
submission and its `Accepted` check, its staple and validation of the bundle
and of the disk image (and that the targets are packed from the stapled
bundle), the bounded retry around the staple and validate calls (five
attempts, growing pauses, attempt number and exit code, and nothing else
wrapped), the verification and its checksums, the separate `console-vX.Y.Z`
release and its re-run refusals, the two-job split and each job's token,
the version stamp on every pack, the four action pins, the permissions, and
byte-identity with the copy under `.github/workflows/` once it exists.

Accepted residuals: the keychain password (`security create-keychain -p`,
`unlock-keychain -p`, `set-key-partition-list -k`) and the `.p12` password
(`security import -P`) are on `security`'s argv, which has no stdin form for
them, so another process of the same user can read them in the process list
for the moments those commands run; the `unset` before packing keeps the
certificate, its password and the key's contents out of the packer's
environment but not out of the signing shell's own starting environment, which
the same user can read (`ps -E`) while the step runs. The runner is a
single-tenant, single-job VM.

Unverified offline and left to Check 59a: that electron-builder accepts
`CSC_NAME` as a certificate's SHA-1 together with `CSC_KEYCHAIN`; that
`codesign` signs with only `apple-tool:,apple:` in the partition list; that the
unsigned warm-up pack leaves everything the signed pack needs in the cache; and
that `-c.extraMetadata.version` reaches the bundle's version and the
artifact names as described; that the signed, stapled DMG passes
`spctl --assess --type open --context context:primary-signature`; and, added
2026-10-19, that `npm run package -- --dir -c.mac.notarize=false` builds and
signs the universal `.app` and no targets, and that `npm run package:targets --
--prepackaged "release/mac-universal/Fugaro Console.app" -c.mac.notarize=false`
then packs the `.dmg` and the `.zip` from that bundle with the tag's version
still in their names. `package:targets` is `package` without its `npm run
build`; that the packer really needs no rebuild there (the prepackaged pack
skips `doPack` and the bundle is already on disk) is the same Check 59a reading
of electron-builder 26.17.0, unverifiable offline.

The 2026-10-19 retry leaves one thing for Check 59a to confirm on a real runner,
because it cannot be observed here: that a `xcrun stapler` call which does meet
a transient CloudKit failure recovers inside the five attempts. What is
verified offline is the helper's own behaviour — its bound, its pauses, its
per-attempt reporting and its returning the failure only after the fifth — run
under bash with a fake `sleep`; the real service's timing is not. The retry
wraps only `xcrun stapler`: the two calls in
`console/scripts/notarize-and-staple.sh` (the bundle's and the disk image's)
and the three `xcrun stapler validate` calls in the verification step. The
submission is not among them, and the 2026-10-19 change is why the `.app`'s
staple is a call the pipeline makes itself instead of one inside
`npm run package`.

Two things a reader must not take from those tests: the pinned SHAs are read
against upstream by the person copying the file in (see "Before you copy" below —
Dependabot does not watch this directory), and the first real run is Check 59a's
and 59b's (plan Task 4.3), which are owner-run on a Mac.

## `console-release-tag.yml`

**Status: applied on 2026-10-23.** The three commands below were run, so
`docs/pending-workflows/console-release.yml` and
`.github/workflows/console-release.yml` both carry this file's text, byte for
byte, and its own staged copy is removed; a `console-vX.Y.Z` tag now starts the
console's release and the CLI's `vX.Y.Z` tag starts no console work. What
follows is the record of the change.

**This file supersedes `## console-release.yml` above**, in the shape
the `console-release-linux.yml` section above established: it is that file with one change,
so it is copied over the staged `console-release.yml` **and** into
`.github/workflows/console-release.yml`, which is why its copy-in has one more
command than usual. Staged on **2026-10-23** by the run that gives the console
its own release stream (the owner's addendum of **2026-10-22**: three
independent streams — **CLI = animals** (`vX.Y.Z`), **Console = fruits**
(`console-vX.Y.Z`), **Mobile = birds**).

The console used to release from the CLI's `vX.Y.Z` tag: one tag pushed the
CLI's GoReleaser run *and* this signing pipeline, and the console's version was
whatever the CLI's tag said. It does not any more. What changes, and nothing
else in the file moved:

1. **The trigger is a push of `console-v[0-9]+.[0-9]+.[0-9]+`, and nothing
   else.** The CLI's `vX.Y.Z` tag starts `release.yml` and no console work at
   all, which is also why the staged `mobile-release.yml` — still on the CLI's
   `vX.Y.Z` pattern — is a separate decision and not part of this one. The
   version is taken from the console tag: `X.Y.Z` after `${TAG#console-v}`, and
   the tag step refuses anything that is not strict, including the CLI's own
   tags.
2. **A step in both build legs refuses a tag whose `X.Y.Z` is not
   `console/package.json`'s own `version`** — the call `release.yml` already
   makes for the plugin's version, one file over. So the console's version line
   is bumped on `main`, in the same commit as the notes below, **before** the
   tag is pushed; the file's own header carries the message the refusal prints.
   A release whose version lives only in its tag is one whose own version line,
   update feed and file names can disagree with it — and, because Task 4.4's
   updater refuses a downgrade, a console stamped below its `version` would
   refuse every update it was ever offered.
3. **The release body is the console's own notes file**, `docs/releases/console/vX.Y.Z.md`,
   read from the tagged commit. The `release` job refuses to build when that
   file is missing or empty, and `publish` — the job with no checkout — fetches
   it through the API and passes it as `--notes-file`, after the standing
   sentence about what is and is not signed. The inline body string the file
   used to carry is gone: the console's end-user summary is that file.
   `docs/release.md`, "Console releases", is the procedure the owner follows and
   carries the fruit-name list.

**`scripts/release.sh` and `scripts/release-gate.sh` are unchanged and stay
CLI-only.** The gate refuses anything that is not a strict `vX.Y.Z`, so both
console legs hand it **`v` + the version** — `scripts/release-gate.sh "v$VERSION"`
— rather than the console tag, and what it is asked for is the part that is
about the commit: the tagged commit is an ancestor of `origin/main`, and the
required checks (`test`, `terraform`, `rules` and both console legs) succeeded
on it. The shape of the console's own tag was already checked, strictly and by
prefix, one step above. `scripts/release.sh` is the CLI's release driver and
never names this workflow.

**Permissions and environment, unchanged** (they are the security-sensitive part
of this file, so they are repeated here): the `release` job keeps
`contents: read` + `checks: read` and the protected `console-release`
environment with its six Apple secrets; the `linux` job keeps `contents: read` +
`checks: read` and **no environment and no secret at all**; the `publish` job
keeps `contents: write` + `id-token: write` and **no environment, no secret, no
checkout**. The trigger is still a **tag push and nothing else**: no
`pull_request`, no `pull_request_target`, no `workflow_run`, no
`workflow_dispatch` — a job holding the App Store Connect key must never be
reachable from a branch of this repository.

**To copy it in**, from the repository root — the first command is the one that
keeps `console-release.yml` and its staged copy byte-identical, which is what
`TestDocsConsoleReleaseWorkflowIsStagedAndPinned` asserts:

```sh
cp docs/pending-workflows/console-release-tag.yml docs/pending-workflows/console-release.yml
cp docs/pending-workflows/console-release.yml .github/workflows/console-release.yml
git rm docs/pending-workflows/console-release-tag.yml
git add -A
git commit -m "console: the console releases from its own console-vX.Y.Z tag"
```

The same commit has to carry the two sentences that count the files still
pending here, because this file stops being one of them: **the four-file pair the
`console-release-linux.yml` section above prints under "If `mobile-release.yml`
is still staged when you make this copy-in"** is the pair to write — the opening
line below the heading of this file and the last section of `website/README.md`
— unless `mobile-release.yml` has been applied first, in which case that section
prints the three-file pair for the tree that copy-in leaves.
`TestConsoleLinuxStagingTellsTheOwnerWhatToCopyWhere` and
`website/test/readme.mjs` hold both sentences to the directory.

**What is checked, and what is not.** The staged file is read by
`TestDocsConsoleReleaseWorkflowIsStagedAndPinned` in both of its homes, through
the effective-text reader that makes the suite identical before and after the
copy-in; the trigger, both new refusal steps, the gate call and the publish
shape are pinned there, the tag step and the version step are **run** under bash
by `TestDocsConsoleReleaseTagStepStampsOnlyStrictVersions` and
`TestDocsConsoleReleaseVersionStepRefusesATagItsOwnVersionLineDisagreesWith`,
and the publish step is run against a faked `gh` by
`TestDocsConsoleReleasePublishRefusesToClobber`, which refuses a version whose
notes are missing or empty. What no test here can do is push a `console-vX.Y.Z`
tag: the first real run of the new trigger is the owner's, and the first console
release on the new stream is `0.110.0` "Cherry" (`docs/release.md`).

## `console-linux.yml`

The desktop console's **Linux build check**, staged on **2026-10-20** by the run
that packaged the console for Linux (the owner's ruling of that date: *"yes,
Linux for 0.10.0, unsigned"*; design D10 and section 9.4, and
`docs/desktop-console/implementation-plan.md`'s phase 4). One job, `console-linux`,
on `ubuntu-latest`: `contents: read`, **no environment and no secret at all**,
the pinned toolchain (`npm ci --ignore-scripts`), Electron's own download —
the electron package's `install.js`, summed against that package's own
`checksums.json`, not against `build.electronDownload.checksums`, which is
electron-builder's own download in the pack step — `npm run
build`, then `npm run package:linux` — which is `electron-builder --linux
--publish never`, with no `npx` in front of it — an assertion that exactly one
`.AppImage` and one `.deb` came out, and `upload-artifact`. It runs on every
pull request and every push to `main`, with no path filter: a Linux packaging
path exercised only on a tag is one that breaks silently between releases.

**Why it is its own workflow rather than a second job in `console-tests.yml`.**
The task that wrote it asked for "a new `console-linux` job for the existing CI
workflow", and it is a separate file for one reason, which is a test rather than
a taste: **the release gate's required-check list is derived from
`console-tests.yml`'s job set.** `TestReleaseGateRequiresTheConsoleCheck`
(`internal/cli/docs_desktop_console_test.go`) reads that workflow and asserts
that `scripts/release-gate.sh`'s `names=(...)` array is exactly the check names
it reports plus `test`, `terraform` and `rules` — and `deriveConsoleCheckNames`
**refuses a workflow with more than one job** ("this test cannot tell which of
several jobs that is"). A second job there would therefore not be a packaging
change at all: it would change which checks gate a release tag, and it would
have to land together with a widened derivation and an edited `names=` line.
That is a real decision — arguably the Linux build *should* gate a release — but
it is the owner's, and it is not one to fold silently into a packaging change.
The task asked for a **build-only** job, and build-only is what this file is:
nothing here is in the gate's list, so a red run here is information and not a
blocked release.

**Owner, if you want it to gate releases**, all three edits in one commit, or
the test that holds them together fails: paste the `console-linux` job into
`.github/workflows/console-tests.yml` as a second job; add `console-linux` to
the `#   ` comment block and the `names=(...)` array in
`scripts/release-gate.sh`; and widen `deriveConsoleCheckNames` so it reads a
workflow with several jobs.

**What it proves about the fuses, and what it does not.** `afterPack`
(`console/dist/main/fuses.js`) flips the six and reads the wire back, so a pack
whose flips did not take fails here and produces no artifact at all. It does
**not** re-read the wire out of the packed AppImage or `.deb`: that is
`console-release-linux.yml`'s linux job, on the shipped bytes, because that is
the claim a release makes.

**The version it packs is `0.0.0`.** Nothing stamps `console/package.json` in CI
and nothing should — only a release knows the version, and
`console-release.yml` stamps it from the tag with
`-c.extraMetadata.version` — so the artifacts here are named
`Fugaro.Console-0.0.0-linux-x64.AppImage` and `.deb`. They are a build check,
not a release candidate.

**To copy it in**, from the repository root (and then delete the staged copy, as
`images.yml`'s was: there is no byte-identity test for this file, because it is
a new workflow with nothing to be identical to):

```sh
cp docs/pending-workflows/console-linux.yml .github/workflows/console-linux.yml
git add .github/workflows/console-linux.yml
git rm docs/pending-workflows/console-linux.yml
git commit -m "console: build the Linux artifacts in CI"
```

**Two follow-up edits belong in that commit**, because two sentences in this
repository count the files still pending in this directory and both are held to
the directory: the last section of `website/README.md` (which
`website/test/readme.mjs` reads in both directions, count and names) and **this
README's own opening line** (which `TestConsoleLinuxStagingTellsTheOwnerWhatToCopyWhere`
holds to the same directory). **Which state this copy-in creates depends on the
order the owner applies 2026-10-20's other files in**, and this section cannot
fix that order: this file and `console-release-linux.yml` belong to the Linux
run, `console-windows.yml` to the packer's, and `mobile-release.yml` to the
mobile app's. With the console's other two still staged — the order this section
describes — the pair to write depends on `mobile-release.yml` alone, so both
pairs are given. Each block is the **exact** text to write in place of the
sentence it replaces: the opening-line block is the whole claim, from its first
bold marker to the end of its last sentence, and the sentence that follows it in
this file — "**Two other files stay staged here by design**, `console-tests.yml`
and `console-release.yml`" — is unchanged, because those two do stay staged.

**If `mobile-release.yml` has already been copied in**, applying this file leaves
`console-release-linux.yml` and `console-windows.yml` pending beside
`shared-tests.yml`:

```
**Four files are pending: `shared-tests.yml`** (the shared package's test job, mobile plan Task
P4.3; see `## shared-tests.yml` below), **`images.yml`** (the credentials service's image leg, credentials-service plan Task C1.14; see `## images.yml` below), **`console-release-linux.yml`** (the console's signing
pipeline with the Linux legs added, 2026-10-20 — it supersedes the staged
`console-release.yml`; see `## console-release-linux.yml` below) **and `console-windows.yml`**
(the console's Windows installer pack, 2026-10-20 — a release-time job, not a pull-request check;
see `## console-windows.yml` below).
```

```
`docs/pending-workflows/` now holds four pending workflows,
`docs/pending-workflows/images.yml` — the credentials service's image leg (credentials-service plan, task C1.14) — `docs/pending-workflows/shared-tests.yml` — the shared package's test job (mobile plan Task
P4.3) — `docs/pending-workflows/console-release-linux.yml` — the console's signing pipeline
with the Linux legs added, which supersedes the staged `console-release.yml` and so is copied
over it as well as into `.github/workflows/` — and `docs/pending-workflows/console-windows.yml`
— the console's Windows installer pack, which runs at release time only rather than on a pull
request, and is copied in only after the packer and the unit suite can pass on a Windows runner.
None is this site's:
```

**If `mobile-release.yml` is still staged**, it leaves four — `shared-tests.yml`,
`console-release-linux.yml`, `console-windows.yml` and `mobile-release.yml`:

```
**Five files are pending: `shared-tests.yml`** (the shared package's test job, mobile plan Task
P4.3; see `## shared-tests.yml` below), **`images.yml`** (the credentials service's image leg, credentials-service plan Task C1.14; see `## images.yml` below), **`console-release-linux.yml`** (the console's signing
pipeline with the Linux legs added, 2026-10-20 — it supersedes the staged
`console-release.yml`; see `## console-release-linux.yml` below), **`console-windows.yml`**
(the console's Windows installer pack, 2026-10-20 — a release-time job, not a pull-request check;
see `## console-windows.yml` below) **and `mobile-release.yml`** (the mobile app's build and
store submissions, 2026-10-20; see `## mobile-release.yml` below).
```

```
`docs/pending-workflows/` now holds five pending workflows,
`docs/pending-workflows/images.yml` — the credentials service's image leg (credentials-service plan, task C1.14) — `docs/pending-workflows/shared-tests.yml` — the shared package's test job (mobile plan Task
P4.3) — `docs/pending-workflows/console-release-linux.yml` — the console's signing pipeline
with the Linux legs added, which supersedes the staged `console-release.yml` and so is copied
over it as well as into `.github/workflows/` — `docs/pending-workflows/console-windows.yml` —
the console's Windows installer pack, which runs at release time only rather than on a pull
request, and is copied in only after the packer and the unit suite can pass on a Windows runner
— and `docs/pending-workflows/mobile-release.yml` — the mobile app's build and store
submissions (2026-10-20). None of the five is this site's:
```

**If the console's other two have been applied first**, this copy-in leaves one of
the two trees the `## console-windows.yml` section prints under its own labels,
and the pair to write is that section's — `shared-tests.yml` beside
`mobile-release.yml` when that one is still staged, and `shared-tests.yml` alone
when it is not — because the directory a copy-in leaves is the same whichever
order the copies went in. Read the count and the names off
`docs/pending-workflows/`, which is what both sentences are held to.

In each pair above the second block is the head of `website/README.md`'s last
paragraph, up to and including "site's:"; the words that follow it on the page
today — "the website's two manual workflows, `website-preview.yml` and
`website-promote.yml` (#566)…" — are not part of this change and stay where they
are. **None of the four blocks here is spliced by a test**, unlike the pair in
`## console-release-linux.yml` below: `TestStagedLinuxFilesSurviveTheCopyIn`
applies the Linux pair's copy-in and splices *that* section's pair, which says so
at its own label. These two pairs are read where they stand instead, by
`TestConsoleLinuxStagingTellsTheOwnerWhatToCopyWhere`, each against the state its
label describes — so a block that is not the text that state needs fails here
rather than in the owner's commit.

The sentences the second commit needs — with both of 2026-10-20's files applied
and their staged copies removed — are in `## console-release-linux.yml` below,
which prints **both** of the pairs that commit can need, each under the label
saying which tree it is for: whether `mobile-release.yml`, the third file staged
that day, has been copied in by then. `website/README.md` is never left saying
"one pending workflow" while this one is still here: `readme.mjs` reads the
directory, not the file's own history.

## `console-release-linux.yml`

**This file supersedes `## console-release.yml` above.** It is that file with
the Linux legs added — a third job and a `publish` that merges both legs — so it
is copied over the staged `console-release.yml` **and** into
`.github/workflows/console-release.yml`, which is why its copy-in has one more
command than usual. Staged on **2026-10-20** by the same run and for the same
ruling (the owner: *"yes, Linux for 0.10.0, unsigned"*).

What it adds, and nothing else in the file moved:

1. **A third job, `linux`**, on the pinned `ubuntu-24.04`, with `contents: read`
   and `checks: read` and **no environment and no secret** — there is nothing to
   sign with, so there is nothing to protect. It runs the same three gate checks
   through the same `scripts/release-gate.sh`, installs the same pinned
   toolchain, downloads Electron against the same
   `electron-v45.0.0-linux-x64.zip` checksum, builds with the same pinned packer
   (`npm run package:linux`, `--publish never`), and then verifies **what
   ships**: the SHA-256 of the `.AppImage` and the `.deb`, the `.deb` opened with
   `dpkg-deb --info`/`--contents`/`--extract`, the AppImage unpacked with its own
   runtime's `--appimage-extract` (no FUSE mount, no display), and the Electron
   fuse wire read back with `@electron/fuses` out of the executable **inside
   each artifact** — the one thing the pack-time hook cannot say about the
   packaged result. It uploads them as `console-linux-assets` with
   `console-linux-verification.txt` and `console-linux-sha256sums.txt`.
2. **`publish` now `needs: [release, linux]`**, downloads both artifacts,
   re-checks each leg against its own sums file, merges the two legs into one
   asset set with **one** `console-sha256sums.txt`, signs that file keyless with
   cosign (`id-token: write`, `cosign sign-blob --yes --bundle`, the same call
   GoReleaser makes for the CLI's archives) into
   `console-sha256sums.txt.sigstore.json`, and attaches everything to
   `console-vX.Y.Z`. The merge refuses a run where a leg is empty or where both
   legs would ship the same file name, and re-runs `sha256sum --strict --check`
   on the merged file **in the directory that ships**.

**The unsigned claim, plainly: an AppImage is not code-signed.** There is no
Linux signing key and none is planned (D4 is macOS; D10's amendment of
2026-10-20 takes Linux **unsigned** and leaves Windows later), so
the AppImage and the `.deb` carry no signature of their own. What proves they
are the bytes this repository built is `console-sha256sums.txt` — which covers
every asset in the release — and the Sigstore bundle beside it, which is signed
by this workflow's own OIDC identity rather than by a key of the owner's. A
release note saying "signed" of the Linux artifacts would be false.

**To copy it in**, from the repository root — the first command is the one that
keeps `console-release.yml` and its staged copy byte-identical, which is what
`TestDocsConsoleReleaseWorkflowIsStagedAndPinned` asserts:

```sh
cp docs/pending-workflows/console-release-linux.yml docs/pending-workflows/console-release.yml
cp docs/pending-workflows/console-release.yml .github/workflows/console-release.yml
git rm docs/pending-workflows/console-release-linux.yml
git add -A
git commit -m "console: build, verify and attach the Linux artifacts on a version tag"
```

`docs/pending-workflows/console-release.yml` and
`.github/workflows/console-release.yml` are **byte-identical today** — the
2026-10-19 change above has been copied in — and this file is that text with the
Linux legs added. So the first command above leaves the two identical again, and
the byte-identity clause
(`TestDocsConsoleReleaseWorkflowIsStagedAndPinned`) is never red in between: this
staging does **not** put `main` in the refused-every-tag state the 2026-10-19
change was merged in. That is the reason it is staged as a file of its own
rather than as an edit to the staged `console-release.yml`, which is what the
2026-10-19 change did.

**Two follow-up edits belong in that commit**, the same pair the
`## console-linux.yml` section above describes — this directory's own opening
line and the last section of `website/README.md`, both of which count and name
the files still pending here, and both of which are held to the directory
(`TestConsoleLinuxStagingTellsTheOwnerWhatToCopyWhere` and
`website/test/readme.mjs`). With both of 2026-10-20's files applied and their
staged copies removed, the two sentences to write depend on one thing:
**`mobile-release.yml`**, the other file staged on 2026-10-20, has a copy-in of
its own (`## mobile-release.yml` below) and the two copy-ins can be made in
either order, so **both pairs are printed here**, each under the sentence that
says when it is the one to write. The opening-line block stops at the end of its
last sentence, and the "**Two other files stay staged here by design**" sentence
that follows it is unchanged — `console-tests.yml` and `console-release.yml` do
stay staged.

**If `mobile-release.yml` is still staged when you make this copy-in** — the
order the copy-in proof applies, and the pair that names it as still pending:

```
**Four files are pending: `shared-tests.yml`** (the shared package's test job, mobile plan Task
P4.3; see `## shared-tests.yml` below), **`images.yml`** (the credentials service's image leg, credentials-service plan Task C1.14; see `## images.yml` below), **`console-windows.yml`** (the console's Windows
installer pack, 2026-10-20 — a release-time job, not a pull-request check; see
`## console-windows.yml` below) **and `mobile-release.yml`** (the mobile app's build and store
submissions, 2026-10-20; see `## mobile-release.yml` below).
```

```
`docs/pending-workflows/` now holds four pending workflows,
`docs/pending-workflows/images.yml` — the credentials service's image leg (credentials-service plan, task C1.14) — `docs/pending-workflows/shared-tests.yml` — the shared package's test job (mobile plan Task
P4.3) — `docs/pending-workflows/console-windows.yml` — the console's Windows installer pack,
which runs at release time only rather than on a pull request, and is copied in only after the
packer and the unit suite can pass on a Windows runner — and
`docs/pending-workflows/mobile-release.yml` — the mobile app's build and store submissions
(2026-10-20). None of the four is this site's:
```

**If it has already been copied in**, it is not pending, the directory is left
holding `shared-tests.yml` and `console-windows.yml`, and the pair is the
two-file one — the same pair `## mobile-release.yml` points at for the case
where that copy-in comes second, because that is the same tree:

```
**Three files are pending: `shared-tests.yml`** (the shared package's test job, mobile plan Task
P4.3; see `## shared-tests.yml` below), **`images.yml`** (the credentials service's image leg, credentials-service plan Task C1.14; see `## images.yml` below) **and `console-windows.yml`** (the console's Windows
installer pack, 2026-10-20 — a release-time job, not a pull-request check; see
`## console-windows.yml` below).
```

```
`docs/pending-workflows/` now holds three pending workflows,
`docs/pending-workflows/images.yml` — the credentials service's image leg (credentials-service plan, task C1.14) — `docs/pending-workflows/shared-tests.yml` — the shared package's test job (mobile plan Task
P4.3) — and `docs/pending-workflows/console-windows.yml` — the console's Windows installer
pack, which runs at release time only rather than on a pull request, and is copied in only after
the packer and the unit suite can pass on a Windows runner. Neither is this site's:
```

`TestStagedLinuxFilesSurviveTheCopyIn` reads **the pair under the label that
matches the tree it is run in** — it looks for `mobile-release.yml` staged
beside this section's files, and takes the pair that tree's copy-in needs — and
splices that pair into the copy it makes before running this suite there. So
both orders are checked in the tree each one leaves, and a pair that named a
file the directory does not hold fails there rather than in the owner's commit.
That is also why the marker the test finds the opening block by is **`files are
pending`**, plural and count-agnostic: a marker spelled `file is pending` stops
matching the day the sentence says "two files", and the next staging of a
workflow should not have to edit a test to add one.

**What cannot be checked here.** The linux job's steps run on a runner: this
directory's staged files are read by tests on a machine with no
`electron-builder` run, no `dpkg-deb` and no AppImage runtime, so the pack, the
`--appimage-extract`, the `dpkg-deb` reading and the three fuse read-backs are
Check 59a's to confirm on a real run, like the macOS pipeline's own first run.
What *is* asserted offline is the workflow's shape: three jobs, the permissions
each holds, `publish`'s `needs`, the action pins, that every `run:` step is
valid shell, and that the two staged console-release files differ only where
this change says they do.

## `console-release-feed.yml`

**This file supersedes `## console-release.yml` above.** It is that file as it
runs today with the console's **update feed** added and nothing else, so it is
copied over the staged `console-release.yml` **and** into
`.github/workflows/console-release.yml`, which is why its copy-in has one more
command than usual. Staged on **2026-10-30**, on the owner's approval of the
console's auto-update. The step is **Task 4.4** of
`docs/desktop-console/implementation-plan.md`, whose own file list names the staged
`docs/pending-workflows/console-release.yml`; the design behind it is
**section 7.3** of `docs/desktop-console/spec.md`, which is where
electron-updater and its `latest-mac.yml` manifest are named as the feed client
and its format. The chain is planned in
`docs/desktop-console/auto-update-plan.md`, where this change is task **U2**
and decisions **D764** (the client finds the newest `console-vX.Y.Z` itself) and
**D765** (this workflow, not electron-builder, writes `latest-mac.yml`) are the
owner's of 2026-10-30. It runs on the release
tag and **never on a pull request**, like the file it supersedes.

What it adds, and nothing else in the file moved:

1. **The feed itself**, in the macOS `release` job's verification step, after the
   `.zip`'s copy inside the extracted archive has been verified and before that
   step's sums file leaves the job: `latest-mac.yml`, with the tag's `version`,
   one `files:` entry for the `.zip` (`url`, base64 SHA-512, `size`), the
   top-level `path` and `sha512`, and an RFC 3339 UTC `releaseDate`. The packer
   cannot write it — `build.publish` is `null` in `console/package.json`, so
   electron-builder publishes nothing. **The `url` and `path` are the `.zip`'s
   name as GitHub stores it**, not the name the packer gave it: the default
   macOS artifact name carries a space and GitHub renders it as a dot, so the
   step names the asset with `$(basename "$ZIP" | tr ' ' '.')` — a feed in the
   packer's own spelling would point electron-updater at an asset that does not
   exist. The file's own SHA-256 joins the job's `console-sha256sums.txt`, and
   the file is uploaded with the other assets.
2. **`publish` requires and attaches it**: the step that checks the macOS
   artifact against its sums also refuses an artifact with no non-empty
   `latest-mac.yml` and a feed the sums file does not list, and the publish step
   `test -s`'s the feed like every other asset before `gh release create`. The
   feed therefore travels under the merged `console-sha256sums.txt` that cosign
   signs keyless, and it is attached to `console-vX.Y.Z` with the rest.

**One consequence for the next website step, recorded here because that step is
a different run.** The feed's entry in the release's `console-sha256sums.txt`
makes that file name one asset that is not a download.
`website/data/console-sha256sums.txt` is the release's file copied verbatim when
the site's console downloads are turned on (W3.1), and
`TestWebsiteConsoleReleaseFactsAreComplete` requires every name in it to resolve
to an entry in `website/content/downloads.json`. So the run that refreshes the
site after this change offers `latest-mac.yml` there, or leaves the sums file
alone until it can; the workflow and this directory cannot decide that, and a
copy-in that skips the note gets a red `main` instead of a quiet gap between the
release and the page.

**What it does not change**, which is the whole of the review: no new action
(every `uses:` line and its SHA pin is unchanged), no new secret, no `env:` that
names one, and nothing in `on:`, `permissions:`, `environment:`, the runners, the
Linux leg, `--latest=false`, the draft-then-publish order or who may approve.
`TestDocsConsoleReleaseFeedIsStagedAndPinned` compares the two files for exactly
those, and refuses a feed file that is byte-identical to the one it supersedes.

**No `blockmap`**: the feed carries the fields electron-updater needs from a full
download and nothing else, and the differential download is a later decision
that is off by default.

**To copy it in**, from the repository root — the first command is the one that
keeps `console-release.yml` and its staged copy byte-identical, which is what
`TestDocsConsoleReleaseWorkflowIsStagedAndPinned` asserts:

```sh
cp docs/pending-workflows/console-release-feed.yml docs/pending-workflows/console-release.yml
cp docs/pending-workflows/console-release-feed.yml .github/workflows/console-release.yml
git rm docs/pending-workflows/console-release-feed.yml
git add -A
git commit -m "console: publish the update feed (latest-mac.yml) with the console release"
```

**And the two sentences that commit carries**, because both name the files this
directory holds and both are held to the directory — the first by the Go test
family's `pendingWorkflows`, the second by `website/test/readme.mjs`. Staging
this file is what made them say "two"; with the staged copy gone, the directory
holds `console-windows.yml` alone again.

This directory's opening line, which stops at the end of its last sentence (the
"**Two other files stay staged here by design**" sentence after it does not
move):

```
**One file is pending: `console-windows.yml`** (the console's Windows
installer pack, 2026-10-20 — a release-time job, not a pull-request check; see
`## console-windows.yml` below).
```

And the last paragraph of `website/README.md`, whose first sentence goes back to
what it said before this file was staged:

```
`docs/pending-workflows/` now holds one pending workflow,
`docs/pending-workflows/console-windows.yml` — the console's Windows
installer pack, which runs at release time only rather than on a pull request, and is copied in
only after the packer and the unit suite can pass on a Windows runner.
```

The bullet this file has in the opening list stays after the copy-in as the
record of what was applied, the way `console-release-linux.yml`'s does; only the
opening line counts files, and that is the sentence the copy-in rewrites.

Both are spliced in the tree this file was staged from: the same suite was run
with the three commands above applied to a scratch copy, and with both sentences
replaced, and it is green there. **The sentences are printed here rather than
left to the copy-in's judgement because a stale one is a red `main`**: the
opening line is read by `TestConsoleLinuxStagingTellsTheOwnerWhatToCopyWhere`,
which compares it with the directory in both directions.

## `console-release-symbols.yml`

**This file supersedes `## console-release.yml` above.** It is that file as it
runs today with **three steps added and one pack line changed**, so it is copied
over the staged `console-release.yml` **and** into
`.github/workflows/console-release.yml`, which is why its copy-in has one more
command than usual. Staged on **2026-11-01** on the owner's ruling of that date
— the console's crash reports (0.118.0, the per-user opt-in switch of Task 2.2)
are scrubbed to the exception type and the app's own frames, and **the symbols
are what make those frames readable** — and **re-cut on 2026-11-02** on the
ruling of that date, which is the one that makes symbolication effective: the
first staging uploaded the symbols and left nothing sending the ids they are
keyed by, and the second stamps the build before the pack and gives every event
the release the maps are filed under. The design behind it is **section 7.4** of
`docs/desktop-console/spec.md`, and the script both steps run is
`console/scripts/upload-sentry-symbols.mjs`, whose own header carries the
arguments. It runs on the release tag and **never on a pull request**, like the
file it supersedes.

What it changes, and nothing else in the file moved:

1. **The build, and then the stamp, in two steps of their own before the signing
   step** — *Build the app the stamp and the pack both read* runs `npm run build`
   in a step whose `env:` is **absent**, and *Stamp the built main process with
   its debug id* then runs `node scripts/upload-sentry-symbols.mjs inject`, which
   rewrites every file of `console/dist/main` and the map beside it with a
   **debug id**. They have to sit exactly there: the id has to be inside the files
   the packer copies into the archive, so a build after the stamp throws it away
   and a stamp after the pack is not in the app at all. They are two steps rather
   than one so that **the token is not in the environment of the build**:
   `npm run build` is the repository's toolchain plus its dependencies' install
   scripts, and a step's `env:` is inherited by every process it runs, so a token
   exported beside the build is a token any of them could read and send. Only the
   inject needs it. That is also why the signing step's **first
   pack changes from `npm run package` to `npm run package:targets -- --dir
   -c.mac.notarize=false -c.extraMetadata.version="$VERSION"`** — the same
   packer without its own `npm run build`, which would rebuild over the stamp.
   The second pack (the .dmg and the .zip, from the stapled bundle) already read
   that way and does not change.
2. **The upload step**, in the macOS `release` job, after **Verify the shipped
   artifacts, and record it** — the app's debug files are uploaded from the
   bundle that has just been verified, so what is uploaded describes the bytes
   that ship — and before the verified assets are uploaded as an artifact. The
   same script runs with no argument and makes two further `sentry-cli` calls
   against that bundle and the built main process: `debug-files upload` for the
   native debug files (the Electron framework and the app's native modules),
   then `sourcemaps upload` for the main process's JavaScript and its maps. The
   org, the project (`fugaro-console`) and the EU region
   (`https://de.sentry.io/`) are constants in the script; the release is the
   console's own version, read from `console/package.json`, which the tag step
   above has already held to the tag, and it names the two `sourcemaps` commands
   and not the `debug-files` one — `debug-files upload` matches a file by the
   debug id inside it, so a release names nothing there and the CLI refuses the
   argument outright. **The bare version and not `@sentry/electron`'s
   `name@version` default**: the reporter's scrubber drops a release that is not
   its own shape, an `@` is not in it, and the wiring stamps every event with the
   app's own version — the same string. The maps are read out of
   `console/dist/main`, where the stamp left them: **source maps are deliberately
   not inside the app** (`build.files` carries `dist/main/**/*.js` and no
   `.map`, which `console/test/unit/build-files.test.ts` pins).
3. **One repository secret, `SENTRY_AUTH_TOKEN`**, added to the
   `console-release` environment and named in **the two steps'** `env:` and
   nowhere else — the stamp's and the upload's, and not the build's, whose step
   has no `env:` at all — the file's second secret, beside the six the signing
   step reads, and **neither step holds it beside an Apple secret**: the stamping step
   runs before the key material exists and the upload step after the signing step
   has removed it. **It is never on an argv**: `sentry-cli` takes it from the
   environment it inherits, and the script only ever asks whether the variable is
   empty. A token in an argv is a token in the process table, readable by every
   process of the same user on the runner.

**Each of the two token steps is a no-op until the secret exists**, and that is deliberate rather
than an oversight: with `SENTRY_AUTH_TOKEN` unset or empty the script prints one
line — `Sentry symbol upload skipped: no auth token configured` — and exits
**0** without invoking the CLI at all, in the stamping run and in the upload run
alike. So the copy-in is safe to make today, in advance of the secret, and the
day the owner adds the token to the environment both steps start working. A
fork, a checkout and the console's own pull-request job never have a token,
never stamp anything and never upload anything. **The one thing
to add on the owner's side** is the repository secret `SENTRY_AUTH_TOKEN` in the
`console-release` environment's secrets (a Sentry auth token with `project:releases`
and `org:read` scope at most), beside the six the signing step already uses; the
workflow itself needs no other change, and no other environment or repository
variable.

**The step needs no change to the job's install.** The job's `npm ci
--ignore-scripts` line stays exactly as it is, and nothing between the checkout
and the pack moved: the pinned `@sentry/cli` ships its binary as a per-platform
optional dependency (`@sentry/cli-darwin` on the release runner), which its own
launcher resolves at run time, so the postinstall `--ignore-scripts` skips — a
download for the platforms that package no binary — is not what makes
`sentry-cli` runnable there. An earlier draft of this section said the install
had to be changed to run scripts; it does not.

**Three of the four things a symbolicated frame needs now hold, and the fourth
is the console's rather than this file's.** A JavaScript frame is readable when
the app's files carry the debug id the uploaded map carries, the map is filed
under the release the event names, the event says which image it was thrown
from, and the project can resolve that image:

- **the id is in the app as it ships**: the stamp runs before the pack, and the
  packer in the signing step no longer rebuilds — so the debug id written into
  `dist/main` is inside the archive;
- **every event names the release**: `console/src/main/crash-electron.ts` stamps
  it with the app's own version (`app.getVersion()`, which electron-builder takes
  from the same tag), which is the string the maps are uploaded under — the SDK's
  own `name@version` default carries an `@`, and the scrubber drops a release
  that is not its own shape, so an event would otherwise carry none at all;
- **the scrubber keeps the debug image**: `console/src/main/crash.ts` reduces
  `debug_meta.images` to an image type, a debug id and an app-relative
  `code_file` (cut at the app root exactly as a frame's file is), drops every
  other field an image arrived with, and **refuses** an image whose id or path
  fails its shape rather than sending it;
- **and the image itself**: the `inject` step prepends a runtime snippet to
  every `.js` file of the main process, which writes that file's debug id into
  `globalThis._sentryDebugIds`, where the pinned SDK reads an event's images
  from, and `build.files` packs those files. The native debug files are not that
  step: they would be read by a minidump's frames, and this console installs no
  minidump integration — it sends stack frames, not process memory.

So the copy-in buys the upload itself — built, tested and pointed at the right
project — and the three pieces of the lookup that were missing on 2026-11-01.
The fourth is a change to the console, not to this file, and it is the one thing
between this staging and a stack trace a maintainer can open.

**Why the upload lives in the release job at all**, rather than in a step of its
own workflow: it needs the signed, stapled bundle that has just been verified,
and that bundle exists on one runner for the length of one job. A second job
would have to download the artifact, unpack it and re-verify it — a second
chance to upload symbols for bytes that are not the ones that ship.

**What it does not change**, which is the whole of the review: no new action
(every `uses:` line and its SHA pin is unchanged), no `env:` that names a secret
beyond the two steps', and nothing in `on:`, `permissions:`, `environment:`, the
runners, the Linux leg, `--latest=false`, the publish order or who may approve.
A test compares the two files' action pins, trigger, permissions, job
environments and `secrets.` references for exactly that, and refuses a file that
drops a line of the pipeline it inherited — the changed pack line is the one
non-comment line of the file it supersedes that this change takes away, and the
test names it as the exception.

**To copy it in**, from the repository root — the first command is the one that
keeps `console-release.yml` and its staged copy byte-identical, which is what
`TestDocsConsoleReleaseWorkflowIsStagedAndPinned` asserts:

```sh
cp docs/pending-workflows/console-release-symbols.yml docs/pending-workflows/console-release.yml
cp docs/pending-workflows/console-release-symbols.yml .github/workflows/console-release.yml
git rm docs/pending-workflows/console-release-symbols.yml
git add -A
git commit -m "console: upload the crash reporter's symbols from the release job"
```

**And the two sentences that commit carries**, because both name the files this
directory holds and both are held to the directory — the first by the Go test
family's `pendingWorkflows`, the second by `website/test/readme.mjs`. Staging
this file is what made them say "two"; with the staged copy gone, the directory
holds `console-windows.yml` alone again.

This directory's opening line, which stops at the end of its last sentence (the
"**Two other files stay staged here by design**" sentence after it does not
move):

```
**One file is pending: `console-windows.yml`** (the console's Windows
installer pack, 2026-10-20 — a release-time job, not a pull-request check; see
`## console-windows.yml` below).
```

And the last paragraph of `website/README.md`, whose first sentence goes back to
what it said before this file was staged:

```
`docs/pending-workflows/` now holds one pending workflow,
`docs/pending-workflows/console-windows.yml` — the console's Windows
installer pack, which runs at release time only rather than on a pull request, and is copied in
only after the packer and the unit suite can pass on a Windows runner.
```

The bullet this file has in the opening list stays after the copy-in as the
record of what was applied, the way `console-release-feed.yml`'s does; only the
opening line counts files, and that is the sentence the copy-in rewrites.

Both are the sentences that hold once the three commands above have run: the
staged file is gone, so the directory holds `console-windows.yml` alone, and
both say one. **They are printed here rather than left to the copy-in's
judgement because a stale one is a red `main`**: the opening line is read by
`TestConsoleLinuxStagingTellsTheOwnerWhatToCopyWhere`, which compares it with
the directory in both directions, and the site's paragraph by
`website/test/readme.mjs`.

## `console-windows.yml`

**Status: `console-windows.yml` is applied, not pending.** The copy-in below was
run on **2026-11-10** and the staged copy removed, so
`.github/workflows/console-windows.yml` is the file that runs and this section is
its record. **The job has still never run**: no host has carried a `--win` pack
to an artifact, which is why [docs/release.md](../release.md)'s "Before you tag"
checklist tells the owner to dispatch it by hand before a tag. Every `console/`
edit the job's own header once waited on has landed (the three are named below);
the header says so first. **This line is rewritten by the copy-in as well**:
`TestWindowsConsoleStagingTellsTheOwnerWhatToCopyWhere` reads it against the
tree in both directions — `staged and pending` while the staged copy is here,
`applied, not pending` once the copy-in has removed it — the way the two
sentences that count what this directory holds are counted against it by
`TestConsoleLinuxStagingTellsTheOwnerWhatToCopyWhere`.

The desktop console's **Windows pack**, staged on **2026-10-20** by the run that
planned the console's Windows build, and re-cut the same day for the owner's
answer to that plan's decision **D7**. The owner's ruling of that date is what it
serves: **0.10.0 gets a Windows build of the Console in which the Fugaro CLI is
the *Linux* binary running inside WSL**, unsigned
([docs/console-windows/](../console-windows/README.md), and the CLI track's own
[docs/windows-cli/](../windows-cli/README.md)). One job, `console-windows`, on
`windows-latest`: `contents: read`, **no environment and no secret at all**, the
pinned toolchain (`npm ci --ignore-scripts`), `npm run typecheck`, `npm run
test:unit`, Electron's own download — the electron package's `install.js`, summed
against that package's own `checksums.json`, which pins the Windows archive too,
so it is not the step `build.electronDownload.checksums` governs (that field is
electron-builder's own download, in the pack step) — `npm run build`,
then `npm run package:win` — which is
`electron-builder --win --publish never`, with no `npx` in front of it — an
assertion that exactly one `.exe` came out, and `upload-artifact`.

**It runs at release time only, and that is a ruling rather than a design
choice.** The triggers are `on: push: tags: ["v[0-9]+.[0-9]+.[0-9]+"]` — the same
strict tag `console-release.yml` runs on — and `workflow_dispatch` — and it is
**never on a pull request**, not even path-filtered: there is no `pull_request`
trigger and no `paths:` filter on any trigger. The owner weighed
the recommendation (a pack on every pull request) against this and answered D7
with the release-time option, in these words — *"a waste of resources; if there
are problems we will fix them then"*
([docs/console-windows/reconciliation.md](../console-windows/reconciliation.md)
D7, and the answer table at the head of its §4).

**The risk that accepts, stated rather than implied: a packaging break shows at
release time**, and it is fixed then. Nothing between releases exercises the
Windows pack, so a break in the `win` block, in the fuse table's `win32` row, or
in a lockfile bump, is found by a release rather than by a pull request. **The
mitigation is the manual dispatch**, and it is a step in the release document
rather than a hope: [docs/release.md](../release.md)'s "Before you tag" checklist
tells the owner to open Actions → `console-windows` → **Run workflow** on `main`
before the tag and to look at the artifact, which is the only dry run this design
has. The job's artifact is kept for **90 days** rather than `console-linux.yml`'s
seven, so that it is still there for the release it was dispatched for.

**It is not build-only, and that is why it is worth a runner at all.**
`console-linux.yml` proves the packaging path on a dispatch, without running the
console's own tests; this job's subject is that the console has never *run* on
Windows, so it typechecks and runs
the unit suite before it packs — **and with the pack moved to release time, this
is the only place that suite ever runs on Windows**, which is what makes the
POSIX repairs below worth doing. The e2e suite is not run here — it drives the
console's real window under its real CSP and needs a display, which is the
owner's manual checklist's job, not a runner's.

**Read this before copying it in: every edit it once asked for has landed in
`console/`, and they were not this directory's to do.**

1. **Landed** (2026-11-09): `console/package.json` has the `package:win` script
   (`npm run build && electron-builder --win --publish never`), its `build.win`
   block names the target, the arch and the artifact name (`nsis`, x64, the Linux
   leg's nested form), and `console/src/main/fuses.ts`'s `SUPPORTED_PLATFORMS` is
   `['darwin','linux','win32']` with a `win32Executable` row beside the other two
   — so `afterPack`, the pack's only fuse flipper, no longer refuses the Windows
   pack, and the packer is handed a Windows target this repository decided
   rather than one it inherits (implementation-plan.md Part B, T-B1, T-B2 and T-B4;
   [docs/console-windows/reconciliation.md](../console-windows/reconciliation.md)
   F35, F36).
2. **Landed**: the unit suite's POSIX assumptions. `spawn.ts`'s
   `isExecutableFile` takes the platform now (on `win32`, a regular file is
   runnable), and `binDirectories` splits the app's own `PATH` on the **host's**
   separator while `childPath` keeps the child's `':'` (F4, F5, F33; Parts A
   and C).
3. **Landed** (2026-11-09): `console/package.json`'s
   `build.electronDownload.checksums` pins the fourth zip,
   `electron-v<version>-win32-x64.zip` — copied out of the lockfile-pinned
   package's own `checksums.json` and held to that file by
   `console/test/unit/fuses.test.ts` (implementation-plan.md T-B3, F37). That
   field is what electron-builder's own download is summed against during
   `npm run package:win`, so while the entry was missing the pack stopped there
   — a refusal rather than an unverified fetch — and the job's own Electron step
   is unaffected either way: that one is the electron package's `install.js`,
   summed against that package's own `checksums.json`.

**All three have landed, and the job has never run.** No host has completed an
`electron-builder --win` pack (the console's README, "The Windows pack,
unsigned, and not yet run"), so its first dispatch is where the pack is proven
rather than assumed.

The order the plan gives is: **stage this file, land those edits, then copy
it in.** Staging it now is the point of this directory — the file is reviewable
while it is still a proposal, and the header's first paragraph says the same
thing to whoever opens the file rather than this page.

**Why it is its own workflow rather than a second job in `console-tests.yml`,
or a third leg of that job's matrix.** Exactly `console-linux.yml`'s reason,
which is a test rather than a taste: **the release gate's required-check list is
derived from `console-tests.yml`'s job set.** `TestReleaseGateRequiresTheConsoleCheck`
(`internal/cli/docs_desktop_console_test.go`) reads that workflow and asserts
that `scripts/release-gate.sh`'s `names=(...)` array is exactly the check names
it reports plus `test`, `terraform` and `rules` — and `deriveConsoleCheckNames`
**refuses a workflow with more than one job** ("this test cannot tell which of
several jobs that is"). A second job there would therefore not be a packaging
change at all: it would change which checks gate a release tag. **Folding it in
as a third matrix leg is the option D8 refused**, on the two grounds D8(c)
gives: the matrix is the *same job* on two runners, so a third leg
would be a third runner running the *tests* and not the packer — a different job
with a different artifact — and it would make the derivation read a
multi-platform job whose name GitHub spells `console (windows-latest)`, which is
a gate change by the back door (reconciliation
[docs/console-windows/reconciliation.md](../console-windows/reconciliation.md)
D8(c), refused). The release-time
trigger is a separate thing rather than a second reason: this job must never run
on a pull request (D7(c)), and that is a property of the pack job rather than a
difference from `console-tests.yml`, whose own only trigger is `workflow_dispatch`
today (the owner's ruling of 2026-11-07 moved every workflow that ran on push to
a hand dispatch).

**This job is deliberately NOT in the gate**, and that is a recorded decision
rather than an oversight: a red Windows pack is information, not a blocked
release ([docs/console-windows/reconciliation.md](../console-windows/reconciliation.md)
D8(a), finding F41). **Owner, if you want it to gate releases**, add
`console-windows` to the `#   ` comment block and the `names=(...)` array in
`scripts/release-gate.sh`, and widen `deriveConsoleCheckNames` so it reads a
workflow with several jobs — all of it in one commit, or the test that holds
them together fails.

**The unsigned claim, plainly: the installer is not code-signed.** There is no
Authenticode identity for this project and this change buys none, so the `.exe`
this job uploads is unsigned and **Windows SmartScreen will warn that its
publisher is unknown** — *More info → Run anyway* is the way past it. A release
note saying "signed" of the Windows installer would be false, and
[docs/release.md](../release.md) carries the sentence once this lands
(docs/console-windows/reconciliation.md D10, F39).

**The artifact is this job's own, and it is not attached to any release.** The
installer is uploaded as a build artifact with a 90-day retention; **it is not an
asset of `console-vX.Y.Z`**, and a `console-vX.Y.Z` release carries macOS and
Linux and nothing else. Attaching it is a separate decision nobody has taken, and
it is not a one-line change: that release's `publish` job is the only job holding
`contents: write`, and it would have to fetch this workflow's artifact — a
mechanism the console release does not have today. **The version it packs is
`0.0.0`** for the same reason: nothing stamps `console/package.json` here, and
whether the release-time pack should stamp the tag's `X.Y.Z` with
`-c.extraMetadata.version`, the way `console-release.yml` stamps its own packs,
is part of that same undecided question. So the artifact is named
`Fugaro.Console-0.0.0-win-x64.exe`, and [docs/release.md](../release.md) says all
of this in the release's own words
(docs/console-windows/implementation-plan.md Part H).

**To copy it in**, from the repository root (and then delete the staged copy, as
`console-linux.yml`'s was: there is no byte-identity test for this file, because
it is a new workflow with nothing to be identical to):

```sh
cp docs/pending-workflows/console-windows.yml .github/workflows/console-windows.yml
git add .github/workflows/console-windows.yml
git rm docs/pending-workflows/console-windows.yml
git commit -m "console: pack the Windows installer at release time"
```

**Three follow-up edits belong in that commit** — the last section of
`website/README.md` (which `website/test/readme.mjs` reads in both directions,
count and names), **this README's own opening line** (which
`TestConsoleLinuxStagingTellsTheOwnerWhatToCopyWhere` holds to the same
directory), and **this section's own status line**, which becomes
`**Status: `console-windows.yml` is applied, not pending.**`:
`TestWindowsConsoleStagingTellsTheOwnerWhatToCopyWhere` reads that line against
the tree in both directions, so a section still opening with "staged and
pending" once the staged copy is gone is red, and the owner who leaves it out
of the commit is the one who finds out.

**The pair of fenced blocks under `## console-release-linux.yml`
above is *not* this commit's**: those are read by
`TestStagedLinuxFilesSurviveTheCopyIn`, which splices them into a copy of the tree
with the **Linux** copy-in applied, so they describe *that* state — `shared-tests.yml`
and this one pending, plus `mobile-release.yml` when it is still staged. Applying *this* file is a different
state, and it is not the one the `## console-linux.yml` section's blocks
describe either: those name this file, which this commit deletes, and omit
`console-linux.yml`, which it leaves staged.

**Which state this copy-in creates depends on the order the owner applies the
three in**, and this file cannot fix that order: the Linux pair, `mobile-release.yml`
and this file belong to three different runs, and this file's own plan puts it
last in *its* work (Part H, after Parts B and C) without ordering it against
theirs. So the sentences are given for each state the owner can arrive in — the
two the Linux pair leaves, each with `mobile-release.yml` still staged or
already applied. **If the Linux pair has already been copied in and
`mobile-release.yml` has too**, this copy-in leaves one file pending:

```
**Two files are pending: `shared-tests.yml`** (the shared package's test job, mobile plan Task
P4.3; see `## shared-tests.yml` below) **and `images.yml`** (the credentials service's image leg, credentials-service plan Task C1.14; see `## images.yml` below).
```

```
`docs/pending-workflows/` now holds two pending workflows,
`docs/pending-workflows/images.yml` — the credentials service's image leg (credentials-service plan, task C1.14) — `docs/pending-workflows/shared-tests.yml` — the shared package's test job (mobile plan Task
P4.3). None is this site's:
```

**If the Linux pair has been copied in but `mobile-release.yml` is still
staged**, it leaves two:

```
**Three files are pending: `shared-tests.yml`** (the shared package's test job, mobile plan Task
P4.3; see `## shared-tests.yml` below), **`images.yml`** (the credentials service's image leg, credentials-service plan Task C1.14; see `## images.yml` below) **and `mobile-release.yml`** (the mobile app's build
and store submissions, 2026-10-20; see `## mobile-release.yml` below).
```

```
`docs/pending-workflows/` now holds three pending workflows,
`docs/pending-workflows/images.yml` — the credentials service's image leg (credentials-service plan, task C1.14) — `docs/pending-workflows/shared-tests.yml` — the shared package's test job (mobile plan Task
P4.3) — and `docs/pending-workflows/mobile-release.yml` — the mobile app's build and store
submissions (2026-10-20), neither of which is this site's:
```

**If the Linux pair has not been copied in and `mobile-release.yml` is still
staged**, it leaves four — `shared-tests.yml`, `console-linux.yml`,
`console-release-linux.yml` and `mobile-release.yml`:

```
**Five files are pending: `shared-tests.yml`** (the shared package's test job, mobile plan Task
P4.3; see `## shared-tests.yml` below), **`images.yml`** (the credentials service's image leg, credentials-service plan Task C1.14; see `## images.yml` below), **`console-linux.yml`** (the console's Linux build check,
2026-10-20; see `## console-linux.yml` below), **`console-release-linux.yml`** (the console's
signing pipeline with the Linux legs added, 2026-10-20 — it supersedes the staged
`console-release.yml`; see `## console-release-linux.yml` below) **and `mobile-release.yml`** (the
mobile app's build and store submissions, 2026-10-20; see `## mobile-release.yml` below).
```

```
`docs/pending-workflows/` now holds five pending workflows,
`docs/pending-workflows/images.yml` — the credentials service's image leg (credentials-service plan, task C1.14) — `docs/pending-workflows/shared-tests.yml` — the shared package's test job (mobile plan Task
P4.3) — `docs/pending-workflows/console-linux.yml` — the console's Linux build check, which is
packed on every pull request and holds no secret — `docs/pending-workflows/console-release-linux.yml`
— the console's signing pipeline with the Linux legs added, which supersedes the staged
`console-release.yml` and so is copied over it as well as into `.github/workflows/` — and
`docs/pending-workflows/mobile-release.yml` — the mobile app's build and store submissions
(2026-10-20). None of the five is this site's:
```

**If neither has been copied in**, it leaves three — `shared-tests.yml`,
`console-linux.yml` and `console-release-linux.yml` — and the sentences are:

```
**Four files are pending: `shared-tests.yml`** (the shared package's test job, mobile plan Task
P4.3; see `## shared-tests.yml` below), **`images.yml`** (the credentials service's image leg, credentials-service plan Task C1.14; see `## images.yml` below), **`console-linux.yml`** (the console's Linux build check,
2026-10-20; see `## console-linux.yml` below) **and `console-release-linux.yml`** (the console's
signing pipeline with the Linux legs added, 2026-10-20 — it supersedes the staged
`console-release.yml`; see `## console-release-linux.yml` below).
```

```
`docs/pending-workflows/` now holds four pending workflows,
`docs/pending-workflows/images.yml` — the credentials service's image leg (credentials-service plan, task C1.14) — `docs/pending-workflows/shared-tests.yml` — the shared package's test job (mobile plan Task
P4.3) — `docs/pending-workflows/console-linux.yml` — the console's Linux build check, which is
packed on every pull request and holds no secret — and
`docs/pending-workflows/console-release-linux.yml` — the console's signing pipeline with the
Linux legs added, which supersedes the staged `console-release.yml` and so is copied over it as
well as into `.github/workflows/`. None is this site's:
```

**The count word `five` is the one addition these sentences needed to
`website/test/readme.mjs`**: its map already carried `one`, `two`, `three` and
`four`, and the sentence the mobile release's staging leaves behind counts five
files, so the map and the regex beside it grew `five` in the same change.
`TestConsoleLinuxStagingTellsTheOwnerWhatToCopyWhere` reads the names back
against this directory in every state, so a sentence that names the wrong set
fails there whether or not the count word is one this map knows.

**What cannot be checked here, and what nothing checks yet.** This file's steps
run on a runner: the staged copies in this directory are read by tests on a
machine with no `electron-builder` run and no Windows, so the typecheck, the
unit suite, the pack and the fuse read-back are the first real run's to confirm —
and that first real run is now a **manual dispatch**, not a pull request. The
owner's manual checklist in
[docs/console-windows/implementation-plan.md](../console-windows/implementation-plan.md)
§4 is what turns the uploaded installer into evidence, and it is why the dry run
in [docs/release.md](../release.md) matters more here than it would if a pull
request ran this job every day.

**What *is* checked offline, and by which test.** Two guards in
`internal/cli/docs_windows_console_test.go` read this file's **text**, through
the same `consoleWorkflowText` helper the Linux file's guards use (so they pass
before and after the copy-in):
`TestWindowsConsoleWorkflowIsReleaseTimeOnly` — the trigger set is exactly the
release tag and `workflow_dispatch`, there is no `pull_request` trigger and no
`paths:` filter on any trigger, one job named `console-windows` on
`windows-latest` with `contents: read` at both levels and no `secrets.`,
`environment:`, `pull_request_target`, `workflow_run` or `write-all` anywhere in
it, every `uses:` a 40-hex pin with its `# vX.Y.Z`, the six `run:` steps, the
`unset CSC_*` line beside the exactly-one-`.exe` assertion, and an
`upload-artifact` with `if-no-files-found: error` and `path:
console/release/*.exe` — and
`TestWindowsConsoleStagingTellsTheOwnerWhatToCopyWhere`, which holds this section
and `website/README.md`'s sentence to that file. **What is still prose, with a
reviewer as the only thing checking it**: that the three `console/` edits above
have landed, that the pack genuinely produces one installer, and that the fuse
bytes are where the `win32` row says. Those are the first real run's, which is a
manual dispatch before a tag.

## `mobile-release.yml`

**Status: `mobile-release.yml` is applied, not pending.** The owner approved the
copy-in on 2026-10-23: the file is `.github/workflows/mobile-release.yml`,
byte-identical to the staged copy it replaced, and the staged copy is removed, so
this document's opening line no longer names it. The text below is the record of
what was staged and how it was copied in. `TestDocsMobileReleaseWorkflowIsStagedAndPinned`
(`internal/cli/docs_mobile_release_workflow_test.go`) reads the staged file, and
`TestDocsMobileReleaseStagingTellsTheOwnerWhatToCopyIn` reads this
section, so the two cannot drift apart silently. (Those names are held to this
document by that second test, so the paragraph cannot go on naming a check that
was renamed or deleted.) **That second test also reads this line against the
tree, in both directions** — the way
`TestSharedTestsWorkflowStagingStateIsWhatTheReadmeSays` reads
`shared-tests.yml`'s — so the copy-in below changes it to
`**Status: `mobile-release.yml` is applied, not pending.**`, and a document that
kept saying "pending" after the file was copied in would be red.

The mobile app's release. `mobile/` is its own artifact outside the Go module
(D125) with its own release path, and this is that path: **on the app's own
release tag (`mobile-v[0-9]+.[0-9]+.[0-9]+`), and on a manual dispatch**, one job
per platform builds the app on EAS and submits the finished build to
TestFlight's internal testers and to Google Play's internal-testing track. **Both
jobs are enabled** — the owner's ruling of 2026-10-20 is that iOS and Android
both ship from here — and one repository variable can turn either platform off
(`MOBILE_RELEASE_DISABLED_PLATFORMS`, below).

**The tag is the app's own stream's, and that is the point of it** (the owner's
ruling of 2026-10-22; `docs/release.md`, "Mobile releases"). Until that ruling
this file carried the CLI's filter, `v[0-9]+.[0-9]+.[0-9]+` — the pattern the
sibling release workflows use — so **every CLI release built the app on EAS and
submitted it to both stores whether or not the app had changed**, and an app
release had to ride a CLI tag. The app is its own artifact with its own cadence,
so it now releases on `mobile-vX.Y.Z` and on nothing else: a `vX.Y.Z` tag starts
the CLI's workflows and not this one, and this workflow starts on no tag but the
app's. The filter is strict for the same reason the siblings' are — a bare
`mobile-*` would also start a release on `mobile-vtest` or on a
`mobile-v1.2.3-rc1` tag, which is not a release of anything.

**The version comes from the tag, and the app's own version lines have to agree
with it.** The **first step of each job** holds the pushed tag to the app's
strict `mobile-vX.Y.Z` shape, takes `X.Y.Z` out of it, reads `expo.version` out of
`mobile/app.json` and `version` out of `mobile/package.json`, and **refuses to
build when either differs** — before the release gate runs and long before
anything is built or submitted. The rule it enforces, and the release the app's
first tag cuts, are
`### Every release, before the tag: the version the app reports` below.

**A new file**, so nothing is replaced: it stages `.github/workflows/mobile-release.yml`
entire. It is a separate file from `ci.yml` for the reason `console-release.yml`
is: **the job holds an Expo access token and publishes to a store**, and a branch
of this repository can open a pull request, so a job holding that material must
never sit in a file that runs on every pull request. This one does not even run
on a pull request: its triggers are a tag push and a manual dispatch, and nothing
else.

**What the jobs are.** Two jobs, `ios` and `android`, each on the pinned
`ubuntu-24.04` — the build itself runs on EAS's own workers, so the runner is
only the client that uploads it — with `contents: read` and the `checks: read`
the release gate below needs, and nothing else, and **neither job needs the
other**, so a platform that fails never blocks the other's release. Each job
checks the repository out with `persist-credentials: false` and
`fetch-depth: 0`, runs the version rule and then the two gate steps (below),
takes the Node line from `mobile/package.json`'s `engines.node` (the same way
`console-linux.yml` takes
the console's), installs `eas-cli` **at one exact version**, masks the store
identity, runs `eas build
--platform <platform> --profile internal --non-interactive --wait --json` under
`eas env:exec production`, writes the build's **id** into
`$GITHUB_STEP_SUMMARY`, and then runs `eas submit --profile internal --platform
<platform> --id <that build> --non-interactive`. Every action is pinned by full
commit SHA with its `# vX.Y.Z` beside it. The `concurrency` group is the
workflow's own name and not the ref, so two releases queue rather than submit at
once, and a release that is mid-submission is never cancelled.

**Nothing is published unless it is on main and its checks passed.** On a tag
push the **first step of each job** is `scripts/release-gate.sh "$TAG"` — the
same gate `release.yml`, `images.yml` and `console-release.yml` run first, which
refuses unless the tag is a strict `vX.Y.Z`, its commit is reachable from
`origin/main`, and the required checks (`test`, `terraform`, `rules` and both
console legs) succeeded on it. Without it, a tag pushed on an off-main or red
commit would still build on EAS and submit to TestFlight and to Google Play:
this is a publishing workflow, so it is held to the same rule as every other one
here (`docs/release.md`, "What a tag does"). That step carries
`if: github.event_name == 'push'`, the same condition the sibling workflows
carry, because the gate is a claim about a tag.

**A manual dispatch that would submit passes a gate too.** The environment's
approval is a person deciding to *run* this workflow, not a review of the commit
it would submit, and a dispatch can name a **tag** as well as a branch
(`gh workflow run --ref v1.2.3`): with only the step above, a dispatch on an
off-main branch — or on a `vtest` tag — would build on EAS and submit behind
nothing but that click. So each job carries a **second gate step**, under
`if: github.event_name == 'workflow_dispatch' && github.event.inputs.dry_run != 'true'`:
a dispatched **tag** goes through the whole gate (`scripts/release-gate.sh
"$REF_NAME"`, the same script, so the tag shape and the required checks are
checked as they are on a push), and a dispatched **branch** through the gate's
second half — `git fetch origin main` and `git merge-base --is-ancestor
"$GITHUB_SHA" origin/main` — because a branch has no tag to shape-check and "this
commit is on main" is the claim a submission needs either way. A dispatch with
`dry_run` set submits nothing and is held to neither gate — but it is **not**
therefore runnable from any branch: a job that names an environment is held to
that environment's **Deployment branches and tags** policy, `mobile-release`'s
names `main` and the `mobile-v*` tags (step **1** of the owner's list below), and
GitHub refuses a job whose ref is outside that policy **before its first step
runs**, so the workflow's own conditions never get a say. A dry run is a dispatch
from `main` — or from a `mobile-v*` tag — like any other, and the first dry run of *this*
file is therefore made after its copy-in has landed on `main`, not from the
branch that carries the edit.

Because the gate reads the commit's check-runs, each job holds **`checks: read`
beside `contents: read`** — and nothing else — and the checkout is **full-depth
(`fetch-depth: 0`)**, because the gate asks whether that commit is reachable from
`origin/main`, which a shallow clone cannot answer.
`TestDocsMobileReleaseWorkflowIsStagedAndPinned` holds each job to exactly two
gate steps, to those exact conditions, to the tag path and the on-main path
inside the second one, and to both coming before anything is built or
submitted.

**The submission submits the build the run made, and the summary carries no
artifact link.** The build step captures `eas build --json` into
`$RUNNER_TEMP/mobile-build.json`, and the submission reads that build's id out of
it and passes it to `eas submit --id`. `--latest` is not used anywhere: it takes
the latest build of the profile, whoever made it, which is a different claim —
and one a second run of the workflow would silently change. The summary prints
the build's **page id** and nothing else. It deliberately does **not** print
`artifacts.buildUrl`: that link downloads a signed binary whose Info.plist
carries the bundle identifier, and a run summary in a public repository is
public. The id names a page on expo.dev that needs an Expo login, which is what
a reviewer needs and what a stranger cannot use.

**The store identity is not in this file, and cannot be.** The iOS bundle
identifier and the Android package name live in the **EAS project's own
`production` environment** (`mobile/README.md`, "Building for internal testing"),
which is where the owner set them with `eas env:set`; both `eas` commands run
through **`eas env:exec production`**, which is what loads them into the process.
That matters twice over: EAS's build worker resolves `mobile/app.config.js` with
the profile's environment, and the **local** `eas-cli` process that uploads the
build resolves the same file before it uploads anything — the state the owner's
first local submission stopped in, with `Specify ios.bundleIdentifier`. So there
is nothing to add to the repository for the identity: no secret, no variable, no
edit to `mobile/app.json` or `mobile/eas.json`.

**The identity is masked before any `eas` command runs.** `eas build` and
`eas submit` resolve the app's config locally, and a resolved config, a
credential prompt or a submit report can carry the bundle identifier into a job
log — and this repository is public. So the first step of each job that touches
`eas` reads the two values out of the EAS project's `production` environment and
hands each one to **`::add-mask::`**, the only mechanism that hides a value from
a log it would otherwise reach. The values are never echoed: each one lives in a
shell variable for the length of one loop and nowhere else, and the step prints
nothing but the mask commands. **This is the one place in the whole workflow
where the two variable names appear**, and it has to be: a mask cannot hide a
value it is not given. `TestDocsMobileReleaseWorkflowIsStagedAndPinned` holds
each name to exactly one occurrence per job and requires that occurrence to be
the argument of a `mask` call in that job's mask step. A read that fails masks
nothing and **stops the job**, before the build step. `mobile/app.config.js`
requires the identity only on EAS's own build machines, so the build does not
fail on its own when the mask is missing: it resolves the identity and prints it
into this public log. A run that cannot mask a value is therefore a run that must
not build, and the step says which variable it could not read and prints no
value.

**The one thing the owner has to check by eye, on the first dry run.** No test
can prove that a job log carries no identifier, because no test can run the job
and no `eas` command has ever been run from this repository. On the **first dry
run** — a manual dispatch with `dry_run` left checked, which submits nothing —
the owner reads the run's log and confirms that **no bundle identifier or package
name appears anywhere in it**. It is written as a step of its own below
(`### After the first dry run: read that run's log`) rather than as a number: it
is a thing to look at, not a check that has been made. If an identifier does appear, the mask step is the thing to look at
first, and the fix is in this file, which an agent cannot deliver — so it is
worth doing before the first release rather than after.

**`dry_run` stops before the submission.** The manual dispatch carries one
boolean input, `dry_run`, defaulting to **true**: a person trying the workflow
gets a build, a summary and no store upload, and dispatches again with it
unchecked to submit. A tag push carries no input, so it always submits — which is
what a release means. The step conditions read `github.event.inputs.dry_run` and
not the `inputs` context, because that context is documented for a manual
dispatch and a reusable workflow while this file also runs on a tag push.

**One switch turns either platform off, and both are on by default.** Each job
runs unless the repository variable **`MOBILE_RELEASE_DISABLED_PLATFORMS`** names
its platform:

```
ios      if: ${{ !contains(vars.MOBILE_RELEASE_DISABLED_PLATFORMS, 'ios') }}
android  if: ${{ !contains(vars.MOBILE_RELEASE_DISABLED_PLATFORMS, 'android') }}
```

An **unset** variable names neither platform, so both jobs run — that is what
"both platforms release by design" means, and it is why the switch is a skip list
rather than an enable list. It is one variable rather than two so that the owner
reads one setting instead of a pair that can disagree, and it is a repository
variable rather than a workflow edit because an agent cannot make a workflow edit
at all (GitHub refuses the push). To stop Android releasing while the Play side is
not ready — the state the checklist below describes — **[per repo]**:

```sh
# Not a secret, and it carries no value of anyone's: it names the platforms to
# skip. `ios,android` turns both off.
gh variable set MOBILE_RELEASE_DISABLED_PLATFORMS --repo "$REPO" --body android
```

`TestDocsMobileReleaseWorkflowIsStagedAndPinned` compares each job's `if:` **whole**
against exactly the line above for its platform, so a condition with a second
disjunct — a tag push, say, which would start a submission the owner turned off —
is not green here.

**While the Play side is not ready, set this before the copy-in and not after
it.** The Android job is enabled by default — an unset variable names neither
platform — so a copy-in that lands first is a workflow that can build and submit
to Play on its very first run, and the environment is a fence around where a run
may start rather than a statement that the Play side is ready. `MOBILE_RELEASE_DISABLED_PLATFORMS=android`
is the state `### Android first release` below describes, and it is step **3** of
the owner's list under `### Before it can run` for that reason.

### Before it can run: the three things the owner does first

None is in the file, and none can be: a staging file cannot create a GitHub
environment or a secret, and it cannot read a run's log. **Each step below is
labelled with where it is done** — the repository, or the owner's own Expo
account. (The Apple side needs no step of its own here: the App Store Connect key
and the signing certificate are EAS's, server-side, under the owner's own
account — the closing paragraph of this section says so.)

**The environment, the secret and — while the Play side is not ready — the
Android switch have to be done *before* the file is copied in, not after it.**
GitHub creates a missing environment the first time a job names it, and the
environment it creates that way has **no required reviewer at all** and **no
deployment branch policy either** — so the first run of a copied-in workflow
against a missing `mobile-release` would go straight through from whatever ref
started it, holding the Expo token, with nothing in between. (Since 2026-11-07
the environments that do exist have no reviewer either; the branch policy is
then the whole of what they hold a job to, which is why it has to be right.) The
Android switch is the same rule from the other side: the Android job is enabled
by default, so a copy-in made before `MOBILE_RELEASE_DISABLED_PLATFORMS=android`
is set is a file whose first run can submit to Play. The copy-in is deliberately
the last thing in this section: an environment that already exists is not
re-created, and only a job that names it can read the secret on it.

**1. [per repo] The `mobile-release` environment, and its deployment branch
policy.** This is the fence: **the environment has had no required reviewer since
2026-11-07** — the owner removed the click from it, as from
`console-release` and `website-live` — so what holds a run to a reviewed commit
is this policy, the release gate each job runs and the tag ruleset (whose
**creation** rule is the owner step `docs/release.md`, "What fences a release
now", still owes). Either in
the repository's **Settings → Environments** (create `mobile-release`, and under
**Deployment branches and tags** choose **Selected branches** with `main` and the
tag pattern `mobile-v*`), or with the API:

```sh
REPO=dimipaun/fugaro   # the repository the workflow runs in

# No `reviewers` key: this creates the environment with none, which is what it
# has had since 2026-11-07. The paragraph below says what putting one back
# takes, and why the policy has to travel in that body with it.
gh api --method PUT "repos/$REPO/environments/mobile-release" --input - <<JSON
{
  "deployment_branch_policy": {"protected_branches": false, "custom_branch_policies": true}
}
JSON

# `main`, so a manual dispatch from the default branch is allowed...
gh api --method POST "repos/$REPO/environments/mobile-release/deployment-branch-policies" \
  -f name=main
# ... and `mobile-v*`, so the app's own release tag is. Both are needed: a policy
# that named only `main` would refuse every tag, and one that named only tags
# would refuse every manual dispatch.
gh api --method POST "repos/$REPO/environments/mobile-release/deployment-branch-policies" \
  -f name='mobile-v*' -f type=tag
```

**The policy's `mobile-v*` is the app's stream, and it is not `v*`.** A `v*`
policy admits the CLI's tags and **not one tag this workflow offers**: GitHub
refuses a deployment to an environment from a ref its policy excludes, so the
environment would be unreachable on every release and the run would fail at the
job, before its first step — a gate that admits nothing rather than one that
admits too much. The policy is deliberately **wider** than the workflow's own tag
filter (`mobile-v[0-9]+.[0-9]+.[0-9]+`): the workflow is what decides which tags
start a release, and the environment's policy is a gate that has to let them
through, so `mobile-v*` covers `mobile-vtest` too and that is the point.
Tightening this line is the one edit here that can block every release rather
than admit a wrong one, so leave it as it is.

**Leave "Prevent self-review" off if you put a reviewer back.** Nothing needs it
while the environment has none, but a click restored with that setting on would
be a click the owner can never make: they are both the actor and the only
reviewer, and GitHub would refuse their own approval of their own run, so the
environment would hold every release forever. (The same note is in
`docs/website/preview-promote.md`, step 6, for the same reason.)

**And a reviewer is what one gap here still wants, or an actor guard instead.**
`mobile-release` is the only one of the three environments whose workflow someone
other than the owner can start: `website-promote.yml` carries
`if: github.actor == 'dimipaun'` on its job and `console-release.yml` has no
`workflow_dispatch` trigger at all, while this file's `workflow_dispatch` — the
dry run, and the re-submit after a store rejection — has no actor guard, so with
the reviewer gone any holder of `contents: write` can start a manual submission
from `main` and reach the environment's `EXPO_TOKEN` with it. What that buys is a
TestFlight and Play submission rather than unreviewed code — each job's dispatch
step holds the ref to `main`, or to a tag already on `origin/main` and green —
but it is a submission behind nothing except write access. `docs/release.md`,
"What fences a release now", gives the owner both steps that close it: the
reviewer back on this environment alone, which is one API call and no file change
— **that section's** environment `PUT`, not the one above it, with `<name>` as
`mobile-release` and **the `deployment_branch_policy` above carried back in the
same body**, because a `PUT` body is the whole environment and a body carrying
only `reviewers` would clear the policy this section has just set — or the same
actor guard on this file's two jobs (staged here and copied in, since
`.github/workflows/` is never edited from an agent run). Until one of the two is
done, that path rests on the repository having a single writer.

**2. [per Expo account] An Expo access token, and [per repo] the secret
`EXPO_TOKEN` holding it.** The token is created in the owner's own Expo account
(expo.dev → **Access tokens** → *Create token*), and the workflow reads it as
`secrets.EXPO_TOKEN`. **Create it as a secret on the `mobile-release`
environment**, not as a repository secret: the environment is what withholds it
from every job that does not name it, and a repository secret of the same name
would be readable by every workflow in the repository, pull-request-triggered
ones included. Either in **Settings → Environments → mobile-release → Environment
secrets → Add secret**, or:

```sh
# Run this where you can paste the token; it is never written into this
# repository and no agent has ever seen a value.
gh secret set EXPO_TOKEN --repo "$REPO" --env mobile-release
```

**3. [per repo] `MOBILE_RELEASE_DISABLED_PLATFORMS=android`, before the copy-in,
while the Play side is not ready.** The command is the `gh variable set` one under
"One switch turns either platform off" above, with why it is a repository variable
rather than a workflow edit. It is a step of its own here rather than a footnote
because of the order: the Android job is enabled by default, and the environment's
approval is not a statement about whether the Play side — the account, the app
record and the forms `### Android first release` below lists — is ready. Set it
**before** the copy-in, and clear it (`gh variable delete
MOBILE_RELEASE_DISABLED_PLATFORMS --repo "$REPO"`, or set it to `ios`) only when
that checklist is done.

**That is the whole list** of what has to be in place before it runs.
`EXPO_TOKEN` is the only secret this workflow needs,
and it is the only `secrets.` reference in the file: the App Store Connect API
key and the signing certificate are EAS's (server-side, under the owner's
account), which is why the submission needs no second credential here.
`TestDocsMobileReleaseWorkflowIsStagedAndPinned` asserts that the file names
exactly that one secret and carries no literal that could be one.

The dry run that reads a run's log (`### After the first dry run: read that run's
log` below) and the version each release has to carry (`### Every release, before
the tag: the version the app reports` below) are not among the three: one is done
after the copy-in rather than before it, and the other is done before every
release rather than once.

**Nothing is added to the repository for the store identity**, because the
identity is not here: `FUGARO_IOS_BUNDLE_ID` and `FUGARO_ANDROID_PACKAGE` stay in
the EAS project's `production` environment, where the owner set them
(`mobile/README.md`, "Building for internal testing"), and the file reads them
only through `eas env:exec production` and the mask step above. **The two names
appear in the workflow exactly once per job — as the mask step's arguments — and
nowhere else**: a value can only be masked by naming the variable it is read
from, and that is the whole of the exception. The test above holds each name to
that count, refuses a name bound in any step's `env:` or `with:`, and refuses the
file outright if a reverse-DNS-shaped value appears anywhere in it — **in either
case**, so a pasted `com.Fugaro.App` is caught exactly as `com.fugaro.app` is
(the identity's labels may be either case, `mobile/README.md`).

### To copy it in

```sh
cp docs/pending-workflows/mobile-release.yml .github/workflows/mobile-release.yml
git add .github/workflows/mobile-release.yml
git rm docs/pending-workflows/mobile-release.yml
git commit -m "mobile: build and submit the app on a release tag"
```

The `git rm` is not cleanup, it's load-bearing, for the reason it was for
`images.yml`: while a staged copy exists the tests above read **it**, so leaving
it in place would freeze them on its bytes and hide a later edit to the file that
runs. This file is new, so there is no byte-identity clause to keep it — unlike
`console-tests.yml` and `console-release.yml`, whose staged copies stay on
purpose.

**Three follow-up edits belong in that same commit.** Two are the sentences that
count and name the files still pending in this directory, and both are held to
the directory: the last section of `website/README.md` (which
`website/test/readme.mjs` reads in both directions, count and names) and **this
README's own opening line** (which
`TestConsoleLinuxStagingTellsTheOwnerWhatToCopyWhere` holds to the same
directory). The third is **this section's own Status line** — it reads
`**Status: `mobile-release.yml` is staged and pending.**` while the staged copy
exists and has to become
`**Status: `mobile-release.yml` is applied, not pending.**` with it gone, because
`TestDocsMobileReleaseStagingTellsTheOwnerWhatToCopyIn` reads that line against
the tree in both directions the way
`TestSharedTestsWorkflowStagingStateIsWhatTheReadmeSays` reads
`shared-tests.yml`'s, so copying the file in without this edit leaves the suite
red.

**What the copy-in of 2026-10-23 actually wrote.** This section used to print the
two sentences as "exact text" blocks, and by the time the file was applied those
blocks were stale: they named `console-linux.yml` and `console-release-linux.yml`,
which had been applied in the meantime and were no longer staged, and they left
out `dependabot-console.yml` and `console-release-tag.yml`, which had been staged
since. The copy-in therefore wrote both sentences from the directory listing, not
from the blocks — the rule for any later copy-in too: **read the count and the
names off `docs/pending-workflows/`, which is what both sentences are held to.**
Applying this file, together with the console's `console-release-tag.yml`
copy-in of the same day (#966), left the directory holding four pending files —
`shared-tests.yml`, `images.yml`, `console-windows.yml` and
`dependabot-console.yml` — beside the two kept by design (`console-tests.yml` and
`console-release.yml`), so this document's opening line reads "**Four files are
pending**" and names those four, and `website/README.md`'s last section reads
"`docs/pending-workflows/` now holds four pending workflows" and names the same
four.

### Every release, before the tag: the version the app reports

**The tag names the version and the app's own version lines are that number, and
the file refuses a tag that disagrees with either.** The app releases on its own
tag (`mobile-vX.Y.Z`, `docs/release.md`'s "Mobile releases"), and the version a
store shows is `expo.version` in `mobile/app.json` — the file is checked in as
`"version": "0.0.0"`, the placeholder a release replaces — while the app's *own*
record of its version is `version` in `mobile/package.json`, which
`mobile/src/app-config.test.js` pins `expo.version` to ("the config and the
manifest agree on the version"). `mobile/app.config.js` spreads that static
config, adding only the two store identities to it. So **the first step of each
job is the version rule**: it holds the tag to a strict `mobile-vX.Y.Z` shape,
takes `X.Y.Z` out of it (the one `mobile-` prefix `scripts/release-gate.sh` strips
as well), reads **both** lines with a read that fails rather than printing
nothing, and **stops the job when either differs** — before the release gate runs
and long before anything is built or submitted. A tag pushed over a `0.0.0` line
therefore builds nothing, and what a build reports is fixed at its upload: no two
of the tag, the config and the manifest can disagree without the run going red.

**The manifest is compared here because nothing else compares it.** The app's
suite asserts the config and the manifest carry the same version, and **no check
this repository runs executes that suite**: no file under `.github/workflows/`
mentions `mobile/`, so `scripts/release-gate.sh`'s required `test` is the Go
module's and the app's tests are not a check run at all. A release cut from a rule
that named only `app.json` — which is what `docs/release.md` said before this
section — would submit a build and land on `main` with that suite red behind it,
and the workflow's first step is the one place the mistake can still be caught.

That step reads the committed `mobile/app.json` and `mobile/package.json`, never a
resolved `mobile/app.config.js`, which requires the store identity only on EAS's
own build machines. It carries `if: github.ref_type == 'tag'` — a fact about the
ref rather than the event — so a manual dispatch that names a tag (`gh workflow
run --ref mobile-v0.200.0`) is held to the same comparison a pushed tag is.

**[per repo, before every release tag] Set `expo.version` in `mobile/app.json`
and `version` in `mobile/package.json` to the version being released, in one
commit on `main` before the tag.** It is the ordering the Highlights file and the
plugin bump already have (`scripts/bump-plugin-version.sh` bumps the plugin and
touches nothing under `mobile/`), and `docs/release.md`'s "Before you tag"
checklist and its "Mobile releases" section carry the same line, so a release
reads it whether the owner comes to it from this document or from the release
procedure. Two files rather than one because the app has two records of its
version and its own test holds them together; a release that sets one and not the
other is the defect the workflow's first step now refuses.

**The first mobile release is `mobile-v0.200.0`, "Falcon".** Read the lines before
you cut it: `mobile/app.json` and `mobile/package.json` both carry `0.0.0` today,
which is the placeholder rather than a version anybody released, so the release
that cuts the first tag sets both to `0.200.0` in a commit on `main` first. If the
files carry another version when you read them, **that** line is the release being
cut and the tag is `mobile-v<that line>` — the files are the authority and the tag
follows them, never the other way round. The app's releases are named after birds,
spent in order: Falcon first, then Pelican, then Robin
(`docs/releases/mobile/README.md`).

**Two checks read that version, and both now follow the app's own tag.** **C6**
(`docs/mobile/implementation-plan.md`, "the app is versioned with the CLI's tag")
is **superseded** by the owner's ruling of 2026-10-22: the app is versioned with
its own tag, which is what the step above enforces. **Check 89 step 4**
(`docs/gcp-live-checklist.md`) is the owner-run one: it reads the version the
installed app reports against the version the guard's `$TAG` names, and that is
the app's own tag. `mobile/README.md` says the same in the release's own words:
releasing this app means setting it to the version being released, and nothing
bumps it for you.

The console answers the same question the other way — `console-release.yml` stamps
each pack with `-c.extraMetadata.version=X.Y.Z` taken from the tag, which is why
`console/package.json` can stay `0.0.0`. **That way is not available here without
a change to `mobile/app.config.js`**: the app's version comes from the app's own
config, so this file cannot stamp it from the tag by itself. The rule above is
what holds the two together, and a later change that stamps the version from the
tag replaces the rule rather than adding to it.

### After the first dry run: read that run's log

**[per repo, after the first dry run] Dispatch the workflow once with `dry_run`
left checked — it builds, writes its summary and submits nothing — and then read
that run's log for the bundle identifier and the package name.** **No test can
make this check for you**: nothing here runs GitHub Actions, and no `eas` command
has ever been run from this repository, so whether `eas build` or `eas submit`
prints an identity into a job log is the kind of thing that can only be known by
looking. It is an item to do rather than a numbered check, because a number would
claim a check that has not been made. The dispatch itself has to come from `main`
or from a `mobile-v*` tag, because the `mobile-release` environment's policy names those
and GitHub refuses any other ref before the job starts. If an identifier does
appear, the mask step is what to look at first — and its fix is an edit to this
workflow, which an agent cannot deliver (GitHub refuses the push), so it is worth
doing before the first release rather than after it.

### Android first release

**The Android job is enabled; the Play side is what is not ready.** Nothing below
is a workflow change, and nothing below is a secret in this repository. **Each
step is labelled with the account or the machine it is done on, and no agent runs
any of it** — the rule every store step in this document is under (mobile plan
D120, Global Constraint 9). The order is the order: the account and the app record
come first, because the first upload cannot be made by CI at all.

**1. [per Google account] A Google Play Console developer account, and the app
created in it.** The developer account is registered by the owner in the Play
Console, and the app record is created there too — **by hand, in the console, not
by a workflow and not by `eas`**. That is the prerequisite the whole platform
hangs on: `eas submit` publishes an app's *later* releases, and a brand-new Play
app's **first** upload has to be made once through the Play Console's own UI,
because neither the Play API nor `eas submit` can create an app's first release
(`mobile/README.md`, "Building for internal testing" — the sentence that also
records how much of the Play side is unverified).

**2. [per Play Console] The forms the internal-testing track needs, by name.** A
new Play app cannot publish to the internal-testing track until the console has
what it asks for. The forms are: **Store listing** (the app name, the short and
full description, the app icon and the feature graphic, and at least two
screenshots), the **Data safety** form, the **Content rating** questionnaire, the
**Target audience and content** declarations, and — on the internal-testing track
itself — the **"any other information required for access"** field. Names only:
the answers are the owner's to give, and the one already recorded in this
repository is in `docs/mobile/play-review-access.md`, which holds the access
paragraph to paste into that last field (what "Try the demo" does, with no account
and nothing to set up first). What the other forms ask for is Google's to say and
the owner's to answer, and **nothing here has verified any of it**.

**3. [per Google Cloud, then per Play Console] A service account for `eas submit`,
with its key stored only in EAS.** In Google Cloud: create a service account,
enable the **Google Play Android Developer API**, and create a **JSON key** for
it. In the Play Console: **Users and permissions → API access**, invite that
service account's address, and give it the **Release to testing tracks**
permission. The JSON key is then stored **by the owner in the EAS project's
credentials for the Android submission and nowhere else** — not in this
repository, not in a GitHub secret, not in a file under `mobile/`, and **never
given to an agent**: `eas submit` reads it from EAS, which is why this workflow
carries no Play credential of its own. (`mobile/README.md`, "Building for internal
testing", is where the Play credential's home is recorded.)

**4. [per owner's machine] The quickest path to something installable, before any
of that.** An APK from the `preview` profile needs no Play account, no track, no
form and no service account: `preview` is an internal-distribution build that
reaches no store (`mobile/README.md`, "Building for internal testing"), and it
installs straight onto a device. The build is `eas build --platform android
--profile preview`, wrapped in `eas env:exec preview` so that the profile's own
EAS environment — where the package name lives — is loaded into that one command:

```sh
# --- as the owner, at your own terminal, in mobile/ ---
eas env:exec preview 'eas build --platform android --profile preview'
```

That command is the owner's, like every other `eas` command here: no agent has run
it and none may. It is worth doing **first**, because it answers the question the
rest of this list cannot — whether the app builds and installs on a device at all
— without touching the Play side, and it is the fastest way to have something in
hand while the console work is still outstanding.

**Until those are done, leave Android off.** The switch above is
`MOBILE_RELEASE_DISABLED_PLATFORMS=android`, and with it set the Android job is
skipped and the iOS release is unaffected — which is what the switch is for.

### Not verified

**The workflow has never run, and no `eas` command in it has ever been run from
this repository.** No Expo account, no Apple account and no store credential were
available or permitted in the run that wrote it, and no agent runs `eas build`,
`eas submit` or touches a signing key or a store credential (the mobile plan's
Global Constraint 9, D120). Check 89 (`docs/gcp-live-checklist.md`) is the
owner-run check for the store path, and it is **NOT RUN**.

What *is* asserted offline, by `TestDocsMobileReleaseWorkflowIsStagedAndPinned`,
is the file's text: its two triggers and the absence of any third, on the app's
own tag pattern `mobile-v[0-9]+.[0-9]+.[0-9]+`; **the version rule as each job's
first step** — exactly `if: github.ref_type == 'tag'`, the strict
`mobile-vX.Y.Z` shape, the version taken from the tag, and `expo.version` read out
of `mobile/app.json` **and** `version` out of `mobile/package.json`, each refusal
a block that stops the job — and the tag's version compared with **both** of the
app's version lines, before the gate below it; the gate being the
same `scripts/release-gate.sh` every other publishing workflow runs, which takes
the app's tag under its one `mobile-` prefix; `contents: read` at the top and
`{contents: read, checks: read}` on each job — the second being what the release
gate's check-runs read needs — with no other scope and no job-level
`env:`; the **release gate** as each job's step after the version rule, carrying
exactly
`if: github.event_name == 'push'`, and the **second gate step** a manual
dispatch that would submit runs, carrying exactly
`if: github.event_name == 'workflow_dispatch' && github.event.inputs.dry_run != 'true'`,
routing a dispatched tag through `scripts/release-gate.sh` and a dispatched
branch through `git merge-base --is-ancestor "$GITHUB_SHA" origin/main`, and
stopping the job when that check fails — with `fetch-depth: 0` on the checkout
they depend on; the `mobile-release` environment
on both jobs; the single
`secrets.EXPO_TOKEN` reference — bound in the `env:` of the steps that run an
`eas` command and on no other step, with no job-level `env:` at all — and no
secret-shaped literal; every `uses:` a full 40-hex SHA with its `# vX.Y.Z`, and
the one install, `eas-cli@25.3.0`, pinned by version rather than floating; the
`concurrency` group and `cancel-in-progress: false`; the `dry_run` input and the
step conditions that read it, **each compared whole** (`${{ github.event.inputs.dry_run != 'true' }}`
on both submissions, its exact complement on the notice, and the dispatch gate's
`github.event_name == 'workflow_dispatch' && github.event.inputs.dry_run != 'true'`), so a condition with
a second disjunct — a tag push, say, which would submit on a dispatch that asked
for a dry run — is not green here; each job's `if:` compared whole against
`${{ !contains(vars.MOBILE_RELEASE_DISABLED_PLATFORMS, '<platform>') }}`, so the
switch is that one variable by name and no second disjunct can start a submission
the owner turned off; both platforms' `eas` commands under `eas env:exec
production` and carrying `--non-interactive`; the build step's `--wait` and
`--json`; the summary step writing to `$GITHUB_STEP_SUMMARY` and carrying the
build's **id**; that no step runs `--latest` or `eas build:list` or reads
`artifacts.buildUrl`; the mask step in each job, before the first `eas` command
that resolves the app's config, naming both identity variables — each of which
appears **exactly once per job and nowhere else** in the file — reading each one
non-interactively into a shell variable and stopping the job on a read that fails
or comes back empty rather than masking nothing and carrying on; that the
submission checks the build's id is **UUID-shaped** before pasting it into the
submit command; and that no
reverse-DNS-shaped value appears anywhere in it, **in either case** — the scan
is case-insensitive on purpose, because a lowercase-only one would pass a pasted
`com.Fugaro.App`, which is the accident it exists to catch. (A handful of
dotted names the file is allowed to carry are listed explicitly — `engines.node`,
`submit.internal.android.track`, `android.buildType`, `artifacts.buildUrl`,
`Info.plist`, and `expo.version`, the app's version line the version rule reads and
the one dotted name it adds — plus the `github.` event-payload namespace the
conditions read.
Each is a field or file name, never a value.)

**What none of that can tell the owner is what a log looks like.** The mask step
is asserted to exist, to run before the first `eas` command and to name both
variables; that `::add-mask::` actually keeps an identity out of `eas`'s output
is a fact about `eas-cli` and GitHub Actions, and the only instrument for it is a
person reading the first dry run's log (`### After the first dry run: read that
run's log` above). That gap is what that section is for, and it is why the read
is an item to do rather than a check this paragraph can make.

**`eas-cli` is pinned to one exact version, and it is the only install in the
file.** `npm install --global eas-cli@25.3.0` — **25.3.0** was the version the
npm registry's `latest` tag pointed at on 2026-10-21, checked with
`npm view eas-cli version` against the registry itself rather than a page that
quotes it. The earlier version of this file installed it unpinned, and the reason
written here for that was wrong: `eas-cli` is not a dependency of the app and
does not have to become one (`mobile/package.json` declares none, and this is a
global install on the runner), so a lockfile entry was never the price of the
pin. The price is that a pin is a version someone has to raise — raising it is a
deliberate edit to this file, checked the same way (read the registry's `latest`,
write the version, and the test names both if they disagree). Every other pin in
the file is a commit SHA with its version beside it; this one is a version, and
it is the only pin that is not a commit.

## `dependabot-console.yml`

**Status: `dependabot-console.yml` is applied, not pending.** Copied over `.github/dependabot.yml` and its staged copy removed on **2026-10-23**, on the owner's approval of that date; what follows is the record. Staged on
**2026-10-23** on the owner's ruling of **2026-10-22**, which answers open item 5 of
`docs/desktop-console/implementation-plan.md`: *stage the file, with the copy-in
step, and let the owner apply it.*

**It is not a workflow, and its name is not its target.** The file is the WHOLE
of `.github/dependabot.yml` as it should read once the console is watched — the
`github-actions` entry that runs today, unchanged, plus one `npm` entry — so its
copy-in is a `cp` **over `.github/dependabot.yml`**, and nothing is ever written
to a path called `dependabot-console.yml`. It is staged here for one reason, and
it is the owner's rather than this repository's: `.github/dependabot.yml` is
**not** under `.github/workflows/`, so an agent run *may* write it — which is
exactly what the plan's open item 5 reserved ("this plan deliberately does not:
it belongs with Task 1.0's pins, and the owner may prefer to keep Dependabot's
scope where it is rather than have a weekly PR stream behind an approval gate").
The ruling takes the scope extension and keeps the decision: this directory is
where the owner reads it, and the copy-in is theirs to make.

**What the added entry is.**

- `package-ecosystem: npm`, `directory: /console`, weekly. The console's
  `package.json` pins every dependency to an EXACT version and
  `test/unit/pinning.test.ts` enforces that (design section 5.2), so a
  Dependabot pull request is an exact-to-exact bump a reviewer can read.
- **Grouped**: `groups.console` with `patterns: ['*']` and
  `update-types: [minor, patch]`, so a week's minor and patch bumps arrive as
  **one** pull request rather than one per dependency — the difference between a
  review and a stream of approvals.
- **A major is deliberately outside the group**, so it arrives on its own: the
  Electron major is the one the console's own toolchain task makes on purpose,
  and Electron's binary is not an ordinary npm dependency at all (design section
  5.2 — `console/package.json` pins all three platforms' download checksums, so
  an Electron bump is a kind of change that has to be looked at rather than
  merged with a patch bump to a type definition).
- The `github-actions` entry is left alone, byte for byte: `images/cloudbuild_test.go`
  asserts this file has a weekly `github-actions` update, and that assertion must
  hold in the tree the copy-in leaves — where the staged file's content *is*
  `.github/dependabot.yml`.

**Copy it in:**

```sh
cp docs/pending-workflows/dependabot-console.yml .github/dependabot.yml
git rm docs/pending-workflows/dependabot-console.yml
git commit -m "dependabot: watch console/ (desktop-console plan, open item 5)"
```

The `git rm` is load-bearing rather than cleanup: while the staged file exists,
`TestDependabotConsoleStagingIsPinned` reads IT, so leaving it in place would
freeze that test on its bytes and hide a later edit of the file that runs.

**The same commit has to update three sentences, and they are not prose only.**
Two of them count what this directory holds, because both are held to the
directory rather than to a remembered count: this document's opening line
(`TestConsoleLinuxStagingTellsTheOwnerWhatToCopyWhere` reads it, and
`website/test/readme.mjs` reads the site's), and the site's own paragraph, which
`website/test/readme.mjs` checks in both directions — the count and the set of
names, with `docs/pending-workflows/` scanned page-wide, so every backticked
mention has to move with it.

The third is **this section's own opening line**, and it is the one a reader of
the copy-in instructions would otherwise miss: `TestDependabotConsoleStagingIsPinned`
reads it against the tree — the way
`TestSharedTestsWorkflowStagingStateIsWhatTheReadmeSays` reads
`shared-tests.yml`'s — so the copy-in changes it to

```md
**Status: `dependabot-console.yml` is applied, not pending.**
```

A section that kept opening with "staged and pending" after the file was copied
in would be describing a staged copy that is not there, and the test is red
rather than silent about it.

The opening line's exact text for the state the copy-in leaves — **four** files
pending, this one gone — is:

```md
**Four files are pending: `shared-tests.yml`** (the shared package's test job, mobile plan Task P4.3; see `## shared-tests.yml` below), **`images.yml`** (the credentials service's image leg, credentials-service plan Task C1.14; see `## images.yml` below), **`console-windows.yml`** (the console's Windows installer pack, 2026-10-20 — a release-time job, not a pull-request check; see `## console-windows.yml` below) **and `mobile-release.yml`** (the mobile app's build and store submissions, 2026-10-20; see `## mobile-release.yml` below).
```

The site's paragraph needs the word `four` and the same four names, with the
name `docs/pending-workflows/dependabot-console.yml` removed from it — and from
**every** backticked mention on that page, because `website/test/readme.mjs`
flattens the whole document before it reads the set.

**What the copy-in of 2026-10-23 actually wrote.** The block above was stale by
then: it names `mobile-release.yml`, which had been applied in the meantime. The
copy-in wrote both sentences from the directory listing instead — `shared-tests.yml`,
`images.yml` and `console-windows.yml` — so this document's opening line reads
"**Three files are pending**" and `website/README.md` reads
"`docs/pending-workflows/` now holds three pending workflows". It also dropped the
staging-only header from the top of the file that runs, keeping the comments
that say what the console's entry is.

**What is verified about it, and what is not.** `TestDependabotConsoleStagingIsPinned`
(`internal/cli/docs_dependabot_console_test.go`) pins the staged file's content
(the two entries, the weekly schedule of each, the directory `/console`, the
group and its two update types, and that the `github-actions` entry is the one
that runs today), pins the copy-in command and the section that carries it —
including this section's own opening line, which the copy-in rewrites — and
pins the staging state in both directions: while the staged copy is here,
`.github/dependabot.yml` must NOT yet carry the console entry; once the copy-in
has removed it, the file that runs must.
`TestDependabotConsoleStagingStateIsReadableInEveryState`, in the same file, runs
those rules against **both** states with fixtures, because the state the copy-in
leaves is one no agent-run tree is ever in, and against five single-rule
breakages — so the half of the check that the copy-in is the first to exercise
is exercised here instead. **The steps above were walked in this tree** — the
`cp` over `.github/dependabot.yml`, the `git rm`, and the three sentences — and
`internal/cli` and `website/test/readme.mjs` were green with the staged copy
gone and the console entry in the file that runs. **What no test can verify is what
Dependabot does with the file**: it is GitHub's service, it is not run from CI,
and nothing in this repository observes the pull requests it opens or refuses to
open. The file is pinned as the text the owner applies, and the acceptance is
that the service reads it.

## `website-preview.yml` and `website-promote.yml`

**Status: `website-preview.yml` is staged and pending (2026-11-14, the F40 gate,
portal plan P9.2); `website-promote.yml` is applied, not pending.** The two were
staged together by the run that wrote the website's deploy path (website plan
Task W2.1, D91, D109, F14), the owner copied both into `.github/workflows/`, and
both run today. `website-preview.yml` is staged again with **one change**: its
deploy job's `firebase.json` vetting also refuses a Hosting `.hosting.site` or
`.hosting.target`. The portal has a Firebase configuration and a Hosting site of
its own (`ee/portal/firebase.json`, `fugaro-portal`, F40), and a site or a
target is a destination the CLI resolves from the file rather than from the
command line — so a build carrying the portal's configuration (a copy of it, a
merge, a ref that moved it to the root) would publish the SPA's bytes onto the
website's domain, or the website's onto the portal's, with nothing on the
command line to see it on. The public dir and the lifecycle hooks are checked
for the same reason and stay checked.

The staged file is the running one plus that change and its own header, so a
copy-in keeps every other property the checker below holds it to. It carries its
copy-in in its own header as well, because a reader who opens the file rather
than this README is the likelier one:

```sh
cp docs/pending-workflows/website-preview.yml .github/workflows/website-preview.yml
git rm docs/pending-workflows/website-preview.yml
git commit -m "ci: the preview workflow refuses a firebase.json naming a site (F40)"
```

While that staged copy exists it is the file
`internal/cli/docs_website_deploy_test.go` reads, and the two files are
deliberately **not** byte-identical — the staged one is the change. So the
copy-in's `git rm` is what makes the real file the file under test, and a
copy-in that left the staged copy behind would leave the checks reading a file
that is no longer the one that runs.

**The two sentences that copy-in writes**, for the order in which this file is
applied first and `portal-tests.yml` is still staged: the first goes in this
document's opening line, in place of the one naming `website-preview.yml`, and
the second replaces the sentence at the end of `website/README.md` that counts
the same files. `## portal-tests.yml` above carries the pair for the other
order.

```text
**One file is pending: `portal-tests.yml` (the portal's own tests: the SPA's vitest suite, the key service's Go suite with the deploy script's own test, and the document store's Firestore suite against the emulator).**
```

```text
`docs/pending-workflows/` now holds one pending workflow, `docs/pending-workflows/portal-tests.yml`.
```

Two **new** workflows, both `workflow_dispatch`-only, staged by the run that
wrote the website's deploy path (website plan Task W2.1, D91, D109, F14). They
replace nothing: `.github/workflows/` holds `ci.yml`, `images.yml` and
`release.yml` today, and neither staged file touches the release train.

- **`website-preview.yml`** builds a chosen ref (`ref`, default `main`) and
  runs the site's own gate (`npm run check` in `website/`: the Astro build plus
  every `website/test/*.mjs`) in a `build` job that holds **no** `id-token`
  scope, then a separate `deploy` job takes the build as an artifact, refuses a
  `firebase.json` with a lifecycle hook or a `public` dir other than
  `website/dist`, authenticates, and deploys the result to a **preview channel**
  of the website's own Firebase project with `firebase hosting:channel:deploy
  --expires 7d --json`. It writes the channel, the URL, the ref and the commit
  into the job summary, because the URL is the run's whole output. The live
  channel is never touched. **A preview is public**: anyone with the URL can
  read it.
- **`website-promote.yml`** copies an existing preview channel's current
  version onto the live channel with `firebase hosting:clone` — the bytes the
  owner already looked at, rebuilt nowhere — and it is the owner's alone to
  dispatch, twice over: the job carries `environment: website-live` (whose
  `main`-only deployment branch policy and repository variables live on it, and
  which — **since 2026-11-07 — requires no reviewer**: the owner removed that
  click, so it is no longer one of the locks) and its `if:` refuses any actor
  but the owner, so a dispatch by anyone else runs nothing at all. A second step
  checks the actor again, so a later edit that lost the `if:` still stops rather
  than promoting.

**Neither file holds a credential, and neither reads a secret.** Authentication
to Google is Workload Identity Federation (`google-github-actions/auth`, pinned
by SHA): the run's own OIDC token is exchanged for a short-lived access token
for a deployer service account that holds only Firebase Hosting roles on the
site's project. No service account key, no key file, no `FIREBASE_TOKEN`, no
`secrets.` reference at all — the three values both files read
(`FIREBASE_PROJECT_ID`, `GCP_WORKLOAD_IDENTITY_PROVIDER`,
`GCP_DEPLOYER_SERVICE_ACCOUNT`) are repository **variables**, which are
identifiers rather than credentials. **No Firebase project id is committed by
either file**: the project is named on the firebase CLI's command line from the
variable, exactly as `scripts/deploy-website.sh` names it from its own
`--project` argument, and there is no `.firebaserc`.

**The channel-name pattern is the script's, character for character.**
`^[A-Za-z0-9][A-Za-z0-9_-]{0,62}$`, the pattern
`scripts/deploy-website.sh` validates `--channel` against, is written into each
workflow's validation step and read back out of both files by
`internal/cli/docs_website_deploy_test.go`, which fails if the two ever drift.

`internal/cli/docs_website_deploy_test.go` is the static check these two files
have: it parses each staged YAML (the fields GitHub executes, not strings in
comments) and requires `workflow_dispatch` to be the **only** trigger, no
`pull_request_target` anywhere, every `uses:` pinned to a full commit SHA with
its version comment, an explicit least-privilege `permissions:` block on the
workflow and on every job, `id-token: write` only on the job that
authenticates (never on the preview's `build` job, which also may not share a
job with the auth step), no `${{ }}` expression inside any `run:` script, the
environment and the owner guard on the promote
job, the channel pattern above, the preview URL written to
`$GITHUB_STEP_SUMMARY`, and **no key-file credential** — no `credentials_json`,
no token flag, and no `secrets.` reference — in any of them. A companion test
feeds that checker a planted weakening per rule and requires each to be
reported, so no check can rot unnoticed. A second test holds
`docs/website/preview-promote.md`'s WIF provider condition to this repository
(name and id), `refs/heads/main` and `workflow_dispatch`, and refuses a key.

**The owner's one-time setup is `docs/website/preview-promote.md`**, and it is
the owner's alone: the WIF pool and provider, the deployer service account and
its roles, the `website-live` environment (with its `main`-only deployment
branch policy, and with no reviewer since 2026-11-07) and the three repository
variables.
No agent creates any of it and no agent runs any of its commands. Until it is
done, both workflows stop at their first validation step with a message naming
the missing variable.

### Not verified

Neither file has ever run in GitHub Actions. No deploy, no `firebase` command
and no Google API call of any kind were made by the run that staged them: what
is verified is their YAML shape, through the Go test named above, and that
`actionlint` (if present) parses them.

Two things the run that staged them *did* check, short of running anything:
the two global CLI options both workflows rely on (`-P, --project` and
`-j, --json`) exist in the pinned firebase-tools v15.19.0, and the shapes read
back out of that version's own source — `hosting:channel:deploy --json` prints
`{"status": "success", "result": …}` with `result` keyed by the site id and
carrying `url` (the summary step's `to_entries[0].value.url`), and
`hosting:clone` refuses a source channel the project has not got, and one with
no version on it, with its own message. What remains unexercised is everything
that needs a live project: that firebase-tools authenticates from the
credential file google-github-actions/auth writes (a WIF `external_account`,
not a key) — and that `roles/firebasehosting.admin` alone is enough for a
deploy, which is the narrowest predefined Firebase Hosting role (the role list
has exactly two: `firebasehosting.admin` and `firebasehosting.viewer`); a
permission error naming another API points at the two add-on roles
`docs/website/preview-promote.md` lists. The copy-in is the owner's, and the
first real run is what settles those.

## `images.yml` — staged again: the nightly stops republishing an unchanged base

**Status: staged and pending (2026-11-05, issue #1745).** The staged file is the
running `.github/workflows/images.yml` **plus one step and one `if`**, so the copy-in
diff is those two hunks and nothing else. The running file holds neither. A Fugaro run
may not write `.github/workflows/**` — GitHub refuses the push — so the change is here
for the owner to copy in; `## `images.yml`` below is the record of the *previous*
staging (the credentials service's image leg, plan task C1.14), which is applied, and
this one leaves every job, pin and secret of it alone.

**What it is for.** The nightly (the `images.yml` `schedule`, which builds the latest
release tag's tree, not `main`) pushes what it builds under that release's own tags:
`:$VERSION-$arch`, `:$VERSION`, and `:$MAJOR` when the release was a major. Two builds
of the same tree used to differ by the clock — the byproducts of an install, the Node
compile cache, a timestamped export — so every quiet night moved `:$VERSION` onto a
rebuild whose only difference was when it ran, and with it the tags `fugaro update` and
every installation resolve. The first half of #1745 made that build byte-for-byte
reproducible for identical inputs (the base `Dockerfile`, `images/base/byproducts.sh`
and `images/build-base.sh`'s `SOURCE_DATE_EPOCH` plus `rewrite-timestamp=true`);
this is the second half, the republish itself.

**What the step decides, and in what order.** A new step in `publish-base`,
`Is the base already published?` (id `unchanged`), runs **before** the step that
pushes, `if: github.event_name != 'push'`. For each of `amd64` and `arm64` it asks the
cheap question first: `docker buildx imagetools inspect --raw $repo:$VERSION-$arch`
against `docker image inspect --format '{{.Id}}' fugaro-base:ci` (the config digest of
what this run just built) — one registry read, **no pull** when they agree. When they
disagree it pulls the published image and compares what the image *is*, read with
`docker create` and `docker cp` so the other architecture is readable on this runner
without starting a container: `/etc/fugaro/base.json` (the pins the build says it used),
`/usr/local/bin/fugaro` (the tree's own binary — `Version` and `Commit` are linked into
it, so another tree cannot answer "same") and the sorted `Package:`/`Version:` pairs of
dpkg's status. **Both** architectures agreeing is a skip; a tag that is not there, a
different pins file, a different binary, or one architecture changed and the other not
all publish both.

**A skip leaves every tag where it is**, because nothing is pushed: the index step
(`id: index`) is gated `if: github.event_name == 'push' || steps.unchanged.outputs.unchanged != 'true'`
and writes `unchanged=true` to the run summary. `verify-public` still runs afterwards
and pulls back the tags the release names, so the check is unaffected and its pull-back
is what proves they still resolve. **A tag push never skips** — the decision step's own
`if` is `github.event_name != 'push'` — because the `sign` and `-pinned` steps after the
push need the digest the index step reports, and a re-run of a release must publish,
sign and re-pin whatever the registry says rather than conclude it has nothing to do.
Nothing else moves: the digest is still read only from `imagetools create
--metadata-file`, `sign`/`verify`/`pinned` still run only on a push, and `version`'s
version picking, `verify-public`'s pull-back loop, the runners, the artifacts and the
credentials job are untouched.

**The two sentences this copy-in rewrites**, because both name the files this
directory holds and both are held to the directory — the first by the Go test family's
`pendingWorkflows` (through `TestConsoleLinuxStagingTellsTheOwnerWhatToCopyWhere`), the
second by `website/test/readme.mjs`, which reads the whole flattened page. Staging this
file is what made them say "two"; with the staged copy gone, the directory holds
`console-windows.yml` alone again.

This directory's opening line, which stops at the end of its last sentence (the
"**Two other files stay staged here by design**" sentence after it does not move):

```
**One file is pending: `console-windows.yml`** (the console's Windows
installer pack, 2026-10-20 — a release-time job, not a pull-request check; see
`## console-windows.yml` below).
```

And the last paragraph of `website/README.md`, whose first sentence goes back to what it
said before this file was staged — and whose "**Neither** is this site's" goes back to
its "**It is not** this site's":

```
`docs/pending-workflows/` now holds one pending workflow,
`docs/pending-workflows/console-windows.yml` — the console's Windows
installer pack, which runs at release time only rather than on a pull request, and is copied in
only after the packer and the unit suite can pass on a Windows runner.
```

**To copy it in**, from the repository root, in one commit:

```sh
cp docs/pending-workflows/images.yml .github/workflows/images.yml
git rm docs/pending-workflows/images.yml
git add -A
git commit -m "images: a nightly leaves an unchanged base where it is (issue #1745)"
```

The `git rm` is load-bearing, as it is for every other file here: while the staged copy
exists, `images/base_workflow_test.go`'s `readWorkflow` reads *it*, so leaving it in
place would freeze the signing chain's checks on its bytes and hide a later edit — or a
deletion — of the file that runs. Nothing else goes in that commit; in particular
`docs/release.md`'s `## What a tag does` is unchanged by this staging (the images, the
smoke tests and the `-pinned` tag are all the same), and the only other edits the
copy-in needs are the two sentences above.

**What is pinned, and what is not.** `images/base_publish_skip_test.go` holds this half
of the change in two ways: it reads the workflow (the decision step must exist, run
before the push it gates, run on everything but a tag push, hand its answer on through
`$GITHUB_OUTPUT`, read all three files with `docker create`, and never push; the index
step must read that answer and never be skippable on a push) and it runs the step's own
shell against a docker CLI stub over the six states the nightly can be in — the published
tags already naming this build, another clock with the same pins and packages, another
tree's base, one architecture changed, one arch agreeing by digest while the other agrees
by content, and nothing published under the tag yet. **Not verified:** the step has never
run against a real registry or against a real arm64 image, so what is checked offline is
the decision on stubbed answers, not the three docker commands themselves.

## `images.yml`

**Status: `images.yml` is applied, not pending.** It was copied into
`.github/workflows/images.yml` and its staged copy removed on 2026-10-30, on the
owner's approval; what follows is the record. Before that copy,
`.github/workflows/images.yml` held the two earlier changes (the 0.7.0 hard cut
`838e0b0` and the signing change `6b57ba9`, whose own record follows this
section) and did **not** hold this one: the staged file here is that file plus the credentials service's
image leg and ee-reorg task E1.4's `ee/**` pull-request path filter, and the
`## `images.yml` — applied in `6b57ba9`` section below is the record of the
change before this one, not of this one. The copy-in is the
owner's — a Fugaro run may not write `.github/workflows/**` (GitHub rejects the
push) — and the one command is in **`images.yml`'s own copy-in steps** above.

**What the change is.** The credentials service's image (credentials-service
plan, task **C1.14**, `images/credentials/Dockerfile`) is built and checked by
CI the way the history job's image is, published with the others on a release
tag, and — unlike history — **signed and pinned the way the base is**, because
something verifies it: `fugaro update`'s credentials stage resolves
`fugaro-credentials:<version>-pinned`, verifies the cosign signature and only
then writes the digest it names into the service's Terraform variable
(`internal/cli/init_credentials.go`, task C1.20; `internal/infra/tf` refuses a
tag at plan time), and its own rig publishes exactly that `-pinned` tag.
Nothing outside the hunks below changes: the triggers, the `version` job's
version-picking, the `fugaro-base` and `docker-tests` jobs, every *step* of
`publish` and `publish-base`, and `publish`'s own `needs: [version, history]`
and `matrix.base: [history]` lines are all carried over byte for byte. Two
*comments* are not, and each is a hunk of its own below: a comment naming the
jobs that hold `packages: write` and `id-token: write` is part of the trust
boundary it describes, so both copies of it would otherwise be wrong. The diff
against the committed file is seven things:

- **The pull-request `paths:` filter gains `ee/**`** (ee-reorg task **E1.4**,
  D524): the base and history images build the tagged binary, so a change under
  `ee/` changes what those two images contain and has to rebuild them. Without
  it a pull request that edits `ee/` alone leaves both images as they were,
  which is a stale image published from a release tag rather than a failed
  check. The nightly and manual runs are unaffected: they build the latest
  release tag's tree whatever the filter says.

- **`version`'s "Which images this tree builds" list gains `credentials`:**
  `for k in history base credentials;`, plus six added comment lines above the
  loop (a bare `#` and five lines of prose) recording why a tag whose tree
  predates the image skips that leg. The list is
  the one place an image is registered, and every step of every build leg is
  gated on it, so a tag whose tree predates `images/credentials/Dockerfile`
  (any release before this one) skips that leg instead of failing every nightly.
- **A `credentials` job**, on the `history` job's shape: checkout, the resolved
  tag on a nightly or dispatch run, `images/build-base.sh credentials
  fugaro-credentials:ci`, `images/smoke-credentials.sh`, `images/size-budget.sh`,
  `images/scan.sh --secrets` and (off pull requests) `images/scan.sh`, then the
  image saved and uploaded as the `fugaro-credentials-image` artifact. It is
  the `fugaro-base` job's shape for the scans rather than `history`'s: **the
  secret scan runs on every run**, not only off pull requests — this image is
  the one process that holds model credentials, so a secret that leaked into a
  layer has to fail the pull request that added it, not the release that ships
  it — and the vulnerability scan is off pull requests, exactly as it is for
  the base. There is no multi-arch leg:
  the service's revision is linux/amd64, which is what `build-base.sh` builds
  by default. Nothing in the job passes the service's three variables
  (`FUGARO_PROJECT`, `FUGARO_GCP_PROJECT`, `FUGARO_REGION`): the Cloud Run
  service gets them from the installation module (`credentials.tf`) and the
  image's `credentials serve` refuses to start without them.
  `images/smoke-credentials.sh` asserts exactly that in the built image, and
  that the image carries no credential-shaped environment of its own.
- **`publish-base`'s header comment names three jobs, not two:** its closing
  two lines said "this job and publish are the only ones with packages: write;
  id-token: write is here alone"; they now say that `publish-base`, `publish`
  and `publish-credentials` are the only ones with `packages: write` and that
  `id-token: write` is on `publish-base` and `publish-credentials` alone. The
  sentence is the written form of what `TestOnlyPublishJobsHoldPackagesWrite`
  and `signingProblems`' id-token check assert, so leaving it stale would have
  made the file disagree with its own guard.
- **A `publish-credentials` job**, `publish-base`'s chain for a
  single-architecture image: load the artifact, push `<version>` (and
  `<major>` when that tag moves), take the digest **from the push's own
  answer** rather than from a tag, sign exactly that digest with this
  workflow's keyless identity on a tag push, verify the signature against
  this workflow on a `push` event and this repository, and only then write
  `<version>-pinned` at the signed digest — by re-pushing the manifest the job
  already signed, then reading the tag back and failing if it resolves
  anywhere else. It is a separate job rather than a leg of `publish` because
  signing needs `id-token: write`, and that belongs on the jobs that sign and
  on no other: `publish` keeps only `packages: write`.
  **Why this image is signed when history's is not:** the `-pinned` tag is
  what the credentials stage resolves and the digest it names is what the
  service's Terraform variable is set to, so a tag-only publish would leave
  that stage with nothing it may pin. The service runs as the account that
  reads every model credential in the bundle, while every operator of the
  project holds `roles/artifactregistry.writer` on the registry the image
  comes from, so a mutable tag would let an operator choose the code that
  account runs. The chain itself is `publish-base`'s, from the review that
  produced it (`docs/retire-image-mirror/implementation-plan.md`, Task 1, PR
  #377); what is new is that a second job carries it.
- **`publish`'s header comment says why it is not the one publishing this
  image:** it said "this job and publish-base are the only ones that need
  packages: write, and neither ever runs on pull_request"; it now names
  `publish-credentials` too and says the base and the credentials service
  publish through the two jobs above *because those two are signed*. Its
  `needs:` and `matrix.base:` lines are **not** part of the change: they
  already read `[version, history]` and `[history]` in the committed file,
  because the 0.7.0 cut (`838e0b0`) had already removed the base from this
  job's matrix — the credentials image is a job that never joins it rather
  than an image leaving it.
- **`verify-public` pull-checks it:** `for img in history credentials; do`, so
  the published image is pulled back with no login, and the job now waits on
  `publish-credentials`, gating on it exactly as it gates on `publish-base` —
  a skipped `publish-credentials` is fine only when the tree holds no
  credentials image, so a failed or skipped one cannot leave the image
  unverified. A brand-new ghcr.io package is private until its owner makes it
  public once by hand (`docs/release.md`), and this job is what fails the
  release instead of shipping an image nobody can pull. **The owner's one-time
  step for a new package applies here:** after the first release that
  publishes it, `fugaro-credentials` has to be made public by hand, or this
  job fails the next release and every one after it.

**Also in the staged file: the `publish-base` fix that v0.11.5 needs.** The
v0.11.4 tag's `publish-base` failed twice (run 40234606942) and
`fugaro-base:0.11.4` was never published, because `ubuntu-latest` became
ubuntu-26.04 between the v0.11.3 and v0.11.4 runs. That image's docker uses the
containerd image store: the amd64 build saved an index with a provenance
attestation (pushed as `0.11.4-amd64`, an OCI index), and after the push
`docker image inspect --format '{{index .RepoDigests 0}}'` returned the loaded
local name `fugaro-base@sha256:...` before the `ghcr.io/dimipaun/fugaro-base@`
one, so `docker buildx imagetools create` asked Docker Hub for
`docker.io/library/fugaro-base` and was refused with `insufficient_scope`. The
fix is four hunks: the amd64 build leg and `publish-base` run on `ubuntu-24.04`
instead of `ubuntu-latest`, the base build sets
`BUILDX_NO_DEFAULT_ATTESTATIONS=1` so each architecture is one plain manifest,
and `publish-base` takes the digest listed under `ghcr.io/dimipaun/fugaro-base@`
rather than the first one. **The fix alone, without the credentials leg, is
`docs/pending-workflows/images-publish-base-fix.patch`**, a patch against the
running file; it must be on `main` before the 0.11.5 version-bump merge commit,
so that the tagged tree carries it:

```sh
git apply docs/pending-workflows/images-publish-base-fix.patch
git rm docs/pending-workflows/images-publish-base-fix.patch
git add .github/workflows/images.yml
git commit -m "images: publish-base on pinned ubuntu-24.04 runners"
```

Copying the whole staged file in (above) also carries the fix, and then the
patch is removed with it. `images/base_workflow_test.go` reads the staged file
while it exists and asserts the pinned runners, so the running file is checked
only after that copy-in.

**What the copy-in has to leave true.** After the copy and the `git rm`, the
real `.github/workflows/images.yml` is what `images/base_workflow_test.go`'s
`readWorkflow` reads, and it must hold the base jobs *and* the credentials
leg: `TestImagesWorkflowBuildsTheBaseAndHistory` (the `credentials` and
`publish-credentials` jobs exist),
`TestImagesWorkflowPublishesAndVerifiesEveryImage` (publish's matrix is
`[history]`, `publish-credentials` waits for the credentials build and is
gated on the publish/kinds conditions, both images are built and
smoke-tested, the size budget and the secret scan are run, `verify-public`
names both and waits on both publish jobs),
`TestOnlyPublishJobsHoldPackagesWrite` (the `credentials` job holds no
`packages: write`, and `publish-credentials` does),
`TestPublishBaseSignsByOCIDigestOnPushOnly` and
`TestCredentialsPublishSignsByDigestOnPushOnly` (`id-token: write` is on
those two jobs and no others, and both chains sign by digest on a tag push
and write their `-pinned` tag last), and their mutation tests are the checks
that fail if a copy dropped the change. They are the same checks that read
the staged file today, so a copy that is faithful changes nothing about them.

**One thing this staging does not do, and the owner should know before
releasing.** The workflow publishes the image; it does not make the service
run it. Turning the service on is `fugaro update`'s opt-in
(`credentials_service`, installation plan task C1.20), and the digest it pins
is read back through the ghcr proxy from the published image — so the first
release that carries this leg is the release a service can be pointed at. The
Terraform side of that (C1.18) is a separate, also owner-run, change.

## `images.yml` — applied in `6b57ba9`; what follows is the record

**Not pending: this change landed.** It was copied into
`.github/workflows/images.yml` and the staged file removed in `6b57ba9`
("Update workflow rules", #385), so what this section describes is what the
repository runs today, and the Go tests named below read the real file on its
own. The section is kept as the record of *what* that change was and *why* —
its tense corrected only where the change has since landed, and left as written
where it describes the file's shape, which has not changed. A future change to
`images.yml` would replace it with a new one, the way it replaced the sections
before it.

It replaced `.github/workflows/images.yml` with the same file plus Task 1 of
`docs/retire-image-mirror/implementation-plan.md`: `publish-base` also began to
publish a nightly-immune `<version>-pinned` tag and to **sign the pushed
base image by its OCI digest with cosign (keyless)**. The committed file
already carried the real `fugaro-base`/`publish-base` jobs (commit
`356f7b1`) and the 0.7.0 cut that deleted the legacy per-kind `base` job
(commit `838e0b0`), so that diff was small and touched `publish-base` alone.
Everything else in the file — the triggers, `version`, `history`,
`fugaro-base`, `publish`, `verify-public`, `docker-tests` — was carried over
verbatim, comments included. Diff summary against the committed file:

- **`publish-base`'s `permissions` gain `id-token: write`,** alongside the
  existing `contents: read` and `packages: write`. It is needed for exactly
  one thing: the keyless signing step's OIDC request to Fulcio (the
  certificate GitHub's own OIDC issuer vouches for). The `-pinned` tag push
  itself is an ordinary registry write and needs only the `packages: write`
  that was already there. `id-token: write` is on **no other job** in this
  workflow.
- **The existing "Push per architecture and publish the index" step gains an
  `id: index` and a `--metadata-file index.json`** on its `docker buildx
  imagetools create` call (the one that already makes `:$VERSION` and, when
  it moves, `:$MAJOR`). The digest of the index that call just published is
  read out of that file (`containerimage.descriptor.digest` — the key
  docker's docs document for `imagetools create --metadata-file`; a missing
  or malformed value fails the job rather than signing something unknown),
  the step fails if the published index's children are not exactly the two
  child digests this job pushed, and the digest is handed to the steps below
  through `$GITHUB_OUTPUT`. **Nothing in the job learns a digest by asking a
  tag what it resolves to.** A tag is a second, movable registry answer: an
  actor who can write this repository's tags could move it between a create
  and a re-read, and the release's own identity would then sign *that*
  actor's image.
- **Four new steps after it**, all gated `if: github.event_name == 'push'`
  (so the nightly and `workflow_dispatch` runs — which resolve the *same*
  `$VERSION`, "the latest strict release tag" — can neither sign nor touch
  the pinned tag), each with its own shell, so they share no shell variables
  with the long script above:
  - `sigstore/cosign-installer@6f9f17788090df1f26f669e9d70d6ae9567deba6 # v4.1.2`
    — the exact pin `release.yml:95` already uses, not a placeholder;
  - `Sign the published index` (`id: sign`): `cosign sign --yes
    "$repo@$DIGEST"` for the digest the index step reported. It signs the
    **digest**, not a tag: a later move of any tag cannot change what the
    signature covers, and no tag is read to find it.
  - `Verify the signature just attached` (`id: verify`): `cosign verify`
    against that same digest, with `--certificate-identity
    https://github.com/dimipaun/fugaro/.github/workflows/images.yml@refs/tags/v$VERSION`,
    `--certificate-oidc-issuer
    https://token.actions.githubusercontent.com`, plus
    `--certificate-github-workflow-trigger push` and
    `--certificate-github-workflow-repository dimipaun/fugaro`. A signature
    made by any other identity or workflow fails the job here. **The last two
    are not decoration:** the identity alone does *not* prove a tag push — a
    `workflow_dispatch` run started against a tag ref is issued the same
    `...images.yml@refs/tags/vX.Y.Z` subject — so the trigger claim
    (Fulcio extension `1.3.6.1.4.1.57264.1.2`, `event_name`) and the
    repository claim (`.1.5`) are what make the other two mean "a release,
    in this repository", and all four are required. No mode that skips the
    transparency log or the artifact binding is used.
  - `Publish the -pinned tag at the signed digest` (`id: pinned`): **only
    now**, with the signature made and verified, does anything name
    `$VERSION-pinned`: `docker buildx imagetools create --tag
    "$repo:$VERSION-pinned" "$repo@$DIGEST"` — one source that is an index
    is copied as-is (docker's docs), so the tag names the very digest that
    was signed — followed by a read-back that fails unless
    `$VERSION-pinned` resolves to that same digest. So `-pinned` never
    exists unsigned, and `fugaro-base:<v>-pinned` names the release-day
    signed bytes until the next release's own tag push; a nightly rebuild of
    the plain `:<v>` tag can neither move it nor invalidate its signature.

**Every existing guarantee is kept, and the trigger surface is unchanged.**
The `on:` block is byte-identical: a strict `vX.Y.Z` tag push, the
`pull_request` path filter, the nightly cron and `workflow_dispatch`. The
base still builds natively for amd64 and arm64 (`fugaro-base`'s matrix) and
is still verified as a multi-platform index (`verify-public` still calls
`images/verify-public.sh --arm64`). `verify-public` is untouched: still
`always()`, still gated on `publish` having succeeded and on `publish-base`
having succeeded when the kinds include base, still with no `packages`
permission and no login, so it keeps running even when `publish-base` is
skipped (a backport tree with no `images/base`). `publish` and
`publish-base` remain the only two jobs holding `packages: write`.
`images/base_workflow_test.go`'s `TestPublishBaseSignsByOCIDigestOnPushOnly`
pins all of the above, from the parsed YAML (the fields GitHub executes, not
strings in comments) — the digest source (`--metadata-file`), the two
children assertion, signing by the digest handed to the step, the identity
the verification demands, the `-pinned` tag written last and at that digest,
the step order, the cosign-installer pin, the push-only gates, and
`id-token: write` on `publish-base` alone. Its companion
`TestSigningProblemsFindEveryMutation` feeds that checker forty-three
weakenings — a tag instead of the digest, `|| true` and `|| :`,
`continue-on-error: true` on a step or on the whole job, publish-base's own
`if:` widened to `always()`, the sign step before the push or after the
verification, `-pinned` unconditional with the gate left in a comment,
`-pinned` added back to the index step's create call, the `--metadata-file`
flag or the `containerimage.descriptor` read surviving only in a comment, a
verify step without this workflow's identity, GitHub's issuer, the `push`
trigger or the repository claim, workflow-level `id-token: write`, a widened
condition, a floating installer pin, each chain step dropped — and requires
every one to be reported **by the check that names it**, not merely to
produce some problem, so no check can rot unnoticed — and
`TestOnlyPublishJobsHoldPackagesWrite`,
`TestVerifyPublicRunsEvenWhenPublishBaseIsSkipped`,
`TestImagesWorkflowPublishesAMultiArchBase`,
`TestImagesWorkflowBuildsTheBaseAndHistory` and
`images/verify_public_test.go`'s
`TestImagesWorkflowPublishesAndVerifiesEveryImage` kept passing unmodified
against this file (`readImagesWorkflow` read the pending copy first; it reads
the real `.github/workflows/images.yml` now that the copy has landed).

### Why it was staged here, and the timing it had to meet

Fugaro cannot push a change under `.github/workflows/` from an agent run
(GitHub rejects it), so this diff was staged here for a human to copy in by
hand. **The copy had to land on `main` before that release's version-bump
PR's merge commit was created and tagged**, and this is the whole of the
authority for that requirement (design `docs/retire-image-mirror/spec.md`
§5, §8; plan Task 1's rollout precondition): GitHub Actions runs a tag
push's workflow *exactly as that file exists in the tagged commit*, and
`scripts/release.sh` always tags whatever commit is currently on `main`.
Once the copy is in, that release's own tag push runs the updated
`images.yml` and signs its own `<that-version>-pinned` image as part of the
very same push — there is no earlier, separate tag push to wait for, and a
signed image from some *other* release could never help, because the
copy-time resolve (`basepin.Resolve`) only ever reads the **installed CLI's
own version's** tag. The release process cannot enforce this by itself. The
same constraint applies to any future change to `images.yml`, staged here
again: it must be copied in before that release's version-bump merge commit
is tagged.

The steps the copy used, exactly (run in `6b57ba9`):

```sh
# 1. Review this file, then copy it in BEFORE the version-bump merge commit
#    is created (i.e. before the tagged commit exists).
cp docs/pending-workflows/images.yml .github/workflows/images.yml
git add .github/workflows/images.yml
# 2. The git rm is load-bearing, not cleanup: while this file exists,
#    images/base_workflow_test.go's readWorkflow reads IT, so leaving it in
#    place would freeze these tests on this content and hide a later edit
#    or deletion of the real file's publish-base job.
git rm docs/pending-workflows/images.yml
git commit -m "images workflow: sign the base image by OCI digest"
```

What the first tag push after the copy signs: `fugaro-base:<v>-pinned` at
the index digest the push itself just created, with a Fulcio certificate
whose identity is `https://github.com/<owner>/fugaro/.github/workflows/images.yml@refs/tags/v<v>`
issued by `https://token.actions.githubusercontent.com` — the identity a
copy-time verification (`basepin.OCIVerifier`) checks against. The plain
`:<v>` and `:<major>` tags are pushed exactly as they are today.

**A real, if ordinarily brief, window exists regardless of the copy's
timing:** `release.yml` (the CLI) and `images.yml` (`publish-base`) are
independent workflows on the same tag push with no guaranteed ordering, so
for the minutes between the CLI being published and `publish-base` finishing
its sign, a copy with the newly-published CLI has nothing to resolve or
verify. That is expected; it closes when `publish-base` finishes. If the
sign step fails outright, the job fails (`set -eu`, no `|| true`), and a
maintainer can re-run the failed job: **a re-run reuses the build artifacts
that push uploaded** (`fugaro-base-<arch>-image`, kept for one day —
`retention-days: 1`), and re-runs it through create → sign → verify →
`-pinned` from there. It does **not** rebuild the image from the tag's
source; a re-run after the artifacts have expired has nothing to sign, so
the tag cannot be signed after that. GitHub also only offers re-runs for a
limited window (about 30 days for a workflow run); past that, a release's
`-pinned` image stays unsigned and the copy-time resolve fails loudly rather
than accepting anything else. A re-run re-creates `-pinned` again —
**normally at the same digest**, since it consumes the same uploaded
artifacts, so nothing a reader resolved changes. It is not guaranteed to be
the same one (an artifact could be re-uploaded, or the job re-run from a
different commit's tree), and that is **safe either way**: the re-run signs
whatever digest it creates, verifies it, and only then points `-pinned` at
it, so the tag and the signature always move together and a copy either reads
the release-day bytes or a re-signed equivalent — never an unsigned digest.
The nightly never touches it: that is the property the tag exists for, and
what Check 39e verifies.

### Not verified *at the time it was staged*

This is the staged run's own note, kept as part of the record. The file has
since been copied in, so the signing chain it describes is CI's to show on a
tag push from now on — but **none of it was exercised by the run that wrote
it**: in that run there was no Docker daemon, no network access and no live
action of any kind
available or permitted. Nothing about a real `publish-base` run
(the `-pinned` tag actually appearing in ghcr.io, the signature being
attached, an anonymous `docker pull` of `-pinned`, or the nightly genuinely
leaving it alone) was exercised. What that run verified is the YAML shape
through the Go tests named above, read from the pending copy then; the real
workflow run is CI's, and that copy has since landed.

Two honest limits of this diff, both deliberate:

- **Nothing here is checked against a real signature.** The verification side
  (`internal/basepin`, plan Task 2) does not exist yet; this file only
  produces the signed `<v>-pinned` image it will read.
- **`verify-public` does not yet check the `-pinned` tag's anonymous
  readability.** The plan marks that as a cheap, recommended addendum, not
  part of Task 1; it is not done here, so this diff changes nothing in
  `images/verify-public.sh` or in `verify-public`'s own matrix-free base
  check. A package is private until the owner makes it public once
  (`docs/release.md`), so if `-pinned` were ever private, the copy-time
  resolve would fail loudly rather than silently — but not at release time.

## `ci.yml`

**Status: applied on 2026-11-22 (the owner's CS6 copy-in, one pull request, `ci: run the tests a change can reach, and a full run on a schedule`); not pending.** What follows is the record of that change: the block below was the whole new `.github/workflows/ci.yml`, written out rather than copied, for the selector (CS6 of `docs/ci-affected-tests/implementation-plan.md`), and the four one-line permission edits it needed in the other workflows went in the same commit with CS6b's pins. The text below is in the tense it was written in; where it says the owner copies or the edits are "not in the staged copy yet", it is describing the state before that commit.

**It is written here rather than staged as a file for the reason this section has used before, and one more.** The file to change is a `.github/workflows/` file, and no agent run may push one. And a staged copy is a *snapshot* a person copies over the real file: a `docs/pending-workflows/ci.yml` would have to be the whole 345-line file, which is what the copy below is, and staging it as a file named `.yml` would move this directory's pending-workflow count, the site's README, and `images/cloudbuild_test.go`'s staged-copy guard with it. The text below is the same thing without that.

**What the block changes, line by line.**

- **`changes` goes and `select` takes its place.** The old job computed `docs_only` (only ever for a `pull_request` event, so always `false` here — F1) and the `live_scripts` boolean (R9 removes it). The new job is the selector itself: `actions/checkout` with `fetch-depth: 0` (the changed files are a two-dot tree diff against the base, R2), then `go run ./scripts/ci-select -full=...`, whose one line of JSON becomes this run's matrix and jobs. It writes its own summary to `$GITHUB_STEP_SUMMARY`.
- **`run-name` is what the release gate reads** (R1, D3040): `ci (full)` or `ci (selected)`. A scheduled run takes no input, so the event name is what tells it from a dispatch (R11); `scripts/release-gate.sh` counts only the checks of a `ci (full)` run and ignores a `ci (selected)` one.
- **`on:` gains one `full` input and one `schedule:`.** `workflow_dispatch` keeps its meaning and drops `live_scripts`; `-f full=true` is a full run, which is what `scripts/release.sh` dispatches for a release (CS7b) and what a tag's gate requires. The nightly (`17 4 * * *`) is the one scheduled run of D3041 — the narrow exception to the dispatch-only ruling of 2026-11-07 — because a selected run needs a full run to measure from (R2) and to weigh its shards with (R5). It is full and takes no input.
- **`shard`'s matrix is the selector's output**: `matrix: ${{ fromJSON(needs.select.outputs.legs) }}`, so the leg keys are CS3's `Leg` fields — `name`, `pkg`, `index`, `of` and `only` — and nothing else. A leg with `of: 1` and no `only` runs every test of the packages it names, and `pkg` may name several of them (a leg the packer filled). `internal/cli`'s `update` and `other` families and the live checks keep the splitting they have today, because the packer keeps them. Two new outputs decide the run: `has_legs` skips the job on an empty leg set (GitHub fails a matrix with no entries; the `test` job already counts a skipped `shard` as success), and `trace` turns on the read trace below — the nightly's alone.
- **`terraform` and `rules` are chosen too**, from the same output (`if: needs.select.outputs.terraform == 'true'`, `.rules`), and `check` runs on every run — a build break anywhere has to fail (R6). A full run sets both true, so nothing about a tag's gate changes.
- **The nightly traces what its tests read and uploads it** (CS2b, R10): each shard wraps its `go test` in `strace -f -y --seccomp-bpf -e trace=openat,open,execve`, reduces the log with `go run ./scripts/ci-readmap --trace ... --trace-out reads-<leg>.json`, and uploads it as `reads-<leg>` beside the `test-times-<leg>` it already uploads. Nothing is committed from here: a person (or a Fugaro run) downloads the nightly's artifacts and merges them into `docs/ci-affected-tests/read-map.json` with `--from-artifact`, in an ordinary pull request. **The trace is the nightly's and not a full dispatch's**, which is what CS2b's own header says — the step waits for CS9's measurement (`scripts/ci-readmap/trace.go:44`) — because `strace -f` without `--seccomp-bpf` stops every thread at every system call: under `-race` that is a cost nobody has measured, on every shard of the very run a release's gate reads, and the timings it would write are the ones the packer weighs later runs with (R5). So the `trace` output is the event name and nothing else: `true` on `schedule`, `false` on a dispatch, `-f full=true` included. The flag that turns it on for a dispatch is the one line in the `select` step, and CS9 decides whether it moves. `strace` missing from the runner image is a warning and not a failure.
- **`actions: read` on the `select` job alone, at job level.** It lists this repository's workflow runs and downloads the last full run's timings, which is the actions API; the workflow-level `permissions:` stays exactly `contents: read`, because **the guard that keeps every workflow's default token read-only fails when a grant moves to the workflow level** (`images/cloudbuild_test.go`'s `TestCIWorkflowPermissionsScoped`, and the red step that pins it).

**The `test` name, the checkouts and the timeouts do not move.** `test` is still the one check name the gate and the branch rules know, and still counts a skipped `shard` as success; every `uses:` keeps the pin it has today; `check`'s vet steps, the `terraform` job's root loop and its `tfmt`/tflint/scan steps, and the `rules` job's emulator setup are byte for byte what runs today.

**`test` gains the `select` job, so a crash there cannot read as green.** `shard`, `rules` and `terraform` all skip on the empty outputs a failed `select` leaves, and `check` still runs and passes on a clean tree, so `needs: [check, shard]` alone would report `test` green having run no tests — the fail-open the plan's Never list forbids (`implementation-plan.md`). `test` therefore needs the `select` job too, takes its `needs.select.result` as `SELECT`, and accepts only `success` for it (`check` and `shard` keep counting `skipped`), so a `select` that crashed — a crash and not a doubt, since every doubt inside the selector is a full run instead (R8) — fails the one check name the gate and the branch rules know.

**Four one-line edits go with the block, in the same commit.** Each publishes a release and runs `scripts/release-gate.sh` first, and the gate now lists the tag's workflow runs (`actions/runs?head_sha=`) as well as its checks (R1), so each gate job's `permissions:` gains one line beside its `checks: read`:

```yaml
      actions: read # the gate lists the tag's workflow runs and reads their titles
```

- `.github/workflows/release.yml` — the `release` job.
- `.github/workflows/images.yml` — the `version` job.
- `.github/workflows/mobile-release.yml` — the `ios` job and the `android` job.
- `.github/workflows/console-release.yml` — the `release` job and the `linux` job, in **both** copies of that file: the staged `docs/pending-workflows/console-release.yml` and the applied `.github/workflows/console-release.yml`, which `TestDocsConsoleReleaseWorkflowIsStagedAndPinned` requires to stay byte-identical while both exist. **The edit is not in the staged copy here yet**, and that is deliberate: editing it alone reddens that byte-identity clause and the console's permission pin in the same run, and both move with CS6b at the copy-in.

**Whether the grant is needed was measured, not assumed** (F13): CS7's first step asked this repository's runs API with a token that holds no `actions: read` and it answered — the repository is public, and an anonymous caller could list its runs (recorded in `scripts/release-gate.sh`'s header, 2026-11-20). The grant is therefore harmless here and required on a private fork of it, and it goes on all four gate jobs either way.

**CS6b lands with this copy-in, and it is not optional — and CS6b's list is one pin short.** Four pins in `internal/cli` read what this change moves, and the fourth is not in CS6b's brief:

- `docs_runner_timeout_test.go` reads the literal `pkg: ./internal/runner` line, which a matrix built from the selector's output no longer has (`TestRunnerTimeoutDocsMatchCI`);
- `docs_mobile_release_workflow_test.go` pins every job of `mobile-release.yml` as exactly `contents: read` and `checks: read` (`TestDocsMobileReleaseWorkflowIsStagedAndPinned`);
- `docs_desktop_console_test.go` pins the console-release gate jobs' permissions the same way (`TestDocsConsoleReleaseWorkflowIsStagedAndPinned`);
- and **`docs_mobile_eas_runbook_test.go` requires §10 of `docs/mobile/eas-signing-runbook.md` to name every scope both jobs of that file declare** (`TestDocsMobileEasRunbookMatchesTheStagedReleaseWorkflow`), so the added line in `mobile-release.yml` needs the one line in that page too. A run may edit that page — it is not under `.github/workflows/` — but it must not move before the workflow does, so it belongs to the same commit.

Verified in a scratch worktree on 2026-11-22, with all five edits applied: `go test ./internal/cli/ -run 'Docs|ReleaseGate|Release' -count=1` fails on exactly those four tests and on nothing else in the file.

**Verified offline before it was written down**, on 2026-11-22, in a scratch worktree with the block applied and nothing committed: the block parses as YAML and holds the shape above; `go test ./images/ ./deploy/terraform/ -count=1` passes; the guard above fails when `actions: read` is moved to the workflow level, which is the red step (`TestCIWorkflowPermissionsScoped`); with the block applied and the other four files untouched, the same `-run 'Docs|ReleaseGate|Release'` command fails on `TestRunnerTimeoutDocsMatchCI` alone; all six `run:` blocks pass `bash -n`; the `shard` step was exercised against a stub go for each of the five leg shapes the packer emits — a packed leg of several packages, an `other`, an `update`, a `nonlive` and a `live` leg — and picks the branch it should in each; the `select` step's `trace` output was read for both events (`true` on `schedule`, `false` on a dispatch, `-f full=true` included); and the `test` job's loop was exercised for every result it can see — it passes on `success`/`success`/`skipped` and fails on a `select` that ended `failure` or `cancelled`, and on a failed `check` or `shard`. **Not verified:** the workflow has never run. That the selector selects what it should under a real dispatch, that the nightly's trace uploads, and that `strace` is on `ubuntu-latest` are CS9's measurement and the first real dispatch.

**To copy it in**, from the repository root, once the CS6b commit is in or ready to go with it:

```sh
# 1. the block below, over the whole file
$EDITOR .github/workflows/ci.yml
# 2. the four permission edits above, in release.yml, images.yml,
#    mobile-release.yml and BOTH copies of console-release.yml
$EDITOR .github/workflows/release.yml .github/workflows/images.yml \
        .github/workflows/mobile-release.yml .github/workflows/console-release.yml \
        docs/pending-workflows/console-release.yml
git add .github/workflows/ci.yml .github/workflows/release.yml .github/workflows/images.yml \
        .github/workflows/mobile-release.yml .github/workflows/console-release.yml \
        docs/pending-workflows/console-release.yml
git commit -m "ci: run the tests a change can reach, and a full run on a schedule"
gh workflow run ci --ref main -f full=true   # the first full run, which is the gate's own requirement
gh workflow run ci --ref main                # and one selected run, which is CS9's other half
```

**The block, and nothing else in it.** It is `.github/workflows/ci.yml` as it runs today plus this change: the two other changes this section writes down — the `internal/runner` bound and the key service's Terraform suite — are **not** in it, and neither is `ci-hygiene.yml.snippet`; each is applied by its own copy-in. Nothing in the block is a comment-only difference from the file it replaces except the comments that name what moved.

```yaml
name: ci
# A run names itself, and the name is load-bearing: scripts/release-gate.sh
# reads the checks of a run of this workflow titled `ci (full)` and ignores a
# `ci (selected)` one, so a selected run can never vouch for a tag (R1, D3040).
# A scheduled run takes no input and is full, so the event name is what tells it
# from a dispatch (R11).
run-name: ${{ github.event_name == 'schedule' && 'ci (full)' || (github.event.inputs.full == 'true' && 'ci (full)' || 'ci (selected)') }}
on:
  # Pull requests and pushes do not run CI (owner's rulings of 2026-10-16 and
  # 2026-11-07: the in-run loop already runs the tests, and a run per push is
  # what the dispatch-only ruling keeps out). `gh workflow run ci --ref <branch>`
  # starts a selected run — only what the change can reach — and `-f full=true`
  # starts a full one. A release dispatches the full variant on its own
  # (scripts/release.sh), and scripts/release-gate.sh requires the checks of a
  # full run on the tag's commit.
  workflow_dispatch:
    inputs:
      full:
        description: "run every test of every package, whatever changed (a release's gate run; scripts/release.sh dispatches it)"
        type: boolean
        default: false
  # The one scheduled run (D3041, the owner's answer of 2026-11-20): a narrow
  # exception to the dispatch-only ruling, because the selector measures a change
  # from the last full run (R2) and weighs the shards with its timings (R5) —
  # without a nightly, a selected run would have nothing to measure from. It is
  # full and takes no input (R11).
  schedule:
    - cron: '17 4 * * *'
permissions:
  contents: read
jobs:
  # The selector (CS4): it reads the last full run on main from GitHub, diffs
  # this commit against it in a full checkout, and prints the shard matrix and
  # which of terraform, rules and check run. It never fails open — every doubt
  # is a full run, and the reason is on the run's summary (R8) — and an empty
  # leg set skips the shard job rather than handing GitHub an empty matrix.
  select:
    runs-on: ubuntu-latest
    timeout-minutes: 10
    permissions:
      contents: read
      # The selector lists this repository's workflow runs and downloads the
      # last full run's test-times artifacts: reads of the actions API, and of
      # nothing else. Job level, never workflow level: every other job here
      # needs the token for the checkout alone (images/cloudbuild_test.go's
      # TestCIWorkflowPermissionsScoped).
      actions: read
    outputs:
      legs: ${{ steps.select.outputs.legs }}
      has_legs: ${{ steps.select.outputs.has_legs }}
      trace: ${{ steps.select.outputs.trace }}
      terraform: ${{ steps.select.outputs.terraform }}
      rules: ${{ steps.select.outputs.rules }}
    steps:
      # fetch-depth: 0, because the changed files are a two-dot tree diff
      # against the base commit (R2): a shallow clone cannot run it.
      - uses: actions/checkout@3d3c42e5aac5ba805825da76410c181273ba90b1 # v7.0.1
        with:
          persist-credentials: false
          fetch-depth: 0
      - uses: actions/setup-go@b7ad1dad31e06c5925ef5d2fc7ad053ef454303e # v7.0.0
        with:
          go-version-file: go.mod
      - id: select
        env:
          GH_TOKEN: ${{ github.token }}
          EVENT: ${{ github.event_name }}
          FULL_INPUT: ${{ github.event.inputs.full }}
        run: |
          set -euo pipefail
          full=false
          if [ "$EVENT" = schedule ] || [ "$FULL_INPUT" = true ]; then
            full=true
          fi
          go run ./scripts/ci-select -full="$full" | tee select.json
          # The nightly alone traces what its test processes read, and that
          # artifact is what the committed read-map is refreshed from, by hand,
          # in a pull request (R10). A full dispatch does not: strace -f under
          # -race is a cost nobody has measured (CS9), and the run it would
          # slow is the one a release's gate reads.
          trace=false
          if [ "$EVENT" = schedule ]; then
            trace=true
          fi
          {
            echo "legs=$(jq -c '{include: .legs}' select.json)"
            echo "has_legs=$(jq -r '(.legs | length) > 0' select.json)"
            echo "trace=$trace"
            echo "terraform=$(jq -r '.terraform' select.json)"
            echo "rules=$(jq -r '.rules' select.json)"
          } >> "$GITHUB_OUTPUT"
  check:
    runs-on: ubuntu-latest
    timeout-minutes: 15
    steps:
      - uses: actions/checkout@3d3c42e5aac5ba805825da76410c181273ba90b1 # v7.0.1
        with:
          persist-credentials: false
      - uses: actions/setup-go@b7ad1dad31e06c5925ef5d2fc7ad053ef454303e # v7.0.0
        with:
          go-version-file: go.mod
      - name: gofmt
        run: test -z "$(gofmt -l .)" || { gofmt -l .; exit 1; }
      - run: go vet ./...
      - run: go vet -tags docker ./...
      # Type-checks the live tests (never runs them), so they can't rot.
      - run: go vet -tags live ./...
      # The live gateway test needs both tags.
      - run: go vet -tags 'live docker' ./...
      # Type-checks the terraform-tagged tests (the real-terraform ones).
      - run: go vet -tags terraform ./...
      # Type-checks the emulator tests of the database rules (the rules job runs them).
      - run: go vet -tags firebase ./...
  # The Go tests run on parallel runners, and the matrix is the selector's own
  # output (CS3, CS4): one leg per entry, with the keys `name`, `pkg`, `index`,
  # `of` and `only` and nothing else. A family ci.yml cannot take in one go
  # keeps the legs it has today — internal/cli's update tests hang when a subset
  # of the package runs without the tests that precede them, so the packer keeps
  # `update` and `other` whole, and the live checks split by LIVE_CHECK_SHARD,
  # which no -run pattern can spell. A leg with `of: 1` and no `only` runs every
  # test of the packages it names, and `pkg` may name several of them: the
  # packer fills a leg with packages a change reaches and no family owns, and go
  # test takes them as its arguments. A leg of a family splits its one package's
  # tests by a stable hash of the test name mod `of`, so a new test lands in a
  # leg on its own and none is dropped or run twice.
  #
  # The nightly (the one scheduled run) also traces each shard's reads and
  # uploads them (CS2b, R10): that artifact is what the committed read-map is
  # refreshed from, in a pull request, never by a push from here. A dispatch
  # does not trace -- the cost is unmeasured (CS9) and the run it would slow is
  # the one a release's gate reads (see the select job's `trace` output).
  shard:
    needs: select
    if: needs.select.outputs.has_legs == 'true'
    name: test-shard (${{ matrix.name }})
    runs-on: ubuntu-latest
    timeout-minutes: 60
    strategy:
      fail-fast: false
      matrix: ${{ fromJSON(needs.select.outputs.legs) }}
    steps:
      - uses: actions/checkout@3d3c42e5aac5ba805825da76410c181273ba90b1 # v7.0.1
        with:
          persist-credentials: false
      - uses: actions/setup-go@b7ad1dad31e06c5925ef5d2fc7ad053ef454303e # v7.0.0
        with:
          go-version-file: go.mod
      - name: go test -race
        env:
          PKG: ${{ matrix.pkg }}
          INDEX: ${{ matrix.index }}
          OF: ${{ matrix.of }}
          ONLY: ${{ matrix.only }}
          TRACE: ${{ needs.select.outputs.trace }}
        run: |
          set -euo pipefail
          # strace is not on every runner image, and a missing one is not what
          # the nightly should fail on: the shard says so and runs untraced.
          if [ "$TRACE" = true ] && ! command -v strace >/dev/null 2>&1; then
            echo "::warning::strace is not on this runner, so this shard's reads are not traced"
            TRACE=false
          fi
          traced=(go test)
          if [ "$TRACE" = true ]; then
            traced=(strace -f -y --seccomp-bpf -e trace=openat,open,execve -o strace.log -qq go test)
          fi
          run_tests() {
            "${traced[@]}" "$@" | tee test.json | jq -rj 'select(.Action=="output").Output'
          }
          if [ "${ONLY:-}" = live ]; then
            # TestLiveCheckScripts builds its items here and runs them through
            # a worker pool, so they are not subtests and no -run pattern can
            # choose between them: a top-level test whose name matches the
            # first element of a multi-element pattern runs whatever its
            # subtests do, and there are none. The split is the variable, read
            # by the test itself; an unreadable value fails the runner rather
            # than running everything (scripts/live_checks_test.go).
            export LIVE_CHECK_SHARD="$INDEX/$OF"
            run_tests -race -timeout 40m -json -run '^TestLiveCheckScripts$' "$PKG"
            exit 0
          fi
          if [ "$OF" = 1 ] && [ -z "${ONLY:-}" ]; then
            # The leg's packages, word-split on purpose: `pkg` is a list.
            run_tests -race -timeout 40m -json $PKG
            exit 0
          fi
          # -race, so that the run below finds this build rather than making a
          # second one: without it the package is compiled twice per runner,
          # once without the race detector and once with, and the two builds
          # are most of what a cli runner's seven minutes hold.
          go test -race -list '.*' "$PKG" | grep -E '^(Test|Example|Fuzz)' | sort > all.txt
          case "${ONLY:-}" in
            update) grep -E '^TestUpdate' all.txt > sel.txt || true; mv sel.txt all.txt ;;
            other) grep -vE '^TestUpdate' all.txt > sel.txt || true; mv sel.txt all.txt ;;
            nonlive) grep -vE '^TestLiveCheckScripts$' all.txt > sel.txt || true; mv sel.txt all.txt ;;
          esac
          total=$(wc -l < all.txt)
          while read -r name; do
            if [ $(( $(printf '%s' "$name" | cksum | cut -d' ' -f1) % OF )) -eq "$INDEX" ]; then
              echo "$name"
            fi
          done < all.txt > mine.txt
          echo "shard $INDEX of $OF: $(wc -l < mine.txt) of $total tests"
          test -s mine.txt
          run="^($(paste -sd'|' mine.txt))\$"
          run_tests -race -timeout 40m -json -run "$run" "$PKG"
      - name: timings
        if: always()
        env:
          NAME: ${{ matrix.name }}
        run: |
          test -s test.json || exit 0
          {
            echo "### shard $NAME"
            echo "package elapsed (s):"
            jq -r 'select(.Test==null and (.Action=="pass" or .Action=="fail") and .Elapsed!=null) | "\(.Elapsed)\t\(.Package)"' test.json | sort -rn | head -20
            echo "slowest 40 tests (s):"
            jq -r 'select(.Test!=null and (.Action=="pass" or .Action=="fail")) | "\(.Elapsed)\t\(.Package) \(.Test)"' test.json | sort -rn | head -40
          } | tee timings.txt >> "$GITHUB_STEP_SUMMARY"
          jq -r 'select(.Test!=null and (.Action=="pass" or .Action=="fail")) | "\(.Elapsed)\t\(.Package)\t\(.Test)"' test.json | sort -rn > test-times.tsv
      - uses: actions/upload-artifact@cf430e030ddbb5b0abf93d22962f4752f3646cd9 # v7.0.2
        if: always()
        with:
          name: test-times-${{ matrix.name }}
          path: test-times.tsv
          if-no-files-found: ignore
      # The reads of this shard, reduced to repository-relative paths: one
      # artifact per leg, named for the leg, which is what
      # `go run ./scripts/ci-readmap --from-artifact <dir>` merges into the
      # committed map (CS2b, R10).
      - name: trace the reads
        if: always()
        env:
          NAME: ${{ matrix.name }}
          PKG: ${{ matrix.pkg }}
          TRACE: ${{ needs.select.outputs.trace }}
        run: |
          set -euo pipefail
          if [ "$TRACE" != true ] || [ ! -s strace.log ]; then
            exit 0
          fi
          packages=$(printf '%s' "$PKG" | tr ' ' ',')
          go run ./scripts/ci-readmap --trace strace.log --shard "$NAME" --packages "$packages" --trace-out "reads-$NAME.json"
      - uses: actions/upload-artifact@cf430e030ddbb5b0abf93d22962f4752f3646cd9 # v7.0.2
        if: always()
        with:
          name: reads-${{ matrix.name }}
          path: reads-${{ matrix.name }}.json
          if-no-files-found: ignore
  # The one check name the release gate and branch rules know: it passes when
  # the selector itself succeeded, every shard and the vet job passed, and when
  # the shard was skipped because the selector found nothing to run. The select
  # job is required and not merely read: a failed select leaves empty outputs,
  # which skip every other job, and without this line the run would report
  # green having run no tests at all.
  test:
    needs: [select, check, shard]
    if: always()
    runs-on: ubuntu-latest
    timeout-minutes: 5
    steps:
      - env:
          SELECT: ${{ needs.select.result }}
          CHECK: ${{ needs.check.result }}
          SHARD: ${{ needs.shard.result }}
        run: |
          case "$SELECT" in success) ;; *) echo "the select job ended $SELECT"; exit 1;; esac
          for r in "$CHECK" "$SHARD"; do
            case "$r" in success|skipped) ;; *) echo "a test job ended $r"; exit 1;; esac
          done
  # The budget database rules are the only thing between a compromised run's
  # token and every shared counter, so their tests run against the Realtime
  # Database emulator: a firebase-tools pinned by
  # internal/budget/rules/emulator/package-lock.json, Java 21 and Node 22. No
  # step has a Firebase account or credential (the project id is a demo- id the
  # emulator treats as local); the only network use is the package and
  # emulator-jar downloads. FUGARO_REQUIRE_EMULATOR makes a missing emulator a
  # failure instead of a skip, so this required check cannot pass vacuously.
  rules:
    needs: select
    if: needs.select.outputs.rules == 'true'
    runs-on: ubuntu-latest
    timeout-minutes: 20
    steps:
      - uses: actions/checkout@3d3c42e5aac5ba805825da76410c181273ba90b1 # v7.0.1
        with:
          persist-credentials: false
      - uses: actions/setup-go@b7ad1dad31e06c5925ef5d2fc7ad053ef454303e # v7.0.0
        with:
          go-version-file: go.mod
      - uses: actions/setup-java@77dd5b2ce225ea11469928ac317850245a74ae78 # v6.2.0
        with:
          distribution: temurin
          java-version: "21"
      - uses: actions/setup-node@949feb2413d6458794dcd2491c4babbbce0c15c1 # v7.1.0
        with:
          node-version: "22"
      # The lockfile is written by npm 11.19.0; the npm that ships with Node
      # 22 resolves the optional picomatch peer differently and refuses it.
      - name: pin npm to the version that wrote the lockfile
        run: npm install --global npm@11.19.0
      - name: install the pinned firebase-tools
        working-directory: internal/budget/rules/emulator
        run: npm ci --ignore-scripts --no-audit --no-fund
      - name: cache the emulator jar
        uses: actions/cache@55cc8345863c7cc4c66a329aec7e433d2d1c52a9 # v6.1.0
        with:
          path: ~/.cache/firebase/emulators
          key: firebase-emulators-${{ hashFiles('internal/budget/rules/emulator/package-lock.json') }}
      - name: the generated rules and the emulator suite
        env:
          FUGARO_REQUIRE_EMULATOR: "1"
        run: go test -tags firebase -count=1 -timeout 15m -v ./internal/budget/rules/...
  # Lints and tests the Terraform with a mock provider. No step has cloud
  # credentials: init -backend=false only downloads the provider the lock
  # file pins.
  terraform:
    needs: select
    if: needs.select.outputs.terraform == 'true'
    runs-on: ubuntu-latest
    timeout-minutes: 20
    steps:
      - uses: actions/checkout@3d3c42e5aac5ba805825da76410c181273ba90b1 # v7.0.1
        with:
          persist-credentials: false
      - uses: actions/setup-go@b7ad1dad31e06c5925ef5d2fc7ad053ef454303e # v7.0.0
        with:
          go-version-file: go.mod
      - uses: hashicorp/setup-terraform@dfe3c3f87815947d99a8997f908cb6525fc44e9e # v4.0.1
        with:
          terraform_version: 1.16.4
          terraform_wrapper: false
      - uses: terraform-linters/setup-tflint@6ffdbaa3be476b3431f7275c26966ef32ff60337 # v6.3.2
        with:
          tflint_version: v0.64.0
      - run: terraform fmt -check -recursive deploy/terraform
      # Terraform's data directory stays outside the tree: deploy/terraform
      # embeds all of gcp/, so provider binaries under a root's .terraform
      # would end up in the Go test binary of the last step.
      - name: validate and test the roots
        run: |
          for r in installation firebase repo compute workspace; do
            [ -d "deploy/terraform/gcp/roots/$r" ] || { echo "no Terraform root $r" >&2; exit 1; }
            export TF_DATA_DIR="$RUNNER_TEMP/tf-$r"
            terraform -chdir=deploy/terraform/gcp/roots/$r init -backend=false -lockfile=readonly -input=false
            terraform -chdir=deploy/terraform/gcp/roots/$r validate
            terraform -chdir=deploy/terraform/gcp/roots/$r test
          done
      # tflint --init asks the GitHub API for the plugin's release: with the
      # workflow's read-only token it isn't held to the 60 requests an hour an
      # anonymous caller on a shared runner gets.
      - run: tflint --chdir=deploy/terraform/gcp --init && tflint --chdir=deploy/terraform/gcp --recursive
        env:
          GITHUB_TOKEN: ${{ github.token }}
      # The Trivy image images/scan.sh pins, over the Terraform.
      - run: sh deploy/terraform/scan.sh
      # The tf wrapper's tests against a real terraform binary.
      - run: go test -tags terraform ./internal/infra/... ./deploy/terraform/...
```

**The record of the 2026-11-15 staging, applied on main: the `shard` job, so that every `test-shard` runner finishes in under seven minutes.** The staged file was the real `.github/workflows/ci.yml` plus the changes described in the paragraphs below and nothing else, so the copy-in diff was the `shard` job — its comment, its matrix and two of its steps. The `terraform` job's loop was untouched, so nothing there had to be applied by hand.


**Where the seven minutes went, measured on the 2026-11-15 14:03 run of `main`.** Ten of the twenty-one `test-shard` runners took longer than seven minutes: `scripts-live-0` 598s, `scripts-live-2` 581s, `scripts-live-1` 527s, `rest-1` 505s, `cli-4` 456s, `cli-6` 443s, `rest-3` 438s, `cli-2` 437s, `cli-7` 432s and `issues` 421s. Those are the jobs' own wall clock; the per-test numbers below are read out of the `test-times.tsv` artifact each of those jobs uploaded, whose rows are `<elapsed>\t<package>\t<test>` for every test that ran.

**Four changes, and why each is the smallest one that reaches the line.**

- **`scripts-live-*` was running the whole live suite on each of its three runners.** The step filters with `-run "^TestLiveCheckScripts\$/^[^/]+\$/^shard${INDEX}\$"`, and the live checks have not been subtests since MC10 replaced their `t.Parallel()` subtests with a worker pool: the pattern's first element matches the test, the two after it match no subtest of it, and Go runs a top-level test whose name matches the first element of a multi-element pattern whatever its subtests do. All 171 items ran on all three runners, each of them about nine minutes. **This one needs a change in `scripts/live_checks_test.go` in the same commit**, because the filter cannot be made to work: `TestLiveCheckScripts` now reads `LIVE_CHECK_SHARD=<index>/<of>` and keeps item `i` where `i % of == index`, the variable the step sets instead of the pattern, so the three runners partition the same list. A value that is not `<index>/<of>` with `0 <= index < of` fails the runner rather than running everything — a typo is otherwise the same silent nine-minute state — and `TestLiveCheckCIShardCoversTheSuiteOnce` pins that the split covers the suite exactly once and in the file's order for several values of `of`. `of: 3` is what the three matrix rows already say and is now honoured: the suite is 3724s of work over 171 items and the longest item (`check91`'s shard 2) is 192s, so a third of it is that item's length and not a third of nine minutes.
- **`internal/issues` had one runner for a suite of 369s, and two of its 150 tests are 206s and 82s of that** — `TestUploadRefusesARecordTheStoreCouldNotReadBack` and `TestMineBoundedRecordRead`. `of: 1` becomes `of: 2`, which is 236s and 132s of test time; `TestUploadRefusesARecordTheStoreCouldNotReadBack` is the larger shard's floor and so the runner's, since no `of` can split one test.
- **`rest` hashed 141 packages into four runners, and the hash put the three heaviest of them beside other work.** Three tests in that family walk the whole repository and are nearly all of their packages: `internal/backend/gcp`'s `TestEveryNameInThisFileIsUsed` (266s of the package's 271s), `images`' `TestNoLegacyBaseOutsideHistory` (191s of 201s) and `plugin`'s `TestReadmeNamesNoRetiredSkill` (136s of 145s). No split *inside* those packages helps — one test is the package — so each gets a runner of its own (`rest-gcp`, `rest-images`, `rest-plugin`), is excluded from the hash's `grep -vE`, and the hash covers the other 138 packages over six runners instead of four. The three names are in the matrix and in that `grep` and nowhere else, so the two can only move together.
- **Every hashed runner compiled its package twice.** `go test -list '.*'` builds a test binary **without** the race detector, and the run that follows builds one **with** it: measured cold on a six-core box, `./internal/cli`'s listing takes 116s and the run after it 140s, 256s together, where the tests that ran in `cli-update` were 75s of its 266s wall. `-race` on the `-list` line builds the binary the run needs, so the runner compiles once — the same measurement gives 128s for the listing and 70s for the run, 198s, and that minute is the size of the change rather than a promise about a runner whose core count and warm cache are not this box's. It changes nothing else: the listing is the same names, read by the same hash.

**What moved with this staging, and the one thing that does not.** The staged file; `scripts/live_checks_test.go`, which is the fourth bullet's other half and the reason this change could not be an edit to `.github/workflows/ci.yml` alone; `images/cloudbuild_test.go`'s staged-copy guard, rewritten as the paragraph below says, because the change is longer than the one line it was written to admit; this document's opening line, which now counts three pending files; and `website/README.md`'s last paragraph, which owns the site's half of that sentence (`website/test/readme.mjs` and `TestConsoleLinuxStagingTellsTheOwnerWhatToCopyWhere` hold both to this directory). `docs/compute-backend/implementation-plan.md`'s Global Constraint 3 is **not** moved: it says a staged copy is here again and its loop still names `compute`, and both stay true. `CONTRIBUTING.md:25` and `:32` are as they were: they go false when the file is copied in, so they belong in the owner's commit.

**What is left after this, and where the number can still be wrong.** `cli-4` is the runner to watch, and what is left on it is a build rather than a test: 187s of its 433s were tests and 246s were the pair of builds, and every cli runner pays that pair — 150s to 246s of the 342s to 433s each of them spent. Raising `cli`'s `of` splits the tests and not the build, so it takes a cli runner from 433s to about 375s and leaves it there; a runner still over the line after that is the build, not the shard. `rest-3` is the largest of the six pool shards — the hash puts `internal/e2e` (173s) beside 28 packages, 417s of tests in all, where the four shards this replaces held up to 1007s of them, `images` and `plugin` among them — and 417s is the sum of its packages, not its wall, since a shard's packages run at once: the old `rest-1` turned 1007s of tests into a 476s step. `rest-gcp` is `TestEveryNameInThisFileIsUsed`'s 266s plus one build, the largest single item any of these runners can be given, and it has no `of` to raise — it is one package. If a runner is still over seven minutes after the copy-in, the lever is that family's `of` in the `shard` matrix — `cli-*` is 8, `rest-*` is 6, `scripts-live-*` is 3 — and, for the `rest` family, a fourth single-package row for the next heaviest package in its pool (`internal/e2e` 173s, `internal/infra/managed` 130s, `internal/eeboundary` 124s).

**Read the result the way this was measured**: `gh workflow run ci --ref main`, then, when it has finished, the `### shard <name>` block of each `test-shard` job's summary — the `timings` step writes the package times and the slowest forty tests there, and uploads `test-times-<name>` beside it. The job list itself prints every runner's wall clock.

**Below is what was staged on 2026-11-08 (the workspaces work's task W3) and applied on 2026-11-11** (the loop now names `workspace` and the `test` job runs `-timeout 40m` with `timeout-minutes: 60`). That staging's file was the real
`.github/workflows/ci.yml` plus one word, so that copy-in diff was that one line and nothing else.
`.github/workflows/ci.yml`'s `terraform` job loops over `installation firebase repo compute`, and `deploy/terraform/gcp/roots/workspace` — the workspace's own project, added by the workspaces work's task **W3** (`docs/workspaces/implementation-plan.md`) — is not in that loop: `init -backend=false`, `validate` and `terraform test` reach it only where a person runs them, so the next edit to that root's account, its two-permission database role or the one grant that is the whole of the workspace service's reach lands unvalidated and surfaces as a failed `fugaro update` on a user's machine. The staged copy adds the word `workspace` to the loop and changes nothing else.

**Also staged (2026-11-11): the `test` job's time.** `go test -race -timeout 20m ./...` timed out in `internal/cli` on `main` (runs 42951396656 and 42969953103) while a one-second test was running, so the package simply needs longer than 20 minutes in full (CLAUDE.md puts it near 25). The staged file raises the go test `-timeout` to 40m and the job's `timeout-minutes` to 60, so the copy-in diff is now three lines.

**What the owner runs, once**, the same two commands every staged workflow change here ends with:

    cp docs/pending-workflows/ci.yml .github/workflows/ci.yml
    git rm docs/pending-workflows/ci.yml

**The copy has to be taken from the file that runs today, and the reason is not tidiness.** A staged copy is a snapshot of a file an agent run may not push, so copying a stale one in silently reverts every edit main made to `ci.yml` since it was staged — the ruling of 2026-10-16 that replaced ci.yml's `pull_request` trigger with `workflow_dispatch:` is the case that bit. `TestStagedCIWorkflowIsTheRealOnePlusTheShardTimings` is the guard, and **it was rewritten on 2026-11-15**, when the copy staged for the shard timings was the first one to differ on more than the Terraform root loop: it held the two files to exactly one differing line — the root loop, with the one root the real loop does not name yet appended, `compute` when it was written and `workspace` while W3's copy was staged — and a change that is not that one line failed it by construction, which is why the three changes before this one were written here rather than staged. What it holds now is the same fact with the change named instead of the line count: the staged file may differ from the real one only inside the `shard` job, on the lines this section lists, and every one of those lines has to be the one written here — every other line of that job is compared too, so a line main changed inside it, a bound or a step, fails the guard naming the line rather than being reverted by the copy. The root loop is still checked where it matters — `TestCIWorkflowTestsEveryTerraformRoot` reads the staged file while it exists and requires it to name every root, and `TestDocsComputeBackendCIReachMatchesTheTree` requires its loop to name `compute` — so a copy that dropped the `workspace` word would be caught by the first of those.

**The record of the change this file was first staged for: `compute`.** Copied in on 2026-10-17 (#504): the loop became `installation firebase repo compute`. The staged copy was removed in #508, so `images/cloudbuild_test.go` then read the real file on its own: `TestCIWorkflowTestsEveryTerraformRoot` requires the workflow it reads — the staged copy while one exists, the real file otherwise — to name every root under `deploy/terraform/gcp/roots/`, and `TestStagedCIWorkflowIsTheRealOnePlusTheShardTimings` skips while no staged copy is present.

**What had to move with the 2026-11-08 staging, and did.** The staged file itself; this document's opening line, which names the pending files and their count; `website/README.md`'s last paragraph, which owns the site's half of the same sentence (`website/test/readme.mjs` and `internal/cli/docs_desktop_console_test.go`'s `TestConsoleLinuxStagingTellsTheOwnerWhatToCopyWhere` hold both to this directory); `internal/cli/docs_compute_backend_test.go`'s `TestDocsComputeBackendCIReachMatchesTheTree`, which refused the staged file's existence while `docs/compute-backend/implementation-plan.md`'s Global Constraint 3 said that plan re-stages nothing — the plan's constraint is amended to say what is true now (a staged copy is here again, for another work's root, and its loop still names `compute`); and `images/cloudbuild_test.go`'s staged-copy guard, which had `compute` written into it and now reads the missing root out of the tree. `CONTRIBUTING.md:25` and `:32` are not moved by the staging itself — they go false when the file is copied in, so they belong in the owner's commit, as before.

**Applied: the `internal/runner` package's test timeout (2026-10-23, 0.10.2; moved onto the sharded runners 2026-11-11, where the shard steps run `-timeout 40m` under the shard job's `timeout-minutes: 60`, and since 2026-11-22 that job's matrix is the selector's own output rather than a fixed list of runners — `runner-0` and `runner-1` are not legs any more (`## ci.yml`); what follows is the original request).** CI's `test` job has one test step, `- run: go test -race -timeout 20m ./...`, which gives every package the same 20 minutes. `internal/runner`'s own suite takes about 25 minutes under `GOFLAGS=-p=2`, and a package that overruns `-timeout` is killed and reported as a panic, not as a failing test, so that package can time out in CI as it does for a contributor running the documented `go test -race ./...` (whose `-timeout` is go's 10-minute default).

**What the owner changes**, in the `test` job: that one step becomes the two below, and the job's own cap rises with them.

    - run: go test -race -timeout 20m $(go list ./... | grep -v /internal/runner)
    - run: go test -race -timeout 40m ./internal/runner/...
    timeout-minutes: 60   # the job line, which reads 30 today

**The cap has to rise, or the bound can never fire — the first writing of this section said otherwise and was wrong.** `timeout-minutes: 30` bounds the whole job, all of its steps together, so a second test step carrying `-timeout 40m` sits under a 30-minute ceiling: the job is killed first and the package's own bound never has a chance to speak. The two steps also run one after the other, where the single `go test ./...` ran the packages in parallel, so the runner step begins with 30 minutes minus everything before it — gofmt, the six `go vet` runs and the other packages' step — which is about the 20 minutes it has today, the state this change exists to leave. 60 leaves the earlier steps, the other-packages step and the runner package's own 40 minutes room. (Giving every package the longer bound instead, `- run: go test -race -timeout 40m ./...`, is one line rather than two, but it needs the same raised cap and makes a hung package take 40 minutes to be killed rather than 20.)

**Why that is written here instead of staged as a copy of the file, which is what this directory is for.** A staged copy carries one change on one line, and this change is on another line than the one W3 stages; when this was written the staged path was pinned to the compute-root state besides, and neither guard was a run's to move — both were rewritten for W3's staging, as the bullets below say:

- `internal/cli/docs_compute_backend_test.go`'s `TestDocsComputeBackendCIReachMatchesTheTree` **read the staged path as a refusal** while `docs/compute-backend/implementation-plan.md`'s Global Constraint 3 said the staged request it recorded had been applied to the workflow instead and nothing was re-staged: the file and the plan could not both be right, so the check named both. It was rewritten on **2026-11-08**, when W3's copy arrived — the staged loop is now read as a second place the loop is written down and must still name `compute` — so a copy staged for *this* change would pass it. The two changes are different lines of the same file, and the staged copy may carry one of them only.
- `images/cloudbuild_test.go`'s staged-copy guard held the staged line to `compute` appended to the real loop. Since **2026-11-08** it reads the missing root out of the tree instead (`TestStagedCIWorkflowIsTheRealOnePlusTheShardTimings`), so a copy staged for a change on another line — this timeout, say — fails it, which is the same answer as before. Since **2026-11-15** that guard admits the `shard` job's own change instead of a single line, and a copy staged for a change anywhere else in the file still fails it; the section's opening says what it holds now.

Re-staging `ci.yml` for the timeout therefore means a file carrying **two** changes, and the guard above admits one: it is written down here rather than staged for that reason, and W3's staging did not change it. The owner can apply the change above by hand. `CONTRIBUTING.md` and `docs/dogfooding.md` name the same bound for the local case, so the package is run with it either way. **`internal/cli/docs_runner_timeout_test.go` holds this section, those two sentences and `.github/workflows/ci.yml` to one another in both directions**: it reads whether CI gives `internal/runner` a bound of its own out of the workflow, and fails whichever way the two disagree — the documents still calling the change outstanding once CI carries it, or claiming CI carries it while the workflow does not — so applying the change without these three documents is what goes red, and so is editing them without applying it. It also checks, while CI carries the bound, that the job's cap is above it, which is the way this change goes wrong silently: the step's `-timeout` under a job that dies first.

**Applied on 2026-10-30, not outstanding: a second change to `ci.yml`, written in this section rather than staged for the reason above (the review of #1338), was copied in by the coordinator on the owner's word, and the `terraform` job's last step now runs `./internal/infra/... ./deploy/terraform/...`; what follows is the record.** The `terraform` job's last step runs `go test -tags terraform ./internal/infra/...`, and no job in `.github/workflows/` runs `./deploy/terraform/...` under any tag: the `test` job's `go test ./...` reaches the package **untagged** — that is `terraform_test.go` and `secret_readers_test.go` — while the two tests in `deploy/terraform/proxied_git_test.go`, the proxied-git flip list's (B1.8, D500, G9), carry `//go:build terraform`, so CI **type-checks** them — the `vet` job runs `go vet -tags terraform ./...` (.github/workflows/ci.yml:60) precisely to keep the tagged tests from rotting — but no step *runs* them. The review of #1338 asked for the step to name both trees.

**What the owner changes**, in that job's last step — one line, `run:` only:

    - run: go test -tags terraform ./internal/infra/... ./deploy/terraform/...

The comment above it ("The tf wrapper's tests against a real terraform binary.") names no package, so it stands as it is. **The command is verified green on this branch**, on 2026-10-30: `GOFLAGS=-p=2 go test -tags terraform ./internal/infra/... ./deploy/terraform/... -count=1` passes all five packages, `deploy/terraform` among them.

**Why this one is written down and not staged as a copy of the file, which is what this directory is for.** Staging the staged `ci.yml` reddens three checks, and the file that would have to move with the third is not a run's to move:

- `internal/cli/docs_compute_backend_test.go`'s `TestDocsComputeBackendCIReachMatchesTheTree` failed the moment the staged `ci.yml` existed at all, because `docs/compute-backend/implementation-plan.md`'s Global Constraint 3 recorded that the design's staged `ci.yml` request was applied to the workflow instead and nothing was re-staged. **Both were rewritten on 2026-11-08, by W3's staging**, to the reading that holds now: a staged copy is a second place the loop is written down, and its loop must still name `compute`.
- `images/cloudbuild_test.go`'s staged-copy guard held the staged file to exactly one differing line — the Terraform root loop — and, since 2026-11-08, to the root that loop does not name (`TestStagedCIWorkflowIsTheRealOnePlusTheShardTimings`) rather than to `compute` by name; so a copy differing on the `go test` line instead fails it. It holds the `shard` job's change rather than a line count since **2026-11-15**, which is the section's opening; a copy differing on the `go test` line still fails it.
- `internal/cli/docs_desktop_console_test.go`'s `TestConsoleLinuxStagingTellsTheOwnerWhatToCopyWhere` derives the pending set from this directory and requires this document's opening line **and** the last paragraph of `website/README.md` to name exactly it (the site's half is `website/test/readme.mjs`, in Node). A newly staged `.yml` therefore forces an edit to `website/README.md`.

The third is the wall rather than the first two: **any** new staged workflow file has to be named in `website/README.md`. Nothing in the tree forbids editing that file — `.claude/rules/website.md` governs the edits it does allow (`npm run check`, never deploy) rather than barring them — so this one is a constraint of the run and not of the repository: the brief a 0.14.0 run works under lists `website/**` among the paths it may not touch. A run not under that brief can stage this file normally; under it, the owner applies the line above by hand, and nothing they have to do differs either way.

**Everything that has to move with it when it is staged, and did when W3 staged it.** The copy is the copy of the staged `ci.yml` into `.github/workflows/ci.yml` followed by a `git rm` of the staged copy, **re-based on the live `.github/workflows/ci.yml` first** — a staged copy is a snapshot, and copying a stale one in silently reverts every edit main made to `ci.yml` since it was staged. The two guards above and `docs/compute-backend/implementation-plan.md`'s Global Constraint 3 were rewritten in W3's change, and this document's opening line and `website/README.md`'s last paragraph because the file is staged at all. `CONTRIBUTING.md:25` and `:32` — read at those line numbers by `internal/cli/docs_contributing_cla_test.go` — are not moved by the staging itself, which leaves them green; they go false when the file is copied in, so they belong in the owner's commit. **What W3's staging did not carry is either of the two changes written above** — the `internal/runner` bound and the tagged-test step were not in it, and the copy W3 staged added the `workspace` word only. Stacking one of them on it would have failed the staged-copy guard as it then was, which admitted exactly one differing line; the copy staged since **2026-11-15** is the `shard` job's change instead, and the guard admits that change and nothing else, so a copy staged for one of them alone fails it too.

**The change outstanding now, a third one: the enterprise Terraform roots are never validated in CI (2026-11-09, S3.5; widened to all four roots on 2026-12-02, D3647).** `ee/identitysvc/terraform` and `ee/identitysvc/rootkey/terraform` are the identity service's two roots, and `ee/keyservice/terraform/` holds the key service's two — the environment's key ring with its one licence-signing key and the signer role, and the API and the minter with their identities. No job validates any of the four, and the key service's suite, `ee/keyservice/terraform/infra_test.go`, a `//go:build terraform` file, is not run. The `test` job's `go vet -tags terraform ./...` (.github/workflows/ci.yml:60) **type-checks** that suite, so it cannot rot into not compiling, and its own `go test -race ./...` is untagged, so it compiles the package to no test at all; the `terraform` job's `terraform fmt -check -recursive deploy/terraform` covers the other tree, its root loop covers the five roots under `deploy/terraform/gcp/roots/`, and its last step names `./internal/infra/... ./deploy/terraform/...`. So a push to main can widen the signer role, hand the signer grant to another account, flip the minter's `invoker_iam_disabled`, or break a root the owner applies by hand, with every check green — the suite and the four `validate` runs that would refuse each are simply never invoked. **Written in this section rather than staged as a copy of the file**, for the reason the two changes above give: staging the staged `ci.yml` made `TestDocsComputeBackendCIReachMatchesTheTree` fail, because the plan's Global Constraint 3 recorded that the design's staged request had been applied to the workflow instead and nothing was re-staged, and `TestStagedCIWorkflowIsTheRealOnePlusTheShardTimings` held a staged copy to the one line W3's staging carried — both were re-verified red on 2026-11-09 by staging the file with exactly the change below and running the two tests, then removing it. Neither wall is what it was: the compute-backend guard was rewritten on 2026-11-08 and now reads a staged copy's loop as a second place the loop is written down, which must still name `compute`, and the staged-copy guard has admitted the `shard` job's change rather than a line count since **2026-11-15** — so the change below is still written here, since a copy staged for it alone differs from the real file outside that job, which the guard refuses.

**What the owner changes**, in the `terraform` job: a format step over the whole `ee` tree, a loop over its four roots, and one more package on the last step's command.

    - run: terraform fmt -check -recursive ee

    # The enterprise roots: projects the owner applies with their own
    # credentials, never an installation (§3.4 of the design). No `terraform
    # test` step of its own — the key service's tree carries no .tftest.hcl,
    # its suite is the Go file the last step runs. The data directory stays
    # outside the tree for a second reason here: the licence-notice tests walk
    # ee/, and a provider directory under it would land in that walk.
    - name: validate the enterprise roots
      run: |
        for r in ee/identitysvc/terraform ee/identitysvc/rootkey/terraform ee/keyservice/terraform/keyring ee/keyservice/terraform/services; do
          [ -d "$r" ] || { echo "no Terraform root $r" >&2; exit 1; }
          export TF_DATA_DIR="$RUNNER_TEMP/tf-$(echo "$r" | tr / -)"
          terraform -chdir=$r init -backend=false -lockfile=readonly -input=false
          terraform -chdir=$r validate
        done

    - run: go test -tags terraform ./internal/infra/... ./deploy/terraform/... ./ee/keyservice/...

The first line is the one step that needs nothing but the binary; it goes beside the `deploy/terraform` format step rather than widening it, so a failure names the tree that drifted. The `-chdir` form is the one the `deploy/terraform` loop uses in its own shape, and `-lockfile=readonly` is what makes the four committed `.terraform.lock.hcl` files the ones init uses — without it a provider update would be absorbed on a runner and never seen. `tflint` and `deploy/terraform/scan.sh` are scoped to `deploy/terraform` and this change does not extend them: the enterprise tree is linted by nothing, which is a gap this section records rather than closes.

**The command is verified green**: on the run that wrote the key service's half (2026-11-09), `terraform fmt -check -recursive ee/keyservice/terraform` prints nothing, `terraform -chdir=ee/keyservice/terraform/{keyring,services} init -backend=false -lockfile=readonly -input=false` and `validate` both succeed with terraform 1.16.4 and no credentials, and `GOFLAGS=-p=2 go test -tags terraform ./ee/keyservice/... -count=1` passes; the two identity service roots are verified the same way by the change that adds `ee/identitysvc/rootkey/terraform/.terraform.lock.hcl`, whose `-lockfile=readonly` init would otherwise fail. Until it is applied, the suite runs where the plan's command runs it — a contributor's own machine, with the tag — and nowhere else.

## `core-without-ee.yml`

**Status: `core-without-ee.yml` is applied, not pending.** It is licensing plan task **L1.7**: the check that the core builds and passes its tests with `ee/` deleted, which is the claim `LICENSING.md`, `ee/README.md` and the boundary tests under `internal/eeboundary/` all rest on. `ee/` is reserved for future organisation features under their own licence, and the one thing no test in this repository can do is delete the directory and run the suite without it — that needs a runner. One job, `core-without-ee`, on `ubuntu-latest`, `contents: read`, **no environment and no secret at all**, `timeout-minutes: 90`, every action pinned by full commit SHA: `rm -rf ee` (the deletion is never committed — it is the checkout's own working tree, which is why the job needs no write scope), then `go build ./...` and `go vet ./...` **with the default build tags**, then the tests in two steps.

**Why the tests are two steps.** The suite is one command's worth of work except for `internal/runner`, whose package takes about 25 minutes under `GOFLAGS=-p=2` and needs the 40-minute bound `CONTRIBUTING.md` gives it; running the package twice would double the job and put it under the wrong bound. So step A runs everything else at `-timeout 30m` and excludes the package, and step B runs `./internal/runner/...` at `-timeout 40m` alone, with no skip.

**Step A's `-skip` is the whole point of the file, and it is a list this repository owns.** The tests that read the real `ee/` — the ones that go through `readRealEE` in `internal/cli/docs_ee_repo_test.go` — would fail on the deleted folder. That helper's file holds the exact list, `eeReadingTests`, and step A skips exactly those names and nothing else, so the two cannot drift: `TestDocsCoreWithoutEEWorkflow` fails unless the workflow's `-skip` alternation is `eeReadingTests`, in order, character for character. A new test that reads the real `ee/` joins the list and this workflow in the same change, and a test that stops reading it leaves both. Nothing under `internal/eeboundary/` is ever skipped: those tests plant their own trees under `t.TempDir()` and read nothing from the repository's `ee/`.

**No step passes a build tag.** `cmd/fugaro/ee_on.go` is the one core file allowed to import `ee/`, it carries `//go:build ee`, and the release sets no tag at 0.11.0 (D303 as amended) — so this job builds and tests the untagged core, which is exactly the binary the 0.11.0 release ships.

**It runs on a push to `main` and on a manual dispatch, and its `name:` is `core-without-ee`**, so `gh workflow run core-without-ee` finds it. The cost is a run about as long as `ci.yml`'s `test` job, on pushes to `main` only: the file is not in `scripts/release-gate.sh`'s list and gates nothing.

**To move it in**, from the repository root — **with `ee-edition.yml`, which is due with it** (see `## ee-edition.yml` below): G1 is one claim with two halves, the core builds without `ee/` and the tagged edition builds with it, so the pair moves in one commit, and one commit is what the follow-up count below assumes.

```sh
git mv docs/pending-workflows/core-without-ee.yml .github/workflows/core-without-ee.yml
git mv docs/pending-workflows/ee-edition.yml .github/workflows/ee-edition.yml
git commit -m "workflows: build and test both editions"
gh workflow run core-without-ee --ref main
gh workflow run ee-edition --ref main
```

**The `git mv` is load-bearing**, as the `git rm` is for `images.yml` and `shared-tests.yml`: while the staged copy exists `TestDocsCoreWithoutEEWorkflow` reads *it*, so leaving it in place would freeze those checks on its bytes and hide a later edit — including a deletion — to the file that runs.

**Two follow-up edits belong in that commit**, because two sentences count the files still pending here and both are held to the directory: this document's opening line (`TestConsoleLinuxStagingTellsTheOwnerWhatToCopyWhere`) and the last section of `website/README.md` (`website/test/readme.mjs`, which reads the whole flattened page). Both go from **four** to **two**, and drop this file's name and `ee-edition.yml`'s, because the two move in together (see `## ee-edition.yml` below); the opening line is then:

```
**Two files are pending: `images.yml`** (the credentials service's image leg, credentials-service plan Task C1.14; see `## images.yml` below) **and `console-windows.yml`** (the console's Windows installer pack, 2026-10-20 — a release-time job, not a pull-request check; see `## console-windows.yml` below).
```

Read the count and the names off `docs/pending-workflows/` before you write them: another staging may have landed beside this one, and the directory is what both checks read.

**Not verified.** The file has never run. What is verified offline is its text — the trigger surface, the permissions, the pins, the timeout, the deletion before the build, the two test steps and the `-skip` list — by `TestDocsCoreWithoutEEWorkflow`. That the suite is green with `ee/` gone, and that `go build` and `go vet` need no tag, is what the first real run shows, and that run is yours to start after the copy-in.

## `ee-edition.yml`

**Status: `ee-edition.yml` is applied, not pending.** It is ee-reorg plan task **E1.6**: the other half of G1, the check that the **tagged** edition — the one `//go:build ee` compiles, where `cmd/fugaro/ee_on.go` is in the build and the `ee/` packages are assembled into the command tree — still vets, tests and builds. `core-without-ee.yml` above proves the untagged core survives the directory's deletion; neither of the two proves the edition an Enterprise installation ships, and only a runner can. One job, `ee-edition`, on `ubuntu-latest`, `contents: read`, **no environment and no secret at all**, `timeout-minutes: 30`, every action pinned by full commit SHA: `go vet -tags ee ./...`, then the `ee/` packages' tests, then `go build -tags ee ./cmd/fugaro`.

**It is a file of its own rather than a job in `ci.yml`.** A staged the staged `ci.yml` turns `TestDocsComputeBackendCIReachMatchesTheTree` red — the compute-backend plan's Global Constraint 3 says its staged request was applied to the workflow instead and nothing was re-staged — and `images/cloudbuild_test.go` reads that path. So the tagged edition is a second staged file, not a staged `ci.yml`.

**What each step checks.** `go vet -tags ee ./...` and `go build -tags ee ./cmd/fugaro` both hand the go tool the `ee` tag, which is what makes them a check on the tagged edition rather than the untagged one — once a file carries the constraint (the next paragraph says what is true until one does) — and the step that fails is the one that catches `ee_on.go` or an `ee/` package that stops compiling under the tag. The `ee/` test step carries **no** tag on purpose: the packages under `ee/` build without `//go:build ee` (only `cmd/fugaro/ee_on.go` carries it), so they are tested in the default build too, which is where the core's own suite sees them once an E2.x move puts one there.

**Both tagged steps are vacuous until a file carries the tag, and that has to be read as a temporary state rather than a claim.** No file in the tree carries `//go:build ee` as E1.6 lands — `cmd/fugaro/ee_on.go` is E1.5's, and the `ee/` packages are the E2.x moves' — so today `-tags ee` selects nothing and the two steps compile exactly the untagged tree: they would pass whatever the tagged edition does, and they prove nothing about it yet. They are staged anyway because they are what the file *is*, and E1.5/E1.1 are the tasks that give them something to compile: the first file with the constraint makes them the real check, with no edit to this file. Until then their value is that they cannot be forgotten — the steps are already in the staged file the owner moves in, rather than in a follow-up staging the edition change would have to remember.

**The `ee/` test step is guarded, and that guard is the one line to read before editing the file.** `ee/` holds no Go package yet — E1.5's assembly file and the E2.x moves add the first ones — and `go test ./ee/...` exits non-zero on a directory with no packages ("no packages to test"). The step lists what is there with `go list ./ee/...` and, when the list is empty, says so in the log and exits zero rather than failing; it never reports a pass it did not run, because the real `go test ./ee/... -count=1` runs the moment a package exists. The guard goes away with the first package under `ee/`.

**It runs on a push to `main` and on a manual dispatch, and its `name:` is `ee-edition`**, so `gh workflow run ee-edition` finds it. Like `core-without-ee.yml` it is not in `scripts/release-gate.sh`'s list and gates nothing.

**`core-without-ee.yml` is due with it.** G1 is one claim with two halves — the core builds without `ee/`, and the tagged edition builds with it — so the owner moves both files in one commit, and this file's arrival is what makes the pair due. The plan's OWNER-RUN line is the two `git mv` commands below; from the repository root:

```sh
git mv docs/pending-workflows/ee-edition.yml .github/workflows/ee-edition.yml
git mv docs/pending-workflows/core-without-ee.yml .github/workflows/core-without-ee.yml
git commit -m "workflows: build and test both editions"
gh workflow run ee-edition --ref main
gh workflow run core-without-ee --ref main
```

**The `git mv` is load-bearing**, as the `git rm` is for the other staged files: while a staged copy exists `TestStagedCIBuildsBothEditions` reads *it* (and `TestDocsCoreWithoutEEWorkflow` reads `core-without-ee.yml`'s), so leaving a staged copy in place would freeze those checks on its bytes and hide a later edit — including a deletion — to the file that runs.

**Two follow-up edits belong in that commit**, the same two sentences `## core-without-ee.yml` names: this document's opening line (`TestConsoleLinuxStagingTellsTheOwnerWhatToCopyWhere`) and the last section of `website/README.md` (`website/test/readme.mjs`, which reads the whole flattened page). Both go from **four** to **two** and drop both this file's name and `core-without-ee.yml`'s, leaving `images.yml` and `console-windows.yml`; `## core-without-ee.yml` above carries the resulting opening line. Read the count and the names off `docs/pending-workflows/` before you write them: another staging may have landed beside these two, and the directory is what both checks read.

**Not verified.** The file has never run. What is verified offline is its text — the trigger surface, the permissions, the pins, the timeout, the two tagged steps, the untagged test step and its guard — by `TestStagedCIBuildsBothEditions`. That the tagged tree vets and builds, and that `go test ./ee/...` is green once a package is there, is what the first real run shows, and that run is yours to start after the move.

## The comment-only fragments

Six files here are **fragments, not workflows**:
`website-promote-comments.md`, `mobile-release-comments.md`,
`console-release-comments.md`, `console-linux-comments.md`,
`console-tests-comments.md` and `console-windows-comments.md`. Each one holds
comment text an applied workflow file needs, and nothing else: **no executable
line changes in any of them.**

The first three carry the text `.github/workflows/website-promote.yml`,
`.github/workflows/mobile-release.yml` and `.github/workflows/console-release.yml`
need after the owner removed the required reviewer from `website-live`,
`console-release` and `mobile-release` on **2026-11-07** (the dated note at the
top of this page). The fourth corrects one comment of
`.github/workflows/console-linux.yml`: it said
`electron-v<version>-linux-x64.zip` was one of **three** hashes
`build.electronDownload.checksums` pins, and the block gained a fourth,
`electron-v<version>-win32-x64.zip`, on **2026-11-09** — the pin the console's
Windows work landed ahead of the leg that will download it
(docs/console-windows/implementation-plan.md T-B3, and
`console/test/unit/fuses.test.ts`, which holds the block to the lockfile-pinned
package's own `checksums.json`).

The comment `#3566` invalidated on **2026-11-22** is one comment **four** applied
files carry — `.github/workflows/console-tests.yml`, `console-release.yml`
(twice), `console-linux.yml` and `console-windows.yml` — and it called
`console/package.json`'s `engines.node` an exact pin that
`test/unit/pinning.test.ts` keeps. The field became `>=22.23.3 <23`, a floor and
the next major as its ceiling, and the test carves the field out of the
exact-pin rule for it. A fragment is named for the one workflow it splices into
(`TestCommentFragmentBlocksMatchTheirWorkflowFile` reads the target out of the
name), so the correction is staged where each target's own fragment sits:
`console-tests-comments.md` and `console-windows-comments.md` are new for those
two files' copies of the comment, and the third and the fourth above — the ones
already staged for `console-release.yml` and `console-linux.yml` — carry it as a
second replacement each. That is why those two are titled for two changes rather
than one.

They are `.md` and not `.yml` on purpose. A `.yml` file here is enumerated as a
pending workflow by `internal/cli`'s docs tests and by `website/test/readme.mjs`
— both read every `.ya?ml` in this directory — and it would have to be named in
this document's opening line, in `website/README.md`, and, for `console-release`,
would break the byte-identity clause between the two copies of that file; none of
which is a true statement about a comment correction. Because they are `.md`,
both counts on this page and the site's README stay as they are, and none of
them is a workflow anyone owes a copy-in.

**Applying one is an edit, not a copy.** Each file quotes the block to find and
the block to put in its place. After the edit, prove that no executable line
moved — the command is in each file, and it must print nothing:

```sh
git diff -U0 -- .github/workflows/<the file> \
  | grep -E '^[+-]' | grep -v -E '^(\+\+\+|---)' | grep -v -E '^[+-][[:space:]]*(#|$)'
```

Every changed line is then a comment or a blank one. Delete the fragment
(`git rm docs/pending-workflows/<the fragment>.md`) in the same commit: there is
no byte-identity clause that needs it kept, and a fragment whose change has been
applied is a stale instruction.

**That commit also owes this page its references back, and no test can catch it
if it does not.** A fragment is `.md` precisely so that neither enumerator reads
it (`internal/cli/docs_desktop_console_test.go` and `website/test/readme.mjs`
both walk this directory for `.ya?ml`), which means a commit that deletes a
fragment and leaves this page naming it is green and wrong — and following a
fragment's own `git rm` line exactly as written lands that commit. Three edits
go with it, and each of the 2026-11-07 fragments repeats them in its own "How to
apply" so the two halves of the procedure cannot part:

1. **The opening line's second sentence is this directory's list of the files
   that are not workflows, and a copy-in drops the name it applied.** That is the
   one beginning *Seven further files here are not workflows at all*: applying a
   fragment — its `git rm` and all — takes that fragment's name out of the list,
   and once the six comment-only ones are gone the sentence keeps
   `ci-hygiene.yml.snippet` and drops the rest, so the opening states the two
   pending files, the two files kept by design and that snippet, and names
   nothing that is no longer in this directory.
2. **This whole section goes with the fragment applied last**, whichever of the
   six it is — `## The comment-only fragments`, down to the line before
   `## Before you copy: check the action pins`.
3. **The dated note at the top of this page loses the clause that points
   here.** Its last sentence is *Every sentence below that says a person
   approves a deployment … and `## The comment-only fragments` below holds the
   corrections for those comments*; with the section deleted the pointer has
   nowhere to go, so end that sentence at *still carry the old text*. The rest
   of the note stays — it is the record of the 2026-11-07 change, and
   `docs/release.md` states the same thing for the environments.

**`console-linux-comments.md`, `console-tests-comments.md` and
`console-windows-comments.md` are the exceptions to the shape above.** They are
not part of the 2026-11-07 reviewer change, and two of their targets have **no
staged twin**: applying `console-linux-comments.md` or
`console-windows-comments.md` is the edit and the `git rm`, with no `cp` step and
no byte-identity clause to keep, while `console-tests.yml` has one, so that
fragment carries the same `cp` step `console-release-comments.md` does. Each of
the three says so in its own "How to apply" and repeats the one of the three
reference edits above that its own commit owes; the exception paragraph here is
not one of them, and it goes with the last of the three to be applied.

The console's fragment is applied to **both** copies of that file. The staged
`docs/pending-workflows/console-release.yml` and the applied
`.github/workflows/console-release.yml` must stay byte-identical
(`TestDocsConsoleReleaseWorkflowIsStagedAndPinned`), and a change to one of them
alone reddens that test and, through it, every release tag — so after editing the
applied file, make the staged twin the same text:

```sh
cp .github/workflows/console-release.yml docs/pending-workflows/console-release.yml
git add docs/pending-workflows/console-release.yml
git rm docs/pending-workflows/console-release-comments.md
```

The same correction is written in prose in `docs/release.md` ("What fences a
release now"), `docs/website/preview-promote.md`,
`docs/mobile/eas-signing-runbook.md` §9 and §10, and
`docs/desktop-console/spec.md` §9.4, which is where a reader who is not
editing a workflow will meet it.

## Before you copy: check the action pins

**Two comments in the applied console workflows spell the Linux artifacts `linux-x64`, and the correction is yours to make at a copy-in.** A published release showed what `electron-builder` actually writes — the target's own word for the architecture, so `Fugaro.Console-X.Y.Z-linux-x86_64.AppImage` and `Fugaro.Console-X.Y.Z-linux-amd64.deb` — and that release corrected `docs/desktop-console/spec.md` §7.6, `docs/release.md` and `console/README.md` on 2026-10-24. `.github/workflows/console-release.yml` and `.github/workflows/console-linux.yml` still carry a comment saying `linux-x64` — one line each, and the first of the two is duplicated in the staged copy here, since the two are byte-identical — and no agent run may edit `.github/workflows/` — GitHub refuses the push — so it waits for you: when you next copy `console-release.yml` in, write the two real names into **both** copies in the same commit, the staged one here and the applied one, because `TestDocsConsoleReleaseWorkflowIsStagedAndPinned` requires the two to be byte-identical, and correct `console-linux.yml`'s comment in that same commit.

Dependabot does not watch this directory, and `next` can lag `main`'s Dependabot bumps of the workflow files, so a staged file's pins can differ from the ones `main` has moved to. `TestActionPinsAreFullSHAs` requires every `uses:` **here** to be a full commit SHA; once a staged file is copied in and gone from here, the same test also requires its pins to agree with the other workflows' — `images.yml` is that test's subject, so that comparison is live for it. `TestSharedTestsWorkflowIsStagedAndPinned` requires the same of the pending `shared-tests.yml` (full SHAs, each with its `# vX.Y.Z` beside it). Before copying, compare `grep -h 'uses:' .github/workflows/*.yml docs/pending-workflows/*.yml | sort -u` and keep the NEWER SHA for each action (verify it against the upstream tag with `gh api repos/<owner>/<repo>/git/ref/tags/<tag>`), so the copy never downgrades a pin.

## `ci-hygiene.yml.snippet`

**Status: the snippet is staged and pending.** It is not a workflow of its own
and never becomes one: `ci-hygiene.yml.snippet` holds the two lines of a step,
`- name: hygiene` / `run: scripts/ci-hygiene.sh`, that go into
`.github/workflows/ci.yml`'s `check` job immediately after its last step
(`- run: go vet -tags firebase ./...`). It was staged on **2026-11-13**, by the
run that added `scripts/ci-hygiene.sh`, because no agent run may push a
`.github/workflows/**` change and GitHub refuses the push — the same reason
every other file here is staged.

**What the step runs.** `scripts/ci-hygiene.sh`, one bash script run from the
repository root with nothing but git and awk behind it, over the three
mechanical hazards that took `main`'s CI red over 2026-11-10..13:

- **Rule 1 fails the job** on a tracked file whose name ends in `-E`, `.orig`,
  `.bak`, `.rej` or `~`, read out of `git ls-files` so it is exactly what a
  commit would carry. Those are `sed -i`'s and every patch tool's leftovers: a
  pull request committed two of them in the week of 2026-11-10, they carry no
  licence notice, and `TestEEFilesCarryTheNotice` and `TestDocsEELicensed`
  failed `main` for files nobody meant to commit. The tree this check was first
  run on had one too — `internal/credsvc/slip_pool_test.go-E`, a copy of an
  older revision of the test beside it, committed by `0518e343` — and it was
  removed in the same branch as the check.
- **Rule 2 reports and does not fail** on a `_test.go` literal-year
  `time.Date(20NN, …)` inside a function that also reaches the process clock —
  through `time.Now()` in the same function, or through a fixture built with
  nothing but the test (`newX(t)`), which is how the clock gets chosen for it.
  The window is the enclosing function, 40 lines either side of the instant:
  the failure it is modeled on is `TestRotateReturnsAFreshPair`, which minted
  and rotated at a fixed `2026-11-06` instant while its store read the process
  clock, and which stopped passing on **2026-11-13** once the family's 7-day
  idle bound had passed for real (`11fb8575`).
- **Rule 3 reports and does not fail** on a `_test.go` assertion that bounds
  `time.Since(...)` by a literal duration under 60s. Every Go package of this
  module runs under `-race` in the `shard` job, and a bound tight enough to
  mean something on an idle machine is tight enough to miss on a shared runner:
  `TestRedactPassesAreBounded` failed for exactly that, and its fix was to
  compare the cost of a log against the cost of one a quarter its size rather
  than against a number of seconds.

Rules 2 and 3 report rather than fail because most of what they find is not a
bug: a fixture that pins its own clock a line later looks the same to a shell
script as one that never did. The script prints one `warn:` line per hit and
says so in its summary; promoting either rule to a failure is the one-line
change its own header describes, once the tree it reports on is clean.

**The counts, so that whether a rule is promoted is a decision a reader makes
from this page rather than from a pull request's list.** Staged against
the tree of **2026-11-13**, the script printed **80** rule 2 warnings and **32**
rule 3 ones, and exited 0 with `ci-hygiene: clean (112 report-only warning(s))`.
The 80 split by which signal fired: **13** where the window holds `time.Now()`
and **67** where it holds a fixture built with no clock (`newX(t)`), which is the
noisy half of the heuristic. The line numbers below are a snapshot of that day,
and they move with the code under them: `bash scripts/ci-hygiene.sh` prints the
current list, and it is the one to read before promoting a rule.

Rule 2, the 13 hits whose window holds `time.Now()`:

`ee/graph/source_orchestrator_test.go:825`;
`internal/cli/doctor_brokering_test.go:1706,1724,2318,2324`;
`internal/cli/managed_status_test.go:399`; `internal/cli/runs_test.go:2453`;
`internal/cli/stats_test.go:737`; `internal/rtdb/clock_test.go:28,29,46,61,81`.

Rule 2, the 67 hits whose window holds `newX(t)`:

`ee/coordinator/mcpauth/tool_state_test.go:295,390`;
`ee/graph/cli/graph_test.go:611,722,776,908`;
`ee/report/cli/report_test.go:228,913,981`; `ee/report/cli/runid_test.go:43`;
`internal/budget/rollover_test.go:202,207,213,838`;
`internal/budget/session_test.go:458,508`; `internal/cli/api_test.go:412`;
`internal/cli/cloudrun_golden_test.go:43`;
`internal/cli/diagnose_test.go:659,706,882`;
`internal/cli/doctor_brokering_test.go:1748,1774,1800`;
`internal/cli/estimate_test.go:297`;
`internal/cli/issue_mine_test.go:237,242,248,255,757`;
`internal/cli/runs_digest_test.go:103,197,255,272,273,320,321,373,448,511,512,513,557,558,560,821,827,831,943,959,1155,1199,1234`;
`internal/cli/runs_group_test.go:272`;
`internal/cli/shortid_sweep_test.go:216`;
`internal/creds/mergemint_test.go:140,186,232,287,321,340`;
`internal/runner/mutation_test.go:742`;
`internal/runner/reviewartifact_test.go:218`;
`internal/runstore/runstore_test.go:349,1035,1230,1359`.

Rule 3, the 32 hits, each with the bound its assertion uses:

`internal/agent/agent_test.go:145` (5*time.Second);
`internal/budget/session_test.go:947` (400*time.Millisecond);
`internal/claudeplugin/claudeplugin_test.go:143` (10*time.Second);
`internal/cli/cancel_test.go:546` (300*time.Millisecond);
`internal/cli/layer_resolve_test.go:163` (2*time.Second);
`internal/cli/propagation_retry_test.go:630` (30*time.Second);
`internal/cli/run_test.go:717` (4*time.Second);
`internal/cli/updatewarn_test.go:622` (500*time.Millisecond);
`internal/cli/watch_queued_scan_test.go:184` (2*time.Second);
`internal/cli/watch_queued_test.go:494` (5*time.Second);
`internal/e2e/budget_test.go:276` (40*time.Second);
`internal/gateway/gateway_test.go:581` (5*time.Second);
`internal/gateway/lease_test.go:530` (2*time.Second);
`internal/gateway/oauth_test.go:438` (5*time.Second);
`internal/gateway/retry_test.go:688` (5*time.Second);
`internal/gateway/route_test.go:300` (2*time.Second);
`internal/headroomproc/headroomproc_test.go:217` (5*time.Second);
`internal/infra/workdirlock_test.go:206` (2*time.Second);
`internal/mirror/mirror_test.go:727,777` (5*time.Second, 10*time.Second);
`internal/procgroup/procgroup_test.go:47,64,102` (5*time.Second);
`internal/projectpolicy/match_test.go:334` (100*time.Millisecond);
`internal/runner/artifact_test.go:3244,3493` (20*time.Second, 1*time.Second);
`internal/runner/backend_run_test.go:389` (500*time.Millisecond);
`internal/runner/mutation_test.go:397` (20*time.Second);
`internal/verify/verify_test.go:292` (10*time.Second);
`internal/watch/prstate_query_test.go:88` (10*time.Second);
`scripts/release_test.go:1625,1667` (30*time.Second).

**Most of the `newX(t)` half is not a bug**: a fixture whose clock is pinned a
line later, a test that only marshals a record or an instant handed to the
fixture as an argument is indistinguishable, to a shell script, from a store
that never chose its clock. If the owner would rather not read that noise, the
two ways to cut it are both in the one branch: drop the `newX(t)` signal (13
hits left), or require the fixture's variable to appear in a call beside the
instant.

**To copy it in**, from the repository root — copy the two lines into the
`check` job of `.github/workflows/ci.yml`, after its last step, and then:

```sh
git rm docs/pending-workflows/ci-hygiene.yml.snippet
git add .github/workflows/ci.yml
git commit -m "ci: run the hygiene check in the check job"
```

**That commit owes this page two edits and nothing else.** Unlike every other
staged file here, this one is not a `.ya?ml` name, so it is not counted as a
pending workflow: no pending-workflow count — not this page's, not
`website/README.md`'s, not `internal/cli`'s docs tests', not
`website/test/readme.mjs`' — moves when it is copied in, because all of them read
only `.ya?ml` files in this directory. What moves is the status line above,
which becomes **"`ci-hygiene.yml.snippet` is applied, not pending."**, and the
opening line's second sentence, which lists the files here that are not
workflows: with this one gone from the directory its name goes with it, and that
sentence becomes *Six further files here are not workflows at all* with the six
comment-only fragments (the procedure under `## The comment-only fragments` says
the same from the other direction). This section stays as the record of what the
step does.
There is no byte-identity clause for it either: the snippet is a fragment, not
a copy of the file it goes into.

**The check already runs in CI's shard job today**, before the copy-in:
`scripts/ci_hygiene_test.go` runs `scripts/ci-hygiene.sh` against this tree and
fails on a rule 1 violation, and runs `scripts/ci-hygiene_test.sh`, which drives
the script in fixture repositories in a temp git repo, under `timeout`, with a
mutation check per rule. The step staged here is what puts the check in the
`check` job beside gofmt and the vet passes — a second, plugin- and
workflow-wide place to see it fail, where a stray file is reported as a
`check`-job failure rather than as a package's test — and what a branch that
never runs the Go tests (a docs-only change skips `check` and `shard` alike)
does not get either way.

**Not verified.** The two lines have never run in the workflow: what is
verified offline is the script and its test, in fixture repositories and
against this tree. That the step runs in the `check` job is what the first
dispatch after the copy-in shows.

## `ci-test-miss-report.yml.snippet`

**Status: staged and pending.** It is not a workflow of its own and never
becomes one: it holds two additions to `.github/workflows/ci.yml` — a `failed
tests` step of the `shard` job and a `miss-report` job after `test`. It was
staged by T6 of `docs/test-level-selection/implementation-plan.md`, because no
agent run may push a `.github/workflows/**` change and GitHub refuses the push.

**What the two additions do.** The shard step writes the tests that failed in
that shard — the same `test.json` the `timings` step already reads — to
`test-failed.tsv` and uploads it as a `test-failed-<name>` artifact, beside the
`test-times-<name>` and `reads-<name>` it already uploads. The `miss-report`
job runs only when a full run had a failing shard — the nightly `schedule`, or a
dispatch with `full=true` (a selected dispatch runs what the change reaches and
never reaches here): it downloads every shard's `test-failed-*`, measures the
change since the last green full run (`gh run list --workflow ci.yml --event
schedule --status success`), and runs `go run ./scripts/test-miss-report
--failed failed --base <sha>`. The lines it prints — each a test that failed in the full run and the
labelled selection would not have run, a wrong map entry — go to the job
summary, one per line. The job never fails on a finding: a miss is a report for
a person to read, not an error (D3835).

**Why the shard, and a job of its own.** The failed names are per shard, and
the shard is where `test.json` already exists; the aggregating `test` job has
no checkout and a five-minute limit, so it is not the place (D3835). The
`miss-report` job is separate from `test` so a finding never turns the required
`test` check red.

**Not verified.** Neither addition has run in the workflow. What is verified
offline is the program and its own tests (`scripts/test-miss-report`) and the
owner-run replay, `scripts/live-checks/check1024.sh`, with its test. That the
step uploads the artifact and the job writes the summary is what the first
scheduled run after the copy-in shows.

**Copy in.** Paste both additions into `.github/workflows/ci.yml` — the step
after the `test-times-${{ matrix.name }}` upload of the `shard` job, the job
after the `test` job — commit, then delete the snippet and this section:

```sh
git rm docs/pending-workflows/ci-test-miss-report.yml.snippet
```

## `ci-live-no-trace.yml.snippet`

**Status: staged and pending (2026-12-04).** A one-line change to `ci.yml`'s `test-shard` step `go test -race`: the nightly's `strace` wrapper skips the `only: live` legs (`scripts-live-0..5`).

**Why.** Every scheduled `ci (full)` since 2026-11-28 fails those six legs in `TestLiveCheckScripts` (`expected exit N, got 0`, `'fugaro tell --help' does not name --now`), while a dispatched full `ci` on the same sha passes. The `select` job sets `trace=true` for the `schedule` event only, and the shard wraps `go test` in `strace -f --seccomp-bpf` whenever it is true, live legs included (scheduled run 47272291737, sha `a5132ac7b`, shows the strace command in the failing legs). The cause is not proven: strace perturbing the shell-script fixtures is the working theory, and this change tests it.

**Cost.** The read-map loses the reads of the live legs; they run scripts, not Go package code, so the map's packages are unaffected.

**Copy in.** Apply the edit in `docs/pending-workflows/ci-live-no-trace.yml.snippet` to `.github/workflows/ci.yml` (the `if` before `traced=(strace ...` gains `&& [ "${ONLY:-}" != live ]`), commit, check the next scheduled run, then delete the snippet and this section (a dispatch does not trace, so it cannot confirm).

## `ci-terraform-root-loop.yml.snippet`

**Status: staged and pending (2026-12-06).** A one-line change to `ci.yml`'s `terraform` job, step `validate and test the roots`: its root loop drops `repo`, the per-repository root ground-rules UO6 (D3451) deleted from `deploy/terraform/gcp/roots/`.

**Why it is urgent.** The loop refuses a root that is not there (`[ -d ... ] || exit 1`), so while it names `repo` the `terraform` job fails on every run that reaches it: the nightly `ci (full)`, any `gh workflow run ci --ref main`, and the release gate — which is why this one line has to be copied in with the merge, before the release that ships UO6 is cut. No test fails on it while the snippet is staged: `go test ./images/ -run TestCIWorkflowTestsEveryTerraformRoot` holds the loop to the tree in both directions — every root the tree holds must be named, and no other name may be — and it allows `repo` exactly while this snippet exists, so the check turns strict the moment the snippet is deleted.

**Why a snippet and not a copy of `ci.yml`.** A staged `ci.yml` may differ from the real one only inside the `shard` job (`images/cloudbuild_test.go`'s `TestStagedCIWorkflowIsTheRealOnePlusTheShardTimings`, which exists so an old snapshot cannot revert main's edits), and this change is in the `terraform` job. The two `.snippet` files beside this one are the same case: a change to one line of a workflow a run may not push.

**Copy in.** Apply the edit in `docs/pending-workflows/ci-terraform-root-loop.yml.snippet` to `.github/workflows/ci.yml` (the `for r in installation firebase repo compute workspace; do` of that step becomes `for r in installation firebase compute workspace; do`), commit, then delete the snippet and this section. The `terraform` job passes once the line is in, and `TestCIWorkflowTestsEveryTerraformRoot` turns strict with the snippet gone.
