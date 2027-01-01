#!/usr/bin/env bash
# Tests for scripts/live-checks/check50.sh, with a fake `gcloud`, `git` and
# `fugaro` on PATH: NOTHING here reaches a cloud, an installation, a provider, a
# run or a secret, an agent runs no live command, and the fakes record every call
# they are given — in which directory it was made — so a case can assert what the
# check did and what it did not do.
#
# The fakes model one installation (GCP project fugaro-dev, the sandbox
# repository edgeappinc/fugarosandbox) whose state the check MUTATES, because that is what
# Check 50 is: the fakes carry the state in a directory, and each fake command
# changes it the way the real one does — the route entry already claims the ID (written by hand, as
# `models add` refuses a Claude ID, D785), `models provider set` writes the
# allow_data_to, `project routing set` writes the switch into the operator's
# config, `project policy publish` rebuilds the node out of that config (and
# refuses to drop a switch the config no longer carries), `update` writes
# FUGARO_MODEL_PRICES into the job's environment, and `run` writes a record and
# the reviewer's own `model call` lines for the mode that launch was given.
#
# No job in these fixtures mounts a model key and no fake can move one: the key
# reaches a run through the credentials service, so what a case bends is the
# comparison itself — a direct run that carries `route`, a routed run that
# carries none, a reviewer stage that produced no line at all, a job without the
# price table, a publish or a switch write that fails, a repository config that
# tolerates a routing key, and each of the restore arms.
#
# Usage: bash scripts/live-checks/check50_test.sh
#        CHECK_TEST_ONLY=test_happy_path bash scripts/live-checks/check50_test.sh
set -euo pipefail

here=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
script=$here/check50.sh
# The RS1 document the fake `runs show` prints (internal/cli runs_show_test.go
# pins its shape): the check's by-id wait reads the fields this fixture carries.
show_fixture=$here/../testdata/runs-show-ready.json
work=$(mktemp -d)
cleanup_all() {
  if [ -n "${CHECK50_TEST_KEEP:-}" ]; then echo "kept: $work" >&2; else rm -rf "$work"; fi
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
  *) fail "$3: expected to contain '$2'; got: $(printf '%s' "$1" | head -c "${CHECK50_TEST_HEAD:-900}")" ;;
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

project=fugaro-dev
slug=edgeappinc-fugarosandbox-9f8e7d6c
origin=https://github.com/edgeappinc/fugarosandbox.git
claim=anthropic/claude-sonnet-5.5

