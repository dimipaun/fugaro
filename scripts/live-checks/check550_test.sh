#!/usr/bin/env bash
# Tests for scripts/live-checks/check550.sh, with fake `gcloud` and `fugaro` on
# PATH: NOTHING here reaches a cloud, a project, a run or an account, no agent
# runs a live command, and the fakes record every call they are given — in which
# directory it was made — so a case can assert what the check did and did not do.
#
# The fakes are a small model of one installation: the fake `fugaro` answers the
# calls the check makes (version, `accounts alias --help`, `accounts ls --json`,
# `accounts alias set`, `accounts alias rm`, the two `settings get --json` reads,
# `settings set --layer local` with and without `--dry-run --json`, `doctor
# --json`, the two launches and the runs list), the fake `gcloud` serves the two
# runs' records, and the state the installation holds is three files the fakes
# read and write: the alias block, the local project file the choice keys live
# in, and the counter of launches. So a repoint, a declare, a removal, a key
# write and every restore are readings of state rather than of a script's own
# echo — and `accounts alias rm` refuses while the project file still names the
# alias, which is what pins the check's restore ORDER: the file has to go back
# before the alias can be removed.
#
# The cases that matter are the ones where that model is bent: a build older than
# the release, a block that declares no alias (the check declares one and removes
# it again), a block that declares one (used as it is, never removed), an alias
# whose target is not admitted, no second account to repoint onto, a choice key
# that names the account rather than the alias (the check sets it and puts it
# back), a run that ended before the repoint landed, a repoint that refuses, a
# repoint that exits 0 and writes nothing, a record whose review stage was served
# by the NEW account (the claim failing), a record whose review stage was served
# by the OLD account after the repoint (the repoint not reaching new launches), a
# move back that does not land, an abort between the write and the last step (the
# trap puts the alias and the key back), and an abort whose restore cannot remove
# the alias it declared.
#
# Every command is bounded (see `bounded` below): a check that hangs fails here
# with the case's own name rather than hanging the suite that runs this file.
#
# Usage: bash scripts/live-checks/check550_test.sh
set -euo pipefail

here=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
script=$here/check550.sh
work=$(mktemp -d)
cleanup_all() {
  if [ -n "${CHECK550_TEST_KEEP:-}" ]; then echo "kept: $work" >&2; else rm -rf "$work"; fi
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
  *) fail "$3: expected to contain '$2'; got: $(printf '%s' "$1" | head -c "${CHECK550_TEST_HEAD:-900}")" ;;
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

# Every command this file runs is bounded, and so is every case: an earlier
# live-check test (check340_test.sh) hung for 25 minutes, and the suite that runs
# this file has one deadline for all of them. `timeout` is coreutils and is not
# on a stock Mac, so the fallback is a watchdog of the same shape.
TIMEOUT_BIN=""
for candidate in timeout gtimeout; do
  if command -v "$candidate" >/dev/null 2>&1; then
    TIMEOUT_BIN=$candidate
    break
  fi
done
CASE_TIMEOUT=${CHECK550_TEST_TIMEOUT:-60}

bounded() { # bounded CMD...
  local rc=0
  if [ -n "$TIMEOUT_BIN" ]; then
    "$TIMEOUT_BIN" "$CASE_TIMEOUT" "$@" || rc=$?
    return "$rc"
  fi
  "$@" &
  local pid=$!
  ( sleep "$CASE_TIMEOUT"; kill -TERM "$pid" 2>/dev/null ) &
  local watcher=$!
  wait "$pid" || rc=$?
  kill "$watcher" 2>/dev/null || true
  wait "$watcher" 2>/dev/null || true
  return "$rc"
}

project=fugaro-chk550-test
# The repository's slug, as `fugaro runs ls --json` carries it in a row's `run`
# ref: ONE path segment, where the launch names the repository as `owner/name`.
# The record's object name is built from this one, so a case that reads the key
# back is reading the check's own choice.
slug=acme-sandbox-9f8e7d6c
run_id=run-20261114131000-1
run2_id=run-20261114131000-2
# The alias the block declares and the two accounts it can stand for: the one it
# stands for when the check starts, and the one a repoint moves it onto.
alias_name=fast
team_a=team-a
team_b=team-b

# --------------------------------------------------------------------- fakes
write_fake_gcloud() { # dir
  mkdir -p "$1/bin"
  cat >"$1/bin/gcloud" <<'GCLOUD_EOF'
#!/usr/bin/env bash
# A stand-in for `gcloud`, for scripts/live-checks/check550.sh's test only. It
# answers the account read the check makes and serves the run record at the key
# the check built, out of the case's own directory. Nothing here reaches a real
# project.
set -euo pipefail
printf 'gcloud %s (in %s)\n' "$*" "$PWD" >>"$FAKE_LOG_DIR/gcloud.calls"
mode=${FAKE_MODE:-default}
case "${1:-}" in
config)
  if [ "${2:-}" = "get-value" ] && [ "${3:-}" = "account" ]; then
    case "$mode" in
    belong-account) printf 'chk550-owner@belong.example\n' ;;
    *) printf 'chk550-owner@example.com\n' ;;
    esac
  fi
  ;;
storage)
  if [ "${2:-}" = "cat" ]; then
    case "$mode" in
    record-missing)
      echo "ERROR: (gcloud.storage.cat) NotFound: No such object" >&2
      exit 1
      ;;
    record-unreadable)
      printf 'not a record at all\n'
      exit 0
      ;;
    esac
    key=${3:-}
    dir=$(dirname "${key#*runs/}")
    id=${dir##*/}
    n=${id##*-}
    if [ "$mode" = "record-of-another-run" ]; then n=other; fi
    cat "$FAKE_JSON_DIR/record-$n.json"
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

write_fake_fugaro() { # write_fake_fugaro DIR [DEST]: DEST is where the fake is
  # written, `$1/bin/fugaro` by default — a case that needs to wrap it writes
  # the real fake beside its own wrapper.
  mkdir -p "$1/bin"
  cat >"${2:-$1/bin/fugaro}" <<'FUGARO_EOF'
#!/usr/bin/env bash
# A stand-in for `fugaro`, for scripts/live-checks/check550.sh's test only. The
# `--json` reads come from files the case wrote, `accounts alias --help` prints
# the usage line the real command prints (the check's offline feature probe),
# `accounts alias set` and `accounts alias rm` move, declare and drop aliases in
# the case's own state directory, `settings set --layer local` writes the project
# file the choice keys live in (`--dry-run --json` says what it would write and
# writes nothing), and every call is logged with the directory it was made in.
set -euo pipefail
printf 'fugaro %s (in %s)\n' "$*" "$PWD" >>"$FAKE_LOG_DIR/fugaro.calls"
mode=${FAKE_MODE:-default}
aliases_file=$FAKE_STATE/aliases
settings_file=$FAKE_STATE/settings
[ -f "$aliases_file" ] || : >"$aliases_file"
[ -f "$settings_file" ] || : >"$settings_file"
[ -f "$FAKE_STATE/launches" ] || printf '0' >"$FAKE_STATE/launches"

# setting_value KEY: what the project file holds for one key, "" when it names
# none. `accounts alias rm` reads it too: an alias a key still names is refused,
# as the real command refuses it, which is what pins the check's restore order.
setting_value() {
  awk -F= -v k="$1" '$1 == k { print substr($0, length(k) + 2); exit }' "$settings_file"
}

named_by() { # named_by NAME: the key whose value is NAME, "" when none is
  awk -F= -v v="$1" '$2 == v { print $1; exit }' "$settings_file"
}

set_setting() { # set_setting KEY VALUE
  { grep -v "^$1=" "$settings_file" 2>/dev/null || true; printf '%s=%s\n' "$1" "$2"; } >"$FAKE_STATE/settings.new"
  mv "$FAKE_STATE/settings.new" "$settings_file"
}

# aliases_json: the block as `accounts ls --json` prints it, out of the case's
# own state — so what the check reads back after a declare or a repoint is what
# the command really wrote.
aliases_json() {
  local out="" sep="" name target
  while IFS='=' read -r name target; do
    [ -n "$name" ] || continue
    out="$out$sep\"$name\":\"$target\""
    sep=","
  done <"$aliases_file"
  printf '{%s}' "$out"
}

declares() { # declares NAME: 0 when the block already names it
  grep -q "^$1=" "$aliases_file" 2>/dev/null
}

set_alias() { # set_alias NAME ACCOUNT
  { grep -v "^$1=" "$aliases_file" 2>/dev/null || true; printf '%s=%s\n' "$1" "$2"; } >"$FAKE_STATE/aliases.new"
  mv "$FAKE_STATE/aliases.new" "$aliases_file"
}

case "${1:-}" in
version)
  case "$mode" in
  old-version) printf '0.24.0\n' ;;
  dev-build) printf 'dev-9f8e7d6\n' ;;
  *) printf '0.25.0\n' ;;
  esac
  ;;
