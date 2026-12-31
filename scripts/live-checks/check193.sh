#!/usr/bin/env bash
# Check 193 — a repository's Claude call through the credentials service is
# served an OAuth account first, the Anthropic key second, and never a provider
# key.
#
# What it measures is one thing and it is a live answer: a run of a sandbox
# repository is served by the credentials service out of the installation's own
# bundle, and the credential the service's OWN audit line names for a model call
# is an OAuth account (a Claude subscription token, tier A) where the
# installation has one to serve and the project's Anthropic key
# (`anthropic-api-key`, tier B) otherwise — never a provider's key (tier C) for
# a Claude model. Nothing offline settles it: what answered a call is the
# service's `credsvc: audit` line and nothing else, and the per-repository auth
# setting the check used to read (`creds/repoauth/<slug>`) is gone — a Claude
# call is routed for the whole installation, so there is no record to narrow it
# by and this check reads none.
#
# Usage:      bash scripts/live-checks/check193.sh
#             bash scripts/live-checks/check193.sh --dry-run   (prints the plan
#             and calls NOTHING: no gcloud, no fugaro)
# Needs:      bash, mktemp, python3, gcloud (authenticated as you: read Cloud
#             Logging) and fugaro. Nothing is installed and nothing is fetched.
# Where:      installation `fugaro` ONLY — project fugaro-dev, region us-east5.
#             Both are HARD-CODED in this file and never read from `gcloud
#             config get-value project`, and `fugaro doctor` must answer that
#             this is the fugaro-dev installation: a check that read the project
#             from the environment could be pointed at another installation by a
#             stray config, and this one must never be. Never belong.
# Creates:    two throwaway runs in the SANDBOX repositories, their branches and
#             pull requests, which **stay on those repositories**: this check
#             deletes no branch and closes no pull request, and their rows are
#             yours to settle. It writes nothing into any repository and nothing
#             into the installation: no node is written and no credential is
#             minted.
# Costs:      wall clock, not money: about 30–40 minutes per run at the
#             terminal. Every model call of those runs is answered by the
#             credentials service, which is the subject of the check.
# Runs:       by YOU. No agent runs any step of it: what it measures is a live
#             installation. Its own test (check193_test.sh) drives it against
#             fake tools only.
# Cleanup:    the scratch directory, and nothing else — this check creates no
#             cloud resource. It runs from the exit trap too, so a Ctrl-C leaves
#             nothing of the check's behind.
# Output:     progress on stderr, ONE block on stdout headed CHECK 193 RESULT,
#             then ... RESULT END (exit N) — to copy back to the coordinator, and
#             nothing else. Exit 0: every criterion that was measured held. 1: a
#             measured criterion did not hold, or a guard stopped the check
#             before it could run. 2: an internal error ended the check. In the
#             block, a row the check could not measure reads `INFO`, and a row
#             the run never reached reads `INFO — not reached`: neither is a
#             FAIL, because a FAIL is the installation being wrong and a row
#             nobody measured is not that.
#
# A NOTE ON WHAT IS NEVER PRINTED: no token, no key, no credential value and no
# authorization header. Every fact below is a NAME — a credential's name, an
# account's name, a job's name — and every line the service writes and this
# check reads is reduced to a short plain-word shape before it is printed. This
# check mints no credential of its own at all.
#
# Knobs, every one with a default so an unset shell runs it as written:
# CHECK193_REPOS (the two sandbox repositories, `<one>,<two>`; default
# `dimipaun/fugarosandbox,edgeappinc/fugarosandbox`. An empty value is refused
# with the line that names what to export), CHECK193_RUN_ID (the run id base;
# default today's UTC date and time), CHECK193_RUN_SECONDS (how long a run is
# waited for; default 2400), CHECK193_POLL_SECONDS, CHECK193_LOG_WAIT_SECONDS,
# CHECK193_LOG_POLL_SECONDS, CHECK193_LOG_AGE, CHECK193_LOG_LIMIT,
# CHECK193_DRY_RUN and CHECK193_KEEP_SCRATCH. None of them can point this check
# at another project or another region: those two are constants in this file.
#
# -E (errtrace) as well as -e: without it a command that fails inside a command
# substitution ends the shell with a bare exit 1 and NO error trap — the block
# would print later rows as `INFO — not reached` and the owner would get no line
# saying where the run broke. With it, every such failure reaches on_error and
# ends as one that could not run (exit 2).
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

# stop REASON: records a FAILed fact and ends the run. A guard stop is a reason
# this check could not run, which is a different thing from a row the check
# could not measure — a row is INFO — so it is the `aborted` FAIL that carries
# it and the verdict it earns is exit 1. The EXIT trap prints the block and
# removes the scratch directory.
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