# ----------------------------------------------------------------- statectl
# The mutable state behind the fakes, one file per thing the check reads or
# writes. It is a python3 script rather than a pile of shell so that the JSON the
# fakes answer is the JSON the check's own reader parses — a fake that answered a
# shape no reader accepts would test nothing.
write_statectl() { # dir
  mkdir -p "$1/bin"
  cat >"$1/bin/statectl" <<'STATE_EOF'
#!/usr/bin/env python3
"""The mutable state behind this test's fake fugaro. Commands:
price, claim, unclaim, allow, routing-set, engine-set, engine-rm, publish,
project-show, launch, show, update-env, jobs."""
import json
import os
import re
import sys

state = os.environ["FAKE_STATE_DIR"]
json_dir = os.environ["FAKE_JSON_DIR"]
cfg = os.environ["FAKE_CONFIG"]
slug = os.environ.get("FAKE_SLUG", "edgeappinc-fugarosandbox-9f8e7d6c")
claim_id = os.environ.get("FAKE_CLAIM", "anthropic/claude-sonnet-5.5")
CLAIM = {"claude-sonnet-5-5": claim_id}


def load(name, default):
    try:
        with open(os.path.join(state, name)) as fh:
            return json.load(fh)
    except (OSError, ValueError):
        return default


def save(name, doc):
    with open(os.path.join(state, name), "w") as fh:
        json.dump(doc, fh)


def bump(name):
    path = os.path.join(state, name)
    n = 0
    try:
        n = int(open(path).read().strip() or 0)
    except OSError:
        n = 0
    n += 1
    open(path, "w").write("%d" % n)
    return n


def modes(name):
    try:
        return open(os.path.join(json_dir, name)).read().split()
    except OSError:
        return []


def unquoted(text):
    """One YAML scalar without the quotes around it: `models add` writes an inline
    list with its IDs quoted, so a reader that kept the quote characters would find
    no claim in the very config line the fake's own writer put one in."""
    return text.strip().strip('"').strip("'")


def config_claims():
    """Every ID named by a `models:` list of a providers: entry of the config."""
    try:
        lines = open(cfg).read().split("\n")
    except OSError:
        return set()
    found = set()
    inside = None
    for line in lines:
        if re.match(r"^  [A-Za-z0-9_.-]+:\s*$", line) and inside == "providers":
            continue
        if line.startswith("providers:"):
            inside = "providers"
            continue
        if line.strip() and not line.startswith(" "):
            inside = None
            continue
        if inside != "providers":
            continue
        body = line.strip()
        if body.startswith("models:"):
            text = body.split(":", 1)[1].strip()
            if text.startswith("["):
                found.update(unquoted(i) for i in text.strip("[]").split(",") if i.strip())
        elif body.startswith("- "):
            found.add(unquoted(body[2:]))
    return found


def set_claim(model_id, add=True):
    """Add or drop the ID in every providers: entry's models: list of the config."""
    try:
        lines = open(cfg).read().split("\n")
    except OSError:
        return
    out = []
    i = 0
    while i < len(lines):
        line = lines[i]
        is_entry = re.match(r"^  ([A-Za-z0-9_.-]+):\s*$", line) and out and out[-1].startswith("providers:")
        if not is_entry:
            out.append(line)
            i += 1
            continue
        entry = [line]
        i += 1
        while i < len(lines) and (not lines[i].strip() or lines[i].startswith("    ")):
            entry.append(lines[i])
            i += 1
        start = None
        for j, body in enumerate(entry):
            if body.strip().startswith("models:"):
                start = j
                break
        if start is None:
            if add:
                entry.append("    models: [%s]" % model_id)
            out.extend(entry)
            continue
        inline = entry[start].strip().split(":", 1)[1].strip()
        if inline.startswith("["):
            ids = [unquoted(x) for x in inline.strip("[]").split(",") if x.strip()]
            if add:
                if model_id not in ids:
                    ids.append(model_id)
            else:
                ids = [x for x in ids if x != model_id]
            entry[start] = "    models: [%s]" % ", ".join(ids)
            out.extend(entry)
            continue
        block = [entry[start]]
        j = start + 1
        while j < len(entry) and entry[j].strip().startswith("- "):
            if add or unquoted(entry[j].strip()[2:]) != model_id:
                block.append(entry[j])
            j += 1
        if add:
            block.append("      - %s" % model_id)
        entry[start:j] = block
        out.extend(entry)
    open(cfg, "w").write("\n".join(out))


def models_doc():
    """What `models ls --json` answers — the shape the check's reader parses. The
    claim itself is written by `models add` into this and the config, as the real
    one is."""
    return load("models.json", {"routes": [], "models": []})


def claimed(model_id):
    """Whether an operator provider entry claims the ID — read out of the
    operator's config, which is what the real publish builds the node from."""
    return model_id in config_claims()


def read_routing():
    """The operator's own routing block, as the fake's project routing set wrote
    it. The check writes it through the CLI, so this only ever reads back what
    that same CLI wrote."""
    try:
        lines = open(cfg).read().split("\n")
    except OSError:
        return None
    start = None
    for i, line in enumerate(lines):
        if line.startswith("routing:"):
            start = i
            break
    if start is None:
        return None
    via = None
    models = []
    for line in lines[start + 1:]:
        if line.strip() and not line.startswith(" "):
            break
        body = line.strip()
        if body.startswith("via:"):
            via = body.split(":", 1)[1].strip()
        elif body.startswith("- "):
            models.append(body[2:].strip())
    claude = {"via": via}
    if models:
        claude["models"] = models
    return {"claude": claude}


def config_engines():
    """The config's engines: (name -> senior-review model) and engines_removed."""
    engines, removed, block, name = {}, set(), None, None
    for line in open(cfg).read().split("\n"):
        if line and not line.startswith(" "):
            block = line.rstrip(":")
        elif block == "engines" and re.match(r"^  [^ ].*:$", line):
            name = line.strip()[:-1]
        elif block == "engines" and line.strip().startswith("model:"):
            engines[name] = line.split(":", 1)[1].strip()
        elif block == "engines_removed":
            removed.add(line.split(":")[0].strip())
    return engines, removed


cmd = sys.argv[1]

if cmd == "engine-set":
    with open(cfg, "a") as fh:
        fh.write("engines:\n  %s:\n    crafts:\n      senior-review:\n        model: %s\n"
                 % (sys.argv[2], sys.argv[3]))
elif cmd == "engine-rm":
    held = (load("policy.json", None) or {}).get("engines") or {}
    if sys.argv[2] not in held and sys.argv[2] not in config_engines()[0]:
        sys.stderr.write("fugaro: error: no engine named %s here or in the published policy\n" % sys.argv[2])
        sys.exit(1)
    with open(cfg, "a") as fh:
        fh.write("engines_removed:\n  %s: true\n" % sys.argv[2])
elif cmd == "price":
    doc = load("models.json", {"routes": [], "models": []})
    want = sys.argv[2]
    found = False
    for entry in doc.get("models") or []:
        if entry.get("id") == want:
            found = True
            entry["input_per_m"] = float(sys.argv[3])
            entry["output_per_m"] = float(sys.argv[4])
    if not found:
        doc.setdefault("models", []).append(
            {"id": want, "input_per_m": float(sys.argv[3]),
             "output_per_m": float(sys.argv[4]), "source": "config"})
    save("models.json", doc)
elif cmd == "claim":
    doc = load("models.json", {"routes": [], "models": []})
    for route in doc.get("routes") or []:
        if route.get("name") == sys.argv[3]:
            models = route.setdefault("models", [])
            if sys.argv[2] not in models:
                models.append(sys.argv[2])
    save("models.json", doc)
    set_claim(sys.argv[2])
elif cmd == "unclaim":
    doc = load("models.json", {"routes": [], "models": []})
    for route in doc.get("routes") or []:
        route["models"] = [m for m in (route.get("models") or []) if m != sys.argv[2]]
    save("models.json", doc)
    set_claim(sys.argv[2], add=False)
elif cmd == "allow":
    doc = load("models.json", {"routes": [], "models": []})
    for route in doc.get("routes") or []:
        if route.get("name") == sys.argv[2]:
            route["allow_data_to"] = [sys.argv[3]]
    save("models.json", doc)
elif cmd == "routing-set":
    via = sys.argv[2]
    models = sys.argv[3:]
    lines = open(cfg).read().split("\n")
    keep = []
    skipping = False
    for line in lines:
        if line.startswith("routing:"):
            skipping = True
            continue
        if skipping:
            if line.strip() and not line.startswith(" "):
                skipping = False
            else:
                continue
        keep.append(line)
    while keep and not keep[-1].strip():
        keep.pop()
    keep.append("routing:")
    keep.append("  claude:")
    keep.append("    via: %s" % via)
    if models:
        keep.append("    models:")
        for model in models:
            keep.append("      - %s" % model)
    open(cfg, "w").write("\n".join(keep) + "\n")
elif cmd == "publish":
    flags = sys.argv[2:]
    if "--delete" in flags:
        save("policy.json", None)
        print("fugaro: the published policy was deleted")
        sys.exit(0)
    routing = None if "--remove-routing" in flags else read_routing()
    published = load("policy.json", None) or {}
    if routing is None and "--remove-routing" not in flags and published.get("routing"):
        sys.stderr.write(
            "fugaro: error: the published policy routes Claude and this config names no Claude "
            "switch, so a publish would drop the switch the project is routed on: write the "
            "switch back in the config, or ask for --remove-routing (buildProjectPolicy)\n")
        sys.exit(1)
    if routing and os.environ.get("FAKE_MODE") != "switch-alone":
        for model in (routing.get("claude") or {}).get("models") or []:
            want = CLAIM.get(model, model)
            if not claimed(want):
                sys.stderr.write(
                    "fugaro: error: %s is named by the switch but no provider entry claims %s\n"
                    % (model, want))
                sys.exit(1)
    policy = load("policy.json", None)
    if policy is None:
        policy = {"sources": ["environment"], "budget": {"mode": "enforce"}}
    if routing:
        policy["routing"] = routing
    else:
        policy.pop("routing", None)
    stated, removed = config_engines()
    engines = dict(policy.get("engines") or {})
    for name, model in stated.items():
        engines[name] = {"crafts": {"senior-review": {"model": model}}}
    for name in removed:
        engines.pop(name, None)
    if engines:
        policy["engines"] = engines
    else:
        policy.pop("engines", None)
    save("policy.json", policy)
    print("fugaro: published the project policy (sources: %s)" % ",".join(policy.get("sources") or []))
    print("fugaro: + routing.claude" if routing else "fugaro: 0 routing changes")
elif cmd == "models-doc":
    print(json.dumps(models_doc()))
elif cmd == "show":
    # `fugaro runs show RUN --json` (RS1): the document `scripts/testdata/
    # runs-show-ready.json` is the shape the real command prints, so the fake
    # builds its answer from that fixture and only patches the run, its status
    # and its outcome — a fake that invented the shape would test a reader that
    # parses something no run produces. The status is the record's own, and a
    # `show-status` file bends it (an `infra_error` run reads terminal with no
    # outcome).
    run_id = sys.argv[2]
    doc = {}
    fixture = os.environ.get("FAKE_SHOW_FIXTURE", "")
    if fixture:
        try:
            with open(fixture) as fh:
                doc = json.load(fh)
        except (OSError, ValueError):
            doc = {}
    doc["repo"] = os.environ.get("FAKE_REPO", "edgeappinc/fugarosandbox")
    doc["run"] = "%s/%s" % (slug, run_id)
    override = ""
    try:
        override = open(os.path.join(state, "show-status")).read().strip()
    except OSError:
        override = ""
    if override:
        doc["status"] = override
        doc.pop("outcome", None)
    else:
        rec = load(os.path.join("records", run_id + ".json"), None)
        if isinstance(rec, dict):
            doc["status"] = rec.get("status", doc.get("status", ""))
            if rec.get("outcome"):
                doc["outcome"] = rec["outcome"]
            else:
                doc.pop("outcome", None)
    print(json.dumps(doc))
elif cmd == "project-show":
    policy = load("policy.json", None)
    print(json.dumps({
        "project": "fugaro",
        "gcp_project": os.environ.get("FAKE_GCP_PROJECT", "fugaro-dev"),
        "mode": "enforce",
        "caps": {},
        "policy": policy,
        "allow_repos": [],
        "enrolled": True,
        "running_now": [],
        "running_not_enrolled": [],
        "enrolled_not_running": [],
    }, sort_keys=True))
elif cmd == "launch":
    n = bump("launch-n")
    # The mode comes from the modes file the fixture wrote — the check's steps in
    # order — and a case that bends one run's lines bends exactly the run whose
    # mode it names, never the others the same check launches.
    bent = {
        "direct-carries-a-route": "direct",
        "routed-carries-no-route": "routed",
        "routed-refused": "routed",
        "direct-refused-route": "direct",
        "routed-no-call-line": "routed",
        "routed-with-a-cache-read": "routed",
        "listing-omits": "direct",
        "infra-error": "direct",
    }
    fake_mode = os.environ.get("FAKE_MODE", "")
    wanted = modes("launch-modes")
    mode = wanted[n - 1] if n <= len(wanted) else (sys.argv[2] or "direct")
    bend = fake_mode if bent.get(fake_mode) == mode else ""
    run_id = "run-%d-20261120" % n
    # The reviewer is served the published engine's model only when the launch
    # names that engine: the repository's own pin is dropped by a real run.
    engine = sys.argv[4] if len(sys.argv) > 4 else ""
    held = (load("policy.json", None) or {}).get("engines") or {}
    reviewer = "claude-opus-5-5"
    if engine in held and fake_mode != "engine-ignored":
        reviewer = held[engine]["crafts"]["senior-review"]["model"]
    execution = "projects/%s/locations/us-east5/jobs/%s/executions/%s" % (
        os.environ.get("FAKE_GCP_PROJECT", "fugaro-dev"), slug, "exec-%d" % n)
    route_by = {"openrouter": 0.31} if mode == "routed" else {}
    record = {
        "run_id": run_id, "status": "succeeded", "stage": "writeback",
        "outcome": "not_ready" if mode == "restore" else "ready",
        "execution": execution,
        "cost": {"model_usd": 0.42 if mode != "routed" else 0.61, "total_usd": 0.51,
                 "reported_usd": 0.31, "unreported_calls": 0, "route_by": route_by},
    }
    os.makedirs(os.path.join(state, "records"), exist_ok=True)
    with open(os.path.join(state, "records", run_id + ".json"), "w") as fh:
        json.dump(record, fh)
    calls = {
        "direct": [{"jsonPayload": {"message": "model call", "stage": "review",
                                    "model": "claude-sonnet-5-5",
                                    "serving_model": "claude-sonnet-5-5", "status": 200,
                                    "in": 900, "out": 140, "cache_read": 0,
                                    "cache_write_5m": 380, "charged_micros": 41000,
                                    "priced_as": "anthropic"}}],
        "routed": [{"jsonPayload": {"message": "model call", "stage": "review",
                                    "model": "claude-sonnet-5-5",
                                    "serving_model": "anthropic/claude-sonnet-5.5",
                                    "route": "openrouter", "status": 200,
                                    "in": 900, "out": 140, "cache_read": 0,
                                    "cache_write_5m": 380, "charged_micros": 61000,
                                    "priced_as": "route"}}],
        "restore": [{"jsonPayload": {"message": "model call", "stage": "implement",
                                     "model": "claude-sonnet-5-5",
                                     "serving_model": "claude-sonnet-5-5", "status": 200,
                                     "in": 700, "out": 60, "charged_micros": 20000,
                                     "priced_as": "anthropic"}}],
    }.get(mode, [])
    # A compared run's reviewer reads files: a second call, which on the direct
    # run reads the cache.
    if mode in ("direct", "routed") and fake_mode != mode + "-one-call":
        second = json.loads(json.dumps(calls[0]))
        if mode == "direct" and fake_mode != "direct-no-cache":
            second["jsonPayload"]["cache_read"] = 700
        calls.append(second)
    # The bends a case asks for, applied before the lines are written: the whole
    # point of these cases is what the CHECK reads out of them.
    if bend == "routed-with-a-cache-read":
        calls[-1]["jsonPayload"]["cache_read"] = 1500
    if bend in ("routed-no-call-line", "infra-error"):
        calls = []
    if bend == "direct-carries-a-route" and calls:
        calls[0]["jsonPayload"]["route"] = "openrouter"
    if bend == "routed-refused" and mode == "routed":
        for entry in calls:
            entry["jsonPayload"].update(status=403, serving_model="", charged_micros=0)
    if bend == "direct-refused-route" and mode == "direct":
        calls.append(json.loads(json.dumps(calls[0])))
        calls[-1]["jsonPayload"].update(route="openrouter", status=403)
    if bend == "routed-carries-no-route":
        for entry in calls:
            entry["jsonPayload"].pop("route", None)
    for entry in calls:
        payload = entry["jsonPayload"]
        if payload["stage"] == "review" and reviewer != "claude-sonnet-5-5":
            payload["model"] = payload["serving_model"] = reviewer
    os.makedirs(os.path.join(state, "calls"), exist_ok=True)
    with open(os.path.join(state, "calls", run_id + ".json"), "w") as fh:
        json.dump(calls, fh)
    # `listing-omits` is the case the check's by-id wait exists for: the run is
    # NOT written into the listing, so a wait that read the listing would never
    # see it end. The by-id read finds it all the same.
    if bend != "listing-omits":
        rows = load("runs.json", {"project": "fugaro", "runs": []})
        rows["runs"].append({
            "run": "%s/%s" % (slug, run_id), "repo": "edgeappinc/fugarosandbox", "run_id": run_id,
            "status": "succeeded", "stage": "writeback", "terminal": True,
            "settled": True, "started_at": "2026-11-20T16:00:00Z",
        })
        save("runs.json", rows)
    print(json.dumps({"project": "fugaro", "repo": "edgeappinc/fugarosandbox", "run_id": run_id,
                      "branch": "fugaro/20261120-160000-c%03d" % n, "status": "launched"}))
elif cmd == "update-env":
    if os.environ.get("FAKE_MODE") == "update-no-prices":
        print("fugaro: 0 to add, 0 to change, 0 to destroy.")
        print("fugaro: updated 0.8.0")
        sys.exit(0)
    jobs = load("jobs.json", [])
    for job in jobs:
        spec = job["spec"]["template"]["spec"]["template"]["spec"]["containers"][0]
        names = [e.get("name") for e in spec.get("env") or []]
        if "FUGARO_MODEL_PRICES" not in names:
            spec.setdefault("env", []).append({"name": "FUGARO_MODEL_PRICES",
                                               "value": "{}"})
    save("jobs.json", jobs)
    print("fugaro: 2 to add, 1 to change, 0 to destroy.")
    print("fugaro: the job's environment carries the project's model prices")
    print("fugaro: updated 0.8.0")
elif cmd == "jobs":
    print(json.dumps(load("jobs.json", [])))
else:
    sys.stderr.write("statectl: unknown command %s\n" % cmd)
    sys.exit(2)
STATE_EOF
  chmod +x "$1/bin/statectl"
}

