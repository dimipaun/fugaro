#!/usr/bin/env bash
# scripts/batch-check.sh — the tests a landed batch's range can break, run
# before the next batch (D3645).
#
# A batch of pull requests each green on its own can leave the base red: twenty
# merges in one evening, each shifting a shared rule, broke thirty-six tests
# nobody ran together. scripts/docs-census.sh catches the docs half in seconds;
# this runs it and then the packages the batch's range reaches, so the next batch
# starts from a tree that builds instead of from a red main.
#
# The range is `origin/<branch>` measured from the commit the batch started at
# (`--base`), the way ci.yml's in-job verify step measures a change: the affected
# packages come from `go run ./scripts/ci-affected --base <sha>`, and when it
# names none — a doubt, or a change no package reads — the whole tree runs, since
# the one direction a selector may not fail in is running fewer tests than the
# range can break. The tests run in a worktree of `origin/<branch>`, so the
# checkout the caller happens to be in is never the tree tested.
#
# It merges nothing, commits nothing and refuses no session: an agent landing a
# batch under the owner's word runs it the same way, which is why it is a script
# of its own and not a step inside land-prs.sh, which a person runs.
#
# Usage: bash scripts/batch-check.sh --base SHA [--branch NAME]
#
#   --base SHA     the commit the batch started from, as the checkout names it
#                  (`git rev-parse refs/remotes/origin/<branch>` before the batch)
#   --branch NAME  the branch the batch merged into; main by default
#
# It runs the census, then `go test -timeout 40m <packages>` in the merged tree,
# prints `batch-check: ok`, or `batch-check: FAILED (<command>)` with the failing
# test names as go printed them, and exits 1. A tool it needs that is not on PATH
# skips with a line and leaves the caller's own exit status alone.
set -Eeuo pipefail

PROG=${0##*/}
BASE=""
BRANCH=main
here=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)

usage() {
  cat >&2 <<'USAGE'
usage: batch-check.sh --base SHA [--branch NAME]
  --base SHA     the commit the batch started from
  --branch NAME  the branch the batch merged into (default main)
USAGE
}
die_usage() {
  printf '%s: %s\n' "$PROG" "$*" >&2
  usage
  exit 2
}

while [ $# -gt 0 ]; do
  case "$1" in
  --base)
    [ $# -ge 2 ] || die_usage "--base needs a commit"
    BASE=$2
    shift 2
    ;;
  --base=*)
    BASE=${1#--base=}
    [ -n "$BASE" ] || die_usage "--base needs a commit"
    shift
    ;;
  --branch)
    [ $# -ge 2 ] || die_usage "--branch needs a branch name"
    BRANCH=$2
    shift 2
    ;;
  --branch=*)
    BRANCH=${1#--branch=}
    [ -n "$BRANCH" ] || die_usage "--branch needs a branch name"
    shift
    ;;
  -h | --help)
    usage
    exit 0
    ;;
  --*) die_usage "unknown option $1" ;;
  *) die_usage "not an option: $1" ;;
  esac
done
[ -n "$BASE" ] || die_usage "--base names the commit the batch started from"

# The census first, and always: it is seconds, and it is the half that catches a
# batch that moved a pinned count in a doc. Its own exit status is this script's.
if ! bash "$here/docs-census.sh" --base "$BRANCH" --since "$BASE"; then
  exit 1
fi

# A tool that is not there is not a check that failed: nothing was tested, so
# nothing is concluded, and the caller's own exit status stays what it was.
for tool in git go mktemp; do
  if ! command -v "$tool" >/dev/null 2>&1; then
    printf 'batch-check: skipped (%s is not on PATH)\n' "$tool"
    exit 0
  fi
done

last_line() { # last_line TEXT
  printf '%s\n' "$1" | awk 'NF { line = $0 } END { print line }'
}

TMP=$(mktemp -d)
TREE=$TMP/tree
# A worktree is registered in the checkout's .git, so removing the directory
# alone leaves its metadata behind: it is unregistered first, best effort, and
# the trap also runs when a fetch failed and no worktree was ever made.
cleanup() {
  git worktree remove --force "$TREE" >/dev/null 2>&1 || true
  rm -rf "$TMP"
}
trap cleanup EXIT

failed() { # failed COMMAND OUT
  printf 'batch-check: FAILED (%s)\n' "$1"
  local reason
  reason=$(last_line "$2")
  if [ -n "$reason" ]; then printf '%s\n' "$reason"; fi
}

if ! out=$(git fetch origin "$BRANCH" 2>&1); then
  failed "git fetch origin $BRANCH" "$out"
  exit 1
fi
if ! out=$(git worktree add --detach "$TREE" "origin/$BRANCH" 2>&1); then
  failed "git worktree add --detach <dir> origin/$BRANCH" "$out"
  exit 1
fi

# The packages the range reaches; no answer is the whole tree, because a selector
# that failed open would run fewer tests than the range can break. ci-affected
# prints its reason on stderr and the packages on stdout, so the reason a doubt
# gives is what a reader sees and not a package list.
pkgs=$(cd "$TREE" && go run ./scripts/ci-affected --base "$BASE") || pkgs=""
if [ -z "$pkgs" ]; then
  pkgs=./...
fi
printf 'batch-check: testing %s\n' "$pkgs"

log=$TMP/test.log
if (cd "$TREE" && go test -timeout 40m $pkgs) >"$log" 2>&1; then
  printf 'batch-check: ok\n'
  exit 0
fi

# The failing test names as go printed them, an indented subtest under its
# parent, or the command's own last line when it failed without naming one -- a
# build error, a package the timeout killed.
printf 'batch-check: FAILED (go test -timeout 40m %s)\n' "$pkgs"
names=$(grep -E '^[[:space:]]*--- FAIL: ' "$log" || true)
if [ -n "$names" ]; then
  printf '%s\n' "$names"
else
  last_line "$(cat "$log")"
fi
exit 1
