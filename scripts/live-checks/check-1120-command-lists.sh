#!/usr/bin/env bash
# Check 1120 — a workflow command is a list of lines at fugaro.yaml version 2,
# and version 1 still reads, as ONE script YOU run.
#
# It is T9 of docs/command-lists/implementation-plan.md, run by YOU after the
# release that ships command lists is installed through the real `fugaro update`,
# on a checkout of a repository of that installation. What it measures:
#
#   1. `update`, `doctor` and `validate` name a repository still on fugaro.yaml
#      version 1 with T7's line — `fugaro.yaml is version 1: write version: 2,
#      commands as lists (build: [make])` — and all three say it the same way.
#   2. a version-1 command still runs unchanged: the joined `test` of a
#      version-1 file is the string it always was.
#   3. a version-2 file whose `test` is a three-item list runs EVERY item, not
#      just the first (R1's join).
#   4. a list whose first item sets `set -e` and then fails stops there: the
#      items after it never run.
#   5. a launch of a version-2 repository by a CLI from before the release is
#      refused with the `brew upgrade` line.
#   And T2's project layer rule: a version-2 layer whose profile commands are
#   lists is accepted, and a version-2 layer that writes a string is refused.
#
# Every step but step 5 calls the installed `fugaro` read-only or on its own
# scratch documents, and spends nothing. It runs the command each document's
# `test` resolves to — `fugaro config show --json` reads the joined text the
# loader hands a run, and the check runs exactly that text through `sh`, which is
# the command a run's `fugaro verify test` executes — so a repository whose own
# `test` needs a cloud, a credential or a model is not exercised here: that is
# the owner's own run, left as a step in the register. Step 5 is the exception:
# it ATTEMPTS A LAUNCH with your `--old-cli` binary against a scratch version-2
# repository, which a pre-release binary refuses. A binary that reads version 2
# would launch a real paid run, so the check refuses one that reports the
# installed CLI's version.
#
# What it reads, in this order:
#
#   agent-session  this shell is not a coding agent's session and is not tracing.
#   checkout       the checkout `--checkout` names is a git work tree with a
#                  committed fugaro.yaml, at version 1 or 2.
#   installation   `fugaro doctor --json` in that checkout: the project and
#                  region, held to the never-belong guard, and `fugaro version`.
#   notice         step 1, on a version-1 checkout: update, doctor and validate
#                  each print T7's line.
#   v1-unchanged   step 2: a version-1 `test` runs as its own string.
#   v2-list        step 3: a three-item list runs every item.
#   v2-stop        step 4: a failing first item stops the list there.
#   layer          T2's project layer version rule.
#   old-cli        step 5, with `--old-cli`: a pre-release binary refuses a
#                  version-2 file with the `brew upgrade` line.
#   restore        what this check changed, said rather than assumed.
#
# Usage:      bash scripts/live-checks/check-1120-command-lists.sh \
#               --checkout <a checkout of a repository of the installation> \
#               [--old-cli <a fugaro binary from before the release>] [--dry-run]
#             --dry-run prints the plan and calls NOTHING: no fugaro, no sh, no
#                       scratch directory.
#             --checkout  the checkout whose installation and fugaro.yaml this
#                         check reads; the notice step needs it on version 1.
#             --old-cli   a fugaro binary from BEFORE the command-lists release,
#                         for step 5. Left out, step 5 reads UNVERIFIED.
# Needs:      bash, mktemp, git, python3, sh, fugaro. Its knobs, each read with
#             a default: CHECK1120_CHECKOUT, CHECK1120_OLD_CLI,
#             CHECK1120_DRY_RUN and CHECK1120_KEEP_SCRATCH.
# Where:      the installation and project you name, and NOWHERE else. Run it on
#             an installation you may upgrade, never `belong`.
# Costs:      It launches no run itself, with one exception: step 5 ATTEMPTS A
#             LAUNCH with the `--old-cli` binary, which a pre-release binary
#             refuses before anything is charged. A mis-supplied `--old-cli` —
#             the installed CLI itself, or a build that reads version 2 — WOULD
#             launch a real paid run, so the check refuses one that reports the
#             installed CLI's version. Its one write is the `fugaro update` of
#             step 1 — the one you run anyway, and idempotent — in the checkout
#             you name; every other call is a read.
# Runs:       by YOU. No agent runs any step of it — the check refuses to start
#             in a coding agent's session (CLAUDECODE, CLAUDE_CODE_ENTRYPOINT,
#             CLAUDE_CODE_REMOTE, CURSOR_AGENT, AI_AGENT) — and its own test
#             (scripts/live-checks/check-1120-command-lists_test.sh) drives it
#             against a fake `fugaro` on PATH, with no network, no cloud project
#             and no run at all.
# Cleanup:    the scratch directory is removed from the exit trap, on every way
#             out including a Ctrl-C, and the `restore` row says whether it
#             really went.
# Output:     progress on stderr, ONE block on stdout headed CHECK 1120 RESULT,
#             whose last line is the verdict and the exit status:
#
#               CHECK 1120 RESULT: PASS (exit 0)        every criterion held;
#               CHECK 1120 RESULT: FAIL (exit 1)        a criterion was measured
#                                                       and failed;
#               CHECK 1120 RESULT: INCOMPLETE (exit 2)  the run stopped before it
#                                                       could measure everything;
#               CHECK 1120 RESULT: INCOMPLETE (exit 3)  it ran to the end and at
#                                                       least one row reads
#                                                       UNVERIFIED.
#
#             ONLY an all-PASS block is a PASS. Paste the block into the
#             register with the date and `fugaro version`.
set -Eeuo pipefail

