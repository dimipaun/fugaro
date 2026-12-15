#!/usr/bin/env bash
# Tests for scripts/live-checks/check1182.sh against a fake `fugaro` held to the
# real CLI's surface (lib/strict.sh) and a REAL git bare repository in a temp
# directory as the mirror. The fake's `apply` publishes a layer generation and
# appends a commit to the mirror's fugaro/config-mirror the way the service
# does; FAKE_BREAK makes it misbehave so each reading is shown to fail. A fake
# `gcloud` fails the case if the script ever calls it. NOTHING reaches a cloud.
#
# Usage: bash scripts/live-checks/check1182_test.sh
set -euo pipefail

here=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
script=$here/check1182.sh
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
import json, os, subprocess, sys, tempfile
d = os.environ["FAKE_DIR"]; brk = os.environ.get("FAKE_BREAK", ""); mirror = os.environ["FAKE_MIRROR"]
st = d + "/state.json"
def load():
    try: return json.load(open(st))
    except FileNotFoundError: return {"gen": 0, "kv": {}, "pending": None}
a = sys.argv[1:]
s = load()
def git(*args, cwd=None): subprocess.run(["git", *args], cwd=cwd, check=True, capture_output=True)
if a[:2] in (["settings", "set"], ["settings", "unset"]):
    if "--dry-run" in a:
        print(json.dumps({"version": 1, "key": a[2], "old": s["kv"].get(a[2], ""), "changed": True})); sys.exit(0)
    if a[1] == "set": s["kv"][a[2]] = a[3]
    else: s["kv"].pop(a[2], None)
    json.dump(s, open(st, "w")); sys.exit(0)
if a[:2] == ["config", "history"]:
    print(json.dumps({"version": 1, "project": "sbx", "documents": [{"document": "layer", "generations": [{"generation": str(i)} for i in range(1, s["gen"] + 1)]}]})); sys.exit(0)
if a[0] == "apply":
    if brk == "applyfails": print("nothing was published", file=sys.stderr); sys.exit(1)
    if brk != "nopublish": s["gen"] += 1
    json.dump(s, open(st, "w"))
    if brk == "nomirror": sys.exit(0)
    g = s["gen"]; body = "layer: " + json.dumps(s["kv"]) + "\n"
    if brk == "wrongbytes": body = "layer: {}\n"
    if brk == "keepvalue": body += "# 0.35\n"
    msg = "config: layer %d" % (g + 5 if brk == "wronggen" else g)
    w = tempfile.mkdtemp()
    if subprocess.run(["git", "clone", "--quiet", "--branch", "fugaro/config-mirror", "--single-branch", mirror, w + "/c"], capture_output=True).returncode != 0:
        git("clone", "--quiet", mirror, w + "/c"); git("checkout", "-q", "-b", "fugaro/config-mirror", cwd=w + "/c")
    c = w + "/c"
    for n in range(2 if brk == "twocommits" else 1):
        open(c + "/layer.yaml", "w").write(body + ("# %d\n" % n if n else ""))
        git("add", "layer.yaml", cwd=c); git("commit", "-q", "-m", msg, cwd=c)
    git("push", "-q", "origin", "fugaro/config-mirror", cwd=c)
    print("mirrored the layer, generation %d" % g)
    sys.exit(0)
print("fake fugaro: unhandled " + " ".join(a), file=sys.stderr); sys.exit(3)
FAKE

export GIT_AUTHOR_NAME=t GIT_AUTHOR_EMAIL=t@example.invalid GIT_COMMITTER_NAME=t GIT_COMMITTER_EMAIL=t@example.invalid
# fresh: an empty installation and a mirror whose only branch is main (no mirror branch yet).
fresh() {
  rm -rf "$work/d"; mkdir -p "$work/d"; : >"$work/d/gcloud-called"
  git init -q --bare -b main "$work/d/mirror.git"
  git clone -q "$work/d/mirror.git" "$work/d/seed" 2>/dev/null
  (cd "$work/d/seed" && git checkout -q -b main && echo x >README && git add README && git commit -q -m init && git push -q origin main)
}
sc() { # sc ENV... -- ARGS...: runs the script; sets out, err, rc.
  local envs=()
  while [ "$1" != -- ]; do envs+=("$1"); shift; done
  shift
  set +e
  out=$(cd "$work" && env -i HOME="$work" TMPDIR="$work" PATH="$work/bin:/usr/bin:/bin:/opt/homebrew/bin:/usr/local/bin" \
    GIT_AUTHOR_NAME=t GIT_AUTHOR_EMAIL=t@example.invalid GIT_COMMITTER_NAME=t GIT_COMMITTER_EMAIL=t@example.invalid \
    FAKE_DIR="$work/d" FAKE_MIRROR="$work/d/mirror.git" FAKE_SEEN="$work/seen" FAKE_PY="$work/fake.py" LIVE_CHECK_LIB="$here/lib" \
    "${envs[@]}" bash "$script" "$@" 2>"$work/err")
  rc=$?
  set -e
  err=$(cat "$work/err")
}
args() { printf '%s\n' --project sbx --mirror "$work/d/mirror.git"; }
run_step() { local step=$1 e=$2; shift 2; sc "$e" -- "$step" $(args) "$@"; }

