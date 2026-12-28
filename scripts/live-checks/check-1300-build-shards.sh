#!/usr/bin/env bash
# Check 1300 (build shards live) — a sharded build runs the shards a change
# selects, as ONE script YOU run.
#
# It is T13 of docs/build-shards/implementation-plan.md: run it after the release
# carrying T5, T6 and T9 is installed and `fugaro update` has run, on a checkout
# of a repository whose fugaro.yaml is version 2 with TWO build shards, A (its
# `when.changed` covers --file) and B (its `when.changed` does not), and three
# workflows. It launches THREE paid runs, each changing --file:
#
#   gate    --gate-workflow: a recipe with a `command: build` check step, and the
#           brief forbids `fugaro verify build`. The gate's build record ran BOTH
#           shards (why all), whatever the change.
#   agent   --agent-workflow: the brief tells the agent to run `fugaro verify
#           build`. Its record ran A (changed) and skipped B, and the pull
#           request's status section carries a build line naming both. A run
#           that made no build record fails with one line saying so.
#   nobuild --nobuild-workflow: a workflow with no build ends with no build
#           record and no build line in the status section.
#
# Usage:      bash scripts/live-checks/check-1300-build-shards.sh \
#               --checkout <a checkout> --file <path under A, outside B> \
#               --shard-a <name> --shard-b <name> --gate-workflow <name> \
#               --agent-workflow <name> --nobuild-workflow <name> [--gate-recipe <name>] [--base-ref main] [--dry-run]
#             --dry-run prints the plan and calls NOTHING.
# Needs:      bash, mktemp, python3, fugaro; gh for the status-section rows (a
#             row it cannot read is UNVERIFIED). Knobs: CHECK1300_WAIT_SECONDS
#             (default 7200, per run, at least 1) and CHECK1300_POLL_SECONDS
#             (default 60, at least 1).
# Where:      the installation and repository you name, NEVER `belong`.
# Costs:      three paid runs, each bounded by the repository's per-run cap. The
#             runs' pull requests stay yours to close.
# Runs:       by YOU. Refused in a coding agent's session (CLAUDECODE and kin);
#             its own test drives it against a fake `fugaro` and `gh`.
# Output:     progress on stderr, a block on stdout ending
#             `CHECK 1300 RESULT: PASS|FAIL|INCOMPLETE (exit N)`: 0 PASS, 1 FAIL,
#             2 stopped before it measured, 3 a row UNVERIFIED.
set -Eeuo pipefail

XTRACE=no
case "${-:-}" in *x*) XTRACE=yes ;; esac
case "${SHELLOPTS:-}" in *xtrace*) XTRACE=yes ;; esac
case "${BASHOPTS:-}" in *xtrace*) XTRACE=yes ;; esac
{ set +x; } 2>/dev/null

PROG=${0##*/}
say() { printf '%s: %s\n' "$PROG" "$*" >&2; }

CHECKOUT="" FILE="" SHARD_A="" SHARD_B="" GATE_WF="" AGENT_WF="" NOBUILD_WF="" GATE_RECIPE="" BASE_REF=main DRY_RUN=""
WAIT_SECONDS=${CHECK1300_WAIT_SECONDS:-7200}
POLL_SECONDS=${CHECK1300_POLL_SECONDS:-60}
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
  printf '\nCHECK 1300 RESULT\n'
  while IFS='|' read -r key state detail; do
    [ -n "$key" ] || continue
    printf '  %-12s %-11s %s\n' "$key" "$state" "$detail"
  done <<<"$FACTS"
  case "$status" in 2 | 3) v=INCOMPLETE ;; esac
  printf 'CHECK 1300 RESULT: %s (exit %s)\n' "$v" "$status"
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
[ -z "$found" ] || stop "this shell carries $found, so it is a coding agent's session, and no agent runs any step of Check 1300: it launches paid runs. Run it yourself: bash scripts/live-checks/check-1300-build-shards.sh --checkout <a checkout> ..."
[ "$WAIT_SECONDS" != bad ] && [ "$WAIT_SECONDS" -ge 1 ] && [ "$POLL_SECONDS" -ge 1 ] ||
  stop "CHECK1300_WAIT_SECONDS and CHECK1300_POLL_SECONDS must be whole numbers of at least 1"
[ "$XTRACE" = no ] || stop "this shell is tracing (bash -x); run it without -x"

