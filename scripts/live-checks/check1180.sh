#!/usr/bin/env bash
# Check 1180 -- two machines publish the project layer and the project document
# against the real bucket, as ONE script YOU run, one step per machine.
#
# It is K1 of docs/project-config-publishing/implementation-plan.md (reconciliation
# section 8): it proves the bucket's generation preconditions and noncurrent reads
# behave as gcpfake does. Run it on a sandbox installation, from two machines that
# are both set up for the project, NEVER `belong`:
#
#   B  pull      bring machine B level with the bucket (its base is then stale
#                once A publishes).
#   A  a         three --no-apply settings and ONE `fugaro apply` make ONE new
#                generation of each document (the layer and the project config).
#   B  b         B, stale, changes OTHER keys and applies: `config status` says the
#                bucket moved, the publish merges, and after a pull both machines'
#                keys are there. History is read from B's own account.
#   A  conflict  A, stale, changes the key B changed: the apply is refused naming
#                the conflict and writes nothing; `config pull --theirs` settles it.
#   -  restore   unsets the four keys and applies (any machine).
#
# Usage:  bash scripts/live-checks/check1180.sh <pull|a|b|conflict|restore> --project <name> [--dry-run]
#         --dry-run runs each write with `settings set --dry-run` and writes NOTHING.
# Needs:  bash, python3, fugaro. Where: the sandbox project you name, never `belong`.
# Costs:  a few generations of the layer and the project config; no model call.
# Runs:   by YOU; refused in a coding agent's session. Its test
#         (check1180_test.sh) drives it against a fake `fugaro` held to the real CLI.
# Output: progress on stderr, a block on stdout ending
#         `CHECK 1180 RESULT: PASS|FAIL|INCOMPLETE (exit N)`: 0 PASS, 1 FAIL, 2 a
#         guard stop (nothing was written).
set -Eeuo pipefail
{ set +x; } 2>/dev/null
unset BASH_XTRACEFD 2>/dev/null || true

PROG=${0##*/}
say() { printf '%s: %s\n' "$PROG" "$*" >&2; }

STEP="" PROJECT=${CHECK1180_PROJECT:-} DRY=""
FACTS="" ABORT=""
# Stage budgets are fractions of the run cap, 0 <= v < 1 (config validate), below Fugaro's own figure.
A_BUDGET=${CHECK1180_A_BUDGET:-0.4} A_PARALLEL=4 B_ROUNDS=${CHECK1180_B_BUDGET:-0.3} B_BRANCH=check1180 A_CLASH=${CHECK1180_CLASH_BUDGET:-0.2}
scratch=$(mktemp -d "${TMPDIR:-/tmp}/check1180.XXXXXX")

fact() { FACTS="${FACTS}${FACTS:+$'\n'}$1|$2|$3"; } # KEY PASS|FAIL detail

finish() {
  local status=$?
  trap - EXIT
  rm -rf "$scratch"
  [ -z "$ABORT" ] || { status=2; fact stopped STOPPED "$ABORT"; }
  local v=PASS
  grep -q '|FAIL|' <<<"$FACTS" && v=FAIL
  if [ "$status" = 0 ]; then [ "$v" = PASS ] || status=1; else v=INCOMPLETE; fi
  [ "$status" != 2 ] || v=INCOMPLETE
  printf '\nCHECK 1180 RESULT\n'
  while IFS='|' read -r key state detail; do
    [ -n "$key" ] || continue
    printf '  %-10s %-8s %s\n' "$key" "$state" "$detail"
  done <<<"$FACTS"
  printf 'CHECK 1180 RESULT: %s (exit %s)\n' "$v" "$status"
  exit "$status"
}
trap finish EXIT

stop() {
  ABORT=$1
  say "stopped: $1"
  exit 2
}

usage="Usage: bash scripts/live-checks/check1180.sh <pull|a|b|conflict|restore> --project <name> [--dry-run]"
for marker in CLAUDECODE CLAUDE_CODE_ENTRYPOINT CLAUDE_CODE_REMOTE CURSOR_AGENT AI_AGENT; do
  [ -z "${!marker:-}" ] || stop "$marker is set, so this is a coding agent's session: Check 1180 is yours to run, and no agent runs any step of it"
done
while [ $# -gt 0 ]; do
  case "$1" in
  pull | a | b | conflict | restore) STEP=$1 ;;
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
case "$(printf '%s' "$PROJECT" | tr '[:upper:]' '[:lower:]')" in *belong*) stop "project $PROJECT names belong: Check 1180 is for a sandbox installation, never belong" ;; esac
for tool in fugaro python3; do command -v "$tool" >/dev/null 2>&1 || stop "$tool is not on PATH"; done
export FUGARO_PROJECT=$PROJECT

