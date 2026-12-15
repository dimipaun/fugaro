# Cross-repository Maven changes: let a run build and test against another repository's unmerged branch

**Cross-repository changes in a Maven platform: let a run build and test against another repository's unmerged change.**

## Use cases

The platform is a few dozen Maven microservices and shared libraries on Bitbucket Cloud. Two kinds of ticket are common:

1. **An API change and its caller.** Change service A's API and its published client artifact, then change service B to call it. A developer does it locally:
   - `mvn install` A's branch;
   - build B against A's `-SNAPSHOT` and run both test suites;
   - open both PRs, keeping B's a draft until A is merged and released;
   - bump B's dependency to A's released version.
2. **A library change rolled out to many services.** A shared library L changes: a new method, a breaking signature or a dependency upgrade. Often dozens of services must be updated to use it, each with its own PR, built and tested against L's unmerged change, then bumped to L's released version.

## What 0.41.0 can't do

- `--change-set` runs repositories side by side, but no member sees another's branch. B is written against a contract described in the brief and is never built or tested against A's real code. It stops at 5 members. On Bitbucket, `coordinator settle` refuses ("the settle makes pull requests ready on github only"), so every member stays a draft.
- `--context` clones only the default branch, is read-only, and is refused on Bitbucket ("--context needs a GitHub repository").
- One run writing two repositories was declined by D613 (forge-authorship-images reconciliation, 2026-10-29).

## Ask 1 (smaller, keeps one run = one PR): a buildable context repository at a ref

- `fugaro run --context <ws>/<a>@<branch>` clones A at that ref, for example the branch of A's own Fugaro run.
- The run's fenced build and test commands may build it, for example `mvn install` into the run's local repository, but never push it.
- The run's verify then tests the dependent repository against A's change.
- The dependent PR stays a draft while its POM names an unreleased version. A follow-up run on that PR bumps the version once the upstream is released, and an orchestrator item could start it when the upstream PR merges.
- It needs `--context` on Bitbucket too.

For the library case (2), Ask 1 scales: one run per consumer, run in parallel within the project's limits. Two additions would make it practical:

- **Build L once, not in every consumer run.** L's run, or a step after it, could publish its artifacts to a run-scoped location the consumer runs read, for example a Maven repository in the runs bucket, instead of each consumer cloning and building L again.
- **A fan-out launch.** One brief and a list or pattern of consumer repositories starts one run per consumer. Each opens a draft PR that waits for L's release, and the version bump follows as a follow-up run (orchestrator items depending on L's item). A report says which consumers passed and which need attention.

## Ask 2 (reopen D613): one run that writes the upstream and its dependents

- One run writes the upstream repository (service A, or library L) and N dependent repositories: one checkout, branch and PR per repository.
- One agent sees every side and fixes a mismatch inside the run, rather than across separate runs and review cycles.
- Every repository's tests run in one container against the same local artifacts: the upstream is built and installed once, and each dependent builds against it.
- The upstream's PR is reviewed and made ready on its own, since it merges first.
- Each dependent's PR stays a draft until the upstream is released, then gets its version bump as above.
- **Scaling to dozens of dependents:**
  - one run's container, time and model budget bound how many repositories it can carry, so a large rollout would split the dependents into batches: several runs, each writing a batch and building the upstream once;
  - a report says which dependents passed and which need attention.

The Maven local-repository chain is evidence that linked runs alone cannot cover these cases: only a run that builds the upstream's unmerged change can test a dependent against it before anything merges.