# No xtrace, whatever the shell it was started from had: a trace would print the
# commands of a run this check would launch, into the log an owner pastes back.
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
ABORT=""
CLEANUP_RUNNING=no

# The line T7's three surfaces print for a version-1 file, and the refusal text a
# pre-release binary brings. Both are matched with grep -F, so their spaces,
# commas and backticks are literal.
NOTICE='fugaro.yaml is version 1: write version: 2, commands as lists'
UPGRADE='brew upgrade'

CHECKOUT=""
OLD_CLI=""
DRY_RUN=""
CHECKOUT_VERSION=""
CLI_VERSION=""
INSTALL_NAME=""

stop() {
  ABORT=$1
  say "stopped: $1"
  exit 2
}
die() { say "$*"; exit 2; }

FACTS_FILE=""
fact() { # fact KEY PASS|FAIL|UNVERIFIED "detail"
  [ -n "$FACTS_FILE" ] || return 0
  printf '%s|%s|%s\n' "$1" "$2" "$3" >>"$FACTS_FILE"
}
unverified() { # unverified KEY "detail"
  fact "$1" UNVERIFIED "$2"
}

on_error() {
  trap - ERR
  local line=${BASH_LINENO[0]:-?}
  fact aborted FAIL "an internal error ended the run at line $line of the script; nothing is concluded above"
  owner "stopped: an internal error ended the run (line $line)"
  exit 2
}

need() { command -v "$1" >/dev/null 2>&1 || die "Check 1120 needs '$1' on PATH and it is not there"; }
need_tools() {
  command -v bash >/dev/null 2>&1 || die "Check 1120 needs bash"
  local t
  for t in mktemp git python3 sh fugaro; do need "$t"; done
}

# ------------------------------------------------------------- scratch + traps
SCRATCH=""
SCRATCH_MARKER=".chk1120-mine"
SCRATCH_REMOVED=no
FACTS_CAPTURED=""
KEEP_SCRATCH=${CHECK1120_KEEP_SCRATCH:-}

