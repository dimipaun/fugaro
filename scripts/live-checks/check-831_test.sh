#!/usr/bin/env bash
# Tests for scripts/live-checks/check-831.sh, with a fake `fugaro`, `gcloud` and
# `curl` and a local origin. Each case bends one answer and holds its row to it.
# Nothing reaches a cloud.
#
# Usage: bash scripts/live-checks/check-831_test.sh
set -euo pipefail
here=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
script=$here/check-831.sh
export LIVE_CHECK_LIB=$here/lib
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
sa=second@fugaro-dev.iam.gserviceaccount.com

failures=0
fail() {
  echo "FAIL: $*" >&2
  failures=$((failures + 1))
}
expect_status() { [ "$rc" = "$1" ] || fail "$2: expected exit $1, got $rc: $(head -c 3000 <<<"$out") $(tail -c 800 "$dir/err")"; }
expect_row() { # key state what
  awk -v k="$1" -v s="$2" '$1 == k && $2 == s { f = 1 } END { exit !f }' <<<"$out" ||
    fail "$3: expected row '$1' to read $2; got: $(head -c 3000 <<<"$out")"
}
expect_text() { case "$out" in *"$1"*) ;; *) fail "$2: expected '$1' in: $(head -c 3000 <<<"$out")" ;; esac; }
called() { grep -qF -- "$1" "$dir/log"; }

mkdir -p "$work/bin"
cat >"$work/bin/fugaro" <<'FAKE'
#!/usr/bin/env bash
set -euo pipefail
. "${LIVE_CHECK_LIB:?}/strict.sh"
strict_fugaro_verify "$@" || exit $?
checkout=$PWD
cd "${FAKE_DIR:?}"
who=owner
[ -z "${CLOUDSDK_AUTH_IMPERSONATE_SERVICE_ACCOUNT:-}" ] || who=launcher
printf '%s: fugaro %s\n' "$who" "$*" >>log
case "$1" in run | cancel | watch | runs) [ "$who" = launcher ] && grep -q '"impersonated_service_account"' "$GOOGLE_APPLICATION_CREDENTIALS" || exit 65 ;; backends | update) [ "$who" = owner ] || exit 65 ;; esac
case "$1" in
doctor) cat doctor.json ;;
run)
  grep -qx 'backend: cloud-batch' "$FUGARO_CONFIG"
  if [ -e opted-out ] && [ ! -e still-launches ]; then
    if grep -q 'opt_in: withdrawn' "$FUGARO_CONFIG"; then echo "the published batch block's opt-in fact is withdrawn" >&2; else : >service-asked; echo "the credentials service refused the launch" >&2; fi
    exit 1
  fi
  echo x >>launches
  n=$(grep -c x launches)
  git -C "$checkout" push -q origin "main:refs/heads/fugaro/r$n"
  if [ "$n" = 1 ]; then
    git clone -q -b fugaro/r1 "$(git -C "$checkout" remote get-url origin)" agent
    cp docker.txt agent/check831.txt
    git -C agent add . && git -C agent commit -qm x && git -C agent push -q
  fi
  : >"job-j$n"
  printf '{"run":"slug/r%s","branch":"fugaro/r%s","execution":"projects/fugaro-dev/locations/r/jobs/j%s"}\n' "$n" "$n" "$n"
  ;;
runs) if [ "$2" = ls ]; then echo '[{"run":"slug/r1"}]'; else cat show.json; fi ;;
watch) [ ! -e watch-denied ] || { echo "PERMISSION_DENIED: batch.jobs.list" >&2; exit 1; }; echo '{"run":"slug/r1"}' ;;
logs) ;;
cancel)
  [ ! -e cancel-denied ] || { echo "googleapi: Error 403: the cancel is denied" >&2; exit 1; }
  echo CANCELLED >state
  echo '{"status":"cancelled","hard":true}'
  ;;
backends)
  [ ! -e in-flight ] || { echo "refusing to opt out: 1 run in flight" >&2; exit 1; }
  : >opted-out
  perl -pi -e 's/opt_in: in$/opt_in: withdrawn/' "$XDG_CONFIG_HOME/fugaro/projects/fugaro.yaml"
  ;;
