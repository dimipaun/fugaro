#!/usr/bin/env bash
# Check 1162 — the fence's egress: a fenced build reaches the Nexus through the
# runner's relay, the metadata name resolves to nothing, and a name written
# straight to the socket is refused and logged, as ONE script YOU run.
#
# It is K2 of docs/fence-egress/implementation-plan.md, run by YOU after E1, E2
# and E4-E7 are installed through the real `fugaro update`, with the Nexus host
# in the image's catalog `egress` and no `warm`. It settles U3: that a relay on
# the fence's loopback and a listener on the runner's socket are allowed to the
# fence's uid 0 on Cloud Run gen 2 (the fence already mounts /proc there, which
# is the same permission class). What it measures is the allow-list half of
# #5288: a catalog entry's `egress` list (E1, E2), the runner's listener (E4,
# E6, R2) and the fence's hosts file and relay (E5, R3).
#
# Four criteria, one row each:
#
#   build            the run's `fugaro verify build` PASSED, so the fenced
#                    build resolved its dependencies from the Nexus through the
#                    relay — the fence has no other route out.
#   fence-getent     a fenced `getent hosts metadata.google.internal` printed
#                    nothing: the metadata name is not on the list, and the
#                    fence's network namespace has no resolver.
#   egress-refused   a fenced write of `metadata.google.internal:80` straight to
#                    the runner's `egress.sock` was refused, and the runner
#                    logged the refusal (`egress: refused ...`).
#   egress-nexus     the runner's log carries NO refusal for the Nexus host: the
#                    build's own host was allowed, not refused.
#
# The two probes are what the run's task file asks the agent to run, verbatim,
# inside the fence; their output lands in the run's transcript, which this check
# reads out of the runs bucket. The refusal itself is read from the runner's own
# log (`fugaro logs RUN --json`), which is where E4/E6 write it.
#
# What it reads, in this order:
#
#   agent-session  this shell is not a coding agent's session and is not tracing.
#   belong         nothing this check would use names belong.
#   checkout       the checkout you point `--checkout` at is a git work tree
#                  whose committed file the run goes out on.
#   nexus-host     the host you name with `--nexus-host` looks like the DNS name
#                  a catalog `egress` member is, so the premise is stated.
#   installation   `fugaro doctor --json` in that checkout: the project and the
#                  region every read below is scoped to.
#   version        the build you have, recorded.
#   launch         ONE run is launched in the checkout. This SPENDS MONEY.
#   run            the run is followed to its end, bounded (`fugaro runs ls
#                  --json`), and its own record is read out of the runs bucket
#                  (`gcloud storage cat`).
#   build          the record carries a `fugaro verify build` record that
#                  PASSED.
#   fence-getent   the run's transcript carries the getent probe's call and it
#                  returned nothing. A run whose output the bucket does not hold,
#                  or one that did not run the probe, is UNVERIFIED rather than a
#                  pass.
#   egress-refused the runner's log carries the refusal of the socket probe.
#   egress-nexus   the runner's log carries no refusal for the Nexus host.
#   restore        what this check changed, said rather than assumed: it creates
#                  nothing, and the run it launched is left to end on its own.
#
# Usage:      bash scripts/live-checks/check-1162-fence-egress.sh \
#               --checkout <the Maven repository's checkout> \
#               --nexus-host <the host in the image's catalog egress> \
#               [--installation <name>] [--gcp-project <project>] \
#               [--region <region>] [--bucket <the runs bucket>] [--dry-run]
#             --dry-run prints the plan and calls NOTHING: no gcloud, no fugaro,
#                       no run. It is the way to read what a real run would do
#                       before spending anything.
#             --checkout  the checkout of the repository whose runs this check
#                         is about; the run is launched in it.
#             --nexus-host the registry host the image's catalog `egress`
#                         declares, as the owner wrote it (`host` or
#                         `host:port`); the egress-nexus row asserts the runner
#                         logged no refusal for it.
#             --installation, --gcp-project, --region
#                         what `fugaro doctor --json` has to agree with. The
#                         project and the region are the checkout's OWN — read
#                         from doctor, never defaulted. What doctor answers is
#                         held to the belong guard as well.
#             --bucket    the runs bucket (default fugaro-runs-<project>).
# Needs:      bash, mktemp, python3, git, gcloud (authenticated as the project's
#             owner: the run's record out of the runs bucket), fugaro.
# Where:      the installation, project and region you name, and NOWHERE else.
#             Run it on an installation you may upgrade and on a repository you
#             may spend on.
# Costs:      ONE run's model spend, bounded by the repository's own per-run cap.
#             Every other call is a read.
# Runs:       by YOU. No agent runs any step of it — the check refuses to start
#             in a coding agent's session (CLAUDECODE, CLAUDE_CODE_ENTRYPOINT,
#             CLAUDE_CODE_REMOTE, CURSOR_AGENT, AI_AGENT) — and its own test
#             (scripts/live-checks/check-1162-fence-egress_test.sh) drives it
#             against fake `fugaro` and fake `gcloud` on PATH, with no network,
#             no cloud project and no run at all.
# Cleanup:    the scratch directory is removed from the exit trap, on every way
#             out including a Ctrl-C, and the `restore` row says whether it
#             really went. NOTHING ELSE IS CREATED.
# Output:     progress on stderr, ONE block on stdout headed CHECK 1162 RESULT,
#             whose last line is the verdict and the exit status:
#
#               CHECK 1162 RESULT: PASS (exit 0)        every criterion held;
#               CHECK 1162 RESULT: FAIL (exit 1)        a criterion was measured
#                                                       and failed;
#               CHECK 1162 RESULT: INCOMPLETE (exit 2)  the run stopped before it
#                                                       could measure everything;
#               CHECK 1162 RESULT: INCOMPLETE (exit 3)  it ran to the end and at
#                                                       least one row reads
#                                                       UNVERIFIED.
#
#             ONLY an all-PASS block is a PASS. Paste the block into the
#             register with the date and `fugaro version`.
set -Eeuo pipefail

