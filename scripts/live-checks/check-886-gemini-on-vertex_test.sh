#!/usr/bin/env bash
# Tests for scripts/live-checks/check-886-gemini-on-vertex.sh, with fake
# `fugaro` and fake `gcloud` on PATH: NOTHING here reaches a cloud, an
# installation, a run, a model or Vertex, no agent runs a live command, and the
# fakes record every call they are given so a case can assert what the check did
# — and did not — do.
#
# The fakes are a small model of one installation after the release that carries
# GV4: a routing table whose entry routes google/gemini-* to the project's
# Vertex, an `enforce` project with a per-run cap, and a run the check launches
# whose own `result.json` in the runs bucket was served by Vertex, on a coder
# stage that made three model calls and was priced. Every case below bends one of
# those: a project that does not enforce, a table whose entry names no vertex
# source, a launch that is refused, a stage a key served, a stage that made one
# model call, a stage nobody priced, a run over its cap, a record that cannot be
# read.
#
# Usage: bash scripts/live-checks/check-886-gemini-on-vertex_test.sh
set -euo pipefail

here=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
script=$here/check-886-gemini-on-vertex.sh
work=$(mktemp -d)
cleanup_all() {
  if [ -n "${CHECK886_TEST_KEEP:-}" ]; then echo "kept: $work" >&2; else rm -rf "$work"; fi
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
  *) fail "$3: expected to contain '$2'; got: $(printf '%s' "$1" | head -c "${CHECK886_TEST_HEAD:-900}")" ;;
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
expect_row() { # out key verdict what
  local line
  line=$(printf '%s\n' "$1" | grep -m1 "^FACT $2:" || true)
  [ -n "$line" ] || {
    fail "$4: the block carries no $2 row"
    return 0
  }
  expect_contains "$line" ": $3 " "$4: the $2 row reads $3"
}

project=fugaro-chk886-test
bucket=fugaro-runs-${project}
model=google/gemini-3-flash
sentinel=sentinel-886-not-a-value

# --------------------------------------------------------------------- fakes
# write_fake_fugaro DIR: a stand-in for `fugaro` that answers the reads this
# check makes out of the case's own files under DIR/answers, and records every
# call. `run` writes the launch answer (or refuses, when the case says so) and
# records which model it was pinned to, so `storage cat` can answer a record for
# the run that model was pinned to.
write_fake_fugaro() { # dir
  mkdir -p "$1/bin"
  cat >"$1/bin/fugaro" <<'FUGARO_EOF'
#!/usr/bin/env bash
# A stand-in for `fugaro`, for check-886's test only. Every answer is a file of
# the case's own under $FAKE886_ANSWERS; a document the case did not write is a
# refusal, so a case cannot pass by the fake inventing an answer.
set -euo pipefail
printf 'fugaro %s\n' "$*" >>"$FAKE886_LOG/fugaro.calls"
mode=${FAKE886_MODE:-default}
answers=${FAKE886_ANSWERS:?}
case "${1:-}" in
version) printf '%s\n' "${FAKE886_VERSION:-0.28.0}" ;;
doctor)
  cat "$answers/doctor.json"
  ;;
routing)
  cat "$answers/table.json"
  ;;
budget)
  # The real command narrows its listing to the repository `--repo` names
  # (internal/cli/budget.go: `keys[budget.Key(wantSlug)] = true`), so the fake
  # does too: a check that forgets --repo reads whatever row the listing happens
  # to carry first, and a case can catch it.
  repo_arg=""
  prev=""
  for a in "$@"; do
    case "$a" in
    --repo=*) repo_arg=${a#--repo=} ;;
    esac
    if [ "$prev" = "--repo" ]; then repo_arg=$a; fi
    prev=$a
  done
  if [ -z "$repo_arg" ]; then
    cat "$answers/budget.json"
  else
    python3 - "$answers/budget.json" "$repo_arg" <<'PY'
import json, sys
doc = json.load(open(sys.argv[1]))
want = sys.argv[2]
rows = []
for r in doc.get("repos") or []:
    if not isinstance(r, dict):
        continue
    if want in (r.get("slug") or "", r.get("repo") or "") or (r.get("repo") or "").endswith("/" + want):
        rows.append(r)
doc["repos"] = rows
print(json.dumps(doc))
PY
  fi
  ;;
runs)
  # A case may model a run that is still going when the check first polls it:
  # with answers/runs.inflight present the FIRST poll answers that row and every
  # later poll answers the launched runs. The real CLI answers a run in flight
  # with outcome "none" and terminal false — the runner writes OutcomeNone at
  # bootstrap — so the ended signal a reader may stop on is `terminal`, and the
  # rows a launched run answers carry it true. A case that writes answers/runs.json
  # names a run this check never launched, and the wait below runs out.
  polls=$(grep -c . "$FAKE886_LOG/runs.calls" 2>/dev/null || true)
  printf 'poll\n' >>"$FAKE886_LOG/runs.calls"
  if [ -f "$answers/runs.inflight" ] && [ "${polls:-0}" -eq 0 ]; then
    cat "$answers/runs.inflight"
  elif [ -f "$answers/runs.json" ]; then
    cat "$answers/runs.json"
  else
    awk -F'|' 'NR>1{printf ","} {printf "{\"run\":\"%s\",\"run_id\":\"%s\",\"outcome\":\"ready\",\"terminal\":true,\"settled\":true}", $1, $2}' \
      "$FAKE886_LOG/launches" | sed 's/^/[/;s/$/]/'
    printf '\n'
  fi
  ;;
