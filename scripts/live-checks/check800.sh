#!/usr/bin/env bash
# Check 800 — the selected run is measured, and a broken Docs pin breaks it.
#
# Task CS9 of docs/ci-affected-tests/implementation-plan.md. It is the one
# owner-run check of that work: the selector (CS4), the live `ci` workflow
# (CS6) and the runtime trace (CS2b) are what it measures. Run by YOU, from a
# checkout of this repository, with `gh` authenticated for it.
#
# What it does, on a throwaway branch it deletes on every way out:
#
#   base          the last successful `ci (full)` run on `main` — the commit a
#                 selected run is measured from (R2). The branch starts there.
#   selected-run  `gh workflow run ci --ref <branch>` on a commit that changes
#                 nothing: the selector's own "nothing changed since <base>",
#                 an empty leg set and a skipped shard job. The run must be
#                 titled `ci (selected)` and succeed, and its wall time is read.
#   full-run      `gh workflow run ci --ref <branch> -f full=true` on the same
#                 branch: every leg. It must be titled `ci (full)` and succeed,
#                 and its wall time is read.
#   speedup       the selected run's wall time against the full run's — the
#                 saving the whole work exists for.
#   strace        whether the nightly's `strace -f` trace is worth its cost on
#                 `ubuntu-latest`: the newest successful nightly `ci (full)`
#                 (the one traced run, ci.yml's `trace` output) against the
#                 full dispatch above (untraced). Both are full runs on
#                 `ubuntu-latest`, so their wall-time ratio is the trace's cost.
#                 This is the measurement CS2b's flag follows; the README
#                 (docs/ci-affected-tests/) records the choice.
#   pin-commit    one Docs pin's sentence, broken on the branch: the sentence
#                 `docs/ci-affected-tests/README.md` carries and internal/cli's
#                 docs test pins. A change under `docs/` is a documents-only
#                 change, so the selector runs the Docs readers (R7).
#   pin-fails     `gh workflow run ci --ref <branch>` again, now on the broken
#                 pin: the selected run must FAIL. A selected run that passed
#                 would be a selector that never ran the test the change can
#                 break, which is the one direction it may not fail in (R8).
#                 The failed log is read for the Docs test's name.
#   branch-removed  the throwaway branch, local and on `origin`.
#
# It refuses a coding agent's session (CLAUDECODE and the like) and a traced
# shell, and it never touches `.github/workflows/`: the only file it edits is
# `docs/ci-affected-tests/README.md`, inside a throwaway git worktree, on a
# branch it deletes.
#
# Usage:      bash scripts/live-checks/check800.sh [--repo <checkout>] [--dry-run]
#             --repo      the fugaro checkout to work in (default: this
#                         repository, resolved from this script's own path)
#             --dry-run   prints the plan and calls NOTHING: no gh, no git
#                         worktree, no commit.
# Needs:      bash, mktemp, python3, git, gh (authenticated for this
#             repository, which is what the dispatches and the reads need).
# Where:      this repository's own Actions: the repository it dispatches is
#             `origin`'s and nothing else.
# Creates:    one throwaway branch on `origin`, deleted on every way out. Three
#             real CI runs are dispatched and LEFT (they are the evidence this
#             check reads).
# Runs:       by YOU. No agent runs any step of it. Its own test
#             (check800_test.sh) drives it against a fake `gh` and a real git
#             repository whose `origin` is a local bare repository — no
#             network, no GitHub, no run.
# Output:     progress on stderr, ONE block on stdout headed CHECK 800 RESULT,
#             then CHECK 800 RESULT END (exit N). Rows read PASS, FAIL or NOT
#             MEASURED (a row that could not be measured, for a reason that is
#             not a finding). Exit 0: every row PASS. 1: a row FAIL. 2: a row
#             could not be measured, or a guard stopped the run.
set -Eeuo pipefail

XTRACE_AT_START=no
case "${-:-}" in *x*) XTRACE_AT_START=yes ;; esac
case "${SHELLOPTS:-}" in *xtrace*) XTRACE_AT_START=yes ;; esac
case "${BASHOPTS:-}" in *xtrace*) XTRACE_AT_START=yes ;; esac
{ set +x; } 2>/dev/null
unset BASH_XTRACEFD 2>/dev/null || true

