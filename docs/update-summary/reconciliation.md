# Update summary: reconciliation

Checked on 2026-12-22 against `origin/main` at `fa76edc5db`, and against `origin/integration/0.47.0` where the two differ. **Where this file and [spec.md](spec.md) disagree, this file wins.**

## Scope

One spec, two modules. Neither depends on the other.

| Id | Owns |
| --- | --- |
| `true-summary` | Issue 1: false changes, hidden to-dos, wording |
| `stamp-raise` | Issue 2: the release lookup and what a missed raise shows |

## Assumptions

- A1. Only the update's closing summary and step lines change. `--json` fields keep their meaning, and the log keeps every line.
- A2. "Next" is `SummaryBlock.Todo`. A Next item does not change the exit code.
- A3. Converting `fugaro-rehearsal`'s `fugaro.yaml` to version 2 is not part of this work.

## What the repository already has

| Spec concept | What exists |
| --- | --- |
| The Next list | `initRun.owe` (`internal/cli/update_access.go`) adds a line; `summaryBlock` (`update_screen_summary.go`) also reads each step's `Todo` |
| A warning on a group's line | `StageResult.Warned`: `summaryBlock` gives the group the warning mark even when the step's state is not "changed" |
| A step's short result | `Outcome.Summary` (D4445); without one the step's title prints |
| "A no-op step leaves no line" | D4441, D4447: the false lines break an existing rule, not a new one |

## Findings

### true-summary

- **F1. Wrong, the cause of "locations".** `writeRecordedLocations` (`internal/cli/init_stages.go`) compares the file as `localcfg.ReadConfigFile` returns it with `next.Marshal()`. The config is two files, so the joined read has another key order than a fresh render. The two never match, and the step reports a change every time. `writeLocalConfig` compares through `localcfg.CanonicalConfig` and correctly says "up to date". Confirmed on copies of the owner's two configs: same length, bytes differ; through `CanonicalConfig` they are equal.
- **F2. Wrong, the cause of "named the values…".** `tailStep` (`init_stages.go`) marks a step changed when it printed anything to `r.w`. `noticeRepoValues` (`repo_notices.go`), `noticeClaudeGate` (`claude_gate.go`) and `noticeConfigVersions` (`doctor_config_version.go`) write nothing but print `needs you` lines there.
- **F3. Gap.** Three more tail steps print without changing anything:
  - `rewriteLayerRouting` (`update_layer_routing.go`): a diff the repository's owner must commit, summarised as "moved retired routing keys";
  - `reportOrchestratorSize` (`update_orchestrator_size.go`): a problem and its fix, summarised as "checked the orchestrator state";
  - `reindexRunIndex` (`update_runindex.go`): "rebuilding from the runs bucket", then "holds the index, so nothing was walked", summarised as "rebuilt the run index".
- **F4. Rule.** D4447 already says the To do list is built from the steps' needs-you states. The notices bypass it: they go to `reportRepos` and `r.w`, never to `owe`.
- **F5. Wrong, the cause of "Onboarding the repositories".** `repositoryStage` hands `engineStage` a `did` hook that returns `enrolmentNote`. A non-empty note makes the stage "changed", and `enrolSharedRepo` (`init.go`) sets one on every update run in a checkout, before `writeRepoConfig` finds the file up to date. `repositoryStage.Apply` then clears the summary, so the title prints.
- **F6. Gap.** The whole-project walk (`retireEnrolledRoots`, `init_retire.go`) sets the note too when it did nothing: "none of the project's N enrolled repositories keeps a root", and "retired the own roots of 0 of …".
- **F7. Gap.** `resourcesCount` (`update_screen_summary.go`) reads the count back from the text " resources" to add two stages together. New wording must keep that sum working.
- **F8. Gap.** The credentials service is an ordinary `engineStage`, so it says "3 resources" like the installation root.
- **F9. Gap.** `applySummary` (`init_images.go`) gets only a count. The old version is known: `imagesStage.record` reads the current pin, and `curVersion` turns it into a version.
- **F10. Wrong, a third false change.** "3 on new base" also appears when nothing moved. On `sandbox` the images stage logged "No changes" and the refresh "rebuilds none of them" for both repositories, then the checkout stage said `2 on new base`. The refresh's build step rebuilds nothing for any repository (`refreshBuilds`, `image_refresh_steps.go`), but `refreshPlan.current()` (`image_refresh.go`) still counts the planned builds, so the cloud step (`upgrade_cloud.go`) answers "done" and not "current".
- **F11. Exists.** #6267 (the `SUMMARY` rule) and #6262 are built or planned in [update-reliability](../update-reliability/README.md), whose P1 and Q2 write `init.go` and `update_screen_summary.go`.

### stamp-raise

