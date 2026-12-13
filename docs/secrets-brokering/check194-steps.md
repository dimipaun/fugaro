# Check 194 — the owner's steps (a repository's workflow secrets read by the credentials service)

**Status: written by task B3.6 of the secrets-brokering plan and rewritten after the flip; run by the
owner, task B3.7.** NOT RUN. No agent runs any step of it, and no agent has: what it measures is a live
installation, real runs, and the credentials service's own answers about them. A **FAIL** means the
installation is wrong — S3 is not in place in the repository under test, or the flip has not reached its
jobs — and it comes back to the owner as a decision, never as something to work around. A row the check
could not measure reads **INFO** and never FAIL, and the verdict is then `2` ("could not measure"): that
is not a finding about the installation, and a FAIL is never the check being stale.

The flip (**B3.8**, **G17**) is in the release and deployed, so this check has **one pass and no switch
mode**: it reads the installation as it is now — no job of a repository hands a run a workflow secret in
any form, and the value a run uses is fetched from the credentials service instead. The check is
`scripts/live-checks/check194.sh`, one script and one mode. The register's section is
`docs/gcp-live-checklist.md`, "Check 194", and that is where the block you paste back is recorded; the
script's own header carries what it settles (the reconciliation's **D2073**, **D1262**, **D1264**,
**D1267**, **D2313**, **G18**, **G19**, **F33**, **F4** and **R6**), what it creates, what it costs and
what its restore deletes. Read those before you start. This file is the commands.

## What you need

Every value below has a default, and the check runs with no arguments at all when the installation is the
usual one: the two sandbox repositories (`edgeappinc/fugarosandbox` under test, `dimipaun/fugarosandbox`
as the second), the two variables of the workflow under test (`DEPLOY_TOKEN` and `PROJECT_TOKEN`) and the
local config's own `budget.rtdb_url`. Name another with `CHECK194_REPO`, `CHECK194_OTHER_REPO`,
`CHECK194_ENV_ONE` and `CHECK194_ENV_TWO` if your sandbox repositories differ. Two values have no default
because they are this machine's — the Realtime Database URL and the installation's project name, both read
out of `~/.config/fugaro/projects/fugaro.yaml` — and the check refuses with the one line that says which
to export (`CHECK194_CONFIG=<that file>`).

- **Installation `fugaro` only.** The project (`fugaro-dev`) and the region (`us-east5`) are hard-coded
  in the script and never read from `gcloud config`; `fugaro doctor --project fugaro --all` must print
  its `project: … (GCP fugaro-dev,` line (the check reads that **line**, not doctor's exit status, which
  is `1` whenever any check of its own failed), and `fugaro version` must not be a development build: a
  build from a checkout resolves no released credentials-service image to deploy, and this whole reading
  is about what that image does. A development build is recorded as a FAILed `fugaro-version` row rather
  than a stop, so read that row before you spend forty minutes on a run. Never `belong`, and **you** run
  it: a coding agent's session is refused on sight (`CLAUDECODE` and the like).
- **The repository under test must declare two workflow secrets, one of them project-wide by its
  allow-list entry.** In its own `fugaro.yaml`:

  ```yaml
  version: 2
  workflows:
    go:
      commands:
        build:
          - |
            set -e
            <this repository's build>
        test:
          - test -n "$DEPLOY_TOKEN"  || { echo "DEPLOY_TOKEN is empty"; exit 1; }
          - test -n "$PROJECT_TOKEN" || { echo "PROJECT_TOKEN is empty"; exit 1; }
      secrets:
        - { name: deploy-token, env: DEPLOY_TOKEN }
        - { name: pool-token,   env: PROJECT_TOKEN }
  ```

  The `test:` half is the verify stage's own command, and **failing on an empty variable is the whole
  point of it**: a run that finished read both values, which is half of what the `served` row measures.
- **Two entries in the operator-local `workflow_secrets` block** of this machine's config
  (`~/.config/fugaro/projects/fugaro.yaml`) — the block only the owner writes, never a repository's own
  file. One lists the repository under test and one admits the whole workspace, and **both are stored
  project-wide**:

  ```yaml
  workflow_secrets:
    deploy-token:
      allow_data_to: [<workspace>/<the repository under test>]
    pool-token:
      allow_data_to: ["<workspace>/*"]
  ```

  Each entry is what gives its name a project-wide meaning: with the entry, `fugaro secrets set
  deploy-token` (and `pool-token`) stores the **project's own** container — it asks for the value at
  your own terminal and never prints it — and `fugaro secrets allow deploy-token <workspace>/<repo>`
  writes the list if you would rather not edit the file by hand. A name with no entry, or an entry that
  lists nothing, stays a repository's own copy and is not what this check reads.
