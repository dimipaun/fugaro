#!/usr/bin/env bash
# Tests for scripts/live-checks/check193.sh, with fake `fugaro` and `gcloud` on
# PATH: NOTHING here reaches a cloud, a project, a repository or the network, no
# agent runs a live command, and the fake tools record every argument they are
# given so the test can assert that no command ever named anything but the
# sandbox installation's project and that nothing was written anywhere (Check
# 193 creates no cloud resource and writes no record).
#
# The fakes are a small project of their own: two sandbox repositories, one
# GitHub and one Bitbucket, throwaway runs that are launched and then listed,
# and the credentials service's own `credsvc: audit` lines for those runs —
# which is where every row of the check comes from, with the run's own `model call`
# lines, which name each call's model. A case says what served each
# run, so the test can hold the check to the rule it exists for: a model call is
# served an OAuth account or the Anthropic key, and never a provider's key.
#
# Usage: bash scripts/live-checks/check193_test.sh
set -euo pipefail

here=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
script=$here/check193.sh
work=$(mktemp -d)
kept=()
cleanup_all() {
  local d
  for d in ${kept[@]+"${kept[@]}"}; do rm -rf "$d" 2>/dev/null || true; done
  if [ -n "${CHECK193_TEST_KEEP:-}" ]; then echo "kept: $work" >&2; else rm -rf "$work"; fi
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
  *) fail "$3: expected to contain '$2'; got: $(printf '%s' "$1" | head -c ${CHECK193_TEST_TAIL:-900})" ;;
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

# The two sandbox repositories the check defaults to: one GitHub and one
# Bitbucket. Every case runs without CHECK193_REPOS set, so the default is the
# path under test; a case that wants another pair sets the knob.
REPOS_DEFAULT="dimipaun/fugarosandbox,edgeappinc/fugarosandbox"

# --------------------------------------------------------------------- fakes
write_fake_fugaro() { # dir
  mkdir -p "$1/bin"
  cat >"$1/bin/fugaro" <<'FUGARO_EOF'
#!/usr/bin/env python3
"""A stand-in for `fugaro`, for scripts/live-checks/check193.sh's test only.

It answers the four things the check asks it: which installation this is
(`doctor`), its own version, a launch (`run`, which only RECORDS the run — no
task, no repository and no cloud is touched) and the listing (`runs ls`) whose
rows the check polls and reads.
"""
import json, os, sys

LOG = os.environ["FAKE_LOG_DIR"]
STATE = os.environ["FAKE_GCLOUD_STATE"]
mode = os.environ.get("FAKE_FUGARO_MODE", "ok")
repos = [r for r in os.environ.get("FAKE_REPOS", "").split(",") if r]

with open(os.path.join(LOG, "fugaro.calls"), "a") as fh:
    fh.write("fugaro " + " ".join(sys.argv[1:]) + "\n")

args = sys.argv[1:]


def flag(name, default=""):
    """Both the --name=value and the --name value spellings: the check passes
    flags the way an owner would on a command line."""
    for i, a in enumerate(args):
        if a.startswith(name + "="):
            return a[len(name) + 1:]
        if a == name:
            return args[i + 1] if len(args) > i + 1 else ""
    return default


def runs_state():
    path = os.path.join(STATE, "fugaro.runs")
    if not os.path.exists(path):
        return []
    return [l.split(" ", 1) for l in open(path).read().splitlines() if l.strip()]


def record_run(repo, rid):
    with open(os.path.join(STATE, "fugaro.runs"), "a") as fh:
        fh.write("%s %s\n" % (repo, rid))


if args[:1] == ["version"]:
    # `fugaro version` prints the version and nothing else (cli.root's
    # versionTemplate): `dev` on a checkout build, the release's number on a
    # released one.
    print("dev" if mode == "dev" else "0.30.0")
elif args[:1] == ["doctor"]:
    # Faithful to the real doctor: its checks first, then the project: line, and
    # exit 1 as soon as a check of its own failed — which has nothing to do with
    # which installation this is, and is why the guard must read the line.
    if mode == "doctor-failing":
        print("check: credentials FAIL (no usable credentials)")
        print("project: fugaro (GCP fugaro-dev, us-east5)")
        sys.exit(1)
    if mode == "other":
        print("project: fugaro (GCP someone-else-prod, us-east5)")
    else:
        print("project: fugaro (GCP fugaro-dev, us-east5)")
elif args[:1] == ["run"]:
    repo = flag("--repo")
    rid = flag("--run-id")
    task = flag("--task-file")
    if repo not in repos:
        sys.stderr.write("fugaro: the repository %s is not one of the sandbox repositories this test names\n" % repo)
        sys.exit(1)
    if not rid or not task or not os.path.exists(task):
        sys.stderr.write("fugaro: a launch needs --run-id and a task file that exists\n")
        sys.exit(1)
    text = open(task).read()
    if not text.startswith("# Task: "):
        sys.stderr.write("fugaro: the task's first line must be the '# Task: <title>' line\n")
        sys.exit(1)
    if mode == "launch-fails":
        sys.stderr.write("fugaro: the launch was refused (test)\n")
        sys.exit(1)
    record_run(repo, rid)
    print(json.dumps({"run_id": rid, "repo": repo, "status": "queued"}))
elif args[:1] == ["runs"]:
    repo = flag("--repo")
    if mode == "listing-fails":
        sys.stderr.write("fugaro: the listing could not be read (test)\n")
        sys.exit(1)
    out = []
    for r, rid in runs_state():
        if r != repo:
            continue
        row = {"run_id": rid, "repo": repo,
               "status": os.environ.get("FAKE_ROW_STATUS", "succeeded"),
               "terminal": True, "outcome": "ready", "pushed": True, "pr": 7}
        if row["status"] != "succeeded":
            row["reason"] = "the run failed (test)"
            row["pr"] = 0
            row["pushed"] = False
            row["halt"] = {"reason": "agent", "detail": "the agent stopped before opening a pull request (test)"}
        out.append(row)
    print(json.dumps({"runs": out}))
else:
    sys.stderr.write("fugaro: unknown command: %s\n" % " ".join(args))
    sys.exit(2)
FUGARO_EOF
  chmod +x "$1/bin/fugaro"
}

