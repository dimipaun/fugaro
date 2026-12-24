#!/usr/bin/env bash
# Check 1701 (a run's storage token folds and deletes test history, live) — ONE
# script YOU run. It settles U2 of docs/test-selector/reconciliation.md.
#
# Before it:  Check 1700, or any other finished run with `test_selection` on: this
#             one folds what that run left pending.
# Usage:      bash scripts/live-checks/check1701.sh --checkout <a sandbox checkout> \
#               [--workflow <name>] [--base-ref main] [--dry-run]
#             --dry-run prints the plan and calls NOTHING.
# Needs:      bash, mktemp, git, python3, fugaro, gcloud. Knobs:
#             CHECK_WAIT_SECONDS (default 7200) and CHECK_POLL_SECONDS (60).
# Where:      a sandbox installation only, NEVER `belong`, `edge-devel-dimi` or
#             `edgeappinc`.
# Costs:      one paid run. Its pull request and branch stay yours to close.
# Output:     a block ending `CHECK 1701 RESULT: PASS|FAIL|INCOMPLETE (exit N)`:
#             0 PASS, 1 FAIL, 2 stopped before it measured, 3 a row UNVERIFIED.
set -Eeuo pipefail
CHECK=1701
PLAN="[read]      fugaro doctor --json, git: refuses belong, edge-devel-dimi and edgeappinc
[PAID RUN]  fugaro run: adds check1701.txt
[read]      gcloud storage ls .../_tests/pending/, right after the launch and after the run
[read]      gcloud storage cat .../_tests/registry.json: expects the pending runs folded into it"
. "$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)/lib/test-selector.sh"

pending() { # pending FILE: the run IDs left to fold, one per line
  # gcloud fails on a prefix that holds nothing.
  gcloud storage ls "$TESTS_PREFIX/pending/" --project="$GCP" 2>/dev/null | sed -n 's|.*/pending/\(.*\)\.json$|\1|p' >"$1" || :
}

begin "$@"
launch
pending "$SCRATCH/before"
finish_run
pending "$SCRATCH/after"

if [ ! -s "$SCRATCH/before" ]; then
  fact folded UNVERIFIED "nothing was pending when $RUN started; it left its own, so run this check again"
elif ! registry; then
  fact folded FAIL "$TESTS_PREFIX/registry.json was not read: did the run write it? fugaro logs $RUN"
else
  missing=$(python3 - "$SCRATCH/registry.json" "$SCRATCH/before" <<'PY'
import json, sys
folded = set(json.load(open(sys.argv[1])).get("folded") or [])
print(" ".join(r for r in open(sys.argv[2]).read().split() if r not in folded))
PY
  )
  if [ -z "$missing" ]; then
    fact folded PASS "$(wc -l <"$SCRATCH/before" | tr -d ' ') pending run(s) are in the registry"
  else
    fact folded FAIL "not in the registry: $missing"
  fi
  left=$(grep -Fxf "$SCRATCH/before" "$SCRATCH/after" | tr '\n' ' ' || :)
  if [ -z "$left" ]; then
    fact deleted PASS "their pending files are gone"
  else
    fact deleted FAIL "still pending: $left"
  fi
fi
if grep -qxF "${RUN#*/}" "$SCRATCH/after"; then
  fact recorded PASS "run $RUN left its own pending file"
else
  fact recorded UNVERIFIED "run $RUN left no pending file, or another run folded it already"
fi
