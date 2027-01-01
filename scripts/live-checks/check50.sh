#!/usr/bin/env bash
# Check 50 — one task run on a Claude model through the Anthropic path and the
# same task through a provider route: what cache_read the routed run's own
# `model call` lines report, and what each run costs (installation fugaro,
# sandbox repository only, never belong).
#
# Plan task KS17 writes this check; its subject is the register's own Check 50,
# and the plan's §9 runs it before release A is cut, with KS20 merging the
# result. Its premise was rewritten by the keys-through-service phase: every
# model key now reaches a run through the credentials service and no job mounts
# one, so the direct run is whatever the service serves a Claude call from, and
# nothing below disables or re-enables a secret version.
#
# What it measures:
#
#   * the installation and the checkout: `fugaro doctor --json` in the sandbox
#     checkout must answer the installation `fugaro` (the GCP project
#     `fugaro-dev`), and the checkout's own origin must be the sandbox
#     repository. Both are ASSERTED, because every write below lands in them —
#     the sandbox checkout, the operator's project config and
#     the published policy — and a `fugaro-dev` shell sitting in another
#     repository's checkout would turn this into a real change on a real
#     repository;
#   * the state before, which the restore puts back: the runs list (no run in
#     flight), the operator's config's `routing:` block, the published policy's
#     own routing member and the one word its absence/presence makes
#     (`no-policy`, `policy-no-routing`, `policy-routing`) and the
#     repository's job environment NAMES — never a value of any of them;
#   * the switch (step 2): the route entry already claims the senior (a hand-
#     written `providers.<route>.models` line: `models add` refuses a Claude ID,
#     D785, so step 2 stops and says the line when it is missing) and its `allow_data_to` names this repository
#     (D1b's written safeguard), the operator's config carries
#     `routing.claude: {via: openrouter, models: [claude-sonnet-5-5]}` and the
#     engine `check50` (senior-review: claude-sonnet-5-5), which the two compared
#     runs are launched with (`--engine`): a run drops every model key of a
#     repository's fugaro.yaml, and an engine beats every other layer. The
#     node is published, and `fugaro budget prices` prices the routed ID. A
#     shared job carries no price table: a run reads prices from the policy.
#     One half without the other routes nothing. The repository config still refuses a `routing:` key of
#     its own (D1a, KnownFields);
#   * the two compared runs (steps 3 and 4), one direct and one routed, the same
#     committing task each, both in the cloud (a local run writes no Cloud
#     Logging line, so `local_runs.max_jobs` is 0 until the check ends): the reviewer stage's own `model call` lines from
#     Cloud Logging — `route` (absent on a direct call, and its absence is the
#     evidence), `serving_model`, `priced_as` and the token counts — and each
#     run's record for `cost.model_usd`. THE NUMBER is the routed run's
#     `cache_read`, recorded first in its own row with the supporting facts
#     beside it. The number is measured only against a baseline: the direct
#     run's reviewer stage made 2 or more model calls with cache_read > 0, or
#     the routed run is not launched. The runner puts the diff in the review
#     prompt, so the task asks for what only other files can show.
#
# Usage:      bash scripts/live-checks/check50.sh --sandbox <the sandbox repository checkout>
#             bash scripts/live-checks/check50.sh --sandbox <path> --dry-run
#             bash scripts/live-checks/check50.sh --help
# Needs:      bash, mktemp, date, python3 (every `--json` document is read with
#             it, and so is the routing-key probe written into the checkout),
#             git (the repository's name and the checkout's state), gcloud
#             (authenticated as YOU and able to read Cloud Run, Cloud Logging
#             and the runs bucket) and fugaro (the release that carries the
#             routing switch and the credentials service).
# Where:      your own machine, the installation `fugaro` (GCP project
#             `fugaro-dev`) and the sandbox repository only, at your own
#             terminal: a coding agent's session is refused by name, and so is
#             anything naming belong.
# Creates:    three billable sandbox runs (two compared, one restore) and it
#             writes real configuration: the operator's project config (the allow-list, the switch, the engine), the published policy node, the sandbox
#             checkout's `fugaro.yaml` (a routing-key probe), and the repository's job
#             environment through `fugaro update`. Every one of them is
#             put back by step 5 — the checkout's file from HEAD, that file
#             having been read with no uncommitted change in it before anything
#             was written (a checkout whose `fugaro.yaml` is dirty is refused
#             rather than written and discarded), and the rest from copies taken
#             before anything was written — and the runs' own branches and pull
#             requests are left for YOU to decline: this check merges nothing.
# Costs:      real money on both sides of the comparison — Anthropic tokens on
#             the direct run and provider credit on the routed one. The pass of
#             2026-12-28 recorded model_usd 0.16 (direct) and 0.01 (routed), with
#             one reviewer call each; expect under 1 USD now (an estimate).
# Runs:       by YOU. No agent runs any step of it: what it measures is a live
#             installation, a live policy and live model calls, and it spends
#             money and writes configuration to measure them. Its own test
#             (check50_test.sh) drives it against fake tools only.
# Cleanup:    the scratch directory, removed from the exit trap even on a failed
#             assertion or a Ctrl-C — and with it every record this attempt made,
#             which is what keeps one attempt's policy state from being read as
#             the next one's (the register's own one-attempt rule). A run that
#             stops early puts the config, the checkout's file and the policy back
#             from the trap, and says what is still published and the one command
#             that drops it.
# Output:     progress on stderr, the owner-facing commands' own output on the
#             terminal, and ONE block on stdout headed CHECK 50 RESULT, then
#             CHECK 50 RESULT END (exit N). Exit 0: every criterion held. 1: a
#             criterion did not hold, or a guard stopped the run. 2: the check
#             could not measure — a tool is missing, the checkout is not the
#             sandbox's, the installation is not fugaro, a read did not answer,
#             or a run's reviewer stage produced no `model call` line at all. A
#             key the run never reached reads `FAIL — not reached`.
#
# Knobs (all CHECK50_*): DRY_RUN, KEEP_SCRATCH, SANDBOX (the path; the one value
# with no default, because the check writes in it), PROJECT (fugaro), GCP_PROJECT
# (fugaro-dev), REGION (us-east5), REPO (edgeappinc/fugarosandbox), ROUTE
# (openrouter), WORKFLOW, CLAIM_ID (anthropic/claude-sonnet-5.5), PIN_ID
# (claude-sonnet-5-5), TASK and TASK50 (what the runs carry),
# RUN_TIMEOUT_SECONDS (3600), POLL_SECONDS (15), CLI_TIMEOUT_SECONDS (180),
# LAUNCH_TIMEOUT_SECONDS (600) and LOG_VIEW (the Cloud Logging scope the calls
# are read with).
set -Eeuo pipefail

# No xtrace, whatever the shell it was started from had: this check reads log
# lines and a job environment, and a trace of it is a second copy of every call
# it makes, on the terminal a person is reading.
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

stop() {
  fact aborted FAIL "$1"
  owner "stopped: $1"
  exit 1
}

FACTS_FILE=""
fact() { # fact KEY PASS|FAIL|INFO "detail"
  [ -n "$FACTS_FILE" ] || return 0
  printf '%s|%s|%s\n' "$1" "$2" "$3" >>"$FACTS_FILE"
}

# unmeasured: a row the check could NOT measure, for a reason that is not a
# finding about the code. The row reads FAIL in the block — it is not a pass —
# and the check ends as one that could not measure (exit 2).
UNMEASURED_KEYS=""
unmeasured() { # unmeasured KEY "detail"
  fact "$1" FAIL "$2"
  UNMEASURED_KEYS="${UNMEASURED_KEYS:+$UNMEASURED_KEYS }$1"
}

on_error() {
  trap - ERR
  local line=${BASH_LINENO[0]:-?}
  say "an internal error ended this check at line $line"
  exit 2
}

need_tools() {
  command -v bash >/dev/null 2>&1 || die "Check 50 needs bash"
  local t
  for t in mktemp date python3 git gcloud fugaro; do
    command -v "$t" >/dev/null 2>&1 || die "Check 50 needs '$t' and it is not on PATH"
  done
}

# ------------------------------------------------------------- scratch + trap
SCRATCH=""
SCRATCH_MARKER=".chk50-mine"
SCRATCH_REMOVED=no
FACTS_CAPTURED=""
CLEANUP_RUNNING=no
RESTORE_VERDICT=""
RESTORE_NOTE=""
GCP_PROJECT=""
REGION_USED=""
REPO=""
SANDBOX_REAL=""
CONFIG_PATH=""
LOCAL_CONFIG=""
STATE_WORD=""
ROUTE_FOUND=""
CLAIM_PRICED=""
CONFIG_WRITTEN=no
ENGINE_WRITTEN=no
ENGINE=check50
CHECKOUT_TOUCHED=no
ENV_WRITTEN=no
PUBLISHED=no
PREMISES=yes
RESTORED=no
RUN_ID=""
NO_BASELINE=""
RUN_REF=""
RUN_STATUS=""
RUN_STAGE=""
RUN_OUTCOME=""
EXECUTION=""

scratch_up() {
  SCRATCH=$(mktemp -d "${TMPDIR:-/tmp}/chk50.XXXXXXXX") || die "Check 50 cannot make a scratch directory"
  chmod 700 "$SCRATCH"
  : >"$SCRATCH/$SCRATCH_MARKER"
  FACTS_FILE="$SCRATCH/facts"
  : >"$FACTS_FILE"
  say "scratch directory: $SCRATCH (mode 0700, removed at the end with every record this attempt made)"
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
    say "CHECK50_KEEP_SCRATCH is set: $SCRATCH is kept (the runs' records and the restore's transcript are in it)"
    return 0
  fi
  rm -rf "$SCRATCH" 2>/dev/null || true
  if [ ! -e "$SCRATCH" ]; then SCRATCH_REMOVED=yes; fi
}

