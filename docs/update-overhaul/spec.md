# Fugaro Update Overhaul Spec

## Goal

Make `fugaro update` a single, fast, hands-off, project-level command. A second run with nothing changed must be close to a no-op. Image rebuilds should be rare.

## Problems today

- A full update on a new upgrade takes close to 15 minutes, partly because of image builds.
- A second run, which should be idempotent, still takes many minutes and needlessly restarts or redeploys components such as the credential service.
- Updating a project with several repos is manual: one `fugaro update --repo` per repo, then one `fugaro image build` per image.
- Per-repo updates take a global lock, so they cannot run in parallel.
- Image rebuilds take about 9 to 10 minutes each and cost money, even when the only change is the Fugaro version inside the image.

## Requirement 1: Idempotent, skip-if-unchanged updates

- Every update step must first compare desired state with deployed state and skip itself when they match.
- Use concrete fingerprints: image digests, a hash of each service's rendered config and environment, and Terraform plan output (skip apply when the plan is empty).
- Never restart or redeploy a service, including the credential service, unless its image digest or config hash changed.
- Log each step as changed, skipped, or failed, with the reason, so a no-op run is easy to verify.
- Acceptance: running `fugaro update` twice in a row, the second run finishes in well under a minute and redeploys nothing.

## Requirement 2: One project-level update

- `fugaro update` with no flags updates the whole project: shared infrastructure, every repo in the project, and every image that needs rebuilding.
- `--repo` is kept temporarily as a hidden, deprecated escape hatch for when a full update fails. It updates only that repo's part and never runs project-level Terraform. The primary recovery path is rerunning the full update, which resumes cheaply because completed steps are skipped. Remove the flag once it has gone unused for a few releases, as the Ground Rules Spec intends.
- Fugaro keeps its own private shallow checkouts of each project repo, so it does not depend on the user's local working copies. Checkouts are refreshed with a shallow fetch of the configured branch.
- Access to repos uses the existing credential service path; no new secret handling.

## Requirement 3: Parallelism and locking

- Replace the single global lock with fine-grained locks: one for shared project infrastructure, one per repo, one per image.
- Independent work runs in parallel. Image builds that are needed should be kicked off as early as possible, in parallel with the rest of the update.
- Report progress per task so the user can see what is running.

## Requirement 4: Avoid image rebuilds

- Separate what an image contains into two parts: the repo toolchain and dependencies, and the Fugaro runtime.
- Rebuild an image only when its toolchain or dependency inputs change (for example the Dockerfile, lockfiles, or declared tool versions). Track this with an input hash stored as an image label.
- A change to the Fugaro version alone must not trigger a rebuild.
- At job start, Fugaro inside the image checks its own version and, if older than the project's target, performs a quick self-update (a few seconds) before running the task.
- Enforce a minimum supported version: if the in-image Fugaro is too old to self-update safely, flag the image for a rebuild instead.
- `fugaro image build --force` remains for manual rebuilds.

## Design principle: keep concepts orthogonal

- Jobs, credentials, models, repos and images are independent concepts. Do not encode one in another's identity.
- Credentials belong to model access and are resolved at run time. They must never be part of a job definition or job name.
- No infrastructure may scale with the number of secrets, users, or credentials. Adding or removing a secret must never require Terraform changes or cloud redeploys.
- Reviewers should flag any change that couples these concepts.

## Requirement 5: Secrets audit — credential service as sole manager

The credential service should be the single path to all privileged information in Fugaro. Migrating Git (GitHub, Bitbucket), Claude OAuth and API keys from Terraform-mounted environment variables to dynamic delivery is nearly complete; this audit covers everything else.

- Audit the whole codebase (CLI, jobs, console, mobile app, coordinator, MCP server, portal) for anything that reads, stores or passes secret-like material outside the credential service.
- Suspected candidates: license keys and license signing material, mobile app pairing secrets and signed assertions, and any remaining tokens, webhooks or signing keys.
- Also flag any leftover Secret Manager access, secrets mounted as environment variables, or secrets in Terraform, config files, Firestore/RTDB, logs or images.
- For each finding, produce: what it is, where it lives today, who reads it, and a recommendation to move it under the credential service or keep it separate.
- Decision rule: move it under the credential service unless there is a clear reason not to. When in doubt (roughly fifty-fifty), move it, for one simple access model.
- Valid reasons to keep something separate must be stated explicitly, for example a bootstrap dependency (needed before the credential service can be reached) or material that is public by design.
- Deliverable: an audit report with the findings table and recommendations, for Dimi to review before any migration work starts.

## Acceptance criteria

- One command updates a multi-repo project end to end with no manual follow-up.
- A repeat run with no changes redeploys nothing and completes in under a minute.
- A Fugaro-version-only upgrade triggers zero image rebuilds; jobs self-update at start.
- Updates for different repos can run concurrently without lock conflicts.