scratch_up() {
  SCRATCH=$(mktemp -d "${TMPDIR:-/tmp}/chk1120.XXXXXXXX") || die "Check 1120 cannot make a scratch directory"
  chmod 700 "$SCRATCH"
  : >"$SCRATCH/$SCRATCH_MARKER"
  FACTS_FILE="$SCRATCH/facts"
  : >"$FACTS_FILE"
  if (cd "$SCRATCH" && git rev-parse --show-toplevel >/dev/null 2>&1); then
    die "Check 1120 stopped: $SCRATCH is inside a git work tree, so what it writes could be committed by accident — set TMPDIR outside every repository and run again"
  fi
  say "scratch directory: $SCRATCH (mode 0700, removed at the end)"
}

remove_scratch() {
  case "$SCRATCH" in
  "") return 0 ;;
  / | "${HOME:-}" | "${HOME:-}"/)
    say "refusing to remove a scratch directory of '$SCRATCH'"
    return 0
    ;;
  esac
  if [ ! -f "$SCRATCH/$SCRATCH_MARKER" ]; then
    say "refusing to remove $SCRATCH: it carries no marker from this check"
    return 0
  fi
  if [ -n "$KEEP_SCRATCH" ]; then
    say "CHECK1120_KEEP_SCRATCH is set: $SCRATCH is kept"
    return 0
  fi
  rm -rf "$SCRATCH" 2>/dev/null || true
  if [ ! -e "$SCRATCH" ]; then SCRATCH_REMOVED=yes; fi
}

# restore: what this check changed, said rather than assumed. It writes nothing
# of the owner's: the documents it loads and runs are its own scratch copies. Its
# one lasting effect is the `fugaro update` of step 1, which is the update the
# owner runs anyway.
restore() {
  if [ -z "$SCRATCH" ]; then
    RESTORE_NOTE="nothing was created and nothing was changed: the run stopped before it made a scratch directory"
    return 0
  fi
  local where
  if [ "$SCRATCH_REMOVED" = yes ]; then where="is gone"; else where="is kept at $SCRATCH"; fi
  RESTORE_NOTE="nothing of yours was created and nothing of yours was edited: the check loads its own scratch documents and runs them through sh. It ran \`fugaro update\` once against your installation (step 1), the update you run anyway and idempotent, it attempted one launch with your --old-cli binary (step 5) that a pre-release binary refuses before anything is charged, and every other call is a read. The scratch directory $where"
}

cleanup() {
  CLEANUP_RUNNING=yes
  # The facts are read BEFORE the scratch directory holding them is removed.
  FACTS_CAPTURED=$(cat "$FACTS_FILE" 2>/dev/null || true)
  remove_scratch
  restore
}

verdict() { # verdict <facts>
  printf '%s\n' "$1" | awk -F'|' '
    $2 == "FAIL" { f = 1 }
    $2 == "UNVERIFIED" { u = 1 }
    END { if (f) print "FAIL"; else if (u) print "UNVERIFIED"; else print "PASS" }'
}

print_block() { # print_block <facts> <status>
  local facts=$1 status=$2
  printf '\nCHECK 1120 RESULT\n'
  printf '%s\n' "$facts" | while IFS='|' read -r key state detail; do
    [ -n "$key" ] || continue
    printf '  %-14s %-11s %s\n' "$key" "$state" "$detail"
  done
  printf 'CHECK 1120 RESULT: %s (exit %s)\n' "$(verdict "$facts")" "$status"
}

finish() {
  local status=$?
  if [ "$CLEANUP_RUNNING" = no ]; then trap - EXIT ERR; cleanup; fi
  local facts=$FACTS_CAPTURED
  if [ -z "$facts" ]; then facts="aborted|FAIL|the run stopped before it recorded anything"; fi
  if [ -n "$ABORT" ] && ! grep -q '^aborted|' <<<"$facts"; then
    facts="${facts}"$'\n'"aborted|FAIL|$ABORT"
  fi
  if ! grep -q '^restore|' <<<"$facts"; then
    facts="${facts}"$'\n'"restore|PASS|${RESTORE_NOTE:-the restore did not run}"
  fi
  if [ -n "$ABORT" ]; then
    status=2
  elif [ "$status" = 0 ]; then
    case "$(verdict "$facts")" in
    PASS) status=0 ;;
    FAIL) status=1 ;;
    *) status=3 ;;
    esac
  fi
  print_block "$facts" "$status"
  exit "$status"
}
RESTORE_NOTE=""

