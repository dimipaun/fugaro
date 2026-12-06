#!/usr/bin/env bash
# Tests for scripts/live-checks/check-411.sh, with fake `gcloud` and `fugaro` on
# PATH: NOTHING here reaches a cloud, a project, an installation or a model, no
# agent runs a live command, and the fakes record every call they are given so a
# case can assert what the check did — and did not — do.
#
# The subject of this check is a machine with no git, so the test gives it one to
# lose: `git` is put in the fakes' own bin directory, which is on the PATH the
# check mirrors, and a case asserts the mirror left it out. The fake `fugaro`
# answers an update the way the real one answers a failure, and a troubleshoot by
# writing the record and the tree a source fetch leaves — with each case bending
# one field of it (another transport, a newer release's version, a tree that is
# not there) so the rows can be read.
#
# Usage: bash scripts/live-checks/check-411_test.sh
set -euo pipefail

here=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
script=$here/check-411.sh
work=$(mktemp -d)
cleanup_all() {
  if [ -n "${CHECK411_TEST_KEEP:-}" ]; then echo "kept: $work" >&2; else chmod -R u+w "$work" 2>/dev/null; rm -rf "$work"; fi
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
  *) fail "$3: expected to contain '$2'; got: $(printf '%s' "$1" | head -c "${CHECK411_TEST_HEAD:-900}")" ;;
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

project=fugaro-chk411-test
probe_id=update-20261111172639-48213
version=0.21.0

# --------------------------------------------------------------------- fakes
write_fake_gcloud() { # dir
  mkdir -p "$1/bin"
  cat >"$1/bin/gcloud" <<'GCLOUD_EOF'
#!/usr/bin/env bash
# A stand-in for `gcloud`, for scripts/live-checks/check-411.sh's test only. It
# answers the two reads the check makes and nothing else. Nothing here reaches a
# real project.
set -euo pipefail
printf 'gcloud %s\n' "$*" >>"$FAKE_LOG_DIR/gcloud.calls"
case "${FAKE_MODE:-default}" in
project-exists)
  if [ "${1:-}" = "projects" ] && [ "${2:-}" = "describe" ]; then
    printf '{"projectId":"%s","lifecycleState":"ACTIVE"}\n' "${3:-}"
    exit 0
  fi
  ;;
esac
case "${1:-}" in
config)
  if [ "${2:-}" = "get-value" ] && [ "${3:-}" = "account" ]; then
    printf 'chk411-owner@example.com\n'
  fi
  ;;
projects)
  if [ "${2:-}" = "describe" ]; then
    echo "ERROR: (gcloud.projects.describe) NOT_FOUND: Requested entity was not found." >&2
    exit 1
  fi
  ;;
*)
  echo "gcloud: unexpected subcommand ${1:-}" >&2
  exit 1
  ;;
esac
GCLOUD_EOF
  chmod +x "$1/bin/gcloud"
}

