#!/usr/bin/env bash
# Tests for scripts/live-checks/check1023.sh, with a fake `go` on PATH: NOTHING
# here compiles this repository, reaches a cloud or uses the network. The fake
# `go` answers `go version`, the two `go test -list` reads the check makes (the
# package's ^TestU tests and all of them) out of the case's own files, and each
# of the check's real `go test -run` invocations, which it counts and can be told
# to fail, or to refuse to start at all the way the shell does for a single
# argument past the system's limit -- so a case says what the check made of a
# control that held, a by-name selection that flaked, a control that was itself
# unstable, and a selection too long to hand to `go`.
#
# Usage: bash scripts/live-checks/check1023_test.sh
set -euo pipefail

here=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
script=$here/check1023.sh
work=$(mktemp -d)
kept=()
cleanup_all() {
  local d
  for d in ${kept[@]+"${kept[@]}"}; do rm -rf "$d" 2>/dev/null || true; done
  if [ -n "${CHECK1023_TEST_KEEP:-}" ]; then echo "kept: $work" >&2; else rm -rf "$work"; fi
}
trap cleanup_all EXIT

failures=0
fail() {
  echo "FAIL: $*" >&2
  failures=$((failures + 1))
}
expect_contains() { # haystack needle what
  case "$1" in
  *"$2"*) ;;
  *) fail "$3: expected to contain '$2'; got: $(printf '%s' "$1" | head -c 800)" ;;
  esac
}
expect_absent() {
  case "$1" in
  *"$2"*) fail "$3: found '$2' where it must never appear" ;;
  esac
}
expect_status() { # status want what
  [ "$1" = "$2" ] || fail "$3: expected exit $2, got $1"
}
expect_clean_scratch() { # what
  if [ -d "$scratch" ]; then fail "$1: the scratch directory survived"; fi
}

# ---------------------------------------------------------------- the fixture
# The package's own tests, as `go test -list` would name them: two ^TestU ones
# and four others, so B's expression is the two update tests beside four names.
SELECTION_WANT='^TestUpdateInstall$|^TestUpdateMigrate$|^TestDoctor$|^TestList$|^TestRun$|^TestShow$'
SELECTION_TWO='^TestUpdateInstall$|^TestUpdateMigrate$|^TestDoctor$|^TestList$'

write_state() { # dir name body
  mkdir -p "$1/state"
  printf '%s' "$3" >"$1/state/$2"
}

seed_checkout() { # dir [module]
  mkdir -p "$1/internal/cli" "$1/state"
  printf 'module %s\n\ngo 1.24\n' "${2:-github.com/dimipaun/fugaro}" >"$1/go.mod"
  write_state "$1" update.txt 'TestUpdateInstall
TestUpdateMigrate
'
  write_state "$1" all.txt 'TestUpdateInstall
TestUpdateMigrate
TestDoctor
TestList
TestRun
TestShow
'
}

# --------------------------------------------------------------------- fake go
write_fake_go() { # dir
  mkdir -p "$1/bin"
  cat >"$1/bin/go" <<'GO_EOF'
#!/usr/bin/env bash
# A stand-in for `go`, for scripts/live-checks/check1023.sh's test only.
set -euo pipefail
printf 'go %s\n' "$*" >>"$FAKE_LOG_DIR/go.calls"
mode=${FAKE_GO_MODE:-ok}
if [ "${1:-}" = version ]; then echo "go version go1.24.0 test/test"; exit 0; fi
[ "${1:-}" = test ] || { echo "go: only test and version are faked here" >&2; exit 1; }
prev=""; list=""; run=""
for a in "$@"; do
  [ "$prev" = -list ] && list=$a
  [ "$prev" = -run ] && run=$a
  prev=$a
done
if [ -n "$list" ]; then
  case "$list" in
  '^TestU') cat "$FAKE_STATE/update.txt" ;;
  *) cat "$FAKE_STATE/all.txt" ;;
  esac
  echo "ok  github.com/dimipaun/fugaro/internal/cli  0.001s"
  exit 0
fi
# The system refuses an exec whose single argument is past MAX_ARG_STRLEN before
# `go` runs at all, and the shell reports that as exit 126. FAKE_GO_ARG_LIMIT
# stands in for that limit, far below the real one, so a case needs no ~380 KB
# argument to reach it.
limit=${FAKE_GO_ARG_LIMIT:-0}
if [ "$limit" -gt 0 ] && [ -n "$run" ] && [ "${#run}" -gt "$limit" ]; then
  echo "bash: go: Argument list too long" >&2
  exit 126
