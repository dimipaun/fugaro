# Login Without gcloud Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Project-wide operators and viewers sign in with `fugaro login` and use the whole CLI with no gcloud and no Google Cloud access of their own.

**Architecture:** The installation's public service (`fugaro-mobile`) gets computer routes beside the phone's: they verify a `fugaro-identity` assertion, keep a rotating refresh family, and lend 10-minute tokens of one of two shared accounts. The private service admits the person behind a call from a Firebase ID token of the installation, inside `Authenticator.VerifyLauncher`. The CLI gets one credential seam that answers from a session or from Application Default Credentials.

**Tech Stack:** Go (stdlib, `golang.org/x/oauth2`, `google.golang.org/api`), Terraform, static HTML/JS in `join/`. No new dependency.

**Spec:** `docs/superpowers/specs/2026-12-31-login-without-gcloud-design.md`

## Global Constraints

- Google sign-in only: provider `google.com`, a numeric subject of at most 21 digits.
- The lent access token lives 600 seconds. The refresh family is the phone's: rotated on every use, device-bound, 30 days idle.
- Only a project-wide role signs in. Viewer gets the viewer account; operator and admin get the operator account.
- No session, key or token in a file, log, error or argv. The OS keychain is the only store.
- After the caller is verified, every refusal writes exactly one audit line. No line carries a token.
- `mobile.enabled` governs phones only. The public service runs on every installation.
- `fugaro update` is the whole upgrade and is safe with runs in flight.
- No command asks a question. An error is one line, at most about 140 characters, saying what to do.
- Files under `ee/` and `mobile/` carry their licence notice. Nothing outside `ee/` imports `ee/`.
- Tests are hermetic: no network, home directory, keychain or cloud. No secret-shaped literal.
- Never edit `.github/workflows/`. Run only the tests named in the task.

## Decisions made here

- **P1. Computers are not phones.** Their nodes live at `config/admin/computers/<uid>`, their first-use identity at `config/admin/computer_members/<address key>`. The database rules deny both to every signed-in client, so a computer's Firebase token reads nothing directly, and a phone paired with another provider does not block a Google sign-in.
- **P2. The assertion is bound to the device key.** Its challenge is `Binding(serviceChallenge, devicePublicKey)`, so a copied assertion is useless elsewhere.
- **P3. An admin who has gcloud keeps using it.** The seam prefers Application Default Credentials for a session whose role is admin, and the session otherwise. No command list is needed.
- **P4. The private service re-reads the computer's node and the roster on every call**, so a removed person is refused there at once.
- **P5. The front-door ID token of a shared account lives an hour**, which Google fixes. Alone it admits nobody: no person list holds that address.
- **P6. Work lands on `integration/login-without-gcloud`.** It reaches `main` as one pull request after 0.54.1 is tagged.

## Review Focus

1. Two CLI processes refresh at once: neither ends the session (T4).
2. A refresh answer is lost: the next refresh still works (T1, T4).
3. The laptop sleeps past the token's life during `watch`: the next read renews and carries on (T4).
4. An admin removes the person while a sign-in is in flight: no computer node or family is left (T1).
5. `fugaro update` from the previous version with `mobile.enabled` false: phones stay refused after the service starts (T6).

---

### Task T0: the contract

**Files:** Create `internal/computersession/contract.go`, `contract_test.go`.

**Interfaces — produces:**

