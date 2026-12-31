#!/usr/bin/env bash
# Check 194 — a repository's workflow secrets, read by the credentials service
# instead of mounted into its job.
#
# It settles S3's reading (plan B3.6, its "What it measures"; the
# reconciliation's **D2073**, **D1262**, **D1264**, **D1267**, **D2313**,
# **G18**, **G19**, **F33**, **F4** and **R6**). The flip is in the release and
# deployed, so this is ONE pass against the installation as it is now: no job of
# a repository mounts a workflow secret, and the value a run uses is fetched
# from the credentials service instead. Whether `fugaro update` really
# wrote the service a record of the containers a run may fetch from, whether a
# run of a job that mounts nothing still finishes with both values, and whether
# a run is refused the workflow secret of another repository, are all answers of
# a live installation. So this check launches a throwaway run of one sandbox
# repository and reads the service's OWN lines back: `credsvc: audit` for the
# acts, which names the CONTAINER a workflow secret was read from and the
# purpose it was served for, and `credsvc: refused` for a refusal, which carries
# the sentence the boundary answers with. A FAIL says the installation is wrong
# and stops S3 as a decision (B3.7 is the gate); a row that cannot be measured
# reads INFO, never FAIL, so a stale reading is never mistaken for a break.
#
# THE KEY A RECORD IS READ BY is the repository's SLUG — task.Slug over its
# provider and its canonical name, `creds/workflowsecrets/<readable>-<16 hex>` —
# and this check reads it from `fugaro project repos status --json`, the
# installation's own answer, and never spells it out of an owner and a
# repository. It used to be read off a job's `fugaro_repo` label, and that is
# what broke: every repository now runs on the shared job its profile serves
# (docs/job-model/), such a job carries no label of any one repository, and the
# check reported the second repository's record as unreadable — and measured
# nothing for it — while the record was there. The label is kept as a
# cross-check and nothing else (`slug` row).
#
# Usage:      bash scripts/live-checks/check194.sh
#             bash scripts/live-checks/check194.sh --dry-run      (prints the
#             plan and calls NOTHING: no gcloud, no fugaro, no curl)
# Needs:      bash, mktemp, python3, gcloud (authenticated as you: read Cloud
#             Logging, read `run jobs` and one of its executions, and read the
#             installation's Realtime Database) and fugaro. Nothing is installed
#             and nothing is fetched.
# Where:      installation `fugaro` ONLY — project fugaro-dev, region us-east5.
#             Both are HARD-CODED in this file and never read from `gcloud
#             config get-value project`, and `fugaro doctor` must answer that
#             this is the fugaro-dev installation: a check that read the project
#             from the environment could be pointed at another installation by a
#             stray config, and this one must never be. Never belong.
# Creates:    one throwaway run in the SANDBOX repository under test, its branch
#             and its pull request, which **stay on that repository**: this
#             check deletes no branch and closes no pull request, and its row is
#             yours to settle. It writes nothing into any repository and nothing
#             into the installation: the record it reads
#             (`creds/workflowsecrets/<slug>`) is READ, never written, for the
#             same reason Check 193 reads its own and never writes it.
# Costs:      wall clock, not money: about 40 minutes per run at the terminal.
#             Every model call of that run is answered by the credentials
#             service, which is the subject of the check.
# Runs:       by YOU, at your own terminal. A coding agent's session is refused,
#             and no agent runs any step of it: what it measures is a live
#             installation. Its own test (check194_test.sh) drives it against
#             fake tools only.
# Cleanup:    the scratch directory, and nothing else — this check creates no
#             cloud resource. It runs from the exit trap too, so a Ctrl-C leaves
#             nothing of the check's behind.
# Output:     progress on stderr, ONE block on stdout headed CHECK 194 RESULT,
#             then ... RESULT END (exit N) — to copy back to the coordinator, and
#             nothing else. Exit 0: every row was measured and held. 1: a row
#             FAILed — the installation is wrong — or a guard stopped the check
#             before it could run. 2: no row FAILed, but at least one row could
#             not be measured (it reads INFO). In the block, a key the run never
#             reached reads `INFO — not reached`, which is a row that was NOT
#             measured.
#
# A NOTE ON WHAT IS NEVER PRINTED: no token, no key, no credential value, no
# authorization header and **no workflow secret's value**. That last one is this
# check's own subject and it is not printed because it is never read: the record
# holds container IDs (a container in Secret Manager never a value, G18), the
# audit line holds the container's name, and the job's own spec holds the secret
# REFERENCE its variable is fed from. The one credential this check holds at all
# is the gcloud access token it mints to READ the installation's Realtime
# Database record, and it is used where it is minted.
#
# A D2313 READING: a repository-level secret is accepted and ignored, so the
# container a workflow secret's value comes from is the PROJECT's copy and never
# the repository's own (internal/cli/update_workflowsecrets.go's
# workflowSecretMountID). "One per-repository and one project workflow secret"
# is therefore the operator's ALLOW-LIST read the two ways it can be written:
# one entry that lists the one repository this check reads, and one that admits
# the workspace. The record names both, both are fetched by the run, and a
# repository the first entry does not list is refused that one and served the
# other — which is the per-repository half of "another repository's job is
# refused them" as it stands.
#
# Knobs, all read with a default so an unset shell runs it as written:
# CHECK194_REPO (the sandbox repository under test, whose workflow declares the
# two secrets; default edgeappinc/fugarosandbox), CHECK194_OTHER_REPO (a second
# sandbox repository, which the per-repository entry does NOT list and the
# project-wide one does; default dimipaun/fugarosandbox), CHECK194_ENV_ONE (the
# variable the per-repository secret becomes, default DEPLOY_TOKEN),
# CHECK194_ENV_TWO (the project-wide one, default PROJECT_TOKEN),
# CHECK194_RUN_ID (the base of the throwaway run's id; default today's UTC date
# and time), CHECK194_RUN_SECONDS (how long the run is waited for; default
# 2400), CHECK194_POLL_SECONDS, CHECK194_LOG_WAIT_SECONDS,
# CHECK194_LOG_POLL_SECONDS, CHECK194_LOG_AGE, CHECK194_LOG_LIMIT,
# CHECK194_CONFIG (this machine's local config for installation fugaro, read for
# budget.rtdb_url and name; default <config dir>/fugaro/projects/fugaro.yaml,
# where the config dir is an absolute $XDG_CONFIG_HOME else $HOME/.config, the
# way the CLI finds its own),
# CHECK194_DRY_RUN and CHECK194_KEEP_SCRATCH. None of them can point this check
# at another project or another region: those two are constants in this file.
#
# -E (errtrace) as well as -e: without it a command that fails inside a command
# substitution ends the shell with a bare exit 1 and NO error trap — the block
# would print later rows as unreached and the owner would get no line saying
# where the run broke. With it, every such failure reaches on_error and ends as
# one that could not measure (exit 2), which is what its own contract says of
# that.
set -Eeuo pipefail

# No xtrace, whatever the shell it was started from had: the block this check
# prints is pasted into a pull request, and `bash -x` would print every command
# of the run into the log it is read from. BASH_XTRACEFD is unset so a trace
# redirected to a file this script knows nothing about cannot be reopened, and
# guard_xtrace REFUSES the run when the shell arrived with tracing on.
XTRACE_AT_START=no
case "${-:-}" in *x*) XTRACE_AT_START=yes ;; esac
case "${SHELLOPTS:-}" in *xtrace*) XTRACE_AT_START=yes ;; esac
case "${BASHOPTS:-}" in *xtrace*) XTRACE_AT_START=yes ;; esac
{ set +x; } 2>/dev/null
unset BASH_XTRACEFD 2>/dev/null || true

# The owner's own stdout and stderr, kept on 3 and 4: a trap runs with whatever
# redirection is in effect when the signal arrives, so the RESULT block is
# written to the saved descriptors rather than to whatever fd 1 is doing then.
exec 3>&1 4>&2

PROG=${0##*/}
say() { printf '%s: %s\n' "$PROG" "$*" >&2; }
owner() { printf '%s: %s\n' "$PROG" "$*" >&4; }
die() { say "$*"; exit 2; }

# stop REASON: records a FAILed fact and ends the run. The EXIT trap prints the
# block and removes the scratch directory.
stop() {
  fact aborted FAIL "$1"
  owner "stopped: $1"
  exit 1
}

FACTS_FILE=""
fact() { # fact KEY PASS|FAIL|INFO "detail"
  [ -n "$FACTS_FILE" ] || return 0
  printf '%s|%s|%s\n' "$1" "$2" "$3" >>"$FACTS_FILE"
}

# unmeasured: a row the check could NOT measure — a read that did not answer, a
# record that is not there, a run that was never launched. It is recorded INFO
# and never FAIL: a FAIL in this block says the installation is wrong, which is
# a claim only a measured row may make. An INFO row still makes the verdict "I
# could not measure everything" (exit 2) rather than a pass, so it is never read
# as one either.
unmeasured() { # unmeasured KEY "detail"
  fact "$1" INFO "$2"
}

on_error() {
  trap - ERR
  local line=${BASH_LINENO[0]:-?}
  say "an internal error ended this check at line $line"
  exit 2
}

# ---------------------------------------------------------------- requirements
need() { command -v "$1" >/dev/null 2>&1 || die "Check 194 needs '$1' on PATH and it is not there${2:+ ($2)}"; }
need_tools() {
  need bash
  need mktemp
  need python3 "every gcloud and fugaro document below is read by the reader in the scratch directory"
  need gcloud
  need fugaro
  need curl "the installation's workflow-secrets record is read out of its own Realtime Database"
}

# ------------------------------------------------------------- scratch + trap
SCRATCH=""
SCRATCH_MARKER=".chk194-mine"
SCRATCH_REMOVED=no
SCRATCH_KEPT=no
PRINTED=""
FACTS_CAPTURED=""
CLEANUP_RUNNING=no
AT=""

scratch_up() {
  SCRATCH=$(mktemp -d "${TMPDIR:-/tmp}/chk194.XXXXXXXX") || die "Check 194 cannot make a scratch directory"
  chmod 700 "$SCRATCH"
  : >"$SCRATCH/$SCRATCH_MARKER"
  FACTS_FILE="$SCRATCH/facts"
  : >"$FACTS_FILE"
  say "scratch directory: $SCRATCH (mode 0700, removed at the end)"
  fact scratch PASS "$SCRATCH (mode 0700, made by this check, removed by its EXIT trap)"
}

remove_scratch() {
  case "$SCRATCH" in
  "")
    # A guard stop leaves this empty and there is nothing to refuse.
    return 0
    ;;
  / | "${HOME:-}" | "${HOME:-}"/)
    say "refusing to remove a scratch directory of '$SCRATCH'"
    return 0
    ;;
  esac
  if [ ! -f "$SCRATCH/$SCRATCH_MARKER" ]; then
    say "refusing to remove $SCRATCH: it carries no marker from this check"
    return 0
  fi
  if [ -n "$KEEP_SCRATCH" ]; then
    # A directory the owner asked to keep is not one that could not be removed:
    # the row below says which of the two it is, and only the second is a FAIL.
    SCRATCH_KEPT=yes
    say "keeping $SCRATCH (CHECK194_KEEP_SCRATCH is set)"
    return 0
  fi
  rm -rf "$SCRATCH" 2>/dev/null || true
  if [ ! -e "$SCRATCH" ]; then SCRATCH_REMOVED=yes; fi
}

