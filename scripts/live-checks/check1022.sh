#!/usr/bin/env bash
# Check 1022 — how far stage 1's verify scope narrows a launch, and whether a
# scoped run missed a failure CI's full run found (O1c / U2).
#
# Plan task I1 of docs/test-level-selection/implementation-plan.md; O1c is the
# acceptance and U2 the question it answers. The measurement itself is written
# by hand into docs/test-level-selection/measurement.md — this check collects the
# numbers that measurement is read from, over the newest scoped launches of one
# repository.
#
# For each run in the window it reads the run's own verify record
# (`fugaro diagnose --json`) and, where one carries a scope_filter, records:
#   * the filter the launch named (S3's `scope_filter`);
#   * the tests the scoped verify ran (the record's `tests`, the report's case
#     count) against the whole package's count, measured here with `go test
#     -list` in the checkout named by --repo-dir;
#   * whether the S2 fallback fired — the repository's own commands.test prints
#     `verify scope not used: …`, which is in the run's logs (`fugaro logs`);
#   * whether CI's full run found a failure the scoped run did not: the newest
#     run `gh` lists for the run's base branch created after this run started,
#     and `miss=yes` when it concluded `failure` while the scoped verify passed.
#     That is an approximation, so `ci=unknown` says so rather than guessing.
#
# It READS. It writes nothing into the installation, any repository or any cloud
# resource: the only thing it creates is a scratch directory, removed by its own
# EXIT trap.
#
# Usage:      bash scripts/live-checks/check1022.sh --repo <owner/name> [--project <name>] [--repo-dir <path>] [--limit 10] [--since <dur>] [--base <branch>]
#             bash scripts/live-checks/check1022.sh --repo <owner/name> --dry-run
# Needs:      bash, mktemp, python3, fugaro (runs ls, diagnose, logs, doctor),
#             go (the whole-package count); gh is used for the CI row and its
#             absence leaves that row `unknown`. Nothing is installed.
# Where:      the installation --project names (default `fugaro`), read through
#             `fugaro doctor --json` and named on every read beside it
#             (`runs ls`, `diagnose`, `logs`) so all four are one installation;
#             --repo-dir (default `.`) should be a checkout of --repo for the
#             `go test -list` read, and the whole count is `unknown` where it is
#             not. Never belong.
# Costs:      wall clock, and the `go test -list` builds: a minute or two.
# Runs:       by YOU. No agent runs it: its own test (check1022_test.sh) drives
#             it against fakes only.
# Output:     progress on stderr, ONE block on stdout headed CHECK 1022 RESULT,
#             then CHECK 1022 RESULT END (exit N). Exit 0: the window was read.
#             2: it could not measure (no scoped run in the window, an unreadable
#             installation, a tool missing) — the block says which, by name. A
#             `miss=yes` row is the measurement's own answer, not a failure.
#
# Knobs, all read with a default: CHECK1022_PROJECT, CHECK1022_REPO,
# CHECK1022_REPO_DIR, CHECK1022_LIMIT, CHECK1022_SINCE, CHECK1022_BASE,
# CHECK1022_DRY_RUN, CHECK1022_KEEP_SCRATCH.
set -Eeuo pipefail

XTRACE_AT_START=no
case "${-:-}" in *x*) XTRACE_AT_START=yes ;; esac
case "${SHELLOPTS:-}" in *xtrace*) XTRACE_AT_START=yes ;; esac
case "${BASHOPTS:-}" in *xtrace*) XTRACE_AT_START=yes ;; esac
{ set +x; } 2>/dev/null
unset BASH_XTRACEFD 2>/dev/null || true

