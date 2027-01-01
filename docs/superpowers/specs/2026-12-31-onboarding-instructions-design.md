# Instructions for a new operator, and `fugaro project join` (#7644)

Issue: #7644. Status: approved by the owner, 2026-12-31.

## Why

An admin who grants a role writes the setup steps by hand, and gets them wrong. Fugaro knows every step.

## Goals

- `fugaro user onboarding-instructions MEMBER` prints steps ready to paste. It writes nothing.
- Whoever follows them can run `fugaro watch` from any directory: no flag, no checkout, no `fugaro setup`.
- `user grant` and `user add` point to that command and carry no steps of their own.
- A joined project works like any other: `fugaro update` sets the machine up for it, its queued work runs, the console lists it, and `fugaro project leave` undoes the join.

Not goals: sending the message, cloud access for viewers or repository-scoped roles (below).

Must not happen: a token stored in another project than the instructions name; a machine with a working project that stops working because it joined a second one.

## Approaches

How a machine comes to know the project:

- **A separate join command (the owner's choice).** Remembering is always deliberate, and everyone takes the same step.
- **Any command given `--gcp-project` remembers it.** One command fewer, but a one-off look at a project is remembered too.

What join saves:

- **The project's name and GCP ID (the owner's choice).** Commands go on reading the published config, so nothing goes stale. Every reader of the project list has to be looked at.
- **A full local config.** Fewer readers change, but the copy goes stale and the machine is treated as an admin's.

## `fugaro project join GCP_PROJECT`

1. Refuse in an agent's session, as `project use NAME` does.
2. Read the project's name from the marker in `gs://fugaro-runs-<id>`, then the published config. This proves the person has access.
3. Save the pair, one file per project under the config home's `state/`, so two commands at once cannot lose either.
4. Record the GCP project as one the person named (`TrustTokenProject`), as `--gcp-project` does today.
5. Settle the default, only where none is saved: the project that was already the only one here, else the joined one if there was none.

6. Set this machine up: the Claude Code plugin and the orchestrator's login unit, the machine's half of `fugaro update`. It never changes the cloud project, for an admin either.

If step 6 fails, the join stands, and the error names `fugaro update` as the retry. Joining again repairs whatever is missing and changes nothing else. A name already joined, or set up here, with another GCP project is refused, naming the file to remove if the old one is stale. No access says: ask an admin to run `fugaro update`.

The person types the GCP ID, so it is trusted as much as `--gcp-project` is now. The check of the credentials service's address before a token is sent stays as it is.

## Selecting a joined project

A joined project counts wherever a local config does today: `--project`, `FUGARO_PROJECT`, the only project, the saved default. A local config of the same name wins.

- A checkout naming a joined project with no `gcp_project:` line uses the joined ID. One that names another ID is refused.
- A command that needs a local config refuses a joined project by name. It never picks another project instead.
- `fugaro setup` creating a project ignores joined ones. `fugaro update` does not (below).
- An agent's session uses a joined project when it is the only one, and still never reads the saved default.

| Reader of the project list | Joined projects |
| --- | --- |
| Selection, `project use`, doctor's default-project and no-installation checks, the `--project` a printed command carries | counted |
| `project destroy` and `--forget` cleanup | the joined file goes too |
| The orchestrator daemon, `config list` | counted, each in its own way (below) |
| `workspace` | not counted: it reads what only a local config holds |

Outside a checkout, "no project config" says to run `fugaro project join <gcp-project>`, or `fugaro setup` for a new project.

## `fugaro project leave NAME`

It removes the join, the saved default when it names this project, the project's caches and its entry among the projects this machine sends a login to. The daemon stops serving it at its next cycle; the plugin and the login unit are the machine's, and stay. The person's role and stored token stay in the cloud, and the command says so.

It refuses a project set up here with a local config, and an agent's session. Leaving a project that is not joined says so and succeeds.

## `fugaro update` on a machine that joined

Join sets the machine up the first time. `fugaro update` stays the one command that keeps it up to date and repairs it, for everyone (D5301), and both run the same code.

- **An operator:** it updates this machine only, as today, and now also installs the orchestrator's login unit when there is none. Each person has their own queue (#7364) and only their own daemon starts it, so without the unit queued work never runs. This amends D5306. It holds for a joined project only: one known just from a checkout is not in the daemon's list.
- **An admin:** it takes the project's name and GCP ID from the join, where it asks for them today, and writes the local config from the installation.

As for an admin today, an update at a terminal puts back a unit that `fugaro orchestrator uninstall` removed.

## The orchestrator daemon