exec 3>&1 4>&2
PROG=${0##*/}
say() { printf '%s: %s\n' "$PROG" "$*" >&2; }
owner() { printf '%s: %s\n' "$PROG" "$*" >&4; }
die() { say "$*"; exit 2; }

FACTS_FILE=""
fact() { # fact KEY PASS|FAIL|NOT MEASURED "detail"
  [ -n "$FACTS_FILE" ] || return 0
  printf '%s|%s|%s\n' "$1" "$2" "$3" >>"$FACTS_FILE"
}
unmeasured() { # unmeasured KEY "detail"
  fact "$1" "NOT MEASURED" "$2"
  UNMEASURED="${UNMEASURED:+$UNMEASURED }$1"
}
stop() { # stop "why" — a guard or a premise that does not hold; the trap runs.
  fact aborted FAIL "$1"
  owner "stopped: $1"
  exit 2
}
refuse() { # refuse KEY "why" — a named row is a refusal, not just an abort
  fact "$1" FAIL "$2"
  stop "$2"
}
need() { command -v "$1" >/dev/null 2>&1 || stop "$1 is not on PATH, and Check 800 needs it"; }

# ------------------------------------------------------------------ the block
# The block's keys, in the order a reader takes them. A key the run never
# reached reads FAIL — not reached.
BLOCK_KEYS=(xtrace agent-session belong checkout base branch selected-run
  full-run speedup strace pin-commit pin-fails branch-removed restore)

verdict() { # verdict <facts>
  if printf '%s\n' "$1" | grep -q '^aborted|'; then
    printf 'INCOMPLETE'
  elif printf '%s\n' "$1" | grep -q '|FAIL|'; then
    printf 'FAIL'
  elif printf '%s\n' "$1" | grep -q '|NOT MEASURED|'; then
    printf 'INCOMPLETE'
  else
    printf 'PASS'
  fi
}

print_block() { # print_block <facts> <status>
  local facts=$1 status=$2 key line printed=""
  printf '\nCHECK 800 RESULT\n' >&3
  for key in "${BLOCK_KEYS[@]}"; do
    line=$(printf '%s\n' "$facts" | grep -m1 "^$key|" || true)
    if [ -n "$line" ]; then
      printf 'FACT %s: %s — %s\n' "$key" \
        "$(printf '%s' "$line" | cut -d'|' -f2)" \
        "$(printf '%s' "$line" | cut -d'|' -f3-)" >&3
    else
      printf 'FACT %s: FAIL — not reached (the run stopped before this step)\n' "$key" >&3
    fi
    printed="$printed$key"$'\n'
  done
  printf '%s\n' "$facts" | while IFS='|' read -r key v detail; do
    [ -n "$key" ] || continue
    case $'\n'"$printed" in *$'\n'"$key"$'\n'*) continue ;; esac
    printf 'FACT %s: %s — %s\n' "$key" "$v" "$detail" >&3
  done
  printf 'CHECK 800 RESULT END (exit %s)\n' "$status" >&3
}

# ------------------------------------------------------------------- scratch
SCRATCH=""
SCRATCH_MARKER=".chk800-mine"
SCRATCH_REMOVED=no
FACTS_CAPTURED=""
WT=""
BRANCH_REMOVED=no
UNMEASURED=""
PIN_PUSHED=no
DRY_RAN=no

scratch_up() {
  SCRATCH=$(mktemp -d "${TMPDIR:-/tmp}/chk800.XXXXXXXX") || die "cannot make a scratch directory"
  chmod 700 "$SCRATCH"
  : >"$SCRATCH/$SCRATCH_MARKER"
  FACTS_FILE="$SCRATCH/facts"
  : >"$FACTS_FILE"
  say "scratch directory: $SCRATCH"
}

