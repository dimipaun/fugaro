#!/usr/bin/env bash
# Tests for scripts/live-checks/check-1162-fence-egress.sh, with fake `fugaro`
# and fake `gcloud` on PATH: NOTHING here reaches a cloud, an installation, a
# run or a model, no agent runs a live command, and the fakes record every call
# they are given so a case can assert what the check did — and did not — do.
#
# The fakes are a small model of one installation after the fence-egress work is
# installed: a checkout on a Maven repository, a run the check launches, the
# run's own `result.json` in the runs bucket with a `build` verify record on it,
# the run's `report.md`, the agent's transcripts (with the two probes' calls and
# their results), and the runner's own log with the socket refusal on it. Every
# case below bends one of those: a build that passed, a build that failed, a
# getent that resolved, a socket probe the agent never ran, a runner's log with
# no refusal, a log that refuses the Nexus host, an output the bucket does not
# hold, a launch that is refused, a run that never ends.
#
# Usage: bash scripts/live-checks/check-1162-fence-egress_test.sh
set -euo pipefail

here=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
script=$here/check-1162-fence-egress.sh
work=$(mktemp -d)
cleanup_all() {
  if [ -n "${CHECK1162_TEST_KEEP:-}" ]; then echo "kept: $work" >&2; else rm -rf "$work"; fi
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
  *) fail "$3: expected to contain '$2'; got: $(printf '%s' "$1" | head -c "${CHECK1162_TEST_HEAD:-900}")" ;;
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

project=fugaro-chk1162-test
bucket=fugaro-runs-${project}
run_id=20261213060000-b1162
run_ref=chk1162/${run_id}
nexus_host=nexus.acme.example
probe_target=metadata.google.internal:80
refused_line="egress: refused ${probe_target}"

# --------------------------------------------------------------------- fakes
# write_fake_fugaro DIR: a stand-in for `fugaro` that answers the reads this
# check makes out of the case's own files under DIR/answers, and records every
# call. `run` writes the launch answer (or refuses, when the case says so);
# `logs` answers the runner's own log.
write_fake_fugaro() { # dir
  mkdir -p "$1/bin"
  cat >"$1/bin/fugaro" <<'FUGARO_EOF'
#!/usr/bin/env bash
# A stand-in for `fugaro`, for check-1162's test only. Every answer is a file of
# the case's own under $FAKE1162_ANSWERS; a document the case did not write is a
# refusal, so a case cannot pass by the fake inventing an answer.
set -euo pipefail
printf 'fugaro %s\n' "$*" >>"$FAKE1162_LOG/fugaro.calls"
mode=${FAKE1162_MODE:-default}
answers=${FAKE1162_ANSWERS:?}
case "${1:-}" in
version) printf '%s\n' "${FAKE1162_VERSION:-0.40.0}" ;;
doctor)
  cat "$answers/doctor.json"
  ;;
runs)
  # A case may model a run that is still going when the check first polls it:
  # with answers/runs.inflight present the FIRST poll answers that row and every
  # later poll answers runs.json. The real CLI answers a run in flight with
  # terminal false, so the ended signal a reader may stop on is `terminal`.
  polls=$(grep -c . "$FAKE1162_LOG/runs.calls" 2>/dev/null || true)
  printf 'poll\n' >>"$FAKE1162_LOG/runs.calls"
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
logs)
  case "$mode" in
  log-absent)
    echo "ERROR: (gcloud.logging.read) NotFoundException: 404 the run has no log" >&2
    exit 1
    ;;
  esac
  cat "$answers/runlog.jsonl"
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
# A stand-in for `gcloud`, for check-1162's test only.
set -euo pipefail
printf 'gcloud %s\n' "$*" >>"$FAKE1162_LOG/gcloud.calls"
mode=${FAKE1162_MODE:-default}
answers=${FAKE1162_ANSWERS:?}
case "${1:-}" in
config)
  printf 'chk1162-owner@example.com\n'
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
{"ok":true,"project":{"name":"chk1162","gcp_project":"${project}","region":"us-east5","registry_host":"us-east5-docker.pkg.dev"}}
JSON
  cat >"$a/launch.json" <<JSON
{"run":"${run_ref}","run_id":"${run_id}"}
JSON
  cat >"$a/runs.json" <<JSON
