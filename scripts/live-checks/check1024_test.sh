#!/usr/bin/env bash
# Tests for scripts/live-checks/check1024.sh, with a fake `go` and `gh` on PATH:
# NOTHING here compiles this repository, reaches a cloud or uses the network. A
# real git makes the fixture checkout (the check's own `git log` and `git
# rev-parse` are real), the fake `go` answers `go version` and the one
# `go run ./scripts/test-miss-report --replay …` the check makes -- echoing the
# replay file back the way the program prints it, so a case says which failures
# the check fed the report and which misses it read back -- and the fake `gh`
# answers the run list and the download, so a case can drive the fetch path too.
#
# Usage: bash scripts/live-checks/check1024_test.sh
set -euo pipefail

here=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
script=$here/check1024.sh
work=$(mktemp -d)
kept=()
cleanup_all() {
  local d
  for d in ${kept[@]+"${kept[@]}"}; do rm -rf "$d" 2>/dev/null || true; done
  if [ -n "${CHECK1024_TEST_KEEP:-}" ]; then echo "kept: $work" >&2; else rm -rf "$work"; fi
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
# A checkout of this repository on `main` with three commits, so the last two
# have a parent to measure their change from.
seed_repo() { # dir [module]
  local dir=$1 module=${2:-github.com/dimipaun/fugaro}
  mkdir -p "$dir/app"
  printf 'module %s\n\ngo 1.24\n' "$module" >"$dir/go.mod"
  git -C "$dir" init -q -b main
  git -C "$dir" config user.email test@example.com
  git -C "$dir" config user.name test
  git -C "$dir" config commit.gpgsign false
  local i
  for i in 1 2 3; do
    printf 'package app\n\n// %s\n' "$i" >"$dir/app/doctor.go"
    git -C "$dir" add -A
    git -C "$dir" commit -qm "commit $i"
  done
}
head_of() { git -C "$1" rev-parse HEAD; }
parent_of() { git -C "$1" rev-parse HEAD^; }
grandparent_of() { git -C "$1" rev-parse HEAD^^; }

# --------------------------------------------------------------------- fake go
write_fake_go() { # dir
  mkdir -p "$1/bin"
  cat >"$1/bin/go" <<'GO_EOF'
#!/usr/bin/env bash
# A stand-in for `go`, for scripts/live-checks/check1024.sh's test only.
set -euo pipefail
printf 'go %s\n' "$*" >>"${FAKE_LOG_DIR:-/dev/null}/go.calls"
mode=${FAKE_GO_MODE:-ok}
if [ "${1:-}" = version ]; then echo "go version go1.24.0 test/test"; exit 0; fi
[ "${1:-}" = run ] || { echo "go: only run and version are faked here" >&2; exit 1; }
prev=""; replay=""
for a in "$@"; do
  [ "$prev" = --replay ] && replay=$a
  prev=$a
done
if [ -n "${FAKE_LOG_DIR:-}" ] && [ -n "$replay" ] && [ -f "$replay" ]; then cp "$replay" "$FAKE_LOG_DIR/replay.seen"; fi
case "$mode" in
fail) echo "test-miss-report: the replay failed" >&2; exit 1 ;;
noop) exit 0 ;;
esac
# The real program prints "<head> <pkg> <Test>" per miss; echo the replay back
# the same way, dropping the base field.
[ -n "$replay" ] && [ -f "$replay" ] || exit 0
awk -F'\t' 'NF>=4 { print $2" "$3" "$4 }' "$replay"
GO_EOF
  chmod +x "$1/bin/go"
}

