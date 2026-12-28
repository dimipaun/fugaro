# Switch on the escalation ladder: reconciliation

Checked against `main` at `f48d383432` on 2026-12-27. Where this file and [spec.md](spec.md) disagree, this file wins. The spec is one capability, so there is no capability map.

The design being switched on is [docs/outer-loop-escalation](../outer-loop-escalation/reconciliation.md) (D2030 to D2049) and [docs/merge-judge-slot](../merge-judge-slot/reconciliation.md) (D4591 to D4596). D5460 changes what D1245, D2030 and D2047 let the ladder merge; the other rulings stand.

## Assumptions

- **A1.** "The daemon" is `fugaro orchestrator run` on the owner's machine. The opt-in is local config, so the resident `fugaro orchestrator serve`, which has none, keeps the ladder off.
- **A2.** "Off" means no new launch, comment, merge, question or host read by the daemon, and no failure it did not have before.
- **A3.** `escalation.ready_drafts` stays on by default (D2046). It acts only once the ladder is on.
- **A4.** GitHub only for merging. The merge mint is a GitHub App act, so a Bitbucket item that reaches rung 3 ends as a person's question.

## What the spec asks for, and what exists

| Spec | Already on `main` |
| --- | --- |
| Rung decision and executor | `internal/escalation`'s `Decide`, `Churn`, `PickEngine`; `internal/orchestrator/escalate_launch.go`, `escalate_merge.go`, `escalate_split.go` |
| Host reads and merge per repository (no comment, F32) | `orchestratorTriage.provider` in `internal/cli/orchestrator_triage.go`: opens and caches one provider per repository, merge mint installed |
| Follow-up run on an existing pull request | `orchestratorFollowUpLauncher` in `internal/cli/orchestrator_followup.go` |
| Age and cost of an item | `escalationView.spend` and `itemRunIDs` in `internal/cli/escalation.go` |
| Merge mint, its account and its grant | `internal/credsvc/mergemint.go`, `internal/creds/mergemint.go`, `orchestratorUseMergeMint`; `deploy/terraform/gcp/modules/installation/orchestrator.tf` and `credentials.tf` |
| Judge run and its brief's reader | `internal/runner/mergejudge.go`'s `MergeJudgeInput`; recipe `merge-judge` |

## Findings

### Wrong or stale in the spec

- **F1 (Wrong).** Gap 7 is closed. The orchestrator account, its invoker grant, the operators' token-creator grant and `FUGARO_ORCHESTRATOR_ACCOUNTS` are in the installation module, behind its own switches, and `fugaro update` applies them. No Terraform task is needed.
- **F2 (Wrong).** Gap 4 is half true. `MergeHost` has no repository parameter, but `orchestratorTriage.provider` already answers a provider per repository. The seam is resolved per item, not redesigned.
- **F3 (Wrong).** No App manifest was found in the repository. The App's permissions are a hand list in `docs/git-providers.md`, and `internal/gitprov/github/installcheck.go` holds what `doctor` reports.
- **F4 (Rule).** `SECURITY.md` and `website/content/security.md` say "None of it is reachable on this tree" and give two reasons: no Terraform grant (stale, F1) and no `Ladder` in the tick (true until this ships). Check 542's `daemon-identity` step says the same.

### Confirmed gaps

- **F5 (Gap).** `newTick` in `internal/cli/orchestrator_run.go` sets no `Ladder`. No production type implements `LadderReader`, `LadderLauncher`, `LadderCommenter`, `LadderEngines`, `BeyondReader` or `BeyondLog`.
- **F6 (Gap).** No provider reads a pull request's changed files, so `mergeGate` always answers `GatePathsUncorroborated`. A rename must report both paths, or a file moved out of a sensitive folder would read as Routine.
- **F7 (Gap).** The daemon's read token (`githubRead` in `internal/credsvc/githubread.go`) is minted with `github.CoordinatorTokenPermissions()`: pull requests and metadata only. The coordinator shares that set and must not gain anything.

