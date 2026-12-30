# `env:`: plain settings in the shared config (#7549)

**Why.** A registry URL or username is configuration, but a run can only get it as a secret or as `ENV` in a catalog image. As a secret it is hidden everywhere, and commits that contain it are not pushed (#7548). In the image, each change takes an image build, and a login is split between two places.

**Goal.** An admin sets a plain value once, for the project or for a template. It is readable in review, and the next run uses it: no image build, no `fugaro update`.

```yaml
# project-repos.yaml
env:                                  # every workflow of every repository
  REGISTRY_URL: https://registry.example.com
templates:
  maven-library:
    env:                              # wins over the project's, name by name
      REGISTRY_USERNAME: ci-user
    secrets:
      - { name: registry-password, env: REGISTRY_PASSWORD }
```

**Not goals.** `env:` in a repository's own `fugaro.yaml`; values for the image build; values per person or per run; a `fugaro settings set` spelling (`fugaro config env` is the one command for it); a non-secret flag on `secrets:`; the fix for #7548, which is its own issue.

**Must not happen.** A value someone put in `env:` replaces a secret, reaches a name Fugaro reserves, or is published by an agent's session.

## Approaches

- **A. A key in the shared config, resolved into the workflow (picked by the owner, 2026-12-30).** `config show`, the publish diff and the config hash work as for other keys, and a run keeps the values it launched with. An older job image refuses the config once the key is used.
- **B. One project-wide map only.** Smaller, but two templates cannot give one name different values.
- **C. In the published policy, read by the run.** An older image would ignore it silently and build with an empty URL, and it would be a second file with its own publish command.
- **Dropped: `redact: false` on a secret.** A URL would still be hidden from the people who review it.

## Behavior

1. **Keys.** `env:` at the top level of the shared config and on a template: a map of name to text. It is top-level and not under `defaults:`, whose keys are a repository's to replace.
2. **Order, later wins:** image `ENV`, project `env:`, template `env:`, a declared secret. The project's and the template's merge name by name. An empty string is a value: it sets the variable to empty.
3. **Names.** A secret's rules: upper-case, and none of the reserved names and prefixes (`config.ReservedEnv`).
4. **Clash with a secret.**
   - In one template, a name in both `env:` and `secrets:`, or in a publication's `secrets:`, is refused.
   - Between levels (project `env:` against a template's or a repository's secret, or template `env:` against a repository's), the secret wins and the plain value is dropped from that workflow. The drop is part of resolving the config, so it also holds in a review run, which gets no secret, and for a publication's secret, which the agent never gets. `config show` does not list a dropped value.
5. **Values.** Refused: null, a list or a map; a URL with a login in it (`https://user:pass@host`); and what the shared config already refuses anywhere (credential-shaped text, control characters). No refusal prints the value.
6. **Where it reaches.** The agent, the build, test and other workflow commands, `preflight`, and a publication's `build` and `version`. Also review runs, as image `ENV` does. Not the image build, and not a publication's `released` commands, which run for another repository on a short allow-list.
7. **Not a secret.** It is not registered for redaction or matched against commits. `config show` prints it with its source (project, or the template's name).
8. **`fugaro run --env`** still wins for the test commands of a sharded workflow.
9. **Publishing.** A change to either `env:` needs `--executable-changes` on `fugaro config publish`, and the banner shows each old and new value. The value decides where a password is sent (`REGISTRY_URL`) or what code loads (`MAVEN_OPTS`), so it is reviewed like a command (owner, 2026-12-30). An agent's session cannot publish one. A switch of `default_template` to or from a template with `env:` is gated too.
10. **A repository's `fugaro.yaml`** that writes `env:` is refused, with a message that names the shared config.
11. **Runs in flight** keep the values they launched with. A new launch, follow-ups included, takes the published ones.

## Commands

```sh
fugaro config env ls [--template NAME] [--json]
fugaro config env add NAME=VALUE... [--template NAME]
fugaro config env set NAME=VALUE... [--template NAME]
fugaro config env rm NAME... [--template NAME]
```

```
$ fugaro config env ls
NAME               VALUE                         FROM
REGISTRY_URL       https://registry.example.com  project
REGISTRY_USERNAME  ci-user                       template maven-library
```

1. **Scope.** Without `--template`, a write is to the project's `env:`, and `ls` shows both levels. A template the shared config does not have is refused.
2. **`add`** refuses a name that level already has and points to `set`. **`set`** writes it either way. **`rm`** refuses a name that level does not have; removing the last one removes the `env:` key.
3. **Several names** in one command are one edit and one publish, so a URL and its username change together. One bad name or value stops the whole command, with nothing written.
4. **`ls`** reads this machine's shared config file and needs no network, as for the other map commands.
5. **A write publishes itself**, with no second command. It prints each old and new value first.
6. **Approval.** At a person's terminal or in their script, the command is the approval: it names exactly what changes, so it takes no `--executable-changes`. An agent's session may run `ls` and is refused the other three, with the command for the person to run.
7. **Other unpublished changes.** The approval covers only the names in the command. If the file also holds another unpublished change that needs `--executable-changes`, nothing is written and the refusal names `fugaro config publish --executable-changes`.
8. **A publish that fails** leaves the edit in the file and says so, as the other commands that publish do.
9. **Comments** and every other key in the file are kept.

## Upgrade

A CLI or job image from before this release refuses a shared config that has `env:`, and the project's one file reaches every repository. As for `preflight`, no launch gate is added. The docs say: upgrade every CLI, run `fugaro update`, let every job image rebuild, then add the key. `config publish` already warns when a template declares secrets; the same line covers `env:`. A config without `env:` hashes as before, and nothing needs migrating.

## Where

- `internal/config`: the two keys, their checks, the scope row, the merge and the drop in `resolveWorkflows`, and the two entries for the executable gate. The resolved values sit on the workflow, so the strict decoder would start to accept `env:` in a repository's file: behavior 10 needs its own check.
- `internal/agent/env.go`: written after the image's `ENV` and before the auth, the secrets and Fugaro's own variables, with the reserved-name filter applied again.
- `internal/runner`: hands the workflow's values to `BuildEnv`. They never enter the runner's own environment (`r.d.Env`), where `publicationSecret` would read one as a secret's value.
- `internal/cli/config_publish.go`: the banner and the warning.
- `internal/cli`: the `config env` commands, over the shared editor (`yamledit`) and the publish that follows a write (`publishAfterWrite`). That publish refuses every executable change today, so it needs a way to be handed the approved names.
- Both schemas, `docs/repo-settings.md`, `docs/base-image.md` (when to use `ENV` and when `env:`), `SECURITY.md` (the values are plain text in the shared config and in each run's task), the setup skill, the CLI reference, and the release notes' operator section.

No change to Terraform, the jobs, the credentials service or the policy.

## Tests

- Order: each level wins over the one before it, for one name set at all four.
- A workflow with a template, one without, and a repository with no `workflows:` all get the project's values.
- Same-template clash refused, for `secrets:` and for a publication's. Cross-level clash: the secret wins in a coding run, and the name is absent in a review run and in the agent's environment for a publication's secret.
- Reserved, lower-case and malformed names; null, list and map values; a URL with a login. The value is in no message.
- The value reaches the agent, a build command and a publication's `build` and `version`; a commit that contains it is still pushed, and the log shows it.
- A changed, added or removed value is refused without `--executable-changes`, for the project and for a template; an agent's session is refused.
- `env:` in `fugaro.yaml` is refused.
- Commands: `add` on an existing name and `rm` on a missing one refused; two names in one publish; one bad name writes nothing; `rm` of the last name; an unknown template; comments kept; an agent's session refused all three writes; a write refused while the file holds another unpublished command change; `ls` at both levels and `--json`.
- A config without `env:` keeps its hash.

One owner check after the release: `fugaro config env set` a project value, start a run, and see a build command read it.

## Left to the builder

Names, exact wording (errors under about 140 characters), and how the login-in-a-URL check is shared with the existing ones.
