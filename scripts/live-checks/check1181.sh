#!/usr/bin/env bash
# Check 1181 -- the update lease on the real server clock, as ONE script YOU run,
# one step per machine.
#
# It is K1 of docs/project-config-publishing/implementation-plan.md (reconciliation
# section 8, U1): a second update fails fast naming the holder, a dead holder's
# lease expires after five minutes for a caller that does not wait, `--wait` waits
# for it, `project lease break` clears a live one, and the update pins the config
# generations it applies. Run it on a sandbox installation from two machines,
# NEVER `belong`. The holder is a real `fugaro update` that `hold` freezes
# (SIGSTOP) as soon as the lease shows its pins: a frozen process renews nothing,
# which is what a killed one does, and `release` ends it.
#
#   A  hold      start an update, wait for the lease and its pins, freeze it.
#   B  refuse    an update from B fails fast and names A (within 5 minutes of hold).
#   B  takeover  waits for the lease to be five minutes old by the server's
#                clock, then an update WITHOUT --wait takes over and finishes.
#   A  release   resume A's update: it stops at its next stage, saying why.
#   A  hold, B  break     `project lease break` clears the live lease; A  release.
#   A  hold, B  wait      an update WITH --wait waits out the lease and finishes.
#
# Usage:  bash scripts/live-checks/check1181.sh <hold|refuse|takeover|wait|break|release> --project <name> [--dry-run]
#         --dry-run only reads the lease (`fugaro project lease`) and prints what
#         the step would do: it starts, breaks and kills NOTHING.
# Needs:  bash, python3, fugaro. Knobs: CHECK1181_POLL (default 15 seconds),
#         CHECK1181_HOLD_WAIT (default 300 seconds to see the lease),
#         CHECK1181_TTL (default 300, the lease's duration),
#         CHECK1181_FAST (default 60, what "fast" means for `refuse`),
#         CHECK1181_HOLDER (a case pattern for the frozen update's command line,
#         default: argv0 fugaro, then update; `release` signals nothing else).
# Where:  the sandbox project you name, never `belong`. Costs: real updates.
# Runs:   by YOU; refused in a coding agent's session. Its test (check1181_test.sh)
#         drives it against a fake `fugaro` held to the real CLI.
# Output: progress on stderr, a block on stdout ending
#         `CHECK 1181 RESULT: PASS|FAIL|INCOMPLETE (exit N)`: 0 PASS, 1 FAIL, 2 a
#         guard stop (the step did not run).
set -Eeuo pipefail
{ set +x; } 2>/dev/null
unset BASH_XTRACEFD 2>/dev/null || true

PROG=${0##*/}
say() { printf '%s: %s\n' "$PROG" "$*" >&2; }

STEP="" PROJECT=${CHECK1181_PROJECT:-} DRY=""
POLL=${CHECK1181_POLL:-15} HOLD_WAIT=${CHECK1181_HOLD_WAIT:-300} TTL=${CHECK1181_TTL:-300} FAST=${CHECK1181_FAST:-60}
FACTS="" ABORT="" STARTED=""
scratch=$(mktemp -d "${TMPDIR:-/tmp}/check1181.XXXXXX")

fact() { FACTS="${FACTS}${FACTS:+$'\n'}$1|$2|$3"; } # KEY PASS|FAIL detail

# is_update_pid PID: the process is `fugaro update` (argv0's basename fugaro, then
# update), or matches CHECK1181_HOLDER when that is set (the test's fake).
is_update_pid() {
  local cmd
  cmd=$(ps -o command= -p "$1" 2>/dev/null) || return 1
  if [ -n "${CHECK1181_HOLDER:-}" ]; then
    # shellcheck disable=SC2254
    case "$cmd" in ${CHECK1181_HOLDER}) return 0 ;; esac
    return 1
  fi
  # shellcheck disable=SC2086
  set -- $cmd
  [ "${1##*/}" = fugaro ] && [ "${2:-}" = update ]
}

finish() {
  local status=$?
  trap - EXIT
  rm -rf "$scratch"
  if [ -n "$STARTED" ]; then # hold aborted after it started an update: do not leave it running
    if is_update_pid "$STARTED"; then kill -9 "$STARTED" 2>/dev/null || true; fi
    rm -f "$pidfile"
  fi
  [ -z "$ABORT" ] || { status=2; fact stopped STOPPED "$ABORT"; }
  local v=PASS
  grep -q '|FAIL|' <<<"$FACTS" && v=FAIL
  if [ "$status" = 0 ]; then [ "$v" = PASS ] || status=1; else v=INCOMPLETE; fi
  printf '\nCHECK 1181 RESULT\n'
  while IFS='|' read -r key state detail; do
    [ -n "$key" ] || continue
    printf '  %-10s %-8s %s\n' "$key" "$state" "$detail"
  done <<<"$FACTS"
  printf 'CHECK 1181 RESULT: %s (exit %s)\n' "$v" "$status"
  exit "$status"
}
trap finish EXIT