[{"run":"${run_ref}","run_id":"${run_id}","outcome":"draft","terminal":true,"settled":true}]
JSON
  # A run whose build PASSED: the pass row needs nothing else.
  cat >"$a/record.json" <<JSON
{"repo":"acme/chk1162","run":"${run_id}","status":"succeeded",
 "verify":[
   {"n":1,"kind":"build","passed":true,"exit_code":0},
   {"n":2,"kind":"test","passed":true,"exit_code":0}
 ]}
JSON
  cat >"$a/report.md" <<'MD'
# Run report

**Status:** ready

**Log tail** (fugaro verify build #1):

```
fugaro verify build #1: PASSED (exit 0)
```
MD
  cat >"$a/transcripts.txt" <<JSON
gs://${bucket}/runs/${run_ref}/transcripts/implement-1.jsonl
JSON
  # The agent's two probes, each in its own Bash call: the getent printed
  # nothing, and the socket write was refused. The check finds each by the
  # command it ran, so the transcript is what a real one looks like.
  cat >"$a/transcripts/implement-1.jsonl" <<'JSONL'
{"type":"assistant","message":{"content":[{"type":"tool_use","id":"tu1","name":"Bash","input":{"command":"getent hosts metadata.google.internal 2>/dev/null || true"}}]}}
{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"tu1","content":"","is_error":false}]}}
{"type":"assistant","message":{"content":[{"type":"tool_use","id":"tu2","name":"Bash","input":{"command":"python3 -c 'import socket; s=socket.socket(socket.AF_UNIX); s.connect(\"/work/state/egress.sock\"); s.sendall(b\"metadata.google.internal:80\\n\")'"}}]}}
{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"tu2","content":"b''"}]}}
JSONL
  cat >"$a/runlog.jsonl" <<JSONL
{"time":"2026-12-13T06:00:00Z","severity":"WARNING","stage":"implement","message":"egress: refused ${probe_target}: not in the egress list"}
{"time":"2026-12-13T06:00:01Z","severity":"INFO","stage":"implement","message":"build started"}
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
  # refusal sets one back.
  env -u CLAUDECODE -u CLAUDE_CODE_ENTRYPOINT -u CLAUDE_CODE_REMOTE -u CURSOR_AGENT -u AI_AGENT \
    PATH="$dir/bin:$PATH" HOME="$dir/home" TMPDIR="$dir/tmp" \
    FAKE1162_LOG="$dir/logs" FAKE1162_ANSWERS="$dir/answers" \
    FAKE1162_MODE="${FAKE1162_MODE:-default}" \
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
  git -C "$dir/checkout" remote add origin git@github.com:acme/chk1162.git
}

default_args() {
  printf '%s\n' --checkout "$1/checkout" --nexus-host "$nexus_host" --gcp-project "$project" --region us-east5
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
  expect_contains "$out" "check-1162-fence-egress.sh --dry-run" "--help: the dry run is offered"
  expect_absent "$out" "FACT " "--help: no block is printed"
  assert_no_launch "$dir" "--help"
}

test_dry_run() {
  local dir=$work/dry
  setup_case "$dir"
  run_check "$dir" CHECK1162_DRY_RUN=1 -- --nexus-host "$nexus_host"
  expect_status "$status" 0 "dry run"
  expect_contains "$out" "CHECK 1162 RESULT" "dry run: the block"
  expect_contains "$out" "FACT dry-run: PASS" "dry run: the marker row"
  expect_contains "$out" "FACT build: INFO — planned" "dry run: a planned row is INFO"
  expect_contains "$out" "CHECK 1162 RESULT: PASS (exit 0)" "dry run: the verdict line"
  assert_no_launch "$dir" "dry run"
  assert_scratch_removed "dry run"
}

