#!/usr/bin/env bash
# Check 980 — the job model's migration on a live installation: `fugaro update`
# from the release behind converges, a run launched before it finishes, and the
# runs launched after it land on a profile job.
#
# Plan task CK of docs/job-model/implementation-plan.md writes this check with
# Check 981. What it settles, read from the outside and nowhere else:
#
#   * **the update converges** — the one documented upgrade step of the job
#     model (this file's own CLAUDE.md rule: `fugaro update` is the whole of it,
#     and it is safe while runs are in flight). It is read the way Check 380 and
#     Check 821 read it: the real `fugaro update`, stdin on /dev/null, streams
#     captured, under a deadline, and then the plan that follows a converge must
#     plan no change at all;
#   * **a run launched before the update finishes** (docs/design/
#     update-in-flight.md): a run is started before the installation is
#     converged and followed to its terminal status afterwards. A run whose
#     record is gone, or is not what it was, is the finding this row exists for;
#   * **new runs land on `fugaro-p-<profile>-<entry>`** (spec item 2, C-JOBNAME):
#     a second throwaway run is launched AFTER the converge, and the job its own
#     execution ran on is read back out of its record. That job has to be a
#     profile job of the new model — `fugaro-p-<profile>-<entry>`, the name
#     gcp.ProfileJobName derives — and not a per-repository job of the release
#     behind (`fugaro-<slug>-<workflow>-<hex>`), which is what a run of an
#     installation that did not migrate still lands on. The name is COMPUTED and
#     never parsed back anywhere in the product, which is why this row holds the
#     shape and the stem and prints the name whole rather than taking it apart;
#   * **nothing is asked** (D3090, docs/no-prompt-policy T7): every line the
#     update printed is read for the shapes a question leaves behind. One is a
#     finding.
#
# What it measures, row by row:
#
#   * premise: you are in a Fugaro checkout whose `fugaro.yaml` is valid, and
#     the installation in force is the one this check is about (never the
#     owner's own `belong` installation, on any spelling);
#   * before: the run launched BEFORE the converge, and its own execution's job.
#     This row is the control the `jobs` row below is read against: on an
#     installation at the release behind it lands on the per-repository job, and
#     on one that already migrated it lands on a profile job — either way the
#     name is recorded before the update touches anything;
#   * update: the real `fugaro update --project <name>`, stdin on /dev/null,
#     streams captured, under a deadline (TERM, then KILL). Exit 0 is a
#     converge. Exit 1 is a refusal OR a step left for you: they are told apart
#     by the CLI's own sentence ("N step(s) left for you") — a hand-off is
#     UNVERIFIED and names what is left, and a refusal without it is FAIL;
#   * asked: every line the update printed, read for the shapes a question
#     leaves behind ([y/N] in any casing, (y/n), (yes/no), a `to confirm:` left
#     open, an enter-prompt, a question left waiting on a blank). One is FAIL;
#   * converged: `fugaro update --project <name> --plan-only --json` right after
#     the converge. Every count must be zero: an installation that has just been
#     converged has nothing left to plan. A plan that is not empty is FAIL, and
#     one that only imports is UNVERIFIED;
#   * inflight: the run launched before the update, followed with
#     `fugaro runs ls --json` until its record is terminal. It has to still be
#     there, its status has to be one a run reaches, and its branch, pull
#     request, outcome and execution have to be readable. A run that was already
#     terminal before the update started is UNVERIFIED: nothing was in flight
#     across it, so the row is no answer;
#   * after: the run launched AFTER the converge (the `jobs` row's own run),
#     followed to its terminal status, so that its execution — the job the
#     launch placed it on — is a fact read from a run that really started;
#   * jobs: the job the post-update run's execution names, held to the profile
#     job's form. It is read from the run record's own `execution`
#     (`projects/<p>/locations/<l>/jobs/<JOB>/executions/<name>`, runstore's
#     Summary.Execution) and compared with the pre-update run's job, which the
#     `before` row recorded. FAIL when the post-update run landed on a
#     per-repository job of the release behind, or on no job at all; PASS when
#     it landed on a `fugaro-p-<profile>-<entry>` one. What it does NOT check is
#     that the (profile, entry) is the pair the published policy maps this
#     repository and workflow to — that is the service's own reading of the
#     claim set (RS1, Check 981's fifth claim), and this row says so rather than
#     implying it;
#   * restore: the scratch directory, removed from the exit trap. What this
#     check created is said rather than assumed: the two runs' branches and pull
#     requests stay on the repository (this check holds no credential and cannot
#     remove them), and the update wrote the installation's own config and cloud
#     state, because that is what an update is.
#
# What it creates: TWO throwaway runs of the checkout (**billable**: their model
# calls are real and the installation's own budget governs them), with the
# branches and pull requests they open, which stay on the repository — settle
# them yourself, this check cannot. And it converges the installation, which is
# a real `fugaro update`. It writes nothing else: no cloud resource of its own,
# no record, no object and no node.
#
# Usage:      bash scripts/check-980.sh
#             bash scripts/check-980.sh --project <name> --repo <checkout>
#             bash scripts/check-980.sh --dry-run
#             bash scripts/check-980.sh --help
# Needs:      bash, mktemp, python3 (every `--json` document is read with it) and
#             fugaro (the installed release: the update this check runs and the
#             runs it launches are the ones you have). No gcloud and no curl:
#             every reading here is the CLI's own.
# Where:      your own machine, from the checkout of the installation you are
#             upgrading. The owner's own `belong` installation — and the
#             `edge-devel-dimi` and `edgeappinc` spellings of it — is refused by
#             NAME, on the `--project` you pass and on the name the checkout
#             answers, before a single run is launched: this is a sandbox check.
#             A coding agent's session is refused too: every command here is one
#             you could type yourself.
# Costs:      wall clock and the two runs' model calls (**billable**): the
#             converge itself (Terraform's applies, the images it rebuilds) and
#             two ordinary runs of the installation's agent.
# Runs:       by YOU. No agent runs any step of it.
# Cleanup:    the scratch directory, removed from the exit trap even on a failed
#             assertion or a Ctrl-C. The two runs' branches and pull requests are
#             NOT removed: this check holds no credential of its own.
# Output:     progress on stderr, ONE block on stdout headed CHECK 980 RESULT.
#             Exit 0: every criterion that was measured held. 1: a measured
#             criterion did not hold. 2: the check stopped before it could
#             measure everything (a guard, a missing tool, a premise that does
#             not hold) — the block says which, by name. 3: at least one row
#             reads UNVERIFIED. ONLY an all-PASS block is a PASS.
#
# A NOTE ON WHAT IS NEVER PRINTED: no token, no key, no credential value and no
# authorization header. Every fact below is a NAME — an installation's, a
# project's, a run's, a job's, a status — and every line the CLI prints and this
# check reads is reduced to one bounded line before it is printed. This check
# holds no credential at all.
#
# Knobs, all read with a default so an unset shell runs it as written:
# CHECK980_REPO (or --repo), CHECK980_PROJECT (or --project: the installation's
# name, read from the checkout's own doctor answer when unset),
# CHECK980_DEADLINE (or --deadline: how long `fugaro update` may take, in
# seconds; 1800), CHECK980_START_SECONDS (or --start-wait: how long a launched
# run may take to appear `running`, in seconds; 900), CHECK980_WAIT_SECONDS (or
# --wait: how long it may then take to reach its terminal status, in seconds;
# 3600), CHECK980_POLL_SECONDS (20), CHECK980_NO_RUN (or --no-run: launch no run
# at all — the update, asked and converged rows are still measured, and the
# before, inflight, after and jobs rows read UNVERIFIED), CHECK980_RUN_TITLE,
# CHECK980_KEEP_SCRATCH and CHECK980_DRY_RUN.
set -euo pipefail