run)
  case "$mode" in
  launch-refused)
    echo "fugaro: unknown flag --model: this build pins a run's model with 'fugaro models use' and has no --model override" >&2
    exit 2
    ;;
  esac
  pinned=""
  prev=""
  for a in "$@"; do
    case "$a" in
    --model=*) pinned=${a#--model=} ;;
    esac
    if [ "$prev" = "--model" ]; then pinned=$a; fi
    prev=$a
  done
  n=$(grep -c . "$FAKE886_LOG/launches" 2>/dev/null || true)
  n=$(( ${n:-0} + 1 ))
  id="20261130052844-b886-${n}"
  ref="chk886/${id}"
  printf '%s|%s|%s\n' "$ref" "$id" "$pinned" >>"$FAKE886_LOG/launches"
  printf '{"run":"%s","run_id":"%s"}\n' "$ref" "$id"
  ;;
*)
  echo "fugaro: unexpected subcommand ${1:-}" >&2
  exit 1
  ;;
esac
FUGARO_EOF
  chmod +x "$1/bin/fugaro"
}

# write_fake_gcloud DIR: a stand-in for `gcloud` that answers the run's own
# record out of the runs bucket. The record is a file of the case's own, with
# `@MODEL@` standing for the model the launched run was pinned to, so a case can
# bend the stage's model without bending the launch.
write_fake_gcloud() { # dir
  mkdir -p "$1/bin"
  cat >"$1/bin/gcloud" <<'GCLOUD_EOF'
#!/usr/bin/env bash
# A stand-in for `gcloud`, for check-886's test only.
set -euo pipefail
printf 'gcloud %s\n' "$*" >>"$FAKE886_LOG/gcloud.calls"
mode=${FAKE886_MODE:-default}
answers=${FAKE886_ANSWERS:?}
sub="${1:-} ${2:-} ${3:-}"
case "$sub" in
"storage cat"*)
  case "$mode" in
  record-absent)
    echo "ERROR: (gcloud.storage.cat) NotFoundException: 404 no such object" >&2
    exit 1
    ;;
  esac
  ref=${3#gs://*/runs/}
  ref=${ref%/result.json}
  pinned=$(awk -F'|' -v r="$ref" '$1 == r {print $3}' "$FAKE886_LOG/launches" | head -n 1)
  sed "s|@MODEL@|${pinned}|g" "$answers/record.json"
  ;;
*)
  echo "gcloud: unexpected subcommand ${1:-}" >&2
  exit 1
  ;;
esac
GCLOUD_EOF
  chmod +x "$1/bin/gcloud"
}