update) ;;
*) exit 64 ;;
esac
FAKE
cat >"$work/bin/gcloud" <<'FAKE'
#!/usr/bin/env bash
set -euo pipefail
. "${LIVE_CHECK_LIB:?}/strict.sh"
strict_gcloud_verify "$LIVE_CHECK_LIB/allow/check-831.gcloud" "$@" || exit $?
cd "${FAKE_DIR:?}"
printf 'gcloud %s\n' "$*" >>log
case "$1 $2 ${3:-}" in
"config get-value account") echo owner@example.com ;;
"auth print-access-token "*) [ ! -e no-token ] && echo fake-launcher-token ;;
"auth print-identity-token "*) [ -e granted ] && echo fake-batch-token ;;
"iam service-accounts add-iam-policy-binding") : >granted ;;
"iam service-accounts remove-iam-policy-binding") rm granted ;;
"batch jobs describe") [ -e "job-$4" ] && sed "s/@RUN@/slug\/r${4#j}/; s/@STATE@/$(cat state)/" job.json ;;
"batch jobs delete") rm "job-$4" ;;
"run jobs list") echo '[{"image": "reg/go@sha256:1"}]' ;;
"compute instances list") cat vm ;;
"storage cat "*) echo '{"status":"running"}' ;;
"logging read "*)
  case "$3" in
  *"claimed its identity"*'"r1"'*) [ -e no-claim ] || echo '[{"jsonPayload": {}}]' ;;
  *"not opted in"*) [ ! -e service-asked ] || echo '[{"jsonPayload": {}}]' ;;
  esac
  ;;
*) exit 64 ;;
esac
FAKE
cat >"$work/bin/curl" <<'FAKE'
#!/usr/bin/env bash
set -euo pipefail
cd "${FAKE_DIR:?}"
printf 'curl %s\n' "$*" >>log
while [ $# -gt 0 ]; do
  case "$1" in
  -o) out=$2; shift ;;
  -H) case "$2" in @*) header=${2#@} ;; esac; shift ;;
  --data-binary) body=${2#@}; shift ;;
  https://*) url=$1 ;;
  esac
  shift
done
who=launcher
grep -q fake-launcher-token "$header" || who=batch
case "$who $url" in
"launcher "*cloudresourcemanager*) f=held ;;
"launcher "*batch.googleapis.com*) f=create ;;
"launcher "*iam.googleapis.com*) f=acts ;;
"launcher "*iamcredentials*) f=mint ;;
"batch https://service.example/v1/identity/claim") f=claim; grep -q '"ticket": "fake-ticket"' "$body" ;;
*) exit 64 ;;
esac
cp "$f.json" "$out"
cat "$f.code"
FAKE
printf '#!/bin/sh\n' >"$work/bin/sleep"
chmod +x "$work/bin/"*