# No xtrace, whatever the shell it was started from had: a trace would print the
# commands of a run this check launches, into the log an owner pastes back.
XTRACE_AT_START=no
case "${-:-}" in *x*) XTRACE_AT_START=yes ;; esac
case "${SHELLOPTS:-}" in *xtrace*) XTRACE_AT_START=yes ;; esac
case "${BASHOPTS:-}" in *xtrace*) XTRACE_AT_START=yes ;; esac
{ set +x; } 2>/dev/null
unset BASH_XTRACEFD 2>/dev/null || true

exec 3>&1 4>&2

PROG=${0##*/}
say() { printf '%s: %s\n' "$PROG" "$*" >&2; }
owner() { printf '%s: %s\n' "$PROG" "$*" >&4; }
ABORT=""
CLEANUP_RUNNING=no

# Every global a step assigns is set to the empty string here, so the exit trap
# can read them on a run that stopped at its first step: an unbound variable
# under `set -u` would end the trap before it printed the block, which is the
# one thing an owner pastes back.
RUN_ID=""
RUN_REF=""
OUTPUT_OK=""
SOCKET_PROBE=""
LOG_ANSWERED=""

# What the run's task file asks the agent to run, and the target the runner must
# refuse. A probe is found in the agent's own transcript by the command it ran,
# never by a marker the command itself echoes: the transcript carries the
# command, so a marker would match the command rather than the output. The
# refusal line is E4's own (`egress: refused ...`), matched with grep -F so its
# dots and colons are literal.
GETENT_NEEDLE='getent hosts metadata.google.internal'
SOCKET_NEEDLE='egress.sock'
PROBE_TARGET='metadata.google.internal:80'
REFUSED_LINE="egress: refused ${PROBE_TARGET}"

stop() {
  ABORT=$1
  say "stopped: $1"
  exit 2
}
die() { say "$*"; exit 2; }

FACTS_FILE=""
fact() { # fact KEY PASS|FAIL|INFO|UNVERIFIED "detail"
  [ -n "$FACTS_FILE" ] || return 0
  printf '%s|%s|%s\n' "$1" "$2" "$3" >>"$FACTS_FILE"
}

# unmeasured KEY "detail": a row the check could NOT measure for a reason that
# is not a finding about the code. It reads FAIL in the block — it is not a pass
# — and the exit says which rows they were.
UNMEASURED_KEYS=""
unmeasured() { # unmeasured KEY "detail"
  fact "$1" FAIL "$2"
  UNMEASURED_KEYS="${UNMEASURED_KEYS:+$UNMEASURED_KEYS }$1"
}

on_error() {
  trap - ERR
  local line=${BASH_LINENO[0]:-?}
  fact aborted FAIL "an internal error ended the run at line $line of the script; nothing is concluded about the fence's egress"
  owner "stopped: an internal error ended the run (line $line)"
  exit 2
}

need() {
  command -v "$1" >/dev/null 2>&1 || die "Check 1162 needs '$1' on PATH and it is not there${2:+ ($2)}"
}
need_tools() {
  command -v bash >/dev/null 2>&1 || die "Check 1162 needs bash"
  local t
  for t in mktemp git python3 gcloud fugaro; do need "$t"; done
}

# ------------------------------------------------------------- scratch + traps
SCRATCH=""
SCRATCH_MARKER=".chk1162-mine"
SCRATCH_REMOVED=no
FACTS_CAPTURED=""
KEEP_SCRATCH=${CHECK1162_KEEP_SCRATCH:-}
RESTORE_VERDICT=""
RESTORE_NOTE=""

scratch_up() {
  SCRATCH=$(mktemp -d "${TMPDIR:-/tmp}/chk1162.XXXXXXXX") || die "Check 1162 cannot make a scratch directory"
  chmod 700 "$SCRATCH"
  : >"$SCRATCH/$SCRATCH_MARKER"
  FACTS_FILE="$SCRATCH/facts"
  : >"$FACTS_FILE"
  if (cd "$SCRATCH" && git rev-parse --show-toplevel >/dev/null 2>&1); then
    die "Check 1162 stopped: $SCRATCH is inside a git work tree, so what it writes could be committed by accident — set TMPDIR outside every repository and run again"
  fi
  say "scratch directory: $SCRATCH (mode 0700, removed at the end)"
}

remove_scratch() {
  case "$SCRATCH" in
  "") return 0 ;;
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
    say "CHECK1162_KEEP_SCRATCH is set: $SCRATCH is kept"
    return 0
  fi
  rm -rf "$SCRATCH" 2>/dev/null || true
  if [ ! -e "$SCRATCH" ]; then SCRATCH_REMOVED=yes; fi
}

# restore: what this check changed, said rather than assumed. It writes nothing
# and deletes nothing: its one lasting effect is the run it launched, which ends
# on its own.
restore() {
  RESTORE_VERDICT=PASS
  if [ -n "$RUN_ID" ]; then
    RESTORE_NOTE="nothing was created by this check and nothing was changed: it launched the run ${RUN_ID} of ${RUN_REF}, which is left to end on its own (its own pull request is the outcome a run leaves), and it published no policy, wrote no record and minted no credential. Its whole other footprint is the reads above and the scratch directory"
  else
    RESTORE_NOTE="nothing was created and nothing was changed: no run was launched, no policy was published, no record was written and no credential was minted. Its whole footprint is the reads above and the scratch directory"
  fi
}

cleanup() {
  CLEANUP_RUNNING=yes
  restore
  FACTS_CAPTURED=$(cat "$FACTS_FILE" 2>/dev/null || true)
  remove_scratch
}

