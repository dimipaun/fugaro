#!/usr/bin/env bash
# Tests for scripts/live-checks/check1701.sh, over the fakes of
# lib/test-selector_cases.sh. Nothing reaches a cloud or a run.
#
# Usage: bash scripts/live-checks/check1701_test.sh
set -euo pipefail
CHECK=1701
. "$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)/lib/test-selector_cases.sh"

test_not_folded() {
  run_case not-folded
  echo '{}' >"$dir/registry.json"
  exec_case
  expect_status "$rc" 1 not-folded
  expect_row folded FAIL not-folded
}
test_not_deleted() {
  run_case not-deleted
  cat "$dir/pending" >>"$dir/pending-after"
  exec_case
  expect_status "$rc" 1 not-deleted
  expect_row deleted FAIL not-deleted
}
test_nothing_pending() {
  run_case nothing-pending
  : >"$dir/pending"
  exec_case
  expect_status "$rc" 3 nothing-pending
  expect_row folded UNVERIFIED nothing-pending
}
run_tests test_not_folded test_not_deleted test_nothing_pending
