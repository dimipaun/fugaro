#!/usr/bin/env bash
# Tests for scripts/live-checks/check800.sh, against a fake `gh` on PATH and a
# real git repository whose `origin` is a bare repository inside the case's own
# directory: nothing here reaches the network, no GitHub API is called and no
# workflow run is dispatched. The check's whole subject IS dispatches, so the
# fake `gh` is a small Actions server of its own -- it keeps a list of runs
# (`runs.json`), answers the check's `run list` and `run view` reads out of it,
# and appends exactly the run a `workflow run` dispatch would create: its id,
# its title, its times and its conclusion, all from the case's own knobs. So a
# case can say what a selected run, a full run, a nightly and a run on the
# broken pin each did, and the block's rows are about a run the fake really
# recorded rather than about a canned string.
#
# The bare repository is laid out under a path that contains `github.com`
# (`<case>/github.com/acme/fugaro.git`), which is what the check's own origin
# guard reads -- a local path, so every push and `ls-remote` the check makes is
# hermetic, and the branch it deletes is really deleted.
#
# Usage: bash scripts/live-checks/check800_test.sh
set -euo pipefail

here=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
script=$here/check800.sh
work=$(mktemp -d)
cleanup_all() {
  if [ -n "${CHECK800_TEST_KEEP:-}" ]; then
    echo "kept: $work" >&2
  else
    chmod -R u+rwX "$work" 2>/dev/null || true
    rm -rf "$work"
  fi
}
trap cleanup_all EXIT

failures=0
fail() {
  echo "FAIL: $*" >&2
  failures=$((failures + 1))
}
expect_contains() { # haystack needle what
  case "$1" in
  *"$2"*) ;;
  *) fail "$3: expected to contain '$2'; got: $(printf '%s' "$1" | head -c "${CHECK800_TEST_HEAD:-3000}")" ;;
  esac
}
expect_absent() { # haystack needle what
  case "$1" in
  *"$2"*) fail "$3: found '$2' where it must never appear" ;;
  esac
}
expect_status() { # status want what
  [ "$1" = "$2" ] || fail "$3: expected exit $2, got $1"
}
expect_row() { # key needle what
  local row
  row=$(printf '%s\n' "$out" | grep -m1 "^FACT $1: " || true)
  if [ -z "$row" ]; then
    fail "$3: the block carries no FACT $1 row"
    return 0
  fi
  expect_contains "$row" "$2" "$3"
}
expect_pass_row() { # key what
  expect_row "$1" "PASS" "$2"
}
expect_no_fail() { # what
  if grep -q ': FAIL — ' <<<"$out"; then
    fail "$1: a row failed: $(printf '%s\n' "$out" | grep ': FAIL — ' | head -n 3)"
  fi
}
assert_branch_gone() { # DIR what
  local refs
  refs=$(git -C "$1/repo" ls-remote --heads origin "check800-test" 2>/dev/null || true)
  [ -z "$refs" ] || fail "$2: the branch check800-test is still on origin"
  if git -C "$1/repo" show-ref --verify --quiet refs/heads/check800-test; then
    fail "$2: the local branch check800-test is still there"
  fi
  return 0
}
assert_scratch_removed() { # what
  [ -n "$scratch" ] || {
    fail "$2: the check named no scratch directory"
    return 0
  }
  [ ! -e "$scratch" ] || fail "$2: the scratch directory $scratch is still there"
}

# Every fact key the run's block must carry, whatever it measured.
BLOCK_KEYS=(xtrace agent-session belong checkout base branch selected-run
  full-run speedup strace pin-commit pin-fails branch-removed restore)
PIN_TEST=TestCIDocsSayASelectedRunIsTheDefaultAndAFullRunPrecedesATag
PIN_SENTENCE='one exception to the 2026-11-07 ruling'
BRANCH=check800-test