# restore: what this check created, undone. There is nothing of this check's in
# the installation or the project — the run it launches lives on the sandbox
# repository and its row is the owner's to settle, exactly as Check 193's are —
# so this row is about the one thing that COULD have been left: the scratch
# directory, which is removed by remove_scratch and read back there.
restore() {
  fact restore PASS "this check created no cloud resource, wrote no record and touched no repository: the only thing it made is the scratch directory, whose row is below"
}

cleanup() {
  restore
  FACTS_CAPTURED=$(cat "$FACTS_FILE" 2>/dev/null || true)
  remove_scratch
}

finish() {
  local status=$?
  trap - EXIT
  # INT, TERM and HUP are NOT reset here: cleanup is about to run, and a second
  # Ctrl-C during it would kill this shell with the reading half done.
  CLEANUP_RUNNING=yes
  cleanup
  local facts=$FACTS_CAPTURED
  if [ -z "$facts" ]; then facts="aborted|FAIL|the run stopped before it recorded anything"; fi
  # The scratch directory's row is added before the verdict is taken, because
  # the verdict is taken from the facts: a directory this check could not remove
  # is a FAIL, and a block that printed `scratch-removed: FAIL` beside `END
  # (exit 0)` would read as a pass.
  if [ -z "$SCRATCH" ]; then
    facts="${facts}"$'\n'"scratch-removed|PASS|nothing was created: the run stopped before it made a scratch directory, so there is none to remove"
  elif [ "$SCRATCH_KEPT" = yes ]; then
    # A directory the owner asked to keep is not one this check failed to remove:
    # the row says it was kept, and the verdict stays whatever the reading found.
    facts="${facts}"$'\n'"scratch-removed|PASS|kept on request (CHECK194_KEEP_SCRATCH is set), at $SCRATCH"
  else
    facts="${facts}"$'\n'"scratch-removed|$([ "$SCRATCH_REMOVED" = yes ] && echo PASS || echo FAIL)|the scratch directory $([ "$SCRATCH_REMOVED" = yes ] && echo "is gone" || echo "is still there, at $SCRATCH")"
  fi
  # The verdict is taken from the facts and not from the exit status alone: a
  # FAILed row is the installation being wrong (exit 1), and a run whose only
  # unmeasured rows read INFO is one that could not measure everything (exit 2).
  # A FAILed row is NEVER excused by an INFO one beside it.
  # A here-string, not a pipe: under pipefail grep -q quits early, printf dies of SIGPIPE on a big block and the FAIL reads as no match.
  local hard=no
  if grep -q '|FAIL|' <<<"$facts"; then hard=yes; fi
  if [ "$hard" = yes ]; then
    if [ "$status" = 0 ]; then status=1; fi
  elif grep -q '|INFO|' <<<"$facts"; then
    if [ "$status" = 0 ]; then status=2; fi
  fi
  if [ -z "$PRINTED" ]; then
    PRINTED=1
    print_block "$facts" "$status"
  fi
  exit "$status"
}

# redact: what a gcloud or fugaro message may carry back into the block, which
# is pasted into a pull request. A credential-shaped run of characters goes,
# whatever it is. No token of this check's ever reaches a message it prints, and
# this is the second line of that defence rather than the first. A workflow
# secret's VALUE is the thing this check exists to see read without ever reading
# it: it is redacted here by the same patterns as any other credential, which is
# why a message that somehow quoted one would still not print it.
redact() {
  sed -E \
    -e 's/([Aa]uthorization)[[:space:]]*:[^|]*/\1: <redacted> /g' \
    -e 's/(Bearer|Basic)[[:space:]]+[A-Za-z0-9._~+/=-]{12,}/<redacted>/g' \
    -e 's/[A-Za-z0-9_]*(token|Token|TOKEN|secret|Secret|SECRET)[A-Za-z0-9_]*=[^[:space:]]+/<redacted>/g' \
    -e 's/((oauth|api)[_-]?key["=: ]+)[A-Za-z0-9._~+/=-]{12,}/\1<redacted>/Ig'
}

# last_lines FILE [N]: the last N lines of a file, on one redacted line, cut
# short. The one shape every failure row reads a command's own stderr with.
last_lines() {
  local f=$1 n=${2:-2}
  [ -f "$f" ] || {
    printf 'no output'
    return 0
  }
  tail -n "$n" "$f" | tr -d '\r' | tr '\n' ' ' | tr -s ' ' | redact | cut -c1-400
}

# ------------------------------------------------------------------ the reader
reader() { python3 "$SCRATCH/reader.py" "$@"; }

field_of() { # field_of NAME TEXT — the value of a NAME= line the reader printed
  printf '%s\n' "$2" | sed -n "s/^$1=//p" | head -n 1
}

# enrolment_why STATE REPO: the reason a slug could not be read — the reader's
# own `state` where it gave one, else the sentence this check says.
#
# The default is applied HERE and never inside ${STATE:-...}: bash's parser reads
# an apostrophe inside a ${...} expansion as a quote opener, and this sentence
# has one, so inline it would swallow every statement up to the next apostrophe
# in the file — a whole step silently not run, and the rows after it reading a
# slug that was never assigned.
enrolment_why() {
  if [ -n "$1" ]; then printf '%s' "$1"; else printf '%s' "the enrolment's answer names no slug for $2"; fi
}

