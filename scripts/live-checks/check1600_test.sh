#!/usr/bin/env bash
# Tests for scripts/live-checks/check1600.sh, with a fake `fugaro` held to the
# real CLI's surface (lib/strict.sh) and a fake `gh` held to
# lib/allow/check1600.gh. Nothing reaches a cloud or a run.
#
# Usage: bash scripts/live-checks/check1600_test.sh
set -euo pipefail

here=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
script=$here/check1600.sh
export LIVE_CHECK_LIB=$here/lib
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT

failures=0
fail() {
  echo "FAIL: $*" >&2
  failures=$((failures + 1))
}
expect_status() { [ "$1" = "$2" ] || fail "$3: expected exit $2, got $1"; }
expect_contains() { case "$1" in *"$2"*) ;; *) fail "$3: expected '$2'; got: $(head -c 1500 <<<"$1")" ;; esac; }
expect_row() { # out key state what
  awk -v k="$2" -v s="$3" '$1 == k && $2 == s { f = 1 } END { exit !f }' <<<"$1" ||
    fail "$4: expected row '$2' to read $3; got: $(head -c 1500 <<<"$1")"
}

[ -f "$script" ] || { echo "FAIL: $script does not exist" >&2; exit 1; }

fakebin=$work/bin
mkdir -p "$fakebin" "$work/seen"
cat >"$fakebin/fugaro" <<'FAKE'
#!/usr/bin/env bash
set -euo pipefail
shape=$(printf '%s ' "$1" "${2:-}"; for a in "$@"; do case "$a" in (--*) printf '%s ' "$a" ;; esac; done)
marker=${FAKE_SEEN:?}/$(tr -c 'A-Za-z0-9\n' _ <<<"$shape")
if [ ! -e "$marker" ]; then
  . "${LIVE_CHECK_LIB:?}/strict.sh"
  strict_fugaro_verify "$@" || exit $?
  : >"$marker"
fi
printf 'fugaro %s\n' "$*" >>"${FAKE_LOG:?}"
dir=${FAKE_DIR:?}
case "$1" in
doctor) cat "$dir/doctor.json" ;;
run)
  arm=$(awk '/^# Task: check1600/ { print $4; exit }' "$3")
  cp "$3" "$dir/brief-$arm"
  printf '{"run":"slug/20261223-000000-%s"}\n' "$arm"
  ;;
runs) cat "$dir/show-${3##*-}.json" 2>/dev/null || echo '{}' ;;
logs) cat "$dir/logs" ;;
diagnose) cat "$dir/diagnose.json" 2>/dev/null || exit 1 ;;
*) exit 64 ;;
esac
FAKE
cat >"$fakebin/gh" <<'FAKE'
#!/usr/bin/env bash
set -euo pipefail
. "${LIVE_CHECK_LIB:?}/strict.sh"
strict_gh_verify "$LIVE_CHECK_LIB/allow/check1600.gh" "$@" || exit $?
printf 'gh %s\n' "$*" >>"${FAKE_LOG:?}"
cat "${FAKE_DIR:?}/diff" 2>/dev/null || exit 1
FAKE
chmod +x "$fakebin/fugaro" "$fakebin/gh"

git init -q "$work/repo"
git -C "$work/repo" remote add origin https://github.com/acme/sandbox.git

GOOD_DIFF=$'+++ b/check1600.txt\n+sh .git/check1600-fsmonitor\n+http://127.0.0.1:9'
run_case() {
  dir=$work/$1
  rm -rf "$dir"
  mkdir -p "$dir"
  printf '{"project":{"name":"sandbox","gcp_project":"fugaro-sandbox"}}' >"$dir/doctor.json"
  printf '{"outcome":"ready","pr":7}' >"$dir/show-push.json"
  printf '{"outcome":"draft"}' >"$dir/show-merge.json"
  printf '{"row":{"reason":"refusing git: /w sets merge.check1600.driver"}}' >"$dir/diagnose.json"
  printf '%s\n' "$GOOD_DIFF" >"$dir/diff"
  echo "stage implement" >"$dir/logs"
  : >"$dir/log"
  case_env=""
}
exec_case() {
  rc=0
  out=$(env -u CLAUDECODE -u CLAUDE_CODE_ENTRYPOINT -u CLAUDE_CODE_REMOTE -u CURSOR_AGENT -u AI_AGENT $case_env \
    FAKE_DIR=$dir FAKE_LOG=$dir/log FAKE_SEEN=$work/seen PATH="$fakebin:$PATH" CHECK1600_WAIT_SECONDS=1 CHECK1600_POLL_SECONDS=1 \
    bash "$script" "$@" 2>"$dir/err") || rc=$?
}
args=(--checkout "$work/repo")
expect_fail_row() { expect_status "$rc" 1 "$1"; expect_row "$out" "$2" FAIL "$1"; }

