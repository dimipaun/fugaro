#!/usr/bin/env bash
# Tests for scripts/live-checks/check-1300-build-shards.sh, with a fake `fugaro`
# held to the real CLI's surface (lib/strict.sh) and a fake `gh` held to
# lib/allow/check1300.gh. Nothing reaches a cloud or a run: the "runs" are files
# this test writes.
#
# Usage: bash scripts/live-checks/check-1300-build-shards_test.sh
set -euo pipefail

here=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
script=$here/check-1300-build-shards.sh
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
  key="" wf="" ref=""
  while [ $# -gt 0 ]; do
    case "$1" in
    --task-file)
      key=$(awk '/^# Task: check1300/ { sub(/,$/, "", $4); print $4; exit }' "$2")
      shift 2
      ;;
    --workflow)
      wf=$2
      shift 2
      ;;
    --ref)
      ref=$2
      shift 2
      ;;
    --recipe)
      printf '%s\n' "$2" >"$dir/recipe-$key"
      shift 2
      ;;
    *) shift ;;
    esac
  done
  printf '%s %s\n' "$wf" "$ref" >"$dir/launch-$key"
  printf '{"run":"slug/20261215-000000-%s"}\n' "$key"
  ;;
runs) cat "$dir/show-${3##*-}.json" 2>/dev/null || echo '{}' ;;
*) exit 64 ;;
esac
FAKE
cat >"$fakebin/gh" <<'FAKE'
#!/usr/bin/env bash
set -euo pipefail
. "${LIVE_CHECK_LIB:?}/strict.sh"
strict_gh_verify "$LIVE_CHECK_LIB/allow/check1300.gh" "$@" || exit $?
printf 'gh %s\n' "$*" >>"${FAKE_LOG:?}"
[ -z "${FAKE_NO_GH:-}" ] || exit 1
cat "${FAKE_DIR:?}/pr-$3.json" 2>/dev/null || exit 1
FAKE
chmod +x "$fakebin/fugaro" "$fakebin/gh"

args=(--checkout "$work/repo" --file app-a/x.txt --shard-a app-a --shard-b app-b --gate-workflow gated --agent-workflow agented --nobuild-workflow nobuild --base-ref main)

# show KEY PR VERIFY_JSON: a finished run whose record holds VERIFY_JSON.
show() { printf '{"outcome":"ready","pr":%s,"verify":%s}' "$2" "$3" >"$dir/show-$1.json"; }
body() { printf '{"body":"%s"}' "$2" >"$dir/pr-$1.json"; }
BOTH='[{"kind":"build","runner":true,"shards":[{"name":"app-a","ran":true,"why":"all"},{"name":"app-b","ran":true,"why":"all"}]}]'
ONE='[{"kind":"build","shards":[{"name":"app-a","ran":true,"why":"changed"},{"name":"app-b","ran":false}]}]'
LINE='build passed on `abc1234`; shards: app-a ran (changed), app-b skipped'
REAL="**Ready for review** · rigor: pro (project) · tests passed on \`abc1234\`"
TAIL=" · review: ship in round 1 · model cost \$0.00 · finished 12:00"

good() {
  show gate 1 "$BOTH"
  show agent 2 "$ONE"
  body 2 "$REAL · $LINE$TAIL"
  show nobuild 3 '[{"kind":"test","runner":true}]'
  body 3 "$REAL$TAIL"
}

run_case() {
  dir=$work/$1
  rm -rf "$dir"
  mkdir -p "$dir" "$work/repo"
  printf 'version: 2\nworkflows:\n  gated:\n    commands:\n      build:\n        - name: app-a\n        - name: app-b\n  agented:\n    x: 1\n  nobuild:\n    x: 1\n' >"$work/repo/fugaro.yaml"
  printf '{"project":{"name":"acme","gcp_project":"acme-prod","region":"us-east5"}}' >"$dir/doctor.json"
  : >"$dir/log"
  case_env=""
}
exec_case() {
  rc=0
  out=$(env -u CLAUDECODE -u CLAUDE_CODE_ENTRYPOINT -u CLAUDE_CODE_REMOTE -u CURSOR_AGENT -u AI_AGENT $case_env \
    FAKE_DIR=$dir FAKE_LOG=$dir/log FAKE_SEEN=$work/seen PATH="$fakebin:$PATH" CHECK1300_WAIT_SECONDS=1 CHECK1300_POLL_SECONDS=1 \
    bash "$script" "$@" 2>"$dir/err") || rc=$?
}
expect_fail_row() { expect_status "$rc" 1 "$1"; expect_row "$out" "$2" FAIL "$1"; }

test_pass() {
  run_case pass
  good
  exec_case "${args[@]}"
  expect_status "$rc" 0 pass
  for k in gate agent status nobuild; do expect_row "$out" $k PASS pass; done
  expect_contains "$out" "CHECK 1300 RESULT: PASS (exit 0)" pass
  [ "$(grep -c '^fugaro run ' "$dir/log")" = 3 ] || fail "pass: expected three launches"
  [ "$(cat "$dir/launch-gate")" = "gated main" ] || fail "pass: gate run not on its workflow and --base-ref"
  [ "$(cat "$dir/launch-agent")" = "agented main" ] || fail "pass: agent run not on its workflow"
  [ "$(cat "$dir/launch-nobuild")" = "nobuild main" ] || fail "pass: nobuild run not on its workflow"
}

