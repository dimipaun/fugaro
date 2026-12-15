#!/usr/bin/env bash
# Tests for scripts/live-checks/check1180.sh against a fake `fugaro` held to the
# real CLI's surface (lib/strict.sh) and a fake `gcloud` that fails the case if the
# script ever calls it. The fake models the bucket the check proves: two machines
# (FAKE_MACHINE) share one bucket of two documents, a publish merges when the
# bucket moved, the same key changed on both sides is a conflict that writes
# nothing, and FAKE_BREAK makes it misbehave so each reading is shown to fail.
# NOTHING reaches a cloud or an installation.
#
# Usage: bash scripts/live-checks/check1180_test.sh
set -euo pipefail

here=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
script=$here/check1180.sh
export LIVE_CHECK_LIB=$here/lib
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT

failures=0
fail() {
  echo "FAIL: $*" >&2
  failures=$((failures + 1))
}
expect_status() { [ "$1" = "$2" ] || fail "$3: expected exit $2, got $1: $(head -c 1200 <<<"$out")"; }
expect_contains() { case "$1" in *"$2"*) ;; *) fail "$3: expected '$2'; got: $(head -c 1200 <<<"$1")" ;; esac; }
expect_row() { # out key state what
  awk -v k="$2" -v s="$3" '$1 == k && $2 == s { f = 1 } END { exit !f }' <<<"$1" ||
    fail "$4: expected row '$2' to read $3; got: $(head -c 1200 <<<"$1")"
}

mkdir -p "$work/bin" "$work/seen"
cat >"$work/bin/gcloud" <<'FAKE'
#!/usr/bin/env bash
echo "gcloud $*" >>"${FAKE_DIR:?}/gcloud-called"
exit 99
FAKE
cat >"$work/bin/fugaro" <<'FAKE'
#!/usr/bin/env bash
set -euo pipefail
shape=$(printf '%s ' "$1" "${2:-}"; printf '%s\n' "$@" | grep '^--' | tr '\n' ' ' || true)
marker=${FAKE_SEEN:?}/$(printf '%s' "$shape" | tr -c 'A-Za-z0-9' _)
if [ ! -e "$marker" ]; then
  . "${LIVE_CHECK_LIB:?}/strict.sh"
  strict_fugaro_verify "$@" || exit $?
  : >"$marker"
fi
exec python3 "${FAKE_PY:?}" "$@"
FAKE
chmod +x "$work/bin/gcloud" "$work/bin/fugaro"
cat >"$work/fake.py" <<'FAKE'
import json, os, sys
d = os.environ["FAKE_DIR"]; m = os.environ["FAKE_MACHINE"]; brk = os.environ.get("FAKE_BREAK", "")
def load(p, dflt):
    try:
        return json.load(open(p))
    except FileNotFoundError:
        return dflt
def save(p, v):
    os.makedirs(os.path.dirname(p), exist_ok=True); json.dump(v, open(p, "w"))
def doc(k): return "layer" if k.startswith("governance.") else "project"
bp = lambda n: d + "/bucket/" + n + ".json"
mp = lambda n: d + "/" + m + "/" + n + ".json"
a = sys.argv[1:]
def flag(n): return n in a
def val(n):
    return a[a.index(n) + 1] if n in a else None
def bucket(n): return load(bp(n), {"gen": 0, "kv": {}})
def local(n): return load(mp(n), {"base": 0, "basekv": {}, "kv": {}})
if a[:2] == ["settings", "set"] or a[:2] == ["settings", "unset"]:
    k = a[2]
    if a[1] == "set" and k.startswith("governance.stage_budget."):
        try: ok = 0 <= float(a[3]) < 1
        except ValueError: ok = False
        if not ok:
            print("would not read back after the edit: " + k + ": must be 0 (the default) or a fraction of the run's cap between 0 and 1: the cap stays the ceiling whatever a stage is given", file=sys.stderr); sys.exit(1)
    if flag("--dry-run"):
        print(json.dumps({"version": 1, "key": k, "changed": True})); sys.exit(0)
    n = doc(k); l = local(n)
    # The real command refuses an unset that leaves an empty block of a layer's defaults.
    if a[1] == "unset" and n == "layer" and brk == "emptyblock":
        print("would not read back after the edit: defaults.agent: is a block of fugaro.yaml keys, so it must be a mapping of them", file=sys.stderr); sys.exit(1)
    if a[1] == "set": l["kv"][k] = a[3]
    else: l["kv"].pop(k, None)
    save(mp(n), l); sys.exit(0)
if a[:2] == ["settings", "get"]:
    for n in ("layer", "project"):
        if a[2] in local(n)["kv"]:
            print(json.dumps({"version": 1, "settings": [{"key": a[2], "value": local(n)["kv"][a[2]]}]})); sys.exit(0)
    print(json.dumps({"version": 1, "settings": [{"key": a[2], "value": "unset"}]})); sys.exit(0)
