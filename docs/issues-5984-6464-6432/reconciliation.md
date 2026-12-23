# Reconciliation: three issues (#5984, #6464; #6432 out)

Checked against `main` at 75711599c8 (release v0.47.0), 2026-12-23. Where this document and `spec.md` disagree, this one wins.

## Capability map

| Module | Responsibility | Depends on |
| --- | --- | --- |
| `craft-output` | #5984: a per-craft output limit | none |
| `git-fence` | #6464: the runner's git ignores what the agent can write | none |
| `ci-followup` | #6432: a follow-up run when CI turns red | out of this plan (D4927) |

The modules share no code or data, so the plan has no edge between them (D4920).

## Assumptions

- A1. "Craft" means the five crafts of `config.CraftNames`: `coder`, `review`, `senior-review`, `security-review` and `merge-judge`.
- A2. #6464's "finish the hardening" means #6457's design (one hardened command builder in `internal/gitops`), not a new one (D4925).
- A3. "Paths the agent cannot write" means directories owned by root in the job image and writable by no one else.

## craft-output (#5984)

| Spec concept | What the repository has |
| --- | --- |
| Role limit | `config.Agent.MaxOutputTokens` (`RoleTokens{Coder, Reviewer}`), read through `Agent.MaxOutputFor` |
| Stage to role | `config.StageRole`: `review`, `adversarial` and `triage` take the reviewer's limit; everything else, `review_first` and `merge_judge` included, takes the coder's |
| A per-craft setting | `config.Craft{Model, Access, Effort}` under `agent.crafts.<craft>`; effort is the policy node's alone, written in the local config (docs/craft-effort, D4632 as amended, D4643) |
| Craft fallback | `craft.Resolve` and `craft.EffortFor`: review and merge-judge follow coder, security-review follows senior-review |

- F1 (Exists). The issue's mapping of stages to roles is right, and `docs/merge-judge-slot` D4591 left it unchanged on purpose. This issue is the separate one that ruling named.
- F2 (Exists). One function gives the limit to both readers: `(*run).stageMaxOutput` (`internal/runner/agentenv.go`). It feeds the environment pin (`agent.PinVars`, `CLAUDE_CODE_MAX_OUTPUT_TOKENS`) and the gateway's stage limit (`stageSpec` to `gateway.Stage.MaxOutputTokens`). The merge judge goes through the same function. `DirectCall` (`internal/runner/directcall.go`) serves the evaluate step (`evaluateStage`, `"judge"`), which no craft owns (`stageCraft` returns ""), so it keeps the role's limit. A per-craft limit changes `stageMaxOutput` alone.
- F3 (Wrong, partly). The gateway itself needs no change. It refuses a request above the model's maximum or above the stage's limit (`checkRequest`, `internal/gateway/forward.go`), and the stage's limit comes from the runner. The security path is the runner's computation of that limit, and it is reviewed as one.
- F4 (Gap). The starvation has two sources (D4921). First, every call reserves its worst case (`max_tokens` priced) from the lease (`reserveLease`, `internal/gateway/lease.go`), so a craft that needs little output still holds a reviewer-sized reservation. Second, lowering a role's limit for one craft cuts short every other craft that shares the role.
- F5 (Rule). The role keys are tighten-only policy keys that a repository may lower (`policy.KeyMaxOutputCoder` and `KeyMaxOutputReviewer`, merged with `tightenInt`). A project-only craft key (D4923) sits outside that merge. D4924 settles how the two meet.
- F6 (Exists). Recipes rewrite the role values (`internal/runner/recipe.go`: `reviewer: coder` aliasing) and cap two recipes: run-digest at `runDigestReviewerMaxOutput` and troubleshoot at `recipe.TroubleshootReviewerMaxOutput`.
- F7 (Gap). The run record shows the role limits only (`runstore.PolicyOutput{Coder, Reviewer}`), so a run cannot say which limit a craft's stages ran at.
- F8 (Gap). These say the limit is per role and change with it:
  - CLAUDE.md ("A model swap is not config-only");
  - `docs/multi-model.md` (the crafts paragraph);
  - `internal/cli/validate.go` `reviewJobNotes`;
  - `internal/config/example.yaml`;
  - the `crafts` descriptions in `schemas/`.