- **What the record will name, and why it is not the repository's own container (D2313, decided
  2026-11-13, after this check was planned).** A repository-level secret is accepted and ignored, so the
  container a workflow secret's value comes from is the installation's **project-wide** copy and never
  the repository's own: the record names `fugaro-project-<installation>-<name>-<16 hex>`
  (`gcp.ProjectSecretID`) and never `fugaro-<readable slug>-<name>-<16 hex>` (`gcp.SecretID`) — for this
  installation, `fugaro-project-fugaro-deploy-token-…`. The plan's "one per-repository and one project
  workflow secret" is therefore read as the allow-list read the two ways it can be written: the entry
  that lists **one** repository, and the entry that admits the workspace. **Both** entries still produce
  a project container, and that is not a FAIL: a row that demanded a repository container here would
  refuse every installation the merged code can produce.
- **Both repositories must have been through `fugaro update --repo`** since the release that carries
  B3.1, because the check reads each repository's `creds/workflowsecrets/<slug>` record at the slug the
  installation derives for it — `task.Slug` over its provider and its canonical name, printed by `fugaro
  project repos status --json` — and never at a path spelled out of its name or taken off a job's
  `fugaro_repo` label, which a repository served by the installation's shared profile job does not have;
  a repository whose record node is not there reads `INFO` (verdict `2`). The repository under test is the one the check launches a run in; the
  **second** repository is read and never launched in, and it is the one the per-repository entry must
  **not** list — that is what makes the boundary readable at all.
- `bash`, `mktemp`, `python3`, `gcloud`, `curl` and `fugaro` on PATH, with `gcloud` authenticated as
  you. It is asked for read-only reads: `run jobs list`, one execution's description, Cloud Logging, and
  — with `gcloud auth print-access-token` — a GET of each record out of the installation's own Realtime
  Database. The records are **read and never written**: the record is what the service serves a run from,
  and a check that rewrote one and failed to put it back would point every fetch of that repository at
  another container.
- **One throwaway run, and wall clock.** It writes one line to `CHK194.md`, commits it, pushes a branch
  and opens a pull request — so it takes as long as a run of that repository takes (about 40 minutes).
  **Wall clock, not money**: nothing is created in the project, and it is an ordinary run of a sandbox
  repository.

## The step

**One command**, at your own terminal:

```sh
bash scripts/live-checks/check194.sh
```

That is the whole check: every value it needs has a default. Add `--dry-run` for the plan first: it
prints every command a real run would run and **calls nothing at all** — no `gcloud`, no `fugaro`, no
`curl` — so it is what to try if you are not sure your shell is the right one. A coding agent's session
is refused either way.

Progress goes to stderr; one `CHECK 194 RESULT` block goes to stdout, at the end. **Paste that whole
block back to the coordinator** and nothing else: it carries both repositories, the record's key and the
container it names for each variable, the run's id, outcome and pull request, and what the second
repository's own record and jobs hold — and **no workflow secret's value**: the value is never read by
this check at all (the record holds container IDs, an audit line holds the container's name, and a job's
spec holds the secret reference its variable is fed from), and credential-shaped text in any message is
redacted besides.

Its run is named from today's UTC date and time plus four hex characters (`-0197`); set
`CHECK194_RUN_ID` to reuse a base. Check 193's own four are `-0193` to `-0196`.

## What each row means

- **`slug`** — the key the repository's record is read at: what `fugaro project repos status --json`
  derives for it (`task.Slug`, the readable path, a `-` and 16 hex). A job of the repository that writes
  its own `fugaro_repo` label is cross-checked against it and a mismatch is a FAIL; a job carrying none —
  the state of a repository served by the installation's shared profile job — is not one, and the row says
  so. The check never spells the slug out of the repository's name.
- **`record`** — the repository's `creds/workflowsecrets/<slug>` node, read out of the installation's own
  database at the slug `fugaro project repos status --json` gave the `slug` row. Four things are one fact: the node is
  there; its shape is **closed** (`version` and `workflows`; per entry `env` and `id` — every member of
  it is a NAME, and a member this release does not model is a FAIL rather than a shrug, because a member
  nobody reads is one that could hold a value, **G18**); it names a container for **each** of the two
  variables; and each of those is a **project** container of this installation (**D2313**, above). A
  record that fails here stops the check **before any run is launched** — a FAIL that costs no run is
  worth more than one that costs two — and leaves the `served` row to say it could not be measured.