# run LABEL CMD...: the command's stdout and stderr go to $scratch/LABEL.out; its
# status is RC. Nothing here fails the script: a fact reads the output.
RC=0
run() {
  local label=$1
  shift
  say "$*"
  RC=0
  "$@" >"$scratch/$label.out" 2>&1 || RC=$?
}
out() { cat "$scratch/$1.out"; }

# count DOC: how many generations `config history` lists for the document.
count() {
  fugaro config history --document "$1" --json --limit 500 2>"$scratch/hist.err" |
    python3 -c 'import json,sys; d=json.load(sys.stdin)["documents"]; print(sum(len(x["generations"]) for x in d))'
}

counts() { # sets L and P: the layer's and the project config's generation counts
  L=$(count layer) && P=$(count project) || stop "config history could not be read: $(tr '\n' ' ' <"$scratch/hist.err" | head -c 200)"
}

setkey() { # setkey LABEL KEY VALUE LAYER: --dry-run first, the write only when it is real
  local label=$1 key=$2 val=$3 layer=$4
  run "$label-dry" fugaro settings set "$key" "$val" --layer "$layer" --dry-run
  [ "$RC" = 0 ] || stop "settings set $key --dry-run was refused: $(out "$label-dry" | tr '\n' ' ' | head -c 200)"
  [ -n "$DRY" ] && return 0
  run "$label" fugaro settings set "$key" "$val" --layer "$layer" --no-apply
  [ "$RC" = 0 ] || stop "settings set $key failed: $(out "$label" | tr '\n' ' ' | head -c 200)"
}

settings_say() { # settings_say KEY WANT: the effective value of KEY is exactly WANT
  fugaro settings get "$1" 2>/dev/null | python3 -c 'import json,sys
k,w=sys.argv[1:]
d=json.load(sys.stdin)
sys.exit(0 if any(s.get("key")==k and str(s.get("value"))==w for s in d.get("settings",[])) else 1)' "$1" "$2"
}

done_dry() {
  [ -z "$DRY" ] || { say "dry run: nothing was written"; trap - EXIT; rm -rf "$scratch"; printf 'CHECK 1180 DRY RUN: every write was accepted by --dry-run (exit 0)\n'; exit 0; }
}

case "$STEP" in
pull)
  [ -z "$DRY" ] || { done_dry; }
  run pull fugaro config pull
  if [ "$RC" = 0 ]; then fact pull PASS "this machine is level with the bucket"; else fact pull FAIL "$(out pull | tr '\n' ' ' | head -c 200)"; fi
  say "next: on machine A, bash scripts/live-checks/check1180.sh a --project $PROJECT"
  ;;
a)
  [ -n "$DRY" ] || { run pull fugaro config pull; [ "$RC" = 0 ] || stop "config pull failed: $(out pull | tr '\n' ' ' | head -c 200)"; }
  counts
  l0=$L p0=$P
  setkey s1 governance.stage_budget.fix "$A_BUDGET" project
  setkey s2 max_parallel 3 local
  setkey s3 max_parallel "$A_PARALLEL" local
  done_dry
  run apply fugaro apply
  if [ "$RC" = 0 ]; then fact apply PASS "one apply after three --no-apply sets"; else fact apply FAIL "$(out apply | tr '\n' ' ' | head -c 200)"; fi
  counts
  if [ "$L" = $((l0 + 1)) ] && [ "$P" = $((p0 + 1)) ]; then
    fact generation PASS "one new generation of each document ($l0 -> $L layer, $p0 -> $P project)"
  else
    fact generation FAIL "want one new generation of each; layer $l0 -> $L, project $p0 -> $P"
  fi
  say "next: on machine B, bash scripts/live-checks/check1180.sh b --project $PROJECT"
  ;;
