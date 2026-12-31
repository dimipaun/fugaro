#!/usr/bin/env bash
# Check 1023 — is internal/cli's update selection flaky when its tests are named
# beside others (O2c / U1 / D3833)?
#
# Plan task I1 of docs/test-level-selection/implementation-plan.md; O2c is the
# acceptance and U1 the question it answers. S2 refuses to narrow a launch whose
# -run expression would reach any of internal/cli's ^TestU tests (D3833), and the
# reason is a fear: that naming those tests explicitly beside others, rather than
# as the whole `^TestU`, is flaky. This check measures the fear rather than
# assuming it, and the result is written by hand into
# docs/test-level-selection/measurement.md.
#
# It runs two invocations of one package -- internal/cli by default -- ROUNDS
# times each, alternating, in the checkout named by --repo-dir:
#   A: go test -count=1 -run '^TestU' <pkg>       the existing update selection
#   B: go test -count=1 -run '<update tests named beside the rest>' <pkg>
# B's expression is built from the package's own tests: `go test -list '^TestU'`
# names the update tests, and every other top-level test of the package is added
# beside them by name -- the whole body the update tests share a binary with,
# which is the sharing D3833's fear is about. `--others N` narrows that body to
# the first N by name, for a run that wants to place the flake. That expression is
# ONE argument, and the whole body of a large package is past what an exec may
# carry, so where the shell cannot start `go` the check says it could not measure
# rather than reading the non-start as a failure. A's answer is the control: if
# the existing selection is itself unstable the run cannot attribute anything to
# B, and the block says so.
#
# It READS and runs the package's own tests. It writes nothing into the
# installation or the checkout: the only thing it creates is a scratch directory,
# removed by its own EXIT trap.
#
# Usage:      bash scripts/live-checks/check1023.sh [--repo-dir <path>] [--package ./internal/cli] [--rounds 20] [--others <all|N>]
#             bash scripts/live-checks/check1023.sh --dry-run
# Needs:      bash, mktemp, go (the module's own toolchain), grep, sed, date.
#             Nothing is installed; no cloud, no project, no credential is read.
# Where:      --repo-dir (default `.`) must be a checkout of THIS repository: the
#             package is internal/cli and its ^TestU tests are the update ones.
# Costs:      wall clock — 2 x ROUNDS invocations of the package, B the whole
#             package by name, so hours at the default 20 rounds; lower --rounds
#             to sample fewer.
# Runs:       by YOU. No agent runs it: its own test (check1023_test.sh) drives
#             it against a fake `go` only.
# Output:     progress on stderr, ONE block on stdout headed CHECK 1023 RESULT,
#             then CHECK 1023 RESULT END (exit N). Exit 0: the question was
#             measured, whatever the answer (`flaky=yes` and `flaky=no` both end
#             0 — the check measures, it does not judge). 1: the control (A) was
#             itself unstable, so B's failures cannot be attributed. 2: it could
#             not measure (no checkout of this repository, go missing, or a
#             selection past the system's argument limit, so `go` never started).
#
# Knobs, all read with a default: CHECK1023_REPO_DIR, CHECK1023_PACKAGE,
# CHECK1023_ROUNDS, CHECK1023_OTHERS, CHECK1023_DRY_RUN, CHECK1023_KEEP_SCRATCH,
# CHECK1023_GO_TIMEOUT (90m: B is most of the package, and 20m cut A on a laptop).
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
need() { command -v "$1" >/dev/null 2>&1 || stop "Check 1023 needs '$1' on PATH and it is not there"; }

SCRATCH=""
SCRATCH_MARKER=".chk1023-mine"
SCRATCH_REMOVED=no
SCRATCH_KEPT=no
FACTS_CAPTURED=""
CLEANUP_RUNNING=no

scratch_up() {
  SCRATCH=$(mktemp -d "${TMPDIR:-/tmp}/chk1023.XXXXXXXX") || die "Check 1023 cannot make a scratch directory"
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
  if [ -n "${KEEP_SCRATCH:-}" ]; then SCRATCH_KEPT=yes; say "keeping $SCRATCH (CHECK1023_KEEP_SCRATCH is set)"; return 0; fi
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
    facts="${facts}"$'\n'"scratch-removed|PASS|kept on request (CHECK1023_KEEP_SCRATCH is set), at $SCRATCH"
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
    stop "this shell carries $found, so it is a coding agent's session, and no agent runs Check 1023. Run it yourself: bash scripts/live-checks/check1023.sh --repo-dir <checkout>"
  fact agent PASS "this shell is not a coding agent's session"
}