# -------------------------------------------------------------------- guards
guard_agent() {
  local marker found=""
  for marker in CLAUDECODE CLAUDE_CODE_ENTRYPOINT CLAUDE_CODE_REMOTE CURSOR_AGENT AI_AGENT; do
    if [ -n "$(eval "printf '%s' \"\${$marker:-}\"")" ]; then
      found="${found}${found:+, }$marker"
    fi
  done
  [ -z "$found" ] ||
    stop "this shell carries $found, so it is a coding agent's session, and no agent runs any step of Check 1120: it runs an update against a real installation. Run it yourself: bash scripts/live-checks/check-1120-command-lists.sh --checkout <a checkout>"
  fact agent-session PASS "this shell carries no coding agent's marker, so you are running the check"
}

guard_xtrace() {
  if [ "$XTRACE_AT_START" = yes ]; then
    stop "this shell is tracing (bash -x), and its trace would print every command this check runs. Run it without -x: bash scripts/live-checks/check-1120-command-lists.sh"
  fi
  fact xtrace PASS "this shell is not tracing, so no trace of this run is printed"
}

is_belong() {
  case "$(printf '%s' "$1" | tr '[:upper:]' '[:lower:]')" in
  *belong*) return 0 ;;
  esac
  return 1
}

# --------------------------------------------------------------------- steps
step_checkout() {
  [ -n "$CHECKOUT" ] || die "Check 1120 needs --checkout: a checkout of a repository of the installation. Usage: bash scripts/live-checks/check-1120-command-lists.sh --checkout <a checkout>"
  [ -d "$CHECKOUT" ] || stop "--checkout names $CHECKOUT, and that is not a directory"
  local top
  top=$(git -C "$CHECKOUT" rev-parse --show-toplevel 2>/dev/null || true)
  [ -n "$top" ] || stop "--checkout names $CHECKOUT, and it is not a git work tree: this check reads a repository from it"
  CHECKOUT=$(cd "$top" && pwd)
  [ -f "$CHECKOUT/fugaro.yaml" ] || stop "$CHECKOUT carries no fugaro.yaml, so it is not a repository this check reads"
  CHECKOUT_VERSION=$(version_of "$CHECKOUT/fugaro.yaml")
  [ -n "$CHECKOUT_VERSION" ] || stop "$CHECKOUT/fugaro.yaml carries no readable version: it is not a file this release's loader reads"
  fact checkout PASS "$CHECKOUT is a git work tree whose fugaro.yaml is version $CHECKOUT_VERSION"
}

version_of() { # version_of <file>
  grep -E '^[[:space:]]*version:[[:space:]]*[0-9]+' "$1" | head -n1 | tr -dc '0-9'
}

