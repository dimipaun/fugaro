# Spec: nothing is called a "profile"

Issue: [#7349](https://github.com/dimipaun/fugaro/issues/7349). Code claims are checked against `main` at `7b5e21317c`.

## Why

"Profile" names two unrelated things: a repository's workflow template, and a job's CPU and memory. Two files of one project each have a top-level `profiles:` holding different things. People on one team talked past each other over it, and our own setup skill has the wrong one (`plugin/skills/setup/reference/discovery.md`, "Machine size", says the job profile is a repo-settings setting).

## Goal

One word per thing, everywhere a person or an agent reads it:

- **template**: the named set of commands, image, cache, secrets and timeouts a workflow starts from.
- **job shape**: the named CPU and memory a job runs with.

## Decided by the owner (2026-12-29)

1. The rename covers everything the issue lists, the published policy included.
2. No backward compatibility: no release reads both names, and no file gets a compatibility version. `fugaro update` is forced.
3. The job half is `job_shape`, not the `job_size` the issue proposes first: it may hold more than CPU and memory later.

## The names

| Where | Now | New |
| --- | --- | --- |
| `fugaro.yaml` | `profile:`, `workflows.<n>.profile` | `template:`, `workflows.<n>.template` |
| `fugaro.yaml` | `workflows.<n>.job_profile` | `workflows.<n>.job_shape` |
| repo settings | `profiles:`, `default_profile:` | `templates:`, `default_template:` |
| project config | `profiles:` | `job_shapes:` |
| published policy | `profiles` | `job_shapes` |
| `fugaro settings` keys | `profiles.*`, `default_profile`, `job_profiles.*` | `templates.*`, `default_template`, `job_shapes.*` |
| `fugaro settings` layer and scope | `profile` | `template` |
| command | `fugaro project profile ls, show, add, set, rm` | `fugaro project job-shape ls, show, add, set, rm` |
| its `--json` | `profiles` | `job_shapes` |
| flag | `fugaro config init --profile` | `--template` |
| flag | `--job-profile` (`internal/cli/project_repos_set.go`) | `--job-shape` |

The rename also covers the schemas, messages, `doctor` text, console labels, plugin skills, current docs, the website and the Go identifiers. The "Machine size" error above is corrected in the same change.

**Unchanged:** the default job shape is still called `standard`, and people's own template and job-shape names stay as they are.

**Kept, because no person types them and renaming them would recreate cloud resources or break a wire format:** Cloud Run job names (`fugaro-p-…`), the `fugaro_profile` label, the `fugaro-profile-job` account, the Terraform module and its variables (`profile_jobs`), and the `profile` member of the launch identity (`internal/identitywire`). Historical specs and release notes are not rewritten.

## An old name is refused

Every reader refuses an old key, and the message names the new one. It never says only "unknown key".

- `fugaro.yaml`: `workflows.web.job_profile is now job_shape: rename it in fugaro.yaml`
- repo settings and project config: `profiles is now templates: run fugaro update` (`job_shapes` for the project config)
- old command or flag: `fugaro project profile is now fugaro project job-shape`

## What `fugaro update` does

1. **Before it loads the project config**, it renames the key in the local config and the local repo settings. The strict loader would otherwise stop the update itself. Comments and all other bytes are kept, and a backup is written, as for every settings write.
2. It publishes the renamed project config and repo settings. If a teammate's update already did, it takes theirs.
3. It moves the policy from version 15 to 16, renaming the member and leaving its contents alone. The bump is needed: a version-15 reader would take a node without `profiles` as one that defines none.
4. The credentials service moves in the next stage and the job images are rebuilt last, as today.
5. It lists every enrolled repository whose default branch still has an old key, with the exact lines to change.

A second `update` changes nothing. An agent's session may run all of it on a managed project, as today.

The required-CLI stamp forces everyone else: once `update` has run, an older CLI is refused and told to upgrade.

## What this breaks, accepted

- **A repository's committed `fugaro.yaml`.** `update` never writes to a repository, so runs there are refused until its file is edited, and a branch cut earlier needs the same edit. Only files that write an old key are affected; one that names neither a profile nor a job profile keeps working. This is an exception to "`fugaro update` is the whole upgrade", so the release notes' `### For operators` states it.
- **Runs started during the update.** From the policy's move until its job image is rebuilt, a new run is refused at start by the older runner, which names the version mismatch.
- **Paused runs.** A run's task carries a copy of the repo settings. One paused before the update ends `config_invalid` on resume if that copy has `profiles:`, and is launched again.

A run already past its start is not affected: it holds its config and policy. `update` says the last two in one line when runs are running or paused.

## Not in scope

- What a template or a job shape may hold, and how one is chosen.
- Opening pull requests to fix repositories' files.

## Done when

- An installation at 0.52.0 with templates and custom job shapes converges with one `fugaro update`, and a second one is a no-op (test).
- A run in flight across that update finishes (`TestUpdateLeavesARunInFlightRunning` extended).
- Each old key, command and flag is refused with its new name (test).
- No current doc, skill, schema, message or console label uses "profile" for either thing. A test holds this, with the kept names above as its allow-list.
- Owner check: `fugaro update` on a real installation, then one run on a repository that sets both `template` and `job_shape`.

## Approaches considered

- **New file versions with the old names still read.** Nobody's runs stop, but every reader carries both sets of names. Picked first, then dropped by the owner for the forced update.
- **Both names accepted with no version.** Least disruption, but one file can hold both, and older readers report an unknown key.
- **Clean cut (chosen).** The least code, at the cost of the breaks above.
