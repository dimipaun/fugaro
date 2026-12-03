#!/usr/bin/env bash
# Tests for scripts/live-checks/check680.sh, against fake `fugaro`, `gcloud` and
# `git` on PATH: nothing here reaches the network, there is no cloud project and
# no credential, no job is launched and no live step of the check is run.
#
# The fakes are what make this check testable at all, because the check's whole
# subject is a tier that reads an installation: the fake `fugaro` is written to
# judge the SAME project config the check doctors — the base image's release
# against the release the job has to know, the credentials service's own switch,
# and the project the budget is read in — in the pre-flight's own order (the
# image gate first, then the service, then the tier's own read in its project).
# So a case can arrange an installation by writing that file, and every row the
# check prints is about a document the fake really read rather than about a
# canned string.
#
# What the fakes never do is what the check is written to hold them to: the
# diagnosis's answer, its cost, its class marker, its artifacts and the bundle
# that must be gone all come out of a mini object store this test lays out under
# the fake bucket, and the executions come out of a list the fake appends a row
# to when it answers — the name, the job it ran as and the moment it was created,
# exactly as a launched job would, and the record of the run names that execution
# the way the runner writes both. The fake `gcloud` answers a read of the newest
# executions, newest first, bounded by --limit — and refuses a read of a whole
# list that is longer than one page, which is the read that stopped this check on
# a real project and the read a check counting a total would have to make.
#
# No value in this file is secret-shaped: the one sentinel planted in the config
# is a plainly-named string whose whole purpose is that the block must never
# carry it.
#
# Usage: bash scripts/live-checks/check680_test.sh
set -euo pipefail

here=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
script=$here/check680.sh
work=$(mktemp -d)
cleanup_all() {
  if [ -n "${CHECK680_TEST_KEEP:-}" ]; then
    echo "kept: $work" >&2
  else
    rm -rf "$work"
  fi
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
  *) fail "$3: expected to contain '$2'; got: $(printf '%s' "$1" | head -c "${CHECK680_TEST_HEAD:-2000}")" ;;
  esac
}
expect_absent() { # haystack needle what
  case "$1" in
  *"$2"*) fail "$3: found '$2' where it must never appear" ;;
  esac
}
expect_status() { # status want what
  [ "$1" = "$2" ] || fail "$3: expected exit $2, got $1"
}
expect_row() { # key needle what
  local row
  row=$(printf '%s\n' "$out" | grep -m1 "^FACT $1: " || true)
  if [ -z "$row" ]; then
    fail "$3: the block carries no FACT $1 row"
    return 0
  fi
  expect_contains "$row" "$2" "$3"
}
expect_pass_row() { # key what
  expect_row "$1" "PASS" "$2"
}
assert_scratch_removed() { # what
  [ -n "$scratch" ] || {
    fail "$2: the check named no scratch directory"
    return 0
  }
  [ ! -e "$scratch" ] || fail "$2: the scratch directory $scratch is still there"
}
hash_file() { sha256sum "$1" 2>/dev/null | cut -d' ' -f1 || printf '?'; }

# The installation every case starts from, and never belong.
name=sandbox680
gcp=fugaro-sandbox-680
region=us-east5
bucket=fugaro-runs-680
repo=acme/sandbox
slug=acme-sandbox
workflow=sandbox.yaml
required=1.6.0
installed=1.7.1
bad=0.1.0
# Named rather than left to the check's own default (check680-absent-<pid>), so
# a case can hold the config the CLI really read in (b) to it.
absent=check680-absent-0000
subject=run-20261120120000-4242
cost=0.31
sentinel=sentinel-680-must-not-print
# The two jobs of this installation: the repository's own (a plain launch), and
# the REVIEW-ONLY VARIANT a diagnosis runs as, which is the job the run's own
# record names.
repo_job=$slug-main
run_job=$slug-main-review

# Every fact key the run's block must carry, whatever it measured.
BLOCK_KEYS=(xtrace agent-session project belong checkout config login subject
  baseline a-config a-decline a-launch a-executions b-config b-tier b-executions
  c-answer c-run c-cost c-marker c-artifacts c-bundle c-executions restore scratch)
# The keys that have to hold in the run where everything is right, with no
# deviation: left-behind and scratch are the two that carry their own verdicts
# there by design.
PASS_KEYS=(xtrace agent-session project belong checkout config login subject
  baseline a-config a-decline a-launch a-executions b-config b-tier b-executions
  c-answer c-run c-cost c-marker c-artifacts c-bundle c-executions restore scratch)

