# Fixes after 0.45.1: new-project bring-up and three refusals

Owner: Dimi Paun. Written 2026-12-21 from the owner's words: "create spec for issues 6108 6110 6112 6114 6116 6118 6119 6121 6143 6147". #6116 and #6121 are already specced and approved (`docs/catalog-build-converge-cycle/`, `docs/person-identity-header/`) and are not repeated here. The other eight issues follow as filed, unchanged.

## #6108: setup: a failed first installation apply can never be resumed (new-machine path refuses the paused config)

**Blocks bringing up a new project; workaround below.**

## What happened

`fugaro setup --create-project` on a new project (0.43.0; the same code is in 0.44.0):

1. A run paused at billing, writing the local project config with `setup_pending: billing`.
2. Once billing was linked, the next run applied the installation root and failed partway (an API-enable race, see #5915): Terraform state now exists in the state bucket, about 40 resources were created.
3. Every rerun since then stops at once:
   ```
   ✖ installation
   Error: <local project config> already exists: a new machine's run writes only a new local config and never overwrites one; use fugaro update --config-only to update it
   Failed in 4.1s. Rerun fugaro setup to resume at installation.
   ```
   and each rerun asks the wizard's questions (rigor mode, monthly budget) again.

## Why

- `firstRun()` (`internal/cli/setup.go`) is true while the config carries `setup_pending`, and only a completed installation clears it (`next.SetupPending = ""` in `internal/cli/init.go`), so a failed apply leaves every rerun a first run, with the wizard's questions.
- On a first run the installation stage (`internal/cli/init_stages.go`) asks `installationExists`; the partial state answers yes, so it takes `newMachineConfig` (`internal/cli/init_new_machine.go`), the path for an installation another machine made.
- `newMachineConfig` refuses because the config file exists. Its own comment says the one run that reaches it is "the creator's own resume", which always has a config file. And if it did not refuse, it applies nothing, so a half-applied installation would never be finished.

The message's "Rerun fugaro setup to resume at installation" therefore never resumes.

## Workaround

Delete the `setup_pending:` line from the local config by hand, then rerun with `--operator user:<you> --admin user:<you>` (a non-first run does not default them, and the plan would otherwise remove the bindings the first apply made).

## Expected

A rerun after a failed first apply resumes it: a config that carries `setup_pending` and an installation state written by this project's own creation (the `fugaro_created` label, the same runs bucket) plans and applies the installation as a first run would, with the same default members, and asks no wizard question it already has an answer for.



### Comment (paulkore)

One more consequence of the failed first apply: the project was left **not managed**. `--create-project` writes `fugaro/managed.json` and the `fugaro_managed=true` label only at the end of a successful first run, so after the workaround above (deleting `setup_pending`) the rerun refused:

```
fugaro: nothing was written: this command changes a managed project: <gcp-project> is not managed (GCP project <gcp-project> carries no fugaro_managed label, ...)
```

The project carried `fugaro_created=true` and its runs bucket held `fugaro/project.json`, so Fugaro could tell it had created the project. `fugaro managed flag <gcp-project>` at the owner's terminal fixed it, and the setup then completed.

Expected, as part of the resume fix: the managed marks of a project setup itself created are written before (or independently of) the installation apply, so a failed apply does not leave a created project unmanaged.



## #6110: setup: a new project fails at policy because its empty budget.mode never matches the published observe

## What happened

`fugaro setup --create-project` on a new project (0.43.0) applied the installation and the Firebase backend, then stopped at `policy`:

```
✖ policy
Error: the published policy was written but still does not carry what the local config states (budget.mode)
– 13 steps not run (they need policy)
Failed in 321.0s. Rerun fugaro setup to resume at policy.
```

## Why

- Setup wrote the new local config with an empty mode: `budget: { mode: "" }`.
- The published node holds `budget.mode: observe` (a published budget block cannot omit its mode, `internal/projectpolicy/policy.go`).
- The read-back after the publish (`internal/cli/init_policy_migrate.go`, `policyConfigDrift`) compares `publishedMode(lc.Budget.Mode)` (`""`) with the node's `observe` (`internal/cli/init_policy_publish.go`) and reports drift, so every rerun publishes again and fails the same way.

## Workaround

Set `budget.mode: observe` in the local project config, then rerun setup.

## Expected

The comparison treats an empty local mode as the mode it publishes (or setup writes `observe` into a new config), so a fresh project's first publish converges.



## #6112: the "not managed" refusal is ~600 characters; one line with the fix

The refusal a command meets on a project that is not managed (`internal/cli/managed_require.go`, with the reason from `internal/infra/managed/read.go`) is about 600 characters on one line:

```
fugaro: nothing was written: this command changes a managed project: <gcp-project> is not managed (GCP project <gcp-project> carries no fugaro_managed label, so <name> is not managed: a managed project carries both marks, the creation fact in its runs bucket and the label on the project itself, and a project that has the fact without the label is marked again by hand, on the account that owns it (docs/managed-projects/spec.md)), and no flag of this command turns an installation that is not managed into one: the command that flags an existing project managed is `fugaro managed flag`, run by its owner at their own terminal (D1541)
```

It names a decision number and a spec path, says "not managed" three times, and buries the fix at the end. CLAUDE.md treats a refusal over about 140 characters as a defect; this one is in `internal/cli/testdata/laconic_allowlist.txt`.

Suggested:

```
fugaro: <gcp-project> is not managed (no fugaro_managed label): run fugaro managed flag <gcp-project> at your own terminal
```

with the two-marks explanation left to the log, `--json` and the doc.



## #6114: installation root: profile_job service account races the IAM API enable on a new project

On a brand-new project (`fugaro setup --create-project`, 0.43.0), the first installation apply failed partway:

```
Error: Error creating service account: googleapi: Error 403: Identity and Access Management (IAM) API has not been used in project <new-id> before or it is disabled.
  with google_service_account.profile_job,
  on main.tf line 108, in resource "google_service_account" "profile_job":
```

The same apply enables `iam.googleapis.com` (`module.installation.google_project_service.this["iam.googleapis.com"]`), but `google_service_account.profile_job` in `deploy/terraform/gcp/roots/installation/main.tf` has no `depends_on` on the module's service enablement, so Terraform created it in parallel with, or before, the enable taking effect. The API was on a minute later; about 40 resources had been created, and the failed apply is what left the project in the state #6108 describes.

Expected: every resource in the root that calls an API the installation module enables depends on that enablement (or on the module), so a new project's first apply does not race it.



## #6118: new project: secrets set fails with state_unavailable because setup never writes the intake admin list

On a project fresh from `fugaro setup --create-project` (0.43.0), storing a project-shared secret fails:

```
$ fugaro secrets set <name> --project <project>
Paste the value for <name> (input hidden), then press Enter:
received 15 characters
✖ Storing <name> (13s)
Error: the installation's intake refused this call (state_unavailable, 503): the intake could not read the state it must read to answer this call
```

The intake's audit line for the call says `"op": "create", "scope": "shared", "status": "state_unavailable"`.

## Why

- A shared create goes through `adminOnly` → `isAdmin` (`internal/intake/handlers.go`), which reads the derived admin list `admin/intake-admins.json` from the runs bucket (`BucketAdminList`, `access.PathAdminList`).
- That object is written only by `fugaro update` (`internal/cli/update.go`). Setup does not write it, so a new project has none: the pilot project's bucket holds `admin/intake-admins.json`, the new one's holds no `admin/` at all.
- The read error falls through to the intake's catch-all, `state_unavailable`, whose message names neither the object nor the fix.

Here it was worse because every `update` after setup failed on another bug (#6116), so the list could not be written by any route.

## Expected

- `setup` writes the derived admin list as part of the step that creates the intake (the same write `update` does), so a new project's first `secrets set` works.
- A missing admin list is its own refusal, naming the object and the fix in one line, for example: `the intake's admin list (gs://<bucket>/admin/intake-admins.json) is missing: run fugaro update`.



## #6119: new managed project: every update refused by the managed gate because setup never records image_source

**Blocks bringing up a new project; workaround below.**

On a managed project created by `fugaro setup --create-project` (0.43.0), every later `fugaro update` stops at `installation`:

```
✖ installation: the managed gate did not admit this step: ... refused by
cover: module.installation.google_cloud_run_v2_service.credentials[0] — runs the image
"<region>-docker.pkg.dev/<gcp-project>/fugaro-ghcr/dimipaun/fugaro-credentials:0.43.0@sha256:<digest>",
which is not this installation's released pin read back through the pull-through repository
(<region>-docker.pkg.dev/<gcp-project>/fugaro-ghcr//fugaro-<kind>:<version>@sha256:<digest>): ...
```

and the same for `intake[0]` and `orchestrator[0]`. Note the empty owner in the expected path (`fugaro-ghcr//fugaro-<kind>`).

## Why

- The gate's owner is `baseOwner(lc)` (`internal/cli/init_images.go`), the part of the local config's `image_source` after the host.
- Setup copied the images (`✔ images images copied and verified by digest`) and deployed the three services on `fugaro-ghcr/dimipaun/...`, but wrote no `image_source` (and no `base_images.base`) into the new local config. A project set up the older way carries `image_source: ghcr.io/dimipaun`.
- With no owner, no image can match the gate's pin, so the managed gate refuses every update that plans one of the three services, which is every update.

## Workaround

Add `image_source: ghcr.io/dimipaun` (the source the images were copied from) to the local project config, then rerun `fugaro update`.

## Expected

- Setup records `image_source` (and the base pin) in the new config in the same step that copies the images, so the gate's owner is the one the services run.
- A config with no `image_source` makes the gate's refusal say that, in one line with the fix, rather than an expected path with an empty owner.



## #6143: orchestrator_enabled has no writer: settings set points at fugaro project, which has no command for it

The published policy's `orchestrator_enabled` switch ("a written false hands orchestration back to the person and their agent") cannot be written by any command in 0.44.0.

```
$ fugaro settings set orchestrator_enabled false --layer project --project <name>
fugaro: orchestrator_enabled is written by fugaro project, not by the generic path: settings set writes no route, price, rigor mode, floor, account, job profile, credential, clone URL, image map, binary admission or workspace key
```

No `fugaro project` subcommand writes it either (`binaries`, `clone-url`, `lease`, `policy`, `profile`, `repos`, `routing`, `show`, `sync`). In the source, the only code that touches the field is `project policy publish` copying the node's existing value forward (`internal/cli/project_cmd.go`, `pol.OrchestratorEnabled = old.OrchestratorEnabled`); `fugaro settings orchestrator_enabled` only reads it (`internal/cli/settings_cloud.go`).

So an owner who wants a project's orchestrator off — for example a project being retired, whose scheduled tick keeps running — has no supported way to say so. Clearing the local `orchestrator_daemon` only takes it off this machine's daemon; the cloud tick still reads the switch as `true`.

## Expected

One owner command sets and clears it, and the `settings set` refusal names that command, for example:

```
fugaro project orchestrator off --project <name>
fugaro project orchestrator on --project <name>
```

or `settings set orchestrator_enabled false --layer project` accepted as the write.



## #6147: run --context <repo>@<ref>: refused on every private Bitbucket repository (the pin is read anonymously)

**Blocks `--context <repo>@<ref>` on every private Bitbucket repository; workaround below.**

```
$ fugaro run --repo acme/caller --context acme/upstream@feature-x --task-file brief.md
✖ launch
Error: --context acme/upstream@feature-x: could not read the refs of acme/upstream: a private Bitbucket repository takes no @ref
```

To pin a context ref at launch, `resolveContextRef` (`internal/cli/context_ref.go`) runs an anonymous `git ls-remote` on `repourl.CloneURL(kind, repo, "")` (`https://bitbucket.org/<owner>/<name>.git`). The launcher holds no Bitbucket credential, so on a private repository the read fails, and the code turns that into the refusal above. The run itself reads its context through the credentials service at the pinned commit, so only the launch-time pin is broken. Without `@ref` the run gets the default branch, which defeats the use case (#5523: build and test against another repository's **unmerged** branch).

## Expected

Resolve the ref the way the run reads the repository: through the credentials service's person proxy (`GET /2.0/repositories/<owner>/<name>/refs/branches/<ref>`, then `/refs/tags/<ref>`), which already admits the repository for the launcher.

## Workaround (local patch)

When the anonymous read fails on Bitbucket, retry `git ls-remote` over SSH with the launcher's own key (`git@ssh.bitbucket.org:<owner>/<name>.git`). That works for anyone with a Bitbucket SSH key, but it is not a fix: a launcher without one, or a machine with no SSH access, still cannot pin.


