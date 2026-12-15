# project repos add: enrol a shared-job repository without its checkout, and stop writing repo_images and old-model jobs

## What happened

On 0.41.2, a Bitbucket project runs every repository on the profile jobs. Its `fugaro.yaml` names a layer profile and the `project:` anchor, and is already committed to the base branch. Enrolling a new repository:

1. **From a directory that is not its checkout,** `fugaro project repos add bitbucket/<ws>/<repo>` is refused: "this command enrols a repository from its own checkout … Run it from a checkout of <ws>/<repo>, or write the allow-list entry alone with `--allow-list-only`" (`internal/cli/project_enroll_converge.go:241`). `--allow-list-only` writes no `repos:` entry and no image mapping, so it is not an enrolment.
2. **From the checkout,** it works, and its step 6 says "enrolled <ws>/<repo> with no repository-level Terraform: it runs on the project's shared jobs, so this run planned and applied nothing of its own (D2312)". The reason the help gives for the checkout ("Step 6 converges the repository's own root, which is deployed from a checkout of it") does not apply.
3. **Side effects of the same run:**
   - It adds the repository to `repo_images` and publishes the policy. A project that had emptied that map (`repo_images: {}`) gets it back with one repository. Its catalog builds then fail at the `credential` step, because the build asks for the entry's Dockerfile source, which is now off the map (#5650).
   - Its installation apply creates 30 resources: four Cloud Run jobs named `fugaro-p-standard-<provider>[-<account>]-<hash>` (one with the Claude account's name in it), their service accounts and grants. The next `fugaro update` deletes all of them ("20 to delete" plus 4 jobs removed from state). The same 20 deletes appear at every update after a `repos add`.

## Expected

- **No checkout needed for a shared-job repository.** Read the workflows and base branch from `fugaro.yaml` at the repository's base branch on the remote, as `fugaro update` already reads every enrolled repository and as `run --repo` reads it through the credentials service. Need a checkout only when the anchor line is missing and must be written, or when the repository keeps its own root.
- **No `repo_images` write when the project does not use the map.** Launches read `workflow_images` (#5530). Write the workflow's `workflow_images` key instead, and leave an empty `repo_images` empty.
- **The enrolment's apply plans what `fugaro update` plans:** profile jobs per catalog entry, no provider/account-named jobs, nothing the next update deletes.


## Comment (paulkore)

Related: #5528 (enrolment never names the profile's `allow_repos` or the account's `allow_data_to`) and #5217 (closed; its comments note that a workspace pattern is refused in both lists).

Together these are the per-repository cost of onboarding. For a project of about 60 repositories, each one needs a commit of its `fugaro.yaml`, then `repos add` from its checkout (this issue), then a third and fourth list entry by name (#5528 and #5217), then a `workflow_images` line (#5530), then the fix-ups after `update`. With patterns accepted in both lists and `repos add` working without a checkout or side effects, onboarding a repository becomes "commit `fugaro.yaml`, run `fugaro update`".