PROG=${0##*/}
say() { printf '%s: %s\n' "$PROG" "$*" >&2; }

# No xtrace, whatever the shell it was started from had: this check prints its
# own RESULT block, and a trace of a run that converges an installation and
# launches runs would copy those runs' own output to the terminal.
XTRACE_AT_START=no
case "${-:-}" in *x*) XTRACE_AT_START=yes ;; esac
{ set +x; } 2>/dev/null

FACTS=""
SCRATCH=""
SCRATCH_REMOVED=no
REACHED_END=no
ABORT=""

stop() {
  printf '%s: stopped: %s\n' "$PROG" "$1" >&2
  ABORT=$1
  exit 2
}

fact() { # fact KEY PASS|FAIL|UNVERIFIED "detail"
  [ -n "$FACTS" ] || return 0
  printf '%s|%s|%s\n' "$1" "$2" "$3" >>"$FACTS"
}

one_line() { printf '%s' "$1" | tr '\n\r\t' '   ' | tr -s ' ' | sed 's/^ *//; s/ *$//' | cut -c1-500; }

need() {
  command -v "$1" >/dev/null 2>&1 || stop "$1 is not on PATH, and this check is built on it"
}

# field FILE KEY prints the value of one `key=value` line, the empty string when
# the key is absent.
field() { # field <file> <key>
  sed -n "s/^$2=//p" "$1" 2>/dev/null | head -n 1
}

# last_line FILE: the last non-blank line of a file, bounded, for a row a reader
# has to be able to scan. The CLI's own account of how a command ended is the
# last thing it printed.
last_line() {
  if [ -f "$1" ]; then
    grep -v '^[[:space:]]*$' "$1" 2>/dev/null | tail -n 1 | cut -c1-300 || true
  fi
}

# left_for_you FILE...: the CLI's own sentence that a converge stopped with steps
# only you can run — "N step(s) left for you" — or the empty string. It is what
# tells a refusal from a hand-off on exit 1 (internal/cli/init_stages.go), and
# Check 380 and Check 821 read the same line for the same reason.
left_for_you() {
  grep -h -o -E '[0-9]+ step\(s\) left for you' "$@" 2>/dev/null | tail -1
}

# job_of EXECUTION: the job name out of a run record's own `execution`, which is
# the canonical `projects/<project>/locations/<location>/jobs/<JOB>/executions/
# <name>` (runstore.Summary.Execution). It is read by its position between the
# two fixed segments and never parsed as a job name: a job name is computed and
# names nothing back (internal/backend/gcp's derive has no parser, on purpose),
# so this row holds the SHAPE of the name it read and never rebuilds one.
job_of() { # job_of <execution>
  printf '%s' "$1" | sed -n 's#^projects/[^/]*/locations/[^/]*/jobs/\([^/]*\)/executions/[^/]*$#\1#p'
}

# jobs_stem_of SLUGS: whether a job name is one of the installation's own
# per-repository jobs — `fugaro-<slug>-<workflow>-<hex>` for a repository whose
# slug is in SLUGS. A job name wearing a repository's own slug is the release
# behind's placement, and it is what the `jobs` row must NOT read on a run
# launched after the converge.
names_a_repository_job() { # names_a_repository_job <job> <slug>...
  local job=$1 slug
  shift
  for slug in "$@"; do
    [ -n "$slug" ] || continue
    case "$job" in
    "fugaro-$slug-"*) return 0 ;;
    esac
  done
  return 1
}

guard_agent() {
  local marker found=""
  for marker in CLAUDECODE CLAUDE_CODE_ENTRYPOINT CLAUDE_CODE_REMOTE CURSOR_AGENT AI_AGENT; do
    if [ -n "$(eval "printf '%s' \"\${$marker:-}\"")" ]; then
      found="${found}${found:+, }$marker"
    fi
  done
  [ -z "$found" ] ||
    stop "this shell carries $found, so it is a coding agent's session, and no agent runs any step of Check 980: it converges a real installation and launches real runs. Run it yourself: bash scripts/check-980.sh"
}

guard_xtrace() {
  if [ "$XTRACE_AT_START" = yes ]; then
    stop "this shell is tracing (bash -x), and its trace would print the arguments of every command this check runs. Run it without -x: bash scripts/check-980.sh"
  fi
}

# guard_installation NAME WHERE: the owner's own installation is refused by name,
# on every spelling the register knows — `belong` and the two private ones — and
# it is refused before a single call. Check 980 converges an installation and
# launches two runs of it, and none of that is ever the owner's own.
guard_installation() { # guard_installation <name> <where the name came from>
  local name=$1 where=$2
  case "$name" in
  *belong* | *edge-devel-dimi* | *edgeappinc*)
    stop "${where} names the owner's own installation ('$name'), and Check 980 is a sandbox check: it converges an installation and launches two runs on it. Name the sandbox installation with --project, or run it from that installation's checkout"
    ;;
  esac
}

usage() {
  cat <<'USAGE'
Check 980 — the job model's migration on a live installation: `fugaro update`
from the release behind converges, a run launched before it finishes, and the
runs launched after it land on `fugaro-p-<profile>-<entry>`. Run by YOU, from
the checkout of that installation.

Usage:
  bash scripts/check-980.sh [--project <name>] [--repo <checkout>] [--deadline <seconds>]
  bash scripts/check-980.sh --help

It launches one throwaway run of the checkout (billable model calls), waits until
its record reads `running`, converges the installation with the real
`fugaro update` (stdin on /dev/null, under a deadline), launches a SECOND
throwaway run afterwards, and reads back what the update wrote and which job each
run's execution ran on:

  PASS (exit 0)        every criterion passed
  FAIL (exit 1)        a criterion was measured and failed
  INCOMPLETE (exit 2)  the run stopped before it could measure everything
  INCOMPLETE (exit 3)  at least one row reads UNVERIFIED

It asks you nothing and waits on no input: every flag has a default, and the
installation it converges is the one the checkout names.

  --project <name>      the installation's name (default: the one the checkout's
                        own `fugaro doctor --json` answers). The owner's own
                        installation is refused by name.
  --repo <checkout>     the checkout to run in (default: the working directory)
  --deadline <seconds>  how long `fugaro update` may take (default: 1800)
  --start-wait <secs>   how long a launched run may take to appear `running`
                        (default: 900)
  --wait <seconds>      how long it may then take to reach its terminal status
                        (default: 3600)
  --no-run              launch no run: the update, asked and converged rows are
                        still measured, and the before, inflight, after and jobs
                        rows read UNVERIFIED
  --dry-run             print the plan and call nothing
USAGE
}

REPO=${CHECK980_REPO:-$PWD}
NAME=${CHECK980_PROJECT:-}
DRY_RUN=no
NO_RUN=no
DEADLINE=${CHECK980_DEADLINE:-1800}
START_SECONDS=${CHECK980_START_SECONDS:-900}
WAIT_SECONDS=${CHECK980_WAIT_SECONDS:-3600}
POLL_SECONDS=${CHECK980_POLL_SECONDS:-20}
TITLE=${CHECK980_RUN_TITLE:-"Check 980: a run across the update"}
KEEP_SCRATCH=${CHECK980_KEEP_SCRATCH:-}
if [ "${CHECK980_DRY_RUN:-}" = "1" ]; then DRY_RUN=yes; fi
if [ "${CHECK980_NO_RUN:-}" = "1" ]; then NO_RUN=yes; fi

