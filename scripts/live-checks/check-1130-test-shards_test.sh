#!/usr/bin/env bash
# Tests for scripts/live-checks/check-1130-test-shards.sh, with a fake `fugaro`
# on PATH that is held to the real CLI's own surface (lib/strict.sh over
# lib/fugaro-surface.tsv): a command or a flag the CLI does not take fails here.
# NOTHING reaches a cloud, an installation or a run: the "runs" are files this
# test writes.
#
# The readings are the point: the check passes when each of the three runs ran
# exactly the shards expected, and fails when a docs-only run ran a shard, when
# the shard run skipped its own shard or ran another, when the env run did not
# add its shard, and when the report is silent. An agent's session, a project
# naming belong, a file not at version 2 and a shard the file does not name are
# STOPs that launch nothing.
#
# Usage: bash scripts/live-checks/check-1130-test-shards_test.sh
set -euo pipefail

here=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
script=$here/check-1130-test-shards.sh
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

fakebin=$work/bin
mkdir -p "$fakebin" "$work/seen"
cat >"$fakebin/fugaro" <<'FAKE'
#!/usr/bin/env bash
set -euo pipefail
# The strict verifier costs a second a call: each shape of call (the verbs and
# the flags, not the values) is held to the CLI once for the whole test.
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
  key=""
  while [ $# -gt 0 ]; do
    case "$1" in
    --task-file)
      key=$(awk '/^# Task: check1130/ { { sub(/,$/, "", $4); print $4; exit } }' "$2")
      shift 2
      ;;
    --env)
      printf '%s\n' "$2" >"$dir/launched-env-$key"
      shift 2
      ;;
    *) shift ;;
    esac
  done
  printf '{"run":"slug/20261215-000000-%s","run_id":"20261215-000000-%s"}\n' "$key" "$key"
  ;;
runs)
  key=${3##*-}
  if [ "${4:-}" = "--json" ]; then cat "$dir/show-$key.json" 2>/dev/null || echo '{}'; else cat "$dir/show-$key.txt"; fi
  ;;
*) exit 64 ;;
esac
FAKE
chmod +x "$fakebin/fugaro"

# mkrun KEY OUTCOME RAN SKIPPED [ENV]: a run record whose runner-marked final test verify ran RAN.
mkrun() {
  python3 - "$dir" "$1" "$2" "$3" "$4" "${5:-}" <<'PY'
import json, sys
d, key, outcome, ran, skipped, env = sys.argv[1:7]
why = {"docs": "always", "shard": "changed", "env": "env"}[key]
sh = [{"name": n, "ran": True, "why": "always" if n == "lint" else why} for n in ran.split(",") if n]
sh += [{"name": n, "ran": False} for n in skipped.split(",") if n]
rec = {"kind": "test", "runner": True, "shards": sh, "shard_env": [env] if env else []}
json.dump({"outcome": outcome, "verify": [{"kind": "test", "shards": [{"name": "agent", "ran": True}]}, rec]}, open(d + "/show-" + key + ".json", "w"))
lines = ["Verify (as the run recorded them)"]
text = ", ".join(("%s ran (%s)" % (s["name"], s["why"])) if s["ran"] else s["name"] + " skipped" for s in sh)
lines.append("    shards: " + (text if ran else "no shard selected"))
if env:
    lines.append("    shard env: " + env)
open(d + "/show-" + key + ".txt", "w").write("\n".join(lines) + "\n")
PY
}

# good: docs ran nothing (lint is the always shard), the shard run ran api, the env run ran web.
good() {
  mkrun docs ready lint "api,web"
  mkrun shard draft "api,lint" web
  mkrun env draft "web,lint" api "REGION=eu"
}

yaml='version: 2
workflows:
  default:
    commands:
      test:
        - name: api
          when: {changed: ["api/**"]}
        - name: web
          when: {env: [REGION]}
        - name: lint
          run: make lint
'
args=(--checkout "$work/repo" --docs-file docs/x.md --shard api --shard-file api/x.go --env REGION=eu --env-shard web --always lint)

# run_case NAME STATUS [script args...]: out in $out, exit in $rc.
run_case() {
  dir=$work/$1
  rm -rf "$dir"
  mkdir -p "$dir" "$work/repo"
  printf '%s' "$yaml" >"$work/repo/fugaro.yaml"
  printf '{"project":{"name":"acme","gcp_project":"acme-prod","region":"us-east5"}}' >"$dir/doctor.json"
  : >"$dir/log"
  case_name=$1
  case_env=""
}
exec_case() {
  rc=0
  out=$(env -u CLAUDECODE -u CLAUDE_CODE_ENTRYPOINT -u CLAUDE_CODE_REMOTE -u CURSOR_AGENT -u AI_AGENT $case_env \
    FAKE_DIR=$dir FAKE_LOG=$dir/log FAKE_SEEN=$work/seen PATH="$fakebin:$PATH" CHECK1130_WAIT_SECONDS=${case_wait:-1} CHECK1130_POLL_SECONDS=${case_poll:-1} \
    bash "$script" "$@" 2>"$dir/err") || rc=$?
}

