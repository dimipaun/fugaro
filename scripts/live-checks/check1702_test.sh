#!/usr/bin/env bash
# Tests for scripts/live-checks/check1702.sh, over the fakes of
# lib/test-selector_cases.sh. Nothing reaches a cloud or a run.
#
# Usage: bash scripts/live-checks/check1702_test.sh
set -euo pipefail
CHECK=1702
. "$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)/lib/test-selector_cases.sh"
mkdir -p "$work/repo/internal/config"
echo 'package config' >"$work/repo/internal/config/config.go"
commit_config '    test_selection: {}'

test_over_budget() {
  local part
  for part in loop end; do
    run_case over-$part
    [ $part = loop ] && echo '{"loop":{"seconds":1202},"end":{"seconds":1800}}' >"$dir/tests.json" ||
      echo '{"loop":{"seconds":1200},"end":{"seconds":1801}}' >"$dir/tests.json"
    exec_case
    expect_status "$rc" 1 over-$part
    expect_row $part FAIL over-$part
  done
}
test_timed_out() {
  local part end rerun
  for part in loop end; do
    for rerun in false true; do
      run_case timed-out-$part-$rerun
      [ $part = end ] && end=true || end=false
      printf '{"outcome":"draft","verify":[%s,%s,%s]}' '{"runner":true,"test_selection":{"selected":3,"total":9}}' \
        '{"runner":true,"test_selection":{"selected":3,"total":9,"end":true}}' \
        '{"runner":true,"timed_out":true,"rerun":'$rerun',"test_selection":{"selected":3,"total":9,"end":'$end'}}' >"$dir/show.json"
      echo '{"loop":{"seconds":60},"end":{"seconds":60}}' >"$dir/tests.json"
      exec_case
      expect_status "$rc" 3 timed-out-$part-$rerun
      expect_row $part UNVERIFIED timed-out-$part-$rerun
      echo '{"loop":{"seconds":9000},"end":{"seconds":9000}}' >"$dir/tests.json"
      exec_case
      expect_status "$rc" 1 timed-out-over-$part-$rerun
      expect_row $part FAIL timed-out-over-$part-$rerun
    done
  done
}
test_end_covered() {
  run_case covered
  echo '{"outcome":"ready","verify":[{"runner":true,"test_selection":{"selected":3,"total":9,"covered":true}}]}' >"$dir/show.json"
  echo '{"loop":{"seconds":60},"end":{}}' >"$dir/tests.json"
  exec_case
  expect_status "$rc" 0 covered
  expect_row end PASS covered
}
test_nothing_selected() {
  run_case unselected
  echo '{"outcome":"ready","verify":[{"runner":true}]}' >"$dir/show.json"
  exec_case
  expect_status "$rc" 3 unselected
  expect_row loop UNVERIFIED unselected
  expect_row end UNVERIFIED unselected
}
test_no_history() {
  run_case no-history
  rm "$dir/tests.json"
  exec_case
  expect_status "$rc" 3 no-history
  expect_row history UNVERIFIED no-history
}
test_other_repository() {
  run_case other
  git -C "$work/repo" update-ref refs/remotes/origin/other "$(git -C "$work/repo" rev-list --max-parents=0 HEAD)"
  exec_case --base-ref other
  expect_status "$rc" 2 other
  no_launch other
}
run_tests test_over_budget test_timed_out test_end_covered test_nothing_selected test_no_history test_other_repository
