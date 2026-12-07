#!/usr/bin/env bash
# scripts/status-counts.sh — every graphed plan's merged/total, and the rows of
# docs/status.md that disagree with it (D3649).
#
# docs/status.md's Merged column is hand-written (its rule 1), so its counts
# drift between sweeps. This reads the same join the console reads — `fugaro
# plan status --all --json` — and prints one line per graphed plan, counting a
# task merged only where its merge is known (gh answered) and naming the tasks
# whose merge is unknown.
#
# It is a drift hint, not a gate: one read looks up at most 32 pull requests, so
# past that a merge reads unknown and the count is a lower bound. --diff flags a
# row only where docs/status.md claims fewer merged tasks than the known count,
# or a different total (R9); a row claiming more is not flagged, because only
# the known merges are a lower bound.
#
# --diff reads a row's count only inside a table whose header names a Merged
# column, and only from that column, whose whole value is the count (rule 1):
# UAT, NT and WIP carry one, while Done (| Spec | Left |) names counts in Left
# and To do or parked (| Spec | State |) has none, so neither is a count.
#
# It reads and prints only: it writes no file, moves no branch and touches no
# pull request, and it refuses no session.
#
# Usage: bash scripts/status-counts.sh [--diff FILE]
#   --diff FILE   print the rows of FILE (docs/status.md) that disagree with the
#                 counts, one line each, instead of the counts themselves
set -Eeuo pipefail

PROG=${0##*/}
DIFF=""

usage() {
  cat >&2 <<'USAGE'
usage: status-counts.sh [--diff FILE]
  --diff FILE   print the rows of FILE that disagree with the counts
USAGE
}
die() {
  printf '%s: %s\n' "$PROG" "$*" >&2
  exit 1
}
die_usage() {
  printf '%s: %s\n' "$PROG" "$*" >&2
  usage
  exit 2
}

while [ $# -gt 0 ]; do
  case "$1" in
  --diff)
    [ $# -ge 2 ] || die_usage "--diff needs a file"
    DIFF=$2
    shift 2
    ;;
  --diff=*)
    DIFF=${1#--diff=}
    [ -n "$DIFF" ] || die_usage "--diff needs a file"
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

command -v fugaro >/dev/null 2>&1 || die "fugaro is not on PATH"
command -v jq >/dev/null 2>&1 || die "jq is not on PATH"

json=$(fugaro plan status --all --json) || die "fugaro plan status failed"
printf '%s' "$json" | jq -e . >/dev/null 2>&1 || die "fugaro plan status did not print JSON"

# A task is merged only where its merge is known: a done task with no mark. A
# done task gh could not answer about carries the merge-unknown mark, is not
# counted, and is named beside its plan.
merged_count='[.nodes[] | select(.state == "done" and ((.mark // "") == ""))] | length'

if [ -z "$DIFF" ]; then
  printf '%s' "$json" | jq -r "
    .plans[] |
    (${merged_count}) as \$merged |
    ([.nodes[] | select((.mark // \"\") == \"merge unknown\") | .id]) as \$unknown |
    \"\(.id) \(\$merged)/\(.tasks)\" +
    (if (\$unknown | length) > 0 then \" (unknown: \(\$unknown | join(\", \")))\" else \"\" end)
  "
  exit 0
fi

# The counts as a pipe-delimited stream the awk below reads beside the file's
# rows, so one pass compares them: |id|merged|total|.
counts=$(printf '%s' "$json" | jq -r "
  .plans[] |
  (${merged_count}) as \$merged |
  \"|\(.id)|\(\$merged)|\(.tasks)|\"
")

awk -v file="$DIFF" -F'|' '
  NR == FNR {
    id = $2; gsub(/^ +| +$/, "", id)
    known_m[id] = $3 + 0
    known_t[id] = $4 + 0
    next
  }
  # A table header: the Merged column is wherever the header names it, and a
  # table that names none (Done, To do or parked) has merged_col 0.
  /^\| *Spec *\|/ {
    merged_col = 0
    for (i = 1; i <= NF; i++) {
      h = $i; gsub(/^ +| +$/, "", h)
      if (h == "Merged") merged_col = i
    }
    next
  }
  /^\|/ && merged_col > 0 {
    name = $2; cell = $merged_col
    gsub(/^ +| +$/, "", name)
    gsub(/^ +| +$/, "", cell)
    sub(/^about +/, "", cell)
    if (!(name in known_m)) next
    if (cell !~ /^[0-9]+\/[0-9]+$/) next
    split(cell, p, "/")
    cm = p[1] + 0; ct = p[2] + 0
    if (ct != known_t[name] || cm < known_m[name])
      printf "%s: %s says %d/%d, counts say %d/%d\n", name, file, cm, ct, known_m[name], known_t[name]
  }
' <(printf '%s\n' "$counts") "$DIFF"
