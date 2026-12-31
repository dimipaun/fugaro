#!/usr/bin/env bash
# Check 886 — a coder stage runs on a Gemini model through Vertex, with a tool
# call and a streamed answer, priced. As ONE script YOU run.
#
# It is GV4 of docs/model-credentials-routing/implementation-plan.md, run by YOU
# after the release that carries GV4 (the plan's "Checks the plan takes", row
# 886). It settles U8: "Vertex's Google-publisher request and answer for a Gemini
# model, and how faithfully tool calls and streaming map to what the agent's
# harness expects" (reconciliation.md's UNVERIFIED), and it is the second half of
# Check 882's own subject — that one measures the ANTHROPIC publisher on Vertex
# for a Claude model, this one the GOOGLE publisher for a Gemini one.
#
# IT LAUNCHES ONE PAID RUN and reads that run's own record out of the runs
# bucket. What it asks of the record:
#
#   Was the coder stage served by the project's Vertex (stages[].source, CS8)?
#   The source's kind has to be `vertex`, its name has to be empty — a Vertex
#   source names no pool and no provider — and the stage's model has to be the
#   model this check pinned. `fallback` absent or false says the chain's own
#   first source served it.
#
#   Did the harness really read what Vertex answered (U8)? The coder stage's own
#   `calls` count is the answer: a stage that made TWO OR MORE model calls can
#   only have done it by parsing the answer, taking the tool call in it, running
#   the tool and asking again with its result. That is what the translation of
#   Vertex's Google-publisher answer has to make possible — a tool call the
#   harness did not recognise ends the stage on one call, and an answer whose
#   streaming the harness could not read ends it on an error, whatever the URL
#   and the status were. The row says what it proves and what it does not.
#
#   Was it PRICED as real money by the gateway (`model_usd` on the stage,
#   cost.model_source), and is the run's spend against its own per-run cap
#   (cost.total_usd under policy.effective.per_run_usd, the mode `enforce`)?
#
# A source is a NAME here and never a value: the source's kind, its name, the
# stage's name, the model id and the dollars. No token, no key and no secret is
# printed, and no token is put on a command line. The run's record is read as a
# document, and the reader below prints only the members this check asks for.
#
# Usage:      bash scripts/live-checks/check-886-gemini-on-vertex.sh \
#               --checkout <the repository's checkout> \
#               [--model <the mapped Gemini model to measure>] \
#               [--installation <name>] [--gcp-project <project>] \
#               [--region <region>] [--bucket <the runs bucket>] [--dry-run]
#             --dry-run prints the plan and calls NOTHING: no gcloud, no fugaro
#                       and no run. It is the way to read what a real run would
#                       do before spending anything.
#             --checkout  the checkout of the repository the run is launched in
#                         and charged to; its origin remote names that
#                         repository, whose per-run cap the money is settled
#                         against.
#             --model     the Gemini model to measure (default
#                         google/gemini-3-flash, the model GV3 put in the
#                         catalog beside the Claude rows). The check resolves it
#                         through the published table and stops when the entry
#                         that wins for it names no vertex source.
#             --installation, --gcp-project, --region
#                         what `fugaro doctor --json` has to agree with, and the
#                         checkout's own answer is what is used — never a
#                         default — because the runs bucket and the region the
#                         table is read in are the installation's own. A value
#                         given here that disagrees with doctor's stops the
#                         check. What doctor answers is held to the belong guard
#                         as well.
#             --bucket    the runs bucket (default fugaro-runs-<project>).
# Needs:      bash, mktemp, git, python3 (every document is read by one python3
#             reader), gcloud (authenticated as the project's owner, to read the
#             run's record out of the runs bucket), fugaro. Nothing is installed
#             and nothing is fetched.
# Where:      the installation, project and region you name, and NOWHERE else:
#             every call carries them explicitly, and a project, region or
#             installation naming belong is refused by name — both what you
#             typed and what the checkout's own `fugaro doctor --json` answers,
#             since with no --gcp-project the project used is doctor's. Run it
#             on an installation you may spend on and on a repository you may
#             spend on.
# Costs:      ONE run, bounded by the repository's own per-run cap. The model's
#             own spend on Vertex, priced by the gateway and settled against
#             that cap.
# Runs:       by YOU. No agent runs any step of it — the check refuses to start
#             in a coding agent's session (CLAUDECODE, CLAUDE_CODE_ENTRYPOINT,
#             CLAUDE_CODE_REMOTE, CURSOR_AGENT, AI_AGENT) — and its own test
#             (scripts/live-checks/check-886-gemini-on-vertex_test.sh) drives it
#             against fake `fugaro` and fake `gcloud` on PATH, with no network,
#             no cloud project, no run and no Vertex at all.
# Cleanup:    the scratch directory is removed from the exit trap, on every way
#             out including a Ctrl-C, and the `restore` row says whether it
#             really went. NOTHING ELSE IS CREATED: no policy is published, no
#             record is written, no credential is minted for anyone, and the run
#             it launches is left to end on its own.
# Output:     progress on stderr, ONE block on stdout headed CHECK 886 RESULT,
#             whose last line is the verdict and the exit status:
#
#               CHECK 886 RESULT: PASS (exit 0)        every criterion held;
#               CHECK 886 RESULT: FAIL (exit 1)        a criterion was measured
#                                                      and failed;
#               CHECK 886 RESULT: INCOMPLETE (exit 2)  the run stopped before it
#                                                      could measure everything;
#               CHECK 886 RESULT: INCOMPLETE (exit 3)  it ran to the end and at
#                                                      least one row reads
#                                                      UNVERIFIED.
#
#             ONLY an all-PASS block is a PASS. Paste the block into the
#             register with the date and `fugaro version`.
set -Eeuo pipefail

# No xtrace, whatever the shell it was started from had: a trace would print the
# commands of a run this check launches.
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

# Every global a step assigns is set to the empty string here, so the exit trap
# can read them on a run that stopped at its first step: an unbound variable
# under `set -u` would end the trap before it printed the block, which is the one
# thing an owner pastes back.
RUN_ID=""
RUN_REF=""
RUN_OUTCOME=""
PER_RUN_CAP=""
CHAIN_KINDS=""

stop() {
  ABORT=$1
  say "stopped: $1"
  exit 2
}

# A stop that IS a measured finding: the check says what it found and stops
# rather than spending a run on an installation or a table it has just shown to
# be broken. The verdict is FAIL, not INCOMPLETE, because a criterion really was
# measured.
STOP_FINDING=no
stop_finding() {
  STOP_FINDING=yes
  stop "$1"
}
die() { say "$*"; exit 2; }

FACTS_FILE=""
fact() { # fact KEY PASS|FAIL|INFO|UNVERIFIED "detail"
  [ -n "$FACTS_FILE" ] || return 0
  printf '%s|%s|%s\n' "$1" "$2" "$3" >>"$FACTS_FILE"
}