### Found while checking, not in the spec

- **F8 (Gap).** The ladder considers every idle item. `ladderItem` has no test for a failed run or an open pull request, and `rebaseAvailable` ignores age. Switched on as it is, it would rebase items that are not stalled, ask a person about each queued item with no pull request (its empty head reads as unreadable), and take ready pull requests to rung 3.
- **F9 (Gap).** The daemon calls `escalate` for the state node only, never for imported plans or the backlog. The stalled step is called for all of them.
- **F10 (Gap).** One item's read or launch error ends the whole cycle (`ladderItem` returns it). The stalled step records it and goes on (`Report.StalledErr`).
- **F11 (Gap).** `BeyondSeams.merge` returns a failed `Checks` call as an error. On an installation without the CI permissions, that fails every cycle and never reaches the gate's own "ask a person".
- **F12 (Gap).** GitHub refuses a token request naming a permission the installation has not granted. Triage reads through this same token, so a plain widening breaks triage on such an installation after `fugaro update`, ladder on or off.
- **F13 (Gap).** `MergeAt` must find the review run and the judge run for a head. The ledger keeps only the last run ID (`mergeLedgerOp`), and an audit `Entry` has no run ID of its own.
- **F14 (Gap).** The judge's brief needs each finding's summary. `findings.json` has none, but the review-only run rung 3 already requires (D2043) writes a signed `review.json` with file, summary, fix and scores.
- **F15 (Gap).** The merge gate reads rulesets under `administration: read` (`mergeGateReadPermissions`). `doctor` and `docs/git-providers.md` name that permission nowhere, so an owner learns of it only from a refused merge.
- **F16 (Gap).** `checkGitHubApp` says an optional gap is one "only test_selection needs". That is untrue for the ladder's permissions. An App that already holds them is told to remove them, as `Extra`. The list is built in the credentials service (`internal/gitprov/github/installcheck.go`) and reaches the CLI as display names.
- **F17 (Rule).** The judge launches only after every other gate input passes, and only docs and website paths are Routine (D2047). Checks 540 and 1450 therefore need a stalled, docs-only pull request in a repository that runs CI on pull requests. Fugaro's own repository runs none, so the ladder never merges here. D5460 removes this limit.
- **F18 (Rule).** A merged item ends `cancelled`, not `done`, because the phase table allows no `failed` to `done` move. That is the existing design; the docs task says it.
- **F19 (Rule).** The local config is read strictly (`KnownFields` in `internal/localcfg/localcfg.go`), so a CLI older than this one refuses a file holding `escalation.enabled`. Every local key behaves so, and one machine's file has one owner, so no change.

### Found by review

