#!/usr/bin/env bash
# Check 1131 (cache fallback and warm) — a cache entry with a `warm` misses, restores,
# falls back and survives a failing warm, as ONE script YOU run.
#
# It is T7 of docs/cache-fallback-warm/implementation-plan.md: run it after the
# release carrying H0, T1-T5, T8 and T9 is installed and `fugaro update` has run,
# on a checkout of a repository with ONE cache entry that has a `warm`. It
# launches FOUR paid runs, one after another (each needs the cache the one before
# left), and reads each run's own log (`fugaro logs RUN --json`):
#
#   cold     on --base-ref: `cache miss`, then `cache written after warm`, both before
#            the run's first stage.
#   hit      the same again: `cache restored`; its warm does not run.
#   fallback on --key-ref, a branch that changes a key file: `cache restored from
#            fallback`, `cache written after warm`, and no `cache written` at the end.
#   badwarm  on --bad-warm-ref, a branch whose warm exits 1: `cache warm failed`,
#            no write, and the run ends as the fallback run did.
#
# Every run is cut from an explicit --ref (the CLI would otherwise cut it from the
# branch your checkout is on). Both branches must be PUSHED to origin. The first is
# cut from --base-ref (these commands assume its default, main); the second from
# the first, with a key of its own (an exact hit never warms). In the checkout,
# with KEYFILE a file the cache entry's `key` names:
#   git switch -c chk1131-key origin/main && printf '\n' >> KEYFILE && git commit -am chk1131-key && git push origin chk1131-key
#   git switch -c chk1131-bad && printf '\n' >> KEYFILE && perl -pi -e 's/^(\s*-?\s*warm:).*/$1 exit 1/' fugaro.yaml && git commit -am chk1131-bad && git push origin chk1131-bad
# The log carries no object path: list the cache2/ prefix yourself (the checklist has the command).
#
# Usage:      bash scripts/live-checks/check-1131-cache-fallback-warm.sh \
#               --checkout <a checkout> --key-ref chk1131-key --bad-warm-ref chk1131-bad [--base-ref main] [--dry-run]
# Needs:      bash, mktemp, python3, fugaro. Knobs: CHECK1131_WAIT_SECONDS
#             (default 7200, per run, at least 1) and CHECK1131_POLL_SECONDS
#             (default 60, at least 1).
# Where:      the installation and repository you name, NEVER `belong`.
# Costs:      four paid runs, each bounded by the repository's per-run cap.
# Runs:       by YOU. Refused in a coding agent's session (CLAUDECODE and kin);
#             its own test drives it against a fake `fugaro`.
# Output:     progress on stderr, a block on stdout ending
#             `CHECK 1131 RESULT: PASS|FAIL|INCOMPLETE (exit N)`: 0 PASS, 1 FAIL,
#             2 stopped before it measured, 3 a row UNVERIFIED.
set -Eeuo pipefail

XTRACE=no
case "${-:-}" in *x*) XTRACE=yes ;; esac
case "${SHELLOPTS:-}" in *xtrace*) XTRACE=yes ;; esac
case "${BASHOPTS:-}" in *xtrace*) XTRACE=yes ;; esac
{ set +x; } 2>/dev/null

PROG=${0##*/}
say() { printf '%s: %s\n' "$PROG" "$*" >&2; }

CHECKOUT="" KEY_REF="" BAD_REF="" BASE_REF=main DRY_RUN=""
WAIT_SECONDS=${CHECK1131_WAIT_SECONDS:-7200}
POLL_SECONDS=${CHECK1131_POLL_SECONDS:-60}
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
  printf '\nCHECK 1131 RESULT\n'
  while IFS='|' read -r key state detail; do
    [ -n "$key" ] || continue
    printf '  %-12s %-11s %s\n' "$key" "$state" "$detail"
  done <<<"$FACTS"
  case "$status" in 2 | 3) v=INCOMPLETE ;; esac
  printf 'CHECK 1131 RESULT: %s (exit %s)\n' "$v" "$status"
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
[ -z "$found" ] || stop "this shell carries $found, so it is a coding agent's session, and no agent runs any step of Check 1131: it launches paid runs. Run it yourself: bash scripts/live-checks/check-1131-cache-fallback-warm.sh --checkout <a checkout> ..."
[ "$WAIT_SECONDS" != bad ] && [ "$WAIT_SECONDS" -ge 1 ] && [ "$POLL_SECONDS" -ge 1 ] ||
  stop "CHECK1131_WAIT_SECONDS and CHECK1131_POLL_SECONDS must be whole numbers of at least 1"