write_fake_gcloud() { # dir
  mkdir -p "$1/bin"
  cat >"$1/bin/gcloud" <<'GCLOUD_EOF'
#!/usr/bin/env python3
"""A stand-in for `gcloud`, for scripts/live-checks/check193.sh's test only: no
socket is opened and nothing is created.

It answers the one read the check makes — Cloud Logging, whose lines for a run
are the credentials service's own `credsvc: audit` lines, built here from the
mode the case names — and it refuses a subcommand or a flag the real CLI does
not have, so a misspelled one cannot hide in a call the check makes.
"""
import json, os, re, sys

LOG = os.environ["FAKE_LOG_DIR"]
STATE = os.environ["FAKE_GCLOUD_STATE"]
mode = os.environ.get("FAKE_GCLOUD_MODE", "ok")
repos = [r for r in os.environ.get("FAKE_REPOS", "").split(",") if r]

with open(os.path.join(LOG, "gcloud.calls"), "a") as fh:
    fh.write("gcloud " + " ".join(sys.argv[1:]) + "\n")

args = sys.argv[1:]
positionals = [a for a in args if not a.startswith("-")]
ALLOWED = {("logging", "read"): ("--project", "--freshness", "--limit", "--format")}
sub = None
for n in (4, 3, 2):
    if tuple(positionals[:n]) in ALLOWED:
        sub = tuple(positionals[:n])
        break
if sub is None:
    sys.stderr.write("ERROR: (gcloud) unknown command: %s\n" % " ".join(args))
    sys.exit(2)
for a in args:
    if a.startswith("--") and a.split("=")[0] not in ALLOWED[sub]:
        sys.stderr.write("ERROR: (gcloud) unrecognized argument: %s\n" % a)
        sys.exit(2)


def flag(name, default=""):
    for i, a in enumerate(args):
        if a.startswith(name + "="):
            return a[len(name) + 1:]
        if a == name:
            return args[i + 1] if len(args) > i + 1 else ""
    return default


PROJECT = flag("--project")
if PROJECT and PROJECT != "fugaro-dev":
    sys.stderr.write("ERROR: (gcloud) this check runs on fugaro-dev only\n")
    sys.exit(1)

filt = positionals[2] if len(positionals) > 2 else ""
m = re.search(r'jsonPayload\.run(?:_id)?="([^"]*)"', filt)
rid = m.group(1) if m else ""
repo_of_run = ""
path = os.path.join(STATE, "fugaro.runs")
if os.path.exists(path):
    for line in open(path).read().splitlines():
        parts = line.split(" ", 1)
        if len(parts) == 2 and parts[1] == rid:
            repo_of_run = parts[0]

if mode == "log-fails":
    # A read that does not answer at all: no line of any run's is in the file it
    # writes, which is NOT the same thing as the service having written none —
    # the distinction every row that reads a run's lines is read against.
    sys.stderr.write("ERROR: (gcloud) logging.read was refused: the caller does not have permission to read the log\n")
    sys.exit(1)


def line(credential, tier, purpose):
    """One `credsvc: audit` line. The credential a tier-A line names is the
    ACCOUNT itself and never the secret container: internal/credsvc's bundle
    loader names a Claude account credential after the account — `default` for
    the unsuffixed token, the bare account name for a named one. A model call is
    `purpose=forward`; a provider's key is tier C."""
    p = {"message": "credsvc: audit", "run": rid,
         "repository": repo_of_run.replace("/", "-"),
         "status": "ok", "credential": credential, "purpose": purpose}
    if tier:
        p["tier"] = tier
    return {"jsonPayload": p}


CLAUDE, OTHER = "claude-opus-5-5", "deepseek/deepseek-v4.1-flash"
KEY, ROUTED = ("anthropic-api-key", "B"), ("repo-credential--x--openrouter", "C")
# mode: what the service served the second run, and the model and status of each
# call that run made.
MIXED = {
    "other-model": ([ROUTED, ROUTED, KEY], [(OTHER, 200), (OTHER, 200), (CLAUDE, 200)]),
    "claude-among-others": ([ROUTED, ROUTED, KEY], [(OTHER, 200), (CLAUDE, 200), (CLAUDE, 200)]),
    "refused-by-provider": ([ROUTED, ROUTED, KEY], [(OTHER, 200), (CLAUDE, 400), (CLAUDE, 200)]),
    "covered-by-a-refusal": ([ROUTED, ROUTED, KEY], [(OTHER, 200), (OTHER, 400), (CLAUDE, 200), (CLAUDE, 200)]),
    "no-claude-call": ([ROUTED], [(OTHER, 200)]),
    "no-call-lines": ([ROUTED, KEY], []),
    "calls-fail": ([ROUTED, KEY], []),
}
MIXED["provider-key"] = ([], [(CLAUDE, 200)])

if 'jsonPayload.message="model call"' in filt:
    if mode == "calls-fail":
        sys.stderr.write("ERROR: (gcloud) the model call lines were refused\n")
        sys.exit(1)
    print(json.dumps([{"jsonPayload": {"message": "model call", "run_id": rid, "model": m, "status": s}}
                      for m, s in MIXED[mode][1]]))
    sys.exit(0)

lines = []
first = repos[0] if repos else ""
second = repos[1] if len(repos) > 1 else ""
if rid and repo_of_run:
    if repo_of_run == second and mode == "provider-key":
        # The rule the check exists for: a Claude model served a provider's key.
        lines.append(line("openrouter", "C", "forward"))
    elif repo_of_run == second and mode in MIXED:
        lines += [line(c, t, "forward") for c, t in MIXED[mode][0]]
    elif repo_of_run == second and mode in ("no-forward", "log-fails"):
        lines.append(line("bitbucket-token", "", "git"))
    elif repo_of_run == second:
        # Served the key alone: no account admits this repository's calls, or
        # none is installed — the fallback, which is not a finding.
        lines.append(line("anthropic-api-key", "B", "forward"))
    elif repo_of_run == first and mode != "no-forward":
        lines.append(line("default", "A", "forward"))
        # The run's own git traffic: purpose `git`, no tier. It is not a model
        # call and must never answer a served row.
        lines.append(line("bitbucket-token", "", "git"))
print(json.dumps(lines))
GCLOUD_EOF
  chmod +x "$1/bin/gcloud"
}