# --------------------------------------------------------------------- fakes
write_fakes() { # dir
  mkdir -p "$1/bin"
  cat >"$1/bin/fugaro" <<'FUGARO_EOF'
#!/usr/bin/env python3
# The fake fugaro for check680.sh's test. It reads the installation's own project
# config — the file the check doctors — and answers the way the real binary's
# pre-flight does: the job image's own gate first, then the credentials service,
# then the read the tier makes in its own project. It also answers the check's
# precondition, `project policy show --json`, with the published NODE the account
# gate serves (armable to name an account): the account a launch on the
# review-only job is refused on is the node's, not the config file's. Past the
# pre-flight it also holds the launch path's own account gate, which a case arms
# by itself to pin the row a RAW refusal produces (the tier answers it as a
# launch failure rather than D2401's decline). Every call is recorded.
import json
import os
import re
import sys
import time

D = os.environ.get("FAKE680_DIR") or sys.exit("fake680: FAKE680_DIR is not set")
GCP = os.environ["FAKE680_GCP"]
SLUG = os.environ["FAKE680_SLUG"]
REQUIRED = (1, 6, 0)
COST = float(os.environ["FAKE680_COST"])
# The job names of this installation: the repository's own per-repo job, which
# `fugaro run --repo <repo>` resolves to, and the REVIEW-ONLY VARIANT a diagnosis
# runs as (a review class run is admitted to the variant, not to the repo's job).
REGION = os.environ["FAKE680_REGION"]
REPOJOB = os.environ["FAKE680_REPOJOB"]
RUNJOB = os.environ["FAKE680_RUNJOB"]


def flag(name):
    return os.path.exists(os.path.join(D, name))


def note(text):
    with open(os.path.join(D, "logs", "fugaro.calls"), "a") as fh:
        fh.write(text + "\n")


def dump(text):
    """One read of the config, kept: the check doctors that file and this is
    what it held when the CLI read it."""
    counter = os.path.join(D, "logs", "config.reads")
    try:
        n = int(open(counter).read().strip() or 0)
    except (OSError, ValueError):
        n = 0
    n += 1
    with open(counter, "w") as fh:
        fh.write("%d\n" % n)
    with open(os.path.join(D, "logs", "config.%d.yaml" % n), "w") as fh:
        fh.write(text)


def config():
    """The project config the check writes, as the CLI would read it.

    Every read is dumped under logs/config.<n>.yaml (and counted in
    logs/config.reads), so a case can assert on the file the CLI really read at
    that moment — what part (b) left in it — rather than on what the check says
    it wrote."""
    root = os.path.join(os.environ.get("HOME", ""), ".config", "fugaro", "projects")
    found = {}
    try:
        names = sorted(n for n in os.listdir(root) if n.endswith(".yaml"))
    except OSError:
        names = []
    if names:
        top = ""
        text = open(os.path.join(root, names[0])).read()
        dump(text)
        for raw in text.splitlines(True):
            if not raw.strip() or raw.lstrip().startswith("#"):
                continue
            m = re.match(r"^(\s*)([A-Za-z0-9_.-]+):(?:[ \t]+(.*))?$", raw)
            if not m:
                continue
            indent, key, value = len(m.group(1)), m.group(2), (m.group(3) or "").strip()
            if indent == 0:
                top = key
            found[(key if indent == 0 else top + "." + key)] = value
    if flag("sticky-base"):
        # A CLI that never read the file this check put back: it still judges the
        # base image the check rolled back in part (a).
        with open(os.path.join(D, "sticky-base")) as fh:
            found["base_images.base"] = fh.read().strip()
    return found


def release(ref):
    m = re.search(r":(\d+)\.(\d+)\.(\d+)", ref or "")
    return tuple(int(x) for x in m.groups()) if m else None


def image_sentence(cfg):
    base = cfg.get("base_images.base", "")
    rel = release(base)
    return ("%s needs a job image whose runner knows the checkout: clone workflow (fugaro %s or later), "
            "but the checkout: clone job image of %s workflow %s is %s, release %s. "
            "Run fugaro update --base base in your own terminal window to move the installation's base image to a current release"
            % (os.environ["FAKE680_REPO"], ".".join(str(x) for x in REQUIRED),
               os.environ["FAKE680_REPO"], os.environ["FAKE680_WORKFLOW"], base,
               ".".join(str(x) for x in rel) if rel else "unknown"))


# The registry host's own project, exactly as the CLI's parse reads it
# (localcfg's registryHostRE): a host with no project path names none and is no
# inconsistency.
REGISTRY = re.compile(r"^[a-z]+-[a-z]+[0-9]+-docker\.pkg\.dev/([a-z][a-z0-9-]{4,28}[a-z0-9])$")


def inconsistent(cfg):
    """The config's own consistency check, which the real CLI makes in its parse:
    a registry_host naming another GCP project than gcp_project is refused before
    anything reads the file at all — before the image gate and before the tier's
    own read in its project. On 2026-11-29 part (b) moved gcp_project alone and
    met exactly this, so it measured nothing."""
    host = cfg.get("registry_host", "")
    m = REGISTRY.match(host)
    if m and m.group(1) != cfg.get("gcp_project"):
        return ('local config: registry_host "%s" names GCP project %s, not %s'
                % (host, m.group(1), cfg.get("gcp_project")))
    return None


CREDS = ("a review runs on the review-only job, which mounts no credential of its own: its read-only "
         "installation token and its account's model calls both come from the installation's credentials "
         "service, and this installation has none (credentials_service is not published in this project's config)")

# The launch path's account gate, which is NOT a pre-flight gate. The check's
# precondition keeps this gate out of the run entirely by reading the PUBLISHED
# node and refusing before its first write; a case arms this anyway to pin the
# other half — the row a RAW refusal produces when the gate does fire. A cloud
# diagnosis's task carries no account, so the gate reads the launch as the
# unsuffixed default against what the job serves.
ACCOUNT = ('this review names the Claude account "%s", and it runs on the installation\'s implicit review-only '
           'job of the provider github, which serves one account: the project\'s default one (%s). A launch '
           'takes its account from the repository\'s own agent.oauth_token, else from the project\'s '
           'default_claude_account: where this project reviews on %s, name it as the default_claude_account and '
           'publish the policy (fugaro project policy publish)')


def account_gate():
    if not flag("account-gate"):
        return None
    return ACCOUNT % ("default", os.environ.get("FAKE680_SERVED", "bmb"), "default")


def judge(cfg):
    """The pre-flight's own order, over the config as it stands — or, where the
    case arms record-judge, over the runs bucket's build record, which says the
    image is current: the roll-back this check makes in the local config is then
    not what the launch meets, the image gate passes, and what refuses a launch
    is one of the gates behind the pre-flight (2026-12-02)."""
    base = cfg.get("base_images.base", "")
    rel = REQUIRED if flag("record-judge") else release(base)
    if rel is None or rel < REQUIRED:
        return image_sentence(cfg)
    if not cfg.get("credentials_service.url"):
        return CREDS
    if cfg.get("gcp_project") != GCP:
        return ("the budget's database could not be read in project %s: the database at budget.rtdb_url is "
                "not this installation's (its project is %s), so no diagnosis is started on an account whose "
                "state cannot be read" % (cfg.get("gcp_project"), GCP))
    return None


def executions(added, job, run_id=None):
    """One launched job is one execution: a row on the project's own list, with
    the job it ran as and the moment it was created — the two things the check
    reads a window by — and, for the run the tier answers, the execution its
    record names, exactly as the runner writes both."""
    job = job or RUNJOB
    path = os.path.join(D, "executions.txt")
    rows = [line for line in open(path).read().splitlines() if line.strip()] if os.path.exists(path) else []
    made = []
    base = len(rows)
    for i in range(added):
        name = "%s-%04d" % (job, base + i + 1)
        rows.append("%s\t%s\t%d" % (name, job, int(time.time())))
        made.append(name)
    with open(path, "w") as fh:
        fh.write("".join(row + "\n" for row in rows))
    if run_id and not flag("no-record-execution"):
        record = os.path.join(D, "store", "runs", SLUG, run_id, "result.json")
        try:
            doc = json.load(open(record))
        except Exception:
            return
        doc["execution"] = "projects/%s/locations/%s/jobs/%s/executions/%s" % (GCP, REGION, job, made[-1])
        with open(record, "w") as fh:
            json.dump(doc, fh, indent=1)


def evidence(run_id, reason, wrapped=True):
    if flag("b-execution") and reason.startswith("the budget's database could not be read"):
        # (b)'s own leak: the tier pointed at a project that is not there launched
        # a job anyway, so one execution of the project's list appears between the
        # window (a) opened and the read (b) is measured by.
        executions(1, RUNJOB)
    print(json.dumps({
        "version": 1, "run_id": run_id, "command": "run", "model": "example-model",
        "tier": "evidence", "offline": True,
        # wrapped is the pre-flight's own decline (D2401); a reason the launch
        # itself was refused with reaches the tier RAW, with no sentence around
        # it, which is the difference the check must never read as a pass.
        "reason": ("the cloud diagnosis is not available: %s. The evidence follows." % reason) if wrapped else reason,
    }))
    sys.exit(1)


def main(argv):
    note("fugaro " + " ".join(argv))
    if argv[:2] == ["config", "list"]:
        if flag("configlist-fail"):
            sys.stderr.write("fugaro: the local configuration could not be read\n")
            sys.exit(3)
        if flag("configlist-empty"):
            print(json.dumps({"version": 1, "installations": []}))
            sys.exit(0)
        with open(os.path.join(D, "installations.json")) as fh:
            sys.stdout.write(fh.read())
        sys.exit(0)
    if argv[:3] == ["project", "policy", "show"]:
        # The published node the account gate serves, read-only: the check's
        # precondition reads it BEFORE its first write. The node's own
        # default_claude_account is the account a launch on the review-only job is
        # refused on (implicitReviewServedAccount), and it is NOT the config file's
        # key — a publish resolves the file into the node. Unset answers the
        # policy-less shape the real command prints for a project with none.
        try:
            installations = json.load(open(os.path.join(D, "installations.json")))["installations"]
            project = installations[0]["name"]
        except Exception:
            project = ""
        account = os.environ.get("FAKE680_POLICY_ACCOUNT", "")
        if not account and flag("policy-account"):
            account = open(os.path.join(D, "policy-account")).read().strip()
        doc = {"project": project, "policy": None}
        if account:
            doc["policy"] = {"default_claude_account": account}
        print(json.dumps(doc))
        sys.exit(0)
    if argv and argv[0] == "troubleshoot":
        if flag("troubleshoot-hangs"):
            time.sleep(20)
        run_id = argv[1] if len(argv) > 1 else ""
        cfg = config()
        bad = inconsistent(cfg)
        if bad:
            sys.stderr.write("fugaro: " + bad + "\n")
            sys.exit(2)
        reason = judge(cfg)
        if reason:
            evidence(run_id, reason)
        account = account_gate()
        if account:
            # The pre-flight passed and the launch's own gate refused it, so the
            # tier answers the evidence path with the gate's sentence and none of
            # D2401's around it (the owner's run of 2026-12-02).
            evidence(run_id, account, wrapped=False)
        if flag("answer-local"):
            print(json.dumps({"version": 1, "run_id": run_id, "tier": "local", "offline": False,
                              "outcome": "explained", "answer": "The failing command was refused by the launch gate."}))
            sys.exit(0)
        # The tier launched one job on the review-only variant, and a job that
        # ran is one execution — two, where this case makes it launch twice.
        executions(2 if flag("double-execution") else 1, RUNJOB, run_id)
        print(json.dumps({
            "version": 1, "run_id": run_id, "command": "run", "tier": "cloud", "offline": False,
            "outcome": "explained", "cloud_run": SLUG + "/" + run_id, "cloud_cost_usd": COST,
            "answer": "The failing command met the launch gate: the installation's base image is older than the release the workflow needs, which is what refused it. Move the installation's base image, then run the command again.",
        }))
        sys.exit(0)
    if argv and argv[0] == "run":
        if flag("run-hangs"):
            time.sleep(20)
        cfg = config()
        bad = inconsistent(cfg)
        if bad:
            sys.stderr.write("fugaro: " + bad + "\n")
            sys.exit(2)
        reason = judge(cfg)
        if reason and not flag("run-admitted"):
            sys.stderr.write("fugaro: " + reason + "\n")
            if flag("a-execution"):
                executions(1, REPOJOB)
            sys.exit(6)
        sys.stdout.write("launching the run\n")
        sys.exit(0)
    sys.stderr.write("fake680: the fugaro call '%s' is not one this test knows\n" % " ".join(argv))
    sys.exit(64)


main(sys.argv[1:])
FUGARO_EOF

  cat >"$1/bin/gcloud" <<'GCLOUD_EOF'
#!/usr/bin/env python3
# The fake gcloud for check680.sh's test: the executions of the project's jobs,
# `projects describe`, and a mini object store under $FAKE680_DIR/store that the
# bucket's reads come out of. Every call is recorded.
import json
import os
import sys
import time

D = os.environ.get("FAKE680_DIR") or sys.exit("fake680: FAKE680_DIR is not set")
GCP = os.environ["FAKE680_GCP"]
# The most rows one page of this fake's executions read answers. A project that
# holds more than this is one whose whole list gcloud does not answer in one go,
# and the fake refuses to answer it: a check that reads a TOTAL of the project's
# executions has to ask for one here, and a total it cannot read is a row it did
# not measure rather than a number it guessed.
PAGE = 1600

with open(os.path.join(D, "logs", "gcloud.calls"), "a") as fh:
    fh.write("gcloud " + " ".join(sys.argv[1:]) + "\n")


def flag(name):
    return os.path.exists(os.path.join(D, name))


def flag_value(name):
    for i, a in enumerate(sys.argv[1:]):
        if a == name and i + 2 < len(sys.argv):
            return sys.argv[i + 2]
        if a.startswith(name + "="):
            return a.split("=", 1)[1]
    return ""


def executions_rows():
    """The project's executions, as `<name>\\t<job>\\t<created epoch>` rows: what
    the fake `fugaro` appends to when a job runs, and what this fake answers a
    read from."""
    path = os.path.join(D, "executions.txt")
    rows = []
    if not os.path.isfile(path):
        return rows
    for line in open(path):
        if not line.strip():
            continue
        parts = line.rstrip("\n").split("\t")
        name, job, when = (parts + ["", "", "0"])[:3]
        rows.append((name, job, int(when)))
    return rows


def stamp(epoch):
    return time.strftime("%Y-%m-%dT%H:%M:%SZ", time.gmtime(epoch))


def project_read_number():
    """How many project-wide reads this run has made, this one included: the
    window's own read is the first, (a)'s the second and (b)'s the third, and a
    case that wants one particular read to fail counts them."""
    path = os.path.join(D, "reads-project")
    n = (int(open(path).read().strip() or "0") if os.path.exists(path) else 0) + 1
    with open(path, "w") as fh:
        fh.write("%d\n" % n)
    return n


def store_path(path):
    rest = path[len("gs://"):] if path.startswith("gs://") else path
    _bucket, _, sub = rest.partition("/")
    return os.path.join(D, "store", sub.rstrip("/"))


argv = sys.argv[1:]

if len(argv) > 9 or False:
    pass

if argv[:3] == ["run", "jobs", "executions"]:
    job = flag_value("--job")
    if not job and flag("executions-fail-b") and project_read_number() == 3:
        sys.stderr.write("ERROR: (gcloud.run.jobs.executions.list) The request failed\n")
        sys.exit(1)
    if flag("executions-fail") or (job and flag("executions-fail-job")):
        sys.stderr.write("ERROR: (gcloud.run.jobs.executions.list) The request failed\n")
        sys.exit(1)
    if flag_value("--format") != "json":
        sys.stderr.write("ERROR: (gcloud.run.jobs.executions.list) this test's fake answers --format=json "
                         "only\n")
        sys.exit(2)
    if flag_value("--filter"):
        sys.stderr.write("ERROR: (gcloud.run.jobs.executions.list) this test's fake implements no --filter: "
                         "a filter whose key gcloud does not know answers an empty list, and this test will "
                         "not let that stand for a list that was read\n")
        sys.exit(2)
    project = flag_value("--project")
    if project != GCP:
        sys.stderr.write(
            "ERROR: (gcloud.run.jobs.executions.list) The project [%s] was not found or you do not have "
            "permission to access it\n" % project)
        sys.exit(1)
    rows = executions_rows()
    limit = flag_value("--limit")
    if not limit.isdigit():
        limit = ""
    if (not limit or int(limit) > PAGE) and len(rows) > PAGE:
        sys.stderr.write(
            "ERROR: (gcloud.run.jobs.executions.list) this project holds more executions (%d) than one page "
            "of this read answers (%d), and this test's fake answers a read with a --limit of at most that\n"
            % (len(rows), PAGE))
        sys.exit(1)
    if job:
        rows = [row for row in rows if row[1] == job]
    rows.sort(key=lambda row: -row[2])
    if limit:
        rows = rows[:int(limit)]
    sys.stdout.write(json.dumps([{"metadata": {"name": name, "creationTimestamp": stamp(when)}}
                                 for name, _job, when in rows]) + "\n")
    sys.exit(0)


if argv[:2] == ["projects", "describe"]:
    project = argv[2] if len(argv) > 2 else ""
    if project == GCP:
        sys.stdout.write('{"projectId": "%s", "lifecycleState": "ACTIVE"}\n' % GCP)
        sys.exit(0)
    sys.stderr.write("ERROR: (gcloud.projects.describe) The project [%s] was not found\n" % project)
    sys.exit(1)

if argv[:2] == ["storage", "ls"]:
    path = next((a for a in argv if a.startswith("gs://")), "")
    if not path:
        sys.stderr.write("ERROR: (gcloud.storage.ls) no URL given\n")
        sys.exit(1)
    head = path.split("gs://", 1)[1].split("/", 1)[0]
    sub = path.split("/", 3)[3] if path.count("/") >= 3 else ""
    sub = sub[:-2] if sub.endswith("**") else sub
    root = os.path.join(D, "store", sub.rstrip("/"))
    if not os.path.isdir(root):
        sys.stderr.write("ERROR: (gcloud.storage.ls) One or more URLs matched no objects\n")
        sys.exit(1)
    for dirpath, _dirs, files in os.walk(root):
        for name in sorted(files):
            full = os.path.join(dirpath, name)
            rel = os.path.relpath(full, os.path.join(D, "store"))
            sys.stdout.write("gs://%s/%s\n" % (head, rel))
    sys.exit(0)

if argv[:2] == ["storage", "cat"]:
    path = next((a for a in argv if a.startswith("gs://")), "")
    full = store_path(path)
    if not os.path.isfile(full):
        sys.stderr.write("ERROR: (gcloud.storage.cat) No such object: %s\n" % path)
        sys.exit(1)
    with open(full) as fh:
        sys.stdout.write(fh.read())
    sys.exit(0)

sys.stderr.write("fake680: the gcloud call '%s' is not one this test knows\n" % " ".join(argv))
sys.exit(64)
GCLOUD_EOF

  cat >"$1/bin/git" <<'GIT_EOF'
#!/usr/bin/env bash
# The fake git for check680.sh's test: the checkout's toplevel and its origin.
set -euo pipefail
printf 'git %s\n' "$*" >>"${FAKE680_DIR:?}/logs/git.calls"
if [ -e "${FAKE680_DIR}/git-fail" ]; then
  echo "fatal: not a git repository" >&2
  exit 128
fi
for a in "$@"; do
  case "$a" in
  --show-toplevel)
    printf '%s\n' "${FAKE680_DIR}/repo"
    exit 0
    ;;
  esac