# write_reader installs the one file that reads every document this check takes
# — the service's own log lines, a run's row, the repository's workflow-secrets
# record, a job's or an execution's own spec and the installation's own job list
# — so that no reading of a JSON shape is spelled twice in this script and none
# of them is done in bash.
write_reader() {
  cat >"$SCRATCH/reader.py" <<'PY'
#!/usr/bin/env python3
"""Check 194's reader: one file, one reading per subcommand, no credential in
any of them.

audit  argv: the service's lines' file, a run id. Two kinds of line for that
       run, and nothing else: `audit=<status>|<credential>|<tier>|<purpose>|
       <job>|<caller>` for each `credsvc: audit` line — the status is `ok` for a
       call the service served and a refusal's status otherwise, the credential
       is the NAME of what it served and never a value, and the purpose is what
       tells a workflow secret's line from the git token's or the model
       credential's — and `refused=<status>|<sentence>` for each of the
       service's OWN refusal lines (`credsvc: refused`), whose `message` field
       is the sentence the run was sent.
run    argv: the listing's file, a run id. Prints that run's row field by
       field, `found=no` when the listing does not hold it, and the execution
       the run's own record names (`projects/<project>/locations/<region>/
       jobs/<job>/executions/<name>`), which is what names the job the run ran
       on and the spec it was created with.
wfs    argv: the credentials service's record for one repository. Prints its
       version, one `workflow=<workflow>|<env>|<id>` line per entry, the number
       of entries, and a `stray=` line for EVERY key the record carries that
       this release does not model — at the top or inside an entry. That last
       one is how "no value, ever" is read (G18): the record's shape is closed,
       a member that could carry a value would be a key nobody here knows, and a
       reading that ignored unknown members would read a value-bearing record as
       a clean one.
job    argv: one `gcloud run jobs describe --format=json` document (or one
       execution's), and the environment variable names of interest. Prints the
       job's name, the account its containers run as, whether the credentials
       service's URL is in its env at all, the names the plan states as ignored
       (`FUGARO_IGNORED_SECRETS`, D2313), and for each variable of interest
       whether it is fed from a Secret Manager container (`env=NAME|secret|<id>`
       — the container's own short name), carries a plain value
       (`env=NAME|value`) or is not there at all (`env=NAME|absent`).
jobs   argv: `gcloud run jobs list --format=json`'s file, a repository, the
       repository's slug (`fugaro project repos status --json`'s answer, empty
       where it could not be read) and the names of interest. Prints one
       `job=<name>|<account>|<url>` line per job a run of that repository can land
       on — its own, matched by the job's own FUGARO_REMOTE and by the slug the
       installation derives, and the installation's SHARED job-shape jobs
       (`fugaro_profile`/`fugaro_entry`, no `fugaro_repo` label,
       docs/job-model/), which is every job a repository with no job of its own
       runs on — then one `mount=<ENV>|<id>|<job>` line
       per (job, variable) fed from a container and one `present=<ENV>|<job>`
       line per (job, variable) the job carries a value for in any form, and
       finally the counts. (gcloud's `run jobs list` forces the v1 API, so a
       container and its account sit at spec.template.spec.template.spec.)
label  argv: the same job list's file, a repository, and the slug repos answered
       with for it. Prints the repository's own slug where a job of it writes it
       as its `fugaro_repo` label, and `-` where no job does. It is a CROSS-CHECK
       of repos, which reads the slug the installation derives, and never the key
       a record is read by: a repository served by a shared job has no such label,
       and a check that read the key here reported a record that is there as one
       that is not. The slug is what attributes a job to the repository where its
       FUGARO_REMOTE cannot be read.
repos  argv: `fugaro project repos status --json`'s document, a repository
       (`owner/name`). Prints `slug=` the installation derives for it — the
       entry whose `canonical` is `<provider>/<owner>/<name>`, by the tail of
       that name, so the provider is never spelled out here — and `state=` for a
       document that does not answer with one: no document, a repository it does
       not hold, two providers' same-named ones, an entry carrying no slug. A
       slug it does not have is NO `slug=` line and never a placeholder one: a
       reader that took a placeholder for the key would read a record at a node
       nothing writes and report the 404 as the repository's state.
"""
import json
import re
import sys

WORD = re.compile(r"[^A-Za-z0-9._:@/+-]")


def word(v, cap=80):
    return WORD.sub("", str(v))[:cap] or "-"


def text(v, cap=300):
    """Free text, for what the check PRINTS: a sentence keeps its spaces, and
    only what the block's own shape cannot carry is taken out — the field
    separator, a newline and any other control character."""
    return " ".join(str(v).split())[:cap].replace("|", "/") or "-"


def load(path):
    try:
        with open(path) as fh:
            return json.load(fh)
    except Exception:
        return None


def rows(path):
    doc = load(path)
    if isinstance(doc, dict):
        for key in ("runs", "Runs"):
            if isinstance(doc.get(key), list):
                return doc[key]
        return []
    return doc if isinstance(doc, list) else []


def env(spec):
    out = {}
    for e in (spec.get("env") or []) if isinstance(spec, dict) else []:
        if isinstance(e, dict) and e.get("name"):
            out[e["name"]] = e
    return out


def spec_of(doc):
    """The container spec of a job or of one execution of it.

    The two live at different depths — a Job carries
    spec.template.spec.template.spec and an Execution spec.template.spec — and a
    reading that pinned one of them would answer `absent` for every variable of
    the other. So the known paths are tried in order and the document is finally
    searched for the first containers list, which is the one fact both shapes
    carry."""
    for path in (("spec", "template", "spec", "template", "spec"),
                 ("spec", "template", "spec")):
        node = doc
        for key in path:
            node = node.get(key) if isinstance(node, dict) else None
            if node is None:
                break
        if isinstance(node, dict) and isinstance(node.get("containers"), list):
            return node
    return None


def containers_of(doc):
    spec = spec_of(doc)
    return (spec.get("containers") or []) if isinstance(spec, dict) else []


def source_of(entry):
    """What feeds one environment variable: the container it is read from, a
    plain value, or nothing at all.

    A mount is `valueSource.secretKeyRef.secret` — the deployment mounts
    `var.secrets[env.value]`, which is a DERIVED Secret Manager ID — and its
    short name is the last segment with any version suffix dropped: the API
    spells a version reference as `name:version` and a resource path as
    `projects/<p>/secrets/<id>`, and both are the same container."""
    src = entry.get("valueSource") or {}
    ref = ((src.get("secretKeyRef") or {}).get("secret")
           or (src.get("secretKeyRef") or {}).get("name") or "")
    if ref:
        return "secret", ref.split("@")[-1].split(":")[-1].split("/")[-1]
    if entry.get("value") not in (None, ""):
        return "value", ""
    return "absent", ""


def jobs_of(path, repo, slug=""):
    """The jobs a run of one repository can land on, as (name, containers,
    updateTime, label, account) — its OWN, matched by the repository's own
    FUGARO_REMOTE and by the slug the installation derives for it, which a job
    of it writes as its `fugaro_repo` label — and the installation's SHARED
    job-shape jobs.

    A shared job (`fugaro_profile` and `fugaro_entry`, no `fugaro_repo` label and
    no repository's remote, docs/job-model/) is the job every repository of that
    profile runs on, so a job of it that handed a run a workflow secret is a
    break for every repository it serves — and for a repository with no job of
    its own it is the ONLY job whose environment there is to read. Reading the
    own jobs alone reported such a repository as one with no job at all, which
    is what made a record nobody could key unmeasured. A support job
    (`fugaro_role`) is neither and is not counted.

    The slug comes in from the caller, `fugaro project repos status --json`'s
    answer about the repository's enrolment, and is never derived here: a readable
    name spelled out of an owner and a repository is not the key the installation
    writes, and the label is the CROSS-CHECK of that slug (the slug row) and never
    the key a record is read by (label_of). No slug — an enrolment this check
    could not read — matches nothing by label: the repository's own jobs are the
    ones whose FUGARO_REMOTE names it.

    A job whose label is the readable part of that slug, a `-` and exactly 16 hex
    is the repository's own even where its FUGARO_REMOTE is missing or written in
    a form this reader does not match: the label is the installation's own
    statement about which repository a job serves, and a job of the repository
    whose remote cannot be read is the one job the slug row's cross-check could
    otherwise never reach — a mismatch on it would go unreported. The readable
    part is cut out of the slug the installation answered with, not spelled out of
    the repository's name, and the tail must be exactly the 16 hex: a readable
    part that merely EXTENDS this one (`acme-app` and `acme-app-web`) is another
    repository, and its job is not matched here."""
    stem = slug.rsplit("-", 1)[0] if re.fullmatch(r"[a-z0-9][a-z0-9-]*-[0-9a-f]{16}", slug or "") else ""
    out = []
    for job in load(path) or []:
        if not isinstance(job, dict):
            continue
        name = ((job.get("metadata") or {}).get("name")) or ""
        if not name:
            continue
        containers = containers_of(job)
        spec = spec_of(job)
        account = (spec.get("serviceAccountName") if isinstance(spec, dict) else "") or ""
        labels = (job.get("metadata") or {}).get("labels") or {}
        label = labels.get("fugaro_repo") or ""
        by_label = bool(stem) and label.startswith(stem + "-") \
            and re.fullmatch(r"[0-9a-f]{16}", label[len(stem) + 1:]) is not None
        owns = bool(slug) and (label == slug or by_label)
        shared = bool(labels.get("fugaro_profile")) and not label
        remote = ""
        for c in containers:
            remote = (env(c).get("FUGARO_REMOTE") or {}).get("value") or remote
        if not owns and not shared \
           and remote != "https://" + repo + ".git" and not remote.endswith("/" + repo + ".git"):
            continue
        out.append((name, containers, ((job.get("metadata") or {}).get("updateTime")) or "",
                    label, account))
    return out


def label_of(path, repo, slug=""):
    """The `fugaro_repo` label a job of this repository writes, where one does.

    It is the slug the installation derives — the readable path plus "-" and 16
    hex of sha256 — written on the job, and it is a CROSS-CHECK of the slug the
    installation's own `project repos status --json` answers with (the repos
    command): the two are derived the same way, so a job whose label disagrees
    with the installation's answer is the state this check reports rather than
    silently prefers. A repository served by a shared job alone writes no such
    label at all, which is why the label is never where the key comes from.

    The slug the caller read is handed on to jobs_of, so the job it looks for is
    the repository's own by its label as well as by its remote: a job whose
    FUGARO_REMOTE is absent or written in a form this reader does not match still
    carries the label, and it is exactly that job's label the cross-check is
    about."""
    for _name, _containers, _up, label, _account in jobs_of(path, repo, slug):
        if re.fullmatch(r"[a-z0-9][a-z0-9-]*-[0-9a-f]{16}", label):
            return label
    return ""


def repo_slug(path, repo):
    """The slug the installation derives for one repository, as
    `fugaro project repos status --json` answers it.

    The document is the installation's own answer about its enrolment: one entry
    per repository, `canonical` in the form `<provider>/<owner>/<name>`, and the
    `slug` this release added — task.Slug over the provider and that canonical
    name, which is the key its runs, its caches and its creds/workflowsecrets
    record are written under. It is read and never re-derived here: a slug
    spelled out of an owner and a repository is a node nobody writes, and the GET
    would answer 404 on every installation.

    Returns the slug, or "" with the reason printed as `state=` — no document, a
    repository the document does not hold, two providers' same-named ones, or an
    entry that carries no slug."""
    doc = load(path)
    if not isinstance(doc, dict):
        return "", "the enrolment could not be read"
    repos = doc.get("repos")
    hits = []
    for r in repos if isinstance(repos, list) else []:
        canonical = str(r.get("canonical") or "") if isinstance(r, dict) else ""
        if canonical.endswith("/" + repo):
            hits.append(r)
    if not hits:
        return "", "%s is in none of the repositories the installation's enrolment holds" % repo
    if len(hits) > 1:
        return "", "%s names more than one repository of the installation (%s), so which one its record belongs to is not settled here" % (
            repo, ", ".join(sorted(str(h.get("canonical") or "") for h in hits)))
    slug = str(hits[0].get("slug") or "")
    if not slug:
        return "", "the enrolment's row for %s carries no slug, so the key its record is written under is not in this answer" % repo
    return slug, ""


def spec_facts(doc, want):
    """The four things a job's own document answers: its name, the account its
    containers run as, whether the credentials service's URL is in its env, and
    the names the plan states as ignored."""
    spec = spec_of(doc)
    name = ((doc.get("metadata") or {}).get("name")) or "-"
    sa = (spec.get("serviceAccountName") if isinstance(spec, dict) else "") or ""
    url, ignored = "absent", ""
    for c in containers_of(doc):
        e = env(c)
        if "FUGARO_CREDENTIALS_SERVICE_URL" in e:
            url = "present"
        if "FUGARO_IGNORED_SECRETS" in e:
            ignored = (e["FUGARO_IGNORED_SECRETS"].get("value") or "")
    return word(name, 120), word(sa, 160) if sa else "-", url, word(ignored, 300) if ignored else "-"


def sources(doc, want):
    """Whether each variable of interest is fed from a container, carries a
    plain value, or is not there at all — read for EVERY container of the job
    and not for the first one, because a job's env is a list of containers and a
    reading that stopped at the first would answer `absent` for a mount the
    second one carries."""
    out = {}
    for c in containers_of(doc):
        for name, entry in env(c).items():
            if name not in want or name in out:
                continue
            kind, ident = source_of(entry)
            out[name] = (kind, ident)
    return {name: out.get(name, ("absent", "")) for name in want}


cmd = sys.argv[1] if len(sys.argv) > 1 else ""
if cmd == "audit":
    want = sys.argv[3]
    for entry in load(sys.argv[2]) or []:
        if not isinstance(entry, dict):
            continue
        p = entry.get("jsonPayload") or {}
        if p.get("run") != want:
            continue
        msg = entry.get("textPayload") or p.get("msg") or p.get("message") or ""
        if msg == "credsvc: audit":
            print("audit=%s|%s|%s|%s|%s|%s" % (
                word(p.get("status"), 40),
                word(p.get("credential"), 120),
                word(p.get("tier"), 8),
                word(p.get("purpose"), 40),
                word(p.get("job"), 120),
                word(p.get("caller"), 120)))
        elif msg == "credsvc: refused":
            print("refused=%s|%s" % (word(p.get("status"), 40), text(p.get("message"), 300)))
elif cmd == "run":
    want = sys.argv[3]
    for row in rows(sys.argv[2]):
        if not isinstance(row, dict) or row.get("run_id") != want:
            continue
        print("found=yes")
        for key in ("run_id", "status", "terminal", "outcome", "pushed", "pr", "repo",
                    "started_at", "execution"):
            if key in row:
                v = row[key]
                if isinstance(v, bool):
                    v = "yes" if v else "no"
                # The execution is a resource path of about a hundred
                # characters, so it is carried whole: a truncated one names an
                # execution nobody can describe.
                print("%s=%s" % (key, text(v) if key in ("started_at", "execution") else word(v, 60)))
        halt = row.get("halt")
        if isinstance(halt, dict):
            if halt.get("reason"):
                print("halt_reason=%s" % word(halt.get("reason"), 40))
            if halt.get("detail"):
                print("halt_detail=%s" % text(halt.get("detail"), 240))
        if row.get("reason"):
            print("reason=%s" % text(row.get("reason"), 240))
        break
    else:
        print("found=no")
elif cmd == "wfs":
    # argv: the repository's own record, as JSON. Its shape is CLOSED and that is
    # the reading: version and workflows, and per entry env and id. Every key
    # this release does not model is printed as a stray, so a record a later
    # release gave a value-bearing member answers a FAIL rather than a clean
    # shape — the check cannot know what an unknown member holds, and G18 says
    # what a record may not.
    doc = load(sys.argv[2])
    if not isinstance(doc, dict):
        print("found=no")
    else:
        print("found=yes")
        print("version=%s" % word(doc.get("version"), 8))
        wfs = doc.get("workflows")
        wfs = wfs if isinstance(wfs, dict) else {}
        n = 0
        for key in sorted(doc.keys()):
            if key not in ("version", "workflows"):
                print("stray=%s" % word(key, 60))
        for workflow in sorted(wfs.keys()):
            entries = wfs[workflow] if isinstance(wfs[workflow], list) else []
            for e in entries:
                if not isinstance(e, dict):
                    print("stray=entry:%s" % word(workflow, 60))
                    continue
                for key in sorted(e.keys()):
                    if key not in ("env", "id"):
                        print("stray=%s" % word(key, 60))
                n += 1
                print("workflow=%s|%s|%s" % (
                    word(workflow, 60), word(e.get("env"), 80), word(e.get("id"), 200)))
        print("rows=%s" % n)
elif cmd == "job":
    doc = load(sys.argv[2]) or {}
    want = [w for w in (sys.argv[3].split(",") if len(sys.argv) > 3 else []) if w]
    name, sa, url, ignored = spec_facts(doc, want)
    print("name=%s" % name)
    print("serviceaccount=%s" % sa)
    print("url=%s" % url)
    print("ignored=%s" % ignored)
    found = sources(doc, want)
    for w in want:
        kind, ident = found.get(w, ("absent", ""))
        if kind == "secret":
            print("env=%s|secret|%s" % (w, word(ident, 200)))
        else:
            print("env=%s|%s" % (w, kind))
elif cmd == "jobs":
    repo = sys.argv[3]
    slug = sys.argv[4] if len(sys.argv) > 4 else ""
    want = [w for w in (sys.argv[5].split(",") if len(sys.argv) > 5 else []) if w]
    n = 0
    urls = 0
    present = 0
    for name, containers, _up, _label, account in jobs_of(sys.argv[2], repo, slug):
        n += 1
        # The account is put back where spec_facts reads it from, so the row
        # carries the account the job's containers run as and not a "-".
        doc = {"metadata": {"name": name},
               "spec": {"template": {"spec": {"template": {"spec": {
                   "containers": containers, "serviceAccountName": account}}}}}}
        jname, sa, url, ignored = spec_facts(doc, want)
        if url == "present":
            urls += 1
        print("job=%s|%s|%s" % (jname, sa, url))
        if ignored != "-":
            print("ignored=%s|%s" % (jname, ignored))
        found = sources(doc, want)
        for w in want:
            kind, ident = found.get(w, ("absent", ""))
            if kind == "secret":
                print("mount=%s|%s|%s" % (w, word(ident, 200), jname))
                present += 1
            elif kind == "value":
                print("present=%s|%s" % (w, jname))
                present += 1
    print("jobs=%s" % n)
    print("urls=%s" % urls)
    print("carried=%s" % present)
elif cmd == "label":
    # argv: the job list's file, a repository and the slug repos answered with
    # for it. Prints the `fugaro_repo` label a job of the repository writes,
    # where one does, and `-` where none does (label_of): a cross-check of the
    # slug the installation derives, and never the key a record is read by.
    print("label=%s" % word(label_of(sys.argv[2], sys.argv[3],
                                     sys.argv[4] if len(sys.argv) > 4 else ""), 100))
elif cmd == "repos":
    # argv: `fugaro project repos status --json`'s document, a repository
    # (owner/name). Prints the slug the installation derives for it — the line is
    # absent, and never a placeholder, where the document answers with none — and
    # the state of a document that does not answer with one (repo_slug).
    slug, state = repo_slug(sys.argv[2], sys.argv[3])
    if slug:
        print("slug=%s" % word(slug, 100))
    if state:
        print("state=%s" % text(state, 300))
PY
  chmod 700 "$SCRATCH/reader.py"
}