test_gate_recipe_is_the_gate_runs_alone() {
  run_case gate-recipe
  good
  exec_case "${args[@]}" --gate-recipe build-gate
  expect_status "$rc" 0 gate-recipe
  [ "$(cat "$dir/recipe-gate" 2>/dev/null)" = build-gate ] || fail "gate-recipe: the gate run did not get it"
  [ ! -e "$dir/recipe-agent" ] && [ ! -e "$dir/recipe-nobuild" ] || fail "gate-recipe: another run got it"
}

test_gate_one_shard() {
  run_case gate-one-shard
  good
  show gate 1 '[{"kind":"build","runner":true,"shards":[{"name":"app-a","ran":true,"why":"all"},{"name":"app-b","ran":false}]}]'
  exec_case "${args[@]}"
  expect_fail_row gate-one-shard gate
}

test_gate_why_changed() {
  run_case gate-why-changed
  good
  show gate 1 '[{"kind":"build","runner":true,"shards":[{"name":"app-a","ran":true,"why":"changed"},{"name":"app-b","ran":true,"why":"all"}]}]'
  exec_case "${args[@]}"
  expect_fail_row gate-why-changed gate
}

test_gate_no_build_record() {
  run_case gate-none
  good
  show gate 1 '[]'
  exec_case "${args[@]}"
  expect_fail_row gate-none gate
}

test_agent_ran_both() {
  run_case agent-both
  good
  show agent 2 "$BOTH"
  exec_case "${args[@]}"
  expect_fail_row agent-both agent
}

test_agent_ran_wrong_one() {
  run_case agent-wrong
  good
  show agent 2 '[{"kind":"build","shards":[{"name":"app-a","ran":false},{"name":"app-b","ran":true,"why":"changed"}]}]'
  exec_case "${args[@]}"
  expect_fail_row agent-wrong agent
}

test_agent_no_record() {
  run_case agent-none
  good
  show agent 2 '[]'
  exec_case "${args[@]}"
  expect_fail_row agent-none agent
  expect_contains "$out" "made no build record" agent-none
}

test_status_no_line() {
  run_case status-no-line
  good
  body 2 "$REAL$TAIL"
  exec_case "${args[@]}"
  expect_fail_row status-no-line status
}

test_status_line_missing_a_shard() {
  run_case status-partial
  good
  body 2 "$REAL · build passed on \`abc1234\`; shards: app-a ran (changed)$TAIL"
  exec_case "${args[@]}"
  expect_fail_row status-partial status
}

test_agent_b_not_listed() {
  run_case agent-b-missing
  good
  show agent 2 '[{"kind":"build","shards":[{"name":"app-a","ran":true,"why":"changed"}]}]'
  exec_case "${args[@]}"
  expect_fail_row agent-b-missing agent
}

test_status_line_other_order() {
  run_case status-other-order
  good
  body 2 "$REAL · build failed on \`abc1234\`; shards: app-b skipped, app-a ran (changed)$TAIL"
  exec_case "${args[@]}"
  expect_status "$rc" 0 status-other-order
}

test_nobuild_has_record() {
  run_case nobuild-record
  good
  show nobuild 3 "$ONE"
  exec_case "${args[@]}"
  expect_fail_row nobuild-record nobuild
}

test_nobuild_has_line() {
  run_case nobuild-line
  good
  body 3 "$REAL · build passed on \`abc1234\`$TAIL"
  exec_case "${args[@]}"
  expect_fail_row nobuild-line nobuild
}

test_no_gh() {
  run_case no-gh
  good
  case_env=FAKE_NO_GH=1 exec_case "${args[@]}"
  expect_status "$rc" 3 no-gh
  expect_row "$out" status UNVERIFIED no-gh
  expect_row "$out" nobuild UNVERIFIED no-gh
  expect_row "$out" gate PASS no-gh
}

test_never_terminal() {
  run_case never-terminal
  good
  printf '{}' >"$dir/show-agent.json"
  exec_case "${args[@]}"
  expect_status "$rc" 3 never-terminal
  expect_row "$out" agent UNVERIFIED never-terminal
  expect_row "$out" status UNVERIFIED never-terminal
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

test_unknown_names() {
  run_case unknown-names
  good
  exec_case "${args[@]}" --shard-a nope
  expect_status "$rc" 2 unknown-shard
  exec_case "${args[@]}" --gate-workflow nope
  expect_status "$rc" 2 unknown-workflow
  [ ! -s "$dir/log" ] || fail "unknown-names: a fugaro call was made"
}

test_same_shard() {
  run_case same-shard
  exec_case "${args[@]}" --shard-b app-a
  expect_status "$rc" 2 same-shard
}

test_not_v2() {
  run_case not-v2
  perl -pi -e 's/^version: 2/version: 1/' "$work/repo/fugaro.yaml"
  exec_case "${args[@]}"
  expect_status "$rc" 2 not-v2
  [ ! -s "$dir/log" ] || fail "not-v2: a fugaro call was made"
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
  expect_contains "$(cat "$dir/err")" "PAID RUN 3" dry-run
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
t test_gate_recipe_is_the_gate_runs_alone
t test_gate_one_shard
t test_gate_why_changed
t test_gate_no_build_record
t test_agent_ran_both
t test_agent_ran_wrong_one
t test_agent_no_record
t test_status_no_line
t test_status_line_missing_a_shard
t test_agent_b_not_listed
t test_status_line_other_order
t test_nobuild_has_record
t test_nobuild_has_line
t test_no_gh
t test_never_terminal
t test_agent
t test_belong
t test_unknown_names
t test_same_shard
t test_not_v2
t test_missing_flag
t test_dry_run
t test_xtrace

if [ "$failures" -ne 0 ]; then
  echo "$failures failure(s)" >&2
  exit 1
fi
echo "check-1300-build-shards_test.sh: ok"
