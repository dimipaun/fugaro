# Spec: who may start a profile job

Owner: Dimi Paun. Date: 2026-12-20. From the owner's answer "Spec it" to a finding of the 0.44.0 doctor fixes (PR #6058's security reviews).

## Problem
No Terraform grants anyone the right to start a profile job (`run.jobs.run`, `run.jobs.runWithOverrides` on the Cloud Run jobs `modules/profilejob` makes). The grant lived in `modules/project` and went with it (#5670, 2026-12-15); the job model never said where it moved. A launcher who is not a project owner, and the orchestrator's account `fugaro-orch`, cannot start a run. The owner does not notice: `roles/owner` covers it. Doctor tells the owner to grant the orchestrator's row by hand with `gcloud`, which breaks "`fugaro update` is the whole upgrade".

## Requirements
L1. Every launcher on the project's roster, and the orchestrator's account, may start every profile job, and nothing else: not the coordinator, history, reaper, catalog-check, licence, reports or managed-deployer jobs, which run as other accounts.
L2. `fugaro update` applies it, with no other step; an installation at the previous release converges; it is safe while runs are in flight.
L3. Adding or removing a profile, a catalog entry or a credential is no IAM change; the grant does not scale with jobs.
L4. Doctor checks it: a launcher or the orchestrator that cannot start the profile jobs is a warning, and the fix is `fugaro update`.
L5. The stale texts that say the grant comes from the repository module are corrected.

## Bugs seen
G1. `fugaroLauncher` lacks `run.jobs.run`; `fugaroJobRunner` is bound only on the coordinator and history jobs.
G2. Doctor's `launcher-jobs` reports "a launcher can start 0 of them" as info, and its fix says the launcher role carries `run.jobs.run`.
G3. Doctor's `orchestrator-identity` asks for a `gcloud run jobs add-iam-policy-binding` by hand.
