# Check 193 — the owner's steps (the credential a repository's Claude call is served)

**Status: NOT RUN. Run by you.** No agent runs any step of it, and none has: what it measures is a live
installation, real runs, and the credentials service's own answers about them.

The check is `scripts/live-checks/check193.sh`, and it is **one pass**: one command, no mode, nothing to
re-apply and nothing to time between two runs. It reads one thing — the credential the credentials
service's own `credsvc: audit` line names for a run's model call — and it reads it off two throwaway
runs of the sandbox repositories, one GitHub and one Bitbucket. The register's section is
`docs/gcp-live-checklist.md`, "Check 193", which is where the block you paste back is recorded; the
script's own header carries what it creates, what it costs and what its restore deletes. Read those
first. This file is the command.

## What you need

- **Installation `fugaro` only.** The project (`fugaro-dev`) and the region (`us-east5`) are hard-coded
  in the script and never read from `gcloud config`; `fugaro doctor --project fugaro --all` must print
  its `project: … (GCP fugaro-dev,` line — the check reads that **line** and not doctor's exit status,
  which is `1` whenever any check of its own failed — and `fugaro version` must not be a development
  build: a checkout build resolves no released credentials-service image, and this whole reading is
  about what that image does. Never `belong`.
- **`bash`, `mktemp`, `python3`, `gcloud` and `fugaro` on PATH**, with `gcloud` authenticated as you:
  the service's lines are read from Cloud Logging. Nothing else is asked of your account. No `curl`.
- **Two sandbox repositories of that installation, already served by the credentials service** — one
  GitHub and one Bitbucket, which is what makes the check read two different providers' repositories.
  Its defaults are `dimipaun/fugarosandbox` and `edgeappinc/fugarosandbox`, so an unset shell runs it as
  written. A repository pair that reaches an installation where the credentials service is not deployed
  shows up as a run that did not finish (see "What each row means").
- **Wall clock, not money**: each run takes about 30–40 minutes, and nothing is created in the project.
  The two runs write one line to `CHK193.md`, commit it, push a branch and open a pull request.

## The step

```sh
bash scripts/live-checks/check193.sh
```

Progress goes to stderr; one `CHECK 193 RESULT` block goes to stdout, at the end. **Paste that whole
block back to the coordinator** and nothing else: it names the two repositories, each run's id and
outcome, and the credential and tier the service's own lines name for each — and no token, no key and no
credential value, because the check prints names only and redacts credential-shaped text.

Try it first with `--dry-run`: that prints the plan and **calls nothing at all** — no `gcloud`, no
`fugaro` — so it is safe on a machine with no credentials and is the mode to try if you are not sure your
shell is the right one.

Set nothing else. Every knob has a default (`CHECK193_REPOS`, `CHECK193_RUN_ID` and the wait, freshness
and limit of the log read are in the script's header), and a knob set to an **empty** value is refused
with the one line that says what to export.

## What each row means

- **`fugaro-version`** — `fugaro version` is not `dev`. A development build is a FAIL: install the
  release under test and run it again.
- **`project-region`** — `fugaro doctor --project fugaro --all` answered `fugaro-dev`/`us-east5`. A FAIL
  means this is another installation, and the check stops: every line below is about a service and
  repositories of that one.
- **`agent-session`** — no coding agent's marker is set: this is your own session. The editor
  extension's own marker (`CLAUDE_CODE_SSE_PORT`) is dropped rather than refused, because it says your
  shell sits in an editor's terminal and a person is still the one typing.
- **`repos`** — the two sandbox repositories read, one GitHub and one Bitbucket. A `belong` repository is
  refused by name.
- **`xtrace`** — the shell is not tracing. `bash -x` is refused before anything is read: a trace would
  print every command into the log you would then paste.
- **`run-one`, `run-two`** — the run's own row: `succeeded`, with a pull request. On a served repository
  every model call of that run is answered by the credentials service, so a run that could not finish is
  the service not serving it. A launch that failed, or a row that never reached a final status, leaves
  this row and the two below it **INFO** — a row nobody could measure is not the installation being
  wrong.
- **`served-one`, `served-two`** — every Claude call of that run was served an OAuth account (tier A) or the
  project's Anthropic key (`anthropic-api-key`, tier B), and **never a provider's key**: tier C, or a name
  that is neither, is a FAIL on a Claude call and right on another model's. The service's `forward` lines
  name no model, so they are counted against the run's own `model call` lines, which do; where those cannot
  be read, or the run made no Claude call, the row is **INFO**. A tier-A line names the
  **account** itself — `default` for the unsuffixed token, the bare account name for a named one — never
  the Secret Manager container the token is stored in. The run's `git`/`bitbucket-api` lines are its own
  git traffic and are not read here.
- **`account-one`, `account-two`** — an account was served: the run's own lines name one at tier A.
  Where the run was served the **key alone** (no tier-A line), this reads **INFO**, not a FAIL: whether an
  OAuth account was *available* to that repository's calls is its own admission, and nothing this check
  can read says which it was. What IS a finding is the credential the lines name, and that is the row
  above.
- **`restore`, `scratch-removed`** — this check created no cloud resource, wrote no record and touched
  no repository, so the only thing it made is the scratch directory, which its own EXIT trap removes.

## If it stops before the end

A stop prints the same block first, with an `aborted` FAIL naming the reason, and exits `1`. An internal
error exits `2`. The stops worth knowing by name:

- **Not the `fugaro-dev` installation** — `fugaro doctor --project fugaro --all` printed no
  `project: … (GCP fugaro-dev,` line. Nothing was called beyond doctor and `fugaro version`.
- **A development build** — `fugaro version` printed `dev`.
- **A coding agent's session** — a marker such as `CLAUDECODE` is set. Run it at your own terminal.
- **This shell is tracing** — `bash -x`, or `xtrace` in `SHELLOPTS`. Run it without `-x`; the check
  prints its own `RESULT` block, so a trace is not needed to report a failure.
- **`CHECK193_REPOS` empty, malformed, one repository, more than two, or the same one twice** — the check
  reads exactly two, and it says which of the shapes it got; an empty one is refused with the line that
  says what to export.
- **A repository of the owner's own workspace** (`belong/…`) — refused on sight.
- **A tool that is not on PATH** — the check says which one is missing before it calls anything.

## What is left behind

Nothing but the scratch directory, which the check removes itself (its own row says whether it did; set
`CHECK193_KEEP_SCRATCH` to read what it wrote before it goes — the row then reads `PASS` with "kept on
request", and the verdict stays the reading's own). The **two** runs open a branch and a pull request
each on the sandbox repositories: they are ordinary runs and the check holds no credential to close them,
so they are yours to settle — the block names every run id it saw.

**No agent runs any step of it.**
