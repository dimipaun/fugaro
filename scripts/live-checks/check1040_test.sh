#!/usr/bin/env bash
# Tests for scripts/live-checks/check1040.sh against a fake curl on PATH:
# nothing here reaches the network, reads a real token or spends anything. The
# fake records its argv and the --config file it was handed, so the cases assert
# that the token never appears on a command line or in the output, and it serves
# the case's own status and headers, so a case says what the check makes of a
# 200 with an overage claim, a 200 served past a five-hour claim with the overage
# status allowed, the same shape with the overage status rejected (the headers
# disagree), a 429 with a unified reset, a 401 that is neither a serve nor a 429
# (it settles nothing and exits 2), an answer with no unified header at all, and
# a call that reached nothing.
#
# Usage: bash scripts/live-checks/check1040_test.sh
set -euo pipefail

here=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
script=$here/check1040.sh
work=$(mktemp -d)
cleanup_all() {
  if [ -n "${CHECK1040_TEST_KEEP:-}" ]; then echo "kept: $work" >&2; else rm -rf "$work"; fi
}
trap cleanup_all EXIT

failures=0
fail() {
  echo "FAIL: $*" >&2
  failures=$((failures + 1))
}
expect_contains() { # haystack needle what
  case "$1" in *"$2"*) ;; *) fail "$3: expected to contain '$2'; got: $(printf '%s' "$1" | head -c 800)" ;; esac
}
expect_absent() { # haystack needle what
  case "$1" in *"$2"*) fail "$3: found '$2'" ;; esac
}
expect_status() { # status want what
  [ "$1" = "$2" ] || fail "$3: expected exit $2, got $1 (stderr: $(printf '%s' "$err" | tail -c 400))"
}

[ -f "$script" ] || {
  echo "check1040_test.sh: $script does not exist" >&2
  exit 1
}

TOKEN=tok-for-the-test-0123456789

mkdir -p "$work/bin"
cat >"$work/bin/curl" <<'CURL_EOF'
#!/usr/bin/env bash
# Records argv and the --config file's content; answers the case's own status,
# headers and body. curl-exit, when present, is the exit a failed call takes.
set -euo pipefail
dir=${FAKE1040_DIR:?}
printf '%s\n' "$*" >>"$dir/argv"
cfg="" out="" hdr="" want_code=no
while [ $# -gt 0 ]; do
  case "$1" in
  --config) cfg=$2; shift 2 ;;
  -o) out=$2; shift 2 ;;
  -D) hdr=$2; shift 2 ;;
  -w) want_code=yes; shift ;;
  *) shift ;;
  esac
done
[ -z "$cfg" ] || cat "$cfg" >>"$dir/config-seen"
[ -z "$out" ] || cat "$dir/body" >"$out"
[ -z "$hdr" ] || cat "$dir/headers" >"$hdr"
if [ -f "$dir/curl-exit" ]; then
  printf '%s' "$(cat "$dir/curl.err" 2>/dev/null)" >&2
  exit "$(cat "$dir/curl-exit")"
fi
[ "$want_code" = no ] || cat "$dir/status"
CURL_EOF
chmod +x "$work/bin/curl"

# run_case NAME STATUS HEADERS BODY [env...]: runs the script in a fresh
# directory with only the fake curl's bin, standard tool paths and the caller's
# env assignments in its environment (the agent markers are out unless a case
# puts one back).
run_case() {
  local name=$1 status=$2 headers=$3 body=$4
  shift 4
  cdir=$work/$name
  mkdir -p "$cdir"
  printf '%s' "$status" >"$cdir/status"
  printf '%s' "$headers" >"$cdir/headers"
  printf '%s' "$body" >"$cdir/body"
  : >"$cdir/argv"
  : >"$cdir/config-seen"
  set +e
  out=$(cd "$cdir" && env -i HOME="$cdir" TMPDIR="$cdir" \
    PATH="$work/bin:/usr/bin:/bin:/usr/local/bin:/opt/homebrew/bin" \
    FAKE1040_DIR="$cdir" "$@" bash "$script" 2>"$cdir/err")
  status_code=$?
  set -e
  err=$(cat "$cdir/err")
}