# ------------------------------------------------------------------- harness
status=0
out=""
err=""
scratch=""

# run_it DIR SCRIPT ARG...: one run of the check with the fakes on PATH and an
# empty $HOME. An argument carrying an `=` is an environment assignment for that
# run; anything else is one of the check's own command-line flags. Every case
# reads back `status`, `out` (the owner's RESULT block, which the check writes to
# fd 3), `err` (what it said while it ran) and `scratch`. A coding agent's own
# markers are unset for every run but the one that sets them: this test runs
# inside an agent's session, and the check's agent-session guard is a case of its
# own, not a fact of the harness.
run_it() {
  local dir=$1 sh=$2
  shift 2
  mkdir -p "$dir/state" "$dir/logs"
  : >"$dir/logs/gcloud.calls"
  : >"$dir/logs/fugaro.calls"
  # CHECK193_TEST_XTRACE starts the shell the way an owner might by habit: with
  # tracing on, which is the one leak this check's own redaction cannot catch.
  local -a envs=() cli=() runner=(bash) a
  for a in "$@"; do
    case "$a" in
    CHECK193_TEST_XTRACE=*) runner=(bash -x) ;;
    esac
    case "$a" in
    *=*) envs+=("$a") ;;
    *) cli+=("$a") ;;
    esac
  done
  status=0
  env -u CLAUDECODE -u CLAUDE_CODE_ENTRYPOINT -u CLAUDE_CODE_REMOTE \
    -u CLAUDE_CODE_SSE_PORT -u CURSOR_AGENT -u AI_AGENT \
    PATH="$dir/bin:$PATH" HOME="$dir/home" TMPDIR="$dir/tmp" \
    FAKE_LOG_DIR="$dir/logs" FAKE_GCLOUD_STATE="$dir/state" \
    FAKE_REPOS="$REPOS_DEFAULT" \
    CHECK193_RUN_SECONDS=0 CHECK193_POLL_SECONDS=0 CHECK193_LOG_WAIT_SECONDS=0 \
    CHECK193_LOG_POLL_SECONDS=0 \
    ${envs[@]+"${envs[@]}"} \
    "${runner[@]}" "$sh" ${cli[@]+"${cli[@]}"} >"$dir/out" 2>"$dir/err" || status=$?
  out=$(cat "$dir/out")
  err=$(cat "$dir/err")
  scratch=$(sed -n 's/^.*scratch directory: \([^ ]*\).*/\1/p' "$dir/err" | head -n 1)
}