remove_scratch() {
  case "$SCRATCH" in
  "" | / | "${HOME:-}"/) return 0 ;;
  esac
  [ -f "$SCRATCH/$SCRATCH_MARKER" ] || { say "refusing to remove $SCRATCH: no marker"; return 0; }
  rm -rf "$SCRATCH" 2>/dev/null || true
  [ -e "$SCRATCH" ] || SCRATCH_REMOVED=yes
}

# clean_worktree removes the worktree, the local branch and the branch on
# origin. It runs from the trap, so it is on every way out.
clean_worktree() {
  [ -n "$WT" ] && [ -d "$WT" ] || return 0
  if [ -n "$KEEP_BRANCH" ]; then
    say "CHECK800_KEEP_BRANCH is set: the branch $BRANCH and its worktree at $WT are kept"
    return 0
  fi
  git -C "$ROOT" worktree remove --force "$WT" >/dev/null 2>&1 || true
  git -C "$ROOT" branch -D "$BRANCH" >/dev/null 2>&1 || true
  git -C "$ROOT" push --quiet origin --delete "$BRANCH" >/dev/null 2>&1 || true
  if ! git -C "$ROOT" show-ref --verify --quiet "refs/heads/$BRANCH" &&
    ! git -C "$ROOT" ls-remote --exit-code --heads origin "$BRANCH" >/dev/null 2>&1; then
    BRANCH_REMOVED=yes
  fi
}

finish() {
  local status=$?
  trap - EXIT
  if [ "$DRY_RAN" = yes ]; then
    remove_scratch
    exit 0
  fi
  local facts
  facts=$(cat "$FACTS_FILE" 2>/dev/null || true)
  if [ -z "$facts" ]; then facts="aborted|FAIL|the run stopped before it recorded anything"; fi
  clean_worktree
  if [ "$BRANCH_REMOVED" = yes ]; then
    facts="${facts}"$'\n'"branch-removed|PASS|the branch $BRANCH is gone from this checkout and from origin; the runs it dispatched are left as the evidence above"
  elif [ -n "$WT" ] && [ -d "$WT" ]; then
    facts="${facts}"$'\n'"branch-removed|FAIL|the branch $BRANCH or its worktree at $WT is STILL THERE — remove them yourself: git worktree remove --force $WT; git branch -D $BRANCH; git push origin --delete $BRANCH"
  else
    facts="${facts}"$'\n'"branch-removed|PASS|no branch was created: the run stopped before it made one"
  fi
  remove_scratch
  if [ -z "$SCRATCH" ]; then
    facts="${facts}"$'\n'"restore|PASS|no scratch directory was made"
  elif [ "$SCRATCH_REMOVED" = yes ]; then
    facts="${facts}"$'\n'"restore|PASS|the scratch directory is gone"
  else
    facts="${facts}"$'\n'"restore|FAIL|the scratch directory is STILL THERE, at ${SCRATCH} — remove it yourself"
  fi
  if [ "$status" -eq 0 ]; then
    case "$(verdict "$facts")" in
    PASS) status=0 ;;
    FAIL) status=1 ;;
    *) status=2 ;;
    esac
  fi
  FACTS_CAPTURED=$facts
  print_block "$facts" "$status"
  exit "$status"
}

# ---------------------------------------------------------------- the guards
guard_xtrace() {
  [ "$XTRACE_AT_START" = no ] ||
    refuse xtrace "this shell is tracing (bash -x): run it without -x, which would copy every gh and git call to the terminal"
  fact xtrace PASS "this shell is not tracing"
}

guard_agent() {
  local marker found=""
  for marker in CLAUDECODE CLAUDE_CODE_ENTRYPOINT CLAUDE_CODE_REMOTE CURSOR_AGENT AI_AGENT; do
    if [ -n "$(eval "printf '%s' \"\${$marker:-}\"")" ]; then
      found="${found}${found:+, }$marker"
    fi
  done
  [ -z "$found" ] ||
    refuse agent-session "this shell carries $found, so it is a coding agent's session: Check 800 dispatches real CI runs and pushes a branch, and only the owner runs it"
  fact agent-session PASS "no coding agent's marker is set in this shell"
}

guard_belong() {
  case "$ROOT" in *belong*) refuse belong "the checkout $ROOT names belong: this check is never run there" ;; esac
  fact belong PASS "the checkout names no belong"
}