if a[:2] == ["config", "pull"]:
    for n in ("layer", "project"):
        b = bucket(n); l = local(n)
        if flag("--theirs") or not l["kv"] or True:
            for k, v in b["kv"].items():
                if flag("--theirs") or k not in l["kv"] or l["kv"][k] == l["basekv"].get(k): l["kv"][k] = v
            for k in [k for k in l["kv"] if k not in b["kv"] and k in l["basekv"]]: l["kv"].pop(k)
        l["base"] = b["gen"]; l["basekv"] = dict(b["kv"]); save(mp(n), l)
    sys.exit(0)
if a[:2] == ["config", "status"]:
    for n in ("layer", "project"):
        if bucket(n)["gen"] != local(n)["base"]: print(n + ": the bucket moved (fugaro config pull)")
        else: print(n + ": up to date")
    sys.exit(0)
if a[:2] == ["config", "history"]:
    only = val("--document"); docs = []
    for n in ("layer", "project"):
        if only in (None, n): docs.append({"document": n, "generations": [{"generation": str(i)} for i in range(bucket(n)["gen"])]})
    print(json.dumps({"version": 1, "project": "sandbox", "documents": docs})); sys.exit(0)
if a[0] == "apply":
    changed = {}
    for n in ("layer", "project"):
        b = bucket(n); l = local(n)
        dirty = {k: v for k, v in l["kv"].items() if l["basekv"].get(k) != v}
        gone = [k for k in l["basekv"] if k not in l["kv"]]
        if not dirty and not gone: continue
        for k, v in dirty.items():
            if b["kv"].get(k) != l["basekv"].get(k) and b["kv"].get(k) != v and brk != "overwrite":
                print("nothing was published: conflict on " + k, file=sys.stderr); sys.exit(1)
        changed[n] = (b, l, dirty, gone)
    for n, (b, l, dirty, gone) in changed.items():
        b["kv"].update(dirty)
        for k in gone: b["kv"].pop(k, None)
        b["gen"] += 2 if brk == "extra_gen" else 1
        save(bp(n), b); l["base"] = b["gen"]; l["basekv"] = dict(b["kv"]); l["kv"] = dict(b["kv"]); save(mp(n), l)
    sys.exit(0)
print("fake fugaro: unhandled " + " ".join(a), file=sys.stderr); sys.exit(3)
FAKE

# fresh: an empty bucket and no machine state.
fresh() { rm -rf "$work/d"; mkdir -p "$work/d"; : >"$work/d/gcloud-called"; }
# sc MACHINE ENV... -- ARGS...: runs the script as that machine; sets out, err, rc.
sc() {
  local machine=$1
  shift
  local envs=()
  while [ "$1" != -- ]; do envs+=("$1"); shift; done
  shift
  set +e
  out=$(cd "$work" && env -i HOME="$work" TMPDIR="$work" PATH="$work/bin:/usr/bin:/bin:/opt/homebrew/bin:/usr/local/bin" \
    FAKE_DIR="$work/d" FAKE_MACHINE="$machine" FAKE_SEEN="$work/seen" FAKE_PY="$work/fake.py" LIVE_CHECK_LIB="$here/lib" \
    "${envs[@]}" bash "$script" "$@" 2>"$work/err")
  rc=$?
  set -e
  err=$(cat "$work/err")
}

test_full_flow() {
  fresh
  sc B FAKE_X=1 -- pull --project sbx; expect_status "$rc" 0 "B pull"
  sc A FAKE_X=1 -- a --project sbx; expect_status "$rc" 0 "A a"
  expect_row "$out" generation PASS "one generation each"
  sc B FAKE_X=1 -- b --project sbx; expect_status "$rc" 0 "B b"
  expect_row "$out" stale PASS "B was stale"
  expect_row "$out" merge PASS "B merged"
  expect_row "$out" both PASS "both machines' keys"
  sc A FAKE_X=1 -- conflict --project sbx; expect_status "$rc" 0 "A conflict"
  expect_row "$out" refused PASS "same key refused"
  expect_row "$out" nothing PASS "nothing written"
  expect_row "$out" settle PASS "settled with theirs"
  sc A FAKE_X=1 -- restore --project sbx; expect_status "$rc" 0 "restore"
  expect_contains "$out" "CHECK 1180 RESULT: PASS (exit 0)" "restore result"
  [ ! -s "$work/d/gcloud-called" ] || fail "the script called gcloud"
}

test_a_b_level_with_the_bucket_is_not_stale() {
  fresh
  sc A FAKE_X=1 -- a --project sbx
  # B pulls AFTER A published, so it is current and the stale reading must fail.
  sc B FAKE_X=1 -- pull --project sbx
  sc B FAKE_X=1 -- b --project sbx
  expect_status "$rc" 1 "a current B"
  expect_row "$out" stale FAIL "a B level with the bucket is not stale"
}

