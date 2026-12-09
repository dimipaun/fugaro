#!/usr/bin/env bash
# Tests for scripts/live-checks/check1022.sh, with a fake `fugaro`, a fake `go`
# and a fake `gh` on PATH: NOTHING here reaches a cloud, a project or the
# network. The fake fugaro answers the four reads the check makes — `doctor
# --json` for the installation's project, `runs ls --json` for the window,
# `diagnose --json` for a run's verify records and `logs` for the S2 fallback
# line — out of the case's own files, the fake `go` answers `go test -list` with
# the whole-package test names the case wrote, and the fake `gh` answers the CI
# run list of a base branch. Each logs every call, so a case can assert what the
# check read: which installation, which window and which run.
#
# Usage: bash scripts/live-checks/check1022_test.sh
set -euo pipefail

here=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
script=$here/check1022.sh
work=$(mktemp -d)
kept=()
cleanup_all() {
  local d
  for d in ${kept[@]+"${kept[@]}"}; do rm -rf "$d" 2>/dev/null || true; done
  if [ -n "${CHECK1022_TEST_KEEP:-}" ]; then echo "kept: $work" >&2; else rm -rf "$work"; fi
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
RUN_A=github-acme-app/aaaa1111
RUN_B=github-acme-app/bbbb2222
RUN_C=github-acme-app/cccc3333
SCOPE_A="-run ^TestDoctor on ./internal/cli"
safe() { printf '%s' "${1//\//_}"; }

write_state() { # dir name body
  mkdir -p "$1/state"
  printf '%s' "$3" >"$1/state/$2"
}

scoped_doc() { # ref tests passed
  printf '{"project":"fugaro","row":{"run":"%s"},"verify":[{"n":1,"kind":"test","head_sha":"deadbeef","passed":%s,"tests":%s,"scope_filter":"%s"}]}\n' \
    "$1" "$3" "$2" "$SCOPE_A"
}
unscoped_doc() { # ref
  printf '{"project":"fugaro","row":{"run":"%s"},"verify":[{"n":1,"kind":"test","head_sha":"deadbeef","passed":true,"tests":40}]}\n' "$1"
}

# The three-run window the happy path reads: two scoped launches and one that
# named nothing.
seed_three() { # dir
  write_state "$1" runs.json "$(printf '{"runs":[%s,%s,%s]}\n' \
    "$(row "$RUN_A" 2026-12-01T10:00:00Z)" \
    "$(row "$RUN_B" 2026-12-01T11:00:00Z)" \
    "$(row "$RUN_C" 2026-12-01T12:00:00Z)")"
  write_state "$1" "diag-$(safe "$RUN_A").json" "$(scoped_doc "$RUN_A" 7 true)"
  write_state "$1" "diag-$(safe "$RUN_B").json" "$(scoped_doc "$RUN_B" 9 true)"
  write_state "$1" "diag-$(safe "$RUN_C").json" "$(unscoped_doc "$RUN_C")"
  write_state "$1" "log-$(safe "$RUN_A").txt" 'implement... verify: go test -run ^TestDoctor ./internal/cli
'
  write_state "$1" "log-$(safe "$RUN_B").txt" 'verify scope not used: the change reaches ./internal/policy; running the full selection
'
  write_state "$1" "log-$(safe "$RUN_C").txt" ''
  printf 'TestDoctor\nTestDoctorHelper\nTestList\nTestShow\nTestRun\nTestAdd\nTestRemove\nTestSet\nTestGet\nTestStatus\nTestWatch\nTestLogs\n' >"$1/state/golist.txt"
}

row() { # run created
  printf '{"run":"%s","status":"succeeded","created":"%s","pushed_head":"deadbeef","base_branch":"main"}' "$1" "$2"
}

# --------------------------------------------------------------------- fakes
write_fake_fugaro() { # dir
  mkdir -p "$1/bin"
  cat >"$1/bin/fugaro" <<'FUGARO_EOF'
#!/usr/bin/env bash
# A stand-in for `fugaro`, for scripts/live-checks/check1022.sh's test only.
set -euo pipefail
printf 'fugaro %s\n' "$*" >>"$FAKE_LOG_DIR/fugaro.calls"
mode=${FAKE_FUGARO_MODE:-ok}
safe() { printf '%s' "${1//\//_}"; }
case "${1:-}" in
doctor)
  case "$mode" in
  belong) printf '{"project":{"gcp_project":"belong-prod","region":"us-east5"}}\n' ;;
  *) printf '{"project":{"gcp_project":"fugaro-dev","region":"us-east5"}}\n' ;;
  esac
  ;;