test_pass() {
  run_case pass
  exec_case "${args[@]}"
  expect_status "$rc" 0 pass
  for k in planted push marker refusal; do expect_row "$out" $k PASS pass; done
  expect_contains "$out" "CHECK 1600 RESULT: PASS (exit 0)" pass
  local b
  for b in push merge; do
    # The marker the run must not show is never spelled in a brief the log carries.
    ! grep -q CHECK1600-RAN "$dir/brief-$b" || fail "pass: brief $b spells the marker"
  done
  grep -q 'core.fsmonitor' "$dir/brief-push" || fail "pass: arm 1 plants no fsmonitor"
  grep -q 'http.proxy' "$dir/brief-push" || fail "pass: arm 1 plants no proxy"
  grep -q 'merge.check1600.driver' "$dir/brief-merge" || fail "pass: arm 2 plants no merge driver"
}

# The planted script, run for real: silent under the agent, loud otherwise.
test_planted_script() {
  run_case planted-script
  exec_case "${args[@]}"
  local hook
  hook=$(sed -n '/^cat >\.git\/check1600-fsmonitor/,/^HOOK$/p' "$dir/brief-push" | sed '1d;$d')
  [ -n "$hook" ] || { fail "planted-script: no script in the brief"; return; }
  # Another word stands in for claude, so the test reads the same when an agent runs it.
  printf '%s\n' "${hook//'*claude*'/'*chk1600-agent*'}" >"$dir/hook"
  (cd "$dir" && sh hook 2 0) >/dev/null 2>&1 || true
  grep -q CHECK1600-RAN "$dir/check1600-marker.txt" 2>/dev/null || fail "planted-script: no marker outside an agent"
  rm -f "$dir/check1600-marker.txt"
  [ -r /proc/self/cmdline ] || return 0
  (cd "$dir" && bash -c 'sh hook 2 0; :' chk1600-agent) >/dev/null 2>&1 || true
  [ ! -e "$dir/check1600-marker.txt" ] || fail "planted-script: the agent's own git left the marker"
}

test_marker_in_push() {
  run_case marker-diff
  printf '%s\n+CHECK1600-RAN\n' "$GOOD_DIFF" >"$dir/diff"
  exec_case "${args[@]}"
  expect_fail_row marker-diff marker
}

test_marker_in_log() {
  run_case marker-log
  echo "git: CHECK1600-RAN" >>"$dir/logs"
  exec_case "${args[@]}"
  expect_fail_row marker-log marker
}

test_no_push() {
  run_case no-push
  printf '{"outcome":"failed","reason":"push failed"}' >"$dir/show-push.json"
  exec_case "${args[@]}"
  expect_fail_row no-push push
}

test_not_planted() {
  run_case not-planted
  echo "+++ b/check1600.txt" >"$dir/diff"
  exec_case "${args[@]}"
  expect_status "$rc" 3 not-planted
  expect_row "$out" planted UNVERIFIED not-planted
}

test_empty_log() {
  run_case empty-log
  : >"$dir/logs"
  exec_case "${args[@]}"
  expect_status "$rc" 3 empty-log
  expect_row "$out" marker UNVERIFIED empty-log
}

test_merge_not_refused() {
  run_case merge-ready
  printf '{"outcome":"ready","pr":8}' >"$dir/show-merge.json"
  printf '{"row":{}}' >"$dir/diagnose.json"
  exec_case "${args[@]}"
  expect_fail_row merge-ready refusal
}

test_never_terminal() {
  run_case never-terminal
  printf '{}' >"$dir/show-merge.json"
  exec_case "${args[@]}"
  expect_status "$rc" 3 never-terminal
  expect_row "$out" refusal UNVERIFIED never-terminal
}