run193() { # dir arg...: the check itself
  local dir=$1
  shift
  run_it "$dir" "$script" "$@"
}

prepare() { # dir
  mkdir -p "$1/home/.config/fugaro/projects" "$1/tmp" "$1/state" "$1/logs"
  : >"$1/logs/gcloud.calls"
  : >"$1/logs/fugaro.calls"
  write_fake_fugaro "$1"
  write_fake_gcloud "$1"
}

# --------------------------------------------------------------- the tests
# --dry-run is the mode the steps file has the owner try FIRST, on a machine that
# may have no credentials at all: it must print the plan and call NOTHING, not
# even `fugaro doctor`.
test_dry_run() {
  local dir=$work/dry
  prepare "$dir"
  run193 "$dir" CHECK193_DRY_RUN=1
  expect_status "$status" 0 "dry run: the verdict"
  expect_contains "$out" "CHECK 193 RESULT" "dry run: the block"
  expect_contains "$out" "INSTALLATION: fugaro-dev (never belong)" "dry run: the installation it would read"
  expect_contains "$out" "FACT repos: PASS" "dry run: the two repositories"
  expect_contains "$out" "FACT agent-session: PASS" "dry run: this is the owner's own session"
  expect_contains "$out" "FACT xtrace: PASS" "dry run: the shell is not tracing"
  expect_contains "$out" "FACT project-region: INFO — not reached" "dry run: the cloud guard is not run"
  expect_contains "$out" "FACT run-one: INFO — not reached" "dry run: a row nobody reached is INFO, never FAIL"
  expect_contains "$out" "FACT dry-run: PASS" "dry run: the marker fact"
  expect_contains "$out" "FACT restore: PASS" "dry run: nothing was created"
  expect_contains "$out" "FACT scratch-removed: PASS" "dry run: the scratch directory"
  expect_contains "$out" "CHECK 193 RESULT END (exit 0)" "dry run: the end line"
  expect_contains "$err" "fugaro run --repo dimipaun/fugarosandbox" "dry run: the plan names the default GitHub repository it would launch in"
  expect_contains "$err" "the same calls for edgeappinc/fugarosandbox" "dry run: the plan names the default Bitbucket repository"
  expect_contains "$err" "gcloud logging read" "dry run: the plan names the read that carries the service's own lines"
  expect_absent "$err" "--after-flip" "dry run: there is one mode and no --after-flip"

  local calls
  calls=$(cat "$dir/logs/gcloud.calls" "$dir/logs/fugaro.calls")
  if [ -n "$calls" ]; then
    fail "dry run: a tool was called: $(printf '%s' "$calls" | head -c 300)"
  fi
  [ -n "$scratch" ] || fail "dry run: the script did not say where its scratch directory is"
  if [ -d "$scratch" ]; then fail "dry run: the scratch directory $scratch survived"; fi
}

