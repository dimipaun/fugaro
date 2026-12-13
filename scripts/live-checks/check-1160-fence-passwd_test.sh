#!/usr/bin/env bash
# Tests for scripts/live-checks/check-1160-fence-passwd.sh, with fake `fugaro`
# and fake `gcloud` on PATH: NOTHING here reaches a cloud, an installation, a run
# or a model, no agent runs a live command, and the fakes record every call they
# are given so a case can assert what the check did — and did not — do.
#
# The fakes are a small model of one installation after 0.39.1: a checkout on a
# Maven repository, a run the check launches, the run's own `result.json` in the
# runs bucket with a `build` verify record on it, the run's `report.md`, and the
# agent's transcripts. Every case below bends one of those: a build that passed,
# a build that failed past the error, a report and a transcript that carry the
# `/root/.m2` line, a record with no build record at all, an output the bucket
# does not hold, a launch that is refused, a run that never ends.
#
# Usage: bash scripts/live-checks/check-1160-fence-passwd_test.sh
set -euo pipefail

here=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
script=$here/check-1160-fence-passwd.sh
work=$(mktemp -d)
cleanup_all() {
  if [ -n "${CHECK1160_TEST_KEEP:-}" ]; then echo "kept: $work" >&2; else rm -rf "$work"; fi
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
  *) fail "$3: expected to contain '$2'; got: $(printf '%s' "$1" | head -c "${CHECK1160_TEST_HEAD:-900}")" ;;
  esac
}
expect_absent() {
  case "$1" in
  *"$2"*) fail "$3: found '$2' where it must never appear" ;;
  esac
}
expect_status() { # status want what
  [ "$1" = "$2" ] || fail "$3: expected exit $2, got $1"
}
expect_row() { # out key verdict what
  local line
  line=$(printf '%s\n' "$1" | grep -m1 "^FACT $2:" || true)
  [ -n "$line" ] || {
    fail "$4: the block carries no $2 row"
    return 0
  }
  expect_contains "$line" ": $3 " "$4: the $2 row reads $3"
}

project=fugaro-chk1160-test
bucket=fugaro-runs-${project}
run_id=20261213060000-b1160
run_ref=chk1160/${run_id}
error_line='Could not create local repository at /root/.m2/repository'

# --------------------------------------------------------------------- fakes
# write_fake_fugaro DIR: a stand-in for `fugaro` that answers the reads this
# check makes out of the case's own files under DIR/answers, and records every
# call. `run` writes the launch answer (or refuses, when the case says so).
write_fake_fugaro() { # dir
  mkdir -p "$1/bin"
  cat >"$1/bin/fugaro" <<'FUGARO_EOF'
#!/usr/bin/env bash
# A stand-in for `fugaro`, for check-1160's test only. Every answer is a file of
# the case's own under $FAKE1160_ANSWERS; a document the case did not write is a
# refusal, so a case cannot pass by the fake inventing an answer.
set -euo pipefail
printf 'fugaro %s\n' "$*" >>"$FAKE1160_LOG/fugaro.calls"
mode=${FAKE1160_MODE:-default}
answers=${FAKE1160_ANSWERS:?}
case "${1:-}" in
version) printf '%s\n' "${FAKE1160_VERSION:-0.39.1}" ;;
doctor)
  cat "$answers/doctor.json"
  ;;
runs)
  # A case may model a run that is still going when the check first polls it:
  # with answers/runs.inflight present the FIRST poll answers that row and every
  # later poll answers runs.json. The real CLI answers a run in flight with
  # terminal false, so the ended signal a reader may stop on is `terminal`.
  polls=$(grep -c . "$FAKE1160_LOG/runs.calls" 2>/dev/null || true)
  printf 'poll\n' >>"$FAKE1160_LOG/runs.calls"
  if [ -f "$answers/runs.inflight" ] && [ "${polls:-0}" -eq 0 ]; then
    cat "$answers/runs.inflight"
  else
    cat "$answers/runs.json"
  fi
  ;;