accounts)
  case "${2:-}" in
  alias)
    case " $* " in *" --yes "*) echo "Error: unknown flag: --yes" >&2; exit 1 ;; esac
    case "${3:-}" in
    --help)
      case "$mode" in
      no-feature) printf 'Usage:\n  fugaro accounts alias ls\n' ;;
      *) printf 'Usage:\n  fugaro accounts alias set NAME ACCOUNT\n  fugaro accounts alias rm NAME\n' ;;
      esac
      ;;
    set)
      name=${4:-}
      account=${5:-}
      # A name the block already declares is a MOVE; a name it does not is the
      # DECLARE the check makes for itself when the block declares nothing. The
      # modes below bend the move — the step this check is about — and leave the
      # declare alone, so a case can bend one without bending the other.
      if declares "$name"; then
        case "$mode" in
        repoint-fails)
          printf 'fugaro: the alias was refused\n' >&2
          exit 1
          ;;
        repoint-hangs)
          # Only the repoint hangs, and only once: the move back at the end of
          # the check is a second call to the same command, and a fake that hung
          # on both would decide the restore row as well.
          if [ ! -f "$FAKE_STATE/hung" ]; then
            : >"$FAKE_STATE/hung"
            sleep 300
          fi
          set_alias "$name" "$account"
          ;;
        repoint-lies)
          : # exits 0 and writes nothing: the command reported a move it did not make
          ;;
        *)
          set_alias "$name" "$account"
          ;;
        esac
      else
        case "$mode" in
        declare-fails)
          printf 'fugaro: the alias was refused\n' >&2
          exit 1
          ;;
        *)
          set_alias "$name" "$account"
          ;;
        esac
      fi
      printf 'aliases: %s -> %s\n' "$name" "$account"
      ;;
    rm)
      name=${4:-}
      key=$(named_by "$name")
      if [ -n "$key" ]; then
        printf 'fugaro: claude_account_aliases.%s is named by %s; point %s at the account it should choose instead, and remove the alias once nothing names it; nothing was written\n' "$name" "$key" "$key" >&2
        exit 1
      fi
      case "$mode" in
      remove-fails)
        printf 'fugaro: the removal was refused\n' >&2
        exit 1
        ;;
      esac
      grep -v "^$name=" "$aliases_file" >"$FAKE_STATE/aliases.new" 2>/dev/null || true
      mv "$FAKE_STATE/aliases.new" "$aliases_file"
      printf 'aliases: %s removed\n' "$name"
      ;;
    *)
      printf 'fugaro: unexpected alias subcommand %s\n' "${3:-}" >&2
      exit 1
      ;;
    esac
    ;;
  ls)
    case "$mode" in
    accounts-unreadable)
      printf 'accounts: this is not a document\n'
      ;;
    *)
      sed -e "s/@ALIASES@/$(aliases_json)/" \
        -e "s/@COMPLETE@/$([ "$mode" = accounts-incomplete ] && printf false || printf true)/" \
        "$FAKE_JSON_DIR/accounts.json"
      ;;
    esac
    ;;
  *)
    printf 'fugaro: unexpected accounts subcommand %s\n' "${2:-}" >&2
    exit 1
    ;;
  esac
  ;;
settings)
  case "${2:-}" in
  get)
    key=${3:-}
    value=$(setting_value "$key")
    # `wins` is the layer that decided the value — the local file when it holds
    # the key, `default` when nothing does — and never the value itself (the
    # schema's `decider`). The check reads the value out of `value`; a fake that
    # wrote the value into both fields would let it read the wrong one forever.
    wins=default
    if [ -n "$value" ]; then wins=local; fi
    case "$mode" in
    settings-unreadable)
      printf 'settings: this is not a document\n'
      ;;
    *)
      printf '{"version":1,"settings":[{"key":"%s","scope":"project","value":"%s","wins":"%s","default":{"unset":"no key names an account for this stage"},"state":"ok","levels":[{"layer":"local","value":"%s"}]}]}\n' \
        "$key" "$value" "$wins" "$value"
      ;;
    esac
    ;;
  set)
    key=${3:-}
    value=${4:-}
    old=$(setting_value "$key")
    changed=true
    if [ "$old" = "$value" ]; then changed=false; fi
    # `--dry-run --json` is the read the check takes before it writes: the file it
    # would land in, and whether the write would change anything. It writes
    # nothing — the check copies that file aside first, and a dry run that wrote
    # would make the copy the wrong file's.
    if [ "${5:-}" = "--layer" ] && [ "${6:-}" = "local" ] && [ "${7:-}" = "--dry-run" ]; then
      case "$mode" in
      key-dry-unreadable)
        printf 'settings set: this is not a document\n'
        ;;
      *)
        printf '{"version":1,"key":"%s","layer":"local","path":"%s","changed":%s,"old":"%s","new":"%s"}\n' \
          "$key" "$settings_file" "$changed" "$old" "$value"
        ;;
      esac
    else
      case "$mode" in
      key-write-fails)
        printf 'fugaro: the write was refused\n' >&2
        exit 1
        ;;
      esac
      set_setting "$key" "$value"
      printf '%s\n--- %s\n+++ %s\nwrote %s (backup at %s.bak-1)\n' \
        "$settings_file" "$settings_file" "$settings_file" "$settings_file" "$settings_file"
    fi
    ;;
  *)
    printf 'fugaro: unexpected settings subcommand %s\n' "${2:-}" >&2
    exit 1
    ;;
  esac
  ;;
doctor)
  cat "$FAKE_JSON_DIR/doctor.json"
  ;;
run)
  case "$mode" in
  run-fails)
    printf 'fugaro: the launch was refused\n' >&2
    exit 1
    ;;
  launch-hangs)
    sleep 300
    ;;
  esac
  n=$(( $(cat "$FAKE_STATE/launches") + 1 ))
  printf '%s' "$n" >"$FAKE_STATE/launches"
  if [ "$mode" = "run2-fails" ] && [ "$n" = "2" ]; then
    printf 'fugaro: the launch was refused\n' >&2
    exit 1
  fi
  if [ "$mode" = "launch-same-run" ]; then n=1; fi
  case "$mode" in
  launch-names-no-run)
    printf '{"project":"%s","repo":"acme/sandbox","status":"launched"}\n' "${FAKE_PROJECT:-}"
    ;;
  *)
    printf '{"project":"%s","repo":"acme/sandbox","run_id":"run-20261114131000-%s","branch":"fugaro/20261114-131000-abcd","status":"launched"}\n' "${FAKE_PROJECT:-}" "$n"
    ;;
  esac
  ;;
runs)
  id=$(cat "$FAKE_STATE/launches")
  polls=$(( $(cat "$FAKE_STATE/polls.$id" 2>/dev/null || printf '0') + 1 ))
  printf '%s' "$polls" >"$FAKE_STATE/polls.$id"
  term=false
  stage=implement
  case "$mode" in
  run-never-stages)
    stage=
    ;;
  run-ended-early)
    term=true
    stage=
    ;;
  run-never-ends)
    : # in a stage, and never terminal
    ;;
  run2-never-ends)
    if [ "$id" = "1" ] && [ "$polls" -ge 3 ]; then term=true; stage=; fi
    ;;
  *)
    if [ "$polls" -ge 3 ]; then term=true; stage=; fi
    ;;
  esac
  printf '{"project":"%s","runs":[{"run":"%s/run-20261114131000-%s","repo":"acme/sandbox","run_id":"run-20261114131000-%s","status":"%s","stage":"%s","terminal":%s}],"totals":{"runs":1}}\n' \
    "${FAKE_PROJECT:-}" "${FAKE_SLUG:-}" "$id" "$id" "$([ "$term" = true ] && printf succeeded || printf running)" "$stage" "$term"
  ;;