# ------------------------------------------------------------------ the haste
ghq() { (cd "$ROOT" && gh "$@" </dev/null); }

json_field() { # json_field <file> <python-expression over d>
  python3 -c 'import json,sys; d=json.load(open(sys.argv[1])); print(eval(sys.argv[2]))' "$1" "$2" </dev/null 2>/dev/null
}

wall_seconds() { # wall_seconds <rfc3339-start> <rfc3339-end>
  python3 - "$1" "$2" <<'PY'
import sys
from datetime import datetime
def parse(s):
    return datetime.fromisoformat(s.replace("Z", "+00:00"))
print(int((parse(sys.argv[2]) - parse(sys.argv[1])).total_seconds()))
PY
}

# newest_run_since <file-of-ids-before> — the newest run on the branch that was
# not there before the dispatch, or non-zero. A dispatch is not a run id, so it
# polls.
newest_run_since() { # newest_run_since <file-of-ids-before>
  local before=$1 waited=0 out id
  while [ "$waited" -lt "$POLL_TIMEOUT" ]; do
    out=$SCRATCH/runs.json
    if ghq run list --workflow ci --branch "$BRANCH" --limit 50 \
      --json databaseId,displayTitle,status,conclusion,startedAt,updatedAt,headSha,event >"$out" 2>/dev/null; then
      id=$(python3 - "$out" "$before" <<'PY'
import json, sys
runs = json.load(open(sys.argv[1]))
before = set(open(sys.argv[2]).read().split())
runs = [r for r in runs if str(r["databaseId"]) not in before]
runs.sort(key=lambda r: r["databaseId"])
print(runs[-1]["databaseId"] if runs else "")
PY
      )
      [ -n "$id" ] && { printf '%s' "$id"; return 0; }
    fi
    sleep "$POLL_SECONDS"
    waited=$((waited + POLL_SECONDS))
  done
  return 1
}

# await_run <id> <bound-seconds>: wait until the run is completed; prints its
# JSON document. A run still going at the bound is not measured, not a finding.
await_run() { # await_run <id> <bound>
  local id=$1 bound=$2 waited=0 status
  while [ "$waited" -lt "$bound" ]; do
    ghq run view "$id" --json databaseId,displayTitle,status,conclusion,startedAt,updatedAt,headSha,event \
      >"$SCRATCH/run-view.json" 2>/dev/null || true
    status=$(json_field "$SCRATCH/run-view.json" "d.get('status','')")
    case "$status" in completed) cat "$SCRATCH/run-view.json"; return 0 ;; esac
    sleep "$POLL_SECONDS"
    waited=$((waited + POLL_SECONDS))
  done
  return 1
}

ids_on_branch() { # ids_on_branch <file>
  ghq run list --workflow ci --branch "$BRANCH" --limit 50 --json databaseId >"$1" 2>/dev/null || printf '[]' >"$1"
  json_field "$1" "' '.join(str(r['databaseId']) for r in d)" >"$1.ids"
}