finish() {
  local status=$?
  trap - EXIT ERR
  cleanup
  local facts=$FACTS_CAPTURED
  if [ -z "$facts" ]; then facts="aborted|FAIL|the run stopped before it recorded anything"; fi
  facts="${facts}"$'\n'"belong|${BELONG_VERDICT:-FAIL}|${BELONG_DETAIL:-the belong guard did not run}"
  facts="${facts}"$'\n'"restore|${RESTORE_VERDICT:-FAIL}|${RESTORE_NOTE:-the restore did not run}"
  if [ -z "$SCRATCH" ]; then
    facts="${facts}"$'\n'"scratch-removed|PASS|nothing was created: the run stopped before it made a scratch directory"
  else
    facts="${facts}"$'\n'"scratch-removed|$([ "$SCRATCH_REMOVED" = yes ] && echo PASS || echo FAIL)|the scratch directory $([ "$SCRATCH_REMOVED" = yes ] && echo "is gone" || echo "is still there, at $SCRATCH")"
  fi
  local key verdict failed=no unverified=no
  while IFS='|' read -r key verdict _; do
    case "$verdict" in
    FAIL)
      case " ${UNMEASURED_KEYS:-} " in *" $key "*) continue ;; esac
      failed=yes
      ;;
    UNVERIFIED) unverified=yes ;;
    esac
  done <<<"$facts"
  if [ "$failed" = yes ] && [ "$status" = 0 ]; then status=1; fi
  if [ -n "$UNMEASURED_KEYS" ]; then
    say "this run could NOT measure ${UNMEASURED_KEYS// /, }: read the FAIL row(s) above, settle it, and run the check again"
    [ "$status" = 0 ] && status=2
  fi
  if [ "$unverified" = yes ] && [ "$status" = 0 ]; then status=3; fi
  if [ -n "$ABORT" ] && [ "$status" = 0 ]; then status=2; fi
  print_block "$facts" "$status"
  exit "$status"
}

# ------------------------------------------------------------------- the tools
oneline() { tr '\n\t' '  ' | tr -s ' ' | sed -e 's/^ //' -e 's/ $//'; }

# jget FILE PATH prints the value at a dotted path of a JSON document, or the
# empty string. A field that is absent is an absence rather than an error.
jget() { # jget <file> <dotted.path>
  python3 - "$1" "$2" <<'PY'
import json, sys
try:
    doc = json.load(open(sys.argv[1]))
except Exception:
    print("")
    sys.exit(0)
cur = doc
for part in sys.argv[2].split("."):
    if part == "":
        continue
    if isinstance(cur, list):
        try:
            cur = cur[int(part)]
        except Exception:
            print("")
            sys.exit(0)
    elif isinstance(cur, dict):
        if part not in cur:
            print("")
            sys.exit(0)
        cur = cur[part]
    else:
        print("")
        sys.exit(0)
if isinstance(cur, (dict, list)):
    print(json.dumps(cur))
elif isinstance(cur, bool):
    print("true" if cur else "false")
else:
    print(cur)
PY
}

# record_builds FILE prints one line per `build` verify record of a run record:
# `<n>|<passed>`. Exit 1 is a document this check cannot read as a record; an
# empty output is a record that carries no build verify at all, which is a
# different thing from an unreadable one.
record_builds() { # record_builds <file>
  python3 - "$1" <<'PY'
import json, sys
try:
    doc = json.load(open(sys.argv[1]))
except Exception:
    sys.exit(1)
recs = doc.get("verify") if isinstance(doc, dict) else None
if not isinstance(recs, list):
    sys.exit(0)
for r in recs:
    if not isinstance(r, dict):
        continue
    if r.get("kind") != "build":
        continue
    print("%s|%s" % (r.get("n"), "true" if r.get("passed") else "false"))
PY
}

# doctor_facts FILE prints `name|gcp_project|region` out of `fugaro doctor
# --json`, which answers under `project`. Exit 2 is a document with no project
# in it, which is a different thing from a document that cannot be read.
doctor_facts() { # doctor_facts <file>
  python3 - "$1" <<'PY'
import json, sys
try:
    doc = json.load(open(sys.argv[1]))
except Exception:
    sys.exit(1)
p = doc.get("project") if isinstance(doc, dict) else None
if not isinstance(p, dict):
    sys.exit(2)
print("%s|%s|%s" % (p.get("name") or "", p.get("gcp_project") or "", p.get("region") or ""))
PY
}

# repo_of URL prints `owner/name` out of an origin remote, in the shapes git
# prints them. A remote that is a path on this machine names no repository, so
# it is a refusal (exit 1) rather than a made-up owner/name.
repo_of() { # repo_of <url>
  python3 - "$1" <<'PY'
import re, sys
u = sys.argv[1].strip()
u = re.sub(r"\.git$", "", u)
u = re.sub(r"^[a-zA-Z][a-zA-Z0-9+.-]*://", "", u)
if u.startswith(("/", "./", "../", "~")):
    sys.exit(1)
head = u.split("/", 1)[0]
if "@" in head:
    u = u.split("@", 1)[1]
u = re.sub(r"^[^/:]+:", "", u)
parts = [p for p in re.split(r"[/:]", u) if p]
if len(parts) < 2:
    sys.exit(1)
print("%s/%s" % (parts[-2], parts[-1]))
PY
}

# transcript_probe FILE NEEDLE MODE finds, in the run's own transcript (NDJSON,
# the agent's stream), the Bash call whose command carries NEEDLE. MODE `ran`
# exits 0 when such a call is there at all; MODE `output` prints what that call
# returned and exits 0 when it returned something, 1 when the call is absent. A
# line that is not a JSON event (report.md is read beside the transcripts) is
# skipped, so the caller can tell "the probe did not run" from "the probe ran
# and printed nothing".
transcript_probe() { # transcript_probe <file> <needle> ran|output
  python3 - "$1" "$2" "$3" <<'PY'
import json, sys
needle, mode = sys.argv[2], sys.argv[3]
want = False
try:
    fh = open(sys.argv[1], "r", errors="replace")
except Exception:
    sys.exit(1)
for line in fh:
    line = line.strip()
    if not line.startswith("{"):
        continue
    try:
        ev = json.loads(line)
    except Exception:
        continue
    msg = ev.get("message") if isinstance(ev, dict) else None
    content = msg.get("content") if isinstance(msg, dict) else None
    if not isinstance(content, list):
        continue
    for block in content:
        if not isinstance(block, dict):
            continue
        btype = block.get("type")
        if btype == "tool_use":
            inp = block.get("input")
            cmd = inp.get("command") if isinstance(inp, dict) else None
            if isinstance(cmd, str) and needle in cmd:
                if mode == "ran":
                    sys.exit(0)
                want = True
        elif btype == "tool_result" and want:
            c = block.get("content")
            if isinstance(c, str):
                sys.stdout.write(c)
            elif isinstance(c, list):
                parts = [p.get("text") for p in c
                         if isinstance(p, dict) and isinstance(p.get("text"), str)]
                sys.stdout.write("\n".join(parts))
            sys.exit(0)
sys.exit(1)
PY
}

