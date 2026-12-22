#!/usr/bin/env bash
# Check 1130 — a sharded workflow runs the shards a change selects, as ONE script YOU run.
#
# It is T11 of docs/test-shards/implementation-plan.md: run it after the release
# is installed and `fugaro update` has run, on a checkout of a repository whose
# fugaro.yaml is version 2 with shards. It launches THREE paid runs on that
# repository and reads each one's own runner-marked final verify:
#
#   docs   a change to --docs-file, a path under no shard's `when.changed`, runs
#          no shard but the always ones and the run ends ready.
#   shard  a change to --shard-file, a path under --shard's `when.changed`, runs
#          --shard plus the always ones and no other shard.
#   env    a change to --docs-file launched with --env <NAME=VALUE> runs
#          --env-shard (its `when.env` names that variable) plus the always ones.
#   report `fugaro runs show` names each shard that ran, with why, and each one
#          skipped, and the launch's variable (the pull request's status section
#          is built by the same function; it is not read here).
#
# "The always ones" are the shards with no `when`, named by --always
# (comma-separated); left out, the repository has none and a docs-only change
# reads "no shard selected".
#
# Usage:      bash scripts/live-checks/check-1130-test-shards.sh \
#               --checkout <a checkout of the sharded repository> \
#               --docs-file <path outside every shard's paths> \
#               --shard <name> --shard-file <path under that shard's paths> \
#               --env <NAME=VALUE> --env-shard <the shard when.env selects> \
#               [--always <a,b>] [--dry-run]
#             --dry-run prints the plan and calls NOTHING.
# Needs:      bash, mktemp, python3, fugaro. Knobs: CHECK1130_WAIT_SECONDS
#             (default 7200, whole seconds of at least 1; the three runs run at
#             once but are waited for one after another, each with its own
#             budget, so the worst case is 3 x WAIT_SECONDS) and
#             CHECK1130_POLL_SECONDS (default 60, at least 1). The pre-launch
#             shard check reads `name:` lines of fugaro.yaml, not only shards.
# Where:      the installation and repository you name, NEVER `belong`.
# Costs:      three paid runs, each bounded by the repository's per-run cap.
#             Nothing else is written; the runs' pull requests stay yours to close.
# Runs:       by YOU. The check refuses to start in a coding agent's session
#             (CLAUDECODE, CLAUDE_CODE_ENTRYPOINT, CLAUDE_CODE_REMOTE,
#             CURSOR_AGENT, AI_AGENT); its own test drives it against a fake
#             `fugaro`, with no cloud and no run.
# Output:     progress on stderr, ONE block on stdout whose last line is
#             `CHECK 1130 RESULT: PASS|FAIL|INCOMPLETE (exit N)`: 0 PASS, 1 FAIL,
#             2 stopped before it measured, 3 ran to the end with a row UNVERIFIED.
set -Eeuo pipefail

XTRACE=no
case "${-:-}" in *x*) XTRACE=yes ;; esac
case "${SHELLOPTS:-}" in *xtrace*) XTRACE=yes ;; esac
case "${BASHOPTS:-}" in *xtrace*) XTRACE=yes ;; esac
{ set +x; } 2>/dev/null

PROG=${0##*/}
say() { printf '%s: %s\n' "$PROG" "$*" >&2; }

CHECKOUT="" DOCS_FILE="" SHARD="" SHARD_FILE="" ENV_PAIR="" ENV_SHARD="" ALWAYS="" DRY_RUN=""
WAIT_SECONDS=${CHECK1130_WAIT_SECONDS:-7200}
POLL_SECONDS=${CHECK1130_POLL_SECONDS:-60}
case "$WAIT_SECONDS$POLL_SECONDS" in *[!0-9]* | "") WAIT_SECONDS=bad ;; esac
SCRATCH=""
FACTS=""
ABORT=""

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
  printf '\nCHECK 1130 RESULT\n'
  while IFS='|' read -r key state detail; do
    [ -n "$key" ] || continue
    printf '  %-10s %-11s %s\n' "$key" "$state" "$detail"
  done <<<"$FACTS"
  case "$status" in 2 | 3) v=INCOMPLETE ;; esac
  printf 'CHECK 1130 RESULT: %s (exit %s)\n' "$v" "$status"
  exit "$status"
}
trap finish EXIT