while [ $# -gt 0 ]; do
  case "$1" in
  --help | -h)
    usage
    exit 0
    ;;
  --project)
    [ $# -ge 2 ] || stop "--project needs the installation's name"
    NAME=$2
    shift 2
    ;;
  --repo)
    [ $# -ge 2 ] || stop "--repo needs the path of a checkout"
    REPO=$2
    shift 2
    ;;
  --deadline)
    [ $# -ge 2 ] || stop "--deadline needs a number of seconds"
    DEADLINE=$2
    shift 2
    ;;
  --start-wait)
    [ $# -ge 2 ] || stop "--start-wait needs a number of seconds"
    START_SECONDS=$2
    shift 2
    ;;
  --wait)
    [ $# -ge 2 ] || stop "--wait needs a number of seconds"
    WAIT_SECONDS=$2
    shift 2
    ;;
  --no-run)
    NO_RUN=yes
    shift
    ;;
  --dry-run)
    DRY_RUN=yes
    shift
    ;;
  -*)
    stop "unknown argument $1 (usage: check-980.sh [--project <name>] [--repo <checkout>] [--deadline <seconds>], --help, or --dry-run)"
    ;;
  *)
    stop "unexpected argument $1: this check takes no positional argument — the installation is the one the checkout names, and --project names it when it does not"
    ;;
  esac
done

dry_run_plan() {
  cat <<PLAN
Check 980 plan (nothing is called: no fugaro at all)

  checkout: ${REPO}
  project:  ${NAME:-<read from the doctor answer of the checkout>}
  runs:     $(if [ "$NO_RUN" = yes ]; then printf 'no run at all'; else printf 'two throwaway runs of the checkout, one before the update and one after it'; fi)
  deadline: ${DEADLINE}s for the update, ${START_SECONDS}s for a launched run to
            appear running, ${WAIT_SECONDS}s for it to finish

What it would do, in order:

  premise      fugaro doctor --json   (run from ${REPO})
               -> the local config in force must name the installation this check is about (never the
               owner's own belong installation), ${REPO}/fugaro.yaml must be valid, and the run history
               (fugaro runs ls --json) must be readable. A premise that does not hold STOPS it (exit 2).
  before       fugaro run --repo ${REPO} --project <name> --title ${TITLE} --task-file <scratch task> --json
               -> ONE throwaway run, in flight before the installation is converged, whose record is
               followed until it reads running. The task asks for a report and changes no file.
  update       fugaro update --project <name>   (stdin /dev/null, streams captured, deadline ${DEADLINE}s, TERM then KILL)
               -> exit 0 is a converge; exit 1 with "N step(s) left for you" is a hand-off
               (UNVERIFIED, and the steps are named); anything else is a finding.
  asked        every line the update printed, read for the shapes a question leaves behind
               -> [y/N] in any casing, (y/n), (yes/no), a 'to confirm:' left open, an enter-prompt, a
               question left waiting on a blank. One is a finding.
  converged    fugaro update --project <name> --plan-only --json
               -> the plan after a converge must plan no change at all: every count zero, an import
               alone UNVERIFIED.
  inflight     fugaro runs ls --json --project <name> --limit 200   (polled until that run is terminal)
               -> the run launched BEFORE the update finished with its record whole: status, branch,
               pull request, outcome and execution readable.
  after        fugaro run ... (a second throwaway run, launched AFTER the converge), followed the same way
               -> the run whose execution the jobs row reads: a run that really started on the
               installation this update left behind.
  jobs         the <JOB> of the post-update run's execution (projects/<p>/locations/<l>/jobs/<JOB>/...)
               -> it must be a profile job of the new model, fugaro-p-<profile>-<entry>, and not a
               per-repository job of the release behind (fugaro-<slug>-<workflow>-<hex>). The
               pre-update run's own job is printed beside it, as the control.
  restore      the check's own scratch directory is removed. The two runs' branches and pull requests
               are NOT removed; the update's own writes to the installation stay, because that is an
               update.

Costs: the two runs' model calls (billable, the installation's budget governs) and about an hour of
wall clock. Cleanup: the check's scratch directory only.
PLAN
}

guard_xtrace
guard_agent

if [ "$DRY_RUN" = yes ]; then
  dry_run_plan
  exit 0
fi

need bash
need mktemp
need python3
need fugaro

# guard_seconds NAME VALUE: the flags that bound a wait are numbers, and a
# mistyped one must stop the check rather than reach `sleep` or `[`.
guard_seconds() { # guard_seconds <flag> <value>
  case "$2" in
  '' | *[!0-9]*) stop "$1 needs a number of seconds and was given '$2'" ;;
  esac
  [ "$2" -gt 0 ] || stop "$1 needs a number of seconds greater than zero and was given '$2'"
}
guard_seconds --deadline "$DEADLINE"
guard_seconds --start-wait "$START_SECONDS"
guard_seconds --wait "$WAIT_SECONDS"
guard_seconds CHECK980_POLL_SECONDS "$POLL_SECONDS"

[ -d "$REPO" ] || stop "--repo ${REPO} is not a directory: this check runs the update and launches the runs from a checkout"
[ -f "$REPO/fugaro.yaml" ] || stop "${REPO} holds no fugaro.yaml, so it is not a Fugaro checkout: run this check from the checkout of the installation you are upgrading (--repo names another)"

# The name you typed is held to the rule before anything is read: a check that
# would refuse it two steps later has already launched a run.
[ -z "$NAME" ] || guard_installation "$NAME" "--project"

SCRATCH=$(mktemp -d "${TMPDIR:-/tmp}/chk980.XXXXXXXX") || stop "cannot make a scratch directory"
chmod 700 "$SCRATCH"
FACTS="$SCRATCH/facts"
: >"$FACTS"
MARKER="$SCRATCH/.chk980-mine"
: >"$MARKER"

cleanup() {
  [ -n "$SCRATCH" ] || return 0
  [ -f "$MARKER" ] || { say "refusing to remove $SCRATCH: it carries no marker from this check"; return 0; }
  if [ -n "$KEEP_SCRATCH" ]; then
    SCRATCH_REMOVED=kept
    say "keeping $SCRATCH (CHECK980_KEEP_SCRATCH is set)"
    return 0
  fi
  rm -rf "$SCRATCH" 2>/dev/null || true
  [ -e "$SCRATCH" ] || SCRATCH_REMOVED=yes
}

verdict() { # verdict <facts>
  if printf '%s\n' "$1" | grep -q '^aborted|'; then
    printf 'INCOMPLETE'
  elif printf '%s\n' "$1" | grep -q '|FAIL|'; then
    printf 'FAIL'
  elif printf '%s\n' "$1" | grep -q '|UNVERIFIED|'; then
    printf 'INCOMPLETE'
  else
    printf 'PASS'
  fi
}

print_block() { # print_block <facts> <status>
  local facts=$1 status=$2
  printf '\nCHECK 980 RESULT\n'
  printf '%s\n' "$facts" | while IFS='|' read -r key state detail; do
    [ -n "$key" ] || continue
    printf '  %-11s %-11s %s\n' "$key" "$state" "$detail"
  done
  printf 'CHECK 980 RESULT: %s (exit %s)\n' "$(verdict "$facts")" "$status"
}

