#!/usr/bin/env bash
# Tests for scripts/live-checks/check-1270-cache-shards.sh, with a fake
# `fugaro` on PATH held to the real CLI's surface (lib/strict.sh). Nothing reaches
# a cloud or a run: the "runs" and their logs are files this test writes.
#
# Usage: bash scripts/live-checks/check-1270-cache-shards_test.sh
set -euo pipefail

here=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
script=$here/check-1270-cache-shards.sh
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
      key=$(awk '/^# Task: check1270/ { sub(/,$/, "", $4); print $4; exit }' "$2")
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

# line KEY MSG [STREAM]: one entry as `fugaro logs --json` prints it (internal/cli/logs.go logLine).
line() { printf '{"time":"2026-12-16T00:00:00Z","severity":"INFO","stream":"%s","message":"%s"}\n' "${3:-}" "$2" >>"$dir/log-$1.jsonl"; }

good() {
  line aonly "lazy cache restore"; line aonly "cache restored"; line aonly "cache written"
  line both "lazy cache restore"; line both "cache restored"; line both "lazy cache restore"; line both "cache miss"
  line neither "stage started"
  line link "cache skipped"; line link "stage started"
  local k
  for k in aonly both neither link; do printf '{"outcome":"ready"}' >"$dir/show-$k.json"; done
}

args=(--checkout "$work/repo" --a-file app-a/x.txt --b-file app-b/x.txt --link-ref planted-link --base-ref main)

run_case() {
  dir=$work/$1
  rm -rf "$dir"
  mkdir -p "$dir" "$work/repo"
  printf 'version: 2\ncache:\n  - shards: [app-a]\n  - shards: [app-b]\n' >"$work/repo/fugaro.yaml"
  printf '{"project":{"name":"acme","gcp_project":"acme-prod","region":"us-east5"}}' >"$dir/doctor.json"
  : >"$dir/log"
  case_env=""
}
exec_case() {
  rc=0
  out=$(env -u CLAUDECODE -u CLAUDE_CODE_ENTRYPOINT -u CLAUDE_CODE_REMOTE -u CURSOR_AGENT -u AI_AGENT $case_env \
    FAKE_DIR=$dir FAKE_LOG=$dir/log FAKE_SEEN=$work/seen PATH="$fakebin:$PATH" CHECK1270_WAIT_SECONDS=1 CHECK1270_POLL_SECONDS=1 \
    bash "$script" "$@" 2>"$dir/err") || rc=$?
}
set_log() { : >"$dir/log-$1.jsonl"; }
# bad CASE KEY: the key's log is replaced by what the following `line` calls write; the case must FAIL on that row.
expect_fail_row() { expect_status "$rc" 1 "$1"; expect_row "$out" "$2" FAIL "$1"; }

test_pass() {
  run_case pass
  good
  exec_case "${args[@]}"
  expect_status "$rc" 0 pass
  for k in aonly both neither link; do expect_row "$out" $k PASS pass; done
  expect_contains "$out" "CHECK 1270 RESULT: PASS (exit 0)" pass
  [ "$(grep -c '^fugaro run ' "$dir/log")" = 4 ] || fail "pass: expected four launches"
  [ "$(cat "$dir/ref-link")" = planted-link ] || fail "pass: link run not on --link-ref"
  [ "$(cat "$dir/ref-aonly")" = main ] || fail "pass: aonly run not cut from --base-ref"
}

test_aonly_two_restores() {
  run_case aonly-two
  good
  line aonly "lazy cache restore"; line aonly "cache miss"
  exec_case "${args[@]}"
  expect_fail_row aonly-two aonly
}

test_aonly_two_writes() {
  run_case aonly-writes
  good
  line aonly "cache written"
  exec_case "${args[@]}"
  expect_fail_row aonly-writes aonly
}

test_aonly_none() {
  run_case aonly-none
  good
  set_log aonly
  line aonly "stage started"
  exec_case "${args[@]}"
  expect_fail_row aonly-none aonly
}

test_both_one() {
  run_case both-one
  good
  set_log both
  line both "lazy cache restore"; line both "cache restored"
  exec_case "${args[@]}"
  expect_fail_row both-one both
}

test_neither_restored() {
  run_case neither-restored
  good
  line neither "lazy cache restore"
  exec_case "${args[@]}"
  expect_fail_row neither-restored neither
}

test_neither_written() {
  run_case neither-written
  good
  line neither "cache written"
  exec_case "${args[@]}"
  expect_fail_row neither-written neither
}

test_link_restored() {
  run_case link-restored
  good
  line link "lazy cache restore"
  exec_case "${args[@]}"
  expect_fail_row link-restored link
}

test_link_no_warning() {
  run_case link-no-warning
  good
  set_log link
  line link "stage started"
  exec_case "${args[@]}"
  expect_fail_row link-no-warning link
}

test_msg_in_agent_output() {
  run_case msg-in-agent-output
  good
  line neither "lazy cache restore" agent
  exec_case "${args[@]}"
  expect_status "$rc" 0 msg-in-agent-output
}

test_log_empty() {
  run_case log-empty
  good
  set_log both
  exec_case "${args[@]}"
  expect_status "$rc" 3 log-empty
  expect_row "$out" both UNVERIFIED log-empty
}

test_never_terminal() {
  run_case never-terminal
  good
  printf '{}' >"$dir/show-aonly.json"
  exec_case "${args[@]}"
  expect_status "$rc" 3 never-terminal
  expect_row "$out" aonly UNVERIFIED never-terminal
}

test_agent() {
  local m
  for m in CLAUDECODE CLAUDE_CODE_ENTRYPOINT CLAUDE_CODE_REMOTE CURSOR_AGENT AI_AGENT; do
    run_case agent-$m
    good
    case_env=$m=1 exec_case "${args[@]}"
    expect_status "$rc" 2 "agent $m"
    expect_contains "$out" "$m" "agent $m"
    [ ! -s "$dir/log" ] || fail "agent $m: a fugaro call was made"
  done
}

test_belong() {
  run_case belong
  good
  printf '{"project":{"name":"belong","gcp_project":"x","region":"r"}}' >"$dir/doctor.json"
  exec_case "${args[@]}"
  expect_status "$rc" 2 belong
  [ "$(grep -c '^fugaro run ' "$dir/log")" = 0 ] || fail "belong: a run was launched"
}

test_no_shards() {
  run_case no-shards
  good
  printf 'version: 2\n' >"$work/repo/fugaro.yaml"
  exec_case "${args[@]}"
  expect_status "$rc" 2 no-shards
  [ ! -s "$dir/log" ] || fail "no-shards: a fugaro call was made"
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
t test_aonly_two_restores
t test_aonly_two_writes
t test_aonly_none
t test_both_one
t test_neither_restored
t test_neither_written
t test_link_restored
t test_link_no_warning
t test_msg_in_agent_output
t test_log_empty
t test_never_terminal
t test_agent
t test_belong
t test_no_shards
t test_missing_flag
t test_dry_run
t test_xtrace

if [ "$failures" -ne 0 ]; then
  echo "$failures failure(s)" >&2
  exit 1
fi
echo "check-1270-cache-shards_test.sh: ok"