guard_xtrace() {
  if [ "$XTRACE_AT_START" = yes ]; then
    stop "this shell is tracing (bash -x). Run it without -x: the check prints its own RESULT block, so a trace is not needed to report a failure"
  fi
  fact xtrace PASS "this shell is not tracing, so no trace of this run reaches the block"
}

# list_tests PATTERN: the top-level test names `go test -list` answers with, one
# per line, in the checkout.
list_tests() {
  local pat=$1 out
  out=$(trap exit ERR; cd "$REPO_DIR" && go test -list "$pat" "$PACKAGE" 2>/dev/null) || true
  printf '%s\n' "$out" | sed -n 's/^\(Test[A-Za-z0-9_]*\)$/\1/p'
}

# run_one NAME EXPR: one `go test` invocation, its exit status recorded in
# RUN_STATUS and its wall seconds in RUN_SECONDS.
run_one() {
  local name=$1 expr=$2 start end
  start=$(date +%s)
  RUN_STATUS=0
  (cd "$REPO_DIR" && go test -count=1 -timeout "$GO_TIMEOUT" -run "$expr" "$PACKAGE") \
    >"$SCRATCH/$name.out" 2>&1 || RUN_STATUS=$?
  end=$(date +%s)
  RUN_SECONDS=$((end - start))
}

# verdict STATUS OUTFILE: one word for the progress line; a timeout is named,
# because it says the clock was short rather than that a test failed.
verdict() {
  if [ "$1" = 0 ]; then echo pass
  elif grep -q '^panic: test timed out' "$2" 2>/dev/null; then echo "TIMED OUT"
  else echo FAIL; fi
}

# could_not_run STATUS OUTFILE: `go` never started, so this round is not a test
# result. The shell cannot exec it when one argument -- B's -run expression -- is
# past the system's limit and answers 126 with "Argument list too long", or when
# `go` is not there at all (127). Counting either as a failure would answer the
# question with the tool's own limit, not the package's flakiness.
could_not_run() {
  case "$1" in 126 | 127) return 0 ;; esac
  grep -q 'Argument list too long' "$2" 2>/dev/null || return 1
}

# head_bytes keeps whole lines up to ARG_BUDGET bytes (and reads on, so no writer dies of SIGPIPE under pipefail): Linux refuses one argument
# over 128 KiB (MAX_ARG_STRLEN), and the whole of internal/cli is ~378 KB.
ARG_BUDGET=${CHECK1023_ARG_BUDGET:-100000}
head_bytes() { awk -v max="$ARG_BUDGET" '{ n += length($0) + 1; if (n <= max) print }'; }

# build_selection writes B's -run expression from the package's own tests and
# prints it: every ^TestU test, then the package's other top-level tests -- all
# of them, or the first OTHERS where OTHERS is a number -- each anchored by name
# so the expression reaches exactly what it says.
build_selection() {
  local updates others
  updates=$(printf '%s\n' "$UPDATE_TESTS" | sort -u | sed 's/^/^/;s/$/$/' | paste -sd'|' -)
  if [ "$OTHERS" = all ]; then
    others=$(printf '%s\n' "$ALL_TESTS" | grep -v '^TestU' | sort -u | sed 's/^/^/;s/$/$/' | head_bytes | paste -sd'|' -)
  else
    others=$(printf '%s\n' "$ALL_TESTS" | grep -v '^TestU' | sort -u | sed -n "1,${OTHERS}p" | sed 's/^/^/;s/$/$/' | head_bytes | paste -sd'|' -)
  fi
  if [ -n "$others" ]; then printf '%s|%s' "$updates" "$others"; else printf '%s' "$updates"; fi
}

print_block() {
  local facts=$1 status=$2 key line printed=""
  printf '\nCHECK 1023 RESULT\n' >&3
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
  printf 'CHECK 1023 RESULT END (exit %s)\n' "$status" >&3
}

on_signal() {
  if [ "$CLEANUP_RUNNING" = yes ]; then owner "cleanup is running, do not press Ctrl-C again"; return 0; fi
  owner "interrupted"; exit 130
}

