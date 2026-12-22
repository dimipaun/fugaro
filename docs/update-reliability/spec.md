# Update reliability: 0.47.0 first row

Owner: Dimi Paun. Written 2026-12-22 from the owner's words: "create spec for 6252 6262 6263 6264 6267 6197 6310" (the first row of the 0.47.0 scope, "update issues first"). The seven issues follow as filed, unchanged.

## #6252: update hangs when the gcloud login has expired (ADC still valid); fail at once naming gcloud auth login

**Blocks `fugaro update` until the operator notices and interrupts it.**

## What happens

`fugaro update` hangs — no progress, no error — on a machine whose **gcloud user login has expired** (`gcloud auth print-access-token` fails) while the **application-default credentials are still valid**. Nothing tells the operator what is wrong or what to run; it simply waits.

That breaks the no-prompt rule: no command may wait for input or hang on a closed stdin.

## Likely cause (not yet confirmed)

A step shells out to `gcloud` (or a tool that calls it), and gcloud, finding the user credential expired, starts its re-authentication flow and waits on the terminal. The one gcloud runner checked, `internal/billing/gcloud.go`'s `ExecRunner`, sets only `CLOUDSDK_CORE_SHOULD_PROMPT_TO_ENABLE_API=false`, not `CLOUDSDK_CORE_DISABLE_PROMPTS=1`, so other prompts are still possible where a child inherits the terminal.

## Asked for

1. Every child `gcloud` that Fugaro starts runs with `CLOUDSDK_CORE_DISABLE_PROMPTS=1` and no terminal on stdin, so an expired login fails at once instead of waiting.
2. `fugaro update` (and the other commands that use gcloud) checks the gcloud user credential up front, cheaply, and refuses in one line naming the fix, for example: `gcloud login expired: run gcloud auth login, then fugaro update again`.
3. A test that a gcloud child asking for re-authentication ends the step with that refusal rather than hanging.



## #6262: update: no line per repository for "Nothing to retire"; a no-op step stays quiet

## What happens

Every `fugaro update` prints one line per enrolled repository from the repository-root retirement, even when there is nothing to do:

```
Nothing to retire: acme/payments-api has no Terraform state of its own in gs://fugaro-tfstate-acme, so it has no repository root to retire.
Nothing to retire: acme/ledger-worker has no Terraform state of its own in gs://fugaro-tfstate-acme, so it has no repository root to retire.
...
```

On a project whose repositories were all enrolled after the move to profile jobs, no repository ever had a root of its own, so this is one line per repository (dozens) on every update, forever. It buries the lines that matter.

## Asked for

A no-op stays quiet:

- nothing to retire anywhere: no line at all (or, at most, one: `repository roots: none to retire`);
- some retired: one line per repository actually retired, plus a count;
- the per-repository "nothing to retire" detail only with `-v` and in the update's log file.

The same rule is worth applying to any other per-repository step whose answer is the same no-op for every repository.



## #6263: update throttles its own Bitbucket token across many repositories, then fails its image rebuild; the CLI hides token_throttled

**Breaks `fugaro update` on any Bitbucket project with a few dozen repositories: the update throttles its own token and then fails its own image rebuild.**

## What happens

On a Bitbucket project with ~50 enrolled repositories, one `fugaro update` reads every repository several times through the credentials service's Bitbucket route (the `lift` step, the `layer` step, resolving the catalog source's branch). The token that covers them hits Bitbucket's rate limit, and from then on:

1. **`lift` and `layer` read nothing.** Every repository prints one line each:
   ```
   lift: acme/payments-api could not be read (the repository could not be read: HTTP 400: request_refused), so this run cannot name what its default branch still writes
   acme/payments-api: unread: the repository could not be read: HTTP 400: request_refused
   ```
2. **The catalog image rebuild fails.** Resolving the source branch is refused (`GET /2.0/repositories/acme/build-tools/refs/branches: HTTP 400: request_refused`), and the Cloud Build's clone step then gets `HTTP 429` from the proxy and the build ends `FAILURE` at `catalog-clone`. The update ends with "run fugaro update again", which needs the throttle to clear first, and says nothing about that.
3. **Runs share the same token**, so while the throttle lasts their clones and pushes can be refused too.

## The cause is hidden from the operator

The CLI shows only `HTTP 400: request_refused`. The real class is only in the credentials service's log:

```
credsvc: a Bitbucket call was refused  class=token_throttled  error="every Bitbucket token covering the repository is throttled"
```

## Asked for

1. **Say it.** A refusal for throttling reaches the CLI with its class: `Bitbucket rate limit reached for acme/payments-api; retry after <time>` (the service knows the throttle window), not `request_refused`. One summary line rather than one per repository.
2. **Spend less.** One update reads each repository at most once (cache the read across `lift`, `layer` and the catalog step), pace the reads, and skip what a previous update already read at the same commit.
3. **Protect the step that matters.** When the budget runs short, the image rebuild (the step that changes something) goes before the advisory reads, or the advisory reads stop at the first throttle instead of using up the rest.
4. **When the rebuild failed on a throttle**, the to-do names the wait: "the Bitbucket token is rate-limited until ~HH:MM; then fugaro update".



## #6264: update rewrites fugaro/config.yaml faster than GCS allows (429 rateLimitExceeded, x12)

