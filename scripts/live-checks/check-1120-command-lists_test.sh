#!/usr/bin/env bash
# Tests for scripts/live-checks/check-1120-command-lists.sh. NOTHING here is a
# cloud, a project, an installation or a repository that matters: every case
# builds a REAL local git checkout in a temporary directory and drives the check
# against a fake `fugaro` (and, for step 5, a fake pre-release binary) on PATH
# whose answers the case owns. No case can spend anything or reach anything,
# because the only thing that would reach the cloud is `fugaro`, and here that
# is a script in $work.
#
# The readings are the point. Check 1120 asks five questions of one release:
# does the notice reach all three surfaces, does a version-1 command still run
# unchanged, does a three-item list run every item, does a failing first item
# stop there, and does a pre-release binary refuse a version-2 file. So the cases
# that matter are the ones where a reading is bent: a surface that stays silent,
# a version-1 command that fails, a loader whose join runs only the first item
# and one that does not stop, a good layer this CLI refuses, a pre-release binary
# that accepts the file instead of refusing it, and a --old-cli that is really
# the installed CLI (or that answers nothing), which step 5 must refuse before it
# attempts a launch. A checkout that is not a work tree, a project naming belong,
# and an agent's session are STOPs.
#
# Usage: bash scripts/live-checks/check-1120-command-lists_test.sh
set -euo pipefail

here=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
script=$here/check-1120-command-lists.sh
work=$(mktemp -d)
cleanup_all() {
  if [ -n "${CHECK1120_TEST_KEEP:-}" ]; then echo "kept: $work" >&2; else rm -rf "$work"; fi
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
  *) fail "$3: expected to contain '$2'; got: $(printf '%s' "$1" | head -c "${CHECK1120_TEST_HEAD:-1600}")" ;;
  esac
}
expect_not_contains() { # haystack needle what
  case "$1" in
  *"$2"*) fail "$3: expected NOT to contain '$2'" ;;
  esac
}
expect_status() { # status want what
  [ "$1" = "$2" ] || fail "$3: expected exit $2, got $1"
}
expect_row() { # out key state what
  if printf '%s\n' "$1" | awk -v k="$2" -v s="$3" '$1 == k && $2 == s { found = 1 } END { exit !found }'; then
    return 0
  fi
  fail "$4: expected the row '$2' to read $3; got: $(printf '%s' "$1" | head -c "${CHECK1120_TEST_HEAD:-1600}")"
}

# ------------------------------------------------------------------ the fakes

fakebin=$work/bin
mkdir -p "$fakebin"

cat >"$fakebin/fugaro" <<'FAKE'
#!/usr/bin/env bash
set -euo pipefail
printf 'fugaro %s (in %s)\n' "$*" "$PWD" >>"${FAKE1120_LOG:?}"
dir=${FAKE1120_DIR:?}
case "${1:-}" in
version)
  cat "$dir/version"
  ;;
doctor)
  if [ "${2:-}" = "--json" ]; then cat "$dir/doctor.json"; [ ! -f "$dir/doctor.rc" ] || exit "$(cat "$dir/doctor.rc")"; else cat "$dir/doctor.txt"; fi
  ;;
update)
  cat "$dir/update.txt" 2>/dev/null || true
  exit "$(cat "$dir/update.status" 2>/dev/null || printf 0)"
  ;;
validate)
  file=""
  layer=""
  while [ $# -gt 0 ]; do
    case "$1" in
    --project-layer)
      layer=$2
      shift 2
      ;;
    --offline | --json) shift ;;
    *)
      file=$1
      shift
      ;;
    esac
  done
  if [ -n "$layer" ]; then key=$(basename "$layer"); else key=$(basename "$(dirname "$file")"); fi
  [ -f "$dir/validate-$key.out" ] && cat "$dir/validate-$key.out"
  [ -f "$dir/validate-$key.err" ] && cat "$dir/validate-$key.err" >&2
  exit "$(cat "$dir/validate-$key.status" 2>/dev/null || printf 0)"
  ;;
config)
  cat "$dir/config-$(basename "$PWD").json"
  ;;