b)
  counts
  l0=$L p0=$P
  run status fugaro config status
  if grep -q 'the bucket moved' <<<"$(out status)"; then fact stale PASS "config status says the bucket moved"; else fact stale FAIL "config status did not say the bucket moved (did B run pull before A published?): $(out status | tr '\n' ' ' | head -c 160)"; fi
  setkey s1 governance.stage_budget.review "$B_ROUNDS" project
  setkey s2 base_branch "$B_BRANCH" local
  done_dry
  run apply fugaro apply
  if [ "$RC" = 0 ]; then fact merge PASS "the stale apply merged and published"; else fact merge FAIL "$(out apply | tr '\n' ' ' | head -c 200)"; fi
  counts
  if [ "$L" -gt "$l0" ] && [ "$P" -gt "$p0" ]; then fact history PASS "history read from this account: layer $l0 -> $L, project $p0 -> $P"; else fact history FAIL "no new generation: layer $l0 -> $L, project $p0 -> $P"; fi
  run pull2 fugaro config pull
  ok=yes
  settings_say governance.stage_budget.fix "$A_BUDGET" || ok=no
  settings_say max_parallel "$A_PARALLEL" || ok=no
  settings_say governance.stage_budget.review "$B_ROUNDS" || ok=no
  settings_say base_branch "$B_BRANCH" || ok=no
  if [ "$ok" = yes ]; then fact both PASS "A's and B's keys are all there after the pull"; else fact both FAIL "a key of A or of B is missing after the pull"; fi
  say "next: on machine A, bash scripts/live-checks/check1180.sh conflict --project $PROJECT"
  ;;
conflict)
  counts
  l0=$L p0=$P
  setkey s1 governance.stage_budget.review "$A_CLASH" project
  done_dry
  run apply fugaro apply
  counts
  if [ "$RC" != 0 ] && grep -qi conflict <<<"$(out apply)"; then fact refused PASS "the second publisher of the same key was refused naming the conflict"; else fact refused FAIL "want a refusal naming the conflict; exit $RC: $(out apply | tr '\n' ' ' | head -c 200)"; fi
  if [ "$L" = "$l0" ] && [ "$P" = "$p0" ]; then fact nothing PASS "no generation was written"; else fact nothing FAIL "a refused publish wrote: layer $l0 -> $L, project $p0 -> $P"; fi
  run settle fugaro config pull --theirs
  if [ "$RC" = 0 ] && settings_say governance.stage_budget.review "$B_ROUNDS"; then fact settle PASS "config pull --theirs kept B's value"; else fact settle FAIL "config pull --theirs did not leave B's value: $(out settle | tr '\n' ' ' | head -c 160)"; fi
  say "next: from any machine, bash scripts/live-checks/check1180.sh restore --project $PROJECT"
  ;;
restore)
  mode=--no-apply; [ -z "$DRY" ] || mode=--dry-run
  for kv in governance.stage_budget.fix:project governance.stage_budget.review:project max_parallel:local base_branch:local; do
    run "u-${kv%%:*}" fugaro settings unset "${kv%%:*}" --layer "${kv##*:}" "$mode"
    [ "$RC" = 0 ] || fact "${kv%%:*}" FAIL "unset ${kv%%:*} failed, run: fugaro settings unset ${kv%%:*} --layer ${kv##*:}: $(out "u-${kv%%:*}" | tr '\n' ' ' | head -c 120)"
  done
  done_dry
  run apply fugaro apply
  if [ "$RC" = 0 ]; then fact restore PASS "the four keys are unset and published"; else fact restore FAIL "$(out apply | tr '\n' ' ' | head -c 200)"; fi
  ;;
esac