*)
  printf 'fugaro: unexpected subcommand %s\n' "${1:-}" >&2
  exit 1
  ;;
esac
FUGARO_EOF
  chmod +x "${2:-$1/bin/fugaro}"
}

# ------------------------------------------------------------------ documents
write_docs() { # dir
  local dir=$1 json=$1/json
  mkdir -p "$json"
  write_doctor "$dir"
  write_accounts "$dir"
  write_settings "$dir"
  cat >"$json/record-1.json" <<JSON
{"version":1,"run_id":"$run_id","repo":"acme/sandbox","workflow":"agent","status":"succeeded","outcome":"ready","oauth_account":"$team_a","stages":[{"name":"implement","model":"claude-opus-4-1"},{"name":"review","model":"claude-opus-4-1"}],"stage_accounts":{"implement":"$team_a","review":"$team_a"},"cost":{"model_usd":0.52}}
JSON
  cat >"$json/record-2.json" <<JSON
{"version":1,"run_id":"$run2_id","repo":"acme/sandbox","workflow":"agent","status":"succeeded","outcome":"ready","oauth_account":"$team_b","stages":[{"name":"implement","model":"claude-opus-4-1"},{"name":"review","model":"claude-opus-4-1"}],"stage_accounts":{"implement":"$team_b","review":"$team_b"},"cost":{"model_usd":0.52}}
JSON
  cat >"$json/record-other.json" <<JSON
{"version":1,"run_id":"run-20260101000000-9","repo":"acme/sandbox","status":"succeeded","stages":[],"stage_accounts":{}}
JSON
}

write_doctor() { # write_doctor DIR
  cat >"$1/json/doctor.json" <<JSON
{"version":1,"ok":true,"checks":[],"project":{"name":"chk550","gcp_project":"$project","region":"us-east5"}}
JSON
}

# write_accounts DIR [ACCOUNTS]: the block, as `accounts ls --json` prints it.
# The aliases are the `@ALIASES@` the fake substitutes the installation's own
# state into, so a declare, a repoint and a removal really change what the check
# reads back; ACCOUNTS overrides the accounts the repository may choose among.
write_accounts() { # write_accounts DIR [ACCOUNTS]
  local accounts=${2:-}
  # Built rather than written into the heredoc: a `[...]` default inside
  # `${2:-...}` loses its quotes, and the document is JSON.
  if [ -z "$accounts" ]; then
    accounts=$(printf '["default","%s","%s"]' "$team_a" "$team_b")
  fi
  cat >"$1/json/accounts.json" <<JSON
{"version":1,"repo":"acme/sandbox","accounts":${accounts},"complete":@COMPLETE@,"aliases":@ALIASES@}
JSON
}

# seed_alias DIR NAME TARGET / unseed_aliases DIR: the block's own state, which
# the fake reads and writes. A case whose installation declares no alias at all
# is `unseed_aliases`; everything else starts on the one alias the check moves.
seed_alias() { # seed_alias DIR NAME TARGET
  printf '%s=%s\n' "$2" "$3" >"$1/state/aliases"
}

unseed_aliases() { # unseed_aliases DIR
  : >"$1/state/aliases"
}

# write_settings DIR [STAGE] [DEFAULT]: the local project file the choice keys
# live in, as `settings get` reads it and as `settings set`, and the check's own
# backup of it, writes it. The value `none` leaves a key out, which is a key this
# installation does not set; by default the stage key names the aliases' account
# and the global key names none, which is the case this check is about.
write_settings() { # write_settings DIR [STAGE] [DEFAULT]
  local stage=${2:-$alias_name} def=${3:-none} out=""
  if [ "$stage" != none ]; then out="stages.review.claude_account=$stage"$'\n'; fi
  if [ "$def" != none ]; then out="$out""default_claude_account=$def"$'\n'; fi
  printf '%s' "$out" >"$1/state/settings"
}

# A repository checkout: the check refuses a path that is not one, and every
# command is run from the checkout it belongs to.
write_checkout() { # dir
  mkdir -p "$1"
  printf 'project: chk550\n' >"$1/fugaro.yaml"
}

prepare() { # dir
  mkdir -p "$1/home" "$1/state" "$1/logs" "$1/tmp"
  write_fake_gcloud "$1"
  write_fake_fugaro "$1"
  write_docs "$1"
  write_checkout "$1/sandbox"
  write_checkout "$1/other"
  reset_state "$1"
}

# reset_state DIR: the installation back to the state the check starts on — the
# one alias on its first account, the choice key naming it, no launch made and no
# poll counted — so a case that runs the check twice reads the same fixture both
# times.
reset_state() { # reset_state DIR
  seed_alias "$1" "$alias_name" "$team_a"
  write_settings "$1"
  printf '0' >"$1/state/launches"
  rm -f "$1/state/polls."* "$1/state/moved" "$1/state/hung"
}

run_check() { # run_check DIR ENV... [-- ARGS...]
  local dir=$1
  shift
  run_one "$dir" "$script" "$@"
}

run_copy() { # run_copy DIR COPY ENV... [-- ARGS...]: the same run, another script
  local dir=$1 copy=$2
  shift 2
  run_one "$dir" "$copy" "$@"
}

run_one() { # run_one DIR SCRIPT ENV... [-- ARGS...]
  local dir=$1 target=$2
  shift 2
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
  status=0
  # `-x` is bash's own flag, so it goes BEFORE the script: the check refuses an
  # argument it does not know, and the case that measures that refusal is the
  # only way to trace a run that is refusing to be traced.
  local bashargs=()
  case "${cli[0]:-}" in
  -x | --xtrace)
    bashargs=(-x)
    cli=("${cli[@]:1}")
    ;;
  esac
  # The agent markers are dropped from this test's own environment: the check
  # refuses a coding agent's session by name, and the suite that runs this file
  # may itself be started from one. The case that measures that refusal sets the
  # marker again, and a variable given as an argument wins over `env -u`.
  bounded env -u CLAUDECODE -u CLAUDE_CODE_ENTRYPOINT -u CLAUDE_CODE_REMOTE -u CURSOR_AGENT -u AI_AGENT \
    PATH="$dir/bin:$PATH" HOME="$dir/home" TMPDIR="$dir/tmp" \
    FAKE_LOG_DIR="$dir/logs" FAKE_MODE="${FAKE_MODE:-default}" \
    FAKE_JSON_DIR="$dir/json" FAKE_STATE="$dir/state" \
    FAKE_PROJECT="$project" FAKE_SLUG="$slug" \
    CHECK550_SANDBOX="$dir/sandbox" CHECK550_YES=1 \
    CHECK550_RUN_TIMEOUT_SECONDS=10 CHECK550_POLL_SECONDS=1 \
    CHECK550_IMPLEMENT_WAIT_SECONDS=3 \
    CHECK550_CLI_TIMEOUT_SECONDS=20 CHECK550_LAUNCH_TIMEOUT_SECONDS=20 \
    CHECK550_REPOINT_TIMEOUT_SECONDS=20 CHECK550_DOCTOR_TIMEOUT_SECONDS=20 \
    ${args[@]+"${args[@]}"} \
    bash ${bashargs[@]+"${bashargs[@]}"} "$target" ${cli[@]+"${cli[@]}"} >"$dir/out" 2>"$dir/err" || status=$?
  out=$(cat "$dir/out")
  err=$(cat "$dir/err")
  scratch=$(sed -n 's/^.*scratch directory: \([^ ]*\).*/\1/p' "$dir/err" | head -n 1)
}

# ------------------------------------------------------------------ assertions
assert_scratch_removed() { # dir what
  [ -n "$scratch" ] || {
    fail "$2: the check named no scratch directory"
    return 0
  }
  [ ! -e "$scratch" ] || fail "$2: the scratch directory $scratch is still there"
}

assert_no_run() { # dir what
  expect_absent "$(cat "$1/logs/fugaro.calls")" "run --repo" "$2: no run is launched"
}

assert_no_repoint() { # dir what
  expect_absent "$(cat "$1/logs/fugaro.calls")" "accounts alias set" "$2: the alias is not moved"
}