# unmeasured KEY "detail": a row the check could NOT measure for a reason that
# is not a finding about the code. It reads FAIL in the block — it is not a pass
# — and the exit says which rows they were.
UNMEASURED_KEYS=""
unmeasured() { # unmeasured KEY "detail"
  fact "$1" FAIL "$2"
  UNMEASURED_KEYS="${UNMEASURED_KEYS:+$UNMEASURED_KEYS }$1"
}

on_error() {
  trap - ERR
  local line=${BASH_LINENO[0]:-?}
  fact aborted FAIL "an internal error ended the run at line $line of the script; nothing is concluded about Vertex, the chain or the money"
  owner "stopped: an internal error ended the run (line $line)"
  exit 2
}

need() {
  command -v "$1" >/dev/null 2>&1 || die "Check 886 needs '$1' on PATH and it is not there${2:+ ($2)}"
}
need_tools() {
  command -v bash >/dev/null 2>&1 || die "Check 886 needs bash"
  local t
  for t in mktemp git python3 gcloud fugaro; do need "$t"; done
}

# ------------------------------------------------------------- scratch + traps
SCRATCH=""
SCRATCH_MARKER=".chk886-mine"
SCRATCH_REMOVED=no
FACTS_CAPTURED=""
KEEP_SCRATCH=${CHECK886_KEEP_SCRATCH:-}
RESTORE_VERDICT=""
RESTORE_NOTE=""

scratch_up() {
  SCRATCH=$(mktemp -d "${TMPDIR:-/tmp}/chk886.XXXXXXXX") || die "Check 886 cannot make a scratch directory"
  chmod 700 "$SCRATCH"
  : >"$SCRATCH/$SCRATCH_MARKER"
  FACTS_FILE="$SCRATCH/facts"
  : >"$FACTS_FILE"
  if (cd "$SCRATCH" && git rev-parse --show-toplevel >/dev/null 2>&1); then
    die "Check 886 stopped: $SCRATCH is inside a git work tree, so what it writes could be committed by accident — set TMPDIR outside every repository and run again"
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
    say "CHECK886_KEEP_SCRATCH is set: $SCRATCH is kept — it holds the run's own record and the task this check wrote, so remove it yourself"
    return 0
  fi
  rm -rf "$SCRATCH" 2>/dev/null || true
  if [ ! -e "$SCRATCH" ]; then SCRATCH_REMOVED=yes; fi
}

# restore: what this check changed, said rather than assumed. It writes nothing
# and deletes nothing: its one lasting effect is the run it launched, which ends
# on its own.
restore() {
  RESTORE_VERDICT=PASS
  local launched=""
  if [ -n "$RUN_ID" ]; then
    launched=" it launched the run ${RUN_ID}, which is left to end on its own (its own pull request is the outcome a run leaves)"
  else
    launched=" it launched no run"
  fi
  RESTORE_NOTE="nothing was created by this check and nothing was changed:${launched}. It published no policy, wrote no record and minted no credential for anyone, and the run's record it read is the project's own, left where it is"
}

cleanup() {
  CLEANUP_RUNNING=yes
  restore
  FACTS_CAPTURED=$(cat "$FACTS_FILE" 2>/dev/null || true)
  remove_scratch
}

finish() {
  local status=$?
  trap - EXIT ERR
  cleanup
  local facts=$FACTS_CAPTURED
  if [ -z "$facts" ]; then facts="aborted|FAIL|the run stopped before it recorded anything"; fi
  facts="${facts}"$'\n'"belong|${BELONG_VERDICT:-FAIL}|${BELONG_DETAIL:-the belong guard did not run}"
  facts="${facts}"$'\n'"restore|${RESTORE_VERDICT:-FAIL}|${RESTORE_NOTE:-the restore did not run}"
  if [ -z "$SCRATCH" ]; then
    facts="${facts}"$'\n'"scratch-removed|PASS|nothing was created: the run stopped before it made a scratch directory"
  else
    facts="${facts}"$'\n'"scratch-removed|$([ "$SCRATCH_REMOVED" = yes ] && echo PASS || echo FAIL)|the scratch directory $([ "$SCRATCH_REMOVED" = yes ] && echo "is gone, and the run's record with it" || echo "is still there, at $SCRATCH — it holds the run's own record, so remove it yourself")"
  fi
  local key verdict failed=no unverified=no
  while IFS='|' read -r key verdict _; do
    case "$verdict" in
    FAIL)
      case " ${UNMEASURED_KEYS:-} " in *" $key "*) continue ;; esac
      failed=yes
      ;;
    UNVERIFIED) unverified=yes ;;
    esac
  done <<<"$facts"
  if [ "$failed" = yes ] && [ "$status" = 0 ]; then status=1; fi
  if [ -n "$UNMEASURED_KEYS" ]; then
    say "this run could NOT measure ${UNMEASURED_KEYS// /, }: read the FAIL row(s) above, settle it, and run the check again"
    [ "$status" = 0 ] && status=2
  fi
  if [ "$unverified" = yes ] && [ "$status" = 0 ]; then status=3; fi
  if [ -n "$ABORT" ] && [ "$status" = 0 ]; then status=2; fi
  if [ "$STOP_FINDING" = yes ]; then status=1; fi
  print_block "$facts" "$status"
  exit "$status"
}

# ------------------------------------------------------------------- the tools
oneline() { tr '\n\t' '  ' | tr -s ' ' | sed -e 's/^ //' -e 's/ $//'; }

jget() { # jget <file> <dotted.path>
  python3 - "$1" "$2" <<'PY'
import json, sys
try:
    doc = json.load(open(sys.argv[1]))
except Exception:
    print("")
    sys.exit(0)
cur = doc
for part in sys.argv[2].split("."):
    if part == "":
        continue
    if isinstance(cur, list):
        try:
            cur = cur[int(part)]
        except Exception:
            print("")
            sys.exit(0)
    elif isinstance(cur, dict):
        if part not in cur:
            print("")
            sys.exit(0)
        cur = cur[part]
    else:
        print("")
        sys.exit(0)
if isinstance(cur, (dict, list)):
    print(json.dumps(cur))
elif isinstance(cur, bool):
    print("true" if cur else "false")
else:
    print(cur)
PY
}

