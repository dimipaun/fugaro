#!/usr/bin/env bash
# Check 1270 (lazy cache entries) — a cache entry with `shards` is restored only
# when a verify runs one of its shards, as ONE script YOU run.
#
# It is T8 of docs/cache-shards/implementation-plan.md: run it after the release
# carrying T1-T5 is installed and `fugaro update` has run, on a checkout of a
# repository with TWO shards and one cache entry each (`shards: [app-a]`,
# `shards: [app-b]`). It launches FOUR paid runs, one after another, and reads
# each run's own log (`fugaro logs RUN --json`):
#
#   aonly   changes --a-file, which only app-a selects: ONE `lazy cache restore`, one
#            restore or miss, at most one `cache written`.
#   both     changes --a-file and --b-file: TWO of each.
#   neither  changes --none-file, which no shard selects: no lazy restore, no restore,
#            no miss, no write.
#   link     on --link-ref, a branch that commits a link at app-a's cache root, and
#            changes --a-file: one `cache skipped`, no lazy restore, no restore.
#
# The log carries no entry name (`fugaro logs --json` prints the message only), so
# the script counts lines; that the archives sit under the right entry is yours to
# read (the checklist has the command). Every run is cut from an explicit ref; the
# link branch must be PUSHED to origin.
#
# Usage:      bash scripts/live-checks/check-1270-cache-shards.sh --checkout <a checkout> \
#               --a-file <path> --b-file <path> --link-ref <branch> [--none-file CHECK1270.md] [--base-ref main] [--dry-run]
# Needs:      bash, mktemp, python3, fugaro. Knobs: CHECK1270_WAIT_SECONDS
#             (default 7200, per run, at least 1) and CHECK1270_POLL_SECONDS
#             (default 60, at least 1).
# Where:      the installation and repository you name, NEVER `belong`.
# Costs:      four paid runs, each bounded by the repository's per-run cap.
# Runs:       by YOU. Refused in a coding agent's session (CLAUDECODE and kin);
#             its own test drives it against a fake `fugaro`.
# Output:     progress on stderr, a block on stdout ending
#             `CHECK 1270 RESULT: PASS|FAIL|INCOMPLETE (exit N)`: 0 PASS, 1 FAIL,
#             2 stopped before it measured, 3 a row UNVERIFIED.
set -Eeuo pipefail

XTRACE=no
case "${-:-}" in *x*) XTRACE=yes ;; esac
case "${SHELLOPTS:-}" in *xtrace*) XTRACE=yes ;; esac
case "${BASHOPTS:-}" in *xtrace*) XTRACE=yes ;; esac
{ set +x; } 2>/dev/null

PROG=${0##*/}
say() { printf '%s: %s\n' "$PROG" "$*" >&2; }

CHECKOUT="" A_FILE="" B_FILE="" LINK_REF="" NONE_FILE=CHECK1270.md BASE_REF=main DRY_RUN=""
WAIT_SECONDS=${CHECK1270_WAIT_SECONDS:-7200}
POLL_SECONDS=${CHECK1270_POLL_SECONDS:-60}
case "$WAIT_SECONDS$POLL_SECONDS" in *[!0-9]* | "") WAIT_SECONDS=bad ;; esac
SCRATCH="" FACTS="" ABORT=""

fact() { FACTS="${FACTS}${FACTS:+$'\n'}$1|$2|$3"; } # KEY PASS|FAIL|UNVERIFIED detail

verdict() {
  awk -F'|' '$2 == "FAIL" { f = 1 } $2 == "UNVERIFIED" { u = 1 } END { print f ? "FAIL" : u ? "UNVERIFIED" : "PASS" }' <<<"$1"
}

