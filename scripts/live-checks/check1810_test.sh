#!/usr/bin/env bash
# Tests for scripts/live-checks/check1810.sh. The fake `fugaro run` runs the probe
# the check pushed, over fixture counter files and a fake memory hog, and pushes
# what it wrote to a run branch of a local origin. Nothing reaches a cloud.
#
# Usage: bash scripts/live-checks/check1810_test.sh
set -euo pipefail
here=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
script=$here/check1810.sh
export LIVE_CHECK_LIB=$here/lib
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT

failures=0
fail() {
  echo "FAIL: $*" >&2
  failures=$((failures + 1))
}
expect_status() { [ "$1" = "$2" ] || fail "$3: expected exit $2, got $1: $(head -c 1500 <<<"$out") $(tail -c 800 "$dir/err")"; }
expect_row() { # key state what
  awk -v k="$1" -v s="$2" '$1 == k && $2 == s { f = 1 } END { exit !f }' <<<"$out" ||
    fail "$3: expected row '$1' to read $2; got: $(head -c 1500 <<<"$out")"
}

mkdir -p "$work/bin"
cat >"$work/bin/fugaro" <<'FAKE'
#!/usr/bin/env bash
set -euo pipefail
. "${LIVE_CHECK_LIB:?}/strict.sh"
strict_fugaro_verify "$@" || exit $?
printf 'fugaro %s\n' "$*" >>"${FAKE_DIR:?}/log"
case "$1" in
doctor)
  f=$FAKE_DIR/doctor.json
  case "$PWD" in */wt) [ ! -e "$FAKE_DIR/doctor-base.json" ] || f=$FAKE_DIR/doctor-base.json ;; esac
  cat "$f"
  ;;
run)
  cp "$3" "$FAKE_DIR/brief"
  cp fugaro.yaml "$FAKE_DIR/pushed.yaml"
  git ls-remote --exit-code --heads origin "$5" >/dev/null # the ref is on origin
  git switch -qc fugaro/20261227-000000-new1
  CHECK1810_ROOT=$FAKE_DIR/root CHECK1810_HOG="sh $FAKE_DIR/hog" sh check1810-probe.sh >/dev/null
  if [ ! -e "$FAKE_DIR/no-commit" ]; then
    git add check1810.txt
    git commit -qm probe
  fi
  git push -q origin HEAD
  [ ! -e "$FAKE_DIR/launch-fails" ] || exit 1
  echo '{"run":"slug/20261227-000000-new1"}'
  ;;