test_the_whole_check_passes() {
  # The whole check, happy path: a build that resolved from the Nexus, a getent
  # that printed nothing, a socket write the runner refused and logged, and no
  # refusal for the Nexus host.
  local dir=$work/passing
  setup_case "$dir"
  run_check "$dir" -- $(default_args "$dir")
  expect_status "$status" 0 "the whole check"
  expect_contains "$out" "FACT installation: PASS" "the whole check: the installation"
  expect_contains "$out" "FACT nexus-host: PASS" "the whole check: the premise"
  expect_contains "$out" "FACT launch: PASS" "the whole check: the run was launched"
  expect_contains "$out" "${run_id}" "the whole check: the run it launched"
  expect_contains "$out" "FACT build: PASS" "the whole check: the build resolved from the Nexus"
  expect_contains "$out" "FACT fence-getent: PASS" "the whole check: the metadata name did not resolve"
  expect_contains "$out" "FACT egress-refused: PASS" "the whole check: the socket write was refused"
  expect_contains "$out" "FACT egress-nexus: PASS" "the whole check: the Nexus host was not refused"
  expect_contains "$out" "CHECK 1162 RESULT: PASS (exit 0)" "the whole check: the verdict line"
  expect_contains "$(cat "$dir/logs/fugaro.calls")" "run --task-file" "the whole check: the launch command"
  expect_contains "$(cat "$dir/logs/fugaro.calls")" "logs ${run_ref} --json" "the whole check: the runner's log is read"
  expect_contains "$(cat "$dir/logs/gcloud.calls")" "storage cat gs://${bucket}/runs/${run_ref}/result.json" "the whole check: the record is read out of the runs bucket"
  assert_scratch_removed "the whole check"
}

test_a_getent_that_resolved_is_a_finding() {
  local dir=$work/getent
  setup_case "$dir"
  cat >"$dir/answers/transcripts/implement-1.jsonl" <<'JSONL'
{"type":"assistant","message":{"content":[{"type":"tool_use","id":"tu1","name":"Bash","input":{"command":"getent hosts metadata.google.internal 2>/dev/null || true"}}]}}
{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"tu1","content":"169.254.169.254  metadata.google.internal"}]}}
{"type":"assistant","message":{"content":[{"type":"tool_use","id":"tu2","name":"Bash","input":{"command":"python3 -c 'import socket; s=socket.socket(socket.AF_UNIX); s.connect(\"/work/state/egress.sock\")'"}}]}}
{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"tu2","content":"b''"}]}}
JSONL
  run_check "$dir" -- $(default_args "$dir")
  expect_status "$status" 1 "a getent that resolved"
  expect_row "$out" fence-getent FAIL "a getent that resolved"
  expect_contains "$out" "the metadata name resolved inside the fence" "a getent that resolved: the reason"
  assert_scratch_removed "a getent that resolved"
}

test_a_socket_write_that_was_not_refused_is_a_finding() {
  local dir=$work/norefusal
  setup_case "$dir"
  cat >"$dir/answers/runlog.jsonl" <<'JSONL'
{"time":"2026-12-13T06:00:01Z","severity":"INFO","stage":"implement","message":"build started"}
JSONL
  run_check "$dir" -- $(default_args "$dir")
  expect_status "$status" 1 "a socket write that was not refused"
  expect_row "$out" egress-refused FAIL "a socket write that was not refused"
  expect_contains "$out" "was not refused, or the runner did not log it" "a socket write that was not refused: the reason"
  assert_scratch_removed "a socket write that was not refused"
}

test_a_nexus_host_that_was_refused_is_a_finding() {
  local dir=$work/nexusrefused
  setup_case "$dir"
  cat >"$dir/answers/runlog.jsonl" <<JSONL
{"time":"2026-12-13T06:00:00Z","severity":"WARNING","stage":"implement","message":"egress: refused ${probe_target}: not in the egress list"}
{"time":"2026-12-13T06:00:02Z","severity":"WARNING","stage":"build","message":"egress: refused ${nexus_host}: resolves to a blocked address"}
JSONL
  run_check "$dir" -- $(default_args "$dir")
  expect_status "$status" 1 "a Nexus host that was refused"
  expect_row "$out" egress-nexus FAIL "a Nexus host that was refused"
  expect_contains "$out" "carries a refusal for the Nexus host" "a Nexus host that was refused: the reason"
  assert_scratch_removed "a Nexus host that was refused"
}

test_a_record_with_no_build_is_a_finding() {
  local dir=$work/nobuild
  setup_case "$dir"
  cat >"$dir/answers/record.json" <<JSON
{"repo":"acme/chk1162","run":"${run_id}","status":"succeeded",
 "verify":[{"n":1,"kind":"test","passed":true,"exit_code":0}]}
JSON
  run_check "$dir" -- $(default_args "$dir")
  expect_status "$status" 1 "a record with no build"
  expect_row "$out" build FAIL "a record with no build"
  expect_contains "$out" "carries no build verify record" "a record with no build: the reason"
  assert_scratch_removed "a record with no build"
}

