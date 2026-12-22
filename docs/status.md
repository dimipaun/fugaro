<!--
How this page is written

1. The **Merged** column holds only the count, tasks done out of tasks in the plan (`20/23`); "about" marks an approximate count (`about 35/45`), and `not counted` marks a plan whose tasks were never counted. Nothing else goes in that cell.
2. Every explanation of what remains goes in **Left**.
3. **Left** lists only the tasks still to do and the state of each (in a run, a draft PR #N, waiting on X, owner-run). Never finished work: merged tasks are counted in Merged and named nowhere else. A ruling on a still-open task may stay as a short clause on it.
4. **UAT** holds every spec whose agent work is complete: no live run, no open pull request, and no task an agent can launch or that waits on one; what is left is the owner's alone (owner-run checks, owner steps, owner decisions), and Left lists only those. Its test is the plan's remaining tasks, never the percentage, and when it is unclear whether an agent task remains the spec stays out of UAT. A spec with an agent task left sits in "Nearly There (NT)" at merged/total of 0.7 or more and in "Work in progress (WIP)" below 0.7; for an "about n/m" row, n/m decides. "Done" holds only specs with nothing left at all, owner work included.
5. A spec in the works (a task of it with a live run, a local agent's build or review, or an open pull request, draft or not, or a merged task) is in UAT, NT or WIP and never in "To do or parked", which holds only specs with nothing merged, no live run and no open pull request, plus the specs the owner parked by name (a parked spec keeps its merged count and is not worked until the owner unparks it).
6. A pull request is in one of five states, and the five words are the same ones everyone uses: **live** (a run is going on it, which is what rule 3's "in a run" means), **paused** (a run suspended itself on it and the orchestrator will resume it at a named time: it needs nothing from a person, is not landed and takes no follow-up while the pause stands), **ready** (no run is going, it is not a draft, and the last run that opened or followed it ended with the outcome `ready`, a review job's own outcome `reviewed` changing nothing), **stalled** (it had a run, no run is going, no pause stands and it is not ready — the outcome `draft`, a `[DRAFT]`-titled ordinary pull request on a host with no drafts included, or a ready one a person turned back into a draft) and **orphan** (no run ever produced or follows it). Landing is an action, not a sixth state: to **land** a pull request is to merge it as-is, with the findings it still carries recorded as follow-up tasks, rather than running another fix round (the `landing` skill). The five states name open pull requests only: `runs ls` never asks the host, so filter its stalled and ready rows against `gh pr list --repo <owner/name> --state open --limit 1000`.
7. Every table (UAT, NT, WIP, To do or parked and Done) sorts its specs alphabetically by name, ascending, case-insensitive; a row moved between tables takes its place there.
8. The page opens with its date and commit and a one-line menu linking each section (UAT, NT, WIP, To do or parked, Done): no list of merged pull requests, no summary of the week. What is merged is counted in Merged and named nowhere else.
-->

# Fugaro: status of every spec under docs/

As of 2026-12-22 (US Eastern), read from `main` at `d65b270487`.

[UAT](#uat) · [Nearly There (NT)](#nearly-there-nt) · [Work in progress (WIP)](#work-in-progress-wip) · [To do or parked](#to-do-or-parked) · [Done](#done)

## UAT

| Spec | Merged | Left |
| --- | --- | --- |
| account-aliases | not counted | owner Check 550 (rewritten, #4405; waits on a binary with #4469) |
| account-token-bundle | 8/8 | owner Check 1190; decisions D4150–D4154 answered; docs/account-token-bundle |
| accounts-add | not counted | owner checks LC1 to LC4 |
| always-a-budget | 19/19 | owner-run Check 790 (a pass of 2026-11-29 is recorded in its section; Check 791 passed 2026-11-29; its script fixes merged, #4218) |
| api-key-review | not counted | owner Check 330 (AK8); its premise `agent.auth: api-key` is gone since 0.31.0, so it wants a re-plan or a waiver |
| batch-run-identity | 27/27 | owner-run Check 831; C1, BRS, BR0 and BR6 approved 2026-11-20; the owner settled the link on 2026-11-29: it rests on the identity token's four claims, `compute.instances.get` is a cross-check; owner 2026-12-01: best effort for 0.33.0 |
| bitbucket-credentials | not counted | T3.3 is a parked agent task, not a check; owner Check 148's read half, once the coordinator job is deployed (`fugaro update --firebase-project <id> --coordinator`); T3.3's trust paths |
| bitbucket-token-types | not counted | owner Checks 590 and 591 |
| bitbucket-workspace-token | 11/12 | owner-run T1.4 (Checks 180 and 181) |
| build-shards | 15/15 | owner-run Check 1300 (its script merged, #5770); `build` is optional or a list of shards, outside readiness; D4330, D4332–D4338 answered; docs/build-shards |
| c39-review-identity | not counted | owner Check 601 (this spec's check, numbered 530 until renumbered); step 8 cannot pass while open item 5 is open |
| cache-fallback-warm | 11/11 | owner-run Check 1131 (its script merged, #5720); decisions D3970–D3980; docs/cache-fallback-warm |
| cache-shards | 9/9 | owner-run Check 1270 (its script merged, #5758); decisions D4300–D4305; docs/cache-shards |
| catalog-build-context | not counted | owner Check 292 (run 2026-12-08: failed at `fugaro update`, which wanted a terminal confirmation; the script now runs it at a pseudo-terminal, #5084; rerun it; waits on a release that carries `agent.auth`'s removal), on the sandbox installation only (issue #1738) |
| catalog-build-converge-cycle | 6/6 | owner-run Check 1490 on the real 0.45.0; released in 0.45.0; D4700–D4704 answered; docs/catalog-build-converge-cycle |
| catalog-downloads-mirror | 11/11 | owner-run Check 1170 (`TestLiveCatalogDownloadsMount`, its live test) and Check 1171; decisions D4070–D4077; docs/catalog-downloads-mirror |
| cli-output-console-graph | not counted | owner Check 310 (its `--scratch` run passed 2026-12-03: every measured row PASS; the converged-run reading, which `--scratch` cannot measure, is not measured), Checks 311 and 313, and Check 314 (run 2026-12-03, incomplete: T2 needs a viewer-only account) |
| cloud-skills-plugins | 17/17 | owner-run Checks 1430, 1431 and 1432; the hooks-from-`--plugin-dir` smoke is unproven; D4540–D4551 answered; released in 0.45.0; docs/cloud-skills-plugins |
| command-lists | 10/10 | owner-run Check 1120 (its script merged, #5454); D3950 to D3954 answered |
| command-logs | 10/10 | optional owner re-run of Check 310 (its G7 reads the root log, #5767); decisions D4320–D4328; docs/command-logs |
| compute-backend | not counted | owner Checks 57b and 124a; 124b to 124d cannot pass because every Batch launch is refused (AB9, D3021), so they want a waiver or a re-plan |
| console-dependency-graph | not counted | owner Check 123 (the graph in the packed, signed macOS app, GV2.6) |
| console-fixes | 34/37 | owner Check 871 after the build (Check 870 ran 2026-11-30: the owner accepted its timings for now, to be revisited as a separate task); owner decisions: the amended D3215, D3217, D3218, D3220, D3223, D3224, tension T1 and the reindex IAM question (O3, O4, O6, O7) |
| console-fixes-dec | 40/40 | all tasks approved by the owner 2026-12-04 (docs/console-fixes-dec); feeds console 0.131.0 "Zwetschge" (owner 2026-12-08; no tag go; 0.130.0 "Zucchini" is released); FL8 merged (#4950); owner-run Checks 1010 to 1012 |
| console-fixes-late-nov | 27/27 | console 0.130.0 "Zucchini" is the owner's release (scope set 2026-11-30; tagged 2026-12-07 with the CLI 0.36.0); R-window-fields and R-halt-count were never needed and are dropped from the plan; docs/console-fixes-late-nov |
| console-improvements | 46/46 | owner-run Checks 710 (re-record the Live and Graph goldens), 711 (read timings) and 712 (the wizard on a scratch project) |
| console-windows | not counted | owner Check 119 |
| credentials-service | not counted | owner-run Checks 91, 92, 94, 95 and 99 |
| cross-repo-context | 15/15 | owner Check 1250; D4250–D4258 answered; docs/cross-repo-context |
| doctor-output | 11/11 | owner-run Checks 1400 and 1401, runnable on 0.44.0 (released 2026-12-20); D4490–D4506 answered; docs/doctor-output |
| engines | 20/20 | owner Check 1180 (docs/engines); decisions D4120–D4139 |
| enrolment-after-0-41-0 | 7/7 | T8 is absorbed by job-model J5d-b14a2 and b14b (#5564, #5592): no shared rows remain; no owner step; docs/enrolment-after-0-41-0 |
| failure-classes | not counted | owner Check 350 |
| fence-egress | 11/11 | owner Checks 1160 and 1162; decisions D4050–D4067 answered; docs/fence-egress |
| fixes-after-0-41-0 | 10/10 | owner-run Checks 1210 to 1212; D4180–D4185 answered; docs/fixes-after-0-41-0 |
| fixes-after-0-42-2 | 22/22 | owner-run Checks 1350 to 1352, after `fugaro update`; D4380–D4393 answered 2026-12-17; docs/fixes-after-0-42-2 |
| fixes-after-0-42-2-followups | 12/12 | owner-run Check 181 retired and Check 670 rewritten (K1, K2), not run; D4400–D4406 answered 2026-12-17; docs/fixes-after-0-42-2-followups |
| fixes-after-0-43-0 | 20/20 | owner-run Check 980's rerun on `sandbox`, which exercises C6 and C10; D4420–D4428 answered; docs/fixes-after-0-43-0 |
| fixes-after-0-43-0-followups | 31/31 | owner decision: #5897 stays open for the scripts-live shards (F2 found no cause in 200 runs under load); released in 0.45.0; docs/fixes-after-0-43-0-followups |
| forge-authorship-images | 23/23 | `checkout: shared` stays refused; owner-run A5 (Check 230, text only, not run); owner Checks 232, 234 and 235 text only, not run; B2 closed by the owner 2026-11-21 as superseded by the orchestrator's E8, not counted in the 23; the plan's State lines date from 2026-11-10; the image-setup overlap is C6 and C8's C8c — [reconciliation-image-setup.md](forge-authorship-images/reconciliation-image-setup.md) |
| git-credentials-through-service | 38/38 | release 1 (G1 to G16b, G20, G20d, G25) shipped in 0.39.0; release 2 complete on `main`; follow-ups (not plan tasks): the G23 fix (#5354) and G23b (#5355), merged; owner-run Checks 1100, 1101 and 1102, not run; D3900 to D3910 answered; every task was a security path |
| go-to-market | 11/12 | owner G2.5 (the inputs, the preview deploy and Checks 160 and 161) and owner Check 162 (run 2026-12-03: the estimate and the recorded figure disagree 2.9x; its section holds the reading) |
| hidden-prompt-echo | 3/3 | owner-run Check 1320 (a person reads the screen, no script); D4350–D4354 answered; docs/hidden-prompt-echo |
| image-build-checkout-dockerfile | 1/1 | owner Check 1310; D4340 answered; docs/image-build-checkout-dockerfile |
| image-build-grant-subset | 1/1 | owner U1: a live multi-repository Bitbucket catalog build (`docs/gcp-live-checklist.md`); docs/image-build-grant-subset |
| image-build-source | 5/5 | owner Check 1280; D4310–D4313 answered; docs/image-build-source |
| image-env | not counted | owner Check 291 |
| image-setup-skill | not counted | owner Checks 500 and 501 |
| in-run-targeted-verify | 8/8 | owner-run TV4's measurement of a documents-only change's compile peak (docs/test-time/measurement.md); no release ships TV6 without fixes-after-0-41-0 T4 (D4185) |
| issue-mine | not counted | owner re-runs of Checks 470 (its issue-record read and two human steps), 471 (its cache-cleared row) and 472 (at size) |
| job-launch-grant | 16/16 | owner-run Check 1451 (steps 1 and 2 passed 2026-12-22, run 43e3, owner launcher; step 3 and a non-owner launcher owed), then Check 1452; CL3, DOC1 and DOC2 are on `main` (0.46.0); the rest is released in 0.45.0; docs/job-launch-grant |
| job-model | 67/68 | R-JOBNAME-default is conditional; owner-run Checks 980 (run 2026-12-18 on `sandbox`: incomplete) and 981 (run 2026-12-17: aborted); docs/job-model |
| keys-through-service | 17/17 | owner-run Checks 50, 780 and 781 (Check 50 flips the Claude-through-a-provider refusal, release A; its script fixes are on `main`, #4470, #4472); `R-entry-name` is a conditional amendment, not counted; KS6, KS9 and KS10 withdrawn (2026-11-20, replaced by model-credentials-routing); D3000–D3015 answered 2026-11-19 and 2026-11-20; two releases |
| launcher-does-not-mint | 26/26 | owner-run Checks 840 and 841 |
| licence-key-v2 | 22/24 | owner-run K0.1 (counsel and the privacy text: the packet is drafted for the owner to send), K0.2 (the production signing keys, the same step as subscriptions S3.8 and portal P0.4; the services half of P0.4 is not applied) and K5.2 (the Paddle account); owner Checks 560–564 |
| licensing | 23/24 | owner-run L0.2 (confirm the CLA bot's allow-list); the next Terms version is a redline with counsel |
| location-preference | 18/18 | owner-run Checks 820 and 821; the owner redeploys the key service with LP15 |
| managed-flag-ergonomics | 12/12 | owner Check 860 (docs/managed-flag-ergonomics; 861 passed 2026-12-06); D2211-D2219 and D3160 answered |
| merge-judge-slot | 4/4 | owner-run Check 1450 (a named judge model), runnable on 0.44.0 (released 2026-12-20); D4591–D4596 answered; docs/merge-judge-slot |
| mobile | 73/75 | owner P2.3 and P4.4 and their owner-run checks 81, 82 and 89. Not counted in the 75: the voice-session plan (6/26), which has no row here and waits on D207 and the approval of VS2 |
| mobile-auth | not counted | owner Checks 620 to 627; P5's D231 gap (revoking the last device empties the node, so the next publish re-seeds the revoked entry), a follow-up awaiting the owner's decision |
| model-ab-testing | not counted | owner Checks 210 to 212 |
| model-crafts | not counted | owner Checks 628 to 632 (Check 631's declaration at a terminal the CLI recognises merged, #4703; 631 run 2026-12-03, blocked), re-runs of 420 and 421, and 422 |
| model-credentials-routing | 80/83 | owner: after the CLI release carrying #4765, #4796 and #4797 (the credentials service's rate-limit relay and pause fixes), run `fugaro update`, then rerun Checks 521 (attempted 2026-12-04, blocked by #4765), 520, 550, 631, 50 and 580 (failed at the run row 2026-11-26); the owner defers Check 880 (2026-11-26); PL8 (#4574) withdrawn by the owner; X6, X7 and X9 handed to job-model whole (D3604), the three conditional amendments R-chain-answer, R-designation and R-pause-record never raised, not counted; release 1 is 0.32.0, release 2 is complete (X8 dropped vertex auth, owner-accepted); PL2: `accounts add` writes a lone account (D3198); `agent.auth` is removed (#4395, #4394); supersedes credentials-belong-to-models (docs/model-credentials-routing) |
| more-fixes-after-0-41-0 | 9/9 | owner Checks 1240 to 1242, after `fugaro update`; D4240–D4243 and D4247 answered 2026-12-15; docs/more-fixes-after-0-41-0 |
| no-repo-credential-tie | 18/18 | owner Checks 1020 and 1021; D3800 to D3809 answered by the owner 2026-12-08; every task was a security path |
| one-project-file | 13/13 | owner-run Checks 1380 and 1381, after the release; the failed record of `project_config_generation` into a local file the editor refuses is a follow-up (#6064); released in 0.45.0; docs/one-project-file |
| orchestrator-graph-estimates | 39/39 | owner-run Checks 700–703; the owner's confirmation of the decisions amended after review (O4) |
| own-pool-grant | 1/1 | owner-run Check 1530, after the 0.46.0 release, on Check 1520's setup; D4780–D4782 answered; G1 is on `main`; docs/own-pool-grant |
| periodic-reviews | 16/17 | owner-run R5; owner Checks 136 (a run on 2026-12-08 reads FAIL: nothing is due until the next report period, rerun on 2026-12-09), 341, 342 and 343 |
| person-identity-header | 2/2 | owner-run Check 1500 on the real 0.45.0; released in 0.45.0; D4720–D4723 answered; docs/person-identity-header |
| portal | 36/42 | owner P0.1 to P0.6, in the order P0.1 and P0.4, then P0.2, then P0.5 and P0.6 (the services half of P0.4, the signing keys, is not applied); owner Checks 570 to 575 |
| post-review-triage | not counted | owner TR13 (Checks 490 to 492) |
| project-config-publishing | 25/25 | owner Checks 1180 and 1181 (K1) and Check 1182 (the mirror); decisions D4090–D4105; docs/project-config-publishing |
| project-repos-add-shared-jobs | 4/4 | owner decision: the T1 `shared` marker fails closed; docs/project-repos-add-shared-jobs |
| repos-add-bulk | 4/4 | owner-run Check 1340; D4370–D4375 answered; docs/repos-add-bulk |
| repos-management | 7/7 | owner Check 670 (needs a throwaway installation and the App's .pem; its preflight for a repository not yet enrolled merged, #4700; run 2026-12-03, blocked) after `fugaro update` on 0.29.5 |
| required-version-stamp | 12/12 | lift L1 of the repo-coupling audit, then L8 |
| retire-allow-data-to | 17/17 | owner Check 1230 (after `fugaro update` on 0.42.0); docs/retire-allow-data-to |
| review-against-task | not counted | owner Check 750 (run 2026-12-03, blocked; no fix run or pull request found for it) |
| review-job | not counted | owner Checks 610 and 611 |
| review-levels-ab-jobmax | about 31/34 | owner T3.2 (the store privacy forms) and T4 (Terms §7.3, with counsel); owner-run Checks 270 (a Critical run whose L3 rejects once), 271 (a scrubbed console crash report) and 272 (the app's crash reports before pairing; its paired half waits on mobile-identity-pairing M2 and M3); model-ab-testing's Check 211, until which U4's miss rate stays `unreliable` |
| rigor-modes | about 46/48 | owner-run T7.3 (this repository's own rigor block) and T8.2 (Check 127) |
| roles-scopes | not counted | owner live check that a viewer cannot launch or cancel |
| run-limit-carry-over | not counted | owner-run live check: a chain that halts at its dollar cap, continued with `--continues`, reports a smaller remaining than it started with |
| run-messages | 10/11 | owner-run RM8 (Check 740): FAIL on record 2026-12-08 (run a68a): both messages undelivered, the task ended before they were sent, so U2 and U3 are untested; the script fix merged (#5069); re-run it |
| secrets-brokering | 51/65 | no code task left in the plan: the 14 open are 9 owner check runs and 5 record commits waiting on the owner's pasted output. 0.27.0 is tagged (2026-11-21), so every check is runnable once the installation has fugaro 0.27.0 and `fugaro update`: B4.2 (Check 195), B5.6 (Check 197), B2.6 and B2.8 (Check 193), B3.7 and B3.9 (Check 194), B4.8 and B4.10 (Check 196) and B5.8 (Check 197's --after-flip half); records B1.16, B2.9, B3.10, B4.11 and B5.9 follow their checks; every script is on main; Checks 193, 194, 196 and 197 are rewritten to one pass (#4390, #4393, #4392, #4391) and none has run since; the dynamic-delivery subfolder (22/22) is not in the 65 and has nothing left; the image-secrets subfolder (docs/secrets-brokering/image-secrets, #3787) is not in the 65 either: 15/15 merged; Check 195's script fix is merged (#4210); B4.9's build half is withdrawn (owner's option A, 2026-12-05, #4903): a repository's builds mount their credentials again |
| setup-wizard | not counted | owner Checks 27 and 111 |
| shared-jobs-default | 32/32 | owner Checks 580 (waits on a release that carries `agent.auth`'s removal), 581 and 582 |
| short-run-ids | not counted | owner SR13 (Check 440 as a script and Check 441 as the register's steps) |
| spend-accuracy | not counted | owner-run OR1 and Check 651; Check 650 ran 2026-12-03 (U1 answered, U2 and U5 open) |
| stalled-pr-follow-up | 6/6 | owner check that the daemon acts on the owner's installation (F64: its state there is unverified) |
| stateless-orchestrator | not counted | owner Checks 301 to 305 (O16b; 301 deferred); the orchestrator's state is stale (goal not set); the daemon could not mint its ID token (fixed, #5042; it needs the next release, `brew upgrade` and `fugaro update`) and its breaker has been tripped since 2026-12-08T02:29Z (fix merged, #5067; a restart clears it); item management merged (#5068) |
| subscriptions | about 41/50 | owner-run S0.7 (the app's first release), S1.10 (Check 178, deferred), S3.7 and S3.8 (now the portal's P0.4 to P0.6 and licence-key-v2's K0.2), S6.4, S7.4, S8.1, S8.2, S8.5 and S8.6 |
| task-governance | not counted | owner Checks 137 and 138 |
| test-level-selection | 13/17 | owner-run Checks 1022 (failed 2026-12-09: no scoped runs yet; future launches carry `--verify-run` and `--verify-packages`) and 1024, and step O3c; Check 1023 passed 2026-12-14 (5 rounds, no flake: docs/test-level-selection/measurement.md) (the miss-report step copied into `ci.yml`); T4's narrowing is off (`FUGARO_VERIFY_LABELS=1`) until Check 1024 passes; O1 answered 2026-12-12: a check fails a change that adds a source file with no entry in the label map (a docs PR and a task follow) |
| test-shards | 14/14 | owner-run Check 1130 (its script merged, #5559); a workflow's `test` may be a list of named shards in `fugaro.yaml` version 2, never narrowing the final verify; D3970–D3981; docs/test-shards |
| troubleshoot-cloud | not counted | owner Check 680 (run line given 2026-12-08; part (a) retired, #4799; run 2026-12-03, blocked; part (c) FAIL 2026-12-08: the cloud diagnosis job (run 1b47) produced no diagnosis.json) |
| update-after-0-39-0 | 15/15 | owner Check 1141 and the image rehearsal, still owed (Check 1141: a Bitbucket catalog entry over 100 context entries; Check 1140 passed 2026-12-12 on 0.39.2, run bb47 opened PR #8 on dimipaun/fugarosandbox); 0.39.1 and 0.39.2 released 2026-12-12 with P4 and R1 added; D4000 to D4008 answered; issues #5282 to #5284 closed |
| update-after-0-41-0 | 6/6 | owner Check 1200, the image rehearsal, `brew upgrade` then `fugaro update` on 0.41.2; D4170 to D4173 answered by the owner 2026-12-14; docs/update-after-0-41-0 |
| update-base-branch | 2/2 | owner decision U2: an entry 0.41.2 already rewrote is restored by hand, or `update` repairs it; docs/update-base-branch |
| update-output | 19/19 | owner-run Checks 1410 and 1411, runnable on 0.44.0; P2b landed (the root is planned twice on a version change, D4443 amended) and is released in 0.45.0; docs/update-output |
| update-overhaul | 20/20 | owner Check 960 (NU4 waits on it; no script exists; the 2026-12-08 reading did not reproduce the service redeploy, one machine only); UP3 merged (#4686) after its revert (#4589) and PU2 merged (#4601); docs/update-overhaul |
| vision-model | not counted | owner Checks 520 and 521 (521's refusal reason merged, #4702; 521 run 2026-12-03, blocked; they wait on a release that carries `agent.auth`'s removal), the reserved Check 522; issue #1865 (milestone 0.26.0) |
| workspace-credentials | 18/18 | owner-run Checks 850 and 851 |
| workspace-pattern-enrolment | 12/12 | owner Checks 1110 and 1111; D3930, D3931, D3932, D3934, D3935 and D3937 answered by the owner 2026-12-10 |
| workspace-projects-users | 26/26 | owner-run Checks 720 and 721 |
| workspace-service | 25/25 | owner-run Checks 770–773, once the installation has fugaro 0.27.0 and `fugaro update` |
| write-output | 11/11 | owner-run Check 1440, runnable on 0.44.0 (released 2026-12-20); D4560–D4569, D4590 answered; docs/write-output |

## Nearly There (NT)

| Spec | Merged | Left |
| --- | --- | --- |
| credsrv-on-exhausted | 11/12 | I1 not launched (the three outcomes, end to end); T6 is on `main` (Check 1040 passed 2026-12-21); D3850 to D3853 answered 2026-12-09; docs/credsrv-on-exhausted |
| mobile-identity-pairing | about 43/45 | M2, I1 and D1 merged (#4835, #4858, #4966); X3 merged (#4677); UP1 is held until P8 (owner 2026-12-09); Z0 answered 2026-12-08 (#5045); Z3 (the usage meter) merged (#5053); P8 (pin the production keys) is held for the production root-key ceremony and Checks 730 and 737 (owner 2026-12-01); the count is about: M2, I1, D1, J1, J3, J5r, Z1, Z2 and Z3 are on `main`; owner-run M0 and Checks 730 to 737 (scripts on main) |
| release-safety-audit | 15/19 | not started: SB0 (owner-run), CN2, CN3 and SP1; slice F superseded by #4645 (#4660); docs/release-safety-audit |

## Work in progress (WIP)

| Spec | Merged | Left |
| --- | --- | --- |
| craft-effort | 9/16 | 7 tasks left, all approved, owner-confirmed for 0.46.0 (must-have); C1, R1, P1, T1, T2, T4, T5, T5b and T6 are on `main`; T7 and T3a in a local agent's build; T3b to T3d, I1 and D1 wait on those; effort is the node's alone (D4643–D4645); a checkout's `.claude/settings.json` effort is ignored (owner 2026-12-22), a small follow-up task is owed; D4630–D4645; docs/craft-effort |
| fixes-after-0-45-0-batch | 5/26 | 21 tasks approved by the owner 2026-12-21, owner-confirmed for 0.46.0 with the #6064 carry-overs; G1 is released in 0.45.0, K1, K8, P1 and P2 are on `main`; started and not counted: K2 (the pause footer field `readonly_restored`), K3's fork-point read test, K4's refusal of a gitlink, symlink or undecodable `fugaro.yaml` at the start commit and of `start==''` at push time, K5's LFS delete on `ErrMismatch` (the generation-conditioned `DeleteIf` is still K5), K6 (the `plugin.json` object, the reserved name `fugaro`, the review and artifact skip) and part of K7; docs/fixes-after-0-45-0-batch |
| fixes-after-0-45-1 | 3/15 | 12 tasks left, all approved, in the 0.46.0 list, not its gate (best effort); D1, M2 and A1 are on `main`; I1 queued to land; O1 has a merge conflict; S1, S3, O2 and K3 not landed; D4800–D4809; docs/fixes-after-0-45-1 |
| followups-after-0-44-0 | 14/19 | 8 tasks approved by the owner, none launched, owner-confirmed for 0.46.0; K1, K2, P2, P4, C1, C2, P1, W1, W2, J1, J2, J3, J4, E1 and E1b are on `main`; D4660–D4669; docs/followups-after-0-44-0 |
| more-fixes-after-0-45-1 | 6/20 | 14 tasks left, all approved 2026-12-22; in the 0.46.0 list, not its gate (best effort); RM1, R1, L1, F1, P1 and K1 are on `main`; A1's push was refused (non-fast-forward); S1 waits on fixes-after-0-45-1 S1 and S3; D4820–D4832; docs/more-fixes-after-0-45-1 |
| personal-pools-default | 6/15 | 9 tasks left, all approved 2026-12-21, scheduled for 0.46.0 (must-have); S1, S2, V1, C1, L1 and B1 are on `main`; S3 and X1 queued to land; L2, U1 and L3a in local review, L3b in a local build; I1, D1 and D2 wait on those; D4760–D4770; docs/personal-pools-default |

## To do or parked

| Spec | State |
| --- | --- |
| bitbucket-project-patterns | plan only, 0/21 merged; D4740–D4749; all approved by the owner 2026-12-21, none launched; docs/bitbucket-project-patterns |
| gitlab-support | parked by the owner: 0 merged; not built until a named need (a GitLab customer or repository), and then only after its own reconciliation of tokens and `Draft:` semantics (D610); no plan, no reconciliation written, nothing approved |
| local-runs | plan only, 0/18 merged (#5966); D4520–D4539 answered; all approved by the owner 2026-12-19, none launched, scheduled for 0.47.0; docs/local-runs |
| voice-module, collateral, backlog, plans, design | no plan or not a spec (plans holds v1's milestone plans M0 to M6, design holds v1 and update-in-flight) |

## Done

| Spec | Left |
| --- | --- |
| adopt-firebase-root | none recorded: a pre-layout spec, moved from docs/design and docs/plans on 2026-11-21, not re-counted |
| agent-env | none recorded: a pre-layout spec, moved from docs/design and docs/plans on 2026-11-21, not re-counted |
| always-shared | none (10/10; AS4 shipped in 0.34.0); docs/always-shared |
| artifact-runs | none recorded: a pre-layout spec, moved from docs/design and docs/plans on 2026-11-21, not re-counted |
| base-image | none recorded: a pre-layout spec, moved from docs/design and docs/plans on 2026-11-21, not re-counted |
| binary-allow-rule | none (all approved 2026-11-15) |
| bucket-iam | none recorded: a pre-layout spec, moved from docs/design and docs/plans on 2026-11-21, not re-counted |
| budget-token-channel | none recorded: a pre-layout spec, moved from docs/design and docs/plans on 2026-11-21, not re-counted |
| catalog-builds-are-the-projects | none (15/15; I2 merged, #5323, #5327; the plan's spec reverses repo-image-removal §2.4 and D1202) |
| central-orchestrator | superseded by stateless-orchestrator |
| checkpoint-pushes | none recorded: a pre-layout spec, moved from docs/design and docs/plans on 2026-11-21, not re-counted |
| ci-affected-tests | none (12/12; Check 800 passed 2026-12-06, its nightly strace-cost row unmeasured and accepted) |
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
| coupling-rigidity-audit | none (5/5; CR10 and CR11 ruled public on 2026-12-05); the second pass only on request |
| credentials-belong-to-models | superseded by model-credentials-routing (2026-11-21): 5/38 merged; every not-merged task is withdrawn and carried by the new plan, and the owner halted any launch from this one |
| credentials-identity-repo | none (13/13; T9 the phase-2 gate and table drop #5115, T10 #5212, T11 #5211) |
| diagnose-agent | none (Checks 410 and 411 passed 2026-12-06, 412 on 2026-12-01) |
| desktop-console | none recorded: a pre-layout spec, moved from docs/design and docs/plans on 2026-11-21, not re-counted |
| desktop-console-v2 | none recorded: a pre-layout spec, moved from docs/design and docs/plans on 2026-11-21, not re-counted |
| ee-reorg | owner E3.4 (Checks 200 and 201, scripts on main, not yet run); E4.1 deferred |
| feature-matrix | CR1 is not raised, so it is not counted; D2440–D2449 answered; no check taken; no after-deploy step |
| forge-labels | owner Check 640 passed on 2026-11-22 (U1 and U3 answered YES; #3649 is closed) — nothing of the plan is left; the stale `fugaro:failed` label fix merged (#5059) |
| generic-tool | none recorded: a pre-layout spec, moved from docs/design and docs/plans on 2026-11-21, not re-counted |
| grade-engines | none (18/18; released in 0.45.0; D4570–D4589 answered); docs/grade-engines |
| ground-rules | none (51/51; UO6 merged, #4929; always-shared AS4 shipped in 0.34.0) |
| headroom-compression | none recorded: a pre-layout spec, moved from docs/design and docs/plans on 2026-11-21, not re-counted |
| how-to | not a spec |
| image-map-by-provider | none (Check 940 passed 2026-11-29; all tasks approved 2026-11-25) |
| image-refresh | none recorded: a pre-layout spec, moved from docs/design and docs/plans on 2026-11-21, not re-counted |
| in-job-review | historical; delivered through cloud-senior-review, review-levels and api-key-review |
| intake-standalone | none (8/8; T7 and T8 needed no code once the shared-config fence merged, #5016); docs/intake-standalone |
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
| one-provider-key | none: owner live check PASSED 2026-12-08 on the installation `fugaro`: `fugaro update` then `fugaro creds ls` showed the project entry `provider-key--openrouter` and three repositories keeping their own differing OpenRouter value, named in one line; the equal-entry collapse is not observed live (no entry was equal), covered by its tests |
| outer-loop-escalation | built (E0 to E13 and E16 merged) but not working yet: the orchestrator daemon is not running (no loaded launchd job; its state was last written 2026-11-14) and the runner writes no `findings.json`, so every triage reads `findings_absent` and only recommends until the writer lands (run a8f5, draft #3970); owner Checks 540 to 542 not run: 540 waits on the writer, 542 is runnable once the App's merge permission is granted on a sandbox repository and prints which pieces of the daemon's identity are missing |
| plugin-user-scope | E1, the release itself (rides the next CLI release; no operator step) |
| project-centric | none recorded: a pre-layout spec, moved from docs/design and docs/plans on 2026-11-21, not re-counted |
| project-image-catalog | none |
| project-named-oauth-tokens | none recorded: a pre-layout spec, moved from docs/design and docs/plans on 2026-11-21, not re-counted |
| project-secrets | none recorded: a pre-layout spec, moved from docs/design and docs/plans on 2026-11-21, not re-counted |
| project-wide-repo-keys | none (14/14; D4030–D4034 answered, D4031 not the recommendation, D4034 withdrawn); docs/project-wide-repo-keys |
| project-workflow-secrets | none |
| provider-price-catalog | none recorded: a pre-layout spec, moved from docs/design and docs/plans on 2026-11-21, not re-counted |
| provider-routes-onboarding | none (5/5; text-only tasks, no owner check) |
| recipes | none recorded: a pre-layout spec, moved from docs/design and docs/plans on 2026-11-21, not re-counted |
| registry-remote-repository | none recorded: a pre-layout spec, moved from docs/design and docs/plans on 2026-11-21, not re-counted |
| repo-coupling-audit | none of the plan (7/7 merged); D3237's rulings on B1 to B19, D3238's lift waves (amended) and D3239's rescope of L5 recorded 2026-11-23; the lift specs L1, L5 and L8 (wave 1) are next, none written, nothing of the lift implemented |
| repo-image-removal | R0 and R1 merged; §2.4's build-accounts removal reversed 2026-12-08 (#5054, catalog-builds-are-the-projects); R2 to R10 moved to job-model (D3605), which counts them |
| repo-override-rulings | none (50/50; R-lift-phase and R-planner-change are contract changes never raised, and release B shipped without them); docs/repo-override-rulings |
| repos-status-profile-jobs | none (1/1; T1 merged, #5632); docs/repos-status-profile-jobs |
| retire-agent-auth | none (28/28; RA25 merged, #5168; RA11's review finding merged as a follow-up, #5082) |
| retire-image-mirror | none recorded: a pre-layout spec, moved from docs/design and docs/plans on 2026-11-21, not re-counted |
| rigor-command | none (R2 to R5 closed 2026-11-10 as duplicates of settings-commands and config-management, which win) |
| roles | none recorded: a pre-layout spec, moved from docs/design and docs/plans on 2026-11-21, not re-counted |
| run-without-checkout | no live check covers a launch from outside a checkout |
| runs-ls-speed | none (8/8 merged; `--state` and `--pr` index-backed again, #4997); Check 760 passed 2026-11-22; D2960–D2967 taken as recommendations |
| security-classification | none |
| settings-commands | none |
| shared-config | none recorded: a pre-layout spec, moved from docs/design and docs/plans on 2026-11-21, not re-counted |
| shared-table-removal | none (3/3; fixes CR7 and CR11 of coupling-rigidity-audit); T1 #4949, T2 #5011, T3 #4946 |
| troubleshoot-issue | none |
| update-executable-changes | none (1/1; T1 merged, #5890, ships in the release after 0.43.0; D4360–D4364 answered); docs/update-executable-changes |
| update-from-anywhere | none (21/22 merged; Check 930 passed 2026-11-30; R-view-files only if raised, never raised; U11 is cancelled, not counted) |
| upgrade | none recorded: a pre-layout spec, moved from docs/design and docs/plans on 2026-11-21, not re-counted |
| voice | none recorded: a pre-layout spec, moved from docs/design and docs/plans on 2026-11-21, not re-counted |
| watch-queued | none recorded: a pre-layout spec, moved from docs/design and docs/plans on 2026-11-21, not re-counted |
| website | W3.3 explainer video (parked), owner Check 69c (not written yet; 69a and 69b passed 2026-11-15) |
| website-changelog | WC4 lands with the next release |
| windows-cli | superseded by console-windows |
| workspaces | none |
