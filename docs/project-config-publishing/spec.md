# Spec: Project config publishing and update locking

## Context

Fugaro has a project-wide YAML config (most settings) and a per-repo YAML config. The project YAML lives in two places:

- **Bucket copy** (GCS): the source of truth.
- **Local working copy** under `~/.config/fugaro/projects/`: kept on every admin machine. It must stay — it is how people edit config by hand, and how the console discovers every project installed on the machine.

Problems today:

- `fugaro update` can take up to ~30 minutes. With several administrators, concurrent updates are likely to collide.
- Local edits can silently overwrite someone else's changes in the bucket (lost updates).
- There is no way to group several changes into one publish.

This spec makes config changes safe under concurrency and serialises updates, without making Git a requirement.

## Goals

1. The bucket is the single source of truth; the local copy is a working copy.
2. Keep the "edit locally, then publish" workflow (e.g. an agent says "change these settings", the admin edits the file, then publishes).
3. Several changes (`fugaro set ...` × N, or hand edits) can be published together as one atomic change.
4. No lost updates: a publish never clobbers changes it hasn't seen.
5. Only one update runs per project at a time, and a crashed update never leaves the project locked forever.
6. Full history and rollback of the project config.

## Non-goals

- Making Git a required component. Git is an optional audit mirror only (see below).
- Changing the per-repo YAML flow (can adopt the same mechanism later).

## Design principle

Publishing config and running an update are **two separate operations with two separate concurrency mechanisms**. Publishing takes seconds; updating takes minutes. Do not hold one lock for both.

---

## Part 1: Publishing config (optimistic concurrency, no lock)

### Base tracking

When Fugaro pulls the project config from the bucket into the working copy, it also records:

- the GCS object **generation** it was pulled from, and
- a **pristine copy of the base** content (unmodified), e.g. `~/.config/fugaro/projects/<project>/.base.yaml` plus `.base-generation`.

Exact on-disk layout is up to the implementation, but the console's project discovery must keep working unchanged.

### Local changes

- `fugaro set` / `fugaro unset` and hand edits modify **only the local working copy**. They do not touch the bucket.
- `fugaro config status` (or similar) shows whether the working copy has unpublished changes, and whether the bucket has moved since the base (one cheap metadata read).
- `fugaro config diff` shows local changes vs. base.

> Reconcile with current behaviour: if `set` currently writes straight to the bucket, decide whether to keep an immediate mode (`set --publish`) for convenience. Default should be local-only so multiple sets batch naturally.

### Publish

`fugaro publish`:

1. Read the bucket object's current generation.
2. **Fast path** — generation equals the recorded base: write the working copy to the bucket with the precondition `ifGenerationMatch=<base generation>`. On success, update the base (content + new generation). Done.
3. **Bucket has moved** (generation differs, or the conditional write fails with 412):
   - Fetch the current bucket content ("theirs").
   - Do a **three-way merge**: base vs. ours vs. theirs, structurally on the YAML (key-level), not line-level text.
   - **Clean merge** (no key changed on both sides to different values): write the merged result with `ifGenerationMatch=<theirs generation>`; on success, update base and working copy to the merged result.
   - **Conflict**: write nothing to the bucket. Show the conflicting keys (base / ours / theirs values) and leave the working copy in a resolvable state. The user resolves (edit, or `--ours` / `--theirs` per key or globally) and re-runs `publish`.
   - If the conditional write fails again (someone published in between), loop back to step 3. Cap retries and report clearly.
4. Validate the result (schema validation) **before** writing to the bucket. Never publish an invalid config.

This gives atomic multi-change publishes for free: any number of local edits become one conditional write.

### Pull

`fugaro pull` (or done implicitly by commands that need fresh config): fetch latest; if the working copy has local changes, do the same three-way merge into the working copy rather than overwriting it.

### Interaction with a running update

Publishing is allowed while an update is running. The running update does not see it (see Part 2, generation pinning). Optionally warn: "an update is in progress against generation N; your change will apply on the next update".