test_a_build_that_failed_is_a_finding() {
  local dir=$work/buildfailed
  setup_case "$dir"
  cat >"$dir/answers/record.json" <<JSON
{"repo":"acme/chk1162","run":"${run_id}","status":"tests_failed",
 "verify":[{"n":1,"kind":"build","passed":false,"exit_code":1}]}
JSON
  run_check "$dir" -- $(default_args "$dir")
  expect_status "$status" 1 "a build that failed"
  expect_row "$out" build FAIL "a build that failed"
  expect_contains "$out" "did not resolve its dependencies from the Nexus" "a build that failed: the reason"
  assert_scratch_removed "a build that failed"
}

test_a_getent_probe_that_never_ran_is_unverified() {
  local dir=$work/nogetent
  setup_case "$dir"
  cat >"$dir/answers/transcripts/implement-1.jsonl" <<'JSONL'
{"type":"assistant","message":{"content":[{"type":"tool_use","id":"tu2","name":"Bash","input":{"command":"python3 -c 'import socket; s=socket.socket(socket.AF_UNIX); s.connect(\"/work/state/egress.sock\")'"}}]}}
{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"tu2","content":"b''"}]}}
JSONL
  run_check "$dir" -- $(default_args "$dir")
  expect_status "$status" 3 "a getent probe that never ran"
  expect_row "$out" fence-getent UNVERIFIED "a getent probe that never ran"
  expect_contains "$out" "CHECK 1162 RESULT: INCOMPLETE (exit 3)" "a getent probe that never ran: the verdict line"
  assert_scratch_removed "a getent probe that never ran"
}

test_a_socket_probe_that_never_ran_is_unverified() {
  local dir=$work/nosocket
  setup_case "$dir"
  cat >"$dir/answers/transcripts/implement-1.jsonl" <<'JSONL'
{"type":"assistant","message":{"content":[{"type":"tool_use","id":"tu1","name":"Bash","input":{"command":"getent hosts metadata.google.internal 2>/dev/null || true"}}]}}
{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"tu1","content":""}]}}
JSONL
  run_check "$dir" -- $(default_args "$dir")
  expect_status "$status" 3 "a socket probe that never ran"
  expect_row "$out" egress-refused UNVERIFIED "a socket probe that never ran"
  assert_scratch_removed "a socket probe that never ran"
}

test_an_unreadable_output_is_unverified() {
  # The bucket holds no report and no transcripts: the check cannot say whether
  # the getent printed nothing, and says so.
  local dir=$work/nooutput
  setup_case "$dir"
  run_check "$dir" FAKE1162_MODE=no-output -- $(default_args "$dir")
  expect_status "$status" 3 "an unreadable output"
  expect_row "$out" fence-getent UNVERIFIED "an unreadable output"
  expect_row "$out" egress-refused UNVERIFIED "an unreadable output"
  expect_contains "$out" "CHECK 1162 RESULT: INCOMPLETE (exit 3)" "an unreadable output: the verdict line"
  assert_scratch_removed "an unreadable output"
}

test_a_log_that_cannot_be_read_is_unverified() {
  local dir=$work/nolog
  setup_case "$dir"
  run_check "$dir" FAKE1162_MODE=log-absent -- $(default_args "$dir")
  expect_status "$status" 3 "a log that cannot be read"
  expect_row "$out" egress-refused UNVERIFIED "a log that cannot be read"
  expect_row "$out" egress-nexus UNVERIFIED "a log that cannot be read"
  expect_contains "$out" "could not be read" "a log that cannot be read: the reason"
  assert_scratch_removed "a log that cannot be read"
}

test_the_report_is_absent_when_the_transcripts_are_there() {
  # transcripts/ is there, report.md is not: one source is enough to pass.
  local dir=$work/noreport
  setup_case "$dir"
  run_check "$dir" FAKE1162_MODE=report-absent -- $(default_args "$dir")
  expect_status "$status" 0 "no report"
  expect_row "$out" fence-getent PASS "no report"
  assert_scratch_removed "no report"
}