stop() {
  ABORT=$1
  say "stopped: $1"
  exit 2
}

# --------------------------------------------------------------------- guards
found=""
for marker in CLAUDECODE CLAUDE_CODE_ENTRYPOINT CLAUDE_CODE_REMOTE CURSOR_AGENT AI_AGENT; do
  [ -z "${!marker:-}" ] || found="${found}${found:+, }$marker"
done
[ -z "$found" ] || stop "this shell carries $found, so it is a coding agent's session, and no agent runs any step of Check 1130: it launches paid runs. Run it yourself: bash scripts/live-checks/check-1130-test-shards.sh --checkout <a checkout> ..."
[ "$WAIT_SECONDS" != bad ] && [ "$WAIT_SECONDS" -ge 1 ] && [ "$POLL_SECONDS" -ge 1 ] ||
  stop "CHECK1130_WAIT_SECONDS and CHECK1130_POLL_SECONDS must be whole numbers of at least 1"
[ "$XTRACE" = no ] || stop "this shell is tracing (bash -x); run it without -x: bash scripts/live-checks/check-1130-test-shards.sh ..."

usage="Usage: bash scripts/live-checks/check-1130-test-shards.sh --checkout <a checkout> --docs-file <path> --shard <name> --shard-file <path> --env <NAME=VALUE> --env-shard <name> [--always <a,b>] [--dry-run]"
while [ $# -gt 0 ]; do
  case "$1" in
  --checkout | --docs-file | --shard | --shard-file | --env | --env-shard | --always)
    [ $# -ge 2 ] || stop "$1 needs a value. $usage"
    case "$1" in
    --checkout) CHECKOUT=$2 ;;
    --docs-file) DOCS_FILE=$2 ;;
    --shard) SHARD=$2 ;;
    --shard-file) SHARD_FILE=$2 ;;
    --env) ENV_PAIR=$2 ;;
    --env-shard) ENV_SHARD=$2 ;;
    --always) ALWAYS=$2 ;;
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
for v in CHECKOUT DOCS_FILE SHARD SHARD_FILE ENV_PAIR ENV_SHARD; do
  [ -n "${!v}" ] || stop "Check 1130 needs every one of --checkout, --docs-file, --shard, --shard-file, --env and --env-shard. $usage"
done
case "$ENV_PAIR" in [A-Z]*=*) ;; *) stop "--env takes NAME=VALUE with an upper-case name; got '$ENV_PAIR'" ;; esac
for t in mktemp python3 fugaro; do command -v "$t" >/dev/null 2>&1 || stop "Check 1130 needs '$t' on PATH"; done

[ -d "$CHECKOUT" ] || stop "--checkout names $CHECKOUT, and that is not a directory"
YAML=$CHECKOUT/fugaro.yaml
[ -f "$YAML" ] || stop "$CHECKOUT carries no fugaro.yaml, so it is not a repository this check reads"
grep -Eq '^version:[[:space:]]*2([[:space:]]|$)' "$YAML" || stop "$YAML is not version 2: Check 1130 runs on a repository whose fugaro.yaml is version 2 with shards"
set -f
for s in $SHARD $ENV_SHARD ${ALWAYS//,/ }; do
  case "$s" in *[!A-Za-z0-9_-]*) stop "'$s' is not a shard name (letters, digits, _ and -)" ;; esac
  grep -Eq "name:[[:space:]]*['\"]?$s['\"]?[[:space:]]*\$" "$YAML" || stop "$YAML names no shard '$s': Check 1130 launches paid runs, so it reads the names before it does"
done
set +f