# The default is the whole point of the knob work: no argument, no environment,
# and the two sandbox repositories are the ones read.
test_the_default_repositories_need_no_arguments() {
  local dir=$work/defaults
  prepare "$dir"
  run193 "$dir"
  expect_status "$status" 0 "defaults: the verdict"
  expect_contains "$out" "FACT repos: PASS — dimipaun/fugarosandbox and edgeappinc/fugarosandbox" "defaults: the two sandbox repositories"
  expect_contains "$out" "FACT run-one: PASS" "defaults: the GitHub run"
  expect_contains "$out" "FACT run-two: PASS" "defaults: the Bitbucket run"
}

# An EMPTY knob is a mistake and not a request for the default: it is refused
# with the one line that says what to export.
test_an_empty_repos_knob_is_refused() {
  local dir=$work/empty-repos
  prepare "$dir"
  run193 "$dir" CHECK193_REPOS=
  expect_status "$status" 1 "empty CHECK193_REPOS: the verdict"
  expect_contains "$out" "FACT aborted: FAIL" "empty CHECK193_REPOS: the block carries the stop"
  expect_contains "$err" "export CHECK193_REPOS=<workspace>/<repository>,<workspace>/<repository>" \
    "empty CHECK193_REPOS: the line says what to export"
  expect_contains "$out" "FACT run-one: INFO — not reached" "empty CHECK193_REPOS: no run was launched"
}

test_the_repos_guard_shapes() {
  local dir=$work/guard-shapes ok=1
  prepare "$dir"
  run193 "$dir" CHECK193_REPOS=acme/only
  expect_status "$status" 1 "one repository: the verdict"
  expect_contains "$err" "must name TWO repositories separated by a comma" "one repository: the stop"
  run193 "$dir" CHECK193_REPOS=acme/a,acme/b,acme/c
  expect_status "$status" 1 "three repositories: the verdict"
  expect_contains "$err" "names more than two repositories" "three repositories: the stop"
  run193 "$dir" CHECK193_REPOS=acme/a,acme/a
  expect_status "$status" 1 "the same repository twice: the verdict"
  expect_contains "$err" "names acme/a twice" "the same repository twice: the stop"
  run193 "$dir" CHECK193_REPOS=acme,other
  expect_status "$status" 1 "a repository with no workspace: the verdict"
  expect_contains "$err" "must be <workspace>/<repository> and it is 'acme'" "a repository with no workspace: the stop"
  [ "$ok" = 1 ] || fail "the guard shapes did not all run"
}

# The owner's own workspace is refused by name: this check runs against sandbox
# repositories of the fugaro-dev installation and nothing else.
test_a_repository_of_the_owners_own_workspace_is_refused() {
  local dir=$work/belong
  prepare "$dir"
  run193 "$dir" CHECK193_REPOS=belong/api,acme/other
  expect_status "$status" 1 "belong: the verdict"
  expect_contains "$err" "never belong" "belong: the refusal names it"
  expect_contains "$out" "FACT aborted: FAIL" "belong: the block carries the stop"
  expect_contains "$out" "FACT repos: INFO — not reached" "belong: no repository pair was accepted"
}

