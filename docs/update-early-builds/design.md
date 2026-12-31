# `fugaro update` builds the catalog images beside its other steps

Issue #7542. Status: design approved by the owner on 2026-12-30.

## Why

An update waits for its catalog image builds after everything else is done. Going from 0.52.0 to
0.53.0 took 18m19s, 12m41s of it one image build. The builds run in Cloud Build and need nothing
from this machine, so the rest of the update can run meanwhile.

**Goal:** a shorter update. The longest build becomes the floor: about 13 to 15 minutes for the
update above (an estimate; no log holds per-step times).

**Non-goals:** making a build faster; running the update's other steps in parallel; holding a built
image back until the policy is published.

**Must not happen:** a failed build stopping the other steps; a second command to finish an update;
a run in flight losing anything (`docs/design/update-in-flight.md`).

## Approaches

- **A, chosen by the owner (2026-12-30): submit early, collect at the end.** Each build moves
  `:latest` when it finishes, as today. Smallest change. An image can go live before the policy is
  published if its build is very short.
- **B: hold every image and switch at the end.** Closes that window, but needs a switch step, a
  delayed build record and reuse of images never switched. Can follow A if short builds need it.
- **Rejected: run the update's stages concurrently.** They share one engine, config and working
  directory (`Options.SharedState`).

## Design

1. **Submit.** A new stage, `catalog-submit`, right after `images`, submits the stale entries: the
   same staleness rule, admission, branch-head staging and per-entry lease as today. It returns once
   Cloud Build has accepted them, so no build reads config a later stage rewrites.
2. **Collect.** `catalog-images` keeps its place. It waits for the builds submitted early, then
   builds any stale entry that was not, exactly as today. Its output and failure rule do not change:
   a failed build fails this stage only.
3. **Ride out the service's replacement.** A build asks the credentials service for its git
   credential near its start. Between the policy's publish and the service's replacement, the old
   service cannot read the new policy and refuses in one fixed sentence. `fugaro image
   git-credential --entry` retries that sentence, and a service it cannot reach, for up to 10
   minutes. Every other refusal stays final, the kill switch included: it shares the policy
   refusal's status and error type, so the sentence is what tells them apart.
4. **Stopping early.** If the update stops before the policy is published, it cancels the builds it
   submitted and releases their leases, so the old release's image stays live. If it stops later,
   the builds finish, and the next update waits on their leases as it does today. An operator whose
   role cannot cancel a build gets one warning, and the build finishes.

### An entry is left to the collect step when

- its base is not this release's pin (`--base-image`, a custom base): its build runs that base's
  `fugaro`, which may lack the retry;
- no credentials service address is recorded yet;
- four builds are already submitted (the existing limit);
- its image is gone from the registry and a run in flight uses that registry (the existing
  deferral);
- its early submission failed for any reason. The collect step tries again and reports the cause.

## Edge cases

- **`--plan-only`** submits nothing.
- **Early go-live.** A build that ends before the policy is published puts a new runner on the old
  policy, which it refuses. This affects only launches from an old CLI, until the policy is
  published. Accepted with approach A.
- **First release with this change.** The retry is in the base image being built from, so it works
  on the update to that release, not one later.

## Tests

- Later stages run while a submitted build is still going, and the update returns only after it ends.
- A failed early build fails `catalog-images` alone.
- Each "left to the collect step" case is built once, there.
- A stop before the policy stage cancels the builds and releases the leases; a stop after it does not.
- The credential step retries the policy-unreadable answer, gives up at the limit, and never retries
  another refusal.
- `TestUpdateLeavesARunInFlightRunning` still passes.

The same change updates `docs/design/update-in-flight.md` (the new stage's row, and the
`catalog-images` row) and the comments that say the rebuild must follow the credentials service.

## Left to the builder

The retry interval, the line shown while builds run, and how a submitted build is handed from one
stage to the other.