step_installation() {
  local jf="$SCRATCH/doctor.json" rc=0
  (cd "$CHECKOUT" && fugaro doctor --json) >"$jf" 2>"$SCRATCH/doctor.err" || rc=$?
  [ "$rc" = 0 ] || [ "$rc" = 1 ] || stop "\`fugaro doctor --json\` did not answer in $CHECKOUT: run this check from one of your installation's checkouts"
  local line
  line=$(trap exit ERR; python3 - "$jf" <<'PY'
import json, sys
try:
    doc = json.load(open(sys.argv[1]))
except Exception:
    sys.exit(1)
p = doc.get("project") if isinstance(doc, dict) else None
if not isinstance(p, dict):
    sys.exit(2)
print("%s|%s|%s" % (p.get("name") or "", p.get("gcp_project") or "", p.get("region") or ""))
PY
  ) || stop "\`fugaro doctor --json\` answered with no project in it, so this check cannot scope the reads"
  local name gcp region
  IFS='|' read -r name gcp region <<<"$line"
  [ -n "$name" ] || stop "the installation's project has no name in \`fugaro doctor --json\`"
  if is_belong "$name" || is_belong "$gcp"; then
    stop "the installation this checkout belongs to is '$name' ($gcp), and this check is never run there: it runs an update. Run it on an installation you may upgrade"
  fi
  INSTALL_NAME=$name
  local vf="$SCRATCH/version.txt" vrc=0
  (cd "$CHECKOUT" && fugaro version) >"$vf" 2>/dev/null || vrc=$?
  [ "$vrc" = 0 ] || stop "\`fugaro version\` did not answer in $CHECKOUT"
  CLI_VERSION=$(head -n1 "$vf")
  fact installation PASS "the checkout belongs to project $name ($gcp, $region), and the installed CLI is ${CLI_VERSION:-unknown}"
}

step_notice() {
  if [ "$CHECKOUT_VERSION" != 1 ]; then
    unverified notice "the checkout's fugaro.yaml is version $CHECKOUT_VERSION, so the version-1 notice has nothing to name on it: run this step on a version-1 checkout, or before converting it"
    return 0
  fi
  local missing="" vrc=0 drc=0 urc=0
  (cd "$CHECKOUT" && fugaro validate --offline "$CHECKOUT/fugaro.yaml") >"$SCRATCH/validate.out" 2>&1 || vrc=$?
  grep -qF "$NOTICE" "$SCRATCH/validate.out" || missing="${missing:+$missing, }validate"
  (cd "$CHECKOUT" && fugaro doctor) >"$SCRATCH/doctor.out" 2>&1 || drc=$?
  grep -qF "$NOTICE" "$SCRATCH/doctor.out" || missing="${missing:+$missing, }doctor"
  (cd "$CHECKOUT" && fugaro update) >"$SCRATCH/update.out" 2>&1 || urc=$?
  grep -qF "$NOTICE" "$SCRATCH/update.out" || {
    if [ "$urc" != 0 ]; then
      unverified notice "\`fugaro update\` exited $urc in $CHECKOUT and did not name the version-1 file, so this step is not measured: settle the update and run the check again (validate and doctor said: $([ -n "$missing" ] && printf 'silent for %s' "$missing" || printf 'named it'))"
      return 0
    fi
    missing="${missing:+$missing, }update"
  }
  if [ -n "$missing" ]; then
    fact notice FAIL "the version-1 line did not reach $missing: all of update, doctor and validate must name it (step 1)"
    return 0
  fi
  fact notice PASS "update, doctor and validate each named the version-1 file with T7's line (step 1)"
}

# join_of DIR prints the joined `test` the loader hands a run of the fugaro.yaml
# in DIR: `fugaro config show --json` reads the joined text (F6), which is the
# command a run's `fugaro verify test` executes. Exit 1 is a read this check
# could not make.
join_of() { # join_of <dir>
  local dir=$1 jf="$SCRATCH/show-$2.json" rc=0
  (cd "$dir" && fugaro config show --workflow w --offline --json) >"$jf" 2>"$SCRATCH/show-$2.err" || rc=$?
  [ "$rc" = 0 ] || return 1
  python3 - "$jf" <<'PY'
import json, sys
try:
    doc = json.load(open(sys.argv[1]))
except Exception:
    sys.exit(2)
for v in doc.get("values") or []:
    if isinstance(v, dict) and v.get("path") == "workflows.w.commands.test":
        val = v.get("value")
        print(val if isinstance(val, str) else "")
        sys.exit(0)
sys.exit(3)
PY
}

scratch_repo() { # scratch_repo <dir> <file>
  mkdir -p "$1"
  git -C "$1" init -q 2>/dev/null
  cp "$2" "$1/fugaro.yaml"
}