if [ -n "$DRY_RUN" ]; then
  say "plan: no fugaro is called, nothing is launched"
  say "  [read]        fugaro doctor --json (in $CHECKOUT): the project, held to the never-belong guard"
  say "  [PAID RUN 1]  fugaro run --task-file <brief> --title ... : a change to $DOCS_FILE; expects ready, shards ran: ${ALWAYS:-none}"
  say "  [PAID RUN 2]  fugaro run ...: a change to $SHARD_FILE; expects shards ran: $SHARD${ALWAYS:+,$ALWAYS}"
  say "  [PAID RUN 3]  fugaro run --env $ENV_PAIR ...: a change to $DOCS_FILE; expects shards ran: $ENV_SHARD${ALWAYS:+,$ALWAYS}"
  say "  [read]        fugaro runs show <run> --json, polled until each outcome is set, then fugaro runs show <run>"
  fact dry-run PASS "the plan was printed and nothing was called"
  exit 0
fi

SCRATCH=$(mktemp -d "${TMPDIR:-/tmp}/chk1130.XXXXXXXX")
chmod 700 "$SCRATCH"

jget() { # jget FILE DOTTED.KEY: a scalar out of a JSON document, "" when absent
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

# ------------------------------------------------------------- the installation
(cd "$CHECKOUT" && fugaro doctor --json) >"$SCRATCH/doctor.json" 2>"$SCRATCH/doctor.err" || [ $? = 1 ] ||
  stop "\`fugaro doctor --json\` did not answer in $CHECKOUT: run this check from one of your installation's checkouts"
PROJECT=$(jget "$SCRATCH/doctor.json" project.name)
GCP=$(jget "$SCRATCH/doctor.json" project.gcp_project)
[ -n "$PROJECT" ] || stop "\`fugaro doctor --json\` answered with no project, so this check cannot tell where it would launch"
case "$(tr '[:upper:]' '[:lower:]' <<<"$PROJECT $GCP")" in
*belong*) stop "the installation this checkout belongs to is '$PROJECT' ($GCP), and this check is never run there: it launches paid runs" ;;
esac
fact installation PASS "the checkout belongs to project $PROJECT ($GCP)"

# --------------------------------------------------------------------- launches
ref() { cat "$SCRATCH/$1.ref"; }
launch() { # launch KEY FILE [fugaro run flags...]
  local key=$1 file=$2
  shift 2
  cat >"$SCRATCH/$key.md" <<TASK
# Task: check1130 $key, a change to $file

Change nothing that matters: append one line naming Check 1130's $key run to
$file (create it if it is missing), commit it and open a pull request.
TASK
  say "launching run '$key' (paid, bounded by the repository's per-run cap)"
  (cd "$CHECKOUT" && fugaro run --task-file "$SCRATCH/$key.md" --json "$@") >"$SCRATCH/$key.launch.json" 2>"$SCRATCH/$key.launch.err" ||
    stop "the '$key' run could not be launched: $(head -c 300 "$SCRATCH/$key.launch.err" | tr '\n' ' ')"
  jget "$SCRATCH/$key.launch.json" run >"$SCRATCH/$key.ref"
  [ -s "$SCRATCH/$key.ref" ] || stop "the '$key' launch answered with no run ref: $(head -c 200 "$SCRATCH/$key.launch.json" | tr '\n' ' ')"
}
launch docs "$DOCS_FILE"
launch shard "$SHARD_FILE"
launch env "$DOCS_FILE" --env "$ENV_PAIR"
fact launch PASS "three runs launched: docs $(ref docs), shard $(ref shard), env $(ref env)"

# ----------------------------------------------------------------------- the reads
sorted() { tr ',' '\n' <<<"$1" | awk 'NF' | sort -u | paste -sd, -; }

