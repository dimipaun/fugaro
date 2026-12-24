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
| F6 | Exists | The published config is `fugaro/project-config.yaml`, read first (`readBootstrap`), or the legacy `fugaro/config.yaml` where there is none. The first carries `intake.url` (D4484). The second refuses it, and `intakeURLOf` derives the address from `credentials_service.url`. Both work with no change; the derived one was **run** in a discarded prototype. | No change to what is published |
| F7 | Rule | The token and the person's ID token go to an address read from the runs bucket. Three limits, all of which `secrets user set` has today: (a) `verifyInstallationServiceAddress` compares `credentials_service.url` alone; `intake.url` is held only to `fugaro-intake-<id>.run.app` (D4487, a limit `SECURITY.md` states). (b) A caller without `run.services.get`, which no Fugaro role grants, gets a note and goes on. (c) The checkout's `gcp_project:` chooses the bucket, so a hostile clone, or a hostile pull request's branch checked out in the real repository, can name its author's project and pass both fences. The sign of it is the `project: X (GCP Y)` line. No prompt stands in front: `accounts add` sends the ID token to read the pool before it asks for the value, and `pool add`, `pool rm` and `pool ls` have no prompt. For a user login that token has gcloud's own audience (`personIdentityArgs`), so its receiver can replay it. Only operators write the published files. | Same fence (D5053). (c) is new for all four commands, which never read a checkout's `gcp_project:`; see O2 |
| F14 | Gap | `fetchSharedConfig` uses a cached copy for 24 hours (`SharedFreshFor`) with no note, so after an operator's `fugaro update` a teammate can still read "no credentials service" or "no shared pools" for a day. | Accepted: every shared-config command does. Check 1710 starts with an empty cache |
| F15 | Gap | `docs/project-claude-accounts.md` §13 says the three pool commands are "**offline**". | T2 corrects it, and the same comment in `accounts_pool.go` |
| F8 | Gap | The personal functions refuse an agent's session only after the selection, which may now read the network. | Refusals first (D5054) |
| F9 | Gap | With no local config and no checkout, the refusal names `fugaro setup --config-only`, which a teammate should not need. | D5055 |
| F10 | Gap | `personalPoolServiceURL` says "this installation's local config", which is false for a shared one. The sentence is pinned in `internal/cli/testdata/laconic_allowlist.txt`. | D5055 |
| F11 | Gap | `pool ls` on a published config lists the pools it carries. The project document carries `pools:`; the legacy file never does, so there "no pools are defined: declare one with ... --shared" may be false, and is an admin's act. | D5052 |
| F12 | Exists | `--shared` writes the local config, so it needs one. | `settingsSelection` stays for it, and for every other caller |
| F13 | Gap | `docs/how-to/teammates.md` lists the commands that need no setup and does not name `accounts add`. | T1 adds it |

## Decisions

| # | Question | Recommendation | Answer |
| --- | --- | --- | --- |
| D5050 | How do the personal commands pick the project? | As `fugaro run` does. Cost: in a checkout of another project the token now goes to that project, and a checkout with no `project:` is refused. Alternative: fall back only where there is no local config, which keeps F5 | 2026-12-24, Dimi: as recommended. Added after review, not part of the question asked: F7 (c) |
| D5051 | Do they get `--project` and `--gcp-project`? | No: a teammate works in a checkout. Alternative: the cloud flags on three commands, and a rule for `--shared` | 2026-12-24, Dimi: as recommended |
| D5052 | Is `accounts pool ls` fixed here? | Yes: it reads the shared config, lists the person's own pools, and says the shared pools are not in it. Alternative: a later issue | 2026-12-24, Dimi: as recommended. **Amended after review**: the premise was wrong, since the project document carries the shared pools (F11). They are listed where the config has them; the line prints only where it has none |

## Resolutions

- **D5050, applied.** The three personal functions call `selectProject` themselves and lose their `lc` parameter. The callers branch on `--shared` before `settingsSelection`.
- **D5052, applied.** `accounts pool ls`:
  - selects through `selectProject`, with its own flags. `craft ls` and `routing` keep `craftLsConfig`.
  - lists the shared pools the published config carries. Where it carries none, it prints ``the published config lists no shared pools`` in place of the "no pools are defined" line (on stderr with `--json`). That is true of both files, so the command need not know which was read.
  - leaves "(offline)" out of the header on a published config. The `--json` document's shape does not change.
  - with shared pools and `--json`, tries the usage and bundle reads as the teammate, as it does today for anyone. Each one refused is a note on stderr.
  - returns a refusal or a failed read as an error in a checkout or where a flag or the environment names the project. Outside both, with nothing selected, it answers as today (`TestPoolLsSaysWhenNobodySelectedAProject`).
- **D5053.** The address fence is `selectProject`'s, unchanged, with F7's limits. Tying `intake.url` to the installation's own service would reopen D4487 for every intake verb, so it is not done here. Neither command joins `consoleReadPaths`, which would skip it.
- **D5054.** `secretsIntakeRefusal` and the name checks run before the selection.
- **D5055.** Two sentences:
  - `localcfg.Select`, with no config at all and a caller that may read the shared one (`Shared` set): ``no project config: run this in a checkout whose fugaro.yaml has `gcp_project:`, or `fugaro setup` for a new project``. Every command that uses `selectProject` prints it, `fugaro run` included, so it keeps the pointer to setup. Offline callers keep today's sentence.
  - `personalPoolServiceURL`: ``this installation has no credentials service: an operator runs `fugaro update` to deploy it``. Its line leaves `laconic_allowlist.txt`, and `laconicAllowlistMax` drops by one.

## Open tensions

None.

## Open items

- O1. The owner to confirm D5052 as amended.
- O2. **Before T1 is approved**, the owner to accept F7 (c) or ask for more. D5050 was answered without it. It holds today for `secrets user set` and `accounts pool designate`; T1 and T2 add four commands, `pool ls` among them, which looks like a plain read. F7 (a) could go in the same issue.
- O3. The corrections made after the second review round have had no review of their own.

## UNVERIFIED

- U1. That a teammate's own Google account passes on a real installation, from the bucket read to the stored token. Check 1710 settles it.
- U2. That F5 stores a token in the wrong project. Read in the code, not run.
