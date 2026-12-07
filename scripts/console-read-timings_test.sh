#!/usr/bin/env bash
# Tests for scripts/console-read-timings.sh. NOTHING here is a cloud, a project
# or the owner's installation: every case either runs the script's own
# `--self-test` (which builds a stub `fugaro` of its own) or runs it against a
# copy of this checkout's tree in a temporary directory, so no read is spawned
# and no installation is touched.
#
# The subject is the script's closed classification of the SPAWN_COMMANDS table,
# because that is what stops the owner's live check: it stopped on 2026-12-06
# with `the table has a row this script does not know (models.add.plan)`, an
# edit to the console's table having outrun the script's own lists. So the cases
# are the drift, both directions and both halves of a list's contract:
#
#   - a row the table gains that no list names stops the pass, and the stop names
#     the row;
#   - a name a list holds and the table has lost stops it too, and the stop names
#     the row and the list;
#   - a write row moved into the read list is caught, not spawned (the same
#     mutation the script's own `--self-test` exists for, asked here so that
#     assertion cannot go vacuous unnoticed);
#   - the pass on this checkout's own table succeeds.
#
# Every case that touches a list or the table edits a COPY in the temporary
# directory, so the tree under test is never written.
#
# Usage: bash scripts/console-read-timings_test.sh
set -euo pipefail

here=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
script=$here/console-read-timings.sh
repo=$(cd "$here/.." && pwd -P)
spawn=$repo/console/src/main/spawn.ts

work=$(mktemp -d)
cleanup_all() {
  if [ -n "${CHECK711_TEST_KEEP:-}" ]; then echo "kept: $work" >&2; else rm -rf "$work"; fi
}
trap cleanup_all EXIT

failures=0
fail() {
  echo "FAIL: $*" >&2
  failures=$((failures + 1))
}
expect_status() { # status want what
  [ "$1" = "$2" ] || fail "$3: expected exit $2, got $1; out: $(printf '%s' "$out" | head -c 2000); err: $(printf '%s' "$err" | head -c 1200)"
}
expect_contains() { # haystack needle what
  case "$1" in
  *"$2"*) ;;
  *) fail "$3: expected to contain '$2'; got: $(printf '%s' "$1" | head -c 2000)" ;;
  esac
}

# edit_table.py edits a copy of spawn.ts: `add` appends a row no list names,
# `drop` removes a row by operation. It exists because the two drift directions
# need a table that has really changed, and neither is a match the script's own
# close guard can be exercised against from the real one.
cat >"$work/edit_table.py" <<'PY'
import sys

mode, path, op = sys.argv[1], sys.argv[2], sys.argv[3]
src = open(path).read()
if mode == "add":
    at = src.index("\n] as const satisfies")
    row = (
        "\n  {\n    operation: '" + op + "',\n"
        "    words: ['" + op.split(".")[0] + "', 'x', '--json'],\n"
        "    takesProject: true,\n    args: [],\n    dirFlag: false,\n  },"
    )
    open(path, "w").write(src[:at] + row + src[at:])
elif mode == "drop":
    needle = "operation: '" + op + "',"
    i = src.index(needle)
    start = src.rindex("\n  {\n", 0, i) + 1
    end = src.index("\n  },\n", i) + len("\n  },\n")
    open(path, "w").write(src[:start] + src[end:])
else:
    sys.exit("unknown mode " + mode)
PY

# tree NAME makes a scratch checkout: a copy of the script beside the real table,
# so the script resolves its own ROOT to the scratch tree and the case edits the
# copy without ever writing this one.
tree() { # tree <name>
  tree_dir=$work/$1
  mkdir -p "$tree_dir/scripts" "$tree_dir/console/src/main"
  cp "$script" "$tree_dir/scripts/console-read-timings.sh"
  cp "$spawn" "$tree_dir/console/src/main/spawn.ts"
  tree_script=$tree_dir/scripts/console-read-timings.sh
  tree_table=$tree_dir/console/src/main/spawn.ts
}

