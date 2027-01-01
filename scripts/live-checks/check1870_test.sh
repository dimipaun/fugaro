#!/usr/bin/env bash
# Tests for scripts/live-checks/check1870.sh, against a fake `fugaro` and `curl`.
# Nothing reaches a cloud, a browser or a keychain.
#
# Usage: bash scripts/live-checks/check1870_test.sh
set -euo pipefail
here=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
script=$here/check1870.sh
export LIVE_CHECK_LIB=$here/lib
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT

failures=0
fail() {
  echo "FAIL: $*" >&2
  failures=$((failures + 1))
}
expect_status() { [ "$1" = "$2" ] || fail "$3: expected exit $2, got $1: $out $(tail -c 800 "$dir/err")"; }
expect_row() { # key state what
  awk -v k="$1" -v s="$2" '$1 == k && $2 == s { f = 1 } END { exit !f }' <<<"$out" || fail "$3: expected row '$1' to read $2; got: $out"
}
expect_text() { case "$out" in *"$1"*) ;; *) fail "$2: expected '$1' in: $out" ;; esac; }
called() { grep -q "^fugaro $1" "$dir/log"; }
link=https://join.fugaro.dev/#an-invitation

mkdir -p "$work/bin"
cat >"$work/bin/fugaro" <<'FAKE'
#!/usr/bin/env bash
set -euo pipefail
. "${LIVE_CHECK_LIB:?}/strict.sh"
cd "${FAKE_DIR:?}"
printf 'fugaro %s\n' "$*" >>log
strict_fugaro_verify "$@" || exit $?
case "$1" in
login) [ ! -e login-fails ] && [ "$2" = "https://join.fugaro.dev/#an-invitation" ] ;;
logout) ;;
doctor) cat doctor.json; exit 1 ;;
run) cp "$3" brief; echo '{"run":"slug/run-1"}' ;;
watch)
  [ ! -e watch-dies ] || { echo "signed out" >&2; exit 1; }
  for _ in $(seq 200); do [ -e watch-silent ] || echo frame; /bin/sleep 0.1; done
  ;;
cancel) [ "$2" = run-1 ] ;;
runs)
  case "$2" in
  show) cat show.json ;;
  ls)
    echo x >>polls
    n=$(wc -l <polls)
    [ "$n" -gt 1 ] || exit 0
    [ "$n" -gt 2 ] || { echo "the network is down" >&2; exit 1; }
    [ ! -e never-refused ] || exit 0
    echo "not signed in: run fugaro login" >&2
    exit 1
    ;;
  esac
  ;;
*) exit 64 ;;
esac
FAKE
cat >"$work/bin/curl" <<'FAKE'
#!/usr/bin/env bash
set -euo pipefail
printf 'curl %s\n' "$*" >>"${FAKE_DIR:?}/log"
while [ $# -gt 1 ]; do [ "$1" != -D ] || head=$2; shift; done
case "$1" in
https://join.fugaro.dev/computer/) cp "$FAKE_DIR/page" "$head" ;;
https://fugaro-identity-*/assertion) cp "$FAKE_DIR/preflight" "$head" ;;
*) exit 64 ;;
esac
FAKE
printf '#!/bin/sh\nexec /bin/sleep 0.3\n' >"$work/bin/sleep"
chmod +x "$work/bin/"*
# The machine's own PATH may hold a gcloud: the check sees only these.
for t in awk bash cat cp date dirname env git grep head mkdir mktemp python3 rm sed seq tail tr wc; do
  ln -s "$(command -v "$t")" "$work/bin/$t"
done

doctor() { # the sign-in's words, and another finding's fix
  printf '{"project":{"name":"sandbox","gcp_project":"fugaro-sandbox"},"checks":[{"id":"sign-in","ok":true,"problem":"%s"},{"id":"other","ok":false,"problem":"no","fix":"%s"}]}' "$1" "$2" >"$dir/doctor.json"
}
new_case() {
  dir=$work/$1
  mkdir -p "$dir/home"
  git init -q --bare -b main "$dir/origin.git"
  git init -q -b main "$dir/repo"
  git -C "$dir/repo" config user.name t
  git -C "$dir/repo" config user.email t@example.invalid
  git -C "$dir/repo" remote add origin "$dir/origin.git"
  printf 'version: 2\nproject: sandbox\ngcp_project: %s\n' "${2:-fugaro-sandbox}" >"$dir/repo/fugaro.yaml"
  git -C "$dir/repo" add -A
  git -C "$dir/repo" commit -qm config
  git -C "$dir/repo" push -q origin main
  printf 'HTTP/2 200\r\ncontent-security-policy: connect-src https://identity.example/assertion\r\n' >"$dir/page"
  printf 'HTTP/2 204\r\naccess-control-allow-origin: https://join.fugaro.dev\r\n' >"$dir/preflight"
  doctor "signed in to sandbox as ana@example.com (operator) with fugaro login" "ask an admin"
  echo '{"status":"running"}' >"$dir/show.json"
  : >"$dir/log"
  case_env=""
}
exec_case() {
  rc=0
  out=$(env -u CLAUDECODE -u CLAUDE_CODE_ENTRYPOINT -u CLAUDE_CODE_REMOTE -u CURSOR_AGENT -u AI_AGENT \
    -u GOOGLE_APPLICATION_CREDENTIALS -u CLOUDSDK_CONFIG $case_env FAKE_DIR="$dir" HOME="$dir/home" PATH="$work/bin" \
    CHECK_WAIT_SECONDS=4 CHECK_POLL_SECONDS=1 CHECK_TOKEN_SECONDS=2 \
    bash "$script" --checkout "$dir/repo" --link "$link" "$@" 2>"$dir/err") || rc=$?
}