# --------------------------------------------------------------------- fakes
write_fake_fugaro() { # dir
  mkdir -p "$1/bin"
  cat >"$1/bin/fugaro" <<'FUGARO_EOF'
#!/usr/bin/env bash
# A stand-in for `fugaro`, for scripts/live-checks/check50.sh's test only. The
# reads come from the state directory the case wrote; the writes change it the
# way the real CLI changes the installation, so the check's own next read sees
# what it just did.
set -euo pipefail
printf 'fugaro %s (in %s)\n' "$*" "$PWD" >>"$FAKE_LOG_DIR/fugaro.calls"
mode=${FAKE_MODE:-default}
json=$FAKE_JSON_DIR
state=$FAKE_STATE_DIR

case "${1:-}" in
version) printf '0.8.0\n' ;;
doctor)
  cat "$json/doctor.json"
  [ ! -f "$json/doctor.exit" ] || exit "$(cat "$json/doctor.exit")"
  ;;
project)
  case "${2:-}" in
  show) statectl project-show ;;
  routing)
    if [ "${3:-}" = "set" ]; then
      case "$mode" in
      routing-set-fails)
        printf 'fugaro: error: the routing switch cannot be written: this project has no route that claims the model\n' >&2
        exit 1
        ;;
      esac
      via=""
      models=()
      shift 3
      while [ $# -gt 0 ]; do
        case "$1" in
        --via) via=$2; shift 2 ;;
        --models) models+=("$2"); shift 2 ;;
        --project) printf 'fugaro: unknown flag: --project\n' >&2; exit 1 ;;
        *) shift ;;
        esac
      done
      statectl routing-set "$via" ${models[@]+"${models[@]}"}
      printf 'fugaro: routing.claude: via %s\n' "$via"
    fi
    ;;
  policy)
    if [ "${3:-}" = "publish" ]; then
      for arg in "$@"; do
        if [ "$arg" = "--delete" ] && [ ! -t 0 ] && [ -z "${FAKE_DELETE_OK:-}" ]; then
          printf 'fugaro: refusing to delete the published policy: this asks for the project name to be typed and stdin is not a terminal\n' >&2
          exit 1
        fi
      done
      case "$mode" in
      publish-fails)
        printf 'fugaro: error: the policy could not be written\n' >&2
        exit 1
        ;;
      esac
      statectl publish "$@"
    fi
    ;;
  esac
  ;;
engines)
  case "${2:-}" in
  set) statectl engine-set "$3" "$(printf '%s' "$5" | cut -d= -f2)" ;;
  rm) statectl engine-rm "$3" ;;
  esac
  ;;
models)
  case "${2:-}" in
  ls) statectl models-doc ;;
  price)
    [ "${3:-}" = "set" ] || exit 2
    in=""; out=""
    shift 3
    id=$1
    shift
    while [ $# -gt 0 ]; do
      case "$1" in
      --input-per-m) in=$2; shift 2 ;;
      --output-per-m) out=$2; shift 2 ;;
      *) shift ;;
      esac
    done
    statectl price "$id" "${in:-1}" "${out:-5}"
    printf 'fugaro: priced %s\n' "$id"
    ;;
  add)
    printf 'fugaro: error: %s is a Claude model: a provider route never claims one (D785)\n' "$3" >&2
    exit 1
    ;;
  provider)
    if [ "${3:-}" = "set" ]; then
      name=$4
      allow=""
      shift 4
      while [ $# -gt 0 ]; do
        case "$1" in
        --allow-data-to) allow=$2; shift 2 ;;
        *) shift ;;
        esac
      done
      case "$mode" in
      allow-fails)
        printf 'fugaro: error: allow_data_to could not be written\n' >&2
        exit 1
        ;;
      esac
      statectl allow "$name" "${allow:-edgeappinc/fugarosandbox}"
      printf 'fugaro: %s: allow_data_to written\n' "$name"
    fi
    ;;
  esac
  ;;
budget)
  if [ "${2:-}" = "prices" ]; then
    case "$mode" in
    no-prices)
      printf 'model prices, US dollars per million tokens\n'
      ;;
    *)
      # The real output's two header lines: longer than any short head of it.
      printf 'model prices, US dollars per million tokens (source https://platform.claude.com/docs/en/about-claude/pricing, checked 2026-12-25)\n'
      printf 'provider price catalog: https://openrouter.ai/api/v1/models, checked 2026-12-25 (4 days ago)\n'
      printf 'MODEL  INPUT  OUTPUT\n'
      printf 'anthropic/claude-haiku-4.5  $1  $5\n'
      printf 'anthropic/claude-opus-5.5  $5  $25\n'
      printf 'anthropic/claude-sonnet-5.5  $3  $15\n'
      ;;
    esac
  fi
  ;;
validate)
  n=$(cat "$state/validate-n" 2>/dev/null || echo 0)
  n=$((n + 1))
  printf '%s' "$n" >"$state/validate-n"
  wanted=$(sed -n "${n}p" "$json/validate-modes" 2>/dev/null || echo repo)
  [ -n "$wanted" ] || wanted=repo
  case "$wanted" in
  repo-accepts)
    printf 'fugaro: ok\n'
    exit 0
    ;;
  repo-invalid)
    printf 'workflows.web.job_profile (line 11): is now job_shape\n'
    exit 1
    ;;
  *)
    printf 'error: fugaro.yaml: unknown field "routing" (this is a repository config: the routing switch belongs to the operator project config, and a repository file is refused rather than ignored)\n'
    exit 1
    ;;
  esac
  ;;
runs)
  case "${2:-}" in
  show) statectl show "$3" ;;
  *) cat "$state/runs.json" ;;
  esac
  ;;
settings)
  local_file=${FAKE_CONFIG%.yaml}.local.yaml
  printf 'local_runs:\n    max_jobs: %s\n' "$4" >"$local_file"
  [ "$mode" != local-readonly ] || chmod 400 "$local_file"
  ;;