# --------------------------------------------------------------- the guards
guard_xtrace() {
  if [ "$XTRACE_AT_START" = yes ]; then
    fact xtrace FAIL "this shell arrived with tracing on (-x, or xtrace in SHELLOPTS/BASHOPTS), which would print every command this check runs into the log it is read from"
    stop "this shell is tracing (bash -x). Run it without -x: bash scripts/live-checks/check194.sh -- the check prints its own RESULT block, so a trace is not needed to report a failure"
  fi
  fact xtrace PASS "this shell is not tracing, so no trace of this run can carry the access token or a command's environment"
}

# guard_agent_session: this check is the owner's, at their own terminal. A
# coding agent's session is refused BEFORE anything is read, and the row names
# the marker that said so. The editor extension's own marker
# (CLAUDE_CODE_SSE_PORT) is not one of them: it says this shell sits in an
# editor's terminal rather than that an agent is driving it.
guard_agent_session() {
  local marker="" name
  for name in CLAUDECODE CLAUDE_CODE_ENTRYPOINT CLAUDE_CODE_REMOTE CURSOR_AGENT AI_AGENT; do
    if [ -n "${!name:-}" ]; then marker="$name"; break; fi
  done
  if [ -n "$marker" ]; then
    fact agent-session FAIL "${marker} is set, so this is a coding agent's session: Check 194 launches real runs on the sandbox repositories and is yours to run at your own terminal"
    stop "${marker} is set, so this is a coding agent's session: Check 194 is yours to run at your own terminal. No agent runs any step of it"
  fi
  unset CLAUDE_CODE_SSE_PORT
  fact agent-session PASS "no coding agent's marker is set (CLAUDECODE and the like): this is your own session, which is the one this check is written for (CLAUDE_CODE_SSE_PORT is dropped rather than refused: it says this shell sits in an editor's terminal, not that an agent is driving it)"
}

guard_project() {
  # The project and the region are hard-coded, never read from `gcloud config`.
  # Check 194 is a reading on ONE installation: run anywhere else and every line
  # below is about a service, a record and repositories of another project,
  # which is why this stops rather than warns.
  local doctor_out v
  # --all, because the `project:` line is part of doctor's informational tail:
  # the default view prints its pointer lines and stops, so a guard reading the
  # plain view finds no project line at all and stops every run with "this is
  # not the fugaro-dev installation".
  doctor_out=$(fugaro doctor --project fugaro --all || true)
  if ! grep '^project: .*(GCP fugaro-dev,' <<<"$doctor_out" >/dev/null; then
    stop "'fugaro doctor --project fugaro --all' printed no 'project: ... (GCP fugaro-dev,' line: this is not the fugaro-dev installation, or --project fugaro disagrees with this checkout's project:, or doctor failed (it is not offline: it needs usable credentials). This check runs on the sandbox installation only, never belong"
  fi
  v=$(fugaro version 2>/dev/null | head -n 1 || true)
  case "$v" in
  dev | *-dev* | *dirty*)
    fact "fugaro-version" FAIL "$v — a development build is not the release this check is about: a checkout build resolves no released credentials-service image to deploy (internal/cli's resolveCredentialsImage). Install the release under test and run it again"
    ;;
  *)
    fact "fugaro-version" PASS "${v:-fugaro version printed nothing}"
    ;;
  esac
  fact "project-region" PASS "${P}/${L} (installation fugaro, sandbox repositories only; never belong)"
}

guard_one_repo() { # guard_one_repo REPO KNOB
  local repo=$1 knob=$2 owner
  case "$repo" in
  "" | /* | */ | */*/*) stop "$knob must be <workspace>/<repository> and it is '$repo'" ;;
  */*) ;;
  *) stop "$knob must be <workspace>/<repository> and it is '$repo'" ;;
  esac
  owner=${repo%%/*}
  case "$owner" in
  belong) stop "$repo names the owner's own workspace ($owner): this check runs against sandbox repositories of the fugaro-dev installation and nothing else, never belong" ;;
  esac
}

guard_inputs() {
  guard_one_repo "$REPO" CHECK194_REPO
  guard_one_repo "$OTHER_REPO" CHECK194_OTHER_REPO
  [ "$REPO" != "$OTHER_REPO" ] || stop "CHECK194_REPO and CHECK194_OTHER_REPO are the same repository (${REPO}): the check reads a record against two repositories and one of them alone settles nothing"
  case "$ENV_ONE" in
  "" | *[!A-Z0-9_]*) stop "CHECK194_ENV_ONE must be an upper-case environment variable name and it is '$ENV_ONE'" ;;
  esac
  case "$ENV_TWO" in
  "" | *[!A-Z0-9_]*) stop "CHECK194_ENV_TWO must be an upper-case environment variable name and it is '$ENV_TWO'" ;;
  esac
  [ "$ENV_ONE" != "$ENV_TWO" ] || stop "CHECK194_ENV_ONE and CHECK194_ENV_TWO are the same variable (${ENV_ONE}): the check reads two workflow secrets of one workflow and one variable cannot become two"
  fact repos PASS "${REPO} (under test) and ${OTHER_REPO} (the second repository), sandbox repositories of the fugaro-dev installation only and never belong; the two variables of the workflow under test are ${ENV_ONE} and ${ENV_TWO}"
}

# guard_config: the two values this check cannot default, because they name THIS
# installation — its Realtime Database URL and its own Fugaro project name, both
# read out of this machine's local config. Each is refused with the one line
# that says what to export. The name is not the GCP project: the project-wide
# secret containers a record names are derived from it (gcp.ProjectSecretID
# takes the Fugaro project's name), so a pattern spelled out of the GCP project
# would refuse every container a real installation writes.
guard_config() {
  [ -n "$RTDB" ] || stop "no budget.rtdb_url in ${CONFIG_FILE}: export CHECK194_CONFIG=<the local config of installation fugaro, as 'fugaro doctor --project fugaro' leaves it>"
  case "$INSTALL" in
  "") stop "no name in ${CONFIG_FILE}: export CHECK194_CONFIG=<the local config of installation fugaro>. It names the Fugaro project, not the GCP project (${P})" ;;
  *[!a-z0-9-]*) stop "the name in ${CONFIG_FILE} is '${INSTALL}', which is not a project name this check can read a container by: export CHECK194_CONFIG=<the local config of installation fugaro>" ;;
  esac
}

# ------------------------------------------------------------- the run helpers
# task_write FILE RID: the throwaway task. Its first line is the `# Task:` line
# `fugaro watch` and the pull request title come from, and what it asks for is
# the smallest thing that makes a run commit and open a pull request — which is
# what puts its model calls through the credentials service, the subject of this
# check, and what makes it reach the stages whose command reads the workflow's
# secrets. It is written by the FILE argument and never by a here-document on a
# command line (CLAUDE.md: an unquoted heredoc runs any backticked text).
task_write() { # task_write FILE RID
  local file=$1 rid=$2
  {
    printf '# Task: Check 194 — the run (%s)\n\n' "$rid"
    printf 'Add one line to `CHK194.md` at the repository root:\n\n'
    printf '    check 194 %s\n\n' "$rid"
    printf 'Commit it on your own branch and open a pull request for it, then stop.\n'
    printf 'Change nothing else in the repository.\n'
  } >"$file"
}

# launch_into TASKFILE RID: one throwaway run of the repository under test,
# printed as its terminal row. `fugaro run` returns AT LAUNCH, so the row is
# polled for by run id until the listing's own `terminal` word is yes — a
# reading taken straight after a launch is an in-flight row, which is a FAIL no
# run earned. A failure to launch or to read the row is not printed as a row:
# the reason goes to the launch-err file, which the caller's fact reads with
# launch_err. It is a FILE and not a variable because the caller reads the row
# through a command substitution — `row=$(launch_into ...)` — and a variable set
# in there is set in a subshell: the caller would print an unmeasured row with
# an empty reason, which is a row the owner cannot act on.
launch_into() {
  local task=$1 rid=$2 rc=0 waited=0 row=""
  printf '%s' "" >"$SCRATCH/launch-err"
  say "launching the run (${rid}) in ${REPO} — it goes on in the cloud"
  fugaro run --repo "$REPO" --project fugaro --run-id "$rid" \
    --title "Check 194" \
    --task-file "$task" --json >"$SCRATCH/run.json" 2>"$SCRATCH/run.err" || rc=$?
  if [ "$rc" -ne 0 ]; then
    printf '%s' "fugaro run for the run (${rid}) exited ${rc} and never launched one: $(last_lines "$SCRATCH/run.err")" >"$SCRATCH/launch-err"
    return 1
  fi
  while :; do
    row=""
    if fugaro runs ls --repo "$REPO" --project fugaro --no-cache --json >"$SCRATCH/rows.json" 2>>"$SCRATCH/run.err"; then
      row=$(reader run "$SCRATCH/rows.json" "$rid" || true)
    fi
    if [ "$(field_of found "$row")" = yes ] && [ "$(field_of terminal "$row")" = yes ]; then break; fi
    if [ "$waited" -ge "$RUN_SECONDS" ]; then break; fi
    sleep "$POLL_SECONDS"
    waited=$((waited + POLL_SECONDS))
  done
  printf '%s\n' "$row" >"$SCRATCH/row"
  if [ "$(field_of found "$row")" != yes ]; then
    printf '%s' "the run (${rid}) does not appear in 'fugaro runs ls --repo ${REPO}' after ${waited}s: it was launched but its row is not in the listing, so nothing about it is read" >"$SCRATCH/launch-err"
    return 1
  fi
  if [ "$(field_of terminal "$row")" != yes ]; then
    printf '%s' "the run (${rid}) had not reached a final status after ${waited}s: status=$(field_of status "$row"). A row still in flight is not an answer about the credentials service — raise CHECK194_RUN_SECONDS, or read that run's row yourself" >"$SCRATCH/launch-err"
    return 1
  fi
  printf '%s\n' "$row"
}

# launch_err: the reason the last launch_into call could not produce a row, as
# that call wrote it (see launch_into).
launch_err() { cat "$SCRATCH/launch-err" 2>/dev/null || true; }

# audit_read RID OUT: the run's service lines, retried while Cloud Logging
# catches up — ingestion lags the request by seconds, and a reading taken
# immediately is an empty answer about a service that did refuse. The loop runs
# until at least one line of this run's own is in the file or LOG_WAIT_SECONDS
# is up, and the answer the caller reads is the last one taken. A run whose
# lines are empty after the wait is itself a reading, and the caller says so
# rather than treating it as "nothing happened" — but only a read that ANSWERED
# is a reading: `gcloud logging read` exiting non-zero (no permission on the
# log, an expired session, a network answer) leaves OUT empty or half written,
# and a caller that took that for the service's silence would read the absent
# line as the answer it is looking for — which, on the `served` row, is exactly
# the wrong way round.
#
# So the function distinguishes the two: it returns 0 only when the last read
# answered, and 1 when it did not, writing the row text for it beside the file
# it is about (OUT.unread) — where the rows that read OUT find it (audit_unread)
# and say they could not measure, rather than reading a file nobody wrote.
audit_read() {
  local rid=$1 out=$2 waited=0 filter rc=0
  filter='resource.type="cloud_run_revision" resource.labels.service_name="fugaro-credentials" jsonPayload.run="'"$rid"'"'
  while :; do
    rc=0
    gcloud logging read "$filter" --project="$P" --freshness="$LOG_AGE" \
      --limit="$LOG_LIMIT" --format=json >"$out" 2>"$SCRATCH/audit.err" || rc=$?
    if [ "$rc" -eq 0 ] && grep -qE '^(audit|refused)=' <<<"$(reader audit "$out" "$rid")"; then return 0; fi
    if [ "$waited" -ge "$LOG_WAIT_SECONDS" ]; then
      [ "$rc" -eq 0 ] || {
        printf '%s' "the service's own lines for the run (${rid}) could not be read: 'gcloud logging read' exited ${rc} and printed: $(last_lines "$SCRATCH/audit.err"). A read that did not answer is NOT the service having written no line: nothing here says whether that run was served or not served. Read the log yourself ('gcloud logging read' with that run's id) and run this check again" >"$out.unread"
        return 1
      }
      return 0
    fi
    sleep "$LOG_POLL_SECONDS"
    waited=$((waited + LOG_POLL_SECONDS))
  done
}

# audit_unread OUT: the row text for a lines file whose read did not answer, or
# nothing at all when the read answered — a read that answered and found no line
# of the run's own IS the service's silence, which is a reading and not a failed
# read (audit_read).
audit_unread() { cat "$1.unread" 2>/dev/null || true; }

# audit_fetched FILE RID: the containers the service served this run a WORKFLOW
# SECRET from, one per line, deduplicated — the `credential` of every served
# line whose purpose is `workflow-secret` (internal/credsvc's audit.go names the
# container the value was read from and no tier, which is what tells one of
# these lines from the git token's or a model credential's). A line of another
# purpose is not read here at all: a run's git and model calls are served too,
# and a row that counted them would call the record's containers served when
# they were not.
audit_fetched() {
  reader audit "$1" "$2" | sed -n 's/^audit=ok|\([^|]*\)|[^|]*|workflow-secret|.*/\1/p' | sort -u
}

