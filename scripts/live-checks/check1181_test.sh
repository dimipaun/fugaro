#!/usr/bin/env bash
# Tests for scripts/live-checks/check1181.sh against a fake `fugaro` held to the
# real CLI's surface (lib/strict.sh) and a fake `gcloud` that fails the case if the
# script ever calls it. The fake models the update lease: `update` takes it, pins,
# renews it and stops when it is lost; `project lease` reads it with an age; a
# lease older than the TTL (2 seconds here) is dead. FAKE_BREAK makes it
# misbehave so each reading is shown to fail. NOTHING reaches a cloud.
#
# Usage: bash scripts/live-checks/check1181_test.sh
set -euo pipefail

here=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
script=$here/check1181.sh
export LIVE_CHECK_LIB=$here/lib
work=$(mktemp -d)
cleanup() {
  for f in "$work"/*.pid; do [ -e "$f" ] && kill -9 "$(cat "$f")" 2>/dev/null || true; done
  rm -rf "$work"
}
trap cleanup EXIT

failures=0
fail() {
  echo "FAIL: $*" >&2
  failures=$((failures + 1))
}
expect_status() { [ "$1" = "$2" ] || fail "$3: expected exit $2, got $1: $(head -c 1200 <<<"$out$err")"; }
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
shape=$(printf '%s ' "$1" "${2:-}" "${3:-}"; printf '%s\n' "$@" | grep '^--' | tr '\n' ' ' || true)
marker=${FAKE_SEEN:?}/$(printf '%s' "$shape" | tr -c 'A-Za-z0-9' _)
if [ ! -e "$marker" ]; then
  . "${LIVE_CHECK_LIB:?}/strict.sh"
  strict_fugaro_verify "$@" || exit $?
  : >"$marker"
fi
exec "$(dirname "$0")/fugaro-py" "${FAKE_PY:?}" "$@"
FAKE
chmod +x "$work/bin/gcloud" "$work/bin/fugaro"
# release checks the holder's command line, so the fake process is named for fugaro.
ln -s "$(python3 -c "import sys; print(sys.executable)")" "$work/bin/fugaro-py"
cat >"$work/fake.py" <<'FAKE'
import json, os, sys, time
d = os.environ["FAKE_DIR"]; me = os.environ["FAKE_MACHINE"]; brk = os.environ.get("FAKE_BREAK", "")
ttl = 2.0; lp = d + "/lease.json"; a = sys.argv[1:]
def lease():
    try: return json.load(open(lp))
    except FileNotFoundError: return None
def put(l): json.dump(l, open(lp + ".tmp", "w")); os.replace(lp + ".tmp", lp)
if a[:3] == ["project", "lease", "break"]:
    l = lease()
    if l is None: print("no update lease is held on project sbx"); sys.exit(0)
    if brk != "breaknoclear": os.remove(lp)
    print("removed the update lease of project sbx held by " + l["host"]); sys.exit(0)
if a[:2] == ["project", "lease"]:
    l = lease()
    if brk == "leasefail" and l is not None: print("reading the lease failed", file=sys.stderr); sys.exit(1)
    if l is None or time.time() - l["t"] > 3600: print(json.dumps({"project": "sbx", "held": False})); sys.exit(0)
    print(json.dumps({"project": "sbx", "held": True, "host": l["host"], "pid": l["pid"], "command": "update",
                      "age_seconds": int(time.time() - l["t"]), "pins": l["pins"]})); sys.exit(0)
if a[0] == "update":
    l = lease()
    live = l is not None and (time.time() - l["t"] < ttl or brk == "notakeover")
    if live and brk != "norefuse":
        if "--wait" not in a:
            print(l["host"] + " (pid " + str(l["pid"]) + ") is updating project sbx; --wait waits for it", file=sys.stderr); sys.exit(1)
        while lease() is not None and time.time() - lease()["t"] < ttl: time.sleep(0.2)
    mine = {"host": me, "pid": os.getpid(), "t": time.time(), "pins": {}}
    put(mine); time.sleep(0.3); mine["pins"] = {} if brk == "nopins" else {"layer": 1, "project": 2}; put(mine)
    end = time.time() + float(os.environ.get("FAKE_UPDATE_SECONDS", "0"))
    while time.time() < end:
        time.sleep(0.2); cur = lease()
        if cur is None: print("the update lease of project sbx was released; this run stopped there", file=sys.stderr); sys.exit(1)
        if cur["pid"] != os.getpid(): print(cur["host"] + " took over the update lease of project sbx; this run stopped there", file=sys.stderr); sys.exit(1)
        cur["t"] = time.time(); put(cur)
    if lease() and lease()["pid"] == os.getpid(): os.remove(lp)
    sys.exit(0)
print("fake fugaro: unhandled " + " ".join(a), file=sys.stderr); sys.exit(3)
FAKE

fresh() { rm -rf "$work/d" "$work"/*.pid "$work"/*.log; mkdir -p "$work/d"; : >"$work/d/gcloud-called"; }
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
    CHECK1181_POLL=1 CHECK1181_HOLD_WAIT=20 CHECK1181_TTL=2 CHECK1181_FAST=5 CHECK1181_HOLDER="*fake.py*update*" CHECK1181_PIDFILE="$work/hold.pid" \
    "${envs[@]}" bash "$script" "$@" 2>"$work/err")
  rc=$?
  set -e
  err=$(cat "$work/err")
}
HOLD="FAKE_UPDATE_SECONDS=60"

test_hold_refuse_takeover_release() {
  fresh
  sc A $HOLD -- hold --project sbx; expect_status "$rc" 0 "hold"
  expect_row "$out" pin PASS "pins on the lease"
  sc B FAKE_X=1 -- refuse --project sbx; expect_status "$rc" 0 "refuse"
  expect_row "$out" refuse PASS "named the holder"
  expect_row "$out" fast PASS "fast"
  sc B FAKE_X=1 -- takeover --project sbx; expect_status "$rc" 0 "takeover"
  expect_row "$out" takeover PASS "took over"
  expect_row "$out" released PASS "released"
  sc A FAKE_X=1 -- release --project sbx; expect_status "$rc" 0 "release"
  expect_row "$out" stopped PASS "the old update stopped"
  [ ! -s "$work/d/gcloud-called" ] || fail "the script called gcloud"
}

test_break() {
  fresh
  sc A $HOLD -- hold --project sbx
  sc B FAKE_X=1 -- break --project sbx; expect_status "$rc" 0 "break"
  expect_row "$out" break PASS "removed"
  expect_row "$out" cleared PASS "cleared"
  sc A FAKE_X=1 -- release --project sbx; expect_status "$rc" 0 "release after break"
  expect_row "$out" stopped PASS "stopped after the break"
}

test_wait() {
  fresh
  sc A $HOLD -- hold --project sbx
  sc B FAKE_X=1 -- wait --project sbx; expect_status "$rc" 0 "wait"
  expect_row "$out" wait PASS "waited and finished"
  sc A FAKE_X=1 -- release --project sbx
}

test_norefuse_fails() {
  fresh
  sc A $HOLD -- hold --project sbx
  sc B FAKE_BREAK=norefuse -- refuse --project sbx
  expect_status "$rc" 1 "an update that does not refuse"
  expect_row "$out" refuse FAIL "no refusal"
  sc A FAKE_X=1 -- release --project sbx
}

test_break_that_does_not_clear_fails() {
  fresh
  sc A $HOLD -- hold --project sbx
  sc B FAKE_BREAK=breaknoclear -- break --project sbx
  expect_status "$rc" 1 "a break that leaves the lease"
  expect_row "$out" cleared FAIL "the lease is still held"
  rm -f "$work/d/lease.json"
  sc A FAKE_X=1 -- release --project sbx
}

test_takeover_that_never_happens_fails() {
  fresh
  sc A $HOLD -- hold --project sbx
  sc B FAKE_BREAK=notakeover -- takeover --project sbx
  expect_status "$rc" 1 "a lease that never expires"
  expect_row "$out" takeover FAIL "no takeover"
  sc A FAKE_X=1 -- release --project sbx
}

test_no_pins_is_not_a_hold() {
  fresh
  sc A FAKE_UPDATE_SECONDS=60 FAKE_BREAK=nopins CHECK1181_HOLD_WAIT=4 -- hold --project sbx
  expect_status "$rc" 2 "a lease with no pins"
  expect_contains "$out$err" "no lease with pins" "says why"
  [ ! -e "$work/hold.pid" ] || fail "the pidfile stayed after the stop"
}

test_stale_pid_is_not_signalled() {
  fresh
  # A pid of a live process that is not fugaro: the script must leave it alone.
  sleep 30 &
  other=$!
  echo "$other" >"$work/hold.pid"
  sc A FAKE_X=1 -- release --project sbx
  expect_status "$rc" 2 "a stale pid"
  expect_contains "$out$err" "is not a fugaro update" "says why"
  kill -0 "$other" 2>/dev/null || fail "the unrelated process was signalled"
  [ ! -e "$work/hold.pid" ] || fail "the stale pidfile stayed"
  kill "$other" 2>/dev/null || true
  wait "$other" 2>/dev/null || true
}

test_lookalike_pid_is_not_signalled() {
  fresh
  # argv is `python3 -c ... fugaro update`: it names fugaro and update but is not fugaro update.
  python3 -c "import time; time.sleep(100)" fugaro update 2>/dev/null &
  other=$!
  echo "$other" >"$work/hold.pid"
  sc A CHECK1181_HOLDER= -- release --project sbx
  expect_status "$rc" 2 "a lookalike pid under the default match"
  expect_contains "$out$err" "is not a fugaro update" "says why"
  kill -0 "$other" 2>/dev/null || fail "the lookalike was signalled"
  kill "$other" 2>/dev/null || true
  wait "$other" 2>/dev/null || true
}

test_hold_abort_kills_its_update() {
  fresh
  sc A FAKE_UPDATE_SECONDS=60 FAKE_BREAK=leasefail -- hold --project sbx
  expect_status "$rc" 2 "a lease that cannot be read"
  [ ! -e "$work/hold.pid" ] || fail "the pidfile stayed"
  pid=$(python3 -c 'import json,sys; print(json.load(open(sys.argv[1]))["pid"])' "$work/d/lease.json")
  sleep 1
  ! kill -0 "$pid" 2>/dev/null || fail "the update the aborted hold started is still running"
}

test_dry_run_starts_nothing() {
  fresh
  sc A $HOLD -- hold --project sbx --dry-run
  expect_status "$rc" 0 "hold dry run"
  expect_contains "$out" "DRY RUN" "says so"
  [ ! -e "$work/hold.pid" ] && [ ! -e "$work/d/lease.json" ] || fail "a dry run started an update"
  sc A $HOLD -- hold --project sbx
  sc B FAKE_X=1 -- break --project sbx --dry-run
  expect_status "$rc" 0 "break dry run"
  [ -e "$work/d/lease.json" ] || fail "a break dry run removed the lease"
  sc A FAKE_X=1 -- release --project sbx
}

test_stops() {
  fresh
  sc B FAKE_X=1 -- refuse --project sbx
  expect_status "$rc" 2 "refuse with no lease"
  sc A $HOLD -- hold --project sbx
  sc A $HOLD -- hold --project sbx
  expect_status "$rc" 2 "hold over a held lease"
  sc A FAKE_X=1 -- release --project sbx
  sc A FAKE_X=1 -- release --project sbx
  expect_status "$rc" 2 "release with nothing frozen"
  sc A CLAUDECODE=1 -- hold --project sbx
  expect_status "$rc" 2 "agent session"
  expect_contains "$out$err" "coding agent's session" "agent says why"
  sc A FAKE_X=1 -- hold --project BELONG
  expect_status "$rc" 2 "belong"
  sc A FAKE_X=1 -- hold
  expect_status "$rc" 2 "no project"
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

t test_hold_refuse_takeover_release
t test_break
t test_wait
t test_norefuse_fails
t test_break_that_does_not_clear_fails
t test_takeover_that_never_happens_fails
t test_no_pins_is_not_a_hold
t test_stale_pid_is_not_signalled
t test_lookalike_pid_is_not_signalled
t test_hold_abort_kills_its_update
t test_dry_run_starts_nothing
t test_stops

if [ "$failures" -ne 0 ]; then
  echo "$failures failure(s)" >&2
  exit 1
fi
echo "check1181_test.sh: ok"
