# Task: Switch on the escalation ladder, merge judge included, behind an opt-in

Repository `dimipaun/fugaro`. Issue #6993. Owner ruling 2026-12-26: "Build the full ladder", opt-in, default off.

## Why

The escalation ladder is built but nothing calls it, so the merge judge (rung 3) never launches, Check 1450 step 3 cannot run and `docs/merge-judge-slot` cannot close.

## Read first

- `docs/outer-loop-escalation/` (spec, reconciliation, plan): the design. D2030-D2049.
- `docs/merge-judge-slot/`: the judge. D4591-D4596.
- `SECURITY.md`, "What the merge that mint serves is allowed to land" and the known limits around it.
- `docs/releases/v0.26.0.md`: the operator step 19 and the known limit.
- Code: `internal/orchestrator/tick.go` (`Tick.Ladder`), `escalate_launch.go` (`LadderSeams`), `escalate_merge.go` (`BeyondSeams`, `MergeHost`, `MergeNode`, `MergeAt`), `escalate_split.go`, `internal/cli/orchestrator_run.go` (`newTick`).

## What is missing (read from main at 97bc30e45e, not run)

1. `newTick` never sets `Tick.Ladder`, so rungs 0-3 all stay off.
2. No production implementation of the ladder's reader, launcher, commenter or engine lookup.
3. No production implementation of `MergeAt`, nothing sets `LadderSeams.Beyond`, and nothing writes the judge's brief (`merge-judge/input.json`).
4. `MergeHost` takes a PR number with no repository and `MergeNode` is one state node; the daemon serves several repositories and nodes.
5. CI status cannot be read: the service's read token lacks `checks:read` and `statuses:read`.
6. `gitprov.Provider` cannot read a PR's changed files, so the gate always answers `paths_uncorroborated`.
7. The merge mint's IAM grant and the environment variable naming it are not in Terraform. The mint is the design's E16.

## Requirements

- **Opt-in:** a new local setting (suggested `escalation.enabled`), default off. Off means the daemon behaves exactly as today: no rung walked, no extra run, no merge. The design (D2032, D2046) assumed the ladder is on: record the ruling as a new decision in its reconciliation.
- **The merge gate is unchanged:** run over, commits pushed, changed-path set complete and wholly `Routine`, CI green, no blocking finding, all read at one head SHA which the merge call names. Anything unreadable refuses and asks a person. The judge can only block (D2031).
- **`fugaro update` is the whole upgrade** (CLAUDE.md): Terraform, the mint, any node migration. The one step it cannot do is the GitHub App's permissions, which the owner grants per repository (D2048, Check 542). With the permission missing, the ladder says so in one line and merges nothing.
- No confirmation prompts. An unknown key never refuses a document. A wire field never changes meaning.
- New permissions are asked for only as far as opt-in needs them. State in the PR what a GitHub App permission change makes existing installations see.

## Pull requests, in this order

1. The opt-in setting; the changed-files read; the checks and statuses read (mint, App manifest, doctor line, docs).
2. Production seams for rungs 0-2, wired in `newTick` under the opt-in, across several repositories.
3. Rung 3: `MergeAt`, the merge host and mint, the judge's brief, `Beyond`, the Terraform grant.
4. Docs and status: `SECURITY.md`, `website/content/security.md`, the outer-loop and merge-judge docs, `docs/status.md`, Check 1450 and Check 542 in `docs/gcp-live-checklist.md`.

Each PR is safe to release on its own with the ladder off.

## Acceptance

- A test shows that with the opt-in off a tick launches, comments and merges nothing new.
- With it on against fakes: a stalled PR climbs the rungs; rung 3 launches the judge and merges only when every gate input passes; each missing input refuses; a moved head refuses the merge.
- Targeted tests, build, vet, gofmt, Docs tests. Never run owner-run Checks. Never edit `.github/workflows/`.

## Do not

Merge your own PRs without a review (every change gets one; only critical findings block; the rest become issues). Cut or tag a release. Touch a checkout or worktree you did not create.