finish() {
  local status=$?
  trap - EXIT
  # The facts are read BEFORE the scratch directory holding them is removed.
  local facts
  facts=$(cat "$FACTS" 2>/dev/null || true)
  cleanup
  if [ -n "$ABORT" ] && ! printf '%s\n' "$facts" | grep -q '^aborted|'; then
    facts="${facts}"$'\n'"aborted|FAIL|$ABORT"
  fi
  if [ "$REACHED_END" = no ] && ! printf '%s\n' "$facts" | grep -q '^aborted|'; then
    facts="${facts}"$'\n'"aborted|FAIL|the run ended before its last step (exit ${status}): the rows that were not reached were NOT measured, which is this script ending on an error rather than an answer about the installation"
    if [ "$status" -eq 0 ] || [ "$status" -eq 1 ]; then status=2; fi
  fi
  if [ "$SCRATCH_REMOVED" = yes ]; then
    facts="${facts}"$'\n'"restore|PASS|the check's own scratch directory is gone (its documents: the launched runs' task files, the update's transcript and every read this check made). What it created besides that is said in the rows above: the runs' branches and pull requests stay on the repository, and the update's own writes to the installation stay, because that is what an update is"
  elif [ "$SCRATCH_REMOVED" = kept ]; then
    facts="${facts}"$'\n'"restore|UNVERIFIED|the check's own scratch directory was KEPT on request (CHECK980_KEEP_SCRATCH is set), at ${SCRATCH}: nothing of yours is in it beyond what the rows above name, and it is yours to remove"
  else
    facts="${facts}"$'\n'"restore|FAIL|the check's own scratch directory is STILL THERE, at ${SCRATCH} — remove it yourself"
  fi
  if [ "$REACHED_END" = yes ] && [ "$status" -eq 0 ]; then
    case "$(verdict "$facts")" in
    PASS) status=0 ;;
    FAIL) status=1 ;;
    *) status=3 ;;
    esac
  fi
  print_block "$facts" "$status"
  exit "$status"
}
trap finish EXIT

# ------------------------------------------------------------------- readers

# The documents this check reads, in one program: doctor's answer, a launch's own
# --json, a run's row in `runs ls --json` (its execution among them), the plan's
# counts, and the update's transcript read for the shapes a question leaves
# behind. A machine running a live check has python3 and no jq, and a row that
# read a transcript with grep would miss a question the day one is printed in
# another shape. Every query prints `key=value` lines, so the shell holds them
# without a second parser.
write_reader() {
  cat >"$SCRATCH/read.py" <<'PY'
import json
import sys

# The shapes a prompt leaves in a transcript, all of them in lower case: the
# answer a read waits for ([y/N] in any casing, (y/n), (yes/no)), the typed
# confirmation's own line left open, an enter-prompt, and a question mark
# followed by a blank -- a question left waiting for an answer. This CLI's own
# text has none of them: its refusals are one sentence ending in a full stop.
# Check 380 and Check 821 read the same list for the same reason.
NEEDLES = ("[y/n]", "(y/n)", "(yes/no)", "to confirm:", "press enter", "hit enter", "press return", "hit return")


def load(path):
    try:
        with open(path, "r", encoding="utf-8") as fh:
            return json.load(fh)
    except Exception:
        return None


def pick(row, key):
    value = row.get(key)
    if value is None:
        return ""
    if isinstance(value, bool):
        return "true" if value else "false"
    if isinstance(value, (dict, list)):
        return json.dumps(value)
    return value


def kv(key, value):
    print("%s=%s" % (key, str(value).replace("\n", " ")))


what = sys.argv[1]

if what == "doctor":
    doc = load(sys.argv[2])
    if not isinstance(doc, dict):
        sys.exit(1)
    project = doc.get("project") if isinstance(doc.get("project"), dict) else {}
    checkout = doc.get("fugaro_yaml") if isinstance(doc.get("fugaro_yaml"), dict) else {}
    kv("name", project.get("name") or "")
    kv("gcp", project.get("gcp_project") or "")
    kv("region", project.get("region") or "")
    kv("yaml_path", checkout.get("path") or "")
    kv("yaml_valid", "true" if checkout.get("valid") else "false")
elif what == "launch":
    doc = load(sys.argv[2])
    if not isinstance(doc, dict):
        sys.exit(1)
    kv("run_id", doc.get("run_id") or "")
    kv("run", doc.get("run") or "")
    kv("repo", doc.get("repo") or "")
    kv("status", doc.get("status") or "")
    kv("error", doc.get("error") or "")
elif what == "runs":
    doc = load(sys.argv[2])
    want = sys.argv[3]
    found = None
    if isinstance(doc, dict):
        for row in doc.get("runs") or []:
            if isinstance(row, dict) and want in (row.get("run_id"), row.get("run")):
                found = row
                break
    if found is None:
        kv("found", "no")
        sys.exit(0)
    kv("found", "yes")
    for key in ("status", "terminal", "outcome", "branch", "pr", "pushed", "title", "repo",
                "created", "cost", "execution"):
        kv(key, pick(found, key))
elif what == "slugs":
    # Every repository slug the installation's own run history names, which is
    # what tells a per-repository job's name apart from a profile job's: the slug
    # is the segment a per-repository job wears (internal/backend/gcp's derive).
    # It is the FIRST segment of the row's run — runview's Run is "slug/runid" —
    # and never a key of its own, so a row whose run id is missing falls back to
    # the tail of its canonical repository name.
    doc = load(sys.argv[2])
    slugs = set()
    if isinstance(doc, dict):
        for row in doc.get("runs") or []:
            if not isinstance(row, dict):
                continue
            run = str(row.get("run") or "")
            head = run.split("/", 1)[0] if "/" in run else ""
            if head:
                slugs.add(head)
                continue
            tail = str(row.get("repo") or "").split("/")[-1]
            if tail:
                slugs.add(tail)
    kv("count", len(slugs))
    for slug in sorted(slugs):
        print("slug=%s" % slug)
elif what == "plan":
    doc = load(sys.argv[2])
    if not isinstance(doc, dict):
        sys.exit(1)
    kv("error", doc.get("error") or "")
    changes = doc.get("changes")
    if isinstance(changes, dict):
        kv("present", "yes")
        for key in ("imports", "creates", "updates", "deletes", "replaces"):
            kv(key, changes.get(key, 0))
    else:
        kv("present", "no")
    kv("left", len(doc.get("left_for_you") or []))
elif what == "prompts":
    bad = []
    for path in sys.argv[2:]:
        try:
            with open(path, "r", encoding="utf-8", errors="replace") as fh:
                text = fh.read()
        except OSError:
            continue
        for line in text.splitlines():
            if any(needle in line.lower() for needle in NEEDLES) or line.endswith("? "):
                bad.append(line)
    kv("count", len(bad))
    for line in bad[:5]:
        print("prompt=%s" % line.strip()[:240])
else:
    sys.stderr.write("read.py: unknown query %s\n" % what)
    sys.exit(2)
PY
  chmod 700 "$SCRATCH/read.py"
}

read_json() { # read_json DEST QUERY ARGS...
  local dest=$1 query=$2
  shift 2
  python3 "$SCRATCH/read.py" "$query" "$@" >"$dest" 2>"$dest.err"
}

# doctor_read refreshes $SCRATCH/doctor.txt (the answer about the installation)
# and leaves the exit status in DOCTOR_STATUS.
DOCTOR_STATUS=0
doctor_read() {
  local args=(doctor --json)
  if [ -n "$NAME" ]; then args+=(--project "$NAME"); fi
  DOCTOR_STATUS=0
  (cd "$REPO" && fugaro "${args[@]}") >"$SCRATCH/doctor.json" 2>"$SCRATCH/doctor.err" || DOCTOR_STATUS=$?
  read_json "$SCRATCH/doctor.txt" doctor "$SCRATCH/doctor.json" || true
}