*)
  printf 'fake fugaro: unexpected verb %s\n' "${1:-<none>}" >&2
  exit 64
  ;;
esac
FAKE
chmod +x "$fakebin/fugaro"

# A pre-release binary: by default it refuses the version-2 file exactly as the
# release before the one that reads version 2 does; OLD1120_ACCEPTS=yes bends it
# into a binary that launches anyway, which the check must not read as a refusal.
# It answers `version` with OLD1120_VERSION (0.39.1, from before the release) so
# the check's guard can tell it from the installed CLI; `none` makes it answer
# nothing, and OLD1120_VERSION=0.40.0 makes it report the installed CLI's own
# version — the mistyped `--old-cli` the guard exists to catch.
cat >"$fakebin/oldfugaro" <<'FAKE'
#!/usr/bin/env bash
set -euo pipefail
printf 'oldfugaro %s (in %s)\n' "$*" "$PWD" >>"${FAKE1120_LOG:?}"
if [ "${1:-}" = version ]; then
  if [ "${OLD1120_VERSION:-0.39.1}" = none ]; then exit 1; fi
  printf '%s\n' "${OLD1120_VERSION:-0.39.1}"
  exit 0
fi
if [ "${OLD1120_ACCEPTS:-}" = yes ]; then
  printf 'launched a run\n'
  exit 0
fi
printf 'fugaro.yaml has 1 problem(s), see fugaro validate:\n  version: is 2, newer than the 1 this release reads: run `brew upgrade`\n' >&2
exit 1
FAKE
chmod +x "$fakebin/oldfugaro"

# --------------------------------------------------------------- the fixtures

# The line T7's surfaces print for a version-1 file, and the refusal text a
# pre-release binary brings. Both are the release's own words, quoted here so a
# case can assert on them.
NOTICE='fugaro.yaml is version 1: write version: 2, commands as lists (build: [make])'

# The join R1 builds, written out so a case hands the check the exact text the
# real loader would build for the fixture it writes (a one-item list is its item
# verbatim; a longer one puts `eval '<item>'` on its own line with the return
# check between items).
JOIN_TWO='eval '"'"'echo ONE'"'"'
__fugaro_rc=$?; [ "$__fugaro_rc" -eq 0 ] || exit "$__fugaro_rc"
eval '"'"'echo TWO'"'"'
__fugaro_rc=$?; [ "$__fugaro_rc" -eq 0 ] || exit "$__fugaro_rc"
eval '"'"'true'"'"''
JOIN_STOP='eval '"'"'set -e; false'"'"'
__fugaro_rc=$?; [ "$__fugaro_rc" -eq 0 ] || exit "$__fugaro_rc"
eval '"'"'echo THREE'"'"''

# make_sandbox writes a real git checkout whose committed fugaro.yaml is at
# <version>.
make_sandbox() { # make_sandbox <dir> <version>
  mkdir -p "$1"
  git -C "$1" init -q
  git -C "$1" config user.email check1120@example.invalid
  git -C "$1" config user.name check1120
  cat >"$1/fugaro.yaml" <<YAML
version: $2
project: check1120
workflows:
  w:
    commands:
      test: echo V1
YAML
  printf 'sandbox\n' >"$1/README.md"
  git -C "$1" add -A
  git -C "$1" commit -qm sandbox
}

config_json() { # config_json <out> <joined>
  python3 - "$1" "$2" <<'PY'
import json, sys
doc = {"values": [
    {"path": "project", "value": "check1120", "source": "repo"},
    {"path": "workflows.w.commands.test", "value": sys.argv[2], "source": "repo"},
]}
open(sys.argv[1], "w").write(json.dumps(doc))
PY
}