exec 3>&1 4>&2
PROG=${0##*/}
say() { printf '%s: %s\n' "$PROG" "$*" >&2; }
owner() { printf '%s: %s\n' "$PROG" "$*" >&4; }
die() { say "$*"; exit 2; }

FACTS_FILE=""
fact() { [ -n "$FACTS_FILE" ] || return 0; printf '%s|%s|%s\n' "$1" "$2" "$3" >>"$FACTS_FILE"; }
UNMEASURED=""
unmeasured() { fact "$1" FAIL "$2"; UNMEASURED="${UNMEASURED:+$UNMEASURED }$1"; }
stop() { unmeasured stopped "$1"; owner "stopped: $1"; exit 2; }
on_error() { trap - ERR; say "an internal error ended this check at line ${BASH_LINENO[0]:-?}"; exit 2; }
need() { command -v "$1" >/dev/null 2>&1 || stop "Check 1022 needs '$1' on PATH and it is not there${2:+ ($2)}"; }

SCRATCH=""
SCRATCH_MARKER=".chk1022-mine"
SCRATCH_REMOVED=no
SCRATCH_KEPT=no
FACTS_CAPTURED=""
CLEANUP_RUNNING=no
WHOLE_CACHE=""

scratch_up() {
  SCRATCH=$(mktemp -d "${TMPDIR:-/tmp}/chk1022.XXXXXXXX") || die "Check 1022 cannot make a scratch directory"
  chmod 700 "$SCRATCH"
  : >"$SCRATCH/$SCRATCH_MARKER"
  FACTS_FILE="$SCRATCH/facts"
  : >"$FACTS_FILE"
  say "scratch directory: $SCRATCH (mode 0700, removed at the end)"
}

remove_scratch() {
  case "$SCRATCH" in
  "") return 0 ;;
  / | "${HOME:-}" | "${HOME:-}"/) say "refusing to remove a scratch directory of '$SCRATCH'"; return 0 ;;
  esac
  if [ ! -f "$SCRATCH/$SCRATCH_MARKER" ]; then say "refusing to remove $SCRATCH: it carries no marker from this check"; return 0; fi
  if [ -n "${KEEP_SCRATCH:-}" ]; then SCRATCH_KEPT=yes; say "keeping $SCRATCH (CHECK1022_KEEP_SCRATCH is set)"; return 0; fi
  rm -rf "$SCRATCH" 2>/dev/null || true
  [ -e "$SCRATCH" ] || SCRATCH_REMOVED=yes
}

cleanup() {
  fact restore PASS "this check wrote nothing into the installation, any repository or any cloud resource: the only thing it made is the scratch directory, whose row is below"
  FACTS_CAPTURED=$(cat "$FACTS_FILE" 2>/dev/null || true)
  remove_scratch
}

finish() {
  local status=$?
  trap - EXIT INT TERM HUP ERR
  CLEANUP_RUNNING=yes
  cleanup
  local facts=$FACTS_CAPTURED
  [ -n "$facts" ] || facts="aborted|FAIL|the run stopped before it recorded anything"
  if [ -z "$SCRATCH" ]; then
    facts="${facts}"$'\n'"scratch-removed|PASS|nothing was created: the run stopped before it made a scratch directory"
  elif [ "$SCRATCH_KEPT" = yes ]; then
    facts="${facts}"$'\n'"scratch-removed|PASS|kept on request (CHECK1022_KEEP_SCRATCH is set), at $SCRATCH"
  else
    facts="${facts}"$'\n'"scratch-removed|$([ "$SCRATCH_REMOVED" = yes ] && echo PASS || echo FAIL)|the scratch directory $([ "$SCRATCH_REMOVED" = yes ] && echo "is gone" || echo "is still there, at $SCRATCH")"
  fi
  local key hard=no
  for key in $(printf '%s\n' "$facts" | sed -n 's/^\([^|]*\)|FAIL|.*/\1/p'); do
    case " ${UNMEASURED} " in *" $key "*) ;; *) hard=yes ;; esac
  done
  if [ "$hard" = yes ]; then [ "$status" = 0 ] && status=1
  elif [ -n "$UNMEASURED" ]; then [ "$status" = 0 ] && status=2; fi
  print_block "$facts" "$status"
  exit "$status"
}