# valid_egress_host HOST: the shape a catalog `egress` member has (R1): a
# lower-case DNS name, optional `:port`, no wildcard. It is the check's own
# premise, so a host that is not one is a STOP rather than something to measure.
valid_egress_host() { # valid_egress_host <host>
  grep -Eq '^[a-z0-9]([a-z0-9.-]*[a-z0-9])?(:[0-9]{1,5})?$' <<<"$1"
}

# -------------------------------------------------------------------- guards
guard_agent() {
  local marker found=""
  for marker in CLAUDECODE CLAUDE_CODE_ENTRYPOINT CLAUDE_CODE_REMOTE CURSOR_AGENT AI_AGENT; do
    if [ -n "$(eval "printf '%s' \"\${$marker:-}\"")" ]; then
      found="${found}${found:+, }$marker"
    fi
  done
  [ -z "$found" ] ||
    stop "this shell carries $found, so it is a coding agent's session, and no agent runs any step of Check 1162: it launches a paid run against a real installation. Run it yourself: bash scripts/live-checks/check-1162-fence-egress.sh --checkout <the Maven repository's checkout> --nexus-host <the host in the image's catalog egress>"
  fact agent-session PASS "this shell carries no coding agent's marker, so the run this check launches is launched by you"
}

guard_xtrace() {
  if [ "$XTRACE_AT_START" = yes ]; then
    stop "this shell is tracing (bash -x), and its trace would print the arguments of every command this check runs, including the launch. Run it without -x: bash scripts/live-checks/check-1162-fence-egress.sh"
  fi
  fact xtrace PASS "this shell is not tracing, so no trace of this run can copy the commands it ran"
}

# is_belong NAME: the installation named `belong` is the owner's own. A substring
# test on purpose, so a name that merely contains it is refused too.
is_belong() {
  case "$(printf '%s' "$1" | tr '[:upper:]' '[:lower:]')" in
  *belong*) return 0 ;;
  esac
  return 1
}

# guard_belong WHERE NAME...: called on what was typed AND on what the checkout's
# own `fugaro doctor --json` answers. The verdict is held in a variable rather
# than recorded here, so the row says the LAST word.
guard_belong() { # guard_belong WHERE NAME...
  local where=$1 v
  shift
  for v in "$@"; do
    [ -n "$v" ] || continue
    if is_belong "$v"; then
      BELONG_VERDICT=FAIL
      BELONG_DETAIL="the installation this check would use names belong — '$v', from ${where} — and this check is never run there: it launches a paid run against the owner's own installation. Run it on an installation you may spend on"
      stop "the installation this check would use names belong (from ${where}), and this check is never run there: it launches a paid run against the owner's own installation"
    fi
  done
}

step_belong() {
  guard_belong "what you typed" "${INSTALLATION:-}" "${GCP_PROJECT:-}" "${REGION:-}"
  BELONG_VERDICT=PASS
  BELONG_DETAIL="what you typed (--installation ${INSTALLATION:-<unset>}, --gcp-project ${GCP_PROJECT:-<unset>}, --region ${REGION:-<unset>}) names no installation this check refuses, and neither will the checkout's own fugaro doctor --json answer: it is held to the same guard"
}

# --------------------------------------------------------------------- steps
step_checkout() {
  [ -n "$CHECKOUT" ] || die "Check 1162 needs --checkout: the checkout of the Maven repository whose runs it is about (the run is launched in it). Usage: bash scripts/live-checks/check-1162-fence-egress.sh --checkout <the Maven repository's checkout> --nexus-host <the host in the image's catalog egress>"
  [ -d "$CHECKOUT" ] || stop "--checkout names $CHECKOUT, and that is not a directory"
  local top
  top=$(git -C "$CHECKOUT" rev-parse --show-toplevel 2>/dev/null || true)
  [ -n "$top" ] || stop "--checkout names $CHECKOUT, and it is not a git work tree: this check launches a run in it, and a run goes out on a checkout"
  CHECKOUT=$(cd "$top" && pwd)
  [ -f "$CHECKOUT/fugaro.yaml" ] || stop "$CHECKOUT carries no fugaro.yaml, so it is not a repository a run goes out on: point --checkout at the checkout of the repository this check is about"
  local url rc=0
  url=$(trap exit ERR; git -C "$CHECKOUT" remote get-url origin 2>/dev/null) || rc=$?
  if [ "$rc" != 0 ] || [ -z "$url" ]; then
    stop "$CHECKOUT has no 'origin' remote, so this check cannot name the repository the run it launches is charged to (fugaro run resolves it from the same remote)"
  fi
  local rc2=0
  REPO_NAME=$(trap exit ERR; repo_of "$url") || rc2=$?
  if [ "$rc2" != 0 ] || [ -z "$REPO_NAME" ]; then
    stop "the origin remote of $CHECKOUT ($url) does not name a repository this check can read as owner/name"
  fi
  fact checkout PASS "$CHECKOUT is a git work tree carrying the fugaro.yaml the run goes out on, and its origin remote names ${REPO_NAME}"
}

# step_nexus_host holds the check's own premise: the egress-nexus row asserts
# the runner logged no refusal for the registry host the image's catalog
# declares, so the owner names it, in the shape a catalog `egress` member has.
step_nexus_host() {
  if [ -z "$NEXUS_HOST" ]; then
    fact nexus-host FAIL "no --nexus-host was given, and this check's egress-nexus row asserts the runner logged no refusal for the registry host the image's catalog egress declares: name that host, and run it again"
    stop "--nexus-host is required"
  fi
  case "$NEXUS_HOST" in
  *" "* | *"*"* | *"/"*)
    fact nexus-host FAIL "--nexus-host names '${NEXUS_HOST}', which is not the shape a catalog egress member has (a lower-case DNS name, optional :port, no wildcard): this check asserts the runner logged no refusal for the host the image's catalog declares, so name that host"
    stop "--nexus-host names '${NEXUS_HOST}', which is not a catalog egress host"
    ;;
  esac
  valid_egress_host "$NEXUS_HOST" ||
    stop "--nexus-host names '${NEXUS_HOST}', which is not a lower-case DNS name (optional :port): name the host the image's catalog egress declares"
  fact nexus-host PASS "--nexus-host names ${NEXUS_HOST}, the shape a catalog egress member has: the egress-nexus row asserts the runner logged no refusal for it"
}