# --------------------------------------------------------------------- fakes
write_fakes() { # dir
  mkdir -p "$1/bin"
  cat >"$1/bin/gh" <<'GH_EOF'
#!/usr/bin/env python3
# The fake gh for check800.sh's test: a tiny Actions server. A `workflow run`
# dispatch appends a run; the `run list` and `run view` reads answer out of the
# list. Every call is recorded, and every knob is a file in FAKE800_DIR.
import json
import os
import sys
from datetime import datetime, timezone

D = os.environ["FAKE800_DIR"]


def knob(name):
    return os.path.exists(os.path.join(D, name))


def val(name, default):
    try:
        with open(os.path.join(D, name)) as fh:
            return fh.read().strip()
    except OSError:
        return default


def note(text):
    with open(os.path.join(D, "gh.calls"), "a") as fh:
        fh.write(text + "\n")


def rfc(epoch):
    return datetime.fromtimestamp(epoch, timezone.utc).strftime("%Y-%m-%dT%H:%M:%SZ")


def load():
    with open(os.path.join(D, "runs.json")) as fh:
        return json.load(fh)


def save(runs):
    with open(os.path.join(D, "runs.json"), "w") as fh:
        json.dump(runs, fh, indent=1)


def option(argv, name):
    return [argv[i + 1] for i, a in enumerate(argv) if a == name and i + 1 < len(argv)]


def counter(name, start):
    path = os.path.join(D, name)
    try:
        with open(path) as fh:
            n = int(fh.read().strip() or start)
    except (OSError, ValueError):
        n = start
    with open(path, "w") as fh:
        fh.write("%d\n" % (n + 1))
    return n


def dispatch(argv):
    if knob("dispatch-fail"):
        sys.stderr.write("gh: the dispatch was refused\n")
        sys.exit(1)
    ref = (option(argv, "--ref") or ["main"])[0]
    full = False
    for i, a in enumerate(argv):
        if a == "-f" and i + 1 < len(argv) and argv[i + 1].startswith("full="):
            full = argv[i + 1].split("=", 1)[1] == "true"
    kind = "full" if full else ("pin" if counter("selected-seq", 1) > 1 else "selected")
    title = val("title-" + kind, "ci (full)" if kind == "full" else "ci (selected)")
    conclusion = val("conclusion-" + kind, "failure" if kind == "pin" else "success")
    seconds = int(val("wall-" + kind, {"full": "600", "selected": "120", "pin": "30"}[kind]))
    start = {"full": 1700100000, "selected": 1700000000, "pin": 1700200000}[kind]
    rid = counter("next-id", 1000)
    runs = load()
    runs.append({
        "databaseId": rid, "headSha": "0" * 40, "displayTitle": title,
        "status": "completed", "conclusion": conclusion, "startedAt": rfc(start),
        "updatedAt": rfc(start + seconds), "event": "workflow_dispatch", "branch": ref,
    })
    save(runs)


def main(argv):
    note("gh " + " ".join(argv))
    if argv[:2] == ["auth", "status"]:
        sys.exit(1 if knob("no-auth") else 0)
    if argv[:2] == ["workflow", "run"]:
        dispatch(argv)
        return
    if argv[:2] == ["run", "list"]:
        if knob("run-list-fail"):
            sys.stderr.write("gh: the run list could not be read\n")
            sys.exit(1)
        runs = load()
        for b in option(argv, "--branch"):
            runs = [r for r in runs if r.get("branch") == b]
        for e in option(argv, "--event"):
            runs = [r for r in runs if r.get("event") == e]
        if "success" in option(argv, "--status"):
            runs = [r for r in runs if r.get("conclusion") == "success"]
        runs.sort(key=lambda r: r["databaseId"], reverse=True)
        limits = option(argv, "--limit")
        if limits:
            runs = runs[: int(limits[0])]
        json.dump(runs, sys.stdout)
        return
    if argv[:2] == ["run", "view"]:
        rid = argv[2] if len(argv) > 2 else ""
        run = next((r for r in load() if str(r["databaseId"]) == rid), None)
        if run is None:
            sys.stderr.write("gh: no run %s\n" % rid)
            sys.exit(1)
        if "--log-failed" in argv:
            if knob("log-no-test"):
                print("the selected run failed in a step that never reached the Docs test")
            else:
                print("%s: FAIL" % os.environ.get("FAKE800_PIN_TEST", "TestDocsPin"))
            return
        json.dump(run, sys.stdout)
        return
    sys.stderr.write("fake gh: unhandled: %s\n" % " ".join(argv))
    sys.exit(64)


main(sys.argv[1:])
GH_EOF
  chmod +x "$1/bin/gh"
}