- F9 (Gap). A craft limit raised above what the stage had before raises each call's reservation, so the node's publish has to judge it a loosening. #5928's fail-closed publish (docs/issues-6115-6138-6154-5928, P1) was reverted from 0.47.0 (#6475), so this member's own classifier is the only guard. It also has to count in `grantOnly` (`internal/cli/init_policy_publish.go`), or a raise is waived as a grant, as `effortWidening` counts.
- F18 (Wrong, in this document's first draft). The node's `crafts` block is decoded strictly (`DisallowUnknownFields`, `internal/projectpolicy/policy.go`), so a runner or credentials service from before this change refuses the whole node once it carries the new member. Effort met the same fact (docs/craft-effort, D4644) and is held from the publish until no job image predates the release and the credentials service runs it (`effortHeld`, `publishedCrafts` in `internal/cli/project_cmd.go`, `decideEffortHold` and `statesEffort` in `internal/cli/update_effort_publish_stage.go`). `publishedCrafts` copies a local craft whole, so the new member would be published unheld unless the hold covers it.
- F19 (Gap). Effort is project-only through four drops, and the new key needs the same four. `craftLayers` (`internal/runner/poolchoice.go`) clears the repository's and the layer's effort before `craft.Resolve`. `craftNoEffort` (`internal/cli/craft.go`) does the same for `craft ls`. `clearEffort` and `dropEngineEffort` (`internal/config/layer.go`) drop the project layer's, its engines' included. `internal/config/retired.go` drops a repository file's effort with an ignored-key note. Without the first, a repository's `agent.crafts.<craft>.max_output_tokens` reaches `craft.Resolve` and sets its own limit.
- F20 (Gap). `config.Craft` is also an engine's craft, so the field would exist as `engines.<engine>.crafts.<craft>.max_output_tokens` (D4928). The publish copies the local engines (`withoutEngineEffort`, `internal/cli/project_cmd.go`, is effort's strip there).
- F22 (Gap, review round 3). `craft.Resolve` resolves each field by layer, so with engine limits dropped (D4928) an engine that picks a small-output model still gets the project craft's limit, and the gateway refuses it. The runner holds the price table (`(*run).priceTable`, `internal/runner/spend.go`) that gives the model's maximum.
- F23 (Gap, review round 3). R3 accepts a tool only from root-owned paths, so the base image (`images/base/Dockerfile`) must install every runner tool there before R3 ships; `update` rebuilds the job images eagerly when the base image changes.
- F21 (Wrong, in R8's first wording). The node carries no role output limit: the role keys come only from fugaro.yaml layers (`config.PolicyOf`, `internal/runner/policy.go`). So the publish cannot see a repository's tightening, and under D4924 a craft limit set for the first time can lift it.

## git-fence (#6464)

This section is written at the level of the public issue (D4926). The detailed review findings go in the runs' brief files, which are never committed.

- F10 (Exists). On `main`, every git call the runner makes is a bare `git` on the process PATH, and it reads the checkout's own config. This covers the commit, the push, the checkpoint, the rebase, the session archive, the shadow and the A/B replay. The fence (`internal/fence`, `unshare` namespaces) runs the agent as the same user on the same checkout, so the agent can write that config, the hooks and `HOME`. SECURITY.md says so ("A publication's secret is used by code the agent can write").
- F11 (Exists). #6457 (draft) builds the fix: `gitops.Repo.Command` as the one hardened builder, `-c` overrides, a sanitize pass and a refusal of foreign filters. Its base is `integration/0.47.0`, its release note is `docs/releases/v0.47.0.md`, and it has diverged from `main`. Its reviews are not on the pull request.
- F12 (Gap). Two independent reviews left findings open on #6457. The owner holds the list (D4926); each finding gets a named regression test (G2).
- F13 (Gap). The checkout's transport and TLS keys still apply to the runner's network git, as the issue says. #6457's overrides do not reset them.
- F14 (Gap). #6457 refuses a foreign filter only when a git call meets it, mid-run, as an ordinary git error. It drops a merge driver or a textconv command silently. The owner ruled on 2026-12-23 that a dropped merge driver refuses the run, as a filter does.
- F15 (Gap). The runner finds its own tools (`git`, and the ones `internal/fence`, `internal/runner/provision.go` and `internal/agent` start) through PATH, as the issue's last point says. #6457 covers part of git's lookup. The detail is in the brief (D4926).
- F16 (Gap). #6457 decides whether to harden from a file in the job image (`hardenedRun`, `internal/cli/exec.go`). The runner already knows a cloud run apart from a local one (`r.d.Local`, `internal/runner/isolation.go`), which is the fact to key on.
- F17 (Rule). `.claude/rules/credentials-service.md` covers SECURITY.md: edit SECURITY.md only, regenerate the website mirror with `go run ./internal/clidoc`, and hold an independent review before merging.

## ci-followup (#6432): recorded for the later discussion

Out of this plan (D4927). This is what the reconciliation found, so the later discussion does not have to find it again:

- `gitprov.CheckRun` is `{Status, Conclusion}` only, with no name or URL. Bitbucket's `Checks` returns `ErrChecksUnsupported`. The run token's `tokenPermissions` (`internal/gitprov/github/apptoken.go`) asks for no `checks` or `statuses`, and owner Check 231 has not run.
- The daemon's stalled step is not wired. No production code sets `Tick.Stalled` (`internal/orchestrator/tick.go`), and nothing implements `StalledLauncher`. `docs/status.md` shows docs/stalled-pr-follow-up as 6/6, but it acts on nothing yet.
- The daemon's launcher refuses a follow-up task (`internal/cli/orchestrator_launcher.go`).
- `stalled.Decide` excludes a ready pull request, and `ChecksState` counts a cancelled or skipped check as red.
- Nothing reads `main`'s own CI.
- Leanings the owner gave before taking it out, which bind nothing: route it through SF4, and put the names, URLs and output summary in the brief, with no log tail.

## Decisions

| # | Question | Recommendation | Answer (2026-12-23) |
| --- | --- | --- | --- |
| D4920 | Three modules with no edges? | Yes | Yes |
| D4921 | Which starvation does #5984 mean? | (asked) | Both: the reservation and the shared limit. So a per-craft limit, as the issue proposes |
| D4922 | Where does an unset craft limit come from? | The parent craft, then the role | As recommended |
| D4923 | Who sets the craft limit? | Like the role keys: a tighten-only policy key | **Not the recommendation**: project-only, like effort. The node carries it, written in the local config |
| D4924 | A repository lowers the role key below a craft's project value. Which wins? | The repository's tightening caps it | **Not the recommendation**: the craft's value wins. A repository's role key no longer reaches a craft the project set |
| D4925 | Build on #6457? | Retarget it to `main` and finish it with follow-up runs | As recommended |
| D4926 | How much of the open review findings goes in this public plan? | Only what the issue says, plus generic acceptance; the detail goes in uncommitted briefs | As recommended |
| D4927 | #6432 | (asked about the red `main` case) | Out of this spec: "a larger discussion" |
| D4928 | An engine's craft limit (F20)? | Drop it for engines | As recommended (after review round 1): dropped on read with one note; only the local config's crafts set it |
| D4929 | Does anything tell a repository its role tightening was overridden (D4924)? | One `fugaro validate` note | As recommended (after review round 1) |
| D4930 | An engine picks a craft's model smaller than the craft's limit (F22)? | Cap the stage's limit at the model's maximum from the price table | As recommended (after review round 3) |
| D4931 | A custom image keeps a runner tool only where the run's user can write (F23)? | Refuse, naming the tool | As recommended (after review round 3) |

## Resolutions

- R1 (F14, the owner's ruling of 2026-12-23). A filter, merge driver or textconv command in the checkout's config that the runner would drop refuses the run immediately before its first agent stage (after the tool install, the warm step and the cache restore), as `failure.ConfigInvalid` naming the key. A key the agent writes later refuses the git call that meets it, naming the key.
- R2 (F16). Hardening is on for a cloud run (not local), or wherever the image's mark exists.
- R3 (F15, A3). At start the runner resolves `git`, `unshare`, `mise` and `claude` only where the file (after symlinks), its directory and every ancestor are owned by root and writable by no group or other user. The PATH the runner's git runs with is the same, because git starts other programs itself. A tool found nowhere else refuses the run with one line naming it, and so does a custom image that keeps it only where the run's user can write (D4931). The base image installs the tools in root-owned directories first (F23).
- R4 (F13). The runner's network git sets every transport and TLS key itself: verification on, no proxy, no CA from the checkout, the per-URL and per-remote forms included (G4's brief lists them). Any of these keys in the checkout is ignored.
- R5 (F11). The release note moves from `docs/releases/v0.47.0.md` to the next release's notes, and the SECURITY.md sentence changes once the fence holds (F17).
- R6 (F2, F6, D4922, D4924). A stage's limit is its craft's value, else its parent craft's (`config.CraftParent`), else its role's. Both readers take it from `stageMaxOutput`; the evaluate step keeps the role's. The recipe caps (run-digest, troubleshoot) and the checkpoint stage's own limit still win where they are lower. Recipe aliasing rewrites role values only.
- R7 (F7). The run record gains `stage_max_output`, each stage's applied limit, beside `stage_efforts`. Adding a field changes no meaning.
- R8 (F9, F21; amended after review round 2). The node's publish classifies a craft limit against the old node's value for that craft, inherited from the parent. Setting a value where none was set is a loosening, because it can lift a repository's tightening the publish cannot see (D4924). A raise is a loosening, and so is a removal. Only a cut of a value already set is not. `grantOnly` counts it, as it counts `effortWidening`.
- R9 (amended after review round 1, F18). The member is held from the publish exactly as effort is: no version bump, only the order D4644 set, because an older reader refuses the node loudly. The first draft said an older runner ignores the member; the strict decode says otherwise.
- R10 (F19, D4923). The repository's and the layer's copy of the key is dropped in the four places effort's is, with the same ignored-key note.
- R12 (F22, D4930). A stage's limit is capped at its model's maximum output from the price table when that is lower. A model the table does not know keeps today's behaviour.
- R11 (D4929). `fugaro validate` prints one line when a repository's role limit is overridden by a craft's, naming the craft. It reads the craft values from the local config on that machine; with none there, it prints nothing.

## Open tensions and items

None. D4928 and D4929 were asked after review round 1, D4930 and D4931 after round 3, and all were answered.

## UNVERIFIED

- U1 (settled in review round 3, F23): G6a places the tools before G6 ships.
- U2. Whether the shipped GitHub App can read checks today. This is #6432's, recorded only.