- **F20 (Gap).** The daemon's long-run triage reads CI through the same token. Today that read fails and triage only recommends; with a token that can read CI it could cancel a run, ladder off (`GatherTriageInput`, `triageRecommendOnly`).
- **F21 (Gap).** A halted run also ends `failed` (`orchestratorOutcome`, `foldPhase`). A halt is a cap, a stop switch or a question for the owner, never a stall.
- **F22 (Gap).** The review's words are not the gate's: `review.json` says blocker, major, minor and `ship`, `fix first`, `reject`; the gate knows critical, high, medium, low and no verdict word.
- **F23 (Gap).** `BeyondSeams` serves rung 4 too, so wiring rung 3 makes the split live.
- **F24 (Gap).** Bitbucket's `Checks` answers `ErrChecksUnsupported`, which would fail every cycle like F11.
- **F25 (Gap).** Check 540's script reads the retired `escalation.merge_judge`, and Checks 540 and 541 never turn the ladder on. Check 231 never makes the ungranted token request D5443 rests on.
- **F26 (Gap).** The bucket's pull-request index no longer holds a run that opened a pull request (D3204), so the ladder must read runs the way follow-ups do, with `loadRows`.
- **F27 (Gap).** Rung 4 can only ask today. Its scope comes from the judge, the judge runs only at rung 3, and `Decide` never leaves rung 3 for rung 4.
- **F28 (Gap).** An item's phase stays `failed` after a ladder run or a person's follow-up ends `ready`, because neither declares an intent. The phase alone cannot say "stalled".
- **F29 (Gap).** A rebase run records no findings and no changed files (`internal/runner/rebase.go`), so the gate would refuse every rebased head after paying for its review, against D2043.
- **F30 (Gap).** The run's own `findings.json` says blocker, high, medium, low, nit (`inRunSeverity`); the gate does not know blocker or nit.
- **F31 (Gap).** `ErrReviewSignature` covers both a bad signature and a service that could not be reached.
- **F32 (Gap).** The daemon cannot comment. Its read token cannot write, and the merge mint serves only the ready and merge calls, so every ladder comment would be refused while tests on the fake pass.
- **F33 (Gap).** `escalate` is a catalog recipe a person can launch too, and rung 3 overwrites the ledger's run ID, so nothing records which run was the ladder's rung 2.
- **F34 (Gap).** What may merge is hardcoded to Fugaro's own layout. `sensitivity.Classify` calls only `docs/` and `website/` Routine, so in most projects almost nothing could merge. `sensitivity.Floor` is the same: most of its rows are Fugaro's folders, yet it applies to every project.
- **F35 (Gap).** The judge sees no project rule. `JudgePrompt` gives it four reasons to block and nothing about what this project wants a person to see.
- **F36 (Gap).** A repository with no CI on pull requests reads as "CI unknown" and never merges. A run's record does prove a tested commit: `verify.Record` carries `head_sha`, `clean_tree`, `passed`, and `runner` for a test the runner itself ran.
- **F37 (Gap).** `sensitivity.Match` skips a path that is not clean and relative. That is right for a review, but in a merge gate it would let such a path through.
- **F38 (Gap).** The daemon can read `fugaro.yaml` at the base branch with no new permission: every launch already does (`serviceReadAtTheForge`).
- **F39 (Gap).** The judge's verdict and brief are plain objects in the runs bucket. `SECURITY.md` says every launcher, and a hostile run in the same repository, can write there. That was tolerable while only docs could merge.
- **F40 (Gap).** `ChecksState` calls a skipped or neutral check red, so a repository with path-conditional or draft-skipping jobs would almost never merge.
- **F41 (Gap).** `mergeRefusalCode` knows five refusals. Anything else the host or the mint refuses reads as an outage and is retried for ever, with nobody asked. `Merge` sends no method, which a squash-only repository may refuse (U5).
- **F42 (Gap).** `land` merges in the same call that marks a draft ready, so checks that start on "ready" are never read.
- **F43 (Gap).** A comment is accepted only for the run that opened the pull request (`labelCorroborate`), and a retried item carries another run's ID.
- **F44 (Gap).** The sign route needs a pull request in the run's identity, which a task names only through `review_prs` or a follow-up's `pr`. The runner refuses `review_prs` on any recipe that is not a review, so no judge run could have signed.
- **F45 (Gap).** The merge mint answers a lasting refusal and an outage with the same code, and its client folds every failure into `creds.ErrMergeMint`.
- **F46 (Gap).** A question does not stop the merge step: it would call the mint again every cycle, which allows 10 calls an hour per repository, and could merge while the question stands.

## Decisions

Answered by the owner on 2026-12-27.