# info: a row this check could NOT measure, for a reason that is the state it
# found rather than a break — no line of the run's own to read, the key serving
# where no account was there to serve. It reads INFO and never FAIL, because a
# FAIL means the installation is wrong: a row nobody could measure is not that,
# and reading it as one would make this check fail on its own staleness.
info() { # info KEY "detail"
  fact "$1" INFO "$2"
}

on_error() {
  trap - ERR
  local line=${BASH_LINENO[0]:-?}
  say "an internal error ended this check at line $line"
  exit 2
}

# ---------------------------------------------------------------- requirements
need() { command -v "$1" >/dev/null 2>&1 || die "Check 193 needs '$1' on PATH and it is not there${2:+ ($2)}"; }
need_tools() {
  need bash
  need mktemp
  need python3 "every gcloud and fugaro document below is read by the reader in the scratch directory"
  need gcloud
  need fugaro
}

# ------------------------------------------------------------- scratch + trap
SCRATCH=""
SCRATCH_MARKER=".chk193-mine"
SCRATCH_REMOVED=no
SCRATCH_KEPT=no
PRINTED=""
FACTS_CAPTURED=""
CLEANUP_RUNNING=no

scratch_up() {
  SCRATCH=$(mktemp -d "${TMPDIR:-/tmp}/chk193.XXXXXXXX") || die "Check 193 cannot make a scratch directory"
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
    # A guard stop leaves this empty and there is nothing to refuse: saying
    # "refusing to remove a scratch directory of ''" for a run that never made
    # one reads like a cleanup that went wrong. The guard stays for the two
    # paths that do mean trouble: a bare "/" and the owner's home directory.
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
    # The knob docs/secrets-brokering/check193-steps.md tells the owner to set to
    # read what the check wrote is not a directory that could not be removed:
    # the row below says which of the two it is, and only the second is a FAIL.
    SCRATCH_KEPT=yes
    say "keeping $SCRATCH (CHECK193_KEEP_SCRATCH is set)"
    return 0
  fi
  rm -rf "$SCRATCH" 2>/dev/null || true
  if [ ! -e "$SCRATCH" ]; then SCRATCH_REMOVED=yes; fi
}

# restore: what this check created, undone. There is nothing of this check's in
# the installation or the project — the runs it launches live on the sandbox
# repositories and their rows are the owner's to settle, exactly as Check 191's
# are — so this row is about the one thing that COULD have been left: the
# scratch directory, which is removed by remove_scratch and read back there.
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
    facts="${facts}"$'\n'"scratch-removed|PASS|kept on request (CHECK193_KEEP_SCRATCH is set), at $SCRATCH"
  else
    facts="${facts}"$'\n'"scratch-removed|$([ "$SCRATCH_REMOVED" = yes ] && echo PASS || echo FAIL)|the scratch directory $([ "$SCRATCH_REMOVED" = yes ] && echo "is gone" || echo "is still there, at $SCRATCH")"
  fi
  # The verdict: a FAIL means a criterion that did not hold, and nothing else
  # does. An INFO row is a row nobody could measure and leaves the verdict where
  # it is; an internal error (exit 2) keeps its own code.
  local key
  for key in $(printf '%s\n' "$facts" | sed -n 's/^\([^|]*\)|FAIL|.*/\1/p'); do
    if [ "$status" = 0 ]; then status=1; fi
    break
  done
  if [ -z "$PRINTED" ]; then
    PRINTED=1
    print_block "$facts" "$status"
  fi
  exit "$status"
}

# redact: what a gcloud or fugaro message may carry back into the block, which
# is pasted into a pull request. A credential-shaped run of characters goes,
# whatever it is. No token of this check's ever reaches a message it prints, and
# this is the second line of that defence rather than the first.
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