# write_fake_fugaro also writes the `git` the check has to lose, into the same
# bin directory: the check mirrors PATH and must leave that one name out.
write_fake_fugaro() { # dir
  mkdir -p "$1/bin"
  cat >"$1/bin/git" <<'GIT_EOF'
#!/usr/bin/env bash
# The git the check-411 test gives the check to lose: the mirror must not carry
# this name into the PATH it builds, and the check asks that PATH for git.
echo "fake git: this must never be reached by check-411.sh"
exit 97
GIT_EOF
  chmod +x "$1/bin/git"
  cat >"$1/bin/fugaro" <<'FUGARO_EOF'
#!/usr/bin/env bash
# A stand-in for `fugaro`, for scripts/live-checks/check-411.sh's test only. An
# update fails the way the real one fails and leaves the log of that failure; a
# troubleshoot writes the record, the tree and the answer a source fetch and a
# diagnosis leave — on the git-less PATH the check built, which it records.
set -euo pipefail
printf 'fugaro %s\n' "$*" >>"$FAKE_LOG_DIR/fugaro.calls"
printf 'path=%s\n' "${PATH:-}" >>"$FAKE_LOG_DIR/paths"
# Only the diagnosis is recorded here: it is the command the check builds the
# git-less, token-less environment for, and the probe beside it runs with the
# environment this shell has.
if [ "${1:-}" = troubleshoot ]; then
  printf 'project=%s\n' "${FUGARO_PROJECT:-unset}" >>"$FAKE_LOG_DIR/project"
  printf 'token=%s\n' "${GH_TOKEN:-unset}${GITHUB_TOKEN:+ and a second one}" >>"$FAKE_LOG_DIR/gh"
  # two-path: what the child's own PATH resolves `claude` to, run rather than
  # read, so a case can say which of two directories' tools the mirror kept. Only
  # this mode starts it, since `claude` may be a real client on the machine
  # running the test.
  if [ "${FAKE_MODE:-default}" = two-path ]; then
    printf 'claude=%s\n' "$(claude 2>/dev/null || echo none)" >>"$FAKE_LOG_DIR/tools"
  fi
fi

mode=${FAKE_MODE:-default}
cache=${XDG_CACHE_HOME:-$HOME/.cache}/fugaro/source
logs=${XDG_STATE_HOME:-$HOME/.local/state}/fugaro/logs

case "${1:-}" in
version) printf '%s\n' "${FAKE_VERSION:-0.21.0}" ;;
update)
  # The real `fugaro update --name` refuses at once when FUGARO_PROJECT selects
  # another project (renaming isn't supported): no run starts, so no log for the
  # diagnosis to read. The stub refuses the same way when it sees the variable,
  # which is what a case asserting the check cleared it reads.
  printf 'project=%s\n' "${FUGARO_PROJECT:-unset}" >>"$FAKE_LOG_DIR/project"
  if [ -n "${FUGARO_PROJECT:-}" ]; then
    printf 'fugaro: FUGARO_PROJECT selects project %s; --name says chk411-test (renaming a project isn'"'"'t supported)\n' "$FUGARO_PROJECT" >&2
    exit 2
  fi
  if [ "$mode" = update-succeeds ]; then
    echo "Done in 1.0s, 3 steps"
    exit 0
  fi
  if [ "$mode" = update-slow ]; then
    sleep 30
    exit 2
  fi
  mkdir -p "$logs"
  if [ "$mode" != update-no-log ]; then
    {
      printf '  the state bucket did not answer\n'
      printf 'Failed in 1.2s, 2 steps\n'
    } >"$logs/${FAKE_RUN_ID}.log"
  fi
  printf '  Help: fugaro troubleshoot %s\n' "$FAKE_RUN_ID"
  exit 2
  ;;
troubleshoot)
  # The record comes first, and it comes even for a diagnosis that ends without
  # an answer: the real command fetches the source before it acts on the
  # credential, which is why this check can measure the fetch either way.
  if [ "$mode" != no-record ]; then
    mkdir -p "$cache"
    kind=tarball
    case "$mode" in
    used-git) kind=git ;;
    esac
    recorded=${FAKE_VERSION:-0.21.0}
    case "$mode" in
    tag-version) recorded="v${recorded}" ;;
    newest-release) recorded=v0.9.9 ;;
    esac
    anchored=false
    case "$mode" in
    may-not-match) anchored=true ;;
    esac
    printf '{"version":"%s","commit":"","kind":"%s","may_not_match":%s}\n' \
      "$recorded" "$kind" "$anchored" >"$cache/record.json"
    if [ "$mode" != no-tree ]; then
      # srctree leaves the fetched tree read-only (0555 directories, files with
      # no write bit), so a removal has to widen it first: the fake leaves one
      # the same way, which is what makes the scratch-removed row fail on a
      # non-root runner.
      mkdir -p "$cache/tree/internal/cli"
      printf 'module example\n' >"$cache/tree/go.mod"
      : >"$cache/tree/internal/cli/cli.go"
      chmod 444 "$cache/tree/go.mod" "$cache/tree/internal/cli/cli.go"
      chmod 555 "$cache/tree/internal/cli" "$cache/tree/internal" "$cache/tree"
    fi
  fi
  if [ "$mode" = diag-no-login ]; then
    # claude's own refusal for a machine with no login: the source fetch above
    # already happened, then the command refuses and exits non-zero.
    printf 'fugaro troubleshoot runs on a Claude login and this machine'"'"'s claude is not logged in, so run `claude` once in a terminal and use /login — that login is what this command runs on, and Fugaro sends no token of its own\n' >&2
    exit 2
  fi
  if [ "$mode" = diag-fails ]; then
    echo "fugaro: no credential is available here" >&2
    exit 2
  fi
  if [ "$mode" = no-outcome ]; then exit 0; fi
  printf 'Run:       %s (update)\n' "${2:-}"
  printf 'Outcome:   configuration\n'
  exit 0
  ;;