# The scratch documents are complete enough for the real loader: a version-2 file
# writes every command it has as a list, and both versions carry the git provider
# and the gcp_project the layer below matches on, so `fugaro config show` and
# `fugaro validate --project-layer` read them rather than refusing them.
v1_yaml() {
  cat >"$SCRATCH/v1.yaml" <<'YAML'
version: 1
project: check1120
gcp_project: check1120-live
git:
  provider: github
workflows:
  w:
    commands:
      build: echo BUILD
      test: echo V1
YAML
}

v2_list_yaml() {
  cat >"$SCRATCH/v2-list.yaml" <<'YAML'
version: 2
project: check1120
gcp_project: check1120-live
git:
  provider: github
workflows:
  w:
    commands:
      build: [echo BUILD]
      test:
        - echo ONE
        - echo TWO
        - true
YAML
}

v2_stop_yaml() {
  cat >"$SCRATCH/v2-stop.yaml" <<'YAML'
version: 2
project: check1120
gcp_project: check1120-live
git:
  provider: github
workflows:
  w:
    commands:
      build: [echo BUILD]
      test:
        - set -e; false
        - echo THREE
YAML
}

run_joined() { # run_joined <dir> <outfile> -> exit of the joined command
  local joined rc=0
  joined=$(trap exit ERR; join_of "$1" "$2") || return 90
  [ -n "$joined" ] || return 91
  sh -c "$joined" >"$3" 2>&1 || rc=$?
  return "$rc"
}

step_v1_unchanged() {
  v1_yaml
  scratch_repo "$SCRATCH/v1" "$SCRATCH/v1.yaml"
  local rc=0
  run_joined "$SCRATCH/v1" v1 "$SCRATCH/v1.out" || rc=$?
  if [ "$rc" = 90 ] || [ "$rc" = 91 ]; then
    unverified v1-unchanged "the loader's joined \`test\` could not be read from a version-1 file (fugaro config show did not answer)"
    return 0
  fi
  if [ "$rc" != 0 ]; then
    fact v1-unchanged FAIL "a version-1 \`test\` did not run as its own string: the command exited $rc (step 2)"
    return 0
  fi
  grep -qF V1 "$SCRATCH/v1.out" || {
    fact v1-unchanged FAIL "a version-1 \`test\` ran but did not print its own text (step 2)"
    return 0
  }
  fact v1-unchanged PASS "a version-1 \`test\` still runs as its own string, unchanged (step 2)"
}

step_v2_list() {
  v2_list_yaml
  scratch_repo "$SCRATCH/v2-list" "$SCRATCH/v2-list.yaml"
  local rc=0
  run_joined "$SCRATCH/v2-list" v2-list "$SCRATCH/v2-list.out" || rc=$?
  if [ "$rc" = 90 ] || [ "$rc" = 91 ]; then
    unverified v2-list "the loader's joined \`test\` could not be read from a version-2 file (fugaro config show did not answer)"
    return 0
  fi
  if [ "$rc" != 0 ]; then
    fact v2-list FAIL "a three-item \`test\` list did not pass: the joined command exited $rc (step 3)"
    return 0
  fi
  if ! grep -qF ONE "$SCRATCH/v2-list.out" || ! grep -qF TWO "$SCRATCH/v2-list.out"; then
    fact v2-list FAIL "a three-item \`test\` list ran only part of it: the join did not run every item (step 3)"
    return 0
  fi
  fact v2-list PASS "a three-item \`test\` list ran every item and passed (step 3)"
}