It serves every joined project with no setting: it starts only what its own person approved, so there is nothing to opt into. It reads the published config and checks the credentials service's address before sending anything, as the single-project daemon does. A failed read of the config never stops a loop that is running.

## The console

`config list --json` gains a row for each joined project, with a new field `joined: true`. The command stays offline: region, base branch and enrolled repositories come from the cached published config, and are empty where there is none. The console needs no new command. A launch keeps its present rules, so it is refused where no base branch is recorded.

## `accounts add --project NAME`

The token goes to the project the instructions name, whatever the default is. It works with and without `--shared`.

## The instructions

```
Send these instructions to new@example.com:

Fugaro setup

1. Install the Fugaro CLI:
   brew install dimipaun/tap/fugaro
   If Homebrew isn't installed: https://brew.sh
2. Check that you have the gcloud CLI:
   gcloud version
   If it isn't installed: https://cloud.google.com/sdk/docs/install
3. Check that you have Claude Code:
   claude --version
   If it isn't installed: https://code.claude.com/docs/en/setup
4. Sign in to Google as new@example.com:
   gcloud auth application-default login
5. Join the project. This also installs the Claude Code plugin and your orchestrator:
   fugaro project join acme-fugaro
6. Load the plugin in Claude Code sessions that are already open:
   /reload-plugins
7. Store your Claude token:
   fugaro accounts add my-claude-token --claude --project acme
8. Check that it works:
   fugaro watch --project acme
```

- Step 7 appears only where the project's routing names the launcher's own pool. If the routing cannot be read, it appears, with a note to the admin on stderr.
- Without a Firebase budget there is no queue, so step 5 does not name the orchestrator.
- Only the message goes to stdout. The first line above and every note for the admin go to stderr, so a pipe carries the message alone.
- The admin running the command needs a local config, as `user grant` does. An agent's session may run it: it only reads.

**Whether the person is ready.** The command reads their role, then the runs bucket's IAM policy:

| State | What it does |
| --- | --- |
| No role | refuses, naming `fugaro user grant` |
| Role, no bucket access yet | says first: run `fugaro update` before you send this; then the steps |
| Bucket policy unreadable | says it could not check; then the steps |
| No Firebase budget, and a group is on the config's lists | says it cannot tell whether the person is in it; then the steps |
| Viewer, or a role on some repositories only | refuses: this role gives no cloud access, so the steps would fail |
| A runs bucket with a name of its own | refuses: teammates cannot find its published config |

**The viewer row differs from the issue**, which gives a viewer every step but the token. `fugaro update` derives cloud access from project-scoped operator and admin roles alone. The Terraform modules take a `viewers` list, and nothing in the CLI fills it. Giving viewers access is a change to who can read a project, so it is an issue of its own (#7654); this row goes when that lands.

`gcloud` gets no minimum version: neither the code nor the docs hold one.

## `user grant` and `user add`

```
new@example.com is now an operator of acme.
Next:
  fugaro update
  fugaro user onboarding-instructions new@example.com
Only a project owner, or an admin an earlier update gave access, can run the update.
```

Printed for a project-scoped operator or admin. Any other grant keeps today's line. `user add`'s invite goes.

## Tests

- Every command and flag in the text exists in the CLI, checked as the plugin's skills are.
- From an empty home and outside a checkout: join, `accounts add --project`, then `watch` with no flag.
- With one project set up here, joining a second leaves the first selected. With two and no default, nothing is guessed.
- `accounts add --project` for a project that is not the default stores the token in the named one.
- A command that needs a local config refuses a joined default, though another project is set up here.
- A checkout naming a joined project with another GCP ID is refused.
- Each row of the readiness table; routing with and without the launcher's own pool.
- `project join` and `project leave` in an agent's session write nothing.
- Join installs the plugin and the unit, for an operator and an admin, and writes nothing to the cloud.
- A failed plugin install leaves the project joined; `fugaro update` finishes it.
- Join, then leave: the config home and caches are as before the join. The plugin and the unit stay.
- A joined operator's `fugaro update` installs the unit; a second run changes nothing; an operator who is only in a checkout gets none.
- The daemon serves a joined project, stops when it is left, and keeps running through a failed config read.
- `config list --json` lists a joined project with and without a cached config, and opens no bucket.

## Left to the builder

Exact wording, the state file's name, and the docs that change: `docs/how-to/teammates.md`, the CLI reference, the `working` skill and the release notes.

Three pull requests: join, selection and `accounts add --project`; then leave, the daemon, the machine setup in join and update, and the console's list; then the instructions, so they go out once every step in them works.