run_script() { # run_script <script> [args...]
  status=0
  out=$(perl -e 'alarm shift; exec @ARGV or die' 300 bash "$@" </dev/null 2>"$work/err") || status=$?
  err=$(cat "$work/err")
}

# ---------------------------------------------------------------- the cases

# The pass on this checkout's own table: the guard the owner's run depends on,
# and the ranking/read-only claims the script's `--self-test` holds. A table row
# neither list names fails HERE, in the checkout that added it, rather than at
# the owner's terminal.
test_the_self_test_passes_on_this_table() {
  run_script "$script" --self-test
  expect_status "$status" 0 "the self-test on this table"
  expect_contains "$out" "CHECK 711 SELF-TEST: PASS" "the self-test on this table"
  expect_contains "$out" "runs ls --json" "the ranking names the slowest read"
  expect_contains "$err" "are skipped by name" "the progress line names the skips"
}

# A row the table gains that no list names: the pass stops and names it, so the
# fix is one edit to one list.
test_an_unlisted_row_stops_the_pass() {
  tree unlisted
  python3 "$work/edit_table.py" add "$tree_table" zzz.unlisted
  run_script "$tree_script" --self-test
  expect_status "$status" 2 "a table row no list names"
  expect_contains "$err" "has a row (zzz.unlisted) that none of this script's lists names" "a table row no list names"
  expect_contains "$err" "READ_OPS" "the stop names where to classify it"
}

# A name a list holds and the table has lost: the pass stops too, and names the
# row and the list, because the opposite drift times a row as nothing.
test_a_stale_list_name_stops_the_pass() {
  tree stale_read
  python3 "$work/edit_table.py" drop "$tree_table" apply.pending
  run_script "$tree_script" --self-test
  expect_status "$status" 2 "a read the table no longer holds"
  expect_contains "$err" "apply.pending is on READ_OPS and the SPAWN_COMMANDS table has no such row" "a read the table no longer holds"

  tree stale_write
  python3 "$work/edit_table.py" drop "$tree_table" fleet.halt
  run_script "$tree_script" --self-test
  expect_status "$status" 2 "a write the table no longer holds"
  expect_contains "$err" "fleet.halt is on WRITE_OPS and the SPAWN_COMMANDS table has no such row" "a write the table no longer holds"
}

# A write row moved into the read list is caught, not spawned. The script's
# `--self-test` asserts this; the case is the mutation that proves the assertion
# can fail, so "the pass spawned no write row" is a tested claim and not a
# comment that would pass whatever the lists said.
test_a_write_row_in_the_read_list_is_caught() {
  tree write_as_read
  perl -pi -e 's/^(READ_OPS="live\.watch)/$1 settings.edit/' "$tree_script"
  run_script "$tree_script" --self-test
  expect_status "$status" 1 "a write row on the read list"
  expect_contains "$out" "the write row settings.edit's own argv" "a write row on the read list"
  expect_contains "$out" "settings.edit is a write row and read_table handed it to the pass as a read" "a write row on the read list"
}

test_help() {
  run_script "$script" --help
  expect_status "$status" 0 "--help"
  expect_contains "$out" "Usage:" "--help"
  expect_contains "$out" "--self-test" "--help names the self-test"
}

# ------------------------------------------------------------------ the footer

test_index=0
t() {
  local i=$test_index
  test_index=$((test_index + 1))
  if [ -n "${CHECK711_TEST_ONLY:-}" ]; then
    [ "$1" = "$CHECK711_TEST_ONLY" ] || return 0
  elif [ -n "${CHECK_TEST_SHARD:-}" ]; then
    [ $((i % ${CHECK_TEST_SHARD#*/})) -eq "${CHECK_TEST_SHARD%/*}" ] || return 0
  fi
  "$1"
}

t test_the_self_test_passes_on_this_table
t test_an_unlisted_row_stops_the_pass
t test_a_stale_list_name_stops_the_pass
t test_a_write_row_in_the_read_list_is_caught
t test_help

if [ "$failures" -ne 0 ]; then
  echo "console-read-timings_test.sh: $failures failure(s)" >&2
  exit 1
fi
echo "console-read-timings_test.sh: ok"