step_v2_stop() {
  v2_stop_yaml
  scratch_repo "$SCRATCH/v2-stop" "$SCRATCH/v2-stop.yaml"
  local rc=0
  run_joined "$SCRATCH/v2-stop" v2-stop "$SCRATCH/v2-stop.out" || rc=$?
  if [ "$rc" = 90 ] || [ "$rc" = 91 ]; then
    unverified v2-stop "the loader's joined \`test\` could not be read from a version-2 file (fugaro config show did not answer)"
    return 0
  fi
  if [ "$rc" = 0 ]; then
    fact v2-stop FAIL "a list whose first item fails did not stop there: the joined command exited 0 (step 4)"
    return 0
  fi
  if grep -qF THREE "$SCRATCH/v2-stop.out"; then
    fact v2-stop FAIL "a list whose first item fails ran the items after it: 'THREE' was printed (step 4)"
    return 0
  fi
  fact v2-stop PASS "a list whose first item fails stops there: the items after it never ran (step 4)"
}

layer_v2_yaml() {
  cat >"$SCRATCH/layer-v2.yaml" <<'YAML'
version: 2
project: check1120
gcp_project: check1120-live
templates:
  default:
    commands:
      test:
        - echo LAYER
YAML
}

layer_v2_bad_yaml() {
  cat >"$SCRATCH/layer-v2-bad.yaml" <<'YAML'
version: 2
project: check1120
gcp_project: check1120-live
templates:
  default:
    commands:
      test: echo LAYER
YAML
}

step_layer() {
  layer_v2_yaml
  layer_v2_bad_yaml
  local grc=0 brc=0
  (cd "$CHECKOUT" && fugaro validate --offline --project-layer "$SCRATCH/layer-v2.yaml" "$SCRATCH/v1.yaml") >"$SCRATCH/layer-good.out" 2>&1 || grc=$?
  (cd "$CHECKOUT" && fugaro validate --offline --project-layer "$SCRATCH/layer-v2-bad.yaml" "$SCRATCH/v1.yaml") >"$SCRATCH/layer-bad.out" 2>&1 || brc=$?
  if [ "$grc" != 0 ]; then
    fact layer FAIL "a version-2 project layer whose template commands are lists was refused: fugaro validate exited $grc (T2)"
    return 0
  fi
  if [ "$brc" = 0 ]; then
    fact layer FAIL "a version-2 project layer that writes a string was accepted: fugaro validate exited 0 (T2)"
    return 0
  fi
  grep -qF 'must be a list of lines' "$SCRATCH/layer-bad.out" || {
    fact layer FAIL "the refusal of a version-2 layer's string did not name the list form (T2)"
    return 0
  }
  fact layer PASS "a version-2 project layer of lists is accepted, and one writing a string is refused with the list form (T2)"
}

step_old_cli() {
  if [ -z "$OLD_CLI" ]; then
    unverified old-cli "no --old-cli was given: pass a fugaro binary from before the command-lists release to measure step 5"
    return 0
  fi
  [ -x "$OLD_CLI" ] || stop "--old-cli names $OLD_CLI, and that is not an executable"
  # This step ATTEMPTS A LAUNCH, so the binary must really be from before the
  # release: one that reads version 2 (this installation's own CLI, most likely
  # by a mistyped --old-cli) would accept the file and launch a real paid run.
  # Its own `version` is the one cheap way to tell them apart, and a binary that
  # does not answer is not one this check will launch with.
  local ovf="$SCRATCH/old-version.txt" orc=0
  "$OLD_CLI" version >"$ovf" 2>/dev/null || orc=$?
  [ "$orc" = 0 ] && [ -s "$ovf" ] ||
    stop "--old-cli names $OLD_CLI, and it did not answer \`version\`, so this check cannot tell it from the installed CLI and will not attempt a launch with it: pass a fugaro binary from before the release"
  local oversion
  oversion=$(head -n1 "$ovf")
  if [ -n "$CLI_VERSION" ] && [ "$oversion" = "$CLI_VERSION" ]; then
    stop "--old-cli names $OLD_CLI, and it reports the installed CLI's own version ($oversion): it reads version 2 and would launch a real paid run. Pass a binary from before the release"
  fi
  v2_list_yaml
  scratch_repo "$SCRATCH/v2-old" "$SCRATCH/v2-list.yaml"
  git -C "$SCRATCH/v2-old" remote add origin "git@github.com:acme/check1120.git" 2>/dev/null || true
  printf '# Task: check 1120\n\nlaunch probe\n' >"$SCRATCH/task.md"
  local rc=0
  (cd "$SCRATCH/v2-old" && "$OLD_CLI" run --task-file "$SCRATCH/task.md" --json) >"$SCRATCH/old.out" 2>&1 || rc=$?
  if [ "$rc" = 0 ]; then
    fact old-cli FAIL "a CLI from before the release launched a version-2 repository instead of refusing it (step 5)"
    return 0
  fi
  grep -qF "$UPGRADE" "$SCRATCH/old.out" || {
    fact old-cli FAIL "a pre-release CLI refused the version-2 repository without the \`brew upgrade\` line (step 5)"
    return 0
  }
  fact old-cli PASS "a CLI from before the release refused the version-2 repository with the \`brew upgrade\` line (step 5)"
}

