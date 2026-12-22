# Reconciliation: your own pool at the grant

Checked against `origin/main` at 2fac3d593b on 2026-12-21. Where this file and `spec.md` disagree, this file wins.

## Assumptions

- "Your own personal pool" is a record `personalPoolFor` (`internal/credsvc/launcherpool.go`) finds for the grant's verified principal in the installation's project (`installationProject`).
- The fix is in the slip grant alone. The walk and the resume grant already serve a personal pool (F2).

## Findings

- **F1 (Confirmed).** `grantPool` (`internal/credsvc/slip.go`) checks every pool a grant names (`grantNamedPools`: `named_pool`, then each `pool` source) with `publishedPool` over `craft_pools`. A personal pool is in no published block, so `fugaro run --pool <own pool>` is refused with `errGrantNoPool`.
- **F2 (Already there).** The walk serves a personal named pool: `planSource`'s `launcher-pool` arm (`chain.go`) asks `designatedPool` → `LauncherPool` (`launcherpool.go`), which falls through to `personalPoolRef` for a name the node does not hold, and reads the members with `personalPoolFor`. The resume grant (`pause.go`, `grantResume`) resolves the paused run's pool the same way. Only the first grant is missing.
- **F3 (Scope).** Only `named_pool` may resolve to a personal pool. A `pool` source resolves the published node alone (`planSource`'s `pool` arm, `namedPool`), so a personal name there is a source nothing serves and stays `errGrantNoPool`.
- **F4 (Shadowing).** `LauncherPool` never falls through to the store for a name the node holds in either block (`poolHeldByNode`), so a personal pool never shadows a published one. The grant must keep the same order: a published pool that does not serve the launcher stays `errGrantNotInPool`.
- **F5 (Missing).** `grantPool` takes the caller's account only. The personal read needs the verified principal (`caller.Principal`) and the project (`installationProject`).
- **F6 (Missing).** A store that cannot be read (`personalPoolFor`'s error, including `errNoDesignationStore`) is this service's state, not a refusal of the request: answered unavailable, like `errPolicyUnreadable`.
- **F7 (Edge).** `LauncherPool` resolves nothing on a node that is not migrated (`migrated`), and the designation route refuses there. A grant naming a personal pool on such a node would name a pool the walk never resolves.
- **F8 (Shared file).** personal-pools-default task S2 (approved, not launched) rewrites `grantPool` and writes `slip.go`, `chain.go`, `pause.go`.
- **F9 (Wording).** `errGrantNoPool`'s text says "no pool of the project's published policy has that name", which is no longer the whole rule.
- **F10 (Tests).** No test pins `errGrantNoPool`; the grant's named-pool tests are in `internal/credsvc/slip_chain_test.go` (`TestANamedPoolIsGrantedOnlyToItsOwner`).

## Decisions

| # | Question | Recommendation | Answer |
| --- | --- | --- | --- |
| D4780 | Which release ships the fix? | 0.46.0, with personal-pools-default, which makes personal pools the default. | 2026-12-21: 0.46.0. |
| D4781 | Order against personal-pools-default S2 (both rewrite `grantPool`)? | Its own task, landed before S2; S2 starts on top. | 2026-12-21: own task, before S2. |
| D4782 | Live verification? | New owner-run Check 1530 on Check 1520's setup: one run with `--pool mine`. | 2026-12-21: new Check 1530. |

## Resolutions

- **R1 (F1, F3, F4).** For `named_pool` only: a pool in `craft_pools` decides as today. Otherwise, a name the node holds in either block (`poolHeldByNode`) is `errGrantNoPool`, so a name only in `model_routing.pools` is never shadowed (amended after review). A name in neither is read with `personalPoolFor(caller.Principal, name, project)`; found admits it, not found is `errGrantNoPool`. A service-account caller is never a person, so it stays `errGrantNoPool`. A `pool` source is unchanged.
- **R1b (review round 2).** `named_pool` is the caller's own bytes and, after G1, part of a store path whose error is logged: it is held to `config.ValidCredentialRef` before the store read, as the personal-pool routes do (`personalpool_route.go`), and a bad name is `errGrantNoPool`.
- **R1a.** One read: `migrated` and `poolHeldByNode` judge `grantPool`'s own `shared`, never a second `sharedPolicy` or `LauncherPool` read.
- **R2 (F5).** `grantPool` takes the caller (account and principal) instead of the account; the project is read with `installationProject`. No project means no personal pool (not found), as in `LauncherPool`; the designation route answers unavailable there instead, and the grant keeps `LauncherPool`'s reading because it admits only what the walk resolves.
- **R3 (F6).** A failed store read is a new sentinel, answered `StatusUnavailable` / `ErrorStateUnavailable` in the grant's switch with the existing `personalPoolStoreUnread` line (`your personal pool could not be read`). The store's error names the subject's node path: it is logged, never answered (amended after review). The new sentinel is not `errPolicyUnreadable`: its answer is the fixed line, never the store error's text.
- **R4 (F7).** On a node that is not migrated, or with no published policy, a personal pool is not looked up: `errGrantNoPool`, as today. The grant admits what the walk would resolve, nothing more.
- **R5.** A declared personal pool with no members is admitted, like an empty published pool; the walk then falls back (D3180).
- **R6 (F9).** `errGrantNoPool` reads `no published pool or pool of yours has that name`.
- **R7.** `Slip.Pool` (the pool that decided the credentials) is unchanged; `named_pool` is recorded as sent. The slip's shape does not change.

## Open tensions and items

None.

## Considered and declined

- A CLI-side check of `--pool` before the grant: the service is the authority, and the CLI cannot read another person's store.
- Resolving the named pool once and pinning it in the slip: that is S2's `resolved_pool` (D4770), not this fix.

## UNVERIFIED

None. UV1 (a workspace-scoped grant) was settled in review: on a workspace deployment the slip path goes to `personGrant` and never reaches `slipGrant` (`server.go`, `scope_workspace.go`), and under the installation scope `Policy()` is `s.cfg.Policy` (`scope_installation.go`), the same reader `sharedPolicy` uses.