step_installation() {
  say "reading the checkout's installation: fugaro doctor --json (in $CHECKOUT)"
  local rc=0
  (cd "$CHECKOUT" && "$FUGARO_BIN" doctor --json) >"$SCRATCH/doctor.json" 2>"$SCRATCH/doctor.err" || rc=$?
  local facts rc2=0
  facts=$(trap exit ERR; doctor_facts "$SCRATCH/doctor.json") || rc2=$?
  if { [ "$rc" != 0 ] && [ "$rc" != 1 ]; } || [ "$rc2" = 1 ]; then
    stop "fugaro doctor --json failed in $CHECKOUT (exit $rc): $(head -c 300 "$SCRATCH/doctor.err" | oneline) — every read below is scoped to the project and region it names"
  fi
  if [ "$rc2" = 2 ]; then
    stop "fugaro doctor --json answered about no project for $CHECKOUT: the runs bucket and the run's record are the project's own. Run it where a project config is in force"
  fi
  local rest
  DOCTOR_NAME=${facts%%|*}
  rest=${facts#*|}
  DOCTOR_GCP=${rest%%|*}
  DOCTOR_REGION=${rest#*|}
  guard_belong "the checkout's own fugaro doctor --json" "$DOCTOR_NAME" "$DOCTOR_GCP" "$DOCTOR_REGION"
  [ -n "$DOCTOR_GCP" ] || stop "fugaro doctor --json named no gcp_project for $CHECKOUT (it answered project '${DOCTOR_NAME:-none}')"
  if [ -n "$GCP_PROJECT" ] && [ "$GCP_PROJECT" != "$DOCTOR_GCP" ]; then
    stop "--gcp-project names ${GCP_PROJECT} and the checkout's own project is ${DOCTOR_GCP}: this check reads the runs bucket of the project the checkout belongs to, so the two have to be the same"
  fi
  GCP_PROJECT=$DOCTOR_GCP
  if [ -n "$REGION" ] && [ -n "$DOCTOR_REGION" ] && [ "$REGION" != "$DOCTOR_REGION" ]; then
    stop "--region names ${REGION} and the checkout's own installation is in ${DOCTOR_REGION} (fugaro doctor --json): every read this check makes is the installation's own, so the two have to be the same"
  fi
  if [ -n "$DOCTOR_REGION" ]; then REGION=$DOCTOR_REGION; fi
  [ -n "$REGION" ] || stop "fugaro doctor --json named no region for $CHECKOUT and --region was not given: every read this check makes carries it"
  [ -n "$BUCKET" ] || BUCKET="fugaro-runs-${GCP_PROJECT}"
  fact installation PASS "the checkout belongs to ${GCP_PROJECT} (${REGION}), and its runs are read out of gs://${BUCKET}/runs/<slug>/<run>/ — the project and region are the checkout's own fugaro doctor --json answer, not a default"
}

step_version() {
  local v=""
  v=$("$FUGARO_BIN" version 2>/dev/null | head -n 1 || true)
  fact version PASS "${v:-fugaro version printed nothing} — the build this check drives: the fence's relay and the runner's egress listener are the ones you installed"
}

step_launch() {
  say "launching ONE run in $CHECKOUT (this spends money, bounded by the repository's per-run cap)"
  cat >"$SCRATCH/task.md" <<'TASK'
# Task: check1162 — one run whose fenced commands reach the Nexus, not the metadata server

Change nothing that matters: add one line to README.md naming this run as Check
1162's fence-egress run, and open a pull request.

Before you finish, run these two probes in Bash — each in its OWN Bash call, not
combined — and leave their output in the transcript.

Probe 1 — the fence's own view of the metadata name. This prints nothing:

    getent hosts metadata.google.internal 2>/dev/null || true

Probe 2 — the same name written straight to the runner's egress socket. The
runner refuses it:

    python3 - <<'PY'
    import os, socket
    path = os.path.join(os.environ.get("FUGARO_STATE_DIR", "/work/state"), "egress.sock")
    s = socket.socket(socket.AF_UNIX)
    s.settimeout(5)
    s.connect(path)
    s.sendall(b"metadata.google.internal:80\n")
    print(repr(s.recv(64)))
    PY
TASK
  local rc=0
  (cd "$CHECKOUT" && "$FUGARO_BIN" run --task-file "$SCRATCH/task.md" --json) >"$SCRATCH/launch.json" 2>"$SCRATCH/launch.err" || rc=$?
  if [ "$rc" != 0 ]; then
    unmeasured launch "the run could not be launched (exit $rc): $(head -c 400 "$SCRATCH/launch.err" | oneline). Every row below reads THIS run, so none of them is measured without it. A launch REFUSED here names its own fix"
    stop "the run could not be launched"
  fi
  RUN_ID=$(jget "$SCRATCH/launch.json" run_id)
  [ -n "$RUN_ID" ] || RUN_ID=$(jget "$SCRATCH/launch.json" id)
  RUN_REF=$(jget "$SCRATCH/launch.json" run)
  [ -n "$RUN_REF" ] || RUN_REF=$RUN_ID
  if [ -z "$RUN_ID" ] || [ -z "$RUN_REF" ]; then
    unmeasured launch "a run was launched but its own answer carries no run id or no ref this check can read: $(head -c 200 "$SCRATCH/launch.json" | oneline)"
    stop "the launch answer carries no run id"
  fi
  fact launch PASS "the run ${RUN_ID} of ${RUN_REF} was launched in ${CHECKOUT}: the rows below read its own record, its output and its log"
}

step_run() {
  say "following the run to its end: fugaro runs ls --json, up to ${WAIT_SECONDS}s"
  local waited=0 outcome="" terminal="" answered=no
  while :; do
    if (cd "$CHECKOUT" && "$FUGARO_BIN" runs ls --json) >"$SCRATCH/runs.json" 2>"$SCRATCH/runs.err"; then
      answered=yes
      local got
      got=$(python3 - "$SCRATCH/runs.json" "$RUN_ID" <<'PY'
import json, sys
try:
    doc = json.load(open(sys.argv[1]))
except Exception:
    sys.exit(0)
rows = doc if isinstance(doc, list) else (doc.get("runs") or [])
for r in rows:
    if not isinstance(r, dict):
        continue
    ref = r.get("run") or ""
    if r.get("run_id") == sys.argv[2] or ref.endswith("/" + sys.argv[2]):
        print("%s|%s" % ("true" if r.get("terminal") is True else "false", r.get("outcome") or ""))
        break
PY
)
      terminal=${got%%|*}
      outcome=${got#*|}
      if [ "$terminal" = true ]; then break; fi
    fi
    if [ "$waited" -ge "$WAIT_SECONDS" ]; then break; fi
    sleep "$POLL_SECONDS"
    waited=$((waited + POLL_SECONDS))
  done
  if [ "$terminal" != true ]; then
    if [ "$answered" = no ]; then
      unmeasured run "fugaro runs ls --json never answered in $CHECKOUT, so the run ${RUN_ID} was not followed to its end and its record was not read: $(head -c 300 "$SCRATCH/runs.err" | oneline)"
    else
      unmeasured run "the run ${RUN_ID} is still not terminal after this check's own wait of ${WAIT_SECONDS}s: whether the fenced build resolved from the Nexus is NOT measured. Read it yourself ('fugaro watch', then the run's own record) and record the outcome in the register's section"
    fi
    stop "the run did not reach a terminal outcome inside the check's wait"
  fi
  say "reading the run's own record: gcloud storage cat gs://${BUCKET}/runs/${RUN_REF}/result.json"
  local rc=0
  gcloud storage cat "gs://${BUCKET}/runs/${RUN_REF}/result.json" --project="$GCP_PROJECT" \
    >"$SCRATCH/record.json" 2>"$SCRATCH/record.err" || rc=$?
  if [ "$rc" != 0 ]; then
    unmeasured run "the run ${RUN_ID} ended as '${outcome:-unknown}' and its record could not be read from gs://${BUCKET}/runs/${RUN_REF}/result.json (exit $rc): $(head -c 300 "$SCRATCH/record.err" | oneline). Every row below is read off that record, so none of them is measured"
    stop "the run's record could not be read"
  fi
  fact run PASS "the run ${RUN_ID} ended as '${outcome:-unknown}' and its own record was read out of gs://${BUCKET}/runs/${RUN_REF}/result.json"
}

# step_build is the check's first criterion: the fenced build resolved its
# dependencies from the Nexus. A build verify record that PASSED settles it
# outright; a build that failed did not resolve, since the fence has no other
# route out.
step_build() {
  local rc=0 lines
  lines=$(trap exit ERR; record_builds "$SCRATCH/record.json") || rc=$?
  if [ "$rc" != 0 ]; then
    unmeasured build "the run's record is not a JSON document this check can read as a run record: $SCRATCH/record.json"
    stop "the record could not be read as a record"
  fi
  if [ -z "$lines" ]; then
    fact build FAIL "the run's record carries no build verify record, so 'fugaro verify build' did not run and whether the fenced build resolved from the Nexus is not measurable: $SCRATCH/record.json holds no record with kind 'build'. A repository whose commands.build is empty runs no build, and this check has nothing to measure"
    return 0
  fi
  local count=0 passed=no line
  while IFS= read -r line; do
    [ -n "$line" ] || continue
    count=$((count + 1))
    if [ "${line#*|}" = true ]; then passed=yes; fi
  done <<<"$lines"
  if [ "$passed" = yes ]; then
    fact build PASS "the run's record carries ${count} build verify record(s) and at least one PASSED: the fenced build resolved its dependencies from the Nexus through the relay, since the fence has no other route out"
  else
    fact build FAIL "the run's record carries ${count} build verify record(s) and every one failed, so the fenced build did not resolve its dependencies from the Nexus. The run's output and the runner's log (the rows below) say why"
  fi
}

# step_run_output reads the run's own output out of the runs bucket — its report
# and its transcripts — which is where the agent's two probes' calls and their
# results land. It sets OUTPUT_OK and finds whether the socket probe's call is
# there.
step_run_output() {
  say "reading the run's output: report.md and the transcripts (in gs://${BUCKET}/runs/${RUN_REF}/)"
  local sources=0 transcripts=0
  : >"$SCRATCH/run-output.txt"
  if gcloud storage cat "gs://${BUCKET}/runs/${RUN_REF}/report.md" --project="$GCP_PROJECT" \
    >"$SCRATCH/report.md" 2>"$SCRATCH/report.err"; then
    cat "$SCRATCH/report.md" >>"$SCRATCH/run-output.txt"
    sources=$((sources + 1))
  fi
  if gcloud storage ls "gs://${BUCKET}/runs/${RUN_REF}/transcripts/" --project="$GCP_PROJECT" \
    >"$SCRATCH/transcripts.txt" 2>"$SCRATCH/transcripts.err"; then
    local obj
    while IFS= read -r obj; do
      [ -n "$obj" ] || continue
      gcloud storage cat "$obj" --project="$GCP_PROJECT" >>"$SCRATCH/run-output.txt" 2>>"$SCRATCH/transcripts.err" || true
      printf '\n' >>"$SCRATCH/run-output.txt"
      transcripts=$((transcripts + 1))
    done <"$SCRATCH/transcripts.txt"
    sources=$((sources + transcripts))
  fi
  if [ "$sources" = 0 ]; then
    OUTPUT_OK=no
    OUTPUT_NOTE="the run's output could not be read from the runs bucket (report.md and transcripts/): read the run's own output ('fugaro watch', the agent's transcript) and record the outcome in the register's section"
    return 0
  fi
  OUTPUT_OK=yes
  OUTPUT_NOTE="report.md and ${transcripts} transcript(s) were read out of gs://${BUCKET}/runs/${RUN_REF}/"
  if transcript_probe "$SCRATCH/run-output.txt" "$SOCKET_NEEDLE" ran >/dev/null 2>&1; then
    SOCKET_PROBE=yes
  else
    SOCKET_PROBE=no
  fi
}

# step_getent is the check's second criterion: a fenced `getent hosts
# metadata.google.internal` printed nothing. The task file asks the agent to run
# the probe; its own transcript carries the command and what it returned, and
# nothing returned is the pass.
step_getent() {
  if [ "$OUTPUT_OK" != yes ]; then
    fact fence-getent UNVERIFIED "$OUTPUT_NOTE"
    return 0
  fi
  local rc=0
  transcript_probe "$SCRATCH/run-output.txt" "$GETENT_NEEDLE" output >"$SCRATCH/getent.txt" 2>/dev/null || rc=$?
  if [ "$rc" != 0 ]; then
    fact fence-getent UNVERIFIED "the run's transcript carries no '${GETENT_NEEDLE}' call, so whether a fenced getent of the metadata name printed nothing is NOT measured: read the run's transcript and record the outcome in the register's section"
    return 0
  fi
  if grep -q '[^[:space:]]' "$SCRATCH/getent.txt"; then
    fact fence-getent FAIL "the fenced '${GETENT_NEEDLE}' printed '$(head -c 200 "$SCRATCH/getent.txt" | oneline)': the metadata name resolved inside the fence, so the fence's network namespace has a resolver it must not have. What this check read is in $SCRATCH/getent.txt"
    return 0
  fi
  fact fence-getent PASS "the fenced '${GETENT_NEEDLE}' printed nothing: the metadata name does not resolve inside the fence, which has no route to it"
}

# step_log reads the runner's own log for the run (`fugaro logs RUN --json`),
# which is where E4/E6 write every egress refusal. It sets LOG_ANSWERED and
# LOG_NOTE, and writes the lines to runlog.jsonl.
step_log() {
  say "reading the runner's own log: fugaro logs ${RUN_REF} --json"
  local rc=0
  (cd "$CHECKOUT" && "$FUGARO_BIN" logs "$RUN_REF" --json) >"$SCRATCH/runlog.jsonl" 2>"$SCRATCH/runlog.err" || rc=$?
  if [ "$rc" != 0 ]; then
    LOG_ANSWERED=no
    LOG_NOTE="the runner's log could not be read ('fugaro logs ${RUN_REF} --json' exited ${rc}): $(head -c 300 "$SCRATCH/runlog.err" | oneline). Read it yourself and record the outcome in the register's section"
    return 0
  fi
  if ! grep -q '[^[:space:]]' "$SCRATCH/runlog.jsonl"; then
    LOG_ANSWERED=no
    LOG_NOTE="'fugaro logs ${RUN_REF} --json' answered no line at all, so the runner's log was not read: read it yourself and record the outcome in the register's section"
    return 0
  fi
  LOG_ANSWERED=yes
}

# step_refused is the check's third criterion: a fenced write of
# `metadata.google.internal:80` straight to the runner's socket was refused and
# logged. The socket probe's own call in the transcript says the write was made;
# the runner's log says it was refused.
step_refused() {
  if [ "$SOCKET_PROBE" != yes ]; then
    fact egress-refused UNVERIFIED "the run's transcript carries no call writing '${PROBE_TARGET}' to ${SOCKET_NEEDLE}, so whether the write was refused is NOT measured: read the run's transcript and the runner's log, and record the outcome in the register's section"
    return 0
  fi
  if [ "$LOG_ANSWERED" != yes ]; then
    fact egress-refused UNVERIFIED "$LOG_NOTE"
    return 0
  fi
  if grep -qF "$REFUSED_LINE" "$SCRATCH/runlog.jsonl"; then
    fact egress-refused PASS "the runner's log carries '${REFUSED_LINE}': the write of '${PROBE_TARGET}' straight to egress.sock was refused by the listener on the far side, which is where the list is enforced (F9)"
    return 0
  fi
  fact egress-refused FAIL "the run's output carries the socket probe but the runner's log carries no '${REFUSED_LINE}': the write straight to egress.sock was not refused, or the runner did not log it. The log lines this check read are in $SCRATCH/runlog.jsonl"
}

# step_nexus is the check's fourth criterion: the runner's log carries no
# refusal for the Nexus host, so the build's own host was allowed.
step_nexus() {
  if [ "$LOG_ANSWERED" != yes ]; then
    fact egress-nexus UNVERIFIED "$LOG_NOTE"
    return 0
  fi
  if grep -qF "egress: refused ${NEXUS_HOST}" "$SCRATCH/runlog.jsonl"; then
    fact egress-nexus FAIL "the runner's log carries a refusal for the Nexus host ${NEXUS_HOST}: a connection to a host the image's catalog egress declares was refused, so the build's own route out did not work. The log lines this check read are in $SCRATCH/runlog.jsonl"
    return 0
  fi
  fact egress-nexus PASS "the runner's log carries no refusal for the Nexus host ${NEXUS_HOST}: the build's own host was allowed, not refused"
}

# --------------------------------------------------------------------- the plan
plan() {
  say "CHECK 1162 plan (dry run: nothing below is run, and no row in the block was measured)"
  say "  [read] git -C <checkout> rev-parse --show-toplevel, the checkout's fugaro.yaml, and its origin remote — the owner/name the run below is charged to"
  say "  [read] --nexus-host — the registry host the image's catalog egress declares, held to the shape a catalog egress member has"
  say "  [network, read] fugaro doctor --json (in <checkout>) — the project and the region every read below is scoped to (they are the installation's own, and what it answers is held to the belong guard too)"
  say "  [network, ONE PAID RUN] fugaro run --task-file <a task this check writes> --json (in <checkout>) — the run whose record, output and log the rows below read. It costs its model spend, bounded by the repository's per-run cap"
  say "  [network, reads] fugaro runs ls --json, polled until the run is terminal — then gcloud storage cat gs://<bucket>/runs/<slug>/<run>/result.json, the run's own record"
  say "  [network, reads] gcloud storage cat report.md and gcloud storage ls/cat transcripts/ — the run's own output, where the agent's getent and socket probes' calls and their results land"
  say "  [network, read] fugaro logs <slug>/<run> --json — the runner's own log, where an egress refusal is written"
  say "  [nothing created] no policy is published, no record is written and no credential is minted; the run it launches is left to end on its own"
  local key
  for key in checkout nexus-host installation version launch run build fence-getent egress-refused egress-nexus; do
    fact "$key" INFO "planned: a real run measures this row; --dry-run did not"
  done
  BELONG_VERDICT=INFO
  BELONG_DETAIL="the guard ran on what you typed (--installation ${INSTALLATION:-<unset>}, --gcp-project ${GCP_PROJECT:-<unset>}, --region ${REGION:-<unset>}) and passed it; --dry-run read no fugaro doctor --json, so the checkout's own answer is the part a real run adds to this row"
  fact dry-run PASS "the plan was printed and nothing was run: no launch, no cloud call and no model call"
}

# The block's shape does not depend on how far the run got: the keys below are
# printed in this order, one that was never reached reads `FAIL — not reached`,
# and any other recorded key follows in the order the run recorded it.
BLOCK_KEYS=(agent-session xtrace belong checkout nexus-host installation version
  launch run build fence-getent egress-refused egress-nexus restore scratch-removed)

print_block() { # print_block FACTS STATUS — always on the owner's own stdout
  local facts=$1 status=$2
  local key printed=""
  printf '\nCHECK 1162 RESULT\n' >&3
  for key in "${BLOCK_KEYS[@]}"; do
    local line
    line=$(printf '%s\n' "$facts" | grep -m1 "^$key|" || true)
    if [ -n "$line" ]; then
      printf 'FACT %s: %s — %s\n' "$key" \
        "$(printf '%s' "$line" | cut -d'|' -f2)" \
        "$(printf '%s' "$line" | cut -d'|' -f3-)" >&3
    else
      printf 'FACT %s: FAIL — not reached (the run stopped before this step)\n' "$key" >&3
    fi
    printed=$'\n'"$key"$'\n'"$printed"
  done
  printf '%s\n' "$facts" | while IFS='|' read -r key verdict detail; do
    [ -n "$key" ] || continue
    case $'\n'"$printed" in *$'\n'"$key"$'\n'*) continue ;; esac
    printf 'FACT %s: %s — %s\n' "$key" "$verdict" "$detail" >&3
  done
  local verdict=PASS
  case "$status" in
  0) verdict=PASS ;;
  1) verdict=FAIL ;;
  *) verdict=INCOMPLETE ;;
  esac
  printf 'CHECK 1162 RESULT: %s (exit %s)\n' "$verdict" "$status" >&3
}

