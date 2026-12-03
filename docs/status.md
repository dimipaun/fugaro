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

As of 2026-12-03 (US Eastern), read from `main` at `a504dc24c`, the pull requests merged since the previous read (`5c52f13d8`) and each plan's task list (about 30 folders' own status lines are stale). "About" marks an approximate count; **owner-run** is a live check or step only the owner performs. Each folder's README links here. The sections run from UAT (the agents' work is complete, the owner's remains) through the nearest to done to the furthest, the specs with nothing left last. **The rows of the specs named under "Merged since the last read" and "Open pull requests" were re-derived on 2026-12-03 from the merged pull requests' titles and each plan's task ids; every other row stands as of 2026-12-01 or earlier and was not re-read.**

**Released:** CLI 0.32.2 (`v0.32.2`, 2026-12-02, a hotfix: a fenced session is told it is sandboxed so Claude Code runs as the fence's root, #4648; the release gate dispatches one full `ci`, #4650; the plugin bump to 0.32.3 merged, #4704, and no `v0.32.3` tag exists), CLI 0.32.1 (`v0.32.1`, 2026-12-01: the base-image and identity-claim fixes, #4608 and #4609), CLI 0.32.0 "Zokor" (`v0.32.0` on `085084bfc`, 2026-12-01, #4598), CLI 0.31.0 (`v0.31.0` on `6d7c2e0ad`, 2026-11-30, #4500; the `release` and `images` workflows passed, `console-windows` failed on the tag from six console unit tests that #4504 fixed on `main`, and the owner ruled the tag stands with no 0.31.1; the pre-tag rehearsal is owed and was skipped on the owner's word), CLI 0.30.6 (`v0.30.6`, 2026-11-28), 0.30.5, 0.30.4 and 0.30.3 (2026-11-28) and 0.30.2 (2026-11-27), hotfixes of 0.30.1, CLI 0.30.1 (`v0.30.1`, 2026-11-27, a hotfix of 0.30.0: a debt task filed by `fugaro followups --launch` runs on the project's Claude account, #4312), CLI 0.30.0 "Zebra" (`v0.30.0`, 2026-11-27, #4294; completes release A), console 0.128.0 "Zapote" (`console-v0.128.0` on `dd3c05ba8`; published 2026-11-27 18:04 UTC; its website step is done, #4249, and the live site shows 0.128.0), console 0.126.0 "Yuzu" (`console-v0.126.0` on `0445e140c`; published 2026-11-25 09:02 UTC; its website step is done, #3971), console 0.127.0 "Zante" (`console-v0.127.0` on `e2b1d647f`, #3972, 2026-11-25), CLI 0.28.2 (tagged `v0.28.2`, hotfix of 0.28.1: the per-run execution reads and the 429 retry; published 2026-11-23 22:00 UTC), CLI 0.28.1 (`v0.28.1`, published 2026-11-23 18:06 UTC), CLI 0.28.0 "Yak" (`v0.28.0` on the release commit `5975447c1`, #3683; published 2026-11-23 04:54 UTC; its two gates, #3534 managed-flag-ergonomics T0 and #3677 `repos add`, merged first), CLI 0.27.0 "Xerus" (`v0.27.0` on `1d268d850`, #3539, 2026-11-21; published 2026-11-22 04:08 UTC), console 0.125.0 "Watermelon" (`console-v0.125.0`, 2026-11-21; published 2026-11-22 00:29 UTC), CLI 0.26.1 (hotfix of 0.26.0, `v0.26.1`, 2026-11-18), CLI 0.26.0 and console 0.124.0 "Ugli" (`console-v0.124.0`, 2026-11-20). Every "after the 0.27.0 tag" and "after the 0.28.0 tag" gate below is open; each installation still needs the new fugaro (`brew upgrade`) and `fugaro update` before a check that depends on it can pass. The owner ruled on 2026-11-21 that 0.27.0 was cut without the pre-tag image rehearsal, which stays owed: `fugaro-sandbox` is an empty project and needs its billing link, `fugaro setup`, a local config and a sandbox repository before `scripts/release-rehearsal.sh run` can run. Composite-commands AP7 (#3517) and AP9 (#3578) shipped in 0.28.0; AP10 merged after it (#3637). CLI 0.29.0 "Zander" and its hotfixes 0.29.1 to 0.29.4 are tagged (the pre-tag rehearsal stays owed, and its image build is refused in an agent's session: run `scripts/release-rehearsal.sh` in the owner's own terminal). **CLI 0.29.5** is tagged (`v0.29.5` on `046db8046`, 2026-11-26, a hotfix with no rehearsal) and verified: every workflow the tag started passed and the `history`, `credentials` and `base` images pull without a login. It carries the credentials-service invoker grant for every shared job (#4007, #4035), the lifted-keys stage with `update --ask` (#4022) and the CLI-reference regeneration (#4061); the owner runs `brew upgrade dimipaun/tap/fugaro` and `fugaro update`, then reruns Checks 580, 670 and 521, which failed on the missing grant. The owner released at the green tip over repo-override-rulings' release fence (2026-11-25), so half of release A ships in 0.29.0. Release B shipped in 0.31.0. RE6's Check 670 is owner-run after the release and is not a gate; the plans of RE6 and T-TC10 read Checks 670 and 680, and both scripts are on main (#3524, #3531).

**CI:** not re-read on 2026-12-03: `main` at `5c52f13d8` had no `ci` dispatch since the 2026-12-01 evening batch of 29 merges, and 46 more merged since (red-main fixes among them: #4612 to #4622, #4624 and #4653). The verify step's limit is 45m (#4564).

**Owner-run checks:** results of 2026-12-02 and 2026-12-03, recorded in the checklist: 381 PASS; 380, 382 and 412 (behavioural rows) passed 2026-12-01; 410 (the failure line PASS) and 411 (the source rows PASS) have their diagnosis rows not measured, and a run is fixing the script (3879); 921 PASS; 650 run (U1 answered, U2 and U5 open); 162 run (the estimate and the recorded figure disagree 2.9x); 314 incomplete (T2 needs a viewer-only account); 680, 750, 670, 631 and 521 each run and blocked, with a fix task live for 680 (#4699), 670 (#4700), 631 (#4703) and 521 (#4702) and none found for 750. Still runnable: 870, 711, OR1, then 193, 580, 740, 821; Check 50's script fixes are on `main` (#4470, #4472): the owner reruns it, and so Checks 680 (part b), 550, 193, 194, 196 and 197 (rewritten to one pass, #4400, #4405, #4393, #4392, #4391). Stale or unable to pass: 330, 591, 180, 181, 124b to d (Batch launches are refused, D3021), 92, 94, 95, 99, 560 to 564 and 800 (no script on `main`). 580, 521, 520 and 292 wait on a release that carries `agent.auth`'s removal (#4395, #4394, merged). 980 and 981 are job-model's; 940 and 791 passed 2026-11-29; 96, 149, C0, 620, 195, 890 and 900 are recorded as passed; 830 failed on 2026-11-25 and its fixed script is on main, the rerun is the owner's. An open investigation: the Bitbucket shared-job bootstrap refuses deepseek and kimi on edgeappinc/fugarosandbox with "no provider serves it" (reproduced twice, 2026-11-27).

**Open pull requests:** 35 (`gh pr list --state open`), 33 drafts. **Live runs: 19**, read with `fugaro runs ls --state running`: update-overhaul UP3 #4686 (relaunch, in review), model-credentials-routing X1 #4688 (fix) and X5 #4695, job-model J4 #4684, ground-rules CO2c #4681, stalled-pr-follow-up SF4 #4665, release-safety-audit PL1 #4675, TF2 #4667 and UR4 #4696, one-provider-key PK1 #4671 (in review), update: rebuild the job images when one repository's onboarding is refused #4672, verify: tests that fail only in the job container #4690, and the check-fix tasks for Checks 410 and 411 (no pull request yet), 521 #4702, 631 #4703, 670 #4700, 680 #4699 (in review), the sandbox web job's `mise install` bootstrap #4701 and troubleshoot finding the machine's Claude login on macOS (no pull request yet). Drafts with no run going: batch-run-identity BR15 #4570 and BR20 #4689; ground-rules CF2a #4682, UO6 #4685 (blocked, the per-repository Terraform stays) and UO7b #4683; mobile-identity-pairing I1 #4678 (blocked) and X3 #4677; mobile P5.4.7 #4576; model-credentials-routing PL8 #4574 (withdrawn by the owner); release-safety-audit UR5 #4693, UR6 #4697 and CK1 #4694; ci-affected-tests' read map #4687; verify's second run after a failure #4680; `update --repo .` folded into `update` #4692 (its task has no plan row found); the credentials service's project entry for a repository with none belongs to PK1 (#4671). Not drafts: console sentence-case labels #4636 (not a plan task; owner step: re-record the goldens) and the Check 310 `--scratch` fix #4705 (cli-output-console-graph). Closed or merged since the last read: BR21 #4577 and BR22 #4571 merged. Every run of 2026-12-01 that ended at bootstrap relaunched on the 0.32.1 image; a run of 2026-12-02 failed to write its result after an hour (the storage token), fixed in #4698.

Merged since the last read (pull requests on `main` after `5c52f13d8`): batch-run-identity BR21 (#4577) and BR22 (#4571); launcher-does-not-mint LM18 (the retry, #4647); release-safety-audit ET1 (#4664), TF1 (#4666), RS1 (#4669), UR1 (#4670) and ST1 (#4668), the spec and plan (#4643) and its slice F superseded (#4660); one-provider-key spec and plan (#4652); the removal of `credentials_service_ready` (#4645, outside any plan's list); outside the plans: the fixes of the fence (#4648), the storage token (#4698), `update` with a retirement set read without the labels (#4625, #4627), the KMS API (#4655), an absent `budget.mode` published as observe (#4656), `models add` writing the OpenRouter route (#4658), `creds ls` in an agent session (#4663), the plugin's SessionStart hook (#4659) and its bumps (#4649, #4704), the portal staging build and its scheduler region (#4623, #4626, #4674), the release gate (#4650, #4653), the checklist and owner checks (#4661, #4706), and the red-main fixes #4612 to #4622 and #4624; the check-script fixes #4602 and #4606 were read earlier. Rows whose count is still approximate are marked "about" and say why: subscriptions, review-levels-ab-jobmax, rigor-modes, model-credentials-routing and mobile-identity-pairing; credentials-service is Done by the owner's ruling. `scripts/status-counts.sh` (#4668) read only 32 pull requests on 2026-12-03 (760 more were not looked up), so its counts were not used.

## UAT

| Spec | Merged | Left |
| --- | --- | --- |
| account-aliases | not counted | owner Check 550 (rewritten, #4405; waits on a binary with #4469) |
| accounts-add | not counted | owner checks LC1 to LC4 |
| always-a-budget | 19/19 | owner-run Check 790 (a pass of 2026-11-29 is recorded in its section; Check 791 passed 2026-11-29; its script fixes merged, #4218) |
| api-key-review | not counted | owner Check 330 (AK8); its premise `agent.auth: api-key` is gone since 0.31.0, so it wants a re-plan or a waiver |
| bitbucket-credentials | not counted | T3.3 is a parked agent task, not a check; owner Check 148's read half, once the coordinator job is deployed (`fugaro update --firebase-project <id> --coordinator`); T3.3's trust paths |
| bitbucket-token-types | not counted | owner Checks 590 and 591 |
| bitbucket-workspace-token | 11/12 | owner-run T1.4 (Checks 180 and 181) |
| c39-review-identity | not counted | owner Check 601 (this spec's check, numbered 530 until renumbered); step 8 cannot pass while open item 5 is open |
| catalog-build-context | not counted | owner Check 292 (waits on a release that carries `agent.auth`'s removal), on the sandbox installation only (issue #1738) |
| compute-backend | not counted | owner Checks 57b and 124a; 124b to 124d cannot pass because every Batch launch is refused (AB9, D3021), so they want a waiver or a re-plan |
| console-dependency-graph | not counted | owner Check 123 (the graph in the packed, signed macOS app, GV2.6) |
| console-fixes | 34/37 | owner Check 871 after the build (Check 870 ran 2026-11-30: the owner accepted its timings for now, to be revisited as a separate task); owner decisions: the amended D3215, D3217, D3218, D3220, D3223, D3224, tension T1 and the reindex IAM question (O3, O4, O6, O7) |
| console-fixes-late-nov | 27/27 | console 0.130.0 "Zucchini" is the owner's release (scope set 2026-11-30); R-window-fields and R-halt-count were never needed and are dropped from the plan; docs/console-fixes-late-nov |
| console-improvements | 46/46 | owner-run Checks 710 (re-record the Live and Graph goldens), 711 (read timings) and 712 (the wizard on a scratch project) |
| console-windows | not counted | owner Check 119 |
| credentials-service | not counted | owner-run Checks 91, 92, 94, 95 and 99 |
| failure-classes | not counted | owner Check 350 |
| forge-authorship-images | 23/23 | `checkout: shared` stays refused; owner-run A5 (Check 230, text only, not run); owner Checks 232, 234 and 235 text only, not run; B2 closed by the owner 2026-11-21 as superseded by the orchestrator's E8, not counted in the 23; the plan's State lines date from 2026-11-10; the image-setup overlap is C6 and C8's C8c — [reconciliation-image-setup.md](forge-authorship-images/reconciliation-image-setup.md) |
| go-to-market | 11/12 | owner G2.5 (the inputs, the preview deploy and Checks 160 and 161) and owner Check 162 (run 2026-12-03: the estimate and the recorded figure disagree 2.9x; its section holds the reading) |
| image-env | not counted | owner Check 291 |
| image-setup-skill | not counted | owner Checks 500 and 501 |
| in-run-targeted-verify | 5/5 | owner-run TV4's measurement of a documents-only change's compile peak (docs/test-time/measurement.md) |
| issue-mine | not counted | owner re-runs of Checks 470 (its issue-record read and two human steps), 471 (its cache-cleared row) and 472 (at size) |
| keys-through-service | 17/17 | owner-run Checks 50, 780 and 781 (Check 50 flips the Claude-through-a-provider refusal, release A; its script fixes are on `main`, #4470, #4472); `R-entry-name` is a conditional amendment, not counted; KS6, KS9 and KS10 withdrawn (2026-11-20, replaced by model-credentials-routing); D3000–D3015 answered 2026-11-19 and 2026-11-20; two releases |
| launcher-does-not-mint | 26/26 | owner-run Checks 840 and 841 |
| licence-key-v2 | 22/24 | owner-run K0.1 (counsel and the privacy text: the packet is drafted for the owner to send), K0.2 (the production signing keys, the same step as subscriptions S3.8 and portal P0.4; the services half of P0.4 is not applied) and K5.2 (the Paddle account); owner Checks 560–564 |
| licensing | 23/24 | owner-run L0.2 (confirm the CLA bot's allow-list); the next Terms version is a redline with counsel |
| location-preference | 18/18 | owner-run Checks 820 and 821; the owner redeploys the key service with LP15 |
| managed-flag-ergonomics | 12/12 | owner Checks 860 and 861 (docs/managed-flag-ergonomics); D2211-D2219 and D3160 answered |
| mobile-auth | not counted | owner Checks 620 to 627; P5's D231 gap (revoking the last device empties the node, so the next publish re-seeds the revoked entry), a follow-up awaiting the owner's decision |
| model-ab-testing | not counted | owner Checks 210 to 212 |
| orchestrator-graph-estimates | 39/39 | owner-run Checks 700–703; the owner's confirmation of the decisions amended after review (O4) |
| periodic-reviews | 16/17 | owner-run R5; owner Checks 136, 341, 342 and 343 |
| portal | 36/42 | owner P0.1 to P0.6, in the order P0.1 and P0.4, then P0.2, then P0.5 and P0.6 (the services half of P0.4, the signing keys, is not applied); owner Checks 570 to 575 |
| post-review-triage | not counted | owner TR13 (Checks 490 to 492) |
| required-version-stamp | 12/12 | lift L1 of the repo-coupling audit, then L8 |
| review-against-task | not counted | owner Check 750 (run 2026-12-03, blocked; no fix run or pull request found for it) |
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
| spend-accuracy | not counted | owner-run OR1 and Check 651; Check 650 ran 2026-12-03 (U1 answered, U2 and U5 open) |
| stateless-orchestrator | not counted | owner Checks 301 to 305 (O16b; 301 deferred); the orchestrator's state is stale (goal not set) |
| subscriptions | about 41/50 | owner-run S0.7 (the app's first release), S1.10 (Check 178, deferred), S3.7 and S3.8 (now the portal's P0.4 to P0.6 and licence-key-v2's K0.2), S6.4, S7.4, S8.1, S8.2, S8.5 and S8.6 |
| task-governance | not counted | owner Checks 137 and 138 |
| workspace-credentials | 18/18 | owner-run Checks 850 and 851 |
| workspace-projects-users | 26/26 | owner-run Checks 720 and 721 |
| workspace-service | 25/25 | owner-run Checks 770–773, once the installation has fugaro 0.27.0 and `fugaro update` |

## Nearly There (NT)

| Spec | Merged | Left |
| --- | --- | --- |
| batch-run-identity | 25/27 | BR15 (#4570) and BR20 (#4689) are drafts with no run going; C1, BRS, BR0 and BR6 approved 2026-11-20; D3100–D3112 answered 2026-11-20 (D3110 and D3111 not the recommendation, D3110 amended after review; D3104 supersedes D2075); the owner settled the link on 2026-11-29: it rests on the identity token's four claims, `compute.instances.get` is a cross-check, the `u3-marker` finding accepted; owner 2026-12-01: best effort for 0.33.0; owner-run Check 831 |
| ci-affected-tests | 11/12 | the read map's walkers (#4687, a draft, no run going); owner-run CS9 (Check 800); its script and `check-800.md` are not on `main` yet |
| cli-output-console-graph | not counted | the Check 310 `--scratch` fix (#4705, ready); owner Checks 310 (with its `--scratch` mode, fixed in #4705, a pull request now open), 311, 313 and 314 (run 2026-12-03, incomplete: T2 needs a viewer-only account) |
| diagnose-agent | not counted | a run is fixing Checks 410 and 411 so they end cleanly when the diagnosis cannot run (no pull request yet); owner Checks 410 and 411 after it (their failure line and source rows passed 2026-12-03, the diagnosis rows not measured; 412 passed 2026-12-01) |
| mobile | 70/75 | P5.4 was split into nine tasks, P5.4.1 to P5.4.9, and approved 2026-11-26; the owner ruled 2026-11-30 that the front agent is a second agent behind the laptop consumer (`internal/cli/mailbox.go`, Q1) on the credentials service's credential (Q2); P5.4.7 is a draft (#4576, security-sensitive; no run is going), P5.4.8 and P5.4.9 wait on it; the owner answered the push design's Q1, Q3 to Q8 and Q10 on 2026-11-21 (the plan carries each answer); owner P2.3 and P4.4. Not counted in the 75: the voice-session plan (6/26), which has no row here and waits on D207 and the approval of VS2 |
| model-crafts | not counted | Check 631's declaration at a terminal the CLI recognises (a run, #4703); owner Checks 628 to 632 (631 run 2026-12-03, blocked), re-runs of 420 and 421, and 422 |
| model-credentials-routing | about 72/83 | PL8 (#4574) is a draft the owner withdrew; X1 (#4688, a run in its fix stage) and X5 (#4695, a run) are going, and X2 to X4, X8 and X10 (release 2) wait on them; 0.32.0 is this plan's release 1 (DOC1 to DOC4 merged, #4546, #4559, #4561, #4588) (PL2: the owner ruled 2026-11-26 that `accounts add` writes a lone account, D3198); the rest not started or waiting on edges; all tasks approved 2026-11-21, launching by plan edges (docs/model-credentials-routing); the Check 880 task is deferred by the owner (2026-11-26); supersedes credentials-belong-to-models and carries every not-merged task of it; the count is about because PL2b merged outside the plan's list (#3984); X6, X7 and X9 handed to job-model whole (D3604), out of release 2; `agent.auth` is removed (#4395, #4394) and the service no longer narrows by a recorded auth (#4358, #4374, #4418; a release carries it before Checks 580, 521, 520 and 292) |
| repo-override-rulings | 50/52 | R-lift-phase and R-planner-change wait on edges (release B shipped in 0.31.0; XB2, XB3, XB5 and XB6 merged); docs/repo-override-rulings |
| repos-management | 7/7 | Check 670's preflight for a repository not yet enrolled (a run, #4700); owner Check 670 (run 2026-12-03, blocked) after `fugaro update` on 0.29.5 |
| troubleshoot-cloud | not counted | Check 680 part (a) preempted by the cloud tier's review-account gate (a run in review, #4699); owner Check 680 (run 2026-12-03, blocked; part c waits on a release with #4468, then `fugaro update`) |
| update-overhaul | 19/20 | UP3 (stages run as a graph) was reverted (#4589, red `main`) and its relaunch is a draft in review (#4686); owner Check 960 (NU4 waits on it); the no-key-prompt fix merged (#4514); docs/update-overhaul |
| vision-model | not counted | Check 521's refusal reason (a run, #4702); owner Checks 520 and 521 (521 run 2026-12-03, blocked; they wait on a release that carries `agent.auth`'s removal), and the reserved Check 522; issue #1865 (milestone 0.26.0) |

## Work in progress (WIP)

| Spec | Merged | Left |
| --- | --- | --- |
| ground-rules | 43/51 | all 51 approved 2026-11-27 (docs/ground-rules), launching by plan edges; the 8 left: CO2c a live run (#4681), CF2a (#4682), UO6 (#4685, blocked: the per-repository Terraform stays, D3451) and UO7b (#4683) drafts with no run going, and CV3, CF2b, CF2c and UO4b not started |
| job-model | 22/40 | J4 is a live run (#4684); the other tasks wait on J4 (J5a and J6a on J4); R-RS-claims and R-JOBNAME-default are conditional; owner-run Checks 980 and 981 (their scripts merged, #4517; the RS0 spike passed 2026-11-29); the switch waits on launcher-does-not-mint LM18, secrets-brokering's switch and model-credentials-routing release 2 (the owner 2026-12-01 wants forward progress on it); it also carries repo-image-removal's R2 to R9 and model-credentials-routing's X6, X7 and X9; docs/job-model |
| mobile-identity-pairing | about 39/45 | I1 (#4678, a draft, blocked: its run found M2 not on `main`) and X3 (#4677, a draft, the owner's go for M0's package list 2026-12-01) have no run going; D1 and UP1 wait on I1; Z3 (the usage meter) waits on Z0's result; P8 (pin the production keys) is held for the production root-key ceremony and Checks 730 and 737 (owner 2026-12-01); the count is about: M2, J1, J3, J5r, Z1 and Z2 are on `main`; owner-run M0 and Checks 730 to 737 (scripts on main) |
| one-provider-key | 0/7 | PK1 is a live run in review (#4671); PK2 to PK6 and E1 wait on edges; the plan was merged by #4652 and holds a provider key once per project (docs/one-provider-key) |
| release-safety-audit | 5/19 | live runs: PL1 (#4675), TF2 (#4667) and UR4 (#4696); drafts with no run going: UR5 (#4693), UR6 (#4697) and CK1 (#4694); not started: SB0 (owner-run), CN1 to CN3, UR2, UR3, LB1 and SP1; slice F superseded by #4645 (#4660); docs/release-safety-audit |
| stalled-pr-follow-up | 4/6 | SF4 (the daemon acts) is a live run (#4665); SF5 waits on SF4; SF6 merged ahead of it (#4594); all six tasks approved 2026-12-01 (docs/stalled-pr-follow-up); D3620 to D3627 answered; the daemon's state on the owner's installation is unverified (F64) |

## To do or parked

| Spec | State |
| --- | --- |
| always-shared | 0 merged; plan only, no task approved (docs/always-shared): AS1 and AS6 wait on job-model J4 (#4684); it unblocks ground-rules UO6 |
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
| console-coordinator-v2 | none (Check C0 passed 2026-11-30) |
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
| no-prompt-policy | none (Checks 380 to 382 passed 2026-12-01 and 2026-12-03) |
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
