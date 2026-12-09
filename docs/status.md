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

As of 2026-12-08 (US Eastern), read from `main` at `eab14e0904`, the pull requests merged since the previous read (`47a7e6347`) and each plan's task list (about 30 folders' own status lines are stale). "About" marks an approximate count; **owner-run** is a live check or step only the owner performs. Each folder's README links here. The sections run from UAT (the agents' work is complete, the owner's remains) through the nearest to done to the furthest, the specs with nothing left last. **The rows of the specs named under "Merged since the last read (pull requests on `main` after `47a7e6347`): the orchestrator daemon mints its ID token in Go, with no gcloud on its PATH (#5042; it reaches the daemon with the next release, `brew upgrade` and `fugaro update`); the orchestrator state's size target 32 KiB (#5070); test-level-selection S1 (#5062), T2 (#5063) and T5 (#5064), which makes 4 of 16; no-repo-credential-tie T8 (#5047); retire-agent-auth RA27 (#5034), which makes 25 of 28; console-fixes-dec FL8 (#4950), which completes the plan (40 of 40); catalog-builds F1 (#5050) and A1 and D1 (#5049), which makes 4 of 15; forge-labels `fugaro:failed` clearing (#5059); credentials-identity-repo T8 (#5057), which makes 10 of 13. Not started: the next CLI release, 0.37.0 "Armadillo". In a run now: catalog-builds A2 (#5080), A3 (#5075), B1 (#5078), R1 (#5077) and E1 (#5066); test-level-selection S2 (#5074), S3 (#5076) and S4 (#5073); retire-agent-auth RA20 (#5079); the orchestrator's item management (#5068) and breaker fix (#5067); every pause says why (#5072); paused: no-repo-credential-tie T1 (#5055), `fugaro doctor` as one screen (#5046) and the Check 740 script fix (#5069); job-model J5d-a (#5027) is open with no run listed. Earlier in this read, already counted (pull requests on `main` after `7269cfb4d`): the CLI 0.36.0 (#5033, tagged 2026-12-07) and console 0.130.0 (tagged 2026-12-07) releases; new spec folders no-repo-credential-tie (#5039), catalog-builds-are-the-projects (#5041) and test-level-selection (#5060), docs only; catalog-builds G1 (#5048), repo-image-removal §2.4 reversed (#5054) and a read mint that names its refusal and needs no App ID from the caller (#5052); test-level-selection T1 (#5061); mobile-identity-pairing Z3, the usage meter (#5053); the periodic run review (#5056, the digests of 2026-12-01 to 2026-12-07, Check 136's pull request); credentials-identity-repo's phase-2 gate is no in-flight older run, not a 169 h wait (#5044); mobile-identity-pairing Z0 answered (#5045); an account's list is no longer a condition of a profile's (#5051); the orchestrator waits out the launchd bootout (#5040) and import skips a placeholder (#5043); a bump commit inherits its parent's green ci in the release gate (#5035); the CI read map names `scripts/release-bump.sh` (#5058). In a run now: job-model J5d-a (#5027), retire-agent-auth RA27 (#5034), catalog-builds E1 (#5066, run a3c5), test-level-selection S1 (#5062), T2 (#5063) and T5 (#5064), forge-labels `fugaro:failed` clearing (#5059), and follow-up runs on credentials-identity-repo T8 (#5057), `fugaro doctor` as one screen (#5046) and console-fixes-dec FL8 (#4950, run c080); paused: no-repo-credential-tie T1 (#5055) and T8 (#5047), catalog-builds F1 (#5050) and the orchestrator's ID token in Go (#5042); catalog-builds A1/D1 is #5049 (open, not a draft). Earlier in this read, already counted (after `395bb7f48`): retire-agent-auth RA11 (#5020), which makes 24 of 28 (it merged with one review finding, a follow-up); credentials-identity-repo T12 (#5019), which makes 9 of 13; intake-standalone: the shared-config fence (#5016) replaced T7 and T8, which need no code, so the plan is complete (8 of 8); job-model J5d: the old job names are frozen (#5003) and the owner split J5d into J5d-a and J5d-b (#5025), J5d-a live as run 4dc5 (draft #5027); the project `pause: {mode: off}` switch (#5014) and `fugaro orchestrator install` asking nothing (#5013), both in CLI 0.36.0; the 0.36.0 release notes (#5017) and its CLI stream name (#5031); console 0.130.0 "Zucchini" notes and version (#5022); CI and test fixes (#5023, #5024, #5026, #5028, #5029, #5030). Earlier in this read, already counted (pull requests on `main` after `25d684a7c`): retire-agent-auth RA4 (#4987), RA6 (#4936), RA8 (#4925), RA9 (#4942), RA10 (#4954), RA13 (#4931), RA14 (#4944), RA16 (#5007), RA23 (#4940) and RA24 (#4956), which makes 23 of 28; credentials-identity-repo T3 (#4951), T4 (#5010), T7 (#4965) and T13 (#4970), which makes 8 of 13; intake-standalone T5 (#5004) and T6 (#4938), which makes 6 of 8; shared-table-removal T1 (#4949), T2 (#5011) and T3 (#4946), which completes the plan (3 of 3); console-fixes-dec FL2b (#4948) and I-REPOS (#4947), which makes 39 of 40; mobile-identity-pairing D1 (#4966); job-model P3 and P4 approved (#5015, docs only); `runs ls` answers `--state` and `--pr` from the run index (#4997); the orchestrator: one daemon serves every opted-in project, `run --all` (#4960), the pause reader answers from a per-pause index (#5000), state aged under its size cap (#4996), an open breaker decision is loud in doctor, `runs ls` and the session brief (#4999), and a resumed pause does not stand (#5005); a workflow whose `needs:` no catalog image carries is refused at launch (#4983); `models add` writes the routing entry (#4995); a pool member is admitted by its account's own allow-list (#4963); a repository with a routing table is not recorded as a Vertex repository (#4923); `update` passes over a stale catalog entry (#4988), keeps the engine's config pointer (#5012) and builds on an earlier step's rewrite (#5006), and drops a retired job's rows (#5011); Checks 180 and 181 run in each repository's checkout (#4986); Check 194 reads the repository's slug (#4994); a main-thread turn with no tool use is a quiet point (#4991); the nightly image check rebuilds an entry on an earlier base (#4927); the console `runs.stream` fixture carries `all_repos` (#5018). Earlier in this read, already counted (pull requests on `main` after `d6c9805ab`): retire-agent-auth RA3 (#4930), RA7 (#4967), RA12 (#4933), RA18 (#4935) and RA22 (#4939), which makes 13 of 28; intake-standalone T1 (#4973), T2 (#4968) and T3 (#4964), which makes 4 of 8; a subscription run's notional flag comes from the served credential (#4982); the runner's `mise install` keeps the run's network (#4993); the console unit suite passes on Windows again (#4992); `todo.sh` lists only the checks still owed (#4976); Check 91 answers a repository by its short name (#4977); ground-rules UO6 (#4929), which completes the plan (51 of 51; the CI root loop dropped `repo`, #4985); the CLI 0.35.0 release (#4989), tagged 2026-12-06 (the console-windows tag workflow is red; no 0.35.1); `fugaro pause RUN` (#4981) and `fugaro resume RUN` (#4979); the orchestrator compacts every node (#4962) and `orchestrator patch` asks for nothing (#4961); owner results of Checks 711, 800 and 861 recorded (#4984). Earlier in this read, already counted (pull requests on `main` after `4d65b3d0f`): retire-agent-auth RA1 (#4928), RA2 (#4926), RA5 (#4941), RA15 (#4932), RA17 (#4934), RA19 (#4937), RA21 (#4945) and RA26 (#4943), which makes 8 of 28; intake-standalone T4 (#4920); job-model J5d slice 1 (#4922); credentials-identity-repo T2 (#4953), the ticket route signing the canonical repository claim; console-fixes-dec FL4b (#4952), which makes 37 of 40; the CLI 0.34.4 hotfix (#4955), tagged 2026-12-06 and on the owner's installation; the older-service refusal recorded in the release notes (#4959); the console's theme-selectors test green (#4921); two dependency bumps (#4957, #4958). Earlier in this read, already counted (after `41d6700e7`): console-fixes-dec FL5 (#4871), which makes 36 of 40; credentials-identity-repo T1 (#4885) and T5 (#4886); the CLI 0.34.2 (#4909) and 0.34.3 (#4918) releases, 0.34.3 released 2026-12-06 with a shared launch's service-address fix (#4917); a shared launch carries the provider-keys-served fact (#4919); `agent.auth` stays out of a repository file, refused (#4914 to #4916); the retire-agent-auth plan (#4906, 28 tasks, all approved 2026-12-06) and the intake-standalone plan (#4912, 8 tasks, approved 2026-12-05), docs only; the shared-table-removal plan (#4905, 3 tasks, approved); the policy Verify ignores every member release 2 retires (#4904); the check job is served (#4908); Check 582 reports when its scratch cannot be written (#4897). Earlier in this read, already counted (after `c191c0b92`): console-fixes-dec GF3, GF4, GF7, CL2, FL3a, FL6, FL3b (#4872), FL4a (#4873), AM4, AM5 (#4874), OS4 (#4869), I-MAP (#4875), I-PLANSUM (#4879) and I-PERF (#4877) (35 of 40); provider-routes-onboarding T1 (#4842) and T5 (#4880), which completes the plan; mobile-identity-pairing I1 (#4858); credentials-identity-repo: the spec, reconciliation and plan (#4883) and T6 (#4884); the CLI 0.34.0 (#4864) and 0.34.1 (#4895) releases; `fugaro update` strips the retired layer key before the images stage (#4893) and passes over a catalog entry built from another repository's Dockerfile (#4902); `image refresh` does not rebuild a catalog entry's workflow as the repository's own image (#4889); retired stage accounts are skipped under vertex (#4901); a suspend in triage pauses and resumes (#4867); the build half of secrets-brokering B4.9 is withdrawn (#4903). Earlier in this read, already counted (after `2b8b73234`): console-fixes-dec DK, CK, GF1, C-PLANSUM, GF2, GF5, C-PERF, GF6, CL0, CL1, CL3, AM1, AM2, AM3, C-REPOS, FL1, FL2a, FL7, OS1, OS2 and OS3 (21 of 40); job-model IM5 (#4807) and IM6 (#4832); provider-routes-onboarding T2 (#4845), T3 (#4844) and T4 (#4841); mobile-identity-pairing M2 (#4835); a suspended run says why the credentials service suspended it (#4839); `plan status` counts a merge on the default branch as done (#4838); a runner-verify flake fix (#4809); the base-image digest sentence (#4857). Earlier in this read, already counted: job-model J5c (#4792), IM3, JX9 and IM4; model-credentials-routing X10 (#4800), which completes release 2; one-provider-key E1 (#4801), which completes the plan; the orchestrator compacts a state over its size target by itself (#4798); console-fixes-dec: the spec, reconciliation and plan (#4810); always-shared AS1 to AS9; job-model J4, J5a, J5b, IM1, JX6, JX7, P2 and J6a; model-credentials-routing X1 to X5 and X8; one-provider-key PK1 to PK6; troubleshoot Check 680 (a) retired (#4799); the credentials service's rate-limit 429 relay (#4797); ground-rules CF2b, CF2c, UO4b, UO7b and CV3; update-overhaul UP3; release-safety-audit UR2, UR3, UR4, UR6, CN1 and LB1; stalled-pr-follow-up SF4 and SF5; the CLI 0.33.0 release (#4737).

## UAT

| Spec | Merged | Left |
| --- | --- | --- |
| account-aliases | not counted | owner Check 550 (rewritten, #4405; waits on a binary with #4469) |
| accounts-add | not counted | owner checks LC1 to LC4 |
| always-a-budget | 19/19 | owner-run Check 790 (a pass of 2026-11-29 is recorded in its section; Check 791 passed 2026-11-29; its script fixes merged, #4218) |
| api-key-review | not counted | owner Check 330 (AK8); its premise `agent.auth: api-key` is gone since 0.31.0, so it wants a re-plan or a waiver |
| batch-run-identity | 27/27 | owner-run Check 831; C1, BRS, BR0 and BR6 approved 2026-11-20; the owner settled the link on 2026-11-29: it rests on the identity token's four claims, `compute.instances.get` is a cross-check; owner 2026-12-01: best effort for 0.33.0 |
| bitbucket-credentials | not counted | T3.3 is a parked agent task, not a check; owner Check 148's read half, once the coordinator job is deployed (`fugaro update --firebase-project <id> --coordinator`); T3.3's trust paths |
| bitbucket-token-types | not counted | owner Checks 590 and 591 |
| bitbucket-workspace-token | 11/12 | owner-run T1.4 (Checks 180 and 181) |
| c39-review-identity | not counted | owner Check 601 (this spec's check, numbered 530 until renumbered); step 8 cannot pass while open item 5 is open |
| catalog-build-context | not counted | owner Check 292 (run 2026-12-08: failed at `fugaro update`, which wanted a terminal confirmation; the update has since completed; rerun it; waits on a release that carries `agent.auth`'s removal), on the sandbox installation only (issue #1738) |
| cli-output-console-graph | not counted | owner Check 310 (its `--scratch` run passed 2026-12-03: every measured row PASS; the converged-run reading, which `--scratch` cannot measure, is not measured), Checks 311 and 313, and Check 314 (run 2026-12-03, incomplete: T2 needs a viewer-only account) |
| compute-backend | not counted | owner Checks 57b and 124a; 124b to 124d cannot pass because every Batch launch is refused (AB9, D3021), so they want a waiver or a re-plan |
| console-dependency-graph | not counted | owner Check 123 (the graph in the packed, signed macOS app, GV2.6) |
| console-fixes | 34/37 | owner Check 871 after the build (Check 870 ran 2026-11-30: the owner accepted its timings for now, to be revisited as a separate task); owner decisions: the amended D3215, D3217, D3218, D3220, D3223, D3224, tension T1 and the reindex IAM question (O3, O4, O6, O7) |
| console-fixes-dec | 40/40 | all tasks approved by the owner 2026-12-04 (docs/console-fixes-dec); feeds console 0.131.0 "Zwetschge" (owner 2026-12-08; no tag go; 0.130.0 "Zucchini" is released); FL8 merged (#4950); owner-run Checks 1010 to 1012 |
| console-fixes-late-nov | 27/27 | console 0.130.0 "Zucchini" is the owner's release (scope set 2026-11-30; tagged 2026-12-07 with the CLI 0.36.0); R-window-fields and R-halt-count were never needed and are dropped from the plan; docs/console-fixes-late-nov |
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
| managed-flag-ergonomics | 12/12 | owner Check 860 (docs/managed-flag-ergonomics; 861 passed 2026-12-06); D2211-D2219 and D3160 answered |
| mobile | 73/75 | owner P2.3 and P4.4 and their owner-run checks 81, 82 and 89. Not counted in the 75: the voice-session plan (6/26), which has no row here and waits on D207 and the approval of VS2 |
| mobile-auth | not counted | owner Checks 620 to 627; P5's D231 gap (revoking the last device empties the node, so the next publish re-seeds the revoked entry), a follow-up awaiting the owner's decision |
| model-ab-testing | not counted | owner Checks 210 to 212 |
| model-crafts | not counted | owner Checks 628 to 632 (Check 631's declaration at a terminal the CLI recognises merged, #4703; 631 run 2026-12-03, blocked), re-runs of 420 and 421, and 422 |
| model-credentials-routing | 80/83 | owner: after the CLI release carrying #4765, #4796 and #4797 (the credentials service's rate-limit relay and pause fixes), run `fugaro update`, then rerun Checks 521 (attempted 2026-12-04, blocked by #4765), 520, 550, 631, 50 and 580 (failed at the run row 2026-11-26); the owner defers Check 880 (2026-11-26); PL8 (#4574) withdrawn by the owner; X6, X7 and X9 handed to job-model whole (D3604), the three conditional amendments R-chain-answer, R-designation and R-pause-record never raised, not counted; release 1 is 0.32.0, release 2 is complete (X8 dropped vertex auth, owner-accepted); PL2: `accounts add` writes a lone account (D3198); `agent.auth` is removed (#4395, #4394); supersedes credentials-belong-to-models (docs/model-credentials-routing) |
| orchestrator-graph-estimates | 39/39 | owner-run Checks 700–703; the owner's confirmation of the decisions amended after review (O4) |
| periodic-reviews | 16/17 | owner-run R5; owner Checks 136 (a run on 2026-12-08 reads FAIL: nothing is due until the next report period, rerun on 2026-12-09), 341, 342 and 343 |
| portal | 36/42 | owner P0.1 to P0.6, in the order P0.1 and P0.4, then P0.2, then P0.5 and P0.6 (the services half of P0.4, the signing keys, is not applied); owner Checks 570 to 575 |
| post-review-triage | not counted | owner TR13 (Checks 490 to 492) |
| repos-management | 7/7 | owner Check 670 (needs a throwaway installation and the App's .pem; its preflight for a repository not yet enrolled merged, #4700; run 2026-12-03, blocked) after `fugaro update` on 0.29.5 |
| required-version-stamp | 12/12 | lift L1 of the repo-coupling audit, then L8 |
| review-against-task | not counted | owner Check 750 (run 2026-12-03, blocked; no fix run or pull request found for it) |
| review-job | not counted | owner Checks 610 and 611 |
| review-levels-ab-jobmax | about 31/34 | owner T3.2 (the store privacy forms) and T4 (Terms §7.3, with counsel); owner-run Checks 270 (a Critical run whose L3 rejects once), 271 (a scrubbed console crash report) and 272 (the app's crash reports before pairing; its paired half waits on mobile-identity-pairing M2 and M3); model-ab-testing's Check 211, until which U4's miss rate stays `unreliable` |
| rigor-modes | about 46/48 | owner-run T7.3 (this repository's own rigor block) and T8.2 (Check 127) |
| roles-scopes | not counted | owner live check that a viewer cannot launch or cancel |
| run-limit-carry-over | not counted | owner-run live check: a chain that halts at its dollar cap, continued with `--continues`, reports a smaller remaining than it started with |
| run-messages | 10/11 | owner-run RM8 (Check 740): FAIL on record 2026-12-08 (run a68a): both messages undelivered, the task ended before they were sent, so U2 and U3 are untested; the script fix is #5069 (paused), then a re-run |
| secrets-brokering | 51/65 | no code task left in the plan: the 14 open are 9 owner check runs and 5 record commits waiting on the owner's pasted output. 0.27.0 is tagged (2026-11-21), so every check is runnable once the installation has fugaro 0.27.0 and `fugaro update`: B4.2 (Check 195), B5.6 (Check 197), B2.6 and B2.8 (Check 193), B3.7 and B3.9 (Check 194), B4.8 and B4.10 (Check 196) and B5.8 (Check 197's --after-flip half); records B1.16, B2.9, B3.10, B4.11 and B5.9 follow their checks; every script is on main; Checks 193, 194, 196 and 197 are rewritten to one pass (#4390, #4393, #4392, #4391) and none has run since; the dynamic-delivery subfolder (22/22) is not in the 65 and has nothing left; the image-secrets subfolder (docs/secrets-brokering/image-secrets, #3787) is not in the 65 either: 15/15 merged; Check 195's script fix is merged (#4210); B4.9's build half is withdrawn (owner's option A, 2026-12-05, #4903): a repository's builds mount their credentials again |
| setup-wizard | not counted | owner Checks 27 and 111 |
| shared-jobs-default | 32/32 | owner Checks 580 (waits on a release that carries `agent.auth`'s removal), 581 and 582 |
| short-run-ids | not counted | owner SR13 (Check 440 as a script and Check 441 as the register's steps) |
| spend-accuracy | not counted | owner-run OR1 and Check 651; Check 650 ran 2026-12-03 (U1 answered, U2 and U5 open) |
| stalled-pr-follow-up | 6/6 | owner check that the daemon acts on the owner's installation (F64: its state there is unverified) |
| stateless-orchestrator | not counted | owner Checks 301 to 305 (O16b; 301 deferred); the orchestrator's state is stale (goal not set); the daemon could not mint its ID token (fixed, #5042; it needs the next release, `brew upgrade` and `fugaro update`) and its breaker has been tripped since 2026-12-08T02:29Z (fix #5067, live) |
| subscriptions | about 41/50 | owner-run S0.7 (the app's first release), S1.10 (Check 178, deferred), S3.7 and S3.8 (now the portal's P0.4 to P0.6 and licence-key-v2's K0.2), S6.4, S7.4, S8.1, S8.2, S8.5 and S8.6 |
| task-governance | not counted | owner Checks 137 and 138 |
| troubleshoot-cloud | not counted | owner Check 680 (run line given 2026-12-08; part (a) retired, #4799; run 2026-12-03, blocked; part (c) FAIL 2026-12-08: the cloud diagnosis job (run 1b47) produced no diagnosis.json) |
| update-overhaul | 20/20 | owner Check 960 (NU4 waits on it; no script exists; the 2026-12-08 reading did not reproduce the service redeploy, one machine only); UP3 merged (#4686) after its revert (#4589) and PU2 merged (#4601); docs/update-overhaul |
| vision-model | not counted | owner Checks 520 and 521 (521's refusal reason merged, #4702; 521 run 2026-12-03, blocked; they wait on a release that carries `agent.auth`'s removal), the reserved Check 522; issue #1865 (milestone 0.26.0) |
| workspace-credentials | 18/18 | owner-run Checks 850 and 851 |
| workspace-projects-users | 26/26 | owner-run Checks 720 and 721 |
| workspace-service | 25/25 | owner-run Checks 770–773, once the installation has fugaro 0.27.0 and `fugaro update` |

## Nearly There (NT)

| Spec | Merged | Left |
| --- | --- | --- |
| job-model | 37/43 | a gate for CLI 0.35.0; P3 and P4 approved 2026-12-07 (#5015; a profile loses its provider, F31): P3 waits on J5d-b and a release, P4 on P3; the owner split J5d on 2026-12-07: slice 1 merged (#4922), the ratchet merged (#5003), J5d-a (the switch-off path goes) is open as #5027, no run listed, J5d-b (the four names and modules/project go) follows it by plan edges; J6b waits on edges; R-RS-claims and R-JOBNAME-default are conditional; owner-run Checks 980 and 981 (their scripts merged, #4517; the RS0 spike passed 2026-11-29); the switch waits on launcher-does-not-mint LM18, secrets-brokering's switch and model-credentials-routing release 2 (the owner 2026-12-01 wants forward progress on it); it also carries repo-image-removal's R2 to R9 and model-credentials-routing's X6, X7 and X9; docs/job-model |
| mobile-identity-pairing | about 43/45 | M2, I1 and D1 merged (#4835, #4858, #4966); X3 merged (#4677); UP1 follows I1; Z0 answered 2026-12-08 (#5045); Z3 (the usage meter) merged (#5053); P8 (pin the production keys) is held for the production root-key ceremony and Checks 730 and 737 (owner 2026-12-01); the count is about: M2, I1, D1, J1, J3, J5r, Z1, Z2 and Z3 are on `main`; owner-run M0 and Checks 730 to 737 (scripts on main) |
| release-safety-audit | 15/19 | not started: SB0 (owner-run), CN2, CN3 and SP1; slice F superseded by #4645 (#4660); docs/release-safety-audit |
| retire-agent-auth | 25/28 | reconciled and planned 2026-12-06, all 28 tasks approved the same day; RA20 is live (#5079); RA28 and RA25 launch by plan edges; RA11's one review finding is a follow-up |

## Work in progress (WIP)

| Spec | Merged | Left |
| --- | --- | --- |
| catalog-builds-are-the-projects | 4/15 | reconciled and planned 2026-12-08 (spec, findings F1-F12, decisions D3810-D3819); G1, A1, D1 and F1 merged (#5048, #5049, #5050); E1 (#5066), A2 (#5080), A3 (#5075), B1 (#5078) and R1 (#5077) are live; the read-mint refusal merged (#5052); reverses repo-image-removal §2.4 and D1202 |
| credentials-identity-repo | 10/13 | T9 to T11 (phase 2) wait on a release and no in-flight older run (D3820, #5044); T8 merged (#5057); reconciled and planned 2026-12-05 (#4883): the run identity carries the repository and the credentials service's table goes, phased behind a fallback and one identity lifetime; every task is a security path |
| no-repo-credential-tie | 1/18 | reconciled and planned 2026-12-08: an account's own `allow_data_to` is the only reach, enforced by the credentials service at call time, and the per-repository child, profile and repository account lists and per-repository publish output go, in two releases; D3800 to D3809 unanswered, no task approved by the plan's own README (T8 merged, #5047; T1, #5055, is paused); owner Checks 1020 and 1021; every task is a security path |
| test-level-selection | 4/17 | planned 2026-12-08 (#5060, decisions D3830-D3835; stage 1 S1-S5, I1, O1c, stage 2 T1-T6 and the closers); T1, S1, T2 and T5 merged (#5061, #5062, #5063, #5064); S2 (#5074), S3 (#5076) and S4 (#5073) are live; owner-run Checks 1022 to 1024 (T4 waits on 1023 and 1024); open item O1; S5 (a fix round re-runs only the failures, D3860, #5091) is planned and not approved |

## To do or parked

| Spec | State |
| --- | --- |
| credsrv-on-exhausted | plan only: 0/12 merged; no task approved; D3850 to D3853 answered 2026-12-09; slice 2 (`continue:<token>`) waits on owner Check 1040 and open items O1, O2 |
| gitlab-support | parked by the owner: 0 merged; not built until a named need (a GitLab customer or repository), and then only after its own reconciliation of tokens and `Draft:` semantics (D610); no plan, no reconciliation written, nothing approved |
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
| diagnose-agent | none (Checks 410 and 411 passed 2026-12-06, 412 on 2026-12-01) |
| desktop-console | none recorded: a pre-layout spec, moved from docs/design and docs/plans on 2026-11-21, not re-counted |
| desktop-console-v2 | none recorded: a pre-layout spec, moved from docs/design and docs/plans on 2026-11-21, not re-counted |
| ee-reorg | owner E3.4 (Checks 200 and 201, scripts on main, not yet run); E4.1 deferred |
| feature-matrix | CR1 is not raised, so it is not counted; D2440–D2449 answered; no check taken; no after-deploy step |
| forge-labels | owner Check 640 passed on 2026-11-22 (U1 and U3 answered YES; #3649 is closed) — nothing of the plan is left; the stale `fugaro:failed` label fix merged (#5059) |
| generic-tool | none recorded: a pre-layout spec, moved from docs/design and docs/plans on 2026-11-21, not re-counted |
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
| project-workflow-secrets | none |
| provider-price-catalog | none recorded: a pre-layout spec, moved from docs/design and docs/plans on 2026-11-21, not re-counted |
| provider-routes-onboarding | none (5/5; text-only tasks, no owner check) |
| recipes | none recorded: a pre-layout spec, moved from docs/design and docs/plans on 2026-11-21, not re-counted |
| registry-remote-repository | none recorded: a pre-layout spec, moved from docs/design and docs/plans on 2026-11-21, not re-counted |
| repo-coupling-audit | none of the plan (7/7 merged); D3237's rulings on B1 to B19, D3238's lift waves (amended) and D3239's rescope of L5 recorded 2026-11-23; the lift specs L1, L5 and L8 (wave 1) are next, none written, nothing of the lift implemented |
| repo-image-removal | R0 and R1 merged; §2.4's build-accounts removal reversed 2026-12-08 (#5054, catalog-builds-are-the-projects); R2 to R10 moved to job-model (D3605), which counts them |
| repo-override-rulings | none (50/50; R-lift-phase and R-planner-change are contract changes never raised, and release B shipped without them); docs/repo-override-rulings |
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
| update-from-anywhere | none (21/22 merged; Check 930 passed 2026-11-30; R-view-files only if raised, never raised; U11 is cancelled, not counted) |
| upgrade | none recorded: a pre-layout spec, moved from docs/design and docs/plans on 2026-11-21, not re-counted |
| voice | none recorded: a pre-layout spec, moved from docs/design and docs/plans on 2026-11-21, not re-counted |
| watch-queued | none recorded: a pre-layout spec, moved from docs/design and docs/plans on 2026-11-21, not re-counted |
| website | W3.3 explainer video (parked), owner Check 69c (not written yet; 69a and 69b passed 2026-11-15) |
| website-changelog | WC4 lands with the next release |
| windows-cli | superseded by console-windows |
| workspaces | none |