# The reader. A live check on the owner's machine has python3 and no jq, and the
# shapes here are nested enough that grep would answer a field the day the
# document is re-wrapped. Every query prints `key=value` lines or `\t`-separated
# rows.
#
# The calls query is the one that matters most: the gateway emits `route` ONLY
# for a call that went to a provider, and an empty one IS the Anthropic upstream
# (internal/gateway/forward.go, internal/gateway/log.go), so a direct call's
# line carries no `route` attribute AT ALL and that absence — not a missing
# field — is the evidence this check reads.
write_reader() {
  cat >"$SCRATCH/read.py" <<'PY'
import json
import sys


def load(path):
    try:
        with open(path) as fh:
            return json.load(fh)
    except (OSError, ValueError):
        sys.exit(2)


def text(value):
    return "" if value is None else str(value)


def num(value):
    try:
        return float(value)
    except (TypeError, ValueError):
        return 0.0


def tokens(value):
    return int(num(value))


def compact(value):
    return json.dumps(value, sort_keys=True, separators=(",", ":"))


def container_env(doc):
    """The first container's env of a Cloud Run job: the deployment's own shape,
    tried at the two depths a job and an execution are read at."""
    for path in (("spec", "template", "spec", "template", "spec"),
                 ("spec", "template", "spec")):
        node = doc
        for key in path:
            node = node.get(key) if isinstance(node, dict) else None
            if node is None:
                break
        if isinstance(node, dict) and isinstance(node.get("containers"), list):
            if node["containers"]:
                return node["containers"][0]
    return {}


def env_names(container):
    """The NAMES of a container's environment, and nothing else: a value here is
    a credential (FUGARO_FIREBASE_API_KEY, a provider key) and the only value
    this check ever reads is none of them."""
    out = []
    for entry in (container.get("env") or []) if isinstance(container, dict) else []:
        name = text(entry.get("name")) if isinstance(entry, dict) else ""
        if name and name not in out:
            out.append(name)
    return out


what = sys.argv[1]
doc = load(sys.argv[2])

if what == "doctor":
    project = doc.get("project") or {}
    print("gcp_project=%s" % text(project.get("gcp_project")))
    print("region=%s" % text(project.get("region")))
    print("name=%s" % text(project.get("name")))
elif what == "launch":
    print("run_id=%s" % text(doc.get("run_id")))
    print("repo=%s" % text(doc.get("repo")))
    print("status=%s" % text(doc.get("status")))
elif what == "rows":
    rows = doc.get("runs") or []
    print("count=%d" % len(rows))
    for row in rows:
        print("row\t%s\t%s\t%s\t%s\t%s" % (
            text(row.get("run_id")),
            text(row.get("status")),
            "true" if row.get("terminal") else "false",
            text(row.get("stage")),
            text(row.get("run")),
        ))
elif what == "record":
    cost = doc.get("cost") or {}
    print("run_id=%s" % text(doc.get("run_id")))
    print("status=%s" % text(doc.get("status")))
    print("stage=%s" % text(doc.get("stage")))
    print("outcome=%s" % text(doc.get("outcome")))
    print("execution=%s" % text(doc.get("execution")))
    print("model_usd=%s" % text(cost.get("model_usd", 0)))
    print("total_usd=%s" % text(cost.get("total_usd", 0)))
    print("reported_usd=%s" % text(cost.get("reported_usd", 0)))
    print("unreported_calls=%s" % text(cost.get("unreported_calls", 0)))
    print("route_by=%s" % ";".join(sorted((cost.get("route_by") or {}).keys())))
elif what == "show":
    # `fugaro runs show RUN --json` (RS1): the run by id, never out of a listing,
    # so a run a reindex left out of `runs ls` is still read. `status` is the same
    # judgement `runs ls` makes and `outcome` is absent while the run is going.
    print("status=%s" % text(doc.get("status")))
    print("outcome=%s" % text(doc.get("outcome")))
    print("run=%s" % text(doc.get("run")))
elif what == "project":
    policy = doc.get("policy")
    if policy is None:
        state = "no-policy"
        routing = ""
        routes_claude = "false"
    else:
        routing_node = policy.get("routing")
        if routing_node is None:
            state = "policy-no-routing"
            routing = ""
            routes_claude = "false"
        else:
            state = "policy-routing"
            routing = compact(routing_node)
            claude = (routing_node or {}).get("claude") or {}
            routes_claude = "true" if claude.get("via") not in (None, "", "direct") else "false"
    print("project=%s" % text(doc.get("project")))
    print("state=%s" % state)
    print("routing=%s" % routing)
    print("routes_claude=%s" % routes_claude)
    print("running=%d" % len(doc.get("running_now") or []))
    print("engines=%s" % ",".join(sorted((policy or {}).get("engines") or {})))
    if policy is not None:
        print("sources=%s" % ";".join([text(s) for s in (policy.get("sources") or [])]))
elif what == "models":
    want = sys.argv[3]
    routes = doc.get("routes") or []
    models = doc.get("models") or []
    claim_route = ""
    for route in routes:
        if want in (route.get("models") or []):
            claim_route = text(route.get("name"))
            break
    allow = ""
    open_to_all = "false"
    if claim_route:
        for route in routes:
            if text(route.get("name")) == claim_route:
                allow = ",".join([text(a) for a in (route.get("allow_data_to") or [])])
                open_to_all = "true" if route.get("open_to_every_repo") else "false"
    priced = "no"
    source = ""
    for entry in models:
        if text(entry.get("id")) == want:
            if num(entry.get("input_per_m")) > 0 and num(entry.get("output_per_m")) > 0:
                priced = "yes"
            source = text(entry.get("source"))
            break
    print("routes=%s" % ",".join([text(r.get("name")) for r in routes]))
    print("kinds=%s" % ",".join(["%s:%s" % (text(r.get("name")), text(r.get("kind"))) for r in routes]))
    print("claim_route=%s" % claim_route)
    print("claim_allow=%s" % allow)
    print("claim_open_to_all=%s" % open_to_all)
    print("claim_priced=%s" % priced)
    print("claim_source=%s" % source)
    print("claimed_ids=%s" % ",".join([m for r in routes for m in (r.get("models") or [])]))
elif what == "calls":
    stage_filter = sys.argv[3] if len(sys.argv) > 3 else ""
    rows = doc if isinstance(doc, list) else []
    stats = {"count": 0, "routed": 0, "noroute": 0, "served": [], "priced": [],
             "cache_read": 0, "cache_write_5m": 0, "in": 0, "out": 0,
             "charged": 0, "stages": [], "models": [], "routes": [], "errors": [], "refused": [], "refused_routed": 0}
    for entry in rows:
        if not isinstance(entry, dict):
            continue
        payload = entry.get("jsonPayload") or {}
        if not payload:
            continue
        if (payload.get("message") or "") != "model call":
            continue
        stage = text(payload.get("stage"))
        if stage_filter and stage != stage_filter:
            continue
        # A call that was not answered 200 reached no model, whatever route it names.
        if payload.get("status") != 200:
            code = text(payload.get("status")) or "none"
            if text(payload.get("route")):
                stats["refused_routed"] += 1
            if code not in stats["refused"]:
                stats["refused"].append(code)
            continue
        stats["count"] += 1
        if stage and stage not in stats["stages"]:
            stats["stages"].append(stage)
        model = text(payload.get("model"))
        if model and model not in stats["models"]:
            stats["models"].append(model)
        route = text(payload.get("route"))
        if route:
            stats["routed"] += 1
            if route not in stats["routes"]:
                stats["routes"].append(route)
        else:
            stats["noroute"] += 1
        served = text(payload.get("serving_model")) or model
        if served and served not in stats["served"]:
            stats["served"].append(served)
        if payload.get("priced_as") and payload["priced_as"] not in stats["priced"]:
            stats["priced"].append(text(payload["priced_as"]))
        stats["cache_read"] += tokens(payload.get("cache_read"))
        stats["cache_write_5m"] += tokens(payload.get("cache_write_5m"))
        stats["in"] += tokens(payload.get("in"))
        stats["out"] += tokens(payload.get("out"))
        stats["charged"] += tokens(payload.get("charged_micros"))
        if payload.get("error_type") and payload["error_type"] not in stats["errors"]:
            stats["errors"].append(text(payload["error_type"]))
    print("count=%d" % stats["count"])
    print("refused=%s" % ";".join(stats["refused"]))
    print("refused_routed=%d" % stats["refused_routed"])
    print("routed=%d" % stats["routed"])
    print("noroute=%d" % stats["noroute"])
    print("served=%s" % ";".join(stats["served"]))
    print("priced=%s" % ";".join(stats["priced"]))
    print("cache_read=%d" % stats["cache_read"])
    print("cache_write_5m=%d" % stats["cache_write_5m"])
    print("tokens_in=%d" % stats["in"])
    print("tokens_out=%d" % stats["out"])
    print("charged_micros=%d" % stats["charged"])
    print("stages=%s" % ";".join(stats["stages"]))
    print("models=%s" % ";".join(stats["models"]))
    print("routed_routes=%s" % ";".join(stats["routes"]))
    print("errors=%s" % ";".join(stats["errors"]))
elif what == "jobs":
    # The repository's own jobs, matched the way this installation writes them:
    # by the fugaro_repo label (the slug and its hash) and by the FUGARO_REMOTE
    # the job carries. The first match is the job this check reads; when nothing
    # matches, the first job of the list is read and the row says so.
    rows = doc if isinstance(doc, list) else []
    want = sys.argv[3] if len(sys.argv) > 3 else ""
    slug = want.lower().replace("/", "-") if want else ""
    chosen = None
    first = None
    for row in rows:
        if not isinstance(row, dict):
            continue
        meta = row.get("metadata") or {}
        name = text(meta.get("name"))
        if not name:
            continue
        if first is None:
            first = row
        labels = meta.get("labels") or {}
        label = text(labels.get("fugaro_repo"))
        env = {}
        for entry in (container_env(row).get("env") or []):
            if isinstance(entry, dict):
                name2 = text(entry.get("name"))
                if name2 == "FUGARO_REMOTE":
                    env[name2] = text(entry.get("value"))
        remote = env.get("FUGARO_REMOTE", "")
        owns = "false"
        if slug and label and (label == slug or label.startswith(slug + "-")):
            owns = "true"
        elif want and remote.endswith("/" + want + ".git"):
            owns = "true"
        print("job\t%s\t%s\t%s\t%s" % (name, label, remote, owns))
        if owns == "true" and chosen is None:
            chosen = row
    chosen = chosen if chosen is not None else first
    if chosen is None:
        print("job=")
        print("envs=")
    else:
        print("job=%s" % text((chosen.get("metadata") or {}).get("name")))
        print("envs=%s" % ",".join(sorted(env_names(container_env(chosen)))))
else:
    sys.stderr.write("read.py: unknown query %s\n" % what)
    sys.exit(2)
PY
  chmod 700 "$SCRATCH/read.py"
}

read_json() { # read_json QUERY FILE DEST [ARGS...]
  local query=$1 file=$2 dest=$3
  shift 3
  python3 "$SCRATCH/read.py" "$query" "$file" "$@" >"$dest" 2>"$dest.err"
}

# field FILE KEY — one key of a reader's output. A file a stopped step never
# wrote is not an error: it reads as no value, which is what every caller means.
field() { # field FILE KEY
  [ -f "$1" ] || return 0
  sed -n "s/^$2=//p" "$1" 2>/dev/null | head -n 1
}

# run_status_terminal STATUS: whether the status `runs show` reports is one the
# run will not leave. runview.Join marks a row terminal for every status but
# four (internal/runview/runview.go), so the check switches on exactly them; an
# empty status is nothing read yet and is not terminal either.
run_status_terminal() { # run_status_terminal STATUS
  case "$1" in
  "" | pending | launching | unlaunched | running) return 1 ;;
  *) return 0 ;;
  esac
}

# last_lines FILE: the tail of a command's own error output, for a row that has
# to say what the tool said.
last_lines() { # last_lines FILE
  [ -f "$1" ] || return 0
  tail -n 3 "$1" 2>/dev/null | tr '\n' ' ' | sed 's/  */ /g' | head -c 300
}

# pin_set FILE DOTTED.KEY VALUE: one scalar into the sandbox checkout's own
# `fugaro.yaml`. It is a small indentation walk and not a YAML parser on
# purpose: what this check writes and reads there is one leaf under two blocks,
# the file is the owner's and is put back from HEAD by step 5 whatever happens,
# so the reading that has to be right is the one that never rewrites a line it
# was not asked about.
pin_py() {
  python3 - "$@" <<'PY'
import sys

path, dotted, value = sys.argv[1], sys.argv[2], sys.argv[3]
keys = dotted.split(".")


def indent_of(line):
    return len(line) - len(line.lstrip(" "))


def is_key(line, key, indent):
    body = line.strip()
    if not body or body.startswith("#") or ":" not in body:
        return False
    if indent_of(line) != indent:
        return False
    name = body.split(":", 1)[0].strip()
    return name == key


with open(path) as fh:
    lines = fh.read().split("\n")


def find_at(start, key, indent):
    """The line index of `key` at exactly this indent, at or after `start`, or
    None. A sibling at the same indent that is not the key does not end the
    search: the walk is positional, so the key may follow one."""
    for i in range(start, len(lines)):
        if is_key(lines[i], key, indent):
            return i
    return None


def walk():
    """(how many keys resolved, the indent the NEXT key has to be at, and the
    line of the deepest key that resolved — None when none did)."""
    pos = 0
    indent = 0
    found = None
    for i, key in enumerate(keys):
        idx = find_at(pos, key, indent)
        if idx is None:
            return i, indent, found
        found = idx
        if i == len(keys) - 1:
            return len(keys), indent, idx
        indent = indent_of(lines[idx]) + 2
        pos = idx + 1
    return len(keys), indent, found


def write_out():
    body = "\n".join(lines)
    with open(path, "w") as fh:
        fh.write(body if body.endswith("\n") else body + "\n")


depth, indent, idx = walk()

if idx is not None and depth == len(keys):
    lines[idx] = " " * indent + "%s: %s" % (keys[-1], value)
    write_out()
    sys.exit(0)

# The keys the walk could not resolve. When it resolved some, the path goes
# immediately after the last line of the block the deepest one opened — NOT at
# the end of the file, which on a config with a later block would write the pin
# into that later block's nest instead. When it resolved none, the path is a
# block of its own at the end.
missing = keys[depth:]
if idx is None:
    while lines and not lines[-1].strip():
        lines.pop()
    insert_at = len(lines)
    block_indent = indent
else:
    base = indent_of(lines[idx])
    insert_at = idx + 1
    for j in range(idx + 1, len(lines)):
        body = lines[j].strip()
        if body and not body.startswith("#"):
            if indent_of(lines[j]) <= base:
                break
            insert_at = j + 1
    block_indent = indent
block = []
for key in missing[:-1]:
    block.append(" " * block_indent + "%s:" % key)
    block_indent += 2
block.append(" " * block_indent + "%s: %s" % (missing[-1], value))
lines[insert_at:insert_at] = block
write_out()
PY
}

