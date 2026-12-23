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
- A3. "Paths the agent cannot write" means outside `HOME` and the checkout, owned by root in the job image.

## craft-output (#5984)

| Spec concept | What the repository has |
| --- | --- |
| Role limit | `config.Agent.MaxOutputTokens` (`RoleTokens{Coder, Reviewer}`), read through `Agent.MaxOutputFor` |
| Stage to role | `config.StageRole`: `review`, `adversarial` and `triage` take the reviewer's limit; everything else, `review_first` and `merge_judge` included, takes the coder's |
| A per-craft setting | `config.Craft{Model, Access, Effort}` under `agent.crafts.<craft>`; effort is the policy node's alone, written in the local config (docs/craft-effort, D4632 as amended, D4643) |
| Craft fallback | `craft.Resolve` and `craft.EffortFor`: review and merge-judge follow coder, security-review follows senior-review |

- F1 (Exists). The issue's mapping of stages to roles is right, and `docs/merge-judge-slot` D4591 left it unchanged on purpose. This issue is the separate one that ruling named.
- F2 (Exists). One function gives the limit to both readers: `(*run).stageMaxOutput` (`internal/runner/agentenv.go`). It feeds the environment pin (`agent.PinVars`, `CLAUDE_CODE_MAX_OUTPUT_TOKENS`) and the gateway's stage limit (`stageSpec` to `gateway.Stage.MaxOutputTokens`). `DirectCall` (`internal/runner/directcall.go`) reads the same bound separately. A per-craft limit changes those two places.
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
- F9 (Gap). A craft limit raised above what the stage had before raises each call's reservation. The node's publish has to judge that as a loosening. Under #5928's fail-closed publish (docs/issues-6115-6138-6154-5928, P1), a member with no classifier is already a loosening, so the plan gives this member its own classifier rather than leaving it to that default.

## git-fence (#6464)

This section is written at the level of the public issue (D4926). The detailed review findings go in the runs' brief files, which are never committed.

- F10 (Exists). On `main`, every git call the runner makes is a bare `git` on the process PATH, and it reads the checkout's own config. This covers the commit, the push, the checkpoint, the rebase, the session archive, the shadow and the A/B replay. The fence (`internal/fence`, `unshare` namespaces) runs the agent as the same user on the same checkout, so the agent can write that config, the hooks and `HOME`. SECURITY.md says so ("A publication's secret is used by code the agent can write").
- F11 (Exists). #6457 (draft) builds the fix: `gitops.Repo.Command` as the one hardened builder, `-c` overrides, a sanitize pass and a refusal of foreign filters. Its base is `integration/0.47.0`, its release note is `docs/releases/v0.47.0.md`, and it has diverged from `main`. Its reviews are not on the pull request.
- F12 (Gap). Two independent reviews left findings open on #6457. They cover the failure paths of the sanitize pass, the checkout's path resolution, submodule configuration, hooks on the calls that skip `core.hooksPath`, and when hardening turns on. The owner holds the list; each finding gets a named regression test (G2).
- F13 (Gap). The checkout's transport and TLS keys still apply to the runner's network git, and that git carries the push token. #6457's overrides do not reset them.
- F14 (Gap). #6457 refuses a foreign filter only when a git call meets it, mid-run, as an ordinary git error. It drops a merge driver or a textconv command silently. The owner ruled on 2026-12-23 that a dropped merge driver refuses the run, as a filter does.
- F15 (Gap). The base image's PATH starts with directories under `HOME` (`images/base/Dockerfile`). The runner finds `unshare` (`internal/fence`), `mise` (`internal/runner/provision.go`) and `claude` (`internal/agent`) by bare name. Only #6457's git lookup skips `HOME`.
- F16 (Gap). #6457 turns hardening on only when the job image's mark file exists (`hardenedRun`, `internal/cli/exec.go`), so a custom image without it fails open. The runner already knows a cloud run apart from a local one (`r.d.Local`, `internal/runner/isolation.go`).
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

## Resolutions

- R1 (F14, the owner's ruling of 2026-12-23). A filter, merge driver or textconv command in the checkout's config that the runner would drop refuses the run at bootstrap, after the checkout and before the agent, as `failure.ConfigInvalid` naming the key. A key the agent writes later refuses the git call that meets it, naming the key.
- R2 (F16). Hardening is on for every run that is not local, and wherever the job image's mark exists. It no longer depends on the mark alone.
- R3 (F15). At start the runner resolves `git`, `unshare`, `mise` and `claude` from PATH with every directory under `HOME` or the checkout removed. The PATH the runner's git runs with is the same, because git itself starts `git-lfs` and `ssh`. A tool that is missing there refuses the run, naming the tool.
- R4 (F13). The runner's network git sets the transport and TLS keys itself: verification on, no proxy, no CA from the checkout, the `http.<url>.*` forms included. Any of these keys in the checkout is ignored.
- R5 (F11). The release note moves from `docs/releases/v0.47.0.md` to the next release's notes, and the SECURITY.md sentence changes once the fence holds (F17).
- R6 (F2, F6, D4922, D4924). A stage's limit is its craft's value, else its parent craft's, else its role's. Both readers take it from `stageMaxOutput`. The recipe caps (run-digest, troubleshoot) and the checkpoint stage's own limit still win where they are lower. Recipe aliasing rewrites role values only.
- R7 (F7). The run record gains the per-craft limits it applied, as a new field beside `PolicyOutput`. Adding a field changes no meaning.
- R8 (F9). The node's publish classifies a craft limit: a raise above the limit the stage had is a loosening, and a cut is not.
- R9. No version gate on the new node member. A runner from before this change ignores the member and keeps today's role limit, which skips nothing it enforced before.

## Open tensions and items

None.

## UNVERIFIED

- U1. Where the release's `claude` binary sits in the job image, and whether R3's PATH keeps it. G5's first step is to read this from a built image. Settled by: that task.
- U2. Whether the shipped GitHub App can read checks today. This is #6432's, recorded only.
