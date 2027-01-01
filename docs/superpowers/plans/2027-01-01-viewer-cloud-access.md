# Viewer cloud access: implementation plan (#7654)

> **For agentic workers:** use superpowers:executing-plans, task by task.

**Spec:** `docs/superpowers/specs/2027-01-01-viewer-cloud-access-design.md`

One PR from a fresh worktree on `origin/main` (the local `main` is behind). Each task starts with its failing tests and ends with a commit. Tests are hermetic and targeted, with no live cloud. No new flag, prompt or dependency.

### Task 1: Carry the viewers through Terraform
- [ ] Add a `viewers` output beside `launchers` in the installation module and root `outputs.tf`.
- [ ] Add `Viewers []string` to `infra.InstallationOutputs`. Nil means an older installation without the output.
- [ ] Change to `SetRoster(vars []byte, launchers, operators, viewers []string)`. An empty list removes the `viewers` key.
- [ ] Tests: extend the `SetRoster` test in `launchers_test.go` (set, then cleared) and the outputs tests. Run the `terraform`-tagged viewer tests and `terraform fmt -check`.

### Task 2: Derive the viewers in `update`
- [ ] `deriveAccess` fills `e.spec.Viewers`. A new viewer is listed unless `signInServes`; an installed one stays while they hold any project-wide role.
- [ ] `newToInstallation` also counts installed viewers, so one promoted to operator gets operator access.
- [ ] `accessDerive` and `deriveAccessAgain` return viewers too. `rosterOfNow` and `rosterForRetry` pass them on, so both the installation and Firebase roots get them.
- [ ] On a roster outage, take the viewers from the installed outputs.
- [ ] Reword `accessSignInUnread` from "new operators" to "new people".
- [ ] Tests in `update_access_test.go`, using `signInRig`:
  - login works: no viewer grant
  - login refused or unreadable: viewer granted, and never as launcher or admin
  - login works later: grant kept
  - roster outage: grant kept
  - viewer promoted to operator: `update` completes
  - viewer revoked: dropped from the list, and `update` completes
  - an installation with no `viewers` output converges

### Task 3: Revoke at once
- [ ] `userPairTakesIAM` and `projectRoles` count a project-wide viewer, so the removal is recorded for the next `update`.
- [ ] Tests: revoking a viewer who keeps a repository role removes their project IAM and records it; lowering an operator to viewer still does.

### Task 4: Messages
- [ ] `userPairDone`: any project-wide role without login gets `printOnboardingNext`.
- [ ] Pass it the new grants, so the "no cloud access" line appears only when the person has no project-wide role.
- [ ] `onboarding-instructions`: a viewer where login is off gets `OnboardingText` with `token` and `queue` false. If the login check fails, it still refuses, as today.
- [ ] Update the command help, the generated CLI reference and `laconic_allowlist.txt`.
- [ ] Tests: extend `TestOnboardingReadiness`, `TestOnboardingKeepsTheGcloudSteps` and `TestGrantWherePeopleSignIn`.

### Task 5: Docs and checks
- [ ] Add the risk above to "Signing in without gcloud" in `SECURITY.md` and `website/content/security.md`.
- [ ] Add a release-note line. For operators it is only "run `fugaro update`".
- [ ] Run build, `gofmt`, vet, the tests above, `go test ./internal/cli/ -run Docs`, and the website check.
- [ ] One `security-reviewer` pass on the PR, since it touches Terraform and IAM. Critical findings block; the rest become issues. No CI run or merge to `main` without your word.

**Check first in review:** a plan that deletes a viewer's grant must never stop `update`. Promotion and revoke are the two cases most likely to do it.
