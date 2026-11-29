# The spec: a job is a profile and an image, nothing else

**Status: the owner's spec, settled in conversation on 2026-11-29. Reconciliation and plan follow.**

## Why

A run lands on a Cloud Run job today through four or five axes nobody can explain in one breath:
per-repository jobs `fugaro-<slug>-<workflow>`, and shared jobs
`fugaro-p-<profile>-<provider>-<account>`, each with a `-review` twin hidden in the account segment.
The profile carries secrets, `allow_repos`, a forge and Claude accounts. Every axis exists because a
job *holds* something: a mounted secret, an App key, a Claude token, a service account that is the
repository's boundary. Once nothing is mounted and the credentials service decides every access per
run, none of those axes has a reason to exist.

## The model

1. **A profile is CPU and memory.** Nothing else: no secrets, no `allow_repos`, no provider, no
   `claude_accounts`, no `timeout_class`.
2. **A job is (profile, catalog entry).** Its name is `fugaro-p-<profile>-<entry>`, for example
   `fugaro-p-standard-go`, truncated and hashed as names are today. Repositories on the same entry
   share the job. The job carries no forge, no account, no repository, no secret mount, no timeout
   and no review variant.
3. **Images come only from the project's image catalog.** A workflow picks one with `image_name` or
   `needs`. `image:` and `dockerfile:` leave `fugaro.yaml`. Rebuilding an entry updates its jobs'
   image in place; the job name never changes.
4. **The run identity is the only boundary.** The launcher's ticket (launcher-does-not-mint) names
   the repository, its forge, the Claude account and whether the run codes or reviews. Against that
   identity, and nothing the job holds, the credentials service hands out:
   - git tokens for the run's repository on its forge, read-only for a review;
   - model access (model-credentials-routing);
   - workflow secrets (secrets-brokering);
   - runs-bucket access cut down to the run's repository prefix.
   A run on the "wrong" job gets the wrong toolchain and nothing else.
5. **One service account for every job,** holding no secret grant and no bucket grant beyond what a
   run needs before it holds its identity.
6. **The timeout is the run's.** The launcher sets Cloud Run's task timeout per execution from the
   workflow's `timeouts.total` plus the existing slack.
7. **A review is a run, not a job.** It launches on an ordinary profile job; its identity says
   `review` and the service gives it read-only tokens.

## What goes

- Per-repository jobs, their service accounts, build service accounts, registries and `fugarochk-`
  check jobs; Cloud Build per repository.
- The provider and account segments of shared job names, and the review twins.
- The service's job-account-to-repository table: the repository comes from the run identity.
- Profile keys `secrets`, `allow_repos`, `provider`, `claude_accounts`, `timeout_class`.
- Workflow keys `image:` and `dockerfile:`.

## Migration

`fugaro update` is the whole upgrade, and it is safe with runs in flight:

- deploys one job per (profile, catalog entry) in use, and retires every per-repository job,
  per-account job and review twin, naming each retirement in its in-flight line (a retirement
  deletes the job with the executions on it);
- removes the retired profile keys from the published policy in place;
- for a workflow with its own `dockerfile:` or `image:`, adds a catalog entry named after the
  repository built from it, and points the workflow at it with `image_name` — offered as a diff to
  `fugaro.yaml`, never a prompt;
- converges an installation at the previous release, with a test.

## Relation to other plans

- **Takes over** the job-naming part of model-credentials-routing X6, X7 and X9: jobs are renamed
  once, here. That plan keeps everything else.
- **Builds on** launcher-does-not-mint (the run identity), secrets-brokering (secrets fetched, not
  mounted), model-credentials-routing (model access through the service), project-image-catalog and
  cloud-senior-review (the read-only review token, now issued by run identity instead of by job).

## Non-goals

- The Cloud Batch backend's job model.
- Changing what a catalog entry is or how it is built.
- Any new prompt or confirmation: Fugaro asks for nothing.