runs)
  case "$mode" in
  ls-fail)
    echo "error: the runs bucket could not be read (no such object)" >&2
    exit 1
    ;;
  ls-empty) printf '{"runs":[]}\n' ;;
  *) cat "$FAKE_STATE/runs.json" ;;
  esac
  ;;
diagnose)
  ref=${!#}
  case "$mode" in
  diag-fail)
    echo "error: no run matches $ref" >&2
    exit 1
    ;;
  *) cat "$FAKE_STATE/diag-$(safe "$ref").json" ;;
  esac
  ;;
logs)
  ref=${!#}
  case "$mode" in
  logs-fail)
    echo "error: the run's logs could not be read" >&2
    exit 1
    ;;
  *) cat "$FAKE_STATE/log-$(safe "$ref").txt" ;;
  esac
  ;;
*) exit 1 ;;
esac
FUGARO_EOF
  chmod +x "$1/bin/fugaro"
}

write_fake_go() { # dir
  mkdir -p "$1/bin"
  cat >"$1/bin/go" <<'GO_EOF'
#!/usr/bin/env bash
# A stand-in for `go`, for scripts/live-checks/check1022.sh's test only: it
# answers `go test -list` with the whole-package test names the case wrote.
set -euo pipefail
printf 'go %s\n' "$*" >>"$FAKE_LOG_DIR/go.calls"
case "$1 $2" in
"test -list") cat "$FAKE_STATE/golist.txt" ;;
esac
exit 0
GO_EOF
  chmod +x "$1/bin/go"
}

