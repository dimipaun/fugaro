#!/usr/bin/env bash
# Tests for scripts/live-checks/check1820.sh. The fake `fugaro` is 0.52.0 until the
# fake `brew` upgrades it, and refuses each release's calls the way the real ones do.
# Nothing reaches a cloud.
#
# Usage: bash scripts/live-checks/check1820_test.sh
set -euo pipefail
here=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
script=$here/check1820.sh
export LIVE_CHECK_LIB=$here/lib
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT

failures=0
fail() {
  echo "FAIL: $*" >&2
  failures=$((failures + 1))
}
expect_status() { [ "$1" = "$2" ] || fail "$3: expected exit $2, got $1: $(head -c 2500 <<<"$out") $(tail -c 800 "$dir/err")"; }
expect_row() { # key state what
  awk -v k="$1" -v s="$2" '$1 == k && $2 == s { f = 1 } END { exit !f }' <<<"$out" ||
    fail "$3: expected row '$1' to read $2; got: $(head -c 2500 <<<"$out")"
}
expect_text() { case "$out" in *"$1"*) ;; *) fail "$2: expected '$1' in: $(head -c 2500 <<<"$out")" ;; esac; }
runs() { grep -c '^fugaro run ' "$dir/log" || :; }

mkdir -p "$work/bin"
cat >"$work/bin/fugaro" <<'FAKE'
#!/usr/bin/env bash
set -euo pipefail
. "${LIVE_CHECK_LIB:?}/strict.sh"
cd_dir=$PWD
cd "${FAKE_DIR:?}"
printf 'fugaro %s\n' "$*" >>log
old() { [ ! -e upgraded ]; }
if old && [ "$1 ${2:-}" = "project profile" ]; then # 0.52.0's own command
  case "$*" in
  "project profile ls") ;;
  "project profile add check1820 --cpu 2 --memory 4Gi") : >shape ;;
  "project profile rm check1820") rm shape ;;
  *) exit 64 ;;
  esac
  exit 0
fi
strict_fugaro_verify "$@" || exit $?
# The new release refuses a local config of the old names in every command but these.
if ! old && [ ! -e renamed ]; then
  case "$1" in update | version | doctor) ;; *) echo "profiles is now job_shapes: run fugaro update" >&2; exit 1 ;; esac
fi
publish() { # KEY-OF-SHAPES KEY-OF-TEMPLATES
  { printf '%s:\n  standard: { cpu: 2 }\n' "$1"; [ ! -e shape ] || printf '  check1820:\n    cpu: 2\n'; } >config.new
  { printf 'version: 1\n%s:\n' "$2"; [ ! -e template ] || printf '  check1820:\n    description: Check 1820\n'; } >repos.new
  for f in config repos; do
    cmp -s $f.new $f || { mv $f.new $f; echo x >>$f.gen; }
  done
}
case "$1" in
version) if old; then echo "fugaro 0.52.0"; else echo "fugaro 0.53.0"; fi ;;
doctor) cat doctor.json ;;
settings)
  key=description
  if old; then key=layer.profiles.check1820.$key; else key=layer.templates.check1820.$key; fi
  [ "$3" = "$key" ] || exit 1
  if [ "$2" = set ]; then : >template; else rm template; fi
  ;;
update)
  if old; then publish profiles profiles; exit 0; fi
  [ ! -e update-fails ] || exit 1
  if [ ! -e renamed ]; then
    : >renamed
    [ ! -e keeps-old ] || { publish job_shapes profiles; exit 0; }
    : >raised
    /bin/sleep 1.5
    [ -e no-move ] || : >moved
  elif [ -e republishes ]; then echo x >>config.gen; fi
  publish job_shapes templates
  ;;
project)
  case "$2 $3" in
  "policy show")
    [ -e raised ] || { echo "the policy is version 15" >&2; exit 1; }
    if [ -e shape ]; then echo '{"policy":{"version":16,"job_shapes":{"standard":{"cpu":2},"check1820":{"cpu":2}}}}'; else echo '{"policy":{"version":16}}'; fi
    ;;
  "job-shape show") [ -e shape ] ;;
  "job-shape rm") rm shape ;;
  *) exit 64 ;;
  esac
  ;;