# ------------------------------------------------------------------ the tree
# make_repo DIR [--no-pin]: a real repository whose origin is a bare repository
# under a `github.com` path, so the check's origin guard passes and every push
# is local. It prints the head sha.
make_repo() { # make_repo DIR [--no-pin]
  local dir=$1 want_pin=yes
  [ "${2:-}" = "--no-pin" ] && want_pin=no
  mkdir -p "$dir/github.com/acme"
  git init -q --bare "$dir/github.com/acme/fugaro.git"
  git -C "$dir/github.com/acme/fugaro.git" symbolic-ref HEAD refs/heads/main
  git init -q "$dir/repo"
  git -C "$dir/repo" config user.email "check800@example.invalid"
  git -C "$dir/repo" config user.name "Check 800"
  mkdir -p "$dir/repo/docs/ci-affected-tests"
  if [ "$want_pin" = yes ]; then
    printf 'A selected run is the default, with %s.\n' "$PIN_SENTENCE" >"$dir/repo/docs/ci-affected-tests/README.md"
  else
    printf 'A selected run is the default.\n' >"$dir/repo/docs/ci-affected-tests/README.md"
  fi
  printf 'package docs\n' >"$dir/repo/docs/ci-affected-tests/notes.txt"
  git -C "$dir/repo" add -A
  git -C "$dir/repo" commit -qm "init"
  git -C "$dir/repo" remote add origin "$dir/github.com/acme/fugaro.git"
  git -C "$dir/repo" push -q origin HEAD:main
  git -C "$dir/repo" rev-parse HEAD
}

# prepare DIR [--no-pin] [--no-main-full] [--base-unknown] [--no-nightly]
prepare() { # prepare DIR [opts]
  local dir=$1
  shift
  rm -rf "$dir"
  mkdir -p "$dir/bin" "$dir/logs" "$dir/tmp" "$dir/home" "$dir/repo"
  : >"$dir/gh.calls"
  write_fakes "$dir"
  local base
  base=$(make_repo "$dir" "$@")
  local no_main_full=no base_unknown=no no_nightly=no
  for o in "$@"; do
    case "$o" in
    --no-main-full) no_main_full=yes ;;
    --base-unknown) base_unknown=yes ;;
    --no-nightly) no_nightly=yes ;;
    esac
  done
  BASE_SHA=$base
  python3 - "$dir" "$base" "$no_main_full" "$base_unknown" "$no_nightly" <<'PY'
import json, os, sys
from datetime import datetime, timezone

d, base, no_main_full, base_unknown, no_nightly = sys.argv[1:6]


def rfc(epoch):
    return datetime.fromtimestamp(epoch, timezone.utc).strftime("%Y-%m-%dT%H:%M:%SZ")


head = "0" * 40 if base_unknown == "yes" else base
runs = []
if no_main_full != "yes":
    # The last full run on main, and a NEWER selected run on main beside it:
    # the base is picked by its title, not by being the newest run.
    runs.append({"databaseId": 100, "headSha": head, "displayTitle": "ci (full)",
                 "status": "completed", "conclusion": "success",
                 "startedAt": rfc(1699000000), "updatedAt": rfc(1699006000),
                 "event": "push", "branch": "main"})
runs.append({"databaseId": 101, "headSha": "1" * 40, "displayTitle": "ci (selected)",
             "status": "completed", "conclusion": "success",
             "startedAt": rfc(1699500000), "updatedAt": rfc(1699500100),
             "event": "push", "branch": "main"})
if no_nightly != "yes":
    nightly = int(os.environ.get("FAKE800_NIGHTLY_SECONDS", "660"))
    runs.append({"databaseId": 200, "headSha": head, "displayTitle": "ci (full)",
                 "status": "completed", "conclusion": "success",
                 "startedAt": rfc(1699800000), "updatedAt": rfc(1699800000 + nightly),
                 "event": "schedule", "branch": "main"})
json.dump(runs, open(os.path.join(d, "runs.json"), "w"), indent=1)
PY
}

# ------------------------------------------------------------------ the harness
out=""
err=""
status=0
scratch=""
BASE_SHA=""