finish() {
  local status=$?
  trap - EXIT
  [ -z "$SCRATCH" ] || rm -rf "$SCRATCH"
  local v
  [ -z "$ABORT" ] || { status=2; fact stopped STOPPED "$ABORT"; }
  v=$(verdict "$FACTS")
  if [ "$status" = 0 ]; then
    case "$v" in PASS) status=0 ;; FAIL) status=1 ;; *) status=3 ;; esac
  fi
  printf '\nCHECK 1270 RESULT\n'
  while IFS='|' read -r key state detail; do
    [ -n "$key" ] || continue
    printf '  %-12s %-11s %s\n' "$key" "$state" "$detail"
  done <<<"$FACTS"
  case "$status" in 2 | 3) v=INCOMPLETE ;; esac
  printf 'CHECK 1270 RESULT: %s (exit %s)\n' "$v" "$status"
  exit "$status"
}
trap finish EXIT

stop() {
  ABORT=$1
  say "stopped: $1"
  exit 2
}

found=""
for marker in CLAUDECODE CLAUDE_CODE_ENTRYPOINT CLAUDE_CODE_REMOTE CURSOR_AGENT AI_AGENT; do
  [ -z "${!marker:-}" ] || found="${found}${found:+, }$marker"
done
[ -z "$found" ] || stop "this shell carries $found, so it is a coding agent's session, and no agent runs any step of Check 1270: it launches paid runs. Run it yourself: bash scripts/live-checks/check-1270-cache-shards.sh --checkout <a checkout> ..."
[ "$WAIT_SECONDS" != bad ] && [ "$WAIT_SECONDS" -ge 1 ] && [ "$POLL_SECONDS" -ge 1 ] ||
  stop "CHECK1270_WAIT_SECONDS and CHECK1270_POLL_SECONDS must be whole numbers of at least 1"
[ "$XTRACE" = no ] || stop "this shell is tracing (bash -x); run it without -x"

usage="Usage: bash scripts/live-checks/check-1270-cache-shards.sh --checkout <a checkout> --a-file <path> --b-file <path> --link-ref <branch> [--none-file <path>] [--base-ref <branch>] [--dry-run]"
while [ $# -gt 0 ]; do
  case "$1" in
  --checkout | --a-file | --b-file | --link-ref | --none-file | --base-ref)
    [ $# -ge 2 ] || stop "$1 needs a value. $usage"
    case "$1" in
    --checkout) CHECKOUT=$2 ;;
    --a-file) A_FILE=$2 ;;
    --b-file) B_FILE=$2 ;;
    --link-ref) LINK_REF=$2 ;;
    --none-file) NONE_FILE=$2 ;;
    --base-ref) BASE_REF=$2 ;;
    esac
    shift 2
    ;;
  --dry-run)
    DRY_RUN=yes
    shift
    ;;
  *) stop "unknown argument $1. $usage" ;;
  esac
done
[ -n "$CHECKOUT" ] && [ -n "$A_FILE" ] && [ -n "$B_FILE" ] && [ -n "$LINK_REF" ] || stop "Check 1270 needs --checkout, --a-file, --b-file and --link-ref. $usage"
for t in mktemp python3 fugaro; do command -v "$t" >/dev/null 2>&1 || stop "Check 1270 needs '$t' on PATH"; done
[ -d "$CHECKOUT" ] || stop "--checkout names $CHECKOUT, and that is not a directory"
[ -f "$CHECKOUT/fugaro.yaml" ] || stop "$CHECKOUT carries no fugaro.yaml, so it is not a repository this check reads"
grep -Eq '^[[:space:]-]*shards:' "$CHECKOUT/fugaro.yaml" || stop "$CHECKOUT/fugaro.yaml has no cache entry with shards: Check 1270 runs on a repository with two"