# table_chain FILE MODEL prints the kinds of the chain the plan's own rule wins
# for MODEL (D3172, RT1: an exact pattern beats a prefix, a longer prefix beats a
# shorter one), one per line, or `nomatch` when no entry matches. Kinds only: a
# source carries no value on this document.
table_chain() { # table_chain <file> <model>
  python3 - "$1" "$2" <<'PY'
import json, sys

def kinds_of(e):
    chain = e.get("chain") or e.get("sources") or []
    out = []
    for s in chain:
        if isinstance(s, dict):
            out.append(s.get("kind") or "")
    return out

try:
    doc = json.load(open(sys.argv[1]))
except Exception:
    sys.exit(1)
entries = doc.get("entries") if isinstance(doc, dict) else doc
if not isinstance(entries, list):
    sys.exit(1)
model = sys.argv[2]
best = None
for e in entries:
    if not isinstance(e, dict):
        continue
    pat = e.get("match") or e.get("pattern") or ""
    if not pat:
        continue
    if pat.endswith("*"):
        if model.startswith(pat[:-1]):
            key = (1, len(pat) - 1)
        else:
            continue
    elif pat == model:
        key = (2, len(pat))
    else:
        continue
    if best is None or key > best[0]:
        best = (key, e)
if best is None:
    print("nomatch")
    sys.exit(0)
for k in kinds_of(best[1]):
    print(k)
PY
}

# record_facts FILE prints what this check reads of the run's own record:
#
#   stage|<name>|<model>|<model_usd>|<model_notional_usd>|<source kind>|<source name>|calls=<n|none>|agents=<n|none>|fallback=<true|false>
#   cost|<model_usd>|<model_source>|<total_usd>|<fallback_usd>
#   policy|<per_run_usd>|<mode>
#
# Kinds, names and figures only: a record that carried a value anywhere else is
# printed by nobody here.
record_facts() { # record_facts <file>
  python3 - "$1" <<'PY'
import json, sys
try:
    doc = json.load(open(sys.argv[1]))
except Exception:
    sys.exit(1)

def num(v):
    return "" if v is None else str(v)

def ptr(v):
    return "none" if v is None else str(v)

for s in doc.get("stages") or []:
    if not isinstance(s, dict):
        continue
    src = s.get("source") or {}
    if not isinstance(src, dict):
        src = {}
    print("stage|%s|%s|%s|%s|%s|%s|calls=%s|agents=%s|fallback=%s" % (
        s.get("name") or s.get("stage") or "",
        s.get("model") or "",
        num(s.get("model_usd")),
        num(s.get("model_notional_usd")),
        src.get("kind") or "",
        src.get("name") or "",
        ptr(s.get("calls")),
        ptr(s.get("agents")),
        "true" if s.get("fallback") is True else "false",
    ))
c = doc.get("cost") or {}
if isinstance(c, dict):
    print("cost|%s|%s|%s|%s" % (
        num(c.get("model_usd")), c.get("model_source") or "",
        num(c.get("total_usd")), num(c.get("fallback_usd"))))
p = ((doc.get("policy") or {}).get("effective") or {}) if isinstance(doc.get("policy"), dict) else {}
print("policy|%s|%s" % (num(p.get("per_run_usd")), p.get("mode") or ""))
PY
}

# -------------------------------------------------------------------- guards
guard_agent() {
  local marker found=""
  for marker in CLAUDECODE CLAUDE_CODE_ENTRYPOINT CLAUDE_CODE_REMOTE CURSOR_AGENT AI_AGENT; do
    if [ -n "$(eval "printf '%s' \"\${$marker:-}\"")" ]; then
      found="${found}${found:+, }$marker"
    fi
  done
  [ -z "$found" ] ||
    stop "this shell carries $found, so it is a coding agent's session, and no agent runs any step of Check 886: it launches a paid run against a real installation. Run it yourself: bash scripts/live-checks/check-886-gemini-on-vertex.sh --checkout <the repository's checkout>"
  fact agent-session PASS "this shell carries no coding agent's marker, so the run this check launches is launched by you"
}

guard_xtrace() {
  if [ "$XTRACE_AT_START" = yes ]; then
    stop "this shell is tracing (bash -x), and its trace would print the arguments of every command this check runs. Run it without -x: bash scripts/live-checks/check-886-gemini-on-vertex.sh"
  fi
  fact xtrace PASS "this shell is not tracing, so no trace of this run can copy the commands it ran"
}

# is_belong NAME: the installation named `belong` is the owner's own. A substring
# test on purpose, so a name that merely contains it is refused too.
is_belong() {
  case "$(printf '%s' "$1" | tr '[:upper:]' '[:lower:]')" in
  *belong*) return 0 ;;
  esac
  return 1
}

# guard_belong WHERE NAME...: called on what was typed AND on what the checkout's
# own `fugaro doctor --json` answers, because the check can be pointed at the
# owner's own installation by either — and with no --gcp-project the project this
# check goes on to use is doctor's, so judging only what was typed judges the
# empty string. The verdict is held in a variable rather than recorded here, so
# the row says the LAST word: a PASS from the typed values followed by a FAIL
# from doctor's would otherwise leave a PASS in the block.
guard_belong() { # guard_belong WHERE NAME...
  local where=$1 v
  shift
  for v in "$@"; do
    [ -n "$v" ] || continue
    if is_belong "$v"; then
      BELONG_VERDICT=FAIL
      BELONG_DETAIL="the installation this check would use names belong — '$v', from ${where} — and this check is never run there: it launches a paid run against it. Run it on an installation you may spend on"
      stop "the installation this check would use names belong (from ${where}), and this check is never run there: it launches a paid run against it"
    fi
  done
}

step_belong() {
  guard_belong "what you typed" "${INSTALLATION:-}" "${GCP_PROJECT:-}" "${REGION:-}"
  BELONG_VERDICT=PASS
  BELONG_DETAIL="what you typed (--installation ${INSTALLATION:-<unset>}, --gcp-project ${GCP_PROJECT:-<unset>}, --region ${REGION:-<unset>}) names no installation this check refuses, and neither will the checkout's own fugaro doctor --json answer: it is held to the same guard, and the project, the region and the runs bucket every call below uses are doctor's own"
}

# doctor_facts FILE prints `name|gcp_project|region` out of `fugaro doctor
# --json`, which answers under `project` (internal/cli/doctor.go's doctorProject).
# Exit 2 is a document with no project in it, which is a different thing from a
# document that cannot be read.
doctor_facts() { # doctor_facts <file>
  python3 - "$1" <<'PY'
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
}

# repo_of URL prints `owner/name` out of an origin remote, in the shapes git
# prints them: https://github.com/owner/name.git, git@github.com:owner/name.git,
# ssh://git@github.com/owner/name, the same on bitbucket, and the same with a
# port. A remote that is a path on this machine names no repository, so it is a
# refusal (exit 1) rather than a made-up owner/name.
repo_of() { # repo_of <url>
  python3 - "$1" <<'PY'
import re, sys
u = sys.argv[1].strip()
u = re.sub(r"\.git$", "", u)
u = re.sub(r"^[a-zA-Z][a-zA-Z0-9+.-]*://", "", u)
if u.startswith(("/", "./", "../", "~")):
    sys.exit(1)
head = u.split("/", 1)[0]
if "@" in head:
    u = u.split("@", 1)[1]
u = re.sub(r"^[^/:]+:", "", u)
parts = [p for p in re.split(r"[/:]", u) if p]
if len(parts) < 2:
    sys.exit(1)
print("%s/%s" % (parts[-2], parts[-1]))
PY
}