# assert_alias DIR NAME TARGET WHAT: the alias the fakes' own state holds, which
# is what a declare and a restore are read against.
assert_alias() { # assert_alias DIR NAME TARGET WHAT
  [ "$(grep "^$2=" "$1/state/aliases" 2>/dev/null)" = "$2=$3" ] ||
    fail "$4: the block reads $(grep "^$2=" "$1/state/aliases" 2>/dev/null || printf 'no alias %s' "$2")"
}

assert_no_alias() { # assert_no_alias DIR NAME WHAT
  if grep -q "^$2=" "$1/state/aliases" 2>/dev/null; then
    fail "$3: the block still declares $2"
  fi
}

# assert_setting DIR KEY VALUE WHAT: VALUE of `-` is a key the file does not hold.
assert_setting() { # assert_setting DIR KEY VALUE WHAT
  if [ "$3" = - ]; then
    if grep -q "^$2=" "$1/state/settings" 2>/dev/null; then
      fail "$4: the file reads $(cat "$1/state/settings")"
    fi
    return 0
  fi
  [ "$(grep "^$2=" "$1/state/settings" 2>/dev/null)" = "$2=$3" ] ||
    fail "$4: the file reads $(cat "$1/state/settings" 2>/dev/null || printf 'nothing')"
}

# --------------------------------------------------------------- the test cases
test_help() {
  local dir=$work/help
  prepare "$dir"
  run_check "$dir" -- --help
  expect_status "$status" 0 "--help"
  expect_contains "$out" "Usage:" "--help: the usage line"
  expect_contains "$out" "bash scripts/live-checks/check550.sh --sandbox <a sandbox repository checkout> --yes" "--help: the command it documents"
  expect_absent "$out" "FACT " "--help: no block is printed"
  # The header is what a person reads before running it: it has to say, where
  # they will see it, that two runs are billable and that the check is theirs.
  expect_contains "$out" "TWO sandbox runs and what their tasks cost" "--help: the cost of the two runs is stated"
  expect_contains "$out" "by YOU. No agent runs any step of it" "--help: who runs it"
  assert_no_run "$dir" "--help"
}

test_dry_run() {
  local dir=$work/dry
  prepare "$dir"
  run_check "$dir" CHECK550_DRY_RUN=1
  expect_status "$status" 0 "dry run"
  expect_contains "$out" "CHECK 550 RESULT" "dry run: the block"
  expect_contains "$out" "FACT fugaro-version: PASS" "dry run: the version row"
  expect_contains "$out" "FACT agent-session: PASS" "dry run: the session guard"
  expect_contains "$out" "FACT belong: PASS" "dry run: the belong guard"
  expect_contains "$out" "FACT bound: PASS" "dry run: the spend is stated"
  expect_contains "$out" "FACT dry-run: PASS" "dry run: the marker row"
  expect_contains "$out" "FACT restore: PASS" "dry run: the restore row"
  # The dry run's own note stands, and no pull request is named: this path
  # launched nothing, and a row that sent the owner to close two of them would
  # be a sentence about runs that do not exist.
  expect_contains "$out" "nothing was put back, because --dry-run read the release and the bound and stopped there" "dry run: the restore row says what the dry run did"
  expect_absent "$out" "pull request" "dry run: no run was launched and none is named"
  expect_contains "$out" "CHECK 550 RESULT END (exit 0)" "dry run: the end line"
  # A row the plan did not measure reads INFO, never PASS: a plan is not a
  # reading, and a block that said PASS would be one nobody took.
  expect_contains "$out" "FACT premise: INFO — planned" "dry run: a planned row is INFO"
  expect_contains "$out" "FACT kept-account: INFO — planned" "dry run: the claim's row is planned too"
  expect_contains "$out" "TWO sandbox runs" "dry run: the plan names the spend"
  expect_absent "$(cat "$dir/logs/fugaro.calls")" "doctor" "dry run: the installation is not read"
  expect_absent "$(cat "$dir/logs/fugaro.calls")" "accounts ls" "dry run: the block is not read"
  expect_absent "$(cat "$dir/logs/gcloud.calls")" "storage" "dry run: the bucket is not read"
  assert_no_run "$dir" "dry run"
  assert_no_repoint "$dir" "dry run"
  assert_scratch_removed "$dir" "dry run"
}

test_happy_path() {
  local dir=$work/happy
  prepare "$dir"
  run_check "$dir"
  expect_status "$status" 0 "happy path"
  expect_contains "$out" "FACT sandbox: PASS" "happy path: the checkout and its project"
  expect_contains "$out" "belongs to ${project}" "happy path: the project it read"
  expect_contains "$out" "FACT premise: PASS" "happy path: the premise"
  expect_contains "$out" "${alias_name} stands for ${team_a}" "happy path: the alias and the account it stands for"
  expect_contains "$out" "FACT run-launched: PASS" "happy path: the first launch"
  expect_contains "$out" "launched ${run_id} on acme/sandbox" "happy path: the run it follows"
  expect_contains "$out" "FACT repointed: PASS" "happy path: the repoint"
  expect_contains "$out" "moved ${alias_name} from ${team_a} to ${team_b} while ${run_id} was in 'implement'" "happy path: what the repoint did, and under what"
  expect_contains "$out" "FACT terminal: PASS" "happy path: the first run ended"
  expect_contains "$out" "FACT result-json: PASS" "happy path: the first record"
  expect_contains "$out" "FACT kept-account: PASS" "happy path: the claim"
  expect_contains "$out" "review stage was served by ${team_a}" "happy path: the launch's own account survived"
  expect_contains "$out" "FACT relaunched: PASS" "happy path: the second launch"
  expect_contains "$out" "launched ${run2_id} on acme/sandbox after the alias moved to ${team_b}" "happy path: the second run"
  expect_contains "$out" "FACT relaunch-record: PASS" "happy path: the second record"
  expect_contains "$out" "FACT new-target: PASS" "happy path: the repoint moved new launches"
  expect_contains "$out" "review stage was served by ${team_b}" "happy path: the new target"
  expect_contains "$out" "FACT restore: PASS" "happy path: the move back"
  expect_contains "$out" "the alias ${alias_name} stands for ${team_a} again, read back from fugaro accounts ls --json" "happy path: what the restore put back"
  # The runs are named with the references the check read, so the owner knows
  # which pull requests the row is about.
  expect_contains "$out" "The two runs ${run_id} (${slug}/${run_id}) and ${run2_id} (${slug}/${run2_id}) are real sandbox runs" "happy path: the runs the restore row names"
  expect_contains "$out" "CHECK 550 RESULT END (exit 0)" "happy path: the end line"
  # Every command ran in the checkout it belongs to, the alias was moved twice
  # (onto the new account and back), and the records were read at the run's own
  # key — the one-segment slug, not the owner/name the launch names.
  local calls
  calls=$(cat "$dir/logs/fugaro.calls")
  expect_contains "$calls" "doctor --json (in $dir/sandbox)" "happy path: doctor runs in the sandbox checkout"
  expect_contains "$calls" "accounts ls --json (in $dir/sandbox)" "happy path: the block is read through the checkout"
  expect_contains "$calls" "run --repo $dir/sandbox --json" "happy path: the runs are launched from the sandbox checkout"
  expect_contains "$calls" "runs ls --repo acme/sandbox --json --limit 1" "happy path: the runs are followed by their own slug"
  expect_contains "$calls" "accounts alias set $alias_name $team_b (in $dir/sandbox)" "happy path: the repoint is one command, through the checkout"
  expect_contains "$calls" "accounts alias set $alias_name $team_a (in $dir/sandbox)" "happy path: the move back is the same command"
  # A key that already names the alias is used as it is: the check writes none.
  expect_absent "$calls" "settings set" "happy path: a key that names the alias is not written"
  expect_contains "$(cat "$dir/logs/gcloud.calls")" "gs://fugaro-runs-${project}/runs/${slug}/${run_id}/result.json" "happy path: the first record is read at its own key"
  expect_contains "$(cat "$dir/logs/gcloud.calls")" "gs://fugaro-runs-${project}/runs/${slug}/${run2_id}/result.json" "happy path: the second record is read at its own key"
  expect_absent "$(cat "$dir/logs/gcloud.calls")" "runs/acme/sandbox/" "happy path: the key is the one-segment slug, not the owner/name the launch names"
  assert_alias "$dir" "$alias_name" "$team_a" "happy path: the alias was not put back"
  assert_scratch_removed "$dir" "happy path"
}