usage="Usage: bash scripts/live-checks/check-1300-build-shards.sh --checkout <a checkout> --file <path> --shard-a <name> --shard-b <name> --gate-workflow <name> --agent-workflow <name> --nobuild-workflow <name> [--gate-recipe <name>] [--base-ref <branch>] [--dry-run]"
while [ $# -gt 0 ]; do
  case "$1" in
  --checkout | --file | --shard-a | --shard-b | --gate-workflow | --agent-workflow | --nobuild-workflow | --gate-recipe | --base-ref)
    [ $# -ge 2 ] || stop "$1 needs a value. $usage"
    case "$1" in
    --checkout) CHECKOUT=$2 ;;
    --file) FILE=$2 ;;
    --shard-a) SHARD_A=$2 ;;
    --shard-b) SHARD_B=$2 ;;
    --gate-workflow) GATE_WF=$2 ;;
    --agent-workflow) AGENT_WF=$2 ;;
    --nobuild-workflow) NOBUILD_WF=$2 ;;
    --gate-recipe) GATE_RECIPE=$2 ;;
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
for v in CHECKOUT FILE SHARD_A SHARD_B GATE_WF AGENT_WF NOBUILD_WF; do
  [ -n "${!v}" ] || stop "Check 1300 needs every one of --checkout, --file, --shard-a, --shard-b, --gate-workflow, --agent-workflow and --nobuild-workflow. $usage"
done
[ "$SHARD_A" != "$SHARD_B" ] || stop "--shard-a and --shard-b name the same shard; the check needs two"
for t in mktemp python3 fugaro; do command -v "$t" >/dev/null 2>&1 || stop "Check 1300 needs '$t' on PATH"; done

[ -d "$CHECKOUT" ] || stop "--checkout names $CHECKOUT, and that is not a directory"
YAML=$CHECKOUT/fugaro.yaml
[ -f "$YAML" ] || stop "$CHECKOUT carries no fugaro.yaml, so it is not a repository this check reads"
grep -Eq '^version:[[:space:]]*2([[:space:]]|$)' "$YAML" || stop "$YAML is not version 2: Check 1300 runs on a repository whose fugaro.yaml is version 2 with build shards"
set -f
for s in $SHARD_A $SHARD_B $GATE_WF $AGENT_WF $NOBUILD_WF; do
  case "$s" in *[!A-Za-z0-9_-]*) stop "'$s' is not a shard or workflow name (letters, digits, _ and -)" ;; esac
done
for s in $SHARD_A $SHARD_B; do
  grep -Eq "name:[[:space:]]*['\"]?${s}['\"]?[[:space:]]*\$" "$YAML" || stop "$YAML names no shard '$s': Check 1300 launches paid runs, so it reads the names before it does"
done
for s in $GATE_WF $AGENT_WF $NOBUILD_WF; do
  grep -Eq "^[[:space:]]+['\"]?${s}['\"]?:[[:space:]]*\$" "$YAML" || stop "$YAML names no workflow '$s': Check 1300 launches paid runs, so it reads the names before it does"
done
set +f

if [ -n "$DRY_RUN" ]; then
  say "plan: no fugaro is called, nothing is launched"
  say "  [read]        fugaro doctor --json (in $CHECKOUT): the project, held to the never-belong guard"
  say "  [PAID RUN 1]  fugaro run --workflow $GATE_WF ${GATE_RECIPE:+--recipe $GATE_RECIPE }--ref $BASE_REF changing $FILE; expects the gate's build record to run $SHARD_A and $SHARD_B"
  say "  [PAID RUN 2]  fugaro run --workflow $AGENT_WF ...; the agent runs fugaro verify build: expects $SHARD_A ran (changed), $SHARD_B skipped, and a build line"
  say "  [PAID RUN 3]  fugaro run --workflow $NOBUILD_WF ...; expects no build record and no build line"
  say "  [read]        fugaro runs show <run> --json, polled until each outcome is set, then gh pr view <pr> --json body"
  fact dry-run PASS "the plan was printed and nothing was called"
  exit 0
fi

SCRATCH=$(mktemp -d "${TMPDIR:-/tmp}/chk1300.XXXXXXXX")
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

BOTH=$(printf '%s\n%s\n' "$SHARD_A" "$SHARD_B" | sort | paste -sd, -)
ref() { cat "$SCRATCH/$1.ref"; }
launch() { # launch KEY WORKFLOW "what the agent is told about verify" [RECIPE]
  local key=$1 wf=$2
  cat >"$SCRATCH/$key.md" <<TASK
# Task: check1300 $key, a change to $FILE

Change nothing that matters: append one line naming Check 1300's $key run to
$FILE (create it if it is missing), commit it and open a pull request. $3
TASK
  say "launching run '$key' (paid, bounded by the repository's per-run cap)"
  (cd "$CHECKOUT" && fugaro run --task-file "$SCRATCH/$key.md" --workflow "$wf" ${4:+--recipe "$4"} --ref "$BASE_REF" --json) >"$SCRATCH/$key.launch.json" 2>"$SCRATCH/$key.launch.err" ||
    stop "the '$key' run could not be launched: $(head -c 300 "$SCRATCH/$key.launch.err" | tr '\n' ' ')"
  jget "$SCRATCH/$key.launch.json" run >"$SCRATCH/$key.ref"
  [ -s "$SCRATCH/$key.ref" ] || stop "the '$key' launch answered with no run ref: $(head -c 200 "$SCRATCH/$key.launch.json" | tr '\n' ' ')"
}
launch gate "$GATE_WF" "Do not run \`fugaro verify build\`." "$GATE_RECIPE"
launch agent "$AGENT_WF" "Run \`fugaro verify build\` once, after the change, and no other build."
launch nobuild "$NOBUILD_WF" "This workflow has no build; do not run \`fugaro verify build\`."
fact launch PASS "three runs launched: gate $(ref gate), agent $(ref agent), nobuild $(ref nobuild)"

