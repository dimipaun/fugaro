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
local_config=$XDG_CONFIG_HOME/fugaro/projects/sandbox.yaml
local_repos=$XDG_CONFIG_HOME/fugaro/projects/sandbox.repos.yaml
shape() { grep -q '^  check1820:' "$local_config"; }
add_shape() { printf '  check1820:\n    cpu: 2\n    memory: 4Gi\n' >>"$local_config"; }
rm_shape() { shape && perl -0777 -pi -e 's/^  check1820:\n(    .*\n)+//m' "$local_config"; }
if old && [ "$1 ${2:-}" = "project profile" ]; then # 0.52.0's own command
  case "$*" in
  "project profile ls") ;;
  "project profile add check1820 --cpu 2 --memory 4Gi")
    add_shape
    if [ -e add-interrupted ]; then # stop the check itself, past any subshell of it
      pid=$PPID up=$(ps -o ppid= -p "$PPID" | tr -d ' ')
      case "$(ps -o args= -p "$up")" in *bash*/check1820.sh*) pid=$up ;; esac
      kill -TERM "$pid"
    fi
    ;;
  "project profile rm check1820") rm_shape ;;
  *) exit 64 ;;
  esac
  exit 0
fi
strict_fugaro_verify "$@" || exit $?
# The new release refuses a local config of the old names in every command but these.
if ! old && [ ! -e renamed ]; then
  case "$1" in update | version | doctor) ;; *) echo "profiles is now job_shapes: run fugaro update" >&2; exit 1 ;; esac
fi
publish() { # the local files, as `fugaro update` sends them
  [ ! -e unpublished ] || ! grep -q rm_done log || return 0
  cp "$local_config" config.new
  cp "$local_repos" repos.new
  for f in config repos; do
    cmp -s $f.new $f.pub || { mv $f.new $f.pub; echo x >>$f.gen; }
  done
  if grep -q check1820 config.pub; then : >job; elif [ -e job-busy ]; then rm job-busy; else rm -f job; fi
}
case "$1" in
version) if old; then echo "fugaro 0.52.0"; else echo "fugaro 0.53.0"; fi ;;
doctor) cat doctor.json ;;
settings)
  # Both releases refuse to unset the one key a template has.
  [ "$2" = set ] || { echo "would not read back after the edit: check1820: must be a mapping, not null" >&2; exit 1; }
  old && [ "$3" = layer.profiles.check1820.description ] || exit 1
  printf 'profiles:\n  check1820:\n    description: %s\n' "$4" >>"$local_repos"
  ;;
update)
  if old; then publish; exit 0; fi
  [ ! -e update-fails ] || exit 1
  if [ ! -e renamed ]; then
    : >renamed
    perl -pi -e 's/^profiles:/job_shapes:/' "$local_config"
    [ -e keeps-old ] || perl -pi -e 's/^profiles:/templates:/' "$local_repos"
    : >raised
    /bin/sleep 1.5
    [ -e no-move ] || : >moved
  elif [ -e republishes ]; then echo x >>config.gen; fi
  publish
  ;;
project)
  case "$2 $3" in
  "policy show")
    old || [ -e raised ] || { echo "the policy is version 15" >&2; exit 1; }
    if grep -q check1820 config.pub; then echo '{"policy":{"version":16,"job_shapes":{"standard":{"cpu":2},"check1820":{"cpu":2}}}}'; else echo '{"policy":{"version":16}}'; fi
    ;;
  "job-shape show") shape ;;
  "job-shape rm") rm_shape && echo rm_done >>log ;;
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
"storage cat") cat "$(doc "$3").pub" ;;
"storage objects") wc -l <"$(doc "$4").gen" ;;
"run jobs") echo fugaro-p-standard-base; [ ! -e job ] || echo fugaro-p-check1820-base ;;
"logging read")
  case "$3" in *'jsonPayload.run="run-before"'*) ;; *) exit 64 ;; esac
  case "$3" in *'purpose="forward"'*) [ -e never-served ] || echo 2026-12-30T10:00:00Z ;; *)
    # "@N@" is N seconds after the policy was raised.
    python3 -c '
import os, re, sys, time
t = os.path.getmtime("raised")
stamp = lambda m: time.strftime("%Y-%m-%dT%H:%M:%S.1Z", time.gmtime(t + int(m.group(1))))
print(re.sub(r"@(-?\d+)@", stamp, open("lines.json").read()))' ;;
  esac
  ;;