if [ -n "$DRY_RUN" ]; then
  say "plan: no fugaro is called, nothing is launched"
  say "  [read]        fugaro doctor --json (in $CHECKOUT): the project, held to the never-belong guard"
  say "  [PAID RUN 1]  fugaro run --ref $BASE_REF changing $A_FILE; expects one lazy cache restore"
  say "  [PAID RUN 2]  fugaro run --ref $BASE_REF changing $A_FILE and $B_FILE; expects two"
  say "  [PAID RUN 3]  fugaro run --ref $BASE_REF changing $NONE_FILE; expects none, and no write"
  say "  [PAID RUN 4]  fugaro run --ref $LINK_REF changing $A_FILE; expects one cache skipped, no lazy restore"
  say "  [read]        fugaro logs <run> --json and fugaro runs show <run> --json, polled until each outcome is set"
  fact dry-run PASS "the plan was printed and nothing was called"
  exit 0
fi

SCRATCH=$(mktemp -d "${TMPDIR:-/tmp}/chk1270.XXXXXXXX")
chmod 700 "$SCRATCH"

jget() { # jget FILE DOTTED.KEY
  python3 - "$1" "$2" <<'PY'
import json, sys
try:
    v = json.load(open(sys.argv[1]))
    for k in sys.argv[2].split("."):
        v = v.get(k) if isinstance(v, dict) else None
except Exception:
    v = None
print("" if v is None else v)
PY
}

(cd "$CHECKOUT" && fugaro doctor --json) >"$SCRATCH/doctor.json" 2>"$SCRATCH/doctor.err" || [ $? = 1 ] ||
  stop "\`fugaro doctor --json\` did not answer in $CHECKOUT: run this check from one of your installation's checkouts"
PROJECT=$(jget "$SCRATCH/doctor.json" project.name)
GCP=$(jget "$SCRATCH/doctor.json" project.gcp_project)
[ -n "$PROJECT" ] || stop "\`fugaro doctor --json\` answered with no project, so this check cannot tell where it would launch"
case "$(tr '[:upper:]' '[:lower:]' <<<"$PROJECT $GCP")" in
*belong*) stop "the installation this checkout belongs to is '$PROJECT' ($GCP), and this check is never run there: it launches paid runs" ;;
esac
fact installation PASS "the checkout belongs to project $PROJECT ($GCP)"

# The log messages each step asserts, matched whole: `fugaro logs --json` prints
# {"time","severity","stage","stream","event","message"}, "message" being the
# runner's slog message with its attributes left out (internal/cli/logs.go).
# cachelazy.go: lazyRestore; lockcache.go: restoreEntry, writeback.
L_LAZY="lazy cache restore"
L_HIT="cache restored"
L_MISS="cache miss"
L_WRITTEN="cache written"
L_SKIPPED="cache skipped"

# cnt KEY MSG: the runner's lines whose message is exactly MSG (the agent's own output is not counted).
cnt() { grep -F -- "\"message\":\"$2\"" "$SCRATCH/$1.log" | grep -vc '"stream":"agent"' || true; }

ref() { cat "$SCRATCH/$1.ref"; }
launch() { # launch KEY "files to change" [fugaro run flags...]
  local key=$1 files=$2
  shift 2
  cat >"$SCRATCH/$key.md" <<TASK
# Task: check1270 $key, a cache run

Change nothing that matters: append one line naming Check 1270's $key run to
each of these files (create one that is missing): $files. Change no other file,
commit and open a pull request.
TASK
  say "launching run '$key' (paid, bounded by the repository's per-run cap)"
  (cd "$CHECKOUT" && fugaro run --task-file "$SCRATCH/$key.md" --json "$@") >"$SCRATCH/$key.launch.json" 2>"$SCRATCH/$key.launch.err" ||
    stop "the '$key' run could not be launched: $(head -c 300 "$SCRATCH/$key.launch.err" | tr '\n' ' ')"
  jget "$SCRATCH/$key.launch.json" run >"$SCRATCH/$key.ref"
  [ -s "$SCRATCH/$key.ref" ] || stop "the '$key' launch answered with no run ref: $(head -c 200 "$SCRATCH/$key.launch.json" | tr '\n' ' ')"
}