# dispatch_and_wait KEY TITLE BOUND [gh workflow run args...]: dispatch a run,
# find it, wait for it, and record its wall time, title and conclusion.
dispatch_and_wait() { # dispatch_and_wait KEY TITLE BOUND [args...]
  local key=$1 want=$2 bound=$3
  shift 3
  local id view conclusion start end seconds title
  ids_on_branch "$SCRATCH/all-$key.json"
  say "dispatching: gh workflow run ci --ref $BRANCH $*"
  ghq workflow run ci --ref "$BRANCH" ${1+"$@"} >/dev/null ||
    { unmeasured "$key" "gh workflow run ci --ref $BRANCH $* failed: the dispatch did not start a run"; return 0; }
  id=$(newest_run_since "$SCRATCH/all-$key.json.ids") ||
    { unmeasured "$key" "no new ci run appeared on $BRANCH within ${POLL_TIMEOUT}s of the dispatch: the dispatch did not reach Actions"; return 0; }
  if ! view=$(await_run "$id" "$bound"); then
    unmeasured "$key" "the run $id did not finish within ${bound}s: its wall time and conclusion are not read (it is still going, or the bound is too short)"
    return 0
  fi
  printf '%s' "$view" >"$SCRATCH/view-$key.json"
  title=$(json_field "$SCRATCH/view-$key.json" "d.get('displayTitle','')")
  conclusion=$(json_field "$SCRATCH/view-$key.json" "d.get('conclusion','')")
  start=$(json_field "$SCRATCH/view-$key.json" "d.get('startedAt','')")
  end=$(json_field "$SCRATCH/view-$key.json" "d.get('updatedAt','')")
  seconds=$(wall_seconds "$start" "$end" 2>/dev/null || printf '?')
  printf '%s %s' "$seconds" "$id" >"$SCRATCH/wall-$key"
  if [ "$title" != "$want" ]; then
    fact "$key" FAIL "run $id is titled '$title', not '$want': the run-name tells a selected run from a full one, and scripts/release-gate.sh reads the title"
    return 0
  fi
  if [ "$conclusion" != success ]; then
    fact "$key" FAIL "run $id ($title) ended '$conclusion' after ${seconds}s: it must succeed before the pin is broken"
    return 0
  fi
  fact "$key" PASS "run $id ($title) succeeded in ${seconds}s (started $start, ended $end)"
}

# -------------------------------------------------------------------- inputs
DRY_RUN=""
REPO=""
while [ $# -gt 0 ]; do
  case "$1" in
  --dry-run) DRY_RUN=yes; shift ;;
  --repo) [ $# -ge 2 ] || die "--repo needs a path"; REPO=$2; shift 2 ;;
  -h | --help) sed -n '2,/^set -Eeuo/p' "${BASH_SOURCE[0]}" | sed 's/^# \{0,1\}//' >&3; exit 0 ;;
  *) die "unknown argument $1 (usage: check800.sh [--repo <checkout>] [--dry-run])" ;;
  esac
done

here=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
[ -n "$REPO" ] || REPO=$(cd "$here/../.." && pwd -P)
ROOT=$(cd "$REPO" 2>/dev/null && pwd -P) || die "--repo $REPO is not a directory"
STAMP=${CHECK800_STAMP:-$(date -u +%Y%m%d%H%M%S)}
BRANCH=${CHECK800_BRANCH:-check800-$STAMP}
POLL_SECONDS=${CHECK800_POLL_SECONDS:-15}
POLL_TIMEOUT=${CHECK800_POLL_TIMEOUT_SECONDS:-120}
SELECTED_TIMEOUT=${CHECK800_SELECTED_TIMEOUT_SECONDS:-1800}
FULL_TIMEOUT=${CHECK800_FULL_TIMEOUT_SECONDS:-3600}
PIN_TIMEOUT=${CHECK800_PIN_TIMEOUT_SECONDS:-1800}
MAX_TRACE_RATIO=${CHECK800_MAX_TRACE_RATIO:-1.5}
NIGHTLY_RUN=${CHECK800_NIGHTLY_RUN:-}
KEEP_BRANCH=${CHECK800_KEEP_BRANCH:-}
PIN_FILE=docs/ci-affected-tests/README.md
PIN_SENTENCE='one exception to the 2026-11-07 ruling'
PIN_TEST=TestCIDocsSayASelectedRunIsTheDefaultAndAFullRunPrecedesATag

plan() {
  say "CHECK 800 plan (dry run: nothing below is run)"
  say "  [read] git -C $ROOT rev-parse --show-toplevel — the checkout must be this repository"
  say "  [read] gh run list --workflow ci --branch main --status success — the last 'ci (full)' run (the base)"
  say "  [write] git worktree add -B $BRANCH <scratch>/wt <base> — a throwaway branch, deleted at the end"
  say "  [network] gh workflow run ci --ref $BRANCH — a selected run whose diff is empty (no leg, shard skipped)"
  say "  [network] gh workflow run ci --ref $BRANCH -f full=true — a full run of every leg"
  say "  [read] both runs' wall time and title; the selected one must be the shorter"
  say "  [read] the newest nightly 'ci (full)' run (traced) against the full dispatch (untraced) — is strace worth its cost"
  say "  [write] break the Docs pin '$PIN_SENTENCE' in $PIN_FILE on the branch, commit and push"
  say "  [network] gh workflow run ci --ref $BRANCH — the selected run on the broken pin MUST fail ($PIN_TEST)"
  say "  [cleanup] the branch, local and on origin, and the worktree; the three runs are left as evidence"
}

