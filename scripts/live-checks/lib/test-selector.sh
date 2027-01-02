#!/usr/bin/env bash
# What Checks 1700, 1701 and 1702 share: the arguments, the refusals, one paid run
# on a repository with `test_selection` on, and the result block. The check sets
# CHECK (its number), PLAN (its --dry-run lines) and, for another task than adding
# a file, LIVE_CHECK_TASK, then sources this.
PROG=${0##*/}
say() { printf '%s: %s\n' "$PROG" "$*" >&2; }

CHECKOUT="" WORKFLOW="" BASE_REF=main DRY_RUN=""
WAIT_SECONDS=${CHECK_WAIT_SECONDS:-7200}
POLL_SECONDS=${CHECK_POLL_SECONDS:-60}
SCRATCH="" FACTS="" ABORT="" RUN="" SLUG="" TESTS_PREFIX=""

fact() { FACTS="${FACTS}${FACTS:+$'\n'}$1|$2|$3"; } # KEY PASS|FAIL|UNVERIFIED detail

finish() {
  local status=$? v
  trap - EXIT
  [ -z "$SCRATCH" ] || rm -rf "$SCRATCH"
  [ "$status" = 0 ] || status=2 # an exit that is not the end of the script measured nothing whole
  [ -z "$ABORT" ] || { status=2; fact stopped STOPPED "$ABORT"; }
  v=$(awk -F'|' '$2 == "FAIL" { f = 1 } $2 == "UNVERIFIED" { u = 1 } END { print f ? "FAIL" : u ? "UNVERIFIED" : "PASS" }' <<<"$FACTS")
  if [ "$status" = 0 ]; then
    case "$v" in PASS) status=0 ;; FAIL) status=1 ;; *) status=3 ;; esac
  fi
  printf '\nCHECK %s RESULT\n' "$CHECK"
  while IFS='|' read -r key state detail; do
    [ -n "$key" ] || continue
    printf '  %-10s %-11s %s\n' "$key" "$state" "$detail"
  done <<<"$FACTS"
  case "$status" in 2 | 3) v=INCOMPLETE ;; esac
  printf 'CHECK %s RESULT: %s (exit %s)\n' "$CHECK" "$v" "$status"
  exit "$status"
}
trap finish EXIT

stop() {
  ABORT=$1
  say "stopped: $1"
  exit 2
}
trap 'stop "interrupted"' INT TERM HUP

jget() { # jget FILE KEY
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

# dry_run: with --dry-run, prints PLAN and ends there.
dry_run() {
  [ -n "$DRY_RUN" ] || return 0
  say "plan: nothing is called and nothing is launched"
  while IFS= read -r line; do say "  $line"; done <<<"$PLAN"
  fact dry-run PASS "the plan was printed and nothing was called"
  exit 0
}

refuse_agent() {
  local found="" marker
  for marker in CLAUDECODE CLAUDE_CODE_ENTRYPOINT CLAUDE_CODE_REMOTE CURSOR_AGENT AI_AGENT; do
    [ -z "${!marker:-}" ] || found="${found}${found:+, }$marker"
  done
  [ -z "$found" ] || stop "this shell carries $found: a coding agent's session, and no agent runs Check $CHECK. Run it yourself"
}

# begin ARGV...: reads the arguments and refuses every place this must not run.
begin() {
  local usage="Usage: bash scripts/live-checks/$PROG --checkout <a sandbox checkout>${LIVE_CHECK_ARGS:+ $LIVE_CHECK_ARGS} [--workflow <name>] [--base-ref <branch>] [--dry-run]"
  while [ $# -gt 0 ]; do
    case "$1" in
    --checkout | --workflow | --base-ref)
      [ $# -ge 2 ] || stop "$1 needs a value. $usage"
      case "$1" in
      --checkout) CHECKOUT=$2 ;;
      --workflow) WORKFLOW=$2 ;;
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
  dry_run
  refuse_agent
  local t
  case "$WAIT_SECONDS:$POLL_SECONDS" in
  *[!0-9:]* | :* | *: | 0:* | *:0) stop "CHECK_WAIT_SECONDS and CHECK_POLL_SECONDS must be whole numbers of at least 1" ;;
  esac
  [ -n "$CHECKOUT" ] || stop "--checkout is needed. $usage"
  [ -d "$CHECKOUT" ] || stop "--checkout names $CHECKOUT, and that is not a directory"
  for t in mktemp git python3 fugaro gcloud; do command -v "$t" >/dev/null 2>&1 || stop "Check $CHECK needs '$t' on PATH"; done
  SCRATCH=$(mktemp -d "${TMPDIR:-/tmp}/chk$CHECK.XXXXXXXX")

  (cd "$CHECKOUT" && fugaro doctor --json) >"$SCRATCH/doctor.json" 2>/dev/null || [ $? = 1 ] ||
    stop "\`fugaro doctor --json\` did not answer in $CHECKOUT"
  local project origin
  project=$(jget "$SCRATCH/doctor.json" project.name)
  GCP=$(jget "$SCRATCH/doctor.json" project.gcp_project)
  [ -n "$project" ] && [ -n "$GCP" ] || stop "\`fugaro doctor --json\` named no project, so this check cannot tell where it would launch"
  origin=$(git -C "$CHECKOUT" remote get-url origin) || stop "$CHECKOUT has no origin remote"
  case "$(tr '[:upper:]' '[:lower:]' <<<"$project $GCP $origin")" in
  *belong* | *edge-devel-dimi* | *edgeappinc*) stop "'$project' ($GCP, $origin) is not a sandbox: Check $CHECK never runs there" ;;
  esac
  local config
  config=$(git -C "$CHECKOUT" show "origin/$BASE_REF:fugaro.yaml" 2>/dev/null) || config=""
  [ -n "${ANY_REPO:-}" ] || grep -q '^ *test_selection:' <<<"$config" ||
    stop "origin/$BASE_REF's fugaro.yaml has no test_selection: turn it on there first"
  fact target PASS "project $project ($GCP), $origin"
}