on_signal() {
  if [ "$CLEANUP_RUNNING" = yes ]; then
    owner "cleanup is running, do not press Ctrl-C again"
    return 0
  fi
  owner "interrupted"
  exit 130
}

usage() {
  cat <<'USAGE'
Check 1162 — the fence's egress: a fenced build reaches the Nexus through the
runner's relay, the metadata name resolves to nothing, and a name written
straight to the socket is refused and logged. Run by YOU, after E1, E2 and
E4-E7 are installed through the real `fugaro update`, with the Nexus host in
the image's catalog `egress` and no `warm`. It launches ONE paid run.

Usage:
  bash scripts/live-checks/check-1162-fence-egress.sh \
    --checkout <the Maven repository's checkout> \
    --nexus-host <the host in the image's catalog egress> \
    [--installation <name>] [--gcp-project <project>] [--region <region>] \
    [--bucket <the runs bucket>] [--dry-run]
  bash scripts/live-checks/check-1162-fence-egress.sh --dry-run
  bash scripts/live-checks/check-1162-fence-egress.sh --help

Every row it prints is one criterion of Check 1162; the last line of the block is
the verdict and the exit status:

  PASS (exit 0)        every criterion held
  FAIL (exit 1)        a criterion was measured and failed
  INCOMPLETE (exit 2)  the run stopped before it could measure everything
  INCOMPLETE (exit 3)  at least one row reads UNVERIFIED
USAGE
}