# write_reader is the one file that reads every JSON document this check takes —
# the doctor's answer, ls's rows, a diagnose document and gh's run list — so no
# shape is spelled twice and none is read in bash.
write_reader() {
  cat >"$SCRATCH/reader.py" <<'PY'
#!/usr/bin/env python3
"""Check 1022's reader. One reading per subcommand, no credential in any.

doctor  argv: `fugaro doctor --json`'s file. Prints gcp_project= and region=.
runs    argv: `fugaro runs ls --json`'s file. Prints one row per run, newest
        first: `run=<ref>|<status>|<created>|<head>|<base>`.
scoped  argv: a `fugaro diagnose --json` file. Prints the LAST verify carrying a
        scope_filter: found=yes and filter=, tests=, passed=, head=. found=no
        when the run named no scope.
ci      argv: <created> <gh run list --json file>. Prints ci=<conclusion>|
        <createdAt>|<databaseId> for the first (newest) run first created at or
        after <created>, else ci=none; ci=unknown when gh answered nothing.
"""
import json
import sys


def load(path):
    try:
        with open(path) as fh:
            return json.load(fh)
    except Exception:
        return None


def word(v):
    return "-" if v is None else str(v)


def seconds(ts):
    # Both sides are UTC RFC3339; a whole-second cut makes them comparable.
    if not isinstance(ts, str) or len(ts) < 19:
        return ""
    return ts[:19]


def doctor(path):
    doc = load(path) or {}
    p = doc.get("project") if isinstance(doc.get("project"), dict) else {}
    print("gcp_project=" + word(p.get("gcp_project")))
    print("region=" + word(p.get("region")))


def runs(path):
    doc = load(path) or {}
    rows = doc.get("runs") if isinstance(doc.get("runs"), list) else []
    for r in rows:
        if not isinstance(r, dict):
            continue
        print("run=%s|%s|%s|%s|%s" % (word(r.get("run")), word(r.get("status")),
                                      word(r.get("created")), word(r.get("pushed_head")),
                                      word(r.get("base_branch"))))


def scoped(path):
    doc = load(path) or {}
    verifies = doc.get("verify") if isinstance(doc.get("verify"), list) else []
    last = None
    for v in verifies:
        if isinstance(v, dict) and v.get("scope_filter"):
            last = v
    if last is None:
        print("found=no")
        return
    print("found=yes")
    print("filter=" + word(last.get("scope_filter")))
    print("tests=" + word(last.get("tests")))
    print("passed=" + ("yes" if last.get("passed") else "no"))
    print("head=" + word(last.get("head_sha")))


def ci(created, path):
    doc = load(path)
    if not isinstance(doc, list):
        print("ci=unknown")
        return
    when = seconds(created)
    for r in doc:
        if not isinstance(r, dict):
            continue
        if when and seconds(r.get("createdAt")) < when:
            break
        print("ci=%s|%s|%s" % (word(r.get("conclusion")), word(r.get("createdAt")),
                               word(r.get("databaseId"))))
        return
    print("ci=none")


sub = sys.argv[1] if len(sys.argv) > 1 else ""
args = sys.argv[2:]
if sub == "doctor":
    doctor(args[0])
elif sub == "runs":
    runs(args[0])
elif sub == "scoped":
    scoped(args[0])
elif sub == "ci":
    ci(args[0], args[1])
else:
    sys.stderr.write("reader: unknown subcommand %r\n" % sub)
    sys.exit(2)
PY
}
reader() { python3 "$SCRATCH/reader.py" "$@"; }
field_of() { printf '%s\n' "$2" | sed -n "s/^$1=//p" | head -n 1; }

guard_agent() {
  local marker found=""
  for marker in CLAUDECODE CLAUDE_CODE_ENTRYPOINT CLAUDE_CODE_REMOTE CURSOR_AGENT AI_AGENT; do
    if [ -n "${!marker:-}" ]; then found="${found}${found:+, }$marker"; fi
  done
  [ -z "$found" ] ||
    stop "this shell carries $found, so it is a coding agent's session, and no agent runs Check 1022. Run it yourself: bash scripts/live-checks/check1022.sh --repo <owner/name>"
  fact agent PASS "this shell is not a coding agent's session"
}

guard_xtrace() {
  if [ "$XTRACE_AT_START" = yes ]; then
    stop "this shell is tracing (bash -x). Run it without -x: the check prints its own RESULT block, so a trace is not needed to report a failure"
  fi
  fact xtrace PASS "this shell is not tracing, so no trace of this run reaches the block"
}