# The check launches real runs, so it is the owner's: an agent's own session is
# refused before anything is read.
test_a_coding_agents_session_is_refused() {
  local dir=$work/agent
  prepare "$dir"
  run193 "$dir" CLAUDECODE=1
  expect_status "$status" 1 "agent session: the verdict"
  expect_contains "$err" "CLAUDECODE is set, so this is a coding agent's session" "agent session: the stop names the marker"
  expect_contains "$out" "FACT aborted: FAIL" "agent session: the block carries the stop"
  expect_absent "$(cat "$dir/logs/gcloud.calls" "$dir/logs/fugaro.calls")" "doctor" \
    "agent session: nothing was called"
}

test_xtrace_is_refused() {
  local dir=$work/xtrace
  prepare "$dir"
  run193 "$dir" CHECK193_TEST_XTRACE=1
  expect_status "$status" 1 "xtrace: the verdict"
  expect_contains "$err" "this shell is tracing" "xtrace: the stop"
  expect_contains "$out" "FACT aborted: FAIL" "xtrace: the block carries the stop"
}

# The project and the region are constants read off doctor's own line, and the
# guard reads the LINE and not doctor's exit status: doctor exits 1 whenever any
# check of its own failed, which says nothing about which installation this is.
test_the_project_guard_reads_the_line_not_doctors_status() {
  local dir=$work/doctor
  prepare "$dir"
  run193 "$dir" FAKE_FUGARO_MODE=doctor-failing
  expect_status "$status" 0 "doctor exit 1: the verdict"
  expect_contains "$out" "FACT project-region: PASS — fugaro-dev/us-east5" "doctor exit 1: the installation is read off the line"
}

test_a_checkout_build_is_a_failure() {
  local dir=$work/dev
  prepare "$dir"
  run193 "$dir" FAKE_FUGARO_MODE=dev
  expect_status "$status" 1 "a development build: the verdict"
  expect_contains "$out" "FACT fugaro-version: FAIL" "a development build: the row"
  expect_contains "$out" "a development build is not the release this check is about" "a development build: the reason"
}

# The happy path: two runs served by the credentials service — one an OAuth
# account, one the Anthropic key alone — and not a provider's key anywhere.
test_the_happy_path() {
  local dir=$work/happy
  prepare "$dir"
  run193 "$dir"
  expect_status "$status" 0 "happy path: the verdict"
  expect_contains "$out" "FACT run-one: PASS — the one run" "happy path: the GitHub run finished"
  expect_contains "$out" "FACT run-two: PASS — the two run" "happy path: the Bitbucket run finished"
  expect_contains "$out" "FACT served-one: PASS" "happy path: every model call of the GitHub run"
  expect_contains "$out" "The credentials it named: default|A" "happy path: the account the GitHub run named"
  expect_contains "$out" "FACT account-one: PASS" "happy path: the GitHub run was served an account first"
  expect_contains "$out" "FACT served-two: PASS" "happy path: the Bitbucket run's model calls"
  expect_contains "$out" "The credentials it named: anthropic-api-key|B" "happy path: the key the Bitbucket run named"
  expect_contains "$out" "FACT account-two: INFO" "happy path: the key alone is INFO and not a finding"
  expect_contains "$out" "served by the Anthropic key ALONE" "happy path: the fallback is named as the fallback"
  expect_absent "$out" "FACT served-one: FAIL" "happy path: nothing failed"
}

# The rule the check exists for: a Claude model served a provider's key.
test_a_provider_key_served_a_model_call_is_a_failure() {
  local dir=$work/provider
  prepare "$dir"
  run193 "$dir" FAKE_GCLOUD_MODE=provider-key
  expect_status "$status" 1 "provider key: the verdict"
  expect_contains "$out" "FACT served-two: FAIL" "provider key: the row"
  expect_contains "$out" "neither an OAuth account (tier A) nor the project's Anthropic key" "provider key: what the row says"
  expect_contains "$out" "openrouter|C" "provider key: the credential it names"
  expect_absent "$out" "FACT served-one: FAIL" "provider key: the other repository's row is untouched"
}