# builds FILE FIRST|LAST prints "<ran sorted>|<skipped sorted>|<whys of the ran>" of the
# first or last record of kind build, "none" when the record holds no build.
builds() {
  python3 - "$1" "$2" <<'PY'
import json, sys
try:
    recs = json.load(open(sys.argv[1])).get("verify") or []
except Exception:
    recs = []
recs = [r for r in recs if r.get("kind") == "build"]
if not recs:
    print("none")
    sys.exit(0)
r = recs[0] if sys.argv[2] == "first" else recs[-1]
sh = r.get("shards") or []
print("%s|%s|%s" % (",".join(sorted(s["name"] for s in sh if s.get("ran"))),
                    ",".join(sorted(s["name"] for s in sh if not s.get("ran"))),
                    ",".join(sorted(set(s.get("why", "") for s in sh if s.get("ran"))))))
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

# body KEY: the run's pull request body in $SCRATCH/KEY.body; 1 when it cannot be read.
body() {
  local pr
  pr=$(jget "$SCRATCH/$1.show.json" pr)
  [ -n "$pr" ] && command -v gh >/dev/null 2>&1 || return 1
  (cd "$CHECKOUT" && gh pr view "$pr" --json body) >"$SCRATCH/$1.pr.json" 2>/dev/null || return 1
  jget "$SCRATCH/$1.pr.json" body >"$SCRATCH/$1.body"
  [ -s "$SCRATCH/$1.body" ]
}

if wait_for gate; then
  got=$(builds "$SCRATCH/gate.show.json" first)
  IFS='|' read -r ran skipped whys <<<"$got"
  if [ "$got" = none ]; then
    fact gate FAIL "run $(ref gate) has no build record: the check step's build did not run"
  elif [ "$ran" != "$BOTH" ] || [ "$whys" != all ]; then
    fact gate FAIL "run $(ref gate) build ran [${ran:-none}] (why ${whys:-none}), skipped [${skipped:-none}]: expected $SHARD_A and $SHARD_B, why all"
  else
    fact gate PASS "run $(ref gate) gate build ran $SHARD_A and $SHARD_B (why all)"
  fi
else
  fact gate UNVERIFIED "run $(ref gate) had no outcome after ${WAIT_SECONDS}s: read it yourself (fugaro watch) and record it"
fi

if wait_for agent; then
  got=$(builds "$SCRATCH/agent.show.json" last)
  IFS='|' read -r ran skipped whys <<<"$got"
  if [ "$got" = none ]; then
    fact agent FAIL "run $(ref agent) made no build record: the agent did not run fugaro verify build"
  elif [ "$ran" != "$SHARD_A" ] || [ "$skipped" != "$SHARD_B" ]; then
    fact agent FAIL "run $(ref agent) build ran [${ran:-none}], skipped [${skipped:-none}]: expected $SHARD_A ran and $SHARD_B skipped"
  else
    fact agent PASS "run $(ref agent) build ran $SHARD_A (changed) and skipped $SHARD_B"
  fi
  if ! body agent; then
    fact status UNVERIFIED "run $(ref agent): its pull request body could not be read (gh): read the status section's build line yourself"
  elif grep -Eq "(^|[^A-Za-z])build (passed|failed).*$SHARD_A ran \(changed\).*$SHARD_B skipped|(^|[^A-Za-z])build (passed|failed).*$SHARD_B skipped.*$SHARD_A ran \(changed\)" "$SCRATCH/agent.body"; then
    fact status PASS "the status section's build line names $SHARD_A ran (changed) and $SHARD_B skipped"
  else
    fact status FAIL "run $(ref agent): the status section has no build line naming $SHARD_A ran (changed) and $SHARD_B skipped"
  fi
else
  fact agent UNVERIFIED "run $(ref agent) had no outcome after ${WAIT_SECONDS}s: read it yourself (fugaro watch) and record it"
  fact status UNVERIFIED "run $(ref agent) had no outcome, so its status section was not read"
fi

if wait_for nobuild; then
  got=$(builds "$SCRATCH/nobuild.show.json" last)
  if [ "$got" != none ]; then
    fact nobuild FAIL "run $(ref nobuild) has a build record: a workflow with no build must make none"
  elif ! body nobuild; then
    fact nobuild UNVERIFIED "run $(ref nobuild) has no build record; its pull request body could not be read (gh): check it has no build line"
  elif grep -Eq '(^|[^A-Za-z])build (passed|failed)' "$SCRATCH/nobuild.body"; then
    fact nobuild FAIL "run $(ref nobuild) has no build record but its status section carries a build line"
  else
    fact nobuild PASS "run $(ref nobuild) has no build record and no build line"
  fi
else
  fact nobuild UNVERIFIED "run $(ref nobuild) had no outcome after ${WAIT_SECONDS}s: read it yourself (fugaro watch) and record it"
fi