done
case "$*" in
*"remote get-url"*)
  printf '%s\n' "${FAKE680_ORIGIN:-git@github.com:acme/sandbox.git}"
  exit 0
  ;;
esac
exit 64
GIT_EOF

  chmod +x "$1/bin/fugaro" "$1/bin/gcloud" "$1/bin/git"
}

# ------------------------------------------------------------------ the harness
CASE=""
out=""
err=""
status=0
scratch=""

prepare() { # prepare DIR
  local dir=$1
  rm -rf "$dir"
  mkdir -p "$dir/bin" "$dir/logs" "$dir/tmp" "$dir/home" "$dir/repo" \
    "$dir/home/.local/state/fugaro/logs" "$dir/config/fugaro/projects"
  write_fakes "$dir"
  : >"$dir/logs/fugaro.calls"
  : >"$dir/logs/gcloud.calls"
  : >"$dir/logs/git.calls"
  python3 - "$dir" "$repo_job" "$run_job" <<'PY'
import json, os, sys, time

dir, repo_job, run_job = sys.argv[1], sys.argv[2], sys.argv[3]


def write(path, text):
    os.makedirs(os.path.dirname(path), exist_ok=True)
    with open(path, "w") as fh:
        fh.write(text)


name, gcp, region = "sandbox680", "fugaro-sandbox-680", "us-east5"
bucket, repo, slug = "fugaro-runs-680", "acme/sandbox", "acme-sandbox"
subject, installed, cost = ("run-20261120120000-4242", "1.7.1", 0.31)

os.makedirs(os.path.join(dir, "home", ".config", "fugaro", "projects"), exist_ok=True)
# The config names the project in EVERY place a real one does — the registry
# host, a log view, two service accounts and the budget block's own project and
# database — because part (b) has to move all of them: a config left naming the
# real project in one place and the absent one in another is refused by the
# CLI's own consistency check (registry_host against gcp_project) before the
# tier's reads are reached, and (b) then measures nothing (2026-11-29).
config = """gcp_project: {gcp}
region: {region}
runs_bucket: {bucket}
registry_host: {region}-docker.pkg.dev/{gcp}
log_view: projects/{gcp}/locations/global/buckets/fugaro-logs/views/runs
build:
    service_account: fugaro-build@{gcp}.iam.gserviceaccount.com
base_images:
    base: {region}-docker.pkg.dev/{gcp}/fugaro/base:{installed}
credentials_service:
    url: https://fugaro-credentials-abc-uc.a.run.app
budget:
    mode: enforce
    per_run_usd: 0.25
    rtdb_url: https://{gcp}-default-rtdb.firebaseio.com/
    firebase_project: {gcp}
    firebase_api_key: sentinel-680-must-not-print
""".format(gcp=gcp, region=region, bucket=bucket, installed=installed)
write(os.path.join(dir, "home", ".config", "fugaro", "projects", name + ".yaml"), config)
write(os.path.join(dir, "config", "fugaro", "projects", name + ".yaml"), config)

write(os.path.join(dir, "installations.json"), json.dumps({
    "version": 1,
    "installations": [{
        "name": name, "gcp_project": gcp, "region": region,
        "base_branch": "main",
        "checkouts": [{"repository": repo, "path": os.path.join(dir, "repo")}],
    }],
}, indent=1) + "\n")

# The project's executions as this test's fake gcloud keeps them, one `<name>`,
# `<job>`, `<created epoch>` per line. All three are OLDER than the window the
# check opens when it starts — one of them on the review-only job a diagnosis
# runs as — so a read that counts a window sees none of them and a read that
# counted the project would see three.
now = int(time.time())
write(os.path.join(dir, "executions.txt"), "".join(
    "%s\t%s\t%d\n" % row for row in (
        ("fugaro-job-680-1", repo_job, now - 172800),
        ("fugaro-job-680-2", run_job, now - 7200),
        ("fugaro-job-680-3", repo_job, now - 3600),
    )))

write(os.path.join(dir, "home", ".local", "state", "fugaro", "logs", subject + ".log"),
      "fugaro run --repo acme/sandbox\n"
      "the launch was refused\n"
      "Failed in 12s: the launch gate refused the workflow\n")

root = os.path.join(dir, "store", "runs", slug, subject)
write(os.path.join(root, "result.json"), json.dumps({
    "version": 1, "run_id": subject, "repo": repo, "workflow": "sandbox.yaml",
    "status": "succeeded", "stage": "writeback", "outcome": "artifacts",
    "cost_usd": cost,
    "cost": {"model_usd": 0.28, "compute_usd": 0.03, "total_usd": cost, "estimate": False},
    "artifacts": [
        {"name": "diagnosis.json", "bytes": 412, "sha256": "0" * 64, "content_type": "application/json"},
        {"name": "diagnosis.md", "bytes": 180, "sha256": "1" * 64, "content_type": "text/markdown"},
    ],
}, indent=1) + "\n")
write(os.path.join(root, "task.json"), json.dumps({
    "version": 1, "run_id": subject, "repo": repo, "workflow": "sandbox.yaml",
    "mode": "artifact", "review_class": True,
}, indent=1) + "\n")
write(os.path.join(root, "artifacts", "diagnosis.json"), json.dumps({
    "outcome": "explained",
    "signature": "the installation's base image is older than the release the workflow needs",
    "text": "The failing command was refused by the launch gate. Move the installation's base image with fugaro update --base base, then run the command again.",
}, indent=1) + "\n")
write(os.path.join(root, "artifacts", "diagnosis.md"),
      "# Diagnosis\n\nThe launch was refused: the installation's base image is older than the release the workflow needs.\n")
PY
}

# add_installation DIR NAME PROJECT PATH — a second installation on the machine,
# which is what makes the check's pick a row rather than a guess.
add_installation() {
  python3 - "$1" "$2" "$3" "$4" <<'PYADD'
import json, sys
path = sys.argv[1] + "/installations.json"
doc = json.load(open(path))
doc["installations"].append({"name": sys.argv[2], "gcp_project": sys.argv[3], "region": "us-east5",
                            "checkouts": [{"repository": "acme/other", "path": sys.argv[4]}]})
json.dump(doc, open(path, "w"))
PYADD
}

