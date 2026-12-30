#!/usr/bin/env bash
# Check 1810 (a job can see a memory kill, live) — ONE script YOU run. It settles
# U1 of docs/environment-faults and names the sources that move.
#
# It pushes a throwaway branch of the sandbox repository whose test command is a
# probe (read the kill counters and peaks, have a child killed for memory, read
# again), runs one run on it, reads check1810.txt off the run's branch, and
# deletes both branches, which closes the pull request.
# Usage:      sh scripts/live-checks/check1810.sh [--checkout <a sandbox checkout>]
#               [--workflow <name>] [--base-ref main] [--dry-run]
#             --checkout defaults to ../fugarosandbox2 beside this repository.
#             --dry-run prints the plan and calls NOTHING.
# Needs:      bash, mktemp, git, python3, perl, fugaro, gcloud. Knobs:
#             CHECK_WAIT_SECONDS (default 7200) and CHECK_POLL_SECONDS (60).
# Where:      project `sandbox` only.
# Costs:      one paid run.
# Output:     a block ending `CHECK 1810 RESULT: PASS|FAIL|INCOMPLETE (exit N)`:
#             0 a kill counter moved, 1 the child was killed and none moved,
#             2 stopped before it measured, 3 the child was not killed.
if [ -z "${BASH_VERSION:-}" ] || shopt -oq posix; then exec bash "$0" "$@"; fi
set -Eeuo pipefail
CHECK=1810
PLAN="[read]      fugaro doctor --json, git: refuses every project but sandbox
[write]     git push: a branch check1810-<stamp> whose test command is the probe
[PAID RUN]  fugaro run --ref that branch: runs the test once and commits check1810.txt
[read]      gcloud storage cat .../result.json: the run's branch
[cleanup]   git push --delete: both branches, which closes the pull request"
LIVE_CHECK_TASK="Run \`fugaro verify test\` once. It writes check1810.txt: commit that file exactly as written, it is this task's whole deliverable. Change nothing else."
here=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
. "$here/lib/test-selector.sh"

SANDBOX="" PROBE="" RUN_BRANCH="" LAUNCHED="" ENDED=""
cleanup() {
  [ -n "$PROBE" ] || return 0
  git -C "$SANDBOX" worktree remove --force "$SCRATCH/wt" >/dev/null 2>&1
  git -C "$SANDBOX" branch -D "$PROBE" >/dev/null 2>&1
  if [ -n "$LAUNCHED" ] && [ -z "$ENDED" ]; then
    fact cleanup INFO "${RUN:-a run (its ID: cd $SANDBOX && fugaro runs ls)} may still be going: when it ends, git -C $SANDBOX push origin --delete $PROBE, and close its pull request"
    return 0
  fi
  [ -z "$ENDED" ] || [ -n "$RUN_BRANCH" ] ||
    fact cleanup INFO "the branch of run $RUN was not read: if it is on origin, delete it, which closes its pull request"
  local b
  for b in "$PROBE" $RUN_BRANCH; do
    git -C "$SANDBOX" ls-remote --exit-code --heads origin "$b" >/dev/null 2>&1 || continue
    git -C "$SANDBOX" push -q origin --delete "$b" >/dev/null 2>&1 ||
      fact cleanup INFO "still on origin: git -C $SANDBOX push origin --delete $b"
  done
}
on_exit() {
  local status=$?
  set +e
  cleanup
  (exit "$status")
  finish
}
trap on_exit EXIT

ANY_REPO=yes
CHECKOUT=$here/../../../fugarosandbox2
begin "$@"
command -v perl >/dev/null 2>&1 || stop "Check 1810 needs 'perl' on PATH"
[ "$(jget "$SCRATCH/doctor.json" project.name)" = sandbox ] || stop "$CHECKOUT is not in project sandbox: Check $CHECK runs only there"

SANDBOX=$CHECKOUT
git -C "$SANDBOX" fetch -q origin "$BASE_REF" || stop "origin/$BASE_REF of $SANDBOX could not be fetched"
name=check1810-$(date -u +%Y%m%d-%H%M%S)
git -C "$SANDBOX" worktree add -q -b "$name" "$SCRATCH/wt" "origin/$BASE_REF" || stop "no worktree of $SANDBOX could be made"
PROBE=$name
# The base branch may name another project than the checkout does, and the run launches from here.
(cd "$SCRATCH/wt" && fugaro doctor --json) >"$SCRATCH/doctor.json" 2>/dev/null || [ $? = 1 ] ||
  stop "\`fugaro doctor --json\` did not answer on origin/$BASE_REF"