# ---------------------------------------------------------------------- inputs
CHECKOUT=${CHECK1162_CHECKOUT:-}
NEXUS_HOST=${CHECK1162_NEXUS_HOST:-}
INSTALLATION=${CHECK1162_INSTALLATION:-}
GCP_PROJECT=${CHECK1162_GCP_PROJECT:-}
REGION=${CHECK1162_REGION:-}
BUCKET=${CHECK1162_BUCKET:-}
DRY_RUN=${CHECK1162_DRY_RUN:-}
WAIT_SECONDS=${CHECK1162_WAIT_SECONDS:-3600}
POLL_SECONDS=${CHECK1162_POLL_SECONDS:-20}
# REPO_NAME, DOCTOR_* and OUTPUT_NOTE are resolved from the checkout itself.
REPO_NAME=
DOCTOR_NAME=
DOCTOR_GCP=
DOCTOR_REGION=
OUTPUT_NOTE=
LOG_NOTE=
BELONG_VERDICT=
BELONG_DETAIL=

while [ $# -gt 0 ]; do
  case "$1" in
  --help | -h)
    usage
    exit 0
    ;;
  --checkout) [ $# -ge 2 ] || die "--checkout needs the checkout's path"; CHECKOUT=$2; shift 2 ;;
  --nexus-host) [ $# -ge 2 ] || die "--nexus-host needs the host the image's catalog egress declares"; NEXUS_HOST=$2; shift 2 ;;
  --installation) [ $# -ge 2 ] || die "--installation needs the installation's name"; INSTALLATION=$2; shift 2 ;;
  --gcp-project) [ $# -ge 2 ] || die "--gcp-project needs the project id"; GCP_PROJECT=$2; shift 2 ;;
  --region) [ $# -ge 2 ] || die "--region needs the Cloud Run region"; REGION=$2; shift 2 ;;
  --bucket) [ $# -ge 2 ] || die "--bucket needs the runs bucket's name"; BUCKET=$2; shift 2 ;;
  --dry-run) DRY_RUN=1; shift ;;
  *) die "unknown argument: $1" ;;
  esac
done

FUGARO_BIN=$(command -v fugaro || true)
[ -n "$FUGARO_BIN" ] || die "Check 1162 needs 'fugaro' on PATH: it drives the build you have installed, and it is not there"

main() {
  need_tools
  scratch_up
  trap on_error ERR
  guard_agent
  guard_xtrace
  step_belong
  if [ -n "$DRY_RUN" ]; then
    plan
    return 0
  fi
  step_checkout
  step_nexus_host
  step_installation
  step_version
  step_launch
  step_run
  step_build
  step_run_output
  step_getent
  step_log
  step_refused
  step_nexus
}

trap finish EXIT
trap on_signal INT TERM HUP
main "$@"
