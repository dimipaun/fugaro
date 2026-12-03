# The spec: every repository is shared

**Status: the owner's spec, 2026-12-02. Reconciliation and plan follow.**

## Why

ground-rules UO2 admitted every enrolled repository to a shared profile, and UO6 (delete
`roots/repo` and `modules/repo`, D3451) leans on "no installation applies a per-repository root
after UO2". On `main` that holds at the policy layer and not at the layer that decides:

- `infra.SharedRepo(policy, provider, repo)` answers true for every enrolled repository
  (`internal/projectpolicy/profiles.go` admits each one to a profile);
- but `RepoSpec.Shared` is `repoCtx.sharedRepo` (`internal/infra/spec.go`), which answers false for
  any repository with a `checkout: baked` workflow while `infra.SharedJobBaked` is false, and baked
  is the default (`internal/config/defaults.go`);
- so an ordinary repository still has `spec.Shared == false`, `fugaro update` still applies its
  per-repository root, and `TestABakedRepoIsNotMarkedSharedUntilTheSharedJobCarriesItsTools` pins
  that answer;
- the launcher has the same gate (`internal/cli/project_job.go`, `w.Checkout != CheckoutClone &&
  !infra.SharedJobBaked`), and it runs *before* job-model's switched branch, so even a switched
  installation keeps a baked workflow off its (profile, entry) job.

The gate's reason is gone. It held a baked workflow on its own job because only the repository's
derived image carried its tools. Repository images are disabled (D1900), and job-model gives each
workflow its own image through one shared job per (profile, catalog entry) (docs/job-model, J2b,
IM7). `SharedJobBaked` was to be flipped by shared-jobs-default S10; S10 merged without the flip
and nothing names it since.

## The rule

1. **Every repository is shared.** `RepoSpec.Shared`, `repoCtx.sharedRepo`, `infra.SharedJobBaked`
   and the tests' `admitSharedJobBaked`/`bakedOnSharedJob` helpers go. Every branch that read
   `spec.Shared` (`internal/cli/init.go`, `internal/cli/init_retire.go`) takes its shared arm
   unconditionally.
2. **The image is the catalog entry's, never the reason for a job.** A baked workflow runs on the
   (profile, catalog entry) job its mapping names, exactly as a clone workflow does. The launcher's
   checkout gate goes; `checkout` decides only how the run gets its tree (D2304).
3. **The baked-only keys are warned about and ignored** (owner, 2026-12-02): `image.apt`,
   `image.tools`, `image.setup`, `image.key_files` and `dockerfile:` produce one warning line from
   `fugaro validate` and `fugaro update` naming the keys and `fugaro image add`; nothing is refused.
   This is job-model IM1's rule; this spec does not duplicate it.
4. **`fugaro update` never applies a per-repository root again.** It retires each one it finds
   (`retireSharedRoot`), named in its in-flight line; UO6 then deletes the modules.
5. **`infra.SharedRepo` stays only as an admission check.** A repository no profile admits is an
   enrolment defect: `update` admits it (UO2's job) or names it, never falls back to a root.

## Order

After job-model J4 (the switch), because before the switch a baked workflow's only job is its
per-repository one. Before ground-rules UO6, which this unblocks.

## Migration

`fugaro update` is the whole upgrade, safe with runs in flight: it retires the per-repository roots
the release behind still applied, after the profile jobs those repositories map to are deployed,
and a run in flight on a per-repository job keeps its job until it ends (job-model J5a's
`JobInFlight` skip).
