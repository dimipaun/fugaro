# Check 197 — the owner's steps (coding runs on the profile's **shared** project jobs, GitHub and Bitbucket, through the credentials service)

**Status: written by task B5.5 of the secrets-brokering plan; run by the owner.** NOT RUN. No agent runs
any step of it, and no agent has: what it measures is a live installation, real runs, a **shared** job
that serves several repositories, and the credentials service's own answers about them. It is **one
pass** against the installation as it is now — B5.7's flip (the shared jobs give up their model
credentials) has shipped — so there is no mode to run before it, no mode after an upgrade, and nothing
to time between two runs. A **FAIL** means the installation is wrong and **stops S5**; a row the check
could not measure reads **INFO** and fails nothing.

The check is `scripts/live-checks/check197.sh`, one script and one mode. The register's section is
`docs/gcp-live-checklist.md`, "Check 197", and that is where the block you paste back is recorded; the
script's own header carries what it settles (the reconciliation's **D2071**, **D2072**, **D2078**,
**D2079**, **D2080**, **G21** and **F40**), what it creates, what it costs and what its restore removes.
Read those before you start. This file is the commands.

**It cannot pass on a release since the job model.** A job shape names no provider and no repositories
(`provider` and `allow_repos` on one are ignored) and a job's name ends in its image's catalog entry, so
`policy` never reads PASS, no run is launched, and `outside-profile` has nothing to refuse.

## What you need

- **Installation `fugaro` only.** The project (`fugaro-dev`) and the region (`us-east5`) are hard-coded
  in the script and never read from `gcloud config`; `fugaro doctor --project fugaro --all` must print
  its `project: … (GCP fugaro-dev,` line (the check reads that **line**, not doctor's exit status, which
  is `1` whenever any check of its own failed), and `fugaro version` must not be a development build: a
  build from a checkout resolves no released credentials-service image to deploy, and this whole reading
  is about what that image does. Never `belong`.
- **A sandbox GitHub repository whose own `fugaro.yaml` selects a job shape** (`workflows.<name>.job_shape`), and a
  published policy whose **one** profile admits it. That selection is which **shared** job a run lands on:
  a workflow that names none runs on the job shape `standard`, and the `job-one` row names the job it read. The script
  defaults to `dimipaun/fugarosandbox`, this installation's sandbox repository; set `CHECK197_REPO` to
  point it at another one.
- **The profile's shared job deployed, and on the credentials-service switch**: `gcloud run jobs list`
  must hold a job named `fugaro-p-<profile>-github…` (`gcp.ProjectJobName`: one job per profile, provider
  and Claude account, plus a hash) and that job's own environment must carry
  `FUGARO_CREDENTIALS_SERVICE_URL`. A profile that deploys no job, or a job that names no service, is a
  row that ends the pass **before any run is launched**, because a run on a job off the switch would be a
  row about a job this check is not about.
- **`CHECK197_OUTSIDE`, named by you** — a second sandbox repository whose own `fugaro.yaml` selects the
  SAME profile and which that profile's own `allow_repos` does not admit, while the project's does. The
  launcher refuses it, and that refusal is a row of this check. The profile's own list can only narrow
  the project's enrollment and never widen it, so this pair is a policy you publish, not a repository you
  set up. It is the one value the installation does not fix, so it is the one the check refuses to guess:
  without it you get a line naming the export.
- `bash`, `mktemp`, `python3`, `gcloud` and `fugaro` on PATH, with `gcloud` authenticated as you. **No
  `curl`, no access token, no Realtime Database read**: a shared job's credential is the service's own
  bundle, and the one record this check could read — `creds/repoauth`, Check 193's subject — belongs to a
  per-repository job and not to a shared one. Nothing is asked of your account beyond reading a job list,
  a job and Cloud Logging, and nothing is minted.
- **One throwaway run** in the GitHub sandbox repository, and one refused launch in the repository
  outside the profile. The run writes one line to `CHK197.md`, commits it, pushes a branch and opens a
  pull request — so it takes as long as a run of that repository takes (about 30–40 minutes). **Wall
  clock, not money**: nothing is created in the project, and every model call of that run is answered by
  the credentials service, which is the subject.
- **Optional: a sandbox Bitbucket repository** the published `bitbucket_token` block proxies and whose
  own profile this installation deploys a shared Bitbucket job for. The script defaults to
  `edgeappinc/fugarosandbox`, this installation's Bitbucket sandbox repository. While no such job is
  deployed — a shared Bitbucket job exists only for a profile whose every repository the block proxies —
  those four rows read **INFO**, never FAIL: a pass that measures the GitHub half perfectly ends `0` with
  this half reading that it is not deployed. As soon as the job is there, they are criteria like any
  other.