HDRS_EXTRA=$'HTTP/2 200\r\nanthropic-ratelimit-unified-status: allowed\r\nanthropic-ratelimit-unified-representative-claim: overage\r\nanthropic-ratelimit-unified-5h-status: allowed\r\nanthropic-ratelimit-unified-5h-reset: 2026-12-09T12:00:00Z\r\n'
# A served answer past the included usage with extra usage on: the window it is
# past is still the representative claim, and the overage status is what says
# extra usage is being spent.
HDRS_EXTRA_SERVED=$'HTTP/2 200\r\nanthropic-ratelimit-unified-status: rejected\r\nanthropic-ratelimit-unified-representative-claim: five_hour\r\nanthropic-ratelimit-unified-5h-status: rejected\r\nanthropic-ratelimit-unified-5h-reset: 2026-12-09T12:00:00Z\r\nanthropic-ratelimit-unified-overage-status: allowed\r\n'
# The same shape with the overage status rejected: the headers disagree.
HDRS_DISAGREE=$'HTTP/2 200\r\nanthropic-ratelimit-unified-status: rejected\r\nanthropic-ratelimit-unified-representative-claim: five_hour\r\nanthropic-ratelimit-unified-overage-status: rejected\r\n'
HDRS_429=$'HTTP/2 429\r\nretry-after: 600\r\nanthropic-ratelimit-unified-representative-claim: five_hour\r\nanthropic-ratelimit-unified-5h-status: rejected\r\nanthropic-ratelimit-unified-5h-reset: 2026-12-09T12:00:00Z\r\n'
HDRS_401=$'HTTP/2 401\r\ncontent-type: application/json\r\n'
HDRS_PLAIN=$'HTTP/2 200\r\ncontent-type: application/json\r\n'
BODY_OK='{"content":[{"type":"text","text":"ok"}]}'

test_help_prints_usage() {
  set +e
  out=$(env -i PATH="$work/bin:/usr/bin:/bin" bash "$script" --help 2>"$work/help.err")
  status_code=$?
  set -e
  err=$(cat "$work/help.err")
  expect_status "$status_code" 0 "--help"
  expect_contains "$out" "Usage:" "--help prints the usage"
  expect_contains "$out" "CLAUDE_CODE_OAUTH_TOKEN" "--help names the token's variable"
}

test_agent_sessions_are_refused() {
  local m
  for m in CLAUDECODE CLAUDE_CODE_ENTRYPOINT CLAUDE_CODE_REMOTE CURSOR_AGENT AI_AGENT; do
    run_case "agent-$m" 200 "$HDRS_EXTRA" "$BODY_OK" CLAUDE_CODE_OAUTH_TOKEN=$TOKEN "$m=1"
    expect_status "$status_code" 2 "$m refused"
    expect_contains "$err" "coding agent's session" "$m names the session"
    expect_contains "$err" "$m" "$m names the marker"
    [ ! -s "$cdir/argv" ] || fail "$m: curl ran in an agent session"
  done
}

test_a_missing_token_is_refused() {
  run_case notoken 200 "$HDRS_EXTRA" "$BODY_OK"
  expect_status "$status_code" 2 "no token"
  expect_contains "$err" "CLAUDE_CODE_OAUTH_TOKEN is not set" "names the variable"
  [ ! -s "$cdir/argv" ] || fail "curl ran with no token"
}