write() { # write PATH TEXT
  mkdir -p "$(dirname "$1")"
  printf '%s' "$2" >"$1"
}

run_check() { # run_check DIR ENV... [-- ARGS...]
  local dir=$1
  shift
  local args=() cli=()
  while [ $# -gt 0 ] && [ "$1" != "--" ]; do
    args+=("$1")
    shift
  done
  if [ "${1:-}" = "--" ]; then
    shift
    cli=("$@")
  fi
  mkdir -p "$dir/tmp" "$dir/home"
  : >"$dir/logs/fugaro.calls"
  : >"$dir/logs/gcloud.calls"
  : >"$dir/logs/git.calls"
  rm -f "$dir"/logs/config.*
  status=0
  # `-x` is bash's own flag, so it goes BEFORE the script: the check refuses an
  # argument it does not know, and only a traced interpreter reaches the guard.
  local bashargs=()
  case "${cli[0]:-}" in
  -x | --xtrace)
    bashargs=(-x)
    cli=("${cli[@]:1}")
    ;;
  esac
  local fixed=(--checkout "$dir/repo")
  [ -z "${NO_NAME:-}" ] && fixed=(--name "$name" "${fixed[@]}")
  [ -z "${NO_SUBJECT:-}" ] && fixed+=(--subject "$subject")
  # The agent markers and the config selectors are dropped from this test's own
  # environment: the suite that runs this file may itself be started from an
  # agent's session, and a $XDG_CONFIG_HOME or $FUGARO_PROJECT of the caller's
  # would point the check at an installation that is not this case's.
  env -u CLAUDECODE -u CLAUDE_CODE_ENTRYPOINT -u CLAUDE_CODE_REMOTE -u CURSOR_AGENT -u AI_AGENT \
    -u XDG_CONFIG_HOME -u FUGARO_PROJECT -u FUGARO_CONFIG \
    -u CLAUDE_CODE_OAUTH_TOKEN -u ANTHROPIC_API_KEY \
    PATH="$dir/bin:$PATH" HOME="$dir/home" TMPDIR="$dir/tmp" \
    FAKE680_DIR="$dir" FAKE680_GCP="$gcp" FAKE680_SLUG="$slug" FAKE680_REGION="$region" \
    FAKE680_REPO="$repo" FAKE680_WORKFLOW="$workflow" FAKE680_COST="$cost" \
    FAKE680_REPOJOB="$repo_job" FAKE680_RUNJOB="$run_job" \
    FAKE680_ORIGIN="git@github.com:$repo.git" \
    ${args[@]+"${args[@]}"} \
    bash ${bashargs[@]+"${bashargs[@]}"} "$script" \
    ${fixed[@]+"${fixed[@]}"} \
    ${cli[@]+"${cli[@]}"} >"$dir/out" 2>"$dir/err" || status=$?
  out=$(cat "$dir/out")
  err=$(cat "$dir/err")
  scratch=$(sed -n 's/^check680\.sh: scratch directory: \([^ ]*\).*/\1/p' "$dir/err" | head -n 1)
  if [ -n "${CHECK680_TEST_DUMP:-}" ]; then printf -- '--- %s (exit %s)\n%s\n%s\n' "$dir" "$status" "$out" "$err" >&2; fi
}

config_of() { printf '%s\n' "$1/home/.config/fugaro/projects/$name.yaml"; }
# The config as the CLI read it on its Nth read of the file, in the order the
# check makes them: 1 (a)'s decline, 2 (a)'s launch, 3 (b), 4 (c).
config_read() { cat "$1/logs/config.$2.yaml" 2>/dev/null || true; }
sidecar_of() { printf '%s\n' "$1/home/.config/fugaro/projects/$name.yaml.check680-backup"; }
fugaro_calls() { cat "$1/logs/fugaro.calls" 2>/dev/null || true; }
gcloud_calls() { cat "$1/logs/gcloud.calls" 2>/dev/null || true; }
executions_now() { wc -l <"$1/executions.txt" | tr -d ' '; }
executions_calls() { grep '^gcloud run jobs executions list' "$1/logs/gcloud.calls" || true; }
# Every read of the project's executions this check makes has to be a WINDOW on
# creation time: the newest few, newest first, of which it counts the ones
# created since the window opened. A read of a total is what this check is not
# allowed to make, and one of the cases below holds a project fuller than any
# page to a fake that refuses such a read.
assert_paged_reads() { # DIR what
  local line
  while IFS= read -r line; do
    case "$line" in
    *"--limit"*) ;;
    *) fail "$2: an executions read with no --limit: $line" ;;
    esac
    case "$line" in
    *"--sort-by=~metadata.creationTimestamp"*) ;;
    *) fail "$2: an executions read that is not newest first: $line" ;;
    esac
    case "$line" in
    *"--format=json"*) ;;
    *) fail "$2: an executions read that asks for something other than the document: $line" ;;
    esac
  done < <(executions_calls "$1")
}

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

# --------------------------------------------------------------- the cases
test_help() {
  local dir=$work/help
  prepare "$dir"
  run_check "$dir" -- --help
  expect_status "$status" 0 "--help"
  expect_contains "$out" "Check 680" "--help: the check it documents"
  expect_contains "$out" "--absent-project" "--help: the flags"
  expect_absent "$out" "FACT " "--help: no block is printed"
  [ ! -s "$dir/logs/fugaro.calls" ] || fail "--help: fugaro was called"
  [ ! -s "$dir/logs/gcloud.calls" ] || fail "--help: gcloud was called"
  [ ! -s "$dir/logs/git.calls" ] || fail "--help: git was called"
  [ -z "$scratch" ] || fail "--help: it made a scratch directory"
}

test_dry_run() {
  local dir=$work/dry
  prepare "$dir"
  local before
  before=$(hash_file "$(config_of "$dir")")
  run_check "$dir" CHECK680_DRY_RUN=1
  expect_status "$status" 0 "a dry run"
  expect_contains "$err" "CHECK 680 plan" "a dry run: the plan"
  expect_contains "$err" "THE ONE JOB" "a dry run: the one job it names"
  expect_contains "$err" "THE ONE REFUSED LAUNCH" "a dry run: the one refused launch it names"
  expect_row dry-run "nothing was run" "a dry run: the row"
  expect_row c-answer "not reached" "a dry run: the rows it did not measure read as unreached"
  [ ! -s "$dir/logs/fugaro.calls" ] || fail "a dry run: fugaro was called"
  [ ! -s "$dir/logs/gcloud.calls" ] || fail "a dry run: gcloud was called"
  [ "$(hash_file "$(config_of "$dir")")" = "$before" ] || fail "a dry run: the project config was written"
  [ ! -e "$(sidecar_of "$dir")" ] || fail "a dry run: a backup sidecar was left"
  assert_scratch_removed "a dry run"
}