test_full_flow() {
  fresh
  run_step publish FAKE_X=1; expect_status "$rc" 0 "publish"
  expect_row "$out" apply PASS "published"
  expect_row "$out" generation PASS "a new generation"
  expect_row "$out" says PASS "apply said it mirrored"
  expect_row "$out" append PASS "branch created"
  expect_row "$out" commit PASS "commit names the generation and holds the bytes"
  run_step restore FAKE_X=1; expect_status "$rc" 0 "restore"
  expect_row "$out" append PASS "one more commit"
  expect_contains "$out" "CHECK 1182 RESULT: PASS (exit 0)" "result"
  [ ! -s "$work/d/gcloud-called" ] || fail "the script called gcloud"
}

test_no_mirror_commit_fails() {
  fresh
  run_step publish FAKE_BREAK=nomirror; expect_status "$rc" 1 "no mirror"
  expect_row "$out" says FAIL "apply said nothing"
  expect_row "$out" branch FAIL "no branch"
}

test_two_commits_fail() {
  fresh
  run_step publish FAKE_X=1
  run_step restore FAKE_BREAK=twocommits; expect_status "$rc" 1 "two commits for one publish"
  expect_row "$out" append FAIL "more than one commit"
}

test_wrong_generation_fails() {
  fresh
  run_step publish FAKE_BREAK=wronggen; expect_status "$rc" 1 "wrong generation"
  expect_row "$out" commit FAIL "commit names another generation"
}

test_wrong_bytes_fail() {
  fresh
  run_step publish FAKE_BREAK=wrongbytes; expect_status "$rc" 1 "wrong bytes"
  expect_row "$out" commit FAIL "commit lacks the published value"
}

test_restore_with_value_left_fails() {
  fresh
  run_step publish FAKE_X=1
  run_step restore FAKE_BREAK=keepvalue; expect_status "$rc" 1 "a restore commit still holding the value"
  expect_row "$out" commit FAIL "the value is still in the mirror"
}

test_no_new_generation_fails() {
  fresh
  run_step publish FAKE_BREAK=nopublish; expect_status "$rc" 1 "no publish"
  expect_row "$out" generation FAIL "no new generation"
}

test_apply_failure_fails() {
  fresh
  run_step publish FAKE_BREAK=applyfails; expect_status "$rc" 1 "apply failed"
  expect_row "$out" apply FAIL "apply failed"
}

test_dry_run_writes_nothing() {
  fresh
  run_step publish FAKE_X=1 --dry-run; expect_status "$rc" 0 "dry run"
  expect_contains "$out" "DRY RUN" "dry run says so"
  [ ! -e "$work/d/state.json" ] || fail "a dry run wrote"
}

test_key_already_set_stops() {
  fresh
  run_step publish FAKE_X=1
  run_step publish FAKE_X=1; expect_status "$rc" 2 "a key already set"
  expect_contains "$out$err" "already set at the project layer" "says why"
}

test_unreadable_mirror_stops() {
  fresh
  sc FAKE_X=1 -- publish --project sbx --mirror "$work/d/nowhere.git"; expect_status "$rc" 2 "a mirror that cannot be read is not an absent branch"
  expect_contains "$out$err" "the mirror could not be read" "says why"
  [ ! -e "$work/d/state.json" ] || fail "a stop wrote state"
}

test_guards() {
  fresh
  run_step publish CLAUDECODE=1; expect_status "$rc" 2 "agent session"
  expect_contains "$out$err" "coding agent's session" "agent says why"
  sc FAKE_X=1 -- publish --project Belong-prod --mirror "$work/d/mirror.git"; expect_status "$rc" 2 "belong"
  expect_contains "$out$err" "never belong" "belong says why"
  sc FAKE_X=1 -- publish --mirror "$work/d/mirror.git"; expect_status "$rc" 2 "no project"
  sc FAKE_X=1 -- publish --project sbx; expect_status "$rc" 2 "no mirror"
  sc FAKE_X=1 -- sideways --project sbx --mirror x; expect_status "$rc" 2 "unknown step"
  sc FAKE_X=1 -- --project sbx --mirror x; expect_status "$rc" 2 "no step"
  [ ! -e "$work/d/state.json" ] || fail "a guard stop wrote state"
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
t test_no_mirror_commit_fails
t test_two_commits_fail
t test_wrong_generation_fails
t test_wrong_bytes_fail
t test_restore_with_value_left_fails
t test_no_new_generation_fails
t test_apply_failure_fails
t test_dry_run_writes_nothing
t test_key_already_set_stops
t test_unreadable_mirror_stops
t test_guards

if [ "$failures" -ne 0 ]; then
  echo "$failures failure(s)" >&2
  exit 1
fi
echo "check1182_test.sh: ok"