# --------------------------------------------------------------------- fake gh
write_fake_gh() { # dir
  mkdir -p "$1/bin"
  cat >"$1/bin/gh" <<'GH_EOF'
#!/usr/bin/env bash
# A stand-in for `gh`, for scripts/live-checks/check1024.sh's test only.
set -euo pipefail
printf 'gh %s\n' "$*" >>"${FAKE_LOG_DIR:-/dev/null}/gh.calls"
if [ "${1:-}" = run ] && [ "${2:-}" = list ]; then
  if [ "${FAKE_GH_MODE:-}" = fail-list ]; then
    echo "gh: the runs could not be read" >&2
    exit 1
  fi
  # One run: id, head sha, conclusion, event, run-name -- the fields the check's
  # -q asks for, tab-separated. A run with a failure is red, one without green.
  conc=${FAKE_GH_CONCLUSION:-}
  if [ -z "$conc" ]; then
    if [ -n "${FAKE_GH_FAILURE:-}" ]; then conc=failure; else conc=success; fi
  fi
  printf '%s\t%s\t%s\t%s\t%s\n' \
    "${FAKE_GH_ID:-12345}" "${FAKE_GH_SHA:?FAKE_GH_SHA must be set}" \
    "$conc" "${FAKE_GH_EVENT:-schedule}" "${FAKE_GH_TITLE:-ci (full)}"
  exit 0
fi
if [ "${1:-}" = run ] && [ "${2:-}" = download ]; then
  dir=""
  shift 2
  while [ $# -gt 0 ]; do [ "$1" = -D ] && dir=$2; shift; done
  [ -n "$dir" ] || exit 0
  mkdir -p "$dir/test-failed-cli"
  printf '%s\n' "${FAKE_GH_FAILURE:-}" >"$dir/test-failed-cli/out.tsv"
  exit 0
fi
echo "gh: only run list and run download are faked here" >&2
exit 1
GH_EOF
  chmod +x "$1/bin/gh"
}

# ------------------------------------------------------------------- harness
status=0
out=""
err=""
scratch=""
run_args=()
run_env=()
xtrace_runner=no

run1024() { # dir mode
  local dir=$1 mode=$2
  mkdir -p "$dir/state" "$dir/logs" "$dir/home" "$dir/tmp"
  : >"$dir/logs/go.calls"
  : >"$dir/logs/gh.calls"
  if [ ${#run_args[@]} -eq 0 ]; then run_args=(--repo-dir "$dir/repo" --failed-dir "$dir/failed"); fi
  local -a runner=(bash)
  if [ "$xtrace_runner" = yes ]; then runner=(bash -x); fi
  status=0
  env -i PATH="$dir/bin:$PATH" HOME="$dir/home" TMPDIR="$dir/tmp" \
    FAKE_LOG_DIR="$dir/logs" FAKE_GO_MODE="$mode" \
    ${run_env[@]+"${run_env[@]}"} \
    "${runner[@]}" "$script" ${run_args[@]+"${run_args[@]}"} >"$dir/out" 2>"$dir/err" || status=$?
  out=$(cat "$dir/out")
  err=$(cat "$dir/err")
  scratch=$(sed -n 's/^.*scratch directory: \([^ ]*\).*/\1/p' "$dir/err" | head -n 1)
  run_args=()
  run_env=()
  xtrace_runner=no
}

prepare() { # dir [module]
  mkdir -p "$1"
  write_fake_go "$1"
  write_fake_gh "$1"
  seed_repo "$1/repo" "${2:-github.com/dimipaun/fugaro}"
  mkdir -p "$1/failed"
}

# one_failure DIR SHA writes a failed run's artifact for SHA under DIR.
one_failure() { # dir sha line
  mkdir -p "$1/$2/test-failed-cli"
  printf '%s\n' "$3" >"$1/$2/test-failed-cli/out.tsv"
}

# green_run DIR SHA records a full run at SHA that failed no test.
green_run() { # dir sha
  mkdir -p "$1/$2/test-failed-cli"
  : >"$1/$2/test-failed-cli/out.tsv"
}

# --------------------------------------------------------------- the tests
test_dry_run() {
  local dir=$work/dry
  prepare "$dir"
  run_env=(CHECK1024_DRY_RUN=1)
  run1024 "$dir" ok
  expect_status "$status" 0 "dry run: the verdict"
  expect_contains "$out" "CHECK 1024 RESULT" "dry run: the block"
  expect_contains "$err" "go run ./scripts/test-miss-report --replay" "dry run: the plan names the invocation"
  expect_contains "$out" "FACT dry-run: PASS" "dry run: the row"
  expect_contains "$out" "FACT miss: FAIL — not reached" "dry run: the answer is not reached"
  if [ -s "$dir/logs/go.calls" ]; then fail "dry run: go was called"; fi
  expect_clean_scratch "dry run"
}

# A recorded failure inside the selection: the check builds the replay from the
# commit's change and the failure its full run recorded, feeds it to the program,
# and lists what the program printed. The failing run is the only run in the
# window, so its base falls back to the commit's own parent.
test_a_recorded_failure_is_replayed() {
  local dir=$work/miss head base
  prepare "$dir"
  head=$(head_of "$dir/repo")
  base=$(parent_of "$dir/repo")
  one_failure "$dir/failed" "$head" "github.com/dimipaun/fugaro/app	TestThing"
  run1024 "$dir" ok
  expect_status "$status" 0 "replay: the verdict"
  expect_contains "$out" "FACT commits: PASS — 3 commits of main read; 1 carry a recorded full run with failures" "replay: the commit rows"
  expect_contains "$out" "FACT results: PASS — 1 recorded failure(s)" "replay: the failure count"
  expect_contains "$out" "FACT miss1: PASS — $head github.com/dimipaun/fugaro/app TestThing" "replay: the miss is listed with its commit"
  expect_contains "$out" "FACT miss: PASS — yes: 1 recorded failure(s) fell outside the selection" "replay: the answer"
  expect_contains "$(cat "$dir/logs/replay.seen")" "$base	$head	github.com/dimipaun/fugaro/app	TestThing" "replay: no earlier run, so the base falls back to the commit's parent"
  expect_clean_scratch "replay"
}

# The change since the last green full run (D3835): a failure recorded at a
# commit whose full run landed after the commit that broke the test is measured
# from the head of the previous green run in the window, not from the failing
# commit's own parent. A full run is nightly or dispatched, so the commit that
# broke a test usually has no run of its own; measuring the middle commit's
# change from the last green run reaches it, and the real program then finds the
# failure inside the selection rather than listing it. The fake go cannot judge
# the selection, so the case pins the base the check feeds the program.
test_a_failure_is_measured_from_the_last_green_run() {
  local dir=$work/lastgreen c1 c2 c3
  prepare "$dir"
  c3=$(head_of "$dir/repo")
  c2=$(parent_of "$dir/repo")
  c1=$(grandparent_of "$dir/repo")
  green_run "$dir/failed" "$c1"
  one_failure "$dir/failed" "$c3" "github.com/dimipaun/fugaro/app	TestThing"
  run1024 "$dir" ok
  expect_status "$status" 0 "last green: the verdict"
  expect_contains "$out" "FACT commits: PASS — 3 commits of main read; 1 carry a recorded full run with failures" "last green: the commit rows"
  expect_contains "$out" "FACT results: PASS — 1 recorded failure(s)" "last green: the failure count"
  expect_contains "$(cat "$dir/logs/replay.seen")" "$c1	$c3	github.com/dimipaun/fugaro/app	TestThing" "last green: the change is measured from the previous green run"
  expect_absent "$(cat "$dir/logs/replay.seen")" "$c2	$c3" "last green: not from the failing commit's own parent"
  expect_clean_scratch "last green"
}

# No commit in the window recorded a failure: nothing to replay, and the answer
# is a clean no rather than an error.
test_no_recorded_failure_is_a_clean_no() {
  local dir=$work/clean
  prepare "$dir"
  run1024 "$dir" ok
  expect_status "$status" 0 "clean: the verdict"
  expect_contains "$out" "FACT results: PASS — 0 recorded failure(s)" "clean: no failures"
  expect_contains "$out" "FACT miss: PASS — no: no commit recorded a failure" "clean: the answer"
  expect_absent "$out" "FACT miss1:" "clean: nothing is listed"
  expect_clean_scratch "clean"
}

# The program fails: the check could not measure, and it says so.
test_the_report_failing_stops() {
  local dir=$work/red head
  prepare "$dir"
  head=$(head_of "$dir/repo")
  one_failure "$dir/failed" "$head" "github.com/dimipaun/fugaro/app	TestThing"
  run1024 "$dir" fail
  expect_status "$status" 2 "report red: the verdict"
  expect_contains "$err" "the miss report failed" "report red: why"
  expect_clean_scratch "report red"
}

# With no --failed-dir the check asks gh for the runs and downloads each one's
# failures: the fetch path.
test_gh_fetches_the_failures() {
  local dir=$work/gh head
  prepare "$dir"
  head=$(head_of "$dir/repo")
  run_args=(--repo-dir "$dir/repo")
  run_env=(FAKE_GH_SHA="$head" FAKE_GH_FAILURE="github.com/dimipaun/fugaro/app	TestFetched")
  run1024 "$dir" ok
  expect_status "$status" 0 "gh: the verdict"
  expect_contains "$(cat "$dir/logs/gh.calls")" "--workflow ci.yml" "gh: the run list is scoped to ci.yml"
  expect_contains "$(cat "$dir/logs/gh.calls")" "run download 12345" "gh: the run was downloaded"
  expect_contains "$out" "FACT miss1: PASS — $head github.com/dimipaun/fugaro/app TestFetched" "gh: the fetched failure is replayed"
  expect_clean_scratch "gh"
}

# gh cannot read the runs: the check could not measure, and it says so once --
# the fetch runs in the check's own shell, so no ERR trap adds a second, wrong
# reason to the block.
test_gh_list_failing_stops() {
  local dir=$work/ghfail
  prepare "$dir"
  run_args=(--repo-dir "$dir/repo")
  run_env=(FAKE_GH_MODE=fail-list)
  run1024 "$dir" ok
  expect_status "$status" 2 "gh list red: the verdict"
  expect_contains "$err" "gh run list could not read the runs" "gh list red: why"
  expect_absent "$err" "internal error" "gh list red: no second, wrong reason"
  expect_clean_scratch "gh list red"
}

test_a_dir_that_is_not_this_repository_stops() {
  local dir=$work/notrepo
  prepare "$dir" example
  run1024 "$dir" ok
  expect_status "$status" 2 "not this repo: the verdict"
  expect_contains "$err" "not github.com/dimipaun/fugaro" "not this repo: the refusal"
}

test_a_dir_with_no_go_mod_stops() {
  local dir=$work/nomod
  prepare "$dir"
  rm -f "$dir/repo/go.mod"
  run1024 "$dir" ok
  expect_status "$status" 2 "no go.mod: the verdict"
  expect_contains "$err" "no go.mod" "no go.mod: the refusal"
}

test_a_branch_that_does_not_exist_stops() {
  local dir=$work/nobranch
  prepare "$dir"
  run_args=(--repo-dir "$dir/repo" --failed-dir "$dir/failed" --branch nope)
  run1024 "$dir" ok
  expect_status "$status" 2 "no branch: the verdict"
  expect_contains "$err" "has no branch or ref 'nope'" "no branch: the refusal"
}

test_a_failed_dir_that_is_not_a_directory_stops() {
  local dir=$work/nofaildir
  prepare "$dir"
  run_args=(--repo-dir "$dir/repo" --failed-dir "$dir/missing")
  run1024 "$dir" ok
  expect_status "$status" 2 "no failed dir: the verdict"
  expect_contains "$err" "--failed-dir" "no failed dir: the refusal names the flag"
}

test_the_agent_marker_is_refused() {
  local dir=$work/agent
  prepare "$dir"
  run_env=(CLAUDECODE=1)
  run1024 "$dir" ok
  expect_status "$status" 2 "agent: the verdict"
  expect_contains "$out" "FACT agent: FAIL" "agent: the row"
  expect_contains "$err" "coding agent's session" "agent: the reason"
  if [ -s "$dir/logs/go.calls" ]; then fail "agent: go was called"; fi
}

test_xtrace_is_refused() {
  local dir=$work/xtrace
  prepare "$dir"
  xtrace_runner=yes
  run1024 "$dir" ok
  expect_status "$status" 2 "xtrace: the verdict"
  expect_contains "$out" "FACT xtrace: FAIL" "xtrace: the row"
  expect_contains "$err" "tracing" "xtrace: the reason"
  if [ -s "$dir/logs/go.calls" ]; then fail "xtrace: go was called"; fi
}

test_keep_scratch_keeps_the_directory() {
  local dir=$work/keep
  prepare "$dir"
  run_env=(CHECK1024_KEEP_SCRATCH=1)
  run1024 "$dir" ok
  expect_status "$status" 0 "keep scratch: the verdict"
  expect_contains "$out" "FACT scratch-removed: PASS" "keep scratch: the row"
  expect_contains "$out" "kept on request" "keep scratch: it says it was kept"
  if [ ! -d "$scratch" ]; then fail "keep scratch: the directory was removed anyway"; fi
  rm -rf "$scratch"
}

test_nothing_secret_shaped_reaches_the_block() {
  local dir=$work/plain
  prepare "$dir"
  run1024 "$dir" ok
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
t test_a_recorded_failure_is_replayed
t test_a_failure_is_measured_from_the_last_green_run
t test_no_recorded_failure_is_a_clean_no
t test_the_report_failing_stops
t test_gh_fetches_the_failures
t test_gh_list_failing_stops
t test_a_dir_that_is_not_this_repository_stops
t test_a_dir_with_no_go_mod_stops
t test_a_branch_that_does_not_exist_stops
t test_a_failed_dir_that_is_not_a_directory_stops
t test_the_agent_marker_is_refused
t test_xtrace_is_refused
t test_keep_scratch_keeps_the_directory
t test_nothing_secret_shaped_reaches_the_block

if [ "$failures" -ne 0 ]; then
  echo "check1024_test.sh: $failures failure(s)" >&2
  exit 1
fi
echo "check1024_test.sh: ok"
