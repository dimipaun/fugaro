#!/usr/bin/env bash
# Check 1160 — the fence's passwd: a fenced Maven build finds $HOME/.m2, not
# /root/.m2, as ONE script YOU run.
#
# It is K1 of docs/fence-egress/implementation-plan.md, run by YOU after 0.39.1
# is installed through the real `fugaro update`. What it measures is #5289's fix
# (P1, R4, D4052): inside the fence the repository's commands run as uid 0 of a
# fresh user namespace, and the passwd the entry bind-mounts gives that uid the
# run's own `$HOME` as its home. Java's `user.home`, and every tool that reads
# its home from passwd rather than `$HOME`, then finds `$HOME/.m2` — so a Maven
# build gets PAST
#
#   [ERROR] Could not create local repository at /root/.m2/repository -> [Help 1]
#
# with no `MAVEN_OPTS` override. It settles U3: that a bind mount over
# `/etc/passwd` is allowed to the fence's uid 0 on Cloud Run gen 2.
#
# What it reads, in this order:
#
#   agent-session  this shell is not a coding agent's session and is not tracing.
#   belong         nothing this check would use names belong.
#   checkout       the checkout you point `--checkout` at is a git work tree
#                  whose committed file the run goes out on.
#   maven-opts     no `MAVEN_OPTS` is set in this shell and the checkout's
#                  `fugaro.yaml` names none: the run measures the fence's passwd
#                  alone, with no override.
#   installation   `fugaro doctor --json` in that checkout: the project and the
#                  region every read below is scoped to.
#   version        the build you have, recorded.
#   launch         ONE run is launched in the checkout. This SPENDS MONEY.
#   run            the run is followed to its end, bounded (`fugaro runs ls
#                  --json`), and its own record is read out of the runs bucket
#                  (`gcloud storage cat`).
#   build          the record carries a `fugaro verify build` record, so the
#                  build really ran inside the fence.
#   fence-passwd   the build got past the local-repository error: a build record
#                  PASSED, or — when every build record failed — neither the
#                  run's report nor any of its transcripts carries the
#                  `/root/.m2` line. A run whose output the bucket does not hold
#                  is UNVERIFIED rather than a pass.
#   restore        what this check changed, said rather than assumed: it creates
#                  nothing, and the run it launched is left to end on its own.
#
# Usage:      bash scripts/live-checks/check-1160-fence-passwd.sh \
#               --checkout <the Maven repository's checkout> \
#               [--installation <name>] [--gcp-project <project>] \
#               [--region <region>] [--bucket <the runs bucket>] [--dry-run]
#             --dry-run prints the plan and calls NOTHING: no gcloud, no fugaro,
#                       no run. It is the way to read what a real run would do
#                       before spending anything.
#             --checkout  the checkout of the repository whose runs this check
#                         is about; the run is launched in it.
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
#             (scripts/live-checks/check-1160-fence-passwd_test.sh) drives it
#             against fake `fugaro` and fake `gcloud` on PATH, with no network,
#             no cloud project and no run at all.
# Cleanup:    the scratch directory is removed from the exit trap, on every way
#             out including a Ctrl-C, and the `restore` row says whether it
#             really went. NOTHING ELSE IS CREATED.
# Output:     progress on stderr, ONE block on stdout headed CHECK 1160 RESULT,
#             whose last line is the verdict and the exit status:
#
#               CHECK 1160 RESULT: PASS (exit 0)        every criterion held;
#               CHECK 1160 RESULT: FAIL (exit 1)        a criterion was measured
#                                                       and failed;
#               CHECK 1160 RESULT: INCOMPLETE (exit 2)  the run stopped before it
#                                                       could measure everything;
#               CHECK 1160 RESULT: INCOMPLETE (exit 3)  it ran to the end and at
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
BUILD_PASSED=""

# The line #5289 filed, and the whole subject of this check. It is matched with
# grep -F, so its spaces and slashes are literal.
ERROR_LINE='Could not create local repository at /root/.m2/repository'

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
  fact aborted FAIL "an internal error ended the run at line $line of the script; nothing is concluded about the fence's passwd"
  owner "stopped: an internal error ended the run (line $line)"
  exit 2
}

need() {
  command -v "$1" >/dev/null 2>&1 || die "Check 1160 needs '$1' on PATH and it is not there${2:+ ($2)}"
}
need_tools() {
  command -v bash >/dev/null 2>&1 || die "Check 1160 needs bash"
  local t
  for t in mktemp git python3 gcloud fugaro; do need "$t"; done
}

# ------------------------------------------------------------- scratch + traps
SCRATCH=""
SCRATCH_MARKER=".chk1160-mine"
SCRATCH_REMOVED=no
FACTS_CAPTURED=""
KEEP_SCRATCH=${CHECK1160_KEEP_SCRATCH:-}
RESTORE_VERDICT=""
RESTORE_NOTE=""