run)
  case "$mode" in
  launch-refused)
    echo "fugaro: no per-run cap is set for this repository: set one with 'fugaro budget set --repo <owner/name> --run <usd>'" >&2
    exit 2
    ;;
  esac
  cat "$answers/launch.json"
  ;;
*)
  echo "fugaro: unexpected subcommand ${1:-}" >&2
  exit 1
  ;;
esac
FUGARO_EOF
  chmod +x "$1/bin/fugaro"
}

# write_fake_gcloud DIR: a stand-in for `gcloud` that answers `storage cat` of the
# run's record, report and transcripts and `storage ls` of the transcript prefix.
# It prints no value of anything: every document is a file of the case's own.
write_fake_gcloud() { # dir
  mkdir -p "$1/bin"
  cat >"$1/bin/gcloud" <<'GCLOUD_EOF'
#!/usr/bin/env bash
# A stand-in for `gcloud`, for check-1160's test only.
set -euo pipefail
printf 'gcloud %s\n' "$*" >>"$FAKE1160_LOG/gcloud.calls"
mode=${FAKE1160_MODE:-default}
answers=${FAKE1160_ANSWERS:?}
case "${1:-}" in
config)
  printf 'chk1160-owner@example.com\n'
  ;;
storage)
  shift
  case "${1:-}" in
  cat)
    uri=${2:-}
    case "$uri" in
    */result.json)
      case "$mode" in
      record-absent)
        echo "ERROR: (gcloud.storage.cat) NotFoundException: 404 no such object" >&2
        exit 1
        ;;
      esac
      cat "$answers/record.json"
      ;;
    */report.md)
      case "$mode" in
      report-absent | no-output)
        echo "ERROR: (gcloud.storage.cat) NotFoundException: 404 no such object" >&2
        exit 1
        ;;
      esac
      cat "$answers/report.md"
      ;;
    */transcripts/*)
      name=${uri##*/}
      if [ -f "$answers/transcripts/$name" ]; then
        cat "$answers/transcripts/$name"
      else
        echo "ERROR: (gcloud.storage.cat) NotFoundException: 404 no such object" >&2
        exit 1
      fi
      ;;
    *)
      echo "gcloud: unexpected cat $uri" >&2
      exit 1
      ;;
    esac
    ;;
  ls)
    uri=${2:-}
    case "$uri" in
    */transcripts/ | */transcripts)
      case "$mode" in
      no-transcripts | no-output)
        echo "ERROR: (gcloud.storage.ls) NotFoundException: 404 no such object" >&2
        exit 1
        ;;
      esac
      cat "$answers/transcripts.txt"
      ;;
    *)
      echo "gcloud: unexpected ls $uri" >&2
      exit 1
      ;;
    esac
    ;;
  *)
    echo "gcloud: unexpected storage subcommand ${1:-}" >&2
    exit 1
    ;;
  esac
  ;;
*)
  echo "gcloud: unexpected subcommand ${1:-}" >&2
  exit 1
  ;;
esac
GCLOUD_EOF
  chmod +x "$1/bin/gcloud"
}