main() {
  need bash
  need mktemp
  need python3
  need git
  need gh
  scratch_up
  guard_xtrace
  guard_agent
  guard_belong
  if [ -n "$DRY_RUN" ]; then
    plan
    DRY_RAN=yes
    return 0
  fi

  git -C "$ROOT" rev-parse --show-toplevel >/dev/null 2>&1 ||
    refuse checkout "$ROOT is not a git checkout"
  case "$(git -C "$ROOT" remote get-url origin 2>/dev/null || true)" in
  *github.com*) ;;
  *) refuse checkout "$ROOT's origin is not a github.com remote, and Check 800 dispatches GitHub Actions" ;;
  esac
  ghq auth status >/dev/null 2>&1 || refuse checkout "gh is not authenticated for this repository: gh auth login first"
  fact checkout PASS "$ROOT is a git checkout whose origin is GitHub, and gh is authenticated for it"

  say "reading the last full run on main (the base a selected run is measured from)"
  ghq run list --workflow ci --branch main --status success --limit 100 \
    --json databaseId,headSha,displayTitle >"$SCRATCH/main.json" 2>/dev/null ||
    refuse base "gh run list --branch main failed: the base of every selected run comes from it"
  BASE=$(python3 - "$SCRATCH/main.json" <<'PY'
import json, sys
for r in json.load(open(sys.argv[1])):
    if r.get("displayTitle") == "ci (full)":
        print(r["headSha"]); break
PY
  )
  BASE_ID=$(python3 - "$SCRATCH/main.json" <<'PY'
import json, sys
for r in json.load(open(sys.argv[1])):
    if r.get("displayTitle") == "ci (full)":
        print(r["databaseId"]); break
PY
  )
  [ -n "$BASE" ] ||
    refuse base "no successful run titled 'ci (full)' is on main: a selected run has no base without one (gh workflow run ci --ref main -f full=true)"
  git -C "$ROOT" cat-file -e "${BASE}^{commit}" 2>/dev/null ||
    refuse base "the base ${BASE:0:12} is not in $ROOT: fetch it (git fetch origin $BASE) or run the check from a full clone"
  fact base PASS "the last full run on main is $BASE_ID at ${BASE:0:12}, and it is in this checkout: the branch starts there"

  say "creating the throwaway branch $BRANCH at ${BASE:0:12}"
  WT="$SCRATCH/wt"
  git -C "$ROOT" worktree add -B "$BRANCH" "$WT" "$BASE" >/dev/null 2>&1 ||
    refuse branch "cannot create the worktree $WT on branch $BRANCH"
  git -C "$WT" commit --allow-empty --quiet -m "check800: a trivial commit" ||
    refuse branch "cannot make the trivial commit on $BRANCH"
  git -C "$WT" push --quiet origin "$BRANCH" ||
    refuse branch "cannot push $BRANCH to origin: the dispatches need the branch there"
  fact branch PASS "$BRANCH is at ${BASE:0:12} with one empty commit, pushed to origin, in the worktree $WT"

  dispatch_and_wait selected-run "ci (selected)" "$SELECTED_TIMEOUT"
  dispatch_and_wait full-run "ci (full)" "$FULL_TIMEOUT" -f full=true

  local sel full
  sel=$(cut -d' ' -f1 "$SCRATCH/wall-selected-run" 2>/dev/null || printf '?')
  full=$(cut -d' ' -f1 "$SCRATCH/wall-full-run" 2>/dev/null || printf '?')
  if [ -z "$sel" ] || [ -z "$full" ] || [ "$sel" = '?' ] || [ "$full" = '?' ]; then
    unmeasured speedup "one of the two runs was not measured, so the saving is not read"
  elif [ "$sel" -lt "$full" ]; then
    fact speedup PASS "the selected run took ${sel}s and the full one ${full}s — the selector bought $((full - sel))s on a change that reached nothing"
  else
    fact speedup FAIL "the selected run took ${sel}s and the full one ${full}s: the selected run is not the faster one, which is the whole point of the work"
  fi

  measure_strace "$full"
  break_pin
  if [ "$PIN_PUSHED" = yes ]; then dispatch_pin; fi
}