# --------------------------------------------------------------------- steps
step_checkout() {
  [ -n "$CHECKOUT" ] || die "Check 886 needs --checkout: the checkout of the repository the run is launched in (it is charged to that repository). Usage: bash scripts/live-checks/check-886-gemini-on-vertex.sh --checkout <the repository's checkout>"
  [ -d "$CHECKOUT" ] || stop "--checkout names $CHECKOUT, and that is not a directory"
  local top
  top=$(git -C "$CHECKOUT" rev-parse --show-toplevel 2>/dev/null || true)
  [ -n "$top" ] || stop "--checkout names $CHECKOUT, and it is not a git work tree: this check launches a run in it, and a run goes out on a checkout"
  CHECKOUT=$(cd "$top" && pwd)
  [ -f "$CHECKOUT/fugaro.yaml" ] || stop "$CHECKOUT carries no fugaro.yaml, so it is not a repository a run goes out on: point --checkout at the checkout of the repository this check is about"
  # The repository this checkout belongs to is what the run is charged to and
  # whose per-run cap the money is settled against, and its origin remote is
  # where `fugaro run` reads it too. Without it the cap row below could read
  # another repository's cap and call it this one's.
  local url rc=0
  url=$(trap exit ERR; git -C "$CHECKOUT" remote get-url origin 2>/dev/null) || rc=$?
  [ "$rc" = 0 ] && [ -n "$url" ] ||
    stop "$CHECKOUT has no 'origin' remote, so this check cannot name the repository the run it launches is charged to (fugaro run resolves it from the same remote). Run it in the checkout of the repository this check is about"
  local rc2=0
  REPO_NAME=$(trap exit ERR; repo_of "$url") || rc2=$?
  [ "$rc2" = 0 ] && [ -n "$REPO_NAME" ] ||
    stop "the origin remote of $CHECKOUT ($url) does not name a repository this check can read as owner/name"
  fact checkout PASS "$CHECKOUT is a git work tree carrying the fugaro.yaml the run goes out on, and its origin remote names ${REPO_NAME}: the run below is charged to that repository and the cap row reads ITS per-run cap"
}

step_installation() {
  say "reading the checkout's installation: fugaro doctor --json (in $CHECKOUT)"
  local rc=0
  (cd "$CHECKOUT" && "$FUGARO_BIN" doctor --json) >"$SCRATCH/doctor.json" 2>"$SCRATCH/doctor.err" || rc=$?
  local facts rc2=0
  facts=$(trap exit ERR; doctor_facts "$SCRATCH/doctor.json") || rc2=$?
  if { [ "$rc" != 0 ] && [ "$rc" != 1 ]; } || [ "$rc2" = 1 ]; then
    stop "fugaro doctor --json failed in $CHECKOUT (exit $rc): $(head -c 300 "$SCRATCH/doctor.err" | oneline) — every call below is scoped to the project and region it names, and a checkout whose installation cannot be read is not one this check can measure"
  fi
  if [ "$rc2" = 2 ]; then
    stop "fugaro doctor --json answered about no project for $CHECKOUT: the runs bucket and the region this check reads are the project's own, and a document with no project in it names none. Run it where a project config is in force"
  fi
  local rest
  DOCTOR_NAME=${facts%%|*}
  rest=${facts#*|}
  DOCTOR_GCP=${rest%%|*}
  DOCTOR_REGION=${rest#*|}
  # What doctor answers is guarded too, and BEFORE anything is run: with no
  # --gcp-project the project below is doctor's own, so a checkout whose config
  # names the owner's installation would otherwise launch its paid run there.
  guard_belong "the checkout's own fugaro doctor --json" "$DOCTOR_NAME" "$DOCTOR_GCP" "$DOCTOR_REGION"
  [ -n "$DOCTOR_GCP" ] || stop "fugaro doctor --json named no gcp_project for $CHECKOUT (it answered project '${DOCTOR_NAME:-none}'): the runs bucket is named after the project the checkout's config carries"
  if [ -n "$GCP_PROJECT" ] && [ "$GCP_PROJECT" != "$DOCTOR_GCP" ]; then
    stop "--gcp-project names ${GCP_PROJECT} and the checkout's own project is ${DOCTOR_GCP}: the run's record is read out of the project the checkout belongs to, so the two have to be the same"
  fi
  GCP_PROJECT=$DOCTOR_GCP
  # The region is the installation's own, held to --region the way the project
  # is: it is the Cloud Run region the run goes out in, so a region that is not
  # the installation's reads another installation's run.
  if [ -n "$REGION" ] && [ -n "$DOCTOR_REGION" ] && [ "$REGION" != "$DOCTOR_REGION" ]; then
    stop "--region names ${REGION} and the checkout's own installation is in ${DOCTOR_REGION} (fugaro doctor --json): the run this check launches goes out in the installation's own region, so the two have to be the same"
  fi
  if [ -n "$DOCTOR_REGION" ]; then REGION=$DOCTOR_REGION; fi
  [ -n "$REGION" ] || stop "fugaro doctor --json named no region for $CHECKOUT and --region was not given: the run this check follows is the installation's own, and its region is what names it"
  [ -n "$BUCKET" ] || BUCKET="fugaro-runs-${GCP_PROJECT}"
  fact installation PASS "the checkout belongs to ${GCP_PROJECT} (${REGION}), and the run this check launches goes out there with its record read out of gs://${BUCKET}/runs/<slug>/<run>/result.json — the project and region are the checkout's own fugaro doctor --json answer, not a default"
}

step_version() {
  local v=""
  v=$("$FUGARO_BIN" version 2>/dev/null | head -n 1 || true)
  fact version PASS "${v:-fugaro version printed nothing} — the build this check drives: whether the chain serves a Gemini model on Vertex and what the record holds are the ones you installed"
}

step_mode() {
  say "reading the caps: fugaro budget show --json --repo ${REPO_NAME} (in $CHECKOUT)"
  local rc=0
  (cd "$CHECKOUT" && "$FUGARO_BIN" budget show --json --repo "$REPO_NAME") >"$SCRATCH/budget.json" 2>"$SCRATCH/budget.err" || rc=$?
  if [ "$rc" != 0 ]; then
    stop "fugaro budget show --json --repo ${REPO_NAME} failed in $CHECKOUT (exit $rc): $(head -c 300 "$SCRATCH/budget.err" | oneline) — the mode says whether the money is settled, and the per-run cap is what the run's money is settled against"
  fi
  local mode
  mode=$(jget "$SCRATCH/budget.json" mode)
  if [ "$mode" != "enforce" ]; then
    fact mode FAIL "the project's budget mode is '${mode:-unset}' and this check measures a run whose money is settled against its cap: on an 'observe' project the spend is written down and not enforced, so U8's priced half cannot be read here. Set the mode with 'fugaro budget mode enforce' and run the check again"
    stop "the project's budget mode is not enforce"
  fi
  # --repo narrows the listing to this checkout's own repository, so the row read
  # here is ITS cap: without it a multi-repository installation's first capped row
  # would be reported as this repository's and the settled row would pass falsely.
  local cap rc2=0
  cap=$(trap exit ERR; python3 - "$SCRATCH/budget.json" <<'PY'
import json, sys
try:
    doc = json.load(open(sys.argv[1]))
except Exception:
    sys.exit(3)
rows = [r for r in (doc.get("repos") or []) if isinstance(r, dict)]
if not rows:
    print("norow")
    raise SystemExit(0)
r = rows[0]
if r.get("per_run_cap_usd") is None:
    print("nocap")
    raise SystemExit(0)
print("%s|%s" % (r.get("per_run_cap_usd"), r.get("per_run_cap_source") or ""))
PY
) || rc2=$?
  if [ "$rc2" = 3 ]; then
    fact mode FAIL "fugaro budget show --json --repo ${REPO_NAME} printed something this check cannot read as a caps document: $SCRATCH/budget.json"
    stop "the caps listing could not be read"
  fi
  case "$cap" in
  norow)
    fact mode FAIL "fugaro budget show --json --repo ${REPO_NAME} listed no row for ${REPO_NAME}, the repository this checkout's origin remote names: the mode and the per-run cap the run is settled against could not be read for the repository it is charged to"
    stop "the caps listing carries no row for ${REPO_NAME}"
    ;;
  nocap)
    fact mode FAIL "the project enforces its caps and no per-run cap is in force for ${REPO_NAME} (the repository this checkout belongs to): R17 requires one before a chain that names a paid source — Vertex included — may run, and it is the ceiling the money this run spends is settled against. Set one with 'fugaro budget set --repo ${REPO_NAME} --run <usd>' and run the check again"
    stop "no effective per-run cap is set for ${REPO_NAME}"
    ;;
  "")
    fact mode FAIL "fugaro budget show --json --repo ${REPO_NAME} answered about ${REPO_NAME} with no per-run cap figure this check can read: $SCRATCH/budget.json"
    stop "the per-run cap of ${REPO_NAME} could not be read"
    ;;
  esac
  PER_RUN_CAP=${cap%%|*}
  local source=${cap#*|}
  fact mode PASS "the project enforces its caps (mode 'enforce') and ${REPO_NAME}'s own effective per-run cap is \$${PER_RUN_CAP}${source:+ (from ${source})}: the run's money is settled against this cap"
}

