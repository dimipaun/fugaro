#!/usr/bin/env bash
# Check 1700 (a run reads full CI with only `actions: read`, live) — ONE script
# YOU run. It settles U1 of docs/test-selector/reconciliation.md.
#
# Before it:  the GitHub App's Actions permission is Read-only and accepted, the
#             repository's full CI has uploaded a `fugaro-junit*` artifact on its
#             base branch, and that branch's fugaro.yaml has `test_selection`
#             with `full_ci.workflow`.
# Usage:      bash scripts/live-checks/check1700.sh --checkout <a sandbox checkout> \
#               [--workflow <name>] [--base-ref main] [--dry-run]
#             --dry-run prints the plan and calls NOTHING.
# Needs:      bash, mktemp, git, python3, fugaro, gcloud. Knobs:
#             CHECK_WAIT_SECONDS (default 7200) and CHECK_POLL_SECONDS (60).
# Where:      a sandbox installation only, NEVER `belong`, `edge-devel-dimi` or
#             `edgeappinc`.
# Costs:      one paid run. Its pull request and branch stay yours to close.
# Output:     a block ending `CHECK 1700 RESULT: PASS|FAIL|INCOMPLETE (exit N)`:
#             0 PASS, 1 FAIL, 2 stopped before it measured, 3 a row UNVERIFIED.
set -Eeuo pipefail
CHECK=1700
PLAN="[read]      fugaro doctor --json, git: refuses belong, edge-devel-dimi and edgeappinc
[PAID RUN]  fugaro run: adds check1700.txt
[read]      fugaro runs show, fugaro logs: expects the line \`full CI read into the test registry\`
[read]      gcloud storage cat .../_tests/registry.json: expects a full CI run in it"
. "$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)/lib/test-selector.sh"

begin "$@"
launch
finish_run

if grep -q 'full CI read into the test registry' "$SCRATCH/logs"; then
  fact listed PASS "run $RUN listed the CI runs with its Actions token"
elif why=$(grep -m1 -oE '(full CI was not[^"]*|fetching the base branch for full CI failed).{0,200}' "$SCRATCH/logs"); then
  fact listed FAIL "run $RUN: $why"
else
  fact listed UNVERIFIED "the log of $RUN says nothing of full CI: is full_ci.workflow set on origin/$BASE_REF?"
fi

if ! registry; then
  fact artifacts UNVERIFIED "$TESTS_PREFIX/registry.json was not read: read it yourself"
elif id=$(jget "$SCRATCH/registry.json" last_full.id) && [ -n "$id" ]; then
  fact artifacts PASS "the registry holds full CI run $id"
else
  fact artifacts FAIL "the registry holds no full CI run: does the workflow upload fugaro-junit* on a full run?"
fi