stop() {
  ABORT=$1
  say "stopped: $1"
  exit 2
}

usage="Usage: bash scripts/live-checks/check1181.sh <hold|refuse|takeover|wait|break|release> --project <name> [--dry-run]"
for marker in CLAUDECODE CLAUDE_CODE_ENTRYPOINT CLAUDE_CODE_REMOTE CURSOR_AGENT AI_AGENT; do
  [ -z "${!marker:-}" ] || stop "$marker is set, so this is a coding agent's session: Check 1181 is yours to run, and no agent runs any step of it"
done
while [ $# -gt 0 ]; do
  case "$1" in
  hold | refuse | takeover | wait | break | release) STEP=$1 ;;
  --project)
    [ $# -ge 2 ] || stop "--project needs a value. $usage"
    PROJECT=$2
    shift
    ;;
  --dry-run) DRY=yes ;;
  -h | --help)
    awk 'NR > 1 && /^set -/ { exit } NR > 1 { sub(/^# ?/, ""); print }' "$0"
    trap - EXIT
    rm -rf "$scratch"
    exit 0
    ;;
  *) stop "unknown argument: $1. $usage" ;;
  esac
  shift
done
[ -n "$STEP" ] || stop "name a step. $usage"
[ -n "$PROJECT" ] || stop "name the sandbox project with --project. $usage"
case "$(printf '%s' "$PROJECT" | tr '[:upper:]' '[:lower:]')" in *belong*) stop "project $PROJECT names belong: Check 1181 is for a sandbox installation, never belong" ;; esac
case "$POLL$HOLD_WAIT$TTL$FAST" in *[!0-9]* | "") stop "the CHECK1181_ knobs are whole seconds" ;; esac
[ "$POLL" -ge 1 ] || stop "CHECK1181_POLL must be at least 1"
for tool in fugaro python3; do command -v "$tool" >/dev/null 2>&1 || stop "$tool is not on PATH"; done
export FUGARO_PROJECT=$PROJECT
pidfile=${CHECK1181_PIDFILE:-${TMPDIR:-/tmp}/check1181.$PROJECT.pid}
holderlog=${pidfile%.pid}.log

RC=0
run() { # run LABEL CMD...: output to $scratch/LABEL.out, status in RC
  local label=$1
  shift
  say "$*"
  RC=0
  "$@" >"$scratch/$label.out" 2>&1 || RC=$?
}
out() { cat "$scratch/$1.out"; }
oneline() { tr '\n' ' ' <"$scratch/$1.out" | head -c 200; }

# lease: reads the lease into HELD, HOST, AGE and PINS (empty when not held).
HELD="" HOST="" AGE="" PINS=""
lease() {
  run lease fugaro project lease --json
  [ "$RC" = 0 ] || stop "project lease could not be read: $(oneline lease)"
  local f
  f=$(python3 -c 'import json,sys
d=json.load(sys.stdin)
print("yes" if d.get("held") else "no", d.get("host",""), d.get("age_seconds",""), ",".join(sorted(d.get("pins") or {})))' <"$scratch/lease.out") || stop "project lease --json is not a document this reads"
  # shellcheck disable=SC2086
  set -- $f
  HELD=$1 HOST=${2:-} AGE=${3:-} PINS=${4:-}
}

need_held() { lease; [ "$HELD" = yes ] || stop "no update lease is held on $PROJECT: run the hold step on the other machine first"; }

plan() { # plan TEXT: the dry run's whole output
  say "dry run: $1"
  trap - EXIT
  rm -rf "$scratch"
  printf 'CHECK 1181 DRY RUN: %s (exit 0)\n' "$1"
  exit 0
}

case "$STEP" in
hold)
  lease
  [ "$HELD" = no ] || stop "an update lease is already held on $PROJECT by $HOST: wait for it or run Check 1181's break step"
  [ -z "$DRY" ] || plan "would start a fugaro update on $PROJECT, wait up to ${HOLD_WAIT}s for its lease and pins, and freeze it"
  [ ! -e "$pidfile" ] || stop "$pidfile exists: run the release step first"
  nohup fugaro update </dev/null >"$holderlog" 2>&1 &
  pid=$!
  echo "$pid" >"$pidfile"
  STARTED=$pid
  waited=0
  while :; do
    lease
    [ "$HELD" = yes ] && [ -n "$PINS" ] && break
    kill -0 "$pid" 2>/dev/null || { rm -f "$pidfile"; stop "the update ended before its lease showed pins; see $holderlog"; }
    [ "$waited" -lt "$HOLD_WAIT" ] || { kill -9 "$pid" 2>/dev/null || true; rm -f "$pidfile"; stop "no lease with pins after ${HOLD_WAIT}s; see $holderlog"; }
    sleep "$POLL"
    waited=$((waited + POLL))
  done
  kill -STOP "$pid"
  STARTED=""
  fact pin PASS "the lease pinned: $PINS"
  fact hold PASS "update pid $pid holds the lease, frozen; do refuse within 5 minutes"
  say "next: on machine B, bash scripts/live-checks/check1181.sh refuse --project $PROJECT"
  ;;