# launch: one small paid run. Sets RUN, and TESTS_PREFIX to its history's prefix.
launch() {
  cat >"$SCRATCH/task.md" <<TASK
# Task: check$CHECK $(date -u +%Y%m%d-%H%M%S)

${LIVE_CHECK_TASK:-Add the file check$CHECK.txt holding one line, the output of \`date\`. Change nothing else. Run \`fugaro verify test\` once, then commit.}
TASK
  say "launching one run (paid, bounded by the repository's per-run cap)"
  (cd "$CHECKOUT" && fugaro run --task-file "$SCRATCH/task.md" --ref "$BASE_REF" ${WORKFLOW:+--workflow "$WORKFLOW"} --json) >"$SCRATCH/launch.json" 2>"$SCRATCH/launch.err" ||
    stop "the run could not be launched: $(head -c 300 "$SCRATCH/launch.err")"
  RUN=$(jget "$SCRATCH/launch.json" run)
  SLUG=${RUN%%/*}
  [ -n "$SLUG" ] && [ "$SLUG" != "$RUN" ] || stop "the launch answered with no run ref"
  TESTS_PREFIX="gs://fugaro-runs-$GCP/cache2/$SLUG/_tests"
  say "the run is $RUN"
}

# finish_run: waits for the run's outcome and leaves its log in $SCRATCH/logs.
finish_run() {
  local waited=0 seen=""
  while :; do
    if (cd "$CHECKOUT" && fugaro runs show "$RUN" --json) >"$SCRATCH/show.json" 2>/dev/null &&
      [ -n "$(jget "$SCRATCH/show.json" outcome)" ]; then
      # A run just launched can read as ended for a moment (run 598a, 2026-12-27):
      # an outcome counts on its second reading in a row.
      [ -z "$seen" ] || break
      seen=1
    else
      seen=""
    fi
    [ "$waited" -lt "$WAIT_SECONDS" ] || stop "run $RUN had no outcome after ${WAIT_SECONDS}s: read it yourself (fugaro watch)"
    sleep "$POLL_SECONDS"
    waited=$((waited + POLL_SECONDS))
  done
  (cd "$CHECKOUT" && fugaro logs "$RUN") >"$SCRATCH/logs" 2>/dev/null || : >"$SCRATCH/logs"
}

# registry: the repository's test registry, in $SCRATCH/registry.json.
registry() {
  gcloud storage cat "$TESTS_PREFIX/registry.json" --project="$GCP" >"$SCRATCH/registry.json" 2>/dev/null
}
