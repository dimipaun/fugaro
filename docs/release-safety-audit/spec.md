What this repo does: Fugaro runs a coding agent's task as one short-lived Cloud Run job in the user's own GCP project, driven by a Go CLI (internal/cli, 1,299 files). A runner inside the job claims an identity from a credentials service, edits code and opens a PR. I assumed a small team and a handful of installations. I read only the paths where a mistake stops every user: release, update, the identity claim and CI. The findings come from what broke today and what I checked against origin/main afterwards, not a line-by-line read.

Must fix

1. A release shipped with every cloud run broken (scripts/release-rehearsal.sh)
   - What this is: Before a tag, the rehearsal builds the repo's go image in a sandbox project.
   - Problem: It never starts a run. A grep finds no launch in the file. So 0.32.0 went out with a runner that claimed its identity twice, and no one found out for hours.
   - Fix: After the image builds, launch one tiny run in the sandbox and require it to reach ready. That is one extra job in a build that already exists.
   - If we skip it: The next release can break every run the same way.
2. update stops the whole upgrade for one repository (internal/cli/init.go, 8,136 lines)
   - What this is: update walks the project's repositories in stages.
   - Problem: A refused repository (wrong branch, or a 403 on listing jobs) marked 17 later steps "not run" for all, including the image rebuild. This is how today's three-hour outage started. 0.32.1 fixes the wrong-branch case, and the 403 case is being fixed now.
   - Fix: Fail a stage per repository, never for the whole project. Add one test where one repository is refused and the others still converge.
   - If we skip it: Any single permission error blocks everyone's upgrade.
3. A panic hides the rest of a test package (internal/cli/safetext.go:35)
   - What this is: ErrorText(err) calls err.Error().
   - Problem: Tests call it with nil when an expected refusal doesn't happen. That panics and aborts the package, so every test after it never reports. That is why CI showed a "second wave" of failures.
   - Fix: Return an empty string for nil.
   - If we skip it: One broken test hides dozens of others.

Should fix

4. The enterprise Terraform roots are never validated in CI (.github/workflows/ci.yml:346)
   - What this is: The terraform job validates only deploy/terraform/gcp/roots/*.
   - Problem: ee/keyservice/terraform/services fell out of sync (a stale depends_on), and my own wrong "fix" passed every test because the test only read text. The root did not even load.
   - Fix: Add the ee roots to the same validate loop. Note: edit .github/workflows only through docs/pending-workflows/.
   - If we skip it: The same mistake will recur.
5. Individually green PRs left 36 red tests (landing process)
   - What this is: Each PR is checked with its own tests and the Docs tests.
   - Problem: Twenty merges in one evening each changed a shared rule (lifted keys, removed flags, an identity change), and the combined tree broke 36 tests.
   - Fix: After a batch, run the CI shards before the next batch, not once at the end. At minimum, run cli-update and scripts-live shards.
   - If we skip it: Red main blocks launches for hours after each big batch.
6. The CLI test package is too slow and too env-bound (internal/cli)
   - What this is: About 25 minutes in full on a quiet machine, over 75 on a loaded one.
   - Problem: Some tests give a false red when CLAUDECODE is set, because agent-session guards fire. Anyone running it inside an agent gets noise.
   - Fix: Have the test helper unset CLAUDECODE once, in one place.
   - If we skip it: Developers stop trusting local test runs.
7. A flag that flips true and false on every update (credentials_service_ready, 35 files)
   - What this is: A per-repository record that says the credentials service serves it.
   - Problem: The service is on for every installation now, so the flag only adds risk. A check's restore flipped it to false, and the next update took the service's run.invoker grant away, which stopped all runs.
   - Fix: Delete it. A run to do so is queued.
   - If we skip it: One restore can again break every run.
8. Live Check 50 waits an hour on a run that already ended (scripts/live-checks/check50.sh)
   - What this is: The check polls runs ls for the run it launched.
   - Problem: A reindex makes the listing omit new runs, so the loop never sees the run end.
   - Fix: Read the run by id first. A repair run is already queued.
   - If we skip it: The check stays stuck.

Nice to have

9. Giant files (internal/cli/init.go, 8,136 lines). It holds many unrelated update stages. Splitting by stage would make reviews and conflicts smaller. Not urgent.
10. Stale numbers in docs/status.md. Counts drift between sweeps (for example "UP3 merged" while it was reverted). Generate the counts from the plans' task lists.
