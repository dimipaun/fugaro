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

## Orchestrator items

```json
{"op": "work_item_upsert", "work_item": {"id": "a", "publish": ["client-lib"]}}
{"op": "work_item_upsert", "work_item": {"id": "b", "context": ["acme/library@item:a"], "publications_from": ["a:client-lib"]}}
```

These are only the hand-off fields; a new item also needs its title, repository, recipe, rigor tier and brief.

- `b` starts once `a` is in `review`; a plain `depends_on` still waits for the merge.
- `@item:a` pins `a`'s pushed commit, or the default branch once `a` is merged. `acme/library` must be `a`'s repository.
- If `a` is cancelled, fails for good or does not publish the name, `b` goes to a person.
