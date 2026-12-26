<!--
How this page is written

1. The **Merged** column holds only the count, tasks done out of tasks in the plan (`20/23`); "about" marks an approximate count (`about 35/45`), and `not counted` marks a plan whose tasks were never counted. Nothing else goes in that cell.
2. Every explanation of what remains goes in **Left**.
3. **Left** lists only the tasks still to do and the state of each (in a run, a draft PR #N, waiting on X, owner-run). Never finished work: merged tasks are counted in Merged and named nowhere else. A ruling on a still-open task may stay as a short clause on it.
4. **UAT** holds every spec whose agent work is complete: no live run, no open pull request, and no task an agent can launch or that waits on one; what is left is the owner's alone (owner-run checks, owner steps, owner decisions), and Left lists only those. Its test is the plan's remaining tasks, never the percentage, and when it is unclear whether an agent task remains the spec stays out of UAT. A spec with an agent task left sits in "Nearly There (NT)" at merged/total of 0.7 or more and in "Work in progress (WIP)" below 0.7; for an "about n/m" row, n/m decides. "Done" holds only specs with nothing left at all, owner work included.
5. A spec in the works (a task of it with a live run, a local agent's build or review, or an open pull request, draft or not, or a merged task) is in UAT, NT or WIP and never in "To do or parked", which holds only specs with nothing merged, no live run and no open pull request, plus the specs the owner parked by name (a parked spec keeps its merged count and is not worked until the owner unparks it).
6. A pull request is in one of five states, and the five words are the same ones everyone uses: **live** (a run is going on it, which is what rule 3's "in a run" means), **paused** (a run suspended itself on it and the orchestrator will resume it at a named time: it needs nothing from a person, is not landed and takes no follow-up while the pause stands), **ready** (no run is going, it is not a draft, and the last run that opened or followed it ended with the outcome `ready`, a review job's own outcome `reviewed` changing nothing) (nor does `release_pending`), **stalled** (it had a run, no run is going, no pause stands and it is not ready — the outcome `draft`, a `[DRAFT]`-titled ordinary pull request on a host with no drafts included, or a ready one a person turned back into a draft, or one whose run was kept a draft on request (`--draft`), which needs no follow-up, only a person's word) and **orphan** (no run ever produced or follows it). Landing is an action, not a sixth state: to **land** a pull request is to merge it as-is, with the findings it still carries recorded as follow-up tasks, rather than running another fix round (the `landing` skill). The five states name open pull requests only: `runs ls` never asks the host, so filter its stalled and ready rows against `gh pr list --repo <owner/name> --state open --limit 1000`.
7. Every table (UAT, NT, WIP, To do or parked and Done) sorts its specs alphabetically by name, ascending, case-insensitive; a row moved between tables takes its place there.
8. The page opens with its date and commit and a one-line menu linking each section (UAT, NT, WIP, To do or parked, Done): no list of merged pull requests, no summary of the week. What is merged is counted in Merged and named nowhere else.
-->

# Fugaro: status of every spec under docs/

As of 2026-12-25 (US Eastern), after release 0.49.0: read from `main` at `c38448a762`, with `integration/0.50.0` merged in.

[UAT](#uat) · [Nearly There (NT)](#nearly-there-nt) · [Work in progress (WIP)](#work-in-progress-wip) · [To do or parked](#to-do-or-parked) · [Done](#done)

## UAT

| Spec | Merged | Left |
| --- | --- | --- |
| accounts-add | not counted | owner checks LC1 to LC4 |
| api-key-review | not counted | owner Check 330 (AK8); its premise `agent.auth: api-key` is gone since 0.31.0, so it wants a re-plan or a waiver |
| batch-run-identity | 27/27 | owner-run Check 831; C1, BRS, BR0 and BR6 approved 2026-11-20; the owner settled the link on 2026-11-29: it rests on the identity token's four claims, `compute.instances.get` is a cross-check; owner 2026-12-01: best effort for 0.33.0 |
| bitbucket-credentials | not counted | T3.3 is a parked agent task, not a check; owner Check 148's read half, once the coordinator job is deployed (`fugaro update --firebase-project <id> --coordinator`); T3.3's trust paths |
| bitbucket-project-patterns | 21/21 | owner-run Check 1510, after 0.47.0 and `fugaro update`; docs/bitbucket-project-patterns |
| bitbucket-token-types | not counted | owner Checks 590 and 591 |
| bitbucket-workspace-token | 11/12 | owner-run T1.4 (Checks 180 and 181) |
| build-shards | 15/15 | owner-run Check 1300 (its script merged, #5770); `build` is optional or a list of shards, outside readiness; D4330, D4332–D4338 answered; docs/build-shards |
| c39-review-identity | not counted | owner Check 601 (this spec's check, numbered 530 until renumbered); step 8 cannot pass while open item 5 is open |
| cache-fallback-warm | 11/11 | owner-run Check 1131 (its script merged, #5720); decisions D3970–D3980; docs/cache-fallback-warm |
| cache-shards | 9/9 | owner-run Check 1270 (its script merged, #5758); decisions D4300–D4305; docs/cache-shards |
| catalog-build-context | not counted | owner Check 292 (run 2026-12-08: failed at `fugaro update`, which wanted a terminal confirmation; the script now runs it at a pseudo-terminal, #5084; rerun it; waits on a release that carries `agent.auth`'s removal), on the sandbox installation only |
| catalog-build-converge-cycle | 6/6 | owner-run Check 1490 on the real 0.45.0; released in 0.45.0; D4700–D4704 answered; docs/catalog-build-converge-cycle |
| catalog-downloads-mirror | 11/11 | owner-run Check 1170 (`TestLiveCatalogDownloadsMount`, its live test) and Check 1171; decisions D4070–D4077; docs/catalog-downloads-mirror |
| cli-output-console-graph | not counted | owner Check 310 (its `--scratch` run passed 2026-12-03: every measured row PASS; the converged-run reading, which `--scratch` cannot measure, is not measured), Checks 311 and 313, and Check 314 (run 2026-12-03, incomplete: T2 needs a viewer-only account) |
| cloud-skills-plugins | 17/17 | owner-run Checks 1430, 1431 and 1432; the hooks-from-`--plugin-dir` smoke is unproven; D4540–D4551 answered; released in 0.45.0; docs/cloud-skills-plugins |
| composite-commands | not counted | owner Checks 390 to 392 (scripts on main; 390 failed on 2026-11-24, its fix is merged, #3874; rerun owed) |
| compute-backend | not counted | owner Checks 57b and 124a; 124b to 124d cannot pass because every Batch launch is refused (AB9, D3021), so they want a waiver or a re-plan |
| console-dependency-graph | not counted | owner Check 123 (the graph in the packed, signed macOS app, GV2.6) |
| console-fixes | 34/37 | owner Check 871 after the build (Check 870 ran 2026-11-30: the owner accepted its timings for now, to be revisited as a separate task); owner decisions: the amended D3215, D3217, D3218, D3220, D3223, D3224, tension T1 and the reindex IAM question (O3, O4, O6, O7) |
| console-fixes-dec | 40/40 | all tasks approved by the owner 2026-12-04 (docs/console-fixes-dec); feeds console 0.131.0 "Zwetschge" (owner 2026-12-08; no tag go; 0.130.0 "Zucchini" is released); FL8 merged (#4950); owner-run Checks 1010 to 1012 |
| console-improvements | 46/46 | owner-run Checks 710 (re-record the Live and Graph goldens), 711 (read timings) and 712 (the wizard on a scratch project) |
| console-windows | not counted | owner Check 119 |
| craft-effort | 17/17 | owner-run Check 1460, after the release; effort is the node's alone (D4643–D4645); D4630–D4645 answered; docs/craft-effort |
| credentials-service | not counted | owner-run Checks 91, 92, 94, 95 and 99 |
| cross-repo-context | 15/15 | owner Check 1250; D4250–D4258 answered; docs/cross-repo-context |
| doctor-by-role | 5/5 | owner-run Check 1290, after the release and `fugaro update` (#6660); decisions D5300–D5309; docs/doctor-by-role |
| engines | 20/20 | owner Check 1180 (docs/engines); decisions D4120–D4139 |
| engines-one-home | 8/8 | owner Check 1730 after the 0.50.0 release (docs/engines-one-home); decisions D5090–D5103 |
| fence-egress | 11/11 | owner Checks 1160 and 1162; decisions D4050–D4067 answered; docs/fence-egress |
| fixes-after-0-41-0 | 10/10 | owner-run Checks 1210 to 1212; D4180–D4185 answered; docs/fixes-after-0-41-0 |
| fixes-after-0-42-2 | 22/22 | owner-run Checks 1350 to 1352, after `fugaro update`; D4380–D4393 answered 2026-12-17; docs/fixes-after-0-42-2 |
| fixes-after-0-42-2-followups | 12/12 | owner-run Check 181 retired and Check 670 rewritten (K1, K2), not run; D4400–D4406 answered 2026-12-17; docs/fixes-after-0-42-2-followups |
| fixes-after-0-45-0-batch | 26/26 | owner-run Checks 1430, 1431 and 1432 (K8); docs/fixes-after-0-45-0-batch |
| fixes-after-0-45-1 | 15/15 | owner-run Checks 1540 and 1541; in the 0.46.0 list, not its gate; D4800–D4809 answered; docs/fixes-after-0-45-1 |
| followups-after-0-44-0 | 19/19 | owner-run Check 1470 (C1, C2); owner-confirmed for 0.46.0; D4660–D4669 answered; docs/followups-after-0-44-0 |
| forge-authorship-images | 23/23 | `checkout: shared` stays refused; owner-run A5 (Check 230, text only, not run); owner Checks 232, 234 and 235 text only, not run; B2 closed by the owner 2026-11-21 as superseded by the orchestrator's E8, not counted in the 23; the plan's State lines date from 2026-11-10; the image-setup overlap is C6 and C8's C8c — [reconciliation-image-setup.md](forge-authorship-images/reconciliation-image-setup.md) |
| git-credentials-through-service | 38/38 | release 1 (G1 to G16b, G20, G20d, G25) shipped in 0.39.0; release 2 complete on `main`; follow-ups (not plan tasks): the G23 fix (#5354) and G23b (#5355), merged; owner-run Checks 1100, 1101 and 1102, not run; D3900 to D3910 answered; every task was a security path |
| go-to-market | 11/12 | owner G2.5 (the inputs, the preview deploy and Checks 160 and 161) and owner Check 162 (run 2026-12-03: the estimate and the recorded figure disagree 2.9x; its section holds the reading) |
| image-build-checkout-dockerfile | 1/1 | owner Check 1310; D4340 answered; docs/image-build-checkout-dockerfile |
| image-build-grant-subset | 1/1 | owner U1: a live multi-repository Bitbucket catalog build (`docs/gcp-live-checklist.md`); docs/image-build-grant-subset |
| image-env | not counted | owner Check 291 |
| image-setup-skill | not counted | owner Checks 500 and 501 |
| in-run-targeted-verify | 8/8 | owner-run TV4's measurement of a documents-only change's compile peak (docs/test-time/measurement.md); no release ships TV6 without fixes-after-0-41-0 T4 (D4185) |
| issue-mine | not counted | owner re-runs of Checks 470 (its issue-record read and two human steps), 471 (its cache-cleared row) and 472 (at size) |
| job-launch-grant | 16/16 | owner-run Check 1451 (steps 1 and 2 passed 2026-12-22, run 43e3, owner launcher; step 3 and a non-owner launcher owed), then Check 1452; CL3, DOC1 and DOC2 are on `main` (0.46.0); the rest is released in 0.45.0; docs/job-launch-grant |
| keys-through-service | 17/17 | owner-run Checks 50, 780 and 781 (Check 50 flips the Claude-through-a-provider refusal, release A; its script fixes are on `main`, #4470, #4472); `R-entry-name` is a conditional amendment, not counted; KS6, KS9 and KS10 withdrawn (2026-11-20, replaced by model-credentials-routing); D3000–D3015 answered 2026-11-19 and 2026-11-20; two releases |
| launcher-does-not-mint | 26/26 | owner-run Checks 840 and 841 |
| licence-key-v2 | 22/24 | owner-run K0.1 (counsel and the privacy text: the packet is drafted for the owner to send), K0.2 (the production signing keys, the same step as subscriptions S3.8 and portal P0.4; the services half of P0.4 is not applied) and K5.2 (the Paddle account); owner Checks 560–564 |
| licensing | 23/24 | owner-run L0.2 (confirm the CLA bot's allow-list); the next Terms version is a redline with counsel |
| local-runs | 20/20 | owner-run Checks 1420, 1421 and the second half of 1422 (first half passed 2026-12-22), after 0.47.0 and `fugaro update`; docs/local-runs |
| location-preference | 18/18 | owner-run Checks 820 and 821; the owner redeploys the key service with LP15 |
| managed-flag-ergonomics | 12/12 | owner Check 860 (docs/managed-flag-ergonomics; 861 passed 2026-12-06); D2211-D2219 and D3160 answered |
| merge-judge-slot | 4/4 | owner-run Check 1450 (a named judge model), runnable on 0.44.0 (released 2026-12-20); D4591–D4596 answered; docs/merge-judge-slot |
| mobile | 73/75 | owner P2.3 and P4.4 and their owner-run checks 81, 82 and 89. Not counted in the 75: the voice-session plan (6/26), which has no row here and waits on D207 and the approval of VS2 |
| mobile-auth | not counted | owner Checks 621 to 627; P5's D231 gap (revoking the last device empties the node, so the next publish re-seeds the revoked entry), a follow-up awaiting the owner's decision |
| model-ab-testing | not counted | owner Checks 210 to 212 |
| model-crafts | not counted | owner Checks 628 to 632 (Check 631's declaration at a terminal the CLI recognises merged, #4703; 631 run 2026-12-03, blocked), re-runs of 420 and 421, and 422 |
| model-credentials-routing | 80/83 | owner: after the CLI release carrying #4765, #4796 and #4797 (the credentials service's rate-limit relay and pause fixes), run `fugaro update`, then rerun Checks 521 (attempted 2026-12-04, blocked by #4765), 520, 631, 50 and 580 (failed at the run row 2026-11-26); the owner defers Check 880 (2026-11-26); PL8 (#4574) withdrawn by the owner; X6, X7 and X9 handed to job-model whole (D3604), the three conditional amendments R-chain-answer, R-designation and R-pause-record never raised, not counted; release 1 is 0.32.0, release 2 is complete (X8 dropped vertex auth, owner-accepted); PL2: `accounts add` writes a lone account (D3198); `agent.auth` is removed (#4395, #4394); supersedes credentials-belong-to-models (docs/model-credentials-routing) |
| more-fixes-after-0-41-0 | 9/9 | owner Checks 1240 to 1242, after `fugaro update`; D4240–D4243 and D4247 answered 2026-12-15; docs/more-fixes-after-0-41-0 |
| more-fixes-after-0-45-1 | 20/20 | owner-run Checks 1550, 1551 and 1552; in the 0.46.0 list, not its gate; D4820–D4832 answered; docs/more-fixes-after-0-45-1 |
| no-repo-credential-tie | 18/18 | owner Checks 1020 and 1021; D3800 to D3809 answered by the owner 2026-12-08; every task was a security path |
| orchestrator-graph-estimates | 39/39 | owner-run Checks 700–703; the owner's confirmation of the decisions amended after review (O4) |
| outer-loop-escalation | not counted | owner Checks 540 to 542, not run; 542 needs the App's merge permission on a sandbox repository |
| own-pool-grant | 1/1 | owner-run Check 1530, after the 0.46.0 release, on Check 1520's setup; D4780–D4782 answered; G1 is on `main`; docs/own-pool-grant |
| periodic-reviews | 16/17 | owner-run R5; owner Checks 136 (a run on 2026-12-08 reads FAIL: nothing is due until the next report period, rerun on 2026-12-09), 341, 342 and 343 |
| person-identity-header | 2/2 | owner-run Check 1500 on the real 0.45.0; released in 0.45.0; D4720–D4723 answered; docs/person-identity-header |
| portal | 36/42 | owner P0.1 to P0.6, in the order P0.1 and P0.4, then P0.2, then P0.5 and P0.6 (the services half of P0.4, the signing keys, is not applied); owner Checks 570 to 575 |
| pr-title-pattern | 4/4 | owner-run Check 1580, after 0.47.0 and `fugaro update`; docs/pr-title-pattern |
| preflight | 5/5 | owner live run of a preflight in a real Cloud Run job, under the Linux fence and with the docs' `fugaro-services` example; docs/preflight |
| prerelease-wait | 24/24 | owner-run Checks 1610 and 1611; D4940–D4955 answered; docs/prerelease-wait |
| project-config-publishing | 25/25 | owner Checks 1180 and 1181 (K1) and Check 1182 (the mirror); decisions D4090–D4105; docs/project-config-publishing |
| project-repos-add-shared-jobs | 4/4 | owner decision: the T1 `shared` marker fails closed; docs/project-repos-add-shared-jobs |
| release-safety-audit | 19/19 | owner: TF2's `ci.yml` copy-in, Check 990 (on the first release carrying the canary) and the Check 50 rerun; docs/release-safety-audit |
| repos-add-bulk | 4/4 | owner-run Check 1340; D4370–D4375 answered; docs/repos-add-bulk |
| repos-management | 7/7 | owner Check 670 (needs a throwaway installation and the App's .pem; its preflight for a repository not yet enrolled merged, #4700; run 2026-12-03, blocked) after `fugaro update` on 0.29.5 |
| required-version-stamp | 12/12 | lift L1 of the repo-coupling audit, then L8 |
| review-levels-ab-jobmax | about 31/34 | owner T3.2 (the store privacy forms) and T4 (Terms §7.3, with counsel); owner-run Checks 270 (a Critical run whose L3 rejects once), 271 (a scrubbed console crash report) and 272 (the app's crash reports before pairing; its paired half waits on mobile-identity-pairing M2 and M3); model-ab-testing's Check 211, until which U4's miss rate stays `unreliable` |
| rigor-modes | about 46/48 | owner-run T7.3 (this repository's own rigor block) and T8.2 (Check 127) |
| roles-scopes | not counted | owner live check that a viewer cannot launch or cancel |
| run-limit-carry-over | not counted | owner-run live check: a chain that halts at its dollar cap, continued with `--continues`, reports a smaller remaining than it started with |
| secrets-brokering | 56/65 | no code task left in the plan: the 9 open are 5 owner check runs and 4 record commits waiting on the owner's pasted output. 0.27.0 is tagged (2026-11-21), so every check is runnable once the installation has fugaro 0.27.0 and `fugaro update`: B5.6 (Check 197), B3.7 and B3.9 (Check 194), B4.10 (Check 196) and B5.8 (Check 197's --after-flip half); records B1.16, B3.10, B4.11 and B5.9 follow their checks; every script is on main; Check 193 passed 2026-12-24; Checks 194 and 197 are rewritten to one pass (#4393, #4391) and have not run since; the dynamic-delivery subfolder (22/22) is not in the 65 and has nothing left; the image-secrets subfolder (docs/secrets-brokering/image-secrets, #3787) is not in the 65 either: 15/15 merged; B4.9's build half is withdrawn (owner's option A, 2026-12-05, #4903): a repository's builds mount their credentials again |
| setup-wizard | not counted | owner Checks 27 and 111 |
| shared-jobs-default | 32/32 | owner Checks 580 (waits on a release that carries `agent.auth`'s removal), 581 and 582 |
| spend-accuracy | not counted | owner-run OR1 and Check 651; Check 650 ran 2026-12-03 (U1 answered, U2 and U5 open) |
| stalled-pr-follow-up | 6/6 | owner check that the daemon acts on the owner's installation (F64: its state there is unverified) |
| stateless-orchestrator | not counted | owner Checks 301 to 305 (O16b; 301 deferred); the orchestrator's state is stale (goal not set); the `fugaro` daemon's breaker has held it since 2026-12-08; the fix is released in 0.49.0 and needs `fugaro update` |
| subscriptions | about 41/50 | owner-run S0.7 (the app's first release), S1.10 (Check 178, deferred), S3.7 and S3.8 (now the portal's P0.4 to P0.6 and licence-key-v2's K0.2), S6.4, S7.4, S8.1, S8.2, S8.5 and S8.6 |
| task-governance | not counted | owner Checks 137 and 138 |
| test-level-selection | 13/17 | owner-run Checks 1022 (failed 2026-12-09: no scoped runs yet; future launches carry `--verify-run` and `--verify-packages`) and 1024, and step O3c; Check 1023 passed 2026-12-14 (5 rounds, no flake: docs/test-level-selection/measurement.md) (the miss-report step copied into `ci.yml`); T4's narrowing is off (`FUGARO_VERIFY_LABELS=1`) until Check 1024 passes; O1 answered 2026-12-12: a check fails a change that adds a source file with no entry in the label map (a docs PR and a task follow) |
| test-shards | 14/14 | owner-run Check 1130 (its script merged, #5559); a workflow's `test` may be a list of named shards in `fugaro.yaml` version 2, never narrowing the final verify; D3970–D3981; docs/test-shards |
| troubleshoot-cloud | not counted | owner Check 680 (run line given 2026-12-08; part (a) retired, #4799; run 2026-12-03, blocked; part (c) FAIL 2026-12-08: the cloud diagnosis job (run 1b47) produced no diagnosis.json) |
| update-after-0-39-0 | 15/15 | owner Check 1141 and the image rehearsal, still owed (Check 1141: a Bitbucket catalog entry over 100 context entries; Check 1140 passed 2026-12-12 on 0.39.2, run bb47 opened PR #8 on dimipaun/fugarosandbox); 0.39.1 and 0.39.2 released 2026-12-12 with P4 and R1 added; D4000 to D4008 answered; issues #5282 to #5284 closed |
| update-base-branch | 2/2 | owner decision U2: an entry 0.41.2 already rewrote is restored by hand, or `update` repairs it; docs/update-base-branch |
| update-overhaul | 20/20 | owner Check 960 (NU4 waits on it; no script exists; the 2026-12-08 reading did not reproduce the service redeploy, one machine only); UP3 merged (#4686) after its revert (#4589) and PU2 merged (#4601); docs/update-overhaul |
| update-progress | 9/9 | owner-run Check 1703, after `fugaro update` on 0.49.0; released in 0.49.0; D5050 and D5051 answered; docs/update-progress |
| update-reliability | 26/26 | owner-run Checks 1560 and 1561, after 0.47.0 and `fugaro update`; docs/update-reliability |
| upstream-handoff | 14/14 | owner-run Checks 1570 to 1572, after 0.47.0 and `fugaro update`; docs/upstream-handoff |
| vision-model | not counted | owner Checks 520 and 521 (521's refusal reason merged, #4702; 521 run 2026-12-03, blocked; they wait on a release that carries `agent.auth`'s removal), the reserved Check 522 |
| workspace-credentials | 18/18 | owner-run Checks 850 and 851 |
| workspace-pattern-enrolment | 12/12 | owner Checks 1110 and 1111; D3930, D3931, D3932, D3934, D3935 and D3937 answered by the owner 2026-12-10 |
| workspace-projects-users | 26/26 | owner-run Checks 720 and 721 |
| workspace-service | 25/25 | owner-run Checks 770–773, once the installation has fugaro 0.27.0 and `fugaro update` |

## Nearly There (NT)

| Spec | Merged | Left |
| --- | --- | --- |
| account-aliases | not counted | agent follow-up: find out whether `fugaro accounts alias` still affects any run, or remove it (Check 550 retired) |
| mobile-identity-pairing | about 43/45 | M2, I1 and D1 merged (#4835, #4858, #4966); X3 merged (#4677); UP1 is held until P8 (owner 2026-12-09); Z0 answered 2026-12-08 (#5045); Z3 (the usage meter) merged (#5053); P8 (pin the production keys) is held for the production root-key ceremony and Checks 730 and 737 (owner 2026-12-01); the count is about: M2, I1, D1, J1, J3, J5r, Z1, Z2 and Z3 are on `main`; owner-run M0 and Checks 730 to 737 (scripts on main) |
| test-selector | 19/20 | T18: draft PR #6632, held until the owner has run `brew upgrade` and `fugaro update` on 0.49.0; then owner-run Checks 1700 to 1702; docs/test-selector |

## Work in progress (WIP)

| Spec | Merged | Left |
| --- | --- | --- |
| orchestrator-reliability | 24/56 | OW1: the owner's 72-hour gate (Check 1620), after `fugaro update` on 0.49.0, which carries slices 1 to 3; not passed. Waiting on it, none started: ST0 to ST2, LD1 to LD12, MV0 to MV11, AI1 to AI3 and OW2; docs/orchestrator-reliability |
| pool-management | 0/12 | C1, T1 and T9 in a local build; T2 to T8, T10 and I1 wait on their edges; all approved 2026-12-25, on `main`; then owner-run Check 1740; docs/pool-management |

## To do or parked

| Spec | State |
| --- | --- |
| craft-model-lists | 2/10 merged (T1, T2); all ten tasks approved 2026-12-26, local agents by plan level, Check 1760 owner-run; decisions D5330–D5344; docs/craft-model-lists |
| engines-default | 0/20 merged; all 20 tasks approved 2026-12-26, local agents by plan level, CK1 owner-run; decisions D5150–D5179; docs/engines-default |
| gitlab-support | parked by the owner: 0 merged; not built until a named need (a GitLab customer or repository), and then only after its own reconciliation of tokens and `Draft:` semantics (D610); no plan, no reconciliation written, nothing approved |
| issue-6687 | 0/7: T1 to T7 all approved 2026-12-26, local agents; T1 and T3 can start at once; does not hold 0.50.0 (D5182); Check 1770 owner-run; docs/issue-6687 |
| reuse-passed-tests | 0/6: T1 to T6 all approved 2026-12-25; T1, T2 and T3 can start at once, T4 to T6 wait on their edges (#6704); docs/reuse-passed-tests |
| voice-module, collateral, backlog, plans, design | no plan or not a spec (plans holds v1's milestone plans M0 to M6, design holds v1 and update-in-flight) |

## Done

| Spec | Left |
| --- | --- |
| account-token-bundle | none (8/8; Check 1190 waived 2026-12-24); docs/account-token-bundle |
| adopt-firebase-root | none recorded: a pre-layout spec, moved from docs/design and docs/plans on 2026-11-21, not re-counted |
| agent-env | none recorded: a pre-layout spec, moved from docs/design and docs/plans on 2026-11-21, not re-counted |
| always-a-budget | none (19/19; Check 791 passed 2026-11-29; Check 790 waived 2026-12-25); docs/always-a-budget |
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
| command-lists | none (10/10; Check 1120 passed 2026-12-22, two rows waived) |
| command-logs | none (10/10; the optional re-run of Check 310 was not made); docs/command-logs |
| compatibility-matrix | none (CM4, the owner's read of the copy, done 2026-11-30) |
| config-management | none |
| config-ownership | none (22/22 merged); D2611, D2613, D2614, D2616 and T3, T5 answered 2026-11-15; no owner check; after deploy: `fugaro update` |
| config-transitions | none recorded: a pre-layout spec, moved from docs/design and docs/plans on 2026-11-21, not re-counted |
| console-coordinator-v2 | none (Check C0 passed 2026-11-30) |
| console-fixes-late-nov | none (27/27; Check 971 waived 2026-12-25); docs/console-fixes-late-nov |
| console-managed-screens | none (console 0.121.0) |
| console-settings-edit | none (console 0.120.0) |
| console-styling | none recorded: a pre-layout spec, moved from docs/design and docs/plans on 2026-11-21, not re-counted |
| contract-first-decoupling | none |
| coordinator | P7 and P8 re-planned under mcp-server |
| coupling-rigidity-audit | none (5/5; CR10 and CR11 ruled public on 2026-12-05); the second pass only on request |
| credentials-belong-to-models | superseded by model-credentials-routing (2026-11-21): 5/38 merged; every not-merged task is withdrawn and carried by the new plan, and the owner halted any launch from this one |
| credentials-identity-repo | none (13/13; T9 the phase-2 gate and table drop #5115, T10 #5212, T11 #5211) |
| credsrv-on-exhausted | none (12/12; Check 1040 passed 2026-12-21); docs/credsrv-on-exhausted |
| desktop-console | none recorded: a pre-layout spec, moved from docs/design and docs/plans on 2026-11-21, not re-counted |
| desktop-console-v2 | none recorded: a pre-layout spec, moved from docs/design and docs/plans on 2026-11-21, not re-counted |
| diagnose-agent | none (Checks 410 and 411 passed 2026-12-06, 412 on 2026-12-01) |
| doctor-output | none (Checks 1400 and 1401 waived 2026-12-24) |
| ee-reorg | owner E3.4 (Checks 200 and 201, scripts on main, not yet run); E4.1 deferred |
| enrolment-after-0-41-0 | none (7/7; Check 1220 waived 2026-12-25); docs/enrolment-after-0-41-0 |
| failure-classes | none (not counted; Check 350 steps 1 to 4 passed 2026-12-23, steps 5 and 6 waived) |
| fatal-environment | none (5/5); docs/fatal-environment |
| feature-matrix | CR1 is not raised, so it is not counted; D2440–D2449 answered; no check taken; no after-deploy step |
| fixes-after-0-43-0 | none (20/20; Check 980 passed 2026-12-20; D4420–D4428 answered); docs/fixes-after-0-43-0 |
| fixes-after-0-43-0-followups | none (31/31; released in 0.45.0; #5897 closed 2026-12-22); docs/fixes-after-0-43-0-followups |
| forge-labels | owner Check 640 passed on 2026-11-22 (U1 and U3 answered YES; #3649 is closed) — nothing of the plan is left; the stale `fugaro:failed` label fix merged (#5059) |
| generic-tool | none recorded: a pre-layout spec, moved from docs/design and docs/plans on 2026-11-21, not re-counted |
| grade-engines | none (18/18; released in 0.45.0; D4570–D4589 answered); docs/grade-engines |
| ground-rules | none (51/51; UO6 merged, #4929; always-shared AS4 shipped in 0.34.0) |
| headroom-compression | none recorded: a pre-layout spec, moved from docs/design and docs/plans on 2026-11-21, not re-counted |
| hidden-prompt-echo | none (3/3; Check 1320 passed 2026-12-26); docs/hidden-prompt-echo |
| how-to | not a spec |
| image-build-source | none (5/5; Check 1280 passed 2026-12-24); docs/image-build-source |
| image-map-by-provider | none (Check 940 passed 2026-11-29; all tasks approved 2026-11-25) |
| image-refresh | none recorded: a pre-layout spec, moved from docs/design and docs/plans on 2026-11-21, not re-counted |
| in-job-review | historical; delivered through cloud-senior-review, review-levels and api-key-review |
| intake-standalone | none (8/8; T7 and T8 needed no code once the shared-config fence merged, #5016); docs/intake-standalone |
| issue-6658 | none (2/2; released in 0.49.0); docs/issue-6658 |
| issue-6668 | none (2/2; Check 1710 passed 2026-12-25); docs/issue-6668 |
| issue-6677 | none (3/3); docs/issue-6677 |
| issues-5984-6464-6432 | none (19/19; Check 1600 passed 2026-12-24, push half waived; #6432 out, D4927); docs/issues-5984-6464-6432 |
| issues-6115-6138-6154-5928 | none (15/15; Check 1590 passed 2026-12-24, run step waived); docs/issues-6115-6138-6154-5928 |
| issues-resolved-on-update | none |
| job-model | none (68/68; Checks 980 and 981 passed 2026-12-20 and 2026-12-21; R-JOBNAME-default is conditional, not counted); docs/job-model |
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
| one-project-file | none (13/13; Checks 1380 and 1381 passed 2026-12-24); docs/one-project-file |
| one-provider-key | none: owner live check PASSED 2026-12-08 on the installation `fugaro`: `fugaro update` then `fugaro creds ls` showed the project entry `provider-key--openrouter` and three repositories keeping their own differing OpenRouter value, named in one line; the equal-entry collapse is not observed live (no entry was equal), covered by its tests |
| personal-pools-default | none (15/15; Check 1520 passed 2026-12-24); docs/personal-pools-default |
| personal-tokens-only | none (8/8, the four queued-pool tasks included; released in 0.49.0); docs/personal-tokens-only |
| plugin-user-scope | none (released in 0.23.0) |
| post-review-triage | none (Checks 490 and 491 passed 2026-12-23; 492 waived) |
| pr-description | none (7/7; no live check); docs/pr-description |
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
| retire-allow-data-to | none (17/17; Check 1230 waived 2026-12-24); docs/retire-allow-data-to |
| retire-image-mirror | none recorded: a pre-layout spec, moved from docs/design and docs/plans on 2026-11-21, not re-counted |
| review-against-task | none (not counted; Check 750 passed 2026-12-23, its `unmet` row waived) |
| review-job | none (not counted; Checks 610 and 611 passed 2026-12-23) |
| rigor-command | none (R2 to R5 closed 2026-11-10 as duplicates of settings-commands and config-management, which win) |
| roles | none recorded: a pre-layout spec, moved from docs/design and docs/plans on 2026-11-21, not re-counted |
| run-messages | none (11/11; Check 740 passed 2026-12-22, its two IAM rows waived) |
| run-without-checkout | no live check covers a launch from outside a checkout |
| runs-ls-speed | none (8/8 merged; `--state` and `--pr` index-backed again, #4997); Check 760 passed 2026-11-22; D2960–D2967 taken as recommendations |
| security-classification | none |
| settings-commands | none |
| shared-config | none recorded: a pre-layout spec, moved from docs/design and docs/plans on 2026-11-21, not re-counted |
| shared-table-removal | none (3/3; fixes CR7 and CR11 of coupling-rigidity-audit); T1 #4949, T2 #5011, T3 #4946 |
| short-run-ids | none (Checks 440 and 441 passed 2026-12-24) |
| troubleshoot-issue | none |
| update-after-0-41-0 | none (6/6; Check 1200 and the image rehearsal waived 2026-12-24); docs/update-after-0-41-0 |
| update-executable-changes | none (1/1; T1 merged, #5890, ships in the release after 0.43.0; D4360–D4364 answered); docs/update-executable-changes |
| update-from-anywhere | none (21/22 merged; Check 930 passed 2026-11-30; R-view-files only if raised, never raised; U11 is cancelled, not counted) |
| update-output | none (Checks 1410 and 1411 waived 2026-12-24) |
| update-summary | none (9/9; Check 1575 passed 2026-12-23); docs/update-summary |
| upgrade | none recorded: a pre-layout spec, moved from docs/design and docs/plans on 2026-11-21, not re-counted |
| voice | none recorded: a pre-layout spec, moved from docs/design and docs/plans on 2026-11-21, not re-counted |
| watch-queued | none recorded: a pre-layout spec, moved from docs/design and docs/plans on 2026-11-21, not re-counted |
| website | W3.3 explainer video (parked), owner Check 69c (not written yet; 69a and 69b passed 2026-11-15) |
| website-changelog | none (WC4 marked done by the owner 2026-11-10) |
| windows-cli | superseded by console-windows |
| workspaces | none |
| write-output | none (11/11; Check 1440 passed 2026-12-24); docs/write-output |