# record_read SLUG OUT: the repository's workflow-secrets record, read from the
# installation's own Realtime Database at the path `fugaro update` writes it to
# (creds.PathWorkflowSecrets, D2073 (a)), keyed by the repository's SLUG and not
# its name: `creds/workflowsecrets/<readable>-<16 hex>`, which `fugaro project
# repos status --json` prints for the repository (step_slugs) and which a path
# spelled out of `owner/name` never is — the GET answers 404 on every
# installation, and this check would report a record that is there as one that is
# not. It is READ and never written: the record is what the service serves a run
# from, and a check that rewrote one and failed to put it back would point every
# fetch of that repository at another container.
#
# On stdout it prints the REASON it could not read the record, and the caller is
# what puts it in the block: the body curl wrote to OUT is a database answer and
# never a diagnosis (a 404's body is `null`, a 000's file is empty), so a caller
# that built the row out of OUT would print `INFO — null` and the reason would
# land above the block, outside it.
record_read() { # record_read SLUG OUT
  local slug=$1 out=$2 code
  code=$(trap exit ERR; curl -sS -o "$out" -w '%{http_code}' --max-time 30 \
    -H "Authorization: Bearer ${AT}" \
    "${RTDB%/}/creds/workflowsecrets/${slug}.json" 2>"$SCRATCH/rtdb.err") || code=000
  case "$code" in
  200) return 0 ;;
  404)
    printf 'the record is not there (HTTP 404): this repository has no creds/workflowsecrets/%s node, which is the state of an installation where "fugaro update" has not run since the release that writes one. Run "fugaro update" and this check again' "$slug"
    return 1
    ;;
  000) printf 'the record could not be read: %s' "$(last_lines "$SCRATCH/rtdb.err")" ;;
  *) printf 'the record could not be read (HTTP %s)' "$code" ;;
  esac
  printf ' at %s/creds/workflowsecrets/%s.json' "$RTDB" "$slug"
  return 1
}

# record_env_id FILE ENV: the container the record names for one environment
# variable, or "" when it names none — the reading the whole check rests on,
# because every other row compares it with what the service served a run.
record_env_id() { # record_env_id FILE ENV
  reader wfs "$1" | sed -n "s/^workflow=[^|]*|$2|//p" | head -n 1
}

# record_strays FILE: the record's keys this release does not model, one per
# line (G18's reading). Empty is the only clean answer.
record_strays() { reader wfs "$1" | sed -n 's/^stray=//p' | sort -u; }

# ------------------------------------------------------------------ the steps
# step_jobs: the installation's job list, once, for every row below that reads a
# job — the label the slug row cross-checks, the variables a job hands out and
# the second repository's own environment all come out of it. A read that did not
# answer leaves an empty document, which is what JOBS_OK says: every row that
# needed it says so by name rather than reading mounts off a list nobody wrote.
step_jobs() {
  if ! gcloud run jobs list --project="$P" --region="$L" --format=json >"$SCRATCH/jobs.json" 2>"$SCRATCH/jobs.err"; then
    : >"$SCRATCH/jobs.json"
    JOBS_OK=no
    JOBS_WHY="gcloud run jobs list exited non-zero: $(last_lines "$SCRATCH/jobs.err")"
    return 0
  fi
  JOBS_OK=yes
}

# step_slugs: the two repositories' slugs, read from the installation's own
# answer about its enrolment (`fugaro project repos status --json`), which is
# where the installation derives them (task.Slug: the provider and the canonical
# name under a hash).
#
# The slug is NOT spelled out here from an owner and a repository, and it is not
# read off a job's `fugaro_repo` label either. Both are the same mistake in two
# shapes: the derivation is a hash no reader outside this program can reproduce,
# and every repository now runs on the shared job its profile serves
# (docs/job-model/), which carries no `fugaro_repo` label and no one
# repository's remote — so a check that read the key off that label reported a
# record that IS there as one that cannot be read, and measured nothing for the
# repositories the installation has moved to the shared job.
#
# The label is kept, and only as a CROSS-CHECK (the slug row below): where a job
# of the repository writes one, the two are derived the same way and must agree,
# and a job whose label disagrees with the installation's own answer is a finding
# rather than something this check silently prefers.
#
# The command's own exit status is NOT the answer: `status` exits nonzero
# whenever a row blocking a launch fails (D2412), which is a state of the
# enrolment, and it prints the document all the same — a check that stopped on
# the status would report every slug unread on an installation with one
# misconfigured repository. The reader is what says whether the document
# answered.
step_slugs() {
  local got why
  SLUG=""
  OTHER_SLUG=""
  SLUG_WHY=""
  OTHER_SLUG_WHY=""
  if ! fugaro project repos status --json --project fugaro >"$SCRATCH/repos.json" 2>"$SCRATCH/repos.err"; then
    # A nonzero status is ordinary (a failing row, D2412) and the document is
    # read below whatever it was. Only a document that is not there at all is a
    # read that did not answer, and the reason then is the command's own stderr.
    [ -s "$SCRATCH/repos.json" ] || say "fugaro project repos status exited non-zero: $(last_lines "$SCRATCH/repos.err")"
  fi
  got=$(reader repos "$SCRATCH/repos.json" "$REPO")
  SLUG=$(field_of slug "$got")
  why=$(field_of state "$got")
  [ -n "$SLUG" ] || SLUG_WHY=$(enrolment_why "$why" "$REPO")
  got=$(reader repos "$SCRATCH/repos.json" "$OTHER_REPO")
  OTHER_SLUG=$(field_of slug "$got")
  why=$(field_of state "$got")
  [ -n "$OTHER_SLUG" ] || OTHER_SLUG_WHY=$(enrolment_why "$why" "$OTHER_REPO")
  step_slug_row
}

