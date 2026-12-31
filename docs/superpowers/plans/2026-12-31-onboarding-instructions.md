# Onboarding instructions and `fugaro project join`: implementation plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** An admin prints ready-to-paste setup steps for a new operator, who then runs `fugaro watch` from any directory with no flag.

**Architecture:** `project join` saves a project's name and GCP ID on the machine. `localcfg.Select` counts joined projects beside local configs and reads their published config through the existing shared path. `user onboarding-instructions` reads the roster, the runs bucket's IAM policy and the published routing, and prints.

**Tech Stack:** Go, Cobra. No new dependency.

**Spec:** `docs/superpowers/specs/2026-12-31-onboarding-instructions-design.md`

## Global Constraints

- No command asks a question or waits for input beyond what it does today.
- A message to a person is one line of at most 140 characters (`laconic_census_test.go`). No decision numbers in it.
- `localcfg.Projects` keeps its meaning: local config files only.
- An agent's session never reads the saved default, and cannot join.
- A new test file in `internal/cli` starts with `//fugaro:labels project` or `//fugaro:labels user`.
- Hermetic tests: `internal/gcpfake`, `t.TempDir()`. No secret-shaped literals.
- Targeted tests only, `-count=1`; run independent packages at the same time. `git add <paths>`, never `-A`. Do not touch `.github/workflows/`.
- A changed command: regenerate `website/content/cli-reference.md` with `go run ./ee/clidoc`.

## Review Focus

- A person with one local project joins a second: their commands outside a checkout still reach the first. (Task 2)
- A settings write in a checkout of a locally set up project, while the default is a joined one: it writes the checkout's project. (Task 1)
- A joined project's read is refused (403): the answer is the refusal, not an older copy meant for jobs. (Task 2)
- `accounts add --project acme` stores the token, then the pool edit fails: the printed retry names acme. (Task 3)
- `onboarding-instructions a@x | pbcopy`: the clipboard holds the message and no admin note. (Task 4)

---

## Pull request 1: join and selection

### Task 1: Joined projects in `localcfg`

**Files:**
- Create: `internal/localcfg/joined.go`, `internal/localcfg/joined_test.go`
- Modify: `internal/localcfg/select.go`, `default_project.go`, `forget.go`

**Interfaces, produced:**
- `func Joined(getenv func(string) string) (map[string]string, error)`: Fugaro name to GCP project ID. No directory is an empty map.
- `func SaveJoined(getenv func(string) string, name, gcp string) error`: refuses a name joined, or set up here, with another GCP project.
- `func KnownProjects(getenv func(string) string) ([]string, error)`: sorted union of `Projects` and `Joined`.
- `WriteDefaultProject` accepts any known project.
- `Selection.From` for a joined project is `"shared config"`, as for any published config.

Storage: `<config home>/state/joined-projects/<name>`, one file per project holding the GCP ID and a newline, directory 0700, file 0600, following `tokentrust.go`. A file whose name is not a project name is skipped. A file whose content is not a GCP ID is an error naming its path.

- [ ] **Step 1: Write the failing store tests**
  - `TestJoinedRoundTrips`: save `acme`/`acme-fugaro`; `Joined` returns it; saving it again returns nil.
  - `TestSaveJoinedRefusesAnotherGCPProject`: a second save as `other-fugaro` fails, the error holds the file's path, and the file still says `acme-fugaro`. The same with a local config of that name.
  - `TestKnownProjectsCountsANameOnce`: local `acme` and `beta`, joined `acme` and `zeta`: `[acme beta zeta]`.
  - `TestWriteDefaultProjectTakesAJoinedProject`.
  - `TestForgetProjectDropsTheJoin`.
- [ ] **Step 2: Write the failing selection tests** as rows of one table, `TestSelectJoined`, on `sharedEnv` and `sharedStub` (`select_shared_test.go`):

| Machine | Input | Result |
| --- | --- | --- |
| joined acme | nothing | shared fetch of acme, `acme-fugaro` |
| joined acme, agent session | nothing | the same |
| joined acme | `--project acme`; `FUGARO_PROJECT=acme` | the same |
| joined acme | checkout of acme, no `gcp_project:` | the same |
| joined acme | checkout of acme naming `evil-proj` | refused; no fetch |
| local beta, joined acme, default beta | nothing | beta's local config |
| local beta, joined acme, default acme | nothing | shared fetch of acme |
| local beta, joined acme, default acme | nothing, `Shared` nil | refused, naming acme; `Projects` is `[acme beta]` |
| local beta, joined acme, no default | nothing | refused: several, naming both |
| local acme, joined acme | nothing | the local config |
| joined acme | `Creating`, nothing | empty selection, as on a new machine |