*) exit 64 ;;
esac
FAKE
cat >"$work/bin/brew" <<'FAKE'
#!/usr/bin/env bash
printf 'brew %s\n' "$*" >>"${FAKE_DIR:?}/log"
[ "$*" = "upgrade dimipaun/tap/fugaro" ] || exit 64
[ ! -e "$FAKE_DIR/brew-fails" ] || exit 1
[ -e "$FAKE_DIR/no-release" ] || : >"$FAKE_DIR/upgraded"
FAKE
printf '#!/bin/sh\nexec /bin/sleep 0.3\n' >"$work/bin/sleep"
chmod +x "$work/bin/"*

line() { printf '{"timestamp":"@%s@","jsonPayload":{"run":"run-before",%s}}' "$1" "$2"; }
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
  printf '[%s,%s,%s,%s]' "$(line 90 "$served")" "$(line 60 "$refused")" "$(line 30 "$refused")" "$(line -60 "$served")" >"$dir/lines.json"
  config=$dir/config/fugaro/projects
  mkdir -p "$config"
  printf 'name: sandbox\nprofiles:\n  standard: { cpu: 2 }\n' >"$config/sandbox.yaml"
  printf '# mine\nversion: 1\n\ndefaults:\n  rigor: { default: pro }\n' >"$config/sandbox.repos.yaml"
  cp "$config/sandbox.repos.yaml" "$dir/repos.before"
  : >"$dir/log"
  case_env=""
}
exec_case() {
  rc=0
  out=$(env -u CLAUDECODE -u CLAUDE_CODE_ENTRYPOINT -u CLAUDE_CODE_REMOTE -u CURSOR_AGENT -u AI_AGENT $case_env \
    FAKE_DIR="$dir" XDG_CONFIG_HOME="$dir/config" PATH="$work/bin:$PATH" CHECK_WAIT_SECONDS="${WAIT:-3}" CHECK_POLL_SECONDS=1 \
    sh "$script" --checkout "$dir/repo" "$@" 2>"$dir/err") || rc=$?
}
heads() { git -C "$dir/origin.git" for-each-ref --format='%(refname:short)' refs/heads; }
restored() { # nothing of the check is left
  [ "$(heads)" = main ] || fail "$1: a branch was left on origin: $(heads)"
  ! grep -rq check1820 "$dir/config" "$dir/config.pub" "$dir/repos.pub" || fail "$1: check1820 was left"
  cmp -s "$config/sandbox.repos.yaml" "$dir/repos.before" || fail "$1: the repo settings are not what they were: $(cat "$config/sandbox.repos.yaml")"
  [ ! -e "$dir/job" ] || fail "$1: the job was left"
  expect_row restore PASS "$1"
}