# step_slug_row: the row for the repository under test's slug, and its
# cross-check against the `fugaro_repo` label a job of the repository writes
# where one does.
step_slug_row() {
  local label
  if [ -z "$SLUG" ]; then
    unmeasured slug "${SLUG_WHY}. The key a repository's creds/workflowsecrets record is written under is the slug the installation derives (task.Slug: <readable>-<16 hex>) and never a name, so nothing about the record is read: run 'fugaro project repos status --json --project fugaro', then this check again"
    return 0
  fi
  if [ "$JOBS_OK" != yes ]; then
    fact slug PASS "${REPO}'s slug is ${SLUG}, which is what 'fugaro project repos status --json' derives for it (task.Slug) and the key its creds/workflowsecrets record is read at. No job's 'fugaro_repo' label was cross-checked against it: ${JOBS_WHY}"
    return 0
  fi
  label=$(reader label "$SCRATCH/jobs.json" "$REPO" "$SLUG" | sed -n 's/^label=//p')
  case "$label" in
  "" | "-")
    fact slug PASS "${REPO}'s slug is ${SLUG}, which is what 'fugaro project repos status --json' derives for it (task.Slug) and the key its creds/workflowsecrets record is read at. No job of the repository carries a 'fugaro_repo' label to cross-check it against, which is the state of a repository served by the installation's shared job-shape job (docs/job-model/)"
    ;;
  "$SLUG")
    fact slug PASS "${REPO}'s slug is ${SLUG}, which is what 'fugaro project repos status --json' derives for it (task.Slug) and the key its creds/workflowsecrets record is read at, and what a job of the repository writes as its 'fugaro_repo' label"
    ;;
  *)
    fact slug FAIL "${REPO}'s slug is ${SLUG}, which is what 'fugaro project repos status --json' derives for it (task.Slug), and a job of it writes 'fugaro_repo: ${label}': two answers that must be the same derivation of the same repository, and a job carrying another repository's slug is one a run of THAT repository lands on. Read 'gcloud run jobs list --project=${P} --region=${L}' against 'fugaro project repos status --json --project fugaro', and treat this as a finding about the installation"
    ;;
  esac
}

# step_record: the record the service serves this repository's runs from — the
# one row of this check that needs no run to be read, and the row every other
# one is read against.
#
# Four things are read off it and they are one fact: the node is there (a
# repository whose `fugaro update` predates the release that writes one
# has none, and the service then serves its runs nothing — fail-closed, and a
# state in which nothing else here can be measured); its shape is CLOSED,
# because every member of it is a NAME and a member nobody here models is one
# that could carry a workflow secret's value (G18) — a stray key is a FAIL and
# not a shrug; it names a container for each of the two variables the sandbox
# declares; and each of those is a PROJECT container of this installation
# (`fugaro-project-<installation>-…`, gcp.ProjectSecretID) and never a
# repository's own (`fugaro-<readable slug>-…`, gcp.SecretID), which is D2313
# read off the wire: a repository-level secret is accepted and ignored, so every
# legal workflow secret's value comes from the installation's project-wide copy
# and never from the repository's own container.
step_record() {
  local key got reason strays bad="" var id
  RECORD_STOP=no
  if [ -z "$SLUG" ]; then
    unmeasured record "${SLUG_WHY}. The record's key is the slug the installation derives (task.Slug: <readable>-<16 hex>), which 'fugaro project repos status --json --project fugaro' prints and this check never spells out of the repository's name: run that command, then this check again"
    RECORD_STOP=yes
    return 0
  fi
  key=$SLUG
  REC_KEY=$key
  if ! reason=$(trap exit ERR; record_read "$key" "$SCRATCH/wfs-$key.json"); then
    unmeasured record "${reason:-the record could not be read}"
    RECORD_STOP=yes
    return 0
  fi
  got=$(reader wfs "$SCRATCH/wfs-$key.json")
  if [ "$(field_of found "$got")" != yes ]; then
    unmeasured record "${REPO}'s creds/workflowsecrets/${key} node holds no object, so no workflow secret is recorded for it"
    RECORD_STOP=yes
    return 0
  fi
  strays=$(record_strays "$SCRATCH/wfs-$key.json" | tr '\n' ' ' | sed 's/ *$//')
  if [ -n "$strays" ]; then
    fact record FAIL "${REPO}'s record (creds/workflowsecrets/${key}) carries key(s) this release does not model: ${strays}. Its shape is CLOSED — version and workflows, and per entry env and id — and every member of it is a NAME: no field of this record is a credential's value and none may ever be (G18). A member nobody here knows could hold one, so do not edit the record by hand: read internal/creds/workflowsecrets.go against what wrote it, and treat this as a finding about the release"
    RECORD_STOP=yes
    return 0
  fi
  REC_ID_ONE=$(record_env_id "$SCRATCH/wfs-$key.json" "$ENV_ONE")
  REC_ID_TWO=$(record_env_id "$SCRATCH/wfs-$key.json" "$ENV_TWO")
  if [ -z "$REC_ID_ONE" ] || [ -z "$REC_ID_TWO" ]; then
    if [ -z "$REC_ID_ONE" ]; then
      fact record FAIL "${REPO}'s record (creds/workflowsecrets/${key}) names no container for ${ENV_ONE} ($([ -n "$REC_ID_TWO" ] && echo "it does name ${REC_ID_TWO} for ${ENV_TWO}" || echo "it names neither ${ENV_ONE} nor ${ENV_TWO}")), and the sandbox workflow declares both. A name the record does not carry is one no run of this repository can fetch: 'fugaro update' writes a row for every declared secret whose container its plan resolved, and a name it leaves out is one whose project-wide copy the allow-list in ${CONFIG_FILE} does not admit to this repository. Read that file's 'workflow_secrets.<NAME>.allow_data_to' — it must list ${REPO} for the secret whose variable is ${ENV_ONE} — and run 'fugaro update' again"
    else
      fact record FAIL "${REPO}'s record (creds/workflowsecrets/${key}) names ${REC_ID_ONE} for ${ENV_ONE} and no container for ${ENV_TWO}, and the sandbox workflow declares both. A name the record does not carry is one no run of this repository can fetch: 'fugaro update' writes a row for every declared secret whose container its plan resolved, and a name it leaves out is one whose project-wide copy the allow-list in ${CONFIG_FILE} does not admit to this repository. Read that file's 'workflow_secrets.<NAME>.allow_data_to' — it must list ${REPO} for the secret whose variable is ${ENV_TWO} — and run 'fugaro update' again"
    fi
    RECORD_STOP=yes
    return 0
  fi
  if [ "$REC_ID_ONE" = "$REC_ID_TWO" ]; then
    fact record FAIL "${REPO}'s record names the SAME container (${REC_ID_ONE}) for both ${ENV_ONE} and ${ENV_TWO}: the two are two workflow secrets of one workflow and one container for both would serve a run the same value under two names, which is not two secrets"
    RECORD_STOP=yes
    return 0
  fi
  for var in "$ENV_ONE" "$ENV_TWO"; do
    id=$(record_env_id "$SCRATCH/wfs-$key.json" "$var")
    case "$id" in
    fugaro-project-${INSTALL}-*-[0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f]) ;;
    *) bad="$bad ${var} -> ${id};" ;;
    esac
  done
  if [ -n "$bad" ]; then
    fact record FAIL "${REPO}'s record names a container that is not a project secret of this installation (${INSTALL}):${bad:0:400} A derived container is either a repository's own, 'fugaro-<readable slug>-<logical>-<16 hex>' (gcp.SecretID), or the installation's project-wide copy, 'fugaro-project-<installation>-<logical>-<16 hex>' (gcp.ProjectSecretID) — and the record may only ever name the second: a repository-level secret is accepted and ignored, so its own container is not one a fetch may read (D2313, internal/cli/update_workflowsecrets.go's workflowSecretMountID). Read the allow-list entry and run 'fugaro update', then this check again"
    RECORD_STOP=yes
    return 0
  fi
  fact record PASS "${REPO}'s record (creds/workflowsecrets/${key}, version $(field_of version "$got"), $(field_of rows "$got") row(s)) names a project container of this installation for both variables — ${ENV_ONE} -> ${REC_ID_ONE}, ${ENV_TWO} -> ${REC_ID_TWO} — and carries no key this release does not model, so no member of it can hold a value (G18, D2073)"
}

# step_nomounts: no job of the repository carries either variable in any form.
# Not "is not fed from the container we expect" but "is not there at all": the
# value is in the service and nowhere in the job, and a job that still carried
# one — out of a container or as a plain value — is a repository the flip has
# not reached.
#
# The credentials service's URL is deliberately NOT read off these jobs, and it
# is not a reading this row may take: the flip takes the MOUNTS and keeps the
# URL, but the URL is a LAUNCH-time entry — internal/cli's
# credentialsServiceLaunchEnv hands it to the backend and the backend writes it
# into the EXECUTION's container overrides (internal/backend/gcp's Launch) — so
# no job template of a repository carries it, and the check job of one carries
# only the platform's own five names (internal/infra's platformEnv). A row that
# demanded it on every job would FAIL a correct installation. What the URL is FOR
# — a run still reaching the service — is read where it is: a run whose job holds
# neither variable finished all the same with both values, which is the served
# row below, and a run launched without the address would meet an empty variable
# at its own verify.
step_nomounts() {
  local got n carried
  if [ "$JOBS_OK" != yes ]; then
    unmeasured no-mounts "${JOBS_WHY}. Nothing about the mounts is settled by it"
    return 0
  fi
  # The jobs a run of the repository can land on: its own, matched by its remote
  # and by the 'fugaro_repo' label, and the installation's SHARED job-shape jobs
  # (docs/job-model/) — the jobs a repository with none of its own runs on, and
  # the ones a mount left behind on the flip would still hand a run a value from.
  # The slug the 'slug' row read is handed in for the label match; a repository
  # whose enrolment gave none is matched by its remote alone.
  got=$(reader jobs "$SCRATCH/jobs.json" "$REPO" "$SLUG" "$ENV_ONE,$ENV_TWO")
  n=$(field_of jobs "$got")
  carried=$(field_of carried "$got")
  if [ "${n:-0}" -lt 1 ]; then
    unmeasured no-mounts "no job of ${REPO} carries its FUGARO_REMOTE in 'gcloud run jobs list' and the list holds no shared job-shape job either, so there is no job whose mounts could be read: run 'gcloud run jobs list --project=${P} --region=${L}' yourself, then this check again"
    return 0
  fi
  if [ "${carried:-0}" != 0 ]; then
    fact no-mounts FAIL "${n} job(s) a run of ${REPO} can land on — its own, and the installation's shared job-shape jobs — and ${carried} of them still hand a run a variable the flip takes away: $(printf '%s\n' "$got" | grep -E '^(mount|present)=' | tr '\n' ' ' | sed 's/ *$//'). No job a repository runs on holds a workflow secret in any form — the mount goes with the class the service serves, and the value comes out of the record's container through the service instead. Run 'fugaro update', then this check again"
    return 0
  fi
  fact no-mounts PASS "${n} job(s) a run of ${REPO} can land on — its own, and the installation's shared job-shape jobs — and none of them hands a run ${ENV_ONE} or ${ENV_TWO} in any form. The address a run reaches the service at is not read here: it is a launch-time entry on the run's own execution and never on a job template, and the served row below reads a fetch that could only have been made with it"
}