runs) cat "$FAKE_DIR/show.json" ;;
logs) ;;
*) exit 64 ;;
esac
FAKE
cat >"$work/bin/gcloud" <<'FAKE'
#!/usr/bin/env bash
set -euo pipefail
. "${LIVE_CHECK_LIB:?}/strict.sh"
strict_gcloud_verify "$LIVE_CHECK_LIB/allow/check1810.gcloud" "$@" || exit $?
[ "$3" = gs://fugaro-runs-fugaro-sandbox/runs/slug/20261227-000000-new1/result.json ] || exit 64
[ ! -e "$FAKE_DIR/no-result" ] || { echo '{'; exit 0; }
echo '{"branch":"fugaro/20261227-000000-new1"}'
FAKE
chmod +x "$work/bin/fugaro" "$work/bin/gcloud"

run_case() {
  dir=$work/$1
  mkdir -p "$dir/root/proc" "$dir/root/sys/fs/cgroup"
  git init -q --bare -b main "$dir/origin.git"
  git init -q -b main "$dir/repo"
  git -C "$dir/repo" config user.name t
  git -C "$dir/repo" config user.email t@example.invalid
  git -C "$dir/repo" remote add origin "$dir/origin.git"
  printf '    commands: { build: ["true"], test: ["grep -q ok test.js"] }\n' >"$dir/repo/fugaro.yaml"
  git -C "$dir/repo" add -A
  git -C "$dir/repo" commit -qm config
  git -C "$dir/repo" push -q origin main
  printf '{"project":{"name":"sandbox","gcp_project":"fugaro-sandbox"}}' >"$dir/doctor.json"
  echo '{"outcome":"ready"}' >"$dir/show.json"
  echo 'oom_kill 0' >"$dir/root/proc/vmstat"
  echo 1000 >"$dir/root/sys/fs/cgroup/memory.peak"
  cat >"$dir/hog" <<HOG
echo 'oom_kill 1' >'$dir/root/proc/vmstat'
echo 9000 >'$dir/root/sys/fs/cgroup/memory.peak'
kill -9 \$\$
HOG
  : >"$dir/log"
  case_env=""
}
exec_case() {
  rc=0
  out=$(env -u CLAUDECODE -u CLAUDE_CODE_ENTRYPOINT -u CLAUDE_CODE_REMOTE -u CURSOR_AGENT -u AI_AGENT $case_env \
    FAKE_DIR="$dir" PATH="$work/bin:$PATH" CHECK_WAIT_SECONDS=1 CHECK_POLL_SECONDS=1 \
    sh "$script" --checkout "$dir/repo" "$@" 2>"$dir/err") || rc=$?
}
only_main() { # the probe's and the run's branches are gone, main is untouched
  [ "$(git -C "$dir/origin.git" for-each-ref --format='%(refname:short)' refs/heads)" = main ] || fail "$1: a branch was left on origin"
  [ "$(git -C "$dir/origin.git" rev-list --count main)" = 1 ] || fail "$1: main moved"
}

test_moved() {
  run_case moved
  exec_case
  expect_status "$rc" 0 moved
  expect_row counter PASS moved
  case "$out" in *"/proc/vmstat 0 -> 1, moved"*"/sys/fs/cgroup/memory.peak 1000 -> 9000, moved"*) ;; *) fail "moved: the sources are not named: $out" ;; esac
  grep -q 'test: \["sh check1810-probe.sh"\]' "$dir/pushed.yaml" || fail "moved: the probe is not the test command"
  grep -q "^# Task: check1810 " "$dir/brief" || fail "moved: the brief has no title"
  only_main moved
}
test_none_moved() {
  run_case none
  echo 'kill -9 $$' >"$dir/hog"
  exec_case
  expect_status "$rc" 1 none
  expect_row counter FAIL none
}
test_not_killed() {
  run_case survived
  echo 'exit 1' >"$dir/hog"
  exec_case
  expect_status "$rc" 3 survived
  expect_row counter UNVERIFIED survived
}
test_no_file() {
  run_case no-file
  : >"$dir/no-commit"
  exec_case
  expect_status "$rc" 2 no-file
  only_main no-file
}
test_still_running() {
  run_case running
  echo '{}' >"$dir/show.json"
  exec_case
  expect_status "$rc" 2 running
  grep -q 'refs/heads/check1810-' <<<"$(git -C "$dir/origin.git" for-each-ref refs/heads)" || fail "running: the branch of a live run was deleted"
}
test_launch_fails() { # the run started, and its ID was never read
  run_case launch-fails
  : >"$dir/launch-fails"
  exec_case
  expect_status "$rc" 2 launch-fails
  expect_row cleanup INFO launch-fails
  case "$out" in *"fugaro runs ls"*) ;; *) fail "launch-fails: the cleanup line does not say how to find the run: $out" ;; esac
  grep -q 'refs/heads/check1810-' <<<"$(git -C "$dir/origin.git" for-each-ref refs/heads)" || fail "launch-fails: the branch of a run that may be going was deleted"
}
test_unread_result() {
  run_case no-result
  : >"$dir/no-result"
  exec_case
  expect_status "$rc" 2 no-result
  case "$out" in *"the branch of run slug/20261227-000000-new1 was not read"*) ;; *) fail "no-result: the run's branch is not named: $out" ;; esac
}
test_refusals() {
  run_case agent
  case_env=CLAUDECODE=1 exec_case
  expect_status "$rc" 2 agent
  [ ! -s "$dir/log" ] || fail "agent: a call was made"
  local n
  for n in belong edge-devel-dimi edgeappinc another; do
    run_case forbidden-$n
    printf '{"project":{"name":"%s","gcp_project":"x"}}' "$n" >"$dir/doctor.json"
    exec_case
    expect_status "$rc" 2 "$n"
    ! grep -q '^fugaro run ' "$dir/log" || fail "$n: a run was launched"
    only_main "$n"
  done
}
test_base_in_another_project() { # the checkout says sandbox, its base branch does not
  run_case base-project
  printf '{"project":{"name":"another","gcp_project":"x"}}' >"$dir/doctor-base.json"
  exec_case
  expect_status "$rc" 2 base-project
  ! grep -q '^fugaro run ' "$dir/log" || fail "base-project: a run was launched"
  case "$out" in *"origin/main is not in project sandbox"*) ;; *) fail "base-project: the base branch is not named: $out" ;; esac
  only_main base-project
}
test_base_in_another_gcp_project() { # both say sandbox, over two GCP projects
  run_case base-gcp
  printf '{"project":{"name":"sandbox","gcp_project":"x"}}' >"$dir/doctor-base.json"
  exec_case
  expect_status "$rc" 2 base-gcp
  ! grep -q '^fugaro run ' "$dir/log" || fail "base-gcp: a run was launched"
  case "$out" in *"origin/main is not in GCP project fugaro-sandbox"*) ;; *) fail "base-gcp: the GCP project is not named: $out" ;; esac
  only_main base-gcp
}
test_dry_run() {
  run_case dry-run
  case_env=CLAUDECODE=1 exec_case --dry-run
  expect_status "$rc" 0 dry-run
  [ ! -s "$dir/log" ] || fail "dry-run: a call was made"
}

# CHECK_TEST_SHARD="i/n" runs every n-th test starting at i, CHECK_TEST_ONLY=name that one alone.
t_i=0
for c in test_moved test_none_moved test_not_killed test_no_file test_still_running test_launch_fails test_unread_result test_refusals test_base_in_another_project test_base_in_another_gcp_project test_dry_run; do
  if [ -n "${CHECK_TEST_ONLY:-}" ]; then
    [ "$c" = "$CHECK_TEST_ONLY" ] || continue
  elif [ -n "${CHECK_TEST_SHARD:-}" ]; then
    [ $(((t_i = t_i + 1) % ${CHECK_TEST_SHARD#*/})) -eq "${CHECK_TEST_SHARD%/*}" ] || continue
  fi
  $c
done
[ "$failures" = 0 ] || { echo "$failures failure(s)" >&2; exit 1; }
echo "check1810_test.sh: ok"
