# Upstream hand-off: usage

A run publishes a prerelease of its work, and a downstream run builds against that version.

## Declare what a workflow publishes

In `fugaro.yaml`, under a workflow (or a project profile):

```yaml
publications:
  - names: [client-lib]
    version:
      - ./scripts/prerelease-version.sh
    build:
      - ./scripts/publish-prerelease.sh
    secrets:
      - {name: registry-deploy, env: REGISTRY_TOKEN}
```

- `version` runs first, without the secret. The last non-empty line of its last command is the version; derive it from the commit alone.
- `build` publishes. Only it gets the secrets. Each name is in one entry, and its secret is in no `secrets` list.
- The project admits the secret (`workflow_secrets.<name>.allow_data_to`), and the image's catalog entry lists the registry under `egress`.
- A run that built with a secret saves no end-of-run cache for entries without `warm`.

See [SECURITY.md](../../SECURITY.md) for what a publication secret is exposed to.

## Publish

```sh
fugaro run --task-file task.md --publish client-lib
```

Publishing happens only when the run ends `ready`, and never changes its outcome. `fugaro runs show` lists each name as `published`, `reused` (this chain already published that version for that commit) or `failed`. A cloud run whose agent ran unfenced records `failed`. A follow-up keeps its pull request's list. Review, artifact and change-set launches refuse `--publish`.

## Take a version

```sh
fugaro run --task-file task.md --publication-from <run-id>:client-lib
```

The agent and the build, test, lint and fix commands get `FUGARO_PUBLICATION_CLIENT_LIB_VERSION`. A name that is not `published` or `reused` is refused.

## A prerelease gate

A check that refuses a prerelease dependency stays the merge gate on the host. To keep it out of a run, leave it out of the workflow's `test`, or have it skip when `FUGARO_PUBLICATION_<NAME>_VERSION` is set. Fugaro does not change an outcome for it.

## Declare how to read the release

Add `released` to the upstream's publications entry:

```yaml
publications:
  - names: [client-lib]
    version:
      - ./scripts/prerelease-version.sh
    build:
      - ./scripts/publish-prerelease.sh
    released:
      - ./scripts/released-version.sh
```

- The last non-empty line of its last command is the released version. Print nothing while there is none.
- It is read from the upstream's default branch and runs in the downstream's job, for at most 2 minutes.
- It gets only `PATH`, `LANG`, an empty `HOME` and `FUGARO_PUBLICATION_CLIENT_LIB_VERSION` (the prerelease). It needs a shell and an HTTP client, and no `mise` tools.
- The downstream image's `egress` must reach the registry it asks.
- A failed command or an invalid version fails the run.
- Add it after `fugaro update`: older versions refuse a `fugaro.yaml` or project layer with `released`.

[SECURITY.md](../../SECURITY.md) says what these commands can reach.

## Waiting on the upstream

A run on another pull request's publication adds `Waits on: owner/name#N (publication client-lib <version>)` to its own pull request, and `fugaro runs show` lists it. Its agent is told never to change that version. The `landing` skill does not land it until the upstream is merged and the pin bumped.

## The bump

For an orchestrator item, the daemon follows up on the pull request once every upstream in `publications_from` is `done`. The bump runs under the item's approval and spends none of its attempts.

| `released` | The bump |
| --- | --- |
| prints a version | replaces the pin and verifies |
| prints nothing | ends `release_pending`, touching nothing on the pull request, which stays as it was (`ready` or `stalled`) |
| not declared | the agent looks the version up and replaces the pin; one try |

- `release_pending` is retried every 15 minutes, 8 tries, then the item is blocked.
- A bump that cannot start (a run going, a pause, a held branch) is retried, and blocks the item after 24h.
- A halt or failure blocks the item; a bump that ends `draft` asks you.
- Approving a blocked item again bumps it again.
- The daemon's bump uses the item's settings, not the pull request's `--rigor`, `--engine`, `--verify-run`, `--env` or `--no-compression`.

A run you launched yourself is not watched. Once the upstream is released, bump it:

```sh
fugaro run --pr 7 --repo acme/app --release-bump client-lib
```

It takes no task text, and adds the upstream to `--context` (the project's `allow_repos` applies). If it ends `release_pending`, run it again later. It does not count as the daemon's bump.

## Orchestrator items

```json
{"op": "work_item_upsert", "work_item": {"id": "a", "publish": ["client-lib"]}}
{"op": "work_item_upsert", "work_item": {"id": "b", "context": ["acme/library@item:a"], "publications_from": ["a:client-lib"]}}
```

These are only the hand-off fields; a new item also needs its title, repository, recipe, rigor tier and brief.

- `b` starts once `a` is in `review`; a plain `depends_on` still waits for the merge.
- `@item:a` pins `a`'s pushed commit, or the default branch once `a` is merged. `acme/library` must be `a`'s repository.
- If `a` is cancelled, fails for good or does not publish the name, `b` goes to a person.