```go
package computersession

const (
	RouteChallenge = "/computer/v1/challenge"
	RouteLogin     = "/computer/v1/login"
	RouteRefresh   = "/computer/v1/refresh"
	RouteLogout    = "/computer/v1/logout"

	ComputersRoot = "config/admin/computers"        // /<uid>
	MembersRoot   = "config/admin/computer_members" // /<address key>

	AccessTokenLifetime = 10 * time.Minute
	Provider            = "google.com"

	OperatorAccountID = "fugaro-person-operator"
	ViewerAccountID   = "fugaro-person-viewer"

	PurposeRefresh = "refresh"
	PurposeLogout  = "logout"
)

func Routes() []string
func Binding(challenge, devicePublicKey string) string        // base64url(sha256("fugaro-computer-login:"+challenge+":"+key))
func SignatureMessage(purpose, refreshToken string) []byte     // "fugaro-computer-"+purpose+":"+token; nil on an unknown purpose or empty token
func AccountFor(role access.Role, gcpProject string) (string, bool) // full address; false for RoleNone

type ChallengeResponse struct { Challenge string `json:"challenge"`; ExpiresIn int `json:"expires_in"` }
type LoginRequest struct {
	Assertion       string `json:"assertion"`
	Challenge       string `json:"challenge"`
	DevicePublicKey string `json:"device_public_key"` // Ed25519, unpadded base64url
	Nonce           string `json:"nonce,omitempty"`   // an invitation's
	Label           string `json:"label,omitempty"`   // the host name, printable, at most 64 bytes
}
type RefreshRequest struct { RefreshToken string `json:"refresh_token"`; Signature string `json:"signature"` }
type LogoutRequest  struct { RefreshToken string `json:"refresh_token"`; Signature string `json:"signature"` }
type LogoutResponse struct{}
type Tokens struct {
	RefreshToken string            `json:"refresh_token"`
	Role         access.Role       `json:"role"`
	Email        string            `json:"email"`
	Sub          string            `json:"sub"`
	AccessToken  string            `json:"access_token"`
	ExpiresAt    time.Time         `json:"expires_at"`
	FrontDoor    map[string]string `json:"front_door"`   // service URL -> ID token of the shared account
	CustomToken  string            `json:"custom_token"` // exchanged by the CLI for the person's Firebase ID token
}
type LoginResponse struct {
	Tokens
	ProjectID  string `json:"project_id"`
	GCPProject string `json:"gcp_project"`
	Region     string `json:"region"`
	APIKey     string `json:"api_key"`
	Config     string `json:"config"` // the published project config, YAML
}
type Computer struct { // the node at ComputersRoot/<uid>
	Email string `json:"email"`; Sub string `json:"sub"`; Role string `json:"role"`
	PublicKey string `json:"public_key"`; Label string `json:"label,omitempty"`; At string `json:"at"`
}
type Code string // not_a_member, repo_role_only, needs_link, strict_needs_link, invite_void, invite_used, invite_expired,
                 // invite_wrong_account, sign_in_again, google_only
type Error struct { Code Code `json:"code"`; Message string `json:"message"` }
func Codes() []Code
```

- [ ] Write tests: `TestBindingDependsOnBothParts`, `TestSignatureMessageRefusesAnUnknownPurpose`, `TestAccountForRoles` (admin and operator give the operator account, `RoleNone` gives false), `TestRoutesAreNotThePhones` (no overlap with `mobilesession.Routes()`), `TestLoginResponseIgnoresAnUnknownKey`.
- [ ] Run `go test ./internal/computersession/ -count=1`: fails to build. Implement. Run again: PASS.
- [ ] Commit `computersession: the contract of a computer's sign-in`.

### Task T1: the public service's routes (security)

**Files:** Create `internal/credsvc/computer_login.go`, `computer_session.go`, `computer_store.go`, `computer_mint.go` and their tests. Modify `internal/credsvc/mobile_server.go` (mount), `internal/cli/credentials_mobile.go` (wiring), `internal/mobilesession/contract.go` (`Invite.ComputerUsedBy string json:"computer_used_by,omitempty"`), `internal/credsvc/mobile_pair.go` (invite store marks per kind), `internal/credsvc/audit.go` (purposes).

**Interfaces — consumes** T0, `mobilesession.Verifier/InviteStore/RefreshStore`, `RTDBRefreshStore`, `mobileChallengeValue`, `mobileGoogleCaller`. **Produces:**

```go
type PersonTokens interface {
	Lend(ctx context.Context, account string, audiences []string) (access string, expires time.Time, frontDoor map[string]string, err error)
}
func NewPersonTokens(ts oauth2.TokenSource) PersonTokens // IAM Credentials generateAccessToken (600s) and generateIdToken (includeEmail)
type ComputerStore struct{ DB creds.DB }
func (s ComputerStore) Computer(ctx context.Context, uid string) (computersession.Computer, bool, error) // T2 reads through this
```

