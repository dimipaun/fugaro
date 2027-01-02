# Cloud Batch: who launches, and as which account

**Status: option C chosen by the owner, 2027-01-01.** For #7807. Nothing is built yet beyond #7801.

## Problem

Every Cloud Batch launch is refused before a job is created:

1. No account is recorded for the job (`batch.Options.JobAccounts` is never filled).
2. The compute root does not cover `fugaro-profile-job`, the account every job now runs as.
3. The VM gets almost no environment (`batch.Options.JobEnv` is never filled).
4. The VM runs the `batch:` block's one image, not the repository's catalog image.

Points 1 and 2 need a decision: who creates the Batch job, and which account does its VM run as?

## Options

| | A. Shared account | B. Batch account, launcher creates | C. Batch account, service creates |
| --- | --- | --- | --- |
| VM runs as | `fugaro-profile-job` | new `fugaro-batch-job` | new `fugaro-batch-job` |
| Job is created by | the launcher | the launcher | the credentials service |
| Launchers may act as | the account of every repository's runs | the Batch account only | no run account |
| Launcher picks image and command | yes | yes | no |
| Cloud Run claims | **weakened** | unchanged | unchanged |
| Work | least | a little more | most |

**A breaks a Cloud Run protection.** A Cloud Run ticket is claimed on the account alone. A launcher who
can run a VM as that account can read another run's ticket off its execution and claim it first.

**B protects Cloud Run,** but a launcher can still start its own image on Batch and receive a run's
identity in it. On Cloud Run, launchers lost that in 0.45.0 (D4601).

## Chosen: C

Batch launches go through `POST /v1/launch`, as Cloud Run launches do. This reverses O3 of
[job-launch-grant](../job-launch-grant/reconciliation.md), which left Batch out because the service would need
to act as the shared account. With a separate Batch account it does not. It also replaces D3105, which let
launchers act as the shared job accounts.

**The launch**

1. The CLI sends the launch request it sends today, plus two fields: the backend, and whether Docker is needed.
2. The service makes its existing checks, and refuses Batch where the published opt-in is absent or withdrawn.
3. It reads the deployed Cloud Run job once and takes its environment and image. This closes points 3 and 4.
4. It writes the run's record with the Batch job's name, creates the job, then records the job's ID.
5. The VM claims its identity through the link #7801 builds. That check does not change.

If step 4 creates the job but cannot record its ID, the service deletes the job. If the create's outcome is
unknown, the answer is `unknown`, as on Cloud Run, and the run cannot claim without a recorded ID.

**Grants, only on an opted-in installation.** The job read is in the installation root, the rest in the compute root.

| Who | Gains | Loses |
| --- | --- | --- |
| `fugaro-batch-job` (new) | Batch reporter, log writer, reader on the image registries, invoker on the credentials service | |
| Credentials service | create, read and delete Batch jobs; act as `fugaro-batch-job`; read each job-shape Cloud Run job | |
| Launchers | read, list and delete Batch jobs, for `watch` and `cancel` | Batch Job Editor; acting as any run account |
| `fugaro-profile-job` | nothing | |

One fixed account replaces the list of run accounts. The list can no longer be empty, which closes point 2,
and nothing grows with repositories, people or secrets.

**The Batch job grants cover every Batch job in the project** (owner, 2027-01-01). A condition on the job's name
would not narrow them: Google does not list Batch among the services whose resource names IAM can read, and a
condition on a name it cannot read never grants. So launchers can also read and delete Batch jobs that are not
Fugaro's. They can create none.

**In the service:** `fugaro-batch-job` is admitted only for a record that names a Batch job, and
`fugaro-profile-job` only for one that does not. The ticket route then refuses an ask that names a job, and the
CLI's own Batch create and registration code is deleted.

## What it costs

- A compromised credentials service could also start VMs with any image, as `fugaro-batch-job`. Today it can
  start only the deployed Cloud Run jobs.
- Code on the VM can use that account's token: write project logs, read the image registries, report Batch task
  state. It gets no secret and no bucket access from it.
- A catalog image that is not on the preloaded boot disk is pulled at start, so those runs start slower.

## Upgrade

`fugaro update` applies all of it. No Batch run can start today, so there is none in flight to protect. An
installation that has not opted in plans no new grant. A CLI ahead of the update is refused, naming `fugaro update`.

## Pull requests

1. #7801: review and keep. Do not merge it alone.
2. Terraform: the account and the grants above.
3. Service: the Batch start behind the launch route, and the two-account rule.
4. CLI: send Batch launches to the route; delete the direct path; make `apply` and `setup` read the published opt-in.
5. Docs: `SECURITY.md`'s Batch section, `docs/status.md`, the release note.

They merge together, through one integration branch.

## To prove on a live project (Check 831)

- `cancel` works with the reduced launcher role.
- One Docker run finishes with a pull request, and its catalog image is pulled.

## Not included

Artifact-producing runs stay refused on Batch. Streaming images and spot VMs are not considered.