# case_dir builds one case's own world: the checkout, the fake's answers and the
# config home. A case then bends exactly one of them.
case_dir() { # case_dir <name> [checkout-version]
  local root=$work/$1
  answers=$root/answers
  mkdir -p "$answers"
  CALLS="$answers/calls"
  : >"$CALLS"
  checkout=$root/sandbox
  make_sandbox "$checkout" "${2:-1}"
  confighome=$root/config
  mkdir -p "$confighome"
  printf '0.40.0\n' >"$answers/version"
  printf '{"project":{"name":"fugaro","gcp_project":"fugaro-live","region":"europe-west1"}}\n' >"$answers/doctor.json"
  printf 'fugaro: %s\n' "$NOTICE" >"$answers/doctor.txt"
  printf 'acme/app: needs you: %s\n' "$NOTICE" >"$answers/update.txt"
  printf 0 >"$answers/update.status"
  printf 'warning: %s\n' "$NOTICE" >"$answers/validate-sandbox.err"
  printf 0 >"$answers/validate-sandbox.status"
  printf 0 >"$answers/validate-layer-v2.yaml.status"
  printf 'templates.default.commands.test: must be a list of lines: write test: [make]\n' >"$answers/validate-layer-v2-bad.yaml.err"
  printf 1 >"$answers/validate-layer-v2-bad.yaml.status"
  config_json "$answers/config-v1.json" 'echo V1'
  config_json "$answers/config-v2-list.json" "$JOIN_TWO"
  config_json "$answers/config-v2-stop.json" "$JOIN_STOP"
}

# ------------------------------------------------------------------ the runs

run1120_raw() { # run1120_raw <args...>
  status=0
  out=$(env -u CLAUDECODE -u CLAUDE_CODE_ENTRYPOINT -u CLAUDE_CODE_REMOTE \
    -u CURSOR_AGENT -u AI_AGENT \
    PATH="$fakebin:$PATH" FAKE1120_LOG="${CALLS:-/dev/null}" FAKE1120_DIR="${answers:-$work}" \
    OLD1120_ACCEPTS="${OLD1120_ACCEPTS:-}" OLD1120_VERSION="${OLD1120_VERSION:-}" \
    XDG_CONFIG_HOME="$confighome" \
    bash "$script" "$@" 2>"$work/err") || status=$?
  err=$(cat "$work/err")
}

run1120() { # run1120 [extra args...]
  run1120_raw --checkout "$checkout" --old-cli "$fakebin/oldfugaro" "$@"
}

# ------------------------------------------------------------------- the cases

test_help() {
  case_dir help
  run1120_raw --help
  expect_status "$status" 0 "help exits 0"
  expect_contains "$out$err" "Check 1120" "help names the check"
  expect_contains "$out$err" "--checkout" "help names --checkout"
}

test_dry_run_calls_nothing() {
  case_dir dry
  run1120 --dry-run
  expect_status "$status" 0 "a dry run exits 0"
  expect_contains "$out" "Check 1120" "a dry run prints the plan"
  expect_contains "$out" "brew upgrade" "the plan names step 6's refusal"
  if [ -s "$CALLS" ]; then fail "a dry run called fugaro: $(head -c 400 "$CALLS")"; fi
}

test_a_version_1_checkout_is_a_pass() {
  case_dir v1 1
  run1120
  expect_status "$status" 0 "a version-1 checkout with every reading holding is a pass"
  expect_row "$out" notice PASS "step 1"
  expect_row "$out" v1-unchanged PASS "step 2"
  expect_row "$out" v2-list PASS "step 3"
  expect_row "$out" v2-stop PASS "step 4"
  expect_row "$out" layer PASS "the project layer's version rule"
  expect_row "$out" old-cli PASS "step 5"
  expect_row "$out" restore PASS "restore"
}

test_a_version_2_checkout_leaves_the_notice_unverified() {
  case_dir v2 2
  run1120
  expect_status "$status" 3 "a version-2 checkout leaves step 1 unmeasured"
  expect_row "$out" notice UNVERIFIED "step 1 on a version-2 checkout"
  expect_row "$out" v2-list PASS "step 3"
  expect_row "$out" v2-stop PASS "step 4"
}

test_a_doctor_with_findings_still_answers() {
  case_dir doctorfindings 1
  printf 1 >"$answers/doctor.rc"
  run1120
  expect_status "$status" 0 "doctor exits 1 on a finding and still answers"
  expect_row "$out" installation PASS "doctor's document is read"
}

test_a_silent_surface_is_a_finding() {
  case_dir silent 1
  : >"$answers/validate-sandbox.err"
  run1120
  expect_status "$status" 1 "a surface that stays silent is a finding"
  expect_row "$out" notice FAIL "step 1"
}

