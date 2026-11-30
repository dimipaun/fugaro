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

As of 2026-11-30 (US Eastern), read from `main` at `9dece26c6`, the pull requests merged since the previous read (`76ca7acbb`, #4453) and each plan's task list (about 30 folders' own status lines are stale). "About" marks an approximate count; **owner-run** is a live check or step only the owner performs. Each folder's README links here. The sections run from UAT (the agents' work is complete, the owner's remains) through the nearest to done to the furthest, the specs with nothing left last. **The rows of the specs named under "Merged since the last read (39 commits on `main` after `76ca7acbb`): job-model (RS2a, RS2b, RS3 to RS7, IM7), ground-rules (DG1a, DG3, UO2), update-overhaul (UP2, NU2), in-run-targeted-verify (TV2 to TV5), console-fixes-late-nov (CF2, AL1b, AL2), update-from-anywhere U9d, model-credentials-routing I1, the credentials service's fixes (#4461, #4467, #4468), `settings set`'s alias choice (#4469), the live-check rewrites and fixes (#4462, #4463, #4470, #4472), the red-main fixes (#4464 to #4467, #4471) and the CLI 0.30.7 plugin bump. Rows whose count is still approximate are marked "about" and say why: subscriptions, review-levels-ab-jobmax, rigor-modes, model-credentials-routing and mobile-identity-pairing; credentials-service is Done by the owner's ruling.

## UAT

| Spec | Merged | Left |
| --- | --- | --- |
| account-aliases | not counted | owner Check 550 (rewritten, #4405; waits on a binary with #4469) |
| accounts-add | not counted | owner checks LC1 to LC4 |
| always-a-budget | 19/19 | owner-run Check 790 (Check 791 passed 2026-11-29; its script fixes merged, #4218) |
| api-key-review | not counted | owner Check 330 (AK8) |
| bitbucket-credentials | not counted | owner Check 149; Check 148's read half, once the coordinator job is deployed (`fugaro update --firebase-project <id> --coordinator`); T3.3's trust paths |
| bitbucket-token-types | not counted | owner Checks 590 and 591 |
| bitbucket-workspace-token | 11/12 | owner-run T1.4 (Checks 180 and 181) |
| c39-review-identity | not counted | owner Check 530 |
| catalog-build-context | not counted | owner Check 292 (waits on a release that carries `agent.auth`'s removal), on the sandbox installation only (issue #1738) |
| ci-affected-tests | 11/12 | owner-run CS9 (Check 800) |
| cli-output-console-graph | not counted | owner Checks 310 (with its `--scratch` mode), 311, 313 and 314 |
| compatibility-matrix | not counted | owner CM4 (the read of the copy) |
| compute-backend | not counted | owner Checks 57b and 124 |
| console-coordinator-v2 | not counted | owner Check C0 (profiling) |
| console-dependency-graph | not counted | owner Check 123 (the graph in the packed, signed macOS app, GV2.6) |
| console-fixes | 34/37 | owner Checks 870 and 871 after the build; owner decisions: the amended D3215, D3217, D3218, D3220, D3223, D3224, tension T1 and the reindex IAM question (O3, O4, O6, O7) |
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
| licence-key-v2 | 22/24 | owner-run K0.1 (counsel and the privacy text: the packet is drafted for the owner to send), K0.2 (the production signing keys, the same step as subscriptions S3.8 and portal P0.4; the services half of P0.4 is not applied) and K5.2 (the Paddle account); owner Checks 560–564 |
| location-preference | 18/18 | owner-run Checks 820 and 821; the owner redeploys the key service with LP15 |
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
| launcher-does-not-mint | 25/26 | LM18 waits on one released version (LM14 to LM17 merged); approved 2026-11-20 (docs/launcher-does-not-mint); the credentials service issues a run's identity as a one-time ticket the run claims, and `fugaro update` takes the signing grant off launchers, operators and the resident orchestrator once the service answers; D3120–D3137 answered 2026-11-20, all as recommended (D3129 holds everything in batch-run-identity that touches its key or its C1 until LM19; D3130 enforces the launch scope at the issuer; D3131 accepts that executions queued and not started halt at the update); owner-run Checks 840 and 841 |
| licensing | 23/24 | owner-run L0.2 (confirm the CLA bot's allow-list); the next Terms version is a redline with counsel |
| managed-flag-ergonomics | 10/12 | T5 is next (T2c merged, #4196) and T6 waits on the CLI release tag; D2211-D2219 and D3160 answered (only managed projects: every writing command stops on an unmanaged one); docs/managed-flag-ergonomics |
| mobile | 68/75 | no agent task left unscheduled: P5.4 was split into nine tasks, P5.4.1 to P5.4.9, and approved 2026-11-26, P5.4.1 merged (#4180, the front agent's design of record; its placement and credential are the owner's questions 1 and 2), P5.4.2 and P5.4.4 merged too (#4241, #4199), P5.4.3 merged (#4261), and P5.4.5 to P5.4.9 wait on edges; the owner answered the push design's Q1, Q3 to Q8 and Q10 on 2026-11-21 (the plan carries each answer); owner P2.3 and P4.4. Not counted in the 75: the voice-session plan (6/26), which has no row here and waits on D207 and the approval of VS2 |
| repo-override-rulings | 44/52 | XB1 to XB6, R-lift-phase and R-planner-change not started or waiting on edges (release B is 0.31.0); I1 to I3 and DK3 merged since the last read; docs/repo-override-rulings |
| secrets-brokering | 51/65 | no code task left in the plan: the 14 open are 9 owner check runs and 5 record commits waiting on the owner's pasted output. 0.27.0 is tagged (2026-11-21), so every check is runnable once the installation has fugaro 0.27.0 and `fugaro update`: B4.2 (Check 195), B5.6 (Check 197), B2.6 and B2.8 (Check 193), B3.7 and B3.9 (Check 194), B4.8 and B4.10 (Check 196) and B5.8 (Check 197's --after-flip half); records B1.16, B2.9, B3.10, B4.11 and B5.9 follow their checks; every script is on main; Checks 193, 194, 196 and 197 are rewritten to one pass (#4390, #4393, #4392, #4391) and none has run since; the dynamic-delivery subfolder (22/22) is not in the 65 and has nothing left; the image-secrets subfolder (docs/secrets-brokering/image-secrets, #3787) is not in the 65 either: 15/15 merged; Check 195's script fix is merged (#4210) |
| update-from-anywhere | 20/22 | K1 waits on edges; R-view-files not started; U11 is cancelled (not counted); docs/update-from-anywhere |

## Work in progress (WIP)

| Spec | Merged | Left |
| --- | --- | --- |
| batch-run-identity | 17/27 | BR23 and R-C1-link-permission are in a run; C1, BRS, BR0 and BR6 approved 2026-11-20; D3100–D3112 answered 2026-11-20 (D3110 and D3111 not the recommendation, D3110 amended after review; D3104 supersedes D2075); BR3, BR5 and BR12 wait on R-C1-link-permission merging (Check 830 failed 2026-11-25; the owner settled the link on 2026-11-29: it rests on the identity token's four claims, `compute.instances.get` is a cross-check, the `u3-marker` finding accepted); owner-run Check 831 |
| console-fixes-late-nov | 11/29 | AL3, AL4, RH, HM1, HM2, GW1b and GW3 are in a run; the rest not started or waiting on edges; docs/console-fixes-late-nov |
| ground-rules | 29/51 | all 51 approved 2026-11-27 (docs/ground-rules), launching by plan edges; DG2, DG6 and DOC3 are in a run; the other 19 not started or waiting on edges |
| job-model | 14/40 | I-RS and J3 are in a run; the rest waits on edges; owner-run Checks 980 and 981 (the RS0 spike passed 2026-11-29); the switch waits on launcher-does-not-mint LM18, secrets-brokering's switch, KS16 and model-credentials-routing release 2; it also carries repo-image-removal's R2 to R9 and model-credentials-routing's X6, X7 and X9; docs/job-model |
| keys-through-service | 10/17 | all approved 2026-11-20; the Claude-through-a-provider refusal ships in release A (KS20 merged, and its doctor follow-up #4172); Check 50 flips it, owner-run (its script is fixed, #4470, #4472); I1 and KS13 are in a run; 5 more not started or waiting on edges (KS11, KS14 to KS16 and KS18); KS6, KS9 and KS10 withdrawn from the plan (2026-11-20, replaced by model-credentials-routing), not counted in the 17; D3000–D3015 answered 2026-11-19 and 2026-11-20 (D3005 and D3013 not the recommendation, D3007 and D3009 the owner's own; D3009 removes budget mode off under its own spec, not written yet); two releases; KS14 and KS15 wait on that spec's plan, KS16 on secrets-brokering B5.7; owner-run Checks 50, 780 and 781 |
| mobile-identity-pairing | about 34/45 | I2 is in a run; the rest of the app half (M2, J1, X3), P8, Z2 and Z3 (unblocked by Z0's result), I1, D1 and UP1 not started or waiting on edges (the count is about: the plan's task ids matched 26 of 41 by title on 2026-11-26 and the earlier 30 of 45 was not re-read, and M1 and M3 merged since); owner-run M0 and Checks 730 to 737 (scripts on main) |
| model-credentials-routing | about 66/83 | I2 and GV4 are in a run (PL2: the owner ruled 2026-11-26 that `accounts add` writes a lone account, D3198); the rest not started or waiting on edges; all tasks approved 2026-11-21, launching by plan edges (docs/model-credentials-routing); the Check 880 task is deferred by the owner (2026-11-26); supersedes credentials-belong-to-models and carries every not-merged task of it; the count is about because PL2b merged outside the plan's list (#3984); X6, X7 and X9 handed to job-model whole (D3604), out of release 2; `agent.auth` is removed (#4395, #4394) and the service no longer narrows by a recorded auth (#4358, #4374, #4418; a release carries it before Checks 580, 521, 520 and 292) |
| update-overhaul | 12/20 | VI5 is in a run; NU3, NU4, NU6, UP1b, UP3, PU2 and the docs task wait on edges; docs/update-overhaul |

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
| upgrade | none recorded: a pre-layout spec, moved from docs/design and docs/plans on 2026-11-21, not re-counted |
| voice | none recorded: a pre-layout spec, moved from docs/design and docs/plans on 2026-11-21, not re-counted |
| watch-queued | none recorded: a pre-layout spec, moved from docs/design and docs/plans on 2026-11-21, not re-counted |
| website | W3.3 explainer video (parked), owner Check 69c (not written yet; 69a and 69b passed 2026-11-15) |
| website-changelog | WC4 lands with the next release |
| windows-cli | superseded by console-windows |
| workspaces | none |