guard_project() {
  local doc=$SCRATCH/doctor.json
  if ! fugaro doctor --json --project "$NAME" >"$doc" 2>"$SCRATCH/doctor.err"; then
    [ -s "$doc" ] || stop "fugaro doctor --json --project $NAME printed no document: run it yourself and read its answer"
  fi
  local out; out=$(reader doctor "$doc")
  GCP_PROJECT=$(field_of gcp_project "$out")
  REGION=$(field_of region "$out")
  [ -n "$GCP_PROJECT" ] || stop "fugaro doctor --json --project $NAME named no GCP project: run it yourself and read its answer"
  case "${NAME}${GCP_PROJECT}${REGION}" in
  *belong*) stop "the installation '$NAME' names belong: this check is never run there" ;;
  esac
  fact project PASS "installation $NAME, GCP project $GCP_PROJECT${REGION:+, region $REGION} (read from fugaro doctor --json; never belong)"
}

# whole_count PKGS is how many top-level tests `go test -list` names across the
# packages, or `unknown` where the checkout cannot answer. Cached per package list.
whole_count() {
  local pkgs=$1 cached n
  cached=$(printf '%s\n' "$WHOLE_CACHE" | sed -n "s|^$pkgs=||p" | head -n 1)
  if [ -n "$cached" ]; then printf '%s' "$cached"; return; fi
  n=$(trap exit ERR; (cd "$REPO_DIR" && go test -list '.*' $pkgs) 2>/dev/null | grep -c '^Test' ) || n=
  case "$n" in '' | *[!0-9]*) n=unknown ;; esac
  WHOLE_CACHE="${WHOLE_CACHE}${pkgs}=${n}"$'\n'
  printf '%s' "$n"
}

# ci_for CREATED BASE is the newest gh run of BASE created after CREATED, as
# `conclusion|createdAt|databaseId`, or `unknown` where gh cannot answer.
ci_for() {
  local created=$1 base=$2 file row
  [ -n "$GH" ] || { printf 'unknown||'; return; }
  file=$SCRATCH/ci.json
  if ! gh run list --repo "$REPO" --branch "$base" --limit 50 \
    --json conclusion,createdAt,databaseId >"$file" 2>"$SCRATCH/ci.err"; then
    printf 'unknown||'; return
  fi
  row=$(reader ci "$created" "$file"); row=${row#ci=}
  case "$row" in
  unknown | none) printf 'unknown||' ;;
  *) printf '%s' "$row" ;;
  esac
}