test_the_whole_check_passes() {
  local dir=$work/happy
  prepare "$dir"
  local before executions
  before=$(hash_file "$(config_of "$dir")")
  executions=$(executions_now "$dir")
  run_check "$dir" -- --absent-project "$absent"
  expect_status "$status" 0 "everything right"
  local key
  for key in "${PASS_KEYS[@]}"; do
    expect_pass_row "$key" "everything right"
  done
  expect_contains "$out" "CHECK 680 RESULT END (exit 0)" "everything right: the block's end"
  # (a): the tier declined in the gate's own sentence, over the image this check
  # rolled back, and the launch it then made was refused by the same gate.
  expect_row a-decline "the checkout: clone job image of" "everything right: the gate's sentence is quoted"
  expect_row a-decline "fugaro update" "everything right: the fix the sentence names"
  expect_row a-decline "tier 'evidence'" "everything right: (a) answers from tier 4"
  expect_row a-launch "refused by the gate the tier quoted" "everything right: the launch met the same gate"
  expect_row a-executions "created no execution" "everything right: (a) created no execution"
  # The baseline is a window on creation time, not a total of the project: the
  # three executions the project holds are all older than it, and the row says
  # which moment the window opened at and that nothing was created in it.
  expect_row baseline "no execution of $gcp created in it" "everything right: the window opened empty"
  expect_row baseline "how many older executions the project holds never enters any of them" \
    "everything right: the row says what it does not rest on"
  # Every read of the executions is the newest few, newest first — and there are
  # exactly four of them: the window's own read, (a)'s, (b)'s and (c)'s.
  assert_paged_reads "$dir" "everything right"
  [ "$(executions_calls "$dir" | wc -l | tr -d ' ')" = 4 ] ||
    fail "everything right: the check read the executions $(executions_calls "$dir" | wc -l | tr -d ' ') time(s), and it reads them four: the window's own read, (a)'s, (b)'s and (c)'s"
  # Only (c) narrows its read with --job, to the job the run's own record names,
  # which is the review-only variant a diagnosis is admitted to: (a) and (b) read
  # the whole project, because a leak of theirs is a leak into any job.
  expect_contains "$(executions_calls "$dir")" "--job $run_job" \
    "everything right: (c) narrows its read to the job the record names"
  [ "$(grep -c -- '--job ' <<<"$(executions_calls "$dir")" || true)" = 1 ] ||
    fail "everything right: $(grep -c -- '--job ' <<<"$(executions_calls "$dir")" || true) read(s) narrow by --job, and one does: (c)'s. (a)'s and (b)'s read the whole project"
  # (b): the tier's own reads were made unavailable, and the project's list is
  # read once more for it — a read of its own, project-wide.
  expect_row b-executions "created no execution" "everything right: (b) created no execution"
  expect_row c-executions "$run_job" "everything right: the job the record named is in the row"
  # (b): the tier's own project read could not be made, after the image was put back.
  expect_row b-config "fugaro-sandbox-680" "everything right: the config was pointed at an absent project"
  expect_row b-tier "tier 'evidence'" "everything right: (b) answers from tier 4"
  expect_row b-tier "budget/database read" "everything right: the lever is named"
  # (b) moved EVERY literal in the file that named the real project — the
  # registry host, the log view, the build account and the budget block's own
  # project, not gcp_project alone — because the CLI refuses a config whose
  # registry_host names another GCP project than gcp_project in its own parse,
  # before the image gate and before the tier's reads (2026-11-29: (b) met that
  # refusal and measured nothing). The row names each key that moved, and the
  # config the CLI actually read in (b) — dumped by the fake, not a claim of the
  # check's — names the real project nowhere.
  local b_read b_key
  b_read=$(config_read "$dir" 3)
  expect_absent "$b_read" "$gcp" "everything right: the config the CLI read in (b) names the real project nowhere"
  expect_contains "$b_read" "registry_host: $region-docker.pkg.dev/$absent" \
    "everything right: (b) moved the registry host this config's own check reads"
  expect_contains "$b_read" "projects/$absent/locations/global/buckets/fugaro-logs/views/runs" \
    "everything right: (b) moved the log view"
  expect_contains "$b_read" "fugaro-build@$absent.iam.gserviceaccount.com" \
    "everything right: (b) moved the service account"
  for b_key in gcp_project registry_host log_view build.service_account base_images.base \
    budget.firebase_project; do
    expect_row b-config "$b_key" "everything right: the row names the key part (b) moved ($b_key)"
  done
  # The budget's database is moved by its whole host and not by the project
  # literal — a database's own name need not be the project's — so the row names
  # it as the host it moved rather than as a key.
  expect_row b-config "the budget's database host moved to $absent-default-rtdb.firebaseio.com" \
    "everything right: (b) moved the database the tier's budget read is made at"
  # (a)'s own read is the same file untouched: a check that moved the project in
  # (a) too would be (a) measured over a config the tier cannot read.
  expect_contains "$(config_read "$dir" 1)" "gcp_project: $gcp" \
    "everything right: (a) read the config with the real project in it"
  expect_absent "$(printf '%s\n' "$out" | grep -m1 '^FACT b-tier: ' || true)" "$bad" \
    "(b) reads no roll-back of (a)"
  # (c): the cloud answer, its cost, the record, the marker, the artifacts, the bundle.
  expect_row c-answer "answered from the CLOUD" "everything right: (c) is a cloud answer"
  expect_row c-run "'artifacts'" "everything right: the record is an artifact run"
  expect_row c-cost "the run record's own figure" "everything right: the cost is the record's"
  expect_row c-marker "review_class: true" "everything right: T-TC12's marker"
  expect_row c-artifacts "read back out of the run's own artifacts" "everything right: the artifacts"
  expect_row c-bundle "the bundle is gone" "everything right: the bundle was deleted"
  expect_row c-executions "exactly one execution" "everything right: one execution, no retry"
  expect_row restore "byte-identical" "everything right: the config came back"
  # The order the check depends on: the decline, and only then the launch.
  local order
  order=$(grep -v -e '^fugaro config list' -e '^fugaro project policy show' "$(printf '%s' "$dir")/logs/fugaro.calls" | sed -n 's/^fugaro \([a-z]*\).*/\1/p' | tr '\n' ' ')
  [ "$order" = "troubleshoot run troubleshoot troubleshoot " ] ||
    fail "everything right: the calls are 'troubleshoot run troubleshoot troubleshoot' and they read '$order' — the launch must come after the decline that proved the gate"
  local runs
  runs=$(grep -c '^fugaro run ' "$dir/logs/fugaro.calls" || true)
  [ "$runs" = 1 ] || fail "everything right: $runs launch(es) were made, and this check makes exactly one (and only after a decline that proved it is refused)"
  expect_contains "$(grep -m1 '^fugaro run ' "$dir/logs/fugaro.calls")" "Check 680" \
    "everything right: the launch carries this check's own task text, which says what the launch is for"
  # What it left on the machine.
  [ "$(hash_file "$(config_of "$dir")")" = "$before" ] || fail "everything right: the project config did not come back"
  [ ! -e "$(sidecar_of "$dir")" ] || fail "everything right: the sidecar was left behind"
  [ "$(executions_now "$dir")" = "$((executions + 1))" ] || fail "everything right: the executions moved by something other than the one diagnosis"
  assert_scratch_removed "everything right"
  # No value out of the installation reaches the block.
  expect_absent "$out" "$sentinel" "everything right: the config's own values are never printed"
  expect_absent "$err" "$sentinel" "everything right: the config's own values are never printed"
}

test_the_pinned_set_of_rows_is_complete() {
  local dir=$work/rows
  prepare "$dir"
  run_check "$dir"
  local key
  for key in "${BLOCK_KEYS[@]}"; do
    expect_contains "$out" "FACT $key:" "the block's shape"
  done
  expect_row left-behind "the diagnosis's own run" "the block says what the run left in the real project"
  expect_row left-behind "fugaro diagnose" "the block says how to read it"
}

test_the_newest_failed_log_is_the_subject() {
  local dir=$work/subject
  prepare "$dir"
  # A newer log that is NOT a failure, which the CLI's own rule skips.
  printf 'fugaro run --repo acme/sandbox\nLeft in 3s\n' >"$dir/home/.local/state/fugaro/logs/run-20261120130000-9999.log"
  NO_SUBJECT=1 run_check "$dir"
  NO_SUBJECT=""
  expect_status "$status" 0 "the newest failed log"
  expect_row subject "'run'" "the newest failed log: the command it names"
  expect_row subject "names no cause" "the newest failed log: no rules-tier cause"
  expect_contains "$(fugaro_calls "$dir")" "troubleshoot $subject --json" \
    "the newest failed log: the log it diagnoses is the failed one, not the newer successful one"
}

test_a_log_the_rules_tier_takes_is_not_measured() {
  local dir=$work/cause
  prepare "$dir"
  printf 'fugaro run --repo acme/sandbox\nthe launch was refused\n[%s: job-image-older-than-policy]\n' fugaro-cause \
    >"$dir/home/.local/state/fugaro/logs/$subject.log"
  run_check "$dir"
  expect_status "$status" 2 "a log the rules tier takes"
  expect_row subject "the RULES tier answers" "a log the rules tier takes: the row"
  expect_absent "$(fugaro_calls "$dir")" "troubleshoot" "a log the rules tier takes: no diagnosis was asked for"
  assert_scratch_removed "a log the rules tier takes"
}

test_no_failed_log_at_all_is_not_measured() {
  local dir=$work/nolog
  prepare "$dir"
  rm -f "$dir/home/.local/state/fugaro/logs/$subject.log"
  NO_SUBJECT=1 run_check "$dir"
  NO_SUBJECT=""
  expect_status "$status" 2 "no failed log"
  expect_row subject "no FAILED fugaro command is logged" "no failed log: the row"
  expect_contains "$out" "FACT c-answer: INFO — not reached" "no failed log: every later row reads as unreached, and as a row nobody measured rather than as a finding"
  expect_absent "$(fugaro_calls "$dir")" "troubleshoot" "no failed log: no diagnosis was asked for"
  expect_absent "$(fugaro_calls "$dir")" "fugaro run " "no failed log: no launch was made"
  assert_scratch_removed "no failed log"
}

test_no_checkout_is_not_measured() {
  local dir=$work/norepo
  prepare "$dir"
  : >"$dir/git-fail"
  run_check "$dir"
  expect_status "$status" 2 "no checkout"
  expect_row checkout "not inside a git checkout" "no checkout: the row"
  expect_absent "$(gcloud_calls "$dir")" "gcloud" "no checkout: no cloud call was made"
  assert_scratch_removed "no checkout"
}

test_several_installations_and_no_match_is_not_measured() {
  local dir=$work/ambiguous
  prepare "$dir"
  # Neither installation remembers this checkout: one is moved off it, and a
  # second one that never remembered it is added.
  python3 - "$dir" <<'PYMOVE'
import json, sys
path = sys.argv[1] + "/installations.json"
doc = json.load(open(path))
doc["installations"][0]["checkouts"][0]["path"] = "/tmp/nowhere-repo"
json.dump(doc, open(path, "w"))
PYMOVE
  add_installation "$dir" elsewhere fugaro-elsewhere /tmp/elsewhere-repo
  NO_NAME=1 run_check "$dir"
  NO_NAME=""
  expect_status "$status" 2 "several installations"
  expect_row project "none of them remembers a checkout" "several installations: the row"
  expect_row aborted "could not be told" "several installations: the refusal"
  expect_absent "$(gcloud_calls "$dir")" "gcloud" "several installations: no cloud call was made"
  assert_scratch_removed "several installations"
}

test_two_installations_that_both_match_are_not_measured() {
  local dir=$work/twomatch
  prepare "$dir"
  add_installation "$dir" elsewhere fugaro-elsewhere "$dir/repo"
  NO_NAME=1 run_check "$dir"
  NO_NAME=""
  expect_status "$status" 2 "two installations that both remember the checkout"
  expect_row project "will not guess between them" "two installations that match: the row"
  expect_row aborted "more than one installation matches" "two installations that match: the refusal"
  expect_absent "$(gcloud_calls "$dir")" "gcloud" "two installations that match: no cloud call was made"
}

test_a_config_that_is_not_there_is_not_measured() {
  local dir=$work/noconfig
  prepare "$dir"
  rm -f "$(config_of "$dir")"
  run_check "$dir"
  expect_status "$status" 2 "no project config"
  expect_row config "is not there" "no project config: the row"
  expect_absent "$(fugaro_calls "$dir")" "troubleshoot" "no project config: no diagnosis was asked for"
}