# runs_read refreshes $SCRATCH/runs.txt for one run id and leaves the read's exit
# status in RUNS_STATUS. It is also the read every row takes the installation's
# own repository slugs from, so one call answers both.
RUNS_STATUS=0
runs_read() { # runs_read <run-id>
  RUNS_STATUS=0
  (cd "$REPO" && fugaro runs ls --json --project "$NAME" --limit 200) >"$SCRATCH/runs.json" 2>"$SCRATCH/runs.err" || RUNS_STATUS=$?
  if [ "$RUNS_STATUS" -eq 0 ]; then
    read_json "$SCRATCH/runs.txt" runs "$SCRATCH/runs.json" "$1" || true
    read_json "$SCRATCH/slugs.txt" slugs "$SCRATCH/runs.json" || true
  else
    : >"$SCRATCH/runs.txt"
    : >"$SCRATCH/slugs.txt"
  fi
}

# slugs_of prints the repositories the last runs_read saw, one per line, for the
# names_a_repository_job call the `jobs` row makes.
slugs_of() {
  awk -F'=' '$1 == "slug" && $2 != "" { print $2 }' "$SCRATCH/slugs.txt" 2>/dev/null || true
}

# run_closed_stdin SECONDS KEY CMD...: run one command with its stdin on
# /dev/null and its two streams in the scratch directory, from the checkout, and
# end it at the deadline. The child execs, so the pid the deadline kills IS the
# command: a converge waiting on a terminal would otherwise outlive the check
# that gave up on it, which is the one thing the deadline exists to prevent. The
# ERR trap is dropped in it too, because this check reads the run's failing exit
# status as one of its own readings and a trap inherited here would turn it into
# "an internal error" before the row could report it.
RUN_STATUS=0
RUN_TIMED_OUT=no
RUN_SECONDS=0
run_closed_stdin() { # run_closed_stdin SECONDS KEY CMD...
  local secs=$1 key=$2
  shift 2
  RUN_TIMED_OUT=no
  local started=$SECONDS
  : >"$SCRATCH/$key.out"
  : >"$SCRATCH/$key.err"
  ( trap - ERR; cd "$REPO" || exit 1; exec "$@" ) </dev/null >>"$SCRATCH/$key.out" 2>>"$SCRATCH/$key.err" &
  local pid=$! waited=0
  while kill -0 "$pid" 2>/dev/null; do
    if [ "$waited" -ge "$secs" ]; then
      RUN_TIMED_OUT=yes
      say "the run is still going after ${secs}s: killing it (TERM, then KILL). A converge waiting on an answer looks exactly like this"
      kill -TERM "$pid" 2>/dev/null || true
      sleep 2
      kill -KILL "$pid" 2>/dev/null || true
      break
    fi
    sleep 1
    waited=$((waited + 1))
    if [ $((waited % 60)) -eq 0 ]; then
      say "still running after ${waited}s of ${secs}s ..."
    fi
  done
  RUN_STATUS=0
  wait "$pid" 2>/dev/null || RUN_STATUS=$?
  RUN_SECONDS=$((SECONDS - started))
}

# ------------------------------------------------------------- the check's rows

# ONE task file, written once and used by both runs: the task asks for a report
# and changes no file, because these runs exist to be placed on a job and to be
# in flight, not to land a change.
write_task() {
  cat >"$SCRATCH/task.md" <<'TASK'
# Task: Check 980: a run across the job model's update

A live check launched this run to read which job a run of this installation is
placed on, and to have a run in flight across `fugaro update`. The check writes
no file and opens no pull request on your behalf: report only.

Read `internal/backend/gcp/names.go` and report, in your final message, the two
name shapes that file derives — the per-repository job's and the profile job's —
with the file and line of each. Change nothing, commit nothing, open no pull
request.
TASK
}

# launch_run KEY: launches ONE throwaway run of the checkout and waits until its
# record reads running, leaving the run id in RUN_ID and whether it was ever seen
# live in RUN_SEEN_LIVE. KEY is the row it reports under (`before` or `after`),
# and the run's own record is left in the scratch directory either way.
RUN_ID=""
RUN_SEEN_LIVE=no
launch_run() { # launch_run <key>
  local key=$1
  RUN_ID=""
  RUN_SEEN_LIVE=no
  local rc=0
  local title="${TITLE} (${key})"
  say "launching ONE run of ${REPO} (${key}, billable): ${title}"
  (cd "$REPO" && fugaro run --repo "$REPO" --project "$NAME" --title "$title" --task-file "$SCRATCH/task.md" --json) \
    >"$SCRATCH/$key-launch.json" 2>"$SCRATCH/$key-launch.err" || rc=$?
  if [ "$rc" -ne 0 ]; then
    fact "$key" FAIL "'fugaro run --repo ${REPO} --project ${NAME} --title ... --task-file ... --json' exited ${rc}, so no run was launched: $(last_line "$SCRATCH/$key-launch.err"). This row's whole subject is a run and the job its execution ran on; a launch that fails is that subject not measured. Fix what the line names and run the check again"
    return 0
  fi
  read_json "$SCRATCH/$key-launch.txt" launch "$SCRATCH/$key-launch.json" || true
  RUN_ID=$(field "$SCRATCH/$key-launch.txt" run_id)
  if [ -z "$RUN_ID" ]; then
    fact "$key" FAIL "the launch printed no run id (fugaro run --json): $(one_line "$(cat "$SCRATCH/$key-launch.json" 2>/dev/null)"). Nothing below can follow a run that was not named"
    return 0
  fi
  say "launched ${RUN_ID}; waiting for its record to read running"
  local waited=0 status
  while [ "$waited" -lt "$START_SECONDS" ]; do
    runs_read "$RUN_ID"
    if [ "$RUNS_STATUS" -ne 0 ]; then
      fact "$key" FAIL "the launched run ${RUN_ID} could not be read back: 'fugaro runs ls --json --project ${NAME}' exited ${RUNS_STATUS}: $(last_line "$SCRATCH/runs.err"). The record of the run this check launched is what the rows below read, and one that cannot be listed is not one to converge an installation under"
      return 0
    fi
    status=$(field "$SCRATCH/runs.txt" status)
    if [ "$status" = running ]; then
      RUN_SEEN_LIVE=yes
      break
    fi
    sleep "$POLL_SECONDS"
    waited=$((waited + POLL_SECONDS))
  done
  local execution job
  execution=$(field "$SCRATCH/runs.txt" execution)
  job=$(job_of "$execution")
  if [ "$RUN_SEEN_LIVE" = yes ]; then
    fact "$key" PASS "one throwaway run of ${REPO} was launched (${RUN_ID}) and its record read running after ${waited}s, on the job ${job:-<its execution named no job>} (${execution:-<no execution>}): $(if [ "$key" = before ]; then printf 'the update below is an update with this run in flight'; else printf 'this run is the one the jobs row reads, and it was placed after the converge'; fi)"
    return 0
  fi
  if [ "$(field "$SCRATCH/runs.txt" found)" = yes ]; then
    fact "$key" UNVERIFIED "the launched run ${RUN_ID} was readable after ${waited}s but never read running: its status is '$(one_line "$(field "$SCRATCH/runs.txt" status)")', its job ${job:-<its execution named no job>}. $(if [ "$key" = before ]; then printf 'A run that reached a terminal status before the update started means nothing was in flight across it, so the inflight row is no answer about a run in flight'; else printf 'The placement is still read from its execution below, and a run that finished this fast is not evidence of anything else'; fi)"
    return 0
  fi
  fact "$key" UNVERIFIED "the launched run ${RUN_ID} was not listed by 'fugaro runs ls --json --project ${NAME}' after ${waited}s (limit 200): the launch printed a run id, and its row is not there to read. Nothing below can say what it became"
}