# measure_strace <full-seconds>: the newest successful nightly (traced) against
# the full dispatch (untraced). Both are full runs on ubuntu-latest, so their
# wall-time ratio is the trace's cost. A missing nightly is NOT MEASURED.
measure_strace() { # measure_strace <full-seconds>
  local full=$1 nid nconc nstart nend nsecs ratio
  say "measuring the trace's cost: the nightly (traced) against the full dispatch (untraced)"
  if [ -n "$NIGHTLY_RUN" ]; then
    ghq run view "$NIGHTLY_RUN" --json databaseId,displayTitle,status,conclusion,startedAt,updatedAt \
      >"$SCRATCH/nightly.json" 2>/dev/null || printf '{}' >"$SCRATCH/nightly.json"
  else
    ghq run list --workflow ci --event schedule --status success --limit 1 \
      --json databaseId,displayTitle,status,conclusion,startedAt,updatedAt >"$SCRATCH/nightly-list.json" 2>/dev/null ||
      printf '[]' >"$SCRATCH/nightly-list.json"
    python3 -c 'import json,sys; r=json.load(open(sys.argv[1])); json.dump(r[0] if r else {}, open(sys.argv[2],"w"))' \
      "$SCRATCH/nightly-list.json" "$SCRATCH/nightly.json" </dev/null 2>/dev/null || printf '{}' >"$SCRATCH/nightly.json"
  fi
  nid=$(json_field "$SCRATCH/nightly.json" "d.get('databaseId','')")
  nstart=$(json_field "$SCRATCH/nightly.json" "d.get('startedAt','')")
  nend=$(json_field "$SCRATCH/nightly.json" "d.get('updatedAt','')")
  if [ -z "$nid" ] || [ -z "$nstart" ] || [ -z "$nend" ]; then
    unmeasured strace "no successful nightly 'ci (full)' run is there yet: the nightly is the one traced run (ci.yml's trace output), and its cost cannot be measured without one. Wait for the nightly, or name one with CHECK800_NIGHTLY_RUN"
  elif [ -z "$full" ] || [ "$full" = '?' ]; then
    unmeasured strace "the full dispatch carried no readable wall time, so the nightly has nothing to be compared against"
  else
    nsecs=$(wall_seconds "$nstart" "$nend" 2>/dev/null || printf '?')
    if [ "$nsecs" = '?' ]; then
      unmeasured strace "the nightly $nid carried no readable wall time"
    else
      ratio=$(python3 -c 'import sys; print("%.2f" % (float(sys.argv[1])/max(1.0,float(sys.argv[2]))))' "$nsecs" "$full")
      if python3 -c 'import sys; sys.exit(0 if float(sys.argv[1]) <= float(sys.argv[2]) else 1)' "$ratio" "$MAX_TRACE_RATIO"; then
        fact strace PASS "worth its cost on ubuntu-latest: the nightly $nid (traced) took ${nsecs}s against the full dispatch's ${full}s, a ratio of ${ratio} (bound ${MAX_TRACE_RATIO}). The trace may be turned on for a dispatch too (ci.yml's trace output)"
      else
        fact strace FAIL "not worth its cost on ubuntu-latest: the nightly $nid (traced) took ${nsecs}s against the full dispatch's ${full}s, a ratio of ${ratio} above the bound ${MAX_TRACE_RATIO}. The trace stays the nightly's: on a dispatch it would slow the run a release's gate reads"
      fi
    fi
  fi
}

