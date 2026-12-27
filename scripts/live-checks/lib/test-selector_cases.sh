#!/usr/bin/env bash
# The cases Checks 1700, 1701 and 1702 share, with a fake `fugaro` held to the real
# CLI's surface and a fake `gcloud` held to the check's allow-list. Sourced by
# each check's own test, which sets CHECK and adds its own cases.
here=$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)
script=$here/check$CHECK.sh
export LIVE_CHECK_LIB=$here/lib
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT

failures=0
fail() {
  echo "FAIL: $*" >&2
  failures=$((failures + 1))
}
expect_status() { [ "$1" = "$2" ] || fail "$3: expected exit $2, got $1: $(head -c 800 <<<"$out")"; }
expect_row() { # key state what
  awk -v k="$1" -v s="$2" '$1 == k && $2 == s { f = 1 } END { exit !f }' <<<"$out" ||
    fail "$3: expected row '$1' to read $2; got: $(head -c 1500 <<<"$out")"
}

mkdir -p "$work/bin" "$work/seen"
cat >"$work/bin/fugaro" <<'FAKE'
#!/usr/bin/env bash
set -euo pipefail
shape=$(printf '%s ' "$1" "${2:-}"; for a in "$@"; do case "$a" in (--*) printf '%s ' "$a" ;; esac; done)
marker=${FAKE_SEEN:?}/$(tr -c 'A-Za-z0-9\n' _ <<<"$shape")
if [ ! -e "$marker" ]; then
  . "${LIVE_CHECK_LIB:?}/strict.sh"
  strict_fugaro_verify "$@" || exit $?
  : >"$marker"
fi
printf 'fugaro %s\n' "$*" >>"${FAKE_DIR:?}/log"
case "$1" in
doctor) cat "$FAKE_DIR/doctor.json" ;;
run)
  cp "$3" "$FAKE_DIR/brief"
  echo '{"run":"slug/20261224-000000-new1"}'
  ;;
runs)
  [ ! -e "$FAKE_DIR/pending-after" ] || cp "$FAKE_DIR/pending-after" "$FAKE_DIR/pending"
  if [ -e "$FAKE_DIR/show-first.json" ]; then
    cat "$FAKE_DIR/show-first.json"
    rm "$FAKE_DIR/show-first.json"
  else
    cat "$FAKE_DIR/show.json"
  fi
  ;;
logs) cat "$FAKE_DIR/logs" ;;
*) exit 64 ;;
esac
FAKE
cat >"$work/bin/gcloud" <<'FAKE'
#!/usr/bin/env bash
set -euo pipefail
. "${LIVE_CHECK_LIB:?}/strict.sh"
strict_gcloud_verify "$LIVE_CHECK_LIB/allow/check${FAKE_CHECK:?}.gcloud" "$@" || exit $?
printf 'gcloud %s\n' "$*" >>"${FAKE_DIR:?}/log"
root=gs://fugaro-runs-fugaro-sandbox/cache2/slug/_tests
case "$2 $3" in
"cat $root/registry.json") cat "$FAKE_DIR/registry.json" ;;
"cat gs://fugaro-runs-fugaro-sandbox/runs/slug/20261224-000000-new1/tests.json") cat "$FAKE_DIR/tests.json" ;;
"ls $root/pending/")
  [ -s "$FAKE_DIR/pending" ] || exit 1
  sed "s|.*|$root/pending/&.json|" "$FAKE_DIR/pending"
  ;;
*) exit 64 ;;
esac
FAKE
chmod +x "$work/bin/fugaro" "$work/bin/gcloud"

git init -q -b main "$work/repo"
git -C "$work/repo" remote add origin https://github.com/acme/sandbox.git
commit_config() { # commit_config TEXT: what origin/main's fugaro.yaml holds
  printf '%s\n' "$1" >"$work/repo/fugaro.yaml"
  git -C "$work/repo" add -A
  git -C "$work/repo" -c user.name=t -c user.email=t@example.invalid commit -q --allow-empty -m config
  git -C "$work/repo" update-ref refs/remotes/origin/main HEAD
}
commit_config '    test_selection: { full_ci: { workflow: ci.yml } }'