run)
  git -C "$cd_dir" ls-remote --exit-code --heads origin "$5" >/dev/null # the ref is on origin
  n=before
  old || n=after
  cp "$3" "brief.$n"
  cp "$cd_dir/fugaro.yaml" "yaml.$n"
  git -C "$cd_dir" push -q origin "HEAD:refs/heads/fugaro/run-$n"
  [ ! -e "launch-fails-$n" ] || exit 1
  job=fugaro-p-standard-base
  if grep -q 'job_shape: check1820' "yaml.$n" && [ ! -e wrong-job ]; then job=fugaro-p-check1820-base; fi
  printf '{"run":"slug/run-%s","branch":"fugaro/run-%s","execution":"projects/p/locations/r/jobs/%s/executions/e1"}\n' "$n" "$n" "$job"
  ;;
# The run started before the update is going until the CLI is upgraded.
runs) if old && [ ! -e ends-early ]; then echo '{"status":"running"}'; else cat show.json; fi ;;
logs) ;;
*) exit 64 ;;
esac
FAKE
cat >"$work/bin/gcloud" <<'FAKE'
#!/usr/bin/env bash
set -euo pipefail
. "${LIVE_CHECK_LIB:?}/strict.sh"
strict_gcloud_verify "$LIVE_CHECK_LIB/allow/check1820.gcloud" "$@" || exit $?
cd "${FAKE_DIR:?}"
doc() { case "$1" in gs://fugaro-runs-fugaro-sandbox/fugaro/project-config.yaml) echo config ;; gs://fugaro-runs-fugaro-sandbox/fugaro/project-repos.yaml) echo repos ;; *) exit 64 ;; esac; }
case "$1 $2" in
"run services")
  if [ -e moved ]; then printf 'creds:0.53.0\trev-2\trev-2\n'; elif [ -e raised ]; then printf 'creds:0.53.0\trev-2\trev-1\n'; else printf 'creds:0.52.0\trev-1\trev-1\n'; fi
  ;;
"storage cat") cat "$(doc "$3")" ;;
"storage objects") wc -l <"$(doc "$4").gen" ;;
"logging read")
  case "$3" in *'jsonPayload.run="run-before"'*) ;; *) exit 64 ;; esac
  case "$3" in *'purpose="forward"'*) [ -e never-served ] || echo 2026-12-30T10:00:00Z ;; *) cat lines.json ;; esac
  ;;
*) exit 64 ;;
esac
FAKE
cat >"$work/bin/brew" <<'FAKE'
#!/usr/bin/env bash
printf 'brew %s\n' "$*" >>"${FAKE_DIR:?}/log"
[ "$*" = "upgrade dimipaun/tap/fugaro" ] || exit 64
[ -e "$FAKE_DIR/no-release" ] || : >"$FAKE_DIR/upgraded"
FAKE
printf '#!/bin/sh\nexec /bin/sleep 0.3\n' >"$work/bin/sleep"
chmod +x "$work/bin/"*

line() { printf '{"timestamp":"2026-12-30T10:%s:00.1Z","jsonPayload":{"run":"run-before",%s}}' "$1" "$2"; }
served='"msg":"credsvc: audit","purpose":"forward","status":"ok"'
refused='"msg":"credsvc: refused","status":503,"read":"policy_shared"'