run)
  shift 1
  cat "${FAKE_CONFIG%.yaml}.local.yaml" >>"$FAKE_LOG_DIR/fugaro.calls" 2>/dev/null || true
  engine=""
  prev=""
  for arg in "$@"; do
    [ "$prev" != --engine ] || engine=$arg
    prev=$arg
  done
  statectl launch "" "${1:-}" "$engine"
  ;;
update)
  statectl update-env
  ;;
*)
  echo "fugaro: unexpected subcommand ${1:-}" >&2
  exit 1
  ;;
esac
FUGARO_EOF
  chmod +x "$1/bin/fugaro"
}

write_fake_gcloud() { # dir
  mkdir -p "$1/bin"
  cat >"$1/bin/gcloud" <<'GCLOUD_EOF'
#!/usr/bin/env bash
# A stand-in for `gcloud`, for scripts/live-checks/check50.sh's test only: the
# job list, the run's lines and the run's record come from the state directory,
# and nothing here reaches a project. There is no arm for a secret or a secret
# version: no job in this installation mounts a model key any more, and a check
# that still moved one would fail on the missing arm.
set -euo pipefail
printf 'gcloud %s (in %s)\n' "$*" "$PWD" >>"$FAKE_LOG_DIR/gcloud.calls"
state=$FAKE_STATE_DIR

case "${1:-}" in
config)
  if [ "${2:-}" = "get-value" ] && [ "${3:-}" = "account" ]; then
    printf 'chk50-owner@example.com\n'
  fi
  ;;
run)
  if [ "${2:-}" = "jobs" ] && [ "${3:-}" = "list" ]; then
    [ -z "${FAKE_JOBS_ERROR:-}" ] || { printf '%s\n' "$FAKE_JOBS_ERROR" >&2; exit 1; }
    statectl jobs
  fi
  ;;
logging)
  # The check's filter names the execution: the run is the record that names it,
  # and the lines are that run's.
  filter=${@: -1}
  exec_name=$(printf '%s' "$filter" | tr '"' '\n' | awk '/execution_name/{p=1;next} p && $0 != "=" {print; exit}')
  run=""
  for rec in "$state"/records/*.json; do
    [ -f "$rec" ] || continue
    case "$(cat "$rec")" in
    *"$exec_name"*) run=$(basename "$rec" .json) ;;
    esac
  done
  if [ -z "$run" ] || [ ! -f "$state/calls/$run.json" ]; then
    printf '[]\n'
    exit 0
  fi
  cat "$state/calls/$run.json"
  ;;
storage)
  # gcloud storage cat gs://fugaro-runs-<project>/runs/<slug>/<run>/result.json
  path=""
  for arg in "$@"; do
    case "$arg" in
    gs://*) path=$arg ;;
    esac
  done
  run=${path%/result.json}
  run=${run##*/}
  if [ ! -f "$state/records/$run.json" ]; then
    printf 'ERROR: (gcloud.storage.cat) NotFound: %s\n' "$path" >&2
    exit 1
  fi
  cat "$state/records/$run.json"
  ;;
*)
  echo "gcloud: unexpected subcommand ${1:-}" >&2
  exit 1
  ;;
esac
GCLOUD_EOF
  chmod +x "$1/bin/gcloud"
}

write_fake_git() { # dir
  mkdir -p "$1/bin"
  cat >"$1/bin/git" <<'GIT_EOF'
#!/usr/bin/env bash
# A stand-in for `git`, for scripts/live-checks/check50.sh's test only: the check
# reads the checkout's origin and its fugaro.yaml at HEAD, restores that file and
# compares it. All three are files of the state directory.
set -euo pipefail
printf 'git %s (in %s)\n' "$*" "$PWD" >>"$FAKE_LOG_DIR/git.calls"
[ "${1:-}" = "-C" ] && shift 2
case "${1:-}" in
remote)
  if [ "${2:-}" = "get-url" ] && [ "${3:-}" = "origin" ]; then
    [ -n "${FAKE_ORIGIN:-}" ] || exit 1
    printf '%s\n' "$FAKE_ORIGIN"
  fi
  ;;
show)
  if [ "${2:-}" = "HEAD:fugaro.yaml" ]; then
    cat "$FAKE_STATE_DIR/head-fugaro.yaml"
  fi
  ;;
checkout)
  if [ "${2:-}" = "--" ] && [ "${3:-}" = "fugaro.yaml" ]; then
    cp "$FAKE_STATE_DIR/head-fugaro.yaml" "$FAKE_CHECKOUT/fugaro.yaml"
  fi
  ;;
status)
  # What the check reads before it writes anything: ` M` when the working copy
  # differs from HEAD — a checkout the check refuses to write, because putting
  # the file back from HEAD would discard the change and leave the same empty
  # diff a discard leaves.
  if [ "${2:-}" = "--porcelain" ] && ! cmp -s "$FAKE_STATE_DIR/head-fugaro.yaml" "$FAKE_CHECKOUT/fugaro.yaml"; then
    printf ' M fugaro.yaml\n'
  fi
  ;;
diff)
  if [ "${2:-}" = "--quiet" ]; then
    cmp -s "$FAKE_STATE_DIR/head-fugaro.yaml" "$FAKE_CHECKOUT/fugaro.yaml" || exit 1
  elif [ "${2:-}" = "--stat" ]; then
    cmp -s "$FAKE_STATE_DIR/head-fugaro.yaml" "$FAKE_CHECKOUT/fugaro.yaml" || echo " fugaro.yaml | 2 +-"
  fi
  ;;
esac
GIT_EOF
  chmod +x "$1/bin/git"
}

# ------------------------------------------------------------------ documents
write_docs() { # dir
  local json=$1/json
  mkdir -p "$json"
  cat >"$json/doctor.json" <<JSON
{"version":1,"ok":true,"checks":[],"project":{"name":"fugaro","gcp_project":"$project","region":"us-east5","registry_host":"us-east5-docker.pkg.dev","base_images":{"base":"us-east5-docker.pkg.dev/p/fugaro-base:0.8.0"}}}
JSON
  cat >"$json/launch.json" <<JSON
{"project":"fugaro","repo":"edgeappinc/fugarosandbox","run_id":"run-1-20261120","branch":"fugaro/20261120-160000-c001","status":"launched"}
JSON
  printf 'direct routed restore\n' >"$json/launch-modes"
  # The clean checkout first, then the routing-key probe.
  printf 'repo-accepts\nrepo\n' >"$json/validate-modes"
}

# job_doc: the repository's job as `gcloud run jobs list` carries it, with the
# two env entries this check reads — FUGARO_REMOTE, which matches the job to the
# repository, and FUGARO_FIREBASE_API_KEY, a credential whose NAME is the only
# thing ever read. No entry here feeds the job a model key: the key reaches a run
# through the credentials service, and FUGARO_MODEL_PRICES is written by the fake
# `update` and read by the check as a name alone.
job_doc() { # job_doc
  cat <<JSON
[{"metadata":{"name":"fugaro-run-9f8e7d6c","labels":{"fugaro_repo":"$slug"},"updateTime":"2026-11-20T15:00:00Z"},"spec":{"template":{"spec":{"template":{"spec":{"containers":[{"image":"img","env":[{"name":"FUGARO_REMOTE","value":"$origin"},{"name":"FUGARO_FIREBASE_API_KEY","valueFrom":{"secretKeyRef":{"name":"fb-key","key":"latest"}}}]}]}}}}}}]
JSON
}

# The operator's project config, a repository checkout and the job list: the
# state the check finds before it writes anything. The word names what the
# published NODE reads, which is what the restore branches on, and the config
# written beside it is the operator's: `policy-routing` is the two of them
# agreeing, and `policy-routing-no-config` is a node that routes Claude while the
# config the check recorded names no switch of its own — the state a republish is
# refused from (buildProjectPolicy), which is the restore arm the case below
# measures.
write_installation() { # dir policy-word
  local dir=$1 word=${2:-policy-no-routing}
  mkdir -p "$dir/state/records" "$dir/state/calls" "$dir/home/.config/fugaro/projects"
  printf '0' >"$dir/state/launch-n"
  printf '0' >"$dir/state/validate-n"
  cat >"$dir/state/models.json" <<JSON
{"routes":[{"name":"openrouter","kind":"openai-compatible","base_url":"https://openrouter.invalid/api/v1","auth":"api-key","secret":"openrouter-api-key","models":["$claim"],"allow_data_to":[]}],"models":[{"id":"$claim","input_per_m":3,"output_per_m":15,"source":"catalog"}]}
JSON
  case "$word" in
  no-policy) printf 'null\n' >"$dir/state/policy.json" ;;
  policy-routing | policy-routing-no-config) printf '{"sources":["environment"],"budget":{"mode":"enforce"},"routing":{"claude":{"via":"openrouter","models":["claude-sonnet-5-5"]}}}\n' >"$dir/state/policy.json" ;;
  *) printf '{"sources":["environment"],"budget":{"mode":"enforce"}}\n' >"$dir/state/policy.json" ;;
  esac
  printf '{"project":"fugaro","runs":[],"totals":{"runs":0},"warnings":[]}\n' >"$dir/state/runs.json"
  job_doc >"$dir/state/jobs.json"
  if [ "$word" = policy-routing ]; then
    cat >"$dir/home/.config/fugaro/projects/fugaro.yaml" <<JSON
