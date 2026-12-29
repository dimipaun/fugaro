# publications: an option to publish earlier than the end of the run

A publication is built only at the very end of a run, once it ends `ready`. For a change that spans a library and its consumer, that is later than it needs to be: the API is often settled early, and the service code, the full tests and the review rounds that follow all hold up the downstream run.

Prereleases are throw-away. A team that accepts building on a version that may be superseded should be able to publish it sooner.

## Proposal

An optional setting per publication, `ready` by default, so nothing changes for anyone who does not set it (names are a suggestion):

```yaml
publications:
  - names: [client-lib]
    publish_at: on_request   # on_request | implemented | verified | ready
    version:
      - ./scripts/prerelease-version.sh
    build:
      - ./scripts/publish-prerelease.sh
```

| Value | Publishes |
| --- | --- |
| `on_request` | when the agent asks for it, partway through its work (below) |
| `implemented` | when the agent finishes coding, before the full tests and the review |
| `verified` | once the tests pass, before the review |
| `ready` | as today |

Every value is still opt-in per launch, with `--publish <name>`.

### How `on_request` works

It helps the most, because the downstream run can start while the upstream agent is still coding.

1. The task brief says when, for example: "publish `client-lib` once the API and the client are done, then carry on with the service".
2. The agent commits that part, then writes a small request file with the publication's name and the commit.
3. The runner notices the file, pushes that commit, runs `version` and `build` on it, and records the publication as `published`.
4. The agent keeps working in the meantime.

If the agent never asks, the run publishes at the end, as with `ready`.

Much of this exists: the checkpoint poll already pushes the agent's commits while a stage runs, and the agent already hands things to the runner through files (`pr.md`). Two parts are new: the request file, and running `version` and `build` in a separate checkout of that commit, since the agent keeps changing the working tree.

`implemented` is the simpler first step: the agent has nothing to signal, but the downstream run waits for all of the coding.

## Points to settle

1. **The library changes after an early publish**, for example in a fix round. The run should publish again at the end when the commit's version differs. The downstream run keeps the version it started with (D4872: a moved branch is not acted on), so it needs at least a visible "superseded" note, and maybe a follow-up. This is the main tradeoff.
2. **The upstream run then fails or ends a draft.** The downstream has built on an API that may never merge. Its `Waits on:` line already keeps it from landing; is that enough, or does it go to a person?
3. **The run record.** It has to show the publication while the run is still going. A second publish in the same run also needs a rule: today a name recorded twice is a publication nobody can take.
4. **Orchestrator items.** `publications_from` unlocks when the upstream item reaches `review` (D4871, D4878). For an early publication it should unlock as soon as the record shows `published`.
5. **Publication secrets.** An early `build` runs while the agent's work is not over, and with `on_request` while its session is alive. D4875's reasoning assumes the agent has finished. Either the fence is shown to hold there, or an entry with `secrets` is limited to `ready`.
6. **A failed early publish** should not end the run. Is it retried at the end?
7. **Time.** At the end, publishing shares `timeouts.finalize_reserve` (5 minutes by default). An early publish needs a limit of its own.

## Workaround today

Split the upstream work in two runs: the first changes only the API and publishes when `ready`; the rest of the upstream and the downstream then run side by side. It costs an extra pull request and an extra review.

Relates to #6154 and #6142 (the original feature) and #7355 (its name).