[ "$XTRACE" = no ] || stop "this shell is tracing (bash -x); run it without -x"

usage="Usage: bash scripts/live-checks/check-1131-cache-fallback-warm.sh --checkout <a checkout> --key-ref <branch> --bad-warm-ref <branch> [--base-ref <branch>] [--dry-run]"
while [ $# -gt 0 ]; do
  case "$1" in
  --checkout | --key-ref | --bad-warm-ref | --base-ref)
    [ $# -ge 2 ] || stop "$1 needs a value. $usage"
    case "$1" in
    --checkout) CHECKOUT=$2 ;;
    --key-ref) KEY_REF=$2 ;;
    --bad-warm-ref) BAD_REF=$2 ;;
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
[ -n "$CHECKOUT" ] && [ -n "$KEY_REF" ] && [ -n "$BAD_REF" ] || stop "Check 1131 needs --checkout, --key-ref and --bad-warm-ref. $usage"
for t in mktemp python3 fugaro; do command -v "$t" >/dev/null 2>&1 || stop "Check 1131 needs '$t' on PATH"; done
[ -d "$CHECKOUT" ] || stop "--checkout names $CHECKOUT, and that is not a directory"
[ -f "$CHECKOUT/fugaro.yaml" ] || stop "$CHECKOUT carries no fugaro.yaml, so it is not a repository this check reads"
grep -Eq '^[[:space:]-]*warm:' "$CHECKOUT/fugaro.yaml" || stop "$CHECKOUT/fugaro.yaml has no cache entry with a warm: Check 1131 runs on a repository with one"

if [ -n "$DRY_RUN" ]; then
  say "plan: no fugaro is called, nothing is launched"
  say "  [read]        fugaro doctor --json (in $CHECKOUT): the project, held to the never-belong guard"
  say "  [PAID RUN 1]  fugaro run --ref $BASE_REF, cold; expects cache miss, cache written after warm"
  say "  [PAID RUN 2]  fugaro run --ref $BASE_REF again; expects cache restored, no warm"
  say "  [PAID RUN 3]  fugaro run --ref $KEY_REF; expects cache restored from fallback, cache written after warm, no end write"
  say "  [PAID RUN 4]  fugaro run --ref $BAD_REF; expects cache warm failed, no write, the same outcome as run 3"
  say "  [read]        fugaro logs <run> --json and fugaro runs show <run> --json, polled until each outcome is set"
  fact dry-run PASS "the plan was printed and nothing was called"
  exit 0
fi

SCRATCH=$(mktemp -d "${TMPDIR:-/tmp}/chk1131.XXXXXXXX")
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
# lockcache.go: restoreCaches, restoreFallback, writeback; cachewarm.go: the warm.
L_MISS="cache miss"
L_HIT="cache restored"
L_FALLBACK="cache restored from fallback"
L_AFTER_WARM="cache written after warm"
L_WRITTEN="cache written"
L_WARM_FAILED="cache warm failed"

L_STAGE="stage started" # runner.go: log.Info("stage started"), after restoreCaches

has() { grep -qF -- "\"message\":\"$2\"" "$SCRATCH/$1.log"; }
count_plain_written() { grep -cF -- "\"message\":\"$L_WRITTEN\"" "$SCRATCH/$1.log" || true; }
first_line() { grep -nF -- "\"message\":\"$2\"" "$SCRATCH/$1.log" | head -1 | cut -d: -f1 || true; }