test_pass() {
  run_case pass
  good
  exec_case "${args[@]}"
  expect_status "$rc" 0 pass
  expect_row "$out" docs PASS pass
  expect_row "$out" shard PASS pass
  expect_row "$out" env PASS pass
  expect_row "$out" report PASS pass
  expect_contains "$out" "CHECK 1130 RESULT: PASS (exit 0)" pass
  [ "$(grep -c '^fugaro run ' "$dir/log")" = 3 ] || fail "pass: expected three launches"
  [ "$(cat "$dir/launched-env-env")" = "REGION=eu" ] || fail "pass: the env run was not launched with --env REGION=eu"
  [ ! -e "$dir/launched-env-docs" ] || fail "pass: the docs run was launched with --env"
}

test_docs_ran_shard() {
  run_case docs-ran-shard
  good
  mkrun docs ready "lint,api" web
  exec_case "${args[@]}"
  expect_status "$rc" 1 docs-ran-shard
  expect_row "$out" docs FAIL docs-ran-shard
}

test_docs_not_ready() {
  run_case docs-not-ready
  good
  mkrun docs draft lint "api,web"
  exec_case "${args[@]}"
  expect_status "$rc" 1 docs-not-ready
  expect_row "$out" docs FAIL docs-not-ready
}

test_shard_skipped() {
  run_case shard-skipped
  good
  mkrun shard draft lint "api,web"
  exec_case "${args[@]}"
  expect_status "$rc" 1 shard-skipped
  expect_row "$out" shard FAIL shard-skipped
}

test_env_not_added() {
  run_case env-not-added
  good
  mkrun env draft lint "api,web"
  exec_case "${args[@]}"
  expect_status "$rc" 1 env-not-added
  expect_row "$out" env FAIL env-not-added
}

test_report_silent() {
  run_case report-silent
  good
  printf 'Verify (as the run recorded them)\n' >"$dir/show-env.txt"
  exec_case "${args[@]}"
  expect_status "$rc" 1 report-silent
  expect_row "$out" report FAIL report-silent
}

test_no_runner_record() {
  run_case no-runner-record
  good
  printf '{"outcome":"ready","verify":[{"kind":"test","shards":[]}]}' >"$dir/show-docs.json"
  exec_case "${args[@]}"
  expect_status "$rc" 1 no-runner-record
  expect_row "$out" docs FAIL no-runner-record
}

test_never_terminal() {
  run_case never-terminal
  good
  printf '{}' >"$dir/show-shard.json"
  exec_case "${args[@]}"
  expect_status "$rc" 3 never-terminal
  expect_row "$out" shard UNVERIFIED never-terminal
}

test_no_always() {
  run_case no-always
  good
  mkrun docs ready "" "api,web,lint"
  mkrun shard draft api "web,lint"
  mkrun env draft web "api,lint" "REGION=eu"
  exec_case --checkout "$work/repo" --docs-file docs/x.md --shard api --shard-file api/x.go --env REGION=eu --env-shard web
  expect_status "$rc" 0 no-always
  expect_contains "$(cat "$dir/show-docs.txt")" "no shard selected" no-always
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

test_v1() {
  run_case v1
  good
  printf 'version: 1\n' >"$work/repo/fugaro.yaml"
  exec_case "${args[@]}"
  expect_status "$rc" 2 v1
  [ ! -s "$dir/log" ] || fail "v1: a fugaro call was made"
}

test_unnamed_shard() {
  run_case unnamed-shard
  good
  exec_case --checkout "$work/repo" --docs-file docs/x.md --shard nope --shard-file api/x.go --env REGION=eu --env-shard web
  expect_status "$rc" 2 unnamed-shard
  [ ! -s "$dir/log" ] || fail "unnamed-shard: a fugaro call was made"
}

test_missing_flag() {
  run_case missing-flag
  good
  exec_case --checkout "$work/repo"
  expect_status "$rc" 2 missing-flag
}

test_dry_run() {
  run_case dry-run
  good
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
  expect_contains "$out" "INCOMPLETE (exit 2)" xtrace
  [ ! -s "$dir/log" ] || fail "xtrace: a fugaro call was made"
}

test_bad_wait_knobs() {
  run_case bad-knobs
  good
  local v
  for v in 0 -1 abc; do
    case_wait=$v exec_case "${args[@]}"
    expect_status "$rc" 2 "bad-knobs wait $v"
  done
  case_wait=1 case_poll=0 exec_case "${args[@]}"
  expect_status "$rc" 2 "bad-knobs poll 0"
  [ ! -s "$dir/log" ] || fail "bad-knobs: a fugaro call was made"
}

test_glob_shard_name() {
  run_case glob
  good
  exec_case --checkout "$work/repo" --docs-file docs/x.md --shard '*' --shard-file api/x.go --env REGION=eu --env-shard web
  expect_status "$rc" 2 glob
  [ ! -s "$dir/log" ] || fail "glob: a fugaro call was made"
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
t test_docs_ran_shard
t test_docs_not_ready
t test_shard_skipped
t test_env_not_added
t test_report_silent
t test_no_runner_record
t test_never_terminal
t test_no_always
t test_agent
t test_belong
t test_v1
t test_unnamed_shard
t test_missing_flag
t test_dry_run
t test_xtrace
t test_bad_wait_knobs
t test_glob_shard_name

if [ "$failures" -ne 0 ]; then
  echo "$failures failure(s)" >&2
  exit 1
fi
echo "check-1130-test-shards_test.sh: ok"