test_overwrite_fails_conflict() {
  fresh
  sc B FAKE_X=1 -- pull --project sbx
  sc A FAKE_X=1 -- a --project sbx
  sc B FAKE_X=1 -- b --project sbx
  sc A FAKE_BREAK=overwrite -- conflict --project sbx
  expect_status "$rc" 1 "a publisher that overwrites"
  expect_row "$out" refused FAIL "an overwrite is not a refusal"
  expect_row "$out" nothing FAIL "the overwrite wrote"
}

test_extra_generation_fails() {
  fresh
  sc B FAKE_X=1 -- pull --project sbx
  sc A FAKE_BREAK=extra_gen -- a --project sbx
  expect_status "$rc" 1 "two generations for one apply"
  expect_row "$out" generation FAIL "more than one generation"
}

test_dry_run_writes_nothing() {
  fresh
  sc A FAKE_X=1 -- a --project sbx --dry-run
  expect_status "$rc" 0 "dry run"
  expect_contains "$out" "DRY RUN" "dry run says so"
  [ ! -e "$work/d/bucket/layer.json" ] && [ ! -e "$work/d/A/layer.json" ] || fail "a dry run wrote"
}

test_failed_unset_says_so_and_fails() {
  fresh
  sc B FAKE_X=1 -- pull --project sbx
  sc A FAKE_X=1 -- a --project sbx
  sc A FAKE_BREAK=emptyblock -- restore --project sbx
  expect_status "$rc" 1 "a refused unset"
  expect_contains "$out" "failed, run: fugaro settings unset governance.stage_budget.fix --layer project" "the manual line"
}

test_value_is_matched_exactly() {
  fresh
  sc B FAKE_X=1 -- pull --project sbx
  sc A FAKE_X=1 -- a --project sbx
  sc B FAKE_X=1 -- b --project sbx
  # A's budget is 0.4: 0.45 must not satisfy it.
  python3 - "$work/d/B/layer.json" <<'PY'
import json, sys
p = sys.argv[1]; l = json.load(open(p)); l["kv"]["governance.stage_budget.fix"] = "0.45"; json.dump(l, open(p, "w"))
PY
  fugaro_out=$(cd "$work" && env PATH="$work/bin:$PATH" FAKE_DIR="$work/d" FAKE_MACHINE=B FAKE_SEEN="$work/seen" FAKE_PY="$work/fake.py" LIVE_CHECK_LIB="$here/lib" fugaro settings get governance.stage_budget.fix)
  expect_contains "$fugaro_out" '"0.45"' "the fake serves 0.45"
  # settings_say is the script's own function: cut it out and run it against 0.45.
  body=$(awk '/^settings_say\(\) \{/,/^\}/' "$script")
  if (cd "$work" && env PATH="$work/bin:$PATH" FAKE_DIR="$work/d" FAKE_MACHINE=B FAKE_SEEN="$work/seen" FAKE_PY="$work/fake.py" LIVE_CHECK_LIB="$here/lib" bash -c "$body; settings_say governance.stage_budget.fix 0.4"); then
    fail "settings_say matched 0.4 against 0.45"
  fi
}

test_out_of_range_budget_stops_before_any_write() {
  fresh
  sc B FAKE_X=1 -- pull --project sbx
  sc A CHECK1180_A_BUDGET=5 -- a --project sbx
  expect_status "$rc" 2 "a budget of 5"
  expect_contains "$out$err" "must be 0 (the default) or a fraction" "the refusal is quoted"
  [ ! -e "$work/d/bucket/layer.json" ] || fail "a refused dry run wrote to the bucket"
}

test_guards() {
  fresh
  sc A CLAUDECODE=1 -- pull --project sbx
  expect_status "$rc" 2 "agent session"
  expect_contains "$out$err" "coding agent's session" "agent says why"
  sc A FAKE_X=1 -- pull --project Belong-prod
  expect_status "$rc" 2 "belong"
  expect_contains "$out$err" "never belong" "belong says why"
  sc A FAKE_X=1 -- pull
  expect_status "$rc" 2 "no project"
  sc A FAKE_X=1 -- sideways --project sbx
  expect_status "$rc" 2 "unknown step"
  [ ! -e "$work/d/A" ] || fail "a guard stop wrote state"
}

t() {
  if [ -n "${CHECK_TEST_ONLY:-}" ]; then
    [ "$1" = "$CHECK_TEST_ONLY" ] || return 0
  elif [ -n "${CHECK_TEST_SHARD:-}" ]; then
    [ $((${t_i:=$((t_i + 1))} % ${CHECK_TEST_SHARD#*/})) -eq "${CHECK_TEST_SHARD%/*}" ] || return 0
  fi
  "$@"
}
t_i=0

t test_full_flow
t test_a_b_level_with_the_bucket_is_not_stale
t test_overwrite_fails_conflict
t test_extra_generation_fails
t test_dry_run_writes_nothing
t test_failed_unset_says_so_and_fails
t test_value_is_matched_exactly
t test_out_of_range_budget_stops_before_any_write
t test_guards

if [ "$failures" -ne 0 ]; then
  echo "$failures failure(s)" >&2
  exit 1
fi
echo "check1180_test.sh: ok"