*)
  echo "fugaro: unexpected subcommand ${1:-}" >&2
  exit 1
  ;;
esac
FUGARO_EOF
  chmod +x "$1/bin/fugaro"
}

# write_decoy_claude writes a stand-in `claude` into a directory of its own, so a
# case can put the same name in two directories of PATH and say which one the
# child's PATH resolves.
write_decoy_claude() { # dir text
  mkdir -p "$1"
  cat >"$1/claude" <<DECOY_EOF
#!/usr/bin/env bash
echo "$2"
DECOY_EOF
  chmod +x "$1/claude"
}

run_check() { # run_check DIR ENV... [-- ARGS...]
  local dir=$1
  shift
  local args=() cli=()
  while [ $# -gt 0 ] && [ "$1" != "--" ]; do
    args+=("$1")
    shift
  done
  if [ "${1:-}" = "--" ]; then
    shift
    cli=("$@")
  fi
  mkdir -p "$dir/state" "$dir/logs" "$dir/home" "$dir/tmp"
  : >"$dir/logs/gcloud.calls"
  : >"$dir/logs/fugaro.calls"
  : >"$dir/logs/paths"
  : >"$dir/logs/gh"
  : >"$dir/logs/tools"
  : >"$dir/logs/project"
  status=0
  local bashargs=()
  case "${cli[0]:-}" in
  -x | --xtrace)
    bashargs=(-x)
    cli=("${cli[@]:1}")
    ;;
  esac
  # PATH is the check's own PATH with the fakes first, and the environment a
  # token is normally in is filled in, so that a case can say the check removed
  # it: `should-not-be-used` is what the fake would record if it were still there.
  env \
    PATH="$dir/bin:$PATH" HOME="$dir/home" TMPDIR="$dir/tmp" \
    FAKE_LOG_DIR="$dir/logs" FAKE_MODE="${FAKE_MODE:-default}" \
    FAKE_RUN_ID="$probe_id" FAKE_VERSION="$version" \
    GH_TOKEN=should-not-be-used GITHUB_TOKEN=should-not-be-used \
    GH_CONFIG_DIR="$dir/home/.config/gh" GITHUB_ENTERPRISE_TOKEN=should-not-be-used \
    CHECK411_PROJECT="$project" \
    CHECK411_NAME=chk411-test \
    CHECK411_REGION=us-east5 \
    CHECK411_UPDATE_TIMEOUT_SECONDS="${CHECK411_UPDATE_TIMEOUT_SECONDS:-30}" \
    ${args[@]+"${args[@]}"} \
    bash ${bashargs[@]+"${bashargs[@]}"} "$script" ${cli[@]+"${cli[@]}"} >"$dir/out" 2>"$dir/err" || status=$?
  out=$(cat "$dir/out")
  err=$(cat "$dir/err")
  scratch=$(sed -n 's/^.*scratch directory: \([^ ]*\).*/\1/p' "$dir/err" | head -n 1)
}

prepare() { # dir
  mkdir -p "$1/home" "$1/tmp"
  write_fake_gcloud "$1"
  write_fake_fugaro "$1"
}

# assert_scratch_removed: the check names its scratch directory on stderr and
# removes it in its exit trap, whatever happened inside.
assert_scratch_removed() { # dir what
  [ -n "$scratch" ] || {
    fail "$2: the check named no scratch directory"
    return 0
  }
  [ ! -e "$scratch" ] || fail "$2: the scratch directory $scratch is still there"
}