- [ ] **Step 3: Run** `go test ./internal/localcfg/ -run 'Joined|KnownProjects|ForgetProject|WriteDefault' -count=1`. Expected: FAIL to compile.
- [ ] **Step 4: Implement.** In `select.go`:
  - `selector.projects()` returns `KnownProjects`, or `Projects` with `Creating`.
  - The only-project step goes through `named` when that project has no local config.
  - `byOrigin` gets the local names only.
  - `shared` uses the joined GCP ID when `in.GCPProject` is empty, and refuses when the two differ: `project acme was joined as acme-fugaro, not evil-proj: fix gcp_project, or remove <path>`.
  - Where `in.Shared` is nil and the name is joined, refuse with a `SelectError` whose `Projects` is every known name, so `selectSettingsProject` still asks the checkout: `project acme is joined here, not set up: this command needs its local config`.
  - The no-config message where `Shared` is set: ``no project config: run `fugaro project join <gcp-project>`, or `fugaro setup` for a new project``. Update `select_shared_test.go:204`.
- [ ] **Step 5: Run** `go test ./internal/localcfg/ -count=1`. Expected: PASS.
- [ ] **Step 6: Commit** `localcfg: a machine can know a project it has no config for (#7644)`.

### Task 2: `fugaro project join`

**Files:**
- Create: `internal/cli/project_join.go`, `internal/cli/project_join_test.go`
- Modify: `internal/cli/project_cmd.go:73` (register), `project.go` (`selectWith`), `sharedcfg.go` (marker read), `doctor.go:176-187` and `:483`, `user_revoke.go:330` (`projectWords`)
- Register in: `root.go:418` table, `report_exempt.go:345` table, `noprompt_harness_test.go`
- Docs: `docs/how-to/teammates.md`, `website/content/cli-reference.md`

**Interfaces:**
- Consumes: Task 1's functions; `sharedFetch`, `sharedBucketOpener`, `checkGoogleLogin`, `localcfg.TrustTokenProject`.
- Produces: `func readMarkerName(ctx context.Context, gcp string) (string, error)`, split out of `checkMarker`, which keeps its messages; `func newProjectJoinCmd() *cobra.Command`.

- [ ] **Step 1: Write the failing tests**, on `sharedEnd2EndWith` with no checkout:
  - `TestJoinThenWatchFromAnyDirectory`: `project join proj-1234`, then `watch --once` and `runs ls` with no flag succeed; `localcfg.Projects` is still empty; the default is `aurora`.
  - `TestJoinASecondProjectKeepsTheFirst`: local `beta`, no saved default; after the join the default is `beta` and a cloud command selects `beta`.
  - `TestJoinTwiceChangesNothing`: the second run succeeds and the state directory is byte for byte the same.
  - `TestJoinRefusedInAnAgentSession`: `CLAUDECODE=1`; refused; nothing under `state/`.
  - `TestJoinWithNoAccess`: the bucket answers 403; the error says to ask an admin to run `fugaro update`; nothing is written.
  - `TestJoinNoInstallation`: no marker; the error names the GCP project and no checkout.
  - `TestJoinedReadRefusedIsNotTheLegacyCopy`: the project document answers 403 and the legacy copy is there; a cloud command is refused.
  - `TestDoctorOnAJoinedMachine`: no `installation` failure, and `project-default` is OK.
