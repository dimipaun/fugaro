# Reconciliation: fugaro doctor takes the caller's role into account

Checked against `origin/main` at `25c1f0c1a7`, 2026-12-25. Where this disagrees with [spec.md](spec.md), this wins.

## Assumptions

- A1. "Admin" is the stored role `fugaro user ls --me` reports (`accesslib.Self`), not a GCP IAM role.
- A2. "Non-admin" is a person in front of `doctor` or `update`; a coding agent's session on their machine has their credentials and their role.
- A3. Nothing here grants or refuses access. IAM and the existing role gates stay the only boundary.

## Findings

| Spec concept | What the repository already has |
| --- | --- |
| the caller's role | `accessJudge` and `accesslib.Self` (`internal/cli/access_gate.go`, `internal/access/resolve.go`), used by `userLsMe` |
| "not checked, with the reason" | `doctorCheck.Skipped` |
| "ask an admin" grouping | the default screen's `==>` blocks (`printDoctorReport`, `internal/cli/doctor_render.go`) |
| reading IAM without changing it | `TestIamPermissions` on a bucket (`internal/cli/doctor_bucket.go`) |

- **F5300 (Gap).** The stored role is not what lets a person converge. The CLI's implicit admins are only the local config's `terraform.budget_admins` (`userImplicitAdmins`), and the shared config carries no `terraform:` section. A project owner with no stored grant therefore reads `none`. The spec would hide admin findings from them, and an `update` that trusted the role alone would skip their upgrade, against the repository's rule that `fugaro update` is the whole upgrade.
- **F5301 (Wrong).** The spec treats admin findings' failure as doctor's own. `doctorRefusals` is also what `fugaro backends use` gates on (`backendsUseRefusals`, `internal/cli/backends.go`). Audience must be applied by `runDoctor` and the renderer, never inside `doctorRefusals`.
- **F5302 (Gap).** Plugin findings say `run fugaro update` (`internal/pluginwire/status.go`, `doctorUpdatePrefixes`), which converges the project. A non-admin cannot run that part.
- **F5303 (Gap).** A non-admin's IAM reads fail, so many admin checks come back as "could not be read" (`doctorCheck.unread`).
- **F5304 (Exists).** `doctorCensus` and `doctorFmtIDPrefixes` (`internal/cli/doctor_titles_test.go`) already resolve every check ID, constants and built suffixes included. Audience is a table by ID or prefix, held complete by a test over that census.
- **F5305 (Gap).** One ID can be the caller's or the admin's (a stored account of their own, or the project's). A table by ID cannot split it; D5305 rules.
- **F5308 (Gap).** `update` never reads the shared config (only `selectProject` sets `sharedOK`), so a teammate with no local config reads as unknown and is refused by `loadInitConfig`.
- **F5309 (Gap).** `unread` is not set by every failed read: `billing-linked` (`internal/preflight/google.go`), `image-env-unread`, `launch-route-jobs`, `launch-route-unread`, `project-secret-stored`'s list failure, `workflow-secret-mount-unread` (`doctor_job_mounts.go`), `bitbucket-direct`'s failed reads (`doctor_brokering.go`) and `launch-route`'s failed call. Unmarked, a launcher without the billing permission would fail doctor every time.
- **F5310 (Gap).** The screen has four places that hand out commands (update block, Needs you, Yours to decide, summary), and a skipped check is announced as "not run by `--offline`".
- **F5306 (Exists).** Anyone listed as a launcher holds `roles/firebasedatabase.viewer` (`modules/firebase/iam.tf`), so a teammate can read the grants node; no new grant or rule is needed.
- **F5307 (Exists).** `preflight.Terraform` has one caller, `internal/cli/doctor.go`, and is the one local admin tool that fails doctor (`cosign`'s lookup is info only; `preflight.Docker` is not run).

## Decisions

| # | Question | Answer |
| --- | --- | --- |
| D5300 | How far does the role shape the report? | By who can act: everyone / runs / admin (not "Terraform only", not "skip admin checks"). 2026-12-25, the recommendation. |
| D5301 | What does a non-admin run for a missing or old plugin? | `fugaro update`, which learns to update this machine only and stop cleanly. 2026-12-25, **not the recommendation** (`update-skills`); it keeps one command for everyone. |
| D5302 | Where do a non-admin's "could not be read" admin and runs findings go? | Only under `--all`, counted in one line. 2026-12-25, the recommendation. A real run problem doctor could not read sits in that count. |
| D5303 | Who counts as a non-admin? | A caller whose role was read and is not `admin` **and** who cannot write the Terraform state bucket. Either read failing means unknown, which behaves as today. Same rule for `doctor` and `update`. 2026-12-25, the recommendation; **amends the approved spec** (F5300). |
| D5304 | Does `--json` change meaning? | Author's call. No: it gains `role` and each check's `audience`. `ok` still says whether doctor passed. |
| D5305 | An ID that can be either's? | Author's call: audience `everyone`, so its command is never hidden. |
| D5306 | A non-admin's stale orchestrator login unit? | Their `fugaro update` also re-renders an installed unit. 2026-12-25, the recommendation; extends D5301. **Amended 2026-12-31 (#7644):** for an operator who joined the project, it also installs a missing one. |
| D5307 | `--security` for a non-admin? | As today: the sweep prints for anyone who asks. `--security` changes no exit code; the audience does. 2026-12-25, the recommendation. |
| D5308 | Which admin problems does a non-admin see? | Every one that would make their run fail or be refused, under "ask an admin" (audience `runs`). `secret-rotation-age` is `everyone`: it can be the caller's own token (D5305). 2026-12-25, the recommendation. |
| D5309 | A non-admin's one-project login unit, rewritten to `run --all`? | Their `fugaro update` also writes `orchestrator_daemon: true` into that project's local config, or the project silently stops being served. 2026-12-25, the recommendation; amends D5306's "never writes the local config". |

### Resolutions

- The non-admin `update` path applies when the only flags set are among `--project`, `--config`, `--json`, `--verbose`. Any other flag, `--repo`, `--gcp-project` and `--region` (the second-machine join) included, behaves as today.
- It selects the project read-only, with the shared config as fallback (F5308). That selection feeds this path only.
- Order: the required-version stamp fence first, checked on the shared selection too (`refuseUpdateBelowTheStamp` alone passes a machine with no local config), then the role, then the plugin step and the installed unit, then stop: before the managed and agent-session refusals, with no retry offer. It writes nothing in the cloud, so it cannot reach a run in flight.
- Its line names the account, its role, and that the project was not updated: an owner signed in as a second account must not read it as an upgrade.
- The unit step only re-renders: with no unit on disk it writes nothing. It writes the local config only when it rewrites a one-project unit (`orchestrator run`, before 0.36.0): `orchestrator_daemon: true`, as the full update does (D5309). A step left for the person (a stale unit in an agent session) prints the step's own line and exits 1.
- A failed step exits 1; a skipped one prints its reason. The guard for a binary in a temporary directory (`leavesThisMachinesPluginAlone`) applies.
- A failed probe means unknown, so `role` is omitted from `--json`, as when the role is unread.
- An ID the table does not know is `everyone` at run time; the test stops it from shipping.

## Audience table

| Audience | Check IDs (an ID ending `*` is a prefix; anything else is exact) |
| --- | --- |
| everyone | `installation`, `sign-in`, `env-*`, `xdg-temp-dir`, `project-default`, `release`, `secrets`, `cli-version`, `cli-below-required`, `policy-newer-than-binary`, `plugin-*`, `repo-plugin-pin`, `repo-budget-mode`, `fugaro-yaml`, `repo-yaml-version`, `image-map-both-members`, `vision-coder`, `security-list-unused`, `gcp-project-line`, `shared-config`, `issues-pending`, `claude-accounts-stored`, `creds-broken`, `creds-unknown-state`, `orchestrator-unit`, `orchestrator-daemon`, `pause-overdue`, `secret-rotation-age`, `timeout-*` |
| runs | `billing-*`, `image-config-*`, `image-env-*`, `image-catalog*`, `catalog-*`, `shared-image-missing-*`, `repo-bound-jobs`, `job-token-grant*`, `launch-route*`, `credentials-service-deployed`, `creds-rules`, `bitbucket-*`, `account-in-bundle`, `claude-through-a-provider`, `review-signing-missing`, `workflow-secret-mount*`, `routing-bundle-source`, `batch-run-account-actas`, `github-app*`, `budget-mode`, `budget-stops`, `policy-rules-skew`, `policy-older-than-binary`, `policy-mode-off`, `policy-published`, `policy-vs-jobs`, `allow-list-*`, `orchestrator-breaker`, `pause-*`, `project-secret-stored`, `project-secret-optional`, `secret-scope*`, `dynamic-secret-name`, `bundle-bitbucket-token`, `batch-block`, `batch-apis`, `batch-opt-in`, `batch-link-grant`, `batch-budget-seal`, `batch-job-definition`, `batch-image-family`, `batch-network`, `batch-subnetwork`, `batch-job-image`, `batch-launcher-iam`, `batch-run-accounts`, `batch-run-account-roles`, `workspace-service`, `workspace-node`, `workspace-pool`, `workspace-route`, `workspace-firebase`, `routing-table` |
| admin | `terraform`, `iam-policy`, `runs-bucket-iam*`, `token-signers*`, `secret-readers-unexpected`, `credentials-service-deployers`, `security-list`, `project-secret-extra-accessors`, `shared-config-differs`, `provider-*`, `secrets-intake`, `batch-*`, `workspace-*`, `orchestrator-identity*`, `docker`, `orchestrator-state-size`, `default-service-accounts`, `managed-audit`, `run-index-incomplete`, `orphan-project-accounts`, `pools-legacy-open`, `review-signing-orphan`, `base-image`, `cosign`, `build-budget`, `shared-image-cap`, `shared-image-unread`, `spend-drift`, `policy-unknown-keys`, `project-layer*`, `layer-*`, `local-layer-file`, `locations`, `routing-*`, `reviews-due*`, `mobile-sync`, `mobile-access` |

An exact entry beats a prefix; among prefixes the longest wins. An unlisted ID is `everyone` and fails the test.

## Open tensions

None.

## UNVERIFIED

- U1. That a launcher may call `testIamPermissions` on the state bucket and gets an empty answer, not an error. The API needs no permission to call, but no live installation was probed. A live check by the owner settles it; an error reads as unknown, which is safe.
- U2. That every ID in the table is placed right. T2's test proves completeness, not judgement; its reviewer checks each against the check's own fix.
