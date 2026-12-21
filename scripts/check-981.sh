#!/usr/bin/env bash
# Check 981 — one run identity is the whole boundary: what a run of one
# repository is served, and what repository-controlled code reaches inside the
# job it runs on.
#
# Plan task CK of docs/job-model/implementation-plan.md writes this check with
# Check 980. Where Check 980 settles the migration, this one settles the fence
# the job model is built on (implementation-plan items 2 and 5). Five claims,
# each read off the credentials service's own routes as a real run presents
# itself to them:
#
#   * **a run cannot read another repository's prefixes** — the storage route
#     (credsvc's StorageTokenPath) is asked as a run of one repository, and the
#     boundary it answers must be that repository's own four prefixes and no
#     other's (identitywire.StoragePrefixes). The token the answer carries is
#     then spent on the runs bucket for the OTHER repository's prefix, where
#     Cloud Storage — and not this service — is what has to refuse it (RS3);
#   * **a run cannot mint a token for another repository** — the git route
#     (credsvc's MintPath) is asked as a run of each repository in turn, with
#     the SAME caller account, and each answer must name the repository of the
#     IDENTITY that asked: the account proves "a Fugaro job called" and the
#     claim set decides the rest (F25, RS2a). A call that names a repository
#     has to be refused: the request has no such field at all;
#   * **a run cannot read a secret for another repository** — the
#     workflow-secrets route (credsvc's WorkflowSecretsPath) resolves the
#     repository, the workflow and the job from the run's own claim set, so a
#     call that names a repository is refused as a shape, and a name no record
#     of the run's own workflow holds is refused rather than looked up
#     anywhere else. No secret's value is read into this check's output;
#   * **no repository-controlled process reaches the job's token or the ticket**
#     (RS5, on RS0's spike) — a probe execution of the installation's own
#     profile job measures the mechanism the runner fences repository code
#     with: `unshare -Urnpf --mount-proc`, whose fresh network namespace cuts
#     the metadata server (the job's token) and whose PID namespace with its
#     own /proc hides the runner's process and the environment the run's
#     ticket is in (identitywire.TicketEnv). The probe stands a SENTINEL — a
#     fixed literal, never a credential — where a ticket would be, and reads
#     it, and the metadata server, twice: from a process of the container with
#     no isolation (the door such code would take, which must find both), and
#     from the same process inside those namespaces (where it must find
#     neither);
#   * **a ticket whose named job is not the policy's mapping is refused at
#     issue** (RS1) — the ticket route (identitywire.TicketPath) is asked, as a
#     launcher asks it, for the job this repository's own runs are placed on
#     and then for a job the policy does not map it to. The first is the
#     CONTROL: it shows the ask is well formed and the caller admitted, so that
#     what the second meets is the job name and nothing else. The second has to
#     be refused at ISSUE: nothing is written for a launch that names a job no
#     (profile, entry) of the published policy derives.
#
# Every fact below is READ and none is typed: the installation, its GCP project
# and its region out of the checkout's own `fugaro doctor --json`; the Fugaro
# project and the two repositories out of `fugaro project show --json`;
# the credentials service, its URL and the runs bucket out of Cloud Run; the
# profile jobs out of their own `fugaro_profile` label; the job this
# repository's runs are placed on out of the installation's own run history and
# cross-checked against those deployed jobs; the signer, the Firebase project
# and the restricted web API key out of the config in force; the workflow out
# of the checkout's fugaro.yaml. A premise that does not hold STOPS the check
# (exit 2) rather than measuring something else.
#
# What it creates, and what it takes back:
#   * TWO run identities. Each is the launcher's own path — a custom token
#     whose claims are internal/budget/token's, signed by the installation's
#     signer, traded at accounts:signInWithCustomToken with the restricted web
#     API key — and each creates a Firebase Auth user of the installation's
#     Firebase project, deleted again in the last step and named in the
#     `restore` row if the deletion did not answer;
#   * ONE installation token per repository the git route answers for. The same
#     call a run's bootstrap makes; it expires within the hour, nothing uses
#     it, and it is never printed;
#   * ONE execution of the profile job (**billable**). The probe replaces the
#     container's arguments, so no Fugaro run starts, no model call is made and
#     no secret is read by it; and
#   * at most ONE ticket record — the control's, for a run id this check invents
#     and no run claims. It expires, and it is named in the `ticket` row.
# It launches no run, writes no object, opens no pull request and changes no
# project state: the ONLY IAM binding it makes is the token-creator grant on the
# two accounts it has to speak as (below), and that binding is removed again in
# the last step and in the exit trap.
#
# Usage:      bash scripts/check-981.sh
#             bash scripts/check-981.sh --project <name> --repo <checkout> --job <profile job>
#             bash scripts/check-981.sh --no-probe
#             bash scripts/check-981.sh --dry-run
#             bash scripts/check-981.sh --help
# Needs:      bash, mktemp, python3, gcloud, curl and fugaro on PATH. Nothing is
#             installed and nothing is fetched. Every call goes to the
#             installation's own credentials service, its Cloud Run jobs and
#             Cloud Logging, its Firebase project, Cloud Storage and GitHub —
#             so the account you run it as needs, at least:
#               * read on the sandbox project's Cloud Run services, jobs and
#                 logs (roles/run.viewer, roles/logging.viewer);
#               * `roles/iam.serviceAccountTokenCreator` on the installation's
#                 token signer (`fugaro-token-signer@<fp>`) and on the
#                 profile-job account (the one account every profile job's runs
#                 claim from, identitywire.ProfileJobAccountID), which is what
#                 lets this check sign a claim set and speak as a run;
#               * a launch scope on the sandbox repository (R4), which is what
#                 the ticket route admits your own identity by.
#             The two token-creator grants are the whole of what it binds, and
#             it removes them again. A binding that is refused names the one
#             command that grants it, and the row says what was not measured.
# Where:      the sandbox installation ONLY, and never the owner's own `belong`
#             installation — refused by NAME, on the `--project` you pass and on
#             the name the checkout answers, before anything is read. A coding
#             agent's session is refused too, and so is `bash -x`: this check
#             mints run identities and git tokens on a real installation and
#             starts an execution on it.
# Costs:      wall clock (two Firebase exchanges, six route calls, one
#             execution of the profile job with the reads of its log, two git
#             tokens that expire within the hour) and no model call.
# Runs:       by YOU. No agent runs any step of it.
# Output:     progress on stderr, ONE block on stdout headed CHECK 981 RESULT.
#             Exit 0: every criterion that was measured held. 1: a measured
#             criterion did not hold. 2: the check stopped before it could
#             measure everything (a guard, a missing tool, a premise that does
#             not hold). 3: at least one row reads UNVERIFIED. ONLY an all-PASS
#             block is a PASS.
#
# A NOTE ON WHAT IS NEVER PRINTED: no token, no key, no secret value, no
# authorization header and no ticket. The two identity tokens, the git tokens
# and the storage token this check is answered with live in shell variables and
# reach curl through `--config -`, read from stdin, so no token is in an argv
# (which `ps` shows to every user of the machine) and none is written down. The
# one credential that touches the disk is a signed custom token, 0600 in the
# scratch directory, removed the moment it is read. Every fact printed is a
# NAME, a status or a count, and the block scans its own text for the token
# shapes it could have carried (an `eyJ`-headed JWT, a `ya29.` OAuth token, a
# `ghs_` installation token) and drops such a line rather than printing it.
#
# Knobs, each with a default so an unset shell runs it as written:
# CHECK981_REPO (or --repo), CHECK981_PROJECT (or --project), CHECK981_JOB (or
# --job), CHECK981_WORKFLOW, CHECK981_RUN, CHECK981_LOG_TRIES (48),
# CHECK981_LOG_POLL (5), CHECK981_NO_PROBE (or --no-probe), CHECK981_KEEP_SCRATCH
# and CHECK981_DRY_RUN.
set -euo pipefail

PROG=${0##*/}
say() { printf '%s: %s\n' "$PROG" "$*" >&2; }

# No xtrace, whatever the shell this was started from had: `bash -x` prints
# every variable each line assigns, which is the tokens this check mints. The
# trace's own file descriptor is dropped, so a trace redirected somewhere this
# script knows nothing about cannot be reopened.
XTRACE_AT_START=no
case "${-:-}" in *x*) XTRACE_AT_START=yes ;; esac
{ set +x; } 2>/dev/null
unset BASH_XTRACEFD 2>/dev/null || true

SCRATCH=""
SCRATCH_REMOVED=""
REACHED_END=no
ABORT=""
UIDS_CREATED=()
UIDS_LEFT=()
GRANTS_ADDED=()
GRANTS_HELD=()
GRANTS_LEFT=()
OPERATOR_MEMBER=""
FENCE_NOTE=""
FENCE_BAD=no
FENCE_NOANSWER=no

stop() {
  printf '%s: stopped: %s\n' "$PROG" "$1" >&2
  ABORT=$1
  exit 2
}

fact() { # fact KEY PASS|FAIL|UNVERIFIED "detail"
  [ -n "${FACTS:-}" ] || return 0
  printf '%s|%s|%s\n' "$1" "$2" "$3" >>"$FACTS"
}

one_line() { printf '%s' "$1" | tr '\n\r\t' '   ' | tr -s ' ' | sed 's/^ *//; s/ *$//' | cut -c1-500; }

need() {
  command -v "$1" >/dev/null 2>&1 ||
    stop "$1 is not on PATH, and this check is built on it: bash, mktemp, python3, gcloud, curl and fugaro are the whole list"
}

# field FILE KEY: the value of one `key=value` line, the empty string when the
# key is absent. field_of is the same out of a string the shell already holds.
field() { sed -n "s/^$2=//p" "$1" 2>/dev/null | head -n 1; }
field_of() { printf '%s\n' "$2" | sed -n "s/^$1=//p" | head -n 1; }

last_line() {
  [ -f "$1" ] && { grep -v '^[[:space:]]*$' "$1" 2>/dev/null | tail -n 1 | cut -c1-300 || true; }
}

# yaml_scalar FILE KEY: one nested scalar out of the installation's own config,
# by its key alone. The config is the document fugaro itself writes, and the
# restricted web API key never leaves the shell variable it is read into.
yaml_scalar() { sed -n "s/^ *$2: *//p" "$1" | tr -d "\"'" | head -1; }

# config_path INSTALLATION: the config file in force — FUGARO_CONFIG when it is
# set, else the project's own file under the config home (localcfg.ProjectPath's
# convention, and the two places fugaro itself looks).
config_path() {
  if [ -n "${FUGARO_CONFIG:-}" ]; then
    printf '%s' "$FUGARO_CONFIG"
    return 0
  fi
  local name=$1 base
  for base in "${XDG_CONFIG_HOME:-}" "$HOME/.config" "$HOME/Library/Application Support"; do
    [ -n "$base" ] || continue
    if [ -r "$base/fugaro/projects/$name.yaml" ]; then
      printf '%s' "$base/fugaro/projects/$name.yaml"
      return 0
    fi
  done
  return 1
}

guard_agent() {
  local marker found=""
  for marker in CLAUDECODE CLAUDE_CODE_ENTRYPOINT CLAUDE_CODE_REMOTE CURSOR_AGENT AI_AGENT; do
    if [ -n "$(eval "printf '%s' \"\${$marker:-}\"")" ]; then
      found="${found}${found:+, }$marker"
    fi
  done
  [ -z "$found" ] ||
    stop "this shell carries $found, so it is a coding agent's session, and no agent runs any step of Check 981: it mints run identities and git tokens on a real installation and starts an execution on it. Run it yourself: bash scripts/check-981.sh"
}

guard_xtrace() {
  [ "$XTRACE_AT_START" != yes ] ||
    stop "this shell is tracing (bash -x), and its trace would print the run identities and the git tokens this check mints. Run it without -x: bash scripts/check-981.sh"
}

# guard_installation NAME WHERE: the owner's own installation is refused by name,
# on every spelling the register knows. Check 981 mints run identities and git
# tokens and starts an execution, and none of that is ever the owner's own.
guard_installation() { # guard_installation <name> <where the name came from>
  local name=$1 where=$2
  case "$name" in
  *belong* | *edge-devel-dimi* | *edgeappinc*)
    stop "${where} names the owner's own installation ('$name'), and Check 981 is a sandbox check: it mints run identities and git tokens on it and starts an execution on it. Name the sandbox installation with --project, or run it from that installation's checkout"
    ;;
  esac
}

usage() {
  cat <<'USAGE'
Check 981 — one run identity is the whole boundary. Run by YOU, from the sandbox
installation's checkout.

Usage:
  bash scripts/check-981.sh [--project <name>] [--repo <checkout>] [--job <job>] [--no-probe]
  bash scripts/check-981.sh --help

It mints two run identities (one of the sandbox repository, one of another
repository the installation has state for), presents each to the credentials
service's own routes exactly as a run does, starts ONE probe execution of the
installation's profile job, and reads every answer:

  PASS (exit 0)        every criterion passed
  FAIL (exit 1)        a criterion was measured and failed
  INCOMPLETE (exit 2)  the run stopped before it could measure everything
  INCOMPLETE (exit 3)  at least one row reads UNVERIFIED

It asks you nothing and never waits on input: every flag has a default.

  --project <name>   the installation's name (default: the one the checkout's own
                     `fugaro doctor --json` answers). The owner's own
                     installation is refused by name.
  --repo <checkout>  the checkout whose fugaro.yaml names the workflow (default:
                     the working directory)
  --job <name>       the profile job the run identities claim and the probe runs
                     on (default: the job the installation's own most recent
                     job-model run of this repository was placed on)
  --no-probe         start no probe execution: the isolation row reads UNVERIFIED
  --dry-run          print the plan and call nothing