pin_set() { # pin_set FILE DOTTED.KEY VALUE
  pin_py "$1" "$2" "$3"
}

bound_loop() { # bound_loop SECONDS PID
  local secs=$1 pid=$2 ticks=0 max=$(( $1 * 10 ))
  BOUNDED_TIMED_OUT=no
  # A tenth of a second between checks, not a whole one: a command that answers
  # at once still costs a tick, and the fakes the test drives this with are
  # quick enough that a one-second tick was the whole of a case's wall clock.
  while kill -0 "$pid" 2>/dev/null; do
    [ "$ticks" -lt "$max" ] || break
    sleep 0.1
    ticks=$((ticks + 1))
  done
  if kill -0 "$pid" 2>/dev/null; then
    BOUNDED_TIMED_OUT=yes
    kill -TERM "$pid" 2>/dev/null || true
    sleep 2
    kill -KILL "$pid" 2>/dev/null || true
  fi
  BOUNDED_STATUS=0
  wait "$pid" 2>/dev/null || BOUNDED_STATUS=$?
}

# run_bounded SECONDS KEY DIR CMD...: run one command from the directory it has
# to be run in and under a bound. The ERR trap is dropped in the child: this
# check runs commands whose failing exit status is one of its own readings, and
# a trap inherited here would turn each of them into "an internal error".
run_bounded() { # run_bounded SECONDS KEY DIR CMD...
  local secs=$1 key=$2 dir=$3
  shift 3
  ( trap - ERR; cd "$dir" || exit 1; exec "$@" ) >>"$SCRATCH/$key.out" 2>>"$SCRATCH/$key.err" &
  bound_loop "$secs" "$!"
}

# run_tee KEY DIR CMD...: run a command that talks to the person in front of it,
# in the FOREGROUND — its stdin is this shell's, so anything it has to say
# reaches YOU and nothing is answered by this script, and Ctrl-C reaches the
# command itself rather than only the check wrapping it. `fugaro update` and the
# policy publishes are those commands. Output goes to the terminal you started
# this check from (fd 4, the same one `owner` writes to) as it is written, and
# to the scratch directory as this attempt's transcript, while stdout stays what
# it is for: the ONE block.
run_tee() { # run_tee KEY DIR CMD...
  local key=$1 dir=$2
  shift 2
  local st=0
  if ! ( trap - ERR; cd "$dir" || exit 1; exec "$@" ) 2>&1 | tee "$SCRATCH/$key.out" >&4; then
    st=${PIPESTATUS[0]:-1}
  fi
  return "$st"
}

now_epoch() { date -u +%s; }
human_time() { # human_time EPOCH
  date -u -r "$1" '+%Y-%m-%dT%H:%M:%SZ' 2>/dev/null ||
    date -u -d "@$1" '+%Y-%m-%dT%H:%M:%SZ' 2>/dev/null ||
    printf '%s' "$1"
}

# ---------------------------------------------------------------- the guards
guard_xtrace() {
  if [ "$XTRACE_AT_START" = yes ]; then
    stop "this shell is tracing (bash -x). Run it without -x: bash scripts/live-checks/check50.sh --sandbox <the sandbox repository checkout> — the check prints its own RESULT block, so a trace is not needed to report a failure, and a trace would copy a run's log lines to the terminal a second time"
  fi
  fact xtrace PASS "this shell is not tracing, so no trace of this run can copy the model calls, the job environment or the config this check reads to the terminal a second time"
}

guard_agent_session() {
  local marker="" name
  for name in CLAUDECODE CLAUDE_CODE_ENTRYPOINT CLAUDE_CODE_REMOTE CURSOR_AGENT AI_AGENT; do
    if [ -n "${!name:-}" ]; then marker="$name"; break; fi
  done
  if [ -n "$marker" ]; then
    stop "${marker} is set, so this is a coding agent's session: Check 50 writes the operator's routing switch, publishes a policy and spends real money on provider credit, and no agent runs any step of it"
  fi
  fact agent-session PASS "no coding agent's marker is set (CLAUDECODE and the like): this is your own session, which is the one this check is written for"
}

guard_belong() {
  case "${ACCOUNT:-}${REGION}" in
  *belong*) stop "the account or region this check would use names belong: this check is never run there, and nothing here creates, changes or deletes anything of EdgeWeb's or EdgeServer's" ;;
  esac
  fact belong PASS "the region this check reads is ${REGION} and the account it runs as is yours; nothing here names belong, and every write lands in the sandbox repository's own installation"
}

version_row() {
  local v
  v=$("$FUGARO_BIN" version 2>/dev/null | head -n 1 || true)
  fact "fugaro-version" PASS "${v:-fugaro version printed nothing} — this must be a release that carries the routing switch and the credentials service: on an earlier release there is no switch, and the rows below say what they found rather than what should have been there"
}

# step_installation: the premise of every write below. The installation must be
# the sandbox project's, and the checkout must be the sandbox repository's: a
# fugaro-dev shell in another repository's checkout would spend that
# repository's credentials and change its job.
step_installation() {
  if [ ! -d "$SANDBOX" ]; then
    die "--sandbox is not a directory: $SANDBOX (pass the checkout of the sandbox repository)"
  fi
  if [ ! -f "$SANDBOX/fugaro.yaml" ]; then
    die "--sandbox carries no fugaro.yaml: $SANDBOX is not a Fugaro repository's checkout, and every write below lands in it"
  fi
  SANDBOX_REAL=$SANDBOX
  say "reading the installation: fugaro doctor --json, in ${SANDBOX}"
  run_bounded "$CLI_TIMEOUT" doctor "$SANDBOX" "$FUGARO_BIN" doctor --json
  # doctor exits 1 whenever any of its checks is not ok, warnings included, and
  # still prints its document; only a timeout or another status is no answer.
  if [ "$BOUNDED_TIMED_OUT" = yes ] || { [ "$BOUNDED_STATUS" != 0 ] && [ "$BOUNDED_STATUS" != 1 ]; }; then
    unmeasured installation "fugaro doctor --json did not answer in ${SANDBOX} (exit ${BOUNDED_STATUS}): there is no installation whose routing switch this check could write. Its output is in $SCRATCH/doctor.out and $SCRATCH/doctor.err"
    PREMISES=no
    return 0
  fi
  if ! read_json doctor "$SCRATCH/doctor.out" "$SCRATCH/doctor.txt"; then
    unmeasured installation "fugaro doctor --json printed a document this check could not read: what it printed is in $SCRATCH/doctor.out"
    PREMISES=no
    return 0
  fi
  GCP_PROJECT=$(field "$SCRATCH/doctor.txt" gcp_project)
  REGION_USED=$(field "$SCRATCH/doctor.txt" region)
  if [ -z "$GCP_PROJECT" ]; then
    unmeasured installation "fugaro doctor --json answered without a project block: this check cannot say which installation the sandbox checkout belongs to. What it printed is in $SCRATCH/doctor.out"
    PREMISES=no
    return 0
  fi
  if [ "$GCP_PROJECT" != "$GCP_PROJECT_WANT" ]; then
    stop "the checkout at $SANDBOX belongs to the GCP project ${GCP_PROJECT} and Check 50 is written for ${GCP_PROJECT_WANT}: this check writes the routing switch, publishes a policy and rewrites a job's environment, and it does none of that anywhere else"
  fi
  case "$GCP_PROJECT" in
  *belong*) stop "the checkout at $SANDBOX belongs to ${GCP_PROJECT}: this check is never run there" ;;
  esac
  local origin
  origin=$(trap exit ERR; git -C "$SANDBOX" remote get-url origin 2>/dev/null) || origin=""
  # The origin may carry a clone token in its userinfo (CI clones do), and this
  # check prints the repository in its block: the userinfo goes before anything
  # is read or printed.
  origin=$(printf '%s' "$origin" | sed -E 's#//[^@/]*@#//#')
  REPO=$(printf '%s' "$origin" | sed -E 's#^.*[:/]([^/:]+/[^/]+)$#\1#' | sed -E 's#\.git$##')
  case "$REPO" in
  "$REPO_WANT") ;;
  *)
    stop "the checkout at $SANDBOX has origin '${origin:-none}' and Check 50 runs in the sandbox repository (${REPO_WANT}) only: every write below — the checkout's own fugaro.yaml, the operator's config and the policy node — lands in the repository this checkout belongs to, so a checkout of another repository is never the one this check runs in"
    ;;
  esac
  # The routing-key probe is written into this file and put back with `git checkout --
  # fugaro.yaml`, so a change the owner has not committed would be destroyed by
  # step 5 — and the restore would still read PASS, because the empty diff that
  # proves the file is back is the same empty diff a discard leaves. The
  # checkout is read before anything is written instead.
  local dirty
  dirty=$(trap exit ERR; git -C "$SANDBOX" status --porcelain -- fugaro.yaml 2>/dev/null) || dirty=""
  if [ -n "$dirty" ]; then
    stop "${SANDBOX}/fugaro.yaml has uncommitted changes in this checkout (git status --porcelain -- fugaro.yaml reads '${dirty}'): this check writes that file — a routing-key probe — and puts it back from HEAD, which would discard the change and then report the file restored, because the empty diff that proves it is back is the same empty diff the discard leaves. Commit or stash it, or run this check from a clean checkout of the sandbox repository"
  fi
  # An invalid fugaro.yaml launches no run: say so before anything is written.
  run_bounded "$CLI_TIMEOUT" validate-clean "$SANDBOX" "$FUGARO_BIN" validate
  if [ "$BOUNDED_STATUS" != 0 ]; then
    stop "fugaro validate exited ${BOUNDED_STATUS} in ${SANDBOX}, so no run could launch and nothing was written: $(last_lines "$SCRATCH/validate-clean.out") $(last_lines "$SCRATCH/validate-clean.err")"
  fi
  CONFIG_PATH=$HOME/.config/fugaro/projects/${PROJECT}.yaml
  if [ ! -f "$CONFIG_PATH" ]; then
    unmeasured installation "the operator's project config ${CONFIG_PATH} is not a file: routing.claude is written in that file and in no other (D1a), and a project with no config of its own has no provider route and no model_prices to write. Run 'fugaro update' once from a checkout of this installation, or export CHECK50_CONFIG_PATH"
    PREMISES=no
    return 0
  fi
  fact installation PASS "${SANDBOX} is the checkout of ${REPO} on the installation ${PROJECT} (GCP project ${GCP_PROJECT}, region ${REGION_USED:-unknown}), and its operator config is ${CONFIG_PATH}: every write below lands in this installation and in the sandbox repository, never in belong"
}