test_extra_usage_is_served_and_reported() {
  run_case extra 200 "$HDRS_EXTRA" "$BODY_OK" CLAUDE_CODE_OAUTH_TOKEN=$TOKEN
  expect_status "$status_code" 0 "a served answer is not a failure"
  expect_contains "$out" "HTTP status: 200" "the status is printed"
  expect_contains "$out" "unified header: anthropic-ratelimit-unified-representative-claim: overage" "the overage claim is printed"
  expect_contains "$out" "unified header: anthropic-ratelimit-unified-5h-reset: 2026-12-09T12:00:00Z" "the reset header is printed"
  expect_contains "$out" "billed class: extra" "an overage claim reads as extra usage"
  local all=$out$err$(cat "$cdir/argv")
  expect_absent "$all" "$TOKEN" "the token never appears in output or argv"
  expect_contains "$(cat "$cdir/config-seen")" "$TOKEN" "the token reached curl through the config file"
  # The call is shaped like Claude Code's own, because `continue:` forwards it.
  local argv=$(cat "$cdir/argv")
  expect_contains "$argv" "anthropic-beta: claude-code-20250219,oauth-2025-04-20" "the call carries Claude Code's beta list"
  expect_contains "$argv" "x-app: cli" "the call carries Claude Code's x-app header"
  expect_contains "$argv" "You are Claude Code." "the call carries Claude Code's system prompt"
  [ -z "$(ls "$cdir"/check1040.* 2>/dev/null)" ] || fail "the scratch directory was left behind"
}

test_an_allowed_overage_status_reads_extra_whatever_the_claim() {
  run_case extra-served 200 "$HDRS_EXTRA_SERVED" "$BODY_OK" CLAUDE_CODE_OAUTH_TOKEN=$TOKEN
  expect_status "$status_code" 0 "a served answer is not a failure"
  expect_contains "$out" "unified header: anthropic-ratelimit-unified-representative-claim: five_hour" "the five-hour claim is still printed"
  expect_contains "$out" "billed class: extra" "an allowed overage status reads as extra usage, whatever the representative claim names"
  expect_contains "$out" "overage status is allowed" "the reading names the overage status"
}

test_headers_that_disagree_read_unknown() {
  run_case disagree 200 "$HDRS_DISAGREE" "$BODY_OK" CLAUDE_CODE_OAUTH_TOKEN=$TOKEN
  expect_status "$status_code" 0 "a served answer is still read"
  expect_contains "$out" "billed class: unknown" "a rejected overage status under a five-hour claim is a disagreement, not a class"
  expect_contains "$out" "the headers disagree" "the reading says the headers disagree"
}

test_a_disabled_overage_is_incomplete() {
  run_case capped 429 "$HDRS_429"$'anthropic-ratelimit-unified-overage-status: rejected\r\nanthropic-ratelimit-unified-overage-disabled-reason: org_spend_cap_reached\r\n' '{"error":{"type":"rate_limit_error"}}' CLAUDE_CODE_OAUTH_TOKEN=$TOKEN
  expect_status "$status_code" 2 "no extra usage to spend settles nothing"
  expect_contains "$out" "overage-disabled-reason: org_spend_cap_reached" "the reason header is printed"
  expect_contains "$err" "extra usage is not available (org_spend_cap_reached)" "the refusal names the reason"
  expect_absent "$out" "billed class" "no class is read off an unarranged state"
}

test_a_429_with_a_unified_reset_is_reported() {
  run_case limited 429 "$HDRS_429" '{"error":{"type":"rate_limit_error"}}' CLAUDE_CODE_OAUTH_TOKEN=$TOKEN
  expect_status "$status_code" 0 "a 429 is a finding, not a failure of the check"
  expect_contains "$out" "HTTP status: 429" "the 429 is printed"
  expect_contains "$out" "unified header: anthropic-ratelimit-unified-5h-status: rejected" "the rejected status is printed"
  expect_contains "$out" "billed class: included" "the five-hour representative claim reads as included"
  expect_contains "$out" "refused with 429" "the reading names the refusal"
  expect_absent "$out$err" "$TOKEN" "429: no token in output"
}

test_an_answer_that_is_neither_a_serve_nor_a_429_is_incomplete() {
  run_case unauthorized 401 "$HDRS_401" '{"error":{"type":"authentication_error"}}' CLAUDE_CODE_OAUTH_TOKEN=$TOKEN
  expect_status "$status_code" 2 "a 401 is neither a serve nor a 429, so it settles nothing"
  expect_contains "$out" "HTTP status: 401" "the 401 is printed"
  expect_contains "$err" "nothing is settled" "the refusal says nothing is settled"
  expect_absent "$out$err" "$TOKEN" "401: no token in output or error"
}