step_mapped() {
  say "reading the routing table: fugaro routing ls --json (in $CHECKOUT)"
  local rc=0
  (cd "$CHECKOUT" && "$FUGARO_BIN" routing ls --json) >"$SCRATCH/table.json" 2>"$SCRATCH/table.err" || rc=$?
  if [ "$rc" != 0 ]; then
    stop "fugaro routing ls --json failed in $CHECKOUT (exit $rc): $(head -c 300 "$SCRATCH/table.err" | oneline) — the published table is what routes a Gemini model to the project's Vertex. Is the installed fugaro the release `fugaro update` brought?"
  fi
  local kinds rc2=0
  kinds=$(trap exit ERR; table_chain "$SCRATCH/table.json" "$MODEL") || rc2=$?
  [ "$rc2" = 0 ] || stop "fugaro routing ls --json printed something this check cannot read as a table: $SCRATCH/table.json (C1's shape: entries with a match and a chain of sources)"
  if [ "$kinds" = "nomatch" ]; then
    stop "no entry of the table matches ${MODEL}: R1 refuses a model no entry matches, so no run pinned to it would go out and there is no chain to measure. Put the model in a chain with 'fugaro routing set ${MODEL} vertex', or point --model at a model the table routes"
  fi
  CHAIN_KINDS=$(printf '%s\n' "$kinds" | paste -sd, -)
  case ",${CHAIN_KINDS}," in
  *,vertex,*) ;;
  *)
    fact mapped FAIL "the entry that wins for ${MODEL} names no vertex source (its chain: ${CHAIN_KINDS:-none}), so the service has nothing to serve this model on Vertex and the run below would be served by something else. Every measured model has to win an entry whose chain reaches Vertex (RT1, D3172 — the most specific pattern wins). Put Vertex in that chain ('fugaro routing set <pattern> vertex') and run the check again"
    stop_finding "the entry that wins for ${MODEL} names no vertex source"
    ;;
  esac
  local first=${CHAIN_KINDS%%,*}
  if [ "$first" = "vertex" ]; then
    fact mapped PASS "the entry that wins for ${MODEL} names Vertex as its first source (chain: ${CHAIN_KINDS}), so the run below is served by the project's Vertex unless the source refuses the repository"
  else
    fact mapped PASS "the entry that wins for ${MODEL} names Vertex, at position $(printf '%s' "$CHAIN_KINDS" | awk -F, '{for(i=1;i<=NF;i++) if($i=="vertex") print i}') after ${CHAIN_KINDS%%,vertex*} (chain: ${CHAIN_KINDS}): a source ahead of Vertex that can still serve will serve first, and the served row below says which one really did"
  fi
}

