# Reconciliation: a teammate stores their own token with no local config

Checked against `origin/main` at `1ec2601c36`, 2026-12-24. It wins over [spec.md](spec.md).

One capability, so no capability map.

## Assumptions

- A1. "Personal path" means `accounts add`, `accounts pool add` and `accounts pool rm` without `--shared`.
- A2. "The way `fugaro run` does" means `selectProject` (`internal/cli/project.go`), fences included.
- A3. The teammate holds the launcher or operator role, as `docs/how-to/teammates.md` says. Roles do not change.

## Findings

| # | Class | Finding | Consequence |
| --- | --- | --- | --- |
| F1 | Exists | The cause is as the issue says. **Reproduced** on 0.48.0 with an empty home, in a checkout with `project:` and `gcp_project:`: `accounts add`, `accounts pool add` and `accounts pool rm` all answer "no project config; see `fugaro setup --config-only`". | D5050 |
| F2 | Exists | `selectProject` already does what is asked: the checkout, then the shared config, then the CLI fence (`requireCLI`) and the address fence. Every intake verb uses it (`intakeConfigOf`). | No new selector |
| F3 | Wrong | `accounts pool designate` does not go through `settingsSelection`: `accountsPoolDesignateServiceURL` calls `selectProject`. | Out of scope: it works |
| F4 | Wrong | `accounts pool ls` does not either: `craftLsConfig` reads offline and drops the refusal. **Reproduced**: it prints an empty list, no project and exit 0. | D5052 |
| F5 | Gap | `selectSettingsProject` asks the checkout only where several local configs leave the choice open. In a checkout of project B on a machine whose one config is project A, the token is stored in A, silently. | D5050 fixes it |
| F6 | Exists | The shared config never carries `intake:` (`Config.Shared`), but it carries `credentials_service.url`, and `intakeURLOf` derives the intake's address from it. **Verified** by a discarded prototype: the token went to the derived intake and the pool to the credentials service. | No change to what is published |
| F7 | Rule | The token and the person's ID token go to an address read from the runs bucket. Only operators write that object, and `verifyInstallationServiceAddress` checks the address before a token is minted. A caller without `run.services.get` gets one note and goes on. The owner ruled this on 2026-12-07 (`internal/cli/service_fence.go`), and `secrets user set` already sends values this way. | Same fence, not reopened (D5053) |
| F8 | Gap | The personal functions refuse an agent's session only after the selection, which may now read the network. | Refusals first (D5054) |
| F9 | Gap | With no local config and no checkout, the refusal names `fugaro setup --config-only`, which a teammate should not need. | D5055 |
| F10 | Gap | `personalPoolServiceURL` says "this installation's local config", which is false for a shared one. The sentence is pinned in `internal/cli/testdata/laconic_allowlist.txt`. | D5055 |
| F11 | Gap | The shared config drops `pools:` and `credentials:`, so `pool ls` on it would say "no pools are defined: declare one with ... --shared". That is false, and an admin's act. | D5052 |
| F12 | Exists | `--shared` writes the local config, so it needs one. | `settingsSelection` stays for it, and for every other caller |
| F13 | Gap | `docs/how-to/teammates.md` lists the commands that need no setup and does not name `accounts add`. | T1 adds it |

## Decisions

| # | Question | Recommendation | Answer |
| --- | --- | --- | --- |
| D5050 | How do the personal commands pick the project? | As `fugaro run` does. Cost: in a checkout of another project the token now goes to that project, and a checkout with no `project:` is refused. Alternative: fall back only where there is no local config, which keeps F5 | 2026-12-24, Dimi: as recommended |
| D5051 | Do they get `--project` and `--gcp-project`? | No: a teammate works in a checkout. Alternative: the cloud flags on three commands, and a rule for `--shared` | 2026-12-24, Dimi: as recommended |
| D5052 | Is `accounts pool ls` fixed here? | Yes: it reads the shared config, lists the person's own pools, and says the shared pools are not in it. Alternative: a later issue | 2026-12-24, Dimi: as recommended |

## Resolutions

- **D5050, applied.** The three personal functions call `selectProject` themselves and lose their `lc` parameter. The callers branch on `--shared` before `settingsSelection`.
- **D5052, applied.** `accounts pool ls`:
  - selects through `selectProject`, with its own flags. `craft ls` and `routing` keep `craftLsConfig`.
  - on a shared config, prints ``shared pools: not listed, the published config does not carry them`` in place of the "no pools are defined" line and without "(offline)"; with `--json`, on stderr. The document's shape does not change.
  - returns a refusal or a failed read as an error in a checkout or where a flag or the environment names the project. Outside both, with nothing selected, it answers as today (`TestPoolLsSaysWhenNobodySelectedAProject`).
- **D5053.** The address fence is `selectProject`'s, unchanged. Neither command joins `consoleReadPaths`, which would skip it.
- **D5054.** `secretsIntakeRefusal` and the name checks run before the selection.
- **D5055.** Two sentences:
  - `localcfg.Select`, with no config at all and a caller that may read the shared one (`Shared` set): ``no project config: run this in a checkout whose fugaro.yaml has `project:` and `gcp_project:` ``. Offline callers keep today's sentence.
  - `personalPoolServiceURL`: ``this installation has no credentials service: an operator runs `fugaro update` to deploy it``. Its line leaves `laconic_allowlist.txt`.

## Open tensions

None.

## Open items

None.

## UNVERIFIED

- U1. That a teammate's own Google account passes on a real installation, from the bucket read to the stored token. Check 1710 settles it.
- U2. That F5 stores a token in the wrong project. Read in the code, not run.