---

## Part 2: Update lock (lease)

### Lock object

A per-project lock object in the bucket, e.g. `locks/update.lock`, created with `ifGenerationMatch=0` (create only if absent). Contents:

- owner (user / machine / process id)
- operation (`update`, plus scope if relevant)
- acquired-at timestamp
- last-heartbeat timestamp
- lease duration / expiry
- config generation the update is pinned to

### Acquire

- Create the lock object with `ifGenerationMatch=0`.
- If it already exists:
  - If its lease has **expired** (heartbeat older than the lease duration): take it over with a conditional write `ifGenerationMatch=<lock's current generation>`, so two waiters can't both steal it.
  - Otherwise: report who holds it and since when. Default is to fail fast; `--wait` polls until it's free (with timeout).

### Heartbeat

- While the update runs, rewrite the lock periodically (e.g. every 30–60s) with `ifGenerationMatch=<current lock generation>`, pushing the expiry out.
- If a heartbeat write fails because the generation changed, the lock has been stolen: **abort the update** as cleanly as possible and report it.
- Lease duration should comfortably exceed the heartbeat interval (e.g. 5 minutes), not the full update duration.

### Release

- Delete the lock with `ifGenerationMatch=<current lock generation>` at the end, on success or failure (finally block / signal handler).

### Admin escape hatch

- `fugaro lock status` — show holder, age, last heartbeat.
- `fugaro lock break` — forcibly remove a lock, with confirmation; logged.

### Generation pinning

At the start of an update (after acquiring the lock), read the project config **once**, record its generation in the lock, and use that exact content for the entire run. Changes published mid-update don't affect it. The update outcome / log records which config generation was applied.

### Which commands take the lock

At minimum `fugaro update` and anything else that mutates deployed infrastructure (image builds, redeploys, credential service changes). Read-only commands and `publish` do not.

---

## Part 3: History, rollback, and Git

- **Enable object versioning** on the bucket (or the config prefix). Every publish then keeps the previous version, which gives history and rollback with no extra machinery.
- `fugaro config history` — list recent generations (time, author if recorded, short diff summary).
- `fugaro config rollback <generation>` — publish an older generation's content as a new version, via the normal publish path (so it's conditional and validated).
- Record author metadata on each publish (custom object metadata: user, machine, Fugaro version, optional message via `publish -m "..."`).
- **Git mirror (optional)**: if configured, after each successful publish, commit the new config to a designated Git repo with the publish message and author. Failure to mirror must not fail the publish; it's logged and retried. Git is never read from as the source of truth, and no customer should need repo access just to change a setting.

---

## Edge cases to handle

- Working copy missing or base metadata missing: treat as a fresh pull; refuse to publish without a known base unless `--force`.
- Bucket object missing (new project): create with `ifGenerationMatch=0`.
- Hand edit produces invalid YAML: caught by validation before publish; working copy untouched.
- Clock skew across admin machines: lease expiry should be judged with generous margins, or using the lock object's server-side `updated` timestamp rather than the client clock.
- Process killed mid-update: lock expires after the lease; next update can take over.
- Two waiters for an expired lock: only one conditional takeover succeeds.

## Acceptance criteria

- Two admins each make local changes to different keys and publish in either order: both sets of changes end up in the bucket.
- Same, but both change the same key to different values: the second publish reports a conflict and writes nothing.
- Several `set` commands followed by one `publish` produce exactly one new bucket generation.
- Starting a second update while one is running fails fast with the holder's details (or waits with `--wait`).
- Killing an update mid-run: a new update can start once the lease expires, without manual intervention.
- A publish during a running update does not change what that update applies.
- Any previous config can be listed and rolled back.
- Console project discovery still works off `~/.config/fugaro/projects/`.

## Reconciliation notes

Some of this may already exist (e.g. a `publish` command, the per-repo update lock). Map existing behaviour onto this spec, keep existing command names where they fit, and call out anything that would break current workflows before changing it.