# write_answers DIR writes the case's world: doctor, the table, the caps, and the
# run's own record. Every case bends one of these.
write_answers() { # dir
  mkdir -p "$1/answers"
  local a=$1/answers
  cat >"$a/doctor.json" <<JSON
{"ok":true,"project":{"name":"chk886","gcp_project":"${project}","region":"us-east5","registry_host":"us-east5-docker.pkg.dev"}}
JSON
  cat >"$a/table.json" <<'JSON'
{"entries":[
  {"match":"google/gemini-*","chain":[{"kind":"vertex"}]},
  {"match":"claude-*","chain":[{"kind":"anthropic","name":"project-key"}]}
]}
JSON
  # Two repositories, and the OTHER one comes first with a cap of its own: the
  # check must read the row of the repository the checkout's origin remote names
  # (`acme/chk886`, cap $10), not the first capped row in the listing — which is
  # what a multi-repository installation would otherwise be reported as.
  cat >"$a/budget.json" <<JSON
{"project":"chk886","gcp_project":"${project}","mode":"enforce","day":"2026-11-30",
 "defaults":{"repo_daily_cap_usd":20,"repo_per_run_cap_usd":10},
 "repos":[{"slug":"chk886-other","repo":"acme/chk886-other","per_run_cap_usd":1,"per_run_cap_source":"repo",
   "daily_cap_usd":1,"daily_cap_source":"repo","counted_usd":0,"spent_usd":0,"notional_usd":0,
   "leased_usd":0,"headroom_usd":1,"running":[]},
  {"slug":"chk886","repo":"acme/chk886","per_run_cap_usd":10,"per_run_cap_source":"default",
   "daily_cap_usd":20,"daily_cap_source":"default","counted_usd":0,"spent_usd":0,"notional_usd":0,
   "leased_usd":0,"headroom_usd":20,"running":[]}],
 "global":{"daily_cap_usd":100,"per_run_cap_usd":10,"counted_usd":0,"spent_usd":0,"notional_usd":0,"leased_usd":0,"headroom_usd":100},
 "running":[],"warnings":[]}
JSON
  cat >"$a/record.json" <<JSON
{"repo":"acme/chk886","status":"succeeded",
 "cost":{"model_usd":0.42,"model_notional_usd":0.0,"model_source":"gateway","fallback_usd":0.0,"total_usd":0.55,
   "credential":"${sentinel}"},
 "policy":{"effective":{"per_run_usd":10,"mode":"enforce"}},
 "stages":[
   {"name":"coder","model":"@MODEL@","model_usd":0.42,"calls":3,"agents":0,
    "source":{"kind":"vertex","name":""},"fallback":false}
 ]}
JSON
}

run_check() { # run_check DIR [K=V ...] [-- ARGS...]
  local dir=$1
  shift
  local envs=() cli=()
  while [ $# -gt 0 ] && [ "$1" != "--" ]; do
    envs+=("$1")
    shift
  done
  if [ "${1:-}" = "--" ]; then
    shift
    cli=("$@")
  fi
  mkdir -p "$dir/logs" "$dir/home" "$dir/tmp"
  : >"$dir/logs/fugaro.calls"
  : >"$dir/logs/gcloud.calls"
  : >"$dir/logs/launches"
  : >"$dir/logs/runs.calls"
  status=0
  # `-x` is bash's own flag, so it goes BEFORE the script: the check refuses an
  # argument it does not know, and the case that measures the tracing refusal is
  # the only way to start a run that is refusing to be traced.
  local bashargs=()
  case "${cli[0]:-}" in
  -x | --xtrace)
    bashargs=(-x)
    cli=("${cli[@]:1}")
    ;;
  esac
  # The check refuses a coding agent's session, and this test may itself run in
  # one: the markers are dropped for the child, and the case that measures the
  # refusal sets one back.
  env -u CLAUDECODE -u CLAUDE_CODE_ENTRYPOINT -u CLAUDE_CODE_REMOTE -u CURSOR_AGENT -u AI_AGENT \
    PATH="$dir/bin:$PATH" HOME="$dir/home" TMPDIR="$dir/tmp" \
    FAKE886_LOG="$dir/logs" FAKE886_ANSWERS="$dir/answers" \
    FAKE886_MODE="${FAKE886_MODE:-default}" \
    ${envs[@]+"${envs[@]}"} \
    bash ${bashargs[@]+"${bashargs[@]}"} "$script" ${cli[@]+"${cli[@]}"} >"$dir/out" 2>"$dir/err" || status=$?
  out=$(cat "$dir/out")
  err=$(cat "$dir/err")
  scratch=$(sed -n 's/^.*scratch directory: \([^ ]*\).*/\1/p' "$dir/err" | head -n 1)
}

# setup_case DIR: a checkout, the two fakes and the answers.
setup_case() { # dir
  local dir=$1
  write_fake_fugaro "$dir"
  write_fake_gcloud "$dir"
  write_answers "$dir"
  mkdir -p "$dir/checkout"
  cat >"$dir/checkout/fugaro.yaml" <<'YAML'
version: 1
YAML
  git -C "$dir/checkout" init -q
  git -C "$dir/checkout" add fugaro.yaml
  git -C "$dir/checkout" -c user.email=chk886@example.com -c user.name=chk886 commit -q -m init
  # The origin remote is what names the repository the run is charged to and
  # whose per-run cap the mode row reads; `fugaro run` resolves it the same way.
  git -C "$dir/checkout" remote add origin git@github.com:acme/chk886.git
}

default_args() { # dir
  printf -- '--checkout %s --gcp-project %s --region us-east5' "$1/checkout" "$project"
}