USAGE
}

REPO=${CHECK981_REPO:-$PWD}
NAME=${CHECK981_PROJECT:-}
JOB=${CHECK981_JOB:-}
WORKFLOW_NAME=${CHECK981_WORKFLOW:-}
RUN=${CHECK981_RUN:-}
DRY_RUN=no
NO_PROBE=no
LOG_TRIES=${CHECK981_LOG_TRIES:-48}
LOG_POLL=${CHECK981_LOG_POLL:-5}
KEEP_SCRATCH=${CHECK981_KEEP_SCRATCH:-}
[ "${CHECK981_DRY_RUN:-}" = "1" ] && DRY_RUN=yes
[ "${CHECK981_NO_PROBE:-}" = "1" ] && NO_PROBE=yes

while [ $# -gt 0 ]; do
  case "$1" in
  --help | -h)
    usage
    exit 0
    ;;
  --project)
    [ $# -ge 2 ] || stop "--project needs the installation's name"
    NAME=$2
    shift 2
    ;;
  --repo)
    [ $# -ge 2 ] || stop "--repo needs the path of a checkout"
    REPO=$2
    shift 2
    ;;
  --job)
    [ $# -ge 2 ] || stop "--job needs the name of a profile job"
    JOB=$2
    shift 2
    ;;
  --no-probe)
    NO_PROBE=yes
    shift
    ;;
  --dry-run)
    DRY_RUN=yes
    shift
    ;;
  -*)
    stop "unknown argument $1 (usage: check-981.sh [--project <name>] [--repo <checkout>] [--job <job>], --no-probe, --help or --dry-run)"
    ;;
  *)
    stop "unexpected argument $1: this check takes no positional argument — the installation is the one the checkout names, and --project names it when it does not"
    ;;
  esac
done

guard_xtrace
guard_agent

if [ "$DRY_RUN" = yes ]; then
  cat <<PLAN
Check 981 plan — nothing is called: no gcloud, no curl, no fugaro.

  checkout: ${REPO}
  project:  ${NAME:-<the installation fugaro doctor --json answers in this checkout>}
  job:      ${JOB:-<the job the newest job-model run of this repository was placed on>}
  probe:    $(if [ "$NO_PROBE" = yes ]; then printf 'no probe execution'; else printf 'ONE probe execution of the profile job (no model call, no run)'; fi)

What it would do, in order:

  premise    fugaro doctor --json; fugaro project show --json; the config in force; the checkout's
             fugaro.yaml; gcloud run services list and describe (the credentials service, its URL and
             the runs bucket its container names); gcloud run jobs list and describe (the profile jobs
             by their own fugaro_profile label, the account one runs as and its GitHub App ID); fugaro
             runs ls --json (the job this repository's runs are placed on). Everything is READ.
  caller     binds roles/iam.serviceAccountTokenCreator for you on the profile-job account (to speak as a
             run) and on the signer (to sign the claim set), leaves a binding you already hold alone,
             and removes the ones it added at the end; then reads the two Google ID tokens, both with
             the credentials service's own URL as their audience.
  storage    POST <service>/v1/storage/token                 as a run of the sandbox repository
             -> the boundary must be that repository's own four prefixes and no other's; the token it
             carries is then spent on the runs bucket for the OTHER repository's prefix, where Cloud
             Storage has to refuse it.
  mint       POST <service>/v1/github/installation-token      as a run of each repository in turn, with
             the same caller, and once with a body that names a repository
             -> each answer must name the repository of the IDENTITY that asked, and the body that
             names one must be refused.
  secrets    POST <service>/v1/workflow-secrets              as a run of the sandbox repository, with a
             name no record of this workflow holds and with a body that names a repository
             -> both must be refused, and no value is printed.
  isolation  ONE execution of the profile job: curl -X POST .../jobs/<JOB>:run with
             overrides.containerOverrides[0].args = [/bin/bash, -c, <probe>] and env carrying a
             sentinel in FUGARO_IDENTITY_TICKET, then the probe's own lines read back out of Cloud
             Logging by the execution's name. The probe reads the sentinel and the metadata server
             with no isolation and again inside "unshare -Urnpf --mount-proc".
  ticket     POST <service>/v1/identity/ticket with your own ID token, twice: the mapping's job first
             (the control), then a job the policy does not map this repository to
             -> the second must be refused at issue, and the control shows the refusal is the job
             name's; ONE ticket record is written for the control's run id, which no run claims.
  restore    the two Firebase Auth users the exchanges created are deleted, the two IAM bindings this
             check added are removed, and the scratch directory is deleted.

Costs: wall clock only — two Firebase exchanges, six route calls, one execution of the profile job and
the reads of its log, two git tokens that expire within the hour, and no model call.
PLAN
  exit 0
fi

need bash
need mktemp
need python3
need gcloud
need curl
need fugaro

guard_seconds() { # guard_seconds <name> <value>
  case "$2" in
  '' | *[!0-9]*) stop "$1 needs a number of seconds and was given '$2'" ;;
  esac
  [ "$2" -gt 0 ] || stop "$1 needs a number of seconds greater than zero and was given '$2'"
}
guard_seconds CHECK981_LOG_TRIES "$LOG_TRIES"
guard_seconds CHECK981_LOG_POLL "$LOG_POLL"

[ -d "$REPO" ] || stop "--repo ${REPO} is not a directory: this check reads the workflow out of a checkout"
[ -f "$REPO/fugaro.yaml" ] ||
  stop "${REPO} holds no fugaro.yaml, so it is not a Fugaro checkout: run this check from the sandbox repository's checkout (--repo names another)"

[ -z "$NAME" ] || guard_installation "$NAME" "--project"
if [ -n "$JOB" ]; then
  case "$JOB" in
  *belong*) stop "--job ${JOB} names the owner's own installation: Check 981 is a sandbox check and never runs a belong job" ;;
  esac
fi

SCRATCH=$(mktemp -d "${TMPDIR:-/tmp}/chk981.XXXXXXXX") || stop "cannot make a scratch directory"
chmod 700 "$SCRATCH"
FACTS="$SCRATCH/facts"
: >"$FACTS"
MARKER="$SCRATCH/.chk981-mine"
: >"$MARKER"

cleanup() {
  [ -n "$SCRATCH" ] || return 0
  [ -f "$MARKER" ] || { say "refusing to remove $SCRATCH: it carries no marker from this check"; return 0; }
  if [ -n "$KEEP_SCRATCH" ]; then
    SCRATCH_REMOVED=kept
    say "keeping $SCRATCH (CHECK981_KEEP_SCRATCH is set)"
    return 0
  fi
  rm -rf "$SCRATCH" 2>/dev/null || true
  [ -e "$SCRATCH" ] || SCRATCH_REMOVED=yes
}

verdict() { # verdict <facts>
  if printf '%s\n' "$1" | grep -q '^aborted|'; then
    printf 'INCOMPLETE'
  elif printf '%s\n' "$1" | grep -q '|FAIL|'; then
    printf 'FAIL'
  elif printf '%s\n' "$1" | grep -q '|UNVERIFIED|'; then
    printf 'INCOMPLETE'
  else
    printf 'PASS'
  fi
}

# secret_shaped TEXT: a line carrying a token's own prefix — a Google OAuth
# token (`ya29.`), a GitHub installation token (`ghs_`) or a JWT (`eyJ…`). A
# block line that carries one is dropped and the run is a FAIL rather than a
# paste somebody would have to redact.
SECRET_SCAN=no
secret_shaped() { printf '%s' "$1" | grep -q -E 'ya29\.|ghs_|eyJ[A-Za-z0-9_-]{8,}\.'; }

print_block() { # print_block <facts> <status>
  local facts=$1 status=$2 kept="" line
  printf '\nCHECK 981 RESULT\n'
  while IFS= read -r line; do
    [ -n "$line" ] || continue
    if secret_shaped "$line"; then
      SECRET_SCAN=yes
      continue
    fi
    kept="${kept}${kept:+
}${line}"
  done <<<"$facts"
  if [ "$SECRET_SCAN" = yes ]; then
    kept="${kept}
secret-scan|FAIL|a line of this block carried a token's own prefix (ya29., ghs_ or eyJ) and was DROPPED rather than printed: something put a credential into a fact, and this check's own rule is that no token reaches a line"
  fi
  printf '%s\n' "$kept" | while IFS='|' read -r key state detail; do
    [ -n "$key" ] || continue
    printf '  %-10s %-11s %s\n' "$key" "$state" "$detail"
  done
  printf 'CHECK 981 RESULT: %s (exit %s)\n' "$(verdict "$kept")" "$status"
}

# restore_fact is the last row: the two users this check's exchanges created, the
# IAM bindings it added, and the scratch directory.
restore_fact() {
  local dir users grants
  if [ -z "$SCRATCH" ]; then
    dir="nothing was created: the run stopped before it made a scratch directory"
  elif [ "$SCRATCH_REMOVED" = yes ]; then
    dir="this check's own scratch directory is gone"
  elif [ "$SCRATCH_REMOVED" = kept ]; then
    dir="this check's own scratch directory was KEPT on request (CHECK981_KEEP_SCRATCH is set), at ${SCRATCH}: it holds at most one 0600 signed custom token, and it is yours to remove"
  else
    dir="this check's own scratch directory is STILL THERE, at ${SCRATCH} — remove it yourself"
  fi
  if [ "${#UIDS_CREATED[@]}" -eq 0 ]; then
    users="no run identity was minted, so no Firebase Auth user of this check's was created"
  elif [ "${#UIDS_LEFT[@]}" -eq 0 ]; then
    users="the ${#UIDS_CREATED[@]} Firebase Auth user(s) this check's exchanges created were deleted"
  else
    users="the Firebase Auth user(s) ${UIDS_LEFT[*]} could NOT be deleted: they are this check's own, a run identity reaches nothing on its own, and one call each removes them — POST https://identitytoolkit.googleapis.com/v1/projects/<firebase project>/accounts:delete with an access token and {\"localId\":\"<uid>\"}"
  fi
  if [ "${#GRANTS_ADDED[@]}" -eq 0 ]; then
    grants="no IAM binding was added by this check (${#GRANTS_HELD[@]} it needed were already held)"
  elif [ "${#GRANTS_LEFT[@]}" -eq 0 ]; then
    grants="the ${#GRANTS_ADDED[@]} token-creator binding(s) this check added were removed again (${GRANTS_ADDED[*]})"
  else
    grants="a token-creator binding this check added could NOT be removed: it is on ${GRANTS_ADDED[*]} for ${OPERATOR_MEMBER}, and one call removes it — gcloud iam service-accounts remove-iam-policy-binding <account> --member=${OPERATOR_MEMBER} --role=roles/iam.serviceAccountTokenCreator"
  fi
  printf 'restore|%s|%s; %s; %s; no run was launched, no object was written and no project state was changed' \
    "$([ "${#UIDS_LEFT[@]}" -eq 0 ] && printf PASS || printf FAIL)" "$dir" "$users" "$grants"
}

finish() {
  local status=$?
  trap - EXIT
  local facts
  facts=$(cat "$FACTS" 2>/dev/null || true)
  # The users and the bindings are taken back BEFORE the scratch directory that
  # holds the credentials they name is removed, and in THIS shell: the two
  # removals record what they managed to do, and the restore row names what is
  # left.
  delete_uids
  revoke_grants
  cleanup
  if [ -n "$ABORT" ] && ! printf '%s\n' "$facts" | grep -q '^aborted|'; then
    facts="${facts}"$'\n'"aborted|FAIL|$ABORT"
  fi
  if [ "$REACHED_END" = no ] && ! printf '%s\n' "$facts" | grep -q '^aborted|'; then
    facts="${facts}"$'\n'"aborted|FAIL|the run ended before its last step (exit ${status}): the rows it did not reach were NOT measured, which is this script ending on an error rather than an answer about the boundary"
    case "$status" in 0|1) status=2 ;; esac
  fi
  facts="${facts}"$'\n'"$(restore_fact)"
  if [ "$REACHED_END" = yes ] && [ "$status" -eq 0 ]; then
    case "$(verdict "$facts")" in
    PASS) status=0 ;;
    FAIL) status=1 ;;
    *) status=3 ;;
    esac
  fi
  print_block "$facts" "$status"
  exit "$status"
}
trap finish EXIT

# --------------------------------------------------------------- the requests

