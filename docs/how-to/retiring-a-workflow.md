# Retiring a workflow or an account

Retiring is removing something from `fugaro.yaml` — a workflow, a named Claude account, a secret no job mounts any more — and letting the plan delete what it declared.

**Per installation, one `fugaro update` does it, and it is the whole command.** It runs once for the project and covers every enrolled repository, so a removal in one repository's `fugaro.yaml` is carried out by the same run that converges the installation and every other repository: no repository flag, no second subcommand. What it does, in the order the design fixes ([config-transitions/spec.md](../config-transitions/spec.md)):

1. **Read the retirement set** — the protected addresses the state still holds, and the labelled jobs and containers no apply can reach — and print one summary line: how many addresses the change retires, how many go away, how many are kept, and the log holding the rest.
2. **Remove the protected addresses from Terraform's state**, with `terraform state rm` — a secret container, a job whose variant has left the configuration. This destroys nothing in GCP, and it runs before the plan because no plan can be made until it has.
3. **Plan, print the plan's own counts and its full delete list, and confirm again.** The project's name is typed at a real terminal, twice over the command.
4. **Apply, then delete the orphaned Cloud Run jobs through the Cloud Run API** — only jobs carrying this repository's own labels, of a variant the configuration no longer builds. A job that is not ours, or another variant's, is refused, with the `gcloud run jobs delete` command to run by hand.
5. **Take apart the repository's own root** where the release behind left one: its jobs, its Scheduler entries, its service accounts and the IAM grants the configuration no longer produces go, and its secret containers leave the state and stay in Secret Manager (D3421). A job with a run in flight is retired by a later update (F38).

**A run that cannot put a typed confirmation to a person retires nothing** — `--yes`, `--json`, a pipe and a coding agent's session print one line and leave it to the next update at a terminal.

**A managed project delivers itself**, so its step takes no typed confirmation and the run is the whole of it ([managed-projects/spec.md](../managed-projects/spec.md)).

Only the **derived** resources are retired that way: the IAM grants, the service accounts, the Cloud Run jobs and the Scheduler entries of a workflow, account or variant the configuration no longer produces. A set holding **one** address that is not one of those — a bucket or an object, a secret container, an Artifact Registry repository, a database, a log bucket, the installation's own resources, or a type this CLI has no decision about — stops, names that address and the reason it stopped, and waits for the next update.

## By hand, if you prefer

The retirement is the same whether the run or you makes it. Take each protected address out of the state with `terraform state rm '<address>'`, run by hand in the repository's working directory, outside Fugaro's guard; merge the `fugaro.yaml` change; then run `fugaro update`. Do **not** hand-write a `removed { from = … lifecycle { destroy = false } }` block into the working directory: `PrepareWorkdir` wipes and rewrites that directory, so the file does not survive to the plan it was meant for.

A binary older than 0.7.5 has no retirement at all: take the addresses out of the state by hand as above.

**Fugaro never deletes a secret or a secret version.** A container a retirement releases is taken out of Terraform's state and stays in Secret Manager with its value: nothing in the flow calls `secrets delete`, `versions delete` or `versions destroy`, and `gcloud secrets delete <name>` is what removes one if you want it gone. A live, correctly-labelled container is adopted back into the plan and printed as a `note:` line rather than retired.

Turning every workflow's `check: off` instead of removing it is the same transition, smaller: the plan deletes the repository's check job, its Scheduler job and the scheduler's invoker grant.

A managed project has no `fugaro update --forget` ([managed-projects/spec.md](../managed-projects/spec.md) §10.2). Design of record: [config-transitions/spec.md](../config-transitions/spec.md).