# step_state_before: what the restore puts back, recorded before anything is
# written. It is also this check's premise: an installation whose senior is
# already priced, with a route entry and a job that names the price table, is
# one the comparison below can be read on.
step_state_before() {
  if [ "$PREMISES" != yes ]; then
    unmeasured state-before "there is no installation and checkout to read a state from: the row above says why"
    return 0
  fi
  say "reading the state before: fugaro runs ls, fugaro project show --json, fugaro models ls --json"
  run_bounded "$CLI_TIMEOUT" project "$SANDBOX" "$FUGARO_BIN" project show --json --project "$PROJECT"
  if [ "$BOUNDED_TIMED_OUT" = yes ] || [ "$BOUNDED_STATUS" != 0 ] || ! read_json project "$SCRATCH/project.out" "$SCRATCH/project.txt"; then
    unmeasured state-before "fugaro project show --json did not answer for the installation ${PROJECT} (exit ${BOUNDED_STATUS}): the published policy's state is what step 5 restores from, so this check cannot run without it. What it printed is in $SCRATCH/project.out and $SCRATCH/project.err"
    PREMISES=no
    return 0
  fi
  STATE_WORD=$(field "$SCRATCH/project.txt" state)
  case "$STATE_WORD" in
  no-policy | policy-no-routing | policy-routing) ;;
  *)
    unmeasured state-before "the published policy's state reads '${STATE_WORD}', not one of the three words step 5 branches on: what it printed is in $SCRATCH/project.out"
    PREMISES=no
    return 0
    ;;
  esac
  cp "$SCRATCH/project.out" "$SCRATCH/policy-before.json"
  # The operator's config: the copy step 5 restores from, checked byte for byte
  # because a copy that failed silently would leave this check's own switch in
  # the file under a message saying it was put back.
  cp "$CONFIG_PATH" "$SCRATCH/operator-config.before" || {
    unmeasured state-before "the operator's config ${CONFIG_PATH} could not be copied into the scratch directory, and step 5 restores it from that copy: what the error was is in the message above"
    PREMISES=no
    return 0
  }
  if ! cmp -s "$CONFIG_PATH" "$SCRATCH/operator-config.before"; then
    unmeasured state-before "${SCRATCH}/operator-config.before is not a byte-for-byte copy of ${CONFIG_PATH}: a copy step 5 cannot trust is one that would restore something the owner never wrote"
    PREMISES=no
    return 0
  fi
  run_bounded "$CLI_TIMEOUT" models "$SANDBOX" "$FUGARO_BIN" models ls --json --project "$PROJECT"
  if [ "$BOUNDED_TIMED_OUT" = yes ] || [ "$BOUNDED_STATUS" != 0 ] || ! read_json models "$SCRATCH/models.out" "$SCRATCH/models.txt" "$CLAIM_ID"; then
    unmeasured state-before "fugaro models ls --json did not answer for the installation ${PROJECT} (exit ${BOUNDED_STATUS}): the route that claims ${CLAIM_ID} and the price it is charged at cannot be read. What it printed is in $SCRATCH/models.out and $SCRATCH/models.err"
    PREMISES=no
    return 0
  fi
  ROUTE_FOUND=$(field "$SCRATCH/models.txt" claim_route)
  CLAIM_PRICED=$(field "$SCRATCH/models.txt" claim_priced)
  run_bounded "$CLI_TIMEOUT" rows "$SANDBOX" "$FUGARO_BIN" runs ls --all --json --project "$PROJECT"
  local running="?"
  if [ "$BOUNDED_STATUS" = 0 ] && read_json rows "$SCRATCH/rows-all.out" "$SCRATCH/rows-all.txt"; then
    running=$(awk -F'\t' '$1 == "row" && $4 == "false" { n++ } END { print n + 0 }' "$SCRATCH/rows-all.txt")
  fi
  say "reading the repository job's environment names"
  read_jobs jobs
  local job=$JOB_NAME envs=${JOB_ENVS:-unread}
  if [ -n "$JOB_ERR" ]; then
    unmeasured state-before "'gcloud run jobs list' for ${GCP_PROJECT} failed: ${JOB_ERR}"
    PREMISES=no
    return 0
  fi
  if [ -z "$job" ]; then
    unmeasured state-before "no job of ${REPO} is in 'gcloud run jobs list' for ${GCP_PROJECT}: the job's environment is what prices the routed ID, and a repository with no job has none to read. Run 'fugaro update' in ${SANDBOX} once, then run this check"
    PREMISES=no
    return 0
  fi
  local routes
  routes=$(field "$SCRATCH/models.txt" routes)
  if [ -z "$routes" ]; then
    unmeasured state-before "the operator's config ${CONFIG_PATH} defines no provider route at all (fugaro models ls --json lists none): the switch sends the senior to the route entry that claims it, and with no entry there is nothing to claim it on. Open a route by hand — providers.<name> with kind, base_url, auth, secret and models, as docs/multi-model.md §2 spells it — then run this check with CHECK50_ROUTE=<name>"
    PREMISES=no
    return 0
  fi
  if [ "$CLAIM_PRICED" != yes ]; then
    unmeasured state-before "the senior ${CLAIM_ID} is not priced in this project (fugaro models ls --json reads claim_priced=${CLAIM_PRICED:-no}, source '$(field "$SCRATCH/models.txt" claim_source)'): the routed run is charged from that row, and a routed run charged from a fallback is not the figure this check records. Price it with 'fugaro models price set ${CLAIM_ID} --input-per-m <in> --output-per-m <out> --project ${PROJECT}' and run it again"
    PREMISES=no
    return 0
  fi
  fact state-before PASS "before anything is written: the installation ${PROJECT} is at GCP project ${GCP_PROJECT} (region ${REGION_USED:-unknown}); the published policy reads ${STATE_WORD} $(field "$SCRATCH/project.txt" routing) and its .policy.routing is Claude-routing=$(field "$SCRATCH/project.txt" routes_claude); fugaro project show --json reports ${running} run(s) not terminal over the project; the operator config ${CONFIG_PATH} is copied byte-for-byte into the scratch directory (cmp -s passed) with routing: $(grep -n 'routing:' "$CONFIG_PATH" 2>/dev/null | head -n 1 || echo 'absent (absent means direct, D1b)'); ${CLAIM_ID} is priced (source '$(field "$SCRATCH/models.txt" claim_source)') and claimed by $(if [ -n "$ROUTE_FOUND" ]; then printf 'route %s' "$ROUTE_FOUND"; else printf 'no route (step 2 stops: the claim is a line you write by hand)'; fi); and the job ${job}'s environment names ${envs:-unread}"
}

# step_switch: step 2. The switch in the operator's config, with the route entry's hand-written claim already there; neither routes on its own — the switch still exists in
# this binary (fugaro project routing set claude, internal/cli/project_routing.go),
# so it is written and read here.
step_switch() {
  if [ "$PREMISES" != yes ]; then
    unmeasured switch "there is no installation in the state this check is about: the rows above say why"
    return 0
  fi
  local route=$ROUTE
  if [ -n "$ROUTE_FOUND" ] && [ "$ROUTE_FOUND" != "$route" ]; then
    route=$ROUTE_FOUND
  fi
  if [ -z "$ROUTE_FOUND" ]; then
    if ! grep -Fq -- ",$route," <<<",$(field "$SCRATCH/models.txt" routes),"; then
      unmeasured switch "this project defines routes $(field "$SCRATCH/models.txt" routes) and ${route} is not one of them: pass the route entry to claim the senior on with CHECK50_ROUTE=<name>, and run the check again"
      PREMISES=no
      return 0
    fi
    unmeasured switch "no route claims ${CLAIM_ID}, and no command writes that claim: fugaro models add refuses a Claude ID (D785), so the claim is one line you write by hand under providers.${route}.models in ${CONFIG_PATH} (an explicit anthropic/<id>, never a pattern; docs/multi-model.md §2): add '- ${CLAIM_ID}' there, then run this check again. The restore puts that file back from its copy, so the line is yours to keep or drop afterwards"
    PREMISES=no
    return 0
  fi
  ROUTE_FOUND=$route
  say "writing the switch: fugaro project routing set claude --via ${route} --models ${PIN_ID}"
  run_bounded "$CLI_TIMEOUT" routing-set "$SANDBOX" "$FUGARO_BIN" project routing set claude \
    --via "$route" --models "$PIN_ID"
  if [ "$BOUNDED_TIMED_OUT" = yes ] || [ "$BOUNDED_STATUS" != 0 ]; then
    unmeasured switch "fugaro project routing set claude --via ${route} --models ${PIN_ID} did not succeed (exit ${BOUNDED_STATUS}): the switch is the other half, and this check writes it in the operator's own config rather than in the checkout (a repository config has no routing key at all, D1a). What it printed is in $SCRATCH/routing-set.err"
    PREMISES=no
    return 0
  fi
  CONFIG_WRITTEN=yes
  # The reviewer is pinned by an engine: a run drops every model key of the
  # repository's fugaro.yaml (config's lifted keys), and an engine named at
  # launch beats every other layer for the craft it sets.
  local estatus=0
  run_tee engine-set "$SANDBOX" "$FUGARO_BIN" engines set "$ENGINE" \
    --craft "senior-review=$PIN_ID" --project "$PROJECT" || estatus=$?
  if [ "$estatus" != 0 ]; then
    unmeasured switch "fugaro engines set ${ENGINE} --craft senior-review=${PIN_ID} exited ${estatus}: without it the reviewer's model is not pinned. What it printed is in $SCRATCH/engine-set.out"
    PREMISES=no
    return 0
  fi
  ENGINE_WRITTEN=yes
  local rstatus=0
  run_tee publish-switch "$SANDBOX" "$FUGARO_BIN" project policy publish --project "$PROJECT" || rstatus=$?
  if [ "$rstatus" != 0 ]; then
    fact switch FAIL "fugaro project policy publish exited ${rstatus} after the switch was written: the publish is what delivers the switch to a run, and a policy that was not published is one no run reads the route from — the check's own switch is (or is not) in ${CONFIG_PATH}, and the runs below would be launched against whatever the node still holds. The last lines it printed are in $SCRATCH/publish-switch.out"
    PREMISES=no
    return 0
  fi
  PUBLISHED=yes
  run_bounded "$CLI_TIMEOUT" project-after "$SANDBOX" "$FUGARO_BIN" project show --json --project "$PROJECT"
  local node_routes="unread" node_routing="unread"
  if [ "$BOUNDED_STATUS" = 0 ] && read_json project "$SCRATCH/project-after.out" "$SCRATCH/project-after.txt"; then
    node_routes=$(field "$SCRATCH/project-after.txt" routes_claude)
    node_routing=$(field "$SCRATCH/project-after.txt" routing)
  fi
  if [ "$node_routes" != true ]; then
    fact switch FAIL "the published node does not route Claude after the check wrote the switch and published it (fugaro project show --json reads .policy.routing=${node_routing:-null}): the runs below would both go direct and the comparison would compare nothing. Read the publish's own output — $SCRATCH/publish-switch.out — and the node with 'fugaro project show --json --project ${PROJECT} | jq .policy.routing'"
    return 0
  fi
  # The repository half of D1a: the checkout's own file has no shape for a
  # routing key, and a config that decodes with KnownFields(true) refuses one
  # rather than ignoring it.
  CHECKOUT_TOUCHED=yes
  pin_set "$SANDBOX/fugaro.yaml" routing.claude.via direct || true
  run_bounded "$CLI_TIMEOUT" validate-repo "$SANDBOX" "$FUGARO_BIN" validate
  local repo_status=$BOUNDED_STATUS repo_out
  repo_out=$(last_lines "$SCRATCH/validate-repo.out")
  git -C "$SANDBOX" checkout -- fugaro.yaml 2>/dev/null || true
  if [ "$repo_status" = 0 ]; then
    fact switch FAIL "with routing.claude.via written into ${SANDBOX}/fugaro.yaml, fugaro validate exited 0: a repository config decodes with KnownFields(true) (internal/config/config.go), so a key the repository's file has no shape for must be REFUSED and not ignored — that refusal is the half of D1a a reader is most likely to assume. What it printed is in $SCRATCH/validate-repo.out"
    return 0
  fi
  if ! grep -q routing "$SCRATCH/validate-repo.out" "$SCRATCH/validate-repo.err" 2>/dev/null; then
    fact switch FAIL "fugaro validate exited ${repo_status} on the routing-key probe without naming routing, so it is not the refusal of that key: ${repo_out}"
    return 0
  fi
  say "reading the price half: fugaro update, then fugaro budget prices"
  run_tee update-switch "$SANDBOX" "$FUGARO_BIN" update --project "$PROJECT" || true
  ENV_WRITTEN=yes
  run_bounded "$CLI_TIMEOUT" prices "$SANDBOX" "$FUGARO_BIN" budget prices --project "$PROJECT"
  if ! grep -Fq -- "$CLAIM_ID" "$SCRATCH/prices.out" 2>/dev/null; then
    fact switch FAIL "fugaro budget prices does not print ${CLAIM_ID}: a routed call would be charged from a fallback"
    return 0
  fi
  fact switch PASS "the route entry ${route} claims ${CLAIM_ID} with allow_data_to naming ${REPO}, the operator config carries the switch via: ${route} --models ${PIN_ID} and the engine ${ENGINE} (senior-review: ${PIN_ID}), and the published node reads .policy.routing=${node_routing}, the checkout refuses a routing: key of its own (fugaro validate exited ${repo_status}: ${repo_out}), and fugaro budget prices prints the ID"
}