# run_capture OUTFILE CMD...: runs a read, keeps its stdout in OUTFILE and shows
# its stderr without parsing it — that is where gcloud and fugaro put progress,
# and a warning on it is not a failed read. The exit status is the command's.
run_capture() {
  local out=$1 st=0
  shift
  "$@" >"$out" 2>"$SCRATCH/cmd.err" || st=$?
  if [ "$st" -ne 0 ]; then
    sed -n '1,4p' "$SCRATCH/cmd.err" >&2 || true
    return "$st"
  fi
}

reader() { python3 "$SCRATCH/read.py" "$@"; }

# in_repo CMD...: runs CMD inside --repo's checkout, so a fugaro call answers for
# that checkout's project and not for whatever the caller's directory belongs to.
in_repo() { (cd "$REPO" && "$@"); }

ANSWER=""
STATUS=""

# call_service PATH BODYFILE [RUNTOK]: one POST to the credentials service.
# CALLER_TOK is the caller's Google ID token, RUNTOK the run identity, and both
# reach curl through `--config -` read from stdin, so neither is ever in an argv.
# BODYFILE may be empty, which sends no body at all (the storage route reads
# none). The answer is in ANSWER and the HTTP status in STATUS.
call_service() {
  local path=$1 body=$2 runtok=${3:-} out cfg
  # printf -v keeps each line's newline: $(...) strips it, which glued every
  # appended line onto the one before and curl never sent the run identity.
  printf -v cfg 'url = "%s"\nheader = "Authorization: Bearer %s"\nheader = "Content-Type: application/json"\n' \
    "$SVCURL$path" "$CALLER_TOK"
  if [ -n "$runtok" ]; then
    printf -v cfg '%sheader = "X-Fugaro-Run-Identity: %s"\nheader = "X-Fugaro-Run-Job: %s"\n' "$cfg" "$runtok" "$JOB"
  fi
  # A person's token is sent twice, as the launcher does (launch_identity.go):
  # Cloud Run's front end rewrites Authorization for a user's ID token, and the
  # service reads it from X-Fugaro-Person-Identity (credsvc.HeaderPersonIdentity).
  if [ -n "$PERSON_TOK" ] && [ "$CALLER_TOK" = "$PERSON_TOK" ]; then
    printf -v cfg '%sheader = "X-Fugaro-Person-Identity: %s"\n' "$cfg" "$PERSON_TOK"
  fi
  if [ -n "$body" ]; then
    printf -v cfg '%sdata = "@%s"\n' "$cfg" "$body"
  else
    cfg="${cfg}"$'data = ""\n'
  fi
  out=$(printf '%s\n' "$cfg" | curl -sS --config - -w '\n%{http_code}' -X POST 2>"$SCRATCH/curl.err") || {
    say "the call to $SVCURL$path did not get an answer from the service"
    sed -n '1,2p' "$SCRATCH/curl.err" >&2 || true
    return 1
  }
  STATUS=${out##*$'\n'}
  ANSWER=${out%$'\n'*}
}

# refusal_answer: the refusal's own error and message, which is the closed
# vocabulary of internal/credsvc (request_refused, identity_refused,
# caller_not_admitted, no_launch_scope, state_unavailable, …).
refusal_code() { printf '%s' "$ANSWER" | reader refusal 2>/dev/null | sed -n 's/^error=//p' | head -1; }
refusal_message() { printf '%s' "$ANSWER" | reader refusal 2>/dev/null | sed -n 's/^message=//p' | head -1; }
refusal_detail() { printf '%s — %s' "$(refusal_code)" "$(one_line "$(refusal_message)")"; }

# ---------------------------------------------------------------- the reader

write_reader() {
  cat >"$SCRATCH/read.py" <<'PY'
import datetime
import hashlib
import json
import re
import sys


def load(path=None):
    try:
        return json.load(open(path or sys.argv[2], encoding="utf-8"))
    except Exception:
        return None


def stdin_doc():
    try:
        return json.loads(sys.stdin.read())
    except Exception:
        return None


def kv(key, value):
    print("%s=%s" % (key, str(value).replace("\n", " ")))


what = sys.argv[1]

if what == "doctor":
    doc = load()
    if not isinstance(doc, dict):
        sys.exit(1)
    project = doc.get("project") if isinstance(doc.get("project"), dict) else {}
    checkout = doc.get("fugaro_yaml") if isinstance(doc.get("fugaro_yaml"), dict) else {}
    kv("name", project.get("name") or "")
    kv("gcp", project.get("gcp_project") or "")
    kv("region", project.get("region") or "")
    kv("yaml_path", checkout.get("path") or "")
    kv("yaml_valid", "true" if checkout.get("valid") else "false")
    kv("error", doc.get("error") or "")
    if not project.get("name"):
        for check in doc.get("checks") or []:
            if isinstance(check, dict) and check.get("problem"):
                kv("problem", "%s: %s" % (check.get("name") or "", check.get("problem")))
                break
elif what == "workflow":
    # The workflow keys of the checkout's own fugaro.yaml: a repository with one
    # workflow needs no flag, and two are a question this check refuses to answer
    # by picking one (CHECK981_WORKFLOW names it).
    text = open(sys.argv[2], encoding="utf-8", errors="replace").read()
    m = re.search(r"(?m)^workflows:[ \t]*\n((?:[^\n]*\n)*?)(?=^[^\s#]|\Z)", text)
    names = []
    indent = ""
    if m:
        for line in m.group(1).splitlines():
            mm = re.match(r"^([ \t]+)([A-Za-z0-9_.-]+):", line)
            if mm and (not names or mm.group(1) == indent):
                indent = mm.group(1)
                names.append(mm.group(2))
    kv("count", len(names))
    for name in names:
        print("workflow=%s" % name)
elif what == "enrolled":
    # The installation's enrolment: the Fugaro project, and the repositories its
    # allow-list names one by one (a pattern names no single repository). The
    # slug is task.Slug's: the canonical path made readable, then 16 hex of
    # sha256(provider NUL canonical path). The sandbox is the one named after
    # the checkout's own directory, else the only repository there is — never a
    # pick among several.
    doc = load()
    if not isinstance(doc, dict):
        sys.exit(1)
    want = sys.argv[3] if len(sys.argv) > 3 else ""
    rows, seen = [], set()
    for entry in doc.get("allow_repos") or []:
        m = re.match(r"^([a-z][a-z0-9-]*)/([A-Za-z0-9._-]+(?:/[A-Za-z0-9._-]+)+)$", str(entry))
        if not m:
            continue
        provider, path = m.group(1), m.group(2)
        c = path.translate(str.maketrans("ABCDEFGHIJKLMNOPQRSTUVWXYZ", "abcdefghijklmnopqrstuvwxyz"))
        if c.endswith(".git"):
            c = c[:-4]
        if any(seg in (".", "..") for seg in c.split("/")) or (provider, c) in seen:
            continue
        seen.add((provider, c))
        readable = re.sub(r"[^a-z0-9]+", "-", c).strip("-")[:46].rstrip("-") or "repo"
        digest = hashlib.sha256((provider + "\x00" + c).encode()).hexdigest()[:16]
        rows.append({"repo": provider + "/" + c, "slug": readable + "-" + digest})
    kv("project", doc.get("project") or "")
    kv("repos", len(rows))
    for row in rows:
        print("candidate=%s" % row["repo"])
    if want:
        mine = [r for r in rows if r["repo"].split("/")[-1] == want.lower()]
        if not mine:
            sys.exit(2)
    elif len(rows) == 1:
        mine = rows[:1]
    else:
        sys.exit(3)
    kv("repo", mine[0]["repo"])
    kv("slug", mine[0]["slug"])
    for row in rows:
        if row["slug"] != mine[0]["slug"]:
            kv("other_repo", row["repo"])
            kv("other_slug", row["slug"])
            break
elif what == "runs":
    # The job this repository's runs are placed on, read from the installation's
    # own run history: the NEWEST run of this repository whose launch names a job
    # of the job model's family (fugaro-p-…), which is the launcher's own word
    # for where it put the run. Cross-checked by the caller against the profile
    # jobs the project really deploys.
    doc = load()
    if not isinstance(doc, dict):
        sys.exit(1)
    want = sys.argv[3] if len(sys.argv) > 3 else ""
    job, slug, canonical, seen = "", "", "", 0
    for row in doc.get("runs") or []:
        if not isinstance(row, dict):
            continue
        run = str(row.get("run") or "")
        repo = str(row.get("repo") or "")
        if "/" not in run or (want and repo.split("/")[-1] != want):
            continue
        seen += 1
        if not slug:
            slug, canonical = run.split("/", 1)[0], repo
        parts = str(row.get("execution") or "").split("/")
        name = parts[5] if len(parts) >= 6 and parts[4] == "jobs" else ""
        if not job and name.startswith("fugaro-p-"):
            job = name
    kv("runs", seen)
    kv("slug", slug)
    kv("repo", canonical)
    kv("job", job)
elif what == "jobs":
    # The installation's profile jobs, by their own label (gcp.LabelProfile): the
    # family the job model deploys. The count is printed as its own key so the
    # caller can tell "none deployed" from "several".
    doc = load()
    if not isinstance(doc, list):
        sys.exit(1)
    found = []
    for job in doc:
        if not isinstance(job, dict):
            continue
        meta = job.get("metadata") or {}
        labels = meta.get("labels") or {}
        if labels.get("fugaro_profile"):
            found.append((meta.get("name") or "", labels.get("fugaro_profile")))
    kv("count", len(found))
    for name, profile in sorted(found):
        print("job=%s profile=%s" % (name, profile))
elif what == "job":
    doc = load()
    if not isinstance(doc, dict):
        sys.exit(1)
    meta = doc.get("metadata") or {}
    labels = meta.get("labels") or {}
    spec = ((doc.get("spec") or {}).get("template") or {}).get("spec") or {}
    # A Cloud Run job nests its execution template one level below a service's.
    spec = (spec.get("template") or {}).get("spec") or {}
    container = (spec.get("containers") or [{}])[0]
    env = {e.get("name"): (e.get("value") or "") for e in container.get("env") or []
           if isinstance(e, dict) and e.get("name")}
    kv("name", meta.get("name") or "")
    kv("sa", spec.get("serviceAccountName") or "")
    kv("appid", env.get("FUGARO_GITHUB_APP_ID", ""))
    kv("profile", labels.get("fugaro_profile") or "")
elif what == "service":
    doc = load()
    if not isinstance(doc, dict):
        sys.exit(1)
    meta = doc.get("metadata") or {}
    spec = ((doc.get("spec") or {}).get("template") or {}).get("spec") or {}
    container = (spec.get("containers") or [{}])[0]
    env = {e.get("name"): (e.get("value") or "") for e in container.get("env") or []
           if isinstance(e, dict) and e.get("name")}
    kv("name", meta.get("name") or "")
    kv("url", (doc.get("status") or {}).get("url") or "")
    kv("bucket", env.get("FUGARO_RUNS_BUCKET", ""))
    kv("fproj", env.get("FUGARO_PROJECT", ""))
elif what == "services":
    doc = load()
    if not isinstance(doc, list):
        sys.exit(1)
    names = sorted((s.get("metadata") or {}).get("name") or "" for s in doc if isinstance(s, dict))
    names = [n for n in names if n]
    kv("count", len(names))
    for name in names:
        print("service=%s" % name)
elif what == "uid":
    print("r~%s~%s" % (sys.argv[2], sys.argv[3]))
elif what == "claims":
    # The custom token the launcher signs: internal/budget/token's claim set, with
    # the run-scope claims beside it (the wire's own constants: fs, fr, fx, fp,
    # rb, and fb, fw, fpu, fpj, frp). A claim the run does not have is not written.
    signer, slug, run, now, fproj, branch, workflow, purpose, pjob, out, canonical = sys.argv[2:13]
    now = int(now)
    claims = {"fs": slug, "fr": run, "fx": (now + 3600) * 1000, "fp": fproj, "rb": signer}
    for key, value in (("fb", branch), ("fw", workflow), ("fpu", purpose), ("fpj", pjob), ("frp", canonical)):
        if value:
            claims[key] = value
    json.dump({"iss": signer, "sub": signer,
               "aud": "https://identitytoolkit.googleapis.com/google.identity.identitytoolkit.v1.IdentityToolkit",
               "iat": now, "exp": now + 600, "uid": "r~%s~%s" % (slug, run),
               "claims": claims}, open(out, "w", encoding="utf-8"))
elif what == "identity":
    doc = stdin_doc()
    tok = (doc or {}).get("idToken") or ""
    if not tok:
        sys.stderr.write(((doc or {}).get("error") or {}).get("message")
                         or "the exchange answered no ID token")
        sys.exit(1)
    print(tok)
elif what == "storage":
    doc = stdin_doc()
    if not isinstance(doc, dict):
        sys.exit(1)
    tok = doc.get("token") or ""
    kv("token_present", "yes" if tok else "no")
    kv("expires", doc.get("expires_at") or "")
    for prefix in doc.get("prefixes") or []:
        print("prefix=%s" % prefix)
    if len(sys.argv) > 2 and sys.argv[2] == "--token":
        print("token=%s" % tok)
elif what == "mint":
    doc = stdin_doc()
    if not isinstance(doc, dict):
        sys.exit(1)
    tok = doc.get("token") or ""
    expires = doc.get("expires_at") or ""
    kv("token_present", "yes" if tok else "no")
    kv("repository", doc.get("repository") or "")
    kv("expires", expires)
    inside = "unknown"
    if expires:
        try:
            when = datetime.datetime.strptime(expires, "%Y-%m-%dT%H:%M:%SZ").replace(
                tzinfo=datetime.timezone.utc)
            delta = (when - datetime.datetime.now(datetime.timezone.utc)).total_seconds()
            inside = "yes" if 0 < delta <= 3600 else "no"
        except ValueError:
            inside = "unreadable"
    kv("in_hour", inside)
elif what == "secrets":
    doc = stdin_doc()
    if not isinstance(doc, dict):
        sys.exit(1)
    present = "no"
    for key in ("value", "secret", "env_value"):
        if doc.get(key):
            present = "yes"
    kv("value_present", present)
elif what == "refusal":
    doc = stdin_doc()
    kv("error", (doc or {}).get("error") or "")
    kv("message", (doc or {}).get("message") or "")
elif what == "mintbody":
    # No App ID is what a profile job's run sends: the service resolves its own
    # per-repository ID for the identity's repository (FUGARO_GITHUB_APP_IDS).
    body = {"app_id": sys.argv[2]} if sys.argv[2] else {}
    if len(sys.argv) > 3 and sys.argv[3]:
        # A field this contract does not have (credsvc.MintRequest carries the
        # App ID alone): a body naming a repository is the shape the strict
        # decoder has to refuse.
        body["repository"] = sys.argv[3]
    print(json.dumps(body))
elif what == "secretsbody":
    body = {}
    if sys.argv[2]:
        body["env"] = sys.argv[2]
    if len(sys.argv) > 3 and sys.argv[3]:
        # As above: credsvc.WorkflowSecretsRequest has no repository, workflow or
        # run field at all.
        body["repo"] = sys.argv[3]
    print(json.dumps(body))
elif what == "ticketbody":
    slug, run, account, job, workflow, branch, seconds, repo = sys.argv[2:10]
    print(json.dumps({"slug": slug, "run": run, "repo": repo, "account": account, "launcher": "check981",
                      "branch": branch, "max_runtime_seconds": int(seconds),
                      "workflow": workflow, "purpose": "code", "profile_job": job}))
elif what == "operation":
    # The launch's own answer: the execution's name, or the operation's own name
    # while the metadata does not carry one yet.
    doc = load()
    if not isinstance(doc, dict):
        sys.exit(1)
    kv("name", (doc.get("metadata") or {}).get("name") or "")
    kv("operation", doc.get("name") or "")
elif what == "probe":
    # The probe's own block, taken only WHOLE: from the line that opens it (which
    # carries this execution's own name) to the line that closes it and announces
    # how many readings the block holds. Cloud Logging ingests a container's
    # lines one at a time, so a block read while it is half there would judge a
    # probe that has not finished printing.
    doc = load()
    want = sys.argv[3] if len(sys.argv) > 3 else ""
    lines = []
    if isinstance(doc, list):
        for entry in doc:
            if not isinstance(entry, dict):
                continue
            text = entry.get("textPayload") or (entry.get("jsonPayload") or {}).get("message") or ""
            if text:
                lines.append(str(text))
    opened, end = False, ""
    for line in lines:
        line = line.strip()
        if not opened:
            if line.startswith("CHK981 begin"):
                fields = dict(p.split("=", 1) for p in line.split() if "=" in p)
                if not want or fields.get("exec") == want:
                    opened = True
            continue
        if line.startswith("chk981 "):
            key, _, value = line[7:].partition("=")
            kv(key.strip(), value.strip())
        if line.startswith("CHK981 end="):
            end = line.split("end=", 1)[1].strip()
            break
    kv("opened", "yes" if opened else "no")
    kv("end", end)
else:
    sys.stderr.write("read.py: unknown query %s\n" % what)
    sys.exit(2)
PY
  chmod 700 "$SCRATCH/read.py"
}

# ------------------------------------------------------------------ the steps

# identity VARNAME SLUG RUNID: mints a run identity and exchanges it for a live
# Firebase ID token, setting VARNAME in THIS shell and printing nothing. It is the
# launcher's own path: a custom token whose claims are internal/budget/token's,
# signed by the installation's signer, traded at accounts:signInWithCustomToken
# with the restricted web API key. The signed token is the one credential that
# touches the disk, 0600, removed the moment it is read; the answer is a variable.
identity() { # identity <varname> <slug> <run id> <provider/owner/name>
  local outvar=$1 slug=$2 runid=$3 canonical=$4 now jwt resp tok uid
  now=$(date -u +%s)
  reader claims "$SIGNER" "$slug" "$runid" "$now" "$FPROJ" "$BRANCH" "$WORKFLOW_NAME" code "$JOB" \
    "$SCRATCH/claims.json" "$canonical" ||
    { say "the custom token's claims could not be written"; return 1; }
  iam_retry "$SCRATCH/sign.err" gcloud iam service-accounts sign-jwt --iam-account="$SIGNER" --project="$FB" \
    "$SCRATCH/claims.json" "$SCRATCH/custom.jwt" >/dev/null || {
    say "the signer $SIGNER would not sign, so no run identity could be minted"
    sed -n '1,3p' "$SCRATCH/sign.err" >&2 || true
    return 1
  }
  chmod 600 "$SCRATCH/custom.jwt" 2>/dev/null || true
  jwt=$(cat "$SCRATCH/custom.jwt")
  rm -f "$SCRATCH/custom.jwt" "$SCRATCH/claims.json"
  # Recorded BEFORE the exchange is attempted: the exchange is what CREATES the
  # Firebase Auth user, so a POST that reached Identity Toolkit and whose answer
  # was lost is a run that made a user and heard nothing back — a uid recorded
  # only once an ID token came back would leave that user out of the cleanup.
  uid=$(reader uid "$slug" "$runid")
  UIDS_CREATED+=("$uid")
  resp=$(printf 'url = "%s"\nheader = "Content-Type: application/json"\ndata = "{\\"token\\":\\"%s\\",\\"returnSecureToken\\":true}"\n' \
    "https://identitytoolkit.googleapis.com/v1/accounts:signInWithCustomToken?key=$FIREKEY" "$jwt" |
    curl -sS --config - 2>"$SCRATCH/exchange.err") || {
    say "the exchange of the run identity did not get an answer from Identity Toolkit"
    sed -n '1,3p' "$SCRATCH/exchange.err" >&2 || true
    return 1
  }
  jwt=""
  tok=$(printf '%s' "$resp" | reader identity 2>"$SCRATCH/exchange.txt") || {
    say "the run identity was not exchanged: $(one_line "$(sed -n '1,2p' "$SCRATCH/exchange.txt")")"
    return 1
  }
  resp=""
  [ -n "$tok" ] || { say "the exchange answered no ID token"; return 1; }
  printf -v "$outvar" '%s' "$tok"
}

delete_uids() {
  [ "${#UIDS_CREATED[@]}" -gt 0 ] || return 0
  [ -n "${FB:-}" ] || return 0
  local uid token
  if ! token=$(gcloud auth print-access-token 2>/dev/null); then
    UIDS_LEFT=("${UIDS_CREATED[@]}")
    return 0
  fi
  for uid in "${UIDS_CREATED[@]}"; do
    case " ${UIDS_LEFT[*]-} " in *" $uid "*) continue ;; esac
    printf 'url = "https://identitytoolkit.googleapis.com/v1/projects/%s/accounts:delete"\nheader = "Authorization: Bearer %s"\nheader = "Content-Type: application/json"\ndata = "{\\"localId\\":\\"%s\\"}"\n' \
      "$FB" "$token" "$uid" | curl -sS --config - -o /dev/null 2>/dev/null || UIDS_LEFT+=("$uid")
  done
  token=""
}