test_an_update_that_refuses_is_not_measured() {
  case_dir updaterefused 1
  printf 'fugaro: the update was refused\n' >"$answers/update.txt"
  printf 1 >"$answers/update.status"
  run1120
  expect_status "$status" 3 "an update that refuses leaves step 1 unmeasured"
  expect_row "$out" notice UNVERIFIED "step 1 with a refused update"
}

test_a_version_1_command_that_fails_is_a_finding() {
  case_dir v1fail 1
  config_json "$answers/config-v1.json" 'false'
  run1120
  expect_status "$status" 1 "a version-1 command that fails is a finding"
  expect_row "$out" v1-unchanged FAIL "step 2"
}

test_a_join_that_runs_only_the_first_item_is_a_finding() {
  case_dir firstonly 1
  config_json "$answers/config-v2-list.json" "eval 'echo ONE'"
  run1120
  expect_status "$status" 1 "a join that runs only the first item is a finding"
  expect_row "$out" v2-list FAIL "step 3"
}

test_a_join_that_does_not_stop_is_a_finding() {
  case_dir nostop 1
  config_json "$answers/config-v2-stop.json" 'true'
  run1120
  expect_status "$status" 1 "a join that does not stop is a finding"
  expect_row "$out" v2-stop FAIL "step 4"
}

test_a_refused_good_layer_is_a_finding() {
  case_dir layerfail 1
  printf 1 >"$answers/validate-layer-v2.yaml.status"
  printf 'templates.default.commands.test: must be a list of lines: write test: [make]\n' >"$answers/validate-layer-v2.yaml.err"
  run1120
  expect_status "$status" 1 "a good layer this CLI refuses is a finding"
  expect_row "$out" layer FAIL "the project layer's version rule"
}

test_an_old_cli_that_accepts_is_a_finding() {
  case_dir oldaccepts 1
  OLD1120_ACCEPTS=yes run1120
  expect_status "$status" 1 "a pre-release binary that accepts the file is a finding"
  expect_row "$out" old-cli FAIL "step 5"
}

test_an_old_cli_that_is_the_installed_cli_is_refused() {
  case_dir oldcurrent 1
  # The installed CLI is 0.40.0 (case_dir), so a binary reporting it reads
  # version 2: step 5 would launch a real paid run with it, and the check must
  # stop before it does.
  OLD1120_VERSION=0.40.0 run1120
  expect_status "$status" 2 "a --old-cli reporting the installed CLI's version stops the check"
  expect_contains "$err" "installed CLI's own version" "the stop names what it caught"
  if grep -q '^oldfugaro run ' "$CALLS"; then fail "an unguarded --old-cli was launched"; fi
}

test_an_old_cli_that_does_not_answer_is_refused() {
  case_dir oldsilent 1
  OLD1120_VERSION=none run1120
  expect_status "$status" 2 "an --old-cli that does not answer version stops the check"
  expect_contains "$err" "did not answer" "the stop names the silence"
}

test_an_old_cli_left_out_is_not_measured() {
  case_dir noold 1
  run1120_raw --checkout "$checkout"
  expect_status "$status" 3 "no --old-cli leaves step 5 unmeasured"
  expect_row "$out" old-cli UNVERIFIED "step 5 without --old-cli"
}

test_an_agent_session_is_refused() {
  case_dir agent 1
  status=0
  out=$(CLAUDECODE=1 PATH="$fakebin:$PATH" FAKE1120_LOG="$CALLS" FAKE1120_DIR="$answers" \
    XDG_CONFIG_HOME="$confighome" bash "$script" --checkout "$checkout" 2>"$work/err") || status=$?
  err=$(cat "$work/err")
  expect_status "$status" 2 "a coding agent's session is refused"
  expect_contains "$err" "CLAUDECODE" "the refusal names the marker"
}

