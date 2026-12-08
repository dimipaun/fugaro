# Catalog builds belong to the project: implementation plan

Builds [spec.md](spec.md) as amended by [reconciliation.md](reconciliation.md) (F1-F12, D3810-D3819). **Status: plan only; nothing is implemented; no task is approved.** Each task needs the owner's explicit go. No decision is answered yet, so every task marked `(D...)` is written for the recommended option and waits on that answer; an answer that differs re-slices the task named.

What the plan does: the build identity, the credentials-service credential and the removal of per-repository Terraform already shipped (F1). What is left is the CLI's checkout binding (F2), one per-repository IAM grant (F4), per-repository leftovers in the nightly spec, the credentials service and the doctor (F3, F5), a Dockerfile read that depends on a repository's App ID (F6, F7), and the words in the code and docs (F9-F11).

## Conventions

- Rules files: `.claude/rules/terraform.md` (A2), `.claude/rules/credentials-service.md` (A1, D1, E1, I2). Tests are hermetic (`internal/gcpfake`, `t.TempDir()`); no secret-shaped literal.
- **Always:** `fugaro update` migrates in place with no operator step; a run in flight keeps every record it holds (`docs/design/update-in-flight.md`); a field is added before it is dropped and readers ignore what they do not know. **Ask first:** any widening of the managed gate (D3818 keeps it as is). **Never:** edit `.github/workflows`; run a live cloud action from an agent; add a confirmation step.
- Messages stay laconic (a warning or error is at most about 140 characters); the sentence "its build runs as that repository's build account" is deleted, not reworded.
- Security paths (opus reviewer, independent review before merge): A1, A2, D1, E1, F1, G1, I2.
- Files over about 1000 lines (`image_build_catalog.go`, `init_images_catalog.go`, `image_check_catalog.go`, `infra/tf/cover.go`): edit in place, no reflow.

## Global constraints and review focus

| Input or failure | Pinned by |
| --- | --- |
| `update` run from a scratch directory with no checkout rebuilds every stale entry and prints no `fugaro image build` line | I1 (end-to-end test) |
| a record at the old key is still read for one release, never read as "no record" | A1, A3 |
| a nightly job spec written by the release behind (with `build_service_account`) still runs | R1 |
| a request that carries an App ID the service does not need still works | D1 |
| the retirement of a repository's build account waits while a build lease of it is open | F1 |
| adding or removing a repository or a secret changes no Terraform | A2 (plan test) |

## Slices and tasks

**Slice 1, inert on their own:** T1, A1, G1, D1, F1.
**Slice 2, the project owns the records and the nightly:** A2, A3, R1, E1.
**Slice 3, build from anywhere:** B1, B2, E2, E3.
**Slice 4, prove and sweep:** I1, I2.

### T1: amend repo-image-removal (D3810)
- Acceptance: §2.4, D1202 and the D1206 row in `docs/repo-image-removal/` carry "reversed by the owner 2026-12-08" and point at this folder; no pinned sentence is broken.
- Files: `docs/repo-image-removal/spec.md`, `docs/repo-image-removal/reconciliation.md`, `docs/repo-image-removal/README.md`.
- Interfaces: none.
- Tests: `-run Docs`.
- Command: `go test ./internal/cli/ -run Docs -count=1`
- Red step: add the note without moving the pinned sentence in its Docs test; the test fails, then pin both.
- Depends on: none.
- Commit: `docs(repo-image-removal): the build accounts stay is reversed (D3810)`
- Reviewer tier: standard.

### A1: the project-wide record key (D3812) — security path
- Acceptance: `gcp.CatalogRecordKey(entry)` is `builds/catalog/<entry>/image.json`; a reader takes the new key and falls back to `builds/<slug>/catalog/<entry>/image.json`; one `CatalogRecordsCondition(bucket)` is the identity's records grant, scoped to that prefix and nothing wider.
- Files: `internal/backend/gcp/catalog.go`, `internal/backend/gcp/names.go`, `internal/backend/gcp/catalog_record_test.go`, `internal/backend/gcp/names_test.go`.
- Interfaces: produces the key, the fallback reader and the condition; consumed by A2, A3, R1, B1.
- Tests: `TestCatalogRecordKey`, `TestCatalogRecordsConditionIsOnePrefix`, `TestCatalogRecordReadFallsBack`.
- Command: `go test ./internal/backend/gcp/ -run 'TestCatalogRecord' -count=1`
- Red step: the key test expects the new path and fails against the slug key.
- Depends on: none.
- Commit: `catalog: build records live under the project, not a repository (D3812)`
- Reviewer tier: opus, independent review (a bucket IAM condition).

