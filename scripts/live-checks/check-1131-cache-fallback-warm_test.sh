#!/usr/bin/env bash
# Tests for scripts/live-checks/check-1131-cache-fallback-warm.sh, with a fake
# `fugaro` on PATH held to the real CLI's surface (lib/strict.sh). Nothing reaches
# a cloud or a run: the "runs" and their logs are files this test writes.
#
# Usage: bash scripts/live-checks/check-1131-cache-fallback-warm_test.sh
set -euo pipefail

here=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
script=$here/check-1131-cache-fallback-warm.sh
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
shape=$(printf '%s ' "$1" "${2:-}" "${4:-}"; printf '%s\n' "$@" | grep '^--' | tr '\n' ' ' || true)
marker=${FAKE_SEEN:?}/$(printf '%s' "$shape" | tr -c 'A-Za-z0-9' _)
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
  key="" ref=""
  while [ $# -gt 0 ]; do
    case "$1" in
    --task-file)
      key=$(awk '/^# Task: check1131/ { sub(/,$/, "", $4); print $4; exit }' "$2")
      shift 2
      ;;
    --ref)
      ref=$2
      shift 2
      ;;
    *) shift ;;
    esac
  done
  printf '%s\n' "$ref" >"$dir/ref-$key"
  printf '{"run":"slug/20261215-000000-%s"}\n' "$key"
  ;;
runs) cat "$dir/show-${3##*-}.json" 2>/dev/null || echo '{}' ;;
logs) cat "$dir/log-${2##*-}.jsonl" 2>/dev/null || true ;;
*) exit 64 ;;
esac
FAKE
chmod +x "$fakebin/fugaro"

# line DIR KEY MSG [STAGE]: one entry as `fugaro logs --json` prints it
# (internal/cli/logs.go logLine): the message carries no attributes.
line() { printf '{"time":"2026-12-15T00:00:00Z","severity":"INFO","stage":"%s","message":"%s"}\n' "${4:-}" "$3" >>"$1/log-$2.jsonl"; }

# good: what a healthy installation logs.
good() {
  local d=$dir
  line "$d" cold "cache miss"
  line "$d" cold "cache written after warm"
  line "$d" cold "stage started" implement
  line "$d" hit "cache restored"
  line "$d" fallback "cache miss"
  line "$d" fallback "cache restored from fallback"
  line "$d" fallback "cache written after warm"
  line "$d" badwarm "cache miss"
  line "$d" badwarm "cache restored from fallback"
  line "$d" badwarm "cache warm failed"
  local k
  for k in cold hit fallback badwarm; do printf '{"outcome":"ready"}' >"$d/show-$k.json"; done
}

args=(--checkout "$work/repo" --key-ref bump-deps --bad-warm-ref bad-warm --base-ref main)

run_case() {
  dir=$work/$1
  rm -rf "$dir"
  mkdir -p "$dir" "$work/repo"
  printf 'version: 2\ncache:\n  - warm: make deps\n' >"$work/repo/fugaro.yaml"
  printf '{"project":{"name":"acme","gcp_project":"acme-prod","region":"us-east5"}}' >"$dir/doctor.json"
  : >"$dir/log"
  case_env=""
}
exec_case() {
  rc=0
  out=$(env -u CLAUDECODE -u CLAUDE_CODE_ENTRYPOINT -u CLAUDE_CODE_REMOTE -u CURSOR_AGENT -u AI_AGENT $case_env \
    FAKE_DIR=$dir FAKE_LOG=$dir/log FAKE_SEEN=$work/seen PATH="$fakebin:$PATH" CHECK1131_WAIT_SECONDS=1 CHECK1131_POLL_SECONDS=1 \
    bash "$script" "$@" 2>"$dir/err") || rc=$?
}
set_log() { # set_log KEY: start the key's log afresh
  : >"$dir/log-$1.jsonl"
}

test_pass() {
  run_case pass
  good
  exec_case "${args[@]}"
  expect_status "$rc" 0 pass
  for k in cold hit fallback badwarm; do expect_row "$out" $k PASS pass; done
  expect_contains "$out" "CHECK 1131 RESULT: PASS (exit 0)" pass
  [ "$(grep -c '^fugaro run ' "$dir/log")" = 4 ] || fail "pass: expected four launches"
  [ "$(cat "$dir/ref-fallback")" = bump-deps ] || fail "pass: fallback run not on --key-ref"
  [ "$(cat "$dir/ref-badwarm")" = bad-warm ] || fail "pass: badwarm run not on --bad-warm-ref"
  [ "$(cat "$dir/ref-cold")" = main ] && [ "$(cat "$dir/ref-hit")" = main ] || fail "pass: cold and hit runs not cut from --base-ref main"
}

test_cold_no_write() {
  run_case cold-no-write
  good
  set_log cold
  line "$dir" cold "cache miss"
  exec_case "${args[@]}"
  expect_status "$rc" 1 cold-no-write
  expect_row "$out" cold FAIL cold-no-write
}

test_cold_order() {
  run_case cold-order
  good
  set_log cold
  line "$dir" cold "cache written after warm"
  line "$dir" cold "cache miss"
  line "$dir" cold "stage started" implement
  exec_case "${args[@]}"
  expect_status "$rc" 1 cold-order
  expect_row "$out" cold FAIL cold-order
}

test_cold_after_stage() {
  run_case cold-after-stage
  good
  set_log cold
  line "$dir" cold "cache miss"
  line "$dir" cold "stage started" implement
  line "$dir" cold "cache written after warm"
  exec_case "${args[@]}"
  expect_status "$rc" 1 cold-after-stage
  expect_row "$out" cold FAIL cold-after-stage
}

