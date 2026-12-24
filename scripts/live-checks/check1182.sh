#!/usr/bin/env bash
# Check 1182 -- the config-mirror act against a real mirror repository, as ONE
# script YOU run on a sandbox installation, NEVER `belong`.
#
# It is GM5 of docs/project-config-publishing/implementation-plan.md (R15): after
# one published change the credentials service must append ONE commit to
# `fugaro/config-mirror` of the project's mirror repository, naming the
# generation, and the commit must hold the published bytes.
#
#   publish  sets one project-layer key, runs `fugaro apply` (a publish), then reads
#            the mirror branch and finds one new commit for the new generation.
#   restore  unsets the key and applies; the mirror gains one more commit.
#
# Usage:  bash scripts/live-checks/check1182.sh <publish|restore> --project <name> --mirror <git url> [--dry-run]
#         --dry-run runs the write with `settings set --dry-run` and writes NOTHING.
# Needs:  bash, python3, git, fugaro. The sandbox's policy must publish a
#         config_mirror naming the repository --mirror clones (read access only).
# Costs:  one or two generations of the project layer and as many mirror commits.
# Runs:   by YOU; refused in a coding agent's session. Its test
#         (check1182_test.sh) drives it against a fake `fugaro` and a fake `git`.
# Output: progress on stderr, a block on stdout ending
#         `CHECK 1182 RESULT: PASS|FAIL|INCOMPLETE (exit N)`: 0 PASS, 1 FAIL, 2 a
#         guard stop (nothing was written).
set -Eeuo pipefail
{ set +x; } 2>/dev/null
unset BASH_XTRACEFD 2>/dev/null || true

PROG=${0##*/}
say() { printf '%s: %s\n' "$PROG" "$*" >&2; }

STEP="" PROJECT=${CHECK1182_PROJECT:-} MIRROR=${CHECK1182_MIRROR:-} DRY=""
FACTS="" ABORT=""
KEY=governance.stage_budget.fix VALUE=${CHECK1182_BUDGET:-0.35} BRANCH=fugaro/config-mirror
scratch=$(mktemp -d "${TMPDIR:-/tmp}/check1182.XXXXXX")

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
  printf '\nCHECK 1182 RESULT\n'
  while IFS='|' read -r key state detail; do
    [ -n "$key" ] || continue
    printf '  %-10s %-8s %s\n' "$key" "$state" "$detail"
  done <<<"$FACTS"
  printf 'CHECK 1182 RESULT: %s (exit %s)\n' "$v" "$status"
  exit "$status"
}
trap finish EXIT

stop() {
  ABORT=$1
  say "stopped: $1"
  exit 2
}

usage="Usage: bash scripts/live-checks/check1182.sh <publish|restore> --project <name> --mirror <git url> [--dry-run]"
for marker in CLAUDECODE CLAUDE_CODE_ENTRYPOINT CLAUDE_CODE_REMOTE CURSOR_AGENT AI_AGENT; do
  [ -z "${!marker:-}" ] || stop "$marker is set, so this is a coding agent's session: Check 1182 is yours to run, and no agent runs any step of it"
done
while [ $# -gt 0 ]; do
  case "$1" in
  publish | restore) STEP=$1 ;;
  --project)
    [ $# -ge 2 ] || stop "--project needs a value. $usage"
    PROJECT=$2
    shift
    ;;
  --mirror)
    [ $# -ge 2 ] || stop "--mirror needs a value. $usage"
    MIRROR=$2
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
[ -n "$MIRROR" ] || stop "name the mirror repository's git URL with --mirror. $usage"
case "$(printf '%s' "$PROJECT" | tr '[:upper:]' '[:lower:]')" in *belong*) stop "project $PROJECT names belong: Check 1182 is for a sandbox installation, never belong" ;; esac
for tool in fugaro git python3; do command -v "$tool" >/dev/null 2>&1 || stop "$tool is not on PATH"; done
export FUGARO_PROJECT=$PROJECT

RC=0
run() {
  local label=$1
  shift
  say "$*"
  RC=0
  "$@" >"$scratch/$label.out" 2>&1 || RC=$?
}
out() { cat "$scratch/$1.out"; }

# newest_gen: the highest generation `config history` lists for the layer.
newest_gen() {
  fugaro config history --document layer --json --limit 500 2>"$scratch/hist.err" |
    python3 -c 'import json,sys; g=[int(x["generation"]) for d in json.load(sys.stdin)["documents"] for x in d["generations"]]; print(max(g) if g else 0)'
}