project: fugaro
providers:
  openrouter:
    kind: openai-compatible
    models: ["$claim"]
    allow_data_to: ["edgeappinc/fugarosandbox"]
routing:
  claude:
    via: openrouter
    models:
      - claude-sonnet-5-5
JSON
  else
    cat >"$dir/home/.config/fugaro/projects/fugaro.yaml" <<JSON
project: fugaro
providers:
  openrouter:
    kind: openai-compatible
    models: ["$claim"]
    allow_data_to: []
JSON
  fi
  mkdir -p "$dir/sandbox"
  cat >"$dir/sandbox/fugaro.yaml" <<JSON
project: fugaro
budget:
  mode: enforce
agent:
  models:
    coder: claude-sonnet-5-5
JSON
  cp "$dir/sandbox/fugaro.yaml" "$dir/state/head-fugaro.yaml"
}

prepare() { # dir [policy-word]
  local dir=$1
  mkdir -p "$dir/home" "$dir/state" "$dir/logs" "$dir/tmp"
  write_statectl "$dir"
  write_fake_fugaro "$dir"
  write_fake_gcloud "$dir"
  write_fake_git "$dir"
  write_docs "$dir"
  write_installation "$dir" "${2:-policy-no-routing}"
}

run_check() { # run_check DIR ENV... [-- ARGS...]
  local dir=$1
  shift
  local args=() cli=() bashargs=()
  while [ $# -gt 0 ] && [ "$1" != "--" ]; do
    args+=("$1")
    shift
  done
  if [ "${1:-}" = "--" ]; then
    shift
    cli=("$@")
  fi
  case "${cli[0]:-}" in
  -x | --xtrace)
    bashargs=(-x)
    cli=("${cli[@]:1}")
    ;;
  esac
  mkdir -p "$dir/state" "$dir/logs" "$dir/home" "$dir/tmp"
  : >"$dir/logs/gcloud.calls"
  : >"$dir/logs/fugaro.calls"
  : >"$dir/logs/git.calls"
  status=0
  # The agent markers are dropped from this test's own environment: the check
  # refuses a coding agent's session by name, and whatever started this file may
  # itself be one. A case that hands the check a marker of its own asks to keep
  # them.
  local unset_markers=(-u CLAUDECODE -u CLAUDE_CODE_ENTRYPOINT -u CLAUDE_CODE_REMOTE -u CURSOR_AGENT -u AI_AGENT)
  local arg
  for arg in ${args[@]+"${args[@]}"}; do
    case "$arg" in
    CLAUDECODE=* | AI_AGENT=* | CURSOR_AGENT=*) unset_markers=() ;;
    esac
  done
  # A case that bends the checkout or the repository names it here, before the
  # call: the check reads both from the fakes, and an env var handed to it would
  # be read by neither.
  local sandbox=${fake_sandbox-$dir/sandbox}
  env ${unset_markers[@]+"${unset_markers[@]}"} \
    PATH="$dir/bin:$PATH" HOME="$dir/home" TMPDIR="$dir/tmp" \
    FAKE_LOG_DIR="$dir/logs" FAKE_JSON_DIR="$dir/json" \
    FAKE_STATE_DIR="$dir/state" FAKE_ORIGIN="${fake_origin:-$origin}" \
    FAKE_CLAIM="$claim" FAKE_SLUG="$slug" FAKE_GCP_PROJECT="$project" \
    FAKE_CHECKOUT="$dir/sandbox" \
    FAKE_SHOW_FIXTURE="$show_fixture" \
    FAKE_CONFIG="$dir/home/.config/fugaro/projects/fugaro.yaml" \
    CHECK50_SANDBOX="$sandbox" \
    CHECK50_RUN_TIMEOUT_SECONDS="${CHECK50_RUN_TIMEOUT_SECONDS:-5}" \
    CHECK50_POLL_SECONDS=1 \
    CHECK50_CLI_TIMEOUT_SECONDS=10 \
    CHECK50_LAUNCH_TIMEOUT_SECONDS=10 \
    ${args[@]+"${args[@]}"} \
    bash ${bashargs[@]+"${bashargs[@]}"} "$script" ${cli[@]+"${cli[@]}"} \
    </dev/null >"$dir/out" 2>"$dir/err" || status=$?
  out=$(cat "$dir/out")
  err=$(cat "$dir/err")
  gcloud_calls=$(cat "$dir/logs/gcloud.calls")
  fugaro_calls=$(cat "$dir/logs/fugaro.calls")
  git_calls=$(cat "$dir/logs/git.calls")
  scratch=$(sed -n 's/^.*scratch directory: \([^ ]*\).*/\1/p' "$dir/err" | head -n 1)
  unset fake_sandbox fake_origin
}

# ------------------------------------------------------------------ assertions
assert_scratch_removed() { # what
  if [ -z "$scratch" ]; then
    fail "$1: the check never named a scratch directory"
    return 0
  fi
  [ ! -e "$scratch" ] || fail "$1: the scratch directory $scratch is still there"
}

assert_config_restored() { # dir what
  if cmp -s "$1/state/config.before" "$1/home/.config/fugaro/projects/fugaro.yaml"; then
    return 0
  fi
  fail "$2: the operator's config was not put back (its routing: block is still the check's)"
}

save_config_before() { # dir
  cp "$1/home/.config/fugaro/projects/fugaro.yaml" "$1/state/config.before"
}

# --------------------------------------------------------------- the test cases
test_help() {
  local dir=$work/help
  prepare "$dir"
  run_check "$dir" -- --help
  expect_status "$status" 0 "help"
  expect_contains "$out" "Check 50" "help: the header"
  expect_contains "$out" "what cache_read the routed run's own" "help: what it measures"
  expect_contains "$out" "check50.sh --sandbox <the sandbox repository checkout>" "help: the usage line"
  expect_contains "$out" "Knobs (all CHECK50_*)" "help: the knobs"
  expect_contains "$out" "No agent runs any step of it" "help: who runs it"
  expect_absent "$out" "ANTHROPIC_API_KEY" "help: no premise is left about a mounted key"
}

test_dry_run() {
  local dir=$work/dry-run
  prepare "$dir"
  run_check "$dir" CHECK50_DRY_RUN=1
  expect_status "$status" 0 "a dry run"
  expect_contains "$out" "FACT dry-run: PASS" "a dry run: the row"
  expect_contains "$out" "FACT the-number: INFO" "a dry run: the planned rows are not measured"
  expect_contains "$out" "FACT restore: INFO" "a dry run: nothing was written, so there is nothing to restore"
  expect_absent "$fugaro_calls" "fugaro run " "a dry run: no run is launched"
  expect_absent "$fugaro_calls" "policy publish" "a dry run: nothing is published"
  expect_absent "$gcloud_calls" "secrets" "a dry run: no secret is touched, and gcloud answers no secrets verb at all"
  assert_scratch_removed "a dry run"
}

test_happy_path() {
  local dir=$work/happy
  prepare "$dir"
  save_config_before "$dir"
  run_check "$dir"
  expect_status "$status" 0 "the happy path"
  local key
  for key in fugaro-version xtrace agent-session belong installation state-before switch \
    direct-run routed-run restore scratch-removed; do
    expect_contains "$out" "FACT $key: PASS" "the happy path: the $key row"
  done
  expect_contains "$out" "FACT the-number: INFO" "the happy path: the number is the answer, not a criterion"
  expect_contains "$out" "THE NUMBER: the routed run's reviewer-stage cache_read = 0" "the happy path: the number itself"
  expect_contains "$out" "Supporting facts:" "the happy path: the number is recorded with its support"
  expect_contains "$out" "the two records' cost.model_usd 0.42 (direct) and 0.61 (routed)" "the happy path: both cost figures are beside the number"
  expect_contains "$fugaro_calls" "fugaro project routing set claude --via openrouter --models claude-sonnet-5-5" "the happy path: the switch is written through the CLI"
  expect_absent "$fugaro_calls" "fugaro models add" "the happy path: no command claims a Claude ID on a route (D785)"
  expect_contains "$fugaro_calls" "fugaro project routing set claude --via direct" "the happy path: the direct half writes the inert switch"
  expect_contains "$fugaro_calls" "fugaro update --project fugaro" "the happy path: the job's environment is put back"
  # The premise this check was rewritten for: NO job mounts a model key any
  # more, and this check moves no secret version to prove anything.
  expect_absent "$gcloud_calls" "secrets" "the happy path: no secret is read or moved"
  expect_contains "$fugaro_calls" "fugaro engines set check50 --craft senior-review=claude-sonnet-5-5" "the happy path: the reviewer is pinned by an engine"
  expect_contains "$fugaro_calls" "--engine check50" "the happy path: the compared runs name the engine"
  expect_contains "$out" "the engine check50 is off the published policy" "the happy path: the engine is removed"
  expect_absent "$(cat "$dir/state/policy.json")" "check50" "the happy path: the node keeps no engine"
  assert_config_restored "$dir" "the happy path"
  assert_scratch_removed "the happy path"
}