### G1: the gate's catalog-build row, in new words (D3818) — security path
- Acceptance: the admission reads "the entry exists in the effective catalog and the count is within `max_image_builds`"; `admitEntry` takes no repository slug; no session gains or loses a permission (a test pins each row's verdict before and after).
- Files: `internal/cli/image_build_managed.go`, `internal/cli/image_build_managed_test.go`.
- Interfaces: produces `admitEntry(ctx, cmd, conds, cat, e, plan)`; consumed by B1.
- Tests: `TestImageBuildManagedRows`.
- Command: `go test ./internal/cli/ -run 'TestImageBuildManaged' -count=1`
- Red step: a verdict-table test written first against today's behaviour passes, then the signature change fails the callers until B1; the test file pins the verdicts.
- Depends on: none.
- Commit: `gate: a catalog build is the project's, the row says so (D3818)`
- Reviewer tier: opus, independent review (a write guard).

### D1: the Dockerfile read says why, and needs no App ID from the person (D3813) — security path
- Acceptance: the GitHub read mint takes the App ID from the project's own record of the repository when the request names none, and still honours one it names; a refusal carries the class and, for GitHub, the upstream status, and the client prints it instead of "did not mint a read token". The request field is not removed.
- Files: `internal/credsvc/githubread.go`, `internal/credsvc/wire.go`, `internal/gitprov/github/serviceread.go`, `internal/credsvc/githubread_test.go`, `internal/gitprov/github/serviceread_test.go`.
- Interfaces: produces the optional field and the refusal text; consumed by B1.
- Tests: `TestGitHubReadNeedsNoAppID`, `TestGitHubReadRefusalNamesUpstreamStatus`.
- Command: `go test ./internal/credsvc/ ./internal/gitprov/github/ -run 'TestGitHubRead|TestServiceRead' -count=1`
- Red step: a read with an empty App ID is refused today; the test expects a token.
- Depends on: none.
- Commit: `credsvc: a read mint names its refusal and needs no App ID from the caller (D3813)`
- Reviewer tier: opus, independent review (credentials service; the refusal never repeats GitHub's text).

### F1: the retirement of an old build account waits on an open lease (D3816) — security path
- Acceptance: `update` does not destroy a repository's build account while a build lease of that repository is open, says so in one line, and retires it on the next run; a retirement with no lease open is unchanged.
- Files: `internal/infra/retire.go`, `internal/infra/retire_test.go`, `internal/cli/init_retire.go`.
- Interfaces: consumes the lease read `update` already makes; produces nothing.
- Tests: `TestRetireBuildAccountWaitsOnOpenLease`.
- Command: `go test ./internal/infra/ -run 'TestRetire' -count=1`
- Red step: the test opens a lease and expects the account to stay; it is destroyed today.
- Depends on: none.
- Commit: `update: an old build account is retired once no build of it is running (D3816)`
- Reviewer tier: opus, independent review (an IAM delete).

### A2: one records grant, no `for_each` (D3812) — security path
- Acceptance: the identity holds one conditional records grant; adding or removing a repository from the catalog changes no resource (a plan test); the old per-repository grants are removed by `update` with an allow-delete list, like `BuildIdentityAccessorAllowDelete`; `catalog_check.repositories` loses `records_condition`.
- Files: `deploy/terraform/gcp/modules/installation/build_identity.tf`, `deploy/terraform/gcp/modules/installation/variables.tf`, `internal/infra/catalogcheck.go`, `internal/infra/build_identity.go`, `internal/infra/tf/cover.go`.
- Interfaces: consumes A1's condition.
- Tests: `TestCatalogRepositoryChangeIsNoPlan`, `TestBuildIdentityRecordsRowsAllowDelete`, the cover test for the new row.
- Command: `go test -tags terraform ./internal/infra/... -run 'TestCatalogRepositoryChange|TestBuildIdentity' -count=1` and `terraform fmt -check -recursive deploy/terraform`
- Red step: a tfvars with one more repository must plan nothing; it plans a grant today.
- Depends on: A1 (the condition it renders).
- Commit: `terraform: the build identity's records grant is one, not one per repository (D3812)`
- Reviewer tier: opus, independent review (IAM, Terraform).

### A3: update moves the records (D3812)
- Acceptance: `update` copies each old record to the new key before the images stage reads any; an entry with both keeps the newer; a run in flight is untouched (the old key stays); the step is idempotent.
- Files: `internal/cli/catalog_records_migrate.go` (new), `internal/cli/catalog_records_migrate_test.go` (new).
- Interfaces: consumes A1; produces `migrateCatalogRecords(ctx, bucket, cat) (moved int, err error)` for B2 to call.
- Tests: `TestMigrateCatalogRecordsConverges`, `TestMigrateCatalogRecordsKeepsNewer`.
- Command: `go test ./internal/cli/ -run TestMigrateCatalogRecords -count=1`
- Red step: an installation at the previous release (records under slugs) must read as current after the step; the function does not exist.
- Depends on: A1 (the keys).
- Commit: `update: catalog build records move to the project's key (D3812)`
- Reviewer tier: standard.

### R1: the nightly check offers the resubmit and sheds the account fields (D3815, D3811)
- Acceptance: `catalogResubmitter` (one method, `Resubmit(ctx, entry) (buildID string, err error)`) and `newCatalogResubmitter(lc, cat)` exist over the nightly's `submit`: it submits as the identity, from the stored definition and recorded commit, with no checkout and no repository read; `catalogCheckSpec` no longer requires `build_service_account` or `git_secret_id` and ignores them when an older job writes them; the cross-check against `gcp.BuildServiceAccountID` is gone; records are read at A1's key.
- Files: `internal/cli/image_check_catalog.go`, `internal/cli/catalog_resubmit.go` (new), `internal/cli/catalog_check_spec_test.go`.
- Interfaces: produces the resubmitter B2 calls; consumes A1.
- Tests: `TestCatalogCheckSpecIgnoresOldAccountFields`, `TestCatalogResubmitterSubmitsAsTheIdentity`.
- Command: `go test ./internal/cli/ -run 'TestCatalogCheckSpec|TestCatalogResubmitter' -count=1`
- Red step: a spec with no `build_service_account` is refused today.
- Depends on: A1 (record key).
- Commit: `catalog check: the spec carries no repository build account (D3815)`
- Reviewer tier: standard.

### E1: the credentials service's repository-build class goes (D3815) — security path
- Acceptance: `RepoBuildAccount`, `RepoBuildAccountsFor`, `VerifyRepoBuild` and the build-credentials route are gone; a call to the route is refused as an unknown route; the identity's build route is untouched; the client in `gitcred.go` goes.
- Files: `internal/credsvc/server.go`, `internal/credsvc/build.go`, `internal/credsvc/auth.go`, `internal/cli/credentials_serve.go`, `internal/cli/gitcred.go`.
- Interfaces: none produced.
- Tests: `TestBuildCredentialsRouteIsUnknown`, `TestVerifyOnlyKnownClasses`.
- Command: `go test ./internal/credsvc/ ./internal/cli/ -run 'TestBuildCredentialsRoute|TestVerifyOnlyKnownClasses|TestCredentialsServe' -count=1`
- Red step: the route answers today; the test expects an unknown-route refusal.
- Depends on: D1 (both edit `internal/credsvc/wire.go`'s neighbours and the same server tests; serialised).
- Commit: `credsvc: no repository build class (D3815)`
- Reviewer tier: opus, independent review (an authentication class is removed).

### B1: `fugaro image build <entry>` from anywhere (D3811, D3813)
- Acceptance: from any directory, the command builds any catalog entry: the source is the entry repository's default-branch head read through the service's person read mint (a `--ref` pins another), the checkout's `HEAD` when run inside that repository; no checkout, `fugaro.yaml`, `--repo` or `github_app_id` is required; no refusal names another repository; the record and lease use the project key.
- Files: `internal/cli/image_build_catalog.go`, `internal/cli/catalog_provider.go`, `internal/cli/image_build_catalog_test.go`, `internal/cli/catalog_provider_test.go`.
- Interfaces: consumes A1, G1's `admitEntry`, D1's optional App ID.
- Tests: `TestImageBuildCatalogFromAScratchDirectory`, `TestImageBuildCatalogOtherRepoEntry`.
- Command: `go test ./internal/cli/ -run 'TestImageBuildCatalog' -count=1`
- Red step: the scratch-directory test is refused today with `catalogOtherRepoError`.
- Depends on: A1 (key), G1 (signature), D1 (the service answers without an App ID: behaviour, deployed with the service).
- Commit: `image build: a catalog entry builds from any directory (D3811)`
- Reviewer tier: standard.

### B2: update rebuilds every stale entry itself (D3811, D3819)
- Acceptance: `buildable` is gone; `update` rebuilds each stale entry through R1's `catalogResubmitter`, waits for it under its lease as today, and prints no `fugaro image build` line; a session its gate refuses prints one line naming the nightly check; the migration (A3) runs first.
- Files: `internal/cli/init_images_catalog.go`, `internal/cli/update_catalog_stale_test.go`.
- Interfaces: consumes R1's resubmitter, A3's migration.
- Tests: `TestUpdateRebuildsStaleEntriesOfEveryRepository`, `TestUpdateLeavesARunInFlightRunning`.
- Command: `go test ./internal/cli/ -run 'TestUpdateRebuildsStale|TestUpdateLeavesARunInFlightRunning|TestCatalogOutcome' -count=1`
- Red step: today an entry of another repository is left as a command; the test expects a build.
- Depends on: R1 (the resubmit it calls: behaviour, so the edge is kept), A3 (it calls the migration).
- Commit: `update: every stale catalog entry is rebuilt, from any machine (D3811)`
- Reviewer tier: standard.

### E2: doctor and follow-ups stop naming a repository's build account (D3815)
- Acceptance: no `doctor` line or `followups` input names a repository's build account; the App-key check resolves against the project's secret only.
- Files: `internal/cli/doctor.go`, `internal/cli/followups.go`, `internal/cli/gitsecret.go`, `internal/cli/doctor_test.go`.
- Interfaces: none.
- Tests: `TestDoctorGitHubAppCheck`, `TestGitSecret`.
- Command: `go test ./internal/cli/ -run 'TestDoctorGitHubApp|TestGitSecret' -count=1`
- Red step: the doctor test asserts the build-account member is absent from the resolution; it is present today.
- Depends on: B1 (it removes the last caller of `resolveGitSecretID` in `catalog_provider.go`).
- Commit: `doctor: no repository build account (D3815)`
- Reviewer tier: standard.

### E3: the derived `--workflow` path goes (D3817)
- Acceptance: `image build --workflow`, `infra.Repo`'s `DerivedImage` and the per-repository check job are gone; `gcp.BuildServiceAccountID` is referenced only by `retire.go`; the help text of `image build` says a catalog build holds no repository account or secret.
- Files: `internal/cli/image.go`, `internal/cli/imagecheck.go`, `internal/infra/spec.go`, `internal/infra/discover.go`, `internal/cli/image_test.go`.
- Interfaces: none produced.
- Tests: `TestImageBuildHasNoWorkflowArm`, `TestRepoSpecHasNoBuildAccount`.
- Command: `go test ./internal/cli/ ./internal/infra/ -run 'TestImageBuildHasNoWorkflowArm|TestRepoSpecHasNoBuildAccount' -count=1`
- Red step: `--workflow` still builds today.
- Depends on: B1 (`appliedBuildMountsServed` loses its last catalog caller), E1 (the client of the repository build route in `gitcred.go` it also used).
- Commit: `image: no per-repository derived build (D3817)`
- Reviewer tier: standard. Waits on D3817: if the owner answers (b), this task is not run and F5 stays true.

### I1: prove the whole
- Acceptance: `update` from a scratch directory, with a stale entry of each of two repositories, rebuilds both and prints no `fugaro image build`; `laconic_allowlist.txt` loses the deleted sentences.
- Files: `internal/cli/update_catalog_stale_test.go`, `internal/cli/testdata/laconic_allowlist.txt`.
- Interfaces: consumes B2 and, through it, R1.
- Tests: `TestUpdateFromAScratchDirectoryLeavesNoCommand`, `TestLaconicAllowlist`.
- Command: `go test ./internal/cli/ -run 'TestUpdateFromAScratchDirectory|TestLaconic' -count=1`
- Red step: with the allowlist still naming a deleted sentence the laconic test fails; the scratch-directory test is written first against B2's merged tree and fails on any surviving command line.
- Depends on: B2.
- Commit: `catalog: update leaves no command, pinned`
- Reviewer tier: standard.
- Owner-run: on the sandbox installation, `cd "$(mktemp -d)" && fugaro update`, with a stale entry of `dimipaun/fugarosandbox` and one of `edgeappinc/fugarosandbox`; the output has no `fugaro image build` line and both entries are rebuilt. No agent performs it; no check number is taken yet.

### I2: docs and pins sweep
- Acceptance: no document or help text says a catalog build runs as a repository's build account; the release notes' `### For operators` is "run `fugaro update`" and nothing else; `cover.go` no longer recognises a repository build account.
- Files: `internal/infra/tf/cover.go`, `SECURITY.md`, `docs/gcp-live-checklist.md`, `plugin/skills/images/SKILL.md`, `website/content/cli-reference.md`.
- Interfaces: none.
- Tests: Docs and website checks.
- Command: `go test ./internal/cli/ -run Docs -count=1 && go test ./plugin/... -count=1 && go test -tags terraform ./internal/infra/tf/ -count=1`, then `npm run check` in `website/`.
- Red step: a pin test that greps the tree for "that repository's build account" fails until the sweep.
- Depends on: I1, A2, E3 (the producers are gone before the cover stops recognising them).
- Commit: `docs: a catalog build is the project's, everywhere it is said`
- Reviewer tier: opus, independent review (`SECURITY.md` and the cover).

## Parallel execution

**The edges, with the reason for each kept one:**

- A2, A3, R1, B1 need A1: the key and condition are the shared interface, but A1 is small and the others also read its behaviour (the fallback), so a contract would be as large as A1.
- B1 needs D1: the call stops sending an App ID only once the service answers without one (behaviour, deployed together).
- B1 needs G1: `admitEntry`'s signature.
- E1 needs D1: both edit the credentials service's wire and server tests.
- E2 needs B1: B1 removes the last caller of what E2 deletes. E3 needs B1 and E1: the same.
- B2 needs A3 (it calls the migration) and R1 (it calls the resubmit R1 builds over the nightly's submit).
- I1 needs B2; I2 needs I1, A2, E3 (the cover stops recognising what they retired).

**The pass:** `planning.decoupling` reads `true`. The one candidate, B2 on R1, was tried with a contract task and an integration task: `fugaro plan graph` reported the break as no gain (tasks 4 to 5, weight 12 to 12, `improves: false`), so it was undone and the edge is kept. No contract task, no stub.

**The read:** five levels, critical path A1, A3, B2, I1, I2 (the weight is equal to D1, B1, E3, I2). This build of `fugaro plan graph` prints no estimate line, so none is quoted; an estimate would be informational and would reserve no budget.

**Levels (tasks in a level run at once):**

| Level | Tasks |
| --- | --- |
| 0 | T1, A1, G1, D1, F1 |
| 1 | A2, A3, R1, E1, B1 |
| 2 | B2, E2, E3 |
| 3 | I1 |
| 4 | I2 |

**Critical path:** A1, A3, B2, I1, I2 (or D1, B1, E3, I2, equal in weight). Sequential for a reason: B2 calls A3's migration; I2 sweeps what the others delete.

**Shared files (no level holds two writers of one file):**

| File | Level and writer |
| --- | --- |
| `internal/backend/gcp/catalog.go`, `names.go` | 0: A1 |
| `internal/credsvc/githubread.go`, `wire.go` | 0: D1 |
| `internal/credsvc/server.go`, `build.go`, `auth.go` | 1: E1 |
| `internal/cli/image_build_managed.go` | 0: G1 |
| `internal/cli/image_build_catalog.go`, `catalog_provider.go` | 1: B1 |
| `internal/cli/image_check_catalog.go`, `catalog_resubmit.go` | 1: R1 |
| `internal/cli/init_images_catalog.go` | 2: B2 |
| `internal/cli/image.go`, `imagecheck.go` | 2: E3 |
| `internal/cli/doctor.go`, `followups.go`, `gitsecret.go` | 2: E2 |
| `internal/infra/retire.go` | 0: F1 |
| `internal/infra/catalogcheck.go`, `build_identity.go`, `build_identity.tf`, `variables.tf` | 1: A2 |
| `internal/infra/tf/cover.go` | 1: A2; 4: I2 |
| `internal/infra/spec.go`, `discover.go` | 2: E3 |
| `internal/cli/update_catalog_stale_test.go` | 2: B2; 3: I1 |
| `internal/cli/testdata/laconic_allowlist.txt` | 3: I1 |

## Contract changes anticipated

None: the plan holds no contract task.

## Considered and declined

- Keeping per-repository build accounts "narrowed" (D1202): declined by the owner's ruling.
- A project-secret mount for builds (D3814 option b): no build needs one.
- A contract between R1 and B2: no gain on the read (above).
- A one-time script to move the records: `update` does it (the HARD RULE).