# --------------------------------------------------------------- the test cases
test_help() {
  local dir=$work/help
  prepare "$dir"
  run_check "$dir" -- --help
  expect_status "$status" 0 "--help"
  expect_contains "$out" "Usage:" "--help: the usage line"
  expect_contains "$out" "bash scripts/live-checks/check-411.sh --dry-run" "--help: the dry run is offered"
  expect_absent "$out" "FACT " "--help: no block is printed"
  expect_absent "$(cat "$dir/logs/fugaro.calls")" "update" "--help: no update is run"
  # The header is the whole of what a person reading a FAIL row has to decide
  # with: a probe that succeeded exits 1 through stop(), and a header calling it
  # something the check could not measure sends them looking for a missing tool.
  expect_contains "$out" "a probe whose own \`fugaro update\` SUCCEEDED" "--help: the exit line reads a successful probe as a finding"
  expect_absent "$out" "the probe did not fail" "--help: a successful probe is not filed under what the check could not measure"
}

test_dry_run() {
  local dir=$work/dry
  prepare "$dir"
  run_check "$dir" CHECK411_DRY_RUN=1
  expect_status "$status" 0 "dry run"
  expect_contains "$out" "CHECK 411 RESULT" "dry run: the block"
  expect_contains "$out" "FACT release-build: PASS" "dry run: the build row"
  expect_contains "$out" "FACT source-kind: INFO — planned" "dry run: a planned row is INFO"
  expect_contains "$out" "CHECK 411 RESULT END (exit 0)" "dry run: the end line"
  expect_contains "$err" "the tarball of the installed version is fetched now" "dry run: the plan names the tarball"
  expect_absent "$(cat "$dir/logs/fugaro.calls")" "update" "dry run: no update is run"
  expect_absent "$(cat "$dir/logs/gcloud.calls")" "projects describe" "dry run: the project is not read either"
  assert_scratch_removed "$dir" "dry run"
}

test_happy_path() {
  local dir=$work/happy
  prepare "$dir"
  run_check "$dir"
  expect_status "$status" 0 "happy path"
  expect_contains "$out" "FACT release-build: PASS" "happy path: the build row"
  expect_contains "$out" "FACT project-absent: PASS" "happy path: the premise"
  expect_contains "$out" "FACT update-failed: PASS" "happy path: a real failed run"
  expect_contains "$out" "FACT run-logged: PASS" "happy path: the run to diagnose"
  expect_contains "$out" "${probe_id} in the state directory" "happy path: the run ID"
  expect_contains "$out" "FACT no-git: PASS" "happy path: the git-less PATH"
  expect_contains "$out" "and no git at all" "happy path: what the PATH was asked and answered"
  expect_contains "$out" "FACT no-account: PASS" "happy path: the account row"
  expect_contains "$out" "FACT source-kind: PASS" "happy path: the transport"
  expect_contains "$out" "the record says kind=tarball" "happy path: which transport"
  expect_contains "$out" "FACT source-version: PASS" "happy path: the version"
  expect_contains "$out" "the version this machine is running" "happy path: what matched"
  expect_contains "$out" "FACT source-anchored: PASS" "happy path: the anchoring"
  expect_contains "$out" "FACT source-tree: PASS" "happy path: the tree"
  expect_contains "$out" "FACT diagnosis: PASS" "happy path: the whole command ran"
  expect_contains "$out" "CHECK 411 RESULT END (exit 0)" "happy path: the end line"
  # The probe's argv, whole: the logged line has to END at the region, so a flag
  # appended to it — `--yes` above all, which the CLI no longer knows — is a
  # failure rather than a command this check silently keeps passing.
  expect_contains "$(cat "$dir/logs/fugaro.calls")" \
    "fugaro update --name chk411-test --gcp-project ${project} --region us-east5"$'\n' \
    "happy path: the probe's own command line, whole"
  # The diagnosis really ran on the PATH the check built — no git in it — and
  # with the token variables gone.
  expect_contains "$(cat "$dir/logs/fugaro.calls")" "troubleshoot ${probe_id}" "happy path: the diagnosis command"
  expect_contains "$(cat "$dir/logs/paths")" "path=${scratch}/path" "happy path: the child ran with the mirrored PATH"
  expect_absent "$(cat "$dir/logs/paths")" ":${dir}/bin" "happy path: the mirrored PATH is the only one the child got"
  expect_absent "$(cat "$dir/logs/gh")" "should-not-be-used" "happy path: no GitHub token reached the child"
  expect_contains "$(cat "$dir/logs/gh")" "token=unset" "happy path: the token variables were removed"
  assert_scratch_removed "$dir" "happy path"
}