test_msg_in_agent_output() {
  run_case msg-in-agent-output
  good
  set_log hit
  printf '{"time":"t","severity":"INFO","stream":"agent","message":"the agent printed cache restored today"}\n' >>"$dir/log-hit.jsonl"
  exec_case "${args[@]}"
  expect_status "$rc" 1 msg-in-agent-output
  expect_row "$out" hit FAIL msg-in-agent-output
}

test_hit_ran_warm() {
  run_case hit-ran-warm
  good
  line "$dir" hit "cache written after warm"
  exec_case "${args[@]}"
  expect_status "$rc" 1 hit-ran-warm
  expect_row "$out" hit FAIL hit-ran-warm
}

test_fallback_missing() {
  run_case fallback-missing
  good
  set_log fallback
  line "$dir" fallback "cache miss"
  line "$dir" fallback "cache written after warm"
  exec_case "${args[@]}"
  expect_status "$rc" 1 fallback-missing
  expect_row "$out" fallback FAIL fallback-missing
}

test_fallback_end_write() {
  run_case fallback-end-write
  good
  line "$dir" fallback "cache written"
  exec_case "${args[@]}"
  expect_status "$rc" 1 fallback-end-write
  expect_row "$out" fallback FAIL fallback-end-write
}

test_badwarm_wrote() {
  run_case badwarm-wrote
  good
  line "$dir" badwarm "cache written after warm"
  exec_case "${args[@]}"
  expect_status "$rc" 1 badwarm-wrote
  expect_row "$out" badwarm FAIL badwarm-wrote
}

test_badwarm_no_warning() {
  run_case badwarm-no-warning
  good
  set_log badwarm
  line "$dir" badwarm "cache miss"
  exec_case "${args[@]}"
  expect_status "$rc" 1 badwarm-no-warning
  expect_row "$out" badwarm FAIL badwarm-no-warning
}

test_badwarm_outcome() {
  run_case badwarm-outcome
  good
  printf '{"outcome":"failed"}' >"$dir/show-badwarm.json"
  exec_case "${args[@]}"
  expect_status "$rc" 1 badwarm-outcome
  expect_row "$out" badwarm FAIL badwarm-outcome
}

test_log_empty() {
  run_case log-empty
  good
  set_log hit
  exec_case "${args[@]}"
  expect_status "$rc" 3 log-empty
  expect_row "$out" hit UNVERIFIED log-empty
}

test_never_terminal() {
  run_case never-terminal
  good
  printf '{}' >"$dir/show-cold.json"
  exec_case "${args[@]}"
  expect_status "$rc" 3 never-terminal
  expect_row "$out" cold UNVERIFIED never-terminal
}

test_agent() {
  run_case agent
  good
  case_env=CLAUDECODE=1 exec_case "${args[@]}"
  expect_status "$rc" 2 agent
  expect_contains "$out" "CLAUDECODE" agent
  [ ! -s "$dir/log" ] || fail "agent: a fugaro call was made"
}

test_belong() {
  run_case belong
  good
  printf '{"project":{"name":"belong","gcp_project":"x","region":"r"}}' >"$dir/doctor.json"
  exec_case "${args[@]}"
  expect_status "$rc" 2 belong
  [ "$(grep -c '^fugaro run ' "$dir/log")" = 0 ] || fail "belong: a run was launched"
}

test_no_warm() {
  run_case no-warm
  good
  printf 'version: 2\n' >"$work/repo/fugaro.yaml"
  exec_case "${args[@]}"
  expect_status "$rc" 2 no-warm
  [ ! -s "$dir/log" ] || fail "no-warm: a fugaro call was made"
}

test_missing_flag() {
  run_case missing-flag
  exec_case --checkout "$work/repo"
  expect_status "$rc" 2 missing-flag
}

test_dry_run() {
  run_case dry-run
  exec_case "${args[@]}" --dry-run
  expect_status "$rc" 0 dry-run
  [ ! -s "$dir/log" ] || fail "dry-run: a fugaro call was made"
  expect_contains "$(cat "$dir/err")" "PAID RUN 4" dry-run
}

test_xtrace() {
  run_case xtrace
  good
  rc=0
  out=$(env -u CLAUDECODE -u CLAUDE_CODE_ENTRYPOINT -u CLAUDE_CODE_REMOTE -u CURSOR_AGENT -u AI_AGENT \
    FAKE_DIR=$dir FAKE_LOG=$dir/log FAKE_SEEN=$work/seen PATH="$fakebin:$PATH" \
    bash -x "$script" "${args[@]}" 2>/dev/null) || rc=$?
  expect_status "$rc" 2 xtrace
  [ ! -s "$dir/log" ] || fail "xtrace: a fugaro call was made"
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
t test_cold_no_write
t test_cold_order
t test_cold_after_stage
t test_msg_in_agent_output
t test_hit_ran_warm
t test_fallback_missing
t test_fallback_end_write
t test_badwarm_wrote
t test_badwarm_no_warning
t test_badwarm_outcome
t test_log_empty
t test_never_terminal
t test_agent
t test_belong
t test_no_warm
t test_missing_flag
t test_dry_run
t test_xtrace

if [ "$failures" -ne 0 ]; then
  echo "$failures failure(s)" >&2
  exit 1
fi
echo "check-1131-cache-fallback-warm_test.sh: ok"