fi
# A real run: count it by kind, so a mode can fail one of them.
count() { local f="$FAKE_STATE/$1" n=0; [ -f "$f" ] && n=$(cat "$f"); n=$((n + 1)); printf '%s' "$n" >"$f"; printf '%s' "$n"; }
if [ "$run" = '^TestU' ]; then n=$(count na); kind=a; else n=$(count nb); kind=b; fi
fail_now=no
case "$mode" in
b-flaky) [ "$kind" = b ] && [ "$n" -eq 2 ] && fail_now=yes ;;
both-red) [ "$kind" = a ] && [ "$n" -eq 1 ] && fail_now=yes ;;
esac
if [ "$fail_now" = yes ]; then
  echo "--- FAIL: a test in the $kind selection failed"
  exit 1
fi
echo "ok  github.com/dimipaun/fugaro/internal/cli  0.001s"
GO_EOF
  chmod +x "$1/bin/go"
}

# ------------------------------------------------------------------- harness
status=0
out=""
err=""
scratch=""
run_args=()
run_env=()
xtrace_runner=no

run1023() { # dir mode
  local dir=$1 mode=$2
  mkdir -p "$dir/state" "$dir/logs" "$dir/home" "$dir/tmp"
  : >"$dir/logs/go.calls"
  if [ ${#run_args[@]} -eq 0 ]; then run_args=(--repo-dir "$dir" --rounds 2); fi
  local -a runner=(bash)
  if [ "$xtrace_runner" = yes ]; then runner=(bash -x); fi
  status=0
  env -i PATH="$dir/bin:$PATH" HOME="$dir/home" TMPDIR="$dir/tmp" \
    FAKE_LOG_DIR="$dir/logs" FAKE_STATE="$dir/state" FAKE_GO_MODE="$mode" \
    ${run_env[@]+"${run_env[@]}"} \
    "${runner[@]}" "$script" ${run_args[@]+"${run_args[@]}"} >"$dir/out" 2>"$dir/err" || status=$?
  out=$(cat "$dir/out")
  err=$(cat "$dir/err")
  scratch=$(sed -n 's/^.*scratch directory: \([^ ]*\).*/\1/p' "$dir/err" | head -n 1)
  run_args=()
  run_env=()
  xtrace_runner=no
}

prepare() { # dir
  mkdir -p "$1"
  write_fake_go "$1"
  seed_checkout "$1"
}

# --------------------------------------------------------------- the tests
test_dry_run() {
  local dir=$work/dry
  prepare "$dir"
  run_env=(CHECK1023_DRY_RUN=1)
  run1023 "$dir" ok
  expect_status "$status" 0 "dry run: the verdict"
  expect_contains "$out" "CHECK 1023 RESULT" "dry run: the block"
  expect_contains "$err" "go test -count=1" "dry run: the plan names the invocation"
  expect_contains "$out" "FACT dry-run: PASS" "dry run: the row"
  expect_contains "$out" "FACT flaky: FAIL — not reached" "dry run: the answer is not reached"
  if [ -s "$dir/logs/go.calls" ]; then fail "dry run: go was called"; fi
  expect_clean_scratch "dry run"
}

# The control held and B held too: the answer is `no`, and the check still ends 0
# -- it measures, it does not judge.
test_no_flakiness() {
  local dir=$work/ok
  prepare "$dir"
  run1023 "$dir" ok
  expect_status "$status" 0 "no flakiness: the verdict"
  expect_contains "$out" "FACT update-tests: PASS" "no flakiness: the update tests were read"
  expect_contains "$out" "TestUpdateInstall" "no flakiness: the update test is named"
  expect_contains "$out" "FACT selection: PASS — B: -run '$SELECTION_WANT'" "no flakiness: B's expression is built from the package's own tests"
  expect_contains "$out" "FACT others: PASS — B names the package's every other top-level test beside the update ones" "no flakiness: the default body is the whole package beside the update tests"
  expect_contains "$out" "FACT a: PASS" "no flakiness: the control held"
  expect_contains "$out" "FACT b: PASS" "no flakiness: B held"
  expect_contains "$out" "FACT flaky: PASS — no:" "no flakiness: the answer"
  expect_contains "$out" "FACT round1: PASS" "no flakiness: a round is recorded"
  expect_absent "$out" "FAIL" "no flakiness: no row failed"
  expect_contains "$(cat "$dir/logs/go.calls")" "-run ^TestU ./internal/cli" "no flakiness: A ran"
  expect_contains "$(cat "$dir/logs/go.calls")" "-run $SELECTION_WANT ./internal/cli" "no flakiness: B ran"
  expect_clean_scratch "no flakiness"
}

# --others N narrows B's body to the first N of the package's other tests, for a
# run that wants to place the flake; the default is the whole body.
test_others_narrows_the_body() {
  local dir=$work/others
  prepare "$dir"
  run_args=(--repo-dir "$dir" --rounds 2 --others 2)
  run1023 "$dir" ok
  expect_status "$status" 0 "others 2: the verdict"
  expect_contains "$out" "FACT selection: PASS — B: -run '$SELECTION_TWO'" "others 2: only the first two other tests are named"
  expect_absent "$out" "TestRun" "others 2: the third other test is left out"
  expect_contains "$out" "FACT others: PASS — B names the package's first 2 other top-level tests beside the update ones" "others 2: the row says what it did"
}

# --others 0 would name no other test at all, so B would be the update tests
# alone -- the control A -- and `flaky` would compare the selection with itself.
# It is refused rather than measured.
test_others_zero_is_refused() {
  local dir=$work/others0
  prepare "$dir"
  run_args=(--repo-dir "$dir" --rounds 2 --others 0)
  run1023 "$dir" ok
  expect_status "$status" 2 "others 0: the verdict"
  expect_contains "$err" "would be the control A" "others 0: the refusal names why"
  if [ -s "$dir/logs/go.calls" ]; then fail "others 0: go was called"; fi
}

# B's -run expression is ONE argument, and the whole body of a large package is
# past what an exec may carry: Linux answers "Argument list too long" and `go`
# never starts (exit 126). Reading that as a test failure would print `flaky: yes`
# -- D3833's fear "holding" -- from a selection that never ran, so the round is
# unmeasured and the check ends 2.
test_a_selection_too_long_to_pass_is_unmeasured() {
  local dir=$work/toolong i
  prepare "$dir"
  : >"$dir/state/all.txt"
  for i in $(seq 1 3000); do printf 'TestOther%s\n' "$i" >>"$dir/state/all.txt"; done
  run_env=(FAKE_GO_ARG_LIMIT=1024)
  run1023 "$dir" ok
  expect_status "$status" 2 "too long: the verdict"
  expect_contains "$err" "past the system's argument limit" "too long: why"
  expect_absent "$out" "FACT flaky: PASS — yes:" "too long: not a false yes"
  expect_absent "$out" "D3833's fear holds" "too long: the fear is not declared to hold"
  expect_clean_scratch "too long"
}

# The default body of a big package is capped under the exec limit, so the check
# measures instead of stopping: 10000 names (~190 KB) against a 128 KiB limit.
test_the_default_body_is_capped_under_the_limit() {
  local dir=$work/capped i
  prepare "$dir"
  : >"$dir/state/all.txt"
  for i in $(seq 1 10000); do printf 'TestOther%s\n' "$i" >>"$dir/state/all.txt"; done
  run_env=(FAKE_GO_ARG_LIMIT=131072)
  run1023 "$dir" ok
  expect_status "$status" 0 "capped: the verdict"
  expect_contains "$out" "(the argument limit caps it)" "capped: the row says so"
  expect_clean_scratch "capped"
}

# B flaked and the control did not: that is D3833's fear holding, and it is
# recorded as the answer rather than failing the check.
test_b_flakes() {
  local dir=$work/bflaky
  prepare "$dir"
  run1023 "$dir" b-flaky
  expect_status "$status" 0 "b flaky: the verdict"
  expect_contains "$out" "FACT a: PASS" "b flaky: the control held"
  expect_contains "$out" "FACT b: PASS" "b flaky: B's tally is recorded"
  expect_contains "$out" "failed in 1 of 2 rounds" "b flaky: how often"
  expect_contains "$out" "FACT flaky: PASS — yes:" "b flaky: the answer"
  expect_absent "$out" "FACT flaky: PASS — no:" "b flaky: not a clean bill"
}

# The control itself was unstable: nothing can be attributed to B, the control's
# row FAILs and the verdict is inconclusive.
test_the_control_was_unstable() {
  local dir=$work/bothred
  prepare "$dir"
  run1023 "$dir" both-red
  expect_status "$status" 1 "both red: the verdict"
  expect_contains "$out" "FACT a: FAIL" "both red: the control's row"
  expect_contains "$out" "cannot be attributed" "both red: why"
  expect_contains "$out" "FACT flaky: PASS — inconclusive" "both red: the answer"
}

# No ^TestU test at all is nothing to measure.
test_no_update_tests_stops() {
  local dir=$work/noupdates
  prepare "$dir"
  write_state "$dir" update.txt ''
  run1023 "$dir" ok
  expect_status "$status" 2 "no updates: the verdict"
  expect_contains "$err" "names no ^TestU test" "no updates: the stop names it"
}

test_a_dir_that_is_not_this_repository_stops() {
  local dir=$work/notrepo
  prepare "$dir"
  printf 'module example\n\ngo 1.24\n' >"$dir/go.mod"
  run1023 "$dir" ok
  expect_status "$status" 2 "not this repo: the verdict"
  expect_contains "$err" "not github.com/dimipaun/fugaro" "not this repo: the refusal"
}

test_a_dir_with_no_go_mod_stops() {
  local dir=$work/nomod
  prepare "$dir"
  rm -f "$dir/go.mod"
  run1023 "$dir" ok
  expect_status "$status" 2 "no go.mod: the verdict"
  expect_contains "$err" "no go.mod" "no go.mod: the refusal"
}

test_the_agent_marker_is_refused() {
  local dir=$work/agent
  prepare "$dir"
  run_env=(CLAUDECODE=1)
  run1023 "$dir" ok
  expect_status "$status" 2 "agent: the verdict"
  expect_contains "$out" "FACT agent: FAIL" "agent: the row"
  expect_contains "$err" "coding agent's session" "agent: the reason"
  if [ -s "$dir/logs/go.calls" ]; then fail "agent: go was called"; fi
}

test_xtrace_is_refused() {
  local dir=$work/xtrace
  prepare "$dir"
  xtrace_runner=yes
  run1023 "$dir" ok
  expect_status "$status" 2 "xtrace: the verdict"
  expect_contains "$out" "FACT xtrace: FAIL" "xtrace: the row"
  expect_contains "$err" "tracing" "xtrace: the reason"
  if [ -s "$dir/logs/go.calls" ]; then fail "xtrace: go was called"; fi
}

test_keep_scratch_keeps_the_directory() {
  local dir=$work/keep
  prepare "$dir"
  run_env=(CHECK1023_KEEP_SCRATCH=1)
  run1023 "$dir" ok
  expect_status "$status" 0 "keep scratch: the verdict"
  expect_contains "$out" "FACT scratch-removed: PASS" "keep scratch: the row"
  expect_contains "$out" "kept on request" "keep scratch: it says it was kept"
  if [ ! -d "$scratch" ]; then fail "keep scratch: the directory was removed anyway"; fi
  rm -rf "$scratch"
}

test_nothing_secret_shaped_reaches_the_block() {
  local dir=$work/plain
  prepare "$dir"
  run1023 "$dir" ok
  expect_absent "$out" "Authorization" "block: no authorization header"
  expect_absent "$out" "access_token" "block: no token"
  expect_absent "$out" "Bearer" "block: no bearer value"
  expect_contains "$out" "RESULT END (exit" "block: it closed"
}

# Sharding, so a Go test could run these side by side: CHECK_TEST_SHARD="i/n"
# runs every n-th test starting at i, CHECK_TEST_ONLY=name runs that one test
# alone. Neither set: all run.
test_index=0
t() {
  local i=$test_index
  test_index=$((test_index + 1))
  if [ -n "${CHECK_TEST_ONLY:-}" ]; then
    [ "$1" = "$CHECK_TEST_ONLY" ] || return 0
  elif [ -n "${CHECK_TEST_SHARD:-}" ]; then
    [ $((i % ${CHECK_TEST_SHARD#*/})) -eq "${CHECK_TEST_SHARD%/*}" ] || return 0
  fi
  "$1"
}

t test_dry_run
t test_no_flakiness
t test_others_narrows_the_body
t test_others_zero_is_refused
t test_the_default_body_is_capped_under_the_limit
t test_a_selection_too_long_to_pass_is_unmeasured
t test_b_flakes
t test_the_control_was_unstable
t test_no_update_tests_stops
t test_a_dir_that_is_not_this_repository_stops
t test_a_dir_with_no_go_mod_stops
t test_the_agent_marker_is_refused
t test_xtrace_is_refused
t test_keep_scratch_keeps_the_directory
t test_nothing_secret_shaped_reaches_the_block

if [ "$failures" -ne 0 ]; then
  echo "check1023_test.sh: $failures failure(s)" >&2
  exit 1
fi
echo "check1023_test.sh: ok"