test_the_mirrored_path_leaves_git_out() {
  # The premise of the whole check, so it is asserted on what the child was given:
  # the fake git fails loudly, and no case may reach it.
  local dir=$work/mirror
  prepare "$dir"
  run_check "$dir"
  expect_absent "$out" "fake git" "the mirrored PATH: the check never ran the git it was given to lose"
}

test_the_first_directory_of_your_path_wins() {
  # A name two of your PATH's directories both hold is run from the first, and the
  # mirror is your PATH minus git: a link written over the first one (ln -sfn)
  # would hand the diagnosis a claude you never start, which is what the no-git
  # row's claim ("mirrored from your own PATH") would then be false about.
  local dir=$work/twopath
  prepare "$dir"
  write_decoy_claude "$dir/one" "claude from the first directory"
  write_decoy_claude "$dir/two" "claude from the second directory"
  run_check "$dir" FAKE_MODE=two-path "PATH=$dir/one:$dir/two:$dir/bin:$PATH"
  expect_status "$status" 0 "two PATH directories"
  expect_contains "$out" "FACT no-git: PASS" "two PATH directories: the mirror still holds no git"
  expect_contains "$(cat "$dir/logs/tools")" "claude=claude from the first directory" \
    "two PATH directories: the child's PATH resolves claude the way yours does, from the first directory that holds it"
  expect_absent "$(cat "$dir/logs/tools")" "claude from the second directory" \
    "two PATH directories: the later directory's claude never reaches the child"
}

test_a_build_that_names_no_release_is_not_measured() {
  local dir=$work/dev
  prepare "$dir"
  run_check "$dir" FAKE_VERSION=dev
  expect_status "$status" 2 "a dev build"
  expect_contains "$out" "FACT release-build: FAIL" "a dev build: the row"
  expect_contains "$out" "D1611" "a dev build: which decision it is"
  expect_contains "$err" "could NOT measure release-build" "a dev build: the exit names the row"
  expect_absent "$(cat "$dir/logs/fugaro.calls")" "update" "a dev build: it stops before the probe"
}

test_a_version_that_is_not_a_release_is_not_measured() {
  local dir=$work/odd
  prepare "$dir"
  run_check "$dir" FAKE_VERSION=1.2
  expect_status "$status" 2 "a version that is not a release"
  expect_contains "$out" "FACT release-build: FAIL" "a version that is not a release: the row"
  expect_contains "$out" "cannot read as a release" "a version that is not a release: what it saw"
  expect_absent "$(cat "$dir/logs/fugaro.calls")" "update" "a version that is not a release: it stops before the probe"
}

test_the_xtrace_guard() {
  local dir=$work/xtrace
  prepare "$dir"
  run_check "$dir" -- -x
  expect_status "$status" 1 "bash -x"
  expect_contains "$err" "this shell is tracing" "bash -x: the guard names what it refuses"
  expect_absent "$(cat "$dir/logs/fugaro.calls")" "update" "bash -x: no update is run"
}

test_belong_is_refused_by_name() {
  local dir=$work/belong
  prepare "$dir"
  run_check "$dir" CHECK411_PROJECT=fugaro-chk411-belong
  expect_status "$status" 1 "a project naming belong"
  expect_contains "$err" "never run there" "belong: the refusal"
  expect_absent "$(cat "$dir/logs/fugaro.calls")" "update" "belong: no update is run"
}

test_a_project_that_exists_stops_the_check() {
  local dir=$work/exists
  prepare "$dir"
  run_check "$dir" FAKE_MODE=project-exists
  expect_status "$status" 2 "a project that exists"
  expect_contains "$err" "needs a project that does not exist" "a project that exists: the refusal"
  expect_absent "$(cat "$dir/logs/fugaro.calls")" "update" "a project that exists: no update is run"
}

test_a_successful_update_is_a_finding() {
  local dir=$work/succeeded
  prepare "$dir"
  run_check "$dir" FAKE_MODE=update-succeeds
  expect_status "$status" 1 "an update that succeeded"
  expect_contains "$err" "SUCCEEDED" "an update that succeeded: the finding"
}