step_runs() {
  cat >"$SCRATCH/task.md" <<'TASK'
# Task: check886 — a coder stage on a Gemini model through Vertex

Read README.md, then add one line to it naming this run as Check 886's Vertex
run, and open a pull request. Read the file before you change it: this run is
measured on the tool call it makes and on the answer it reads back.
TASK
  say "launching ONE run in $CHECKOUT, pinned to ${MODEL} (this spends money, bounded by the repository's per-run cap)"
  local rc=0
  (cd "$CHECKOUT" && "$FUGARO_BIN" run --task-file "$SCRATCH/task.md" --model "$MODEL" --json) \
    >"$SCRATCH/launch.json" 2>"$SCRATCH/launch.err" || rc=$?
  if [ "$rc" != 0 ]; then
    unmeasured runs "the run pinned to ${MODEL} could not be launched (exit $rc): $(head -c 400 "$SCRATCH/launch.err" | oneline). Every row below reads the run's own record, so none of them is measured. The check pins the model with CS10's --model override; a launch REFUSED here names its own fix — a build without that flag, a model no entry matches, a repository with no per-run cap — so read the message and settle it"
    stop "the run could not be launched"
  fi
  RUN_ID=$(jget "$SCRATCH/launch.json" run_id)
  [ -n "$RUN_ID" ] || RUN_ID=$(jget "$SCRATCH/launch.json" id)
  RUN_REF=$(jget "$SCRATCH/launch.json" run)
  [ -n "$RUN_REF" ] || RUN_REF=$RUN_ID
  if [ -z "$RUN_ID" ] || [ -z "$RUN_REF" ]; then
    unmeasured runs "the run was launched but its own answer carries no run id or no ref this check can read: $(head -c 200 "$SCRATCH/launch.json" | oneline)"
    stop "the launch answer carries no run id"
  fi
  say "launched ${RUN_ID} of ${RUN_REF} for ${MODEL}"

  # Follow the run to its end, bounded, and read its own record out of the runs
  # bucket: the record is what says which source served each step, what the
  # stage's own call count was and what the money was, and no view prints those
  # members.
  local waited=0 terminal="" answered=no
  while :; do
    if (cd "$CHECKOUT" && "$FUGARO_BIN" runs ls --json) >"$SCRATCH/runs.json" 2>"$SCRATCH/runs.err"; then
      answered=yes
      local prc=0 got
      got=$(trap exit ERR; python3 - "$SCRATCH/runs.json" "$RUN_ID" <<'PY'
import json, sys
try:
    doc = json.load(open(sys.argv[1]))
except Exception:
    sys.exit(3)
rows = doc if isinstance(doc, list) else (doc.get("runs") or [])
if not isinstance(rows, list):
    sys.exit(3)
for r in rows:
    if not isinstance(r, dict):
        continue
    ref = r.get("run") or ""
    if r.get("run_id") == sys.argv[2] or ref.endswith("/" + sys.argv[2]):
        print("%s|%s" % ("true" if r.get("terminal") is True else "false", r.get("outcome") or ""))
        break
PY
) || prc=$?
      if [ "$prc" = 3 ]; then
        unmeasured runs "fugaro runs ls --json answered something this check cannot read as a run list, so the run ${RUN_ID} was not followed to its end: $(head -c 200 "$SCRATCH/runs.json" | oneline)"
        stop "the run list is not a document this check can read"
      fi
      terminal=${got%%|*}
      RUN_OUTCOME=${got#*|}
      # The ended signal is the row's `terminal` (runview.Row.Terminal), not its
      # outcome: a run in flight already answers an outcome — `none`, written at
      # bootstrap — so breaking on a non-empty outcome reads the record while the
      # run is still spending and prints a false FAIL. The outcome is only what
      # the row below prints.
      if [ "$terminal" = true ]; then break; fi
    fi
    if [ "$waited" -ge "$WAIT_SECONDS" ]; then break; fi
    sleep "$POLL_SECONDS"
    waited=$((waited + POLL_SECONDS))
  done
  if [ "$terminal" != true ]; then
    if [ "$answered" = no ]; then
      unmeasured runs "fugaro runs ls --json never answered in $CHECKOUT, so the run ${RUN_ID} was not followed to its end and its record was not read: $(head -c 300 "$SCRATCH/runs.err" | oneline)"
    else
      unmeasured runs "the run ${RUN_ID} is still not terminal after this check's own wait of ${WAIT_SECONDS}s: whether Vertex served its coder stage is NOT measured. Read it yourself ('fugaro watch', then the run's own record) and record the outcome in the register's section"
    fi
    stop "the run did not reach a terminal outcome inside the check's wait"
  fi
  say "reading the run's own record: gcloud storage cat gs://${BUCKET}/runs/${RUN_REF}/result.json"
  local rc2=0
  gcloud storage cat "gs://${BUCKET}/runs/${RUN_REF}/result.json" --project="$GCP_PROJECT" \
    >"$SCRATCH/record.json" 2>"$SCRATCH/record.err" || rc2=$?
  if [ "$rc2" != 0 ]; then
    unmeasured runs "the run ${RUN_ID} ended as '${RUN_OUTCOME:-unknown}' and its record could not be read from gs://${BUCKET}/runs/${RUN_REF}/result.json (exit $rc2): $(head -c 300 "$SCRATCH/record.err" | oneline). Every row below is read off that record, so none of them is measured"
    stop "the run's record could not be read"
  fi
  fact runs PASS "the run ${RUN_ID} (${RUN_REF}) was launched in ${CHECKOUT} pinned to ${MODEL}, followed to its end (outcome '${RUN_OUTCOME:-unknown}') and its own record read out of gs://${BUCKET}/runs/${RUN_REF}/result.json"
}

# The coder stage's row of the record, printed as `name|model|usd|notional|kind|source name|calls|agents|fallback`.
coder_row() {
  local facts
  facts=$(trap exit ERR; record_facts "$SCRATCH/record.json") || return 1
  printf '%s\n' "$facts" | grep -m1 '^stage|coder|' || true
}

step_served() {
  local row rc=0
  row=$(trap exit ERR; coder_row) || rc=$?
  if [ "$rc" != 0 ]; then
    unmeasured served "the run's record is not a JSON document this check can read as a run record: $SCRATCH/record.json"
    stop "the record could not be read as a record"
  fi
  if [ -z "$row" ]; then
    fact served FAIL "the run's record carries no coder stage (the stages it read: $(record_facts "$SCRATCH/record.json" | grep '^stage|' | cut -d'|' -f2 | paste -sd, -)), so the stage U8 is about was never run and nothing is measured. Read the run yourself ('fugaro watch', then the record in this run's scratch directory) and record what happened in the register's section"
    return 0
  fi
  local model usd notional kind sname fallback
  IFS='|' read -r _ _ model usd notional kind sname _ _ fallback <<<"$row"
  fallback=${fallback#fallback=}
  local bad=""
  [ "$kind" = "vertex" ] || bad="it was served by '${kind:-nothing}'${sname:+ (source '${sname}')}"
  if [ -n "$sname" ]; then
    bad="${bad}${bad:+; }the source's name is '${sname}', and a Vertex source names no pool and no provider"
  fi
  if [ "$model" != "$MODEL" ]; then
    bad="${bad}${bad:+; }the stage's model is '${model:-none}' and this check pinned ${MODEL}"
  fi
  if [ "$fallback" = true ]; then
    bad="${bad}${bad:+; }the stage fell back off the chain's first source at least once"
  fi
  if [ -n "$bad" ]; then
    fact served FAIL "the coder stage was NOT served by the project's Vertex: ${bad}. The record's stages[].source is the service's own answer (CS8), and the run pinned to ${MODEL} was routed to Vertex by the table row above (chain: ${CHAIN_KINDS:-none}) — so the chain, the admission of ${REPO_NAME} to that source or the mapping of the model onto Vertex is what to read. The record is in this run's scratch directory"
    return 0
  fi
  fact served PASS "the coder stage was served by the project's Vertex, read off the run's own record (stages[].source, CS8): kind '${kind}', no source name, the stage's model '${model}' — the one this check pinned — and no fallback"
}

step_harness() {
  # U8's own question. A translated answer the agent's harness could not read
  # ends the stage: a tool call it did not recognise is one model call and a
  # stop, and a stream it could not parse is an error. Two or more model calls in
  # one stage therefore means the harness read the answer Vertex's Google
  # publisher gave, took the tool call in it, ran the tool and asked again with
  # the result — which is exactly what GV2's translation exists to make possible.
  local row rc=0
  row=$(trap exit ERR; coder_row) || rc=$?
  if [ "$rc" != 0 ] || [ -z "$row" ]; then
    fact harness FAIL "the coder stage's own call count could not be read (the row above says why), so whether the harness read Vertex's answer is NOT measured: U8 rests on this row"
    return 0
  fi
  local calls agents
  IFS='|' read -r _ _ _ _ _ _ _ calls agents _ <<<"$row"
  calls=${calls#calls=}
  case "$calls" in
  "" | none)
    fact harness UNVERIFIED "the coder stage's record carries no call count (calls is absent), so whether the harness read Vertex's answer is NOT measured here: an oauth or otherwise un-gatewayed stage has no call count, and U8 rests on this row. Read the stage's own row above and the run's record in this run's scratch directory, and settle it by hand"
    return 0
    ;;
  esac
  case "$calls" in
  *[!0-9]*)
    fact harness UNVERIFIED "the coder stage's call count is '${calls}', which is not a figure this check can read"
    return 0
    ;;
  esac
  if [ "$calls" -lt 2 ]; then
    fact harness FAIL "the coder stage made ${calls} model call(s), and one call cannot have been a tool round trip: the harness either did not take the tool call out of Vertex's translated answer or could not read the stream it arrived on, which is U8's own finding. A translated answer the harness accepted ends the stage only after the tool it asked for ran and its result was sent back, so TWO OR MORE calls is what this row needs. Read the run's own record (in this run's scratch directory) and the translation's fixtures in internal/credsvc before concluding"
    return 0
  fi
  local note=""
  [ "$agents" = none ] || note=", with ${agents#agents=} sub-agent tool call(s) in the stage's stream"
  fact harness PASS "the coder stage made ${calls} model calls in one stage, so the harness read what Vertex answered, took the tool call in it, ran the tool and asked again with its result${note}: that is the tool-call-and-streamed-answer round trip U8 is about. What this row does NOT prove on its own is the streaming itself — a streaming fault that still left a parseable answer would read the same here — so read the stage's call count together with the served row above and, when in doubt, the run's own log"
}

step_priced() {
  local facts rc=0
  facts=$(trap exit ERR; record_facts "$SCRATCH/record.json") || rc=$?
  if [ "$rc" != 0 ]; then
    fact priced FAIL "the run's record could not be read, so the coder stage's money is NOT measured: $SCRATCH/record.json"
    return 0
  fi
  local row money notional source total
  row=$(printf '%s\n' "$facts" | grep -m1 '^stage|coder|' || true)
  IFS='|' read -r _ _ _ money notional _ _ _ _ _ <<<"$row"
  source=$(printf '%s\n' "$facts" | sed -n 's/^cost|[^|]*|\([^|]*\)|.*/\1/p' | head -n 1)
  total=$(printf '%s\n' "$facts" | sed -n 's/^cost|[^|]*|[^|]*|\([^|]*\)|.*/\1/p' | head -n 1)
  local ok=yes
  case "$money" in "" | 0 | 0.0 | 0.00) ok=no ;; esac
  if [ "$source" != "gateway" ]; then ok=no; fi
  if [ "$ok" = yes ]; then
    fact priced PASS "the coder stage's Vertex calls carry real money priced by the gateway (\$${money} on the stage, cost.model_source 'gateway', the run's model spend \$${total:-none}): a Vertex call nobody priced is money the caps never see"
    return 0
  fi
  fact priced FAIL "the coder stage was served by Vertex and its calls were not priced as real money: the stage's model_usd is '${money:-none}'${notional:+ and its model_notional_usd is \$${notional} — a NOTIONAL figure, which is what a call the gateway cannot price is written down as}, the record's cost.model_source is '${source:-none}' and its model spend is \$${total:-none}. CS4 has the gateway price and settle a Vertex call exactly as it does a key call, and CS8 has the ledger price by the model that served"
}