test_a_path_that_is_not_a_checkout_stops_the_check() {
  local dir=$work/notacheckout
  prepare "$dir"
  mkdir -p "$dir/empty"
  run_check "$dir" CHECK550_SANDBOX="$dir/empty"
  expect_status "$status" 2 "a path that is not a checkout"
  expect_contains "$err" "carries no fugaro.yaml" "a path that is not a checkout: the refusal"
  assert_no_run "$dir" "a path that is not a checkout"
}

test_xtrace_refused() {
  local dir=$work/xtrace
  prepare "$dir"
  run_check "$dir" -- -x
  expect_status "$status" 1 "a tracing shell"
  expect_contains "$err" "this shell is tracing" "a tracing shell: the refusal"
  assert_no_run "$dir" "a tracing shell"
}

test_a_coding_agents_session_is_refused() {
  local dir=$work/agent
  prepare "$dir"
  run_check "$dir" CLAUDECODE=1
  expect_status "$status" 1 "a coding agent's session"
  expect_contains "$err" "CLAUDECODE is set" "a coding agent's session: the refusal names the marker"
  expect_contains "$err" "no agent runs any step of it" "a coding agent's session: why"
  assert_no_run "$dir" "a coding agent's session"
  assert_no_repoint "$dir" "a coding agent's session"
}

test_an_account_naming_belong_is_refused() {
  local dir=$work/belongacct
  prepare "$dir"
  run_check "$dir" FAKE_MODE=belong-account
  expect_status "$status" 1 "an account naming belong"
  expect_contains "$err" "never run there" "an account naming belong: the refusal"
  assert_no_run "$dir" "an account naming belong"
}

test_a_project_naming_belong_is_refused() {
  local dir=$work/belongproj
  prepare "$dir"
  printf '{"version":1,"ok":true,"checks":[],"project":{"name":"belong","gcp_project":"fugaro-chk550-belong","region":"us-east5"}}\n' >"$dir/json/doctor.json"
  run_check "$dir"
  expect_status "$status" 1 "a project naming belong"
  expect_contains "$err" "never run there" "a project naming belong: the refusal"
  assert_no_run "$dir" "a project naming belong"
}

test_yes_is_required() {
  local dir=$work/noyes
  prepare "$dir"
  run_check "$dir" CHECK550_YES=
  expect_status "$status" 2 "no --yes"
  expect_contains "$err" "asks for --yes" "no --yes: the refusal"
  expect_contains "$err" "no alias was declared and no key was written" "no --yes: what it did not do"
  assert_no_run "$dir" "no --yes"
  assert_no_repoint "$dir" "no --yes"
  assert_scratch_removed "$dir" "no --yes"
}

test_a_build_older_than_the_release_is_refused() {
  local dir=$work/oldbuild
  prepare "$dir"
  run_check "$dir" FAKE_MODE=old-version
  expect_status "$status" 1 "a build older than the release"
  expect_contains "$out" "FACT fugaro-version: PASS — 0.24.0" "a build older than the release: the version it read"
  expect_contains "$out" "FACT release: FAIL" "a build older than the release: the gate"
  expect_contains "$out" "Run 'fugaro update' at your terminal" "a build older than the release: the one command that fixes it"
  assert_no_run "$dir" "a build older than the release"
}

test_a_build_without_the_command_is_refused() {
  local dir=$work/nofeature
  prepare "$dir"
  run_check "$dir" FAKE_MODE=no-feature
  expect_status "$status" 1 "a build without the command"
  expect_contains "$out" "FACT release: FAIL" "a build without the command: the gate"
  expect_contains "$err" "has no 'accounts alias'" "a build without the command: the refusal"
  assert_no_run "$dir" "a build without the command"
}

test_a_dev_build_is_decided_by_the_feature_probe() {
  local dir=$work/devbuild
  prepare "$dir"
  run_check "$dir" FAKE_MODE=dev-build CHECK550_RELEASE=0.25.0
  expect_status "$status" 0 "a dev build"
  expect_contains "$out" "FACT fugaro-version: PASS — dev-9f8e7d6" "a dev build: the version it read"
  expect_contains "$out" "not a release number" "a dev build: the probe decides"
  expect_contains "$out" "FACT release: PASS" "a dev build: the gate passes on the probe"
}

test_a_block_with_no_alias_declares_one_and_removes_it() {
  local dir=$work/noalias
  prepare "$dir"
  # A block that declares no alias at all and no choice key: the state the owner
  # hit on 2026-11-29, which the check has to make for itself rather than refuse.
  unseed_aliases "$dir"
  write_settings "$dir" none none
  run_check "$dir"
  expect_status "$status" 0 "a block with no alias"
  expect_contains "$out" "FACT premise: PASS" "a block with no alias: the premise"
  expect_contains "$out" "the block declared no alias, so this check declared chk550-" "a block with no alias: the check declares one"
  expect_contains "$out" "standing for ${team_a}" "a block with no alias: the account it stands for"
  expect_contains "$out" "set stages.review.claude_account at it" "a block with no alias: the key the repoint needs"
  # Both halves of the claim are read off the runs it made with its own alias.
  expect_contains "$out" "FACT kept-account: PASS" "a block with no alias: the launch's account held"
  expect_contains "$out" "FACT new-target: PASS" "a block with no alias: the repoint moved new launches"
  expect_contains "$out" "CHECK 550 RESULT END (exit 0)" "a block with no alias: the end line"
  local calls
  calls=$(cat "$dir/logs/fugaro.calls")
  expect_contains "$calls" "accounts alias set chk550-" "a block with no alias: the check declares the alias itself"
  expect_contains "$calls" "settings set stages.review.claude_account chk550-" "a block with no alias: the key it makes for itself"
  expect_contains "$calls" "accounts alias rm chk550-" "a block with no alias: the alias it declared is removed again"
  expect_contains "$out" "put back: the choice key stages.review.claude_account is back to" "a block with no alias: the key is put back"
  expect_contains "$out" "the alias chk550-" "a block with no alias: the removal is named"
  expect_contains "$out" "this check declared is removed again" "a block with no alias: what the restore did"
  [ -z "$(grep '^chk550-' "$dir/state/aliases" 2>/dev/null)" ] || fail "a block with no alias: the alias it declared is still there"
  assert_setting "$dir" stages.review.claude_account - "a block with no alias: the key it set is still there"
  assert_scratch_removed "$dir" "a block with no alias"
}

test_a_block_with_no_alias_whose_declare_is_refused_is_not_measured() {
  local dir=$work/declarefails
  prepare "$dir"
  unseed_aliases "$dir"
  write_settings "$dir" none none
  run_check "$dir" FAKE_MODE=declare-fails
  expect_status "$status" 2 "a declare that is refused"
  expect_contains "$out" "FACT premise: INFO" "a declare that is refused: the row"
  expect_contains "$out" "did not answer (exit 1)" "a declare that is refused: why"
  assert_no_run "$dir" "a declare that is refused"
  assert_setting "$dir" stages.review.claude_account - "a declare that is refused: no key was written"
}

test_an_alias_the_block_does_not_declare_is_a_finding() {
  local dir=$work/unknownalias
  prepare "$dir"
  run_check "$dir" CHECK550_ALIAS=ghost
  expect_status "$status" 1 "an alias the block does not declare"
  expect_contains "$out" "FACT premise: FAIL" "an alias the block does not declare: the premise"
  expect_contains "$out" "declares no alias named 'ghost'" "an alias the block does not declare: why"
  assert_no_run "$dir" "an alias the block does not declare"
}

test_an_alias_whose_target_is_not_admitted_is_a_finding() {
  local dir=$work/notadmitted
  prepare "$dir"
  seed_alias "$dir" "$alias_name" team-z
  write_accounts "$dir" "[\"default\",\"$team_a\"]"
  run_check "$dir"
  expect_status "$status" 1 "an alias whose target is not admitted"
  expect_contains "$out" "FACT premise: FAIL" "an alias whose target is not admitted: the premise"
  expect_contains "$out" "which is not one of the accounts this repository may choose among" "an alias whose target is not admitted: why"
  assert_no_run "$dir" "an alias whose target is not admitted"
}