test_xtrace_is_refused() {
  case_dir xtrace 1
  status=0
  out=$(env -u CLAUDECODE -u CLAUDE_CODE_ENTRYPOINT -u CLAUDE_CODE_REMOTE -u CURSOR_AGENT -u AI_AGENT \
    PATH="$fakebin:$PATH" FAKE1120_LOG="$CALLS" FAKE1120_DIR="$answers" \
    XDG_CONFIG_HOME="$confighome" bash -x "$script" --checkout "$checkout" 2>"$work/err") || status=$?
  err=$(cat "$work/err")
  expect_status "$status" 2 "a tracing shell is refused"
  expect_contains "$out$err" "tracing" "the refusal says the shell is tracing"
}

test_belong_is_refused() {
  case_dir belong 1
  printf '{"project":{"name":"belong","gcp_project":"belong","region":"europe-west1"}}\n' >"$answers/doctor.json"
  run1120
  expect_status "$status" 2 "a project naming belong is refused"
  expect_contains "$out$err" "belong" "the refusal names belong"
}

test_a_checkout_that_is_not_a_work_tree_is_refused() {
  case_dir notree 1
  checkout=$work/notree/plain
  mkdir -p "$checkout"
  printf 'version: 1\n' >"$checkout/fugaro.yaml"
  run1120
  expect_status "$status" 2 "a checkout that is not a work tree is refused"
  expect_contains "$out$err" "git work tree" "the refusal says it is not a work tree"
}

test_an_unknown_argument_is_refused() {
  case_dir unknown 1
  run1120 --nonsense
  expect_status "$status" 2 "an unknown argument is refused"
  expect_contains "$out$err" "nonsense" "the refusal names the argument"
}

test_kept_scratch_is_reported() {
  case_dir kept 1
  status=0
  out=$(env -u CLAUDECODE -u CLAUDE_CODE_ENTRYPOINT -u CLAUDE_CODE_REMOTE -u CURSOR_AGENT -u AI_AGENT \
    PATH="$fakebin:$PATH" FAKE1120_LOG="$CALLS" FAKE1120_DIR="$answers" \
    XDG_CONFIG_HOME="$confighome" CHECK1120_KEEP_SCRATCH=yes \
    bash "$script" --checkout "$checkout" --old-cli "$fakebin/oldfugaro" 2>"$work/err") || status=$?
  expect_row "$out" restore PASS "restore with a kept scratch directory"
  expect_contains "$out" "is kept" "the restore row says the scratch directory is kept"
}

# ------------------------------------------------------------------- the shards

# Sharding, so the Go test can run these side by side: CHECK_TEST_SHARD="i/n"
# runs every n-th test starting at i, CHECK_TEST_ONLY=name runs that one alone.
t() {
  if [ -n "${CHECK_TEST_ONLY:-}" ]; then
    [ "$1" = "$CHECK_TEST_ONLY" ] || return 0
  elif [ -n "${CHECK_TEST_SHARD:-}" ]; then
    [ $((${t_i:=$((t_i + 1))} % ${CHECK_TEST_SHARD#*/})) -eq "${CHECK_TEST_SHARD%/*}" ] || return 0
  fi
  "$@"
}
t_i=0

t test_help
t test_dry_run_calls_nothing
t test_a_version_1_checkout_is_a_pass
t test_a_version_2_checkout_leaves_the_notice_unverified
t test_a_doctor_with_findings_still_answers
t test_a_silent_surface_is_a_finding
t test_an_update_that_refuses_is_not_measured
t test_a_version_1_command_that_fails_is_a_finding
t test_a_join_that_runs_only_the_first_item_is_a_finding
t test_a_join_that_does_not_stop_is_a_finding
t test_a_refused_good_layer_is_a_finding
t test_an_old_cli_that_accepts_is_a_finding
t test_an_old_cli_that_is_the_installed_cli_is_refused
t test_an_old_cli_that_does_not_answer_is_refused
t test_an_old_cli_left_out_is_not_measured
t test_an_agent_session_is_refused
t test_xtrace_is_refused
t test_belong_is_refused
t test_a_checkout_that_is_not_a_work_tree_is_refused
t test_an_unknown_argument_is_refused
t test_kept_scratch_is_reported

if [ "$failures" -gt 0 ]; then
  echo "$failures test(s) failed" >&2
  exit 1
fi
echo "check-1120-command-lists_test.sh: all tests passed"
