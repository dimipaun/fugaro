#!/usr/bin/env bash
# todo.sh — the live checks still owed, read out of docs/gcp-live-checklist.md.
#
# The owner kept being handed checks that already passed: a section's heading
# words go stale ("NOT RUN" left above a later recorded pass), and the register
# names a check without naming its result. This reads the sections themselves and
# prints only the checks with no recorded pass, so the list handed over is the
# work and not the history.
#
# For every `## Check N` section it collects the heading and every dated result
# marker in it -- `RUN <date>`, `RUNS <date>`, `RAN <date>`, `Ran <date>`,
# `PASSED <date>`, `FAILED <date>`, `PASS <date>` and `FAIL <date>` (a comma
# allowed), `Result, <date>` and a `RESULT: PASS|FAIL` line -- and classifies
# the check by its latest dated record. A marker counts where it stands as a
# word of its own, and in the body only where it starts a paragraph or a code
# block, stands directly under another record, or is set in bold: a wrapped
# line of prose is not a record.
#
#   PASSED   the latest record says PASS, PASSED, PASSES or DONE, with no row
#            left unmeasured
#   FAILED   the latest record says FAIL, FAILED or FAILS
#   PARTIAL  the latest record is a pass that still names a row NOT MEASURED or
#            something "still owed", a run recorded INCOMPLETE or with a row
#            UNVERIFIED (Check 740: "only an all-PASS block is a PASS"), or a
#            record with no readable verdict
#   NOT RUN  the section carries no record at all
#
# A section headed `## Check N: RETIRED` or `## Check N: WAIVED` is not listed.
#
# A heading that says NOT RUN with a later dated pass under it is PASSED: the
# words of a heading are not a record.
#
# Usage:  bash scripts/live-checks/todo.sh            # the list, one line each
#         bash scripts/live-checks/todo.sh --json     # the same rows as JSON
# Reads:  docs/gcp-live-checklist.md (or LIVE_CHECK_CHECKLIST=<file>).
# Offline: it reads one file and calls nothing. No cloud, no installation.
set -euo pipefail

here=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
repo=$(cd "$here/../.." && pwd)
checklist=${LIVE_CHECK_CHECKLIST:-$repo/docs/gcp-live-checklist.md}

json=0
for arg in "$@"; do
  case "$arg" in
  --json) json=1 ;;
  -h | --help)
    awk 'NR > 1 && /^set -/ { exit } NR > 1 { sub(/^# ?/, ""); print }' "${BASH_SOURCE[0]}"
    exit 0
    ;;
  *)
    printf 'todo.sh: unknown argument: %s\n' "$arg" >&2
    exit 2
    ;;
  esac
done

if [ ! -f "$checklist" ]; then
  printf 'todo.sh: no checklist at %s\n' "$checklist" >&2
  exit 1
fi