step_settled() {
  local facts rc=0
  facts=$(trap exit ERR; record_facts "$SCRATCH/record.json") || rc=$?
  if [ "$rc" != 0 ]; then
    fact settled FAIL "the run's record could not be read, so its spend against its cap is NOT measured: $SCRATCH/record.json"
    return 0
  fi
  local total cap mode
  total=$(printf '%s\n' "$facts" | sed -n 's/^cost|[^|]*|[^|]*|\([^|]*\)|.*/\1/p' | head -n 1)
  cap=$(printf '%s\n' "$facts" | sed -n 's/^policy|\([^|]*\)|.*/\1/p' | head -n 1)
  mode=$(printf '%s\n' "$facts" | sed -n 's/^policy|[^|]*|\(.*\)$/\1/p' | head -n 1)
  [ -n "$cap" ] || cap=$PER_RUN_CAP
  local ok
  ok=$(python3 -c 'import sys
try:
    total, cap = float(sys.argv[1]), float(sys.argv[2])
except Exception:
    print("no")
    sys.exit(0)
print("yes" if cap > 0 and total <= cap else "no")' "${total:-}" "${cap:-}")
  if [ "$ok" = yes ] && [ "$mode" = "enforce" ]; then
    fact settled PASS "the run's spend (\$${total}) is against its own per-run cap of \$${cap}, on an enforcing project (policy.effective.per_run_usd, mode ${mode}) — R17 puts the money a paid source spends against the run's cap"
    return 0
  fi
  fact settled FAIL "the run's spend was not settled against its own per-run cap: the record's cost.total_usd is '${total:-none}' against a per-run cap of '${cap:-none}' (policy.effective mode '${mode:-none}'; the cap row above read \$${PER_RUN_CAP} for ${REPO_NAME}). R17 puts the money a paid source spends against the run's cap, and the record's policy.effective is what says which cap that was"
}

# --------------------------------------------------------------------- the plan
plan() {
  say "CHECK 886 plan (dry run: nothing below is run, and no row in the block was measured)"
  say "  [read] git -C <checkout> rev-parse --show-toplevel, the checkout's fugaro.yaml, and its origin remote — the owner/name the run below is charged to and whose cap is read (default model: ${MODEL})"
  say "  [network, read] fugaro doctor --json (in <checkout>) — the project, the region and the runs bucket every call below is scoped to (they are the installation's own, and what it answers is held to the belong guard too)"
  say "  [network, read] fugaro budget show --json --repo <owner/name> — the mode (enforce, R17) and THAT repository's effective per-run cap"
  say "  [network, read] fugaro routing ls --json — the entry that wins for ${MODEL} (RT1, D3172) and whether its chain names a vertex source"
  say "  [network, ONE PAID RUN] fugaro run --task-file <a task this check writes> --model ${MODEL} --json (in <checkout>), then fugaro runs ls --json polled until it is terminal, then gcloud storage cat gs://<bucket>/runs/<slug>/<run>/result.json — the record whose stages[].source, stages[].calls, model_usd and policy.effective the rows below read. The run costs its model spend, bounded by the repository's per-run cap"
  say "  [nothing created] no policy is published, no record is written and no credential is minted for anyone; the run it launches is left to end on its own"
  local key
  for key in checkout installation version mode mapped runs served harness priced settled; do
    fact "$key" INFO "planned: a real run measures this row; --dry-run did not"
  done
  # The belong row is not planned: the guard really ran on what you typed. What a
  # real run adds is doctor's own answer, which the dry run never reads.
  BELONG_VERDICT=INFO
  BELONG_DETAIL="the guard ran on what you typed (--installation ${INSTALLATION:-<unset>}, --gcp-project ${GCP_PROJECT:-<unset>}, --region ${REGION:-<unset>}) and passed it; --dry-run read no fugaro doctor --json, so the checkout's own answer is the part a real run adds to this row"
  fact dry-run PASS "the plan was printed and nothing was run: no launch, no cloud call and no model call"
}

# The block's shape does not depend on how far the run got: the keys below are
# printed in this order whatever happened, one that was never reached reads
# `FAIL — not reached`, and any other recorded key follows in the order the run
# recorded it.
BLOCK_KEYS=(agent-session xtrace belong checkout installation version mode mapped
  runs served harness priced settled restore scratch-removed)

print_block() { # print_block FACTS STATUS — always on the owner's own stdout
  local facts=$1 status=$2
  local key printed=""
  printf '\nCHECK 886 RESULT\n' >&3
  for key in "${BLOCK_KEYS[@]}"; do
    local line
    line=$(printf '%s\n' "$facts" | grep -m1 "^$key|" || true)
    if [ -n "$line" ]; then
      printf 'FACT %s: %s — %s\n' "$key" \
        "$(printf '%s' "$line" | cut -d'|' -f2)" \
        "$(printf '%s' "$line" | cut -d'|' -f3-)" >&3
    else
      printf 'FACT %s: FAIL — not reached (the run stopped before this step)\n' "$key" >&3
    fi
    printed="$printed$key"$'\n'
  done
  printf '%s\n' "$facts" | while IFS='|' read -r key verdict detail; do
    [ -n "$key" ] || continue
    case $'\n'"$printed" in *$'\n'"$key"$'\n'*) continue ;; esac
    printf 'FACT %s: %s — %s\n' "$key" "$verdict" "$detail" >&3
  done
  local verdict=PASS
  case "$status" in
  0) verdict=PASS ;;
  1) verdict=FAIL ;;
  *) verdict=INCOMPLETE ;;
  esac
  printf 'CHECK 886 RESULT: %s (exit %s)\n' "$verdict" "$status" >&3
}