test_pass() {
  new_case pass
  exec_case
  expect_status "$rc" 0 pass
  local row
  for row in target deployed sign-in no-gcloud launch watch cancel removed; do expect_row "$row" PASS pass; done
  expect_text "refused: not signed in: run fugaro login" pass
  grep -q 'fugaro user revoke user:ana@example.com --role operator --scope project --gcp-project fugaro-sandbox' "$dir/err" || fail "pass: the admin's command is not printed"
  grep -q '^# Task: check1870 ' "$dir/brief" || fail "pass: the brief has no title"
  called logout || fail "pass: it did not sign out"
  ! called 'user ' || fail "pass: the check ran the admin's command"
}
test_dry_run() {
  new_case dry
  exec_case --dry-run
  expect_status "$rc" 0 dry
  [ ! -s "$dir/log" ] || fail "dry: it called $(cat "$dir/log")"
}
test_refusals() { # each stops before the sign-in
  local name
  for name in agent gcloud adc key belong page identity link; do
    new_case "no-$name" "$([ "$name" != belong ] || echo fugaro-belong)"
    case "$name" in
    agent) case_env=CLAUDECODE=1 ;;
    gcloud) ln -s /usr/bin/true "$work/bin/gcloud" ;;
    adc) mkdir -p "$dir/home/.config/gcloud" && : >"$dir/home/.config/gcloud/application_default_credentials.json" ;;
    key) case_env=GOOGLE_APPLICATION_CREDENTIALS=/nowhere ;;
    page) printf 'HTTP/2 404\r\n' >"$dir/page" ;;
    identity) printf 'HTTP/2 403\r\n' >"$dir/preflight" ;;
    esac
    if [ "$name" = link ]; then exec_case --link https://example.com/#x; else exec_case; fi
    rm -f "$work/bin/gcloud"
    expect_status "$rc" 2 "no-$name"
    ! called login || fail "no-$name: it signed in"
  done
}
test_login_fails() {
  new_case login-fails
  : >"$dir/login-fails"
  exec_case
  expect_status "$rc" 2 login-fails
  ! called run || fail "login-fails: a run was launched"
}
test_not_an_operator() {
  new_case viewer
  doctor "signed in to sandbox as ana@example.com (viewer) with fugaro login" ""
  exec_case
  expect_status "$rc" 2 viewer
  ! called 'run ' || fail "viewer: a run was launched"
  called logout || fail "viewer: it did not sign out"
}
test_doctor_asks_for_gcloud() {
  new_case asks
  doctor "signed in to sandbox as ana@example.com (operator) with fugaro login" "gcloud auth application-default login"
  exec_case
  expect_status "$rc" 1 asks
  expect_row no-gcloud FAIL asks
}
test_watch() {
  new_case watch-dies
  : >"$dir/watch-dies"
  exec_case
  expect_row watch FAIL watch-dies
  called 'cancel run-1' || fail "watch-dies: the run was left going"
  new_case watch-silent
  : >"$dir/watch-silent"
  exec_case
  expect_row watch FAIL watch-silent
  new_case ends-early
  : >"$dir/watch-silent"
  echo '{"outcome":"ready"}' >"$dir/show.json"
  exec_case
  expect_status "$rc" 3 ends-early
  expect_row watch UNVERIFIED ends-early
}
test_never_refused() {
  new_case never
  : >"$dir/never-refused"
  exec_case
  expect_status "$rc" 2 never
  expect_text "was not refused" never
}

# CHECK_TEST_SHARD="i/n" runs every n-th test starting at i, CHECK_TEST_ONLY=name that one alone.
t_i=0
for c in test_pass test_refusals test_watch test_dry_run test_login_fails test_not_an_operator test_doctor_asks_for_gcloud test_never_refused; do
  if [ -n "${CHECK_TEST_ONLY:-}" ]; then
    [ "$c" = "$CHECK_TEST_ONLY" ] || continue
  elif [ -n "${CHECK_TEST_SHARD:-}" ]; then
    [ $(((t_i = t_i + 1) % ${CHECK_TEST_SHARD#*/})) -eq "${CHECK_TEST_SHARD%/*}" ] || continue
  fi
  $c
done
[ "$failures" = 0 ] || { echo "$failures failure(s)" >&2; exit 1; }
echo "check1870_test.sh: ok"