ref() { cat "$SCRATCH/$1.ref"; }
launch() { # launch KEY [fugaro run flags...]
  local key=$1
  shift
  cat >"$SCRATCH/$key.md" <<TASK
# Task: check1131 $key, a cache run

Change nothing that matters: append one line naming Check 1131's $key run to
CHECK1131.md (create it if it is missing), commit it and open a pull request.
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
step() {
  local key=$1
  shift
  launch "$key" "$@"
  if ! wait_for "$key"; then
    fact "$key" UNVERIFIED "run $(ref "$key") had no outcome after ${WAIT_SECONDS}s: read it yourself (fugaro watch) and record it"
    return 1
  fi
  if ! grep -q '[^[:space:]]' "$SCRATCH/$key.log"; then
    fact "$key" UNVERIFIED "fugaro logs $(ref "$key") --json answered no line: read the runner's log yourself and record it"
    return 1
  fi
}

# need KEY WANT... : every WANT line is in the log; sets MISSING.
missing_of() { local k=$1 w m=""; shift; for w in "$@"; do has "$k" "$w" || m="$m '$w'"; done; printf '%s' "$m"; }

if step cold --ref "$BASE_REF"; then
  m=$(missing_of cold "$L_MISS" "$L_AFTER_WARM" "$L_STAGE")
  a=$(first_line cold "$L_MISS") b=$(first_line cold "$L_AFTER_WARM") c=$(first_line cold "$L_STAGE")
  if [ -n "$m" ]; then
    fact cold FAIL "run $(ref cold)'s log lacks:$m"
  elif [ "$a" -ge "$b" ]; then
    fact cold FAIL "run $(ref cold) logged '$L_AFTER_WARM' (line $b) before '$L_MISS' (line $a)"
  elif [ -n "$c" ] && [ "$b" -ge "$c" ]; then
    fact cold FAIL "run $(ref cold) logged '$L_AFTER_WARM' (line $b) only after its first stage began (line $c)"
  else
    fact cold PASS "run $(ref cold) logged '$L_MISS', then '$L_AFTER_WARM', before its first stage"
  fi
fi

if step hit --ref "$BASE_REF"; then
  m=$(missing_of hit "$L_HIT")
  if [ -n "$m" ]; then
    fact hit FAIL "run $(ref hit)'s log lacks:$m"
  elif has hit "$L_MISS" || has hit "$L_AFTER_WARM" || has hit "$L_WARM_FAILED"; then
    fact hit FAIL "run $(ref hit) restored but its log also shows a miss or a warm: the exact key was not enough"
  else
    fact hit PASS "run $(ref hit) logged '$L_HIT' and its warm did not run"
  fi
fi

FALLBACK_OUTCOME=""
if step fallback --ref "$KEY_REF"; then
  FALLBACK_OUTCOME=$(cat "$SCRATCH/fallback.outcome")
  m=$(missing_of fallback "$L_FALLBACK" "$L_AFTER_WARM")
  plain=$(count_plain_written fallback)
  if [ -n "$m" ]; then
    fact fallback FAIL "run $(ref fallback)'s log lacks:$m"
  elif [ "$plain" != 0 ]; then
    fact fallback FAIL "run $(ref fallback) wrote the cache again at the end ($plain '$L_WRITTEN' lines): a warm entry is written once, after its warm (D3975)"
  else
    fact fallback PASS "run $(ref fallback) logged '$L_FALLBACK', wrote after its warm and nothing at the end"
  fi
fi

if step badwarm --ref "$BAD_REF"; then
  m=$(missing_of badwarm "$L_WARM_FAILED")
  outcome=$(cat "$SCRATCH/badwarm.outcome")
  if [ -n "$m" ]; then
    fact badwarm FAIL "run $(ref badwarm)'s log lacks:$m"
  elif has badwarm "$L_AFTER_WARM" || [ "$(count_plain_written badwarm)" != 0 ]; then
    fact badwarm FAIL "run $(ref badwarm) wrote the cache although its warm failed"
  elif [ -n "$FALLBACK_OUTCOME" ] && [ "$outcome" != "$FALLBACK_OUTCOME" ]; then
    fact badwarm FAIL "run $(ref badwarm) ended $outcome and the fallback run $FALLBACK_OUTCOME: the failed warm changed the outcome"
  else
    fact badwarm PASS "run $(ref badwarm) logged '$L_WARM_FAILED', wrote nothing and ended $outcome"
  fi
fi
