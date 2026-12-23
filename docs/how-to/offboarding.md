# Offboarding a repository

Offboarding is taking one repository's cloud resources and its records out of an installation. **There is no offboarding command.** Un-enrolling it is one command; the rest is an outline run by hand, outside Fugaro's guard — and `PrepareWorkdir` overwrites hand edits the next time `fugaro update` runs. To retire a whole project instead, its owner runs [`fugaro project destroy`](#retiring-the-whole-project).

Every resource that could lose data is protected on purpose: jobs by `deletion_protection`, and secrets and the runs bucket by `prevent_destroy`, so a destroy plan fails at plan time until you edit the module. The hand steps below have not been exercised live.

## 1. Un-enrol it (**per installation**)

```bash
fugaro project repos rm <provider>/owner/name
```

It takes away the allow-list entry, this machine's `repos:` and `repo_images:` entries and the repository's Cloud Run and Cloud Scheduler jobs — the jobs through the retirement's own label-checked API delete, the one `fugaro update` uses. It keeps the repository's Terraform state and the repository root's own IAM members, and says so: those are what steps 2 and 3 take away.

**Do not apply the repository's root after this.** Its `fugaro.yaml` still declares its workflow jobs, its check job and its daily check schedule, so an apply of that root **recreates all of them**. Step 3 destroys them again.

## 2. Keep the secrets (**per repository**)

They hold values Terraform never saw, and `prevent_destroy` refuses to destroy them. Take them out of the repository's state, so Terraform forgets them and leaves them and their values in Secret Manager: `terraform state rm '<address>'`, run by hand in the repository's working directory, outside Fugaro's guard. **Fugaro never deletes a secret or a secret version:** `gcloud secrets delete <name>` removes one if you want it gone.

## 3. Destroy the rest, by hand

Nothing checks the plan for you: read it line by line. The registry, its images, the repository root's service accounts and IAM members, and any job an apply recreated go with it. The runs bucket keeps the repository's `runs/`, `cache/` and `builds/` objects until their lifecycle rules delete them (`builds/` never expires: delete it by hand), and the repository's state object in the installation's state bucket is what you remove last.

## The shared config

**Per installation.** The repository stays in the published shared config until you edit `fugaro/config.yaml` in the runs bucket by hand — a later `fugaro update --publish-config` merges, so it does not remove it. `fugaro project repos rm` removes this machine's entries and the published admission, and says which of them it left.

## A managed project

Removing the `fugaro_managed` label takes the project out of managed mode, but it does not take the managed deployer's fence out of the installation, and `fugaro update --forget` is refused for a fenced installation. [managed-projects/spec.md](../managed-projects/spec.md) §10.1 and §10.2 say what removing the label and rolling back do and do not undo.

## Retiring the whole project

**Per installation.** `fugaro project destroy --project <name>`, run by the owner at their own terminal, on the machine holding the project's config file. It prints what goes, asks you to type the Firebase project's ID, and refuses a coding agent's session, a workspace owner or member, runs in flight and a held update lease.

- **A project `setup --create-project` made** is deleted whole, restorable for 30 days.
- **A project Fugaro was installed into** loses what Fugaro made, with no restore: the Terraform resources, the buckets and state buckets, the secrets Fugaro created, and Fugaro's data in the Realtime Database and Firestore. It leaves everything else, including the databases and people's role grants, and names only what it takes out of Terraform and secrets that look like Fugaro's.

A separate Firebase project is never deleted. Revoke at the host the git credentials it names. If it fails partway, run it again.