# runs_in_the_cloud: a machine that opted into local runs would run the task here,
# where no `model call` line reaches Cloud Logging. cleanup puts the file back.
runs_in_the_cloud() {
  LOCAL_CONFIG=${CONFIG_PATH%.yaml}.local.yaml
  grep -qE '^[[:space:]]+max_jobs:[[:space:]]*[1-9]' "$LOCAL_CONFIG" 2>/dev/null || return 0
  cp "$LOCAL_CONFIG" "$SCRATCH/local-config.before" || return 1
  run_bounded "$CLI_TIMEOUT" local-runs "$SANDBOX" "$FUGARO_BIN" settings set local_runs.max_jobs 0 --project "$PROJECT"
  [ "$BOUNDED_STATUS" = 0 ]
}

# served_the_pin SERVED: every model of the ;-joined list is the pin, or a dated
# snapshot of it.
served_the_pin() { # served_the_pin SERVED
  local m
  [ -n "$1" ] || return 1
  while IFS= read -r m; do
    case "$m" in
    "$PIN_ID" | "$PIN_ID"-2*) ;;
    *) return 1 ;;
    esac
  done <<<"${1//;/$'\n'}"
}

# step_direct_routed: steps 3 and 4 — the same committing task twice, once with
# the switch off and once with it on. The rows are the reviewer stage's own
# lines, read from Cloud Logging because `fugaro logs` prints the stage and the
# message and not the gateway's attributes.
step_direct_routed() {
  if [ "$PREMISES" != yes ]; then
    unmeasured direct-run "there is no claimed route and published switch to run against: the rows above say why, and no run was launched"
    unmeasured routed-run "there is no claimed route and published switch to run against: the rows above say why, and no run was launched"
    return 0
  fi
  runs_in_the_cloud || {
    unmeasured direct-run "'fugaro settings set local_runs.max_jobs 0 --project ${PROJECT}' failed, so the run would be local and write no Cloud Logging line: $SCRATCH/local-runs.err"
    unmeasured routed-run "no baseline: the direct run was not launched"
    return 0
  }
  say "the direct run: the switch written via: direct and published"
  run_bounded "$CLI_TIMEOUT" routing-direct "$SANDBOX" "$FUGARO_BIN" project routing set claude \
    --via direct
  local rstatus=0
  run_tee publish-direct "$SANDBOX" "$FUGARO_BIN" project policy publish --project "$PROJECT" || rstatus=$?
  if [ "$rstatus" != 0 ] || [ "$BOUNDED_STATUS" != 0 ]; then
    unmeasured direct-run "the direct half of step 3 could not be set up: 'fugaro project routing set claude --via direct' answered ${BOUNDED_STATUS} and the publish ${rstatus}. What they printed is in $SCRATCH/publish-direct.out"
    unmeasured routed-run "the direct half of step 3 could not be set up, so the comparison has no baseline: $SCRATCH/publish-direct.out"
    return 0
  fi
  local key=direct
  launch_run "$key" "$TASK50" "$ENGINE" || {
    unmeasured direct-run "$LAUNCH_NOTE"
    unmeasured routed-run "the direct run did not produce a reading, so there is nothing to compare the routed run against"
    return 0
  }
  direct_cache_read=$(field "$SCRATCH/$key-calls.txt" cache_read)
  direct_cache_write=$(field "$SCRATCH/$key-calls.txt" cache_write_5m)
  direct_model_usd=$(field "$SCRATCH/$key-record.txt" model_usd)
  local dcount drouted dserved dpriced drefused
  drefused=$(field "$SCRATCH/$key-calls.txt" refused)
  dcount=$(field "$SCRATCH/$key-calls.txt" count)
  drouted=$(field "$SCRATCH/$key-calls.txt" routed)
  dserved=$(field "$SCRATCH/$key-calls.txt" served)
  dpriced=$(field "$SCRATCH/$key-calls.txt" priced)
  # A refused call that names a route still says the run did not go direct.
  drouted=$((${drouted:-0} + $(field "$SCRATCH/$key-calls.txt" refused_routed)))
  if [ "${dcount:-0}" = 0 ] && [ "$drouted" = 0 ] && [ -n "$drefused" ]; then
    unmeasured direct-run "${RUN_ID}: the reviewer's model call(s) were refused (HTTP ${drefused}), so there is no baseline; the run's log says why"
    unmeasured routed-run "no baseline: the direct run's reviewer was refused"
    return 0
  fi
  if [ "${dcount:-0}" = 0 ] && [ "$drouted" = 0 ]; then
    unmeasured direct-run "${RUN_ID} ended '${RUN_STATUS}' (stage ${RUN_STAGE:-unknown}) and its reviewer stage produced NO 'model call' line at all in the last 30 days of Cloud Logging for its execution ${EXECUTION:-none}: the register's rule is that this is recorded as *not produced*, not as a zero and not as a pass — the two runs' reviewer calls are what the comparison is made of, and a stage whose line never reached the log cannot be compared. Read the run's record in $SCRATCH/$key-record.json and its stages, and follow it with 'fugaro runs show ${RUN_ID}' and read its log with 'fugaro logs ${RUN_ID}'"
    unmeasured routed-run "the direct run's reviewer stage produced no 'model call' line, so there is nothing to compare the routed run against"
    return 0
  fi
  if [ "$drouted" != 0 ]; then
    fact direct-run FAIL "${RUN_ID} was launched with the switch written via: direct and ${drouted} of its reviewer stage's ${dcount} model call line(s) carry a route attribute (route(s): $(field "$SCRATCH/$key-calls.txt" routed_routes), serving_model=${dserved:-unknown}): \`route\` is emitted only for a call that went to a provider — an empty one IS the Anthropic upstream (internal/gateway/forward.go, internal/gateway/log.go) — so this run did not go direct at all, and the comparison below would compare a routed run with a routed run. Check the published node with 'fugaro project show --json --project ${PROJECT} | jq .policy.routing'"
    unmeasured routed-run "the run that was meant to be the direct baseline went down a provider, so there is no baseline to compare the routed run against"
    return 0
  fi
  if ! served_the_pin "$dserved"; then
    fact direct-run FAIL "${RUN_ID}'s reviewer was served ${dserved:-nothing}, not the pinned ${PIN_ID}: the engine ${ENGINE} did not set the model"
    unmeasured routed-run "not launched: the direct run's reviewer was not the pinned model"
    return 0
  fi
  fact direct-run PASS "${RUN_ID} ran the committing task with the switch written via: direct, and NOT ONE of its reviewer stage's ${dcount} model call line(s) carries a route attribute — that absence is the evidence that the call went to Anthropic, and not a missing field: serving_model=${dserved:-unknown}, priced_as=${dpriced:-unpriced}, cache_read=${direct_cache_read:-0}, cache_write_5m=${direct_cache_write:-0}, charged_micros=$(field "$SCRATCH/$key-calls.txt" charged_micros), and the record's cost.model_usd=${direct_model_usd:-0}, cost.reported_usd=$(field "$SCRATCH/$key-record.txt" reported_usd)"
  if [ "$dcount" -lt 2 ] || [ "${direct_cache_read:-0}" = 0 ]; then
    NO_BASELINE="the direct run's reviewer stage made ${dcount} model call(s) with cache_read=${direct_cache_read:-0}, and a baseline needs 2 or more calls with cache_read above 0"
    fact routed-run INFO "not launched: ${NO_BASELINE}"
    UNMEASURED_KEYS="${UNMEASURED_KEYS:+$UNMEASURED_KEYS }routed-run"
    return 0
  fi
  say "the routed run: the switch written via: ${ROUTE} --models ${PIN_ID} and published"
  run_bounded "$CLI_TIMEOUT" routing-routed "$SANDBOX" "$FUGARO_BIN" project routing set claude \
    --via "$ROUTE" --models "$PIN_ID"
  rstatus=0
  run_tee publish-routed "$SANDBOX" "$FUGARO_BIN" project policy publish --project "$PROJECT" || rstatus=$?
  if [ "$rstatus" != 0 ] || [ "$BOUNDED_STATUS" != 0 ]; then
    unmeasured routed-run "the routed half of step 4 could not be set up: 'fugaro project routing set claude --via ${ROUTE}' answered ${BOUNDED_STATUS} and the publish ${rstatus}. What they printed is in $SCRATCH/publish-routed.out"
    return 0
  fi
  key=routed
  launch_run "$key" "$TASK50" "$ENGINE" || {
    unmeasured routed-run "$LAUNCH_NOTE"
    return 0
  }
  local rcount rrouted rserved rpriced rerrors
  rcount=$(field "$SCRATCH/$key-calls.txt" count)
  rrouted=$(field "$SCRATCH/$key-calls.txt" routed)
  rserved=$(field "$SCRATCH/$key-calls.txt" served)
  rpriced=$(field "$SCRATCH/$key-calls.txt" priced)
  rerrors=$(field "$SCRATCH/$key-calls.txt" errors)
  local rrefused
  rrefused=$(field "$SCRATCH/$key-calls.txt" refused)
  if [ "${rrouted:-0}" = 0 ] && [ -n "$rrefused" ] &&
    { [ "${rcount:-0}" = 0 ] || [ "$(field "$SCRATCH/$key-calls.txt" refused_routed)" != 0 ]; }; then
    unmeasured routed-run "${RUN_ID}: the reviewer's model call(s) were refused (HTTP ${rrefused}), so none reached the model; the run's log says why"
    return 0
  fi
  if [ "${rcount:-0}" = 0 ]; then
    unmeasured routed-run "${RUN_ID} ended '${RUN_STATUS}' (stage ${RUN_STAGE:-unknown}) and its reviewer stage produced NO 'model call' line at all in the last 30 days of Cloud Logging for its execution ${EXECUTION:-none}: recorded as *not produced*, which is neither a zero nor a pass. Read $SCRATCH/$key-record.json and follow the run with 'fugaro runs show ${RUN_ID}' and read its log with 'fugaro logs ${RUN_ID}'"
    return 0
  fi
  if [ "${rrouted:-0}" = 0 ]; then
    fact routed-run FAIL "${RUN_ID} ran with the switch published as via: ${ROUTE} --models ${PIN_ID}, and NONE of its reviewer stage's ${rcount} model call line(s) carries a route attribute (serving_model=${rserved:-unknown}, errors=${rerrors:-none}): the switch did not reach the run, or the run resolved it away — read the run's own lines rather than the switch you wrote, and check the node with 'fugaro project show --json --project ${PROJECT} | jq .policy.routing'. Without a routed line there is no routed number to record"
    return 0
  fi
  fact routed-run PASS "${RUN_ID} ran the same task with the switch published as via: ${ROUTE} --models ${PIN_ID} and ${rrouted} of its reviewer stage's ${rcount} model call line(s) went to the provider: route=$(field "$SCRATCH/$key-calls.txt" routed_routes), serving_model=${rserved:-unknown}, priced_as=${rpriced:-unpriced}, cache_read=$(field "$SCRATCH/$key-calls.txt" cache_read), cache_write_5m=$(field "$SCRATCH/$key-calls.txt" cache_write_5m), charged_micros=$(field "$SCRATCH/$key-calls.txt" charged_micros), errors=${rerrors:-none}, and the record's cost.model_usd=$(field "$SCRATCH/$key-record.txt" model_usd), cost.reported_usd=$(field "$SCRATCH/$key-record.txt" reported_usd), cost.route_by=$(field "$SCRATCH/$key-record.txt" route_by)"
}