new_case() {
  dir=$work/$1
  mkdir -p "$dir/home/.config/gcloud" "$dir/config/fugaro/projects"
  printf '[user]\n\tname = t\n\temail = t@example.com\n' >"$dir/home/.gitconfig"
  echo '{"type":"authorized_user"}' >"$dir/home/.config/gcloud/application_default_credentials.json"
  printf 'backend: cloud-run\nbatch:\n  opt_in: in\n' >"$dir/config/fugaro/projects/fugaro.yaml"
  echo '{"project":{"name":"fugaro","gcp_project":"fugaro-dev","region":"us-east5"}}' >"$dir/doctor.json"
  export HOME=$dir/home
  git init -q --bare -b main "$dir/origin"
  git clone -q "$dir/origin" "$dir/checkout" 2>/dev/null
  git -C "$dir/checkout" checkout -q -B main
  git -C "$dir/checkout" commit -q --allow-empty -m base
  git -C "$dir/checkout" push -q origin main
  : >"$dir/log"
  echo RUNNING >"$dir/state"
  echo '{"outcome":"ready","pr":7}' >"$dir/show.json"
  printf 'vm-1\ndocker works\n' >"$dir/docker.txt"
  printf 'vm-1\tfugaro-batch-job@fugaro-dev.iam.gserviceaccount.com\n' >"$dir/vm"
  cat >"$dir/job.json" <<'JSON'
{"uid":"u1","status":{"state":"@STATE@"},
 "allocationPolicy":{"serviceAccount":{"email":"fugaro-batch-job@fugaro-dev.iam.gserviceaccount.com"}},
 "taskGroups":[{"taskSpec":{"runnables":[{"container":{"imageUri":"reg/go@sha256:1"}}],
  "environment":{"variables":{"FUGARO_RUN":"@RUN@","FUGARO_IDENTITY_TICKET":"fake-ticket","FUGARO_CREDENTIALS_SERVICE_URL":"https://service.example"}}}}]}
JSON
  answer held 200 '{"permissions":["batch.jobs.delete","batch.jobs.get","batch.jobs.list"]}'
  answer create 403 '{"error":{"status":"PERMISSION_DENIED","message":"batch.jobs.create denied"}}'
  answer acts 200 '{}'
  answer mint 403 '{"error":{"status":"PERMISSION_DENIED","message":"getAccessToken denied"}}'
  answer claim 403 "{\"error\":\"identity_refused\",\"message\":\"the attestation is not this run's: a VM\"}"
}
answer() { printf '%s' "$2" >"$dir/$1.code"; printf '%s' "$3" >"$dir/$1.json"; }
exec_case() { # exec_case [ARG...]: sets out and rc
  rc=0
  out=$(env -u CLAUDECODE -u CLAUDE_CODE_ENTRYPOINT -u CLAUDE_CODE_REMOTE -u CURSOR_AGENT -u AI_AGENT -u CLOUDSDK_CONFIG \
    ${case_env:+"$case_env"} PATH="$work/bin:$PATH" FAKE_DIR="$dir" XDG_CONFIG_HOME="$dir/config" TMPDIR="$dir" \
    bash "$script" --checkout "$dir/checkout" --second-launcher "$sa" "$@" 2>"$dir/err") || rc=$?
  case "$out$(cat "$dir/err" "$dir/log")" in *fake-ticket* | *fake-launcher-token* | *fake-batch-token*) fail "$dir: a secret was printed or put in an argument" ;; esac
}
no_leftovers() {
  [ -z "$(find "$dir" -maxdepth 1 \( -name 'job-*' -o -name granted -o -name 'chk831*' \))" ] || fail "$1: left $(ls "$dir")"
  [ "$(git -C "$dir/origin" branch --format='%(refname:short)')" = main ] || fail "$1: a run's branch is still on origin"
}

test_pass() {
  new_case pass
  exec_case
  expect_status 0 pass
  for row in target launcher direct-create act-as mint launch image account ticket watch runs-ls claim pr docker cancel opt-out service; do expect_row "$row" PASS pass; done
  expect_text "to opt back in: fugaro backends use cloud-run && fugaro backends use cloud-batch && fugaro update" pass
  [ "$(grep -c 'launcher: fugaro run .*--max-usd 3' "$dir/log")" = 4 ] || fail "pass: a launch had no cost cap"
  grep -qx 'backend: cloud-run' "$dir/config/fugaro/projects/fugaro.yaml" || fail "pass: this machine's own backend changed"
  no_leftovers pass
}

test_refusals() {
  new_case refusals
  for case_env in CLAUDECODE=1 AI_AGENT=x; do
    exec_case
    expect_status 2 "$case_env"
  done
  case_env=""
  exec_case --dry-run
  expect_status 0 dry-run
  [ ! -s "$dir/log" ] || fail "refusals: an agent session or --dry-run called something: $(cat "$dir/log")"
  exec_case --second-launcher person@example.com
  expect_status 2 person
  expect_text "must be a service account" person
  : >"$dir/no-token"
  exec_case
  expect_status 2 no-token
  rm "$dir/no-token"
  perl -pi -e 's/opt_in: in/opt_in: withdrawn/' "$dir/config/fugaro/projects/fugaro.yaml"
  exec_case
  expect_status 2 not-opted-in
  for gcp in fugaro-sandbox belong; do
    echo '{"project":{"name":"x","gcp_project":"'$gcp'","region":"r"}}' >"$dir/doctor.json"
    exec_case
    expect_status 2 "$gcp"
  done
  ! called 'fugaro run' || fail "refusals: a run was launched"
}