run_case() {
  dir=$work/$1
  rm -rf "$dir"
  mkdir -p "$dir"
  printf '{"project":{"name":"sandbox","gcp_project":"fugaro-sandbox"}}' >"$dir/doctor.json"
  printf '{"outcome":"ready","pr":7,"verify":[%s,%s,%s]}' '{"runner":true,"test_selection":{"selected":3,"total":9}}' \
    '{"runner":true,"test_selection":{"selected":3,"total":9}}' '{"runner":true,"test_selection":{"selected":5,"total":9,"end":true}}' >"$dir/show.json"
  echo '{"loop":{"seconds":1200,"compile_seconds":60},"end":{"seconds":1800}}' >"$dir/tests.json"
  echo '{"message":"full CI read into the test registry","misses":0}' >"$dir/logs"
  echo '{"folded":["20261223-000000-old1"],"last_full":{"id":42}}' >"$dir/registry.json"
  echo 20261223-000000-old1 >"$dir/pending"
  echo 20261224-000000-new1 >"$dir/pending-after"
  : >"$dir/log"
  case_env=""
}
exec_case() {
  rc=0
  out=$(env -u CLAUDECODE -u CLAUDE_CODE_ENTRYPOINT -u CLAUDE_CODE_REMOTE -u CURSOR_AGENT -u AI_AGENT $case_env \
    FAKE_DIR="$dir" FAKE_CHECK="$CHECK" FAKE_SEEN="$work/seen" PATH="$work/bin:$PATH" CHECK_WAIT_SECONDS=1 CHECK_POLL_SECONDS=1 \
    bash "$script" --checkout "$work/repo" "$@" 2>"$dir/err") || rc=$?
}
no_launch() { ! grep -q '^fugaro run ' "$dir/log" || fail "$1: a run was launched"; }

test_agent() {
  local m
  for m in CLAUDECODE AI_AGENT; do
    run_case agent-$m
    case_env=$m=1 exec_case
    expect_status "$rc" 2 "agent $m"
    [ ! -s "$dir/log" ] || fail "agent $m: a call was made"
  done
}
test_forbidden() {
  local n
  for n in belong edge-devel-dimi edgeappinc; do
    run_case forbidden-$n
    printf '{"project":{"name":"%s","gcp_project":"x"}}' "$n" >"$dir/doctor.json"
    exec_case
    expect_status "$rc" 2 "$n"
    no_launch "$n"
  done
}
test_selection_off() {
  run_case off
  commit_config '    commands: {}'
  exec_case
  commit_config '    test_selection: {}'
  expect_status "$rc" 2 off
  no_launch off
}
test_dry_run() {
  run_case dry-run
  case_env=CLAUDECODE=1 exec_case --dry-run
  expect_status "$rc" 0 dry-run
  [ ! -s "$dir/log" ] || fail "dry-run: a call was made"
}
test_never_terminal() {
  run_case never-terminal
  echo '{}' >"$dir/show.json"
  exec_case
  expect_status "$rc" 2 never-terminal
}
test_early_end() {
  run_case early-end
  echo '{"status":"infra_error","outcome":"none"}' >"$dir/show-first.json"
  echo '{}' >"$dir/show.json"
  exec_case
  expect_status "$rc" 2 early-end
}
test_pass() {
  run_case pass
  exec_case
  expect_status "$rc" 0 pass
  case "$out" in *"CHECK $CHECK RESULT: PASS (exit 0)"*) ;; *) fail "pass: no result line" ;; esac
  grep -q "^# Task: check$CHECK " "$dir/brief" || fail "pass: the brief has no title"
}

# CHECK_TEST_SHARD="i/n" runs every n-th test starting at i, CHECK_TEST_ONLY=name that one alone.
t_i=0
t() {
  if [ -n "${CHECK_TEST_ONLY:-}" ]; then
    [ "$1" = "$CHECK_TEST_ONLY" ] || return 0
  elif [ -n "${CHECK_TEST_SHARD:-}" ]; then
    [ $(((t_i = t_i + 1) % ${CHECK_TEST_SHARD#*/})) -eq "${CHECK_TEST_SHARD%/*}" ] || return 0
  fi
  "$@"
}
run_tests() { # run_tests CASE...: the shared cases and the check's own
  local c
  for c in test_pass test_agent test_forbidden test_selection_off test_dry_run test_never_terminal test_early_end "$@"; do t "$c"; done
  [ "$failures" = 0 ] || { echo "$failures failure(s)" >&2; exit 1; }
  echo "check${CHECK}_test.sh: ok"
}