# step_the_number: step 5, and the point of the whole check. ONE figure first —
# the routed run's own cache_read — with the supporting facts beside it.
step_the_number() {
  local routed_read direct_read
  # A cache_read is the routed run's only if that run carried a route.
  local routed=0
  if [ -n "$NO_BASELINE" ]; then
    fact the-number INFO "not measured: ${NO_BASELINE}"
    return 0
  fi
  [ "$(field "$SCRATCH/routed-calls.txt" routed)" = "" ] || routed=$(field "$SCRATCH/routed-calls.txt" routed)
  if [ "$routed" = 0 ] || [ ! -f "$SCRATCH/direct-calls.txt" ]; then
    unmeasured the-number "no number was measured: there is no routed run with a routed reviewer line (the rows above say why)"
    return 0
  fi
  routed_read=$(field "$SCRATCH/routed-calls.txt" cache_read)
  direct_read=$(field "$SCRATCH/direct-calls.txt" cache_read)
  local routed_write direct_write routed_usd direct_usd
  routed_write=$(field "$SCRATCH/routed-calls.txt" cache_write_5m)
  direct_write=$(field "$SCRATCH/direct-calls.txt" cache_write_5m)
  routed_usd=$(field "$SCRATCH/routed-record.txt" model_usd)
  direct_usd=$(field "$SCRATCH/direct-record.txt" model_usd)
  local calls
  calls=$(field "$SCRATCH/routed-calls.txt" count)
  if [ "${routed_read:-0}" = 0 ] && [ "${calls:-0}" -lt 2 ]; then
    fact the-number INFO "not measured: the routed run's reviewer stage made ${calls:-0} model call(s), and a cache_read of 0 means something only from 2 or more"
    UNMEASURED_KEYS="${UNMEASURED_KEYS:+$UNMEASURED_KEYS }the-number"
    return 0
  fi
  local conclusion=""
  if [ "${routed_read:-0}" = 0 ] || [ -z "$routed_read" ]; then
    conclusion="the routed run reports NO cache_read at all: a routed Claude senior that never reports one is charged at the full input rate for every token it re-sends, which is the difference between list price and several times list price (docs/project-centric/spec.md §6.2). Task 1b.3's paragraph in docs/multi-model.md gains this number and the switch's help text says what it costs, which is a patch and the owner's call"
  else
    conclusion="the routed run DOES report cache reads: ${routed_read} tokens of its reviewer call came out of the cache rather than being re-sent at the full input rate"
  fi
  fact the-number INFO "THE NUMBER: the routed run's reviewer-stage cache_read = ${routed_read:-0} — ${conclusion}. Supporting facts: the direct run's cache_read=${direct_read:-0} and cache_write_5m=${direct_write:-0}, the routed run's cache_write_5m=${routed_write:-0}, the two records' cost.model_usd ${direct_usd:-0} (direct) and ${routed_usd:-0} (routed), the same committing task both times (${TASK50}), the engine ${ENGINE} pinning ${PIN_ID} and the switch via: ${ROUTE} --models ${PIN_ID}, and the route ${ROUTE_FOUND:-unknown}."
}

# put_config_back: the operator's config from the copy, checked byte for byte.
put_config_back() {
  cp "$SCRATCH/operator-config.before" "$CONFIG_PATH" 2>/dev/null && cmp -s "$SCRATCH/operator-config.before" "$CONFIG_PATH"
}

# drop_engine: `engines rm` records the name in the config put back, so the next
# publish takes the engine off the node; the caller puts the config back again.
drop_engine() {
  run_tee engine-rm "$SANDBOX" "$FUGARO_BIN" engines rm "$ENGINE" --project "$PROJECT"
}

# step_restore: step 5. The operator's config first — the next command reads it —
# then the policy from the recorded word, then the job's environment and the
# checkout, then one ordinary run, then the notes about what is left for YOU.
step_restore() {
  local notes="" verdict=FAIL
  say "restoring: the operator's config, the policy, the job's environment and the checkout"
  if [ -f "$SCRATCH/operator-config.before" ]; then
    if put_config_back; then
      notes="$notes the operator config ${CONFIG_PATH} is byte-for-byte the copy step 1 made (cmp -s passed in step 5);"
    else
      notes="$notes the operator config ${CONFIG_PATH} is NOT byte-for-byte the copy step 1 made — restore it by hand from $SCRATCH/operator-config.before;"
    fi
  else
    notes="$notes no copy of the operator config was taken (the state-before row says why), so it was not restored;"
  fi
  local policy_line="" drop=no
  # With no policy before, --delete takes the engine with the node.
  if [ "$PUBLISHED" = yes ] && [ "$ENGINE_WRITTEN" = yes ] && [ "$STATE_WORD" != no-policy ]; then
    drop=yes
    drop_engine || notes="$notes the engine ${ENGINE} is STILL PUBLISHED: 'fugaro engines rm ${ENGINE} --project ${PROJECT}' failed; run it, then 'fugaro project policy publish --project ${PROJECT}';"
  fi
  case "$STATE_WORD" in
  no-policy)
    local pstatus=0
    run_tee publish-restore "$SANDBOX" "$FUGARO_BIN" project policy publish --delete --project "$PROJECT" || pstatus=$?
    if [ "$pstatus" = 0 ]; then
      policy_line="policy: deleted — step 1 recorded that none was published here"
      PUBLISHED=no
    else
      policy_line="STILL PUBLISHED: 'fugaro project policy publish --delete --project ${PROJECT}' exited ${pstatus}. Step 1 recorded that no policy was published here, so the one this check published in step 2 has to go: from a block whose stdin is not a terminal the command refuses rather than deleting, so run it at your own terminal and type the project's name at the prompt. Read $SCRATCH/publish-restore.out"
    fi
    ;;
  policy-no-routing)
    local pstatus=0
    run_tee publish-restore "$SANDBOX" "$FUGARO_BIN" project policy publish --remove-routing --project "$PROJECT" || pstatus=$?
    if [ "$pstatus" = 0 ]; then
      policy_line="policy: the switch dropped with --remove-routing, the rest of the published policy left as step 1 found it"
      PUBLISHED=no
    else
      policy_line="STILL PUBLISHED: 'fugaro project policy publish --remove-routing --project ${PROJECT}' exited ${pstatus}, so the node is STILL the switch this check published in step 2 — routing.claude: via ${ROUTE}, which routes every Claude senior in this project through the provider at provider fees until it is dropped. The usual cause is the refusal by design and not an outage: --remove-routing is refused while the config this step has just put back writes a routing.claude switch of its own (buildProjectPolicy, internal/cli/project_cmd.go). Finish by hand: comment out the routing: block in ${CONFIG_PATH}, run 'fugaro project policy publish --remove-routing --project ${PROJECT}', then 'cp $SCRATCH/operator-config.before ${CONFIG_PATH}' and confirm with 'fugaro project show --json --project ${PROJECT}' that the node carries no routing block. Read $SCRATCH/publish-restore.out"
    fi
    ;;
  policy-routing)
    local pstatus=0
    run_tee publish-restore "$SANDBOX" "$FUGARO_BIN" project policy publish --project "$PROJECT" || pstatus=$?
    if [ "$pstatus" = 0 ]; then
      policy_line="policy: republished from the operator's config step 1 recorded"
      PUBLISHED=no
    else
      policy_line="STILL PUBLISHED: the republish exited ${pstatus}, so the node is STILL the switch this check published in step 2 — routing.claude: via ${ROUTE}, which routes every Claude senior in this project through the provider at provider fees until the recorded switch replaces it. The usual cause is the refusal by design: a republish is refused while the config names no Claude switch and the published node routes Claude (buildProjectPolicy, internal/cli/project_cmd.go). Finish by hand: write the switch step 1 recorded — $SCRATCH/policy-before.json, .policy.routing — into ${CONFIG_PATH} and publish again. Read $SCRATCH/publish-restore.out"
    fi
    ;;
  *)
    if [ "$PUBLISHED" != yes ]; then
      policy_line="no policy was published by this check and the recorded state reads '${STATE_WORD:-empty}', so there is nothing to put back: step 1 could not read the node and step 2 never wrote one"
    else
      policy_line="STILL PUBLISHED or unknown: the recorded state reads '${STATE_WORD:-empty}', so this check does not know what the policy was and did NOT touch it. The node is whatever step 2 published. Compare $SCRATCH/project.out with 'fugaro project show --json --project ${PROJECT}' and put it back by hand. NEVER run --delete on a state this check cannot read"
    fi
    ;;
  esac
  notes="$notes $policy_line;"
  if [ "$drop" = yes ]; then
    put_config_back || notes="$notes the operator config ${CONFIG_PATH} is NOT byte-for-byte the copy step 1 made — restore it by hand from $SCRATCH/operator-config.before;"
    run_bounded "$CLI_TIMEOUT" project-restored "$SANDBOX" "$FUGARO_BIN" project show --json --project "$PROJECT"
    if [ "$BOUNDED_STATUS" = 0 ] && read_json project "$SCRATCH/project-restored.out" "$SCRATCH/project-restored.txt" &&
      [[ ",$(field "$SCRATCH/project-restored.txt" engines)," != *",$ENGINE,"* ]]; then
      notes="$notes the engine ${ENGINE} is off the published policy;"
    else
      notes="$notes the engine ${ENGINE} is STILL PUBLISHED or unread: check 'fugaro project show --json --project ${PROJECT}';"
    fi
  fi
  local ustatus=0
  run_tee update-restore "$SANDBOX" "$FUGARO_BIN" update --project "$PROJECT" || ustatus=$?
  if [ "$ustatus" = 0 ]; then
    notes="$notes the repository's job environment was put back with 'fugaro update';"
    ENV_WRITTEN=no
  else
    notes="$notes 'fugaro update' exited ${ustatus}, so the job's environment still carries this check's price table;"
  fi
  if [ "$CHECKOUT_TOUCHED" = yes ]; then
    git -C "$SANDBOX" checkout -- fugaro.yaml 2>/dev/null || true
    if git -C "$SANDBOX" diff --quiet -- fugaro.yaml 2>/dev/null; then
      notes="$notes fugaro.yaml is unchanged since HEAD, as step 1 found it (git diff -- fugaro.yaml is empty) — and step 1 read that file with no uncommitted change in it before this check wrote anything, so HEAD is what was there;"
      CHECKOUT_TOUCHED=no
    else
      notes="$notes fugaro.yaml STILL differs from HEAD (git diff -- fugaro.yaml is not empty) — read the diff and restore it by hand;"
    fi
  else
    notes="$notes the sandbox checkout was never written to, so there was nothing to restore there;"
  fi
  local envs=""
  if [ -n "$GCP_PROJECT" ]; then
    read_jobs jobs-after-restore
    envs=${JOB_ENVS:-}
  fi
  notes="$notes the job's environment names read ${envs:-unread};"
  if [ "$PREMISES" = yes ]; then
    say "one ordinary run after the restore: ${TASK}"
    local key=restore-run
    if launch_run "$key" "$TASK"; then
      local outcome
      outcome=$(field "$SCRATCH/$key-record.txt" outcome)
      if [ "${RUN_STATUS:-}" = succeeded ] || [ -n "$outcome" ]; then
        notes="$notes an ordinary no-change task launched after the restore and reached its own record (status=${RUN_STATUS:-unknown}, stage=${RUN_STAGE:-unknown}, outcome=${outcome:-none}) — it is recorded not-ready because it changes nothing ('the agent made no commits'), which is what a task that changes nothing produces on a healthy sandbox: the sandbox still runs;"
      else
        notes="$notes the ordinary run after the restore ended '${RUN_STATUS:-unknown}' at stage ${RUN_STAGE:-unknown} — read $SCRATCH/$key-record.json;"
      fi
    else
      notes="$notes the ordinary run after the restore did not produce a reading: $LAUNCH_NOTE;"
    fi
  else
    notes="$notes no ordinary run was launched: the check stopped before it could set the state up;"
  fi
  case "$notes" in
  *"STILL PUBLISHED"* | *"STILL differs"* | *"NOT byte-for-byte"*)
    verdict=FAIL
    ;;
  *)
    verdict=PASS
    ;;
  esac
  case "$notes" in
  *"STILL PUBLISHED"*) ;;
  *) PUBLISHED=no ;;
  esac
  RESTORED=yes
  RESTORE_VERDICT=$verdict
  RESTORE_NOTE="the runs this check launched (${RUNS_LAUNCHED:-none}) each left a branch and the draft pull request Fugaro opened for it: decline and delete them, NEVER merge one — this check merges nothing. Any provider key created for this check is yours to revoke. What this step did:${notes}"
}