- **F12. Exists, the cause.** `versionStampStage.promised` (`update_version_stamp.go`) asks `updatecheck.Published` (`internal/updatecheck/published.go`), an anonymous call to `api.github.com`. Any status other than 200 or 404 is an error, and the stamp stays (D3269).
- **F13. Rule.** D3269 excludes drafts and pre-releases. A release's page and its download links answer for a pre-release too, so neither can stand in for the API. `https://github.com/dimipaun/fugaro/releases/latest` redirects to the newest full release, and GitHub leaves drafts and pre-releases out of it. On 2026-12-22 it named `v0.46.0` while the API answered 403.
- **F14. Gap.** That redirect names one release. It can confirm this version, never deny it: a hotfix on an older line is published and is not the latest.
- **F15. Rule.** `Published` must never follow a redirect (`refuseRedirect`, `TestPublishedRefusesARedirect`). The fallback reads the `Location` header and follows nothing.
- **F16. Gap.** The miss is found in `Apply`: the loop's `turnOf` and `gatedStage` go from `Check` to `applyStage`, and only `--plan-only` and an ungated agent session call `Plan`. `Apply` returns an `Outcome` with a detail and no warning. `Outcome.Warned` exists and reaches the result, but `endStep` (`internal/initflow/loop.go`) draws a "done" step as unchanged whether it warned or not.
- **F17. Wrong.** The comment in `promised` says nothing is left for the operator. The project keeps an older required CLI until someone runs another update, so something is.

## Decisions

| # | Question | Recommendation | Answer |
| --- | --- | --- | --- |
| D4890 | How does the check get its answer when the API refuses? | Read where `github.com/…/releases/latest` points. No token. It cannot confirm a hotfix on an older line | As recommended. 2026-12-22, owner. Amends D3269 |
| D4891 | How does the summary show a raise that did not happen? | A warning line, "required CLI still 0.45.1", and a Next item saying when to rerun. Exit 0 | As recommended. 2026-12-22, owner |
| D4892 | How is the summary worded? | Say what changed: "5 cloud resources updated"; "base 0.45.1 → 0.46.0, 3 catalog images rebuilt"; "credentials service updated"; "plugin 0.46.0". Repositories only when one is added, removed or skipped | As recommended. 2026-12-22, owner |
| D4893 | Which release? | 0.47.0, after the update-reliability tasks that write the same files | As recommended. 2026-12-22, owner |

## Resolutions

- **R1 (F1).** `writeRecordedLocations` compares through `CanonicalConfig`. A real change reads "data locations recorded".
- **R2 (F2–F4).** A step that only leaves work for a person is not a change. Its lines go to the log, its item to `owe`, and nothing to `r.w`, so `tailStep` settles it as unchanged with no new rule. Repositories with the same edit share one item: up to three names, then "and N more". A run that draws no summary (`--plan-only`) prints the lines as today.
- **R3 (F3).** The routing diff goes to the log, and its Next item says so. The orchestrator size becomes a warning. The run index's "rebuilding" and "nothing was walked" lines go to the log.
- **R4 (F5, F6).** The repository stage is changed only when the local config's bytes moved, a repository's own root was retired, or a repository was added or removed. Its summary names which: `added acme/web`, `removed acme/web`, `updated acme/web's settings` or `updated 3 repositories' settings` (O1), `2 repositories moved to shared jobs` (O2). The owner confirmed both.
- **R5 (F7).** "updated" when every change is an in-place update, else "changed". Two stages of one group still read as one total.
- **R6 (F10).** `current()` ignores planned builds for every repository, so one with nothing pinned is "current" and the checkout stage is unchanged. "On new base" goes. A skip reads `1 repository skipped`, as a warning, also when nothing else moved. A refresh that pinned a base itself reads `base <version> pinned`, which names the image and not the repositories.
- **R7 (F13–F15).** The fallback runs only on a 403 or 429. It accepts only a redirect whose `Location` is exactly this version's tag page on `github.com`. Anything else keeps the API's error, so an unknown is never "not published" and never "published".
- **R8 (F16, D4891).** `Apply` returns a warned outcome with the summary `required CLI still 0.45.1`, or `required CLI not set` for a project that never had one, and `endStep` draws a warned "done" step with the warning mark. Such a step with no summary shows its detail, not a bare title. The Next item says why and what to run: `GitHub refused the release check: run fugaro update after 22:04 to raise the required CLI to 0.46.0`. It carries `--project <name>` when the run was given one. The time is local and comes from `X-RateLimit-Reset`, only when `X-RateLimit-Remaining` is 0 and the time is ahead; otherwise it says `again later`. Any other failed lookup says `the release check failed` instead of `GitHub refused`. A build that is not a published release stays a quiet log line: that is the right outcome.
- **R9.** A raise that happened reads `required CLI 0.45.1 → 0.46.0`. So a version change's whole line is `policy migrated to version 15, credentials service updated, required CLI 0.45.1 → 0.46.0`; the spec's example lacks the last part because that run did not raise it.

## Considered and declined

- The user's own GitHub token for the lookup: sends a personal credential for a public fact, and works only where `gh` is logged in (D4890).
- The release page or a release asset as the fallback: both answer for a pre-release (F13).
- Reading the state from the printed words ("needs you"): text matching is what made the summary wrong.
- Failing the update on a missed raise (D4891).

## Open items

- O1. Closed 2026-12-22: the owner keeps `updated acme/web's settings`, beyond D4892's "added, removed or skipped".
- O2. Closed 2026-12-22: the owner shows `2 repositories moved to shared jobs` in the summary too.

## UNVERIFIED

- U1. That the 403 was the rate limit. The log holds only the status. A call from the same machine minutes later showed 0 of 60 left. T1 puts the reset time in the log, so the next one settles it.
- U2. What used the 60 calls. Fugaro's own daily check and this lookup are a few a day.
- U3. That `releases/latest` never names a pre-release. It is GitHub's documented rule and was not tested here.