test_no_second_account_to_repoint_onto_is_a_finding() {
  local dir=$work/oneaccount
  prepare "$dir"
  # `default` is always a candidate, so the only way this repository has no
  # second account to repoint onto is for the alias to stand for `default`
  # already and for no named account to be admitted beside it.
  seed_alias "$dir" "$alias_name" default
  write_accounts "$dir" '["default"]'
  run_check "$dir"
  expect_status "$status" 1 "no second account"
  expect_contains "$out" "FACT premise: FAIL" "no second account: the premise"
  expect_contains "$out" "may choose no account but" "no second account: why"
  assert_no_run "$dir" "no second account"
}

test_an_account_to_repoint_onto_that_is_not_admitted_is_a_finding() {
  local dir=$work/targetnotadmitted
  prepare "$dir"
  run_check "$dir" CHECK550_TARGET=team-z
  expect_status "$status" 1 "a target that is not admitted"
  expect_contains "$out" "FACT premise: FAIL" "a target that is not admitted: the premise"
  expect_contains "$out" "is not one this repository may choose among" "a target that is not admitted: why"
  assert_no_run "$dir" "a target that is not admitted"
}

test_a_target_the_alias_already_stands_for_is_a_finding() {
  local dir=$work/sametarget
  prepare "$dir"
  run_check "$dir" CHECK550_TARGET="$team_a"
  expect_status "$status" 1 "the alias's own target"
  expect_contains "$out" "FACT premise: FAIL" "the alias's own target: the premise"
  expect_contains "$out" "a repoint onto the same account moves nothing" "the alias's own target: why"
  assert_no_run "$dir" "the alias's own target"
}

test_a_block_that_could_not_be_read_completely_is_not_measured() {
  local dir=$work/incomplete
  prepare "$dir"
  run_check "$dir" FAKE_MODE=accounts-incomplete
  expect_status "$status" 2 "a block that is not complete"
  expect_contains "$out" "FACT premise: INFO" "a block that is not complete: the row"
  expect_contains "$out" "complete=false" "a block that is not complete: why"
  assert_no_run "$dir" "a block that is not complete"
}

test_a_block_that_is_not_a_document_is_not_measured() {
  local dir=$work/unreadable
  prepare "$dir"
  run_check "$dir" FAKE_MODE=accounts-unreadable
  expect_status "$status" 2 "a block that is not a document"
  expect_contains "$out" "FACT premise: INFO" "a block that is not a document: the row"
  expect_contains "$out" "could not read" "a block that is not a document: why"
  assert_no_run "$dir" "a block that is not a document"
}

test_a_choice_key_that_names_the_account_is_set_and_put_back() {
  local dir=$work/nokey
  prepare "$dir"
  # The alias is `fast` and the key names the account: a repoint would move no
  # stage's account, so the check sets the key itself — over a backup of the file
  # — and puts it back from that backup at the end.
  write_settings "$dir" "$team_a"
  run_check "$dir"
  expect_status "$status" 0 "a choice key that names the account"
  expect_contains "$out" "FACT premise: PASS" "a choice key that names the account: the premise"
  expect_contains "$out" "no choice key named it, so this check set stages.review.claude_account at it" "a choice key that names the account: the key the check set"
  expect_contains "$out" "FACT kept-account: PASS" "a choice key that names the account: the launch's account held"
  expect_contains "$out" "FACT new-target: PASS" "a choice key that names the account: the repoint moved new launches"
  local calls
  calls=$(cat "$dir/logs/fugaro.calls")
  expect_contains "$calls" "settings set stages.review.claude_account ${alias_name} --layer local (in $dir/sandbox)" "a choice key that names the account: the write"
  expect_contains "$out" "put back: the choice key stages.review.claude_account is back to '${team_a}' in $dir/state/settings" "a choice key that names the account: what the restore put back"
  assert_setting "$dir" stages.review.claude_account "$team_a" "a choice key that names the account: the key was not put back"
  assert_alias "$dir" "$alias_name" "$team_a" "a choice key that names the account: the alias was not put back"
  assert_scratch_removed "$dir" "a choice key that names the account"
}

test_a_repository_the_check_was_not_asked_about_is_a_finding() {
  local dir=$work/wrongrepo
  prepare "$dir"
  run_check "$dir" CHECK550_REPO=acme/other
  expect_status "$status" 1 "a pinned repository that does not match"
  expect_contains "$out" "FACT premise: FAIL" "a pinned repository: the premise"
  expect_contains "$out" "CHECK550_REPO names acme/other" "a pinned repository: why"
  assert_no_run "$dir" "a pinned repository"
}

test_a_launch_that_fails_is_a_finding() {
  local dir=$work/launchfails
  prepare "$dir"
  run_check "$dir" FAKE_MODE=run-fails
  expect_status "$status" 1 "a launch that fails"
  expect_contains "$out" "FACT run-launched: FAIL" "a launch that fails: the row"
  expect_contains "$out" "the check needs a run to repoint under" "a launch that fails: why"
  assert_no_repoint "$dir" "a launch that fails"
}

test_a_launch_that_names_no_run_is_a_finding() {
  local dir=$work/norun
  prepare "$dir"
  run_check "$dir" FAKE_MODE=launch-names-no-run
  expect_status "$status" 1 "a launch that names no run"
  expect_contains "$out" "FACT run-launched: FAIL" "a launch that names no run: the row"
  expect_contains "$out" "named no run" "a launch that names no run: why"
  assert_no_repoint "$dir" "a launch that names no run"
}

test_a_run_that_never_reaches_a_stage_is_not_measured() {
  local dir=$work/neversages
  prepare "$dir"
  run_check "$dir" FAKE_MODE=run-never-stages
  expect_status "$status" 2 "a run that never reaches a stage"
  expect_contains "$out" "FACT repointed: INFO" "a run that never reaches a stage: the row"
  expect_contains "$out" "was still in no stage after" "a run that never reaches a stage: why"
  # And no second run: a launch after a repoint that never landed would resolve
  # the same account as the first, and would spend the sandbox's money saying so.
  expect_contains "$out" "FACT relaunched: INFO — nothing was launched" "a run that never reaches a stage: no second launch"
  expect_contains "$(cat "$dir/logs/fugaro.calls")" "run --repo" "a run that never reaches a stage: the first run was launched"
  [ "$(grep -c 'run --repo' "$dir/logs/fugaro.calls")" = "1" ] || fail "a run that never reaches a stage: a second run was launched"
  assert_no_repoint "$dir" "a run that never reaches a stage"
  assert_alias "$dir" "$alias_name" "$team_a" "a run that never reaches a stage: the alias was not put back"
}

test_a_run_that_ended_before_the_repoint_is_a_finding() {
  local dir=$work/endedearly
  prepare "$dir"
  run_check "$dir" FAKE_MODE=run-ended-early
  expect_status "$status" 1 "a run that ended too soon"
  expect_contains "$out" "FACT repointed: FAIL" "a run that ended too soon: the row"
  expect_contains "$out" "had already ended when the alias was to be moved" "a run that ended too soon: why"
  assert_no_repoint "$dir" "a run that ended too soon"
}

test_a_repoint_that_fails_is_a_finding() {
  local dir=$work/repointfails
  prepare "$dir"
  run_check "$dir" FAKE_MODE=repoint-fails
  expect_status "$status" 1 "a repoint that fails"
  expect_contains "$out" "FACT repointed: FAIL" "a repoint that fails: the row"
  expect_contains "$out" "exited 1" "a repoint that fails: why"
}

test_a_repoint_that_writes_nothing_is_a_finding() {
  local dir=$work/repointlies
  prepare "$dir"
  run_check "$dir" FAKE_MODE=repoint-lies
  expect_status "$status" 1 "a repoint that writes nothing"
  expect_contains "$out" "FACT repointed: FAIL" "a repoint that writes nothing: the row"
  expect_contains "$out" "the command reported a move the installation does not hold" "a repoint that writes nothing: why"
}

test_a_repoint_that_never_answers_is_not_measured() {
  local dir=$work/repointhangs
  prepare "$dir"
  run_check "$dir" FAKE_MODE=repoint-hangs CHECK550_REPOINT_TIMEOUT_SECONDS=2
  expect_status "$status" 2 "a repoint that hangs"
  expect_contains "$out" "FACT repointed: INFO" "a repoint that hangs: the row"
  expect_contains "$out" "did not finish inside 2s" "a repoint that hangs: why"
}