# BEFORE_JOB / AFTER_JOB are the jobs the two runs' own executions named, read
# out of their records: the control the `jobs` row holds the post-update run to.
BEFORE_JOB=""
AFTER_JOB=""

# step_premise reads the installation this check is about and refuses to measure
# anything until it is one it may converge.
step_premise() {
  say "reading the installation in ${REPO} (premise)"
  write_reader
  write_task
  doctor_read
  local name gcp region valid
  name=$(field "$SCRATCH/doctor.txt" name)
  gcp=$(field "$SCRATCH/doctor.txt" gcp)
  region=$(field "$SCRATCH/doctor.txt" region)
  valid=$(field "$SCRATCH/doctor.txt" yaml_valid)
  if [ -z "$name" ]; then
    fact premise FAIL "'fugaro doctor --json' in ${REPO} named no installation (exit ${DOCTOR_STATUS}): $(last_line "$SCRATCH/doctor.err"). This check converges the installation the checkout belongs to, and one that cannot be named is not one to converge. Run 'fugaro doctor' yourself in that checkout and read what it says"
    stop "the checkout's own doctor named no installation"
  fi
  guard_installation "$name" "the checkout's own doctor answer"
  if [ -n "$NAME" ] && [ "$NAME" != "$name" ]; then
    fact premise FAIL "you named the installation ${NAME} and this checkout answers ${name} (fugaro doctor --json): two different installations, and this check will not pick one"
    stop "the installation you named is not the checkout's"
  fi
  NAME=$name
  if [ "$valid" != "true" ]; then
    fact premise FAIL "${REPO}/fugaro.yaml is not valid (fugaro doctor --json, $(field "$SCRATCH/doctor.txt" yaml_path)): the runs this check launches would be refused by it, and the rows below would read a converge of a repository that cannot run"
    stop "the checkout's fugaro.yaml is not valid"
  fi
  fact premise PASS "the checkout ${REPO} belongs to the installation ${NAME} (GCP project ${gcp}, region ${region:-<no region>}) and its fugaro.yaml is valid: this is the installation Check 980 converges"
}

# step_before launches the run that has to be in flight across the update, and
# records the job its own execution ran on before the installation is touched.
step_before() {
  if [ "$NO_RUN" = yes ]; then
    fact before UNVERIFIED "no run was launched (--no-run), so nothing was in flight across the update and there is no pre-update placement to read: the run-launched-before-the-update half of Check 980 and the jobs row's control are both NOT measured"
    return 0
  fi
  launch_run before
  BEFORE_JOB=$(job_of "$(field "$SCRATCH/runs.txt" execution)")
}

# step_update runs the real converge, with its stdin closed and its output read
# back. This is the one row whose exit status is the CLI's own hand-off, so it
# tells a converge, a refusal and a step left for you apart by their own words.
UPDATE_STATUS=0
UPDATE_TIMED_OUT=no
UPDATE_SECONDS=0
step_update() {
  say "running: fugaro update --project ${NAME} < /dev/null  (deadline ${DEADLINE}s)"
  run_closed_stdin "$DEADLINE" update fugaro update --project "$NAME"
  UPDATE_STATUS=$RUN_STATUS
  UPDATE_TIMED_OUT=$RUN_TIMED_OUT
  UPDATE_SECONDS=$RUN_SECONDS
  local out="$SCRATCH/update.out" err="$SCRATCH/update.err"
  local last from=stderr
  last=$(last_line "$err")
  if [ -z "$last" ]; then
    last=$(last_line "$out")
    from=stdout
  fi
  if [ "$UPDATE_TIMED_OUT" = yes ]; then
    fact update UNVERIFIED "'fugaro update --project ${NAME}' was still running after ${DEADLINE}s with its stdin on /dev/null and this check killed it (TERM, then KILL): a converge that needs longer and a run waiting on an answer look alike, and neither is an answer about the converge. Its last line (${from}): ${last:-<nothing>}. Raise --deadline and run the check again; the transcript is in ${out} and ${err} (CHECK980_KEEP_SCRATCH=1 keeps the directory)"
    return 0
  fi
  local left
  left=$(left_for_you "$out" "$err" || true)
  case "$UPDATE_STATUS" in
  0)
    fact update PASS "'fugaro update --project ${NAME}' ended by itself after ${UPDATE_SECONDS}s with exit 0${left:+, and it still left ${left}}: it converged what it had to do, or it had nothing to do. Its last line (${from}): ${last:-<nothing>}"
    ;;
  1)
    if [ -n "$left" ]; then
      local steps
      steps=$(grep -h -m 3 '^left for you ' "$out" 2>/dev/null | while IFS= read -r line; do one_line "$line"; printf ' | '; done || true)
      fact update UNVERIFIED "'fugaro update --project ${NAME}' ended after ${UPDATE_SECONDS}s with exit 1 and its own sentence for a hand-off — ${left} — which is the CLI's answer for a step only you can run and not a failure: the converge did what it could without a terminal. What it left: ${steps:-<not printed>} Its last line (${from}): ${last:-<nothing>}. Run the step(s) at your own terminal and run the check again; the converged, after and jobs rows below were measured on the installation this update did converge"
      return 0
    fi
    fact update FAIL "'fugaro update --project ${NAME}' ended after ${UPDATE_SECONDS}s with exit 1 and no 'step(s) left for you' sentence, so this is a refusal and the installation was NOT converged: its last line (${from}): ${last:-<nothing>}. The whole transcript is in ${out} and ${err} (CHECK980_KEEP_SCRATCH=1 keeps the directory); the rows below read an installation this update did not converge"
    ;;
  2)
    fact update FAIL "'fugaro update --project ${NAME}' ended after ${UPDATE_SECONDS}s with exit 2 — a cloud failure, so the converge did not finish: its last line (${from}): ${last:-<nothing>}. Fix what the line names and run the check again; the rows below read an installation this update left part-way"
    ;;
  *)
    fact update FAIL "'fugaro update --project ${NAME}' ended after ${UPDATE_SECONDS}s with exit ${UPDATE_STATUS}, which is not one of update's own codes (0 done, 1 a refusal or a step left for you, 2 a cloud failure): its last line (${from}): ${last:-<nothing>}"
    ;;
  esac
}