test_an_update_with_no_log_is_not_measured() {
  local dir=$work/nolog
  prepare "$dir"
  run_check "$dir" FAKE_MODE=update-no-log
  expect_status "$status" 2 "an update with no log"
  expect_contains "$out" "FACT run-logged: FAIL" "an update with no log: the row"
  expect_contains "$out" "left no log under" "an update with no log: what it found"
  # The scratch directory is removed with the run, so the failing row has to
  # carry the probe's own output or the owner has nothing left to read.
  expect_contains "$out" "first 15 lines of each stream" "an update with no log: the row says what it kept"
  expect_contains "$out" "Help: fugaro troubleshoot" "an update with no log: the probe's own output is in the row"
  expect_absent "$(cat "$dir/logs/fugaro.calls")" "troubleshoot" "an update with no log: no diagnosis is run"
}

test_a_foreign_fugaro_project_is_cleared() {
  # The owner's shell exports FUGARO_PROJECT (Check 740 needs it), and neither
  # the probe nor the diagnosis may inherit it: `fugaro update --name` refuses at
  # once when FUGARO_PROJECT selects another project, before a run starts, so no
  # log exists to hand the diagnosis. The stub refuses the same way when it sees
  # the variable, so a pass here says the check cleared it for both children.
  local dir=$work/projectenv
  prepare "$dir"
  run_check "$dir" FUGARO_PROJECT=fugaro
  expect_status "$status" 0 "a foreign FUGARO_PROJECT in the shell"
  expect_contains "$out" "FACT update-failed: PASS" "a foreign FUGARO_PROJECT: the probe still fails for the reason the check wants"
  expect_contains "$out" "FACT source-kind: PASS" "a foreign FUGARO_PROJECT: the diagnosis still ran and fetched"
  expect_contains "$(cat "$dir/logs/project")" "project=unset" "a foreign FUGARO_PROJECT: the stub was handed an environment without it"
  expect_absent "$(cat "$dir/logs/project")" "project=fugaro" "a foreign FUGARO_PROJECT: it never reached a command the check ran"
  assert_scratch_removed "$dir" "a foreign FUGARO_PROJECT"
}

test_a_probe_that_hangs_is_not_measured() {
  local dir=$work/slow
  prepare "$dir"
  run_check "$dir" FAKE_MODE=update-slow CHECK411_UPDATE_TIMEOUT_SECONDS=1
  expect_status "$status" 2 "a probe that hangs"
  expect_contains "$out" "did not finish within 1s and was ended" "a probe that hangs: what it saw"
  expect_contains "$err" "could NOT measure update-failed" "a probe that hangs: the exit names the row"
  expect_absent "$(cat "$dir/logs/fugaro.calls")" "troubleshoot" "a probe that hangs: no diagnosis is run"
}

test_the_git_transport_is_a_finding() {
  # The check exists to say the tarball was taken on a machine without git: a
  # record that says git is one this check reads as wrong, whatever the machine.
  local dir=$work/usedgit
  prepare "$dir"
  run_check "$dir" FAKE_MODE=used-git
  expect_status "$status" 1 "the git transport"
  expect_contains "$out" "FACT source-kind: FAIL" "the git transport: the row"
  expect_contains "$out" "the record says kind=git" "the git transport: what it read"
}

test_another_versions_tree_is_a_finding() {
  local dir=$work/newest
  prepare "$dir"
  run_check "$dir" FAKE_MODE=newest-release
  expect_status "$status" 1 "another version's tree"
  expect_contains "$out" "FACT source-version: FAIL" "another version's tree: the row"
  expect_contains "$out" "the record says version=v0.9.9 and this machine runs ${version}" "another version's tree: the two versions"
}

test_a_tree_that_may_not_match_is_a_finding() {
  local dir=$work/unanchored
  prepare "$dir"
  run_check "$dir" FAKE_MODE=may-not-match
  expect_status "$status" 1 "a tree that may not match"
  expect_contains "$out" "FACT source-anchored: FAIL" "a tree that may not match: the row"
  expect_contains "$out" "may_not_match=True" "a tree that may not match: what it read"
}

test_a_tagged_version_records_the_tag() {
  # A release built with a version but no commit is fetched at its own tag, and
  # the record holds the tag: the row accepts both spellings of one version.
  local dir=$work/tag
  prepare "$dir"
  run_check "$dir" FAKE_MODE=tag-version
  expect_status "$status" 0 "a version recorded as its tag"
  expect_contains "$out" "FACT source-version: PASS" "a version recorded as its tag: the row"
  expect_contains "$out" "the record says version=v${version}" "a version recorded as its tag: what it read"
}