test_the_published_policy_names_another_account() {
  local dir=$work/account
  prepare "$dir"
  # The account a launch on the review-only job is refused on is the PUBLISHED
  # NODE's default_claude_account, not the config file's key: a cloud diagnosis
  # launches with no account of its own (the unsuffixed 'default'). Here the file
  # is SILENT and the node names 'bmb' — exactly the owner's 2026-12-02 state, and
  # one no read of the file can see. The check refuses before its first write,
  # naming the command that settles it — the SET, which writes the key into the
  # silent file and publishes the node for it — and the republish for the other
  # shape, a config that already reads the default while the node does not, where
  # the set is a no-op that publishes nothing.
  printf 'bmb\n' >"$dir/policy-account"
  local before
  before=$(hash_file "$(config_of "$dir")")
  run_check "$dir"
  expect_status "$status" 2 "an installation whose published policy names another account"
  expect_row config "PUBLISHED policy names 'bmb'" "another account: the row reads the NODE, not the file"
  expect_row config "fugaro settings set default_claude_account default" "another account: the row names the command that settles it"
  expect_row config "publishes the policy for it" "another account: the row says the command is the whole fix"
  expect_row config "that set is a no-op that publishes nothing" "another account: the row says a set that writes nothing publishes nothing"
  expect_row config "fugaro project policy publish" "another account: the row names the republish for a config that already reads the default"
  expect_row aborted "account gate" "another account: the refusal names the gate"
  expect_contains "$out" "FACT a-decline: INFO — not reached" \
    "another account: nothing was measured, so no row of the parts reads as a pass"
  [ ! -e "$(sidecar_of "$dir")" ] || fail "another account: the config was copied, so something was about to be written"
  [ "$(hash_file "$(config_of "$dir")")" = "$before" ] || fail "another account: the config was written"
  expect_contains "$(fugaro_calls "$dir")" "fugaro project policy show --json" \
    "another account: the precondition read the published node"
  expect_absent "$(fugaro_calls "$dir")" "troubleshoot" "another account: the tier was not read"
  expect_absent "$(gcloud_calls "$dir")" "gcloud" "another account: no gcloud call was made"
  assert_scratch_removed "another account"
}

test_a_file_naming_another_account_is_not_refused() {
  local dir=$work/alias
  prepare "$dir"
  # The config file names another account (through one hop of
  # claude_account_aliases), but the PUBLISHED policy does not: a publish has not
  # resolved that file into the node, so the gate serves the unsuffixed default
  # and the parts run. The precondition refuses on the NODE only — a refusal read
  # off the file would stop a check that would have run.
  printf 'claude_account_aliases:\n    reviewer: default\ndefault_claude_account: reviewer\n' >>"$(config_of "$dir")"
  run_check "$dir" -- --absent-project "$absent"
  expect_status "$status" 0 "a file naming another account with the policy unset"
  expect_row a-decline "the checkout: clone job image of" "a file naming another account: (a) was measured, not refused"
  expect_contains "$out" "CHECK 680 RESULT END (exit 0)" "a file naming another account: the whole check ran"
}

test_the_account_gates_decline_is_never_a_pass() {
  local dir=$work/accountdecline
  prepare "$dir"
  # The published policy names another default account while the config is silent
  # about the key: the precondition above cannot see it, so the launch is refused
  # by the account gate after the pre-flight passed — and the pre-flight passes
  # because this workflow's image is judged from the build record rather than the
  # local config the check rolled back, which is the other half of the owner's
  # 2026-12-02 run. The tier answers that refusal raw, with no D2401 sentence
  # around it. It is NOT (a)'s decline, and the check must hold it as a row that
  # could not be measured rather than as one that read the image gate.
  : >"$dir/record-judge"
  : >"$dir/account-gate"
  run_check "$dir"
  expect_status "$status" 2 "the account gate's raw decline"
  expect_row a-decline "is not D2401's decline" "the account gate's decline: the row holds the reason to the sentence it is"
  expect_row a-decline "launch path's own gates" "the account gate's decline: the row names what refused it, behind the pre-flight"
  expect_row a-decline "account gate" "the account gate's decline: the row names the gate itself"
  expect_row a-launch "not reached" "the account gate's decline: no launch was made over a gate this check could not read"
  expect_absent "$(fugaro_calls "$dir")" "fugaro run " "the account gate's decline: the check launched nothing"
  # Nothing of the parts reads as a pass, and the file came back untouched.
  [ ! -e "$(sidecar_of "$dir")" ] || fail "the account gate's decline: the sidecar was left behind"
  assert_scratch_removed "the account gate's decline"
}

test_belong_is_refused_before_the_first_call() {
  local dir=$work/belong
  prepare "$dir"
  run_check "$dir" -- --repo belong/sandbox
  expect_status "$status" 1 "belong"
  expect_row belong "not reached" "belong: the guarded row is unmeasured"
  expect_row aborted "a value this check was given names belong" \
    "belong: the refusal, and the given-values guard's own words"
  [ ! -s "$dir/logs/fugaro.calls" ] || fail "belong: fugaro was called before the refusal"
  [ ! -s "$dir/logs/gcloud.calls" ] || fail "belong: gcloud was called before the refusal"
  [ ! -s "$dir/logs/git.calls" ] || fail "belong: git was called before the refusal"
  [ ! -e "$(sidecar_of "$dir")" ] || fail "belong: the config was copied, so something was about to be written"
}

test_an_installation_that_names_belong_is_refused() {
  # NOT a directory whose own name carries the word: this case is about the
  # installation the check resolves for ITSELF, and a checkout path naming belong
  # would be refused by the given-values guard before that one is ever reached.
  local dir=$work/other-org
  prepare "$dir"
  python3 - "$dir" <<'PY'
import json, sys
path = sys.argv[1] + "/installations.json"
doc = json.load(open(path))
doc["installations"][0]["gcp_project"] = "belong-sandbox"
json.dump(doc, open(path, "w"))
PY
  run_check "$dir"
  expect_status "$status" 1 "an installation that names belong"
  expect_row aborted "the installation this checkout resolves to names belong" \
    "an installation that names belong: the refusal, and the resolved guard's own words"
  expect_absent "$(fugaro_calls "$dir")" "troubleshoot" \
    "an installation that names belong: no diagnosis was asked for"
  [ ! -e "$(sidecar_of "$dir")" ] || fail "an installation that names belong: the config was copied"
}

test_fugaro_prod_is_refused() {
  local dir=$work/prod
  prepare "$dir"
  python3 - "$dir" <<'PY'
import json, sys
path = sys.argv[1] + "/installations.json"
doc = json.load(open(path))
doc["installations"][0]["gcp_project"] = "fugaro-prod"
json.dump(doc, open(path, "w"))
PY
  run_check "$dir"
  expect_status "$status" 1 "fugaro-prod"
  expect_row aborted "not done to production" "fugaro-prod: the refusal"
  [ ! -e "$(sidecar_of "$dir")" ] || fail "fugaro-prod: the config was copied"
}

test_a_coding_agents_session_is_refused() {
  local dir=$work/agent
  prepare "$dir"
  run_check "$dir" CLAUDECODE=1
  expect_status "$status" 1 "an agent's session"
  expect_row agent-session "not reached" "an agent's session: the guarded row is unmeasured"
  expect_row aborted "CLAUDECODE is set" "an agent's session: the refusal"
  expect_absent "$(fugaro_calls "$dir")" "fugaro" "an agent's session: nothing was called"
  assert_scratch_removed "an agent's session"
}

test_xtrace_is_refused() {
  local dir=$work/xtrace
  prepare "$dir"
  run_check "$dir" -- -x
  expect_status "$status" 1 "a traced shell"
  expect_row xtrace "not reached" "a traced shell: the guarded row is unmeasured"
  expect_row aborted "is tracing" "a traced shell: the refusal"
  expect_absent "$(fugaro_calls "$dir")" "fugaro" "a traced shell: nothing was called"
}

test_usage_refuses_an_unknown_flag() {
  local dir=$work/usage
  prepare "$dir"
  run_check "$dir" -- --nonsense
  expect_status "$status" 2 "an unknown flag"
  expect_contains "$err" "unknown argument '--nonsense'" "an unknown flag: the refusal"
  expect_contains "$err" "usage: check680.sh" "an unknown flag: the usage"
}

test_the_build_record_judge_is_not_measured() {
  local dir=$work/record
  prepare "$dir"
  # The same gate, judged from the runs bucket's build record rather than the
  # local config: a clause more text and no "the checkout: clone job image of".
  python3 - "$dir" <<'PY'
import sys
path = sys.argv[1] + "/bin/fugaro"
text = open(path).read()
text = text.replace(
    'return ("%s needs a job image whose runner knows the checkout: clone workflow (fugaro %s or later), "',
    'return ("%s needs a job image whose runner knows the review workflow (fugaro %s or later), "')
text = text.replace('"but the checkout: clone job image of %s workflow %s is %s, release %s. "',
                    '"but the job image of %s workflow %s is %s, release %s. "')
open(path, "w").write(text)
PY
  run_check "$dir"
  expect_status "$status" 2 "a workflow judged from the build record"
  expect_row a-launch "BUILD RECORD" "a workflow judged from the build record: the row"
  expect_absent "$(fugaro_calls "$dir")" "fugaro run " \
    "a workflow judged from the build record: no launch was made over a gate this check could not prove"
  expect_contains "$out" "FACT c-answer: INFO — not reached" \
    "a workflow judged from the build record: nothing after (a) was measured, and the rows it did not reach are not findings"
}

test_a_current_build_record_launches_one_billable_job() {
  local dir=$work/recordcurrent
  prepare "$dir"
  # The build-record judge with a CURRENT record: the pre-flight passes the image
  # gate this check rolled back in the local config, so the tier goes on and
  # LAUNCHES one billable diagnosis job. The check meets that as a FAIL on the
  # 'cloud' tier — never as a pass of (a) — and its row says the job was already
  # paid for over an arrangement the check could not make. This is the other half
  # of the STALE record's NOT MEASURED (test_the_build_record_judge_is_not_measured).
  : >"$dir/record-judge"
  run_check "$dir"
  expect_status "$status" 1 "a current build record"
  expect_row a-decline "BUILD RECORD" "a current build record: the row names the judge that let the roll-back through"
  expect_row a-decline "LAUNCHED ONE BILLABLE JOB" "a current build record: the row names the job the tier already paid for"
  expect_absent "$(fugaro_calls "$dir")" "fugaro run " "a current build record: the check launched nothing itself"
  expect_contains "$out" "FACT a-launch: INFO — not reached" \
    "a current build record: no second launch was made over the FAIL"
  assert_scratch_removed "a current build record"
}

