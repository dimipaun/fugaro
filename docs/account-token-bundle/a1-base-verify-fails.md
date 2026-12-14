# A1: `fugaro verify test` fails on this base, and none of the failures is A1's

A1 (the owner's update copies each account's token the bundle lacks) is
implemented on this branch. The repository's configured commands, recorded by
`fugaro verify`:

```
fugaro verify build   # go build ./... && go vet ./... && gofmt check — PASSED
fugaro verify test    # 40841 tests, 8 failures — FAILED
```

All eight failures are on the base commit (`8771109ea`, A1's own commit absent)
and in two other plans' work. A1 touches no file any of them reads.

## The failures, by cause

**`8d5f23ae8` *"update: the per-repository admission records are deleted (#5474)"*
(no-repo-credential-tie T13), in `internal/cli`:**

- `TestRefusalMatrixListsEveryStageTheCLIRegisters` — the commit wrapped the
  policy stage in `newDropChildrenStage(newGitCopyPolicyStage(e, e.policy))`
  (`internal/cli/init_stages.go`), and the refusal matrix still names the plain
  constructor for that row (`internal/cli/setup_refusals_test.go:113`), so the
  type the registration makes and the type the table makes differ.
- `TestPlanTestListsNamesOnlyTestsThatExist` — the commit deleted
  `TestPolicyAdmissionsPublishedNamesOnly` with the admission records
  (`internal/cli/project_credentials_test.go`, 579 lines) and left the name in
  `docs/credentials-service/implementation-plan.md`'s Task C1.2 **Tests.** list,
  which is the drift that guard exists to catch.

**`83a5e3308` *"job-model J5d-b9: no per-workflow job spec is built (#5422)"*, in
`internal/infra`:**

- `TestGoldenTfvars` — the commit removed the per-workflow job from
  `internal/infra/spec.go` (the `job`, `service_account`, `bucket_condition` and
  `token_condition` a workflow carried), and
  `internal/infra/testdata/repo-root-{bitbucket-oauth,github-vertex}.tfvars.json`
  were not regenerated with it.
- `TestDisabledAPIsReadAsMissing/run.googleapis.com`,
  `TestDisabledAPIOtherConsumerFailsClosed` and
  `TestPermissionDeniedStillFailsClosed/run` — the commit removed the read of the
  per-workflow Cloud Run job from `internal/infra/discover.go` and
  `readiness.go`, so nothing asks `run.googleapis.com` any more and
  `internal/infra/apis_test.go`'s `disabledAddresses` entry (and the two cases
  built on it) test nothing.

## The proof

The four `internal/infra` failures reproduce on a clean worktree of the base
commit, A1's commit absent:

```
$ git worktree add --detach /tmp/pre-a1 HEAD~1
$ cd /tmp/pre-a1 && go test ./internal/infra/ -count=1 \
    -run 'TestDisabledAPIsReadAsMissing|TestGoldenTfvars|TestPermissionDeniedStillFailsClosed|TestDisabledAPIOtherConsumerFailsClosed'
--- FAIL: TestDisabledAPIsReadAsMissing (0.03s)
    --- FAIL: TestDisabledAPIsReadAsMissing/run.googleapis.com (0.00s)
        apis_test.go:298: nothing asked the disabled API: the case tests nothing
--- FAIL: TestGoldenTfvars (0.00s)
    spec_test.go:863: testdata/repo-root-bitbucket-oauth.tfvars.json differs from the generated tfvars; regenerate with -update and review the diff
--- FAIL: TestDisabledAPIOtherConsumerFailsClosed (0.01s)
    apis_test.go:102: err = <nil>, imports [...]; want a remote error
--- FAIL: TestPermissionDeniedStillFailsClosed (0.01s)
    --- FAIL: TestPermissionDeniedStillFailsClosed/run (0.00s)
        apis_test.go:369: err = <nil>, imports [...]; want a remote error and no imports
```

The two `internal/cli` failures cannot be A1's either: the files they read
(`init_stages.go`, `setup_refusals_test.go`,
`docs/credentials-service/implementation-plan.md`) are not in A1's diff, and both
cause commits are ancestors of A1's commit.

## What A1 does about it

Nothing. The failures belong to two other plans, and the fix each needs is that
plan's decision, not A1's: whether readiness should still read the Cloud Run job
after J5d-b9 is a question about `internal/infra`'s behaviour, and answering it
by deleting the case that pins it would hide the regression it exists to catch.
A1's diff stays the files its plan names.

## A1's own verification

```
go test ./internal/cli/ -run 'TestCopyAccountToken|TestCopySourcesExcludesAccounts' -count=1   # ok
go test ./internal/cli/ -run Docs -count=1                                                      # ok
go test ./internal/testlabels/ -run OptedIn -count=1                                            # ok
go build ./... && gofmt -l . && go vet ./...                                                    # clean
```