test_the_number_reports_a_routed_cache_read() {
  local dir=$work/number
  prepare "$dir"
  run_check "$dir" FAKE_MODE=routed-with-a-cache-read
  expect_status "$status" 0 "a routed run that reports cache reads"
  expect_contains "$out" "THE NUMBER: the routed run's reviewer-stage cache_read = 1500" "the number: the value"
  expect_contains "$out" "DOES report cache reads" "the number: the reading"
}

test_a_direct_run_that_carries_a_route_is_a_finding() {
  local dir=$work/direct-routed
  prepare "$dir"
  save_config_before "$dir"
  run_check "$dir" FAKE_MODE=direct-carries-a-route
  expect_status "$status" 1 "a direct run that went down a provider"
  expect_contains "$out" "FACT direct-run: FAIL" "a direct run that went down a provider: the row"
  expect_contains "$out" "did not go direct at all" "a direct run that went down a provider: why it is a finding"
  expect_contains "$out" "no baseline to compare" "a direct run that went down a provider: the routed run has nothing to be compared with"
  assert_config_restored "$dir" "a direct run that went down a provider"
}

test_a_routed_run_that_carries_no_route_is_a_finding() {
  local dir=$work/routed-direct
  prepare "$dir"
  save_config_before "$dir"
  run_check "$dir" FAKE_MODE=routed-carries-no-route
  expect_status "$status" 1 "a routed run with no routed line"
  expect_contains "$out" "FACT routed-run: FAIL" "a routed run with no routed line: the row"
  expect_contains "$out" "did not reach the run, or the run resolved it away" "a routed run with no routed line: why it is a finding"
  expect_contains "$out" "there is no routed number to record" "a routed run with no routed line: the number is not a zero"
  expect_contains "$out" "FACT the-number: FAIL — no number was measured" "a routed run with no routed line: no number"
  expect_absent "$out" "THE NUMBER" "a routed run with no routed line: no cache_read is reported as the routed one"
  assert_config_restored "$dir" "a routed run with no routed line"
}

test_a_refused_routed_call_is_not_a_pass() {
  local dir=$work/routed-refused
  prepare "$dir"
  save_config_before "$dir"
  run_check "$dir" FAKE_MODE=routed-refused
  expect_status "$status" 2 "a refused routed call"
  expect_contains "$out" "FACT routed-run: FAIL" "a refused routed call: the row"
  expect_contains "$out" "were refused (HTTP 403)" "a refused routed call: why"
  expect_absent "$out" "THE NUMBER" "a refused routed call: no number"
  assert_config_restored "$dir" "a refused routed call"
}

test_a_refused_routed_line_fails_the_direct_run() {
  local dir=$work/direct-refused
  prepare "$dir"
  save_config_before "$dir"
  run_check "$dir" FAKE_MODE=direct-refused-route
  expect_contains "$out" "FACT direct-run: FAIL" "a refused routed line on the direct run: the row"
  assert_config_restored "$dir" "a refused routed line on the direct run"
}

test_a_reviewer_not_served_the_pin_stops_before_the_routed_run() {
  local dir=$work/engine-ignored
  prepare "$dir"
  save_config_before "$dir"
  run_check "$dir" FAKE_MODE=engine-ignored
  expect_status "$status" 1 "a reviewer not served the pin"
  expect_contains "$out" "reviewer was served claude-opus-5-5, not the pinned claude-sonnet-5-5" "not the pin: why"
  expect_contains "$out" "FACT the-number: FAIL — no number was measured" "not the pin: no number"
  [ "$(printf '%s\n' "$fugaro_calls" | grep -c '^fugaro run ')" = 2 ] || fail "not the pin: the routed run was launched"
  expect_absent "$(cat "$dir/state/policy.json")" "check50" "not the pin: the node keeps no engine"
  assert_config_restored "$dir" "not the pin"
}

test_a_reviewer_that_produced_no_line_is_not_measured() {
  local dir=$work/no-line
  prepare "$dir"
  save_config_before "$dir"
  run_check "$dir" FAKE_MODE=routed-no-call-line
  expect_status "$status" 2 "a reviewer stage that produced no model call line"
  expect_contains "$out" "FACT routed-run: FAIL" "a stage with no line: the row reads FAIL"
  expect_contains "$out" "recorded as" "a stage with no line: the register's rule"
  expect_contains "$out" "not produced" "a stage with no line: the rule"
  assert_config_restored "$dir" "a stage with no line"
}

test_no_baseline_stops_before_the_routed_run() {
  local mode dir
  for mode in direct-one-call direct-no-cache; do
    dir=$work/$mode
    prepare "$dir"
    save_config_before "$dir"
    run_check "$dir" FAKE_MODE=$mode
    expect_status "$status" 2 "$mode"
    expect_contains "$out" "FACT routed-run: INFO — not launched" "$mode: the routed row"
    expect_contains "$out" "FACT the-number: INFO — not measured" "$mode: no number"
    expect_absent "$out" "THE NUMBER" "$mode: no number is recorded"
    [ "$(grep -c -- '--engine check50' <<<"$fugaro_calls")" = 1 ] || fail "$mode: only the direct run is paid for"
    assert_config_restored "$dir" "$mode"
  done
}

test_a_routed_zero_from_one_call_is_not_measured() {
  local dir=$work/routed-one-call
  prepare "$dir"
  run_check "$dir" FAKE_MODE=routed-one-call
  expect_status "$status" 2 "a routed reviewer of one call"
  expect_contains "$out" "FACT the-number: INFO — not measured" "a routed reviewer of one call: no number"
  expect_absent "$out" "THE NUMBER" "a routed reviewer of one call: no number is recorded"
}

test_local_runs_are_off_for_the_runs_and_put_back() {
  local dir=$work/local-runs
  prepare "$dir"
  local file=$dir/home/.config/fugaro/projects/fugaro.local.yaml
  printf 'local_runs:\n    max_jobs: 2\n' >"$file"
  cp "$file" "$dir/state/local.before"
  run_check "$dir"
  expect_status "$status" 0 "a machine with local runs on"
  expect_contains "$fugaro_calls" "fugaro settings set local_runs.max_jobs 0" "local runs: turned off"
  expect_contains "$fugaro_calls" "max_jobs: 0" "local runs: off when a run is launched"
  expect_absent "$fugaro_calls" "max_jobs: 2" "local runs: no run is launched with them on"
  cmp -s "$dir/state/local.before" "$file" || fail "local runs: the file was not put back"
}

test_a_local_file_that_cannot_be_put_back_keeps_its_copy() {
  local dir=$work/local-readonly
  prepare "$dir"
  printf 'local_runs:\n    max_jobs: 2\n' >"$dir/home/.config/fugaro/projects/fugaro.local.yaml"
  run_check "$dir" FAKE_MODE=local-readonly
  expect_status "$status" 1 "a local file that cannot be written back"
  expect_contains "$out" "FACT restore: FAIL" "local restore failed: the row"
  expect_contains "$out" "cp $scratch/local-config.before" "local restore failed: the command"
  [ -f "$scratch/local-config.before" ] || fail "local restore failed: the copy was deleted"
}

test_a_job_without_the_price_table_passes() {
  local dir=$work/no-price-table
  prepare "$dir"
  save_config_before "$dir"
  run_check "$dir" FAKE_MODE=update-no-prices
  expect_status "$status" 0 "a shared job, whose environment carries no price table"
  expect_contains "$out" "FACT switch: PASS" "no price table: the row"
}

test_a_senior_absent_from_the_price_list_is_a_finding() {
  local dir=$work/no-prices
  prepare "$dir"
  run_check "$dir" FAKE_MODE=no-prices
  expect_status "$status" 1 "a senior absent from fugaro budget prices"
  expect_contains "$out" "FACT switch: FAIL" "a senior with no price row: the row"
  expect_contains "$out" "does not print $claim" "a senior with no price row: why it is a finding"
}

test_a_publish_that_fails_is_a_finding() {
  local dir=$work/publish-fails
  prepare "$dir"
  save_config_before "$dir"
  run_check "$dir" FAKE_MODE=publish-fails
  expect_status "$status" 1 "a publish that failed"
  expect_contains "$out" "FACT switch: FAIL" "a publish that failed: the row"
  expect_contains "$out" "the publish is what delivers the switch to a run" "a publish that failed: why it is a finding"
  expect_contains "$out" "FACT direct-run: FAIL" "a publish that failed: no run was launched against it"
  assert_config_restored "$dir" "a publish that failed"
}

test_a_switch_that_cannot_be_written_is_not_measured() {
  local dir=$work/routing-fails
  prepare "$dir"
  save_config_before "$dir"
  run_check "$dir" FAKE_MODE=routing-set-fails
  expect_status "$status" 2 "a switch the CLI refused to write"
  expect_contains "$out" "FACT switch: FAIL" "a switch that could not be written: the row reads FAIL"
  expect_contains "$err" "could NOT measure" "a switch that could not be written: the run ends as one that could not measure"
  assert_config_restored "$dir" "a switch that could not be written"
}