assert_no_launch() { # dir what
  if grep -q '^fugaro run ' "$1/logs/fugaro.calls" 2>/dev/null; then
    fail "$2: a run was launched where none may be"
  fi
}
assert_launched() { # dir want what
  local n
  n=$(grep -c '^fugaro run ' "$1/logs/fugaro.calls" 2>/dev/null || true)
  [ "$n" = "$2" ] || fail "$3: expected $2 launch(es), got $n"
}
assert_scratch_removed() { # dir what
  if [ -n "$scratch" ] && [ -e "$scratch" ]; then
    fail "$2: the scratch directory $scratch is still there"
  fi
}
assert_ran_in_the_scratch() { # dir what
  [ -n "$scratch" ] || {
    fail "$2: the check named no scratch directory"
    return 0
  }
  case "$scratch" in "$3"/*) ;; *) fail "$2: the scratch directory $scratch is not under $3" ;; esac
}
# bend_record DIR PYEXPR: rewrite the case's record by that python expression
# over a document named `doc`, so a case bends one member of it and nothing else.
bend_record() { # dir python
  python3 - "$1/answers/record.json" "$2" <<'PY'
import json, sys
path, code = sys.argv[1], sys.argv[2]
doc = json.load(open(path))
exec(code)
json.dump(doc, open(path, "w"))
PY
}

# ------------------------------------------------------------------- the cases
test_help() {
  local dir=$work/help
  setup_case "$dir"
  run_check "$dir" -- --help
  expect_status "$status" 0 "--help"
  expect_contains "$out" "Usage:" "--help: the usage"
  expect_contains "$out" "check-886-gemini-on-vertex.sh --dry-run" "--help: the dry run is offered"
  expect_absent "$out" "CHECK 886 RESULT" "--help: no block"
  [ -z "$scratch" ] || fail "--help: it made a scratch directory"
}

test_dry_run() {
  local dir=$work/dry
  setup_case "$dir"
  run_check "$dir" -- --dry-run
  expect_status "$status" 0 "dry run"
  expect_contains "$out" "CHECK 886 RESULT" "dry run: the block"
  expect_contains "$out" "FACT dry-run: PASS" "dry run: the marker row"
  expect_contains "$out" "FACT mapped: INFO — planned" "dry run: a planned row is INFO"
  expect_contains "$err" "$model" "dry run: the model it would measure"
  expect_contains "$out" "CHECK 886 RESULT: PASS (exit 0)" "dry run: the verdict line"
  expect_absent "$(cat "$dir/logs/fugaro.calls")" "version" "dry run: no fugaro call"
  expect_absent "$(cat "$dir/logs/gcloud.calls")" "gcloud" "dry run: no gcloud call"
  assert_no_launch "$dir" "dry run"
  assert_scratch_removed "$dir" "dry run"
}

test_happy_path() {
  local dir=$work/happy
  setup_case "$dir"
  run_check "$dir" -- $(default_args "$dir")
  expect_status "$status" 0 "happy path"
  expect_contains "$out" "FACT installation: PASS" "happy path: the installation row"
  expect_contains "$out" "$project" "happy path: the project doctor answered"
  expect_contains "$out" "FACT mode: PASS" "happy path: the mode row"
  expect_contains "$out" "enforce" "happy path: the mode it read"
  expect_contains "$out" "acme/chk886" "happy path: the repository the origin remote names"
  expect_contains "$out" "FACT mapped: PASS" "happy path: the mapped row"
  expect_contains "$out" "$model" "happy path: the model it measured"
  expect_contains "$out" "vertex" "happy path: the source kind it read"
  expect_contains "$out" "FACT runs: PASS" "happy path: the runs row"
  expect_contains "$out" "FACT served: PASS" "happy path: the served row"
  expect_contains "$out" "FACT harness: PASS" "happy path: the harness row"
  expect_contains "$out" "FACT priced: PASS" "happy path: the priced row"
  expect_contains "$out" "FACT settled: PASS" "happy path: the settled row"
  expect_contains "$out" "CHECK 886 RESULT: PASS (exit 0)" "happy path: the verdict"
  assert_launched "$dir" 1 "happy path: ONE run, not one per model"
  expect_contains "$(cat "$dir/logs/fugaro.calls")" "run --task-file" "happy path: the launch command"
  expect_contains "$(cat "$dir/logs/fugaro.calls")" "--model ${model}" "happy path: the model is pinned"
  expect_contains "$(cat "$dir/logs/gcloud.calls")" "storage cat gs://${bucket}/runs/chk886/" "happy path: the record is read out of the runs bucket"
  assert_scratch_removed "$dir" "happy path"
}

test_the_block_never_carries_a_value() {
  local dir=$work/value
  setup_case "$dir"
  run_check "$dir" -- $(default_args "$dir")
  expect_absent "$out" "$sentinel" "no value: the block"
  expect_absent "$err" "$sentinel" "no value: not on stderr either"
}

test_an_agent_session_is_refused() {
  local dir=$work/agent
  setup_case "$dir"
  run_check "$dir" CLAUDECODE=1 -- $(default_args "$dir")
  expect_status "$status" 2 "an agent session"
  expect_contains "$err" "coding agent's session" "an agent session: the refusal"
  assert_no_launch "$dir" "an agent session"
}

test_xtrace_refused() {
  local dir=$work/xtrace
  setup_case "$dir"
  run_check "$dir" -- -x $(default_args "$dir")
  expect_status "$status" 2 "a traced shell"
  expect_contains "$err" "is tracing" "a traced shell: the refusal"
  assert_no_launch "$dir" "a traced shell"
}

test_belong_is_refused_by_name() {
  local dir=$work/belong
  setup_case "$dir"
  run_check "$dir" -- --checkout "$dir/checkout" --gcp-project belong-proj --region us-east5
  expect_status "$status" 2 "belong by name"
  expect_contains "$err" "names belong" "belong by name: the refusal"
  expect_row "$out" belong FAIL "belong by name: the row"
  assert_no_launch "$dir" "belong by name"
}

test_a_belong_installation_in_the_checkout_is_refused() {
  local dir=$work/belong-doctor
  setup_case "$dir"
  cat >"$dir/answers/doctor.json" <<JSON
{"ok":true,"project":{"name":"belong","gcp_project":"belong-proj","region":"us-east5"}}
JSON
  run_check "$dir" -- --checkout "$dir/checkout" --region us-east5
  expect_status "$status" 2 "belong from doctor"
  expect_contains "$err" "names belong" "belong from doctor: the refusal"
  expect_contains "$err" "fugaro doctor --json" "belong from doctor: it names where it read it"
  expect_row "$out" belong FAIL "belong from doctor: the row"
  assert_no_launch "$dir" "belong from doctor"
}

test_a_region_that_disagrees_with_the_installation_stops() {
  local dir=$work/region
  setup_case "$dir"
  run_check "$dir" -- --checkout "$dir/checkout" --gcp-project "$project" --region europe-west4
  expect_status "$status" 2 "a region that disagrees"
  expect_contains "$err" "us-east5" "a region that disagrees: doctor's own region is named"
  assert_no_launch "$dir" "a region that disagrees"
}

test_the_region_is_the_installations_own() {
  local dir=$work/region-own
  setup_case "$dir"
  run_check "$dir" -- --checkout "$dir/checkout" --gcp-project "$project"
  expect_status "$status" 0 "the region is doctor's"
  expect_contains "$out" "us-east5" "the region is doctor's: the row"
  assert_launched "$dir" 1 "the region is doctor's"
}

test_no_region_anywhere_stops() {
  local dir=$work/no-region
  setup_case "$dir"
  cat >"$dir/answers/doctor.json" <<JSON
{"ok":true,"project":{"name":"chk886","gcp_project":"${project}"}}
JSON
  run_check "$dir" -- --checkout "$dir/checkout" --gcp-project "$project"
  expect_status "$status" 2 "no region anywhere"
  expect_contains "$err" "named no region" "no region anywhere: the refusal"
  assert_no_launch "$dir" "no region anywhere"
}

test_a_checkout_with_no_origin_remote_stops() {
  local dir=$work/no-remote
  setup_case "$dir"
  git -C "$dir/checkout" remote remove origin
  run_check "$dir" -- $(default_args "$dir")
  expect_status "$status" 2 "no origin remote"
  expect_contains "$err" "no 'origin' remote" "no origin remote: the refusal"
  assert_no_launch "$dir" "no origin remote"
}

test_a_checkout_that_is_not_a_work_tree_stops() {
  local dir=$work/not-a-tree
  setup_case "$dir"
  local plain=$work/plain
  mkdir -p "$plain"
  run_check "$dir" -- --checkout "$plain" --gcp-project "$project" --region us-east5
  expect_status "$status" 2 "not a work tree"
  expect_contains "$err" "not a git work tree" "not a work tree: the refusal"
  assert_no_launch "$dir" "not a work tree"
}

test_a_missing_checkout_is_refused() {
  local dir=$work/no-checkout
  setup_case "$dir"
  run_check "$dir" -- --checkout "$dir/nope" --gcp-project "$project" --region us-east5
  expect_status "$status" 2 "a missing checkout"
  expect_contains "$err" "not a directory" "a missing checkout: the refusal"
}

test_an_observe_project_stops() {
  local dir=$work/observe
  setup_case "$dir"
  python3 - "$dir/answers/budget.json" <<'PY'
import json, sys
p = sys.argv[1]
doc = json.load(open(p))
doc["mode"] = "observe"
json.dump(doc, open(p, "w"))
PY
  run_check "$dir" -- $(default_args "$dir")
  expect_status "$status" 2 "an observe project"
  expect_row "$out" mode FAIL "an observe project: the row"
  expect_contains "$out" "observe" "an observe project: the mode it read"
  assert_no_launch "$dir" "an observe project"
}

test_no_per_run_cap_stops() {
  local dir=$work/no-cap
  setup_case "$dir"
  python3 - "$dir/answers/budget.json" <<'PY'
import json, sys
p = sys.argv[1]
doc = json.load(open(p))
for r in doc.get("repos") or []:
    r.pop("per_run_cap_usd", None)
json.dump(doc, open(p, "w"))
PY
  run_check "$dir" -- $(default_args "$dir")
  expect_status "$status" 2 "no per-run cap"
  expect_row "$out" mode FAIL "no per-run cap: the row"
  expect_contains "$out" "no per-run cap is in force" "no per-run cap: what it saw"
  assert_no_launch "$dir" "no per-run cap"
}

test_another_repositorys_cap_is_not_this_ones() {
  local dir=$work/cap
  setup_case "$dir"
  run_check "$dir" -- $(default_args "$dir")
  # The listing carries `acme/chk886-other` first with a cap of $1 and this
  # checkout's own repository second with $10: a check that read the first row
  # would report $1 as this repository's cap.
  expect_contains "$out" "per-run cap is \$10" "another repository's cap: this repository's own"
  expect_absent "$out" "per-run cap is \$1 " "another repository's cap: never the other one's"
  expect_contains "$(cat "$dir/logs/fugaro.calls")" "--repo acme/chk886" "another repository's cap: the listing is narrowed to this repository"
}

test_a_model_the_table_does_not_match_stops() {
  local dir=$work/nomatch
  setup_case "$dir"
  run_check "$dir" -- $(default_args "$dir") --model openai/gpt-5
  expect_status "$status" 2 "a model nothing matches"
  expect_contains "$err" "no entry of the table matches" "a model nothing matches: the refusal"
  assert_no_launch "$dir" "a model nothing matches"
}

test_a_model_whose_chain_names_no_vertex_stops() {
  local dir=$work/novvertex
  setup_case "$dir"
  run_check "$dir" -- $(default_args "$dir") --model claude-opus-5-5
  expect_status "$status" 1 "a chain with no vertex"
  expect_row "$out" mapped FAIL "a chain with no vertex: the row"
  expect_contains "$out" "names no vertex source" "a chain with no vertex: what it saw"
  assert_no_launch "$dir" "a chain with no vertex"
}

test_a_refused_launch_is_not_measured() {
  local dir=$work/refused
  setup_case "$dir"
  run_check "$dir" FAKE886_MODE=launch-refused -- $(default_args "$dir")
  expect_status "$status" 2 "a refused launch"
  expect_row "$out" runs FAIL "a refused launch: the row"
  expect_contains "$out" "could not be launched" "a refused launch: what it saw"
  expect_contains "$out" "--model override" "a refused launch: the refusal it says to read"
}

test_a_run_served_by_something_else_fails_the_served_row() {
  local dir=$work/served
  setup_case "$dir"
  bend_record "$dir" 'doc["stages"][0]["source"] = {"kind": "anthropic", "name": "project-key"}'
  run_check "$dir" -- $(default_args "$dir")
  expect_status "$status" 1 "a stage a key served"
  expect_row "$out" served FAIL "a stage a key served: the row"
  expect_contains "$out" "project-key" "a stage a key served: the source it read"
}

test_a_vertex_source_that_names_something_fails_the_served_row() {
  local dir=$work/named
  setup_case "$dir"
  bend_record "$dir" 'doc["stages"][0]["source"] = {"kind": "vertex", "name": "vertex-us-east5"}'
  run_check "$dir" -- $(default_args "$dir")
  expect_status "$status" 1 "a Vertex source with a name"
  expect_row "$out" served FAIL "a Vertex source with a name: the row"
  expect_contains "$out" "names no pool and no provider" "a Vertex source with a name: what it saw"
}

test_the_stage_model_is_the_one_that_was_pinned() {
  local dir=$work/model
  setup_case "$dir"
  bend_record "$dir" 'doc["stages"][0]["model"] = "google/gemini-3-pro"'
  run_check "$dir" -- $(default_args "$dir")
  expect_status "$status" 1 "a stage on another model"
  expect_row "$out" served FAIL "a stage on another model: the row"
  expect_contains "$out" "this check pinned ${model}" "a stage on another model: what it saw"
}

test_a_fallback_stage_fails_the_served_row() {
  local dir=$work/fallback
  setup_case "$dir"
  bend_record "$dir" 'doc["stages"][0]["fallback"] = True'
  run_check "$dir" -- $(default_args "$dir")
  expect_status "$status" 1 "a stage that fell back"
  expect_row "$out" served FAIL "a stage that fell back: the row"
  expect_contains "$out" "fell back off the chain's first source" "a stage that fell back: what it saw"
}

test_one_model_call_is_a_harness_finding() {
  local dir=$work/onecalls
  setup_case "$dir"
  bend_record "$dir" 'doc["stages"][0]["calls"] = 1'
  run_check "$dir" -- $(default_args "$dir")
  expect_status "$status" 1 "one model call"
  expect_row "$out" harness FAIL "one model call: the row"
  expect_contains "$out" "TWO OR MORE calls" "one model call: what the row needs"
  # The stage was served by Vertex and priced: the finding is the harness's own.
  expect_row "$out" served PASS "one model call: the served row still holds"
  expect_row "$out" priced PASS "one model call: the priced row still holds"
}

test_a_stage_with_no_call_count_is_unverified() {
  local dir=$work/nocalls
  setup_case "$dir"
  bend_record "$dir" 'doc["stages"][0].pop("calls", None)'
  run_check "$dir" -- $(default_args "$dir")
  expect_status "$status" 3 "no call count"
  expect_row "$out" harness UNVERIFIED "no call count: the row"
  expect_contains "$out" "no call count" "no call count: what it saw"
}

test_a_stage_that_was_not_priced_is_a_finding() {
  local dir=$work/unpriced
  setup_case "$dir"
  bend_record "$dir" 'doc["cost"]["model_source"] = "claude-code"
doc["cost"]["model_usd"] = 0.0
doc["stages"][0]["model_usd"] = 0.0'
  run_check "$dir" -- $(default_args "$dir")
  expect_status "$status" 1 "a stage nobody priced"
  expect_row "$out" priced FAIL "a stage nobody priced: the row"
  expect_contains "$out" "not priced as real money" "a stage nobody priced: what it saw"
}

test_a_notional_stage_is_a_finding() {
  local dir=$work/notional
  setup_case "$dir"
  bend_record "$dir" 'doc["stages"][0]["model_usd"] = 0.0
doc["stages"][0]["model_notional_usd"] = 0.42'
  run_check "$dir" -- $(default_args "$dir")
  expect_status "$status" 1 "a notional stage"
  expect_row "$out" priced FAIL "a notional stage: the row"
  expect_contains "$out" "NOTIONAL" "a notional stage: the figure it read"
}

test_a_run_over_its_cap_is_a_finding() {
  local dir=$work/overcap
  setup_case "$dir"
  bend_record "$dir" 'doc["cost"]["total_usd"] = 99.0'
  run_check "$dir" -- $(default_args "$dir")
  expect_status "$status" 1 "a run over its cap"
  expect_row "$out" settled FAIL "a run over its cap: the row"
  expect_contains "$out" "99.0" "a run over its cap: the figure it read"
}

test_a_cap_the_record_carries_is_read() {
  local dir=$work/recordcap
  setup_case "$dir"
  # The cap the record itself carries is what the settled row is read against,
  # so a run settled under ITS OWN cap passes even where the listing's figure
  # differs: the record is the run's own answer.
  bend_record "$dir" 'doc["policy"]["effective"]["per_run_usd"] = 0.60'
  run_check "$dir" -- $(default_args "$dir")
  expect_status "$status" 0 "the record's own cap"
  expect_row "$out" settled PASS "the record's own cap: the row"
  expect_contains "$out" "0.6" "the record's own cap: the figure it read"
}

test_a_run_still_going_is_not_read_as_ended() {
  local dir=$work/going
  setup_case "$dir"
  # The FIRST poll answers a run in flight — the same shape the CLI answers a
  # run the runner has bootstrapped: outcome "none", terminal false, an id this
  # check never launched. Reading it as ended would print a false FAIL.
  cat >"$dir/answers/runs.inflight" <<'JSON'
[{"run":"chk886/20261130052844-b886-0","run_id":"20261130052844-b886-0","outcome":"none","terminal":false,"settled":false}]
JSON
  run_check "$dir" -- $(default_args "$dir")
  expect_status "$status" 0 "a run still going at the first poll"
  expect_row "$out" runs PASS "a run still going: the row"
  expect_row "$out" served PASS "a run still going: the record was read after it ended"
}

test_a_run_that_never_ends_is_not_measured() {
  local dir=$work/never
  setup_case "$dir"
  cat >"$dir/answers/runs.json" <<'JSON'
[{"run":"chk886/other","run_id":"20261130052844-b886-9","outcome":"none","terminal":false}]
JSON
  run_check "$dir" CHECK886_WAIT_SECONDS=1 CHECK886_POLL_SECONDS=1 -- $(default_args "$dir")
  expect_status "$status" 2 "a run that never ends"
  expect_row "$out" runs FAIL "a run that never ends: the row"
  expect_contains "$out" "still not terminal" "a run that never ends: what it saw"
  expect_contains "$err" "could NOT measure" "a run that never ends: the run says so"
  expect_absent "$(cat "$dir/logs/gcloud.calls")" "storage cat" "a run that never ends: the record is never read"
}

test_a_record_that_cannot_be_read_is_not_measured() {
  local dir=$work/norecord
  setup_case "$dir"
  run_check "$dir" FAKE886_MODE=record-absent -- $(default_args "$dir")
  expect_status "$status" 2 "a record that cannot be read"
  expect_row "$out" runs FAIL "a record that cannot be read: the row"
  expect_contains "$out" "could not be read" "a record that cannot be read: what it saw"
  expect_contains "$err" "could NOT measure" "a record that cannot be read: the run says so"
}

test_a_record_with_no_coder_stage_is_a_finding() {
  local dir=$work/nocoder
  setup_case "$dir"
  bend_record "$dir" 'doc["stages"] = [{"name": "reviewer", "model": "@MODEL@", "model_usd": 0.42}]'
  run_check "$dir" -- $(default_args "$dir")
  expect_status "$status" 1 "no coder stage"
  expect_row "$out" served FAIL "no coder stage: the row"
  expect_contains "$out" "no coder stage" "no coder stage: what it saw"
}

test_an_unknown_argument_is_refused() {
  local dir=$work/arg
  setup_case "$dir"
  run_check "$dir" -- --wat
  expect_status "$status" 2 "an unknown argument"
  expect_contains "$err" "unknown argument: --wat" "an unknown argument: the message"
}

test_kept_scratch_is_reported() {
  local dir=$work/kept
  setup_case "$dir"
  run_check "$dir" CHECK886_KEEP_SCRATCH=1 -- $(default_args "$dir")
  expect_status "$status" 1 "a kept scratch directory"
  expect_row "$out" scratch-removed FAIL "a kept scratch directory: the row"
}

# ------------------------------------------------------------------- the run
# Sharding, so the Go test can run these side by side: CHECK_TEST_SHARD="i/n"
# runs every n-th test starting at i, CHECK_TEST_ONLY=name runs that one alone.
test_index=0
t() { # t NAME
  local i=$test_index
  test_index=$((test_index + 1))
  if [ -n "${CHECK_TEST_ONLY:-}" ]; then
    [ "$1" = "$CHECK_TEST_ONLY" ] || return 0
  elif [ -n "${CHECK_TEST_SHARD:-}" ]; then
    [ $((i % ${CHECK_TEST_SHARD#*/})) -eq "${CHECK_TEST_SHARD%/*}" ] || return 0
  fi
  "$1"
}