read -r -d '' prog <<'AWK' || true
function addrec(date, text) {
  nrec++
  rdate[nrec] = date
  rtext[nrec] = text
  if (date != "" && (lastdate == "" || date > lastdate)) lastdate = date
}
# Every `RUN <date>` / `Result, <date>` in one line, as one record each: the text
# of a record is the line from its own keyword to the next one, so a heading that
# carries three runs is three records and the newest one decides.
function records(line,   rest, st, ln, seg, tail, d) {
  rest = line
  while (match(rest, ("(^|[^A-Za-z])" mark))) {
    st = RSTART
    ln = RLENGTH
    seg = substr(rest, st)
    tail = substr(seg, ln + 1)
    if (match(tail, ("(^|[^A-Za-z])" mark))) seg = substr(seg, 1, ln + RSTART - 1)
    d = ""
    if (match(seg, /[0-9][0-9][0-9][0-9]-[0-9][0-9]-[0-9][0-9]/)) d = substr(seg, RSTART, RLENGTH)
    addrec(d, seg)
    rest = tail
  }
}
function trim(s) {
  sub(/^[ \t]+/, "", s)
  sub(/[ \t]+$/, "", s)
  return s
}
# One candidate command per line, from a code block or from a backticked span.
# A dry-run line is skipped: it plans the check rather than run it. The script
# may be run by any interpreter -- `bash`, `sh`, `pwsh -File` (Check 311) -- or
# named by its own path, so a line that runs one under scripts/live-checks/ is a
# candidate whichever form it takes.
function command_of(line,   m) {
  if (line ~ /--dry-run|-DryRun/) return
  if (match(line, /`[^`]*bash[ \t]+scripts\/live-checks\/[^`]*`/)) {
    m = substr(line, RSTART + 1, RLENGTH - 2)
    if (m !~ /^bash[ \t]+scripts\/live-checks\//) return
    sub(/[ \t]+#.*$/, "", m)
    return trim(m)
  }
  if (line ~ /`/) return
  if (match(line, /^[ \t]*[A-Z_][A-Z0-9_]*=[^ \t]+[ \t]+bash[ \t]+scripts\/live-checks\/[^ \t]*/)) {
    m = trim(line)
    sub(/[ \t]+#.*$/, "", m)
    return m
  }
  if (match(line, /^[ \t]*(bash|sh|pwsh|pwsh\.exe|powershell)([ \t]+-[^ \t]+)*[ \t]+scripts\/live-checks\/[^ \t]*/)) {
    m = trim(line)
    sub(/[ \t]+#.*$/, "", m)
    return m
  }
  if (match(line, /^[ \t]*scripts\/live-checks\/[^ \t]*/)) {
    m = trim(line)
    sub(/[ \t]+#.*$/, "", m)
    return m
  }
}
function classify(   i, d, text, v, best, havebest) {
  # The latest date that carries a readable verdict decides the check.
  for (i = 1; i <= nrec; i++) {
    d = rdate[i]
    if (verdict_of[d] == "") continue
    if (!havebest || d > best) {
      best = d
      havebest = 1
    }
  }
  if (!havebest) return "PARTIAL"
  text = ""
  for (i = 1; i <= nrec; i++) if (rdate[i] == best) text = text " " rtext[i]
  v = verdict_of[best]
  if (v == "pass") {
    text = tolower(text)
    if (text ~ /not measured/ || text ~ /still owed/ || text ~ /incomplete/ || text ~ /unverified[ \t]*:/) return "PARTIAL"
    return "PASSED"
  }
  return "FAILED"
}
# The first whole verdict word in a record, case-insensitively. Word boundaries
# keep `bypass` and `password` from reading as a PASS, and a verdict the record
# itself negates ("NOT passed", 471) reads as the opposite.
function verdict_of_text(text,   u, m) {
  u = toupper(text)
  gsub(/NOT[ \t]+PASS(ES|ED)?/, "FAILED", u)
  if (!match(u, /(^|[^A-Z])(PASSES|PASSED|PASS|DONE|FAILED|FAILS|FAIL)([^A-Z]|$)/)) return ""
  m = substr(u, RSTART, RLENGTH)
  if (!match(m, /PASSES|PASSED|PASS|DONE|FAILED|FAILS|FAIL/)) return ""
  m = substr(m, RSTART, RLENGTH)
  if (m == "PASSES" || m == "PASSED" || m == "PASS" || m == "DONE") return "pass"
  return "fail"
}
# One command line offered for the check being read: the check's own script wins
# over any other scripts/live-checks one the section names (its test, a helper).
function offer(c) {
  if (c ~ ("scripts/live-checks/check-?" num "[-.]")) {
    if (cmdpref == "") cmdpref = c
  } else if (cmdany == "") cmdany = c
}
function flush(   i, d, v, cls) {
  if (!started) return
  for (i = 1; i <= nrec; i++) {
    d = rdate[i]
    v = verdict_of_text(rtext[i])
    if (v != "" && verdict_of[d] == "") verdict_of[d] = v
  }
  if (pending != "") {
    offer(pending)
    pending = ""
  }
  if (nrec == 0) cls = "NOT RUN"
  else cls = classify()
  cmd = cmdpref != "" ? cmdpref : cmdany
  if (cls != "PASSED") printf "%s\t%s\t%s\n", num, cls, cmd
  delete verdict_of
  delete rdate
  delete rtext
  nrec = 0
  lastdate = ""
  open = 0
  cmd = ""
  cmdpref = ""
  cmdany = ""
}
BEGIN {
  started = 0
  mark = "(RUNS?|RAN|Ran|PASSED|FAILED|(PASS|FAIL),?|Result,?)[ \t]+[0-9][0-9][0-9][0-9]-[0-9][0-9]-[0-9][0-9]"
}
/^## Check [^ ]+ (RETIRED|WAIVED)/ { flush(); started = 0; next }
/^## Check / {
  flush()
  started = 1
  num = $3
  sub(/:$/, "", num)
  records($0)
  brk = 1
  next
}
/^## / { flush(); started = 0; next }
{
  if (!started) next
  line = $0
  wasbrk = brk
  brk = (trim(line) == "" || line ~ /^[ \t]*```/)
  # A command continued over lines is one command: join it, dropping each
  # line's own continuation backslash, and offer it once the last line is in.
  if (pending != "") {
    cont = trim(line)
    sub(/\\$/, "", pending)
    sub(/[ \t]+$/, "", pending)
    pending = pending " " cont
    if (cont !~ /\\$/) {
      offer(pending)
      pending = ""
    }
    next
  }
  # A marker that opens a wrapped line of prose is a sentence going on, not a
  # record: a record starts its paragraph or a code block, stands directly
  # under another record, or is set in bold.
  if (line ~ ("^[ \t]*\\**[ \t]*" mark) && (wasbrk || line ~ /^[ \t]*\*/)) {
    records(line)
    open = 1
    brk = 1
    next
  }
  if (line ~ /^[ \t]*\**[ \t]*(CHECK [0-9]+[A-Za-z]? )?RESULT:[ \t]*(PASS|FAIL|DONE|PASSED|FAILED)/ && line !~ /\|/) {
    addrec(lastdate, trim(line))
    open = 1
    next
  }
  if (trim(line) == "") {
    open = 0
    next
  }
  if (open) rtext[nrec] = rtext[nrec] " " trim(line)
  c = command_of(line)
  if (c != "") {
    if (c ~ /\\$/) pending = c
    else offer(c)
  }
}
END { flush() }
AWK

# The script beside this one that runs Check N, in either naming form. Where the
# number names none (471 and 472 are modes of check470.sh) the command line's own
# script is the one.
script_for() { # num command
  local num=$1 cmd=${2:-} f
  for f in "$here/check-$num-"*.sh "$here/check-$num.sh" "$here/check$num.sh" "$here/check-$num-"*.ps1 "$here/check$num.ps1"; do
    case "$f" in *_test.*) continue ;; esac
    if [ -e "$f" ]; then
      printf 'scripts/live-checks/%s\n' "$(basename "$f")"
      return 0
    fi
  done
  case "$cmd" in
  *scripts/live-checks/*)
    printf '%s\n' "${cmd#*scripts/live-checks/}" | awk '{print "scripts/live-checks/" $1}'
    return 0
    ;;
  esac
  return 1
}

json_escape() {
  local s=$1
  s=${s//\\/\\\\}
  s=${s//\"/\\\"}
  printf '%s' "$s"
}

rows=$(awk "$prog" "$checklist")
if [ "$json" = 1 ]; then
  if [ -z "$rows" ]; then
    printf '[]\n'
    exit 0
  fi
  printf '[\n'
  first=1
  while IFS=$'\t' read -r num cls cmd; do
    script=$(script_for "$num" "$cmd" || true)
    [ "$first" = 1 ] || printf ',\n'
    first=0
    printf '{"check":"%s","class":"%s","script":"%s","command":"%s"}' \
      "$(json_escape "$num")" "$(json_escape "$cls")" "$(json_escape "$script")" "$(json_escape "$cmd")"
  done <<<"$rows"
  printf '\n]\n'
  exit 0
fi

[ -n "$rows" ] || exit 0
while IFS=$'\t' read -r num cls cmd; do
  script=$(script_for "$num" "$cmd" || true)
  printf '%s %s %s %s\n' "$num" "$cls" "${script:--}" "${cmd:--}"
done <<<"$rows"