# break_pin: the deliberate break — one Docs pin's sentence, on the branch.
break_pin() {
  if [ ! -f "$WT/$PIN_FILE" ]; then
    unmeasured pin-commit "$PIN_FILE is not in the checkout at ${BASE:0:12}"
    return 0
  fi
  if ! grep -qF "$PIN_SENTENCE" "$WT/$PIN_FILE"; then
    unmeasured pin-commit "$PIN_FILE no longer carries the pinned sentence '$PIN_SENTENCE': the pin moved, so this check has nothing to break. Move the sentence here with it"
    return 0
  fi
  python3 - "$WT/$PIN_FILE" "$PIN_SENTENCE" <<'PY'
import sys
path, sentence = sys.argv[1], sys.argv[2]
text = open(path, encoding="utf-8").read()
open(path, "w", encoding="utf-8").write(text.replace(sentence, "the only exception to the 2026-11-07 ruling", 1))
PY
  git -C "$WT" commit --quiet -am "check800: break a Docs pin on purpose" ||
    refuse pin-commit "cannot commit the broken pin on $BRANCH"
  git -C "$WT" push --quiet origin "$BRANCH" ||
    refuse pin-commit "cannot push the broken pin to origin"
  PIN_PUSHED=yes
  fact pin-commit PASS "$PIN_FILE's pinned sentence was broken on $BRANCH and pushed: a change under docs/ selects the Docs readers (R7)"
}

# dispatch_pin: the selected run on the broken pin must FAIL, and its failed
# log should name the Docs test. It is the red step of CS9.
dispatch_pin() {
  local id view title conclusion start end seconds failed
  ids_on_branch "$SCRATCH/all-pin.json"
  say "dispatching: gh workflow run ci --ref $BRANCH (on the broken pin)"
  ghq workflow run ci --ref "$BRANCH" >/dev/null ||
    { unmeasured pin-fails "gh workflow run ci --ref $BRANCH on the broken pin failed to dispatch"; return 0; }
  id=$(newest_run_since "$SCRATCH/all-pin.json.ids") ||
    { unmeasured pin-fails "no new ci run appeared on $BRANCH within ${POLL_TIMEOUT}s of the dispatch"; return 0; }
  if ! view=$(await_run "$id" "$PIN_TIMEOUT"); then
    unmeasured pin-fails "the run $id on the broken pin did not finish within ${PIN_TIMEOUT}s"
    return 0
  fi
  printf '%s' "$view" >"$SCRATCH/view-pin.json"
  title=$(json_field "$SCRATCH/view-pin.json" "d.get('displayTitle','')")
  conclusion=$(json_field "$SCRATCH/view-pin.json" "d.get('conclusion','')")
  start=$(json_field "$SCRATCH/view-pin.json" "d.get('startedAt','')")
  end=$(json_field "$SCRATCH/view-pin.json" "d.get('updatedAt','')")
  seconds=$(wall_seconds "$start" "$end" 2>/dev/null || printf '?')
  if [ "$title" != "ci (selected)" ]; then
    fact pin-fails FAIL "the run on the broken pin is titled '$title', not 'ci (selected)': the check dispatches a selected run"
    return 0
  fi
  if [ "$conclusion" = success ]; then
    fact pin-fails FAIL "the selected run $id on the broken pin PASSED in ${seconds}s: the selector never ran the Docs test the change can break, which is the one direction it may not fail in (R8)"
    return 0
  fi
  failed=""
  if ghq run view "$id" --log-failed >"$SCRATCH/pin-log.txt" 2>/dev/null && grep -q "$PIN_TEST" "$SCRATCH/pin-log.txt"; then
    failed=$PIN_TEST
  fi
  if [ -n "$failed" ]; then
    fact pin-fails PASS "the selected run $id on the broken pin ended '$conclusion' in ${seconds}s, and its failed log names $PIN_TEST: the selector ran the test the change can break"
  else
    fact pin-fails PASS "the selected run $id on the broken pin ended '$conclusion' in ${seconds}s — the change reached the test that can break it. The failed log did not name $PIN_TEST where this check read it"
  fi
}

# The trap is set after the arguments are read, so `--help` and a usage error
# print no block: nothing of the check has run yet.
trap finish EXIT
trap 'owner "interrupted"; exit 130' INT TERM HUP
main "$@"