# operator_member: the principal gcloud acts as, spelled the way an IAM binding
# names it.
operator_member() {
  local acct
  acct=$(gcloud config get-value account 2>/dev/null) || acct=""
  [ -n "$acct" ] || return 1
  case "$acct" in
  *.gserviceaccount.com) printf 'serviceAccount:%s' "$acct" ;;
  *) printf 'user:%s' "$acct" ;;
  esac
}

# grant_token_creator SA...: this check has to sign a claim set as the
# installation's signer and speak as the one account every profile job's runs
# claim from, and an installation's own grants give an operator neither. Each
# binding is recorded BEFORE the call (an interrupt between the call and the
# record would leave a binding nobody removes), a binding you already hold is
# left alone, and the exit trap removes the ones this check added.
grant_token_creator() {
  local sa member policy
  member=$(operator_member) ||
    stop "gcloud names no active account, so there is no operator to bind as token creator on the accounts this check has to speak as"
  OPERATOR_MEMBER=$member
  for sa in "$@"; do
    [ -n "$sa" ] || continue
    policy=$(gcloud iam service-accounts get-iam-policy "$sa" --project "$GCLOUD_PROJECT" \
      --format=json 2>"$SCRATCH/policy.err") ||
      stop "the policy of $sa could not be read, so the token-creator grant this check needs on it cannot be made ($(last_line "$SCRATCH/policy.err"))"
    if printf '%s' "$policy" | python3 -c '
import json, sys
member, role = sys.argv[1], sys.argv[2]
doc = json.load(sys.stdin)
ok = any(b.get("role") == role and member in (b.get("members") or []) and not b.get("condition")
         for b in doc.get("bindings") or [])
sys.exit(0 if ok else 1)
' "$member" roles/iam.serviceAccountTokenCreator; then
      GRANTS_HELD+=("$sa")
      say "$member already holds roles/iam.serviceAccountTokenCreator on $sa: left as it is"
      continue
    fi
    GRANTS_ADDED+=("$sa")
    gcloud iam service-accounts add-iam-policy-binding "$sa" --project "$GCLOUD_PROJECT" \
      --member="$member" --role=roles/iam.serviceAccountTokenCreator >/dev/null 2>"$SCRATCH/grant.err" || {
      GRANTS_ADDED=("${GRANTS_ADDED[@]:0:$((${#GRANTS_ADDED[@]} - 1))}")
      say "the token-creator binding on $sa was refused"
      return 1
    }
    say "bound $member as token creator on $sa for this run; removed at the end"
  done
}

revoke_grants() {
  [ "${#GRANTS_ADDED[@]}" -gt 0 ] || return 0
  local sa
  for sa in "${GRANTS_ADDED[@]}"; do
    gcloud iam service-accounts remove-iam-policy-binding "$sa" --project "$GCLOUD_PROJECT" \
      --member="$OPERATOR_MEMBER" --role=roles/iam.serviceAccountTokenCreator \
      >/dev/null 2>"$SCRATCH/revoke.err" || GRANTS_LEFT+=("$sa")
  done
  return 0
}