# step_served: a run whose job mounts neither variable finishes all the same,
# and the service's OWN lines for it name the containers the record names under
# the workflow-secret purpose. Those two together ARE the fetch: the value
# reached the run (the sandbox's own verify demands it) and it can only have
# come from the service, because the job holds none — and the line names the
# container it was read from, which is the container the record names.
step_served() {
  local lines fetched id misses="" still="" var
  lines=$SCRATCH/audit.json
  if [ -z "$RUN_ROW" ]; then
    unmeasured served "${RUN_ERR:-the run was not launched, so there is nothing of its to read a fetch off}"
    return 0
  fi
  if [ "$(field_of status "$RUN_ROW")" != succeeded ]; then
    fact served FAIL "the run (${RUN_ID}) of ${REPO} — launched on a job that mounts neither variable — ended '$(field_of status "$RUN_ROW")' and opened no pull request: $(field_of halt_detail "$RUN_ROW")$(field_of reason "$RUN_ROW") The sandbox's own verify fails on an empty ${ENV_ONE} or ${ENV_TWO}, so a run that could not finish is a fetch that did not happen or was refused, and the record is what the service serves it from. Read 'fugaro runs show ${RUN_ID} --repo ${REPO}', the service's own lines for it (gcloud logging read with its id) and the run's reason, then this check again"
    return 0
  fi
  if [ -n "$EXEC_TEXT" ]; then
    # `env_of` answers `absent` for a variable the document does not carry, and
    # `absent` is not nothing: a row that read a non-empty answer as "it is
    # there" would report the execution as holding both variables whatever its
    # spec said, which is the one reading this row must never take.
    for var in "$ENV_ONE" "$ENV_TWO"; do
      case "$(env_of "$EXEC_TEXT" "$var")" in
      "" | absent) ;;
      *) still="$still ${var}" ;;
      esac
    done
    if [ -n "$still" ]; then
      fact served FAIL "the run (${RUN_ID}) of ${REPO} finished, and the execution it ran on (${EXEC_NAME}) still carries${still} — so the values it read came out of its own job and not from the service, and this row would be reading a mount as a fetch. An execution created by a job template the flip has not reached (the no-mounts row above says the same) is not the reading this row is about: run 'fugaro update', launch the run again and read it"
      return 0
    fi
  fi
  if ! audit_read "$RUN_ID" "$lines"; then
    unmeasured served "$(audit_unread "$lines")"
    return 0
  fi
  fetched=$(audit_fetched "$lines" "$RUN_ID")
  for id in "$REC_ID_ONE" "$REC_ID_TWO"; do
    grep -qxF -- "$id" <<<"$fetched" || misses="$misses ${id};"
  done
  if [ -n "$misses" ]; then
    fact served FAIL "the run (${RUN_ID}) of ${REPO} finished on a job that mounts neither variable, and the service's own lines for it do NOT name every container ${REPO}'s record names:${misses:0:400} the workflow-secret lines it has name $(printf '%s\n' "$fetched" | tr '\n' ' ' | sed 's/ *$//'). The service audits the container a workflow secret was READ from, with purpose workflow-secret (internal/credsvc/audit.go), so a container the record names that no line names is a value the run did not fetch from it — and its verify demands both values, so either it was served one from somewhere else (its job still holds one: see the no-mounts row) or this run is not the fetch this row reads. Read the run's own lines and ${REPO}'s record, then this check again"
    return 0
  fi
  # The spec the run ran on is read BESIDE the service's lines and never instead
  # of them: a row that could not read it still has the fetch, and one that
  # demanded it would fail a correct installation whose run record carries no
  # execution. It is said out loud so the reading is never taken for more than it
  # is.
  local spec=""
  [ -z "$EXEC_ERR" ] || spec="; and the spec that run ran on could not be read (${EXEC_ERR}), so this row reads the service's lines alone"
  fact served PASS "the run (${RUN_ID}) of ${REPO} finished on a job that mounts neither variable, and the service's own lines for it name BOTH containers ${REPO}'s record names under purpose workflow-secret: $(printf '%s\n' "$fetched" | tr '\n' ' ' | sed 's/ *$//') — so the values its verify read came out of the service, out of the containers the record names (F33)${spec}"
}

# step_other: the plan's "another repository's job is refused them", read where
# it can be: the OTHER repository's own record — read by the slug the
# installation derives (step_slugs) and never by a label on a job — and the jobs
# a run of it can land on.
#
# The service decides every call from the record of the repository the VERIFIED
# job account belongs to (G19) and is handed nothing else — the call names one
# environment variable and no repository (internal/runner/workflowsecrets.go). So
# the boundary is exactly "what is in the caller's own record", and the reading
# here is those same two names against a second repository: the entry of the
# allow-list that lists ONE repository is refused to the other — no row of its
# record, no variable in the environment of any job it runs on — while the entry
# that admits the workspace is served to it too. A second repository that knows
# the per-repository name at all is the row this check exists to catch.
step_other() {
  local key reason got n names served bad=""
  if [ -z "$OTHER_SLUG" ]; then
    unmeasured other "${OTHER_SLUG_WHY}. The second repository's record is keyed by the slug the installation derives (task.Slug), which 'fugaro project repos status --json --project fugaro' prints: run that command, then this check again"
    return 0
  fi
  key=$OTHER_SLUG
  if ! reason=$(trap exit ERR; record_read "$key" "$SCRATCH/wfs-$key.json"); then
    unmeasured other "the second repository's record could not be read: ${reason:-no reason given}"
    return 0
  fi
  if [ "$JOBS_OK" != yes ]; then
    unmeasured other "${JOBS_WHY}. ${OTHER_REPO}'s record (creds/workflowsecrets/${key}) was read, and the jobs a run of it can land on were not: whether one of them carries ${ENV_ONE} is not settled here"
    return 0
  fi
  got=$(reader jobs "$SCRATCH/jobs.json" "$OTHER_REPO" "$OTHER_SLUG" "$ENV_ONE,$ENV_TWO")
  n=$(field_of jobs "$got")
  if [ "${n:-0}" -lt 1 ]; then
    unmeasured other "no job of ${OTHER_REPO} carries its FUGARO_REMOTE in 'gcloud run jobs list' and the list holds no shared job-shape job either, so there is no job a run of it could land on whose environment could be read: run 'gcloud run jobs list --project=${P} --region=${L}' yourself, then this check again"
    return 0
  fi
  names=$(reader wfs "$SCRATCH/wfs-$key.json")
  if grep -q "^workflow=[^|]*|$ENV_ONE|" <<<"$names"; then
    bad="$bad its record names a row for ${ENV_ONE};"
  fi
  if grep -qE "^(mount|present)=$ENV_ONE\|" <<<"$got"; then
    bad="$bad one of its jobs carries ${ENV_ONE} at all;"
  fi
  if [ -n "$REC_ID_ONE" ]; then
    if grep -qF "|$REC_ID_ONE" <<<"$names"; then
      bad="$bad its record names the container ${REC_ID_ONE}, which is ${REPO}'s;"
    fi
    if grep -qF "|$REC_ID_ONE|" <<<"$got"; then
      bad="$bad one of its jobs is fed a value from ${REC_ID_ONE}, which is ${REPO}'s;"
    fi
  fi
  if [ -n "$bad" ]; then
    fact other FAIL "${OTHER_REPO} is the second sandbox repository — the one the per-repository entry of the workflow_secrets allow-list does NOT list — and it is not refused ${REPO}'s own workflow secret:${bad:0:400} The service decides a call from the record of the repository the verified job account belongs to and from nothing else (G19: the call names one environment variable and no repository), so a repository whose record names another repository's container, or one of whose jobs is fed out of it, or which carries the variable at all, is a boundary that does not hold: remove the entry that admits it (workflow_secrets.<NAME>.allow_data_to in ${CONFIG_FILE}), run 'fugaro update' and this check again"
    return 0
  fi
  served=$(printf '%s\n' "$names" | sed -n "s/^workflow=[^|]*|$ENV_TWO|//p" | head -n 1)
  if [ -n "$served" ]; then
    served="it IS served ${ENV_TWO} (container ${served})"
  else
    served="it is served ${ENV_TWO} neither"
  fi
  fact other PASS "${OTHER_REPO} is refused ${REPO}'s per-repository workflow secret: its record (creds/workflowsecrets/${key}, read by the slug the installation derives for it) names no container for ${ENV_ONE} and none of the ${n} job(s) a run of it can land on carries ${ENV_ONE} at all, while the entry that admits the workspace means ${served} — so the two entries of the allow-list are read apart, per repository, which is the only thing the service reads a call by (G19, D1262)"
}

# step_run: one throwaway run of the repository under test, and its row. It
# leaves RUN_ROW, RUN_ERR and RUN_ID set for the rows that read the run and it
# returns non-zero (with RUN_ERR written) when no row could be read at all,
# which its caller turns into its own unmeasured row rather than a FAIL nothing
# earned.
step_run() {
  local task rid
  task=$SCRATCH/task.md
  rid=$RUN_ID
  RUN_ROW=""
  RUN_ERR=""
  task_write "$task" "$rid"
  if ! RUN_ROW=$(trap exit ERR; launch_into "$task" "$rid"); then
    RUN_ROW=""
    RUN_ERR=$(launch_err)
    return 1
  fi
  return 0
}

