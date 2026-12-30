# Upstream hand-off: usage

A run publishes a prerelease of its work, and a downstream run builds against that version.

## Declare what a workflow publishes

In `fugaro.yaml`, under a workflow (or a project template):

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

Publishing happens when the run ends `ready`, or [while the agent works](#publish-early), and never changes its outcome. `fugaro runs show` lists each name as `published`, `reused` (this chain already published that version for that commit) or `failed`. A cloud run whose agent ran unfenced records `failed`. A follow-up keeps its pull request's list. Review, artifact and change-set launches refuse `--publish`.

## Publish early

A downstream can start before the upstream run ends. Add `publish_at` to the entry:

```yaml
publications:
  - names: [client-lib]
    publish_at: on_request
    version:
      - ./scripts/prerelease-version.sh
    build:
      - ./scripts/publish-prerelease.sh
```

- `on_request` publishes when the agent asks, and again at the end if the final commit has another version. `ready`, the default, publishes only at the end.
- `on_request` refuses a secret with `file: true`: pass it as a variable.
- Add the key after `fugaro update`: older versions refuse a `fugaro.yaml` or project layer with `publish_at`.

Launch with `--publish client-lib`, and say in the brief when to publish:

```markdown
Publish `client-lib` early, once its public API is final and its tests pass.
Then carry on with the server. Publish it again if you change that API.
```

Fugaro tells the agent how to ask. It pushes the commit, then runs `version` and `build` on it while the agent carries on.

- **A clean checkout.** An early build has only the commit's files: no installed dependencies, nothing uncommitted. Git LFS files are pointers. `version` and `build` must work from that.
- **Limits.** One early build runs at a time, for at most 15 minutes, beside the agent. If the job runs out of memory, raise its `resources`.
- **First runs only.** A follow-up publishes at the end. So does a run with `git.pr.checkpoints` or `git.pr.early_draft` off.
- **All names of an entry.** Asking for one publishes them all.
- **A failure** is recorded as `failed`. That commit is not tried again early; the end of a `ready` run publishes.
- **What stays.** A version published early stays recorded if the run does not end `ready`, or if the publish at the end fails.

## Take a version

```sh
fugaro run --task-file task.md --publication-from <run-id>:client-lib
```

The agent and the build, test, lint and fix commands get `FUGARO_PUBLICATION_CLIENT_LIB_VERSION`. A name that is not `published` or `reused` is refused. The upstream run may still be going.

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
- It may be asked about a prerelease that a later one replaced. Answer with the release that holds that work, even when the merge squashed its commit.
- It is read from the upstream's default branch and runs in the downstream's job, for at most 2 minutes.
- It gets only `PATH`, `LANG`, an empty `HOME` and `FUGARO_PUBLICATION_CLIENT_LIB_VERSION` (the prerelease). It needs a shell and an HTTP client, and no `mise` tools.
- The downstream image's `egress` must reach the registry it asks.
- A failed command or an invalid version fails the run.
- Add it after `fugaro update`: older versions refuse a `fugaro.yaml` or project layer with `released`.

[SECURITY.md](../../SECURITY.md) says what these commands can reach.

## Waiting on the upstream

A run on another pull request's publication adds `Waits on: owner/name#N (publication client-lib <version>)` to its own pull request, and `fugaro runs show` lists it. Its agent is told never to change that version. The `landing` skill does not land it until the upstream is merged and the pin bumped.

## A superseded version

An upstream that publishes again leaves its downstream on the older version. The downstream keeps its pin, and the bump replaces it after the merge.

- `fugaro runs show` on the downstream prints `Superseded: client-lib 2.0.0-a by 2.0.0-b`; `--json` lists it under `superseded`.
- An orchestrator item gets the note `client-lib 2.0.0-a is superseded by 2.0.0-b; the release bump will replace it`. A bump, or a retry on the newer version, clears it.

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
- With `publications_from` and no `@item:a`, `b` can start while `a` runs, once `a` has a pull request and has published every name `b` takes. Until then `b` waits, even if an early publish failed.
- `@item:a` pins `a`'s pushed commit, or the default branch once `a` is merged. `acme/library` must be `a`'s repository.
- If `a` is cancelled, fails for good or ends without publishing the name, a draft included, `b` goes to a person. A missing name takes until the run index catches up, about 15 minutes, or until a follow-up still going ends.