run_check() { # run_check DIR [ENV=...]... [-- ARGS...]
  local dir=$1
  shift
  local envs=() args=()
  while [ $# -gt 0 ] && [ "$1" != "--" ]; do
    envs+=("$1")
    shift
  done
  if [ "${1:-}" = "--" ]; then
    shift
    args=("$@")
  fi
  : >"$dir/gh.calls"
  rm -f "$dir/selected-seq" "$dir/next-id"
  status=0
  local bashargs=()
  case "${args[0]:-}" in
  -x | --xtrace) bashargs=(-x); args=("${args[@]:1}") ;;
  esac
  # The agent markers are dropped from this test's own environment: the suite
  # that runs this file may itself be started from an agent's session.
  env -u CLAUDECODE -u CLAUDE_CODE_ENTRYPOINT -u CLAUDE_CODE_REMOTE -u CURSOR_AGENT -u AI_AGENT \
    -u XDG_CONFIG_HOME -u FUGARO_PROJECT -u FUGARO_CONFIG \
    PATH="$dir/bin:$PATH" HOME="$dir/home" TMPDIR="$dir/tmp" \
    FAKE800_DIR="$dir" FAKE800_PIN_TEST="$PIN_TEST" \
    CHECK800_BRANCH="$BRANCH" CHECK800_POLL_SECONDS=1 \
    CHECK800_POLL_TIMEOUT_SECONDS=3 CHECK800_SELECTED_TIMEOUT_SECONDS=5 \
    CHECK800_FULL_TIMEOUT_SECONDS=5 CHECK800_PIN_TIMEOUT_SECONDS=5 \
    ${envs[@]+"${envs[@]}"} \
    bash ${bashargs[@]+"${bashargs[@]}"} "$script" --repo "$dir/repo" \
    ${args[@]+"${args[@]}"} >"$dir/out" 2>"$dir/err" || status=$?
  out=$(cat "$dir/out")
  err=$(cat "$dir/err")
  scratch=$(sed -n 's/^check800\.sh: scratch directory: \([^ ]*\).*/\1/p' "$dir/err" | head -n 1)
  if [ -n "${CHECK800_TEST_DUMP:-}" ]; then printf -- '--- %s (exit %s)\n%s\n%s\n' "$dir" "$status" "$out" "$err" >&2; fi
}

gh_calls() { cat "$1/gh.calls" 2>/dev/null || true; }