# step_asked reads every line the update printed for the shapes a question leaves
# behind. It is the no-prompt policy's own reading (T7), taken here because this
# check is already running that update.
step_asked() {
  local out="$SCRATCH/update.out" err="$SCRATCH/update.err"
  if [ ! -s "$out" ] && [ ! -s "$err" ]; then
    fact asked UNVERIFIED "the update printed nothing at all (exit ${UPDATE_STATUS} after ${UPDATE_SECONDS}s), so there is no transcript to read for a question: an empty transcript is neither evidence that it asked nothing nor evidence of a converge. Its output files are in ${out} and ${err} (CHECK980_KEEP_SCRATCH=1 keeps the directory)"
    return 0
  fi
  read_json "$SCRATCH/prompts.txt" prompts "$out" "$err" || true
  local count listed
  count=$(field "$SCRATCH/prompts.txt" count)
  listed=$(awk -F'=' '$1 == "prompt" { printf "%s | ", substr($0, 8) }' "$SCRATCH/prompts.txt" 2>/dev/null || true)
  if [ "${count:-0}" != 0 ]; then
    fact asked FAIL "${count} line(s) of the update's own output ask for an answer: ${listed}A command that puts a question to a run with no terminal is the one prompt the policy removes (D3090, T7). The whole transcript is in ${out} and ${err} (CHECK980_KEEP_SCRATCH=1 keeps the directory)"
    return 0
  fi
  fact asked PASS "none of the update's output asks for an answer: no [y/N] in any casing, no (y/n) or (yes/no), no 'to confirm:' left open, no enter-prompt and no question left waiting on a blank. Its streams: stdin was /dev/null (a read meets EOF at once and never a person's answer), stdout and stderr were files in the scratch directory, and no pty was attached to either"
}

# step_converged reads the plan that follows the converge: an installation that
# has just been converged has nothing left to plan.
step_converged() {
  say "reading the plan that follows the converge (converged, --plan-only)"
  local rc=0
  (cd "$REPO" && fugaro update --project "$NAME" --plan-only --json) >"$SCRATCH/plan.json" 2>"$SCRATCH/plan.err" || rc=$?
  read_json "$SCRATCH/plan.txt" plan "$SCRATCH/plan.json" || true
  local present err counts
  present=$(field "$SCRATCH/plan.txt" present)
  err=$(field "$SCRATCH/plan.txt" error)
  counts="imports=$(field "$SCRATCH/plan.txt" imports), creates=$(field "$SCRATCH/plan.txt" creates), updates=$(field "$SCRATCH/plan.txt" updates), deletes=$(field "$SCRATCH/plan.txt" deletes), replaces=$(field "$SCRATCH/plan.txt" replaces)"
  if [ "$present" != yes ]; then
    fact converged UNVERIFIED "'fugaro update --plan-only --json' (exit ${rc}) carried no plan: ${err:-$(last_line "$SCRATCH/plan.err")}. Whether the converge is complete is NOT measured — a --plan-only that cannot read the plan is no answer either way. The document is in ${SCRATCH}/plan.json (CHECK980_KEEP_SCRATCH=1 keeps it)"
    return 0
  fi
  local changing
  changing=$(awk -F'=' '$1=="creates"||$1=="updates"||$1=="deletes"||$1=="replaces"{s+=$2} END{print s+0}' "$SCRATCH/plan.txt")
  if [ "${changing:-0}" != 0 ]; then
    fact converged FAIL "the plan after the converge is not empty: ${counts}. A converged installation has nothing left to do, and a plan that creates, updates, deletes or replaces anything means this update did not converge what the plan reads. The plan is in ${SCRATCH}/plan.json (CHECK980_KEEP_SCRATCH=1 keeps it); 'fugaro update --plan-only' at your terminal prints which resource it is"
    return 0
  fi
  local imports
  imports=$(field "$SCRATCH/plan.txt" imports)
  if [ "${imports:-0}" != 0 ]; then
    fact converged UNVERIFIED "the plan after the converge changes nothing in the cloud, but it adopts ${imports} existing resource(s) into the state: ${counts}. Nothing of the cloud would change and the converge did what it did, but a plan that is not empty is not what a converge should leave behind: run 'fugaro update --plan-only' at your terminal to see which addresses it would import"
    return 0
  fi
  fact converged PASS "the plan after the converge is empty: ${counts}, and the update's own left-for-you count is $(field "$SCRATCH/plan.txt" left). 'fugaro update' from the release behind converged this installation: nothing is planned as a change"
}

# step_inflight follows the run launched before the update to its terminal status
# and reads its record back. docs/design/update-in-flight.md: the update asks no
# run to finish first and holds nothing a run writes.
step_inflight() {
  if [ -z "$RUN_ID" ]; then
    fact inflight UNVERIFIED "no run was launched before the update (--no-run), so nothing was in flight across it: the criterion 'a run launched before the update finishes' is NOT measured. Nothing here says an update disturbs a run in flight, and nothing says it does not"
    return 0
  fi
  say "following the run launched before the update (${RUN_ID})"
  local waited=0 status found
  while :; do
    runs_read "$RUN_ID"
    if [ "$RUNS_STATUS" -ne 0 ]; then
      fact inflight FAIL "'fugaro runs ls --json --project ${NAME}' exited ${RUNS_STATUS} while following ${RUN_ID}: $(last_line "$SCRATCH/runs.err"). The record of the run this check launched cannot be read at all, which is the one thing this row exists to catch"
      return 0
    fi
    found=$(field "$SCRATCH/runs.txt" found)
    status=$(field "$SCRATCH/runs.txt" status)
    if [ "$found" != yes ] || [ "$status" != running ]; then
      break
    fi
    if [ "$waited" -ge "$WAIT_SECONDS" ]; then
      fact inflight UNVERIFIED "the run launched before the update (${RUN_ID}) is still running after ${WAIT_SECONDS}s, and this check stops waiting here: its record is whole and it was in flight across the update, but nothing here says it FINISHES — raise --wait and run the check again to read its terminal status"
      return 0
    fi
    sleep "$POLL_SECONDS"
    waited=$((waited + POLL_SECONDS))
    if [ $((waited % 300)) -eq 0 ]; then say "still following ${RUN_ID} after ${waited}s of ${WAIT_SECONDS}s ..."; fi
  done
  if [ "$found" != yes ]; then
    fact inflight FAIL "the run launched before the update (${RUN_ID}) is NOT in 'fugaro runs ls --json --project ${NAME}' (limit 200) after the converge: a run's record is in the runs bucket, and one that is gone after an update is the finding this row exists for. Look for it yourself: fugaro runs show ${RUN_ID} --project ${NAME}"
    return 0
  fi
  local outcome pr pushed branch
  outcome=$(field "$SCRATCH/runs.txt" outcome)
  pr=$(field "$SCRATCH/runs.txt" pr)
  pushed=$(field "$SCRATCH/runs.txt" pushed)
  branch=$(field "$SCRATCH/runs.txt" branch)
  if [ "$RUN_SEEN_LIVE" != yes ]; then
    fact inflight UNVERIFIED "the run launched before the update (${RUN_ID}) reached '${status}' and its record is whole (branch ${branch:-<none>}, pushed ${pushed}, pull request ${pr:-<none>}, outcome ${outcome:-<none>}), but it was never seen running: it had already finished when the update started, so nothing was in flight across it and this row is no answer about a run in flight"
    return 0
  fi
  case "$status" in
  succeeded)
    fact inflight PASS "the run launched before the update (${RUN_ID}) was in flight across it and finished: status succeeded, branch ${branch:-<none>}, pushed ${pushed}, pull request ${pr:-<none>}, outcome ${outcome:-<none>}. Its record is whole after the converge, which is what docs/design/update-in-flight.md promises: every write a run makes still lands"
    ;;
  failed | infra_error | cancelled | halted | unreviewed)
    fact inflight UNVERIFIED "the run launched before the update (${RUN_ID}) was in flight across it and ended '${status}' (branch ${branch:-<none>}, pull request ${pr:-<none>}, outcome ${outcome:-<none>}): its record is whole and it was not disturbed out of existence, but a run that did not finish succeeded is not the reading this row wants — read its own history (fugaro runs show ${RUN_ID} --project ${NAME}) before treating it as an answer about the update"
    ;;
  *)
    fact inflight UNVERIFIED "the run launched before the update (${RUN_ID}) read back as '${status}', which is not a status this check knows how to read: its record is in ${SCRATCH}/runs.json (CHECK980_KEEP_SCRATCH=1 keeps the directory). Read it yourself: fugaro runs show ${RUN_ID} --project ${NAME}"
    ;;
  esac
}

