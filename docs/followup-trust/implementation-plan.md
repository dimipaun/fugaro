# Implementation plan: who a follow-up listens to

Builds [spec.md](spec.md) as amended by [reconciliation.md](reconciliation.md).

**Status: nothing is implemented. No task is approved; each needs the owner's explicit go.** Shaped by D5530 (the run asks the credentials service) and D5531 (only the Bitbucket check runs first).

## Conventions

- `CLAUDE.md`, `.claude/rules/tests.md` and `.claude/rules/credentials-service.md`. A name below that is not in the code today is new.
- **Always:** the named tests, plus `go build ./... && gofmt -l . && go vet ./...`, and `go test ./internal/cli/ -run Docs -count=1` when a doc or schema changes. **Ask first:** a record field this plan does not name, a new dependency. **Never:** a new key in `followup` or in the policy, a role or address in the route's answer, a question to the user, a `.github/workflows` edit, a live cloud action by an agent, a real account ID in a fixture.
- `website/content/cli-reference.md` and `website/content/security.md` are generated (`internal/clidoc`): regenerate them, never edit them by hand.

## Global constraints and review focus

- The pull request's author and Fugaro's own identities never count, and with no known author nobody does (T4's `TestNobodyIsAskedAboutTheAuthor`).
- Only stored grants count: an offboarded budget admin stops at once (T6's `TestABudgetAdminNeedsAGrant`).
- `followup.allow_public` is unchanged. Strangers cannot push out a collaborator (T2's `TestCollaboratorsAreAskedFirst`), the service is asked about everyone (T4's `TestTheServiceIsAskedInBatches`), and a cap that was hit is reported (T4's `TestAHitCapIsReported`).
- A read that fails is an error and never "nobody"; a definite refusal is "nobody", with its cause (T4's `TestAHostThatFailsStopsTheRun`, `TestARefusedHostCountsNobody`).
- No role, address or name leaves the service (T6's `TestTheAnswerNamesNoPerson`).
- A run asks about its own repository only (T6's `TestARunIsAnsweredForItsOwnRepository`, T3's `TestReviewersOfAnotherRepositoryAreRefused`).
- Every line a person reads is at most 140 characters, and names are escaped with `followup.MarkdownName`.

## Slice 1: `shape`

### C1: the shapes the parts share
- The contract: small, first, and reviewed as hard as the strictest task built on it.
- Acceptance: the types below compile, and the map's reader works: an absent node is an empty map, an unknown field is ignored, and an ID held by two people has no holder. `contract.md` says what each side may rely on.
- Files: `internal/gitprov/trust.go` (new), `internal/gitprov/gitprov.go`, `internal/creds/followuptrust.go` (new), `internal/access/accounts.go` (new), `internal/access/accounts_test.go` (new), `internal/access/access.go`, `internal/gitprov/kinds_test.go`, `internal/budget/rules/access_test.go`, `docs/followup-trust/contract.md` (new).
- Size: nine files, three of them tests; `access.go`'s comment says only `store.go` reaches the database, `kinds_test.go` lists every file that names a host, and `access_test.go` pins that no client token reads the node; types and one short reader. The reader is real, so no stub is left.
- Reuses: `access.Read`'s ETag read; `creds.RunProjectsPath`'s file as the pattern.
- Interfaces: produces
  - `gitprov.Comment.AuthorUUID string` (`author_uuid,omitempty`) and `Comment.Bot bool` (`bot,omitempty`);
  - `type gitprov.HostTrust struct { Reasons map[string]string; Refused string; NotAsked int }`, keyed by `AuthorID`, with `ReasonWriteAccess` (`write_access`) and `ReasonDefaultReviewer` (`default_reviewer`), and `NotAsked int`, the authors past the adapter's cap. `Refused` is the cause of a definite refusal, one line with no response body;
  - `type gitprov.TrustReader interface { HostTrust(ctx context.Context, comments []Comment) (HostTrust, error) }`. An error is a passing failure and may be asked again;
  - `creds.FollowUpTrustPath` (`/v1/followup/trust`), `FollowUpTrustRequest{IDs []string}` (`ids`), `FollowUpTrustAnswer{Trusted []string}` (`trusted`), `MaxFollowUpTrustIDs` (100);
  - `access.PathAccounts` (`config/admin/git_accounts`), `type Account struct { User, GitHub, Bitbucket string }` (`user`, `github`, `bitbucket`), `type Accounts struct { List []Account; ETag string }`, stored as `{"accounts": [...]}`; `func ReadAccounts(ctx context.Context, db *rtdb.Client) (Accounts, error)`; `func (a Accounts) Holder(provider, id string) (user string, ok bool)`.
- Tests: `TestReadAccounts` (absent, an unknown field, a bad known field is an error), `TestTwoHoldersIsNoHolder`.
- Command: `go test ./internal/access/ -run 'Accounts|Holder' -count=1 && go test ./internal/gitprov/ ./internal/budget/rules/ -count=1 && go build ./...`
- Red step: `TestTwoHoldersIsNoHolder` does not compile.
- Depends on: none.
- Commit: `feat(followup): the shapes of who a follow-up listens to`
- Reviewer tier: opus; a wire format and a node beside the roster.

### T1: every author's reason is shown
- Acceptance: `followup.Trust` allows an author by its list, by `Roles` or by `Host`, in that order; the first two keep the `Collaborator` check and `Host` does not. `Undecided` returns the comments left out for trust alone, and none when the pull request's author is unknown. `comments.json`, the record, the report, `diagnose` and its JSON carry each author's reasons; with today's list alone every reason is `listed`. The report reads `**Comments used:** 6, by Ana (3, write access), Mia (3, Fugaro role)`; after comments left out it adds `Once someone counts, ask them to comment again: earlier conversation comments are not read later.` No text says "outside the trusted list".
- Files: `internal/followup/trust.go`, `internal/followup/trust_test.go`, `internal/followup/select.go`, `internal/followup/select_test.go`, `internal/followup/snapshot.go`, `internal/followup/snapshot_test.go`, `internal/followup/prompt.go`, `internal/followup/prompt_test.go`, `internal/followup/testdata/prompt_*.golden`, `internal/runner/followup.go`, `internal/runner/followup_test.go`, `internal/runner/testdata/fucomment_*.md`, `internal/runner/report.go`, `internal/runstore/runstore.go`, `internal/runstore/runstore_test.go`, `schemas/result.schema.json`, `schemas/run-summary.schema.json`, `internal/cli/diagnose.go`, `internal/cli/diagnose_test.go`, `internal/e2e/cloud_test.go`.
- Size: eighteen files, eight of them tests, and eleven golden files; one field from the selection to each place that shows it, and the schemas refuse a field they do not name.
- Reuses: `Select`'s own reason switch for `Undecided`; `followUpOf`'s redaction; `displayName`.
- Interfaces: produces `Trust.Roles map[string]bool`, `Trust.Host map[string]string`, `func (t Trust) Reason(c gitprov.Comment) string` (empty when not allowed), `func Undecided(all []gitprov.Comment, since time.Time, t Trust) []gitprov.Comment`, `Selection.AuthorReasons map[string][]string`, and on `runstore.FollowUp`: `AuthorReasons map[string][]string` (`author_reasons,omitempty`) and `TrustNotes []string` (`trust_notes,omitempty`, at most 3), which T4 fills. The words are `listed`, `fugaro_role`, `write_access`, `default_reviewer`. Two accounts with one display name keep both reasons.
- Tests: `TestReasonOrder`, `TestHostNeedsNoAssociation`, `TestUndecided` (each earlier omission reason, an unknown author), `TestSnapshotReasons`, `TestFollowUpReportNamesReasons`, `TestDiagnoseFollowUpReasons`. `TestFollowUpUnknownPRAuthor` asserts that a line is absent by its old words: point it at the new ones.
- Command: `go test ./internal/followup/ ./internal/runstore/ ./schemas/ -count=1 && go test ./internal/runner/ -run 'FollowUpReport|FollowUpUnknownPRAuthor|FollowUpCommentHandBack' -count=1 && go test ./internal/cli/ -run 'Diagnose.*FollowUp|FollowUpLine|Docs' -count=1 && go test ./internal/e2e/ -run 'TestCloudFollowUpOnePR' -count=1`
- Red step: `TestFollowUpReportNamesReasons` finds no reason.
- Depends on: none.
- Commit: `feat(followup): say why each author counted`
- Reviewer tier: opus; it edits an agent's prompt and the trust decision.

## Slice 2: `host`

### T2: GitHub says who can write
- Acceptance: R6. The adapter answers `write_access` for an author whose `GET /repos/{owner}/{repo}/collaborators/{username}/permission` says `write` or `admin` and whose `user.id` is the comment's `AuthorID`. A 404 for one person is no access. A 403 that is not a rate limit is `Refused`, and keeps the reasons already found. Everything else is an error: a rate-limit 403, 401, 408, 429, 5xx, the network. At most 50 authors are asked about, collaborators first and then the newest; bots and authors with no ID never.
- Files: `internal/gitprov/github/trust.go` (new), `internal/gitprov/github/trust_test.go` (new), `internal/gitprov/github/comments.go`, `internal/gitprov/github/github.go`, `internal/gitprov/github/github_test.go`, `internal/gitprov/github/merge.go`.
- Size: six files, two of them tests; `github.go` holds `restUser`, which gains the type, and `merge.go` the rate-limit test to share.
- Reuses: `httpjson.StatusError`, and not `definite`, which takes a 401 for an answer; `mergeError`'s rate-limit test, moved to one helper both call.
- Interfaces: consumes C1's `TrustReader`; fills `Comment.Bot` from `__typename` (GraphQL) and `type` (REST).
- Tests: `TestHostTrustGitHub` (write, admin, read, none, 404, a renamed login), `TestCollaboratorsAreAskedFirst`, `TestBotsAreNotAskedAbout`, `TestARateLimitIsAPassingFailure`, and `var _ gitprov.TrustReader = (*Provider)(nil)`.
- Command: `go test ./internal/gitprov/github/ -count=1`
- Red step: the assertion does not compile.
- Depends on: C1 (interface).
- Commit: `feat(github): people who can write count in a follow-up`
- Reviewer tier: opus; it decides who steers an agent.

### T3: Bitbucket says who reviews
- Acceptance: R7. The adapter answers `default_reviewer` for an author whose UUID, or `account_id` where the answer has one, is an effective default reviewer's; all pages, once per call. An `app_user` never matches. A 403 or 404 is `Refused`, and so is the 400 (`call_not_allowed`) of a proxy that does not know the call yet, with that cause; any other failure is an error. The proxy carries `GET .../effective-default-reviewers` with `pagelen` and `page` only, as a read, for a run's own repository, and refuses it for any other, for a person (`Identity.Person`) and for a build or review run (`Identity.ReadOnly`).
- Files: `internal/gitprov/bitbucket/trust.go` (new), `internal/gitprov/bitbucket/trust_test.go` (new), `internal/gitprov/bitbucket/comments.go`, `internal/gitprov/bitbucket/comments_test.go`, `internal/gitprov/bitbucket/bitbucket_test.go`, `internal/gitprov/bitbucket/testdata/default_reviewers.json` (new), `internal/gitproxy/rules.go`, `internal/gitproxy/rules_test.go`, `internal/credsvc/bitbucketproxy.go`, `internal/credsvc/bitbucketproxy_test.go`.
- Size: ten files, six of them tests or fixtures; the adapter's call is refused until the proxy names it, so they land together.
- Reuses: `listComments`' paging; `restCall`, `allowedParams` and `queryURL`.
- Interfaces: consumes C1's `TrustReader`; fills `Comment.AuthorUUID` and `Comment.Bot`. Produces `gitproxy.CallDefaultReviewers` (`default_reviewers`).
- Tests: `TestHostTrustBitbucket` (repository and inherited, two pages, no `account_id`), `TestAnAppIsNoReviewer`, `TestReviewersRefused` (403, 404, the proxy's 400; a 429 is an error), `TestReviewersOfAnotherRepositoryAreRefused`, `TestOnlyAWritingRunReadsReviewers` (these two in `rules_test.go`), `TestDefaultReviewersURL`.
- Command: `go test ./internal/gitprov/bitbucket/ ./internal/gitproxy/ -count=1 && go test ./internal/credsvc/ -run 'BitbucketRoute|BitbucketProxy|DefaultReviewers' -count=1`
- Red step: `TestReviewersOfAnotherRepositoryAreRefused` has no such call to name.
- The fixture is written from Check 1850's field names, with invented values.
- Depends on: C1 (interface); O1 (data: whether the token may read this at all, and the answer's fields).
- Commit: `feat(bitbucket): default reviewers count in a follow-up`
- Reviewer tier: opus; it opens a call in the credential proxy.

## Slice 3: `role`

### T5: link a person to their accounts
- Acceptance: R5. `fugaro user link user:EMAIL --github ID --bitbucket ID` (at least one) writes the map and `fugaro user unlink user:EMAIL` drops the person. Refused, with nothing written: a caller the roster places who is not a project-scope admin, an agent's session, an ID linked to someone else, a malformed ID. A caller neither the roster nor this machine places is let through to the database's own check, as `userPairJudge` does. A person with no stored operator or admin grant at any scope is linked with one line: `Linked. It counts once they are an operator or admin: fugaro user grant` (on a linked workspace project, `installationMemberDoor("grant")`'s command). An address is matched against the map with `access.SameAddress`, so another case is the same person. Unlinking a person with no link says so and writes nothing. A linked workspace project admits both. `user ls` shows the accounts, and its JSON gains `git_accounts`, always an array.
- Files: `internal/access/accounts_write.go` (new), `internal/access/accounts_write_test.go` (new), `internal/cli/user_link.go` (new), `internal/cli/user_link_test.go` (new), `internal/cli/user.go`, `internal/cli/user_ls.go`, `internal/cli/user_ls_me_test.go`, `internal/cli/root.go`, `internal/cli/report_exempt.go`, `internal/cli/report_census_test.go`, `internal/cli/report_json_fixtures_test.go`, `internal/cli/managed_require_test.go`, `internal/cli/noprompt_harness_test.go`, `internal/cli/docs_desktop_console_test.go`, `website/content/cli-reference.md`, `console/docs/json-contract.md`, `docs/desktop-console/spec.md`, `scripts/live-checks/lib/fugaro-surface.tsv`, `internal/gitprov/kinds_test.go`, `console/test/fixtures/members.json`, `console/src/main/ipc.ts`, `console/test/unit/ipc.test.ts`.
- Size: twenty-two files, twelve of them tests or fixtures; the console never runs either command, as with `user grant`; the repository's censuses force one line each for a new command.
- Reuses: `userPair`'s checks in its order, without `installationMemberRefusal`; `userPairWrite`'s ETag loop; `userPairMember`; `access.EffectiveAtProject` with the implicit admins for the caller; `access.FindMember` and `access.Self` without them for the linked person, so an address in another case is the same person; `validate.go`'s account ID rule for `followup.trusted`.
- Interfaces: consumes C1's `Accounts`. Produces `func WriteAccounts(ctx context.Context, db *rtdb.Client, list []Account, etag string) error`.
- Tests: `TestUserLink` (each host, both, a relink, a lost race), `TestUserLinkRefusals`, `TestUserLinkOnALinkedProject`, `TestUserUnlink`, `TestUserLsShowsAccounts`. The new test files carry `//fugaro:labels`.
- Command: `go test ./internal/access/ -run Accounts -count=1 && go test ./internal/cli/ -run 'UserLink|UserUnlink|UserLs|FencedCommandRefuses|EveryManagedCommandResolves|EveryWritingCommand|EveryCommandRunsWithClosedStdin|EveryCommandIsOnTheReporter|EveryMutatingCommand|JSON|Laconic|Docs' -count=1 && go test ./internal/testlabels/ -run OptedIn -count=1 && go test ./scripts/ -run TestLiveCheckCLISurface -count=1 && go test ./internal/clidoc/... ./internal/gitprov/ -count=1 && (cd console && npm run test:unit -- --maxWorkers=2 test/unit/schema.test.ts test/unit/ipc.test.ts)`
- Red step: `TestUserLink` finds no such command.
- Depends on: C1 (interface).
- Commit: `feat(user): link a person to their git accounts`
- Reviewer tier: opus; a write beside the roster.

### T6: the service says who holds a role
- Acceptance: R3 and R4. `POST /v1/followup/trust` answers, for a verified run identity, which of at most 100 IDs belong to one person whose stored grants make them operator or admin on the run's own repository (R4). The provider and repository come from the identity. The roster, the map and the policy are read on every call. An unreadable one answers 503; none at all answers an empty list. More than 100 IDs, or an empty one, is a 400. An ID in an unknown form counts for nobody, and so does an address the roster spells two ways (`access.ErrAmbiguousMember`). A run with no branch, which every review run is, and every other class of caller are refused by name. No published policy is an empty list, unlike `runProjects`. A Bitbucket project covers nothing where no token covers it, which `serviceProjects` already answers, or where the installation has no token at all: a resolver wrapped around `serviceProjects` answers `bbtokens.ClassNoToken` with the zero project, so the person's other grants still count. Every other failed lookup, throttled, broken and unconfirmed included, answers 503. The host's kind is read off the identity and never spelled. A deployment with no database answers an empty list, and one with `Config.FollowUpTrust` unset answers 503. Every answer and refusal leaves one audit line, with no ID in it, under the run, repository and job. The purpose joins `callerWithoutJobPurpose`, for the caller refused by name. The line names no credential, so `Auditor.checked` stops requiring one on this purpose's `ok` line; the purpose does not join `credentiallessPurpose`, which would refuse the run and the job.
- Files: `internal/credsvc/followuptrust.go` (new), `internal/credsvc/followuptrust_test.go` (new), `internal/credsvc/server.go`, `internal/credsvc/scope_installation.go`, `internal/credsvc/audit.go`, `internal/credsvc/audit_test.go`, `internal/credsvc/wire.go`, `internal/credsvc/localruns_test.go`, `internal/credsvc/slip_test.go`, `internal/cli/credentials_serve.go`, `docs/local-runs/contract-local-claim.md`, `.claude/rules/credentials-service.md`.
- Size: twelve files, four of them tests; a route is named in each of the service's tables.
- Reuses: `runProjects` for the shape; `refuseOutsider`; `serviceProjects` for project scopes; `RTDBAccess`; `launchScope.accessInput`'s way of building the input.
- Interfaces: consumes C1's `Accounts`, `ReadAccounts` and wire types. Produces `PurposeFollowUpTrust` (`followup_trust`) and `Config.FollowUpTrust`, holding the records and the map's reader.
- Tests: `TestFollowUpTrust` (operator, admin, viewer, unlinked, two holders, an address in another case, a project scope, another repository's grant, an unadmitted repository, an unknown ID form, an address spelled two ways), `TestABudgetAdminNeedsAGrant`, `TestARevokedRoleStopsAtOnce`, `TestFollowUpTrustRefusesOtherClasses` (as `TestRepoProjectRouteRefusesOtherClasses`, and a review run), `TestTheAnswerNamesNoPerson`, `TestARunIsAnsweredForItsOwnRepository`, `TestFollowUpTrustUnreadable` (the roster, the map, the policy, a throttled token, an unconfirmed one), `TestFollowUpTrustBounds`.
- Command: `go test ./internal/credsvc/ -run 'FollowUpTrust|ABudgetAdmin|ARevokedRole|TheAnswerNames|ARunIsAnswered|LocalRun|LocalRecord|ServedRoutes|Audit' -count=1 && go test ./internal/localrelay/ -count=1 && go test ./internal/cli/ -run 'CredentialsServe|Docs' -count=1`
- Red step: `TestFollowUpTrust` gets a 404.
- Depends on: C1 (interface).
- Commit: `feat(credsvc): tell a run which commenters hold a role`
- Reviewer tier: opus; a new route in the credentials service.

## Slice 4: `join`

### T4: a follow-up asks who counts
- Acceptance: R1, R9 and R10. `prepareFollowUp` asks about undecided authors only: the service first, then the host, when its adapter is a `gitprov.TrustReader`. No undecided author, no call. Authors with no ID are never asked about, each ID is asked once, and the service is asked only about authors who pass the `Collaborator` check, which every Bitbucket author does: this file names no host. Each ask gets three attempts (`prAttempts`, `RetryDelay`), then the run stops, as an unreadable comment list does. A refused host, a service without the route and a job with no service address count nobody, and each leaves one line in `trust_notes`, the report and the log. Authors past the host's cap leave a line too. `SECURITY.md` states the GitHub, role and list rows and the residuals (R3, U4, an agent using a person's own account), in each place it states the rule, "Keep `followup.trusted` to people with write access" included; T7 adds the Bitbucket reviewers.
- Files: `internal/runner/trust.go` (new), `internal/runner/trust_test.go` (new), `internal/runner/followup.go`, `internal/runner/report.go`, `internal/creds/followuptrust_client.go` (new), `internal/creds/followuptrust_client_test.go` (new), `internal/gitprov/fake/fake.go`, `SECURITY.md`, `website/content/security.md`, `website/src/pages/security.astro`, `website/test/security.mjs`, `internal/cli/docs_security_test.go`.
- Size: twelve files, four of them tests; the last pins "its list is the only gate there", which stops being true, and the security page quotes `SECURITY.md` word for word and does not build when a quoted phrase is gone; one decision and the page that states it.
- Reuses: `readPRRetrying`'s loop; `ServiceRunProjects` as the client's pattern; `askRunProjects` for the address, job and tokens; `slipRouteAbsent`'s rule (404 and 405), restated in the client because it is private to the runner.
- Interfaces: consumes `Undecided`, `Trust.Roles`, `Trust.Host` and `TrustNotes` (T1), `TrustReader` and the wire types (C1). Produces `creds.ServiceFollowUpTrust` with `FollowUpTrust(ctx context.Context, ids []string) ([]string, error)` and `creds.ErrFollowUpTrustAbsent`; `fake.Provider` implements `TrustReader`.
- More than `MaxFollowUpTrustIDs` authors are asked about in batches.
- Tests: `TestWhoCounts` (each row alone; the first that matches decides), `TestNobodyIsAskedAboutTheAuthor`, `TestNoCallWithoutAnUndecidedAuthor`, `TestADeletedAuthorIsNotAsked`, `TestTheServiceIsAskedInBatches`, `TestAHitCapIsReported`, `TestAHostThatFailsStopsTheRun`, `TestARefusedHostCountsNobody`, `TestAServiceWithoutTheRouteCountsNobody`, `TestAServiceThatFailsStopsTheRun`, `TestAFirstRunAsksNobody`.
- Command: `go test ./internal/runner/ -run 'WhoCounts|IsAskedAbout|UndecidedAuthor|IsNotAsked|AskedInBatches|HitCap|StopsTheRun|CountsNobody|AsksNobody|FollowUp' -count=1 && go test ./internal/creds/ -run FollowUpTrust -count=1 && go test ./internal/e2e/ -run TestCloudFollowUpOnePR -count=1 && go test ./internal/cli/ -run Docs -count=1 && (cd website && npm run check)`
- Red step: `TestWhoCounts` leaves the reviewer's comment out.
- Depends on: C1 (interface); T1 (behaviour: `Undecided` and the reasons; and two files, `followup.go` and `report.go`).
- Commit: `feat(runner): a follow-up listens to people who have a say`
- Reviewer tier: opus; it decides who steers an agent.

### T7: the docs and the skills
- Acceptance: `SECURITY.md` says Bitbucket default reviewers count. `docs/design/v1.md` ("2. Trust", and each place that lists the fields of `comments.json` and `follow_up` or restates the rule), `docs/git-providers.md`, `docs/repo-settings.md`, `docs/dogfooding.md`, `docs/recipes.md`, the help of `fugaro run --pr` and `fugaro project trusted`, the setting's own description (unset is "nobody extra") and both skills say who counts without being listed, that `followup.trusted` is for anyone else, that `trusted: []` means nobody extra, and how to link an account. The skills keep their rules: never copy a comment into the instructions, never add an account unless asked. The next release's notes say who starts to count, and `### For operators` is `fugaro update`; linking is optional. The live checklist holds Checks 1851 and 1852. If Check 1850 dropped T3, no page names the reviewers and Check 1851 covers the role alone.
- Files: `SECURITY.md`, `website/content/security.md`, `website/src/pages/security.astro`, `website/test/security.mjs`, `internal/cli/docs_security_test.go`, `docs/design/v1.md`, `docs/git-providers.md`, `docs/repo-settings.md`, `docs/dogfooding.md`, `docs/recipes.md`, `internal/cli/run.go`, `internal/cli/project_list.go`, `internal/settings/registry.go`, `internal/settings/meta_git.go`, `schemas/settings.schema.json`, `website/content/cli-reference.md`, `plugin/skills/working/SKILL.md`, `plugin/skills/working/reference/followup.md`, `plugin/skills/setup/SKILL.md`, `plugin/skills/setup/reference/decisions.md`, `docs/gcp-live-checklist.md`, the next release's file under `docs/releases/`.
- Size: twenty-two files, no code but help and description texts; one rule in each place that states it.
- Reuses: none for a documents task.
- Interfaces: none.
- Tests: the docs tests and `plugin/`'s, which check each command a skill names.
- Command: `go test ./plugin/ ./internal/clidoc/... ./internal/settings/ ./schemas/ -count=1 && go test ./internal/cli/ -run Docs -count=1 && (cd website && npm run check)`
- Red step: none; `plugin/`'s test refuses `user link` before T5.
- Depends on: T3 (behaviour: whether reviewers count), T4 (five files: `SECURITY.md`, the website's copy and page, and their two tests), T5 (behaviour: the plugin test needs the command).
- Commit: `docs(followup): who counts without being listed`
- Reviewer tier: opus; it edits the skills.

### I1: the sides joined
- Acceptance: with the real command, node, service and client: `user link` and `user grant` make an account count; `user revoke` ends it on the next ask, and so does `workspace user revoke` on a linked project. With the runner's code and each real adapter over a recorded host, a writer's and a default reviewer's comments are used and a stranger's is left out.
- Files: `internal/cli/user_link_e2e_test.go` (new), `internal/runner/trust_hosts_test.go` (new), `docs/ci-affected-tests/read-map.json`.
- Size: two test files, the first with its `//fugaro:labels`, and the read map regenerated once for every task here (`scripts/ci-readmap`). C1 leaves no stub to delete.
- Reuses: the rig of `internal/cli/runscope_e2e_test.go`; the adapters' own `httptest` servers.
- Interfaces: consumes both adapters' `HostTrust` (T2, T3), `ServiceFollowUpTrust` (T4), `user link` (T5) and the route (T6).
- Tests: `TestALinkCountsAndARevokeEndsIt` (installation and linked project), `TestTheRealHostsDecide` (GitHub, Bitbucket).
- Command: `go test ./internal/cli/ -run TestALinkCountsAndARevokeEndsIt -count=1 && go test ./internal/runner/ -run TestTheRealHostsDecide -count=1 && go test ./internal/testlabels/ -run OptedIn -count=1 && go test ./internal/ciselect/ -run TestReadMap -count=1`
- Red step: without the grant, or with the reviewer taken off the list, the test must fail.
- Depends on: C1, T2, T3, T4, T5, T6 (each side's behaviour). If Check 1850 drops T3, its half goes too.
- Commit: `test(followup): the sides joined, and a revoke ends a link`
- Reviewer tier: opus; it proves the revoke.

### O1: Check 1850, owner-run
- Before T3. See Checks. No agent runs any step of it.

## Parallel execution

| Level | Tasks | Waits for |
| --- | --- | --- |
| 1 | C1, T1, O1 | nothing |
| 2 | T2, T3, T4, T5, T6 | C1; T3 also O1; T4 also T1 |
| 3 | T7, I1 | T3, T4 and T5; I1 also T2 and T6 |

Critical path: 3 tasks; by weight T1, T4, I1. C1 is the bottleneck: five tasks wait for it.

| Shared file | Writers, in level order |
| --- | --- |
| `internal/runner/followup.go`, `internal/runner/report.go` | T1 (1), T4 (2) |
| `SECURITY.md`, `website/content/security.md`, `website/src/pages/security.astro`, `website/test/security.mjs`, `internal/cli/docs_security_test.go` | T4 (2), T7 (3) |
| `internal/gitprov/kinds_test.go` | C1 (1), T5 (2) |
| `website/content/cli-reference.md` | T5 (2), T7 (3) |

C1 owns the shapes; no other task edits those files. T5 adds its own row to `kinds_test.go`. All tasks ship in one release: a cut after T4 and before T7 leaves the docs behind.

## Dependencies broken and kept

The decoupling pass is on. C1 settles the shapes, so these edges are gone, and I1 joins the sides again:
- **T4 on T6**: the runner needs the route's request and answer, not what it computes.
- **T6 on T5**: the service needs the map's shape and reader, not the command that writes it.
- **T3 on T2**, and **T4 on T2**: they need `TrustReader`, not the GitHub adapter.

Kept: T4 on T1 (it calls `Undecided`, and both edit the same files), T3 on O1 (a fact about a real token), T7 on T3, T4 and T5 (it states what they built, and shares five files with T4).

The gain, by hand from the graph's sizes: the longest path was T5, T6, T4, I1 (4 tasks, weight 9) and is T1, T4, I1 (3 tasks, weight 7). In the graph C1 and I1 are ordinary tasks and `decoupling` is empty: `fugaro plan graph` takes a contract only where every task waiting on it had an edge before, and T2 and T5 had none.

## The estimate

`fugaro plan graph` prints none in an agent's session, where it answers in JSON. In a terminal, `fugaro plan graph --plan docs/followup-trust/implementation-plan.md` prints it. It is informational and reserves no budget.

## Contract changes anticipated

One: if Check 1850 shows a reviewer is named by something other than `uuid` or `account_id`, `R-comment` amends `gitprov.Comment`. It reaches T3 alone.

## Checks

### Check 1850: a Bitbucket token may read who reviews (owner-run, before T3)

With the partner's kind of access token, on a repository that has at least one default reviewer of its own and one inherited from its project. Set the first two lines to that repository and token file.

```bash
[ -z "${CLAUDECODE:-}" ] || { echo "Check 1850 stopped: you run this, not a coding agent" >&2; exit 1; }
: "${BB_REPO:?export BB_REPO=workspace/repository}" "${BB_TOKEN_FILE:?export BB_TOKEN_FILE=the file holding the access token}"
out=$(mktemp)
printf 'header = "Authorization: Bearer %s"\n' "$(cat "$BB_TOKEN_FILE")" |
  curl -sS -K - -o "$out" -w 'status %{http_code}\n' "https://api.bitbucket.org/2.0/repositories/$BB_REPO/effective-default-reviewers?pagelen=100"
jq '{reviewers: (.values | length), kinds: ([.values[].reviewer_type] | unique), user_fields: ([.values[].user | keys[]] | unique), more_pages: has("next")}' "$out"
rm -f "$out"
```

**Passes when** the status is 200, both kinds of reviewer are counted and `user_fields` holds `uuid`. It prints no name. **Fails on** a 403 or 404: T3 is dropped and the design returns to the owner. An API token of a person's own signs in with basic authentication instead and is not what this checks.

### Check 1851: Bitbucket end to end (owner-run, after the release and `fugaro update`)

On a sandbox repository whose token goes through the proxy: a default reviewer who is not listed, and a linked operator who is not a reviewer, each comment on a Fugaro pull request. Launch `fugaro run --pr` on it. **Passes when** the report names both, `default reviewer` and `Fugaro role`. Then `fugaro user revoke` the operator's role, have them comment again and launch again: **passes when** that comment is left out.

### Check 1852: GitHub end to end (owner-run, after the release and `fugaro update`)

The same with a person who can write and is not listed. **Passes when** the report says `write access`. **Fails when** `trust_notes` says GitHub refused: then the App cannot make this read (U1), and the owner decides whether to ask for the permission.

T7 writes 1851 and 1852 into the live checklist with their guards and exact lines.

## After deploy

`fugaro update`, as for every release. It deploys the service and starts the image rebuilds; in between, a run trusts fewer people, never more. No backfill.

## Considered and declined

- Derived entries in the policy, and the workspace commands' second write (D5530).
- `fugaro doctor` naming a missing permission: it cannot see one (F15).
- A switch for "trust nobody": the spec leaves it out.
- Dropping the link on `user revoke` or `offboard`: it counts for nothing without a role.
- Checking a linked ID against the host: no call on Bitbucket maps one to an address with the scopes a run has (U4).
