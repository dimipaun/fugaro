#!/usr/bin/env bash
# Tests for scripts/live-checks/check1700.sh, over the fakes of
# lib/test-selector_cases.sh. Nothing reaches a cloud or a run.
#
# Usage: bash scripts/live-checks/check1700_test.sh
set -euo pipefail
CHECK=1700
. "$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)/lib/test-selector_cases.sh"

test_refused() {
  run_case refused
  echo '{"message":"full CI was not fully read","err":"no Actions token"}' >"$dir/logs"
  exec_case
  expect_status "$rc" 1 refused
  expect_row listed FAIL refused
  case "$out" in *"no Actions token"*) ;; *) fail "refused: the cause is not shown" ;; esac
}
test_silent_log() {
  run_case silent
  : >"$dir/logs"
  exec_case
  expect_status "$rc" 3 silent
  expect_row listed UNVERIFIED silent
}
test_no_full_run() {
  run_case no-full
  echo '{"ingested":[1]}' >"$dir/registry.json"
  exec_case
  expect_status "$rc" 1 no-full
  expect_row artifacts FAIL no-full
}
run_tests test_refused test_silent_log test_no_full_run