new_case() {
  dir=$work/$1
  mkdir -p "$dir"
  git init -q --bare -b main "$dir/origin.git"
  git init -q -b main "$dir/repo"
  git -C "$dir/repo" config user.name t
  git -C "$dir/repo" config user.email t@example.invalid
  git -C "$dir/repo" remote add origin "$dir/origin.git"
  printf 'version: 2\nworkflows:\n  web:\n    commands: { test: ["true"] }\n    timeouts: { total: 20m, stage: 10m }\n' >"$dir/repo/fugaro.yaml"
  git -C "$dir/repo" add -A
  git -C "$dir/repo" commit -qm config
  git -C "$dir/repo" push -q origin main
  printf '{"project":{"name":"sandbox","gcp_project":"fugaro-sandbox","region":"us-central1"}}' >"$dir/doctor.json"
  echo '{"outcome":"ready"}' >"$dir/show.json"
  printf '[%s,%s,%s,%s]' "$(line 09 "$served")" "$(line 07 "$refused")" "$(line 05 "$refused")" "$(line 01 "$served")" >"$dir/lines.json"
  : >"$dir/log"
  case_env=""
}
exec_case() {
  rc=0
  out=$(env -u CLAUDECODE -u CLAUDE_CODE_ENTRYPOINT -u CLAUDE_CODE_REMOTE -u CURSOR_AGENT -u AI_AGENT $case_env \
    FAKE_DIR="$dir" PATH="$work/bin:$PATH" CHECK_WAIT_SECONDS="${WAIT:-3}" CHECK_POLL_SECONDS=1 \
    sh "$script" --checkout "$dir/repo" "$@" 2>"$dir/err") || rc=$?
}
heads() { git -C "$dir/origin.git" for-each-ref --format='%(refname:short)' refs/heads; }
restored() { # nothing of the check is left
  [ "$(heads)" = main ] || fail "$1: a branch was left on origin: $(heads)"
  [ ! -e "$dir/shape" ] && [ ! -e "$dir/template" ] || fail "$1: the job shape or the template was left"
  [ "$(tail -n 1 "$dir/log")" = "fugaro update --project sandbox" ] || fail "$1: the removal was not published"
}

