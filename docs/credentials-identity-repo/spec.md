# The run identity carries the repository, and the credentials service has no repository table

Owner: Dimi Paun

## Problem
The credentials service learns which repository a run belongs to through a table (slug to canonical repository, `credsvc.Config.Repos`) that Terraform renders into `FUGARO_JOB_ACCOUNTS` and the service reads once at start. The slug is a hash of the provider and repository, so the service cannot recover the name without the table. Every repository change needs an apply and a restart, a project with no enrolled repository cannot have the service or its key bundle (so `fugaro secrets set <entry>-api-key` fails on a first-time project), and a repository covered only by an `allow_repos` glob cannot be listed at all. The job-model spec already says the table goes: "the repository comes from the run identity" (`docs/job-model/spec.md`, "What goes"). Found during `/fugaro:setup` on project `sandbox` (fugaro 0.33.1).

## Proposal (to be reconciled against the code)
- The signed run identity carries the canonical repository (`github/owner/name`) as a claim, next to the slug. The service reads the repository from the verified identity; it never looks a slug up.
- At the ticket route the issuer already has the launcher's ask and judges its scope. It checks that the name hashes to the slug (`task.Slug`) and that `allow_repos` admits it (`projectpolicy.AdmitRepo`, which understands globs), then signs the name into the identity.
- The table, its Terraform input and the guards that refuse an empty one are removed. The service starts with nothing to bind and deploys for every installation, together with its key bundle container.
- Routes that name a repository in a request body, and routes with no run identity, check the name against `allow_repos` instead of the table.
- It is rolled out so that a run in flight at the upgrade, and an older CLI, keep working.

## Open questions for the owner
- With the table gone, the only ceiling on which repository names enter a signed identity is `allow_repos`, which can be `*`. Is that acceptable, and what check at the ticket route makes it safe?
- How do the routes that have no run identity (the person, build and orchestrator routes) and the workspace fence get their repository check?
- How long does the old path stay, given that an identity minted before the change carries no name and lives up to about seven days?
- Does this replace the dynamic-table plan in `docs/credentials-dynamic-repo-table` (not yet merged)?

## Out of scope
The Cloud Build `credential` step failure, and how provider routes are created.