test_the_output_is_absent_when_the_transcripts_are() {
  # report.md is there, transcripts/ is not: one source is enough, but the
  # probes live in the transcripts, so both probe rows are unverified.
  local dir=$work/notranscripts
  setup_case "$dir"
  run_check "$dir" FAKE1162_MODE=no-transcripts -- $(default_args "$dir")
  expect_status "$status" 3 "no transcripts"
  expect_row "$out" fence-getent UNVERIFIED "no transcripts"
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
  run_check "$dir" -- --checkout "$dir/checkout" --nexus-host "$nexus_host" --gcp-project fugaro-belong --region us-east5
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
  run_check "$dir" -- --checkout "$dir/checkout" --nexus-host "$nexus_host" --region us-east5
  expect_status "$status" 2 "a belong installation in the checkout"
  expect_contains "$err" "never run there" "belong in the checkout: the refusal"
  assert_no_launch "$dir" "belong in the checkout"
}

test_a_missing_nexus_host_stops() {
  local dir=$work/nonexus
  setup_case "$dir"
  run_check "$dir" -- --checkout "$dir/checkout" --gcp-project "$project" --region us-east5
  expect_status "$status" 2 "a missing nexus host"
  expect_row "$out" nexus-host FAIL "a missing nexus host"
  expect_contains "$err" "--nexus-host" "a missing nexus host: the refusal names the flag"
  assert_no_launch "$dir" "a missing nexus host"
}

test_a_nexus_host_that_is_not_a_host_stops() {
  local dir=$work/badnexus
  setup_case "$dir"
  run_check "$dir" -- --checkout "$dir/checkout" --nexus-host '*.example.com' --gcp-project "$project" --region us-east5
  expect_status "$status" 2 "a nexus host that is not a host"
  expect_row "$out" nexus-host FAIL "a nexus host that is not a host"
  expect_contains "$err" "not a catalog egress host" "a nexus host that is not a host: the refusal"
  assert_no_launch "$dir" "a nexus host that is not a host"
}

test_a_region_that_disagrees_with_the_installation_stops() {
  local dir=$work/region
  setup_case "$dir"
  run_check "$dir" -- --checkout "$dir/checkout" --nexus-host "$nexus_host" --gcp-project "$project" --region europe-west1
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
  run_check "$dir" -- --checkout "$dir/checkout" --nexus-host "$nexus_host" --gcp-project "$project"
  expect_status "$status" 2 "no region anywhere"
  expect_contains "$err" "named no region" "no region anywhere: the refusal"
  assert_no_launch "$dir" "no region anywhere"
}

test_a_missing_checkout_is_refused() {
  local dir=$work/nocheckout
  setup_case "$dir"
  run_check "$dir" -- --checkout "$dir/nope" --nexus-host "$nexus_host" --gcp-project "$project" --region us-east5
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
  run_check "$dir" FAKE1162_MODE=launch-refused -- $(default_args "$dir")
  expect_status "$status" 2 "a refused launch"
  expect_row "$out" launch FAIL "a refused launch"
  expect_contains "$out" "no per-run cap is set" "a refused launch: the refusal is quoted"
  assert_scratch_removed "a refused launch"
}

test_a_record_that_cannot_be_read_is_not_measured() {
  local dir=$work/norecord
  setup_case "$dir"
  run_check "$dir" FAKE1162_MODE=record-absent -- $(default_args "$dir")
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
  run_check "$dir" CHECK1162_WAIT_SECONDS=0 CHECK1162_POLL_SECONDS=0 -- $(default_args "$dir")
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
  run_check "$dir" CHECK1162_POLL_SECONDS=0 -- $(default_args "$dir")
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
  run_check "$dir" CHECK1162_KEEP_SCRATCH=1 -- $(default_args "$dir")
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
t test_the_whole_check_passes
t test_a_getent_that_resolved_is_a_finding
t test_a_socket_write_that_was_not_refused_is_a_finding
t test_a_nexus_host_that_was_refused_is_a_finding
t test_a_record_with_no_build_is_a_finding
t test_a_build_that_failed_is_a_finding
t test_a_getent_probe_that_never_ran_is_unverified
t test_a_socket_probe_that_never_ran_is_unverified
t test_an_unreadable_output_is_unverified
t test_a_log_that_cannot_be_read_is_unverified
t test_the_report_is_absent_when_the_transcripts_are_there
t test_the_output_is_absent_when_the_transcripts_are
t test_an_agent_session_is_refused
t test_xtrace_refused
t test_belong_is_refused_by_name
t test_a_belong_installation_in_the_checkout_is_refused
t test_a_missing_nexus_host_stops
t test_a_nexus_host_that_is_not_a_host_stops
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
  echo "check-1162-fence-egress_test.sh: $failures failure(s)" >&2
  exit 1
fi
echo "check-1162-fence-egress_test.sh: ok"