- [ ] **Step 2: Run** `go test ./internal/cli/ -run 'TestJoin|TestDoctorOnAJoined' -count=1`. Expected: FAIL, unknown command.
- [ ] **Step 3: Implement.** `Use: "join GCP_PROJECT"`, exact one argument, no flags. Order: agent refusal, ID grammar, login, marker, `sharedFetch`, then the writes. Writes: where exactly one project is known, it is another one and no default is saved, save it as the default first; then `SaveJoined`; then `TrustTokenProject`; then, if there is still no default and this is the only project, save it. That order lets a rerun finish a half-done join. Output: `joined acme (GCP acme-fugaro)`, plus `default project: <name>` when this run set it.
- [ ] **Step 4: Restrict the job fallback.** In `selectWith`, `withJobBootstrap` applies only when the ID came from `$FUGARO_GCP_PROJECT`. A joined ID now also arrives with no flag and no checkout.
- [ ] **Step 5: Switch the readers.** `doctorProjectDefaultCheck`, doctor's no-installation check and `projectWords` use `KnownProjects`. The no-installation fix reads `run fugaro project join <gcp-project>, or fugaro setup for a new project`. `config list`, `workspace` and `orchestrator_all.go` stay on `Projects`.
- [ ] **Step 6: Docs.** `teammates.md`: join is how a teammate works outside a checkout; the commands it lists no longer need one. Regenerate the CLI reference.
- [ ] **Step 7: Run** these at the same time, all expected to PASS:
  - `go build ./... && go vet ./internal/cli ./internal/localcfg`
  - `go test ./internal/cli/ -run 'TestJoin|TestDoctor.*(Default|Joined|Installation)|TestTeammate|TestShared|TestProjectUse|NoPrompt|Laconic|ReportExempt' -count=1`
  - `go test ./internal/cli/ -run Docs -count=1`
  - `go test ./internal/clidoc/... ./internal/testlabels/ ./plugin/ -count=1`
- [ ] **Step 8: Commit** `project join: work in a project from any directory (#7644)`.

### Task 3: `accounts add --project NAME`

**Files:**
- Modify: `internal/cli/accounts_add.go`, `accounts_pool_personal.go` (`personalPoolConfig` and its four callers), `website/content/cli-reference.md`
- Test: `internal/cli/accounts_teammate_test.go`

**Interfaces:**
- Produces: `accountsAddOptions.project string`; `personalPoolConfig(cmd *cobra.Command, project string)`, where the pool commands pass `""`.

- [ ] **Step 1: Write the failing tests**, on `teammateRig`, outside the checkout:
  - `TestAccountsAddStoresInTheNamedProject`: default `beta`, joined `aurora`; `accounts add two --project aurora` reaches aurora's services and no other (`reachedAurora`).
  - `TestAccountsAddRetryNamesTheProject`: the pool edit fails; the error holds `fugaro accounts add two --project aurora` and no `pool add`.
  - `TestAccountsAddSharedTakesTheProject`: two local configs; `--shared --project aurora` writes aurora's file only.
- [ ] **Step 2: Run** `go test ./internal/cli/ -run TestAccountsAdd -count=1`. Expected: the three FAIL, unknown flag.
- [ ] **Step 3: Implement.** Personal: `cloudOptions{project: o.project}`. Shared: `settingsAimedSelection(settingsWriteOptions{project: o.project})`. `accountsAddCommand` appends `--project` when it was given. With no `--project`, the failed-edit message stays as it is.
- [ ] **Step 4: Regenerate the CLI reference and run** `go test ./internal/cli/ -run 'TestAccountsAdd|TestTeammate|AccountsPool|Laconic|Docs' -count=1`. Expected: PASS.
- [ ] **Step 5: Commit** `accounts add: --project names where the token goes (#7644)`.

## Pull request 2: the instructions

### Task 4: `fugaro user onboarding-instructions MEMBER`

**Files:**
- Create: `internal/cli/user_onboarding.go`, `internal/cli/user_onboarding_test.go`
- Modify: `internal/cli/user.go` (register), `root.go:466` table, `report_exempt.go`, `noprompt_harness_test.go`
- Test: `plugin/onboarding_text_test.go`, using `newCommandIndex` and `checkCommand`

**Interfaces, produced:**
- `func OnboardingText(address, project, gcp string, token bool) string`: the message, exported for the plugin's test.
- `func runsBucketHolds(ctx context.Context, lc *localcfg.Config, member string) (bool, error)`: whether any binding of the runs bucket's policy names the member, compared with `sameUserMemberFold`. Client and options as in `doctorRunsBucketIAM`.
- `func routingNamesLauncherPool(ctx context.Context, lc *localcfg.Config) (named, known bool)`: `ownPublishedPolicy`'s routing, else `lc.ModelRouting`; `known` is false where neither holds a table or the read failed.