# ran_of FILE prints "<ran shards sorted>|<skipped sorted>|<env pairs>" of the last
# record of kind test the runner marked, or nothing when there is none.
ran_of() {
  python3 - "$1" <<'PY'
import json, sys
try:
    recs = json.load(open(sys.argv[1])).get("verify") or []
except Exception:
    sys.exit(0)
recs = [r for r in recs if r.get("kind") == "test" and r.get("runner") and not r.get("picked")]
if not recs:
    sys.exit(0)
r = recs[-1]
sh = r.get("shards") or []
print("%s|%s|%s" % (",".join(sorted(s["name"] for s in sh if s.get("ran"))),
                    ",".join(sorted(s["name"] for s in sh if not s.get("ran"))),
                    ",".join(r.get("shard_env") or [])))
PY
}

wait_for() { # wait_for KEY: leaves $SCRATCH/KEY.show.json once the outcome is set
  local key=$1 waited=0
  while :; do
    if (cd "$CHECKOUT" && fugaro runs show "$(ref "$key")" --json) >"$SCRATCH/$key.show.json" 2>/dev/null &&
      [ -n "$(jget "$SCRATCH/$key.show.json" outcome)" ]; then
      return 0
    fi
    [ "$waited" -lt "$WAIT_SECONDS" ] || return 1
    sleep "$POLL_SECONDS"
    waited=$((waited + POLL_SECONDS))
  done
}

judge() { # judge KEY WANT_RAN [ready]
  local key=$1 want ran skipped env outcome got
  want=$(sorted "$2")
  if ! wait_for "$key"; then
    fact "$key" UNVERIFIED "run $(ref "$key") had no outcome after ${WAIT_SECONDS}s: read it yourself (fugaro watch) and record it"
    return 0
  fi
  outcome=$(jget "$SCRATCH/$key.show.json" outcome)
  got=$(ran_of "$SCRATCH/$key.show.json")
  if [ -z "$got" ]; then
    fact "$key" FAIL "run $(ref "$key") ended $outcome with no runner-marked final test verify in its record"
    return 0
  fi
  IFS='|' read -r ran skipped env <<<"$got"
  if [ "$ran" != "$want" ]; then
    fact "$key" FAIL "run $(ref "$key") ran shards [${ran:-none}], expected [${want:-none}] (skipped [${skipped:-none}])"
  elif [ "${3:-}" = ready ] && [ "$outcome" != ready ]; then
    fact "$key" FAIL "run $(ref "$key") ran [${ran:-none}] as expected but ended $outcome, not ready"
  else
    fact "$key" PASS "run $(ref "$key") ran [${ran:-none}], skipped [${skipped:-none}], ended $outcome"
  fi
}
judge docs "$ALWAYS" ready
judge shard "$SHARD${ALWAYS:+,$ALWAYS}"
judge env "$ENV_SHARD${ALWAYS:+,$ALWAYS}"

report() {
  local key text missing=""
  for key in docs shard env; do
    [ -s "$SCRATCH/$key.show.json" ] && [ -n "$(jget "$SCRATCH/$key.show.json" outcome)" ] || continue
    (cd "$CHECKOUT" && fugaro runs show "$(ref "$key")") >"$SCRATCH/$key.show.txt" 2>/dev/null || { missing="$missing $key(unreadable)"; continue; }
    text=$(<"$SCRATCH/$key.show.txt")
    grep -q 'shards:' <<<"$text" || { missing="$missing $key(no shards line)"; continue; }
    case $key in
    shard) grep -q "$SHARD ran (changed)" <<<"$text" || missing="$missing shard($SHARD not ran (changed))" ;;
    env) grep -q "$ENV_SHARD ran (env)" <<<"$text" && grep -qF "shard env: $ENV_PAIR" <<<"$text" || missing="$missing env(no '$ENV_SHARD ran (env)' or shard env)" ;;
    esac
  done
  if [ -n "$missing" ]; then
    fact report FAIL "fugaro runs show did not name the shards:$missing"
  else
    fact report PASS "fugaro runs show names each shard with why, the skipped ones and the launch's variable"
  fi
}
report