# ------------------------------------------------- the restore on the exit trap
# restore_after_abort: the restore step 5 does, for a run that stopped before it
# reached step 5. It asks nothing (a `no-policy` deletion prints a typed
# confirmation and this path has no business prompting), so what it cannot do it
# names with the one command that finishes it.
restore_after_abort() {
  local notes="" failed=no
  if [ "$CONFIG_WRITTEN" = yes ] && [ -f "$SCRATCH/operator-config.before" ]; then
    if put_config_back; then
      notes="$notes the operator config ${CONFIG_PATH} was put back byte-for-byte from the copy taken before anything was written;"
    else
      notes="$notes the operator config ${CONFIG_PATH} could NOT be put back — restore it by hand from $SCRATCH/operator-config.before;"
      failed=yes
    fi
  elif [ "$CONFIG_WRITTEN" = yes ]; then
    notes="$notes no copy of the operator config was taken, so it was NOT put back;"
    failed=yes
  fi
  if [ "$CHECKOUT_TOUCHED" = yes ]; then
    git -C "$SANDBOX" checkout -- fugaro.yaml 2>/dev/null || true
    if git -C "$SANDBOX" diff --quiet -- fugaro.yaml 2>/dev/null; then
      notes="$notes the sandbox checkout's fugaro.yaml was put back from HEAD, which step 1 read clean before this check wrote anything;"
    else
      notes="$notes the sandbox checkout's fugaro.yaml still differs from HEAD — run 'git -C $SANDBOX checkout -- fugaro.yaml';"
      failed=yes
    fi
  fi
  if [ "$PUBLISHED" = yes ]; then
    local drop=no
    if [ "$ENGINE_WRITTEN" = yes ] && [ "$STATE_WORD" != no-policy ]; then
      drop=yes
      drop_engine || {
        notes="$notes the engine ${ENGINE} is STILL PUBLISHED: run 'fugaro engines rm ${ENGINE} --project ${PROJECT}', then publish;"
        failed=yes
      }
    fi
    case "$STATE_WORD" in
    policy-routing)
      run_bounded "$CLI_TIMEOUT" publish-abort "$SANDBOX" "$FUGARO_BIN" project policy publish --project "$PROJECT"
      if [ "$BOUNDED_STATUS" = 0 ]; then
        notes="$notes the policy was republished from the operator's config, as step 1 recorded it;"
        PUBLISHED=no
      else
        notes="$notes the policy this check published is STILL PUBLISHED (the republish answered ${BOUNDED_STATUS}) — routing.claude: via ${ROUTE}, which routes every Claude senior in this project through the provider at provider fees until it is dropped. Finish with 'fugaro project policy publish --project ${PROJECT}' with the routing: block step 1 recorded back in ${CONFIG_PATH};"
        failed=yes
      fi
      ;;
    policy-no-routing)
      run_bounded "$CLI_TIMEOUT" publish-abort "$SANDBOX" "$FUGARO_BIN" project policy publish --remove-routing --project "$PROJECT"
      if [ "$BOUNDED_STATUS" = 0 ]; then
        notes="$notes the switch this check published was dropped with --remove-routing;"
        PUBLISHED=no
      else
        notes="$notes the policy this check published is STILL PUBLISHED (--remove-routing answered ${BOUNDED_STATUS}) — routing.claude: via ${ROUTE}, which routes every Claude senior in this project through the provider at provider fees until it is dropped. Finish with 'fugaro project policy publish --remove-routing --project ${PROJECT}', with the config's own routing: block out of the way if the CLI refuses it for that reason;"
        failed=yes
      fi
      ;;
    no-policy)
      notes="$notes the policy this check published is STILL PUBLISHED and this path does not ask the typed confirmation --delete prints: at your own terminal run 'fugaro project policy publish --delete --project ${PROJECT}' (type the project's name at the prompt) — step 1 recorded that none was published here;"
      failed=yes
      ;;
    *)
      notes="$notes the policy this check published may still be published (the recorded state reads '${STATE_WORD:-empty}'): compare 'fugaro project show --json --project ${PROJECT}' with $SCRATCH/project.out and put it back by hand;"
      failed=yes
      ;;
    esac
    if [ "$drop" = yes ] && ! put_config_back; then
      notes="$notes the operator config ${CONFIG_PATH} could NOT be put back — restore it by hand from $SCRATCH/operator-config.before;"
      failed=yes
    fi
  fi
  if [ "$ENV_WRITTEN" = yes ]; then
    run_tee update-abort "$SANDBOX" "$FUGARO_BIN" update --project "$PROJECT" || true
    notes="$notes the repository's job environment was put back with 'fugaro update' (its output is $SCRATCH/update-abort.out);"
    ENV_WRITTEN=no
  fi
  if [ "$failed" = yes ]; then
    RESTORE_VERDICT=FAIL
  else
    RESTORE_VERDICT=PASS
  fi
  RESTORE_NOTE="this check stopped before step 5, so the restore ran from the exit trap:${notes} Nothing was asked of you, and the runs it had already launched left branches and draft pull requests to decline — NEVER merge one."
}

# The local file goes back first: it is quick, and the rest of the restore is slow
# enough for a second Ctrl-C to end it.
cleanup() {
  local local_note=""
  if [ -f "$SCRATCH/local-config.before" ] && ! cp "$SCRATCH/local-config.before" "$LOCAL_CONFIG"; then
    KEEP_SCRATCH=yes
    local_note=" ${LOCAL_CONFIG} was NOT put back: run 'cp $SCRATCH/local-config.before ${LOCAL_CONFIG}'."
  fi
  if [ "$RESTORED" != yes ]; then
    restore_after_abort
  fi
  if [ -n "$local_note" ]; then
    RESTORE_VERDICT=FAIL
    RESTORE_NOTE="$RESTORE_NOTE$local_note"
  fi
  FACTS_CAPTURED=$(cat "$FACTS_FILE" 2>/dev/null || true)
  remove_scratch
}

finish() {
  local status=$?
  trap - EXIT
  CLEANUP_RUNNING=yes
  cleanup
  local facts=$FACTS_CAPTURED
  if [ -z "$facts" ]; then facts="aborted|FAIL|the run stopped before it recorded anything"; fi
  if [ -n "$DRY_RUN" ]; then
    facts="${facts}"$'\n'"restore|INFO|--dry-run wrote nothing — no config, no policy, no checkout, no job environment — so there is nothing to restore"
  else
    facts="${facts}"$'\n'"restore|${RESTORE_VERDICT:-FAIL}|${RESTORE_NOTE:-the restore did not run}"
  fi
  if [ -z "$SCRATCH" ]; then
    facts="${facts}"$'\n'"scratch-removed|PASS|nothing was created: the run stopped before it made a scratch directory"
  elif [ "$SCRATCH_REMOVED" = yes ]; then
    facts="${facts}"$'\n'"scratch-removed|PASS|the scratch directory is gone, with every record this attempt made"
  elif [ -n "$KEEP_SCRATCH" ]; then
    facts="${facts}"$'\n'"scratch-removed|INFO|the scratch directory is kept on purpose (CHECK50_KEEP_SCRATCH, or a file not put back), at $SCRATCH: its facts, the policy node step 1 read, the config copy and the runs' records are in it"
  else
    facts="${facts}"$'\n'"scratch-removed|FAIL|the scratch directory is still there, at $SCRATCH"
  fi
  local key verdict failed=no
  while IFS='|' read -r key verdict _; do
    [ "$verdict" = FAIL ] || continue
    case " ${UNMEASURED_KEYS:-} " in *" $key "*) continue ;; esac
    failed=yes
  done <<<"$facts"
  if [ "$failed" = yes ] && [ "$status" = 0 ]; then status=1; fi
  if [ -n "$UNMEASURED_KEYS" ] && [ "$status" = 0 ]; then
    say "this run could NOT measure ${UNMEASURED_KEYS// /, }: read the row(s) above, settle it, and run the check again"
    status=2
  fi
  print_block "$facts" "$status"
  exit "$status"
}

# -------------------------------------------------------------------- the plan
plan() {
  say "CHECK 50 plan (dry run: nothing below is run, and no row in the block was measured)"
  say "  [read] fugaro doctor --json in ${SANDBOX} — the installation, and the repository from the checkout's origin"
  say "  [read] fugaro project show --json, fugaro models ls --json, fugaro runs ls --all, the config's routing: block and the job's environment names"
  say "  [WRITES] the allow-list and the switch (the route must already claim ${CLAIM_ID}, by hand): fugaro models provider set ${ROUTE} --allow-data-to ${REPO:-<owner/name>}, fugaro project routing set claude --via ${ROUTE} --models ${PIN_ID}, fugaro engines set ${ENGINE} --craft senior-review=${PIN_ID}, then fugaro project policy publish and fugaro update"
  say "  [network, BILLABLE] two runs of the committing task, one direct and one routed — the comparison, and THE NUMBER"
  say "  [read] gcloud logging read of each run's execution — the reviewer stage's model call lines; gcloud storage cat of each run's record"
  say "  [WRITES] the restore: the operator's config from the copy, the policy from the recorded word (the engine removed), fugaro update, the checkout from HEAD, and one ordinary no-change run"
  for key in installation state-before switch direct-run routed-run the-number restore; do
    fact "$key" INFO "planned: a real attempt measures this row; --dry-run did not"
  done
  fact dry-run PASS "the plan was printed and nothing was run, written, published or spent: no config, no policy, no checkout and no run"
}

BLOCK_KEYS=(fugaro-version xtrace agent-session belong installation state-before switch
  direct-run routed-run the-number restore scratch-removed)

print_block() { # print_block FACTS STATUS — always on the owner's own stdout
  local facts=$1 status=$2
  local key printed=""
  printf '\nCHECK 50 RESULT\n' >&3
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
  printf 'CHECK 50 RESULT END (exit %s)\n' "$status" >&3
}

on_signal() {
  if [ "$CLEANUP_RUNNING" = yes ]; then
    owner "cleanup is running, do not press Ctrl-C again"
    return 0
  fi
  owner "interrupted"
  exit 130
}

# ----------------------------------------------------------------- the helpers
# read_jobs KEY: the repository's job and the NAMES of its container's
# environment, out of the job list the installation writes — the job is matched
# by the repository's own FUGARO_REMOTE and by the fugaro_repo label, and only
# the environment's NAMES are ever read (FUGARO_FIREBASE_API_KEY is a credential). Sets
# JOB_NAME and JOB_ENVS; both are empty when the list did not answer or holds no
# job.
read_jobs() { # read_jobs KEY
  JOB_NAME=""
  JOB_ENVS=""
  JOB_ERR=""
  run_bounded "$CLI_TIMEOUT" "$1" "$SANDBOX" gcloud run jobs list \
    --project="${GCP_PROJECT:?}" --region="${REGION_USED:-$REGION}" --format=json
  if [ "$BOUNDED_STATUS" = 0 ] && read_json jobs "$SCRATCH/$1.out" "$SCRATCH/$1.txt" "$REPO"; then
    JOB_NAME=$(field "$SCRATCH/$1.txt" job)
    JOB_ENVS=$(field "$SCRATCH/$1.txt" envs)
  elif [ "$BOUNDED_STATUS" != 0 ]; then
    JOB_ERR=$(head -n 1 "$SCRATCH/$1.err")
    JOB_ERR=${JOB_ERR:-exit $BOUNDED_STATUS}
  fi
}