t test_help
t test_dry_run
t test_happy_path
t test_the_block_never_carries_a_value
t test_an_agent_session_is_refused
t test_xtrace_refused
t test_belong_is_refused_by_name
t test_a_belong_installation_in_the_checkout_is_refused
t test_a_region_that_disagrees_with_the_installation_stops
t test_the_region_is_the_installations_own
t test_no_region_anywhere_stops
t test_a_checkout_with_no_origin_remote_stops
t test_a_checkout_that_is_not_a_work_tree_stops
t test_a_missing_checkout_is_refused
t test_an_observe_project_stops
t test_no_per_run_cap_stops
t test_another_repositorys_cap_is_not_this_ones
t test_a_model_the_table_does_not_match_stops
t test_a_model_whose_chain_names_no_vertex_stops
t test_a_refused_launch_is_not_measured
t test_a_run_served_by_something_else_fails_the_served_row
t test_a_vertex_source_that_names_something_fails_the_served_row
t test_the_stage_model_is_the_one_that_was_pinned
t test_a_fallback_stage_fails_the_served_row
t test_one_model_call_is_a_harness_finding
t test_a_stage_with_no_call_count_is_unverified
t test_a_stage_that_was_not_priced_is_a_finding
t test_a_notional_stage_is_a_finding
t test_a_run_over_its_cap_is_a_finding
t test_a_cap_the_record_carries_is_read
t test_a_run_still_going_is_not_read_as_ended
t test_a_run_that_never_ends_is_not_measured
t test_a_record_that_cannot_be_read_is_not_measured
t test_a_record_with_no_coder_stage_is_a_finding
t test_an_unknown_argument_is_refused
t test_kept_scratch_is_reported

if [ "$failures" -ne 0 ]; then
  echo "check-886-gemini-on-vertex_test.sh: $failures failure(s)" >&2
  exit 1
fi
echo "check-886-gemini-on-vertex_test.sh: ok"