- **A coding agent's session is refused**, and so is a shell started with tracing on (`bash -x`, or
  `xtrace` in `SHELLOPTS`): run it at your own terminal.

## The steps

1. **The dry run first.** It prints every command a real run would run and it **calls nothing at all** —
   no `gcloud`, no `fugaro` — so it is safe on a machine with no credentials, and it is the mode to try
   if you are not sure your shell is the right one. It still reads the knobs: they are inputs, not
   credentials.

   ```sh
   CHECK197_OUTSIDE=<owner>/<outside> bash scripts/live-checks/check197.sh --dry-run
   ```

   What it would do, in order: check that this is the `fugaro-dev` installation and that `fugaro version`
   is not a development build; read `fugaro project policy show --json` for the one profile that admits
   the repository and for the budget mode; read `gcloud run jobs list` for the profile's shared jobs,
   whether each names the service, whether any of them still mounts a model credential, and whether any
   shared Bitbucket job carries a token; launch **one** throwaway run in the repository (it writes one
   line to `CHK197.md`, commits it and opens a pull request) and poll `fugaro runs ls` for its row; read
   the job the run landed on out of that row's own execution path, then the job's own service account;
   read the service's own `credsvc: audit` lines for the run out of Cloud Logging; launch a run of the
   repository outside the profile and expect the launcher's refusal; and, once the shared Bitbucket job
   is deployed, the same three reads for the Bitbucket repository. Its cleanup would run nothing: this
   check creates no cloud resource and writes no record, so the only thing it makes is the scratch
   directory its own exit trap removes.

2. **The pass itself** — the same command without `--dry-run`:

   ```sh
   CHECK197_OUTSIDE=<owner>/<outside> bash scripts/live-checks/check197.sh
   ```

   That is the whole of it: one command, one block. Progress goes to stderr; one `CHECK 197 RESULT` block
   goes to stdout, at the end. **Paste that whole block back to the coordinator** and nothing else: it
   carries the profile the policy admits the repository to, the profile's shared jobs and whether each
   names the service, whether any of them mounts a model credential, the job the run landed on, the run's
   id and outcome, the credential, tier and purpose the service's own lines name for it — at least one of
   them a proxied model call — the service account the service verified that call as, the refusal of the
   repository outside the profile, and no token, no key and no credential value: the check redacts
   credential-shaped text and never prints one.

## What each row means