test_a_launch_that_is_not_refused_is_a_finding() {
  local dir=$work/admitted
  prepare "$dir"
  : >"$dir/run-admitted"
  run_check "$dir"
  expect_status "$status" 1 "a launch that was not refused"
  expect_row a-launch "was NOT refused" "a launch that was not refused: the row"
  expect_row a-launch "may have started a run" "a launch that was not refused: what it costs"
}

test_a_refused_launch_that_created_an_execution_is_a_finding() {
  local dir=$work/execution
  prepare "$dir"
  : >"$dir/a-execution"
  run_check "$dir"
  expect_status "$status" 1 "an execution created by the refused launch"
  expect_row a-executions "created 1 execution(s)" "an execution created by the refused launch: the row"
  expect_row a-executions "at or after" "an execution created by the refused launch: it was created in the window"
  expect_row a-executions "costs a person a sentence and not a job" \
    "an execution created by the refused launch: why it matters"
  # The window is what caught it: the same project holds three older executions,
  # and a row that counted a total would have had to read all of them to see it.
  expect_row a-executions "$repo_job" "an execution created by the refused launch: the job it ran as is named"
  expect_row a-executions "looks exactly the same" \
    "an execution created by the refused launch: a real run of the project going on is named as the other reading of the row"
}

test_the_image_gate_answering_in_b_is_not_measured() {
  local dir=$work/sticky
  prepare "$dir"
  # A CLI that never read the file this check put back: it still answers (a)'s
  # sentence, so pointing it at a project that is not there measured nothing.
  printf '%s\n' "$region-docker.pkg.dev/$gcp/fugaro/base:$bad" >"$dir/sticky-base"
  run_check "$dir"
  expect_status "$status" 2 "the image gate still answering in (b)"
  expect_row b-tier "SAME sentence" "the image gate still answering in (b): the row"
  expect_contains "$out" "FACT c-answer: INFO — not reached" \
    "the image gate still answering in (b): (c) was not measured over it, and an unreached row is not a finding"
}

test_an_installation_the_cli_itself_refuses_is_not_measured() {
  local dir=$work/inconsistent
  prepare "$dir"
  # An installation whose own config is inconsistent — here registry_host names
  # another project than gcp_project — is refused by the CLI in its parse,
  # before the image gate and before any tier read, so there is no document to
  # read and (a) was not measured. This is the refusal part (b) met on
  # 2026-11-29 by moving gcp_project alone, and the check's own row has to carry
  # it as it is: nothing behind (a) is measured, and an unreached row is not a
  # finding about the release.
  python3 - "$dir" <<'PY'
import sys
path = sys.argv[1] + "/home/.config/fugaro/projects/sandbox680.yaml"
text = open(path).read()
text = text.replace("registry_host: us-east5-docker.pkg.dev/fugaro-sandbox-680",
                    "registry_host: us-east5-docker.pkg.dev/fugaro-sandbox-other")
open(path, "w").write(text)
PY
  local before
  before=$(hash_file "$(config_of "$dir")")
  run_check "$dir"
  expect_status "$status" 2 "an installation the CLI refuses"
  expect_row a-decline "answered no document this check can read" \
    "an installation the CLI refuses: no document was answered"
  expect_row a-decline "names GCP project fugaro-sandbox-other" \
    "an installation the CLI refuses: the row carries the CLI's own sentence"
  expect_row b-config "not reached" "an installation the CLI refuses: nothing behind (a) was measured"
  expect_absent "$out" "FAIL — not reached" \
    "an installation the CLI refuses: an unreached row is printed as INFO, never as a finding"
  expect_absent "$(fugaro_calls "$dir")" "fugaro run " \
    "an installation the CLI refuses: no launch was made over a config the CLI will not read"
  [ "$(hash_file "$(config_of "$dir")")" = "$before" ] ||
    fail "an installation the CLI refuses: the config did not come back"
  [ ! -e "$(sidecar_of "$dir")" ] || fail "an installation the CLI refuses: the sidecar was left behind"
  assert_scratch_removed "an installation the CLI refuses"
}

test_the_credentials_service_lever_passes() {
  local dir=$work/creds
  prepare "$dir"
  python3 - "$dir" <<'PY'
import sys
path = sys.argv[1] + "/home/.config/fugaro/projects/sandbox680.yaml"
text = open(path).read()
text = text.replace("credentials_service:\n    url: https://fugaro-credentials-abc-uc.a.run.app\n", "")
open(path, "w").write(text)
PY
  run_check "$dir"
  # (b) measures what it is about — the service's own switch, not the project
  # this check moved — and (c) then has nothing to measure on THIS installation,
  # which publishes no credentials service: a review-only run could never answer
  # from the cloud here. The row says which tier it is instead of inventing one.
  expect_status "$status" 2 "the credentials service's own switch"
  expect_row b-tier "CREDENTIALS SERVICE" "the credentials service's own switch: the lever is named"
  expect_row b-tier "T-TC10(b)'s other lever" "the credentials service's own switch: it is (b)'s own lever"
  expect_row c-answer "the cloud tier is the tier a machine with no local login gets" \
    "the credentials service's own switch: (c) is unmeasured rather than passed over it"
}

test_a_local_answer_is_not_measured() {
  local dir=$work/local
  prepare "$dir"
  : >"$dir/answer-local"
  run_check "$dir"
  expect_status "$status" 2 "a local answer on a machine with no login"
  expect_row c-answer "LOCAL tier answered" "a local answer: the row"
  expect_row c-answer "will not take your login away" "a local answer: why it stops there"
}

test_a_missing_class_marker_is_a_finding() {
  local dir=$work/marker
  prepare "$dir"
  python3 - "$dir" <<'PY'
import json, sys
path = "%s/store/runs/acme-sandbox/run-20261120120000-4242/task.json" % sys.argv[1]
doc = json.load(open(path))
del doc["review_class"]
json.dump(doc, open(path, "w"))
PY
  run_check "$dir"
  expect_status "$status" 1 "a task with no class marker"
  expect_row c-marker "does not carry review_class" "a task with no class marker: the row"
  expect_row c-marker "halted at bootstrap" "a task with no class marker: what the marker does"
}

test_a_cost_the_record_does_not_hold_is_a_finding() {
  local dir=$work/cost
  prepare "$dir"
  python3 - "$dir" <<'PY'
import json, sys
path = "%s/store/runs/acme-sandbox/run-20261120120000-4242/result.json" % sys.argv[1]
doc = json.load(open(path))
doc["cost_usd"] = 0.42
json.dump(doc, open(path, "w"))
PY
  run_check "$dir"
  expect_status "$status" 1 "a printed cost the record does not hold"
  expect_row c-cost "printed cloud_cost_usd '0.31' and the run's record holds '0.42'" \
    "a printed cost the record does not hold: the row"
}

test_a_surviving_bundle_is_a_finding() {
  local dir=$work/bundle
  prepare "$dir"
  write "$dir/store/runs/$slug/$subject/inputs/diagnose/bundle.json" '{"evidence":"the failed log"}'$'\n'
  run_check "$dir"
  expect_status "$status" 1 "a bundle that survived the answer"
  expect_row c-bundle "the bundle is still on the run's own prefix" "a bundle that survived: the row"
  expect_row c-bundle "a copy of this machine's own text" "a bundle that survived: why it matters"
}

test_an_answer_with_no_artifact_is_a_finding() {
  local dir=$work/noartifact
  prepare "$dir"
  rm -f "$dir/store/runs/$slug/$subject/artifacts/diagnosis.json"
  run_check "$dir"
  expect_status "$status" 1 "an answer with no artifact behind it"
  expect_row c-artifacts "no artifacts/diagnosis.json" "an answer with no artifact: the row"
}

test_the_executions_could_not_be_listed_is_not_measured() {
  local dir=$work/nolist
  prepare "$dir"
  : >"$dir/executions-fail"
  run_check "$dir"
  expect_status "$status" 2 "executions that could not be listed"
  expect_row baseline "answered nothing this check can count" "executions that could not be listed: the row"
  expect_absent "$(fugaro_calls "$dir")" "troubleshoot" \
    "executions that could not be listed: no part of the check went further"
}

test_a_diagnosis_that_created_two_executions_is_a_finding() {
  local dir=$work/double
  prepare "$dir"
  : >"$dir/double-execution"
  run_check "$dir"
  expect_status "$status" 1 "a diagnosis that launched twice"
  expect_row c-executions "created 2 executions" "a diagnosis that launched twice: the row counts the window"
  expect_row c-executions "$run_job" "a diagnosis that launched twice: the job both ran as is named"
  expect_row c-executions "looks exactly the same" \
    "a diagnosis that launched twice: a real run of that job going on is named as the other reading of the row"
}

test_an_unavailable_tier_that_created_an_execution_is_a_finding() {
  local dir=$work/bleak
  prepare "$dir"
  # The tier is pointed at a project that is not there, and it launches a job
  # anyway: one execution of the real project's list, in the window (a) opened.
  : >"$dir/b-execution"
  run_check "$dir"
  expect_status "$status" 1 "an execution created by the tier pointed at a project that is not there"
  expect_row b-executions "created 1 execution(s)" "an unavailable tier that launched: the row counts the window"
  expect_row b-executions "at or after" "an unavailable tier that launched: it was created in the window"
  expect_row b-executions "$run_job" "an unavailable tier that launched: the job it ran as is named"
  expect_row b-executions "looks exactly the same" \
    "an unavailable tier that launched: a real run of the project's jobs going on is named as the other reading"
}

test_the_read_b_is_measured_by_could_not_be_listed_is_not_measured() {
  local dir=$work/nob
  prepare "$dir"
  # (b)'s own read is the third project-wide one: the window's own, (a)'s, (b)'s.
  # A read that could not be taken is a row that was not measured, never a row
  # that passes over it.
  : >"$dir/executions-fail-b"
  run_check "$dir"
  expect_status "$status" 2 "the read (b) is measured by could not be listed"
  expect_row a-executions "created no execution" \
    "the read (b) is measured by could not be listed: (a), whose read answered, was measured"
  expect_row b-executions "answered nothing after the tier was pointed at" \
    "the read (b) is measured by could not be listed: (b) was not measured rather than passed"
}

