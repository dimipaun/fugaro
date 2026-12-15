# The flags an agent's `update` is refused

A coding agent's `fugaro update` runs every stage of its door (D3425). What
refuses a step is the step's own judgement — its gate step where it has one, its
own confirmation where it has not — and never the loop's refusal for the
session. Two things stay outside that, and this file is the second of them: a
run the arguments themselves shaped.

`initOptions.shapingFlags()` is the table below, and `update_managed.go`'s
`shapesTheInstallation` is the read of it: the table, plus the three this run
reads from its own options rather than from a flag of the list — the state
bucket, the region and the GitHub App ID. `internal/cli/agent_flags_test.go`
holds the two together: every flag refused there is named here, and every name
here is refused there. `--plan-only` is the other thing outside the run: it
applies nothing by its own definition, so there is nothing for the marks to
decide.

A run carrying a refused flag is refused the gate whole (`initRun.gateable`, D1016):
it keeps its own confirmations and pays for no mark read, because what the gate
would judge is a document that argument just wrote.

## Refused

| Flags | Why |
| --- | --- |
| `--budget`, `--budget-currency`, `--budget-mode`, `--budget-admin`, `--alert-email` | the budget: a raise or a resume is the owner's (D1542) |
| `--billing-account`, `--link-billing` | billing |
| `--operator` | the members the run's own review reads as listed (accessLists): a gate asked with one would judge a plan against the list that argument just wrote |
| `--admin` | the same list, the other role |
| `--create-project`, `--display-name`, `--parent` | the project the installation is created in |
| `--firebase-project` | the project the Firebase root's plan is made for; a run without the flag builds no budget backend at all |
| `--runs-bucket` | the bucket the installation keeps its data in |
| `--base`, `--base-image` | the image a first provisioning starts from |
| `--image-source`, `--expect-digest`, `--replace-image` | what code every job runs (D3425) |
| `--github-app-id` | the GitHub App the repository work reads; the read adds this one, so the repository door has never refused it |
| `--config-only`, `--no-log-isolation`, `--bake-repos`, `--rigor`, `--location` | a mode or a place of the installation itself |
| `--state-bucket`, `--region` | the state the installation is, and the place its resources go |
| `--allow-delete` | gone from the command: a removal is judged by what it deletes (DG2, D3430, D3431) |

## Admitted

| Flag | Why |
| --- | --- |
| `--publish-config` | it writes the project layer and leaves the installation as it is; the project config is never published from a session, and the flag then refuses (D4103) |
| `--registry-cleanup` | D3425 lifts it by name: nothing about the installation changes with it |
| `--scheduler-region` | lifted by name with the one above (O3) |
| `--onboard-repo` | the flag validates the value it was handed; whether the run may onboard the repository is the repository gate's own answer (authState) |
| `--coordinator` | the session is not the reason it is refused: what is left of its own check is the terminal its steps confirm at, and `--yes` can never stand in for one. Its run also needs `--firebase-project`, refused above, so an agent's opt-in waits for the owner |

## Reads

- The gate's own tables, per class of delete: `delete-classes.md`.
- Why a stage runs through the gate at all, and which two it may never open:
  `update_managed.go` (`gateNeverStages`: the environment check, which changes
  nothing, and the secrets stage, whose document is a value only a person types).