[ "$(jget "$SCRATCH/doctor.json" project.name)" = sandbox ] || stop "origin/$BASE_REF is not in project sandbox: Check $CHECK runs only there"
[ "$(jget "$SCRATCH/doctor.json" project.gcp_project)" = "$GCP" ] || stop "origin/$BASE_REF is not in GCP project $GCP, which $CHECKOUT names"
# The probe always exits 0 and measures once: the run's later test verifies only print the file.
cat >"$SCRATCH/wt/check1810-probe.sh" <<'PROBE_SH'
R=${CHECK1810_ROOT:-}
[ ! -e check1810.txt ] || { cat check1810.txt; exit 0; }
counters() {
  for f in /proc/vmstat /sys/fs/cgroup/memory.events /sys/fs/cgroup/memory/memory.oom_control; do
    v=$(awk '$1 == "oom_kill" { print $2 }' "$R$f" 2>/dev/null)
    echo "kill $1 $f ${v:--}"
  done
  for f in /sys/fs/cgroup/memory.peak /sys/fs/cgroup/memory/memory.max_usage_in_bytes; do
    v=$(cat "$R$f" 2>/dev/null)
    echo "peak $1 $f ${v:--}"
  done
}
{
  counters before
  # The highest OOM score, so that the kernel takes this child and not the agent.
  (echo 1000 >/proc/self/oom_score_adj; exec ${CHECK1810_HOG:-timeout 120 tail /dev/zero}) >/dev/null 2>&1
  echo "child $?"
  counters after
} >check1810.tmp
mv check1810.tmp check1810.txt
cat check1810.txt
PROBE_SH
perl -pi -e 's/\btest: \[[^\]]*\]/test: ["sh check1810-probe.sh"]/' "$SCRATCH/wt/fugaro.yaml"
grep -q 'sh check1810-probe.sh' "$SCRATCH/wt/fugaro.yaml" || stop "origin/$BASE_REF's fugaro.yaml has no 'test: [...]' command to replace"
git -C "$SCRATCH/wt" add check1810-probe.sh fugaro.yaml
git -C "$SCRATCH/wt" commit -qm "Check 1810 probe" && git -C "$SCRATCH/wt" push -q origin "$PROBE" || stop "the probe branch could not be pushed"

CHECKOUT=$SCRATCH/wt BASE_REF=$PROBE
# Set before the call: a launch that fails may still have started a run.
LAUNCHED=yes
launch
finish_run
ENDED=yes

gcloud storage cat "gs://fugaro-runs-$GCP/runs/$RUN/result.json" --project="$GCP" >"$SCRATCH/result.json" 2>/dev/null ||
  stop "result.json of $RUN was not read: fugaro logs $RUN"
RUN_BRANCH=$(jget "$SCRATCH/result.json" branch)
[ -n "$RUN_BRANCH" ] || stop "run $RUN has no branch: fugaro logs $RUN"
git -C "$SANDBOX" fetch -q origin "$RUN_BRANCH" || stop "branch $RUN_BRANCH of run $RUN could not be fetched"
commit=$(git -C "$SANDBOX" log -1 --diff-filter=AM --format=%H FETCH_HEAD ^"origin/$BASE_REF" -- check1810.txt)
[ -n "$commit" ] || stop "run $RUN committed no check1810.txt (a job that died with its child is an answer too): fugaro logs $RUN"
git -C "$SANDBOX" show "$commit:check1810.txt" >"$SCRATCH/probe.txt"

awk '
  $1 == "kill" || $1 == "peak" {
    k = $1 " " $3
    if (!(k in seen)) { seen[k] = 1; order[++n] = k }
    v[k, $2] = $4
  }
  $1 == "child" { child = $2 }
  END {
    for (i = 1; i <= n; i++) {
      k = order[i]; b = v[k, "before"]; a = v[k, "after"]
      split(k, p, " ")
      what = b == "-" || a == "-" || a == "" ? "unreadable" : a + 0 > b + 0 ? "moved" : "did not move"
      if (p[1] == "kill" && what == "moved") moved = moved " " p[2]
      printf "%s|INFO|%s %s -> %s, %s\n", p[1], p[2], b, a, what
    }
    if (moved != "") printf "counter|PASS|a kill counter moved:%s\n", moved
    else if (child != 137) printf "counter|UNVERIFIED|the child exited %s, not 137: nothing was killed for memory\n", (child == "" ? "?" : child)
    else print "counter|FAIL|the child was killed and no kill counter moved"
  }
' "$SCRATCH/probe.txt" >"$SCRATCH/rows"
while IFS='|' read -r key state detail; do fact "$key" "$state" "$detail"; done <"$SCRATCH/rows"