on_signal() {
  if [ "$CLEANUP_RUNNING" = yes ]; then
    owner "cleanup is running, do not press Ctrl-C again"
    return 0
  fi
  owner "interrupted"
  exit 130
}

usage() {
  cat <<'USAGE'
Check 886 — a coder stage runs on a Gemini model through Vertex, with a tool
call and a streamed answer, priced. Run by YOU, after the release that carries
GV4. It launches ONE paid run bounded by the repository's per-run cap and reads
that run's own record out of the runs bucket.

Usage:
  bash scripts/live-checks/check-886-gemini-on-vertex.sh \
    --checkout <the repository's checkout> \
    [--model <the mapped Gemini model to measure>] \
    [--installation <name>] [--gcp-project <project>] [--region <region>] \
    [--bucket <the runs bucket>] [--dry-run]
  bash scripts/live-checks/check-886-gemini-on-vertex.sh --dry-run
  bash scripts/live-checks/check-886-gemini-on-vertex.sh --help

Every row it prints is one criterion of Check 886; the last line of the block is
the verdict and the exit status:

  PASS (exit 0)        every criterion held
  FAIL (exit 1)        a criterion was measured and failed
  INCOMPLETE (exit 2)  the run stopped before it could measure everything
  INCOMPLETE (exit 3)  at least one row reads UNVERIFIED
USAGE
}

# ---------------------------------------------------------------------- inputs
CHECKOUT=${CHECK886_CHECKOUT:-}
MODEL=${CHECK886_MODEL:-google/gemini-3-flash}
INSTALLATION=${CHECK886_INSTALLATION:-}
GCP_PROJECT=${CHECK886_GCP_PROJECT:-}
REGION=${CHECK886_REGION:-}
BUCKET=${CHECK886_BUCKET:-}
DRY_RUN=${CHECK886_DRY_RUN:-}
WAIT_SECONDS=${CHECK886_WAIT_SECONDS:-3600}
POLL_SECONDS=${CHECK886_POLL_SECONDS:-20}
# REPO_NAME and DOCTOR_* are resolved from the checkout itself: the repository
# its origin remote names, and what its own `fugaro doctor --json` answers.
REPO_NAME=
DOCTOR_NAME=
DOCTOR_GCP=
DOCTOR_REGION=
BELONG_VERDICT=
BELONG_DETAIL=

while [ $# -gt 0 ]; do
  case "$1" in
  --help | -h)
    usage
    exit 0
    ;;
  --checkout) [ $# -ge 2 ] || die "--checkout needs the checkout's path"; CHECKOUT=$2; shift 2 ;;
  --model) [ $# -ge 2 ] || die "--model needs the model id"; MODEL=$2; shift 2 ;;
  --installation) [ $# -ge 2 ] || die "--installation needs the installation's name"; INSTALLATION=$2; shift 2 ;;
  --gcp-project) [ $# -ge 2 ] || die "--gcp-project needs the project id"; GCP_PROJECT=$2; shift 2 ;;
  --region) [ $# -ge 2 ] || die "--region needs the Cloud Run region"; REGION=$2; shift 2 ;;
  --bucket) [ $# -ge 2 ] || die "--bucket needs the runs bucket's name"; BUCKET=$2; shift 2 ;;
  --dry-run) DRY_RUN=1; shift ;;
  *) die "unknown argument: $1" ;;
  esac
done

FUGARO_BIN=$(command -v fugaro || true)
[ -n "$FUGARO_BIN" ] || die "Check 886 needs 'fugaro' on PATH: it drives the build you have installed, and it is not there"
# No region default here: the region is the installation's own, read from the
# checkout's `fugaro doctor --json` (--region only has to agree with it). A
# default would follow another installation's run.

main() {
  need_tools
  scratch_up
  trap on_error ERR
  guard_agent
  guard_xtrace
  step_belong
  if [ -n "$DRY_RUN" ]; then
    plan
    return 0
  fi
  step_checkout
  step_installation
  step_version
  step_mode
  step_mapped
  step_runs
  step_served
  step_harness
  step_priced
  step_settled
}

trap finish EXIT
trap on_signal INT TERM HUP
main "$@"