- [ ] **Step 1: Write the failing tests**, on `userPairRig`:
  - `TestOnboardingTextIsTheSpecs`: `OnboardingText("new@example.com", "acme", "acme-fugaro", true)` equals the spec's block from `Fugaro setup` on, byte for byte. With `false`, step 7 is `fugaro watch` and no `accounts add` appears.
  - `TestOnboardingReadiness`: one row per line of the spec's readiness table, asserting exit, stdout and stderr. Every refusal has an empty stdout. Policies come from `SetBucketPolicy` and `RefuseBucketPolicy`.
  - `TestOnboardingTokenStep`: a chain with the launcher's pool prints it; without one it does not; unreadable routing prints it, with a note on stderr.
  - `TestOnboardingStdoutIsTheMessageAlone`: stdout is exactly `OnboardingText(...)`; `Send these instructions to` and the update note are on stderr.
  - `TestOnboardingRunsInAnAgentSession`, and it writes nothing to the database, the bucket or the config home.
  - `TestOnboardingTextNamesOnlyRealCommandsAndFlags` in `plugin/`: every `fugaro` command passes `checkCommand`; it finds `update-skills`, `project join`, `accounts add` and `watch`, so a parser that finds nothing fails.
- [ ] **Step 2: Run** `go test ./internal/cli/ -run TestOnboarding -count=1` and `go test ./plugin/ -run TestOnboarding -count=1`. Expected: FAIL to compile.
- [ ] **Step 3: Implement.** `addCloudFlags`, `selectProject`, `userLocalConfig`, `userPairMember`. The role comes from `accesslib.Read`; with no Firebase budget, from `terraform.operators` and `terraform.admins`. A project-scoped operator or admin passes. A runs bucket whose name is not `fugaro-runs-<gcp>` is refused before any read. The install line is `userInstallLine`. Messages, stderr:
  - no role: `new@example.com has no role in acme: run fugaro user grant new@example.com --role operator --scope project`
  - not ready: `new@example.com has no access yet: run fugaro update before you send this`
  - unreadable: `could not check whether new@example.com has access yet: run fugaro update first if you just granted the role`
  - viewer or repository scope: `new@example.com's role gives no cloud access yet, so these steps would fail: only a project-wide operator or admin has it`
- [ ] **Step 4: Regenerate the CLI reference and run** at the same time: the two commands of Step 2, and `go test ./internal/cli/ -run 'Laconic|Docs|NoPrompt|ReportExempt' -count=1`. Expected: PASS.
- [ ] **Step 5: Commit** `user onboarding-instructions: the steps for a new operator (#7644)`.

### Task 5: `user grant` and `user add` point to it

**Files:**
- Modify: `internal/cli/user_grant.go` (`userPairDone`), `user.go` (`userEdit`, the `add` help; delete `userInvite`)
- Test: `internal/cli/user_grant_test.go`, `user_test.go` (`TestUserInviteHasNoSecret` goes)
- Docs: `plugin/skills/working/SKILL.md:150`, `docs/how-to/teammates.md`, `docs/gcp-live-checklist.md` if it quotes the invite, `website/content/cli-reference.md`, the release notes of the version that takes this

**Interfaces:**
- Consumes: Task 4's command.
- Produces: `func printOnboardingNext(w io.Writer, member, role, project, words string)`, where `words` is the ` --project NAME` or ` --config FILE` the command was given, else `""`.

- [ ] **Step 1: Write the failing tests:**
  - `TestGrantPointsToTheInstructions`: a project-scoped operator grant prints exactly

```
new@example.com is now an operator of acme.
Next:
  fugaro update
  fugaro user onboarding-instructions new@example.com
```

  - The same with `--project acme` given: both commands carry it.
  - A viewer grant and a `github/acme/*` grant do not name the instructions.
  - `TestUserAddPointsToTheInstructions`: the same block, and neither `invite for` nor `no setup is needed`.
- [ ] **Step 2: Run** `go test ./internal/cli/ -run 'PointsToTheInstructions' -count=1`. Expected: FAIL.
- [ ] **Step 3: Implement.** `userInstallLine` and `TestUserInstallLineMatchesREADME` stay; its message says instructions, not invite.
- [ ] **Step 4: Docs.** The `working` skill names the command after a grant. `teammates.md` opens with it for the admin. The release note is one line, and `### For operators` gets nothing new: no step is owed.
- [ ] **Step 5: Regenerate the CLI reference and run** at the same time, all expected to PASS:
  - `go build ./... && gofmt -l . && go vet ./internal/cli ./plugin`
  - `go test ./internal/cli/ -run 'TestGrant|TestUser|TestOnboarding|Laconic|Docs' -count=1`
  - `go test ./plugin/ ./internal/clidoc/... ./internal/testlabels/ -count=1`
- [ ] **Step 6: Commit** `user grant, user add: point to the onboarding instructions (#7644)`.
