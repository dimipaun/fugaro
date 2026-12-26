#!/usr/bin/env bash
# Check 1702 (a run stays within its test budgets on a change to a core package,
# live) — ONE script YOU run. It measures D5000 of docs/test-selector on this
# repository.
#
# Before it:  origin/main's fugaro.yaml has `test_selection`, and a run has read
#             a full CI run into the registry: without history every file costs a
#             guess.
# Usage:      bash scripts/live-checks/check1702.sh --checkout <a Fugaro checkout> \
#               [--workflow <name>] [--base-ref main] [--dry-run]
#             --dry-run prints the plan and calls NOTHING.
# Needs:      bash, mktemp, git, python3, fugaro, gcloud. Knobs:
#             CHECK_WAIT_SECONDS (default 14400) and CHECK_POLL_SECONDS (60).
# Where:      the installation this repository runs on, NEVER `belong`,
#             `edge-devel-dimi` or `edgeappinc`.
# Costs:      one paid run. Its pull request and branch stay yours to close.
# Output:     a block ending `CHECK 1702 RESULT: PASS|FAIL|INCOMPLETE (exit N)`:
#             0 PASS, 1 FAIL, 2 stopped before it measured, 3 a row UNVERIFIED.
set -Eeuo pipefail
CHECK=1702
CHECK_WAIT_SECONDS=${CHECK_WAIT_SECONDS:-14400}
CORE=internal/config/config.go
PLAN="[read]      fugaro doctor --json, git: refuses belong, edge-devel-dimi and edgeappinc
[PAID RUN]  fugaro run: adds a comment to $CORE
[read]      fugaro runs show: the run's selected test verifies
[read]      gcloud storage cat .../tests.json: at most 10m of test time a loop verify, 30m at the end"
LIVE_CHECK_TASK="Add one short sentence to the package comment, or to one type's comment, in $CORE. Change nothing else, and no test. Run \`fugaro verify test\` once, then commit."
. "$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)/lib/test-selector.sh"

begin "$@"
git -C "$CHECKOUT" cat-file -e "origin/$BASE_REF:$CORE" 2>/dev/null || stop "origin/$BASE_REF has no $CORE: --checkout must be a Fugaro checkout"
launch
finish_run

if ! gcloud storage cat "gs://fugaro-runs-$GCP/runs/$RUN/tests.json" --project="$GCP" >"$SCRATCH/tests.json" 2>/dev/null; then
  fact history UNVERIFIED "tests.json of $RUN was not read: fugaro logs $RUN"
else
  python3 - "$SCRATCH/show.json" "$SCRATCH/tests.json" >"$SCRATCH/rows" <<'PY' || stop "the run's record or tests.json of $RUN could not be read"
import json, sys
selected = [v for v in json.load(open(sys.argv[1])).get("verify") or []
            if v.get("runner") and v.get("test_selection")]
verifies = [v for v in selected if not v.get("rerun")]
tests = json.load(open(sys.argv[2]))
covered = any(v["test_selection"].get("covered") for v in verifies)
for name, budget, at_end in (("loop", 600, False), ("end", 1800, True)):
    n = sum(bool(v["test_selection"].get("end")) == at_end for v in verifies)
    cut = sum(bool(v.get("timed_out")) for v in selected if bool(v["test_selection"].get("end")) == at_end)
    split = tests.get(name) or {}
    spent, compiled = split.get("seconds") or 0, split.get("compile_seconds") or 0
    if cut and (n == 0 or spent / n <= budget):
        print(f"{name}|UNVERIFIED|{cut} verify(s) timed out, so the {spent:.0f}s of test time is not all of it")
    elif n == 0 and at_end and covered:
        print("end|PASS|skipped: the loop had passed its whole list on that commit")
    elif n == 0 or spent <= 0:
        print(f"{name}|UNVERIFIED|{n} selected verify(s) and {spent:.0f}s of test time: nothing to measure")
    else:
        state = "PASS" if spent / n <= budget else "FAIL"
        print(f"{name}|{state}|{spent / n:.0f}s of test time a verify over {n}, budget {budget}s; {compiled / n:.0f}s more is compile")
PY
  while IFS='|' read -r key state detail; do fact "$key" "$state" "$detail"; done <"$SCRATCH/rows"
fi