| # | Question | Answer |
| --- | --- | --- |
| **D5440** | Which items does the ladder act on (F8)? | **Stalled pull requests only**: the item's last run failed and its pull request is open. As recommended. A ready pull request still waits for a person, however old. |
| **D5441** | Which lists does it walk (F9)? | **The main list only.** Not the recommendation (all three). A stalled pull request from an imported plan or the backlog never climbs; the docs say so. |
| **D5442** | How does the daemon get CI results (F7)? | **Widen the daemon's read token** with `checks: read` and `statuses: read`. Not the recommendation (a separate token). |
| **D5443** | What happens where the installation has not granted them (F12)? | **Fall back**: when GitHub refuses the wider set, the service mints today's set. As recommended. It keeps "off is exactly as today" and the one-command upgrade. |
| **D5455** | What does a signed `fix first` do at the merge gate (F22)? | **Any blocker or major finding blocks and asks.** As recommended. With only minor findings it can merge, and they become follow-ups. `reject` always blocks. |
| **D5458** | When the ladder's own rung 2 run leaves the pull request ready, does it go on to the merge gate (F28)? | **Yes.** As recommended. It qualifies D5440: a pull request any other run made ready still waits for a person. |
| **D5459** | How does the ladder comment on a pull request (F32)? | **A comment route in the credentials service.** Not the recommendation (no comments, audit log only). The service writes the text and posts it; the daemon names a rung and a run, and never holds a write token. |
| **D5460** | What may the ladder merge, in any project (F34)? | **What the project's own rules allow, as the merge judge reads them**, behind checks in code the judge cannot override. The owner's direction after the plan's review, and as recommended. It replaces the docs-and-website allowlist, and with it the spec's "the merge gate is unchanged" and the path half of D1245, D2030 and D2047. The judge still only blocks, but on ordinary code it is now the main safeguard. |
| **D5461** | Which built-in paths always need a person before a merge (F34)? | **Only the generic ones**: agent instructions, `fugaro.yaml`, `.fugaro/`, CI files, `SECURITY.md`. As recommended. Fugaro's own folders move into its own `fugaro.yaml`. Reviews keep the whole list. |
| **D5467** | May a repository with no CI on pull requests use the run's own tests as proof, though that record can be forged (F36, F39)? | **Yes, opt-in, with the risk documented.** As recommended. `merge.tests: run`, off by default. The signed review and the signed verdict must still pass. |
| **D5473** | What happens to a stalled draft in a repository whose CI skips drafts (F40, F42)? | **It asks a person.** As recommended. Nothing is marked ready without a passing check; the docs say so. |

## Resolutions

One defensible answer each; no question asked.

