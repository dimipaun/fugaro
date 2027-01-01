# GCP setup with `fugaro setup`

`fugaro setup` creates one dedicated Google Cloud project for Fugaro and manages it from then on: the enabled APIs, the runs bucket, the image registries, the service accounts and custom roles, log isolation, and each repository's jobs. It shows every Terraform plan and applies it only after you confirm.

## Prerequisites

- **A Google account.** None yet: <https://accounts.google.com/signup>.
- **Personal Google accounts work as they are.** An organization (Workspace) account may be blocked: you need permission to create projects and to link a billing account. If you cannot, ask your IT admin for **Project Creator** (`roles/resourcemanager.projectCreator` on the organization or folder) and **Billing Account User** (`roles/billing.user` on a billing account).
- **A billing account you can link to the new project.** <https://console.cloud.google.com/billing> shows yours. Billing is required: Cloud Run, Cloud Build, Artifact Registry and Secret Manager are not free.
- **Terraform 1.9 or newer, before 2.0** (`terraform version`), on your `PATH`: `fugaro setup` applies every plan through it. [Install](https://developer.hashicorp.com/terraform/install).
- **gcloud** (`gcloud version`), signed in with Application Default Credentials. Only an admin needs it: operators and viewers [run `fugaro login`](how-to/teammates.md). [Install](https://cloud.google.com/sdk/docs/install).

  ```bash
  gcloud auth application-default login
  ```

- **cosign** (`cosign version`), on your `PATH`, before you record a base image: `fugaro update --base` and `fugaro image refresh` pin the release base image only at the digest its cosign signature was verified for, and stop at the `images` stage without it (the stages after it wait for the next run). The Homebrew cask does not install it ([why](release.md#the-casks-quarantine-hook)). [Install](https://docs.sigstore.dev/cosign/installation/), or `brew install cosign`.

## Run it

```bash
fugaro setup
```

The one thing it needs from you is a name for the project: the GCP project ID (`fugaro-<name>`), the place it lives in — **US** (`us-east5`) or **EU** (`europe-west1`), whose region that is and where everything Fugaro creates is placed ([where an installation's data lives](../SECURITY.md#where-an-installations-data-lives)) — the name itself and whether to bake the project's repositories into the images their jobs run (yes, which makes them start faster) are each asked once with a suggestion that Enter takes. The project's **rigor mode** — how much review every run of it gets — is the one question with no suggestion: type `poc`, `startup`, `pro` (the built-in default, what a project that says nothing runs) or `critical`, and the run writes the answer into the repo settings and publishes it there and then. Each confirmation says what to type: the project ID to create the project, the billing account's ID to link it, the project's name to apply a plan. Fugaro creates the project; an ID that is already there and holds nothing of Fugaro's is adopted instead — used as if the run had created it — and one that holds anything of Fugaro's is refused.

**If billing cannot be linked it pauses**, rather than failing: the project and its Firebase exist, the run ends with one `gcloud billing projects link <id> --billing-account=<account-id>` block to forward to whoever administers billing, and rerunning the same `fugaro setup` resumes the project it created and asks the rigor mode again — the paused run asked it before it stopped, and the answer is written by the run that asks (a rerun that cannot ask — a pipe or `--json` — is refused with `--rigor <mode>`).

## Verify

```bash
fugaro doctor
```

It reads and changes nothing: the environment, Terraform, billing and the project's IAM, the local project config, a checkout's `fugaro.yaml` and the plugin wiring. Run it first whenever something looks off; it exits 1 with a one-line fix per failure.

## Next steps

Seven things an installation needs sooner or later, one page each:

- [Budgets](how-to/budgets.md) — the monthly billing alert, and the model budget's caps and kill switches.
- [Registry cleanup](how-to/registry-cleanup.md) — audit the dry run, then let Artifact Registry delete old image versions.
- [Offboarding a repository](how-to/offboarding.md) — lower the jobs' deletion protection, keep the secrets, destroy the rest.
- [Retiring a workflow or an account](how-to/retiring-a-workflow.md) — plain `fugaro update` on a managed project, else `--repo --retire`.
- [Teammates: no setup](how-to/teammates.md) — invite a person; they sign in with `fugaro login` and need no gcloud. [Phone access](how-to/phone-access.md) is one switch, off by default.
- [Cutting over to the orchestrator daemon](how-to/orchestrator-cutover.md) — `fugaro update` installs the login unit, and the switch hands orchestration back. [Merge rules](how-to/merge-rules.md) let it merge stalled pull requests.
- [Model A/B testing](how-to/model-ab-testing.md) — turn sampling on in the repo settings, and read the pairs `fugaro ab` reports.
- [Project skills](how-to/project-skills.md) and [graph refresh](how-to/graph-refresh.md) — one skill set every cloud run loads; a scheduled run that alone rewrites a generated file.

Keeping repositories out of a bulk enrolment: `exclude_repos` in the project file lists provider-qualified patterns (`github/acme/old-*`), or on Bitbucket a project as `bitbucket/<workspace>/<KEY>/*` (key in lower case; `fugaro update` rewrites the older `@<KEY>` form). `exclude_project_uuids` holds the UUID of each project entry, recorded by the first `fugaro project repos add` that enrols from a listing, so a renamed key stays excluded (until then an entry matches by key). Both are published with the project config. The allow-list takes `bitbucket/<workspace>/<KEY>/*` too; `fugaro doctor` names a project entry not yet pinned to its UUID, or whose key now names another project ([project entries](git-providers.md#one-workspace-or-project-token-for-many-repositories)).

<a id="not-an-owner"></a>

## If it fails

- **`Fugaro could not create the project <id>: your Google account is not allowed to create projects in your organization.`** Your organization restricts project creation. Your IT admin grants you Project Creator (`roles/resourcemanager.projectCreator`) on the organization or on a folder, and you rerun `fugaro setup --parent folders/<n>` (or `organizations/<n>`) if they name one.
- **The billing picker lists no account, or the link is refused.** Your account is missing **Billing Account User** (`roles/billing.user`) on the billing account the link needs. Forward the block `fugaro setup` printed: whoever administers billing runs the `gcloud billing projects link` line with their account's id (`gcloud billing accounts list` shows it), you run the rerun line after them.
- **`terraform` is missing, or outside 1.9 to 2.0.** Install a supported version and rerun.
- **`gcloud` is missing, or its credentials are not found.** Install it, then run `gcloud auth application-default login` in the environment that runs `fugaro` (a Windows `gcloud` and a WSL one write two different files: [windows-cli/wsl.md](windows-cli/wsl.md)).
- **`GOOGLE_IMPERSONATE_SERVICE_ACCOUNT is set`, or `GOOGLE_PROJECT`, `GOOGLE_CLOUD_PROJECT` or `CLOUDSDK_CORE_PROJECT` names another project.** Unset that variable and rerun: `unset <NAME>` in a POSIX shell, `Remove-Item Env:<NAME>` in PowerShell, `set <NAME>=` in `cmd.exe`.