- **`no-mounts`** — no job of the repository hands a run either variable **in any form** (not "fed from
  another container": not there at all, plain value included). That is what the flip is: the value is in
  the service and nowhere in the job. The address the run reaches the service at is deliberately **not**
  part of this row: `FUGARO_CREDENTIALS_SERVICE_URL` is a **launch-time** entry — `fugaro run` hands it
  to the backend, which puts it in the **execution's** container overrides (`internal/cli`'s
  `credentialsServiceLaunchEnv`, `internal/backend/gcp`'s `Launch`) — so no job template of a repository
  carries it. What the address is for is read where it lives: the `served` row, on a run whose job held
  neither variable and which finished with both values, is a fetch that could only have been made with
  it — a run launched without it meets an empty variable at its own verify.
- **`served`** — the run finished on a job that mounts neither variable, and the service's own
  `credsvc: audit` lines for it name **both** containers the record names under the purpose
  `workflow-secret`. Those two together are the fetch: the value reached the run (the sandbox's own
  verify demands it) and it can only have come from the service, because the job holds none. A line of
  another purpose is not read here — a run's git and model calls are served too, and a row that counted
  them would call the record's containers served when they were not. The check also reads the execution
  the run ran on, and an execution that still carries either variable means the values came out of the
  job and not from the service: that is a FAIL with its own sentence, because this row would otherwise be
  reading a mount as a fetch. A run record that names no execution, or one whose `describe` does not
  answer, is **not** a FAIL: the row reads the service's lines and says so.
- **`other`** — the plan's "another repository's job is refused them", read where it can be. The service
  decides every call from the record of the repository the **verified** job account belongs to and is
  handed nothing else (the call names one environment variable and no repository, **G19**), so the
  boundary is exactly "what is in the caller's own record": the second repository's record must name no
  container for the per-repository variable, none of its jobs may carry that variable at all, and
  neither its record nor its jobs may name the first repository's container. The project-wide entry
  means it **is** served the other variable, and the row says so — the two entries read apart, per
  repository, is the whole point.

## If it stops before the end

A stop prints the same block first, with an `aborted` fact naming the reason, and exits `1`; a row the
check could not measure reads `INFO` and the verdict is `2`. The stops worth knowing by name:

- **A coding agent's session** — `CLAUDECODE` (or `CLAUDE_CODE_ENTRYPOINT`, `CLAUDE_CODE_REMOTE`,
  `CURSOR_AGENT`, `AI_AGENT`) is set: run it at your own terminal.
- **Not the `fugaro-dev` installation** — `fugaro doctor --project fugaro --all` printed no
  `project: … (GCP fugaro-dev,` line. Nothing was called beyond doctor and `fugaro version`.
- **This shell is tracing** (`bash -x`, or `xtrace` in `SHELLOPTS`) — refused before anything is read: a
  trace would print every command into the log you would paste, including the access token read. Run it
  without `-x`; the check prints its own `RESULT` block, so a trace is not needed to report a failure.
- **`CHECK194_REPO` or `CHECK194_OTHER_REPO` malformed, the same repository, or one of them in the
  owner's own workspace** (`belong/…`) — refused on sight: this check runs against two sandbox
  repositories of the `fugaro-dev` installation and nothing else.
- **`CHECK194_ENV_ONE` / `CHECK194_ENV_TWO`** — not upper-case names, or the same variable twice: one
  variable cannot become two workflow secrets.
- **No Realtime Database URL, or no installation name** — `budget.rtdb_url` (or `name`) was not found in
  `~/.config/fugaro/projects/fugaro.yaml`; point `CHECK194_CONFIG` at that file if it lives elsewhere.
  The **name** is the installation's own Fugaro project (`fugaro`), not the GCP project (`fugaro-dev`),
  and it is what the project containers the record names are derived from — a check that read the GCP
  project here would refuse every container a real installation writes.
- **`gcloud auth print-access-token` failed** — the records cannot be read; sign in with `gcloud auth
  login` and run it again.
- **A tool that is not on PATH** — `python3` reads every `gcloud` and `fugaro` document, and the check
  says which one is missing before it calls anything.
- **A read that did not answer** — `gcloud run jobs list`, `gcloud run jobs executions describe` or
  `gcloud logging read` exiting non-zero. Each leaves its own row `INFO` rather than reporting a state
  nobody read: a read that did not answer is **not** the service having served nothing.
- **A record that is not there** (HTTP 404 on `creds/workflowsecrets/<slug>.json`) — `fugaro update
  --repo` has not run in that repository since the release that writes one, or the name's allow-list
  entry does not list it. Both records are read before any run is launched, and neither is read at a
  path spelled out of the repository's name.

## What is left behind

Nothing but the scratch directory, which the check removes itself (its own row says whether it did; set
`CHECK194_KEEP_SCRATCH` if you want to read what it wrote before it goes — the row then reads `PASS`
with "kept on request", and the verdict stays the reading's own). The one run opens a branch and a pull
request on the sandbox repository: it is an ordinary run and the check holds no credential to close it,
so it is yours to settle — the block names the run id and the pull request number. It writes nothing
into the installation, writes no record and deletes nothing.

**No agent runs any step of it.**