refuse)
  need_held
  [ -z "$DRY" ] || plan "would run fugaro update and expect a refusal naming $HOST within ${FAST}s"
  start=$SECONDS
  run refuse fugaro update
  took=$((SECONDS - start))
  if [ "$RC" != 0 ] && grep -q "is updating project" <<<"$(out refuse)" && grep -qF -- "$HOST" <<<"$(out refuse)"; then
    fact refuse PASS "refused naming $HOST"
  else
    fact refuse FAIL "want a refusal naming $HOST; exit $RC: $(oneline refuse)"
  fi
  if [ "$took" -le "$FAST" ]; then fact fast PASS "refused in ${took}s"; else fact fast FAIL "took ${took}s, want at most ${FAST}s"; fi
  say "next: bash scripts/live-checks/check1181.sh takeover --project $PROJECT"
  ;;
takeover | wait)
  need_held
  if [ -n "$DRY" ]; then
    if [ "$STEP" = takeover ]; then plan "would wait until the lease is ${TTL}s old on the server clock, then run fugaro update without --wait"; fi
    plan "would run fugaro update --wait and expect it to wait out the lease and finish"
  fi
  extra=""
  if [ "$STEP" = takeover ]; then
    [ -n "$AGE" ] || stop "project lease gave no age for the lease, so the five minutes cannot be read: run takeover again, or use the wait step"
    while [ "$AGE" -lt "$TTL" ]; do
      say "the lease is ${AGE}s old, waiting for ${TTL}s by the server's clock"
      sleep "$POLL"
      lease
      [ "$HELD" = yes ] || break
      [ -n "$AGE" ] || stop "project lease gave no age for the lease: run takeover again"
    done
  else
    extra=--wait
  fi
  # shellcheck disable=SC2086
  run take fugaro update $extra
  if [ "$RC" = 0 ]; then fact "$STEP" PASS "update ${extra:-without --wait} took over the dead holder's lease and finished"; else fact "$STEP" FAIL "exit $RC: $(oneline take)"; fi
  lease
  if [ "$HELD" = no ]; then fact released PASS "no lease is held afterwards"; else fact released FAIL "a lease is still held by $HOST"; fi
  say "next: on machine A, bash scripts/live-checks/check1181.sh release --project $PROJECT"
  ;;
break)
  need_held
  [ -z "$DRY" ] || plan "would run fugaro project lease break on the lease $HOST holds"
  run brk fugaro project lease break
  if [ "$RC" = 0 ] && grep -q "removed the update lease" <<<"$(out brk)"; then fact break PASS "the live lease was removed"; else fact break FAIL "exit $RC: $(oneline brk)"; fi
  lease
  if [ "$HELD" = no ]; then fact cleared PASS "no lease is held afterwards"; else fact cleared FAIL "a lease is still held by $HOST"; fi
  say "next: on machine A, bash scripts/live-checks/check1181.sh release --project $PROJECT"
  ;;
release)
  [ -e "$pidfile" ] || stop "$pidfile does not exist: nothing here is frozen"
  pid=$(cat "$pidfile")
  if ! is_update_pid "$pid"; then
    rm -f "$pidfile"
    stop "pid $pid is not a fugaro update (it ended, or the number was reused): the stale $pidfile is removed and nothing was signalled"
  fi
  [ -z "$DRY" ] || plan "would resume update pid $pid and expect it to stop at its next stage"
  kill -CONT "$pid" 2>/dev/null || true
  waited=0
  while kill -0 "$pid" 2>/dev/null && [ "$waited" -lt "$HOLD_WAIT" ]; do
    sleep "$POLL"
    waited=$((waited + POLL))
  done
  if kill -0 "$pid" 2>/dev/null; then
    kill -9 "$pid" 2>/dev/null || true
    fact stopped FAIL "update pid $pid kept running ${HOLD_WAIT}s after its lease was gone"
  elif grep -q "stopped there" "$holderlog" 2>/dev/null; then
    fact stopped PASS "the old update stopped at its next stage and said why"
  else
    fact stopped FAIL "the old update ended without saying its lease was lost; see $holderlog"
  fi
  rm -f "$pidfile"
  ;;
esac