## What happens

During one `fugaro update`, publishing the shared config fails repeatedly with GCS's per-object mutation limit:

```
Warning: could not publish the shared config: blob (key "fugaro/config.yaml") (code=ResourceExhausted): googleapi: Error 429: The object fugaro-runs-acme/fugaro/config.yaml exceeded the rate limit for object mutation operations (create, update, and delete). ... rateLimitExceeded
Warning: could not publish the shared config: blob… (×11)
```

A later step published it, so the end state was right this time, but the update rewrites the same object more often than GCS allows (about one mutation per second per object). On another run the last write could be the one refused, leaving teammates on a stale shared config.

## Asked for

1. Write `fugaro/config.yaml` once per update, after the steps that change it, rather than after each one.
2. Where an earlier write is unavoidable, skip a write whose bytes match what is already published, and retry a 429 with backoff instead of warning and moving on.
3. The update's summary says plainly whether the shared config ended published.



## #6267: update: label the closing summary block (SUMMARY) instead of a bare rule

## What happens

`fugaro update` ends with its summary between two rules of `─`:

```
Failed in 1234.6s. Rerun fugaro update to resume at catalog-images.
────────────────────────────────────────────────────────────
Rerun fugaro update to resume at Rebuilding the catalog images.
fugaro update 0.45.1 · acme (acme-fugaro) · 1234.6s
✔ Infrastructure  8 resources changed
✖ Images  pinned the base image, Rebuilding the catalog images
...
To do
  1. Restart running Claude Code sessions
Log: ~/.local/state/fugaro/logs/update-....log
────────────────────────────────────────────────────────────
```

After a long, noisy run the bare rule does not say that what follows is the summary; it reads like one more separator in the step output.

## Asked for

Put a label on the opening rule, for example:

```
──────────────────────── SUMMARY ────────────────────────
```

(`SUMMARY` or `RESULTS`), the same in every command that ends with this block.



## #6197: repos add writes a workflow_images key that K1 then drops as redundant

`fugaro project repos add` writes a `workflow_images` key for a workflow whose file pins no entry when the entry it resolves is the catalog default. Since followups-44 K1 (#6170) the next `repos add` or `fugaro update` drops that key as redundant and republishes the policy, so enrolment settles in two runs, not one.

Acceptance: `repos add` writes no key that `workflowKeyRedundant` would drop (a key for a pinned `image_name:`/`needs:` workflow, or a non-default entry, is still written); a second run writes nothing. Tests that assert the redundant key is written (`project_enroll_converge_test.go` around lines 635, 672, 760) change with it. `TestReposAddIsIdempotentOverACompletedEnrolment` keeps its `image_name: team` pin only if still needed.

Found while landing followups-44 E1; the idempotence test's fixture was in this state.



## #6310: 0.46.0 follow-ups from the post-landing reviews (not blocking the cut)

Follow-ups found by the post-landing reviews of 0.46.0 work (none blocks the cut; the must-fix items went into the cleanup PR).

**setup / update**
- A resumed setup takes the saved `budget_pending` and `rigor_pending` answers silently: print one info line.
- `askRigor` errors name a `--rigor` flag the user never passed.
- When `settleGrades` cannot remove a file's `model_grades`, publish still says "run fugaro update".
- No test pins the created-label condition in `resumesFirstApply` (a mutation passed unflagged).

**craft-effort / settings**
- Level-effort meta rows (`meta_agent.go:138`) are TypeEnum where the layer rows are TypeString; the settings description should name `crafts.<craft>.effort`; `docs/repo-settings.md` says "ignored" and "settable" side by side (generated from `whyLevelEffort`, `internal/config/scope.go`).
- `settings set` points at `fugaro models`, which then refuses (two hops).
- Bare project-pool pointers: `plugin/skills/setup/reference/decisions.md:25`, `docs/multi-model.md:330/334`, `accounts_add.go:74` help.

**run branch / launch**
- `budgetBranch` and `launchBranch` do not exclude `ModeReview` as `task.Validate` does (no launch path reaches it today).
- `TestFanOutContextRefBitbucketUsesTheProxy` is missing (C2).
- `plugin/skills/working/SKILL.md:92` and `docs/status.md:9` lack the kept-draft clause (the working skill is 4 bytes under its budget).
- `docs/config-management/reconciliation.md` line 177: restore the historical figure 583 and add the S2 sentence.

**image build progress (K2)**
- `contextProgress` skips the command log even off a terminal: unwrap the tee only on a terminal.
- `TestContextProgressLineIsLaconicAndSafe` passes on empty output: assert the line contains `reading context`.
- Nothing pins the `image_build_catalog.go` wiring.
- A failed read on a terminal leaves the frame without a newline.

**redaction / leaks**
- M1 redaction of `user:pa ss@host` with a space inside one argv element can leave part of a password.
- `credentials_mobile.go:101` and `internal/firestore/client.go:118` echo a raw RTDB value.

**other**
- Checkout `.claude/settings.json` effort follow-up (E1) records the limit that a budget-off local run or an account-served stage writes no managed settings, so a checkout's `env` block can still win.
- personal-pools I1: "two-pool launch refused at launch" versus the spec.
- Release-note lines owed for the craft-effort T7 ordering and the S2 pin window; job-launch-grant plan lines.


