# Reconciliation: an accounts command never destroys

Checked against `origin/main` at `50ca74724c`, 2026-12-24. It wins over [spec.md](spec.md).

One capability, so no capability map.

## Assumptions

- A1. "Outside `update`" means the `accounts` commands (D5030).
- A2. "Plans exactly what `fugaro update` would" means both read the same config, not that `accounts` runs every `update` stage.

## Findings

| # | Class | Finding | Consequence |
| --- | --- | --- | --- |
| F1 | Wrong | The cause is not a missing secret or an unread catalog. `localcfg.Load` fills each repository's provider from the project layer, and its base branch from the config's own (`FillRepoDefaults`, #6196). `runAccountsAdd`'s re-read of its own edit is a bare `localcfg.Parse`, which fills nothing. | The re-read config is filled like the loaded one (D5031) |
| F2 | Gap | A repository whose provider only the layer states then has none: `catalogCheckRepo` skips it, `catalogCheckSpec` answers nil, and the module's `count`s go to zero. **Reproduced** on the fake rig: the check is in the tfvars when the entry states its provider, and gone when the layer does. | The fixture must take the provider from the layer; `addRigLocal` states it, so today's tests cannot see this |
| F3 | Gap | The same bug is in `accounts alias set`, `accounts alias rm` and `accounts switch` (**reproduced**). `accountsRmResolve`, through `localcfg.ParseJoined`, has it too (**reproduced** in the third review round). All five converge through `accountsAddRunStages`. | One fix, five re-reads (F14 is a sixth) |
| F4 | Exists | `(*localcfg.Config).FillLike` is the helper for this, and `catalogConfig` already uses it after its own re-read. | No new helper |
| F5 | Exists | `chainApply` reads the file again with `localcfg.Load`, so the commands that converge through it are filled. | Out of scope |
| F6 | Gap | The guard passed the plan by design: a recreatable delete needs no approval (D3427, D3430). It has no notion of which command is running. | The fence is a new rule, in front of the gate and the guard (D5030) |
| F7 | Exists | A root can already be skipped with one line while the later stages go on: `errRootDeferred`, `rootDeferredLine` and `guardDeferred` (D3450). | The fence reuses it (D5032) |
| F8 | Gap | The reports of these commands end on "Nothing else to run", which is false once the root was skipped. `accounts add --help` also says what is left is "never an update". | D5033 |
| F9 | Gap | "Rerun `fugaro accounts add`" replays the same destroy. With F1 fixed the rerun plans no destroy; with the fence it cannot apply one. | No change to the resume line |
| F10 | Rule | `fugaro update` is the whole upgrade (CLAUDE.md). An installation already hit is repaired by the next `fugaro update`, which plans the missing resources again. | No migration and no operator step |
| F11 | Gap | A second apply follows the first: `newInstallationStage` calls `fillCredentialsAudience`, which plans the same root again when a service URL or the intake's people moved, and its guard admits recreatable deletes. It would apply what the fence held, or stop the run before Policy when the fenced plan was to create the service. | The stage returns once the fence held, and the fence judges the second plan too (D5032) |
| F12 | Gap | `accounts switch` deletes jobs before the plan: `retiresProjectJobs` admits its door, and `TestAccountsSwitchAdmitsAJobItCanRetire` pins it (#4109). `fugaro update` retires the same jobs. | D5035 |
| F13 | Gap | After a deferral `install` still writes the config and reports `written`, so a base pin no apply deployed could be recorded. | The fence writes no config from that root (D5032) |
| F14 | Gap | `writeConfig` re-reads a config that moved mid-run with `ParseJoined` and no fill, then replaces the run's own. `newInstallation2Stage` recomposes the catalog check from it, so `fugaro update` may lose it too (read, not reproduced: U4). | The same `FillLike`, in T1 |
| F15 | Exists | `fugaro apply` also runs the Installation stage, unfenced, and `accounts rm` names it when a stage fails. Its config is filled (F5). | Out of scope: the fence is the `accounts` commands' (D5030) |
| F16 | Exists | `accounts rm` deletes the removed account's own secret through the API before the converge (`accountsRmDelete`), and its bundle entry and review-signing keys (`accountsRmBundle`). That is what the command is for. | Not the fence's: it judges plans (D5032) |
| F17 | Gap | A person dropped from the workspace roster is a delete that only the second plan holds: `renderIntakePeople` runs inside `fillCredentialsAudience`. | These commands leave the roster to `update` (D5032) |
| F18 | Gap | The Repository stage can delete too: `retireSharedRoot` retires the checkout's own root, by plan and through the Cloud Run API, once a shared job serves the repository. | Not fenced: D5036 |

## Decisions

| # | Question | Recommendation | Answer |
| --- | --- | --- | --- |
| D5030 | Should a converge outside `update` be barred from destroying? | Fence the `accounts` commands: a plan that deletes anything is not applied, and the line says to run `fugaro update`. Alternatives: fix and tests only (a future mismatch destroys silently again); every command but `update` (larger, and some may delete on purpose) | 2026-12-24, Dimi: as recommended |
| D5034 | Who makes the fix (T1)? | The session preparing 0.49.0 | 2026-12-24, Dimi: as recommended. That session confirmed it is building it, without the fence |
| D5035 | `accounts switch` deletes leftover per-account jobs on purpose. Keep that? | Leave it to `update`: no launch uses those jobs. Alternative: keep it as the fence's one exception, with an allow-list | 2026-12-24, Dimi: as recommended. Reverses that part of #4109 |
| D5036 | Should the fence also stop the Repository stage from retiring the checkout's old root (F18)? | No: it is deliberate cleanup, done only once a shared job serves the repository and nothing runs on the old one | 2026-12-24, Dimi: as recommended |

## Resolutions

- **D5031.** Each of the five re-reads calls `after.FillLike(lc)` once it parses, `lc` being the config the command loaded. `writeConfig`'s re-read does the same (F14).
- **D5032.** The fence:
  - Applies when the run's door is `accounts add`, `accounts rm`, `accounts alias` or `accounts switch`.
  - Reads the installation root's saved plan. Any change whose actions include `delete` trips it, a replace included, and no allow-list exempts one. A removal a new release makes therefore also waits for `update`.
  - Sits in `installRoot`'s cycle, after the plan is shown and before the gate and the guard.
  - Applies nothing to that root, through F7's deferral. `install` then writes no config from it (F13), and the Installation stage returns before `fillCredentialsAudience` (F11).
  - Covers `fillCredentialsAudience`'s own plan too (F17). On these doors that function does not render the intake's people, so its plan holds the service URLs alone and a URL is never held back by a roster change. Its plan is still judged: if it deletes, it is not applied, its tfvars are put back, and the line is ``applied, except N removals; run `fugaro update` ``.
  - Lets the later stages, Repository and then Policy, run, so the account change is published.
  - Prints one line: ``nothing was applied: the plan removes N resources; run `fugaro update` ``.
  - Leaves `accounts rm`'s deletes of the account's own credentials alone (F16).
  - Asks nothing and adds no flag.
  - Does not cover the checkout's repository root: the issue is about the installation root.
- **D5035, applied.** `retiresProjectJobs` admits `fugaro update` alone.
- **D5033.** When the fence held, `accountsAddRunStages` says so in a value of its own, never by matching the stage's text, and every "Nothing else to run" line (`accountsAddKeyServingLine`'s included) becomes ``Left to run: `fugaro update` (the installation was not converged).`` If another step is also left (`fugaro creds set`), both lines print. The exit code does not change: the policy, which launches read, is published. `accounts rm` clears its owed installation step, as it does today for a D3450 deferral, but records no `LastApply`.

## Open tensions

None.

## Open items

- O1. The corrections made after the third review round (F18, the roster rule and the second line of D5032) have had no review of their own.

## UNVERIFIED

- U1. Settled: `accounts rm` is affected (F3).
- U2. That the reporter's project takes its provider from the layer. Their `projects/<name>.yaml` would settle it: the affected `repos` entries state no `provider`. The symptom matches F2 exactly.
- U3. That a Terraform plan of the fixed tfvars has no destroy on a real installation. The fake rig scripts its plans, so T1 asserts the tfvars and not a real plan.
- U4. That `fugaro update` loses the catalog check through F14. A test that rewrites the file mid-run would settle it.