scratch_up() {
  SCRATCH=$(mktemp -d "${TMPDIR:-/tmp}/chk1160.XXXXXXXX") || die "Check 1160 cannot make a scratch directory"
  chmod 700 "$SCRATCH"
  : >"$SCRATCH/$SCRATCH_MARKER"
  FACTS_FILE="$SCRATCH/facts"
  : >"$FACTS_FILE"
  if (cd "$SCRATCH" && git rev-parse --show-toplevel >/dev/null 2>&1); then
    die "Check 1160 stopped: $SCRATCH is inside a git work tree, so what it writes could be committed by accident — set TMPDIR outside every repository and run again"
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
    say "CHECK1160_KEEP_SCRATCH is set: $SCRATCH is kept"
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

# -------------------------------------------------------------------- guards
guard_agent() {
  local marker found=""
  for marker in CLAUDECODE CLAUDE_CODE_ENTRYPOINT CLAUDE_CODE_REMOTE CURSOR_AGENT AI_AGENT; do
    if [ -n "$(eval "printf '%s' \"\${$marker:-}\"")" ]; then
      found="${found}${found:+, }$marker"
    fi
  done
  [ -z "$found" ] ||
    stop "this shell carries $found, so it is a coding agent's session, and no agent runs any step of Check 1160: it launches a paid run against a real installation. Run it yourself: bash scripts/live-checks/check-1160-fence-passwd.sh --checkout <the Maven repository's checkout>"
  fact agent-session PASS "this shell carries no coding agent's marker, so the run this check launches is launched by you"
}

guard_xtrace() {
  if [ "$XTRACE_AT_START" = yes ]; then
    stop "this shell is tracing (bash -x), and its trace would print the arguments of every command this check runs, including the launch. Run it without -x: bash scripts/live-checks/check-1160-fence-passwd.sh"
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
  [ -n "$CHECKOUT" ] || die "Check 1160 needs --checkout: the checkout of the Maven repository whose runs it is about (the run is launched in it). Usage: bash scripts/live-checks/check-1160-fence-passwd.sh --checkout <the Maven repository's checkout>"
  [ -d "$CHECKOUT" ] || stop "--checkout names $CHECKOUT, and that is not a directory"
  local top
  top=$(git -C "$CHECKOUT" rev-parse --show-toplevel 2>/dev/null || true)
  [ -n "$top" ] || stop "--checkout names $CHECKOUT, and it is not a git work tree: this check launches a run in it, and a run goes out on a checkout"
  CHECKOUT=$(cd "$top" && pwd)
  [ -f "$CHECKOUT/fugaro.yaml" ] || stop "$CHECKOUT carries no fugaro.yaml, so it is not a repository a run goes out on: point --checkout at the checkout of the repository this check is about"
  local url rc=0
  url=$(trap exit ERR; git -C "$CHECKOUT" remote get-url origin 2>/dev/null) || rc=$?
  [ "$rc" = 0 ] && [ -n "$url" ] ||
    stop "$CHECKOUT has no 'origin' remote, so this check cannot name the repository the run it launches is charged to (fugaro run resolves it from the same remote)"
  local rc2=0
  REPO_NAME=$(trap exit ERR; repo_of "$url") || rc2=$?
  [ "$rc2" = 0 ] && [ -n "$REPO_NAME" ] ||
    stop "the origin remote of $CHECKOUT ($url) does not name a repository this check can read as owner/name"
  fact checkout PASS "$CHECKOUT is a git work tree carrying the fugaro.yaml the run goes out on, and its origin remote names ${REPO_NAME}"
}

# step_maven_opts holds the check's own premise: Check 1160 is about the fence's
# passwd alone, with no `MAVEN_OPTS` override, so an override anywhere this check
# can see is a STOP rather than something to measure.
step_maven_opts() {
  if [ -n "${MAVEN_OPTS:-}" ]; then
    fact maven-opts FAIL "MAVEN_OPTS is set in this shell, and Check 1160 measures the fence's passwd alone, with no override: with it in scope the run would prove nothing. Unset it and run again"
    stop "MAVEN_OPTS is set in this shell"
  fi
  if grep -q 'MAVEN_OPTS' "$CHECKOUT/fugaro.yaml" 2>/dev/null; then
    fact maven-opts FAIL "$CHECKOUT/fugaro.yaml names MAVEN_OPTS, so the run's build would carry an override this check must not measure: remove it, or point --checkout at the repository as it is without one, and run again"
    stop "$CHECKOUT/fugaro.yaml names MAVEN_OPTS"
  fi
  fact maven-opts PASS "MAVEN_OPTS is unset in this shell and $CHECKOUT/fugaro.yaml names it nowhere: the run below measures the fence's passwd alone, with no override"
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
  fact version PASS "${v:-fugaro version printed nothing} — the build this check drives: the fence and the passwd it binds are the ones you installed"
}

step_launch() {
  say "launching ONE run in $CHECKOUT (this spends money, bounded by the repository's per-run cap)"
  cat >"$SCRATCH/task.md" <<'TASK'
# Task: check1160 — one run whose fenced Maven build finds $HOME/.m2

Change nothing that matters: add one line to README.md naming this run as Check
1160's fence-passwd run, and open a pull request.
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
  fact launch PASS "the run ${RUN_ID} of ${RUN_REF} was launched in ${CHECKOUT}: the rows below read its own record"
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
      unmeasured run "the run ${RUN_ID} is still not terminal after this check's own wait of ${WAIT_SECONDS}s: whether the build got past the local-repository error is NOT measured. Read it yourself ('fugaro watch', then the run's own record) and record the outcome in the register's section"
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

step_build() {
  local rc=0 lines
  lines=$(trap exit ERR; record_builds "$SCRATCH/record.json") || rc=$?
  if [ "$rc" != 0 ]; then
    unmeasured build "the run's record is not a JSON document this check can read as a run record: $SCRATCH/record.json"
    stop "the record could not be read as a record"
  fi
  if [ -z "$lines" ]; then
    fact build FAIL "the run's record carries no build verify record, so 'fugaro verify build' did not run and whether it got past the local-repository error is not measurable: $SCRATCH/record.json holds no record with kind 'build'. A repository whose commands.build is empty runs no build, and this check has nothing to measure"
    return 0
  fi
  local count=0 passed=no line
  while IFS= read -r line; do
    [ -n "$line" ] || continue
    count=$((count + 1))
    [ "${line#*|}" = true ] && passed=yes
  done <<<"$lines"
  if [ "$passed" = yes ]; then
    BUILD_PASSED=yes
    fact build PASS "the run's record carries ${count} build verify record(s) and at least one PASSED: 'fugaro verify build' ran inside the fence and a build completed"
  else
    fact build PASS "the run's record carries ${count} build verify record(s), and every one failed: 'fugaro verify build' ran inside the fence. Whether it failed ON the local-repository error is the fence-passwd row below"
  fi
}

# step_fence_passwd is the check's own criterion: the fenced build got past
# #5289's error. A build record that passed settles it outright. When every
# build record failed, the error has to be absent from the output the bucket
# holds of the run — its report and its transcripts — since a build that failed
# ON the error printed it there.
step_fence_passwd() {
  if [ "$BUILD_PASSED" = yes ]; then
    fact fence-passwd PASS "a 'fugaro verify build' PASSED, so the build got past '${ERROR_LINE}': a build that reached its own success never failed on the passwd's home"
    return 0
  fi
  say "every build record failed; reading the run's output for the local-repository error: report.md and the transcripts"
  local sources=0 transcripts=0 rc=0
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
    fact fence-passwd UNVERIFIED "no build verify record passed and the run's output could not be read from the runs bucket (report.md and transcripts/), so whether the build failed ON '${ERROR_LINE}' is NOT measured: read the run's own output ('fugaro watch', the agent's transcript) and record the outcome in the register's section"
    return 0
  fi
  if grep -qF "$ERROR_LINE" "$SCRATCH/run-output.txt"; then
    fact fence-passwd FAIL "the run's output carries '${ERROR_LINE}': the fenced build still reads /root as its home, so the fence's passwd did not give uid 0 the run's \$HOME. The lines this check read are in $SCRATCH/run-output.txt"
    return 0
  fi
  fact fence-passwd PASS "every build verify record failed and none of the run's readable output (report.md and ${transcripts} transcript(s)) carries '${ERROR_LINE}': the fenced build got past the local-repository error and failed for another reason — on a shared profile job, the fence's missing network (#5288)"
}

# --------------------------------------------------------------------- the plan
plan() {
  say "CHECK 1160 plan (dry run: nothing below is run, and no row in the block was measured)"
  say "  [read] git -C <checkout> rev-parse --show-toplevel, the checkout's fugaro.yaml, and its origin remote — the owner/name the run below is charged to"
  say "  [read] this shell's MAVEN_OPTS and the checkout's fugaro.yaml — the check measures the fence's passwd alone, with no override"
  say "  [network, read] fugaro doctor --json (in <checkout>) — the project and the region every read below is scoped to (they are the installation's own, and what it answers is held to the belong guard too)"
  say "  [network, ONE PAID RUN] fugaro run --task-file <a task this check writes> --json (in <checkout>) — the run whose record the rows below read. It costs its model spend, bounded by the repository's per-run cap"
  say "  [network, reads] fugaro runs ls --json, polled until the run is terminal — then gcloud storage cat gs://<bucket>/runs/<slug>/<run>/result.json, the run's own record"
  say "  [network, reads] gcloud storage cat report.md and gcloud storage ls/cat transcripts/ — the run's output, searched for '${ERROR_LINE}'"
  say "  [nothing created] no policy is published, no record is written and no credential is minted; the run it launches is left to end on its own"
  local key
  for key in checkout maven-opts installation version launch run build fence-passwd; do
    fact "$key" INFO "planned: a real run measures this row; --dry-run did not"
  done
  BELONG_VERDICT=INFO
  BELONG_DETAIL="the guard ran on what you typed (--installation ${INSTALLATION:-<unset>}, --gcp-project ${GCP_PROJECT:-<unset>}, --region ${REGION:-<unset>}) and passed it; --dry-run read no fugaro doctor --json, so the checkout's own answer is the part a real run adds to this row"
  fact dry-run PASS "the plan was printed and nothing was run: no launch, no cloud call and no model call"
}

# The block's shape does not depend on how far the run got: the keys below are
# printed in this order, one that was never reached reads `FAIL — not reached`,
# and any other recorded key follows in the order the run recorded it.
BLOCK_KEYS=(agent-session xtrace belong checkout maven-opts installation version
  launch run build fence-passwd restore scratch-removed)

print_block() { # print_block FACTS STATUS — always on the owner's own stdout
  local facts=$1 status=$2
  local key printed=""
  printf '\nCHECK 1160 RESULT\n' >&3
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
    printed="$printed$key"$'\n'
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
  printf 'CHECK 1160 RESULT: %s (exit %s)\n' "$verdict" "$status" >&3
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
Check 1160 — the fence's passwd: a fenced Maven build finds $HOME/.m2, not
/root/.m2. Run by YOU, after 0.39.1 is installed through the real `fugaro
update`. It launches ONE paid run.

Usage:
  bash scripts/live-checks/check-1160-fence-passwd.sh \
    --checkout <the Maven repository's checkout> \
    [--installation <name>] [--gcp-project <project>] [--region <region>] \
    [--bucket <the runs bucket>] [--dry-run]
  bash scripts/live-checks/check-1160-fence-passwd.sh --dry-run
  bash scripts/live-checks/check-1160-fence-passwd.sh --help

Every row it prints is one criterion of Check 1160; the last line of the block is
the verdict and the exit status:

  PASS (exit 0)        every criterion held
  FAIL (exit 1)        a criterion was measured and failed
  INCOMPLETE (exit 2)  the run stopped before it could measure everything
  INCOMPLETE (exit 3)  at least one row reads UNVERIFIED
USAGE
}

# ---------------------------------------------------------------------- inputs
CHECKOUT=${CHECK1160_CHECKOUT:-}
INSTALLATION=${CHECK1160_INSTALLATION:-}
GCP_PROJECT=${CHECK1160_GCP_PROJECT:-}
REGION=${CHECK1160_REGION:-}
BUCKET=${CHECK1160_BUCKET:-}
DRY_RUN=${CHECK1160_DRY_RUN:-}
WAIT_SECONDS=${CHECK1160_WAIT_SECONDS:-3600}
POLL_SECONDS=${CHECK1160_POLL_SECONDS:-20}
# REPO_NAME and DOCTOR_* are resolved from the checkout itself.
REPO_NAME=
DOCTOR_NAME=
DOCTOR_GCP=
DOCTOR_REGION=
BELONG_VERDICT=
BELONG_DETAIL=

while [ $# -gt 0 ]; do
  case "$1" in
  --help | -h)
    usage
    exit 0
    ;;
  --checkout) [ $# -ge 2 ] || die "--checkout needs the checkout's path"; CHECKOUT=$2; shift 2 ;;
  --installation) [ $# -ge 2 ] || die "--installation needs the installation's name"; INSTALLATION=$2; shift 2 ;;
  --gcp-project) [ $# -ge 2 ] || die "--gcp-project needs the project id"; GCP_PROJECT=$2; shift 2 ;;
  --region) [ $# -ge 2 ] || die "--region needs the Cloud Run region"; REGION=$2; shift 2 ;;
  --bucket) [ $# -ge 2 ] || die "--bucket needs the runs bucket's name"; BUCKET=$2; shift 2 ;;
  --dry-run) DRY_RUN=1; shift ;;
  *) die "unknown argument: $1" ;;
  esac
done

FUGARO_BIN=$(command -v fugaro || true)
[ -n "$FUGARO_BIN" ] || die "Check 1160 needs 'fugaro' on PATH: it drives the build you have installed, and it is not there"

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
  step_maven_opts
  step_installation
  step_version
  step_launch
  step_run
  step_build
  step_fence_passwd
}

trap finish EXIT
trap on_signal INT TERM HUP
main "$@"