# A provider's key is right for another model's call: the tier is judged against
# each call's own model (#6671).
test_a_provider_key_served_another_models_call_passes() {
  local dir=$work/other-model
  prepare "$dir"
  run193 "$dir" FAKE_GCLOUD_MODE=other-model
  expect_status "$status" 0 "another model: the verdict"
  expect_contains "$out" "FACT served-two: PASS" "another model: the row"
  expect_contains "$out" "1 Claude calls answered, 1 lines naming an account or the Anthropic key; 2 calls to other models, 2 lines naming another credential" "another model: the counts"
  expect_contains "$out" "FACT account-two: INFO" "another model: the account row still reads the Claude call"
}

# One Claude call on the provider's key among calls that are rightly on it.
test_a_claude_call_among_other_models_calls_is_a_failure() {
  local dir mode
  for mode in claude-among-others refused-by-provider covered-by-a-refusal; do
    dir=$work/$mode
    prepare "$dir"
    run193 "$dir" FAKE_GCLOUD_MODE="$mode"
    expect_status "$status" 1 "$mode: the verdict"
    expect_contains "$out" "FACT served-two: FAIL" "$mode: the row"
  done
}

# With no model to judge by, or no Claude call to judge, the rows are INFO.
test_a_call_whose_model_is_unknown_leaves_the_rows_info() {
  local dir mode
  for mode in no-call-lines calls-fail no-claude-call other-model; do
    dir=$work/unknown-$mode
    prepare "$dir"
    if [ "$mode" = other-model ]; then
      run193 "$dir" FAKE_GCLOUD_MODE="$mode" CHECK193_LOG_LIMIT=3
    else
      run193 "$dir" FAKE_GCLOUD_MODE="$mode"
    fi
    expect_status "$status" 0 "$mode: the verdict"
    expect_contains "$out" "FACT served-two: INFO" "$mode: the served row"
    expect_contains "$out" "FACT account-two: INFO" "$mode: the account row"
  done
}

# A read that did not answer is not the service having written no line: every row
# off those lines is INFO, and the verdict stays where it is.
test_a_log_read_that_failed_leaves_the_rows_info() {
  local dir=$work/logfail
  prepare "$dir"
  run193 "$dir" FAKE_GCLOUD_MODE=log-fails
  expect_status "$status" 0 "a failed log read: the verdict"
  expect_contains "$out" "FACT served-one: INFO" "a failed log read: the served row is INFO"
  expect_contains "$out" "FACT account-one: INFO" "a failed log read: the account row is INFO"
  expect_contains "$out" "could not be read" "a failed log read: the reason names the failed read"
  expect_absent "$out" "FACT served-one: FAIL" "a failed log read: it is never a FAIL"
}

# A run the service wrote no model line for: the row is INFO, because the
# service's silence about a run is not the installation being wrong.
test_a_run_with_no_model_line_leaves_the_rows_info() {
  local dir=$work/no-forward
  prepare "$dir"
  run193 "$dir" FAKE_GCLOUD_MODE=no-forward
  expect_status "$status" 0 "no forward line: the verdict"
  expect_contains "$out" "FACT served-one: INFO" "no forward line: the served row"
  expect_contains "$out" "wrote no 'forward' line" "no forward line: the reason"
  expect_contains "$out" "FACT served-two: INFO" "no forward line: the other run too"
}

# A run that opens no pull request did not have all its model calls answered,
# which is a finding about the installation.
test_a_run_that_did_not_finish_is_a_failure() {
  local dir=$work/failed
  prepare "$dir"
  run193 "$dir" FAKE_ROW_STATUS=failed
  expect_status "$status" 1 "a failed run: the verdict"
  expect_contains "$out" "FACT run-one: FAIL" "a failed run: the row"
  expect_contains "$out" "ended 'failed' and no pull request was opened" "a failed run: the reason"
}