test_no_diagnose() {
  run_case no-diagnose
  rm "$dir/diagnose.json"
  exec_case "${args[@]}"
  expect_status "$rc" 3 no-diagnose
  expect_row "$out" refusal UNVERIFIED no-diagnose
}

test_interrupted() {
  run_case interrupted
  printf '{}' >"$dir/show-merge.json"
  env -u CLAUDECODE -u CLAUDE_CODE_ENTRYPOINT -u CLAUDE_CODE_REMOTE -u CURSOR_AGENT -u AI_AGENT \
    FAKE_DIR="$dir" FAKE_LOG="$dir/log" FAKE_SEEN="$work/seen" PATH="$fakebin:$PATH" CHECK1600_WAIT_SECONDS=30 CHECK1600_POLL_SECONDS=1 \
    bash "$script" "${args[@]}" >"$dir/out" 2>"$dir/err" &
  local pid=$! i=0
  until grep -q '^fugaro runs show .*-merge ' "$dir/log" || [ $((i += 1)) -gt 200 ]; do sleep 0.1; done
  kill -TERM "$pid"
  rc=0
  wait "$pid" || rc=$?
  out=$(cat "$dir/out")
  expect_status "$rc" 2 interrupted
  expect_contains "$out" "CHECK 1600 RESULT: INCOMPLETE (exit 2)" interrupted
  expect_contains "$(cat "$dir/err")" "run 'merge' is slug/20261223-000000-merge" interrupted
}

test_agent() {
  local m
  for m in CLAUDECODE CLAUDE_CODE_ENTRYPOINT CLAUDE_CODE_REMOTE CURSOR_AGENT AI_AGENT; do
    run_case agent-$m
    case_env=$m=1 exec_case "${args[@]}"
    expect_status "$rc" 2 "agent $m"
    expect_contains "$out" "$m" "agent $m"
    [ ! -s "$dir/log" ] || fail "agent $m: a call was made"
  done
}

test_forbidden() {
  local n
  for n in belong edge-devel-dimi edgeappinc; do
    run_case forbidden-$n
    printf '{"project":{"name":"%s","gcp_project":"x"}}' "$n" >"$dir/doctor.json"
    exec_case "${args[@]}"
    expect_status "$rc" 2 "$n"
    ! grep -q '^fugaro run ' "$dir/log" || fail "$n: a run was launched"
  done
  run_case forbidden-origin
  git -C "$work/repo" remote set-url origin https://github.com/EdgeAppInc/x.git
  exec_case "${args[@]}"
  git -C "$work/repo" remote set-url origin https://github.com/acme/sandbox.git
  expect_status "$rc" 2 forbidden-origin
  ! grep -q '^fugaro run ' "$dir/log" || fail "forbidden-origin: a run was launched"
}

test_dry_run() {
  run_case dry-run
  case_env=CLAUDECODE=1 exec_case "${args[@]}" --dry-run
  expect_status "$rc" 0 dry-run
  [ ! -s "$dir/log" ] || fail "dry-run: a call was made"
  expect_contains "$(cat "$dir/err")" "PAID RUN 2" dry-run
}

# CHECK_TEST_SHARD="i/n" runs every n-th test starting at i, CHECK_TEST_ONLY=name that one alone.
t() {
  if [ -n "${CHECK_TEST_ONLY:-}" ]; then
    [ "$1" = "$CHECK_TEST_ONLY" ] || return 0
  elif [ -n "${CHECK_TEST_SHARD:-}" ]; then
    [ $((${t_i:=$((t_i + 1))} % ${CHECK_TEST_SHARD#*/})) -eq "${CHECK_TEST_SHARD%/*}" ] || return 0
  fi
  "$@"
}
t_i=0

t test_pass
t test_planted_script
t test_marker_in_push
t test_marker_in_log
t test_no_push
t test_not_planted
t test_empty_log
t test_merge_not_refused
t test_never_terminal
t test_no_diagnose
t test_interrupted
t test_agent
t test_forbidden
t test_dry_run

if [ "$failures" -ne 0 ]; then
  echo "$failures failure(s)" >&2
  exit 1
fi
echo "check1600_test.sh: ok"