print_plan() {
  say "dry run: NOTHING below was run and no tool was called. A real run would first refuse a shell started with tracing on, then:"
  say "  [local] go test -list '^TestU' $PACKAGE and go test -list '.*' $PACKAGE in $REPO_DIR (the package's own tests)"
  say "  [local] build B's expression: every ^TestU test beside the package's $([ "$OTHERS" = all ] && echo "every other top-level test" || echo "first $OTHERS other top-level tests"), by name"
  say "  [local] $ROUNDS times, alternating: go test -count=1 -timeout $GO_TIMEOUT -run '^TestU' $PACKAGE  (A)"
  say "  [local]                          go test -count=1 -timeout $GO_TIMEOUT -run '<B>' $PACKAGE  (B)"
  say "and then print one FACT per round (A's and B's status and seconds) plus A's and B's tallies and the answer: flaky=yes, flaky=no, or flaky=inconclusive where the control (A) was itself unstable. This check writes nothing and creates nothing but its scratch directory."
  say "if the shell cannot start go for a round -- B's one -run argument past the system's limit -- the run stops unmeasured (exit 2) rather than calling the non-start a failure."
}

BLOCK_KEYS=(agent xtrace tools repo package selection rounds others a b flaky restore scratch-removed)

main() {
  need bash; need mktemp; need go; need date; need grep; need sed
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
    stop "$REPO_DIR/go.mod is not github.com/dimipaun/fugaro, so its $PACKAGE tests are not this repository's update tests"
  fi
  [ -d "$REPO_DIR/${PACKAGE#./}" ] || stop "$REPO_DIR carries no ${PACKAGE#./}, which is the package this check measures"
  fact repo PASS "checkout $REPO_DIR is this repository (module github.com/dimipaun/fugaro)"
  fact tools PASS "go $(cd "$REPO_DIR" && go version | sed 's/^go version //')"
  fact package PASS "$PACKAGE, whose ^TestU tests are the update selection"

  UPDATE_TESTS=$(list_tests '^TestU')
  [ -n "$UPDATE_TESTS" ] || stop "$PACKAGE names no ^TestU test, so there is no update selection to measure"
  ALL_TESTS=$(list_tests '.*')
  fact update-tests PASS "$PACKAGE's ^TestU tests, $(printf '%s\n' "$UPDATE_TESTS" | grep -c . ) of them: $(printf '%s' "$UPDATE_TESTS" | tr '\n' ' ' | sed 's/ $//')"
  SELECTION=$(build_selection)
  fact selection PASS "B: -run '$SELECTION'"
  fact rounds PASS "$ROUNDS rounds, alternating A (^TestU) and B; A's expression is ^TestU"
  local named total
  named=$(printf '%s\n' "$SELECTION" | tr '|' '\n' | grep -vc '^^TestU')
  total=$(printf '%s\n' "$ALL_TESTS" | grep -vc '^TestU')
  if [ "$OTHERS" = all ] && [ "$named" -ge "$total" ]; then
    fact others PASS "B names the package's every other top-level test beside the update ones"
  elif [ "$OTHERS" = all ] || [ "$named" -lt "$OTHERS" ]; then
    fact others PASS "B names the package's first $named of $total other top-level tests beside the update ones (the argument limit caps it)"
  else
    fact others PASS "B names the package's first $OTHERS other top-level tests beside the update ones"
  fi

  local a_fail=0 b_fail=0 i astatus bstatus astart bstart
  for i in $(seq 1 "$ROUNDS"); do
    say "round $i/$ROUNDS: A running (up to $GO_TIMEOUT)"
    run_one "a$i" '^TestU'; astatus=$RUN_STATUS; astart=$RUN_SECONDS
    if could_not_run "$astatus" "$SCRATCH/a$i.out"; then
      stop "cannot measure: A's go never started (exit $astatus)"
    fi
    [ "$astatus" = 0 ] || a_fail=$((a_fail + 1))
    say "round $i/$ROUNDS: A $(verdict "$astatus" "$SCRATCH/a$i.out") ${astart}s; B running"
    run_one "b$i" "$SELECTION"; bstatus=$RUN_STATUS; bstart=$RUN_SECONDS
    if could_not_run "$bstatus" "$SCRATCH/b$i.out"; then
      stop "cannot measure: B is past the system's argument limit, so its go never started (exit $bstatus); lower --others"
    fi
    [ "$bstatus" = 0 ] || b_fail=$((b_fail + 1))
    say "round $i/$ROUNDS: B $(verdict "$bstatus" "$SCRATCH/b$i.out") ${bstart}s"
    fact "round$i" PASS "A $([ "$astatus" = 0 ] && echo pass || echo FAIL) ${astart}s | B $([ "$bstatus" = 0 ] && echo pass || echo FAIL) ${bstart}s"
  done

  if [ "$a_fail" -eq 0 ]; then
    fact a PASS "the existing selection (^TestU) passed in all $ROUNDS rounds"
  else
    fact a FAIL "the existing selection (^TestU) failed in $a_fail of $ROUNDS rounds, so B's failures cannot be attributed to the selection: fix the checkout and run the check again"
  fi
  fact b PASS "the by-name selection (B) failed in $b_fail of $ROUNDS rounds"
  if [ "$a_fail" -gt 0 ]; then
    fact flaky PASS "inconclusive: A was itself unstable in $a_fail of $ROUNDS rounds, so this run says nothing about B"
  elif [ "$b_fail" -eq 0 ]; then
    fact flaky PASS "no: B passed in all $ROUNDS rounds and A in all $ROUNDS rounds, so naming the update tests beside others is not flaky here"
  else
    fact flaky PASS "yes: B failed in $b_fail of $ROUNDS rounds and A in none, so naming the update tests beside others IS flaky (D3833's fear holds)"
  fi
}