test_a_run_that_never_ends_is_not_measured() {
  local dir=$work/neverends
  prepare "$dir"
  run_check "$dir" FAKE_MODE=run-never-ends
  expect_status "$status" 2 "a run that never ends"
  expect_contains "$out" "FACT repointed: PASS" "a run that never ends: the repoint still landed"
  expect_contains "$out" "FACT terminal: INFO" "a run that never ends: the row"
  expect_contains "$out" "had not ended after" "a run that never ends: why"
  # The alias is still put back: a run that outlives the check is not a reason
  # to leave the owner's installation on a target the check chose.
  expect_contains "$out" "FACT restore: PASS" "a run that never ends: the move back"
  assert_alias "$dir" "$alias_name" "$team_a" "a run that never ends: the alias was not put back"
}

test_a_record_that_cannot_be_read_is_a_finding() {
  local dir=$work/norecord
  prepare "$dir"
  run_check "$dir" FAKE_MODE=record-missing
  expect_status "$status" 1 "a record that cannot be read"
  expect_contains "$out" "FACT result-json: FAIL" "a record that cannot be read: the row"
  expect_contains "$out" "could not be read (exit 1)" "a record that cannot be read: why"
}

test_a_record_that_is_not_a_document_is_a_finding() {
  local dir=$work/badrecord
  prepare "$dir"
  run_check "$dir" FAKE_MODE=record-unreadable
  expect_status "$status" 1 "a record that is not a document"
  expect_contains "$out" "FACT result-json: FAIL" "a record that is not a document: the row"
  expect_contains "$out" "is not a document this check could read" "a record that is not a document: why"
}

test_a_record_of_another_run_is_a_finding() {
  local dir=$work/otherrecord
  prepare "$dir"
  run_check "$dir" FAKE_MODE=record-of-another-run
  expect_status "$status" 1 "a record of another run"
  expect_contains "$out" "FACT result-json: FAIL" "a record of another run: the row"
  expect_contains "$out" "records run_id=run-20260101000000-9" "a record of another run: why"
}

test_a_repoint_that_reached_the_run_in_flight_is_a_finding() {
  local dir=$work/reached
  prepare "$dir"
  # The claim failing: the run was launched on team-a and its review stage was
  # served by team-b — the account the alias was moved to while it was working.
  printf '{"version":1,"run_id":"%s","repo":"acme/sandbox","status":"succeeded","outcome":"ready","stages":[{"name":"implement"},{"name":"review"}],"stage_accounts":{"implement":"%s","review":"%s"}}\n' "$run_id" "$team_b" "$team_b" >"$dir/json/record-1.json"
  run_check "$dir"
  expect_status "$status" 1 "a repoint that reached the run in flight"
  expect_contains "$out" "FACT kept-account: FAIL" "a repoint that reached the run in flight: the claim"
  expect_contains "$out" "did NOT keep the account it was launched on" "a repoint that reached the run in flight: why"
}

test_a_record_without_the_review_stage_is_a_finding() {
  local dir=$work/nostage
  prepare "$dir"
  printf '{"version":1,"run_id":"%s","repo":"acme/sandbox","status":"succeeded","stages":[{"name":"implement"}],"stage_accounts":{"implement":"%s"}}\n' "$run_id" "$team_a" >"$dir/json/record-1.json"
  run_check "$dir"
  expect_status "$status" 1 "a record with no review stage"
  expect_contains "$out" "FACT kept-account: FAIL" "a record with no review stage: the row"
  expect_contains "$out" "carries no stage_accounts entry for 'review'" "a record with no review stage: why"
}

test_a_second_launch_that_fails_is_a_finding() {
  local dir=$work/run2fails
  prepare "$dir"
  run_check "$dir" FAKE_MODE=run2-fails
  expect_status "$status" 1 "a second launch that fails"
  expect_contains "$out" "FACT kept-account: PASS" "a second launch that fails: the claim still held"
  expect_contains "$out" "FACT relaunched: FAIL" "a second launch that fails: the row"
  expect_contains "$out" "the repoint left the installation in a state no run starts on" "a second launch that fails: why"
}

test_a_second_launch_that_names_the_same_run_is_a_finding() {
  local dir=$work/samerun
  prepare "$dir"
  run_check "$dir" FAKE_MODE=launch-same-run
  expect_status "$status" 1 "a second launch naming the first run"
  expect_contains "$out" "FACT relaunched: FAIL" "a second launch naming the first run: the row"
  expect_contains "$out" "the same run as the first" "a second launch naming the first run: why"
}

test_a_second_run_that_never_ends_is_not_measured() {
  local dir=$work/run2neverends
  prepare "$dir"
  run_check "$dir" FAKE_MODE=run2-never-ends
  expect_status "$status" 2 "a second run that never ends"
  expect_contains "$out" "FACT kept-account: PASS" "a second run that never ends: the claim held"
  expect_contains "$out" "FACT relaunch-record: INFO" "a second run that never ends: the row"
  expect_contains "$out" "${run2_id} had not ended after" "a second run that never ends: why"
}

test_a_repoint_that_did_not_reach_new_launches_is_a_finding() {
  local dir=$work/notreached
  prepare "$dir"
  # The other half of the claim failing: the second run was launched after the
  # alias moved to team-b and its review stage was still served by team-a.
  printf '{"version":1,"run_id":"%s","repo":"acme/sandbox","status":"succeeded","stages":[{"name":"implement"},{"name":"review"}],"stage_accounts":{"implement":"%s","review":"%s"}}\n' "$run2_id" "$team_a" "$team_a" >"$dir/json/record-2.json"
  run_check "$dir"
  expect_status "$status" 1 "a repoint that did not reach new launches"
  expect_contains "$out" "FACT new-target: FAIL" "a repoint that did not reach new launches: the row"
  expect_contains "$out" "a repoint moves NEW launches" "a repoint that did not reach new launches: why"
}

test_a_move_back_that_does_not_land_is_a_finding() {
  local dir=$work/norestore
  prepare "$dir"
  # The first `accounts alias set` moves the alias; the second — the move back —
  # exits 0 and writes nothing, so the installation is left on the new target.
  write_fake_fugaro "$dir" "$dir/state/real-fugaro"
  cat >"$dir/bin/fugaro" <<'SH'
#!/usr/bin/env bash
printf 'fugaro %s (in %s)\n' "$*" "$PWD" >>"$FAKE_LOG_DIR/fugaro.calls"
if [ "${1:-} ${2:-} ${3:-}" = "accounts alias set" ]; then
  if [ -f "$FAKE_STATE/moved" ]; then exit 0; fi
  printf '%s=%s\n' "${4:-}" "${5:-}" >"$FAKE_STATE/aliases"
  : >"$FAKE_STATE/moved"
  exit 0
fi
exec "$FAKE_STATE/real-fugaro" "$@"
SH
  chmod +x "$dir/bin/fugaro"
  run_check "$dir"
  expect_status "$status" 1 "a move back that does not land"
  expect_contains "$out" "FACT restore: FAIL" "a move back that does not land: the row"
  expect_contains "$out" "reads ${team_b} after the move back was asked for and exited 0" "a move back that does not land: why"
  expect_contains "$out" "fugaro accounts alias set ${alias_name} ${team_a}" "a move back that does not land: the one command to run"
}

test_a_kept_scratch_directory_is_reported() {
  local dir=$work/kept
  prepare "$dir"
  run_check "$dir" CHECK550_KEEP_SCRATCH=1
  expect_status "$status" 1 "a kept scratch directory"
  expect_contains "$out" "FACT scratch-removed: FAIL" "a kept scratch directory: the row"
  expect_contains "$err" "CHECK550_KEEP_SCRATCH is set" "a kept scratch directory: why"
  [ -d "$scratch" ] || fail "a kept scratch directory: it was removed anyway"
  rm -rf "$scratch"
}