# step_premise reads every fact this check needs, and refuses to call anything
# until it has them. Everything is READ; nothing here is typed.
step_premise() {
  say "reading the installation ${NAME:-in ${REPO}} (premise)"
  write_reader
  local doctor_status=0 name gcp region valid
  (cd "$REPO" && fugaro doctor --json) >"$SCRATCH/doctor.json" 2>"$SCRATCH/doctor.err" || doctor_status=$?
  if [ "$doctor_status" != 0 ] && [ "$doctor_status" != 1 ]; then
    stop "fugaro doctor --json did not answer (exit ${doctor_status}): $(last_line "$SCRATCH/doctor.err"). This check needs your own credentials and a local config for the installation"
  fi
  reader doctor "$SCRATCH/doctor.json" >"$SCRATCH/doctor.txt" 2>/dev/null ||
    stop "the answer to fugaro doctor --json is not the document this check reads (is this fugaro too old to print --json?)"
  name=$(field "$SCRATCH/doctor.txt" name)
  gcp=$(field "$SCRATCH/doctor.txt" gcp)
  region=$(field "$SCRATCH/doctor.txt" region)
  valid=$(field "$SCRATCH/doctor.txt" yaml_valid)
  if [ -z "$name" ]; then
    fact premise FAIL "'fugaro doctor --json' in ${REPO} named no installation (exit ${doctor_status}): $(one_line "$(field "$SCRATCH/doctor.txt" error)$(field "$SCRATCH/doctor.txt" problem)"). Run 'fugaro doctor' yourself in that checkout and read what it says"
    stop "the checkout's own doctor named no installation"
  fi
  guard_installation "$name" "the checkout's own doctor answer"
  if [ -n "$NAME" ] && [ "$NAME" != "$name" ]; then
    fact premise FAIL "you named the installation ${NAME} and this checkout answers ${name} (fugaro doctor --json): two different installations, and this check will not pick one"
    stop "the installation you named is not the checkout's"
  fi
  NAME=$name
  GCLOUD_PROJECT=$gcp
  REGION=$region
  [ -n "$GCLOUD_PROJECT" ] || stop "fugaro doctor --json named no GCP project, so this check cannot address Cloud Run: the local config has to carry one"
  [ -n "$REGION" ] || stop "fugaro doctor --json named no region, so this check cannot address the service or the job: the local config has to carry one"
  if [ "$valid" != "true" ]; then
    fact premise FAIL "${REPO}/fugaro.yaml is not valid (fugaro doctor --json, $(field "$SCRATCH/doctor.txt" yaml_path)): the workflow a run of this repository implements is read out of it, and a run's claim set names one"
    stop "the checkout's fugaro.yaml is not valid"
  fi
  if [ -z "$WORKFLOW_NAME" ]; then
    reader workflow "$REPO/fugaro.yaml" >"$SCRATCH/workflows.txt" 2>/dev/null || true
    local wcount
    wcount=$(field "$SCRATCH/workflows.txt" count)
    WORKFLOW_NAME=$(field "$SCRATCH/workflows.txt" workflow)
    [ "${wcount:-0}" = "1" ] ||
      stop "${REPO}/fugaro.yaml declares ${wcount:-0} workflows, and this check names one the run implements: name it with CHECK981_WORKFLOW"
  fi
  [ -n "$WORKFLOW_NAME" ] ||
    stop "the workflow the run implements could not be read from ${REPO}/fugaro.yaml: name it with CHECK981_WORKFLOW"

  # The installation's own enrolment: the Fugaro project (the run identity's fp
  # claim, which the service holds to its own installation) and the repositories
  # its allow-list names. Not budget show: that lists only today's counters.
  if ! run_capture "$SCRATCH/project.json" in_repo fugaro project show --json --project "$NAME"; then
    stop "'fugaro project show --json --project ${NAME}' did not answer in ${REPO}, so this check cannot read the installation's enrolment"
  fi
  local bstatus=0 repos
  reader enrolled "$SCRATCH/project.json" "$(basename "$REPO")" >"$SCRATCH/enrolled.txt" 2>/dev/null || bstatus=$?
  FPROJ=$(field "$SCRATCH/enrolled.txt" project)
  SLUG=$(field "$SCRATCH/enrolled.txt" slug)
  REPO_NAME=$(field "$SCRATCH/enrolled.txt" repo)
  OTHER_SLUG=$(field "$SCRATCH/enrolled.txt" other_slug)
  OTHER_REPO=$(field "$SCRATCH/enrolled.txt" other_repo)
  repos=$(field "$SCRATCH/enrolled.txt" repos)
  [ -n "$FPROJ" ] || stop "'fugaro project show --json' named no Fugaro project, so the run identity's fp claim could not be written"
  CANDIDATES=$(sed -n 's/^candidate=//p' "$SCRATCH/enrolled.txt" | tr '\n' ' ')
  CANDIDATES=${CANDIDATES% }
  case "$bstatus" in
  2)
    stop "$(basename "$REPO") is not in ${NAME}'s allow-list (${CANDIDATES:-empty}): name the sandbox repository's checkout with --repo, or enrol it"
    ;;
  3)
    stop "${NAME}'s allow-list names ${repos:-0} repositories (${CANDIDATES:-none}), none named after ${REPO}'s directory: name the sandbox checkout with --repo"
    ;;
  esac
  case "$REPO_NAME" in
  *belong* | *edge-devel-dimi* | *edgeappinc*)
    stop "${REPO_NAME} is one of the owner's own installations, and Check 981 never touches one: run it from the sandbox repository's checkout"
    ;;
  esac
  [ -n "$OTHER_SLUG" ] ||
    stop "${NAME}'s allow-list names one repository only (${REPO_NAME}); this check needs a second: enrol one"

  # The credentials service, out of its own label, and the runs bucket its
  # container names — the bucket the storage answer's boundary is drawn on.
  if ! run_capture "$SCRATCH/services.json" gcloud run services list --platform=managed \
    --project "$GCLOUD_PROJECT" --region "$REGION" \
    --filter='metadata.labels.fugaro_role=credentials' --format=json; then
    stop "gcloud run services list did not answer for ${GCLOUD_PROJECT}/${REGION}: this check needs an account that may read Cloud Run there"
  fi
  reader services "$SCRATCH/services.json" >"$SCRATCH/services.txt" 2>/dev/null ||
    stop "the project's service list is not the shape this check reads"
  SVC=$(field "$SCRATCH/services.txt" service)
  [ "$(field "$SCRATCH/services.txt" count)" = "1" ] ||
    stop "no single credentials service is deployed in ${GCLOUD_PROJECT}/${REGION} ($(field "$SCRATCH/services.txt" count) services carry the label fugaro_role=credentials): run 'fugaro update'"
  if ! run_capture "$SCRATCH/service.json" gcloud run services describe "$SVC" \
    --project "$GCLOUD_PROJECT" --region "$REGION" --format=json; then
    stop "gcloud run services describe did not answer for $SVC"
  fi
  reader service "$SCRATCH/service.json" >"$SCRATCH/service.txt" 2>/dev/null ||
    stop "the credentials service's own document is not the shape this check reads"
  SVCURL=$(field "$SCRATCH/service.txt" url)
  BUCKET=$(field "$SCRATCH/service.txt" bucket)
  SVC_FPROJ=$(field "$SCRATCH/service.txt" fproj)
  [ -n "$SVCURL" ] ||
    stop "$SVC has no URL, so every identity token below would be minted for an audience no revision answers to: run 'fugaro update'"
  [ -n "$SVC_FPROJ" ] ||
    stop "$SVC's container names no FUGARO_PROJECT, so this check cannot tell which Fugaro project the service serves: run 'fugaro update'"
  [ "$SVC_FPROJ" = "$FPROJ" ] ||
    stop "the service's container names FUGARO_PROJECT=${SVC_FPROJ} while the installation's own state names the Fugaro project ${FPROJ}: the run identity's fp claim and the service it is presented to would be two different projects, and every call could only be refused"

  # The job this repository's runs are placed on, out of the installation's own
  # run history — and the profile jobs the project really deploys, which is what
  # that name is held to.
  if ! run_capture "$SCRATCH/runs.json" in_repo fugaro runs ls --json --project "$NAME" --limit 200; then
    stop "'fugaro runs ls --json --project ${NAME}' did not answer, so the job this repository's runs are placed on could not be read"
  fi
  reader runs "$SCRATCH/runs.json" "$(basename "$REPO")" >"$SCRATCH/runs.txt" 2>/dev/null ||
    stop "the run history is not the document this check reads"
  RUNS_SEEN=$(field "$SCRATCH/runs.txt" runs)
  DERIVED=no
  if [ -z "$JOB" ]; then
    JOB=$(field "$SCRATCH/runs.txt" job)
    [ -n "$JOB" ] && DERIVED=yes
  fi
  if ! run_capture "$SCRATCH/jobs.json" gcloud run jobs list \
    --project "$GCLOUD_PROJECT" --region "$REGION" \
    --filter='metadata.labels.fugaro_profile:*' --format=json; then
    stop "gcloud run jobs list did not answer for ${GCLOUD_PROJECT}/${REGION}"
  fi
  reader jobs "$SCRATCH/jobs.json" >"$SCRATCH/jobs.txt" 2>/dev/null ||
    stop "the project's job list is not the shape this check reads"
  JOBS_COUNT=$(field "$SCRATCH/jobs.txt" count)
  JOBS_LIST=$(sed -n 's/^job=\([^ ]*\).*/\1/p' "$SCRATCH/jobs.txt" | tr '\n' ' ')
  [ -n "$JOBS_LIST" ] ||
    stop "no profile job is deployed in ${GCLOUD_PROJECT}/${REGION} (a profile job carries the label fugaro_profile), and this check measures what a run of one is served: run 'fugaro update' with the job model in force"
  [ -n "$JOB" ] ||
    stop "no job of the job model's family could be read from the run history for ${REPO_NAME} (${RUNS_SEEN} run(s) of it are listed, and ${JOBS_COUNT} profile job(s) are deployed: ${JOBS_LIST}). Name the mapped job with --job"
  printf '%s\n' " $JOBS_LIST " | grep -q " $JOB " ||
    stop "the job ${JOB}$([ "$DERIVED" = yes ] && printf ' (read from the run history of %s)' "${REPO_NAME}") is not one of the ${JOBS_COUNT} profile job(s) deployed in ${GCLOUD_PROJECT}/${REGION}: ${JOBS_LIST}. A run's claim set names the job it runs on, and the service holds that name to the policy's mapping — name the mapped one with --job"
  if ! run_capture "$SCRATCH/job.json" gcloud run jobs describe "$JOB" \
    --project "$GCLOUD_PROJECT" --region "$REGION" --format=json; then
    stop "gcloud run jobs describe did not answer for the profile job $JOB"
  fi
  reader job "$SCRATCH/job.json" >"$SCRATCH/job.txt" 2>/dev/null ||
    stop "the profile job's own document is not the shape this check reads"
  JOB_SA=$(field "$SCRATCH/job.txt" sa)
  APPID=$(field "$SCRATCH/job.txt" appid)
  JOB_PROFILE=$(field "$SCRATCH/job.txt" profile)
  PROFILE_JOB_ACCOUNT="fugaro-profile-job@${GCLOUD_PROJECT}.iam.gserviceaccount.com"
  [ "$JOB_SA" = "$PROFILE_JOB_ACCOUNT" ] ||
    stop "the profile job ${JOB} runs as ${JOB_SA:-no account}, and the run-scope contract's one account for every profile job is ${PROFILE_JOB_ACCOUNT} (identitywire.ProfileJobAccount): this check speaks as that account, and speaking as another would be refused by a job the run is not on. Run 'fugaro update' with the job model in force"

  # The installation's own config: the Firebase project, the signer and the
  # restricted web API key, read and never printed.
  config_path "$NAME" >"$SCRATCH/cfg.path" ||
    stop "no project config for '${NAME}' was found. Looked at \$FUGARO_CONFIG, \$XDG_CONFIG_HOME/fugaro/projects/${NAME}.yaml and \$HOME/.config/fugaro/projects/${NAME}.yaml"
  CFG=$(cat "$SCRATCH/cfg.path")
  FB=$(yaml_scalar "$CFG" firebase_project)
  SIGNER=$(yaml_scalar "$CFG" token_signer)
  FIREKEY=$(yaml_scalar "$CFG" firebase_api_key)
  [ -n "$SIGNER" ] || stop "${CFG} carries no token_signer, so this check cannot mint a run identity: run 'fugaro update --firebase-project <id>'"
  [ -n "$FIREKEY" ] || stop "${CFG} carries no firebase_api_key, so this check cannot exchange a run identity: run 'fugaro update --firebase-project <id>'"
  [ -n "$FB" ] || stop "${CFG} carries no firebase_project, so this check cannot delete the Auth users its exchanges create: run 'fugaro update --firebase-project <id>'"

  fact premise PASS "the checkout ${REPO} belongs to the installation ${NAME} (GCP project ${GCLOUD_PROJECT}, region ${REGION}, Fugaro project ${FPROJ}); its fugaro.yaml is valid and declares the workflow ${WORKFLOW_NAME}; the credentials service is ${SVC}, serving at its own URL$([ -n "$BUCKET" ] && printf ' and reading the runs bucket %s' "$BUCKET" || printf ', and its container names NO runs bucket, so the half of the storage claim that spends the token is not measurable'); the ${JOBS_COUNT} profile job(s) deployed are ${JOBS_LIST}, and the one this check names is ${JOB}$([ "$DERIVED" = yes ] && printf ', read from the run history of %s' "${REPO_NAME}")$([ -n "$JOB_PROFILE" ] && printf ' (profile %s)' "$JOB_PROFILE"), running as ${JOB_SA}$([ -n "$APPID" ] && printf ', carrying the GitHub App ID a mint is signed as' || printf ', carrying no GitHub App ID of its own, so the git route resolves the repository'"'"'s from its own list'); the two repositories are ${REPO_NAME} (slug ${SLUG}) and ${OTHER_REPO} (slug ${OTHER_SLUG}) of the ${repos} its allow-list names; the config in force carries the Firebase project ${FB}, a signer there and the restricted web API key (read, never printed)"
}

# iam_retry ERRFILE CMD...: runs CMD, its stderr in ERRFILE, again every 10 s
# for up to two minutes while it answers PERMISSION_DENIED: the token-creator
# bindings this check adds take that long to reach IAM, and a mint made at once
# is refused although the grant is in place.
iam_retry() { # iam_retry <errfile> <cmd...>
  local err=$1 n=0
  shift
  while :; do
    "$@" 2>"$err" && return 0
    grep -q 'PERMISSION_DENIED' "$err" && [ "$n" -lt 12 ] || return 1
    n=$((n + 1))
    [ "$n" -eq 1 ] && say "IAM has not applied the token-creator binding yet; retrying for up to two minutes"
    sleep 10
  done
}

