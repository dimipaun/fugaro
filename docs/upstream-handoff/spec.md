# #6142 — orchestrator: a work item with --context on another item's branch, so a caller run can follow its upstream run

A cross-repository change (an API change and its caller, #5523) is two runs: run A changes the upstream repository, then run B changes the caller with `--context <upstream>@<A's branch>`, so B builds and tests against A's unmerged change. Today the second launch is always by hand, because the orchestrator cannot express it:

- a work item can wait for another (`depends_on`), but it carries only a brief: no context repository, so the daemon launches B without the upstream and B fails where it builds it;
- A's branch is only known once A's run is launched, so it cannot be written into B's item up front;
- with the project's daemon live, a coding agent's session hands work over as items and launches no run itself, so an agent cannot do the handoff either.

## Asked for

A work item field for context repositories, with a ref that can name another item's run:

```json
{"id": "b", "brief": "...", "depends_on": ["a"],
 "context": ["acme/upstream@item:a"]}
```

- `@item:<id>` resolves, when the daemon launches B, to the branch of item A's run, pinned to the commit it names then (the same pinning `--context owner/name@ref` does today).
- B starts when A's run has ended `ready`, which needs a dependency condition other than "done": A's pull request is not merged yet, and in an experiment may never be.
- A plain `owner/name` or `owner/name@ref` entry works as on `fugaro run --context`.
- `fugaro orchestrator patch` admits the field; `state --json` shows each item's context and, once launched, the pinned commits.


# #6154 — Workflow artifacts: publish an upstream prerelease once, and hand its version to downstream runs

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