test_a_senior_no_route_claims_is_not_measured() {
  local dir=$work/unclaimed
  prepare "$dir"
  cat >"$dir/state/models.json" <<JSON
{"routes":[{"name":"openrouter","kind":"openai-compatible","base_url":"https://openrouter.invalid/api/v1","auth":"api-key","secret":"openrouter-api-key","models":[],"allow_data_to":[]}],"models":[{"id":"$claim","input_per_m":3,"output_per_m":15,"source":"catalog"}]}
JSON
  save_config_before "$dir"
  run_check "$dir"
  expect_status "$status" 2 "a senior no route claims"
  expect_contains "$out" "FACT switch: FAIL" "an unclaimed senior: the row reads FAIL"
  expect_contains "$out" "no command writes that claim" "an unclaimed senior: the hand-written line is named"
  expect_absent "$fugaro_calls" "fugaro models add" "an unclaimed senior: the refused command is not tried"
  expect_absent "$fugaro_calls" "fugaro project routing set" "an unclaimed senior: no switch is written"
  assert_config_restored "$dir" "an unclaimed senior"
}

test_a_repository_config_that_accepts_a_routing_key_is_a_finding() {
  local dir=$work/repo-accepts
  prepare "$dir"
  save_config_before "$dir"
  printf 'repo-accepts\nrepo-accepts\n' >"$dir/json/validate-modes"
  run_check "$dir"
  expect_status "$status" 1 "a repository config that tolerates a routing key"
  expect_contains "$out" "FACT switch: FAIL" "a repository config that tolerates it: the row"
  expect_contains "$out" "must be REFUSED and not ignored" "a repository config that tolerates it: why it is a finding"
  assert_config_restored "$dir" "a repository config that tolerates it"
}

test_an_invalid_repository_config_stops_before_anything_is_written() {
  local dir=$work/repo-invalid
  prepare "$dir"
  save_config_before "$dir"
  printf 'repo-invalid\n' >"$dir/json/validate-modes"
  run_check "$dir"
  expect_status "$status" 1 "an invalid repository config"
  expect_contains "$out" "is now job_shape" "an invalid repository config: its own reason"
  assert_config_restored "$dir" "an invalid repository config"
}

# A refusal for another reason is not the refusal of the routing key.
test_a_probe_refused_for_another_reason_is_not_a_pass() {
  local dir=$work/repo-other
  prepare "$dir"
  save_config_before "$dir"
  printf 'repo-accepts\nrepo-invalid\n' >"$dir/json/validate-modes"
  run_check "$dir"
  expect_status "$status" 1 "a probe refused for another reason"
  expect_contains "$out" "FACT switch: FAIL" "a probe refused for another reason: the row"
  assert_config_restored "$dir" "a probe refused for another reason"
}

test_no_policy_installation_is_left_with_no_policy() {
  local dir=$work/no-policy
  prepare "$dir" no-policy
  save_config_before "$dir"
  run_check "$dir" FAKE_DELETE_OK=1
  expect_status "$status" 0 "an installation with no published policy"
  expect_contains "$out" "FACT restore: PASS" "no policy before: the restore row"
  expect_contains "$out" "policy: deleted" "no policy before: the node is deleted again"
  expect_contains "$fugaro_calls" "fugaro project policy publish --delete --project fugaro" "no policy before: the delete is run through the CLI"
  assert_config_restored "$dir" "no policy before"
}

test_no_policy_installation_refuses_the_delete_without_a_terminal() {
  local dir=$work/no-policy-notty
  prepare "$dir" no-policy
  save_config_before "$dir"
  run_check "$dir"
  expect_status "$status" 1 "a delete with no terminal to confirm at"
  expect_contains "$out" "FACT restore: FAIL" "no policy before, no terminal: the restore row"
  expect_contains "$out" "STILL PUBLISHED" "no policy before, no terminal: the node is named as still published"
  expect_contains "$out" "type the project's name at the prompt" "no policy before, no terminal: the one command that finishes it"
  assert_config_restored "$dir" "no policy before, no terminal"
}

test_a_policy_routing_installation_is_republished() {
  local dir=$work/policy-routing
  prepare "$dir" policy-routing
  save_config_before "$dir"
  run_check "$dir"
  expect_status "$status" 0 "an installation whose policy already routed Claude"
  expect_contains "$out" "FACT state-before: PASS" "policy routing: the state before is recorded"
  expect_contains "$out" "policy: republished from the operator's config" "policy routing: the node is put back from the config"
  expect_absent "$(cat "$dir/state/policy.json")" "check50" "policy routing: the node keeps no engine"
  assert_config_restored "$dir" "policy routing"
}

test_a_republish_that_cannot_drop_the_switch_is_a_finding() {
  local dir=$work/policy-routing-no-config
  prepare "$dir" policy-routing-no-config
  save_config_before "$dir"
  run_check "$dir"
  expect_status "$status" 1 "a node that routes Claude with no switch in the config"
  expect_contains "$out" "FACT restore: FAIL" "a stuck switch: the restore row"
  expect_contains "$out" "STILL PUBLISHED" "a stuck switch: the node is named as still published"
  expect_contains "$out" "routes every Claude senior in this project through the provider" "a stuck switch: what it costs"
}

test_a_route_that_claims_the_senior_elsewhere_is_not_claimed_again() {
  local dir=$work/already-claimed
  prepare "$dir" policy-routing
  cat >"$dir/state/models.json" <<JSON
{"routes":[{"name":"openrouter","kind":"openai-compatible","base_url":"https://openrouter.invalid/api/v1","auth":"api-key","secret":"openrouter-api-key","models":["$claim"],"allow_data_to":["edgeappinc/fugarosandbox"]}],"models":[{"id":"$claim","input_per_m":3,"output_per_m":15,"source":"catalog"}]}
JSON
  save_config_before "$dir"
  run_check "$dir"
  expect_status "$status" 0 "a senior already claimed"
  expect_absent "$fugaro_calls" "fugaro models add" "a senior already claimed: nothing writes a claim"
  expect_absent "$fugaro_calls" "fugaro models provider set" "a senior already claimed: the safeguard is not written twice"
}

test_an_installation_with_no_route_is_not_measured() {
  local dir=$work/no-route
  prepare "$dir"
  cat >"$dir/state/models.json" <<JSON
{"routes":[],"models":[{"id":"$claim","input_per_m":3,"output_per_m":15,"source":"catalog"}]}
JSON
  run_check "$dir"
  expect_status "$status" 2 "a project with no provider route"
  expect_contains "$out" "FACT state-before: FAIL" "no route: the row reads FAIL"
  expect_contains "$out" "defines no provider route at all" "no route: the one thing to open first"
}

test_a_failed_job_list_names_gclouds_error() {
  local dir=$work/jobs-error
  prepare "$dir"
  run_check "$dir" FAKE_JOBS_ERROR="ERROR: (gcloud.run.jobs.list) Reauthentication failed."
  expect_status "$status" 2 "a job list gcloud refused"
  expect_contains "$out" "failed: ERROR: (gcloud.run.jobs.list) Reauthentication failed." "a refused job list: the row says why"
  expect_absent "$out" "has none to read" "a refused job list: it is not read as no job"
}

test_an_unpriced_senior_is_not_measured() {
  local dir=$work/unpriced
  prepare "$dir"
  cat >"$dir/state/models.json" <<JSON
{"routes":[{"name":"openrouter","kind":"openai-compatible","base_url":"https://openrouter.invalid/api/v1","auth":"api-key","secret":"openrouter-api-key","models":[],"allow_data_to":[]}],"models":[{"id":"$claim","input_per_m":0,"output_per_m":0,"source":"config"}]}
JSON
  run_check "$dir"
  expect_status "$status" 2 "a senior with no price row in the project"
  expect_contains "$out" "FACT state-before: FAIL" "an unpriced senior: the row reads FAIL"
  expect_contains "$out" "fugaro models price set $claim" "an unpriced senior: the one command that settles it"
}

test_a_run_that_never_ends_is_not_measured() {
  local dir=$work/never-ends
  prepare "$dir"
  save_config_before "$dir"
  run_check "$dir" CHECK50_RUN_TIMEOUT_SECONDS=0
  expect_status "$status" 2 "a run that had not ended"
  expect_contains "$out" "FACT direct-run: FAIL" "a run that had not ended: the row reads FAIL"
  expect_contains "$out" "had not ended after 0s" "a run that had not ended: the row says the run is not cancelled by the check"
  expect_contains "$out" "fugaro runs show" "a run that had not ended: how to follow it"
  expect_contains "$out" "fugaro logs" "a run that had not ended: how to read its log"
  assert_config_restored "$dir" "a run that had not ended"
}

# The wait reads the run BY ID: a reindex can leave a freshly launched run out
# of `runs ls`, and a wait that read the listing would then never see it end.
# The fake omits this run from the listing while `runs show` still reports it
# ended, which is exactly the input the old listing-based wait timed out on.
test_a_run_the_listing_omits_is_read_by_id() {
  local dir=$work/omitted
  prepare "$dir"
  save_config_before "$dir"
  run_check "$dir" FAKE_MODE=listing-omits
  expect_status "$status" 0 "a run the listing omits"
  expect_contains "$out" "FACT direct-run: PASS" "a run the listing omits: its calls are read and compared anyway"
  expect_contains "$fugaro_calls" "fugaro runs show run-1-20261120" "a run the listing omits: the wait reads the run by id"
  expect_absent "$fugaro_calls" "runs ls --repo" "a run the listing omits: the wait does not read the listing"
  assert_config_restored "$dir" "a run the listing omits"
  assert_scratch_removed "a run the listing omits"
}