# wait_for KEY: leaves outcome in KEY.outcome and the runner's log in KEY.log.
wait_for() {
  local key=$1 waited=0
  while :; do
    if (cd "$CHECKOUT" && fugaro runs show "$(ref "$key")" --json) >"$SCRATCH/$key.show.json" 2>/dev/null &&
      [ -n "$(jget "$SCRATCH/$key.show.json" outcome)" ]; then
      jget "$SCRATCH/$key.show.json" outcome >"$SCRATCH/$key.outcome"
      (cd "$CHECKOUT" && fugaro logs "$(ref "$key")" --json) >"$SCRATCH/$key.log" 2>/dev/null || : >"$SCRATCH/$key.log"
      return 0
    fi
    [ "$waited" -lt "$WAIT_SECONDS" ] || return 1
    sleep "$POLL_SECONDS"
    waited=$((waited + POLL_SECONDS))
  done
}

# step KEY [launch flags...]: launches, waits, and reports whether the log can be read.
step() { # step KEY "files" [flags...]
  local key=$1
  launch "$@"
  if ! wait_for "$key"; then
    fact "$key" UNVERIFIED "run $(ref "$key") had no outcome after ${WAIT_SECONDS}s: read it yourself (fugaro watch) and record it"
    return 1
  fi
  if ! grep -q '[^[:space:]]' "$SCRATCH/$key.log"; then
    fact "$key" UNVERIFIED "fugaro logs $(ref "$key") --json answered no line: read the runner's log yourself and record it"
    return 1
  fi
}

# row KEY WANT_LAZY RESTORE_OR_MISS_MAX WRITTEN_MAX: counts the run's lines.
if step aonly "$A_FILE" --ref "$BASE_REF"; then
  lz=$(cnt aonly "$L_LAZY") rs=$(($(cnt aonly "$L_HIT") + $(cnt aonly "$L_MISS"))) wr=$(cnt aonly "$L_WRITTEN")
  if [ "$lz" != 1 ] || [ "$rs" != 1 ]; then
    fact aonly FAIL "run $(ref aonly) logged $lz '$L_LAZY' and $rs restore or miss lines: expected one of each (app-b must not restore)"
  elif [ "$wr" -gt 1 ]; then
    fact aonly FAIL "run $(ref aonly) logged $wr '$L_WRITTEN' lines: only app-a's archive may be written"
  else
    fact aonly PASS "run $(ref aonly) restored one entry and wrote $wr"
  fi
fi

if step both "$A_FILE $B_FILE" --ref "$BASE_REF"; then
  lz=$(cnt both "$L_LAZY") rs=$(($(cnt both "$L_HIT") + $(cnt both "$L_MISS")))
  if [ "$lz" != 2 ] || [ "$rs" != 2 ]; then
    fact both FAIL "run $(ref both) logged $lz '$L_LAZY' and $rs restore or miss lines: expected two of each"
  else
    fact both PASS "run $(ref both) restored both entries"
  fi
fi

if step neither "$NONE_FILE" --ref "$BASE_REF"; then
  n=$(($(cnt neither "$L_LAZY") + $(cnt neither "$L_HIT") + $(cnt neither "$L_MISS") + $(cnt neither "$L_WRITTEN")))
  if [ "$n" != 0 ]; then
    fact neither FAIL "run $(ref neither) logged $n lazy restore, restore, miss or write lines: expected none"
  else
    fact neither PASS "run $(ref neither) restored and wrote no lazy entry"
  fi
fi

if step link "$A_FILE" --ref "$LINK_REF"; then
  sk=$(cnt link "$L_SKIPPED") n=$(($(cnt link "$L_LAZY") + $(cnt link "$L_HIT") + $(cnt link "$L_MISS")))
  if [ "$sk" != 1 ]; then
    fact link FAIL "run $(ref link) logged $sk '$L_SKIPPED' lines: expected one warning for the planted link"
  elif [ "$n" != 0 ]; then
    fact link FAIL "run $(ref link) restored through the planted link ($n lazy restore, restore or miss lines)"
  else
    fact link PASS "run $(ref link) refused the planted link with one warning and ran cold"
  fi
fi
