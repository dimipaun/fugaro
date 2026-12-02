<!--
How this page is written

1. The **Merged** column holds only the count, tasks done out of tasks in the plan (`20/23`); "about" marks an approximate count (`about 35/45`), and `not counted` marks a plan whose tasks were never counted. Nothing else goes in that cell.
2. Every explanation of what remains goes in **Left**.
3. **Left** lists only the tasks still to do and the state of each (in a run, a draft PR #N, waiting on X, owner-run). Never finished work: merged tasks are counted in Merged and named nowhere else. A ruling on a still-open task may stay as a short clause on it.
4. **UAT** holds every spec whose agent work is complete: no live run, no open pull request, and no task an agent can launch or that waits on one; what is left is the owner's alone (owner-run checks, owner steps, owner decisions), and Left lists only those. Its test is the plan's remaining tasks, never the percentage, and when it is unclear whether an agent task remains the spec stays out of UAT. A spec with an agent task left sits in "Nearly There (NT)" at merged/total of 0.7 or more and in "Work in progress (WIP)" below 0.7; for an "about n/m" row, n/m decides. "Done" holds only specs with nothing left at all, owner work included.
5. A spec in the works (a task of it with a live run or an open pull request, draft or not, or a merged task) is in UAT, NT or WIP and never in "To do or parked", which holds only specs with nothing merged, no live run and no open pull request, plus the specs the owner parked by name (a parked spec keeps its merged count and is not worked until the owner unparks it).
6. A pull request is in one of five states, and the five words are the same ones everyone uses: **live** (a run is going on it, which is what rule 3's "in a run" means), **paused** (a run suspended itself on it and the orchestrator will resume it at a named time: it needs nothing from a person, is not landed and takes no follow-up while the pause stands), **ready** (no run is going, it is not a draft, and the last run that opened or followed it ended with the outcome `ready`, a review job's own outcome `reviewed` changing nothing), **stalled** (it had a run, no run is going, no pause stands and it is not ready — the outcome `draft`, a `[DRAFT]`-titled ordinary pull request on a host with no drafts included, or a ready one a person turned back into a draft) and **orphan** (no run ever produced or follows it). Landing is an action, not a sixth state: to **land** a pull request is to merge it as-is, with the findings it still carries recorded as follow-up tasks, rather than running another fix round (the `landing` skill).
7. Every table (UAT, NT, WIP, To do or parked and Done) sorts its specs alphabetically by name, ascending, case-insensitive; a row moved between tables takes its place there.
-->

# Fugaro: status of every spec under docs/

As of 2026-12-01 (US Eastern), read from `main` at `5c52f13d8`, the pull requests merged since the previous read (`d3247e3c9`) and each plan's task list (about 30 folders' own status lines are stale). "About" marks an approximate count; **owner-run** is a live check or step only the owner performs. Each folder's README links here. The sections run from UAT (the agents' work is complete, the owner's remains) through the nearest to done to the furthest, the specs with nothing left last. **The rows of the specs named under "Merged since the last read" and "Open pull requests" were re-derived on 2026-12-01 from the merged pull requests' titles and each plan's task ids; every other row stands as of 2026-11-29 or earlier and was not re-read.**