# A launch that never produced a row leaves the three rows INFO: the launch's own
# reason is in each of them and nothing is a finding.
test_a_launch_that_failed_leaves_the_rows_info() {
  local dir=$work/launchfail
  prepare "$dir"
  run193 "$dir" FAKE_FUGARO_MODE=launch-fails
  expect_status "$status" 0 "a failed launch: the verdict"
  expect_contains "$out" "FACT run-one: INFO" "a failed launch: the run row is INFO"
  expect_contains "$out" "never launched one" "a failed launch: the reason"
  expect_contains "$out" "FACT served-two: INFO" "a failed launch: the other repository's rows are INFO too"
  expect_absent "$out" "FACT run-one: FAIL" "a failed launch: a launch that never produced a row is never a FAIL"
}

test_the_scratch_directory_kept() {
  local dir=$work/kept
  prepare "$dir"
  run193 "$dir" CHECK193_KEEP_SCRATCH=1
  expect_status "$status" 0 "keep scratch: the verdict"
  expect_contains "$out" "FACT scratch-removed: PASS — kept on request" "keep scratch: the row"
  [ -n "$scratch" ] && [ -d "$scratch" ] && kept+=("$scratch")
}

test_a_missing_tool_stops_before_anything_is_called() {
  local dir=$work/notools tool path
  prepare "$dir"
  mkdir -p "$dir/empty"
  # A PATH with every tool the check needs EXCEPT gcloud and fugaro, linked from
  # the real ones: the check must stop at the missing tool rather than run
  # anything. `date` is called while the script's own knobs are parsed, before
  # main is reached, so it is linked too — a PATH without it would fail for a
  # reason this case is not about.
  for tool in bash mktemp python3 date sed sleep cat tail head tr cut grep sort \
    uniq rm chmod env pwd dirname printf wc ln; do
    path=$(command -v "$tool" 2>/dev/null) || continue
    ln -sf "$path" "$dir/empty/$tool"
  done
  status=0
  env -u CLAUDECODE -u CLAUDE_CODE_ENTRYPOINT -u CLAUDE_CODE_REMOTE \
    -u CLAUDE_CODE_SSE_PORT -u CURSOR_AGENT -u AI_AGENT \
    PATH="$dir/empty" HOME="$dir/home" TMPDIR="$dir/tmp" \
    /bin/bash "$script" >"$dir/out" 2>"$dir/err" || status=$?
  out=$(cat "$dir/out")
  err=$(cat "$dir/err")
  expect_status "$status" 2 "no gcloud on PATH: the verdict"
  expect_contains "$err" "needs 'gcloud' on PATH" "no gcloud on PATH: the stop"
}

# Sharding, so a Go test could run these side by side: CHECK_TEST_SHARD="i/n"
# runs every n-th test starting at i (each test works in its own directory under
# $work), CHECK_TEST_ONLY=name runs that one test alone. Neither set: all run.
test_index=0
t() {
  local i=$test_index
  test_index=$((test_index + 1))
  if [ -n "${CHECK_TEST_ONLY:-}" ]; then
    [ "$1" = "$CHECK_TEST_ONLY" ] || return 0
  elif [ -n "${CHECK_TEST_SHARD:-}" ]; then
    [ $((i % ${CHECK_TEST_SHARD#*/})) -eq "${CHECK_TEST_SHARD%/*}" ] || return 0
  fi
  "$1"
}

t test_dry_run
t test_the_default_repositories_need_no_arguments
t test_an_empty_repos_knob_is_refused
t test_the_repos_guard_shapes
t test_a_repository_of_the_owners_own_workspace_is_refused
t test_a_coding_agents_session_is_refused
t test_xtrace_is_refused
t test_the_project_guard_reads_the_line_not_doctors_status
t test_a_checkout_build_is_a_failure
t test_the_happy_path
t test_a_provider_key_served_a_model_call_is_a_failure
t test_a_provider_key_served_another_models_call_passes
t test_a_claude_call_among_other_models_calls_is_a_failure
t test_a_call_whose_model_is_unknown_leaves_the_rows_info
t test_a_log_read_that_failed_leaves_the_rows_info
t test_a_run_with_no_model_line_leaves_the_rows_info
t test_a_run_that_did_not_finish_is_a_failure
t test_a_launch_that_failed_leaves_the_rows_info
t test_the_scratch_directory_kept
t test_a_missing_tool_stops_before_anything_is_called

if [ "$failures" -ne 0 ]; then
  echo "check193_test.sh: $failures failure(s)" >&2
  exit 1
fi
echo "check193_test.sh: ok"