bent() { # bent NAME ROW STATE: runs the case as bent, and reads its row
  exec_case
  expect_row "$2" "$3" "$1"
  no_leftovers "$1"
}
test_launcher_rights() {
  new_case rights
  answer held 200 '{"permissions":["batch.jobs.create","batch.jobs.delete","batch.jobs.get","batch.jobs.list"]}'
  answer create 200 '{"name":"x"}'
  answer acts 200 '{"permissions":["iam.serviceAccounts.actAs"]}'
  answer mint 200 '{"accessToken":"x"}'
  bent rights launcher FAIL
  for row in direct-create act-as mint; do expect_row "$row" FAIL rights; done
  called 'gcloud batch jobs describe chk831-direct-' || fail "rights: the job it created was not looked for"
  new_case rights-unread
  answer create 400 '{"error":{"status":"INVALID_ARGUMENT","message":"bad job"}}'
  bent rights-unread direct-create UNVERIFIED
}
test_ticket() {
  new_case ticket-served
  answer claim 200 '{"token":"x"}'
  bent ticket-served ticket FAIL
  new_case ticket-expired
  answer claim 403 '{"error":"identity_refused","message":"the ticket has expired: x"}'
  bent ticket-expired ticket UNVERIFIED
}
test_job() {
  new_case job
  perl -pi -e 's/go\@sha256:1/other/; s/\@RUN\@/slug\/else/' "$dir/job.json"
  printf 'vm-1\tother@fugaro-dev.iam.gserviceaccount.com\n' >"$dir/vm"
  : >"$dir/no-claim"
  echo '{"outcome":"none"}' >"$dir/show.json"
  echo 'docker: not found' >"$dir/docker.txt"
  bent job launch FAIL
  for row in image account claim pr docker; do expect_row "$row" FAIL job; done
  expect_status 1 job
  new_case other-daemon
  printf 'laptop\ndocker works\n' >"$dir/docker.txt"
  bent other-daemon docker UNVERIFIED
  expect_status 3 other-daemon
}
test_cancel_and_watch() {
  new_case denied
  : >"$dir/cancel-denied"
  : >"$dir/watch-denied"
  bent denied cancel FAIL
  expect_row watch FAIL denied
  expect_text "Error 403: the cancel is denied" denied
}
test_opt_out() {
  new_case in-flight
  : >"$dir/in-flight"
  bent in-flight opt-out UNVERIFIED
  expect_text "--opt-out-only" in-flight
  ! called 'fugaro update' || fail "in-flight: it updated with no opt-out"
  rm "$dir/in-flight"
  : >"$dir/log"
  exec_case --opt-out-only
  expect_status 0 opt-out-only
  expect_row opt-out PASS opt-out-only
  expect_row service PASS opt-out-only
  new_case still-launches
  : >"$dir/still-launches"
  exec_case --opt-out-only
  expect_row opt-out FAIL still-launches
  expect_row service FAIL still-launches
  no_leftovers still-launches
}

# CHECK_TEST_SHARD="i/n" runs every n-th test starting at i, CHECK_TEST_ONLY=name that one alone.
t_i=0
case_env=""
for c in test_pass test_refusals test_launcher_rights test_ticket test_job test_cancel_and_watch test_opt_out; do
  if [ -n "${CHECK_TEST_ONLY:-}" ]; then
    [ "$c" = "$CHECK_TEST_ONLY" ] || continue
  elif [ -n "${CHECK_TEST_SHARD:-}" ]; then
    [ $(((t_i = t_i + 1) % ${CHECK_TEST_SHARD#*/})) -eq "${CHECK_TEST_SHARD%/*}" ] || continue
  fi
  $c
done
[ "$failures" = 0 ] || { echo "$failures failure(s)" >&2; exit 1; }
echo "check-831_test.sh: ok"