test_pass() {
  new_case pass
  exec_case
  expect_status "$rc" 0 pass
  local row
  for row in target upgrade update renamed again in-flight calls both; do expect_row "$row" PASS pass; done
  expect_row window INFO pass
  expect_text "2 calls, 2026-12-30T10:05:00 to 2026-12-30T10:07:00 (policy_shared 2)" pass
  expect_text "on fugaro-p-check1820-base" pass
  [ "$(runs)" = 2 ] || fail "pass: $(runs) runs were launched, not 2"
  grep -q 'total: 75m' "$dir/yaml.before" || fail "pass: the first run keeps the short timeout"
  grep -q 'template:\|job_shape:' "$dir/yaml.before" && fail "pass: the run on 0.52.0 has a new name"
  [ "$(sed -n 3,5p "$dir/yaml.after")" = "  web:
    template: check1820
    job_shape: check1820" ] || fail "pass: the second run's workflow does not set both: $(cat "$dir/yaml.after")"
  grep -q '^# Task: check1820 ' "$dir/brief.before" && grep -q '^# Task: check1820 ' "$dir/brief.after" || fail "pass: a brief has no title"
  restored pass
}
test_old_name_left() {
  new_case old-name
  : >"$dir/keeps-old"
  : >"$dir/raised"
  exec_case
  expect_row renamed FAIL old-name
  expect_text "in: project-repos.yaml" old-name
}
test_republished() {
  new_case republished
  : >"$dir/republishes"
  exec_case
  expect_status "$rc" 1 republished
  expect_row again FAIL republished
}
test_run_lost() {
  new_case lost
  echo '{"outcome":"none"}' >"$dir/show.json"
  printf '[%s,%s]' "$(line 05 "$refused")" "$(line 01 "$served")" >"$dir/lines.json"
  exec_case
  expect_status "$rc" 1 lost
  expect_row in-flight FAIL lost
  expect_row calls FAIL lost
  restored lost
}
test_window_unseen() {
  new_case unseen
  : >"$dir/no-move"
  exec_case
  expect_status "$rc" 3 unseen
  expect_row window UNVERIFIED unseen
}
test_wrong_job() {
  new_case wrong-job
  : >"$dir/wrong-job"
  exec_case
  expect_status "$rc" 1 wrong-job
  expect_row both FAIL wrong-job
}
test_no_release() { # 0.52.0 stays: it still removes what it added
  new_case no-release
  : >"$dir/no-release"
  exec_case
  expect_status "$rc" 2 no-release
  grep -q '^fugaro project profile rm check1820$' "$dir/log" || fail "no-release: the job shape was not removed on 0.52.0"
  [ ! -e "$dir/template" ] || fail "no-release: the template was left"
  expect_row cleanup INFO no-release
}
test_update_fails() { # the new CLI refuses the config: the lines to run are printed
  new_case update-fails
  : >"$dir/update-fails"
  exec_case
  expect_status "$rc" 2 update-fails
  expect_text "first: fugaro update --project sandbox" update-fails
  expect_text "fugaro project job-shape rm check1820" update-fails
  expect_text "fugaro settings unset layer.templates.check1820.description --layer project --project sandbox" update-fails
  [ "$(runs)" = 1 ] || fail "update-fails: a second run was launched"
  grep -q '^check1820-.*-before$' <<<"$(heads)" || fail "update-fails: the branch of a live run was deleted"
}
test_second_launch_fails() { # the run may be on the shape's job, so the shape stays
  new_case launch-fails
  : >"$dir/launch-fails-after"
  exec_case
  expect_status "$rc" 2 launch-fails
  expect_row restore INFO launch-fails
  [ -e "$dir/shape" ] || fail "launch-fails: the job of a run that may be going was removed"
  grep -q '^check1820-.*-after$' <<<"$(heads)" || fail "launch-fails: the branch of a run that may be going was deleted"
}
test_never_served() {
  new_case never-served
  : >"$dir/never-served"
  exec_case
  expect_status "$rc" 2 never-served
  ! grep -q '^brew' "$dir/log" || fail "never-served: the CLI was upgraded with nothing to measure"
}
test_refusals() {
  new_case agent
  case_env=CLAUDECODE=1 exec_case
  expect_status "$rc" 2 agent
  [ ! -s "$dir/log" ] || fail "agent: a call was made"
  new_case upgraded
  : >"$dir/upgraded"
  exec_case
  expect_status "$rc" 2 upgraded
  expect_text "already has the new names" upgraded
  new_case old-file
  perl -pi -e 's/^    commands/    job_profile: big\n    commands/' "$dir/repo/fugaro.yaml"
  git -C "$dir/repo" commit -qam old && git -C "$dir/repo" push -q origin main
  exec_case
  expect_status "$rc" 2 old-file
  new_case other-base
  printf 'project: another\n' >>"$dir/repo/fugaro.yaml"
  git -C "$dir/repo" commit -qam other && git -C "$dir/repo" push -q origin main
  exec_case
  expect_status "$rc" 2 other-base
  expect_text "is in project another" other-base
  ! grep -q '^fugaro \(run\|update\|project profile add\)' "$dir/log" || fail "other-base: something was written"
  local n
  for n in belong edge-devel-dimi edgeappinc another; do
    new_case forbidden-$n
    printf '{"project":{"name":"%s","gcp_project":"x","region":"r"}}' "$n" >"$dir/doctor.json"
    exec_case
    expect_status "$rc" 2 "$n"
    [ "$(cat "$dir/log")" = "fugaro doctor --json" ] || fail "$n: more than doctor was called: $(cat "$dir/log")"
  done
}
test_dry_run() {
  new_case dry-run
  case_env=CLAUDECODE=1 exec_case --dry-run
  expect_status "$rc" 0 dry-run
  [ ! -s "$dir/log" ] || fail "dry-run: a call was made"
  grep -q 'brew upgrade' "$dir/err" || fail "dry-run: the steps are not printed"
}

# CHECK_TEST_SHARD="i/n" runs every n-th test starting at i, CHECK_TEST_ONLY=name that one alone.
t_i=0
for c in test_pass test_old_name_left test_republished test_run_lost test_window_unseen test_wrong_job test_no_release test_update_fails test_second_launch_fails test_never_served test_refusals test_dry_run; do
  if [ -n "${CHECK_TEST_ONLY:-}" ]; then
    [ "$c" = "$CHECK_TEST_ONLY" ] || continue
  elif [ -n "${CHECK_TEST_SHARD:-}" ]; then
    [ $(((t_i = t_i + 1) % ${CHECK_TEST_SHARD#*/})) -eq "${CHECK_TEST_SHARD%/*}" ] || continue
  fi
  $c
done
[ "$failures" = 0 ] || { echo "$failures failure(s)" >&2; exit 1; }
echo "check1820_test.sh: ok"