t() {
  local i=$test_index
  test_index=$((test_index + 1))
  if [ -n "${CHECK_TEST_ONLY:-}" ]; then
    [ "$1" = "$CHECK_TEST_ONLY" ] || return 0
  elif [ -n "${CHECK_TEST_SHARD:-}" ]; then
    [ $((i % ${CHECK_TEST_SHARD#*/})) -eq "${CHECK_TEST_SHARD%/*}" ] || return 0
  fi
  "$1"
}

# --------------------------------------------------------------- the cases
test_help() {
  local dir=$work/help
  prepare "$dir"
  run_check "$dir" -- --help
  expect_status "$status" 0 "--help"
  expect_contains "$out" "Check 800" "--help: the check it documents"
  expect_contains "$out" "--dry-run" "--help: the flags"
  expect_absent "$out" "FACT " "--help: no block is printed"
  [ ! -s "$dir/gh.calls" ] || fail "--help: gh was called"
  [ -z "$scratch" ] || fail "--help: it made a scratch directory"
}

test_dry_run() {
  local dir=$work/dry
  prepare "$dir"
  run_check "$dir" -- --dry-run
  expect_status "$status" 0 "--dry-run"
  expect_contains "$err" "gh workflow run ci --ref" "--dry-run: the plan names the dispatches"
  expect_contains "$err" "-f full=true" "--dry-run: the plan names the full run"
  expect_absent "$out" "FACT " "--dry-run: no block is printed"
  [ ! -s "$dir/gh.calls" ] || fail "--dry-run: gh was called"
  assert_scratch_removed "--dry-run"
  assert_branch_gone "$dir" "--dry-run"
}

test_the_whole_check_passes() {
  local dir=$work/pass
  prepare "$dir"
  run_check "$dir"
  expect_status "$status" 0 "the whole check"
  expect_no_fail "the whole check"
  expect_pass_row selected-run "the whole check: the selected run"
  expect_pass_row full-run "the whole check: the full run"
  expect_pass_row speedup "the whole check: the saving"
  expect_pass_row strace "the whole check: the trace's cost"
  expect_pass_row pin-commit "the whole check: the broken pin"
  expect_pass_row pin-fails "the whole check: the red step"
  expect_pass_row branch-removed "the whole check: the branch"
  expect_pass_row restore "the whole check: the scratch directory"
  expect_row pin-fails "$PIN_TEST" "the whole check: the failed log names the Docs test"
  assert_branch_gone "$dir" "the whole check"
  assert_scratch_removed "the whole check"
}

test_the_block_carries_every_key() {
  local dir=$work/keys
  prepare "$dir"
  run_check "$dir"
  local key
  for key in "${BLOCK_KEYS[@]}"; do
    grep -q "^FACT $key: " <<<"$out" || fail "the block has no FACT $key row (exit $status): $(printf %s "$err" | tail -n 5)"
  done
}

test_a_selected_run_that_is_not_the_faster_is_a_finding() {
  local dir=$work/slow-selected
  prepare "$dir"
  printf '900' >"$dir/wall-selected"
  run_check "$dir"
  expect_status "$status" 1 "a slow selected run"
  expect_row speedup "FAIL" "a slow selected run: the row is a finding"
  assert_branch_gone "$dir" "a slow selected run"
}

test_a_run_titled_wrong_is_a_finding() {
  local dir=$work/wrong-title
  prepare "$dir"
  printf 'ci (selected)' >"$dir/title-full"
  run_check "$dir"
  expect_status "$status" 1 "a full run titled wrong"
  expect_row full-run "FAIL" "a full run titled wrong: the row is a finding"
  expect_row full-run "not 'ci (full)'" "a full run titled wrong: the row names the title"
}

test_a_selected_run_that_fails_is_a_finding() {
  local dir=$work/failed-selected
  prepare "$dir"
  printf 'failure' >"$dir/conclusion-selected"
  run_check "$dir"
  expect_status "$status" 1 "a selected run that fails"
  expect_row selected-run "FAIL" "a selected run that fails: the row is a finding"
}

test_no_full_run_on_main_is_refused() {
  local dir=$work/no-base
  prepare "$dir" --no-main-full --no-nightly
  run_check "$dir"
  expect_status "$status" 2 "no full run on main"
  expect_row base "FAIL" "no full run on main: the base row is a refusal"
  expect_row base "ci (full)" "no full run on main: the row names the title it looked for"
  expect_row selected-run "not reached" "no full run on main: nothing was dispatched"
  if grep -q '^gh workflow run' "$dir/gh.calls"; then
    fail "no full run on main: a run was dispatched"
  fi
  assert_branch_gone "$dir" "no full run on main"
}

test_a_base_that_is_not_in_the_checkout_is_refused() {
  local dir=$work/base-unknown
  prepare "$dir" --base-unknown
  run_check "$dir"
  expect_status "$status" 2 "a base that is not in the checkout"
  expect_row base "FAIL" "a base that is not in the checkout: the row is a refusal"
  expect_row base "git fetch" "a base that is not in the checkout: the fix is named"
}

test_strace_not_worth_its_cost_is_a_finding() {
  local dir=$work/trace-costly
  FAKE800_NIGHTLY_SECONDS=1200 prepare "$dir"
  run_check "$dir"
  expect_status "$status" 1 "a trace that is not worth its cost"
  expect_row strace "FAIL" "a trace that is not worth its cost: the row is a finding"
  expect_row strace "not worth" "a trace that is not worth its cost: the row says so"
}

test_no_nightly_is_not_measured() {
  local dir=$work/no-nightly
  prepare "$dir" --no-nightly
  run_check "$dir"
  expect_status "$status" 2 "no nightly"
  expect_row strace "NOT MEASURED" "no nightly: the row is not measured"
  expect_pass_row pin-fails "no nightly: the red step still runs"
  assert_branch_gone "$dir" "no nightly"
}

test_a_pin_that_passes_is_a_finding() {
  local dir=$work/pin-passes
  prepare "$dir"
  printf 'success' >"$dir/conclusion-pin"
  run_check "$dir"
  expect_status "$status" 1 "a pin the selected run did not catch"
  expect_row pin-fails "FAIL" "a pin the selected run did not catch: the row is a finding"
  expect_row pin-fails "PASSED" "a pin the selected run did not catch: the row says the run passed"
}

test_a_pin_the_readme_no_longer_carries_is_not_measured() {
  local dir=$work/pin-moved
  prepare "$dir" --no-pin
  run_check "$dir"
  expect_status "$status" 2 "a pin the README no longer carries"
  expect_row pin-commit "NOT MEASURED" "a pin the README no longer carries: the row is not measured"
  expect_row pin-fails "not reached" "a pin the README no longer carries: the red step is not run"
}

test_a_failed_log_that_does_not_name_the_test_still_passes() {
  local dir=$work/log-quiet
  prepare "$dir"
  : >"$dir/log-no-test"
  run_check "$dir"
  expect_status "$status" 0 "a failed log that names no test"
  expect_pass_row pin-fails "a failed log that names no test: the run still failed the change"
}

test_a_coding_agents_session_is_refused() {
  local dir=$work/agent
  prepare "$dir"
  run_check "$dir" CLAUDECODE=1
  expect_status "$status" 2 "an agent's session"
  expect_row agent-session "FAIL" "an agent's session: the guard row is a refusal"
  expect_row agent-session "CLAUDECODE" "an agent's session: the row names the marker"
  [ ! -s "$dir/gh.calls" ] || fail "an agent's session: gh was called"
  assert_branch_gone "$dir" "an agent's session"
}

test_xtrace_is_refused() {
  local dir=$work/xtrace
  prepare "$dir"
  run_check "$dir" -- --xtrace
  expect_status "$status" 2 "a traced shell"
  expect_row xtrace "FAIL" "a traced shell: the guard row is a refusal"
  expect_row xtrace "tracing" "a traced shell: the row names the cause"
}

test_belong_is_refused() {
  local dir=$work/belong-800
  prepare "$dir"
  run_check "$dir"
  expect_status "$status" 2 "belong"
  expect_row belong "FAIL" "belong: the guard row is a refusal"
  [ ! -s "$dir/gh.calls" ] || fail "belong: gh was called"
}

test_an_unauthenticated_gh_is_refused() {
  local dir=$work/no-auth
  prepare "$dir"
  : >"$dir/no-auth"
  run_check "$dir"
  expect_status "$status" 2 "an unauthenticated gh"
  expect_row checkout "FAIL" "an unauthenticated gh: the row is a refusal"
  expect_row checkout "gh auth login" "an unauthenticated gh: the fix is named"
  assert_branch_gone "$dir" "an unauthenticated gh"
}

test_an_unknown_flag_is_refused() {
  local dir=$work/usage
  prepare "$dir"
  run_check "$dir" -- --nonsense
  expect_status "$status" 2 "an unknown flag"
  expect_contains "$err" "unknown argument" "an unknown flag: the message"
  [ ! -s "$dir/gh.calls" ] || fail "an unknown flag: gh was called"
}

test_the_worktree_is_removed_on_the_way_out() {
  local dir=$work/worktree
  prepare "$dir"
  printf '900' >"$dir/wall-selected"
  run_check "$dir"
  expect_status "$status" 1 "a finding on the way out"
  expect_pass_row branch-removed "a finding on the way out: the branch is still removed"
  expect_pass_row restore "a finding on the way out: the scratch directory is gone"
  assert_branch_gone "$dir" "a finding on the way out"
  assert_scratch_removed "a finding on the way out"
  [ -z "$(git -C "$dir/repo" worktree list | grep -v "^$dir/repo " || true)" ] ||
    fail "a finding on the way out: a worktree is still registered"
}

# Sharding, so the package's Go test can run the tests of this file side by
# side: CHECK_TEST_SHARD="i/n" runs every n-th test starting at i, and
# CHECK_TEST_ONLY=name runs that one test alone. Neither set: all run.
test_index=0
t test_help
t test_dry_run
t test_the_whole_check_passes
t test_the_block_carries_every_key
t test_a_selected_run_that_is_not_the_faster_is_a_finding
t test_a_run_titled_wrong_is_a_finding
t test_a_selected_run_that_fails_is_a_finding
t test_no_full_run_on_main_is_refused
t test_a_base_that_is_not_in_the_checkout_is_refused
t test_strace_not_worth_its_cost_is_a_finding
t test_no_nightly_is_not_measured
t test_a_pin_that_passes_is_a_finding
t test_a_pin_the_readme_no_longer_carries_is_not_measured
t test_a_failed_log_that_does_not_name_the_test_still_passes
t test_a_coding_agents_session_is_refused
t test_xtrace_is_refused
t test_belong_is_refused
t test_an_unauthenticated_gh_is_refused
t test_an_unknown_flag_is_refused
t test_the_worktree_is_removed_on_the_way_out

if [ "$failures" -ne 0 ]; then
  echo "check800_test: $failures failure(s)" >&2
  exit 1
fi
echo "check800_test: all tests passed" >&2