test_no_record_is_a_finding() {
  local dir=$work/norecord
  prepare "$dir"
  run_check "$dir" FAKE_MODE=no-record
  expect_status "$status" 1 "no record"
  expect_contains "$out" "FACT source-kind: FAIL" "no record: the row"
  expect_contains "$out" "left no record at" "no record: what it found"
  expect_contains "$out" "FACT source-tree: FAIL" "no record: no tree either"
}

test_a_tree_that_is_not_there_is_a_finding() {
  local dir=$work/notree
  prepare "$dir"
  run_check "$dir" FAKE_MODE=no-tree
  expect_status "$status" 1 "a tree that is not there"
  expect_contains "$out" "FACT source-kind: PASS" "a tree that is not there: the record is still read"
  expect_contains "$out" "FACT source-tree: FAIL" "a tree that is not there: the row"
  expect_contains "$out" "left no go.mod" "a tree that is not there: what it found"
}

test_a_diagnosis_that_did_not_run_is_not_measured() {
  local dir=$work/diagfails
  prepare "$dir"
  run_check "$dir" FAKE_MODE=diag-fails
  expect_status "$status" 2 "a diagnosis that did not run"
  expect_contains "$out" "FACT diagnosis: FAIL" "a diagnosis that did not run: the row"
  expect_contains "$out" "exited 2 (its stderr ends:" "a diagnosis that did not run: what it saw"
  # The fetch happens before the credential is acted on, so the source rows are
  # measured either way — that is the whole point of this check.
  expect_contains "$out" "FACT source-kind: PASS" "a diagnosis that did not run: the fetch is still measured"
  expect_contains "$out" "FACT source-version: PASS" "a diagnosis that did not run: and its version too"
  expect_contains "$err" "could NOT measure diagnosis" "a diagnosis that did not run: the exit names the row"
  # The offline path spends no model call, so the restore row must not claim one.
  expect_contains "$out" "No model call was spent: the diagnosis took its offline path" "a diagnosis that did not run: the restore row says no call was spent"
  expect_absent "$out" "One model call was spent" "a diagnosis that did not run: no model call is claimed"
  # The command's non-zero status is data for the row: it must never print "an
  # internal error" (the ERR trap firing on the expected failure) into the run.
  expect_absent "$out" "an internal error" "a diagnosis that did not run: no internal-error line reaches the block"
  expect_absent "$err" "an internal error" "a diagnosis that did not run: no internal-error line reaches stderr"
  assert_scratch_removed "$dir" "a diagnosis that did not run"
}

test_a_diagnosis_with_no_login_is_not_measured() {
  # The owner's own machine: claude is installed but not logged in. The fetch
  # still happens before the credential is acted on, so the source rows stand;
  # the diagnosis row reads NOT MEASURED and names the fix, and the check ends
  # as one that could not measure (exit 2) with nothing reading as an internal
  # error and the scratch directory removed all the same.
  local dir=$work/nologin
  prepare "$dir"
  run_check "$dir" FAKE_MODE=diag-no-login
  expect_status "$status" 2 "a diagnosis with no login"
  expect_contains "$out" "FACT source-kind: PASS" "a diagnosis with no login: the fetch is still measured"
  expect_contains "$out" "FACT source-version: PASS" "a diagnosis with no login: and its version too"
  expect_contains "$out" "FACT diagnosis: NOT MEASURED" "a diagnosis with no login: the row is not a FAIL"
  expect_absent "$out" "FACT diagnosis: FAIL" "a diagnosis with no login: the row is not a failure"
  expect_contains "$out" "claude auth status" "a diagnosis with no login: the row names the login check"
  expect_contains "$out" "/login" "a diagnosis with no login: the row names the fix"
  expect_contains "$out" "No model call was spent: this machine's claude is not logged in" "a diagnosis with no login: the restore row says no call was spent"
  expect_absent "$out" "an internal error" "a diagnosis with no login: no internal-error line reaches the block"
  expect_absent "$err" "an internal error" "a diagnosis with no login: no internal-error line reaches stderr"
  assert_scratch_removed "$dir" "a diagnosis with no login"
}