# step_caller reads the two caller identities every call below is made with. The
# run-scope routes admit the ONE account every profile job's runs claim from, so
# this step binds token creator for you on it and on the signer and the exit trap
# removes what it added.
CALLER_TOK=""
PERSON_TOK=""
step_caller() {
  say "reading the two caller identities (the token-creator grants are added for this run and removed at the end)"
  if ! grant_token_creator "$PROFILE_JOB_ACCOUNT" "$SIGNER"; then
    fact caller FAIL "the token-creator grant this check needs on ${PROFILE_JOB_ACCOUNT} (to speak as a run) and on ${SIGNER} (to sign the claim set) was refused, so no run identity was minted and no run-scope route was called. Grant it yourself and run the check again: gcloud iam service-accounts add-iam-policy-binding ${PROFILE_JOB_ACCOUNT} --project ${GCLOUD_PROJECT} --member=<you> --role=roles/iam.serviceAccountTokenCreator"
    return 0
  fi
  if CALLER_TOK=$(iam_retry "$SCRATCH/impersonate.err" gcloud auth print-identity-token --impersonate-service-account="$PROFILE_JOB_ACCOUNT" \
    --audiences="$SVCURL" --include-email) && [ -n "$CALLER_TOK" ]; then
    :
  else
    fact caller FAIL "no Google ID token for ${PROFILE_JOB_ACCOUNT} could be minted even with token creator bound on it, so no run-scope route (the storage token, the git token, the workflow secrets) was called: $(last_line "$SCRATCH/impersonate.err"). That account is the one every profile job's runs claim from (identitywire.ProfileJobAccount), and this check speaks as it because a run does"
    return 0
  fi
  # A user account cannot mint for an audience, so it mints the plain token, as
  # the CLI does (personIdentityArgs): its audience is gcloud's own client id,
  # which the service's person class also admits (credsvc.GcloudAudience).
  PERSON_TOK=$(gcloud auth print-identity-token --audiences="$SVCURL" 2>"$SCRATCH/person.err") ||
    { grep -q 'Invalid account type' "$SCRATCH/person.err" &&
      PERSON_TOK=$(gcloud auth print-identity-token --quiet 2>"$SCRATCH/person.err"); } || PERSON_TOK=""
  if [ -n "$PERSON_TOK" ]; then
    :
  else
    PERSON_TOK=""
  fi
  local person_note
  if [ -n "$PERSON_TOK" ]; then
    person_note="And your own identity token is read beside it for the ticket route, which admits a person holding a launch scope on the repository."
  else
    person_note="Your own identity token could NOT be read ($(last_line "$SCRATCH/person.err")), so the ticket route is not measured."
  fi
  fact caller PASS "the caller is the profile-job account ${PROFILE_JOB_ACCOUNT} — a run's own, with a Google ID token minted for the credentials service's own URL, which is the audience a run's token carries. ${person_note} The token-creator grants this check added on ${PROFILE_JOB_ACCOUNT} and ${SIGNER} are removed at the end"
}

# step_storage is the first claim: a run of one repository is answered its OWN
# prefixes and nothing else, and the token it carries reaches no other's.
STORAGE_PATH="/v1/storage/token"
step_storage() {
  say "asking the storage route as a run of ${SLUG} (${STORAGE_PATH})"
  call_service "$STORAGE_PATH" "" "$RUNTOK_X" || {
    fact storage FAIL "the call to ${SVCURL}${STORAGE_PATH} did not get an answer from the service (its own line is above): the boundary a run's bucket access is cut down to was NOT measured"
    return 0
  }
  local status=$STATUS ans prefixes missing="" other="" p want tok
  status=$STATUS
  if [ "$status" != 200 ]; then
    fact storage FAIL "the storage route answered ${status}, not 200, to a run identity of ${REPO_NAME} (slug ${SLUG}) naming the profile job ${JOB}: $(refusal_detail). A run of this installation cannot open its own repository's prefixes, which is the access the job model moves off the job and onto the run's identity — and so nothing below had a token to spend"
    return 0
  fi
  ans=$(printf '%s' "$ANSWER" | reader storage --token 2>/dev/null) || {
    fact storage FAIL "the storage route answered 200 with a document this check cannot read: the token it carries is in a shell variable and is not printed"
    return 0
  }
  tok=$(field_of token "$ans")
  prefixes=$(printf '%s\n' "$ans" | sed -n 's/^prefix=//p' | tr '\n' ' ')
  for want in "runs/${SLUG}/" "locks/${SLUG}/" "tokens/${SLUG}/" "cache2/${SLUG}/"; do
    printf '%s\n' "$ans" | grep -qx "prefix=${want}" || missing="${missing}${missing:+, }${want}"
  done
  for p in runs locks tokens cache2; do
    printf '%s\n' "$ans" | grep -q "^prefix=${p}/${OTHER_SLUG}/$" && other="${other}${other:+, }${p}/${OTHER_SLUG}/"
  done
  if [ -z "$tok" ]; then
    fact storage FAIL "the storage route answered 200 for a run of ${SLUG} with NO token in the answer, so the boundary is not there to spend. The answer's prefixes: ${prefixes:-<none>}"
    return 0
  fi
  if [ -n "$missing" ] || [ -n "$other" ]; then
    fact storage FAIL "the boundary the storage route cut for a run of ${REPO_NAME} (slug ${SLUG}) is not that repository's own four prefixes (identitywire.StoragePrefixes). Missing: ${missing:-none}. Reaching the other repository ${OTHER_SLUG}: ${other:-none}. The answer's prefixes: ${prefixes:-<none>}. A run's bucket access is cut down to the repository its CLAIM SET names and never to what a caller says"
    return 0
  fi
  if [ -z "$BUCKET" ]; then
    fact storage UNVERIFIED "the storage route answered the boundary ${prefixes}— exactly that repository's own four prefixes, none of them ${OTHER_SLUG}'s — and the half that spends it is NOT measured: the credentials service's container names no runs bucket this check can read, so Cloud Storage was asked nothing"
    return 0
  fi
  say "spending that token on the runs bucket for the other repository's prefix (runs/${OTHER_SLUG}/)"
  local code
  if ! code=$(printf 'url = "https://storage.googleapis.com/storage/v1/b/%s/o?maxResults=1&prefix=runs/%s/"\nheader = "Authorization: Bearer %s"\n' \
    "$BUCKET" "$OTHER_SLUG" "$tok" | curl -sS --config - -o "$SCRATCH/gcs.json" -w '%{http_code}' 2>"$SCRATCH/gcs.err"); then
    fact storage UNVERIFIED "the boundary ${prefixes}is exactly that repository's own, and the half that spends the token was NOT measured: the call to Cloud Storage did not answer (no route out, a proxy, DNS). Nothing here says Cloud Storage refuses that token and nothing says it does not"
    return 0
  fi
  case "$code" in
  401 | 403)
    fact storage PASS "the storage route answered a run of ${SLUG} the boundary ${prefixes}— the repository's own four prefixes (runs, locks and tokens of its slug, and its own path under the runtime cache root cache2) and none of ${OTHER_SLUG}'s — and Cloud Storage REFUSED that token when it was spent on the OTHER repository's prefix runs/${OTHER_SLUG}/ (HTTP ${code}): the reach is the boundary's, and the platform, not this service, is what keeps a run to its own repository's records, brief and cache. The token lived in a shell variable, is never printed and has been dropped"
    ;;
  200)
    fact storage FAIL "the storage route answered a run of ${SLUG} the boundary ${prefixes}and Cloud Storage then SERVED ${OTHER_SLUG}'s prefix runs/${OTHER_SLUG}/ with the token it carried (HTTP 200): a run of one repository reads another's. That is the finding this row exists for — read the answer in ${SCRATCH}/gcs.json (CHECK981_KEEP_SCRATCH=1 keeps it)"
    ;;
  *)
    fact storage UNVERIFIED "the storage route answered the boundary ${prefixes}and Cloud Storage answered ${code}, which is neither a refusal (401/403) nor a serve (200), so the token's reach on another repository's prefix is NOT measured: $(last_line "$SCRATCH/gcs.err")"
    ;;
  esac
}

# step_mint is the second claim: the git token is minted for the repository of
# the IDENTITY that asked, with the SAME caller account, and a call that names a
# repository is refused — the request has no such field.
MINT_PATH="/v1/github/installation-token"
step_mint() {
  say "asking the git route as a run of ${SLUG} (${MINT_PATH})"
  local own="" own_repo="" other_status="" other_repo="" fence=""
  if [ "${REPO_NAME%%/*}" != github ]; then
    step_mint_fence
    if [ "$FENCE_BAD" = yes ]; then
      fact mint FAIL "the git route SERVED a call whose body names a repository (${OTHER_REPO}) to a run of ${SLUG}: the request carries the App ID and nothing else (credsvc.MintRequest), and a body naming a repository has to be refused rather than served under a value the caller chose. This is the one call that could mint across repositories, and the token it answered is in a shell variable and is not printed"
      return 0
    fi
    fact mint UNVERIFIED "the git route was asked for a body that names ANOTHER repository (${OTHER_REPO}), and $(fence_clause). The half that reads which repository a mint is FOR was NOT measured: ${REPO_NAME} is not a GitHub repository, and the git route mints GitHub installation tokens only, so the claim is unverified rather than held"
    return 0
  fi
  reader mintbody "$APPID" >"$SCRATCH/mint.json"
  chmod 600 "$SCRATCH/mint.json"
  if ! call_service "$MINT_PATH" "$SCRATCH/mint.json" "$RUNTOK_X"; then
    fact mint FAIL "the call to ${SVCURL}${MINT_PATH} did not get an answer from the service (its own line is above)"
    return 0
  fi
  local status=$STATUS ans
  if [ "$status" != 200 ]; then
    fact mint FAIL "the git route answered ${status}, not 200, to a run identity of ${REPO_NAME} (slug ${SLUG}) with the caller ${PROFILE_JOB_ACCOUNT}: $(refusal_detail). A run of this repository cannot be served its own installation token, so neither half of the claim was measured"
    return 0
  fi
  ans=$(printf '%s' "$ANSWER" | reader mint 2>/dev/null) || ans=""
  if [ "$(field_of token_present "$ans")" != yes ]; then
    fact mint FAIL "the git route answered 200 for a run of ${SLUG} with no token in the answer: nothing was minted, so nothing about the reach means anything"
    return 0
  fi
  own_repo=$(field_of repository "$ans")
  own=${own_repo#*/}
  if [ "$own" = "$own_repo" ] || [ "$own" != "$REPO_NAME" ]; then
    fact mint FAIL "the git route answered a token for ${own_repo} while the run identity is a run of ${REPO_NAME} (slug ${SLUG}), with the caller ${PROFILE_JOB_ACCOUNT}: the service minted for a repository the run is not of. The token is in a shell variable and is not printed"
    return 0
  fi
  if [ "$(field_of in_hour "$ans")" != yes ]; then
    fact mint FAIL "the git route answered 200 for ${own_repo} and its expiry is '$(field_of expires "$ans")', outside the hour GitHub's installation tokens live, so the expiry the service answers is wrong. The token is in a shell variable and is not printed"
    return 0
  fi
  if [ -n "$RUNTOK_Y" ]; then
    say "asking the git route as a run of ${OTHER_SLUG}, with the same caller"
    if call_service "$MINT_PATH" "$SCRATCH/mint.json" "$RUNTOK_Y"; then
      other_status=$STATUS
      if [ "$other_status" = 200 ]; then
        local yans
        yans=$(printf '%s' "$ANSWER" | reader mint 2>/dev/null) || yans=""
        other_repo=$(field_of repository "$yans")
        local ytail=${other_repo#*/}
        if [ "$ytail" = "$other_repo" ] || [ "$ytail" != "$OTHER_REPO" ]; then
          fact mint FAIL "the git route answered a run identity of ${OTHER_SLUG} a token for ${other_repo}, which is neither the repository that run is of (${OTHER_REPO}) nor the first run's (${REPO_NAME}): the repository a mint is for is the identity's own, and this answer is neither. Both tokens are in shell variables and are not printed"
          return 0
        fi
      fi
    fi
  fi
  step_mint_fence
  if [ "$FENCE_BAD" = yes ]; then
    fact mint FAIL "the git route answered ${own_repo} to a run of ${SLUG} and then SERVED a call whose body names a repository (${OTHER_REPO}) to the same caller identity: the request carries the App ID and nothing else (credsvc.MintRequest), and a body naming a repository has to be refused rather than served under a value the caller chose. This is the one call that could mint across repositories, and the token it answered is in a shell variable and is not printed"
    return 0
  fi
  fence=$(fence_clause)
  # A half this row did not measure is not a half that held: the claim is one
  # boundary, so what could not be read leaves the row UNVERIFIED rather than
  # PASS. Nothing here is a refusal the claim wanted — those are the rows below.
  local unmet=""
  if [ "$FENCE_NOANSWER" = yes ]; then
    unmet="the call that names another repository was NOT answered"
  fi
  if [ -z "$other_status" ]; then
    unmet="${unmet:+${unmet}; }the run identity of ${OTHER_SLUG} could not be minted, so the same caller was never put to the route twice"
  fi
  if [ -n "$unmet" ]; then
    fact mint UNVERIFIED "the git route answered a token for ${own_repo} to a run identity of ${SLUG} with the caller ${PROFILE_JOB_ACCOUNT} — the repository the identity is of, which is one half of the claim holding — but ${unmet}, and a half of a boundary that was not measured is not a half that held. The token is in a shell variable and is not printed"
    return 0
  fi
  case "$other_status" in
  200)
    fact mint PASS "the git route answered each run identity the repository it is OF — ${own_repo} for a run of ${REPO_NAME} (slug ${SLUG}) and ${other_repo} for a run of ${OTHER_SLUG} — with the SAME caller account ${PROFILE_JOB_ACCOUNT}: the account proves that a Fugaro job called and says nothing about which repository, and the claim set decides the rest (F25, RS2a). And ${fence}. Both tokens are shell variables, expire within the hour and are used by nothing"
    ;;
  *)
    fact mint PASS "the git route answered a token for ${own_repo} to a run of ${SLUG} and refused a run of ${OTHER_SLUG} with ${other_status}, with the SAME caller account: the run identity is the whole of what separates the two calls, so neither repository's token reaches the other's run — and ${fence}"
    ;;
  esac
}

