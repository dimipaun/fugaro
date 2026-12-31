#!/usr/bin/env bash
# Check 1024 — do the seeded labels skip a test a change reaches (O4c / U3)?
#
# Plan task T6 of docs/test-level-selection/implementation-plan.md; O4c is the
# acceptance and U3 the question it answers. The seeded labels (T3) were drawn
# from file names alone, and a wrong entry is a file the selector runs too few
# tests of: this check replays the labelled selection over the last commits of
# the branch against the failures their full runs recorded, and lists every test
# that failed in a full run and was outside the selection for the change since
# the last green full run. The result is written by hand into
# docs/test-level-selection/measurement.md, and it is U3's answer.
#
# It calls `scripts/test-miss-report --replay`: for each commit whose full run
# recorded a failure it builds a `<base>\t<head>\t<package>\t<Test>` line, with
# the base the head of the previous green run in the window (the change since
# the last green full run, D3835), and the program prints every failure the
# selection would not have run, one line each.
# The selection is read from the checkout as it is TODAY (the test files and
# their labels), which is the point: the seeded labels are what is measured.
#
# The failures come from the shards' `test-failed-*` artifacts (the staged
# ci-test-miss-report.yml.snippet, O3c): each shard of a full run uploads its
# failed test names. --failed-dir names a directory holding them, one
# subdirectory per commit's head sha, exactly what
#   gh run download <run-id> -D <dir>/<head-sha> -p 'test-failed-*'
# writes. With no --failed-dir the check asks gh itself for the last full runs
# of --branch (ci.yml only: another workflow's runs are not full runs) and
# downloads each one's failures; a commit whose full run was green (or is not
# recorded) carries no failures and is counted, not a stop.
#
# It READS and runs the checkout's own tests through the replay. It writes
# nothing into the installation or the checkout: the only thing it creates is a
# scratch directory, removed by its own EXIT trap.
#
# Usage:      bash scripts/live-checks/check1024.sh --repo-dir <path> [--failed-dir <path>] [--branch main] [--limit 30]
#             bash scripts/live-checks/check1024.sh --dry-run
# Needs:      bash, mktemp, git, go (the module's own toolchain). gh is used only
#             to fetch the failures when --failed-dir is not given; its absence
#             (or a run it cannot read) leaves that commit with no recorded
#             failures. Nothing is installed; no cloud and no credential is read.
# Where:      --repo-dir (default `.`) must be a checkout of THIS repository on
#             the branch named by --branch; the commits are its last --limit of
#             that branch.
# Costs:      wall clock — one `go build` of the miss report, then one selector
#             answer per commit (a git diff and a read of the test files): a
#             minute or two, plus whatever gh downloads.
# Runs:       by YOU. No agent runs it: its own test (check1024_test.sh) drives
#             it against fakes only.
# Output:     progress on stderr, ONE block on stdout headed CHECK 1024 RESULT,
#             then CHECK 1024 RESULT END (exit N). Exit 0: the commits were
#             replayed, whatever the answer (a miss listed and none are both 0 —
#             the check measures, it does not judge). 2: it could not measure
#             (no checkout of this repository, go or git missing, gh or the miss
#             report failing).
#
# Knobs, all read with a default: CHECK1024_REPO_DIR, CHECK1024_FAILED_DIR,
# CHECK1024_BRANCH, CHECK1024_LIMIT, CHECK1024_DRY_RUN, CHECK1024_KEEP_SCRATCH.
set -Eeuo pipefail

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
die() { say "$*"; exit 2; }

FACTS_FILE=""
fact() { [ -n "$FACTS_FILE" ] || return 0; printf '%s|%s|%s\n' "$1" "$2" "$3" >>"$FACTS_FILE"; }
UNMEASURED=""
unmeasured() { fact "$1" FAIL "$2"; UNMEASURED="${UNMEASURED:+$UNMEASURED }$1"; }
stop() { unmeasured stopped "$1"; owner "stopped: $1"; exit 2; }
on_error() { trap - ERR; say "an internal error ended this check at line ${BASH_LINENO[0]:-?}"; exit 2; }
need() { command -v "$1" >/dev/null 2>&1 || stop "Check 1024 needs '$1' on PATH and it is not there"; }

SCRATCH=""
SCRATCH_MARKER=".chk1024-mine"
SCRATCH_REMOVED=no
SCRATCH_KEPT=no
FACTS_CAPTURED=""
CLEANUP_RUNNING=no

