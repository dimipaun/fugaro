# Four issues: Claude token capture, project destroy, published packages, policy fail-closed

Owner: Dimi Paun. Written 2026-12-22 from the owner's words: "create spec for issues 6115 6138 6154 5928", the issues below, as filed, unchanged.

## #6115: accounts add --claude: take the token from setup-token instead of printing it and asking for a paste

`fugaro accounts add <name> --claude` runs `claude setup-token` on the owner's terminal, and that login prints the new token in clear. The owner then copies it and pastes it back into Fugaro's **hidden** prompt:

1. The token is shown on screen and stays in the terminal's scrollback.
2. It goes through the clipboard (and any clipboard history or sync).
3. The hidden prompt protects nothing: the value was already printed a few lines above it.

This is by design today: `runClaudeLoginBinary` (`internal/cli/accounts_add_login.go`) wires the child straight to the terminal and "nothing of what it prints is read, kept or reprinted" (spec §3.1 steps 4 and 5). The log side is right (the child writes to the file under the log's tee, and no log held the token), but the terminal side defeats the hidden prompt.

Fugaro started the login itself, so it can take the token from it:

- run `claude setup-token` under a pseudo-terminal Fugaro holds, pass the login's interactive output through, and **withhold** the line that carries the token (it has a fixed prefix), storing it directly with no prompt;
- or, if the login offers a machine-readable output, read that instead;
- fall back to today's paste only when the token cannot be found in the output, saying so.

Expected: with `--claude`, the token is never printed, never in the clipboard, and never typed back; the owner sees the login's own screens and then "stored".



## #6138: project destroy: one command to retire a project that is no longer needed

There is no command to retire a Fugaro project that is no longer needed. Moving from a pilot project to a permanent one, the old one has to be taken apart by hand, and the steps are easy to miss:

1. **The machine's files.** `~/.config/fugaro/projects/<name>.yaml`, its `.layer.yaml`, `.pending.json` and the backups beside them (dozens, after a pilot). While the config says `orchestrator_daemon: true`, the login unit's `fugaro orchestrator run --all` keeps ticking the project, and fails once its cloud side is gone.
2. **The cloud side.** On a project Fugaro created (`setup --create-project`), `gcloud projects delete <gcp-project>` removes the jobs, services, buckets, Realtime Database and secrets at once. On a project Fugaro was installed into, the installation and repository roots would need a `terraform destroy` instead, which nothing runs.
3. **The git credentials outside GCP.** A Bitbucket access token or GitHub App installation made for the project still works after the project is gone; only the owner can revoke it at the host.

Before any of it, the owner should know what is lost: a pull request a run of this project opened or followed becomes an orphan, since a follow-up reads the chain's run records from the project that ran it.

## Asked for

`fugaro project destroy --project <name>`, the owner's command, in their own terminal:

- prints what goes: the GCP project (or the roots it would destroy), the open pull requests whose run records go with it, and the runs in flight; refuses while a run is in flight;
- removes the cloud side: deletes a project Fugaro created (stating the 30-day restore window), or destroys the roots of one it was installed into;
- removes the machine's project files and drops the project from the orchestrator daemon's rotation;
- ends with the one step it cannot do: the git credentials to revoke at the host, by name.

Like every Fugaro command it asks nothing: an irreplaceable delete is the owner's own command, and an agent's session is refused.



## #6154: Workflow artifacts: publish an upstream prerelease once, and hand its version to downstream runs

## Use case

A change spans an upstream library and a downstream service: run A changes the library's API and its client, run B changes the service to call it. Run B must build and test against A's **unmerged** change.

`--context <repo>@<branch>` makes each downstream run clone the upstream and build it locally, under a made-up version. That is slow (every consumer rebuilds the upstream), fragile (the version must dodge the team's own POM gates) and does not match how teams already share unmerged builds: many publish **prerelease** artifacts to their package registry from a branch, under a deterministic version derived from the commit (for example `<version>-<commit date>-<commit time>-<sha7>`), and consumers simply pin that version.

## Proposal: workflow artifacts

A workflow (or a project profile) names the artifacts it can publish, each with the commands that build it and the commands that print its version:

```yaml
artifacts:
  - names: [java-api, java-client]
    build:
      - ./scripts/publish-prerelease.sh api client
    version:
      - ./scripts/prerelease-version.sh
  - names: [typescript-client]
    build:
      - npm ci --prefix clients/typescript
      - ./scripts/publish-npm-prerelease.sh clients/typescript
    version:
      - ./scripts/npm-prerelease-version.sh clients/typescript
```

- `names` lists every artifact one entry publishes: one `build` can publish several (here the API and the client modules). The names are not aliases of one artifact: each is a separate artifact (`java-api` and `java-client` are two packages), recorded on its own and consumed on its own downstream; they share only the build that produces them and its version. A name appears in one entry only, so each name maps to exactly one build; validation checks it. A YAML list cannot be a map key in a string-keyed config, hence a field.
- `build` is the list of commands that ends with the entry's artifacts published.
- `version` is a list of commands whose last one prints the version, shared by every name of the entry (one build, one commit).
- Artifacts are opt-in per launch: `fugaro run ... --artifacts=java-client` runs the entry that lists `java-client` once (or an orchestrator item asks for it). Asking for one name still publishes every name of its entry (`java-api` too): that is the accepted cost of declaring a single build, and the run records each name it published. A run without the flag publishes nothing.
- The downstream run knows what to do with the version (for example, set it as a dependency's version).

The upstream builds once; every consumer resolves a real version from the registry, so no consumer clones or builds the upstream, and the library-with-many-consumers case becomes publish once, then fan out.

## Points to settle

1. **Who runs `build`, with which credential.** Publishing needs a registry write credential, and a workflow secret is reachable by the agent (SECURITY.md: through the runner's `/proc`). The runner should run the artifact commands itself, after the agent's session has ended, with secrets named per artifact (`artifacts.<name>.secrets: [registry-deploy]`) and fetched only for that step, so the agent never holds a write credential. The registry side stays narrow: a deploy user for the prerelease repository only, with redeploy off.
2. **When.** Only after the final verify has passed, on the final commit pushed to the pull request, so the version (derived from that commit) matches what reviewers see. A run that ends a draft publishes nothing; a follow-up that adds commits publishes again only with `--artifacts` given again (a new commit, a new version).
3. **Handing the version downstream.** Record each artifact in the run record (`artifacts.<name>: {version, commit, published_at, status}`), show it in `runs show --json` and in the pull request body, and let a downstream launch take it in: `--artifact-from <run>:<name>` puts the version into the task text and an environment variable (`FUGARO_ARTIFACT_<NAME>_VERSION`). With #6142, an orchestrator item references `@item:<id>` the same way.
4. **What the `version` output is.** The last non-empty stdout line of the last command, trimmed, limited to a safe character set; empty or invalid fails the artifact. Computed after `build`, in the same checkout.
5. **Failure.** A publish that fails does not turn a verified pull request into a draft: the artifact is recorded `failed` with its reason, the outcome stands, and a dependent item waits rather than launching.
6. **Re-running the same commit** gives the same version, which a registry with redeploy off refuses. Either the `build` commands treat "already exists" as success, or Fugaro runs `version` first and skips `build` when the record already holds that version for that commit.
7. **The name.** "Artifact" is already taken in Fugaro (recipes with `mode: artifact`, and `--attach`, which hand files into a run's `inputs/`). Another word avoids the clash: `publications` or `packages`, with `--publish=<name>`.



## #5928: Follow-ups from #5927 (no-terminal policy publish)

Follow-ups from #5927 (update with no terminal publishes a non-loosening policy rewrite; owner's ruling of 2026-12-18).

- **Fail closed (owner, 2026-12-18):** `loosening()` checks a fixed list of members, so a change to `providers`, `model_prices`, routing, `verifier_accounts`, `review_floor` or `bitbucket_api_roots` counts as "widens nothing" and publishes with nobody at the session. Treat a member the classifier does not know as a loosening: with no terminal it is cut (`cutTo`) and the update names `fugaro update`.
- The remaining `confirmStageWrite` callers still refuse with no terminal and may stop Check 980 next: layer stage (`init_layer_stage.go:76`), image-map retire (`repo_images_retire.go:417`), model-keys copy (`update_keys.go:1710`), credential route (`update_route.go:814`), version stamp (`update_version_stamp.go:416`), clone-URL import (`init_policy_migrate.go:988`), policy re-seed (`init_policy_migrate.go:1348`). Each needs a ruling before it writes with nobody present.
- No test covers D4405 with `--yes`, or `--json` with no terminal at `confirmOwnWrite`.
- `confirmWidening` (`update_workspace.go:1575`) still prints "⚠ CONFIRM" at a terminal where nothing is asked.
- On an unmanaged project, `--ask` with no terminal now writes where it used to refuse (`restoreAsk`); by design, document it.