# write_answers DIR: the documents every case starts from, each of them the
# answer the check is about. A case overwrites the one it bends.
write_answers() { # dir
  mkdir -p "$1/answers/transcripts"
  local a=$1/answers
  cat >"$a/doctor.json" <<JSON
{"ok":true,"project":{"name":"chk1160","gcp_project":"${project}","region":"us-east5","registry_host":"us-east5-docker.pkg.dev"}}
JSON
  cat >"$a/launch.json" <<JSON
{"run":"${run_ref}","run_id":"${run_id}"}
JSON
  cat >"$a/runs.json" <<JSON
[{"run":"${run_ref}","run_id":"${run_id}","outcome":"draft","terminal":true,"settled":true}]
JSON
  # A run whose build PASSED: the pass row needs nothing else.
  cat >"$a/record.json" <<JSON
{"repo":"acme/chk1160","run":"${run_id}","status":"succeeded",
 "verify":[
   {"n":1,"kind":"build","passed":true,"exit_code":0},
   {"n":2,"kind":"test","passed":true,"exit_code":0}
 ]}
JSON
  cat >"$a/report.md" <<'MD'
# Run report

**Status:** ready

**Log tail** (fugaro verify test #2):

```
tests passed
```
MD
  cat >"$a/transcripts.txt" <<JSON
gs://${bucket}/runs/${run_ref}/transcripts/implement-1.jsonl
JSON
  cat >"$a/transcripts/implement-1.jsonl" <<'JSONL'
{"type":"assistant","message":{"content":[{"type":"tool_use","name":"Bash","input":{"command":"fugaro verify build"}}]}}
{"type":"user","message":{"content":[{"type":"tool_result","content":"fugaro verify build #1: PASSED (exit 0)"}]}}
JSONL
}

run_check() { # run_check DIR [K=V ...] [-- ARGS...]
  local dir=$1
  shift
  local envs=() cli=()
  while [ $# -gt 0 ] && [ "$1" != "--" ]; do
    envs+=("$1")
    shift
  done
  if [ "${1:-}" = "--" ]; then
    shift
    cli=("$@")
  fi
  mkdir -p "$dir/logs" "$dir/home" "$dir/tmp"
  : >"$dir/logs/fugaro.calls"
  : >"$dir/logs/gcloud.calls"
  : >"$dir/logs/runs.calls"
  status=0
  # `-x` is bash's own flag, so it goes BEFORE the script: the check refuses an
  # argument it does not know, and the case that measures the tracing refusal is
  # the only way to start a run that is refusing to be traced.
  local bashargs=()
  case "${cli[0]:-}" in
  -x | --xtrace)
    bashargs=(-x)
    cli=("${cli[@]:1}")
    ;;
  esac
  # The check refuses a coding agent's session, and this test may itself run in
  # one: the markers are dropped for the child, and the case that measures the
  # refusal sets one back. MAVEN_OPTS is dropped too, so a host that carries one
  # does not stop every case; the case that measures the stop sets it.
  env -u CLAUDECODE -u CLAUDE_CODE_ENTRYPOINT -u CLAUDE_CODE_REMOTE -u CURSOR_AGENT -u AI_AGENT -u MAVEN_OPTS \
    PATH="$dir/bin:$PATH" HOME="$dir/home" TMPDIR="$dir/tmp" \
    FAKE1160_LOG="$dir/logs" FAKE1160_ANSWERS="$dir/answers" \
    FAKE1160_MODE="${FAKE1160_MODE:-default}" \
    ${envs[@]+"${envs[@]}"} \
    bash ${bashargs[@]+"${bashargs[@]}"} "$script" ${cli[@]+"${cli[@]}"} >"$dir/out" 2>"$dir/err" || status=$?
  out=$(cat "$dir/out")
  err=$(cat "$dir/err")
  scratch=$(sed -n 's/^.*scratch directory: \([^ ]*\).*/\1/p' "$dir/err" | head -n 1)
}

# setup_case DIR: a checkout, the two fakes and the answers.
setup_case() { # dir
  local dir=$1
  shift
  mkdir -p "$dir/home" "$dir/tmp" "$dir/checkout"
  write_fake_fugaro "$dir"
  write_fake_gcloud "$dir"
  write_answers "$dir"
  git -C "$dir/checkout" init -q
  git -C "$dir/checkout" -c user.email=t@example.com -c user.name=t commit -q --allow-empty -m init
  cat >"$dir/checkout/fugaro.yaml" <<'YAML'
version: 1
YAML
  git -C "$dir/checkout" remote add origin git@github.com:acme/chk1160.git
}

default_args() {
  printf '%s\n' --checkout "$1/checkout" --gcp-project "$project" --region us-east5
}

assert_scratch_removed() { # what
  [ -n "$scratch" ] || {
    fail "$1: the check named no scratch directory"
    return 0
  }
  [ ! -e "$scratch" ] || fail "$1: the scratch directory $scratch is still there"
}

assert_no_launch() { # dir what
  expect_absent "$(cat "$1/logs/fugaro.calls")" "run --task-file" "$2: no run is launched"
}

# --------------------------------------------------------------- the test cases
test_help() {
  local dir=$work/help
  setup_case "$dir"
  run_check "$dir" -- --help
  expect_status "$status" 0 "--help"
  expect_contains "$out" "Usage:" "--help: the usage line"
  expect_contains "$out" "check-1160-fence-passwd.sh --dry-run" "--help: the dry run is offered"
  expect_absent "$out" "FACT " "--help: no block is printed"
  assert_no_launch "$dir" "--help"
}

test_dry_run() {
  local dir=$work/dry
  setup_case "$dir"
  run_check "$dir" CHECK1160_DRY_RUN=1 -- $(default_args "$dir")
  expect_status "$status" 0 "dry run"
  expect_contains "$out" "CHECK 1160 RESULT" "dry run: the block"
  expect_contains "$out" "FACT dry-run: PASS" "dry run: the marker row"
  expect_contains "$out" "FACT build: INFO — planned" "dry run: a planned row is INFO"
  expect_contains "$out" "CHECK 1160 RESULT: PASS (exit 0)" "dry run: the verdict line"
  assert_no_launch "$dir" "dry run"
  assert_scratch_removed "dry run"
}

test_a_passing_build_is_the_pass() {
  # The whole check, happy path: a run whose `fugaro verify build` passed.
  local dir=$work/passing
  setup_case "$dir"
  run_check "$dir" -- $(default_args "$dir")
  expect_status "$status" 0 "a passing build"
  expect_contains "$out" "FACT installation: PASS" "a passing build: the installation"
  expect_contains "$out" "FACT maven-opts: PASS" "a passing build: no override"
  expect_contains "$out" "FACT launch: PASS" "a passing build: the run was launched"
  expect_contains "$out" "${run_id}" "a passing build: the run it launched"
  expect_contains "$out" "FACT build: PASS" "a passing build: the build record"
  expect_contains "$out" "FACT fence-passwd: PASS" "a passing build: the criterion"
  expect_contains "$out" "CHECK 1160 RESULT: PASS (exit 0)" "a passing build: the verdict line"
  expect_contains "$(cat "$dir/logs/fugaro.calls")" "run --task-file" "a passing build: the launch command"
  expect_contains "$(cat "$dir/logs/gcloud.calls")" "storage cat gs://${bucket}/runs/${run_ref}/result.json" "a passing build: the record is read out of the runs bucket"
  assert_scratch_removed "a passing build"
}

test_a_failed_build_past_the_error_is_the_pass() {
  # Every build record failed, and neither the report nor the transcript carries
  # the /root/.m2 line: the build got past it and failed on something else.
  local dir=$work/failed-past
  setup_case "$dir"
  cat >"$dir/answers/record.json" <<JSON
{"repo":"acme/chk1160","run":"${run_id}","status":"tests_failed",
 "verify":[
   {"n":1,"kind":"build","passed":false,"exit_code":1},
   {"n":2,"kind":"test","passed":false,"exit_code":1}
 ]}
JSON
  cat >"$dir/answers/report.md" <<'MD'
**Log tail** (fugaro verify test #2):

```
[FATAL] Non-resolvable parent POM: Could not transfer artifact from/to nexus
```
MD
  run_check "$dir" -- $(default_args "$dir")
  expect_status "$status" 0 "a failed build past the error"
  expect_contains "$out" "FACT build: PASS" "a failed build past the error: the build ran"
  expect_contains "$out" "FACT fence-passwd: PASS" "a failed build past the error: the criterion"
  expect_contains "$out" "got past the local-repository error" "a failed build past the error: the reason"
  expect_contains "$(cat "$dir/logs/gcloud.calls")" "storage cat gs://${bucket}/runs/${run_ref}/report.md" "a failed build past the error: the report is read"
  assert_scratch_removed "a failed build past the error"
}

test_the_error_in_the_report_is_a_finding() {
  local dir=$work/error-report
  setup_case "$dir"
  cat >"$dir/answers/record.json" <<JSON
{"repo":"acme/chk1160","run":"${run_id}","status":"tests_failed",
 "verify":[{"n":1,"kind":"build","passed":false,"exit_code":1}]}
JSON
  cat >"$dir/answers/report.md" <<MD
**Log tail** (fugaro verify build #1):

\`\`\`
[ERROR] ${error_line} -> [Help 1]
fugaro verify build #1: FAILED (exit 1)
\`\`\`
MD
  run_check "$dir" -- $(default_args "$dir")
  expect_status "$status" 1 "the error in the report"
  expect_row "$out" fence-passwd FAIL "the error in the report"
  expect_contains "$out" "did not give uid 0 the run's" "the error in the report: the reason"
  assert_scratch_removed "the error in the report"
}

test_the_error_in_a_transcript_is_a_finding() {
  # The report does not carry the line, but the agent's transcript does.
  local dir=$work/error-transcript
  setup_case "$dir"
  cat >"$dir/answers/record.json" <<JSON
{"repo":"acme/chk1160","run":"${run_id}","status":"tests_failed",
 "verify":[{"n":1,"kind":"build","passed":false,"exit_code":1}]}
JSON
  cat >"$dir/answers/report.md" <<'MD'
**Log tail** (fugaro verify build #1):

```
fugaro verify build #1: FAILED (exit 1)
```
MD
  cat >"$dir/answers/transcripts/implement-1.jsonl" <<JSONL
{"type":"user","message":{"content":[{"type":"tool_result","content":"[ERROR] ${error_line} -> [Help 1]"}]}}
JSONL
  run_check "$dir" -- $(default_args "$dir")
  expect_status "$status" 1 "the error in a transcript"
  expect_row "$out" fence-passwd FAIL "the error in a transcript"
  expect_contains "$(cat "$dir/logs/gcloud.calls")" "storage ls gs://${bucket}/runs/${run_ref}/transcripts/" "the error in a transcript: the transcript prefix is listed"
  assert_scratch_removed "the error in a transcript"
}

test_a_record_with_no_build_is_a_finding() {
  local dir=$work/nobuild
  setup_case "$dir"
  cat >"$dir/answers/record.json" <<JSON
{"repo":"acme/chk1160","run":"${run_id}","status":"succeeded",
 "verify":[{"n":1,"kind":"test","passed":true,"exit_code":0}]}
JSON
  run_check "$dir" -- $(default_args "$dir")
  expect_status "$status" 1 "a record with no build"
  expect_row "$out" build FAIL "a record with no build"
  expect_contains "$out" "carries no build verify record" "a record with no build: the reason"
  assert_scratch_removed "a record with no build"
}

test_an_unreadable_output_is_unverified() {
  # The build failed, and the bucket holds no report and no transcripts: the
  # check cannot say whether it failed on the error, and says so.
  local dir=$work/nooutput
  setup_case "$dir"
  cat >"$dir/answers/record.json" <<JSON
{"repo":"acme/chk1160","run":"${run_id}","status":"tests_failed",
 "verify":[{"n":1,"kind":"build","passed":false,"exit_code":1}]}
JSON
  run_check "$dir" FAKE1160_MODE=no-output -- $(default_args "$dir")
  expect_status "$status" 3 "an unreadable output"
  expect_row "$out" fence-passwd UNVERIFIED "an unreadable output"
  expect_contains "$out" "CHECK 1160 RESULT: INCOMPLETE (exit 3)" "an unreadable output: the verdict line"
  assert_scratch_removed "an unreadable output"
}

test_the_report_is_absent_when_the_transcripts_are_there() {
  # transcripts/ is there, report.md is not: one source is enough to pass.
  local dir=$work/noreport
  setup_case "$dir"
  cat >"$dir/answers/record.json" <<JSON
{"repo":"acme/chk1160","run":"${run_id}","status":"tests_failed",
 "verify":[{"n":1,"kind":"build","passed":false,"exit_code":1}]}
JSON
  run_check "$dir" FAKE1160_MODE=report-absent -- $(default_args "$dir")
  expect_status "$status" 0 "no report"
  expect_row "$out" fence-passwd PASS "no report"
  assert_scratch_removed "no report"
}

test_the_output_is_absent_when_the_transcripts_are() {
  # report.md is there, transcripts/ is not: one source is enough to pass.
  local dir=$work/notranscripts
  setup_case "$dir"
  cat >"$dir/answers/record.json" <<JSON
{"repo":"acme/chk1160","run":"${run_id}","status":"tests_failed",
 "verify":[{"n":1,"kind":"build","passed":false,"exit_code":1}]}
JSON
  run_check "$dir" FAKE1160_MODE=no-transcripts -- $(default_args "$dir")
  expect_status "$status" 0 "no transcripts"
  expect_row "$out" fence-passwd PASS "no transcripts"
  assert_scratch_removed "no transcripts"
}

test_an_agent_session_is_refused() {
  local dir=$work/agent
  setup_case "$dir"
  run_check "$dir" CLAUDECODE=1 -- $(default_args "$dir")
  expect_status "$status" 2 "a coding agent's session"
  expect_contains "$err" "coding agent's session" "an agent's session: the refusal"
  assert_no_launch "$dir" "an agent's session"
}

test_xtrace_refused() {
  local dir=$work/xtrace
  setup_case "$dir"
  run_check "$dir" -- -x
  expect_status "$status" 2 "bash -x"
  expect_contains "$err" "is tracing" "bash -x: the guard names what it refuses"
  assert_no_launch "$dir" "bash -x"
}

test_belong_is_refused_by_name() {
  local dir=$work/belong
  setup_case "$dir"
  run_check "$dir" -- --checkout "$dir/checkout" --gcp-project fugaro-belong --region us-east5
  expect_status "$status" 2 "a project naming belong"
  expect_contains "$err" "never run there" "belong: the refusal"
  assert_no_launch "$dir" "belong"
}

test_a_belong_installation_in_the_checkout_is_refused() {
  # With no --gcp-project the project this check uses is doctor's own, so a
  # checkout whose installation names belong must be refused on WHAT DOCTOR
  # ANSWERS.
  local dir=$work/belong-doctor
  setup_case "$dir"
  cat >"$dir/answers/doctor.json" <<JSON
{"ok":true,"project":{"name":"belong","gcp_project":"fugaro-belong","region":"us-east5"}}
JSON
  run_check "$dir" -- --checkout "$dir/checkout" --region us-east5
  expect_status "$status" 2 "a belong installation in the checkout"
  expect_contains "$err" "never run there" "belong in the checkout: the refusal"
  assert_no_launch "$dir" "belong in the checkout"
}

test_maven_opts_in_the_shell_stops() {
  local dir=$work/mvnopts-shell
  setup_case "$dir"
  run_check "$dir" MAVEN_OPTS=-Duser.home=/home/fugaro -- $(default_args "$dir")
  expect_status "$status" 2 "MAVEN_OPTS in the shell"
  expect_row "$out" maven-opts FAIL "MAVEN_OPTS in the shell"
  expect_contains "$err" "MAVEN_OPTS is set in this shell" "MAVEN_OPTS in the shell: the refusal"
  assert_no_launch "$dir" "MAVEN_OPTS in the shell"
}

test_maven_opts_in_fugaro_yaml_stops() {
  local dir=$work/mvnopts-yaml
  setup_case "$dir"
  cat >"$dir/checkout/fugaro.yaml" <<'YAML'
version: 1
commands:
  build: MAVEN_OPTS=-Duser.home=/home/fugaro mvn -B package
YAML
  run_check "$dir" -- $(default_args "$dir")
  expect_status "$status" 2 "MAVEN_OPTS in fugaro.yaml"
  expect_row "$out" maven-opts FAIL "MAVEN_OPTS in fugaro.yaml"
  expect_contains "$err" "names MAVEN_OPTS" "MAVEN_OPTS in fugaro.yaml: the refusal"
  assert_no_launch "$dir" "MAVEN_OPTS in fugaro.yaml"
}

test_a_region_that_disagrees_with_the_installation_stops() {
  local dir=$work/region
  setup_case "$dir"
  run_check "$dir" -- --checkout "$dir/checkout" --gcp-project "$project" --region europe-west1
  expect_status "$status" 2 "a region that disagrees"
  expect_contains "$err" "the two have to be the same" "a region that disagrees: the refusal"
  assert_no_launch "$dir" "a region that disagrees"
}

test_no_region_anywhere_stops() {
  local dir=$work/noregion
  setup_case "$dir"
  python3 - "$dir/answers/doctor.json" <<'PY'
import json, sys
doc = json.load(open(sys.argv[1]))
doc["project"]["region"] = ""
json.dump(doc, open(sys.argv[1], "w"))
PY
  run_check "$dir" -- --checkout "$dir/checkout" --gcp-project "$project"
  expect_status "$status" 2 "no region anywhere"
  expect_contains "$err" "named no region" "no region anywhere: the refusal"
  assert_no_launch "$dir" "no region anywhere"
}

test_a_missing_checkout_is_refused() {
  local dir=$work/nocheckout
  setup_case "$dir"
  run_check "$dir" -- --checkout "$dir/nope" --gcp-project "$project" --region us-east5
  expect_status "$status" 2 "a missing checkout"
  expect_contains "$err" "not a directory" "a missing checkout: the refusal"
  assert_no_launch "$dir" "a missing checkout"
}

test_a_checkout_that_is_not_a_work_tree_stops() {
  local dir=$work/notree
  setup_case "$dir"
  rm -rf "$dir/checkout/.git"
  run_check "$dir" -- $(default_args "$dir")
  expect_status "$status" 2 "a checkout that is not a work tree"
  expect_contains "$err" "not a git work tree" "not a work tree: the refusal"
  assert_no_launch "$dir" "not a work tree"
}

test_a_checkout_with_no_origin_remote_stops() {
  local dir=$work/noorigin
  setup_case "$dir"
  git -C "$dir/checkout" remote remove origin
  run_check "$dir" -- $(default_args "$dir")
  expect_status "$status" 2 "a checkout with no origin remote"
  expect_contains "$err" "no 'origin' remote" "no origin: the refusal"
  assert_no_launch "$dir" "no origin"
}

test_a_refused_launch_is_not_measured() {
  local dir=$work/launch-refused
  setup_case "$dir"
  run_check "$dir" FAKE1160_MODE=launch-refused -- $(default_args "$dir")
  expect_status "$status" 2 "a refused launch"
  expect_row "$out" launch FAIL "a refused launch"
  expect_contains "$out" "no per-run cap is set" "a refused launch: the refusal is quoted"
  assert_scratch_removed "a refused launch"
}

test_a_record_that_cannot_be_read_is_not_measured() {
  local dir=$work/norecord
  setup_case "$dir"
  run_check "$dir" FAKE1160_MODE=record-absent -- $(default_args "$dir")
  expect_status "$status" 2 "a record that cannot be read"
  expect_row "$out" run FAIL "a record that cannot be read"
  expect_contains "$out" "could not be read from" "a record that cannot be read: the reason"
  assert_scratch_removed "a record that cannot be read"
}

test_a_run_that_never_ends_is_not_measured() {
  local dir=$work/never
  setup_case "$dir"
  cat >"$dir/answers/runs.json" <<JSON
[{"run":"${run_ref}","run_id":"${run_id}","outcome":"none","terminal":false}]
JSON
  run_check "$dir" CHECK1160_WAIT_SECONDS=0 CHECK1160_POLL_SECONDS=0 -- $(default_args "$dir")
  expect_status "$status" 2 "a run that never ends"
  expect_row "$out" run FAIL "a run that never ends"
  expect_contains "$out" "still not terminal" "a run that never ends: the reason"
  assert_scratch_removed "a run that never ends"
}

test_a_run_still_going_is_not_read_as_ended() {
  # The first poll answers a run in flight, the next answers the terminal row:
  # the check must keep polling rather than read the record on the first answer.
  local dir=$work/inflight
  setup_case "$dir"
  cat >"$dir/answers/runs.inflight" <<JSON
[{"run":"${run_ref}","run_id":"${run_id}","outcome":"none","terminal":false}]
JSON
  run_check "$dir" CHECK1160_POLL_SECONDS=0 -- $(default_args "$dir")
  expect_status "$status" 0 "a run still going on the first poll"
  expect_contains "$out" "FACT run: PASS" "a run still going: the run was followed to its end"
  assert_scratch_removed "a run still going"
}

test_an_unknown_argument_is_refused() {
  local dir=$work/arg
  setup_case "$dir"
  run_check "$dir" -- --wat
  expect_status "$status" 2 "an unknown argument"
  expect_contains "$err" "unknown argument: --wat" "an unknown argument: the message"
}

test_kept_scratch_is_reported() {
  local dir=$work/keep
  setup_case "$dir"
  run_check "$dir" CHECK1160_KEEP_SCRATCH=1 -- $(default_args "$dir")
  expect_status "$status" 1 "a kept scratch directory"
  expect_contains "$out" "FACT scratch-removed: FAIL" "a kept scratch directory: the row"
  [ -d "$scratch" ] || fail "a kept scratch directory: $scratch was removed anyway"
  rm -rf "$scratch" 2>/dev/null || true
}

# Sharding, so the Go test can run these side by side: CHECK_TEST_SHARD="i/n"
# runs every n-th test starting at i, CHECK_TEST_ONLY=name runs that one alone.
test_index=0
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

t test_help
t test_dry_run
t test_a_passing_build_is_the_pass
t test_a_failed_build_past_the_error_is_the_pass
t test_the_error_in_the_report_is_a_finding
t test_the_error_in_a_transcript_is_a_finding
t test_a_record_with_no_build_is_a_finding
t test_an_unreadable_output_is_unverified
t test_the_report_is_absent_when_the_transcripts_are_there
t test_the_output_is_absent_when_the_transcripts_are
t test_an_agent_session_is_refused
t test_xtrace_refused
t test_belong_is_refused_by_name
t test_a_belong_installation_in_the_checkout_is_refused
t test_maven_opts_in_the_shell_stops
t test_maven_opts_in_fugaro_yaml_stops
t test_a_region_that_disagrees_with_the_installation_stops
t test_no_region_anywhere_stops
t test_a_missing_checkout_is_refused
t test_a_checkout_that_is_not_a_work_tree_stops
t test_a_checkout_with_no_origin_remote_stops
t test_a_refused_launch_is_not_measured
t test_a_record_that_cannot_be_read_is_not_measured
t test_a_run_that_never_ends_is_not_measured
t test_a_run_still_going_is_not_read_as_ended
t test_an_unknown_argument_is_refused
t test_kept_scratch_is_reported

if [ "$failures" -ne 0 ]; then
  echo "check-1160-fence-passwd_test.sh: $failures failure(s)" >&2
  exit 1
fi
echo "check-1160-fence-passwd_test.sh: ok"