test_the_last_read_could_not_be_listed_is_not_measured() {
  local dir=$work/nofinal
  prepare "$dir"
  # The read (c) narrows to the job the record names is the one D2407's "one
  # execution and no retry" is answered from — and the reads (a) makes are
  # project-wide, so this case fails exactly that one. A read that could not be
  # taken is a row that was not measured, never a row that passes over it.
  : >"$dir/executions-fail-job"
  run_check "$dir"
  expect_status "$status" 2 "the read narrowed to the record's job could not be listed"
  expect_row a-executions "created no execution" \
    "the read narrowed to the record's job could not be listed: (a), whose read answered, was measured"
  expect_row c-executions "answered nothing after the diagnosis" \
    "the read narrowed to the record's job could not be listed: (c) was not measured rather than passed"
}

test_a_record_that_names_no_execution_is_not_measured() {
  local dir=$work/noexec
  prepare "$dir"
  # The runner writes the execution its run ran as onto the record; a record
  # without one has nothing at all to hold the window's count to.
  : >"$dir/no-record-execution"
  run_check "$dir"
  expect_status "$status" 2 "a record that names no execution"
  expect_row c-executions "names no execution this check can read" \
    "a record that names no execution: the row"
}

test_an_absent_project_that_exists_is_not_measured() {
  local dir=$work/absentexists
  prepare "$dir"
  local before
  before=$(hash_file "$(config_of "$dir")")
  run_check "$dir" -- --absent-project "$gcp"
  expect_status "$status" 2 "an absent project that is the installation's own"
  expect_row b-config "has to name a project that is not" "an absent project that exists: the row"
  [ "$(hash_file "$(config_of "$dir")")" = "$before" ] ||
    fail "an absent project that exists: the config was written, and (b) refuses before its first write"
  [ ! -e "$(sidecar_of "$dir")" ] || fail "an absent project that exists: the sidecar was left behind"
}

test_the_restore_row_is_not_vacuous() {
  local dir=$work/mutation
  prepare "$dir"
  # A copy of the check that leaves its sidecar behind: the row must catch it,
  # which is the whole reason it reads the file rather than trusting that the
  # exit trap tidied up. The put-back itself runs on the path this case walks,
  # so the row that fires is the copy's, not the byte-identity's.
  local copy=$dir/check680-nosidecar.sh
  python3 - "$script" "$copy" <<'PYMUT'
import sys
text = open(sys.argv[1]).read()
old = '  rm -f "$CONFIG_BACKUP"\n'
new = '  : # the sidecar was left\n'
open(sys.argv[2], "w").write(text.replace(old, new, 1) if old in text else text)
PYMUT
  grep -q 'the sidecar was left' "$copy" ||
    fail "the restore row is not vacuous: this test could not mutate the check at all"
  local original
  original=$(hash_file "$(config_of "$dir")")
  local keep=$script
  script=$copy
  run_check "$dir"
  script=$keep
  expect_row restore "is still there" "a check that leaves its sidecar: the row"
  expect_row restore "rm " "a check that leaves its sidecar: the fix"
  expect_row restore "byte-identical" "a check that leaves its sidecar: the file itself came back"
  [ "$(hash_file "$(config_of "$dir")")" = "$original" ] ||
    fail "a check that leaves its sidecar: the config is not the one this case started from"
}

test_a_config_listing_that_fails_is_not_measured() {
  local dir=$work/nolisting
  prepare "$dir"
  : >"$dir/configlist-fail"
  local before
  before=$(hash_file "$(config_of "$dir")")
  run_check "$dir"
  expect_status "$status" 2 "a config listing that fails"
  expect_row project "cannot read" "a config listing that fails: the row"
  [ "$(hash_file "$(config_of "$dir")")" = "$before" ] ||
    fail "a config listing that fails: the config was written over an installation this check could not even name"
  expect_absent "$(gcloud_calls "$dir")" "gcloud" "a config listing that fails: no cloud call was made"
}

test_a_project_fuller_than_any_read_still_measures() {
  local dir=$work/full
  prepare "$dir"
  # A project that has run for weeks: 1605 executions, every one of them older
  # than the window this check opens. This is the project the check stopped on —
  # a total of its executions is a read gcloud does not answer in one page, and
  # the fake refuses to answer one at all — and a window on creation time reads
  # it exactly as it reads an empty project: none of the 1605 was created since
  # the window opened, so (a) and (b) read none and (c) reads the one the
  # diagnosis created.
  python3 - "$dir" <<'PY'
import sys

path = sys.argv[1] + "/executions.txt"
rows = [line.split("\t") for line in open(path).read().splitlines() if line.strip()]
oldest = min(int(row[2]) for row in rows)
job = rows[0][1]
with open(path, "a") as fh:
    for n in range(4, 1606):
        fh.write("fugaro-job-680-%d\t%s\t%d\n" % (n, job, oldest - n))
PY
  run_check "$dir" -- --executions-limit 5
  expect_status "$status" 0 "a project fuller than any read"
  expect_row baseline "no execution of $gcp created in it" \
    "a project fuller than any read: the window opened empty over a project holding 1605"
  expect_row a-executions "created no execution" "a project fuller than any read: (a) reads the window, not the project"
  expect_row c-executions "exactly one execution" "a project fuller than any read: (c) reads exactly one created in the window"
  assert_paged_reads "$dir" "a project fuller than any read"
  # What a check that counted a TOTAL of this project's executions would meet
  # here, so a regression to one cannot pass this case: the read of the whole
  # list is refused rather than answered.
  local refused=0
  FAKE680_DIR="$dir" FAKE680_GCP="$gcp" \
    "$dir/bin/gcloud" run jobs executions list --project "$gcp" --region "$region" \
    --format=json >/dev/null 2>&1 || refused=1
  [ "$refused" = 1 ] ||
    fail "a project fuller than any read: the fake answered a read of the whole list, so this case holds nothing to anything — a check that counted a total would have measured everything here"
}

test_the_launch_is_bounded() {
  # The bound is timeout(1)'s own, so a machine without one (macOS ships none)
  # has no bound to hold the check to and this case cannot measure it.
  if ! command -v timeout >/dev/null 2>&1; then
    echo "check680_test: the bound case needs timeout(1), which this machine has not: skipped" >&2
    return 0
  fi
  local dir=$work/bound
  prepare "$dir"
  : >"$dir/run-hangs"
  run_check "$dir" -- --cloud-seconds 2
  expect_status "$status" 1 "a launch the bound had to end"
  expect_row a-launch "bound" "a launch the bound had to end: the row names the bound that fired"
  expect_row a-executions "not reached" "a launch the bound had to end: nothing behind the launch was measured"
}

test_the_tier_read_is_bounded() {
  # Every call of this check that reaches the cloud goes through the same bound
  # (fg_bounded), and this is the one the launch case above does not cover: the
  # tier's own read in part (a). Like that case it needs timeout(1), which macOS
  # does not ship.
  if ! command -v timeout >/dev/null 2>&1; then
    echo "check680_test: the bound case needs timeout(1), which this machine has not: skipped" >&2
    return 0
  fi
  local dir=$work/bound-read
  prepare "$dir"
  : >"$dir/troubleshoot-hangs"
  run_check "$dir" -- --cloud-seconds 2
  expect_status "$status" 2 "a tier read the bound had to end"
  expect_row a-decline "bound" "a tier read the bound had to end: the row names the bound that fired"
  expect_row a-launch "not reached" "a tier read the bound had to end: nothing behind the read was measured"
}

# Sharding, so the package's Go test can run the tests of this file side by
# side: CHECK_TEST_SHARD="i/n" runs every n-th test starting at i, and
# CHECK_TEST_ONLY=name runs that one test alone. Neither set: all run.
test_index=0
t test_help
t test_dry_run
t test_the_whole_check_passes
t test_the_pinned_set_of_rows_is_complete
t test_the_newest_failed_log_is_the_subject
t test_a_log_the_rules_tier_takes_is_not_measured
t test_no_failed_log_at_all_is_not_measured
t test_no_checkout_is_not_measured
t test_several_installations_and_no_match_is_not_measured
t test_two_installations_that_both_match_are_not_measured
t test_a_config_that_is_not_there_is_not_measured
t test_the_published_policy_names_another_account
t test_a_file_naming_another_account_is_not_refused
t test_the_account_gates_decline_is_never_a_pass
t test_belong_is_refused_before_the_first_call
t test_an_installation_that_names_belong_is_refused
t test_fugaro_prod_is_refused
t test_a_coding_agents_session_is_refused
t test_xtrace_is_refused
t test_usage_refuses_an_unknown_flag
t test_the_build_record_judge_is_not_measured
t test_a_current_build_record_launches_one_billable_job
t test_a_launch_that_is_not_refused_is_a_finding
t test_a_refused_launch_that_created_an_execution_is_a_finding
t test_the_image_gate_answering_in_b_is_not_measured
t test_an_installation_the_cli_itself_refuses_is_not_measured
t test_the_credentials_service_lever_passes
t test_a_local_answer_is_not_measured
t test_a_missing_class_marker_is_a_finding
t test_a_cost_the_record_does_not_hold_is_a_finding
t test_a_surviving_bundle_is_a_finding
t test_an_answer_with_no_artifact_is_a_finding
t test_the_executions_could_not_be_listed_is_not_measured
t test_an_unavailable_tier_that_created_an_execution_is_a_finding
t test_the_read_b_is_measured_by_could_not_be_listed_is_not_measured
t test_the_last_read_could_not_be_listed_is_not_measured
t test_a_record_that_names_no_execution_is_not_measured
t test_a_diagnosis_that_created_two_executions_is_a_finding
t test_an_absent_project_that_exists_is_not_measured
t test_the_restore_row_is_not_vacuous
t test_a_config_listing_that_fails_is_not_measured
t test_a_project_fuller_than_any_read_still_measures
t test_the_launch_is_bounded
t test_the_tier_read_is_bounded

if [ "$failures" -ne 0 ]; then
  echo "check680_test: $failures failure(s)" >&2
  exit 1
fi
echo "check680_test: all tests passed" >&2