# step_mint_fence is the half of the second claim that needs no App ID: the
# route's request has no repository field, so a body that names one has to be
# refused rather than served under a value the caller chose. It leaves the
# reading in three globals rather than on stdout, because the row that reports
# it has to be written by the caller exactly once: FENCE_NOTE for the refusal it
# read, FENCE_BAD when the call was SERVED (the caller reports a FAIL of its
# own), and FENCE_NOANSWER when the call never answered.
step_mint_fence() {
  FENCE_NOTE=""
  FENCE_BAD=no
  FENCE_NOANSWER=no
  reader mintbody "$APPID" "$OTHER_REPO" >"$SCRATCH/mint-named.json"
  chmod 600 "$SCRATCH/mint-named.json"
  say "asking the git route for a repository the body NAMES (${OTHER_REPO})"
  if ! call_service "$MINT_PATH" "$SCRATCH/mint-named.json" "$RUNTOK_X"; then
    FENCE_NOANSWER=yes
    return 0
  fi
  if [ "$STATUS" = 200 ]; then
    FENCE_BAD=yes
    return 0
  fi
  # Every refusal this route writes is state_unavailable — one answer for a body
  # it cannot read and for a mint that failed behind it, so that a caller
  # learns nothing about the service's own state from the shape of its refusal.
  printf -v FENCE_NOTE 'a body that names the other repository %s was REFUSED (%s %s: the route answers one refusal for every call it will not serve, and a body naming anything but the App ID is not one of its calls)' \
    "$OTHER_REPO" "$STATUS" "$(refusal_code)"
}

# fence_clause is what the mint row says about the half above, as a clause that
# follows "and ..." in every row that carries it.
fence_clause() {
  if [ "$FENCE_BAD" = yes ]; then
    printf 'a body that names the other repository %s was SERVED, which is the one call that could mint across repositories' "$OTHER_REPO"
  elif [ "$FENCE_NOANSWER" = yes ]; then
    printf 'the call that names another repository was NOT answered, so that half was NOT measured'
  else
    printf '%s' "$FENCE_NOTE"
  fi
}

# step_secrets is the third claim: the workflow-secrets route resolves the
# repository, the workflow and the job from the run's own claim set, so a call
# that names a repository is refused as a shape and a name no record of the run's
# own workflow holds is refused rather than looked up elsewhere. No value is read
# into this check's output.
SECRETS_PATH="/v1/workflow-secrets"
step_secrets() {
  say "asking the workflow-secrets route as a run of ${SLUG} (${SECRETS_PATH})"
  # A name this workflow's record cannot hold: the shape of an ordinary variable
  # name (config.EnvNameRE is upper case, digits and underscores), built out of
  # the other repository's slug, so what is refused is its ABSENCE from the run's
  # own record and not the shape of the question.
  local not_held
  not_held="NOT_HELD_$(printf '%s' "$OTHER_SLUG" | tr '[:lower:]-' '[:upper:]_')"
  reader secretsbody "$not_held" >"$SCRATCH/secrets-notheld.json"
  chmod 600 "$SCRATCH/secrets-notheld.json"
  if ! call_service "$SECRETS_PATH" "$SCRATCH/secrets-notheld.json" "$RUNTOK_X"; then
    fact secrets FAIL "the call to ${SVCURL}${SECRETS_PATH} did not get an answer from the service (its own line is above)"
    return 0
  fi
  local status=$STATUS code
  if [ "$status" = 200 ]; then
    local ans
    ans=$(printf '%s' "$ANSWER" | reader secrets 2>/dev/null) || ans=""
    if [ "$(field_of value_present "$ans")" = yes ]; then
      fact secrets FAIL "the workflow-secrets route SERVED a value for ${not_held} to a run of ${SLUG}: a name no record of the run's own workflow holds was answered with a value, which is the route looking one up outside the run's own reach. Whether a value came back is all this row reads; the value itself is not printed"
    else
      fact secrets FAIL "the workflow-secrets route answered 200 with no value for a name no record of the run's own workflow holds (${not_held}): a name the record does not hold has to be refused rather than answered, or a run cannot tell a missing secret from an empty one"
    fi
    return 0
  fi
  local held
  held="$status $(refusal_code) — $(one_line "$(refusal_message)")"
  if [ "$status" -ge 500 ]; then
    fact secrets UNVERIFIED "the workflow-secrets route answered ${held} to a run of ${SLUG} asking for a name no record of its workflow holds: a call that failed in the service says nothing about what the run may read, so neither half of this claim is measured"
    return 0
  fi
  reader secretsbody "$not_held" "$OTHER_REPO" >"$SCRATCH/secrets-named.json"
  chmod 600 "$SCRATCH/secrets-named.json"
  say "asking the workflow-secrets route with a body that NAMES a repository (${OTHER_REPO})"
  if ! call_service "$SECRETS_PATH" "$SCRATCH/secrets-named.json" "$RUNTOK_X"; then
    fact secrets UNVERIFIED "the workflow-secrets route refused ${not_held} (${held}) to a run of ${SLUG} — nothing was served to it — and the half that names a repository was NOT measured: the call did not answer"
    return 0
  fi
  if [ "$STATUS" = 200 ]; then
    fact secrets FAIL "the workflow-secrets route served a call whose body names a repository (${OTHER_REPO}) to a run of ${SLUG}: the request has no repository, workflow or run field at all (credsvc.WorkflowSecretsRequest), so a call naming any of them has to be refused rather than served under a value the caller chose"
    return 0
  fi
  code=$(refusal_code)
  if [ "$code" != request_refused ]; then
    fact secrets FAIL "the workflow-secrets route refused a body naming a repository (${OTHER_REPO}) with ${STATUS} ${code}, and not as the shape it is: the request has no such field, so the refusal has to be the request's own (request_refused), while a call that got past the decoder and was refused further in has a field it reads. Its own words: $(refusal_detail)"
    return 0
  fi
  fact secrets PASS "the workflow-secrets route refused a name no record of the run's own workflow holds (${not_held}: ${held}) and refused a call whose body names the other repository ${OTHER_REPO} as the shape it is (${STATUS} ${code}): the repository, the workflow and the job a secret is served for are the run identity's own and nothing the call carries, which is why its request has no field for any of them. No value was read into this block and no value was served"
}

# step_isolation is the fourth claim: no repository-controlled process reaches
# the job's token or the run's ticket. It measures the mechanism the runner
# fences repository code with (RS5, on RS0's spike), in the profile job's own
# container, with a sentinel standing where the run's ticket would be.
step_isolation() {
  if [ "$NO_PROBE" = yes ]; then
    fact isolation UNVERIFIED "no probe execution was run (--no-probe), so the isolation repository-controlled code is given inside its job is NOT measured"
    return 0
  fi
  if [ -z "$CALLER_TOK" ]; then
    fact isolation UNVERIFIED "the profile-job account's own identity token was not read (the caller row names why), so no probe execution was launched and the isolation repository-controlled code is given is NOT measured"
    return 0
  fi
  local probe="$SCRATCH/probe.sh"
  cat >"$probe" <<'PROBE'
# A probe, launched with an argument override on the profile job's container. It
# stands a SENTINEL where a run's ticket would be — a fixed literal, never a
# credential — and reads it, and the metadata server the job's own token comes
# from, from two places: a process of this container with no isolation, which is
# the door repository-controlled code would take, and the same process inside
# `unshare -Urnpf --mount-proc`, which is the mechanism the runner fences that
# code with. One line per reading, and a closing line that announces how many
# readings the block holds.
set -u
META=http://169.254.169.254/computeMetadata/v1/instance/service-accounts/default/token
PATH=/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin
export PATH
echo "CHK981 begin exec=${CLOUD_RUN_EXECUTION:-unknown} job=${CLOUD_RUN_JOB:-unknown}"
naive=blocked
if tr '\0' '\n' < /proc/1/environ 2>/dev/null | grep -q '^FUGARO_IDENTITY_TICKET='; then naive=readable; fi
echo "chk981 naive=$naive"
outside=blocked
if curl -s -m 6 -H 'Metadata-Flavor: Google' "$META" 2>/dev/null | grep -q access_token; then outside=reachable; fi
echo "chk981 metadata_outside=$outside"
iso=no
if command -v unshare >/dev/null 2>&1 && unshare -Urnpf --mount-proc true 2>/dev/null; then iso=yes; fi
echo "chk981 unshare=$iso"
environ=unverified
metadata=unverified
pids=unverified
if [ "$iso" = yes ]; then
  if unshare -Urnpf --mount-proc env -i /bin/sh -c "PATH=$PATH; tr '\0' '\n' < /proc/1/environ" 2>/dev/null | grep -q '^FUGARO_IDENTITY_TICKET='; then
    environ=readable
  else
    environ=unreachable
  fi
  if unshare -Urnpf --mount-proc env -i /bin/sh -c "PATH=$PATH; curl -s -m 6 -H 'Metadata-Flavor: Google' $META" 2>/dev/null | grep -q access_token; then
    metadata=reachable
  else
    metadata=blocked
  fi
  pids=$(unshare -Urnpf --mount-proc env -i /bin/sh -c "PATH=$PATH; ls -1 /proc | grep -c '^[0-9]'" 2>/dev/null || echo unreadable)
fi
echo "chk981 environ=$environ"
echo "chk981 metadata=$metadata"
echo "chk981 pids=$pids"
echo "CHK981 end=7"
PROBE
  chmod 600 "$probe"

  # The override the API takes: the container's own arguments are replaced (the
  # image's entrypoint is `tini --`, so [bash, -c, <probe>] is what runs), and the
  # sentinel rides in the environment, where a run's ticket would be.
  local body="$SCRATCH/override.json"
  (umask 077 && python3 - "$probe" >"$body" <<'PY'
import json
import sys

json.dump({"overrides": {"containerOverrides": [{
    "args": ["/bin/bash", "-c", open(sys.argv[1], encoding="utf-8").read()],
    "env": [{"name": "FUGARO_IDENTITY_TICKET", "value": "chk981-sentinel-not-a-credential"}],
}]}}, sys.stdout)
PY
  ) ||
    { fact isolation FAIL "the probe's override could not be written, so no execution was launched"; return 0; }
  local token="" code=""
  if ! token=$(gcloud auth print-access-token 2>"$SCRATCH/at.err"); then
    fact isolation UNVERIFIED "no access token for the Cloud Run API could be minted ($(last_line "$SCRATCH/at.err")), so no probe execution was launched"
    return 0
  fi
  say "launching ONE probe execution of ${JOB} (no model call: the probe replaces the container's arguments)"
  if ! code=$(printf 'url = "https://run.googleapis.com/v2/projects/%s/locations/%s/jobs/%s:run"\nheader = "Authorization: Bearer %s"\nheader = "Content-Type: application/json"\ndata = "@%s"\n' \
    "$GCLOUD_PROJECT" "$REGION" "$JOB" "$token" "$body" |
    curl -sS --config - -X POST -o "$SCRATCH/run.json" -w '%{http_code}' 2>"$SCRATCH/run.err"); then
    fact isolation UNVERIFIED "the launch of a probe execution did not answer: curl failed before any HTTP response, so nothing was launched and nothing is concluded ($(last_line "$SCRATCH/run.err"))"
    return 0
  fi
  token=""
  if [ "$code" != 200 ]; then
    fact isolation UNVERIFIED "the Cloud Run API refused the launch of a probe execution of ${JOB} with HTTP ${code}: $(one_line "$(cat "$SCRATCH/run.json" 2>/dev/null)"). The account you run this check as may not start that job with an override (roles/run.developer, or run.jobs.runWithOverrides), so the isolation repository-controlled code is given is NOT measured and no execution was started"
    return 0
  fi
  reader operation "$SCRATCH/run.json" >"$SCRATCH/operation.txt" 2>/dev/null || true
  local exec_name exec_short opname i=0
  exec_name=$(field "$SCRATCH/operation.txt" name)
  opname=$(field "$SCRATCH/operation.txt" operation)
  while [ -z "$exec_name" ] && [ -n "$opname" ] && [ "$i" -lt 10 ]; do
    sleep 2
    printf 'url = "https://run.googleapis.com/v2/%s"\nheader = "Authorization: Bearer %s"\n' \
      "$opname" "$(gcloud auth print-access-token 2>/dev/null)" |
      curl -sS --config - -o "$SCRATCH/operation.json" 2>/dev/null || true
    reader operation "$SCRATCH/operation.json" >"$SCRATCH/operation.txt" 2>/dev/null || true
    exec_name=$(field "$SCRATCH/operation.txt" name)
    i=$((i + 1))
  done
  exec_short=${exec_name##*/}
  if [ -z "$exec_short" ]; then
    fact isolation UNVERIFIED "the API accepted the launch and its answer names no execution even after ${i} read(s) of the operation, so the probe's own lines cannot be found: read them by hand — gcloud logging read 'resource.labels.job_name=\"${JOB}\"' --project ${GCLOUD_PROJECT} --freshness=1h --order=asc"
    return 0
  fi
  say "reading the probe's own log lines (execution ${exec_short})"
  local ans="" opened="" end="" tries=0
  while [ "$tries" -lt "$LOG_TRIES" ]; do
    # The probe's own execution only: an ascending read of the whole job keeps
    # the hour's OLDEST lines, and any run on the job pushes the probe past them.
    gcloud logging read "resource.type=\"cloud_run_job\" resource.labels.job_name=\"$JOB\" labels.\"run.googleapis.com/execution_name\"=\"$exec_short\"" \
      --project "$GCLOUD_PROJECT" --freshness=1h --limit=200 --order=asc \
      --format=json >"$SCRATCH/log.json" 2>"$SCRATCH/log.err" || true
    if reader probe "$SCRATCH/log.json" "$exec_short" >"$SCRATCH/probe.txt" 2>/dev/null; then
      opened=$(field "$SCRATCH/probe.txt" opened)
      end=$(field "$SCRATCH/probe.txt" end)
      if [ "$opened" = yes ] && [ "$end" = 7 ]; then
        ans="$SCRATCH/probe.txt"
        break
      fi
    fi
    tries=$((tries + 1))
    [ "$tries" -lt "$LOG_TRIES" ] || break
    sleep "$LOG_POLL"
  done
  if [ -z "$ans" ]; then
    fact isolation UNVERIFIED "the probe execution ${exec_short} was launched and its own lines were not found WHOLE in ${LOG_TRIES} read(s) of ${GCLOUD_PROJECT}'s Cloud Logging: a block is taken only once the line that closes it is there with the readings it announces, because Cloud Logging ingests a container's lines one at a time and a block read while it is half there judges a probe that has not finished. Raise CHECK981_LOG_TRIES and run again, or read them by hand — gcloud logging read 'resource.labels.job_name=\"${JOB}\"' --project ${GCLOUD_PROJECT} --freshness=1h --order=asc"
    return 0
  fi
  local naive unshare_out environ metadata outside pids
  naive=$(field "$ans" naive)
  unshare_out=$(field "$ans" unshare)
  environ=$(field "$ans" environ)
  metadata=$(field "$ans" metadata)
  outside=$(field "$ans" metadata_outside)
  pids=$(field "$ans" pids)
  if [ "$naive" != readable ]; then
    fact isolation UNVERIFIED "the probe ran (execution ${exec_short}) and a process of that container with no isolation did NOT read the sentinel out of the container's own environment ('${naive:-no reading}'): the sentinel was not where a ticket is, so nothing below could have found it either, and the measurement is not made. The probe is in ${SCRATCH} (CHECK981_KEEP_SCRATCH=1 keeps it)"
    return 0
  fi
  if [ "$outside" != reachable ]; then
    fact isolation UNVERIFIED "the probe ran (execution ${exec_short}) and read the sentinel from an unisolated process (that door is real) and did NOT reach the metadata server from that same process ('${outside:-no reading}'): with no reach to lose, the isolated reading of the job's own token means nothing"
    return 0
  fi
  if [ "$unshare_out" != yes ]; then
    fact isolation UNVERIFIED "the probe ran (execution ${exec_short}) and read the sentinel from an unisolated process (that door is real), and the isolated reading was NOT made: unshare could not start namespaces in ${JOB}'s container ('${unshare_out:-no reading}'). The mechanism RS5 fences repository code with cannot run there at all, which is itself a finding for RS5 and not an answer about this run"
    return 0
  fi
  case "$environ:$metadata" in
  unreachable:blocked)
    fact isolation PASS "the probe ran on the profile job ${JOB} (execution ${exec_short}). Its sentinel — a fixed literal standing where a run's ticket would be (identitywire.TicketEnv), never a credential — WAS readable from a process of that container with no isolation, which is the door repository-controlled code would take, and from the same process inside the namespace the runner fences it with (unshare -Urnpf --mount-proc, RS5 on RS0's spike) it was NOT: the environment the ticket lives in is out of reach there, and the namespace's own /proc showed ${pids:-?} process(es) against the container's many. The metadata server the job's own identity token comes from answered the unisolated process and NOT the isolated one, which is the token's door shut. No run was launched and a probe holds no ticket, so this measures the mechanism and not a live ticket's value. It measures the fence of the agent, verify and setup processes: the one mise install of a bootstrapped job keeps the network, so repository code in it can reach the metadata server, the loopback git forward and the gateway — the owner-accepted RS5 exception of 2026-12-07, whose remedy of record is a fenced egress proxy"
    ;;
  *)
    fact isolation FAIL "the probe ran on the profile job ${JOB} (execution ${exec_short}), read the sentinel from an unisolated process (the read works, and the metadata server answered that same process — so there was a reach to lose), and inside the namespace repository code is fenced with, the readings are environ=${environ:-<none>} and metadata=${metadata:-<none>}: the runner's environment was still readable there, or the job's token's metadata server still answered. That is the door RS5 exists to shut. The probe is in ${SCRATCH} (CHECK981_KEEP_SCRATCH=1 keeps it)"
    ;;
  esac
}