scratch_up() {
  SCRATCH=$(mktemp -d "${TMPDIR:-/tmp}/chk1024.XXXXXXXX") || die "Check 1024 cannot make a scratch directory"
  chmod 700 "$SCRATCH"
  : >"$SCRATCH/$SCRATCH_MARKER"
  FACTS_FILE="$SCRATCH/facts"
  : >"$FACTS_FILE"
  say "scratch directory: $SCRATCH (mode 0700, removed at the end)"
}

remove_scratch() {
  case "$SCRATCH" in
  "") return 0 ;;
  / | "${HOME:-}" | "${HOME:-}"/) say "refusing to remove a scratch directory of '$SCRATCH'"; return 0 ;;
  esac
  if [ ! -f "$SCRATCH/$SCRATCH_MARKER" ]; then say "refusing to remove $SCRATCH: it carries no marker from this check"; return 0; fi
  if [ -n "${KEEP_SCRATCH:-}" ]; then SCRATCH_KEPT=yes; say "keeping $SCRATCH (CHECK1024_KEEP_SCRATCH is set)"; return 0; fi
  rm -rf "$SCRATCH" 2>/dev/null || true
  [ -e "$SCRATCH" ] || SCRATCH_REMOVED=yes
}

cleanup() {
  fact restore PASS "this check wrote nothing into the installation or the checkout: the only thing it made is the scratch directory, whose row is below"
  FACTS_CAPTURED=$(cat "$FACTS_FILE" 2>/dev/null || true)
  remove_scratch
}

finish() {
  local status=$?
  trap - EXIT INT TERM HUP ERR
  CLEANUP_RUNNING=yes
  cleanup
  local facts=$FACTS_CAPTURED
  [ -n "$facts" ] || facts="aborted|FAIL|the run stopped before it recorded anything"
  if [ -z "$SCRATCH" ]; then
    facts="${facts}"$'\n'"scratch-removed|PASS|nothing was created: the run stopped before it made a scratch directory"
  elif [ "$SCRATCH_KEPT" = yes ]; then
    facts="${facts}"$'\n'"scratch-removed|PASS|kept on request (CHECK1024_KEEP_SCRATCH is set), at $SCRATCH"
  else
    facts="${facts}"$'\n'"scratch-removed|$([ "$SCRATCH_REMOVED" = yes ] && echo PASS || echo FAIL)|the scratch directory $([ "$SCRATCH_REMOVED" = yes ] && echo "is gone" || echo "is still there, at $SCRATCH")"
  fi
  local key hard=no
  for key in $(printf '%s\n' "$facts" | sed -n 's/^\([^|]*\)|FAIL|.*/\1/p'); do
    case " ${UNMEASURED} " in *" $key "*) ;; *) hard=yes ;; esac
  done
  if [ "$hard" = yes ]; then [ "$status" = 0 ] && status=1
  elif [ -n "$UNMEASURED" ]; then [ "$status" = 0 ] && status=2; fi
  print_block "$facts" "$status"
  exit "$status"
}

guard_agent() {
  local marker found=""
  for marker in CLAUDECODE CLAUDE_CODE_ENTRYPOINT CLAUDE_CODE_REMOTE CURSOR_AGENT AI_AGENT; do
    if [ -n "${!marker:-}" ]; then found="${found}${found:+, }$marker"; fi
  done
  [ -z "$found" ] ||
    stop "this shell carries $found, so it is a coding agent's session, and no agent runs Check 1024. Run it yourself: bash scripts/live-checks/check1024.sh --repo-dir <checkout>"
  fact agent PASS "this shell is not a coding agent's session"
}

guard_xtrace() {
  if [ "$XTRACE_AT_START" = yes ]; then
    stop "this shell is tracing (bash -x). Run it without -x: the check prints its own RESULT block, so a trace is not needed to report a failure"
  fi
  fact xtrace PASS "this shell is not tracing, so no trace of this run reaches the block"
}