# step_after launches the second run — the one this update's placement is read
# from — and follows it to its terminal status, so that the execution the `jobs`
# row reads belongs to a run that really started.
step_after() {
  if [ "$NO_RUN" = yes ]; then
    fact after UNVERIFIED "no run was launched after the converge (--no-run), so the placement of a run this update left behind is NOT measured: the jobs row reads UNVERIFIED for the same reason"
    return 0
  fi
  launch_run after
  AFTER_JOB=$(job_of "$(field "$SCRATCH/runs.txt" execution)")
  if [ -z "$RUN_ID" ]; then
    fact after FAIL "the run launched after the converge carries no run id, so no placement could be read from it: the jobs row below has nothing to read either"
    return 0
  fi
  say "following the run launched after the converge (${RUN_ID})"
  local waited=0 status found
  while :; do
    runs_read "$RUN_ID"
    if [ "$RUNS_STATUS" -ne 0 ]; then
      fact after FAIL "'fugaro runs ls --json --project ${NAME}' exited ${RUNS_STATUS} while following ${RUN_ID}: $(last_line "$SCRATCH/runs.err"). The job its own execution ran on is read out of that record, so a record that cannot be read is this row not measured"
      return 0
    fi
    found=$(field "$SCRATCH/runs.txt" found)
    status=$(field "$SCRATCH/runs.txt" status)
    AFTER_JOB=$(job_of "$(field "$SCRATCH/runs.txt" execution)")
    [ "$found" = yes ] || break
    [ "$status" = running ] || break
    if [ "$waited" -ge "$WAIT_SECONDS" ]; then
      fact after UNVERIFIED "the run launched after the converge (${RUN_ID}) is still running after ${WAIT_SECONDS}s, and this check stops waiting here: its execution already names the job ${AFTER_JOB:-<no job>}, which is what the jobs row reads, but its own terminal status is not measured — raise --wait and run the check again"
      return 0
    fi
    sleep "$POLL_SECONDS"
    waited=$((waited + POLL_SECONDS))
    if [ $((waited % 300)) -eq 0 ]; then say "still following ${RUN_ID} after ${waited}s of ${WAIT_SECONDS}s"; fi
  done
  if [ "$found" != yes ]; then
    fact after FAIL "the run launched after the converge (${RUN_ID}) is NOT in 'fugaro runs ls --json --project ${NAME}' (limit 200): the launch named it and its record is not there to read, so the job it was placed on cannot be read either"
    return 0
  fi
  case "$status" in
  succeeded)
    fact after PASS "the run launched after the converge (${RUN_ID}) finished succeeded on the job ${AFTER_JOB:-<its execution named no job>}: it started on the installation this update left behind, which is what makes the jobs row below a reading of the new placement"
    ;;
  failed | infra_error | cancelled | halted | unreviewed)
    fact after UNVERIFIED "the run launched after the converge (${RUN_ID}) ended '${status}' on the job ${AFTER_JOB:-<its execution named no job>}: it really started (the placement below is read from its own execution), but a run that did not finish succeeded is not the reading this row wants"
    ;;
  *)
    fact after UNVERIFIED "the run launched after the converge (${RUN_ID}) read back as '${status}' on the job ${AFTER_JOB:-<its execution named no job>}, which is not a status this check knows how to read: the placement below is still read from its execution"
    ;;
  esac
}

# step_jobs is the row this check exists for: the job a run launched AFTER the
# converge was placed on. Spec item 2 and C-JOBNAME: a job is (profile, catalog
# entry) and its name is `fugaro-p-<profile>-<entry>`, where the release behind
# gave a repository its own job (`fugaro-<slug>-<workflow>-<hex>`).
step_jobs() {
  if [ "$NO_RUN" = yes ]; then
    fact jobs UNVERIFIED "no run was launched (--no-run), so no placement was read: whether a run of this installation lands on a profile job, fugaro-p-<profile>-<entry>, is NOT measured"
    return 0
  fi
  if [ -z "$AFTER_JOB" ]; then
    fact jobs FAIL "the run launched after the converge names no job in its own execution ('$(one_line "$(field "$SCRATCH/runs.txt" execution)")'), so the placement is not readable: a run of this model is placed on a profile job, and a record that names none is what a launch of the release behind — or a record written before the placement was recorded — looks like. Read it yourself: fugaro runs show ${RUN_ID} --project ${NAME}"
    return 0
  fi
  # The slugs this installation's own run history names are what tells a
  # per-repository job apart from a profile one.
  local slugs
  slugs=$(slugs_of || true)
  # shellcheck disable=SC2086
  if names_a_repository_job "$AFTER_JOB" $slugs; then
    fact jobs FAIL "the run launched after the converge was placed on ${AFTER_JOB}, which is a per-repository job of the release behind (fugaro-<slug>-<workflow>-<hex>), not a profile job: the job model's migration has not placed new runs on fugaro-p-<profile>-<entry>. The pre-update run's own job was ${BEFORE_JOB:-<not read>}. Check the policy this installation publishes and what 'fugaro update' converged; the runs' records are in ${SCRATCH} (CHECK980_KEEP_SCRATCH=1 keeps the directory)"
    return 0
  fi
  case "$AFTER_JOB" in
  fugaro-p-*)
    case "$AFTER_JOB" in
    fugaro-p-*-*)
      local changed=no
      if [ -n "$BEFORE_JOB" ] && [ "$BEFORE_JOB" != "$AFTER_JOB" ]; then changed=yes; fi
      fact jobs PASS "the run launched after the converge was placed on ${AFTER_JOB}, which is a profile job of the new model — the stem fugaro-p- and a profile with a catalog entry after it, as gcp.ProfileJobName derives (fugaro-p-<profile>-<entry>). The run launched before the update was on ${BEFORE_JOB:-<not read>}$([ "$changed" = yes ] && printf ', a different job: the placement changed across the update, which is the migration being visible'). What this row does NOT check is that the (profile, entry) is the pair the published policy maps this repository and workflow to: that is the service's own reading of the run's claim set (RS1, Check 981's fifth claim)"
      ;;
    *)
      fact jobs FAIL "${AFTER_JOB} carries the profile job's stem and names no catalog entry: a profile job of this model is fugaro-p-<profile>-<entry> (spec item 2, C-JOBNAME), and a name with one segment after the stem is a job no policy pair derives. The pre-update run was on ${BEFORE_JOB:-<not read>}"
      ;;
    esac
    ;;
  *)
    fact jobs FAIL "the run launched after the converge was placed on ${AFTER_JOB}, which is neither a profile job of the new model (fugaro-p-<profile>-<entry>) nor a per-repository job this installation's own run history names: the name is computed and never parsed back (internal/backend/gcp's derive), so what this row can say is that it is not one of the two shapes a run of this installation lands on. The pre-update run was on ${BEFORE_JOB:-<not read>}"
    ;;
  esac
}

# ------------------------------------------------------------------ the check

say "${PROG}: converging the installation ${NAME:-<read from ${REPO}>} with a run in flight (--help for the flags)"

step_premise
step_before
step_update
step_asked
step_converged
step_inflight
step_after
step_jobs

REACHED_END=yes