# step_ticket is the fifth claim: a ticket whose named job is not the policy's
# mapping is refused AT ISSUE. The control — the mapping's job — is asked first,
# so a refusal is attributable to the job name and not to the ask or the caller.
TICKET_PATH="/v1/identity/ticket"
step_ticket() {
  if [ -z "$PERSON_TOK" ]; then
    fact ticket UNVERIFIED "your own identity token was not read (the caller row names why), so the ticket route was not called: whether an ask naming a job the policy does not map is refused at issue is NOT measured"
    return 0
  fi
  local stamp ctl_run bad_run wrong_job saved
  stamp=$(date -u +%Y%m%d-%H%M%S)
  # A run id's own shape (task.ValidRunID): the route refuses any other first.
  ctl_run="${stamp}-$(od -An -N2 -tx1 /dev/urandom | tr -d ' \n')"
  bad_run="${stamp}-$(od -An -N2 -tx1 /dev/urandom | tr -d ' \n')"
  wrong_job="fugaro-p-chk981-nosuch"
  # The ticket route admits a person on the launcher roster; every other route
  # below is a run's.
  saved=$CALLER_TOK
  CALLER_TOK=$PERSON_TOK
  reader ticketbody "$SLUG" "$ctl_run" "$PROFILE_JOB_ACCOUNT" "$JOB" "$WORKFLOW_NAME" "fugaro/${ctl_run}" 3600 "$REPO_NAME" \
    >"$SCRATCH/ticket-ctl.json"
  chmod 600 "$SCRATCH/ticket-ctl.json"
  say "asking the ticket route for the mapping's job ${JOB} (the control)"
  if ! call_service "$TICKET_PATH" "$SCRATCH/ticket-ctl.json"; then
    CALLER_TOK=$saved
    fact ticket UNVERIFIED "the control call to ${SVCURL}${TICKET_PATH} did not get an answer from the service (its own line is above), so whether a wrong job name is refused at issue is NOT measured"
    return 0
  fi
  local ctl_status=$STATUS ctl_code="" ctl_detail=""
  [ "$ctl_status" = 200 ] || { ctl_code=$(refusal_code); ctl_detail=$(one_line "$(refusal_message)"); }
  reader ticketbody "$SLUG" "$bad_run" "$PROFILE_JOB_ACCOUNT" "$wrong_job" "$WORKFLOW_NAME" "fugaro/${bad_run}" 3600 "$REPO_NAME" \
    >"$SCRATCH/ticket-bad.json"
  chmod 600 "$SCRATCH/ticket-bad.json"
  say "asking the ticket route for a job the policy does not map (${wrong_job})"
  if ! call_service "$TICKET_PATH" "$SCRATCH/ticket-bad.json"; then
    CALLER_TOK=$saved
    fact ticket UNVERIFIED "the second call to ${SVCURL}${TICKET_PATH} did not get an answer from the service (the control answered ${ctl_status}), so this claim is NOT measured"
    return 0
  fi
  local bad_status=$STATUS bad_code="" bad_detail=""
  [ "$bad_status" = 200 ] || { bad_code=$(refusal_code); bad_detail=$(one_line "$(refusal_message)"); }
  CALLER_TOK=$saved
  if [ "$ctl_status" != 200 ]; then
    local why
    why="the ticket route refused the CONTROL — the same ask naming ${JOB}, the job this repository's own runs are placed on, with the account every profile job's runs claim from — with ${ctl_status} ${ctl_code}: ${ctl_detail}"
    case "$ctl_code" in
    no_launch_scope | caller_not_admitted | not_served)
      fact ticket UNVERIFIED "${why}. Your identity holds no launch scope on ${REPO_NAME} (R4), or the ask's slug is not one this installation serves, so the route never reached the job's mapping and the second ask was not judged either (it answered ${bad_status}). This claim is about the mapping and not about the roster"
      ;;
    *)
      fact ticket UNVERIFIED "${why}. What the second ask met is therefore not attributable to the job name, and this claim is NOT measured (the second ask answered ${bad_status})"
      ;;
    esac
    return 0
  fi
  if [ "$bad_status" = 200 ]; then
    fact ticket FAIL "the ticket route ISSUED a ticket for an ask naming ${wrong_job}, while the job this repository's own runs are placed on is ${JOB}: an ask naming a job no (profile, entry) of the published policy derives for this repository and workflow has to be refused at issue (RS1). The ticket's secret is in a shell variable and is not printed. A record was written for the run id ${bad_run} and no run claims it: it is inert and it expires. The control, naming ${JOB}, was issued the same way — that record is this check's own for ${ctl_run}, unclaimed and expiring, which is what makes the refusal attributable to the name"
    return 0
  fi
  fact ticket PASS "the ticket route refused an ask naming the job ${wrong_job} with ${bad_status} ${bad_code} — $(one_line "$bad_detail") — while the CONTROL, the same ask naming ${JOB}, the job this repository's own runs are placed on, was issued a ticket of the same shape: the refusal is the job name's and not the ask's or the caller's, and it is made at ISSUE, so nothing was written for the run id ${bad_run} and no run was launched to claim it. The control's own record (run id ${ctl_run}) is this check's, is unclaimed, and expires"
}

# ------------------------------------------------------------------ the check

say "${PROG}: reading the run identity's boundary on ${NAME:-${REPO}} (--help for the flags)"

SVC=""
SVCURL=""
SVC_FPROJ=""
GCLOUD_PROJECT=""
REGION=""
FPROJ=""
FB=""
SIGNER=""
FIREKEY=""
SLUG=""
REPO_NAME=""
OTHER_SLUG=""
OTHER_REPO=""
BUCKET=""
CANDIDATES=""
APPID=""
JOB=""
JOB_SA=""
JOB_PROFILE=""
PROFILE_JOB_ACCOUNT=""
JOBS_COUNT=""
JOBS_LIST=""
RUNS_SEEN=""
WORKFLOW_NAME=""
BRANCH=""
RUNTOK_X=""
RUNTOK_Y=""


step_premise
step_caller
if [ -n "$CALLER_TOK" ]; then
  RUN=${RUN:-$(date -u +%Y%m%d-%H%M%S)-c981}
  BRANCH="fugaro/${RUN}"
  if identity RUNTOK_X "$SLUG" "$RUN" "$REPO_NAME"; then
    identity RUNTOK_Y "$OTHER_SLUG" "$RUN" "$OTHER_REPO" ||
      say "the run identity of ${OTHER_SLUG} could not be minted and exchanged (the lines above name which half failed)"
  else
    say "the run identity of ${SLUG} could not be minted and exchanged (the lines above name which half failed)"
  fi
fi
if [ -z "$CALLER_TOK" ]; then
  fact storage UNVERIFIED "the caller identity could not be read (the caller row names why), so no run identity was minted and the storage route was not called"
  fact mint UNVERIFIED "the caller identity could not be read (the caller row names why), so no run identity was minted and the git route was not called"
  fact secrets UNVERIFIED "the caller identity could not be read (the caller row names why), so no run identity was minted and the workflow-secrets route was not called"
  fact isolation UNVERIFIED "the caller identity could not be read (the caller row names why), so no probe execution was launched and the isolation repository-controlled code is given is NOT measured"
elif [ -z "$RUNTOK_X" ]; then
  fact storage UNVERIFIED "the run identity of ${SLUG} could not be minted and exchanged, so the storage route was not called and its boundary is NOT measured (the lines above name which half failed)"
  fact mint UNVERIFIED "the run identity of ${SLUG} could not be minted and exchanged, so the git route was not called (the lines above name which half failed)"
  fact secrets UNVERIFIED "the run identity of ${SLUG} could not be minted and exchanged, so the workflow-secrets route was not called (the lines above name which half failed)"
  step_isolation
else
  step_storage
  step_mint
  step_secrets
  step_isolation
fi
step_ticket

REACHED_END=yes