REPO_DIR=${CHECK1023_REPO_DIR:-.}
PACKAGE=${CHECK1023_PACKAGE:-./internal/cli}
ROUNDS=${CHECK1023_ROUNDS:-20}
OTHERS=${CHECK1023_OTHERS:-all}
DRY_RUN=${CHECK1023_DRY_RUN:-}
KEEP_SCRATCH=${CHECK1023_KEEP_SCRATCH:-}
GO_TIMEOUT=${CHECK1023_GO_TIMEOUT:-90m}
UPDATE_TESTS=""
ALL_TESTS=""
SELECTION=""
RUN_STATUS=0
RUN_SECONDS=0

while [ $# -gt 0 ]; do
  case "$1" in
  --repo-dir) [ $# -ge 2 ] || die "--repo-dir needs a path"; REPO_DIR=$2; shift 2 ;;
  --repo-dir=*) REPO_DIR=${1#--repo-dir=}; shift ;;
  --package) [ $# -ge 2 ] || die "--package needs a package path"; PACKAGE=$2; shift 2 ;;
  --package=*) PACKAGE=${1#--package=}; shift ;;
  --rounds) [ $# -ge 2 ] || die "--rounds needs a count"; ROUNDS=$2; shift 2 ;;
  --rounds=*) ROUNDS=${1#--rounds=}; shift ;;
  --others) [ $# -ge 2 ] || die "--others needs a count or 'all'"; OTHERS=$2; shift 2 ;;
  --others=*) OTHERS=${1#--others=}; shift ;;
  --dry-run) DRY_RUN=1; shift ;;
  --help | -h)
    printf 'usage: %s [--repo-dir <path>] [--package ./internal/cli] [--rounds 20] [--others <all|N>] [--dry-run]\n' "$PROG" >&2
    printf 'Check 1023: is internal/cli flaky when its update tests are named beside the rest (U1)?\n' >&2
    exit 0 ;;
  *) die "usage: $PROG [--repo-dir <path>] [--package ./internal/cli] [--rounds 20] [--others <all|N>] [--dry-run]" ;;
  esac
done
case "$ROUNDS" in '' | *[!0-9]*) die "--rounds $ROUNDS is not a whole number" ;; esac
[ "$ROUNDS" -ge 1 ] || die "--rounds $ROUNDS runs nothing"
case "$OTHERS" in
all) ;;
'' | *[!0-9]*) die "--others $OTHERS is not 'all' or a whole number" ;;
esac
[ "$OTHERS" = all ] || [ "$OTHERS" -ge 1 ] || die "--others 0 names no other test, so B would be the control A"

trap finish EXIT
trap on_signal INT TERM HUP
trap on_error ERR
main "$@"