test_pass() {
  new_case pass
  exec_case
  expect_status "$rc" 0 pass
  local row
  for row in target upgrade update renamed again in-flight calls both; do expect_row "$row" PASS pass; done
  expect_row window INFO pass
  expect_text "2 calls, " pass
  expect_text "(policy_shared 2)" pass
  expect_text "made 3 calls after the raise" pass
  [ "$(grep -n 'every project on this machine' "$dir/err" | head -n 1 | cut -d: -f1)" -lt "$(grep -n 'adding the job shape' "$dir/err" | head -n 1 | cut -d: -f1)" ] || fail "pass: the machine-wide upgrade is not said before the first write"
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
  printf '[%s,%s]' "$(line 30 "$refused")" "$(line -60 "$served")" >"$dir/lines.json"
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
  cmp -s "$config/sandbox.repos.yaml" "$dir/repos.before" || fail "no-release: the template was left"
  expect_row cleanup INFO no-release
}
test_update_fails() { # the new CLI refuses the config: the lines to run are printed
  new_case update-fails
  : >"$dir/update-fails"
  exec_case
  expect_status "$rc" 2 update-fails
  expect_text "first: fugaro update --project sandbox" update-fails
  expect_text "fugaro project job-shape rm check1820" update-fails
  expect_text "delete the check1820 block under profiles or templates in $config/sandbox.repos.yaml" update-fails
  expect_row restore FAIL update-fails
  [ "$(runs)" = 1 ] || fail "update-fails: a second run was launched"
  grep -q '^check1820-.*-before$' <<<"$(heads)" || fail "update-fails: the branch of a live run was deleted"
}
test_second_launch_fails() { # the run may be on the shape's job, so the shape stays
  new_case launch-fails
  : >"$dir/launch-fails-after"
  exec_case
  expect_status "$rc" 2 launch-fails
  expect_row restore FAIL launch-fails
  grep -q check1820 "$config/sandbox.yaml" || fail "launch-fails: the job of a run that may be going was removed"
  grep -q '^check1820-.*-after$' <<<"$(heads)" || fail "launch-fails: the branch of a run that may be going was deleted"
}
test_brew_fails() { # the old CLI is still there: the restore uses its names
  new_case brew-fails
  : >"$dir/brew-fails"
  exec_case
  expect_status "$rc" 2 brew-fails
  expect_text "brew upgrade dimipaun/tap/fugaro failed" brew-fails
  grep -q '^fugaro project profile rm check1820$' "$dir/log" || fail "brew-fails: the job shape was not removed on 0.52.0"
  expect_row restore PASS brew-fails
}
test_interrupted_add() { # the shape is created, and the check is stopped before it hears so
  new_case interrupted
  : >"$dir/add-interrupted"
  exec_case
  expect_status "$rc" 2 interrupted
  ! grep -q check1820 "$config/sandbox.yaml" || fail "interrupted: the job shape was left"
  out=$out$(cat "$dir/err") # the trap inherits the redirection of the call it cut
  expect_row restore PASS interrupted
}
test_restore_unpublished() { # update ends well and publishes nothing: that is not a restore
  new_case unpublished
  : >"$dir/unpublished"
  exec_case
  expect_status "$rc" 1 unpublished
  expect_row restore FAIL unpublished
  expect_text "left behind: the policy; project-config.yaml; project-repos.yaml; the job" unpublished
}
test_job_still_ending() { # the first update keeps the job, the second takes it
  new_case job-busy
  : >"$dir/job-busy"
  exec_case
  expect_status "$rc" 0 job-busy
  restored job-busy
}
test_never_met_the_update() { # every call came before the policy was raised
  new_case unmet
  printf '[%s,%s]' "$(line -30 "$served")" "$(line -60 "$served")" >"$dir/lines.json"
  exec_case
  expect_status "$rc" 3 unmet
  expect_row in-flight UNVERIFIED unmet
  expect_row calls UNVERIFIED unmet
}
test_none_refused() { # the run called through the whole window, and nothing was refused
  new_case none-refused
  local n all=""
  for n in $(seq 0 40); do all="$all$(line "$n" "$served"),"; done
  printf '[%s]' "${all%,}" >"$dir/lines.json"
  exec_case
  expect_status "$rc" 0 none-refused
  expect_row in-flight PASS none-refused
  expect_row calls INFO none-refused
}
test_drop_template() { # only the block goes, whichever name the file has
  new_case drop
  local name before after
  for name in profiles templates; do
    before="# a
$name:
  # keep
  abc: { description: a }

"
    after="  zed:
    description: z
# tail
defaults:
  check1820: mine
"
    printf '%s  check1820:\n    description: Check 1820\n%s' "$before" "$after" >"$dir/f"
    printf '%s%s' "$before" "$after" >"$dir/want"
    REPOS_FILE=$dir/f bash -c "$(sed -n '/^drop_template() {/,/^}/p' "$script"); drop_template"
    cmp -s "$dir/f" "$dir/want" || fail "drop: $name: $(diff "$dir/want" "$dir/f")"
  done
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
  new_case leftover
  printf '  check1820:\n    cpu: 2\n' >>"$config/sandbox.yaml"
  exec_case
  expect_status "$rc" 2 leftover
  expect_text "check1820 is already in" leftover
  grep -q check1820 "$config/sandbox.yaml" || fail "leftover: what this run did not add was removed"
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
for c in test_pass test_old_name_left test_republished test_run_lost test_window_unseen test_wrong_job test_no_release test_update_fails test_second_launch_fails test_brew_fails test_interrupted_add test_restore_unpublished test_job_still_ending test_never_met_the_update test_none_refused test_drop_template test_never_served test_refusals test_dry_run; do
  if [ -n "${CHECK_TEST_ONLY:-}" ]; then
    [ "$c" = "$CHECK_TEST_ONLY" ] || continue
  elif [ -n "${CHECK_TEST_SHARD:-}" ]; then
    [ $(((t_i = t_i + 1) % ${CHECK_TEST_SHARD#*/})) -eq "${CHECK_TEST_SHARD%/*}" ] || continue
  fi
  $c
done
[ "$failures" = 0 ] || { echo "$failures failure(s)" >&2; exit 1; }
echo "check1820_test.sh: ok"