# step_execution: the container spec the run itself ran on, read off the
# execution its own row names. Everything this check reads about what a run HELD
# is read here and never off the job template: a template is what the NEXT run
# gets, and the run that finished ran on the spec it was created with.
step_execution() {
  local execpath bare
  EXEC_TEXT=""
  EXEC_NAME=""
  EXEC_ERR=""
  if [ -z "$RUN_ROW" ]; then
    EXEC_ERR="the run was not launched, so there is no execution of its to read"
    return 1
  fi
  execpath=$(field_of execution "$RUN_ROW")
  if [ -z "$execpath" ]; then
    EXEC_ERR="the row of the run $(field_of run_id "$RUN_ROW") names no execution, so the spec it ran on cannot be read: read 'fugaro runs show $(field_of run_id "$RUN_ROW") --repo ${REPO}'"
    return 1
  fi
  bare=${execpath##*/}
  EXEC_NAME=$bare
  if ! gcloud run jobs executions describe "$bare" --project="$P" --region="$L" --format=json >"$SCRATCH/execution-run.json" 2>"$SCRATCH/execution-run.err"; then
    EXEC_ERR="'gcloud run jobs executions describe ${bare} --project=${P} --region=${L}' exited non-zero and printed: $(last_lines "$SCRATCH/execution-run.err")"
    return 1
  fi
  EXEC_TEXT=$(reader job "$SCRATCH/execution-run.json" "$ENV_ONE,$ENV_TWO")
  return 0
}

# env_of DOC_TEXT ENV: what a job document's reading says about one variable —
# `secret|<container>` when it is fed out of a container, `value` when it carries
# a plain one, `absent` when it is not there at all.
env_of() { # env_of DOC_TEXT ENV
  printf '%s\n' "$1" | sed -n "s/^env=$2|//p" | head -n 1
}

# print_plan: what a real run would do, in order. Printed by --dry-run, which
# runs NOTHING: no gcloud, no fugaro and no curl is called, so this mode is safe
# on a machine with no credentials at all.
print_plan() {
  say "dry run: NOTHING below was run, and no tool was called at all — not gcloud, not fugaro, not curl. A real run first checks that this is the fugaro-dev installation, that this is your own session (a coding agent's is refused) and that fugaro version is not a development build, then reads the installation's Realtime Database URL out of the local config, then:"
  say "  [network] gcloud run jobs list --project=${P} --region=${L} --format=json  (the jobs a run of each repository can land on — its own, and the installation's shared job-shape jobs — and the 'fugaro_repo' label that cross-checks the slug below)"
  say "  [network, read only] fugaro project repos status --json --project fugaro  (the installation's own answer about its enrolment, which is where each repository's slug comes from; its exit status is NOT read — it is nonzero whenever a row blocking a launch fails, and the document is printed all the same)"
  say "  [network, read only] gcloud auth print-access-token, then GET ${RTDB:-<budget.rtdb_url>}/creds/workflowsecrets/<slug>.json for each repository — the slug being that repository's task slug ('<readable>-<16 hex>'), which the check reads from the command above and never spells out of the repository's name — the record 'fugaro update' writes; READ, never written, and this check narrows no record"
  say "  [local] the record's shape: version and workflows, per entry env and id, and no key this release does not model (a member that could hold a value is a FAIL, G18)"
  say "  [local] its containers: a project container of this installation ('fugaro-project-<installation>-<name>-<16 hex>', the installation here being ${INSTALL:-unread}) for ${ENV_ONE} and for ${ENV_TWO}, and never a repository's own container (D2313)"
  say "  [local] no job a run of ${REPO} can land on hands it ${ENV_ONE} or ${ENV_TWO} in any form: the mount goes with the class the service serves, and the address a run reaches the service at is a launch-time entry on the run's own execution, never on a job template, so it is not read here"
  say "  [network, write] fugaro run --repo ${REPO} --project fugaro --run-id <today>-0197 --title 'Check 194' --task-file <task> --json  (one throwaway run: it writes a line to CHK194.md, commits it and opens a pull request)"
  say "  [network, read only] fugaro runs ls --repo ${REPO} --no-cache --json  (its row, polled until terminal) and gcloud run jobs executions describe <the execution it names>  (the spec it ran on, which must hold neither variable)"
  say "  [network, read only] gcloud logging read 'resource.type=\"cloud_run_revision\" resource.labels.service_name=\"fugaro-credentials\" jsonPayload.run=\"<run id>\"'  (the credsvc: audit lines: purpose workflow-secret, naming BOTH containers the record names — the fetch itself)"
  say "  [local] the second repository, ${OTHER_REPO}: its record names no container for ${ENV_ONE} and no job a run of it can land on carries that variable — the per-repository entry of the allow-list does not list it (G19, D1262). This one is read and not launched: a run there would cost a commit and a pull request and add nothing the two documents do not already say"
  say "and its cleanup is nothing: this check creates no cloud resource and writes no record. The only thing it makes is the scratch directory, which its own EXIT trap removes."
}

main() {
  need_tools
  scratch_up
  write_reader
  trap on_error ERR
  guard_xtrace
  guard_agent_session
  guard_inputs

  # The dry run comes BEFORE the two guards that read the cloud (the
  # installation's own identity, and the access token the record is read with): a
  # plan that called `fugaro doctor` and minted a token would not be the thing
  # this mode claims to be — one you can run on a machine with no credentials.
  if [ -n "$DRY_RUN" ]; then
    print_plan
    fact dry-run PASS "the plan above was printed and NOTHING was called: no gcloud, no fugaro, no curl. The guards that read the cloud (the installation's own identity, and the access token) run only in a real run"
    return 0
  fi

  guard_project
  guard_config
  if ! AT=$(trap exit ERR; gcloud auth print-access-token 2>"$SCRATCH/at.err"); then
    stop "gcloud auth print-access-token failed, so the installation's Realtime Database could not be read: $(last_lines "$SCRATCH/at.err"). Sign in with 'gcloud auth login' and run this check again"
  fi
  run_194
}

# run_194: the rows, in order. The ones that need no run come first and they cost
# nothing; a record that could not be settled leaves the served row unmeasured
# rather than launching a run nothing would be read against.
run_194() {
  step_jobs
  step_slugs
  step_record
  step_nomounts
  step_other
  if [ "$RECORD_STOP" = yes ]; then
    unmeasured served "the record was not settled (see the record row), and this row reads the service's own lines against the containers that record names — nothing about its containers was read, so nothing is fetched and no run is launched"
    return 0
  fi
  if ! step_run; then
    unmeasured served "${RUN_ERR:-the run was not launched, so nothing is read of what the service served it}"
    return 0
  fi
  step_execution || true
  step_served
}

# The block's shape does not depend on how far the run got: the keys below are
# printed in this order whatever happened, one that was never reached reads
# `INFO — not reached`, and any other recorded key follows, in the order the run
# recorded it. That is what makes the block safe to diff between two runs.
BLOCK_KEYS=(fugaro-version project-region repos xtrace agent-session scratch slug
  record no-mounts served other restore scratch-removed)

print_block() { # print_block FACTS STATUS — always on the owner's own stdout
  local facts=$1 status=$2
  local key printed=""
  printf '\nCHECK 194 RESULT\n' >&3
  for key in "${BLOCK_KEYS[@]}"; do
    local line
    line=$(printf '%s\n' "$facts" | grep -m1 "^$key|" || true)
    if [ -n "$line" ]; then
      printf 'FACT %s: %s — %s\n' "$key" \
        "$(printf '%s' "$line" | cut -d'|' -f2)" \
        "$(printf '%s' "$line" | cut -d'|' -f3-)" >&3
    else
      printf 'FACT %s: INFO — not reached (the run stopped before this step)\n' "$key" >&3
    fi
    printed="$printed$key"$'\n'
  done
  printf '%s\n' "$facts" | while IFS='|' read -r key verdict detail; do
    [ -n "$key" ] || continue
    case $'\n'"$printed" in *$'\n'"$key"$'\n'*) continue ;; esac
    printf 'FACT %s: %s — %s\n' "$key" "$verdict" "$detail" >&3
  done
  printf 'CHECK 194 RESULT END (exit %s)\n' "$status" >&3
}

# on_signal: the ONE signal handler, armed for the whole run and never disarmed.
# This check deletes nothing, but the block that says what it read is printed
# from the EXIT trap, and a second Ctrl-C during the cleanup would kill this
# shell before it printed.
on_signal() {
  if [ "$CLEANUP_RUNNING" = yes ]; then
    owner "cleanup is running, do not press Ctrl-C again"
    return 0
  fi
  owner "interrupted"
  exit 130
}

# ---------------------------------------------------------------------- inputs
# Hard-coded, never `gcloud config get-value project`: a check that reads the
# project from the environment can be pointed at another installation by a stray
# config, and this one must never be.
P=fugaro-dev
L=us-east5
DRY_RUN_CLI=""
# The two sandbox repositories of this installation, and the defaults the check
# is run with when the owner names none: the one under test — whose workflow
# declares the two secrets — and the second one, which the per-repository
# allow-list entry does not list and the workspace entry does.
REPO=${CHECK194_REPO:-edgeappinc/fugarosandbox}
OTHER_REPO=${CHECK194_OTHER_REPO:-dimipaun/fugarosandbox}
ENV_ONE=${CHECK194_ENV_ONE:-DEPLOY_TOKEN}
ENV_TWO=${CHECK194_ENV_TWO:-PROJECT_TOKEN}
RUN_BASE=${CHECK194_RUN_ID:-$(date -u +%Y%m%d-%H%M%S)}
RUN_ID="${RUN_BASE}-0197"
RUN_SECONDS=${CHECK194_RUN_SECONDS:-2400}
POLL_SECONDS=${CHECK194_POLL_SECONDS:-20}
LOG_WAIT_SECONDS=${CHECK194_LOG_WAIT_SECONDS:-60}
LOG_POLL_SECONDS=${CHECK194_LOG_POLL_SECONDS:-5}
LOG_AGE=${CHECK194_LOG_AGE:-1h}
LOG_LIMIT=${CHECK194_LOG_LIMIT:-200}
KEEP_SCRATCH=${CHECK194_KEEP_SCRATCH:-}
JOBS_OK=no
JOBS_WHY="the installation's job list was not read"
# The two repositories' slugs, as `fugaro project repos status --json` answers
# them (step_slugs), and the reason one could not be read. The record of a
# repository is keyed by its slug and by nothing else, so a row that names one
# reads these and never spells a key out of a name.
SLUG=""
OTHER_SLUG=""
SLUG_WHY=""
OTHER_SLUG_WHY=""
# Set by step_record once the record itself could not be settled: the served row
# is that record's containers read against the service's own lines, so nothing is
# launched off a record nobody read.
RECORD_STOP=no
REC_KEY=""
REC_ID_ONE=""
REC_ID_TWO=""
RUN_ROW=""
RUN_ERR=""
EXEC_TEXT=""
EXEC_NAME=""
EXEC_ERR=""
# The local config, found the way the CLI finds it (localcfg.UserDir,
# internal/localcfg/platformdirs.go): an ABSOLUTE $XDG_CONFIG_HOME decides the
# directory, $HOME/.config is only the fallback, and a relative XDG value — which
# the spec calls invalid and the CLI ignores — is no reason to read a file the
# CLI would not. CHECK194_CONFIG overrides the whole answer. The rows that name
# this file name the same path the check read.
config_file() {
  local dir
  case "${XDG_CONFIG_HOME:-}" in
  /*) dir=$XDG_CONFIG_HOME ;;
  *) dir=${HOME:-${USERPROFILE:-}}/.config ;;
  esac
  printf '%s/fugaro/projects/fugaro.yaml' "$dir"
}
CONFIG_FILE=${CHECK194_CONFIG:-$(config_file)}
# The Realtime Database URL and the installation's own Fugaro project name, out
# of the installation's own local config (budget.rtdb_url and name): the one
# place a machine already set up for this installation names them, and a file
# this check only reads. The NAME is not the GCP project (the two are `fugaro`
# and `fugaro-dev` here) and it is the one that matters for the containers this
# check reads: an installation's project-wide secret containers are derived from
# it (gcp.ProjectSecretID takes lc.Name), so a pattern spelled out of the GCP
# project would refuse every container a real installation writes.
RTDB=""
INSTALL=""
if [ -f "$CONFIG_FILE" ]; then
  RTDB=$(sed -n 's/^[[:space:]]*rtdb_url:[[:space:]]*//p' "$CONFIG_FILE" 2>/dev/null | head -n 1 | tr -d '[:space:]"' | tr -d "\047" || true)
  INSTALL=$(sed -n 's/^[[:space:]]*name:[[:space:]]*//p' "$CONFIG_FILE" 2>/dev/null | head -n 1 | tr -d '[:space:]"' | tr -d "\047" || true)
fi

for arg in "$@"; do
  case "$arg" in
  --dry-run) DRY_RUN_CLI=1 ;;
  -h | --help)
    # The header comment and nothing else: the range ends on the first line of
    # the script itself, which is filtered out with it — a help that printed
    # `set -euo pipefail` under the usage would read as though that were part of it.
    sed -n '2,/^set -[Ee]euo/{/^#/p}' "${BASH_SOURCE[0]}" | sed 's/^# \{0,1\}//' >&3
    exit 0
    ;;
  *)
    say "unknown argument: $arg"
    exit 2
    ;;
  esac
done
DRY_RUN=${CHECK194_DRY_RUN:-$DRY_RUN_CLI}

trap finish EXIT
trap on_signal INT TERM HUP
main "$@"