# fetch_failures: with no --failed-dir, ask gh for the last full runs of the
# branch and download each one's `test-failed-*` artifacts into the scratch dir,
# one subdirectory per head sha. Only ci.yml runs are read -- another workflow's
# runs are not full runs, and without --workflow they would spend --limit -- and
# only a full one: a scheduled run always is, a dispatch only when its run-name
# says so (`ci (full)`, never `ci (selected)`), since a selected run records only
# what it ran. A run with no artifact (a green run, or the staged snippet not
# copied in yet) downloads nothing and is not an error. The head and conclusion
# of each run land in RUNS_FILE, which build_replay reads for its green runs. It
# runs in this shell, not a subshell, so its stop's exit is the check's own and
# no ERR trap adds a second line to the block; the directory lands in
# FETCHED_FAILED.
fetch_failures() {
  local dir=$SCRATCH/failed id sha conc event title
  RUNS_FILE=$SCRATCH/runs.tsv
  mkdir -p "$dir"
  if ! command -v gh >/dev/null 2>&1; then
    stop "no --failed-dir and no gh on PATH: name the directory of test-failed-* artifacts, or install gh"
  fi
  local rows
  if ! rows=$(trap exit ERR; gh run list --workflow ci.yml --branch "$BRANCH" --limit "$LIMIT" \
    --json databaseId,headSha,conclusion,event,displayTitle \
    -q '.[]|"\(.databaseId)\t\(.headSha)\t\(.conclusion)\t\(.event)\t\(.displayTitle)"' 2>"$SCRATCH/gh.err"); then
    stop "gh run list could not read the runs of $BRANCH: $(head -n 1 "$SCRATCH/gh.err")"
  fi
  : >"$RUNS_FILE"
  while IFS=$'\t' read -r id sha conc event title; do
    [ -n "$id" ] && [ -n "$sha" ] || continue
    [ "$event" = schedule ] || [ "$title" = "ci (full)" ] || continue
    printf '%s\t%s\n' "$sha" "$conc" >>"$RUNS_FILE"
    gh run download "$id" -D "$dir/$sha" -p 'test-failed-*' >/dev/null 2>&1 || true
  done <<<"$rows"
  FETCHED_FAILED=$dir
}

# failures_for HEAD: the `<package>\t<Test>` lines the head's full run recorded,
# from every file under its directory. Empty where none is recorded.
failures_for() {
  local dir=$1/$(printf '%s' "$2")
  [ -d "$dir" ] || return 0
  find "$dir" -type f -exec cat {} + </dev/null 2>/dev/null | sed -n 's/[[:space:]]*$//;/^[[:space:]]*$/d;/^#/d;p'
}

# is_run FAILED HEAD: whether HEAD carries a recorded full run. With the run list
# of fetch mode a row says so; with only artifacts, a directory does.
is_run() {
  if [ -n "$RUNS_FILE" ] && [ -f "$RUNS_FILE" ]; then
    grep -q "^$2$(printf '\t')" "$RUNS_FILE"
  else
    [ -d "$1/$2" ]
  fi
}

# run_is_green HEAD N: whether HEAD's full run passed. The run list's conclusion
# says where there is one; with only artifacts, a run that recorded no failure
# passed (a run that recorded one is red, and its failures are what the caller
# counts).
run_is_green() {
  if [ -n "$RUNS_FILE" ] && [ -f "$RUNS_FILE" ]; then
    [ "$(awk -F'\t' -v s="$1" '$1==s{print $2; exit}' "$RUNS_FILE")" = success ]
  else
    [ "$2" -eq 0 ]
  fi
}