test_the_diagnosis_can_be_left_out() {
  # The fetch and the model call are one command, so leaving the model call out
  # leaves the fetch out too: the rows it would have measured read as not asked
  # for, nothing is a finding, and no model call is made.
  local dir=$work/skip
  prepare "$dir"
  run_check "$dir" CHECK411_SKIP_DIAGNOSIS=1
  expect_status "$status" 0 "the diagnosis left out"
  expect_contains "$out" "FACT diagnosis: INFO" "the diagnosis left out: the row"

  expect_contains "$out" "not asked for (CHECK411_SKIP_DIAGNOSIS)" "the diagnosis left out: the reason"
  expect_contains "$out" "FACT source-kind: INFO" "the diagnosis left out: the source rows are not findings"
  expect_contains "$out" "FACT source-tree: INFO" "the diagnosis left out: the tree row is not a finding"
  expect_contains "$out" "No model call was spent: no diagnosis ran" "the diagnosis left out: the restore row says no call was spent"
  expect_absent "$out" "One model call was spent" "the diagnosis left out: no model call is claimed"
  expect_absent "$(cat "$dir/logs/fugaro.calls")" "troubleshoot" "the diagnosis left out: no diagnosis is run"
  assert_scratch_removed "$dir" "the diagnosis left out"
}

test_a_diagnosis_without_an_outcome_is_not_measured() {
  local dir=$work/nooutcome
  prepare "$dir"
  run_check "$dir" FAKE_MODE=no-outcome
  expect_status "$status" 2 "a diagnosis with no outcome"
  expect_contains "$out" "exited 0 without printing an outcome line" "a diagnosis with no outcome: what it saw"
  expect_contains "$out" "FACT source-kind: PASS" "a diagnosis with no outcome: the source rows still stand"
}

test_kept_scratch_is_reported() {
  local dir=$work/keep
  prepare "$dir"
  run_check "$dir" CHECK411_KEEP_SCRATCH=1
  expect_status "$status" 1 "a kept scratch directory"
  expect_contains "$out" "FACT scratch-removed: FAIL" "a kept scratch directory: the row"
  expect_contains "$err" "CHECK411_KEEP_SCRATCH is set" "a kept scratch directory: the reason"
  [ -d "$scratch" ] || fail "a kept scratch directory: $scratch was removed anyway"
  rm -rf "$scratch" 2>/dev/null || true
}

test_an_unknown_argument_is_refused() {
  local dir=$work/arg
  prepare "$dir"
  run_check "$dir" -- --wat
  expect_status "$status" 2 "an unknown argument"
  expect_contains "$err" "unknown argument: --wat" "an unknown argument: the message"
}

# Sharding, so a Go test could run these side by side: CHECK_TEST_SHARD="i/n"
# runs every n-th test starting at i (each case works in its own directory under
# $work), CHECK_TEST_ONLY=name runs that one alone.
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
t test_happy_path
t test_a_foreign_fugaro_project_is_cleared
t test_the_mirrored_path_leaves_git_out
t test_the_first_directory_of_your_path_wins
t test_a_build_that_names_no_release_is_not_measured
t test_a_version_that_is_not_a_release_is_not_measured
t test_the_xtrace_guard
t test_belong_is_refused_by_name
t test_a_project_that_exists_stops_the_check
t test_a_successful_update_is_a_finding
t test_an_update_with_no_log_is_not_measured
t test_a_probe_that_hangs_is_not_measured
t test_the_git_transport_is_a_finding
t test_another_versions_tree_is_a_finding
t test_a_tree_that_may_not_match_is_a_finding
t test_a_tagged_version_records_the_tag
t test_no_record_is_a_finding
t test_a_tree_that_is_not_there_is_a_finding
t test_a_diagnosis_that_did_not_run_is_not_measured
t test_a_diagnosis_with_no_login_is_not_measured
t test_the_diagnosis_can_be_left_out
t test_a_diagnosis_without_an_outcome_is_not_measured
t test_kept_scratch_is_reported
t test_an_unknown_argument_is_refused

if [ "$failures" -ne 0 ]; then
  echo "check-411_test.sh: $failures failure(s)" >&2
  exit 1
fi
echo "check-411_test.sh: ok"
