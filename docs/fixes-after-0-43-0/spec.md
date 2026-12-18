# Follow-ups after 0.43.0

Owner: Dimi Paun. Written 2026-12-18 from the owner's words: "create spec for 5889 5882 5881 5859 5853 5807", the six issues below, as filed, unchanged.

## Issues

### #5889: creds set: a replaced Bitbucket token keeps its broken mark, so its name stays out of service

On 0.43.0, replacing an expired Bitbucket token with `fugaro creds set` leaves the name marked `broken`, and nothing a person runs clears it.

What happened:

1. A workspace token `bitbucket-token--<name>` expired. The service got a 401 and marked it `broken`.
2. A new token was created at Bitbucket and stored under the same name with `fugaro creds set bitbucket-token--<name> --type workspace --coverage '<ws>/*' --expires …`. The command checked it against Bitbucket and wrote bundle version 7. `fugaro update` published it.
3. Runs worked, but only because the untyped `bitbucket-token` (the #5185 workaround, holding the same new value) served them. `fugaro creds ls` still shows `bitbucket-token--<name>` as `state: broken`, two days later.
4. `fugaro creds rm bitbucket-token` now refuses, correctly, because only a broken token would be left to cover the repositories.

The runbook (§11) says this is by design: "a token stored under a name that is already marked broken is a token that name still refuses". The ways out are to store the token under a new name and `creds rm` the old one, or to delete `creds/tokens/<name>` from the database by hand. So rotating an expired token, the most common reason a token is marked broken, needs a rename or a manual database edit, and `creds set` gives no hint of it.

Expected: `fugaro creds set` on a name marked `broken` clears the mark when its own check against Bitbucket passes, the same check that already gates the write. The new value is proven good, so keeping the old value's mark helps no one. Failing that, `creds set` should say that the name stays out of service and name the way out, and `fugaro creds ls` should say the same next to a `broken` token whose value changed after it was marked.

Related: `creds rm`'s refusal names a `gcloud secrets versions disable` line for the untyped token's Secret Manager copy. That is a manual repair step, which `update` or `creds rm` could do itself.



### #5882: Follow-ups from #5877 (no-prompt T9) and the T3 half

Follow-ups from #5877 (managed apply asks nothing, no-prompt T9) and the T3 half (#5878, #5880). None blocking.

- `internal/managed/apply.go:712`: stale clause "a confirmation the person declined".
- `Request.confirm`'s `hash` parameter is now unused; remove it.
- `internal/cli/managed_apply.go` ~470: comment line above `managedConditions` over width.
- `TestManagedApplyAsksNothingAtTheTerminal` never asserts `err == nil`.
- The managed apply info line is over 140 chars (full sha256); print a short hash.
- `confirmStageWrite` still prints "⚠ CONFIRM … confirmed by this run's own answer" though it reads nothing; the owner saw it as a prompt. Drop the banner, keep one info line.
- With no terminal, check the "this publish loosens …" note no longer prints before the "migrated without your local edits" warning (#5878).
- `docs/policy-migration.md` (~47, 55, 64, 137, 267) and `docs/multi-model.md:88` still promise a typed project name (fixes-after-0-42-2-followups T5).



### #5881: Follow-ups from #5874 (allow-list fence dropped)

Follow-ups from #5874 (credsvc: an absent `budget.allowed_models` applies no model rule; owner's ruling of 2026-12-17). Round-2 review nits, comment-only unless noted.

- `internal/gateway/service.go` ~1471-1480: the `ErrorRequestRefused` case comment still names a project with no list as the likely cause; say a list changed under a running run, or a tool, shape or `max_tokens` rule.
- `internal/credsvc/wire.go` ~457-460: the `ErrorRequestRefused` comment should say "a model the published list does not name".
- Rewrap long comment lines in `internal/credsvc/forward.go` ~1680 and `internal/runner/routing.go` ~63; drop the "no longer a condition" aside in `internal/cli/init_provider_served_test.go` ~67.
- Test gap: the no-list forwarding subtests do not assert the served call's audit line.
- The run's halt text for `request_refused` is generic ("check budget.allowed_models and this call's model, tools and max_tokens"); print the service's own reason, as `identity_refused` does since #5854.



### #5859: follow-ups from #5854 and the sandbox Check 980 session

- The CLI adds \"Launch a new run\" by matching the text \"new run id\" in the service message; use a shared constant or a refusal code.
- Service refusal sentences people now see carry decision tags (R5, R6, R19): laconic pass.
- DefaultEntry dropped the e.Name != \"\" guard: confirm policy decode refuses an empty entry name.
- The drift test compares published ProfileJobEntries, not infra.ProfileJobs (an unpublished local catalog fails closed).
- The ticket refusal audit line carries no reason (AuditEvent has no field).
- repos add ignores the entry's own github_app_id (project_enroll_converge.go reposEnrolmentEntry).
- update skips the Firebase root when the credentials service's issuer_minter grant is missing (firebaseSkip).
- update and doctor do not say that a withheld default catalog entry blocks every launch.
- The firebase apply line printed \"0 creates\" for a plan of 1 create, 1 delete.
- apply prints the digest twice (image@sha256:x@sha256:x).
- The plan review labels a grant \"to 0\" (count index where the member belongs).
- An update with no terminal (Check 980) exits 1 on a plan it would apply at a terminal.


### #5853: update on a fresh machine stops while runs are in flight (no claim time recorded)

From #5846: with no saved tfvars and no credentials_service.repo_claim_deployed_at, any run in flight stops the whole update, even when the live service already runs this release. That conflicts with the rule that update is safe while runs are in flight. Option: read the live service image and carry the block at it.

Also from #5846: on a fresh workdir an agent session or a development build still writes no block for a recorded service, so prevent_destroy stops the plan with no clear line; ensureIntakeBlock with no images stage has the same shape. No test pins the zero-instant skip for a dated launch record.


### #5807: schemas: TestSettingsSchema fails on main

`exclude_repos` and `exclude_project_uuids` registry rows have no `keyDefaults` entry, so `schemas`' `TestSettingsSchema` fails on `origin/main`. Found while landing #5800; predates it.

Follow-up from job-model P5 (#5800).