# --------------------------------------------------------------------- dry run
print_plan() {
  cat <<'PLAN'
Check 1120 — workflow commands as lists at fugaro.yaml version 2. This would:
  1. run `fugaro doctor --json` and `fugaro version` in --checkout (reads);
  2. on a version-1 checkout, run update, doctor and validate and check each
     prints T7's line: `fugaro.yaml is version 1: write version: 2, commands as
     lists` (step 1);
  3. build a scratch version-1 checkout, read its joined `test` with
     `fugaro config show --json`, and run it through `sh` (step 2);
  4. build a scratch version-2 checkout whose `test` is a three-item list, and
     run its joined command (step 3);
  5. build a scratch version-2 checkout whose first item sets `set -e` and
     fails, and run its joined command (step 4);
  6. validate a version-2 project layer of lists, and a version-2 layer writing
     a string, in --checkout (T2);
  7. with --old-cli, run that binary against a scratch version-2 checkout and
     check it refuses with the `brew upgrade` line (step 5).
It launches no run but one: step 7 ATTEMPTS A LAUNCH with your --old-cli binary
against a scratch version-2 repository, which a pre-release binary refuses
before anything is charged. A binary that reads version 2 — the installed CLI
itself, most likely by a mistyped --old-cli — WOULD launch a real paid run, so
the check refuses one that reports the installed CLI's version. Its one write is
the `fugaro update` of step 1, in --checkout, the update you run anyway.
Nothing of yours is edited.
PLAN
}

# ------------------------------------------------------------------ arguments
usage() {
  sed -n '2,/^set -Eeuo/p' "${BASH_SOURCE[0]}" | sed '$d' | sed 's/^# \{0,1\}//'
}

parse_args() {
  CHECKOUT=${CHECK1120_CHECKOUT:-}
  OLD_CLI=${CHECK1120_OLD_CLI:-}
  DRY_RUN=${CHECK1120_DRY_RUN:-}
  while [ $# -gt 0 ]; do
    case "$1" in
    --checkout)
      [ $# -ge 2 ] || die "--checkout needs a path"
      CHECKOUT=$2
      shift 2
      ;;
    --old-cli)
      [ $# -ge 2 ] || die "--old-cli needs a path"
      OLD_CLI=$2
      shift 2
      ;;
    --dry-run)
      DRY_RUN=1
      shift
      ;;
    -h | --help)
      usage
      exit 0
      ;;
    *)
      die "unknown argument: $1 (see --help)"
      ;;
    esac
  done
}

# ---------------------------------------------------------------------- main
main() {
  parse_args "$@"
  if [ -n "$DRY_RUN" ]; then
    print_plan
    exit 0
  fi
  trap finish EXIT
  need_tools
  trap on_error ERR
  scratch_up
  guard_agent
  guard_xtrace
  step_checkout
  step_installation
  step_notice
  step_v1_unchanged
  step_v2_list
  step_v2_stop
  step_layer
  step_old_cli
}

main "$@"