**Released:** CLI 0.32.0 "Zokor" (`v0.32.0` on `085084bfc`, 2026-12-01, #4598; no cloud run has started on it yet: the job image `catalog-go` stayed on the 0.31.0 runner after an update that stopped at one repository, and the 0.32.0 runner claimed its identity twice, so every run halted at bootstrap; 0.32.1 carries both fixes, #4608 and #4609, and its bump merged, #4610, the tag is owed), CLI 0.31.0 (`v0.31.0` on `6d7c2e0ad`, 2026-11-30, #4500; the `release` and `images` workflows passed, `console-windows` failed on the tag from six console unit tests that #4504 fixed on `main`, and the owner ruled the tag stands with no 0.31.1; the pre-tag rehearsal is owed and was skipped on the owner's word), CLI 0.30.6 (`v0.30.6`, 2026-11-28), 0.30.5, 0.30.4 and 0.30.3 (2026-11-28) and 0.30.2 (2026-11-27), hotfixes of 0.30.1, CLI 0.30.1 (`v0.30.1`, 2026-11-27, a hotfix of 0.30.0: a debt task filed by `fugaro followups --launch` runs on the project's Claude account, #4312), CLI 0.30.0 "Zebra" (`v0.30.0`, 2026-11-27, #4294; completes release A), console 0.128.0 "Zapote" (`console-v0.128.0` on `dd3c05ba8`; published 2026-11-27 18:04 UTC; its website step is done, #4249, and the live site shows 0.128.0), console 0.126.0 "Yuzu" (`console-v0.126.0` on `0445e140c`; published 2026-11-25 09:02 UTC; its website step is done, #3971), console 0.127.0 "Zante" (`console-v0.127.0` on `e2b1d647f`, #3972, 2026-11-25), CLI 0.28.2 (tagged `v0.28.2`, hotfix of 0.28.1: the per-run execution reads and the 429 retry; published 2026-11-23 22:00 UTC), CLI 0.28.1 (`v0.28.1`, published 2026-11-23 18:06 UTC), CLI 0.28.0 "Yak" (`v0.28.0` on the release commit `5975447c1`, #3683; published 2026-11-23 04:54 UTC; its two gates, #3534 managed-flag-ergonomics T0 and #3677 `repos add`, merged first), CLI 0.27.0 "Xerus" (`v0.27.0` on `1d268d850`, #3539, 2026-11-21; published 2026-11-22 04:08 UTC), console 0.125.0 "Watermelon" (`console-v0.125.0`, 2026-11-21; published 2026-11-22 00:29 UTC), CLI 0.26.1 (hotfix of 0.26.0, `v0.26.1`, 2026-11-18), CLI 0.26.0 and console 0.124.0 "Ugli" (`console-v0.124.0`, 2026-11-20). Every "after the 0.27.0 tag" and "after the 0.28.0 tag" gate below is open; each installation still needs the new fugaro (`brew upgrade`) and `fugaro update` before a check that depends on it can pass. The owner ruled on 2026-11-21 that 0.27.0 was cut without the pre-tag image rehearsal, which stays owed: `fugaro-sandbox` is an empty project and needs its billing link, `fugaro setup`, a local config and a sandbox repository before `scripts/release-rehearsal.sh run` can run. Composite-commands AP7 (#3517) and AP9 (#3578) shipped in 0.28.0; AP10 merged after it (#3637). CLI 0.29.0 "Zander" and its hotfixes 0.29.1 to 0.29.4 are tagged (the pre-tag rehearsal stays owed, and its image build is refused in an agent's session: run `scripts/release-rehearsal.sh` in the owner's own terminal). **CLI 0.29.5** is tagged (`v0.29.5` on `046db8046`, 2026-11-26, a hotfix with no rehearsal) and verified: every workflow the tag started passed and the `history`, `credentials` and `base` images pull without a login. It carries the credentials-service invoker grant for every shared job (#4007, #4035), the lifted-keys stage with `update --ask` (#4022) and the CLI-reference regeneration (#4061); the owner runs `brew upgrade dimipaun/tap/fugaro` and `fugaro update`, then reruns Checks 580, 670 and 521, which failed on the missing grant. The owner released at the green tip over repo-override-rulings' release fence (2026-11-25), so half of release A ships in 0.29.0. Release B shipped in 0.31.0. RE6's Check 670 is owner-run after the release and is not a gate; the plans of RE6 and T-TC10 read Checks 670 and 680, and both scripts are on main (#3524, #3531).

**CI:** `main` at `5c52f13d8` has had no `ci` dispatch since the 2026-12-01 evening batch of 29 merges. The two red-main fixes of the day merged (#4597 the `apply --json` test, #4592 the golden plans) and so did the L8 test fix for XB2 (`2d1fb0286`); #4589 reverted UP3 (#4541), whose stage graph failed `main`. The last dispatch on a pushed commit was `b405ee525` (46658981027), which LM18 (#4528) turned red and #4580 reverted. The verify step's limit is 45m (#4564).

**Owner-run checks:** a check-by-check read on 2026-11-30 found these runnable now and worth the owner's time: 380 and 382, C0, 870, 711, OR1, then 193, 580, 740, 750, 680, 821 and 410 to 412; stale or unable to pass: 790 (its section records a pass on 2026-11-29 under a header that says NOT RUN), 330, 591, 180, 181, 124b to d (Batch launches are refused, D3021), 92, 94, 95, 96, 99, 560 to 564 and 800 (no script on `main`). 940 and 791 passed 2026-11-29, and so did the job-model RS0 spike. Check 50's script fixes are on `main` (#4470, #4472): the owner reruns it. Checks 680 (part b), 550, 193, 194, 196 and 197 are rewritten to one pass against the installation as it is (#4400, #4405, #4393, #4392, #4391): the owner reruns them. 580, 521, 520 and 292 wait on a release that carries `agent.auth`'s removal (#4395, #4394, merged). 980 and 981 are job-model's. 96, 620, 195, 890 and 900 are recorded (2026-11-25/26); 830 failed on 2026-11-25 and its fixed script is on main, the rerun is the owner's; 790 is the owner's rerun. An open investigation: the Bitbucket shared-job bootstrap refuses deepseek and kimi on edgeappinc/fugarosandbox with "no provider serves it" (reproduced twice, 2026-11-27).

**Open pull requests:** 5 (`gh pr list --state open`), all drafts and none with a live run: batch-run-identity BR15 #4570 (its run paused until 17:37, no run is going), BR21 #4577 (stalled: two update tests fail after merging `main`, the opt-out no longer reaches the compute root), BR22 #4571 (stalled: its run failed on an authentication error at 17:55; its terraform-tagged tests are being re-run locally), model-credentials-routing PL8 #4574 (stalled and withdrawn by the owner; Check 880 not run) and mobile P5.4.7 #4576 (its run paused until 17:37, security-sensitive). stalled-pr-follow-up SF4 #4590 was closed on 2026-12-01 (an empty commit; SF4 relaunches now that SF2 and SF3 are on `main`). **Live runs: none.** Every run read after the 0.32.0 update ended at bootstrap (J4, X1, I1, X3, the plugin reminder hook and the removal of `credentials_service_ready`), and the afternoon's follow-up runs read (J2c, I-JOBNAME, BR21, BR22) ended `infra_error` or failed with an authentication error; the update-is-the-whole-upgrade run was not read. They relaunch once 0.32.1's base image exists.

Merged since the last read (pull requests on `main` after `d3247e3c9`): batch-run-identity BR18 (#4575); console-fixes-late-nov I-WINDOW (#4573), ED2b (#4585) and ED3 (#4572); ground-rules AG3 (#4555), DG4 (#4596) and UO4a (#4578); job-model J2c (#4566) and I-JOBNAME (#4567); mobile-identity-pairing, the row read against `main` (#4604); model-credentials-routing DOC4 (#4588); repo-override-rulings XB2 (#4583), XB3 (#4579), XB5 (#4586) and XB6 (#4584); stalled-pr-follow-up SF1 (#4591), SF2 (#4593), SF3 (#4595) and SF6 (#4594, merged ahead of SF4); update-overhaul NU4 (#4581), DOCU (#4582) and PU2 (#4601); the release 0.32.0 (#4598), its notes (#4600) and the console test pin (#4599); the red-main fixes #4592, #4597 and the XB2 test fix (`2d1fb0286`); the runner and update fixes for 0.32.1 (#4608, #4609) and its bump (#4610); the live-check fixes #4602 and #4606; the checklist #4603; CLAUDE.md's reporting rules (#4605). UP3 (#4541) was reverted (#4589). Rows whose count is still approximate are marked "about" and say why: subscriptions, review-levels-ab-jobmax, rigor-modes, model-credentials-routing and mobile-identity-pairing; credentials-service is Done by the owner's ruling.

## UAT

| Spec | Merged | Left |
| --- | --- | --- |
| account-aliases | not counted | owner Check 550 (rewritten, #4405; waits on a binary with #4469) |
| accounts-add | not counted | owner checks LC1 to LC4 |
| always-a-budget | 19/19 | owner-run Check 790 (its section records a pass on 2026-11-29 under a header that still says NOT RUN: reconcile it; Check 791 passed 2026-11-29; its script fixes merged, #4218) |
| api-key-review | not counted | owner Check 330 (AK8); its premise `agent.auth: api-key` is gone since 0.31.0, so it wants a re-plan or a waiver |
| bitbucket-credentials | not counted | owner Check 149 (T3.3 is a parked agent task, not a check); Check 148's read half, once the coordinator job is deployed (`fugaro update --firebase-project <id> --coordinator`); T3.3's trust paths |
| bitbucket-token-types | not counted | owner Checks 590 and 591 |
| bitbucket-workspace-token | 11/12 | owner-run T1.4 (Checks 180 and 181) |
| c39-review-identity | not counted | owner Check 601 (this spec's check, numbered 530 until renumbered); step 8 cannot pass while open item 5 is open |
| catalog-build-context | not counted | owner Check 292 (waits on a release that carries `agent.auth`'s removal), on the sandbox installation only (issue #1738) |
| ci-affected-tests | 11/12 | owner-run CS9 (Check 800); its script and `check-800.md` are not on `main` yet |
| cli-output-console-graph | not counted | owner Checks 310 (with its `--scratch` mode), 311, 313 and 314 |
| compute-backend | not counted | owner Checks 57b and 124a; 124b to 124d cannot pass because every Batch launch is refused (AB9, D3021), so they want a waiver or a re-plan |
| console-coordinator-v2 | not counted | owner Check C0 (profiling) |
| console-dependency-graph | not counted | owner Check 123 (the graph in the packed, signed macOS app, GV2.6) |
| console-fixes | 34/37 | owner Check 871 after the build (Check 870 ran 2026-11-30: the owner accepted its timings for now, to be revisited as a separate task); owner decisions: the amended D3215, D3217, D3218, D3220, D3223, D3224, tension T1 and the reindex IAM question (O3, O4, O6, O7) |
| console-fixes-late-nov | 27/27 | console 0.130.0 "Zucchini" is the owner's release (scope set 2026-11-30); R-window-fields and R-halt-count were never needed and are dropped from the plan; docs/console-fixes-late-nov |
| console-improvements | 46/46 | owner-run Checks 710 (re-record the Live and Graph goldens), 711 (read timings) and 712 (the wizard on a scratch project) |
| console-windows | not counted | owner Check 119 |
| credentials-service | not counted | owner-run Checks 91, 92, 94, 95, 96 and 99; Check 96 holds C2.3's flip, which waits on the deployed service minting a token |
| diagnose-agent | not counted | owner Checks 410 to 412 |
| failure-classes | not counted | owner Check 350 |
| forge-authorship-images | 23/23 | `checkout: shared` stays refused; owner-run A5 (Check 230, text only, not run); owner Checks 232, 234 and 235 text only, not run; B2 closed by the owner 2026-11-21 as superseded by the orchestrator's E8, not counted in the 23; the plan's State lines date from 2026-11-10; the image-setup overlap is C6 and C8's C8c — [reconciliation-image-setup.md](forge-authorship-images/reconciliation-image-setup.md) |
| go-to-market | 11/12 | owner G2.5 (the inputs, the preview deploy and Checks 160 and 161) and owner Check 162 |
| image-env | not counted | owner Check 291 |
| image-setup-skill | not counted | owner Checks 500 and 501 |
| in-run-targeted-verify | 5/5 | owner-run TV4's measurement of a documents-only change's compile peak (docs/test-time/measurement.md) |
| issue-mine | not counted | owner re-runs of Checks 470 (its issue-record read and two human steps), 471 (its cache-cleared row) and 472 (at size) |
| keys-through-service | 17/17 | owner-run Checks 50, 780 and 781 (Check 50 flips the Claude-through-a-provider refusal, release A; its script fixes are on `main`, #4470, #4472); `R-entry-name` is a conditional amendment, not counted; KS6, KS9 and KS10 withdrawn (2026-11-20, replaced by model-credentials-routing); D3000–D3015 answered 2026-11-19 and 2026-11-20; two releases |
| licence-key-v2 | 22/24 | owner-run K0.1 (counsel and the privacy text: the packet is drafted for the owner to send), K0.2 (the production signing keys, the same step as subscriptions S3.8 and portal P0.4; the services half of P0.4 is not applied) and K5.2 (the Paddle account); owner Checks 560–564 |
| licensing | 23/24 | owner-run L0.2 (confirm the CLA bot's allow-list); the next Terms version is a redline with counsel |
| location-preference | 18/18 | owner-run Checks 820 and 821; the owner redeploys the key service with LP15 |
| managed-flag-ergonomics | 12/12 | owner Checks 860 and 861 (docs/managed-flag-ergonomics); D2211-D2219 and D3160 answered |
| mobile-auth | not counted | owner Checks 620 to 627; P5's D231 gap (revoking the last device empties the node, so the next publish re-seeds the revoked entry), a follow-up awaiting the owner's decision |
| model-ab-testing | not counted | owner Checks 210 to 212 |
| model-crafts | not counted | owner Checks 628 to 632, re-runs of 420 and 421, and 422 |
| no-prompt-policy | not counted | owner Checks 380 to 382 |
| orchestrator-graph-estimates | 39/39 | owner-run Checks 700–703; the owner's confirmation of the decisions amended after review (O4) |
| periodic-reviews | 16/17 | owner-run R5; owner Checks 136, 341, 342 and 343 |
| portal | 36/42 | owner P0.1 to P0.6, in the order P0.1 and P0.4, then P0.2, then P0.5 and P0.6 (the services half of P0.4, the signing keys, is not applied); owner Checks 570 to 575 |
| post-review-triage | not counted | owner TR13 (Checks 490 to 492) |
| repos-management | 7/7 | owner Check 670 after `fugaro update` on 0.29.5 |
| required-version-stamp | 12/12 | lift L1 of the repo-coupling audit, then L8 |
| review-against-task | not counted | owner Check 750 |
| review-job | not counted | owner Checks 610 and 611 |
| review-levels-ab-jobmax | about 31/34 | owner T3.2 (the store privacy forms) and T4 (Terms §7.3, with counsel); owner-run Checks 270 (a Critical run whose L3 rejects once), 271 (a scrubbed console crash report) and 272 (the app's crash reports before pairing; its paired half waits on mobile-identity-pairing M2 and M3); model-ab-testing's Check 211, until which U4's miss rate stays `unreliable` |
| rigor-modes | about 46/48 | owner-run T7.3 (this repository's own rigor block) and T8.2 (Check 127) |
| roles-scopes | not counted | owner live check that a viewer cannot launch or cancel |
| run-limit-carry-over | not counted | owner-run live check: a chain that halts at its dollar cap, continued with `--continues`, reports a smaller remaining than it started with |
| run-messages | 10/11 | owner-run RM8 (Check 740), once the installation has fugaro 0.27.0 and `fugaro update` |
| secrets-brokering | 51/65 | no code task left in the plan: the 14 open are 9 owner check runs and 5 record commits waiting on the owner's pasted output. 0.27.0 is tagged (2026-11-21), so every check is runnable once the installation has fugaro 0.27.0 and `fugaro update`: B4.2 (Check 195), B5.6 (Check 197), B2.6 and B2.8 (Check 193), B3.7 and B3.9 (Check 194), B4.8 and B4.10 (Check 196) and B5.8 (Check 197's --after-flip half); records B1.16, B2.9, B3.10, B4.11 and B5.9 follow their checks; every script is on main; Checks 193, 194, 196 and 197 are rewritten to one pass (#4390, #4393, #4392, #4391) and none has run since; the dynamic-delivery subfolder (22/22) is not in the 65 and has nothing left; the image-secrets subfolder (docs/secrets-brokering/image-secrets, #3787) is not in the 65 either: 15/15 merged; Check 195's script fix is merged (#4210) |
| setup-wizard | not counted | owner Checks 27 and 111 |
| shared-jobs-default | 32/32 | owner Checks 580 (waits on a release that carries `agent.auth`'s removal), 581 and 582 |
| short-run-ids | not counted | owner SR13 (Check 440 as a script and Check 441 as the register's steps) |
| spend-accuracy | not counted | owner-run OR1 and Checks 650–651 |
| stateless-orchestrator | not counted | owner Checks 301 to 305 (O16b; 301 deferred); the orchestrator's state is stale (goal not set) |
| subscriptions | about 41/50 | owner-run S0.7 (the app's first release), S1.10 (Check 178, deferred), S3.7 and S3.8 (now the portal's P0.4 to P0.6 and licence-key-v2's K0.2), S6.4, S7.4, S8.1, S8.2, S8.5 and S8.6 |
| task-governance | not counted | owner Checks 137 and 138 |
| troubleshoot-cloud | not counted | owner Check 680 (part b rewritten, #4400, #4462, #4463; part c waits on a release with #4468, then `fugaro update`) |
| vision-model | not counted | owner Checks 520 and 521 (they wait on a release that carries `agent.auth`'s removal), and the reserved Check 522; issue #1865 (milestone 0.26.0) |
| workspace-credentials | 18/18 | owner-run Checks 850 and 851 |
| workspace-projects-users | 26/26 | owner-run Checks 720 and 721 |
| workspace-service | 25/25 | owner-run Checks 770–773, once the installation has fugaro 0.27.0 and `fugaro update` |

## Nearly There (NT)

| Spec | Merged | Left |
| --- | --- | --- |
| batch-run-identity | 23/27 | BR15 (#4570, paused), BR21 (#4577, stalled) and BR22 (#4571, stalled) are drafts with no run going; BR20 is now unblocked (BR18 merged); C1, BRS, BR0 and BR6 approved 2026-11-20; D3100–D3112 answered 2026-11-20 (D3110 and D3111 not the recommendation, D3110 amended after review; D3104 supersedes D2075); the owner settled the link on 2026-11-29: it rests on the identity token's four claims, `compute.instances.get` is a cross-check, the `u3-marker` finding accepted; owner 2026-12-01: best effort for 0.33.0; owner-run Check 831 |
| launcher-does-not-mint | 25/26 | LM18 was merged and reverted (#4528, #4580): it made every launch refuse a ticket on an older job image and failed dozens of tests on `main`; its retry is a branch in a worktree with the launch, pair and census tests being fixed to the new design, no pull request yet, no run; approved 2026-11-20 (docs/launcher-does-not-mint); the credentials service issues a run's identity as a one-time ticket the run claims, and `fugaro update` takes the signing grant off launchers, operators and the resident orchestrator once the service answers; D3120–D3137 answered 2026-11-20, all as recommended (D3129 holds everything in batch-run-identity that touches its key or its C1 until LM19; D3130 enforces the launch scope at the issuer; D3131 accepts that executions queued and not started halt at the update); owner-run Checks 840 and 841 |
| mobile | 70/75 | P5.4 was split into nine tasks, P5.4.1 to P5.4.9, and approved 2026-11-26; the owner ruled 2026-11-30 that the front agent is a second agent behind the laptop consumer (`internal/cli/mailbox.go`, Q1) on the credentials service's credential (Q2); P5.4.7 is a draft (#4576, security-sensitive; its run paused until 17:37, no run is going), P5.4.8 and P5.4.9 wait on it; the owner answered the push design's Q1, Q3 to Q8 and Q10 on 2026-11-21 (the plan carries each answer); owner P2.3 and P4.4. Not counted in the 75: the voice-session plan (6/26), which has no row here and waits on D207 and the approval of VS2 |
| model-credentials-routing | about 72/83 | PL8 (#4574) is a draft the owner withdrew; X1 had a run that ended at bootstrap and relaunches with the 0.32.1 image, and X2 to X5, X8 and X10 (release 2) wait on it; 0.32.0 is this plan's release 1 (DOC1 to DOC4 merged, #4546, #4559, #4561, #4588) (PL2: the owner ruled 2026-11-26 that `accounts add` writes a lone account, D3198); the rest not started or waiting on edges; all tasks approved 2026-11-21, launching by plan edges (docs/model-credentials-routing); the Check 880 task is deferred by the owner (2026-11-26); supersedes credentials-belong-to-models and carries every not-merged task of it; the count is about because PL2b merged outside the plan's list (#3984); X6, X7 and X9 handed to job-model whole (D3604), out of release 2; `agent.auth` is removed (#4395, #4394) and the service no longer narrows by a recorded auth (#4358, #4374, #4418; a release carries it before Checks 580, 521, 520 and 292) |
| repo-override-rulings | 50/52 | R-lift-phase and R-planner-change wait on edges (release B shipped in 0.31.0; XB2, XB3, XB5 and XB6 merged); docs/repo-override-rulings |
| update-overhaul | 19/20 | UP3 (stages run as a graph) was reverted (#4589, red `main`) and is to relaunch; owner Check 960 (NU4 waits on it); the no-key-prompt fix merged (#4514); docs/update-overhaul |

## Work in progress (WIP)

| Spec | Merged | Left |
| --- | --- | --- |
| ground-rules | 43/51 | all 51 approved 2026-11-27 (docs/ground-rules), launching by plan edges; of the 8 left (UO4b, UO6, CV3, CO2c, CF2a to CF2c, UO7b), seven are unblocked by DG4 and UO4a and wait for a run that works (0.32.1); UO6 is not unblocked: it waits on a change that flips `infra.SharedJobBaked` (still false; shared-jobs-default is 32/32 merged with S10 and M7 and neither flipped it) |
| job-model | 22/40 | J4 had two runs that ended at bootstrap and relaunches with the 0.32.1 image; the other tasks wait on J4 (J5a and J6a on J4); R-RS-claims and R-JOBNAME-default are conditional; owner-run Checks 980 and 981 (their scripts merged, #4517; the RS0 spike passed 2026-11-29); the switch waits on launcher-does-not-mint LM18, secrets-brokering's switch and model-credentials-routing release 2 (the owner 2026-12-01 wants forward progress on it); it also carries repo-image-removal's R2 to R9 and model-credentials-routing's X6, X7 and X9; docs/job-model |
| mobile-identity-pairing | about 39/45 | I1 and X3 (the owner's go for M0's package list 2026-12-01) had runs that ended at bootstrap and relaunch with the 0.32.1 image; D1 and UP1 wait on I1; Z3 (the usage meter) waits on Z0's result; P8 (pin the production keys) is held for the production root-key ceremony and Checks 730 and 737 (owner 2026-12-01); the count is about: M2, J1, J3, J5r, Z1 and Z2 are on `main`; owner-run M0 and Checks 730 to 737 (scripts on main) |
| stalled-pr-follow-up | 4/6 | SF4 (the daemon acts) relaunches now that SF2 and SF3 are on `main` (its draft #4590 was empty and closed by the owner 2026-12-01); SF5 waits on SF4; SF6 merged ahead of it (#4594); all six tasks approved 2026-12-01 (docs/stalled-pr-follow-up); D3620 to D3627 answered; the daemon's state on the owner's installation is unverified (F64) |

## To do or parked

| Spec | State |
| --- | --- |
| gitlab-support | parked by the owner: 0 merged; not built until a named need (a GitLab customer or repository), and then only after its own reconciliation of tokens and `Draft:` semantics (D610); no plan, no reconciliation written, nothing approved |
| voice-module, collateral, backlog, plans, design | no plan or not a spec (plans holds v1's milestone plans M0 to M6, design holds v1 and update-in-flight) |

## Done

| Spec | Left |
| --- | --- |
| adopt-firebase-root | none recorded: a pre-layout spec, moved from docs/design and docs/plans on 2026-11-21, not re-counted |
| agent-env | none recorded: a pre-layout spec, moved from docs/design and docs/plans on 2026-11-21, not re-counted |
| artifact-runs | none recorded: a pre-layout spec, moved from docs/design and docs/plans on 2026-11-21, not re-counted |
| base-image | none recorded: a pre-layout spec, moved from docs/design and docs/plans on 2026-11-21, not re-counted |
| binary-allow-rule | none (all approved 2026-11-15) |
| bucket-iam | none recorded: a pre-layout spec, moved from docs/design and docs/plans on 2026-11-21, not re-counted |
| budget-token-channel | none recorded: a pre-layout spec, moved from docs/design and docs/plans on 2026-11-21, not re-counted |
| central-orchestrator | superseded by stateless-orchestrator |
| checkpoint-pushes | none recorded: a pre-layout spec, moved from docs/design and docs/plans on 2026-11-21, not re-counted |
| cloud-senior-review | CSR17 and CSR18 moved to api-key-review |
| compatibility-matrix | none (CM4, the owner's read of the copy, done 2026-11-30) |
| composite-commands | owner Checks 390 to 392 (scripts on main; 390 failed on 2026-11-24 in a catalog build: a GitHub Dockerfile entry has no git credential, fix in run 7129); no-prompt-policy is Done and blocks nothing here |
| config-management | none |
| config-ownership | none (22/22 merged); D2611, D2613, D2614, D2616 and T3, T5 answered 2026-11-15; no owner check; after deploy: `fugaro update` |
| config-transitions | none recorded: a pre-layout spec, moved from docs/design and docs/plans on 2026-11-21, not re-counted |
| console-managed-screens | none (console 0.121.0) |
| console-settings-edit | none (console 0.120.0) |
| console-styling | none recorded: a pre-layout spec, moved from docs/design and docs/plans on 2026-11-21, not re-counted |
| contract-first-decoupling | none |
| coordinator | P7 and P8 re-planned under mcp-server |
| credentials-belong-to-models | superseded by model-credentials-routing (2026-11-21): 5/38 merged; every not-merged task is withdrawn and carried by the new plan, and the owner halted any launch from this one |
| desktop-console | none recorded: a pre-layout spec, moved from docs/design and docs/plans on 2026-11-21, not re-counted |
| desktop-console-v2 | none recorded: a pre-layout spec, moved from docs/design and docs/plans on 2026-11-21, not re-counted |
| ee-reorg | owner E3.4 (Checks 200 and 201, scripts on main, not yet run); E4.1 deferred |
| feature-matrix | CR1 is not raised, so it is not counted; D2440–D2449 answered; no check taken; no after-deploy step |
| forge-labels | owner Check 640 passed on 2026-11-22 (U1 and U3 answered YES; #3649 is closed) — nothing of the plan is left |
| generic-tool | none recorded: a pre-layout spec, moved from docs/design and docs/plans on 2026-11-21, not re-counted |
| headroom-compression | none recorded: a pre-layout spec, moved from docs/design and docs/plans on 2026-11-21, not re-counted |
| how-to | not a spec |
| image-map-by-provider | none (Check 940 passed 2026-11-29; all tasks approved 2026-11-25) |
| image-refresh | none recorded: a pre-layout spec, moved from docs/design and docs/plans on 2026-11-21, not re-counted |
| in-job-review | historical; delivered through cloud-senior-review, review-levels and api-key-review |
| issues-resolved-on-update | none |
| key-signing-service | superseded by licence-key-v2 and portal (2026-11-21) |
| lapse-read-only | superseded by licence-key-v2 and desktop-console rule 13 (2026-11-21) |
| layered-config | none recorded: a pre-layout spec, moved from docs/design and docs/plans on 2026-11-21, not re-counted |
| m10-multi-model | none recorded: a pre-layout spec, moved from docs/design and docs/plans on 2026-11-21, not re-counted |
| m11-setup-and-skills | none recorded: a pre-layout spec, moved from docs/design and docs/plans on 2026-11-21, not re-counted |
| m9-budget-and-dashboard | none recorded: a pre-layout spec, moved from docs/design and docs/plans on 2026-11-21, not re-counted |
| managed-agent-converge | none |
| managed-deployer-fence | none recorded: a pre-layout spec, moved from docs/design and docs/plans on 2026-11-21, not re-counted |
| managed-projects | none recorded: a pre-layout spec, moved from docs/design and docs/plans on 2026-11-21, not re-counted |
| mcp-server | M9 parked (D936, the fence declined, no release schedules it); M11 declined (2026-11-09) |
| mixed-credentials | none recorded: a pre-layout spec, moved from docs/design and docs/plans on 2026-11-21, not re-counted |
| models-commands | none |
| named-oauth-tokens | none recorded: a pre-layout spec, moved from docs/design and docs/plans on 2026-11-21, not re-counted |
| outer-loop-escalation | built (E0 to E13 and E16 merged) but not working yet: the orchestrator daemon is not running (no loaded launchd job; its state was last written 2026-11-14) and the runner writes no `findings.json`, so every triage reads `findings_absent` and only recommends until the writer lands (run a8f5, draft #3970); owner Checks 540 to 542 not run: 540 waits on the writer, 542 is runnable once the App's merge permission is granted on a sandbox repository and prints which pieces of the daemon's identity are missing |
| plugin-user-scope | E1, the release itself (rides the next CLI release; no operator step) |
| project-centric | none recorded: a pre-layout spec, moved from docs/design and docs/plans on 2026-11-21, not re-counted |
| project-image-catalog | none |
| project-named-oauth-tokens | none recorded: a pre-layout spec, moved from docs/design and docs/plans on 2026-11-21, not re-counted |
| project-secrets | none recorded: a pre-layout spec, moved from docs/design and docs/plans on 2026-11-21, not re-counted |
| project-workflow-secrets | none |
| provider-price-catalog | none recorded: a pre-layout spec, moved from docs/design and docs/plans on 2026-11-21, not re-counted |
| recipes | none recorded: a pre-layout spec, moved from docs/design and docs/plans on 2026-11-21, not re-counted |
| registry-remote-repository | none recorded: a pre-layout spec, moved from docs/design and docs/plans on 2026-11-21, not re-counted |
| repo-coupling-audit | none of the plan (7/7 merged); D3237's rulings on B1 to B19, D3238's lift waves (amended) and D3239's rescope of L5 recorded 2026-11-23; the lift specs L1, L5 and L8 (wave 1) are next, none written, nothing of the lift implemented |
| repo-image-removal | R0 and R1 merged; R2 to R10 moved to job-model (D3605), which counts them |
| retire-image-mirror | none recorded: a pre-layout spec, moved from docs/design and docs/plans on 2026-11-21, not re-counted |
| rigor-command | none (R2 to R5 closed 2026-11-10 as duplicates of settings-commands and config-management, which win) |
| roles | none recorded: a pre-layout spec, moved from docs/design and docs/plans on 2026-11-21, not re-counted |
| run-without-checkout | no live check covers a launch from outside a checkout |
| runs-ls-speed | none (8/8 merged); Check 760 passed 2026-11-22; D2960–D2967 taken as recommendations |
| security-classification | none |
| settings-commands | none |
| shared-config | none recorded: a pre-layout spec, moved from docs/design and docs/plans on 2026-11-21, not re-counted |
| troubleshoot-issue | none |
| update-from-anywhere | none (21/22 merged; Check 930 passed 2026-11-30; R-view-files only if raised, never raised; U11 is cancelled, not counted) |
| upgrade | none recorded: a pre-layout spec, moved from docs/design and docs/plans on 2026-11-21, not re-counted |
| voice | none recorded: a pre-layout spec, moved from docs/design and docs/plans on 2026-11-21, not re-counted |
| watch-queued | none recorded: a pre-layout spec, moved from docs/design and docs/plans on 2026-11-21, not re-counted |
| website | W3.3 explainer video (parked), owner Check 69c (not written yet; 69a and 69b passed 2026-11-15) |
| website-changelog | WC4 lands with the next release |
| windows-cli | superseded by console-windows |
| workspaces | none |