# step_run runs one launch's rows. LINE is `run|status|created|head|base`.
step_run() {
  local line=$1 n=$2 key="run$n"
  local ref=${line%%|*}; ref=${ref#run=}
  local rest=${line#*|}
  rest=${rest#*|} # drop the status, which this check does not read
  local created=${rest%%|*}; rest=${rest#*|}
  local head=${rest%%|*}; rest=${rest#*|}
  local base=${rest%%|*}
  local short=${ref##*/}; short=${short: -4}
  [ -n "$base" ] && [ "$base" != "-" ] || base=$BASE

  local doc=$SCRATCH/diag-$n.json got filter tests passed
  if ! fugaro diagnose --json --project "$NAME" "$ref" >"$doc" 2>"$SCRATCH/diag-$n.err"; then
    if [ ! -s "$doc" ]; then
      fact "$key" FAIL "run $short: fugaro diagnose --json $ref printed no document: $(head -n 1 "$SCRATCH/diag-$n.err")"
      UNMEASURED="${UNMEASURED:+$UNMEASURED }$key"
      return
    fi
  fi
  got=$(reader scoped "$doc")
  if [ "$(field_of found "$got")" != yes ]; then
    fact "$key" INFO "run $short: no verify carried a scope_filter, so this launch named no scope"
    return
  fi
  filter=$(field_of filter "$got")
  tests=$(field_of tests "$got")
  passed=$(field_of passed "$got")

  local pkgs=${filter#*-run }
  pkgs=${pkgs#* on }
  [ "$pkgs" != "$filter" ] || pkgs=""
  local whole=unknown
  [ -n "$pkgs" ] && whole=$(whole_count "$pkgs")

  local fallback=unknown
  if fugaro logs --project "$NAME" "$ref" >"$SCRATCH/log-$n.txt" 2>"$SCRATCH/log-$n.err"; then
    if grep -q 'verify scope not used' "$SCRATCH/log-$n.txt"; then fallback=yes; else fallback=no; fi
  fi

  local cirow conclusion="" cirun="" miss=unknown
  cirow=$(ci_for "$created" "$base")
  conclusion=${cirow%%|*}
  cirun=${cirow##*|}
  case "$conclusion" in
  unknown) miss=unknown ;;
  failure) [ "$passed" = yes ] && miss=yes || miss=no ;;
  *) miss=no ;;
  esac

  fact "$key" PASS "run $short head ${head:-?} base $base filter '$filter' tests $tests whole $whole fallback $fallback verify $([ "$passed" = yes ] && echo passed || echo failed) ci ${conclusion:-unknown}${cirun:+ ($cirun)} miss $miss"
}

print_block() {
  local facts=$1 status=$2 key line printed=""
  printf '\nCHECK 1022 RESULT\n' >&3
  for key in "${BLOCK_KEYS[@]}"; do
    line=$(printf '%s\n' "$facts" | grep -m1 "^$key|" || true)
    if [ -n "$line" ]; then
      printf 'FACT %s: %s — %s\n' "$key" "$(printf '%s' "$line" | cut -d'|' -f2)" "$(printf '%s' "$line" | cut -d'|' -f3-)" >&3
    else
      printf 'FACT %s: FAIL — not reached (the run stopped before this step)\n' "$key" >&3
    fi
    printed="$printed$key"$'\n'
  done
  printf '%s\n' "$facts" | while IFS='|' read -r k verdict detail; do
    [ -n "$k" ] || continue
    case $'\n'"$printed" in *$'\n'"$k"$'\n'*) continue ;; esac
    printf 'FACT %s: %s — %s\n' "$k" "$verdict" "$detail" >&3
  done
  printf 'CHECK 1022 RESULT END (exit %s)\n' "$status" >&3
}

on_signal() {
  if [ "$CLEANUP_RUNNING" = yes ]; then owner "cleanup is running, do not press Ctrl-C again"; return 0; fi
  owner "interrupted"; exit 130
}

print_plan() {
  say "dry run: NOTHING below was run and no tool was called. A real run would first refuse a shell started with tracing on, then read:"
  say "  [network] fugaro doctor --json --project $NAME  (the installation's project and region; never belong)"
  say "  [network] fugaro runs ls --json --project $NAME --repo $REPO --since ${SINCE:-0}  (the window's rows, newest first)"
  say "  [network] fugaro diagnose --json --project $NAME <run>  (each row's verify records, for the scope_filter)"
  say "  [network] fugaro logs --project $NAME <run>  (the S2 fallback line, 'verify scope not used')"
  say "  [local]   go test -list '.*' <packages> in $REPO_DIR  (the whole package's count)"
  say "  [network] gh run list --repo $REPO --branch <base> --json …  (the CI row; unknown without gh)"
  say "and then print one FACT per scoped launch: its filter, tests, whole count, fallback, verify and ci. This check writes nothing and creates nothing but its scratch directory."
}

BLOCK_KEYS=(agent xtrace project window scoped-runs restore scratch-removed)

main() {
  need bash; need mktemp; need python3; need fugaro
  scratch_up
  write_reader
  guard_xtrace
  guard_agent
  if [ -n "$DRY_RUN" ]; then
    print_plan
    fact dry-run PASS "the plan above was printed and NOTHING was called"
    return 0
  fi
  guard_project
  REPO_DIR=$(cd "$REPO_DIR" 2>/dev/null && pwd) || stop "--repo-dir $REPO_DIR is not a directory"
  command -v go >/dev/null 2>&1 || stop "go is not on PATH, and this measures the whole package's count with it"
  if command -v gh >/dev/null 2>&1; then
    GH=gh
    fact ci PASS "gh is on PATH; each scoped row's CI reading is taken from its base branch"
  else
    GH=""
    fact ci INFO "gh is not on PATH: every ci row below reads unknown"
  fi
  fact window PASS "repository $REPO, newest $LIMIT runs${SINCE:+ in the window --since $SINCE}, checkout $REPO_DIR"

  local ls=$SCRATCH/ls.json rows
  local -a since=()
  [ -n "$SINCE" ] && since=(--since "$SINCE")
  if ! fugaro runs ls --json --project "$NAME" --repo "$REPO" ${since[@]+"${since[@]}"} >"$ls" 2>"$SCRATCH/ls.err"; then
    stop "fugaro runs ls --json --repo $REPO failed: $(head -n 1 "$SCRATCH/ls.err") — run it yourself and read its answer"
  fi
  rows=$(reader runs "$ls" | head -n "$LIMIT")
  [ -n "$rows" ] || stop "fugaro runs ls named no run of $REPO${SINCE:+ in the window --since $SINCE}: widen it with --since and run the check again"

  local n=0 scoped=0
  while IFS= read -r line; do
    [ -n "$line" ] || continue
    n=$((n + 1))
    step_run "$line" "$n"
    if grep -q "^run$n|PASS|" "$FACTS_FILE" 2>/dev/null; then scoped=$((scoped + 1)); fi
  done <<<"$rows"
  if [ "$scoped" -eq 0 ]; then
    unmeasured scoped-runs "no run of $REPO in the window named a verify scope: launch ten scoped runs (--verify-run with --verify-packages) and run the check again"
  else
    fact scoped-runs PASS "$scoped of the $n newest runs of $REPO named a verify scope"
  fi
}

NAME=${CHECK1022_PROJECT:-fugaro}
REPO=${CHECK1022_REPO:-}
REPO_DIR=${CHECK1022_REPO_DIR:-.}
LIMIT=${CHECK1022_LIMIT:-10}
SINCE=${CHECK1022_SINCE:-}
BASE=${CHECK1022_BASE:-main}
DRY_RUN=${CHECK1022_DRY_RUN:-}
KEEP_SCRATCH=${CHECK1022_KEEP_SCRATCH:-}
GCP_PROJECT=""
REGION=""
GH=""

while [ $# -gt 0 ]; do
  case "$1" in
  --project) [ $# -ge 2 ] || die "--project needs the installation's name"; NAME=$2; shift 2 ;;
  --project=*) NAME=${1#--project=}; shift ;;
  --repo) [ $# -ge 2 ] || die "--repo needs the repository (owner/name)"; REPO=$2; shift 2 ;;
  --repo=*) REPO=${1#--repo=}; shift ;;
  --repo-dir) [ $# -ge 2 ] || die "--repo-dir needs a path"; REPO_DIR=$2; shift 2 ;;
  --repo-dir=*) REPO_DIR=${1#--repo-dir=}; shift ;;
  --limit) [ $# -ge 2 ] || die "--limit needs a count"; LIMIT=$2; shift 2 ;;
  --limit=*) LIMIT=${1#--limit=}; shift ;;
  --since) [ $# -ge 2 ] || die "--since needs a duration (omit it to read every run)"; SINCE=$2; shift 2 ;;
  --since=*) SINCE=${1#--since=}; shift ;;
  --base) [ $# -ge 2 ] || die "--base needs a branch name"; BASE=$2; shift 2 ;;
  --base=*) BASE=${1#--base=}; shift ;;
  --dry-run) DRY_RUN=1; shift ;;
  --help | -h)
    printf 'usage: %s --repo <owner/name> [--project <name>] [--repo-dir <path>] [--limit 10] [--since <dur>] [--base <branch>] [--dry-run]\n' "$PROG" >&2
    printf 'Check 1022: how far a scoped launch narrowed its verify, and whether it missed a failure CI found.\n' >&2
    exit 0 ;;
  *) die "usage: $PROG --repo <owner/name> [--project <name>] [--repo-dir <path>] [--limit 10] [--since <dur>] [--base <branch>] [--dry-run]" ;;
  esac
done
[ -n "$REPO" ] || die "no --repo was given, and this reads one repository's scoped runs (usage: $PROG --repo <owner/name>)"
case "$LIMIT" in '' | *[!0-9]*) die "--limit $LIMIT is not a whole number" ;; esac
[ "$LIMIT" -ge 1 ] || die "--limit $LIMIT names no run to read"

trap finish EXIT
trap on_signal INT TERM HUP
trap on_error ERR
main "$@"