- **`policy`** — the published policy admits the repository to the project **and to exactly one profile**
  (the one the repository's own `fugaro.yaml` selects), that profile serves `github`, and the published
  budget mode is one the gateway exists in (`observe` or `enforce`). A missing mode is no gateway, and
  the gateway is what reaches the service (**D2071**): a run of it would stop in bootstrap and every row
  below would be a row about nothing. A repository admitted to two profiles is **INFO** rather than
  guessed at, since which profile its file selects is not a fact of the policy. A FAIL here **stops the
  pass before any run is launched**.
- **`switch`** — every shared job of the profile (one per provider and Claude account, matched by the
  name prefix `fugaro-p-<profile>-github`) carries `FUGARO_CREDENTIALS_SERVICE_URL`. That environment
  variable is the switch a launcher writes and nothing else can (**B2.3**, **D2072**), so a job without
  it holds whatever it mounts and reaches nothing. A FAIL, or a job list that could not be read, stops
  the pass before any run is launched.
- **`no-model-mounts`, `no-model-mounts-detail`** — **no** shared job of the profile carries
  `ANTHROPIC_API_KEY` or `CLAUDE_CODE_OAUTH_TOKEN`, and none is fed from the `anthropic-api-key` or
  `claude-oauth-token*` Secret Manager IDs (the DERIVED id is what a job mounts, so the logical name is
  the last readable segment of it and never the first). Provider keys left on a job are counted in the
  detail row and are **not** a finding (**R6**: the flip takes the model credentials and keeps every
  provider route a repository's stages go out on).
- **`no-token-mounts`** — no shared job whose name reads as a Bitbucket one carries
  `FUGARO_BITBUCKET_TOKEN` (**D2079**: a shared Bitbucket job is proxied and mounts **no** token, which
  is the whole point of the job serving several repositories). `INFO` while the installation deploys no
  such job.
- **`job-one`** — the job the run **landed on**, read out of the run's own row: the execution path
  `projects/<project>/locations/<region>/jobs/<job>/executions/<name>` is the only place that job is
  written down, and the row requires it to be one of the profile's shared jobs. A run that landed on
  another job means the repository's `fugaro.yaml` selects another job shape, and the row names the job.
- **`run-one`** — the run's own row: `succeeded`, with a pull request. On a shared job every credential
  of the run's path comes from the service, so a run that could not finish is the service, the shared job
  or the switch not serving it.
- **`audited-one`** — the number of the service's own `credsvc: audit` lines for that run, the
  `credential|tier|purpose` triples they name, and the job those lines **report** (a claim, recorded
  beside the verified identity and never instead of it). No line at all means the run's calls were
  answered by something else — an upstream that is not this service, or a credential the job should not
  hold. A log read that did not answer at all is not this row: it reads **INFO**.
- **`served-one`** — at least one of those lines is a proxied **model** call (purpose `forward`), and the
  **caller** on the lines — the identity the service **verified**, `AuditEvent.Caller`, the account Cloud
  Run minted the job's ID token for — is the shared job's own service account, read off the job's own
  spec. The caller is the one field of those lines a run cannot claim for itself (**G21**), which is why
  this row reads it and not the job the line reports. A line whose caller is another account is a
  credential served to something other than the shared job the run was launched in.
- **`outside-profile`** — a launch of `CHECK197_OUTSIDE` — a repository the project admits and the
  profile does not — is refused with the launcher's own sentence (`the job profile "…" does not admit …`,
  then `The launch stops before any execution exists`), and the repository's own listing holds no row for
  it. **What this row does not measure, and says so in the block**: the service's own half of the same
  gate. A shared caller's call needs both the job's Google ID token and a run identity, so it cannot be
  made from your machine at all (**F40**'s limitation); what is measured is the installation's refusal of
  the launch, decided by the same published policy. An installation that **launched** the repository
  anyway is a FAIL, and a refusal whose sentence is another gate's reads **INFO**: which gate answered is
  then not measured, which is not something to fail the installation on.
- **`job-bitbucket`, `run-bitbucket`, `audited-bitbucket`, `served-bitbucket`** — the Bitbucket half
  (**D2079**): the profile's shared Bitbucket job carries the service's URL, a run of the proxied
  repository is served on it, and the same three readings as the GitHub half hold. `INFO` — not
  applicable — while no shared Bitbucket job is deployed, or while no Bitbucket repository is named.

## If it stops before the end

A stop prints the same block first, with an `aborted` fact naming the reason, and exits `1`; a guard that
stopped the check before it could begin (a missing tool, an unknown argument) exits `2`. A row the check
reached and could not measure, or never reached, reads `INFO` — it never fails the installation. The
stops worth knowing by name:

- **Not the `fugaro-dev` installation** — `fugaro doctor --project fugaro --all` printed no
  `project: … (GCP fugaro-dev,` line. Nothing was called beyond doctor and `fugaro version`.
- **A development build** — `fugaro version` printed `dev`: a checkout build resolves no released
  credentials-service image to deploy. Install the release under test and run it again.
- **A coding agent's session** (`CLAUDECODE` or another of the agent markers is set) — refused before
  anything is read or launched: Check 197 is yours to run at your own terminal.
- **This shell is tracing** (`bash -x`, or `xtrace` in `SHELLOPTS`) — refused before anything is read: a
  trace would print every command into the log you would paste. Run it without `-x`; the check prints its
  own `RESULT` block, so a trace is not needed to report a failure.
- **`CHECK197_OUTSIDE` missing, or malformed** (`<owner>/<repository>` is the shape), **or the same
  repository as `CHECK197_REPO`** — the check reads one repository on the shared job and one outside its
  profile, and it says which of the shapes it got, or which export to set. A repository of the owner's
  own workspace (`belong/…`) is refused on sight: this check runs against sandbox repositories of the
  `fugaro-dev` installation and nothing else.
- **A tool that is not on PATH** — `python3` is needed to read the `gcloud` and `fugaro` documents, and
  the check says which one is missing before it calls anything.

## What is left behind

Nothing but the scratch directory, which the check removes itself (its own row says whether it did; set
`CHECK197_KEEP_SCRATCH` if you want to read what it wrote before it goes — the row then reads `PASS`
with "kept on request", and the verdict stays the reading's own). The run opens a branch and a pull
request on the sandbox repository — the refused launch of the repository outside the profile leaves none
— and it is an ordinary run: the check holds no credential to close it, so it is yours to settle, and the
block names the run id and pull request number it saw. No record is written, no node is read and no cloud
resource is created.

**No agent runs any step of it.**