# A copy of the check with `stop` where its first run should be launched: the run
# that stopped before its own restore step — a guard, a Ctrl-C, a signal — and
# has to put the installation back from the exit trap instead.
abort_after_the_premise() { # abort_after_the_premise DIR
  mkdir -p "$2/copy"
  sed 's/^  step_run$/  stop "the test injected this: a run that stops right after the premise"/' \
    "$script" >"$2/copy/check550.sh"
  grep -q 'the test injected this' "$2/copy/check550.sh" || {
    fail "$1: the injection did not land (the pattern no longer matches)"
    return 1
  }
  return 0
}

test_a_run_that_stops_after_the_premise_puts_everything_back() {
  local dir=$work/abort
  prepare "$dir"
  # The strongest shape of it: a block that declares no alias and a file that
  # holds no key, so the abort happens with both an alias this check declared and
  # a key it wrote still outstanding when the trap runs.
  unseed_aliases "$dir"
  write_settings "$dir" none none
  abort_after_the_premise "an aborted run" "$dir" || return 0
  run_copy "$dir" "$dir/copy/check550.sh"
  expect_status "$status" 1 "an aborted run"
  expect_contains "$out" "FACT aborted: FAIL" "an aborted run: the row the guard recorded"
  expect_contains "$out" "the test injected this" "an aborted run: why it stopped"
  # Nothing below the abort was measured, and a row nobody reached is INFO.
  expect_contains "$out" "FACT run-launched: INFO — not reached" "an aborted run: the rows after it"
  expect_contains "$out" "FACT new-target: INFO — not reached" "an aborted run: every row after it"
  expect_contains "$out" "FACT restore: PASS" "an aborted run: the trap's restore"
  expect_contains "$out" "put back: the choice key stages.review.claude_account is back to" "an aborted run: the key the trap put back"
  expect_contains "$out" "this check declared is removed again" "an aborted run: the alias the trap removed"
  expect_absent "$out" "pull request" "an aborted run: no pull request is named, because no run was launched"
  expect_absent "$(cat "$dir/logs/fugaro.calls")" "run --repo" "an aborted run: no run was launched"
  [ -z "$(grep '^chk550-' "$dir/state/aliases" 2>/dev/null)" ] || fail "an aborted run: the alias it declared is still there"
  assert_setting "$dir" stages.review.claude_account - "an aborted run: the key it had written is still there"
  assert_scratch_removed "$dir" "an aborted run"
}

test_an_abort_whose_removal_is_refused_keeps_the_backup() {
  local dir=$work/abortrm
  prepare "$dir"
  unseed_aliases "$dir"
  write_settings "$dir" none none
  abort_after_the_premise "an aborted run whose removal is refused" "$dir" || return 0
  run_copy "$dir" "$dir/copy/check550.sh" FAKE_MODE=remove-fails
  expect_status "$status" 1 "an aborted run whose removal is refused"
  expect_contains "$out" "FACT restore: FAIL" "an aborted run whose removal is refused: the row"
  expect_contains "$out" "fugaro accounts alias rm chk550-" "an aborted run whose removal is refused: the command to run"
  expect_contains "$err" "the restore did not put everything back, so the scratch directory is kept" "an aborted run whose removal is refused: the backup is kept"
  # The key went back all the same: one part of a restore failing does not leave
  # the other standing.
  assert_setting "$dir" stages.review.claude_account - "an aborted run whose removal is refused: the key"
  [ -n "$(grep '^chk550-' "$dir/state/aliases" 2>/dev/null)" ] || fail "an aborted run whose removal is refused: the alias is gone and the note is about nothing"
  [ -n "$scratch" ] && [ -d "$scratch" ] || fail "an aborted run whose removal is refused: the scratch directory and its backup were removed"
  [ -f "$scratch/own-key.bak" ] || fail "an aborted run whose removal is refused: the backup is not in the kept scratch directory"
  rm -rf "$scratch"
}

test_an_unknown_argument_is_refused() {
  local dir=$work/unknown
  prepare "$dir"
  run_check "$dir" -- --nonsense
  expect_status "$status" 2 "an unknown argument"
  expect_contains "$err" "unknown argument: --nonsense" "an unknown argument: the refusal"
  assert_no_run "$dir" "an unknown argument"
}

test_the_kept_account_row_is_load_bearing() {
  local dir=$work/mutate
  prepare "$dir"
  # The claim failing, and a copy of the script with its comparison replaced by
  # `false`: the copy passes the row the real script fails, which is the
  # assertion above shown not to be vacuous.
  printf '{"version":1,"run_id":"%s","repo":"acme/sandbox","status":"succeeded","stages":[{"name":"implement"},{"name":"review"}],"stage_accounts":{"implement":"%s","review":"%s"}}\n' "$run_id" "$team_b" "$team_b" >"$dir/json/record-1.json"
  mkdir -p "$dir/copy"
  sed 's/if \[ "\$served" != "\$CURRENT" \]; then/if false; then/' "$script" >"$dir/copy/check550.sh"
  grep -q "if false; then" "$dir/copy/check550.sh" || {
    fail "the mutation: the copy was not mutated (the pattern no longer matches)"
    return 0
  }
  run_copy "$dir" "$dir/copy/check550.sh"
  expect_contains "$out" "FACT kept-account: PASS" "the mutation: the broken copy passes the row"
  expect_absent "$out" "FACT kept-account: FAIL" "the mutation: the broken copy does not fail the row"
  expect_status "$status" 0 "the mutation: the broken copy ends clean"
  # And the real script, on the same fixture, fails it — which is the assertion
  # the copy above shows would have been missed. The fixture is reset first: the
  # run above spent the two launches its fakes serve records for.
  reset_state "$dir"
  run_check "$dir"
  expect_status "$status" 1 "the real script: the row fails"
  expect_contains "$out" "FACT kept-account: FAIL" "the real script: the row"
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
t test_a_path_that_is_not_a_checkout_stops_the_check
t test_xtrace_refused
t test_a_coding_agents_session_is_refused
t test_an_account_naming_belong_is_refused
t test_a_project_naming_belong_is_refused
t test_yes_is_required
t test_a_build_older_than_the_release_is_refused
t test_a_build_without_the_command_is_refused
t test_a_dev_build_is_decided_by_the_feature_probe
t test_a_block_with_no_alias_declares_one_and_removes_it
t test_a_block_with_no_alias_whose_declare_is_refused_is_not_measured
t test_an_alias_the_block_does_not_declare_is_a_finding
t test_an_alias_whose_target_is_not_admitted_is_a_finding
t test_no_second_account_to_repoint_onto_is_a_finding
t test_an_account_to_repoint_onto_that_is_not_admitted_is_a_finding
t test_a_target_the_alias_already_stands_for_is_a_finding
t test_a_block_that_could_not_be_read_completely_is_not_measured
t test_a_block_that_is_not_a_document_is_not_measured
t test_a_choice_key_that_names_the_account_is_set_and_put_back
t test_a_repository_the_check_was_not_asked_about_is_a_finding
t test_a_launch_that_fails_is_a_finding
t test_a_launch_that_names_no_run_is_a_finding
t test_a_run_that_never_reaches_a_stage_is_not_measured
t test_a_run_that_ended_before_the_repoint_is_a_finding
t test_a_repoint_that_fails_is_a_finding
t test_a_repoint_that_writes_nothing_is_a_finding
t test_a_repoint_that_never_answers_is_not_measured
t test_a_run_that_never_ends_is_not_measured
t test_a_record_that_cannot_be_read_is_a_finding
t test_a_record_that_is_not_a_document_is_a_finding
t test_a_record_of_another_run_is_a_finding
t test_a_repoint_that_reached_the_run_in_flight_is_a_finding
t test_a_record_without_the_review_stage_is_a_finding
t test_a_second_launch_that_fails_is_a_finding
t test_a_second_launch_that_names_the_same_run_is_a_finding
t test_a_second_run_that_never_ends_is_not_measured
t test_a_repoint_that_did_not_reach_new_launches_is_a_finding
t test_a_move_back_that_does_not_land_is_a_finding
t test_a_kept_scratch_directory_is_reported
t test_a_run_that_stops_after_the_premise_puts_everything_back
t test_an_abort_whose_removal_is_refused_keeps_the_backup
t test_an_unknown_argument_is_refused
t test_the_kept_account_row_is_load_bearing

if [ "$failures" -ne 0 ]; then
  echo "check550_test.sh: $failures failure(s)" >&2
  exit 1
fi
echo "check550_test.sh: ok"