- **D5444.** The opt-in is `escalation.enabled`, local layer only, default off. Turning it on is refused in a marked agent session, as `ready_drafts` is; turning it off is not. It records the owner's ruling of 2026-12-26 on #6993 and qualifies D2032 and D2046, which assumed the ladder on.
- **D5445.** The wider set is the orchestrator's own. The coordinator's set, the person's and every run's stay as they are. A 4xx refusal falls back whatever its number, so the plan does not rest on which one GitHub uses (U1); a 401, a rate limit and an outage are reported as today.
- **D5446.** A missing CI permission reads as "CI unknown": the gate refuses and asks a person once, before any judge run is paid for. The daemon also prints one line naming the permissions, in the cycle that asks.
- **D5447.** A failed read or launch for one item is reported and the cycle goes on. A lost lease, a moved state or a missing server clock still ends it.
- **D5448.** The audit `Entry` gains an optional `run_id`, written on every launch the ladder makes, and it is how the ladder's own runs are told from a person's (F33). Additive: older readers ignore it.
- **D5449.** The brief's findings come from the review-only run's `review.json`, used only when the credentials service verifies its signature at that head. An unverified review is unscored, so nothing merges.
- **D5450.** The changed-files read returns paths, previous paths and patches at a named head, and refuses when the head moved. Triage's own merge stays refused: this work does not switch it on.
- **D5451.** `doctor` names Checks, Commit statuses and Administration read as optional, and only where `escalation.enabled` is on.
- **D5452.** With the ladder on, the daemon has one outer loop. The stalled-pull-request step stays unwired, as today.
- **D5453.** The daemon's triage keeps reading CI as unknown, ladder on or off. Letting it act on CI is a separate change for the owner to ask for.
- **D5454.** An item whose last run was halted is not stalled, so the ladder leaves it alone.
- **D5456.** Rung 4 is switched on with rung 3, as the ruling's "full ladder" says. It merges and launches nothing: it stops the item and asks (F27).
- **D5457.** For a rebased head, the signed review and the host's changed files stand in for the run's own, as D2043 intends.
- **D5462.** By default tests are proven by the host's CI. With `merge.tests: run` (D5467) the run's own final test on that exact commit is needed as well as whatever checks the host reports, never instead of them, and "no check reported" counts only after a wait of 10 minutes.
- **D5463.** A repository's rules are `merge.rules` in its `fugaro.yaml`, read at the base branch and never from the pull request. Rules shared by every repository are `escalation.merge_rules` in the daemon's own config, because only the daemon reads them and the published project layer would refuse the key on an older job image. No rules in either means nothing merges. An agent's session cannot write the shared rules.
- **D5464.** The judge names the rule it relied on by number, and code checks the number. Its verdict gains `ask_person`, for a rule that asks, no rule that fits, or doubt. Brief and verdict move to version 2, because an older reader would skip the rules.
- **D5465.** Some things never reach the judge and go to a person: a cut diff, a file with no readable diff, a path that is not clean (F37), a pull request onto another branch than the base. So does a brief that no longer matches after the judge answered: its rules, diff or findings changed.
- **D5466.** The daemon's long-run triage keeps the old allowlist. Its merge is refused today and stays refused (D5450).
- **D5468.** The judge signs its verdict, with the brief's digest and the head, through the service's existing sign route, and the daemon verifies it as it does the review (F39). No new route or grant. The judge's task names its pull request in `review_prs` so that its identity may sign (F44).
- **D5469.** For the ladder, skipped and neutral checks do not block, as GitHub treats them for required checks, but at least one check must have succeeded (F40). Other readers keep `ChecksState`.
- **D5470.** A definite refusal by the host asks once, with its reason. `merge.method` names the merge method; the default is a merge commit (F41). That head is not tried again (F46), and the mint names its lasting refusals (F45).
- **D5471.** A draft is marked ready in one cycle and merged in a later one, after its checks are read again (F42). A draft at a head the ladder already marked ready was turned back by a person: it asks and is not readied again.
- **D5472.** `security.always_level_3` sets how hard a review is, not who merges. A project that wants to be asked about everything writes no rules.

## What existing installations see

Nothing the daemon does changes on `fugaro update`: the ladder is off, nothing calls the new comment route, and a token GitHub refuses falls back. An owner who turns the ladder on and edits the App gets GitHub's usual "accept the new permissions" request for each installation; until accepted, the ladder merges nothing there. It also merges nothing in a repository with no merge rules.

## Open tensions and open items

No open tension: the one between D5442 and the spec's "off = daemon exactly as today" was settled by D5443.

- **Last fixes.** A final review of the whole plan found one critical and three important problems and asked for these edits (F44 to F46, D5473, L22), not for another full review. They were checked by their author only. Each task that carries them names an independent review of its own pull request.
- **Not checked.** Whether another member of the installation could get an identity for the judge's own run and sign first. L12's security text must not claim that is impossible.

## UNVERIFIED

- **U1.** That GitHub answers 422, and not another status, when a token request names an ungranted permission. Settled by the owner in Check 231, before the App change is accepted. The fallback takes any 4xx but 401, 429 and a rate-limited 403, so another number changes nothing.
- **U2.** That `checks: read` and `statuses: read` are enough to read a private repository's results. Check 231.
- **U3.** That the App holds `administration: read` on the owner's repositories. Check 542.
- **U4.** That `pull_requests: write` alone lets the App comment on a pull request; `issues: write`, also already required, is the fallback. Settled by the owner in Check 540.
- **U5.** That GitHub's merge call with no method means a merge commit, and that a squash-only repository refuses it. Settled by the owner in Check 540; `merge.method` covers either answer.