write_fake_gh() { # dir
  mkdir -p "$1/bin"
  cat >"$1/bin/gh" <<'GH_EOF'
#!/usr/bin/env bash
# A stand-in for `gh`, for scripts/live-checks/check1022.sh's test only: it
# answers `run list` out of the case's own file, keyed by the branch asked for.
set -euo pipefail
printf 'gh %s\n' "$*" >>"$FAKE_LOG_DIR/gh.calls"
branch=""
prev=""
for a in "$@"; do
  [ "$prev" = --branch ] && branch=$a
  prev=$a
done
f="$FAKE_STATE/ci-${branch:-none}.json"
if [ -f "$f" ]; then cat "$f"; else printf '[]\n'; fi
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

run1022() { # dir mode
  local dir=$1 mode=$2
  mkdir -p "$dir/state" "$dir/logs" "$dir/home" "$dir/tmp"
  : >"$dir/logs/fugaro.calls"
  : >"$dir/logs/go.calls"
  : >"$dir/logs/gh.calls"
  if [ ${#run_args[@]} -eq 0 ]; then run_args=(--repo acme/app --repo-dir "$dir"); fi
  # env -i: the case's environment is the whole environment, so no coding
  # agent's marker from whoever runs this test can reach the check.
  local -a runner=(bash)
  if [ "$xtrace_runner" = yes ]; then runner=(bash -x); fi
  status=0
  env -i PATH="$dir/bin:$PATH" HOME="$dir/home" TMPDIR="$dir/tmp" \
    FAKE_LOG_DIR="$dir/logs" FAKE_STATE="$dir/state" FAKE_FUGARO_MODE="$mode" \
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
  write_fake_fugaro "$1"
  write_fake_go "$1"
  write_fake_gh "$1"
}

# --------------------------------------------------------------- the tests
# --dry-run is the mode to try first, on a machine that may have no credentials:
# it prints the plan and calls NOTHING.
test_dry_run() {
  local dir=$work/dry
  prepare "$dir"
  run_env=(CHECK1022_DRY_RUN=1)
  run1022 "$dir" ok
  expect_status "$status" 0 "dry run: the verdict"
  expect_contains "$out" "CHECK 1022 RESULT" "dry run: the block"
  expect_contains "$err" "go test -list" "dry run: the plan names the whole-count read"
  expect_contains "$err" "diagnose" "dry run: the plan names the verify read"
  expect_contains "$out" "FACT dry-run: PASS" "dry run: the row"
  expect_contains "$out" "FACT scoped-runs: FAIL — not reached" "dry run: a cloud row is not reached"
  if [ -s "$dir/logs/fugaro.calls" ]; then fail "dry run: fugaro was called"; fi
  expect_clean_scratch "dry run"
}

# The whole point of this check: per scoped launch, the filter, the tests against
# the whole package's count, whether the S2 fallback fired — and a run that named
# no scope is counted, not failed.
test_happy_path() {
  local dir=$work/ok
  prepare "$dir"
  seed_three "$dir"
  run1022 "$dir" ok
  expect_status "$status" 0 "happy path: the verdict"
  expect_contains "$out" "FACT run1: PASS" "happy path: the first scoped launch"
  expect_contains "$out" "filter '$SCOPE_A'" "happy path: the filter is named"
  expect_contains "$out" "tests 7 whole 12" "happy path: the tests against the whole count"
  expect_contains "$out" "fallback no" "happy path: the scoped launch used its scope"
  expect_contains "$out" "verify passed" "happy path: the verify passed"
  expect_contains "$out" "FACT run2: PASS" "happy path: the second scoped launch"
  expect_contains "$out" "fallback yes" "happy path: the fallback fired"
  expect_contains "$out" "FACT run3: INFO" "happy path: the run that named no scope"
  expect_contains "$out" "named no scope" "happy path: said, not failed"
  expect_contains "$out" "FACT scoped-runs: PASS" "happy path: the count"
  expect_contains "$out" "2 of the 3 newest runs" "happy path: two of three were scoped"
  expect_contains "$out" "FACT scratch-removed: PASS" "happy path: cleanup"
  expect_absent "$out" "FAIL" "happy path: no row failed"
  expect_contains "$(cat "$dir/logs/go.calls")" "test -list .* ./internal/cli" "happy path: the whole-count read"
  expect_clean_scratch "happy path"
}

# A window with no scoped launch at all is not a pass and not a criterion
# failing: it is a measurement that could not be taken (exit 2), and the row
# names what to do about it.
test_a_window_with_no_scoped_run_is_unmeasured() {
  local dir=$work/noscope
  prepare "$dir"
  write_state "$dir" runs.json "$(printf '{"runs":[%s]}\n' "$(row "$RUN_C" 2026-12-01T12:00:00Z)")"
  write_state "$dir" "diag-$(safe "$RUN_C").json" "$(unscoped_doc "$RUN_C")"
  write_state "$dir" "log-$(safe "$RUN_C").txt" ''
  run1022 "$dir" ok
  expect_status "$status" 2 "no scoped run: the verdict"
  expect_contains "$out" "FACT scoped-runs: FAIL" "no scoped run: the row is not a pass"
  expect_contains "$out" "launch ten scoped runs" "no scoped run: what to do"
  expect_contains "$out" "CHECK 1022 RESULT END (exit 2)" "no scoped run: the block"
}

# A scoped verify that passed while CI's own run of the base branch failed is
# exactly what U2 asks: the miss is recorded, and it does not fail the check.
test_a_missed_failure_is_recorded() {
  local dir=$work/miss
  prepare "$dir"
  write_state "$dir" runs.json "$(printf '{"runs":[%s]}\n' "$(row "$RUN_A" 2026-12-01T10:00:00Z)")"
  write_state "$dir" "diag-$(safe "$RUN_A").json" "$(scoped_doc "$RUN_A" 7 true)"
  write_state "$dir" "log-$(safe "$RUN_A").txt" ''
  write_state "$dir" golist.txt "$(printf 'TestDoctor\n')"
  write_state "$dir" ci-main.json '[{"conclusion":"failure","createdAt":"2026-12-02T00:00:00Z","databaseId":99}]'
  run1022 "$dir" ok
  expect_status "$status" 0 "miss: the verdict"
  expect_contains "$out" "FACT run1: PASS" "miss: the row"
  expect_contains "$out" "ci failure (99)" "miss: the ci reading"
  expect_contains "$out" "miss yes" "miss: the miss is recorded"
  expect_contains "$(cat "$dir/logs/gh.calls")" "run list --repo acme/app --branch main" "miss: the CI read is at the base branch"
}

# A CI run older than the launch is not the launch's CI: the row is unknown
# rather than a guess about another launch's failure.
test_an_older_ci_run_is_not_the_launchs() {
  local dir=$work/older
  prepare "$dir"
  write_state "$dir" runs.json "$(printf '{"runs":[%s]}\n' "$(row "$RUN_A" 2026-12-02T00:00:00Z)")"
  write_state "$dir" "diag-$(safe "$RUN_A").json" "$(scoped_doc "$RUN_A" 7 true)"
  write_state "$dir" "log-$(safe "$RUN_A").txt" ''
  write_state "$dir" golist.txt "$(printf 'TestDoctor\n')"
  write_state "$dir" ci-main.json '[{"conclusion":"failure","createdAt":"2026-12-01T00:00:00Z","databaseId":42}]'
  run1022 "$dir" ok
  expect_status "$status" 0 "older ci: the verdict"
  expect_contains "$out" "ci unknown" "older ci: not read as this launch's"
  expect_contains "$out" "miss unknown" "older ci: no claim"
}

# A run whose diagnose cannot be read is a row this check could NOT measure:
# never a pass, and the verdict is "could not measure" (exit 2).
test_an_unreadable_run_is_unmeasured() {
  local dir=$work/diagfail
  prepare "$dir"
  write_state "$dir" runs.json "$(printf '{"runs":[%s]}\n' "$(row "$RUN_A" 2026-12-01T10:00:00Z)")"
  run1022 "$dir" diag-fail
  expect_status "$status" 2 "diagnose unreadable: the verdict"
  expect_contains "$out" "FACT run1: FAIL" "diagnose unreadable: the row is not a pass"
  expect_contains "$out" "printed no document" "diagnose unreadable: the reason"
}

# A runs list this check cannot read stops the run before any row is: without it
# there is no window to read.
test_an_unreadable_window_stops_the_run() {
  local dir=$work/lsfail
  prepare "$dir"
  run1022 "$dir" ls-fail
  expect_status "$status" 2 "ls unreadable: the verdict"
  expect_contains "$err" "stopped:" "ls unreadable: the stop is said"
  expect_contains "$out" "FACT project: PASS" "ls unreadable: the project was measured"
}

test_a_guard_stops_on_belong() {
  local dir=$work/belong
  prepare "$dir"
  run1022 "$dir" belong
  expect_status "$status" 2 "belong: the verdict"
  expect_contains "$err" "names belong" "belong: the refusal"
  if grep -q '^fugaro runs' "$dir/logs/fugaro.calls"; then fail "belong: the window was read"; fi
}

# An agent's session does not run this check, named by the marker it carries.
test_the_agent_marker_is_refused() {
  local dir=$work/agent
  prepare "$dir"
  run_env=(CLAUDECODE=1)
  run1022 "$dir" ok
  expect_status "$status" 2 "agent: the verdict"
  expect_contains "$out" "FACT agent: FAIL" "agent: the row"
  expect_contains "$err" "coding agent's session" "agent: the reason"
  if [ -s "$dir/logs/fugaro.calls" ]; then fail "agent: fugaro was called"; fi
}

# A shell started with tracing on would print every read into the log the block
# is read from: it is refused.
test_xtrace_is_refused() {
  local dir=$work/xtrace
  prepare "$dir"
  xtrace_runner=yes
  run1022 "$dir" ok
  expect_status "$status" 2 "xtrace: the verdict"
  expect_contains "$out" "FACT xtrace: FAIL" "xtrace: the row"
  expect_contains "$err" "tracing" "xtrace: the reason"
  if [ -s "$dir/logs/fugaro.calls" ]; then fail "xtrace: fugaro was called"; fi
}

test_keep_scratch_keeps_the_directory() {
  local dir=$work/keep
  prepare "$dir"
  seed_three "$dir"
  run_env=(CHECK1022_KEEP_SCRATCH=1)
  run1022 "$dir" ok
  expect_status "$status" 0 "keep scratch: the verdict"
  expect_contains "$out" "FACT scratch-removed: PASS" "keep scratch: the row"
  expect_contains "$out" "kept on request" "keep scratch: it says it was kept"
  if [ ! -d "$scratch" ]; then fail "keep scratch: the directory was removed anyway"; fi
  rm -rf "$scratch"
}

# The knob CHECK1022_PROJECT is read with a default, and the flag wins where both
# are given.
test_the_project_knob_and_flag_are_read() {
  local dir=$work/knob
  prepare "$dir"
  seed_three "$dir"
  run_env=(CHECK1022_PROJECT=fromknob)
  run1022 "$dir" ok
  expect_contains "$(cat "$dir/logs/fugaro.calls")" "doctor --json --project fromknob" "project knob: the installation read"
  # Every read names the same installation the belong guard read: a runs ls,
  # diagnose or logs left to resolve its own project could be another one.
  expect_contains "$(cat "$dir/logs/fugaro.calls")" "runs ls --json --project fromknob --repo acme/app" "project knob: the window read"
  expect_contains "$(cat "$dir/logs/fugaro.calls")" "diagnose --json --project fromknob $RUN_A" "project knob: the verify read"
  expect_contains "$(cat "$dir/logs/fugaro.calls")" "logs --project fromknob $RUN_A" "project knob: the fallback read"

  local dir2=$work/flag
  prepare "$dir2"
  seed_three "$dir2"
  run_args=(--repo acme/app --repo-dir "$dir2" --project other)
  run1022 "$dir2" ok
  expect_contains "$(cat "$dir2/logs/fugaro.calls")" "doctor --json --project other" "project flag: the flag wins"
  expect_contains "$(cat "$dir2/logs/fugaro.calls")" "runs ls --json --project other --repo acme/app" "project flag: the window read names it"
  expect_contains "$(cat "$dir2/logs/fugaro.calls")" "diagnose --json --project other $RUN_A" "project flag: the verify read names it"
  expect_contains "$(cat "$dir2/logs/fugaro.calls")" "logs --project other $RUN_A" "project flag: the fallback read names it"
}

test_no_repo_is_refused() {
  local dir=$work/norepo
  prepare "$dir"
  run_args=(--repo-dir "$dir")
  run1022 "$dir" ok
  expect_status "$status" 2 "no repo: the verdict"
  expect_contains "$err" "no --repo" "no repo: the refusal names it"
}

test_nothing_secret_shaped_reaches_the_block() {
  local dir=$work/plain
  prepare "$dir"
  seed_three "$dir"
  run1022 "$dir" ok
  expect_absent "$out" "Authorization" "block: no authorization header"
  expect_absent "$out" "access_token" "block: no token"
  expect_absent "$out" "Bearer" "block: no bearer value"
  expect_contains "$out" "RESULT END (exit" "block: it closed"
}

# Sharding, so a Go test could run these side by side: CHECK_TEST_SHARD="i/n"
# runs every n-th test starting at i (each test works in its own directory under
# $work), CHECK_TEST_ONLY=name runs that one test alone. Neither set: all run.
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
t test_happy_path
t test_a_window_with_no_scoped_run_is_unmeasured
t test_a_missed_failure_is_recorded
t test_an_older_ci_run_is_not_the_launchs
t test_an_unreadable_run_is_unmeasured
t test_an_unreadable_window_stops_the_run
t test_a_guard_stops_on_belong
t test_the_agent_marker_is_refused
t test_xtrace_is_refused
t test_keep_scratch_keeps_the_directory
t test_the_project_knob_and_flag_are_read
t test_no_repo_is_refused
t test_nothing_secret_shaped_reaches_the_block

if [ "$failures" -ne 0 ]; then
  echo "check1022_test.sh: $failures failure(s)" >&2
  exit 1
fi
echo "check1022_test.sh: ok"
