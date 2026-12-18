# Follow-ups after 0.43.0, second batch

Owner: Dimi Paun. Written 2026-12-18 from the owner's words: "create spec for issues 5891 and higher", the nine issues below, as filed, unchanged.

## Issues

### #5891: No-prompt T3/T4 follow-ups: apply step, loosening flags, test and comment gaps

Follow-ups from the no-prompt T3 (#5878) and T4 (#5880) reviews. None blocking. See also #5882.

T3
- `update`'s `clearAnsweredSteps` still clears an owed policy step; use `applyStepAnswered`.
- The after-write hook exits 0 on a warned policy outcome.
- `--ask`, `--json` and `--non-interactive` are not consulted for a loosening at a terminal.
- No test for the no-terminal, no-`--yes` cut path, nor for the printed "loosens" line.
- The kept-step line says "run `fugaro apply` again".
- Stale comments; `typedRig`.
- The 140-character test assumes `selfCommand()` is "fugaro".

T4 (`managed_untrusted_test.go`)
- Stale test comments in 8 places.
- `deleteProjectPolicy`'s `o` parameter is unused.
- `projectSyncOptions.yes` is dead.
- Assert `ok == true` where it is dropped.
- Pin `initRun.asking`'s `Pause()`.



### #5892: Removal and confirmation follow-ups: refusal length, doc doors, scoped-admin test

Follow-ups from the removal/confirmation work (T1, T2, #5826). None blocking.

- Shorten the shared gate refusal texts (several exceed ~140 characters).
- Test that a repository-scoped admin is refused `policy publish --delete`.
- The "being confirmed" precondition message names a step that no longer exists.
- The layer stage's refusal (#5890) is 151 characters when `selfCommand()` is a full path; the test pins only `fugaro`.
- `docs/project-layer.md` section 8 lists the doors the executable flag gates but omits `config rollback` and `workflow`.



### #5893: Ungated writers: update_layer_routing, retired policy keys, creds rm, accounts rm

Writers that bypass the gates the rest of the removal work added. Found in reviews of #5860/#5866.

- `internal/cli/update_layer_routing.go:291` passes `executable=true` to `publishLayer`: an ungated writer.
- `removeRetiredProfileKeys` writes the published policy without the project-admin check `policy publish` asks (cf. #5825).
- `fugaro creds rm` removes the bundle entry but does not disable the Secret Manager copy itself (U4).
- `fugaro accounts rm` leaves the account's `--review-signing` bundle entries behind (cf. #5827).



### #5894: SECURITY.md and credsvc tests still describe the retired shared-project-job refusal

Stale wording after the base-profile-job admission (#5854) and the allow-list fence drop.

- `SECURITY.md:159` still describes a "shared project job" refusal; line 36 still names `FUGARO_SHARED_JOB_ACCOUNTS`. Change the doc and its pinned test together; regenerate `website/content/security.md`.
- The credsvc tests changed in #5870 keep names and docs that describe the old no-catalog refusal.



### #5895: K2 live-check script follow-ups

Follow-ups from the K2 review (the live-check script retired with Check 181, #5865/#5876). None blocking.

- Dry-driver test: a refusal that does not name `fugaro runs ls`.
- Wait for run 1 to settle before step 5.
- Dead `grep "to confirm"` guards remain.



### #5896: repos add bulk: test gaps

Test gaps in `repos add` (bulk, #5864/#5867/#5871). None blocking.

- A bulk add that admits zero repositories: the refusal.
- A typed prefix beats the allow-list.
- Bulk "no policy is published".
- A nested name.
- A pattern plus a bare name in one call.



### #5897: Flaky scripts-live shards and TestUpdateConvergesTheReleaseBehind under load

The `scripts-live` shards of the full CI are timing-sensitive under load. Seen on v0.43.0's release gate:

- A scheduled `ci` run (50276998419) failed `scripts-live-0..3`, a different script test each time, and failed again on a rerun of the failed jobs; a fresh dispatched full run on the same commit was 33/33 green. The first pinned run also failed `scripts-live-5` (Check 740).
- `go test ./scripts/` times out locally on a loaded machine (Checks 341, 343, 670).
- Affected tests named so far: Checks 740, 760, 343 and the reports-schedule checks.

A flaky shard makes the release gate read `test` as failed for a sha that is green. Make these tests deadline-based, not sleep-based, or run them with fewer parallel shards. Also: `TestUpdateConvergesTheReleaseBehind` is intermittent.



### #5898: console: source-new-reads nested-depth test fails on main

`console/test/unit/source-new-reads.test.ts > the caps a feed is read under > counts a line nested deeper than a recursive serializer can write` fails on `main` (the same without #5886). It was not in the v0.43.0 `console-windows` failure. Looks Node-version or environment dependent; check it on Node 22 and on the Windows runner.



### #5899: Older edges: untyped accounts add on model_routing, agent.oauth_token rung, review notes

Open edges noted during the 0.43.0 work, one line each.

- `accounts add NAME` untyped on a `model_routing` project does the wrong thing (no type asked or refused).
- `agent.oauth_token` as a per-run rung of the credential cascade is not wired.
- Review notes B2, B3, P1, A1 and E4 and S2's wording from the job-model reviews are still unfiled.