The deployment node gains `gcp_project`, `region`, `services` (the private URLs a front-door token is minted for) and `config` (T6 writes them; absent means the computer routes answer 503 and phones are unaffected).

Rules, in this order: body shape; challenge is ours and unexpired; assertion verifies for this endpoint and `Binding(challenge, key)`; provider is `google.com`, email verified, subject numeric; roster role at project scope (`repo_role_only` when only repository grants exist); then **one** proof: an invitation naming this address with `computer_used_by` empty, or a Google ID token in `X-Fugaro-Person-Identity` whose verified `sub` equals the assertion's, or a recorded `computer_members` identity with the same `sub`. Strict mode accepts only an admin's invitation. A closed address (an admin's disconnect) refuses the third proof. Write node and family, re-read the roster, undo everything on failure, audit before answering.

Refresh: owner, node, signature, roster, audit, rotate, lend. A person no longer on the roster loses the node and family.

- [ ] Tests (table over `httptest`, a fake RTDB and fake tokens): `TestComputerLoginProofs` (link, gcloud, recorded, none→`needs_link`); `TestComputerLoginStrictTakesOnlyALink`; `TestComputerLoginRefusesAnotherSub`; `TestComputerLoginRefusesARepoOnlyRole`; `TestComputerLoginRefusesACopiedAssertion` (other device key); `TestOneLinkAdmitsOneComputerAndOnePhone`; `TestComputerLoginUndoesWhenRemovedMidway`; `TestComputerRefreshRereadsTheRole`; `TestComputerRefreshLostAnswer` (the previous token works until its successor is used); `TestComputerRoutesIgnoreThePhoneSwitch`; `TestPhoneRoutesStillObeyTheSwitch`; `TestComputerRefusalsWriteOneAuditLine`; `TestPersonTokensAskForSixHundredSeconds`.
- [ ] Run `go test ./internal/credsvc/ -run 'Computer|PersonTokens|OneLink|PhoneRoutes|MobilePair|MobileServer' -count=1`: fails, implement, PASS.
- [ ] Commit `credsvc: the public service signs in computers`.

### Task T2: the private services admit the person (security)

**Files:** Create `internal/credsvc/computer_caller.go`, `person_verify_route.go` and tests. Modify `internal/credsvc/auth.go` (`VerifyLauncher`), `server.go`, `wire.go`, `internal/cli/credentials_serve.go`, `internal/cli/intake_serve.go`.

**Interfaces — produces:** `AuthConfig.Computers ComputerCallers`; `const PersonVerifyPath = "/v1/person/verify"` answering `{"account","sub"}`; `type RemoteCallers struct{...}` implementing `intake.Caller`.

- A token whose issuer is `https://securetoken.google.com/<FirebaseProject>` is a computer's: verify it against Firebase's keys, read its node by uid, then the live roster. `VerifyLauncher` admits operator and admin at project scope and answers `LauncherCaller{Account: email, Sub: sub}`. Every other class refuses it.
- A run's or a phone's token of the same Firebase project has no computer node and is refused.
- A roster person who presents a Google ID token is also admitted from the live roster, so a grant no longer waits for an update; the environment list stays as the fallback while the roster cannot be read.
- The intake asks `PersonVerifyPath` for a computer's token. It calls with its own service identity in `Authorization` and the person's token in `X-Fugaro-Person-Identity`, and gains no database role. The route answers only the intake's account.

- [ ] Tests: `TestVerifyLauncherAdmitsAComputer`, `TestVerifyLauncherRefusesARunsToken`, `TestVerifyLauncherRefusesAPhonesToken`, `TestVerifyLauncherRefusesAViewersComputer`, `TestVerifyLauncherRefusesARemovedPerson`, `TestSharedAccountAloneIsNobody`, `TestOtherClassesRefuseAComputer`, `TestPersonVerifyAnswersOnlyTheIntake`, `TestIntakeAdmitsAComputer`.
- [ ] Run `go test ./internal/credsvc/ -run 'VerifyLauncher|SharedAccount|OtherClasses|PersonVerify' -count=1 && go test ./internal/intake/ -count=1`: fails, implement, PASS.
- [ ] Commit `credsvc, intake: admit the person behind a signed-in computer`.

### Task T3: Terraform (security)

**Files:** Create `deploy/terraform/gcp/modules/installation/person_accounts.tf`. Modify `iam.tf`, `logging.tf`, `mobile_service.tf`, `registry.tf`, `intake.tf`, `outputs.tf` in that module; the Firebase and compute roots' inputs; `internal/infra/tf` pins; `internal/infra` outputs.

**Interfaces — produces:** outputs `person_operator_account` and `person_viewer_account`; `infra.InstallationOutputs.PersonOperatorAccount/PersonViewerAccount string`.

- The two accounts exist wherever the credentials service does. Each joins the grants of `var.launchers` / `var.viewers` by a local (`serviceAccount:<id>@<project>.iam.gserviceaccount.com`, known at plan time), and nothing else. They get invoker on the private service and the intake.
- `fugaro-mobile` holds `roles/iam.serviceAccountTokenCreator` on those two accounts and on no other, never on the project.
- The compute root's launcher validation admits exactly `fugaro-person-operator@<project>` beside people and groups.
- The intake account gets invoker on the private service.

- [ ] Tests: extend the module's Go source tests and `.tftest.hcl` files: the token-creator rows are exactly two; the operator account holds every launcher grant and no admin one; the viewer account cannot cancel; an ordinary service account is still refused in compute; the `internal/infra/tf` role pins admit the plan.
- [ ] Run `terraform fmt -check -recursive deploy/terraform`, `go test ./deploy/terraform/... ./internal/infra/tf/ -count=1`, and `terraform test` in the three changed roots: fails, implement, PASS.
- [ ] Commit `terraform: two shared accounts for signed-in people`.

### Task T4: the CLI's session, `login` and `logout` (security)

**Files:** Create `internal/personsession/session.go`, `store.go`, `lock.go`, `client.go` and tests; `internal/cli/login.go`, `login_test.go`, `logout.go`. Modify `internal/cli/root.go`.

**Interfaces — consumes** T0, `internal/mailbox/keychain`, `mobilesession.InviteLink`. **Produces:**

```go
package personsession
func Open(ctx context.Context, gcpProject string) (*Session, bool, error) // false: no session on this machine
func (s *Session) Role() access.Role
func (s *Session) Person() (email, sub string)
func (s *Session) TokenSource(ctx context.Context) oauth2.TokenSource             // renews within 2 minutes of expiry
func (s *Session) FrontDoorToken(ctx context.Context, service string) (string, error)
func (s *Session) PersonToken(ctx context.Context) (string, error)                // the Firebase ID token
var ErrSignInAgain = errors.New("the session is over")
```

- Keychain items per project: the device key with the refresh token, and one per cached token. Short-lived tokens are cached there so each command does not refresh; an item fits Windows' 2560 bytes.
- A refresh takes a cross-process lock (an empty lock file under the user cache directory), re-reads the keychain, and refreshes only if another process has not.
- The successor refresh token is stored before its access token is used.
- `fugaro login [LINK]`: fetches a challenge, makes an Ed25519 key, listens on `127.0.0.1:0`, opens `https://join.fugaro.dev/computer/#<base64url JSON {endpoint, challenge: Binding(...), port, state}>` and waits at most 5 minutes. The page returns to `http://127.0.0.1:<port>/done?state=…&assertion=…`. With no link it needs a local or joined project config, and sends a gcloud ID token as proof when one is available.
- It refuses at once in a marked agent session, with no terminal, or with no keychain. Move the coordinator login's loopback and browser helpers to `internal/browserlogin` and use them from both.
- On success it writes the local config from `Config` and prints `Signed in to <project> as <email> (<role>)`.

- [ ] Tests: `TestTwoProcessesRefreshOnce`, `TestRefreshLostAnswerIsRetried`, `TestExpiredTokenRenewsAfterSleep`, `TestSessionOverSaysSignInAgain`, `TestNoTokenReachesAnError`, `TestLoginWithALink`, `TestLoginWithGcloudProof`, `TestLoginRefusesAWrongState`, `TestLoginRefusedInAnAgentSession`, `TestLoginNeedsAKeychain`, `TestLogoutEndsBothSides`.
- [ ] Run `go test ./internal/personsession/ ./internal/browserlogin/ -count=1 && go test ./internal/cli/ -run 'TestLogin|TestLogout' -count=1 && go test ./ee/coordinator/cli/ -run Login -count=1`: fails, implement, PASS.
- [ ] Commit `cli: fugaro login and logout`.

### Task T5: one credential seam

**Files:** Create `internal/googlecred/googlecred.go` and test. Modify every operator- or viewer-reachable site that asks Google's default lookup: `internal/blobx/blobx.go`, `internal/backend/{gcp,batch,docker}`, `internal/access/resolve.go`, `internal/budget/buildcost.go`, and in `internal/cli`: `cloud.go`, `google_login.go`, `personid.go`, `caller_role.go`, `managed_require.go`, `service_fence.go`, `doctor.go`, `mailbox.go`, `reportcore.go`, `history.go`, `init_members.go`, `launch_identity.go`, `secrets_intake.go`, `sharedcfg.go`.

**Interfaces — consumes** T4. **Produces:**

```go
package googlecred
func Use(p Provider)                                    // set once, when the project is selected; tests reset it
type Provider interface {
	TokenSource(ctx context.Context) oauth2.TokenSource
	Person() (email, sub string)
	FrontDoorToken(ctx context.Context, service string) (string, error)
	PersonToken(ctx context.Context) (string, error)
}
func TokenSource(ctx context.Context, scopes ...string) (oauth2.TokenSource, error) // the provider, else google.DefaultTokenSource
func ClientOptions() []option.ClientOption                                           // nil without a provider
func Current() Provider                                                              // nil: Application Default Credentials
```

- Order: `GOOGLE_APPLICATION_CREDENTIALS` set, then the session, then gcloud's login; P3 for an admin.
- `personMint` gains `FrontDoor string`. Clients put it in `Authorization` when set, and the person's token always in `X-Fugaro-Person-Identity`.
- `requested_by`, queue ownership and "mine" read `Person()`, never the shared account.
- "not signed in" says `not signed in: run fugaro login` for a config with a public endpoint, and today's gcloud line otherwise.
- `setup`, `update`, `managed_apply` and every `*_serve` keep Google's default lookup.

- [ ] Tests: `TestSeamOrder`, `TestAdminWithGcloudUsesGcloud`, `TestPersonCallsPresentTheTokenInBothHeaders` extended for a session, `TestRequestedByIsThePersonNotTheAccount`, and `TestNoStrayDefaultCredentials`: a source census that fails when a file outside an allow-list of admin and service files calls `google.DefaultTokenSource`, `FindDefaultCredentials` or `DefaultClient`.
- [ ] Run `go test ./internal/googlecred/ ./internal/blobx/ ./internal/access/ -count=1 && go test ./internal/cli/ -run 'Seam|PersonCalls|RequestedBy|StrayDefault|GoogleLogin' -count=1`: fails, implement, PASS.
- [ ] Commit `cli: one place decides which Google credential a command uses`.

### Task T6: `update`, invitations and removal (security)

**Files:** Modify `internal/cli/update_mobile.go`, `update_mobile_choice.go`, `update_access.go`, `invite.go`, `pair_revoke.go`, `user_revoke.go`, `offboard.go`, `internal/infra/mobile_service.go`, `docs/mobile-identity-pairing/pairing-rules.md` (R18).

**Interfaces — consumes** T0's paths, T1's deployment keys, T3's outputs.

- The service is wanted wherever the credentials service is. `mobile.enabled` no longer starts or removes it, and stays false where it was false.
- Where an organisation's policy refuses the public binding, `update` succeeds with one warning and keeps deriving personal grants, new people included.
- Elsewhere `deriveAccess` keeps the operators already in the applied lists and adds no new one. Admins are unchanged.
- `fugaro invite` works with phones off. Removing a person, or `pair revoke`, also deletes their computers, families and `computer_members` record.

- [ ] Tests: `TestUpdateStartsThePublicServiceWithPhonesOff`, `TestUpdateFromThePreviousVersionKeepsPhonesOff`, `TestUpdateKeepsPersonalGrantsOfPeopleWhoHaveThem`, `TestUpdateGrantsNothingToANewOperator`, `TestUpdatePolicyRefusalKeepsPersonalGrants`, `TestInviteWithPhonesOff`, `TestRemovingAPersonEndsTheirComputers`, and `TestUpdateLeavesARunInFlightRunning` still passes.
- [ ] Run `go test ./internal/cli/ -run '<those names>|TestInvite|TestPairRevoke' -count=1`: fails, implement, PASS.
- [ ] Commit `update: the public service runs everywhere, and new people get no cloud access`.

### Task T7: the sign-in page (security)

**Files:** Create `join/site/computer/index.html`, `page.js`, `join/computer.test.mjs`. Modify `join/build.mjs`, `join/firebase.json`, `ee/identitysvc/handler.go` (the page's origin on the assertion route, as `pairedlist.go` does), `docs/mobile-identity-pairing/join-page.md`.

- No third-party script. The page shows the service's host, waits for a click, calls `accounts:createAuthUri` for `google.com`, keeps the fragment and session id in `sessionStorage` across Google's redirect, exchanges the answer with `accounts:signInWithIdp`, asks `/assertion`, and goes to `http://127.0.0.1:<port>/done`. It builds that address itself from a port between 1024 and 65535.
- It clears `sessionStorage` before leaving and shows one sentence per failure.
- The runbook gains the owner's step: add `https://join.fugaro.dev/computer/` as a redirect address of `fugaro-identity`'s Google client, then deploy the page.

- [ ] Tests: full flow against fakes; a bad port, a tampered fragment and a missing state are refused; nothing is sent before the click; the CSP admits only the two hosts; `/assertion` answers the origin and no other.
- [ ] Run `cd join && node --test` and `go test ./ee/identitysvc/ -count=1`: fails, implement, PASS.
- [ ] Commit `join: a page that signs a computer in`.

### Task T8: words, doctor and the live check

**Files:** `SECURITY.md` and the generated `website/content/security.md`; `docs/gcp-setup.md`, `docs/how-to/teammates.md`, `README.md`; `plugin/skills/{setup,working}`; `console/src/renderer/screens/environment.ts` and the wizard's words; `internal/cli/doctor*.go`; `docs/gcp-live-checklist.md`; `docs/status.md`; the next release's notes.

- `SECURITY.md` says what a break-in at the public service now reaches, that Google's logs name the shared account, and where the person is recorded.
- gcloud is an admin's requirement everywhere. `doctor` reports the session and stops asking a signed-in person for gcloud. Once #7669 is on `main`, `user onboarding-instructions` prints `fugaro login <link>`.
- One new owner-run check, as a script: invite, sign in on a machine with no gcloud, launch, watch past 10 minutes, cancel, remove the person, see the refusal.

- [ ] Run `go run ./internal/clidoc`, `go test ./internal/cli/ -run 'Docs|Doctor' -count=1`, `go test ./plugin/... -count=1`, the console's typecheck and environment unit test: PASS.
- [ ] Commit `docs: gcloud is for admins only`.

## Order

T0 first. T1, T2, T3, T4 and T7 start together once it lands. T5 follows T4; T6 follows T1 and T3; T8 is last. T1 and T2 share `credsvc` but no function; T4 and T5 share only `root.go`.

Each task is one pull request into the integration branch with one independent review; only critical findings block. After the last, build, vet and the named tests run once on the whole branch.