# build_replay: one `<base>\t<head>\t<package>\t<Test>` line per recorded
# failure, over the last LIMIT commits of the branch, into REPLAY. The base is
# the head of the previous green run in the window -- the change the run covered
# (D3835), the same change the live report's --base measures -- and not the
# commit's own parent: a full run is nightly or dispatched, so the commit that
# broke a test usually has no run of its own, and a test that stays red across
# runs would be re-measured against each later commit's one-commit change and
# listed as a miss every time. A run with no green run before it in the window
# falls back to its own parent, the narrowest change that still reaches it. The
# per-commit and failure counts land in COMMITS_TOTAL, COMMITS_RECORDED and
# FAILURES. It runs in this shell, not a subshell, so those are the caller's.
build_replay() {
  local failed=$1
  REPLAY=$SCRATCH/replay.tsv
  : >"$REPLAY"
  COMMITS_TOTAL=0
  COMMITS_RECORDED=0
  FAILURES=0
  local -a heads=() lines=()
  local head line base last_green="" prev_run="" n i
  while read -r head; do
    [ -n "$head" ] || continue
    heads+=("$head")
  done < <(git -C "$REPO_DIR" log --first-parent --format='%H' -n "$LIMIT" "$BRANCH")
  COMMITS_TOTAL=${#heads[@]}
  # Oldest first, so the previous run in the window is known when a run is read.
  for ((i = ${#heads[@]} - 1; i >= 0; i--)); do
    head=${heads[$i]}
    is_run "$failed" "$head" || continue
    lines=()
    while IFS= read -r line; do
      [ -n "$line" ] || continue
      lines+=("$line")
    done < <(failures_for "$failed" "$head")
    n=${#lines[@]}
    if [ "$n" -gt 0 ]; then
      base=${last_green:-${prev_run:-}}
      [ -n "$base" ] || base=$(git -C "$REPO_DIR" rev-parse --verify -q "$head^" || true)
      [ -n "$base" ] || base=$head
      for line in "${lines[@]}"; do
        printf '%s\t%s\t%s\n' "$base" "$head" "$line" >>"$REPLAY"
      done
      COMMITS_RECORDED=$((COMMITS_RECORDED + 1))
      FAILURES=$((FAILURES + n))
    fi
    prev_run=$head
    if run_is_green "$head" "$n"; then last_green=$head; fi
  done
}

print_block() {
  local facts=$1 status=$2 key line printed=""
  printf '\nCHECK 1024 RESULT\n' >&3
  for key in "${BLOCK_KEYS[@]}"; do
    line=$(printf '%s\n' "$facts" | grep -m1 "^$key|" || true)
    if [ -n "$line" ]; then
      printf 'FACT %s: %s — %s\n' "$key" "$(printf '%s' "$line" | cut -d'|' -f2)" "$(printf '%s' "$line" | cut -d'|' -f3-)" >&3
    else
      printf 'FACT %s: FAIL — not reached (the run stopped before this step)\n' "$key" >&3
    fi
    printed="$printed$key"$'\n'
  done
  printf '%s\n' "$facts" | while IFS='|' read -r k verdict detail; do
    [ -n "$k" ] || continue
    case $'\n'"$printed" in *$'\n'"$k"$'\n'*) continue ;; esac
    printf 'FACT %s: %s — %s\n' "$k" "$verdict" "$detail" >&3
  done
  printf 'CHECK 1024 RESULT END (exit %s)\n' "$status" >&3
}

on_signal() {
  if [ "$CLEANUP_RUNNING" = yes ]; then owner "cleanup is running, do not press Ctrl-C again"; return 0; fi
  owner "interrupted"; exit 130
}

print_plan() {
  say "dry run: NOTHING below was run and no tool was called. A real run would first refuse a shell started with tracing on, then:"
  say "  [local]   git log --first-parent --format='%H' -n $LIMIT $BRANCH in $REPO_DIR (the last $LIMIT commits)"
  if [ -n "$FAILED_DIR" ]; then
    say "  [local]   read the test-failed-* artifacts under $FAILED_DIR, one subdirectory per head sha"
  else
    say "  [network] gh run list --workflow ci.yml --branch $BRANCH --limit $LIMIT, then gh run download <id> -D <sha> -p 'test-failed-*' (each full run's failures)"
  fi
  say "  [local]   build the replay: <base>\\t<head>\\t<package>\\t<Test> per recorded failure, base the head of the previous green run"
  say "  [local]   go run ./scripts/test-miss-report --replay <file> --root $REPO_DIR (the misses)"
  say "and then print one FACT per replay line: every test that failed in a full run and the selection would not have run. This check writes nothing and creates nothing but its scratch directory."
}

BLOCK_KEYS=(agent xtrace tools repo branch commits results replay miss restore scratch-removed)

main() {
  need bash; need mktemp; need git; need go
  scratch_up
  guard_xtrace
  guard_agent
  if [ -n "$DRY_RUN" ]; then
    print_plan
    fact dry-run PASS "the plan above was printed and NOTHING was called"
    return 0
  fi
  REPO_DIR=$(cd "$REPO_DIR" 2>/dev/null && pwd) || stop "--repo-dir $REPO_DIR is not a directory"
  [ -f "$REPO_DIR/go.mod" ] || stop "$REPO_DIR carries no go.mod, so it is not a Go checkout of this repository"
  if ! grep -q '^module github.com/dimipaun/fugaro$' "$REPO_DIR/go.mod"; then
    stop "$REPO_DIR/go.mod is not github.com/dimipaun/fugaro, so its tests are not this repository's"
  fi
  git -C "$REPO_DIR" rev-parse --verify -q "$BRANCH" >/dev/null 2>&1 ||
    stop "$REPO_DIR has no branch or ref '$BRANCH', so there are no commits to replay"
  fact repo PASS "checkout $REPO_DIR is this repository (module github.com/dimipaun/fugaro)"
  fact tools PASS "git $(git -C "$REPO_DIR" --version | sed 's/^git version //'), go $(cd "$REPO_DIR" && go version | sed 's/^go version //')"
  fact branch PASS "$BRANCH, replayed over its last $LIMIT commits"

  local failed
  if [ -n "$FAILED_DIR" ]; then
    [ -d "$FAILED_DIR" ] || stop "--failed-dir $FAILED_DIR is not a directory"
    failed=$(cd "$FAILED_DIR" && pwd)
  else
    fetch_failures
    failed=$FETCHED_FAILED
  fi

  build_replay "$failed"
  fact commits PASS "$COMMITS_TOTAL commits of $BRANCH read; $COMMITS_RECORDED carry a recorded full run with failures"
  fact results PASS "$FAILURES recorded failure(s) across those commits"
  if [ "$FAILURES" -eq 0 ]; then
    fact replay PASS "nothing to replay: no commit in the window recorded a failed test"
    fact miss PASS "no: no commit recorded a failure, so the labels skipped nothing here"
    return 0
  fi

  local out=$SCRATCH/misses.txt
  if ! (cd "$REPO_DIR" && go run ./scripts/test-miss-report --replay "$REPLAY" --root "$REPO_DIR") \
    >"$out" 2>"$SCRATCH/miss.err"; then
    stop "the miss report failed: $(head -n 1 "$SCRATCH/miss.err")"
  fi
  local misslines n=0
  misslines=$(sed -n 's/[[:space:]]*$//;/^[[:space:]]*$/d;p' "$out")
  while IFS= read -r missline; do
    [ -n "$missline" ] || continue
    n=$((n + 1))
    fact "miss$n" PASS "$missline"
  done <<<"$misslines"
  fact replay PASS "the replay ran over $COMMITS_RECORDED commit(s) and the program printed $n line(s)"
  if [ "$n" -eq 0 ]; then
    fact miss PASS "no: every recorded failure was inside the selection for the change since the last green run, so the labels skipped nothing here"
  else
    fact miss PASS "yes: $n recorded failure(s) fell outside the selection for the change since the last green run — a wrong map entry (U3)"
  fi
}

REPO_DIR=${CHECK1024_REPO_DIR:-.}
FAILED_DIR=${CHECK1024_FAILED_DIR:-}
BRANCH=${CHECK1024_BRANCH:-main}
LIMIT=${CHECK1024_LIMIT:-30}
DRY_RUN=${CHECK1024_DRY_RUN:-}
KEEP_SCRATCH=${CHECK1024_KEEP_SCRATCH:-}
COMMITS_TOTAL=0
COMMITS_RECORDED=0
FAILURES=0
REPLAY=""
FETCHED_FAILED=""
RUNS_FILE=""

while [ $# -gt 0 ]; do
  case "$1" in
  --repo-dir) [ $# -ge 2 ] || die "--repo-dir needs a path"; REPO_DIR=$2; shift 2 ;;
  --repo-dir=*) REPO_DIR=${1#--repo-dir=}; shift ;;
  --failed-dir) [ $# -ge 2 ] || die "--failed-dir needs a path"; FAILED_DIR=$2; shift 2 ;;
  --failed-dir=*) FAILED_DIR=${1#--failed-dir=}; shift ;;
  --branch) [ $# -ge 2 ] || die "--branch needs a name"; BRANCH=$2; shift 2 ;;
  --branch=*) BRANCH=${1#--branch=}; shift ;;
  --limit) [ $# -ge 2 ] || die "--limit needs a count"; LIMIT=$2; shift 2 ;;
  --limit=*) LIMIT=${1#--limit=}; shift ;;
  --dry-run) DRY_RUN=1; shift ;;
  --help | -h)
    printf 'usage: %s [--repo-dir <path>] [--failed-dir <path>] [--branch main] [--limit 30] [--dry-run]\n' "$PROG" >&2
    printf 'Check 1024: do the seeded labels skip a test a change reaches (U3)?\n' >&2
    exit 0 ;;
  *) die "usage: $PROG [--repo-dir <path>] [--failed-dir <path>] [--branch main] [--limit 30] [--dry-run]" ;;
  esac
done
case "$LIMIT" in '' | *[!0-9]*) die "--limit $LIMIT is not a whole number" ;; esac
[ "$LIMIT" -ge 1 ] || die "--limit $LIMIT replays nothing"

trap finish EXIT
trap on_signal INT TERM HUP
trap on_error ERR
main "$@"
