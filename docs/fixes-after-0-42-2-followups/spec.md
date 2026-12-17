# Follow-ups after job-model P4 and fixes-after-0.42.2

Owner: Dimi Paun. Written 2026-12-17 from the owner's words: "create spec for issues 5816 5817 5825 5826 5827", the five issues below, as filed, unchanged.

## Issues

### #5816: Stale provider wording after job-model P4

- internal/credsvc/identity_scope.go:482: the comment says the pairing gate is Admits, the provider and allow_repos; drop the provider.
- docs/shared-jobs-default/contract.md:18 and :94 still describe per-forge standard-<provider> defaults.
- Test names TestAdmitsStillGatesProviderAndProjectList and TestCheckJobProfileResolvesAnUnnamedWorkflowByItsProvidersDefault still say provider.
- console/docs/json-contract.md describes JSONRun.provider as the profile's; the CLI has not set it since J5d.
- sharedjob.BitbucketProfile.Provider is read only by tests.

Follow-up from job-model P4 (#5813).


### #5817: check181.sh passes removed profile flags

scripts/live-checks/check181.sh passes --provider (gone in P4, #5813) and --timeout-class (gone in P5, #5800) to project profile add, so the owner-run Check 181 fails at that step. Follow-up from job-model P4.


### #5825: update: the policy stage publishes without the project-admin check policy publish asks

`fugaro update`'s policy stage (`internal/cli/init_policy_publish.go`) publishes the policy node with no `settingsAccessGate`. `fugaro project policy publish` asks that gate first. So an operator who isn't a project admin can publish the node through `update`.

The layer stage gets the gate in docs/fixes-after-0-42-2 (D4381, task A2), which skips the publish on refusal. The policy stage is different: it carries migrations `update` must apply (HARD RULE), so a skip there leaves an installation unconverged.

**Expected.** Decide how the policy stage treats a caller the roles refuse, without leaving a release's migration unapplied. Then update `docs/roles-scopes/spec.md` ("What the role check does not cover yet") and the `settings_access.go` header.

Follow-up from docs/fixes-after-0-42-2 (F6, D4381).



### #5826: No-prompt: the typed confirmations left on deletes (repos rm, allow-list removal, policy publish --delete)

Three typed confirmations remain, against the no-prompt policy (`docs/no-prompt-policy/spec.md` §1):

- `fugaro project repos rm`: `confirmRemoval`, strict while a run is in flight (D2407).
- The allow-list removal in `internal/cli/project_enroll.go`: `confirmRemoval`.
- `fugaro project policy publish --delete`: `confirmRemoval` in `internal/cli/project_cmd.go`.

Also `confirmTypedStrict` in `init_policy_migrate.go` (D846). The no-prompt lint keeps these in `pendingSites`, and the only basis it cites is "the ruling of 2026-11-06", which no document records.

**Expected.** Replace each with what the policy allows: a refusal printed with the fix, or a fence that keeps the deletion to the owner's own session. A delete that would remove a job under a running execution (D2407) needs that fence designed, not a prompt.

Follow-up from docs/fixes-after-0-42-2 (F23, D4385). `repos add`'s confirmation is removed there (D4384, task C1).



### #5827: accounts rm leaves the account's token in the credentials bundle

`fugaro accounts rm` deletes the account's Secret Manager secret (`accountsRmDeleteSecret`, `internal/cli/accounts_rm.go`). It leaves the account's `claude-oauth-token-<acct>` entry in the credentials bundle, the entry `accounts add` (`accountsAddBundleWrite`) and update's account copy write.

So a removed account's token stays in the bundle: `creds ls` shows it, and the service can still serve it.

**Expected.** `accounts rm` also removes the bundle entry through the bundle's one writer (`bundleAddVerified`). It refuses, naming the cause, while a pool or route still names the account. It must stay safe for in-flight runs: model credentials are re-read per call by running cascades.

`fugaro creds rm` covers only the Bitbucket family (docs/fixes-after-0-42-2, D4386).

Follow-up from docs/fixes-after-0-42-2 (F17, D4386).