# launch_run KEY TASK: launch one run from the sandbox checkout, follow it to
# terminal by reading it BY ID (`fugaro runs show`, never a listing), read its
# record out of the runs bucket and the reviewer stage's own model call lines out
# of Cloud Logging. It sets RUN_ID, RUN_STATUS, RUN_STAGE, RUN_OUTCOME, RUN_REF
# and EXECUTION, and leaves them in $SCRATCH/$KEY-*.txt; LAUNCH_NOTE is what to
# say when it could not. It never fails the shell: the caller decides what a
# missing reading is.
LAUNCH_NOTE=""
launch_run() { # launch_run KEY TASK [ENGINE]
  local key=$1 task=$2 engine=${3:-}
  RUN_ID=""; RUN_REF=""; RUN_STATUS=""; RUN_STAGE=""; RUN_OUTCOME=""; EXECUTION=""
  LAUNCH_NOTE=""
  say "launching one run from ${SANDBOX}: ${task}"
  run_bounded "$LAUNCH_TIMEOUT" "$key-launch" "$SANDBOX" "$FUGARO_BIN" run "$task" \
    --repo "$REPO" ${WORKFLOW:+--workflow "$WORKFLOW"} ${engine:+--engine "$engine"} --ref master --json --project "$PROJECT"
  if [ "$BOUNDED_TIMED_OUT" = yes ]; then
    LAUNCH_NOTE="the launch did not finish inside ${LAUNCH_TIMEOUT}s and was ended: what it printed is in $SCRATCH/$key-launch.out and $SCRATCH/$key-launch.err"
    return 1
  fi
  if [ "$BOUNDED_STATUS" != 0 ]; then
    LAUNCH_NOTE="fugaro run exited ${BOUNDED_STATUS} from ${SANDBOX}: $(last_lines "$SCRATCH/$key-launch.err") — what it printed is in $SCRATCH/$key-launch.out and $SCRATCH/$key-launch.err"
    return 1
  fi
  if ! read_json launch "$SCRATCH/$key-launch.out" "$SCRATCH/$key-launch.txt"; then
    LAUNCH_NOTE="fugaro run --json printed a document this check could not read: what it printed is in $SCRATCH/$key-launch.out"
    return 1
  fi
  RUN_ID=$(field "$SCRATCH/$key-launch.txt" run_id)
  if [ -z "$RUN_ID" ]; then
    LAUNCH_NOTE="fugaro run --json named no run (run_id=none): this check follows the run it launched, and a launch that does not name it cannot be followed. What it printed is in $SCRATCH/$key-launch.out"
    return 1
  fi
  RUNS_LAUNCHED="${RUNS_LAUNCHED:+$RUNS_LAUNCHED, }$RUN_ID"
  # The run is read BY ID, never out of a listing: a reindex can leave a freshly
  # launched run out of `runs ls`, so a wait that read the listing would never
  # see the run end (spec item 8, D3648). `runs show` joins the run's own record
  # with the backend's execution, so `status` is the same judgement `runs ls`
  # makes and `outcome` is absent while the run is going; the loop ends on an
  # outcome or on a status the run will not leave.
  local waited=0
  while [ "$waited" -lt "$RUN_TIMEOUT" ]; do
    : >"$SCRATCH/$key-show.out"
    run_bounded "$CLI_TIMEOUT" "$key-show" "$SANDBOX" "$FUGARO_BIN" runs show "$RUN_ID" \
      --repo "$REPO" --json --project "$PROJECT"
    if [ "$BOUNDED_STATUS" = 0 ] && read_json show "$SCRATCH/$key-show.out" "$SCRATCH/$key-show.txt"; then
      RUN_STATUS=$(field "$SCRATCH/$key-show.txt" status)
      RUN_OUTCOME=$(field "$SCRATCH/$key-show.txt" outcome)
      RUN_REF=$(field "$SCRATCH/$key-show.txt" run)
      if [ -n "$RUN_OUTCOME" ] || run_status_terminal "$RUN_STATUS"; then break; fi
    fi
    sleep "$POLL_SECONDS"
    waited=$((waited + POLL_SECONDS))
  done
  if [ -z "$RUN_OUTCOME" ] && ! run_status_terminal "$RUN_STATUS"; then
    LAUNCH_NOTE="${RUN_ID} had not ended after ${RUN_TIMEOUT}s (last status=${RUN_STATUS:-unknown}): it is a real run and is not cancelled by this check — follow it with 'fugaro runs show ${RUN_ID}' and read its log with 'fugaro logs ${RUN_ID}'"
    return 1
  fi
  if [ -z "$RUN_REF" ]; then
    LAUNCH_NOTE="${RUN_ID} ended '${RUN_STATUS}' and runs show named no ref this check could take a bucket key from, so its record was not read"
    return 1
  fi
  run_bounded "$CLI_TIMEOUT" "$key-record" "$SANDBOX" gcloud storage cat \
    "gs://fugaro-runs-${GCP_PROJECT}/runs/${RUN_REF}/result.json" --project="${GCP_PROJECT:?}"
  if [ "$BOUNDED_STATUS" != 0 ] || ! read_json record "$SCRATCH/$key-record.out" "$SCRATCH/$key-record.txt"; then
    LAUNCH_NOTE="${RUN_ID} ended '${RUN_STATUS}' and its record at runs/${RUN_REF}/result.json could not be read (exit ${BOUNDED_STATUS}): what gcloud printed is in $SCRATCH/$key-record.err"
    return 1
  fi
  cp "$SCRATCH/$key-record.out" "$SCRATCH/$key-record.json" 2>/dev/null || true
  RUN_STAGE=$(field "$SCRATCH/$key-record.txt" stage)
  RUN_OUTCOME=$(field "$SCRATCH/$key-record.txt" outcome)
  EXECUTION=$(field "$SCRATCH/$key-record.txt" execution)
  read_run_calls "$key"
  return 0
}

# read_run_calls KEY: the gateway's own lines for one run's execution. `fugaro
# logs` prints the stage and the message and not these attributes, so the read
# is Cloud Logging's own — the same filter check781 reads its provider calls
# with — restricted here to the reviewer stage, because that is the stage the
# number is measured on.
read_run_calls() { # read_run_calls KEY
  local key=$1 region job name
  region=$(printf '%s' "$EXECUTION" | cut -d/ -f4)
  job=$(printf '%s' "$EXECUTION" | cut -d/ -f6)
  name=$(printf '%s' "$EXECUTION" | cut -d/ -f8)
  : >"$SCRATCH/$key-calls.out"
  : >"$SCRATCH/$key-calls.txt"
  if [ -z "$region" ] || [ -z "$job" ] || [ -z "$name" ]; then
    say "the run's record names no execution this check could read a log for (execution=${EXECUTION:-none})"
    return 0
  fi
  local scope=(--resource-names="projects/$GCP_PROJECT")
  [ -z "$LOG_VIEW" ] || scope=(--resource-names="$LOG_VIEW")
  local filter
  filter="resource.type=\"cloud_run_job\" AND resource.labels.location=\"$region\" AND resource.labels.job_name=\"$job\" AND labels.\"run.googleapis.com/execution_name\"=\"$name\" AND jsonPayload.message=\"model call\""
  run_bounded "$CLI_TIMEOUT" "$key-log" "$SANDBOX" gcloud logging read "${scope[@]}" \
    --limit=5000 --freshness=30d --format=json "$filter"
  if [ "$BOUNDED_TIMED_OUT" = yes ] || [ "$BOUNDED_STATUS" != 0 ]; then
    say "gcloud logging read of execution ${name} did not answer (exit ${BOUNDED_STATUS}); what gcloud printed is in $SCRATCH/$key-log.err"
    return 0
  fi
  read_json calls "$SCRATCH/$key-log.out" "$SCRATCH/$key-calls.txt" review || true
}

# ---------------------------------------------------------------------- inputs
DRY_RUN_CLI=""
SANDBOX_CLI=""
usage() {
  sed -n '2,/^set -Eeuo/p' "${BASH_SOURCE[0]}" | sed 's/^# \{0,1\}//' >&3
}
while [ $# -gt 0 ]; do
  case "$1" in
  --sandbox)
    [ $# -ge 2 ] || die "--sandbox needs a path: the checkout of the sandbox repository (${REPO_WANT}), which is where every write lands"
    SANDBOX_CLI=$2
    shift 2
    ;;
  --dry-run)
    DRY_RUN_CLI=1
    shift
    ;;
  -h | --help)
    usage
    exit 0
    ;;
  *)
    say "unknown argument: $1"
    exit 2
    ;;
  esac
done

SANDBOX=${CHECK50_SANDBOX:-${SANDBOX_CLI:-}}
if [ -z "$SANDBOX" ]; then
  die "Check 50 needs the sandbox checkout: export CHECK50_SANDBOX=<the sandbox repository checkout>, or pass --sandbox <path> — every write below lands in it"
fi
# Absolute, before anything changes directory: every command below is run from
# somewhere else, and a relative path would name a different repository there.
case "$SANDBOX" in
/*) ;;
*) SANDBOX="$PWD/$SANDBOX" ;;
esac
DRY_RUN=${CHECK50_DRY_RUN:-$DRY_RUN_CLI}
KEEP_SCRATCH=${CHECK50_KEEP_SCRATCH:-}
PROJECT=${CHECK50_PROJECT:-fugaro}
GCP_PROJECT_WANT=${CHECK50_GCP_PROJECT:-fugaro-dev}
REGION=${CHECK50_REGION:-us-east5}
REPO_WANT=${CHECK50_REPO:-edgeappinc/fugarosandbox}
ROUTE=${CHECK50_ROUTE:-openrouter}
WORKFLOW=${CHECK50_WORKFLOW:-}
CLAIM_ID=${CHECK50_CLAIM_ID:-anthropic/claude-sonnet-5.5}
PIN_ID=${CHECK50_PIN_ID:-claude-sonnet-5-5}
TASK=${CHECK50_TASK:-'Do not change any file and do not open a pull request. Reply with the single word ok.'}
TASK50=${CHECK50_TASK50:-'Add a file check50.md with one line for each of up to five other tracked files (the first in git ls-files order): its path, its line count and its last line. Commit it. Do not open a pull request. Acceptance: every count and line matches the file as it is now; the diff cannot show this, so the reviewer must open each of those files with the Read tool, one call per file, before its verdict.'}
LOG_VIEW=${CHECK50_LOG_VIEW:-}
RUN_TIMEOUT=${CHECK50_RUN_TIMEOUT_SECONDS:-3600}
POLL_SECONDS=${CHECK50_POLL_SECONDS:-15}
CLI_TIMEOUT=${CHECK50_CLI_TIMEOUT_SECONDS:-180}
LAUNCH_TIMEOUT=${CHECK50_LAUNCH_TIMEOUT_SECONDS:-600}
FUGARO_BIN=$(command -v fugaro || true)
ACCOUNT=$(gcloud config get-value account 2>/dev/null | head -n 1 || true)
case "$ACCOUNT" in
"" | *@*) ;;
*) ACCOUNT="" ;;
esac
RUNS_LAUNCHED=""

main() {
  need_tools
  [ -n "$FUGARO_BIN" ] || die "Check 50 needs 'fugaro' on PATH: the check runs the release you have installed and writes its config, and it is not there"
  scratch_up
  trap on_error ERR
  write_reader
  guard_xtrace
  guard_agent_session
  guard_belong
  version_row
  if [ -n "$DRY_RUN" ]; then
    plan
    return 0
  fi
  step_installation
  step_state_before
  step_switch
  step_direct_routed
  step_the_number
  step_restore
}

trap finish EXIT
trap on_signal INT TERM HUP
main "$@"