test_no_unified_headers_reads_unknown() {
  run_case plain 200 "$HDRS_PLAIN" "$BODY_OK" CLAUDE_CODE_OAUTH_TOKEN=$TOKEN
  expect_status "$status_code" 0 "an answer with no unified header is still read"
  expect_contains "$out" "unified header: (none" "the absence is stated"
  expect_contains "$out" "billed class: unknown" "no claim to read is unknown"
}

test_a_call_that_reached_nothing_is_incomplete() {
  run_case dead 000 "$HDRS_PLAIN" "" CLAUDE_CODE_OAUTH_TOKEN=$TOKEN
  printf '7' >"$work/dead/curl-exit"
  printf 'curl: (7) Failed to connect' >"$work/dead/curl.err"
  : >"$work/dead/argv"; : >"$work/dead/config-seen"
  set +e
  out=$(cd "$work/dead" && env -i HOME="$work/dead" TMPDIR="$work/dead" \
    PATH="$work/bin:/usr/bin:/bin:/usr/local/bin:/opt/homebrew/bin" \
    FAKE1040_DIR="$work/dead" CLAUDE_CODE_OAUTH_TOKEN=$TOKEN bash "$script" 2>"$work/dead/err")
  status_code=$?
  set -e
  err=$(cat "$work/dead/err")
  expect_status "$status_code" 2 "a call that reached nothing is incomplete"
  expect_contains "$err" "could not be made" "the refusal says the call was not made"
  expect_absent "$out$err" "$TOKEN" "no token in output or error"
}

test_the_model_is_overridable() {
  run_case model 200 "$HDRS_EXTRA" "$BODY_OK" CLAUDE_CODE_OAUTH_TOKEN=$TOKEN
  set +e
  out=$(cd "$work/model" && env -i HOME="$work/model" TMPDIR="$work/model" \
    PATH="$work/bin:/usr/bin:/bin:/usr/local/bin:/opt/homebrew/bin" \
    FAKE1040_DIR="$work/model" CLAUDE_CODE_OAUTH_TOKEN=$TOKEN \
    bash "$script" --model claude-sonnet-5 2>"$work/model/err")
  status_code=$?
  set -e
  err=$(cat "$work/model/err")
  expect_status "$status_code" 0 "--model override"
  expect_contains "$(cat "$work/model/argv")" "claude-sonnet-5" "the model reaches the request"
}

test_an_unknown_argument_is_refused() {
  set +e
  err=$(env -i PATH="$work/bin:/usr/bin:/bin" bash "$script" --nope 2>&1 >/dev/null)
  status_code=$?
  set -e
  expect_status "$status_code" 2 "unknown argument"
  expect_contains "$err" "unknown argument" "the refusal names the argument"
}

# Sharding, so a Go test could run these side by side: CHECK_TEST_SHARD="i/n"
# runs every n-th case starting at i, CHECK1040_TEST_ONLY=name runs that one.
test_index=0
t() {
  local i=$test_index
  test_index=$((test_index + 1))
  if [ -n "${CHECK1040_TEST_ONLY:-}" ]; then
    [ "$1" = "$CHECK1040_TEST_ONLY" ] || return 0
  elif [ -n "${CHECK_TEST_SHARD:-}" ]; then
    [ $((i % ${CHECK_TEST_SHARD#*/})) -eq "${CHECK_TEST_SHARD%/*}" ] || return 0
  fi
  "$1"
}

t test_help_prints_usage
t test_agent_sessions_are_refused
t test_a_missing_token_is_refused
t test_extra_usage_is_served_and_reported
t test_an_allowed_overage_status_reads_extra_whatever_the_claim
t test_headers_that_disagree_read_unknown
t test_a_disabled_overage_is_incomplete
t test_a_429_with_a_unified_reset_is_reported
t test_an_answer_that_is_neither_a_serve_nor_a_429_is_incomplete
t test_no_unified_headers_reads_unknown
t test_a_call_that_reached_nothing_is_incomplete
t test_the_model_is_overridable
t test_an_unknown_argument_is_refused

if [ "$failures" -ne 0 ]; then
  echo "check1040_test.sh: $failures failure(s)" >&2
  exit 1
fi
echo "check1040_test.sh: ok"