# write_reader installs the one file that reads the two documents this check
# takes — the service's own audit lines and a run's listing row — so that no
# reading of a JSON shape is spelled twice in this script and none of them is
# done in bash.
write_reader() {
  cat >"$SCRATCH/reader.py" <<'PY'
#!/usr/bin/env python3
"""Check 193's reader: one file, one reading per subcommand, no credential in
any of them.

audit  argv: the service's lines' file, a run id. One line per `credsvc: audit`
       event of that run: `audit=<status>|<credential>|<tier>|<purpose>`. The
       credential and the tier are the NAME and the TIER of the credential the
       service used — never a value: a model call is `purpose=forward`, its
       credential is `anthropic-api-key` at tier B (the project's paid key) or
       an OAuth account's own name at tier A (the account itself, `default` for
       the unsuffixed token and the bare account name for a named one, which is
       the name internal/credsvc's bundle loader holds that credential under),
       and tier C is a provider's key.
judge  argv: the service's lines' file, the run's own `model call` lines' file, a
       run id, the limit both were read with. The audit line names no model, so
       the tier is judged by counting: the service writes one ok `forward` line
       per call it answers, and the run's gateway one `model call` line, with
       the model, per call it made. Neither retries a call on its own, and the
       gateway answers a routed model's token count itself. `verdict=fail` when
       fewer account or Anthropic-key lines exist than Claude calls answered
       200, or more other lines than calls to other models; `unread` when the
       run's lines are missing or either read was cut at the limit.
       shortcut: counts only, so a Claude call on a provider's key hides when a
       Claude token count and a refused call to another model both cover for
       it; pair the lines per call if the audit line ever names the model.
run    argv: the listing's file, a run id. Prints that run's row field by field,
       `found=no` when the listing does not hold it.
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
            print("audit=%s|%s|%s|%s" % (
                word(p.get("status"), 40),
                word(p.get("credential"), 80),
                word(p.get("tier"), 8),
                word(p.get("purpose"), 40)))
elif cmd == "judge":
    want, limit = sys.argv[4], int(sys.argv[5])
    audit, calls = load(sys.argv[2]) or [], load(sys.argv[3]) or []
    ours = other = 0
    for entry in audit:
        p = entry.get("jsonPayload") or {}
        if (p.get("run"), p.get("msg") or p.get("message"), p.get("purpose"), p.get("status")) != (want, "credsvc: audit", "forward", "ok"):
            continue
        if p.get("tier") == "A" or (p.get("credential"), p.get("tier")) == ("anthropic-api-key", "B"):
            ours += 1
        else:
            other += 1
    claude = answered = rest = 0
    for entry in calls:
        p = entry.get("jsonPayload") or {}
        if (p.get("run_id"), p.get("message")) != (want, "model call"):
            continue
        if "claude" in str(p.get("model")).lower():
            claude += 1
            answered += p.get("status") == 200
        else:
            rest += 1
    if not claude + rest or max(len(audit), len(calls)) >= limit:
        verdict = "unread"
    elif ours < answered or other > rest:
        verdict = "fail"
    else:
        verdict = "pass"
    print("verdict=%s\ncounts=%d Claude calls answered, %d lines naming an account or the Anthropic key; %d calls to other models, %d lines naming another credential" % (
        verdict, answered, ours, rest, other))
elif cmd == "run":
    want = sys.argv[3]
    for row in rows(sys.argv[2]):
        if not isinstance(row, dict) or row.get("run_id") != want:
            continue
        print("found=yes")
        for key in ("run_id", "status", "terminal", "outcome", "pushed", "pr", "repo"):
            if key in row:
                v = row[key]
                if isinstance(v, bool):
                    v = "yes" if v else "no"
                print("%s=%s" % (key, word(v, 60)))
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
PY
  chmod 700 "$SCRATCH/reader.py"
}

# --------------------------------------------------------------- the guards
guard_xtrace() {
  if [ "$XTRACE_AT_START" = yes ]; then
    say "this shell was started with tracing on (-x, or xtrace in SHELLOPTS/BASHOPTS), which would print every command this check runs into the log you would then paste"
    stop "this shell is tracing (bash -x). Run it without -x: bash scripts/live-checks/check193.sh -- the check prints its own RESULT block, so a trace is not needed to report a failure"
  fi
  fact xtrace PASS "this shell is not tracing, so no trace of this run can carry a command's environment into the block you paste"
}

# guard_agent_session: this check is the owner's, and the runs it launches are
# real runs of a real installation. The loop is the five markers that say an
# agent, and not a person, is driving this shell (agentenv.AgentMarkers).
# agentenv.Markers holds a sixth, CLAUDE_CODE_SSE_PORT, and it is not one of
# those: it says this shell sits in an editor's terminal, where the person is
# still the one typing, so refusing on it would lock you out of this check in
# your own editor. It is DROPPED from this script's environment instead.
guard_agent_session() {
  local marker="" name
  for name in CLAUDECODE CLAUDE_CODE_ENTRYPOINT CLAUDE_CODE_REMOTE CURSOR_AGENT AI_AGENT; do
    if [ -n "${!name:-}" ]; then marker="$name"; break; fi
  done
  if [ -n "$marker" ]; then
    stop "$marker is set, so this is a coding agent's session: Check 193 launches real runs and is yours to run at your own terminal. No agent runs any step of it"
  fi
  unset CLAUDE_CODE_SSE_PORT
  fact agent-session PASS "no coding agent's marker is set (CLAUDECODE and the like): this is your own session, which is the one this check is written for. The editor extension's own marker (CLAUDE_CODE_SSE_PORT) is dropped from this script's environment rather than refused: it says this shell sits in an editor's terminal, not that an agent is driving it"
}

guard_project() {
  # The project and the region are hard-coded, never read from `gcloud config`.
  # Check 193 is a reading on ONE installation: run anywhere else and every line
  # below is about a service and repositories of another project, which is why
  # this stops rather than warns.
  local doctor_out v
  # --all, because the `project:` line is part of doctor's informational tail:
  # the default view prints its pointer lines and stops, so a guard reading the
  # plain view finds no project line at all and stops every run with "this is
  # not the fugaro-dev installation".
  doctor_out=$(fugaro doctor --project fugaro --all || true)
  if ! grep '^project: .*(GCP fugaro-dev,' <<<"$doctor_out" >/dev/null; then
    stop "this is not the fugaro-dev installation: fugaro doctor --project fugaro --all printed no 'project: ... (GCP fugaro-dev,' line. Either this is not the fugaro-dev installation, or --project fugaro disagrees with this checkout's project:, or doctor itself failed (doctor is not offline: it needs usable credentials). Run 'fugaro doctor --project fugaro --all' here yourself and read its output before going on — this check runs on the sandbox installation only, never belong"
  fi
  v=$(fugaro version 2>/dev/null | head -n 1 || true)
  case "$v" in
  dev | *-dev* | *dirty*)
    fact "fugaro-version" FAIL "$v — a development build is not the release this check is about: a checkout build resolves no released credentials-service image to deploy. Install the release under test and run it again"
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
  */*/* | /* | */ | "") stop "$knob must be <workspace>/<repository> and it is '$repo'" ;;
  esac
  # A value with no slash at all (`acme`) is not caught by the shapes above: a
  # repository is always <workspace>/<repository>, and a workspace alone would be
  # passed to `fugaro run --repo` as if it were one.
  case "$repo" in
  */*) ;;
  *) stop "$knob must be <workspace>/<repository> and it is '$repo'" ;;
  esac
  owner=${repo%%/*}
  case "$owner" in
  belong) stop "$repo names the owner's own workspace ($owner): this check runs against sandbox repositories of the fugaro-dev installation and nothing else, never belong" ;;
  esac
}

guard_inputs() {
  # Every value has a default; an empty one is refused with the line that says
  # what to export. The two repositories are the sandbox pair — one GitHub, one
  # Bitbucket — and the order is a convenience: the check reads each run's own
  # lines, so a swapped order is not a finding.
  [ -n "$REPOS_RAW" ] || stop "CHECK193_REPOS is empty: export CHECK193_REPOS=<workspace>/<repository>,<workspace>/<repository> (the two sandbox repositories, default ${DEFAULT_REPOS})"
  local a b rest
  a=${REPOS_RAW%%,*}
  rest=${REPOS_RAW#*,}
  if [ "$rest" = "$REPOS_RAW" ]; then
    stop "CHECK193_REPOS must name TWO repositories separated by a comma and it names one ('${REPOS_RAW}'): export CHECK193_REPOS=<workspace>/<repository>,<workspace>/<repository>"
  fi
  b=${rest%%,*}
  case "$rest" in
  *,*) stop "CHECK193_REPOS names more than two repositories ('${REPOS_RAW}'): exactly two sandbox repositories are read, and export CHECK193_REPOS=<workspace>/<repository>,<workspace>/<repository>" ;;
  esac
  a=$(printf '%s' "$a" | tr -d '[:space:]')
  b=$(printf '%s' "$b" | tr -d '[:space:]')
  guard_one_repo "$a" CHECK193_REPOS
  guard_one_repo "$b" CHECK193_REPOS
  [ "$a" != "$b" ] || stop "CHECK193_REPOS names ${a} twice: the two sandbox repositories are two different repositories"
  REPO_ONE=$a
  REPO_TWO=$b
  fact repos PASS "$(printf '%s and %s' "$REPO_ONE" "$REPO_TWO") (the two sandbox repositories a run of each is launched in; never belong)"
}

# ------------------------------------------------------------- the run helpers
# run_id LABEL: the id the LABEL run is launched under. `fugaro run` admits one
# shape and only one (task.ValidRunID: ^[0-9]{8}-[0-9]{6}-[0-9a-f]{4}$), so the
# base — today's UTC date and a time — is followed by four hex characters, one
# value per label, which is what tells this check's runs apart in the listing
# and in the service's own lines.
run_id() {
  case "$1" in
  one) printf '%s-0193' "$RUN_BASE" ;;
  two) printf '%s-0194' "$RUN_BASE" ;;
  *) die "Check 193 has no run id for the label '$1'" ;;
  esac
}

# task_write FILE LABEL RID: the throwaway task. Its first line is the
# `# Task:` line `fugaro watch` and the pull request title come from, and what
# it asks for is the smallest thing that makes a run commit and open a pull
# request — which is what puts its model calls through the credentials service,
# the subject of this check. It is written by the FILE argument and never by a
# here-document on a command line (CLAUDE.md: an unquoted heredoc runs any
# backticked text).
task_write() { # task_write FILE LABEL RID
  {
    printf '# Task: Check 193 — the %s run (%s)\n\n' "$2" "$3"
    printf 'Add one line to `CHK193.md` at the repository root:\n\n'
    printf '    check 193 %s %s\n\n' "$2" "$3"
    printf 'Commit it on your own branch and open a pull request for it, then stop.\n'
    printf 'Change nothing else in the repository.\n'
  } >"$1"
}

# launch_into REPO LABEL RID TASKFILE: one throwaway run, printed as its
# terminal row. `fugaro run` returns AT LAUNCH, so the row is polled for by run
# id until the listing's own `terminal` word is yes — a reading taken straight
# after a launch is an in-flight row, which is not an answer about the
# credentials service. A failure to launch or to read the row is not printed as
# a row: the reason goes to the launch-err file, which the caller's fact reads
# with launch_err. It is a FILE and not a variable because the callers read the
# row through a command substitution — `row=$(launch_into ...)` — and a variable
# set in there is set in a subshell: the caller would print a row with an empty
# reason, which is a row the owner cannot act on.
launch_into() {
  local repo=$1 label=$2 rid=$3 task=$4 rc=0 waited=0 row=""
  printf '%s' "" >"$SCRATCH/launch-err"
  say "launching the ${label} run (${rid}) in ${repo} — it goes on in the cloud"
  fugaro run --repo "$repo" --project fugaro --run-id "$rid" \
    --title "Check 193: ${label}" \
    --task-file "$task" --json >"$SCRATCH/run-$label.json" 2>"$SCRATCH/run-$label.err" || rc=$?
  if [ "$rc" -ne 0 ]; then
    printf '%s' "fugaro run for the ${label} run (${rid}) exited ${rc} and never launched one: $(last_lines "$SCRATCH/run-$label.err")" >"$SCRATCH/launch-err"
    return 1
  fi
  while :; do
    row=""
    if fugaro runs ls --repo "$repo" --project fugaro --no-cache --json >"$SCRATCH/rows-$label.json" 2>>"$SCRATCH/run-$label.err"; then
      row=$(reader run "$SCRATCH/rows-$label.json" "$rid" || true)
    fi
    if [ "$(field_of found "$row")" = yes ] && [ "$(field_of terminal "$row")" = yes ]; then break; fi
    if [ "$waited" -ge "$RUN_SECONDS" ]; then break; fi
    sleep "$POLL_SECONDS"
    waited=$((waited + POLL_SECONDS))
  done
  printf '%s\n' "$row" >"$SCRATCH/row-$label"
  if [ "$(field_of found "$row")" != yes ]; then
    printf '%s' "the ${label} run (${rid}) does not appear in 'fugaro runs ls --repo ${repo}' after ${waited}s: it was launched but its row is not in the listing, so nothing about it is read" >"$SCRATCH/launch-err"
    return 1
  fi
  if [ "$(field_of terminal "$row")" != yes ]; then
    printf '%s' "the ${label} run (${rid}) had not reached a final status after ${waited}s: status=$(field_of status "$row"). A row still in flight is not an answer about the credentials service — raise CHECK193_RUN_SECONDS, or read that run's row yourself" >"$SCRATCH/launch-err"
    return 1
  fi
  printf '%s\n' "$row"
}

# launch_err: the reason the last launch_into call could not produce a row, as
# that call wrote it (see launch_into).
launch_err() { cat "$SCRATCH/launch-err" 2>/dev/null || true; }

# audit_read RID OUT: the run's service lines, retried while Cloud Logging
# catches up — ingestion lags the request by seconds, and a reading taken
# immediately is an empty answer about a service that did serve. The loop runs
# until at least one line of this run's own is in the file or LOG_WAIT_SECONDS
# is up, and the answer the caller reads is the last one taken.
#
# The read distinguishes "the service wrote no line" from "the read did not
# answer": it returns 0 only when the last read answered, and 1 when it did not,
# writing the row text for it beside the file it is about (OUT.unread). A
# caller that took a failed read for the service's silence would read an absent
# line as the answer it is looking for, and every row below is read off those
# lines.
audit_read() {
  local rid=$1 out=$2 waited=0 filter rc=0
  filter='resource.type="cloud_run_revision" resource.labels.service_name="fugaro-credentials" jsonPayload.run="'"$rid"'"'
  while :; do
    rc=0
    gcloud logging read "$filter" --project="$P" --freshness="$LOG_AGE" \
      --limit="$LOG_LIMIT" --format=json >"$out" 2>"$SCRATCH/audit.err" || rc=$?
    if [ "$rc" -eq 0 ] && grep -q '^audit=' <<<"$(reader audit "$out" "$rid")"; then return 0; fi
    if [ "$waited" -ge "$LOG_WAIT_SECONDS" ]; then
      if [ "$rc" -eq 0 ]; then return 0; fi
      printf '%s' "the service's own lines for the run (${rid}) could not be read: 'gcloud logging read' exited ${rc} and printed: $(last_lines "$SCRATCH/audit.err"). Every row read off those lines is read off what the service wrote for that run, and a read that did not answer is NOT the service having written no line: nothing here says whether that run was served or not served. Read the log yourself ('gcloud logging read' with that run's id) and run this check again" >"$out.unread"
      return 1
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

# served_of LINES RID: `<credential>|<tier>` for each model call the service
# answered.
served_of() {
  reader audit "$1" "$2" | sed -n 's/^audit=ok|\([^|]*\)|\([^|]*\)|forward$/\1|\2/p'
}

# tier_judge RID LINES: the reader's `judge` for one run, over the run's own
# `model call` lines and a fresh read of the service's. Anything but a pass is
# read again until LOG_WAIT_SECONDS is up: a line not ingested yet is not a call
# nobody answered. Returns 1, with the reason in LINES.unread, when a read failed.
tier_judge() {
  local rid=$1 lines=$2 waited=0 rc judged
  while :; do
    audit_read "$rid" "$lines" || return 1
    rc=0
    gcloud logging read 'jsonPayload.run_id="'"$rid"'" jsonPayload.message="model call"' --project="$P" \
      --freshness="$LOG_AGE" --limit="$LOG_LIMIT" --format=json >"$lines.calls" 2>"$SCRATCH/calls.err" || rc=$?
    if [ "$rc" -eq 0 ]; then
      judged=$(reader judge "$lines" "$lines.calls" "$rid" "$LOG_LIMIT")
      if [ "$(field_of verdict "$judged")" = pass ]; then break; fi
    fi
    if [ "$waited" -ge "$LOG_WAIT_SECONDS" ]; then break; fi
    sleep "$LOG_POLL_SECONDS"
    waited=$((waited + LOG_POLL_SECONDS))
  done
  if [ "$rc" -ne 0 ]; then
    printf '%s' "the run's own 'model call' lines (${rid}) could not be read: 'gcloud logging read' exited ${rc}: $(last_lines "$SCRATCH/calls.err")" >"$lines.unread"
    return 1
  fi
  printf '%s\n' "$judged"
}

# ------------------------------------------------------------------ the steps
# step_run REPO LABEL: one throwaway run of one repository, and the service's
# own lines for it. Four rows are read and they are one reading: the run reached
# a FINAL status that is not a failure (it committed and opened its pull
# request, which is only possible if its model calls were answered), the service
# wrote a `forward` line for it at all (an installation whose runs are answered
# by the service writes one per model call), every CLAUDE call was served an
# OAuth account (tier A) or the project's Anthropic key (`anthropic-api-key`,
# tier B) and never a provider's key — tier C, or a credential that is neither,
# which is right for a call to another model (tier_judge) —
# and, where the run's lines name an account at all, an account was served.
#
# The account-first half is read as the OBSERVATION and never as a rule this
# check can hold the installation to: whether an account was AVAILABLE to this
# repository's calls is its own admission (an account that does not admit the
# repository is skipped, and the key serves instead), and nothing this check can
# read says which of the two it was — so a run served the key alone is INFO and
# not a FAIL. What IS a finding is the credential the lines name: a provider key
# on a Claude call is the rule the check exists for.
step_run() { # step_run REPO LABEL
  local repo=$1 label=$2 task rid row status lines served named accounts judged
  task=$SCRATCH/task-$label.md
  rid=$(run_id "$label")
  task_write "$task" "$label" "$rid"
  if ! row=$(trap exit ERR; launch_into "$repo" "$label" "$rid" "$task"); then
    info "run-$label" "$(launch_err)"
    info "served-$label" "$(launch_err)"
    info "account-$label" "$(launch_err)"
    return 0
  fi
  status=$(field_of status "$row")
  case "$status" in
  succeeded)
    fact "run-$label" PASS "the ${label} run (${rid}) of ${repo} ended '${status}' (outcome=$(field_of outcome "$row"), pull request $(field_of pr "$row"))"
    ;;
  *)
    fact "run-$label" FAIL "the ${label} run (${rid}) of ${repo} ended '${status}' and no pull request was opened: $(field_of halt_detail "$row")$(field_of reason "$row") — a repository's model calls are answered by the credentials service, so a run that could not finish is the service not serving it. Read 'fugaro runs show ${rid} --repo ${repo}' and the service's own lines for it, then run this check again"
    ;;
  esac
  lines=$SCRATCH/audit-$label.json
  # Both rows below are read off the service's own lines for this run, so a read
  # that did not answer leaves them INFO rather than FAILed: the run's own row
  # above already carries why it ended as it did, and nothing here is a finding
  # about the credentials service (audit_read).
  if ! audit_read "$rid" "$lines"; then
    info "served-$label" "$(audit_unread "$lines")"
    info "account-$label" "$(audit_unread "$lines")"
    return 0
  fi
  # The run's MODEL calls: purpose `forward`, which is the one purpose a proxied
  # model call is recorded with. A `git`/`bitbucket-api` line is the run's own
  # git traffic, carries the bundle's provider token and is not a model call at
  # all, so it is not read here (and it has no tier).
  served=$(served_of "$lines" "$rid")
  judged=""
  # Another credential is right for another model and wrong for a Claude one.
  if [ -n "$served" ] && grep -v '|A$' <<<"$served" | grep -v '^anthropic-api-key|B$' >/dev/null; then
    if ! judged=$(trap exit ERR; tier_judge "$rid" "$lines"); then
      info "served-$label" "$(audit_unread "$lines")"
      info "account-$label" "$(audit_unread "$lines")"
      return 0
    fi
    served=$(served_of "$lines" "$rid")
  fi
  accounts=$(printf '%s\n' "$served" | sed -n 's/^\(.*\)|A$/\1/p' | sort -u | tr '\n' ' ' | sed 's/ *$//' || true)
  named=$(printf '%s\n' "$served" | tr '\n' ' ' | sed 's/ *$//' || true)
  if [ -z "$served" ]; then
    info "served-$label" "the service wrote no 'forward' line for the ${label} run (${rid}) of ${repo}, so no model call of it is read: the run's own row above says how it ended, and the service's lines for it are what this row is read off. Read 'gcloud logging read' for that run and run this check again"
    info "account-$label" "the service wrote no 'forward' line for the ${label} run (${rid}), so no account is read: see the served row"
    return 0
  fi
  case "$(field_of verdict "$judged")" in
  fail)
    fact "served-$label" FAIL "a Claude call of the ${label} run (${rid}) of ${repo} was served neither an OAuth account (tier A) nor the project's Anthropic key (anthropic-api-key, tier B): $(field_of counts "$judged"). The credentials it named: ${named:0:400}"
    return 0
    ;;
  unread)
    info "served-$label" "the ${label} run (${rid}) of ${repo} was served another credential, and its own 'model call' lines are missing or were cut at ${LOG_LIMIT}, so no call's model is known: raise CHECK193_LOG_LIMIT or read them yourself"
    info "account-$label" "see the served row"
    return 0
    ;;
  esac
  if ! grep -E '\|A$|^anthropic-api-key\|B$' <<<"$served" >/dev/null; then
    info "served-$label" "the ${label} run (${rid}) of ${repo} made no Claude call the service answered, so there is no tier to judge: $(field_of counts "$judged")"
    info "account-$label" "see the served row"
    return 0
  fi
  fact "served-$label" PASS "every Claude call of the ${label} run (${rid}) of ${repo} was served an OAuth account (tier A) or the project's Anthropic key (anthropic-api-key, tier B), never a provider's key${judged:+: $(field_of counts "$judged")}. The credentials it named: ${named:0:400}"
  if [ -z "$accounts" ]; then
    info "account-$label" "the ${label} run (${rid}) of ${repo} was served by the Anthropic key ALONE (no tier-A line of its own): the fallback, which is what a call no account admits takes. Whether an OAuth account was available to this repository's calls is its own admission and is not read here, so this is a row the check cannot measure and not a finding. The credentials it named: ${named:0:400}"
    return 0
  fi
  fact "account-$label" PASS "the ${label} run (${rid}) of ${repo} was served an OAuth account first: the tier-A lines of its own name ${accounts}, and the Anthropic key answered only where a call was not an account's — a Claude call takes an account where one is available and the key otherwise, and no per-repository auth setting decides it"
}

# ---------------------------------------------------------------------- 193
run_193() {
  step_run "$REPO_ONE" one
  step_run "$REPO_TWO" two
}

# print_plan: what a real run would run, in order. Printed by --dry-run, which
# runs NOTHING: no gcloud and no fugaro is called, so this mode is safe on a
# machine with no credentials at all.
print_plan() {
  say "dry run: NOTHING below was run, and no tool was called at all — not gcloud, not fugaro. A real run would first check that this is the fugaro-dev installation (fugaro doctor --project fugaro --all, and that fugaro version is not a development build) and that this is your own session, then:"
  say "  [network, writes] fugaro run --repo ${REPO_ONE} --project fugaro --run-id <today>-0193 --title 'Check 193: one' --task-file <task> --json  (one throwaway run: it writes one line to CHK193.md, commits and opens a pull request)"
  say "  [network] fugaro runs ls --repo ${REPO_ONE} --no-cache --json  (its row, polled until terminal)"
  say "  [network] gcloud logging read 'resource.type=\"cloud_run_revision\" resource.labels.service_name=\"fugaro-credentials\" jsonPayload.run=\"<run id>\"' --project=${P} --format=json  (the service's own credsvc: audit lines: for a model call, purpose=forward and the credential it served — an OAuth account at tier A, or anthropic-api-key at tier B; a provider key is tier C)"
  say "  [network] gcloud logging read 'jsonPayload.run_id=\"<run id>\" jsonPayload.message=\"model call\"' --project=${P} --format=json  (only when a line names another credential: the run's own lines, which name each call's model)"
  say "  [network, writes] the same calls for ${REPO_TWO} (run id <today>-0194)"
  say "  [local] no Claude call may be served a credential that is neither an account (tier A) nor anthropic-api-key (tier B); another model's call may; a run served the key alone is INFO, because whether an account was available to it is its own admission and is not read here"
  say "and its cleanup would run: nothing. This check creates no cloud resource and writes no record: the only thing it makes is the scratch directory, which its own EXIT trap removes."
}

main() {
  need_tools
  scratch_up
  write_reader
  trap on_error ERR
  guard_xtrace
  guard_agent_session
  guard_inputs

  # The dry run comes BEFORE the guard that reads the cloud (the installation's
  # identity): a plan that called `fugaro doctor` would not be the thing this
  # mode claims to be — one you can run on a machine with no credentials.
  if [ -n "$DRY_RUN" ]; then
    print_plan
    fact dry-run PASS "the plan above was printed and NOTHING was called: no gcloud, no fugaro. The guard that reads the cloud (the installation's own identity) runs only in a real run"
    return 0
  fi

  guard_project
  run_193
}

# The block's shape does not depend on how far the run got: the keys below are
# printed in this order whatever happened, one that was never reached reads
# `INFO — not reached`, and any other recorded key follows, in the order the run
# recorded it. That is what makes the block safe to diff between two runs.
BLOCK_KEYS=(fugaro-version project-region agent-session repos xtrace
  run-one served-one account-one run-two served-two account-two
  restore scratch-removed)

print_block() { # print_block FACTS STATUS — always on the owner's own stdout
  local facts=$1 status=$2
  local key printed=""
  printf '\nCHECK 193 RESULT\n' >&3
  printf 'INSTALLATION: %s (never belong)\n' "$P" >&3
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
  printf 'CHECK 193 RESULT END (exit %s)\n' "$status" >&3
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
# The sandbox repositories: one GitHub and one Bitbucket, which is what makes
# the check read two different providers' repositories on the installation.
DEFAULT_REPOS=dimipaun/fugarosandbox,edgeappinc/fugarosandbox
DRY_RUN_CLI=""
# `${VAR-default}` and not `${VAR:-default}`: an unset value takes the sandbox
# pair, and an EMPTY one is refused by guard_inputs with the line that says what
# to export — a knob set to nothing is a mistake, not a request for the default.
REPOS_RAW=${CHECK193_REPOS-$DEFAULT_REPOS}
RUN_BASE=${CHECK193_RUN_ID:-$(date -u +%Y%m%d-%H%M%S)}
RUN_SECONDS=${CHECK193_RUN_SECONDS:-2400}
POLL_SECONDS=${CHECK193_POLL_SECONDS:-20}
LOG_WAIT_SECONDS=${CHECK193_LOG_WAIT_SECONDS:-60}
LOG_POLL_SECONDS=${CHECK193_LOG_POLL_SECONDS:-5}
LOG_AGE=${CHECK193_LOG_AGE:-1h}
LOG_LIMIT=${CHECK193_LOG_LIMIT:-1000}
KEEP_SCRATCH=${CHECK193_KEEP_SCRATCH:-}
REPO_ONE=""
REPO_TWO=""

for arg in "$@"; do
  case "$arg" in
  --dry-run) DRY_RUN_CLI=1 ;;
  -h | --help)
    # The header comment and nothing else: the range ends on the first line of
    # the script itself, which is filtered out with it — a help that printed
    # `set -Eeuo pipefail` under the usage would read as if that were part of it.
    sed -n '2,/^set -Eeuo/{/^#/p}' "${BASH_SOURCE[0]}" | sed 's/^# \{0,1\}//' >&3
    exit 0
    ;;
  *) say "unknown argument: $arg"; exit 2 ;;
  esac
done
DRY_RUN=${CHECK193_DRY_RUN:-$DRY_RUN_CLI}

trap finish EXIT
trap on_signal INT TERM HUP
main "$@"