# An `infra_error` run is terminal: its execution ended with no final record, so
# `outcome` is never set, and a wait that only looked for an outcome would sit
# until its bound. The check stops on the status instead.
test_an_infra_error_run_is_terminal() {
  local dir=$work/infra-error
  prepare "$dir"
  save_config_before "$dir"
  printf 'infra_error\n' >"$dir/state/show-status"
  run_check "$dir" FAKE_MODE=infra-error
  expect_status "$status" 2 "a run whose execution ended without a final record"
  expect_contains "$out" "FACT direct-run: FAIL" "an infra_error run: the row is measured, not a timeout"
  expect_contains "$out" "ended 'infra_error'" "an infra_error run: the status is the run's own"
  expect_absent "$out" "had not ended" "an infra_error run: the wait stopped on the terminal status"
  assert_config_restored "$dir" "an infra_error run"
}

# R6: the three `fugaro watch ${RUN_ID}` hints were a bug — `watch` takes no RUN
# — so each names the by-id read and the log read instead.
test_the_hints_name_runs_show_and_logs() {
  local dir=$work/hints
  prepare "$dir"
  local show_hints log_hints
  expect_absent "$(cat "$script")" "fugaro watch" "the hints: the stale watch command is gone"
  show_hints=$(grep -c 'fugaro runs show ${RUN_ID}' "$script" || true)
  [ "$show_hints" = 3 ] || fail "the hints: expected three 'fugaro runs show \${RUN_ID}' hints, got ${show_hints:-0}"
  log_hints=$(grep -c 'fugaro logs ${RUN_ID}' "$script" || true)
  [ "$log_hints" = 3 ] || fail "the hints: expected three 'fugaro logs \${RUN_ID}' hints, got ${log_hints:-0}"
}

test_a_checkout_with_an_uncommitted_pin_is_refused() {
  local dir=$work/dirty
  prepare "$dir"
  printf '\n# a change nobody committed\n' >>"$dir/sandbox/fugaro.yaml"
  save_config_before "$dir"
  run_check "$dir"
  expect_status "$status" 1 "a checkout whose fugaro.yaml is dirty"
  expect_contains "$err" "has uncommitted changes in this checkout" "a dirty checkout: the stop"
  expect_absent "$fugaro_calls" "fugaro run " "a dirty checkout: nothing is launched"
  assert_config_restored "$dir" "a dirty checkout"
}

test_another_origin_is_refused() {
  local dir=$work/other-origin
  prepare "$dir"
  save_config_before "$dir"
  fake_origin="https://github.com/someone/other.git"
  run_check "$dir"
  expect_status "$status" 1 "a checkout of another repository"
  expect_contains "$err" "Check 50 runs in the sandbox repository" "another origin: the stop"
  expect_absent "$fugaro_calls" "fugaro run " "another origin: nothing is launched"
  expect_absent "$fugaro_calls" "policy publish" "another origin: nothing is published"
}

test_another_project_is_refused() {
  local dir=$work/other-project
  prepare "$dir"
  save_config_before "$dir"
  cat >"$dir/json/doctor.json" <<JSON
{"version":1,"ok":true,"checks":[],"project":{"name":"someone-else","gcp_project":"someone-else-dev","region":"us-east5"}}
JSON
  run_check "$dir"
  expect_status "$status" 1 "a checkout that belongs to another project"
  expect_contains "$err" "Check 50 is written for $project" "another project: the stop"
}

test_belong_is_refused() {
  local dir=$work/belong
  prepare "$dir"
  save_config_before "$dir"
  run_check "$dir" CHECK50_REGION=belong-1
  expect_status "$status" 1 "a region naming belong"
  expect_contains "$err" "never run there" "belong: the stop"
  expect_absent "$fugaro_calls" "fugaro run " "belong: nothing is launched"
}

test_a_coding_agent_session_is_refused() {
  local dir=$work/agent
  prepare "$dir"
  save_config_before "$dir"
  run_check "$dir" CLAUDECODE=1
  expect_status "$status" 1 "a coding agent's session"
  expect_contains "$err" "this is a coding agent's session" "an agent session: the stop"
  expect_absent "$fugaro_calls" "fugaro run " "an agent session: nothing is launched"
  expect_absent "$fugaro_calls" "policy publish" "an agent session: nothing is published"
}

test_a_tracing_shell_is_refused() {
  local dir=$work/xtrace
  prepare "$dir"
  save_config_before "$dir"
  run_check "$dir" -- --xtrace
  expect_status "$status" 1 "a shell started with -x"
  expect_contains "$err" "this shell is tracing" "a tracing shell: the stop"
  expect_absent "$fugaro_calls" "fugaro run " "a tracing shell: nothing is launched"
}

test_a_missing_sandbox_is_refused() {
  local dir=$work/no-sandbox
  prepare "$dir"
  save_config_before "$dir"
  fake_sandbox=""
  run_check "$dir"
  expect_status "$status" 2 "no sandbox checkout"
  expect_contains "$err" "export CHECK50_SANDBOX=" "no sandbox: the one line says what to export"
  expect_contains "$err" "pass --sandbox <path>" "no sandbox: and the flag that means the same"
  expect_absent "$fugaro_calls" "policy publish" "no sandbox: nothing is published"
}

test_a_kept_scratch_directory_is_said_so() {
  local dir=$work/kept
  prepare "$dir"
  save_config_before "$dir"
  run_check "$dir" CHECK50_KEEP_SCRATCH=1
  expect_status "$status" 0 "a kept scratch directory"
  expect_contains "$out" "FACT scratch-removed: INFO" "a kept scratch: the row says it was kept on purpose"
  expect_contains "$err" "CHECK50_KEEP_SCRATCH is set" "a kept scratch: it says why"
  [ -e "$scratch" ] || fail "a kept scratch: the directory is gone after all"
  rm -rf "$scratch"
}

test_an_unknown_argument_is_refused() {
  local dir=$work/unknown-arg
  prepare "$dir"
  save_config_before "$dir"
  run_check "$dir" -- --nope
  expect_status "$status" 2 "an unknown argument"
  expect_contains "$err" "unknown argument: --nope" "an unknown argument: the refusal names it"
  expect_absent "$fugaro_calls" "policy publish" "an unknown argument: nothing is published"
}

# --------------------------------------------------------------------- the run
cases=(
  test_help
  test_dry_run
  test_happy_path
  test_the_number_reports_a_routed_cache_read
  test_a_direct_run_that_carries_a_route_is_a_finding
  test_a_routed_run_that_carries_no_route_is_a_finding
  test_a_refused_routed_call_is_not_a_pass
  test_a_refused_routed_line_fails_the_direct_run
  test_a_reviewer_not_served_the_pin_stops_before_the_routed_run
  test_a_reviewer_that_produced_no_line_is_not_measured
  test_a_job_without_the_price_table_passes
  test_no_baseline_stops_before_the_routed_run
  test_a_routed_zero_from_one_call_is_not_measured
  test_local_runs_are_off_for_the_runs_and_put_back
  test_a_local_file_that_cannot_be_put_back_keeps_its_copy
  test_a_senior_absent_from_the_price_list_is_a_finding
  test_a_publish_that_fails_is_a_finding
  test_a_switch_that_cannot_be_written_is_not_measured
  test_a_senior_no_route_claims_is_not_measured
  test_a_repository_config_that_accepts_a_routing_key_is_a_finding
  test_an_invalid_repository_config_stops_before_anything_is_written
  test_a_probe_refused_for_another_reason_is_not_a_pass
  test_no_policy_installation_is_left_with_no_policy
  test_no_policy_installation_refuses_the_delete_without_a_terminal
  test_a_policy_routing_installation_is_republished
  test_a_republish_that_cannot_drop_the_switch_is_a_finding
  test_a_route_that_claims_the_senior_elsewhere_is_not_claimed_again
  test_an_installation_with_no_route_is_not_measured
  test_a_failed_job_list_names_gclouds_error
  test_an_unpriced_senior_is_not_measured
  test_a_run_that_never_ends_is_not_measured
  test_a_run_the_listing_omits_is_read_by_id
  test_an_infra_error_run_is_terminal
  test_the_hints_name_runs_show_and_logs
  test_a_checkout_with_an_uncommitted_pin_is_refused
  test_another_origin_is_refused
  test_another_project_is_refused
  test_belong_is_refused
  test_a_coding_agent_session_is_refused
  test_a_tracing_shell_is_refused
  test_a_missing_sandbox_is_refused
  test_a_kept_scratch_directory_is_said_so
  test_an_unknown_argument_is_refused
)

for case in "${cases[@]}"; do
  if [ -n "${CHECK_TEST_ONLY:-}" ] && [ "$CHECK_TEST_ONLY" != "$case" ]; then continue; fi
  "$case"
done

if [ "$failures" -gt 0 ]; then
  echo "$failures failure(s)" >&2
  exit 1
fi
echo "check50_test.sh: all cases passed"
