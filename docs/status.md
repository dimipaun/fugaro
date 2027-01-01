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

As of 2026-12-31 (US Eastern), after release 0.54.0: read from `main` at `edc6f8ca62`.

[UAT](#uat) · [Nearly There (NT)](#nearly-there-nt) · [Work in progress (WIP)](#work-in-progress-wip) · [To do or parked](#to-do-or-parked) · [Done](#done)

## UAT

| Spec | Merged | Left |
| --- | --- | --- |
| accounts-add | not counted | owner checks LC1 to LC4 |
| batch-run-identity | 27/27 | owner-run Check 831; C1, BRS, BR0 and BR6 approved 2026-11-20; the owner settled the link on 2026-11-29: it rests on the identity token's four claims, `compute.instances.get` is a cross-check; owner 2026-12-01: best effort for 0.33.0 |
| bitbucket-credentials | not counted | T3.3 is a parked agent task, not a check; owner Check 148's read half, once the coordinator job is deployed (`fugaro update --firebase-project <id> --coordinator`); T3.3's trust paths |
| bitbucket-project-patterns | 21/21 | owner-run Check 1510, after 0.47.0 and `fugaro update`; docs/bitbucket-project-patterns |
| bitbucket-token-types | not counted | owner Checks 590 and 591 |
| bitbucket-workspace-token | 11/12 | owner-run T1.4 (Check 180; 181 is retired) |
| c39-review-identity | not counted | owner Check 601 (this spec's check, numbered 530 until renumbered); step 8 cannot pass while open item 5 is open |
| cache-fallback-warm | 11/11 | owner-run Check 1131 (its script merged, #5720); decisions D3970–D3980; docs/cache-fallback-warm |
| cache-shards | 9/9 | owner-run Check 1270 (its script merged, #5758); decisions D4300–D4305; docs/cache-shards |
| catalog-downloads-mirror | 11/11 | owner-run Check 1170 (`TestLiveCatalogDownloadsMount`, its live test) and Check 1171; decisions D4070–D4077; docs/catalog-downloads-mirror |
| cli-output-console-graph | not counted | owner Checks 311 and 313 (310 waived 2026-12-27), and Check 314 (run 2026-12-03, incomplete: T2 needs a viewer-only account) |
| cloud-skills-plugins | 17/17 | owner-run Checks 1431 and 1432 (1430 passed); the hooks-from-`--plugin-dir` smoke is unproven; D4540–D4551 answered; released in 0.45.0; docs/cloud-skills-plugins |
| compute-backend | not counted | owner Checks 57b and 124a; 124b to 124d cannot pass because every Batch launch is refused (AB9, D3021), so they want a waiver or a re-plan |
| console-fixes | 34/37 | owner Check 871 after the build (Check 870 ran 2026-11-30: the owner accepted its timings for now, to be revisited as a separate task); owner decisions: the amended D3215, D3217, D3218, D3220, D3223, D3224, tension T1 and the reindex IAM question (O3, O4, O6, O7) |
| console-fixes-dec | 40/40 | all tasks approved by the owner 2026-12-04 (docs/console-fixes-dec); feeds console 0.131.0 "Zwetschge" (owner 2026-12-08; no tag go; 0.130.0 "Zucchini" is released); FL8 merged (#4950); owner-run Checks 1010 and 1011 (1012 waived 2026-12-27) |
| console-improvements | 46/46 | owner-run Checks 710 (re-record the Live and Graph goldens), 711 (read timings) and 712 (the wizard on a scratch project) |
| console-windows | not counted | owner Check 119 |
| craft-skills | 4/4 | owner-run Check 1840, after 0.54.0 and `fugaro update`; docs/craft-skills |
| credentials-service | not counted | owner-run Check 92 (91, 94, 95 and 99 waived 2026-12-27) |
| cross-repo-context | 15/15 | owner Check 1250; D4250–D4258 answered; docs/cross-repo-context |
| doctor-by-role | 5/5 | owner-run Check 1290, after `fugaro update` on 0.50.0 (#6660); decisions D5300–D5309; docs/doctor-by-role |
| early-publish | 10/10 | owner-run Checks 1830 and 1831, after `fugaro update` on 0.53.0; D5500–D5503 answered; docs/early-publish |
| engines | 20/20 | owner Check 1180 (docs/engines); decisions D4120–D4139 |
| escalation-ladder-switch-on | 22/22 | owner-run Checks 540, 541 and 1450, and 231 reopened, after `fugaro update` on 0.52.0 (542 passed 2026-12-27); docs/escalation-ladder-switch-on |
| fence-egress | 11/11 | owner Checks 1160 and 1162; decisions D4050–D4067 answered; docs/fence-egress |
| fixes-after-0-41-0 | 10/10 | owner-run Checks 1210 and 1212 (1211 withdrawn, #7547); D4180–D4185 answered; docs/fixes-after-0-41-0 |
| fixes-after-0-42-2 | 22/22 | owner-run Checks 1351 and 1352, after `fugaro update` (1350 waived 2026-12-27); D4380–D4393 answered 2026-12-17; docs/fixes-after-0-42-2 |
| fixes-after-0-45-0-batch | 26/26 | owner-run Checks 1431 and 1432 (K8; 1430 passed); docs/fixes-after-0-45-0-batch |
| fixes-after-0-45-1 | 15/15 | owner-run Check 1541 (1540 waived 2026-12-27); in the 0.46.0 list, not its gate; D4800–D4809 answered; docs/fixes-after-0-45-1 |
| forge-authorship-images | 23/23 | `checkout: shared` stays refused; owner-run A5 (Check 230, text only, not run); owner Checks 232, 234 and 235 text only, not run; B2 closed by the owner 2026-11-21 as superseded by the orchestrator's E8, not counted in the 23; the plan's State lines date from 2026-11-10; the image-setup overlap is C6 and C8's C8c — [reconciliation-image-setup.md](forge-authorship-images/reconciliation-image-setup.md) |
| git-credentials-through-service | 38/38 | release 1 (G1 to G16b, G20, G20d, G25) shipped in 0.39.0; release 2 complete on `main`; follow-ups (not plan tasks): the G23 fix (#5354) and G23b (#5355), merged; owner-run Checks 1100 and 1101, not run (1102 passed 2026-12-27); D3900 to D3910 answered; every task was a security path |
| go-to-market | 11/12 | owner G2.5 (the inputs, the preview deploy and Checks 160 and 161) and owner Check 162 (run 2026-12-03: the estimate and the recorded figure disagree 2.9x; its section holds the reading) |
| image-build-checkout-dockerfile | 1/1 | owner Check 1310; D4340 answered; docs/image-build-checkout-dockerfile |
| image-build-grant-subset | 1/1 | owner U1: a live multi-repository Bitbucket catalog build (`docs/gcp-live-checklist.md`); docs/image-build-grant-subset |
| image-env | not counted | owner Check 291 |
| image-setup-skill | not counted | owner Check 500 (501 waived 2026-12-27) |
| in-run-targeted-verify | 8/8 | owner-run TV4's measurement of a documents-only change's compile peak (docs/test-time/measurement.md); no release ships TV6 without fixes-after-0-41-0 T4 (D4185) |
| issue-6687 | 7/7 | Check 1770 again, after `fugaro update` on 0.53.0 or later (carries #7447): a resume on a public repository ended at bootstrap on 0.52.0; docs/issue-6687 |
| issue-mine | not counted | owner re-runs of Checks 470 (its issue-record read and two human steps), 471 (its cache-cleared row) and 472 (at size) |
| job-launch-grant | 16/16 | owner-run Check 1451 (steps 1 and 2 passed 2026-12-22, run 43e3, owner launcher; step 3 and a non-owner launcher owed; 1452 waived 2026-12-27); CL3, DOC1 and DOC2 are on `main` (0.46.0); the rest is released in 0.45.0; docs/job-launch-grant |
| keys-through-service | 17/17 | owner-run Check 50 again, after the release carrying #7356, which serves a switched Claude model through a provider; `R-entry-name` is a conditional amendment, not counted |
| licence-key-v2 | 22/24 | owner-run K0.1 (counsel and the privacy text: the packet is drafted for the owner to send), K0.2 (the production signing keys, the same step as subscriptions S3.8 and portal P0.4; the services half of P0.4 is not applied) and K5.2 (the Paddle account); owner Checks 560–564 |
| licensing | 23/24 | owner-run L0.2 (confirm the CLA bot's allow-list); the next Terms version is a redline with counsel |
| local-runs | 20/20 | owner-run Checks 1420, 1421 and the second half of 1422 (first half passed 2026-12-22), after 0.47.0 and `fugaro update`; docs/local-runs |
| location-preference | 18/18 | owner-run Check 820 (821 waived 2026-12-27); the owner redeploys the key service with LP15 |
| login-without-gcloud | 11/11 | built, not released; the owner deploys the computer page and the identity service's image (docs/mobile-identity-pairing/join-page.md), then owner-run Check 1870, not run; docs/superpowers/specs/2026-12-31-login-without-gcloud-design.md |
| merge-judge-slot | 4/4 | owner-run Check 1450, after `fugaro update` on 0.52.0; D4591–D4596 answered; docs/merge-judge-slot |
| mobile | 73/75 | owner P2.3 and P4.4 and their owner-run checks 81 and 89 (82 waived 2026-12-27). Not counted in the 75: the voice-session plan (6/26), which has no row here and waits on D207 and the approval of VS2 |
| mobile-auth | not counted | owner Checks 621 to 627; P5's D231 gap (revoking the last device empties the node, so the next publish re-seeds the revoked entry), a follow-up awaiting the owner's decision |
| model-ab-testing | not counted | owner Checks 210 to 212 |
| model-crafts | not counted | owner Check 631 (its declaration at a terminal the CLI recognises merged, #4703; run 2026-12-03, blocked) and re-runs of 420 and 421 (422, 628, 629, 630 and 632 waived 2026-12-27) |
| model-credentials-routing | 80/83 | owner: after the CLI release carrying #4765, #4796 and #4797 (the credentials service's rate-limit relay and pause fixes), run `fugaro update`, then run Checks 631 and 50 (580 waived 2026-12-27); 520 and 521 passed 2026-12-26; the owner defers Check 880 (2026-11-26); PL8 (#4574) withdrawn by the owner; X6, X7 and X9 handed to job-model whole (D3604), the three conditional amendments R-chain-answer, R-designation and R-pause-record never raised, not counted; release 1 is 0.32.0, release 2 is complete (X8 dropped vertex auth, owner-accepted); PL2: `accounts add` writes a lone account (D3198); `agent.auth` is removed (#4395, #4394); supersedes credentials-belong-to-models (docs/model-credentials-routing) |
| more-fixes-after-0-41-0 | 9/9 | owner Checks 1240 to 1242, after `fugaro update`; D4240–D4243 and D4247 answered 2026-12-15; docs/more-fixes-after-0-41-0 |
| more-fixes-after-0-45-1 | 20/20 | owner-run Checks 1550, 1551 and 1552; in the 0.46.0 list, not its gate; D4820–D4832 answered; docs/more-fixes-after-0-45-1 |
| orchestrator-graph-estimates | 39/39 | the owner's confirmation of the decisions amended after review (O4) |
| outer-loop-escalation | not counted | owner Checks 540 and 541, after `fugaro update` on 0.52.0; 542 passed 2026-12-27 |
| periodic-reviews | 16/17 | owner-run R5 (Checks 136, 341, 342 and 343 passed) |
| plain-env | 4/4 | owner-run Check 1860, after 0.54.0 and `fugaro update`; docs/superpowers/specs/2026-12-30-plain-env-design.md |
| pool-management | 12/12 | owner-run Check 1740, after `fugaro update` on 0.50.0; D5120–D5136 answered; docs/pool-management |
| portal | 36/42 | owner P0.1 to P0.6, in the order P0.1 and P0.4, then P0.2, then P0.5 and P0.6 (the services half of P0.4, the signing keys, is not applied); owner Checks 570 to 575 |
| pr-title-pattern | 4/4 | owner-run Check 1580, after 0.47.0 and `fugaro update`; docs/pr-title-pattern |
| preflight | 5/5 | owner live run of a preflight in a real Cloud Run job, under the Linux fence and with the docs' `fugaro-services` example; docs/preflight |
| prerelease-wait | 24/24 | owner-run Checks 1610 and 1611; D4940–D4955 answered; docs/prerelease-wait |
| project-config-publishing | 25/25 | owner Checks 1180 and 1181 (K1) and Check 1182 (the mirror); decisions D4090–D4105; docs/project-config-publishing |
| project-repos-add-shared-jobs | 4/4 | owner decision: the T1 `shared` marker fails closed; docs/project-repos-add-shared-jobs |
| release-safety-audit | 19/19 | owner: TF2's `ci.yml` copy-in and Check 990 (on the first release carrying the canary); docs/release-safety-audit |
| rename-profile | 11/11 | owner-run Check 1820, which starts from fugaro 0.52.0: reinstall it for the check, or waive it; docs/rename-profile |
| required-version-stamp | 12/12 | lift L1 of the repo-coupling audit, then L8 |
| review-levels-ab-jobmax | about 31/34 | owner T3.2 (the store privacy forms) and T4 (Terms §7.3, with counsel); owner-run Checks 270 (a Critical run whose L3 rejects once), 271 (a scrubbed console crash report) and 272 (the app's crash reports before pairing; its paired half waits on mobile-identity-pairing M2 and M3); model-ab-testing's Check 211, until which U4's miss rate stays `unreliable` |
| rigor-modes | about 46/48 | owner-run T7.3 (this repository's own rigor block) and T8.2 (Check 127) |
| roles-scopes | not counted | owner live check that a viewer cannot launch or cancel |
| run-limit-carry-over | not counted | owner-run live check: a chain that halts at its dollar cap, continued with `--continues`, reports a smaller remaining than it started with |
| secrets-brokering | 56/65 | no code task left in the plan: the 9 open are 5 owner check runs (2 of them waived) and 4 record commits waiting on the owner's pasted output. 0.27.0 is tagged (2026-11-21), so every check is runnable once the installation has fugaro 0.27.0 and `fugaro update`: B3.7 and B3.9 (Check 194) and B4.10 (Check 196); B5.6 and B5.8 (Check 197) waived 2026-12-27; records B1.16, B3.10, B4.11 and B5.9 follow their checks; every script is on main; Check 193 passed 2026-12-24; Check 194 is rewritten to one pass (#4393) and has not run since; the dynamic-delivery subfolder (22/22) is not in the 65 and has nothing left; the image-secrets subfolder (docs/secrets-brokering/image-secrets, #3787) is not in the 65 either: 15/15 merged; B4.9's build half is withdrawn (owner's option A, 2026-12-05, #4903): a repository's builds mount their credentials again |
| setup-wizard | not counted | owner Check 111 (27 waived 2026-12-27) |
| shared-jobs-default | 32/32 | owner Check 581 (580 and 582 waived 2026-12-27) |
| spend-accuracy | not counted | owner-run OR1 and Check 651; Check 650 ran 2026-12-03 (U1 answered, U2 and U5 open) |
| stalled-pr-follow-up | 6/6 | owner check that the daemon acts on the owner's installation (F64: its state there is unverified) |
| stateless-orchestrator | not counted | owner Check 303 (301, 302, 304 and 305 waived 2026-12-26); the orchestrator's state is stale (goal not set) |
| subscriptions | about 41/50 | owner-run S0.7 (the app's first release), S1.10 (Check 178, deferred), S3.7 and S3.8 (now the portal's P0.4 to P0.6 and licence-key-v2's K0.2), S6.4, S7.4, S8.1, S8.2, S8.5 and S8.6 |
| task-governance | not counted | owner Check 138 (137 waived 2026-12-27) |
| test-level-selection | 13/17 | owner-run Checks 1022 (failed 2026-12-10: no scoped runs yet; future launches carry `--verify-run` and `--verify-packages`) and 1024, and step O3c; Check 1023 passed 2026-12-14 (5 rounds, no flake: docs/test-level-selection/measurement.md) (the miss-report step copied into `ci.yml`); T4's narrowing is off (`FUGARO_VERIFY_LABELS=1`) until Check 1024 passes; O1 answered 2026-12-12: a check fails a change that adds a source file with no entry in the label map (a docs PR and a task follow) |
| test-shards | 14/14 | owner-run Check 1130 (its script merged, #5559); a workflow's `test` may be a list of named shards in `fugaro.yaml` version 2, never narrowing the final verify; D3970–D3981; docs/test-shards |
| update-after-0-39-0 | 15/15 | owner Check 1141 and the image rehearsal, still owed (Check 1141: a Bitbucket catalog entry over 100 context entries; Check 1140 passed 2026-12-12 on 0.39.2, run bb47 opened PR #8 on dimipaun/fugarosandbox); 0.39.1 and 0.39.2 released 2026-12-12 with P4 and R1 added; D4000 to D4008 answered; issues #5282 to #5284 closed |
| update-base-branch | 2/2 | owner decision U2: an entry 0.41.2 already rewrote is restored by hand, or `update` repairs it; docs/update-base-branch |
| update-early-builds | 3/3 | time the first real `fugaro update` that rebuilds an image, after 0.54.0, and record it on #7542; docs/update-early-builds |
| update-overhaul | 20/20 | owner Check 960 (NU4 waits on it; no script exists; the 2026-12-08 reading did not reproduce the service redeploy, one machine only); UP3 merged (#4686) after its revert (#4589) and PU2 merged (#4601); docs/update-overhaul |
| update-reliability | 26/26 | owner-run Check 1560 (1561 waived 2026-12-27), after 0.47.0 and `fugaro update`; docs/update-reliability |
| upstream-handoff | 14/14 | owner-run Checks 1570 to 1572, after 0.47.0 and `fugaro update`; docs/upstream-handoff |
| workspace-credentials | 18/18 | owner-run Check 850 (851 waived 2026-12-28) |
| workspace-pattern-enrolment | 12/12 | owner Check 1111 (1110 waived 2026-12-27); D3930, D3931, D3932, D3934, D3935 and D3937 answered by the owner 2026-12-10 |
| workspace-projects-users | 26/26 | owner-run Checks 720 and 721 |
| workspace-service | 25/25 | owner-run Checks 770–773, once the installation has fugaro 0.27.0 and `fugaro update` |

## Nearly There (NT)

| Spec | Merged | Left |
| --- | --- | --- |
| login-without-gcloud | 8/11 | merged to `integration/login-without-gcloud`, not yet `main`; paused by the owner 2026-12-31: T8 (#7692) and T9 (#7701) open, T10 (onboarding) has no PR yet, then one PR to `main`; docs/superpowers/specs/2026-12-31-login-without-gcloud-design.md on that branch |
| mobile-identity-pairing | about 58/59 | S5 (Google, Microsoft and Apple sign-in) waits on owner-run Check 733; owner-run Checks 731 to 736; pairing opens in the release that ships the app |

## Work in progress (WIP)

| Spec | Merged | Left |
| --- | --- | --- |
| orchestrator-reliability | 25/56 | not started: ST0 to ST2, LD1 to LD12, MV0 to MV11, AI1 to AI3 and OW2; docs/orchestrator-reliability |

## To do or parked

| Spec | State |
| --- | --- |
| followup-trust | 0/9 merged; planned 2026-12-30, no task approved; D5530 and D5531 answered; owner-run Check 1850 before T3, 1851 and 1852 after its release; docs/followup-trust |
| gitlab-support | parked by the owner: 0 merged; not built until a named need (a GitLab customer or repository), and then only after its own reconciliation of tokens and `Draft:` semantics (D610); no plan, no reconciliation written, nothing approved |
| voice-module, collateral, backlog, plans, design | no plan or not a spec (plans holds v1's milestone plans M0 to M6, design holds v1 and update-in-flight) |

## Done

| Spec | Left |
| --- | --- |
| account-aliases | none (`fugaro accounts alias` removed, #7189; Check 550 retired); docs/account-aliases |
| account-token-bundle | none (8/8; Check 1190 waived 2026-12-24); docs/account-token-bundle |
| adopt-firebase-root | none recorded: a pre-layout spec, moved from docs/design and docs/plans on 2026-11-21, not re-counted |
| agent-env | none recorded: a pre-layout spec, moved from docs/design and docs/plans on 2026-11-21, not re-counted |
| always-a-budget | none (19/19; Check 791 passed 2026-11-29; Check 790 waived 2026-12-25); docs/always-a-budget |
| always-shared | none (10/10; AS4 shipped in 0.34.0); docs/always-shared |
| api-key-review | none (Check 330 waived 2026-12-26); docs/api-key-review |
| artifact-runs | none recorded: a pre-layout spec, moved from docs/design and docs/plans on 2026-11-21, not re-counted |
| base-image | none recorded: a pre-layout spec, moved from docs/design and docs/plans on 2026-11-21, not re-counted |
| binary-allow-rule | none (all approved 2026-11-15) |
| bucket-iam | none recorded: a pre-layout spec, moved from docs/design and docs/plans on 2026-11-21, not re-counted |
| budget-token-channel | none recorded: a pre-layout spec, moved from docs/design and docs/plans on 2026-11-21, not re-counted |
| catalog-build-context | none (Check 292 passed 2026-12-26); docs/catalog-build-context |
| catalog-build-converge-cycle | none (6/6; Check 1490 waived 2026-12-27); docs/catalog-build-converge-cycle |
| catalog-builds-are-the-projects | none (15/15; I2 merged, #5323, #5327; the plan's spec reverses repo-image-removal §2.4 and D1202) |
| central-orchestrator | superseded by stateless-orchestrator |
| checkpoint-pushes | none recorded: a pre-layout spec, moved from docs/design and docs/plans on 2026-11-21, not re-counted |
| ci-affected-tests | none (12/12; Check 800 passed 2026-12-06, its nightly strace-cost row unmeasured and accepted) |
| cloud-senior-review | CSR17 and CSR18 moved to api-key-review |
| command-lists | none (10/10; Check 1120 passed 2026-12-22, two rows waived) |
| command-logs | none (10/10; the optional re-run of Check 310 was not made); docs/command-logs |
| compatibility-matrix | none (CM4, the owner's read of the copy, done 2026-11-30) |
| composite-commands | none (Checks 390 and 391 passed 2026-12-27, 392 waived 2026-12-26); docs/composite-commands |
| config-management | none |
| config-ownership | none (22/22 merged); D2611, D2613, D2614, D2616 and T3, T5 answered 2026-11-15; no owner check; after deploy: `fugaro update` |
| config-transitions | none recorded: a pre-layout spec, moved from docs/design and docs/plans on 2026-11-21, not re-counted |
| console-coordinator-v2 | none (Check C0 passed 2026-11-30) |
| console-dependency-graph | none (Check 123 waived 2026-12-26); docs/console-dependency-graph |
| console-fixes-late-nov | none (27/27; Check 971 waived 2026-12-25); docs/console-fixes-late-nov |
| console-managed-screens | none (console 0.121.0) |
| console-settings-edit | none (console 0.120.0) |
| console-styling | none recorded: a pre-layout spec, moved from docs/design and docs/plans on 2026-11-21, not re-counted |
| contract-first-decoupling | none |
| coordinator | P7 and P8 re-planned under mcp-server |
| coupling-rigidity-audit | none (5/5; CR10 and CR11 ruled public on 2026-12-05); the second pass only on request |
| craft-effort | none (17/17; Check 1460 passed 2026-12-26); docs/craft-effort |
| craft-model-lists | none (10/10; Check 1760 passed 2026-12-27); docs/craft-model-lists |
| credentials-belong-to-models | superseded by model-credentials-routing (2026-11-21): 5/38 merged; every not-merged task is withdrawn and carried by the new plan, and the owner halted any launch from this one |
| credentials-identity-repo | none (13/13; T9 the phase-2 gate and table drop #5115, T10 #5212, T11 #5211) |
| credsrv-on-exhausted | none (12/12; Check 1040 passed 2026-12-21); docs/credsrv-on-exhausted |
| desktop-console | none recorded: a pre-layout spec, moved from docs/design and docs/plans on 2026-11-21, not re-counted |
| desktop-console-v2 | none recorded: a pre-layout spec, moved from docs/design and docs/plans on 2026-11-21, not re-counted |
| diagnose-agent | none (Checks 410 and 411 passed 2026-12-06, 412 on 2026-12-01) |
| doctor-output | none (Checks 1400 and 1401 waived 2026-12-24) |
| ee-reorg | owner E3.4 (Checks 200 and 201, scripts on main, not yet run); E4.1 deferred |
| engines-default | none (20/20; Check 1750 passed 2026-12-27); docs/engines-default |
| engines-one-home | none (8/8; Check 1730 passed 2026-12-27); docs/engines-one-home |
| enrolment-after-0-41-0 | none (7/7; Check 1220 waived 2026-12-25); docs/enrolment-after-0-41-0 |
| environment-faults | none (4/4; Check 1810 passed 2026-12-28); review follow-ups in #7243; docs/environment-faults |
| failure-classes | none (not counted; Check 350 steps 1 to 4 passed 2026-12-23, steps 5 and 6 waived) |
| fatal-environment | none (5/5); docs/fatal-environment |
| feature-matrix | CR1 is not raised, so it is not counted; D2440–D2449 answered; no check taken; no after-deploy step |
| fixes-after-0-42-2-followups | none (12/12; Check 181 retired, Check 670 waived 2026-12-26); docs/fixes-after-0-42-2-followups |
| fixes-after-0-43-0 | none (20/20; Check 980 passed 2026-12-20; D4420–D4428 answered); docs/fixes-after-0-43-0 |
| fixes-after-0-43-0-followups | none (31/31; released in 0.45.0; #5897 closed 2026-12-22); docs/fixes-after-0-43-0-followups |
| followups-after-0-44-0 | none (19/19; Check 1470 waived 2026-12-27); docs/followups-after-0-44-0 |
| forge-labels | owner Check 640 passed on 2026-11-22 (U1 and U3 answered YES; #3649 is closed) — nothing of the plan is left; the stale `fugaro:failed` label fix merged (#5059) |
| generic-tool | none recorded: a pre-layout spec, moved from docs/design and docs/plans on 2026-11-21, not re-counted |
| grade-engines | none (18/18; released in 0.45.0; D4570–D4589 answered); docs/grade-engines |
| ground-rules | none (51/51; UO6 merged, #4929; always-shared AS4 shipped in 0.34.0) |
| headroom-compression | none recorded: a pre-layout spec, moved from docs/design and docs/plans on 2026-11-21, not re-counted |
| hidden-prompt-echo | none (3/3; Check 1320 passed 2026-12-26); docs/hidden-prompt-echo |
| hold-new-runs | none (#7539; released in 0.54.0); docs/superpowers/specs/2026-12-30-hold-new-runs-design.md |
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
| build-shards | none (15/15; Check 1300 passed 2026-12-29); `build` is optional or a list of shards, outside readiness; D4330, D4332–D4338 answered; docs/build-shards |
| known-failing-tests | none (8/8; Check 1800 passed 2026-12-28); docs/known-failing-tests |
| lapse-read-only | superseded by licence-key-v2 and desktop-console rule 13 (2026-11-21) |
| launcher-does-not-mint | none (26/26; Checks 840 and 841 waived 2026-12-26); docs/launcher-does-not-mint |
| layered-config | none recorded: a pre-layout spec, moved from docs/design and docs/plans on 2026-11-21, not re-counted |
| long-briefs | none (#7554; released in 0.54.0); docs/superpowers/specs/2026-12-30-long-briefs-design.md |
| m10-multi-model | none recorded: a pre-layout spec, moved from docs/design and docs/plans on 2026-11-21, not re-counted |
| m11-setup-and-skills | none recorded: a pre-layout spec, moved from docs/design and docs/plans on 2026-11-21, not re-counted |
| m9-budget-and-dashboard | none recorded: a pre-layout spec, moved from docs/design and docs/plans on 2026-11-21, not re-counted |
| managed-agent-converge | none |
| managed-deployer-fence | none recorded: a pre-layout spec, moved from docs/design and docs/plans on 2026-11-21, not re-counted |
| managed-flag-ergonomics | none (12/12; Check 861 passed 2026-12-06, 860 waived 2026-12-27); docs/managed-flag-ergonomics |
| managed-projects | none recorded: a pre-layout spec, moved from docs/design and docs/plans on 2026-11-21, not re-counted |
| mcp-server | M9 parked (D936, the fence declined, no release schedules it); M11 declined (2026-11-09) |
| mixed-credentials | none recorded: a pre-layout spec, moved from docs/design and docs/plans on 2026-11-21, not re-counted |
| models-commands | none |
| named-oauth-tokens | none recorded: a pre-layout spec, moved from docs/design and docs/plans on 2026-11-21, not re-counted |
| no-prompt-policy | none (Checks 380 to 382 passed 2026-12-01 and 2026-12-03) |
| no-repo-credential-tie | none (18/18; Checks 1020 and 1021 waived 2026-12-27); docs/no-repo-credential-tie |
| onboarding-instructions | none (#7669; on `main`, not yet released); docs/superpowers/specs/2026-12-31-onboarding-instructions-design.md |
| one-project-file | none (13/13; Checks 1380 and 1381 passed 2026-12-24); docs/one-project-file |
| one-provider-key | none: owner live check PASSED 2026-12-08 on the installation `fugaro`: `fugaro update` then `fugaro creds ls` showed the project entry `provider-key--openrouter` and three repositories keeping their own differing OpenRouter value, named in one line; the equal-entry collapse is not observed live (no entry was equal), covered by its tests |
| own-pool-grant | none (1/1; Check 1530 waived 2026-12-27); docs/own-pool-grant |
| person-identity-header | none (2/2; Check 1500 waived 2026-12-27); docs/person-identity-header |
| personal-pools-default | none (15/15; Check 1520 passed 2026-12-24); docs/personal-pools-default |
| personal-tokens-only | none (8/8, the four queued-pool tasks included; released in 0.49.0); docs/personal-tokens-only |
| persons-commits | none (5/5); known limits in #7429, two owner questions in #7394 and #7415; docs/persons-commits |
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
| read-project-settings | none (#7667; on `main`, not yet released); docs/superpowers/specs/2026-12-31-read-project-settings-design.md |
| recipes | none recorded: a pre-layout spec, moved from docs/design and docs/plans on 2026-11-21, not re-counted |
| refuse-duplicate-task | none (#7585; released in 0.54.0); docs/superpowers/specs/2026-12-30-refuse-duplicate-task-design.md |
| registry-remote-repository | none recorded: a pre-layout spec, moved from docs/design and docs/plans on 2026-11-21, not re-counted |
| repo-coupling-audit | none of the plan (7/7 merged); D3237's rulings on B1 to B19, D3238's lift waves (amended) and D3239's rescope of L5 recorded 2026-11-23; the lift specs L1, L5 and L8 (wave 1) are next, none written, nothing of the lift implemented |
| repo-image-removal | R0 and R1 merged; §2.4's build-accounts removal reversed 2026-12-08 (#5054, catalog-builds-are-the-projects); R2 to R10 moved to job-model (D3605), which counts them |
| repo-override-rulings | none (50/50; R-lift-phase and R-planner-change are contract changes never raised, and release B shipped without them); docs/repo-override-rulings |
| repos-add-bulk | none (4/4; Check 1340 waived 2026-12-27); docs/repos-add-bulk |
| repos-management | none (7/7; Check 670 waived 2026-12-26); docs/repos-management |
| repos-status-profile-jobs | none (1/1; T1 merged, #5632); docs/repos-status-profile-jobs |
| retire-agent-auth | none (28/28; RA25 merged, #5168; RA11's review finding merged as a follow-up, #5082) |
| retire-allow-data-to | none (17/17; Check 1230 waived 2026-12-24); docs/retire-allow-data-to |
| retire-image-mirror | none recorded: a pre-layout spec, moved from docs/design and docs/plans on 2026-11-21, not re-counted |
| reuse-passed-tests | none (6/6); docs/reuse-passed-tests |
| review-against-task | none (not counted; Check 750 passed 2026-12-23, its `unmet` row waived) |
| review-job | none (not counted; Checks 610 and 611 passed 2026-12-23) |
| rigor-command | none (R2 to R5 closed 2026-11-10 as duplicates of settings-commands and config-management, which win) |
| roles | none recorded: a pre-layout spec, moved from docs/design and docs/plans on 2026-11-21, not re-counted |
| run-messages | none (11/11; Check 740 passed 2026-12-22, its two IAM rows waived) |
| run-without-checkout | no live check covers a launch from outside a checkout |
| runs-ls-speed | none (8/8 merged; `--state` and `--pr` index-backed again, #4997); Check 760 passed 2026-11-22; D2960–D2967 taken as recommendations |
| scan-ignores-public | none (#7564; released in 0.54.0); docs/superpowers/specs/2026-12-30-scan-ignores-public-design.md |
| secrets-set-together | none (#7538; released in 0.54.0); docs/superpowers/specs/2026-12-30-secrets-set-together-design.md |
| security-classification | none |
| settings-commands | none |
| shared-config | none recorded: a pre-layout spec, moved from docs/design and docs/plans on 2026-11-21, not re-counted |
| shared-table-removal | none (3/3; fixes CR7 and CR11 of coupling-rigidity-audit); T1 #4949, T2 #5011, T3 #4946 |
| short-run-ids | none (Checks 440 and 441 passed 2026-12-24) |
| test-selector | none (20/20; Checks 1700 and 1701 passed 2026-12-26, Check 1702 passed 2026-12-27); docs/test-selector |
| troubleshoot-cloud | none (Check 680 passed 2026-12-26); docs/troubleshoot-cloud |
| troubleshoot-issue | none |
| update-after-0-41-0 | none (6/6; Check 1200 and the image rehearsal waived 2026-12-24); docs/update-after-0-41-0 |
| update-auto-hold | none (#7676; on `main`, not yet released); docs/superpowers/specs/2026-12-31-update-auto-hold-design.md |
| update-executable-changes | none (1/1; T1 merged, #5890, ships in the release after 0.43.0; D4360–D4364 answered); docs/update-executable-changes |
| update-from-anywhere | none (21/22 merged; Check 930 passed 2026-11-30; R-view-files only if raised, never raised; U11 is cancelled, not counted) |
| update-output | none (Checks 1410 and 1411 waived 2026-12-24) |
| update-progress | none (9/9; Check 1703 waived 2026-12-27); docs/update-progress |
| update-summary | none (9/9; Check 1575 passed 2026-12-23); docs/update-summary |
| upgrade | none recorded: a pre-layout spec, moved from docs/design and docs/plans on 2026-11-21, not re-counted |
| vision-model | none (Checks 520 and 521 passed 2026-12-26, the reserved 522 waived 2026-12-27); docs/vision-model |
| voice | none recorded: a pre-layout spec, moved from docs/design and docs/plans on 2026-11-21, not re-counted |
| watch-mine-default | none (#7571; released in 0.54.0); docs/superpowers/specs/2026-12-30-watch-mine-default-design.md |
| watch-queued | none recorded: a pre-layout spec, moved from docs/design and docs/plans on 2026-11-21, not re-counted |
| website | W3.3 explainer video (parked), owner Check 69c (not written yet; 69a and 69b passed 2026-11-15) |
| website-changelog | none (WC4 marked done by the owner 2026-11-10) |
| windows-cli | superseded by console-windows |
| workspaces | none |
| write-output | none (11/11; Check 1440 passed 2026-12-24); docs/write-output |