# mirror_commits DIR: commits on the mirror branch, or "absent" when the branch does not exist yet.
# ls-remote exits 2 for no match: any other failure is not "absent", it stops the check.
mirror_commits() {
  local rc=0
  git ls-remote --exit-code --heads "$MIRROR" "$BRANCH" >"$scratch/ls.out" 2>"$scratch/ls.err" || rc=$?
  if [ "$rc" = 2 ]; then echo absent; return 0; fi
  [ "$rc" = 0 ] || return 1
  rm -rf "$scratch/$1"
  git clone --quiet --branch "$BRANCH" --single-branch "$MIRROR" "$scratch/$1" 2>"$scratch/ls.err" || return 1
  git -C "$scratch/$1" rev-list --count HEAD
}

mirror_has() { # mirror_has DIR GEN: the head commit names GEN and its layer file holds VALUE (or lacks KEY when restoring)
  local d=$scratch/$1 gen=$2 f
  grep -Eq "(^|[^0-9])$gen([^0-9]|\$)" <<<"$(git -C "$d" log -1 --format=%s)" || return 1
  f=$(git -C "$d" ls-tree -r --name-only HEAD | grep -E '(^|/)layer\.yaml$' | head -1) || return 1
  [ -n "$f" ] || return 1
  if [ "$STEP" = publish ]; then grep -Fq "$VALUE" <<<"$(git -C "$d" show "HEAD:$f")"; else ! grep -Fq "$VALUE" <<<"$(git -C "$d" show "HEAD:$f")"; fi
}

mode=--no-apply
[ -z "$DRY" ] || mode=--dry-run
if [ "$STEP" = publish ]; then
  run set fugaro settings set "$KEY" "$VALUE" --layer project --dry-run --json
  [ "$RC" != 0 ] || python3 -c 'import json,sys; sys.exit(1 if json.load(open(sys.argv[1])).get("old") else 0)' "$scratch/set.out" ||
    stop "$KEY is already set at the project layer: unset it first, so restore undoes only what this check wrote"
else run set fugaro settings unset "$KEY" --layer project --dry-run; fi
[ "$RC" = 0 ] || stop "the --dry-run of $KEY was refused: $(out set | tr '\n' ' ' | head -c 200)"
if [ -n "$DRY" ]; then
  say "dry run: nothing was written"
  trap - EXIT
  rm -rf "$scratch"
  printf 'CHECK 1182 DRY RUN: the write was accepted by --dry-run (exit 0)\n'
  exit 0
fi

g0=$(newest_gen) || stop "config history could not be read: $(tr '\n' ' ' <"$scratch/hist.err" | head -c 200)"
c0=$(mirror_commits before) || stop "the mirror could not be read: $(tr '\n' ' ' <"$scratch/ls.err" | head -c 200)"
if [ "$STEP" = publish ]; then run set fugaro settings set "$KEY" "$VALUE" --layer project "$mode"; else run set fugaro settings unset "$KEY" --layer project "$mode"; fi
[ "$RC" = 0 ] || stop "settings $STEP of $KEY failed: $(out set | tr '\n' ' ' | head -c 200)"
run apply fugaro apply
if [ "$RC" = 0 ]; then fact apply PASS "the change was published"; else fact apply FAIL "$(out apply | tr '\n' ' ' | head -c 200)"; fi
g1=$(newest_gen) || stop "config history could not be read: $(tr '\n' ' ' <"$scratch/hist.err" | head -c 200)"
if [ "$g1" -gt "$g0" ]; then fact generation PASS "the layer moved to generation $g1 (was $g0)"; else fact generation FAIL "no new layer generation ($g0 -> $g1)"; fi
if grep -Eq "mirrored the layer, generation $g1\$" <<<"$(out apply)"; then fact says PASS "apply said it mirrored generation $g1"; else fact says FAIL "apply did not say it mirrored the layer at generation $g1: $(out apply | tr '\n' ' ' | head -c 160)"; fi
c1=$(mirror_commits after) || stop "the mirror could not be read after the publish: $(tr '\n' ' ' <"$scratch/ls.err" | head -c 200)"
if [ "$c1" = absent ]; then
  fact branch FAIL "the mirror has no $BRANCH after the publish"
else
  if [ "$c0" = absent ] || [ "$c1" = $((c0 + 1)) ]; then fact append PASS "$BRANCH ${c0/absent/was absent} -> $c1 commits"; else fact append FAIL "want one new commit on $BRANCH; $c0 -> $c1"; fi
  if mirror_has after "$g1"; then fact commit PASS "the head commit names generation $g1 and holds the published layer"; else fact commit FAIL "the head commit does not name generation $g1 with the published bytes"; fi
fi
[ "$STEP" = restore ] || say "next: bash scripts/live-checks/check1182.sh restore --project $PROJECT --mirror $MIRROR"
