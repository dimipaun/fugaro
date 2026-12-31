#!/usr/bin/env bash
# Tests for scripts/live-checks/check194.sh, with fake `fugaro`, `gcloud` and
# `curl` on PATH: NOTHING here reaches a cloud, a project, a repository or the
# network, no agent runs a live command, and the fake tools record every
# argument they are given so the test can assert that no command ever named
# anything but the sandbox installation's project and that nothing was written
# anywhere (Check 194 creates no cloud resource and writes no record).
#
# The fakes are a small project of their own: two sandbox repositories, each
# with a Cloud Run job, one `creds/workflowsecrets` record per repository that
# the fake `curl` serves out of the installation's Realtime Database, the two
# Secret Manager containers of the installation's own that the record names, and
# throwaway runs that are launched, listed and answered by the service's own
# `credsvc: audit` and `credsvc: refused` lines — which is where every row of the
# check comes from.
#
# The fixture is the installation AFTER the flip, because the flip is what the
# check now reads: no job template hands a run a workflow secret, the value
# comes out of the container the record names through the credentials service,
# and the service's own line for the run is the evidence. The two containers are
# PROJECT containers, and that is not a detail of the fixture: under D2313 a
# repository-level secret is accepted and ignored, so the container a workflow
# secret's value is fetched from is always the installation's project-wide copy
# (`fugaro-project-<installation>-<logical>-<16 hex>`, gcp.ProjectSecretID) and
# never the repository's own (internal/cli/update_workflowsecrets.go's
# workflowSecretMountID). A fixture built out of repository containers would
# test the shape the ruling took away.
#
# Usage: bash scripts/live-checks/check194_test.sh
set -euo pipefail

here=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
script=$here/check194.sh
work=$(mktemp -d)
kept=()
cleanup_all() {
  local d
  for d in ${kept[@]+"${kept[@]}"}; do rm -rf "$d" 2>/dev/null || true; done
  if [ -n "${CHECK194_TEST_KEEP:-}" ]; then echo "kept: $work" >&2; else rm -rf "$work"; fi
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
  *) fail "$3: expected to contain '$2'; got: $(printf '%s' "$1" | head -c ${CHECK194_TEST_TAIL:-700})" ;;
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

# The two sandbox repositories of the installation, which are also the check's
# own defaults: the one under test, whose record names both containers, and the
# second one, which the per-repository workflow_secrets entry does not list and
# the workspace one does. A case can name others through CHECK194_REPO and
# CHECK194_OTHER_REPO, and the run that names none is the one the owner runs.
REPOS_DEFAULT="edgeappinc/fugarosandbox,dimipaun/fugarosandbox"
# The variables of the workflow under test: one per shape of the operator's
# allow-list (check194-steps.md).
ENVS_DEFAULT="DEPLOY_TOKEN,PROJECT_TOKEN"

# --------------------------------------------------------------------- fakes
write_fake_fugaro() { # dir
  mkdir -p "$1/bin"
  cat >"$1/bin/fugaro" <<'FUGARO_EOF'
#!/usr/bin/env python3
"""A stand-in for `fugaro`, for scripts/live-checks/check194.sh's test only.

It answers the five things the check asks it: which installation this is
(`doctor`), its own version, the repositories' enrolment (`project repos
status`, which is where the slug a record is keyed by comes from), a launch
(`run`, which only RECORDS the run — no task, no repository and no cloud is
touched) and the listing (`runs ls`) whose rows the check polls and reads.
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


def slug_of(repo):
    """The repository's storage key as the installation derives it (task.Slug):
    the readable path, "-" and 16 hex of the hash. One spelling, written once
    here and read by the fake `curl` as the key its record sits at."""
    return repo.lower().replace("/", "-") + "-0123456789abcdef"


def execution_path(repo, rid):
    """The execution a run's own row names: the resource path
    `projects/<project>/locations/<region>/jobs/<job>/executions/<name>`, which
    is what names the job the run ran on and the spec it was created with. A row
    whose record carries none is the state FAKE_ROW_NO_EXECUTION writes, and the
    one the check must say it could not read the run's own spec off."""
    return "projects/fugaro-dev/locations/us-east5/jobs/%s/executions/%s" % (
        slug_of(repo), rid)


if args[:3] == ["project", "repos", "status"]:
    # The enrolment's rows (`fugaro project repos status --json`), which is
    # where the check reads each repository's slug from: the installation
    # derives it from the provider and the canonical name, and a reader outside
    # the binary cannot spell it out of the owner and the repository.
    if mode == "repos-status-fails":
        sys.stderr.write("fugaro: the enrolment could not be read (test)\n")
        sys.exit(2)
    doc = {"version": 1, "project": "fugaro", "repos": [
        {"canonical": "github/%s" % r, "slug": slug_of(r), "enrolled": True,
         "state": "", "rows": []} for r in repos]}
    print(json.dumps(doc))
    if mode == "repos-status-nonzero":
        # A row that blocks a launch fails the command (D2412) and the document
        # is printed all the same — which is the trap this mode holds the check
        # to: reading the document must not depend on the exit status.
        sys.exit(1)
elif args[:1] == ["version"]:
    # `fugaro version` prints the version and nothing else: `dev` on a checkout
    # build, the release's number on a released one.
    print("dev" if mode == "dev" else "0.13.0")
elif args[:1] == ["doctor"]:
    # Faithful to the real doctor: its checks first, then the project: line, and
    # exit 1 as soon as a check of its own failed — which has nothing to do with
    # which installation this is, and is why the guard must read the line.
    if mode == "failing":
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
               "terminal": True, "outcome": "ready", "pushed": True, "pr": 7,
               "started_at": "2026-11-17T08:30:00Z"}
        if not os.environ.get("FAKE_ROW_NO_EXECUTION"):
            row["execution"] = execution_path(repo, rid)
        if row["status"] != "succeeded":
            row["reason"] = "the run failed (test)"
            row["pr"] = 0
            row["pushed"] = False
            row["halt"] = {"reason": "agent",
                           "detail": "the agent stopped before opening a pull request (test)"}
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
"""A stand-in for `gcloud`, for scripts/live-checks/check194.sh's test only: no
socket is opened and nothing is created.

It answers three reads: the installation's job list (the jobs and what their
containers hold), the spec of one execution of a job, the access token the
installation's Realtime Database record is read with, and Cloud Logging — whose
lines for a run are the service's own `credsvc: audit` and `credsvc: refused`
lines, built here from the mode the case names.
"""
import hashlib, json, os, re, sys

LOG = os.environ["FAKE_LOG_DIR"]
mode = os.environ.get("FAKE_GCLOUD_MODE", "ok")
repos = [r for r in os.environ.get("FAKE_REPOS", "").split(",") if r]
envs_of_interest = [e for e in os.environ.get("FAKE_ENVS", "").split(",") if e]

with open(os.path.join(LOG, "gcloud.calls"), "a") as fh:
    fh.write("gcloud " + " ".join(sys.argv[1:]) + "\n")

args = sys.argv[1:]
positionals = [a for a in args if not a.startswith("-")]
# Like the real CLI, a subcommand or a flag that does not exist is an error: a
# misspelled one therefore cannot hide in any call this check makes, and a call
# the check no longer makes (`secrets get-iam-policy`, which the check does not
# read) is refused here rather than answered.
ALLOWED = {
    ("auth", "print-access-token"): (),
    ("run", "jobs", "list"): ("--project", "--region", "--format"),
    ("run", "jobs", "executions", "describe"): ("--project", "--region", "--format"),
    ("logging", "read"): ("--project", "--freshness", "--limit", "--format"),
}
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


def job_name(repo):
    return "%s-0123456789abcdef" % repo.lower().replace("/", "-")


def project_secret_id(logical):
    """gcp.ProjectSecretID: the DERIVED Secret Manager ID of the
    installation's project-wide copy of a logical secret —
    `fugaro-project-<installation>-<logical>-<16 hex of sha256("project" NUL
    <installation> NUL <logical>)>` — which is the ONLY container a workflow
    secret's value comes from under D2313."""
    h = hashlib.sha256(("project\x00%s\x00%s" % ("fugaro", logical)).encode()).hexdigest()[:16]
    return "fugaro-project-fugaro-%s-%s" % (logical, h)


def account(repo):
    """The account a repository's job runs as. Nothing about it is a value: it
    is a name an audit line carries."""
    return "fugaro-%s@fugaro-dev.iam.gserviceaccount.com" % job_name(repo)


def mount(name, secret):
    return {"name": name,
            "valueSource": {"secretKeyRef": {"secret": secret, "version": "latest"}}}


def job_envs(repo):
    """A job's own environment, AFTER the flip: its remote and nothing else.

    NO `FUGARO_CREDENTIALS_SERVICE_URL` here, and that is the fixture matching
    the installation rather than a gap in it: the address is a LAUNCH-time entry
    — internal/cli's credentialsServiceLaunchEnv hands it to the backend and the
    backend puts it in the execution's container overrides — so a job template
    never carries it, and an execution does (below)."""
    out = [{"name": "FUGARO_REMOTE", "value": "https://bitbucket.org/%s.git" % repo}]
    if mode == "wrong-label-no-remote":
        # A job of the repository with no remote to attribute it by: the
        # `fugaro_repo` label is then the only thing that says which repository
        # it serves, which is what the cross-check has to read it from.
        out = []
    one, two = envs_of_interest[0], envs_of_interest[1]
    second = repos[1] if len(repos) > 1 else ""
    if repo == second:
        if mode == "other-mounts":
            # The second repository's job carrying the FIRST one's per-repository
            # variable: the boundary this check exists to catch.
            out.append({"name": one, "value": "a-plain-and-not-a-container"})
        return out
    if mode == "still-mounts":
        # The flip has not reached this repository's jobs: the template still
        # hands a run both variables out of the installation's containers.
        out.append(mount(one, project_secret_id("deploy-token")))
        out.append(mount(two, project_secret_id("pool-token")))
    elif mode == "plain-value":
        out.append({"name": one, "value": "a-plain-and-not-a-container"})
    return out


def job_doc(repo):
    name = job_name(repo)
    labels = {} if mode == "no-repo-label" else {"fugaro_repo": name}
    if mode == "wrong-repo-label":
        # A job whose label is another repository's slug: the check cross-checks
        # it against the slug the installation derives and must not prefer either.
        labels = {"fugaro_repo": "someone-else-0123456789abcdef"}
    elif mode == "wrong-label-no-remote":
        # This repository's own readable part and ANOTHER hash, on a job with no
        # FUGARO_REMOTE: only the label can say the job is the repository's, so a
        # label that is not the derived slug is the mismatch the cross-check
        # reaches only by reading it.
        labels = {"fugaro_repo": "%s-ffffffffffffffff" % repo.lower().replace("/", "-")}
    return {"apiVersion": "run.googleapis.com/v1", "kind": "Job",
            "metadata": {"name": name, "labels": labels, "updateTime": "2026-11-17T09:00:00.000000Z"},
            "spec": {"template": {"spec": {"template": {"spec": {
                "containers": [{"name": "workflow", "env": job_envs(repo)}],
                "serviceAccountName": account(repo)}}}}}}


def prefix_overlap_job_doc(repo):
    """A job of ANOTHER repository of the installation whose readable name merely
    EXTENDS this one's (`edgeappinc/fugarosandbox` and
    `edgeappinc/fugarosandbox-2`), carrying that repository's slug as its
    `fugaro_repo` label and no FUGARO_REMOTE: nothing but the label could attach
    it to a repository, so a reader that matched on the readable prefix alone
    would read it as this repository's own job."""
    readable = "%s-2-0123456789abcdef" % repo.lower().replace("/", "-")
    return {"apiVersion": "run.googleapis.com/v1", "kind": "Job",
            "metadata": {"name": readable, "labels": {"fugaro_repo": readable},
                         "updateTime": "2026-11-17T09:00:00.000000Z"},
            "spec": {"template": {"spec": {"template": {"spec": {
                "containers": [{"name": "workflow", "env": []}],
                "serviceAccountName": account(repo)}}}}}}


def shared_job_doc():
    """The installation's shared job-shape job (docs/job-model/, ProfileJobName):
    `fugaro-p-<profile>-<entry>-<hash>`, labelled `fugaro_profile`/`fugaro_entry`
    and carrying NO `fugaro_repo` label and no repository's remote. Every
    repository of the profile runs on it, so nothing about it names one
    repository — which is the whole reason a check that read a record's key off
    a job's `fugaro_repo` label measured nothing here.

    It holds nothing: no workflow secret, no secret of any kind (the module's
    own `job.tf` deploys the installation's environment and no secret_env)."""
    return {"apiVersion": "run.googleapis.com/v1", "kind": "Job",
            "metadata": {"name": "fugaro-p-standard-base-0123456789abcdef",
                         "labels": {"fugaro": "managed", "fugaro_profile": "standard",
                                    "fugaro_entry": "base"},
                         "updateTime": "2026-11-17T09:00:00.000000Z"},
            "spec": {"template": {"spec": {"template": {"spec": {
                "containers": [{"name": "workflow", "env": [
                    {"name": "FUGARO_HOME", "value": "/home/fugaro"}]}],
                "serviceAccountName": "fugaro-p-standard@fugaro-dev.iam.gserviceaccount.com"}}}}}}

def execution_doc(repo, name):
    """One execution of a repository's job, as `gcloud run jobs executions
    describe` answers it: `kind: Execution` with its containers at
    spec.template.spec.containers — and NO serviceAccountName, which is what a
    real execution carries too (the account sits above the revision spec).

    Its containers are the template's of the moment it was CREATED, and after the
    flip that is the remote and the service's address and nothing else: a
    workflow secret the execution held would mean the value the run read came out
    of its own job and not from the service, which is the one reading the served
    row must never take."""
    envs = [{"name": "FUGARO_REMOTE", "value": "https://bitbucket.org/%s.git" % repo},
            {"name": "FUGARO_CREDENTIALS_SERVICE_URL",
             "value": "https://fugaro-credentials-fake-ue.a.run.app"}]
    one, two = envs_of_interest[0], envs_of_interest[1]
    if mode in ("still-mounts", "execution-still-mounts"):
        envs.append(mount(one, project_secret_id("deploy-token")))
        envs.append(mount(two, project_secret_id("pool-token")))
    return {"apiVersion": "run.googleapis.com/v1", "kind": "Execution",
            "metadata": {"name": name, "labels": {"run.googleapis.com/job": job_name(repo)},
                         "updateTime": "2026-11-17T09:00:00.000000Z"},
            "spec": {"template": {"spec": {
                "containers": [{"name": "workflow", "env": envs}]}}}}


if sub == ("auth", "print-access-token"):
    print("fake-access-token-for-the-check-test")
elif sub == ("run", "jobs", "list"):
    if mode == "jobs-list-fails":
        sys.stderr.write("ERROR: (gcloud) run.jobs.list was refused: the session has expired\n")
        sys.exit(1)
    if mode == "no-jobs":
        docs = []
    elif mode == "shared-job":
        # A repository served by the shared job-shape job alone: no job of any
        # repository is in the list, so no job carries anyone's `fugaro_repo`
        # label and no job carries a repository's remote.
        docs = [shared_job_doc()]
    elif mode == "prefix-overlap-label":
        # The prefix-overlapping repositories' jobs FIRST, so a reader matching
        # on the readable prefix alone would read one of them as the job of the
        # repository under test.
        docs = [prefix_overlap_job_doc(r) for r in repos] + [job_doc(r) for r in repos]
    else:
        docs = [job_doc(r) for r in repos]
    print(json.dumps(docs))
elif sub == ("run", "jobs", "executions", "describe"):
    if mode == "executions-describe-fails":
        # A read that does not answer at all: the execution's own spec is not in
        # the file it writes, which is NOT an execution with no mount.
        sys.stderr.write("ERROR: (gcloud) run.jobs.executions.get was refused: the caller does not have permission to read the execution\n")
        sys.exit(1)
    want = positionals[4] if len(positionals) > 4 else ""
    print(json.dumps(execution_doc(repos[0] if repos else "", want)))
elif sub == ("logging", "read"):
    if mode == "log-fails":
        # A log read that does not answer at all: no line of any run's is in the
        # file it writes, which is NOT the same thing as the service having
        # written none.
        sys.stderr.write("ERROR: (gcloud) logging.read was refused: the caller does not have permission to read the log\n")
        sys.exit(1)
    filt = positionals[2] if len(positionals) > 2 else ""
    m = re.search(r'jsonPayload\.run="([^"]*)"', filt)
    rid = m.group(1) if m else ""
    repo = repos[0] if repos else ""

    def line(credential, purpose, status="ok", tier=""):
        # The audit line's own shape (internal/credsvc/audit.go: the slog message
        # is `credsvc: audit` and every field is a name, empty ones included).
        p = {"msg": "credsvc: audit", "run": rid,
             "repository": repo.replace("/", "-"), "job": job_name(repo),
             "caller": account(repo), "status": status,
             "credential": credential, "purpose": purpose, "tier": tier,
             "slip": "", "owner": ""}
        return {"jsonPayload": p}

    lines = []
    if rid and mode != "no-audit":
        if mode == "refused-only":
            # A refusal and NO act: the read answered, and the run was served
            # nothing — which is a FAIL for the served row and not a failed read.
            lines.append({"jsonPayload": {"msg": "credsvc: refused", "run": rid,
                                          "repository": repo.replace("/", "-"),
                                          "status": 403, "read": "",
                                          "error_class": "",
                                          "message": "the service refused this call (test)"}})
        else:
            # The run's own git and model traffic, which the row must NOT count:
            # only the workflow-secret purpose names a container the record names.
            lines.append(line("bitbucket-token", "git"))
            lines.append(line("anthropic-api-key", "forward", tier="B"))
            second = project_secret_id("pool-token")
            if mode == "serves-other-container":
                second = project_secret_id("some-other-logical-name")
            lines.append(line(project_secret_id("deploy-token"), "workflow-secret"))
            if mode != "one-workflow-line":
                lines.append(line(second, "workflow-secret"))
    print(json.dumps(lines))
GCLOUD_EOF
  chmod +x "$1/bin/gcloud"
}

write_fake_curl() { # dir
  mkdir -p "$1/bin"
  cat >"$1/bin/curl" <<'CURL_EOF'
#!/usr/bin/env python3
"""A stand-in for `curl`, for scripts/live-checks/check194.sh's test only: no
socket is opened.

It answers the one GET the check makes — the installation's own Realtime
Database, at the path `fugaro update` writes a repository's
workflow-secrets record to (creds/workflowsecrets/<slug>) — out of the records
the case names, and it refuses the GET the way the real database does when the
node is not there (404). The record it hands back is READ by the check and
never written by it, which is the only thing this fake has to get right:
nothing here accepts a write.
"""
import hashlib
import json
import os, re, sys

LOG = os.environ["FAKE_LOG_DIR"]
mode = os.environ.get("FAKE_CURL_MODE", "ok")
repos = [r for r in os.environ.get("FAKE_REPOS", "").split(",") if r]
envs_of_interest = [e for e in os.environ.get("FAKE_ENVS", "").split(",") if e]
args = sys.argv[1:]

with open(os.path.join(LOG, "curl.calls"), "a") as fh:
    fh.write("curl " + " ".join(args) + "\n")

if "-X" in args or "--request" in args or any(a.startswith("-d") or a.startswith("--data") for a in args):
    sys.stderr.write("curl: this check READS the record and must never write one\n")
    sys.exit(3)


def value_of(name):
    for i, a in enumerate(args):
        if a == name:
            return args[i + 1] if len(args) > i + 1 else ""
        if a.startswith(name):
            return a[len(name):].lstrip("=")
    return ""


out = value_of("-o")
url = ""
for a in args:
    if a.startswith("http"):
        url = a
    elif a.startswith("--url"):
        url = a.split("=", 1)[-1]
fmt = ""
for i, a in enumerate(args):
    if a == "-w" or a == "--write-out":
        fmt = args[i + 1] if len(args) > i + 1 else ""
    elif a.startswith("--write-out=") or a.startswith("-w="):
        fmt = a.split("=", 1)[1]


def job_key(repo):
    """The slug a repository's record is keyed by: the readable path, "-" and 16
    hex of the hash (task.Slug), which is the same spelling the fake `gcloud`
    writes as its jobs' `fugaro_repo` label — one key, written once."""
    return repo.lower().replace("/", "-") + "-0123456789abcdef"


def project_secret_id(logical):
    h = hashlib.sha256(("project\x00%s\x00%s" % ("fugaro", logical)).encode()).hexdigest()[:16]
    return "fugaro-project-fugaro-%s-%s" % (logical, h)


def repo_secret_id(slug, logical):
    readable = re.sub(r"-[0-9a-f]{16}$", "", slug.lower())
    h = hashlib.sha256(("%s\x00%s" % (slug, logical)).encode()).hexdigest()[:16]
    return "fugaro-%s-%s-%s" % (readable, logical, h)


def body_for(slug):
    """The two records: the repository under test's, which names both containers
    of the installation's project, and the second repository's, which the
    per-repository entry of the allow-list does not admit and the workspace one
    does — so it names the project-wide container alone.

    A record is keyed by the repository's SLUG and not by its name, which is why
    every branch below compares against job_key(): the node `fugaro update
    --repo` writes is creds/workflowsecrets/<readable>-<16 hex>, and a GET at
    creds/workflowsecrets/<owner>-<name>.json is the node nobody writes — the
    real database answers it 404, and this fake answers it 404 too, so a check
    that spelled the key out of the repository's name cannot pass here.
    """
    one, two = envs_of_interest[0], envs_of_interest[1]
    first = repos[0] if repos else ""
    second = repos[1] if len(repos) > 1 else ""
    if slug == job_key(second):
        rows = [{"env": two, "id": project_secret_id("pool-token")}]
        if mode == "other-names-one":
            rows.append({"env": one, "id": project_secret_id("deploy-token")})
        return {"version": 1, "workflows": {"default": rows}}
    if slug != job_key(first):
        return None
    rows = [{"env": one, "id": project_secret_id("deploy-token")},
            {"env": two, "id": project_secret_id("pool-token")}]
    if mode == "stray-key":
        # A member this release does not model, at the top of the record: a
        # record whose shape is closed is the only one that cannot carry a
        # workflow secret's value, so this is a FAIL and never a shrug (G18).
        return {"version": 1, "workflows": {"default": rows}, "containers": ["not-a-container"]}
    if mode == "stray-entry":
        rows.append({"env": "THIRD_TOKEN", "id": project_secret_id("pool-token"),
                     "value": "example"})
        return {"version": 1, "workflows": {"default": rows}}
    if mode == "repo-container":
        # The repository's OWN container: the shape D2313 took away, and a
        # record naming it promises a value no run can fetch.
        return {"version": 1, "workflows": {"default": [
            {"env": one, "id": repo_secret_id(slug, "deploy-token")},
            {"env": two, "id": project_secret_id("pool-token")}]}}
    if mode == "one-env":
        return {"version": 1, "workflows": {"default": [
            {"env": two, "id": project_secret_id("pool-token")}]}}
    if mode == "same-container":
        return {"version": 1, "workflows": {"default": [
            {"env": one, "id": project_secret_id("deploy-token")},
            {"env": two, "id": project_secret_id("deploy-token")}]}}
    return {"version": 1, "workflows": {"default": rows}}


slug = url.rsplit("/creds/workflowsecrets/", 1)[-1].replace(".json", "") if "/creds/workflowsecrets/" in url else ""
body = body_for(slug) if slug else None
code = "200"
if mode == "record-missing":
    code = "404"
elif mode == "record-unreadable":
    code = "500"
elif body is None:
    # No node at that path: what the real database answers for a key nobody
    # wrote — including a name-shaped key, which is the whole finding this
    # fake's strictness holds the check to.
    code = "404"
if code == "200" and out:
    with open(out, "w") as fh:
        fh.write(json.dumps(body))
if code != "200" and out:
    with open(out, "w") as fh:
        fh.write("null")
sys.stdout.write(fmt.replace("%{http_code}", code) if fmt else "")
sys.stdout.write("\n")
CURL_EOF
  chmod +x "$1/bin/curl"
}

# ------------------------------------------------------------------- harness
status=0
out=""
err=""
scratch=""

# run_it DIR SCRIPT ARG...: one run of the check (or of a copy of it) with the
# fakes on PATH and the installation's own config under an empty $HOME. An
# argument carrying an `=` is an environment assignment for that run; anything
# else is one of the check's own command-line flags. Every case reads back
# `status`, `out` (the owner's RESULT block, which the check writes to fd 3),
# `err` (what it said while it ran) and `scratch`.
#
# The five markers a coding agent's session sets are removed from the
# environment first, so the suite itself can run inside one: the check REFUSES
# an agent's session, which is a row of its own (agent-session) and a case
# below, and every other case must reach the rows it is about. A case that wants
# that refusal names the marker with CHECK194_TEST_AGENT.
#
# $XDG_CONFIG_HOME goes with them: the check resolves the owner's local config
# the way the CLI does, an ABSOLUTE $XDG_CONFIG_HOME before $HOME/.config, so a
# machine that sets one would otherwise have every case read a file outside this
# suite's own $HOME — and the config it carries decides the rows.
run_it() {
  local dir=$1 sh=$2
  shift 2
  mkdir -p "$dir/state" "$dir/logs"
  : >"$dir/logs/gcloud.calls"
  : >"$dir/logs/fugaro.calls"
  : >"$dir/logs/curl.calls"
  # CHECK194_TEST_XTRACE starts the shell the way an owner might by habit: with
  # tracing on, which is the one leak this check's own redaction cannot catch.
  local -a envs=() cli=() runner=(bash) agent=() a
  for a in "$@"; do
    case "$a" in
    CHECK194_TEST_XTRACE=*) runner=(bash -x); continue ;;
    CHECK194_TEST_AGENT=*) agent=("${a#*=}=1"); continue ;;
    esac
    case "$a" in
    *=*) envs+=("$a") ;;
    *) cli+=("$a") ;;
    esac
  done
  status=0
  env -u CLAUDECODE -u CLAUDE_CODE_ENTRYPOINT -u CLAUDE_CODE_REMOTE \
    -u CURSOR_AGENT -u AI_AGENT -u XDG_CONFIG_HOME \
    PATH="$dir/bin:$PATH" HOME="$dir/home" TMPDIR="$dir/tmp" \
    FAKE_LOG_DIR="$dir/logs" FAKE_GCLOUD_STATE="$dir/state" \
    FAKE_REPOS="$REPOS_DEFAULT" FAKE_ENVS="$ENVS_DEFAULT" \
    CHECK194_RUN_SECONDS=0 CHECK194_POLL_SECONDS=0 CHECK194_LOG_WAIT_SECONDS=0 \
    CHECK194_LOG_POLL_SECONDS=0 \
    ${envs[@]+"${envs[@]}"} ${agent[@]+"${agent[@]}"} \
    "${runner[@]}" "$sh" ${cli[@]+"${cli[@]}"} >"$dir/out" 2>"$dir/err" || status=$?
  out=$(cat "$dir/out")
  err=$(cat "$dir/err")
  scratch=$(sed -n 's/^.*scratch directory: \([^ ]*\).*/\1/p' "$dir/err" | head -n 1)
}

run194() { # dir arg...: the check itself
  local dir=$1
  shift
  run_it "$dir" "$script" "$@"
}

run_copy() { # dir copy arg...: the same run against a mutated copy of the check
  local dir=$1 copy=$2
  shift 2
  run_it "$dir" "$copy" "$@"
}

prepare() { # dir
  mkdir -p "$1/home/.config/fugaro/projects" "$1/tmp" "$1/state" "$1/logs"
  : >"$1/logs/gcloud.calls"
  : >"$1/logs/fugaro.calls"
  : >"$1/logs/curl.calls"
  write_fake_fugaro "$1"
  write_fake_gcloud "$1"
  write_fake_curl "$1"
  # The installation's own local config, which is where the check reads the
  # Realtime Database's URL and the installation's own project name from
  # (budget.rtdb_url and name) — the same file an owner's machine holds for
  # installation fugaro.
  cat >"$1/home/.config/fugaro/projects/fugaro.yaml" <<'CONFIG_EOF'
name: fugaro
gcp_project: fugaro-dev
budget:
  rtdb_url: https://fugaro-dev-fake.firebaseio.com
endpoints:
  no_auth: false
CONFIG_EOF
}

# --------------------------------------------------------------- the tests
# The happy path, and the one the owner runs: NO arguments at all. Every value
# the check needs has a default — the two sandbox repositories of this
# installation, the two variables of the workflow under test, and the local
# config's own budget.rtdb_url — so this case IS the no-argument run, and it
# asserts the defaults by name.
test_the_happy_path_with_no_arguments() {
  local dir=$work/happy
  prepare "$dir"
  run194 "$dir"
  expect_status "$status" 0 "happy path: the verdict"
  expect_contains "$out" "FACT record: PASS" "happy path: the record"
  expect_contains "$out" "carries no key this release does not model" "happy path: the closed shape"
  expect_contains "$out" "fugaro-project-fugaro-deploy-token-" "happy path: the project container"
  expect_contains "$out" "FACT no-mounts: PASS" "happy path: no job hands a run a variable"
  expect_contains "$out" "FACT served: PASS" "happy path: the service's own lines"
  expect_contains "$out" "under purpose workflow-secret" "happy path: the purpose it counts"
  expect_contains "$out" "FACT other: PASS" "happy path: the second repository"
  expect_contains "$out" "is refused edgeappinc/fugarosandbox's per-repository workflow secret" "happy path: what the second repository is refused"
  expect_absent "$out" "FAIL" "happy path: no row FAILed"
  expect_contains "$out" "CHECK 194 RESULT END (exit 0)" "happy path: the end line"

  local calls launches curls slugs
  calls=$(cat "$dir/logs/fugaro.calls")
  launches=$(printf '%s\n' "$calls" | grep -c '^fugaro run --repo' || true)
  expect_status "$launches" 1 "happy path: one throwaway run and no more"
  expect_contains "$calls" "--repo edgeappinc/fugarosandbox" "happy path: the default repository under test"
  expect_contains "$calls" "--run-id " "happy path: the run id"
  expect_contains "$calls" "-0197" "happy path: the run's own suffix"
  expect_contains "$calls" "--project fugaro" "happy path: the installation"
  expect_absent "$calls" "--total-timeout" "happy path: no total timeout is ever passed"
  expect_absent "$calls" "--repo dimipaun/fugarosandbox" "happy path: the second repository is read and never launched"
  curls=$(cat "$dir/logs/curl.calls")
  expect_absent "$curls" "-X " "happy path: nothing was written to the database"
  expect_contains "$curls" "creds/workflowsecrets/edgeappinc-fugarosandbox-0123456789abcdef.json" "happy path: the record at its slug"
  expect_contains "$curls" "creds/workflowsecrets/dimipaun-fugarosandbox-0123456789abcdef.json" "happy path: the second record at its slug"
  expect_absent "$curls" "creds/workflowsecrets/edgeappinc-fugarosandbox.json" "happy path: never at a name-shaped path"
  slugs=$(cat "$dir/logs/gcloud.calls")
  expect_contains "$slugs" "logging read" "happy path: the service's lines for the run were read"
  expect_contains "$slugs" "jsonPayload.run=" "happy path: the lines are read for the run by id"
  expect_contains "$slugs" "executions describe" "happy path: the spec the run ran on was read"
  expect_absent "$slugs" "secrets get-iam-policy" "happy path: a container's policy is never read (D2074 is not this check's row)"
  expect_absent "$slugs" "run jobs describe" "happy path: the job list is read once and no second call is made"
  if [ -d "$scratch" ]; then fail "happy path: the scratch directory survived"; fi
}

# --dry-run is the mode the checklist has the owner try FIRST, on a machine that
# may have no credentials at all: it must print the plan and call NOTHING. Not
# even the installation's project is read, which is why all three logs are empty
# — the guards that read the cloud are not reached.
test_dry_run() {
  local dir=$work/dry
  prepare "$dir"
  run194 "$dir" --dry-run
  expect_status "$status" 0 "dry run: the verdict"
  expect_contains "$out" "FACT dry-run: PASS" "dry run: the row"
  expect_contains "$out" "CHECK 194 RESULT END (exit 0)" "dry run: the end line"
  # The plan is progress and goes to stderr; the block on stdout carries its own
  # row and nothing of the plan.
  expect_contains "$err" "gcloud run jobs list" "dry run: the plan names the job list"
  expect_contains "$err" "fugaro run --repo edgeappinc/fugarosandbox" "dry run: the throwaway run"
  expect_contains "$err" "creds/workflowsecrets/<slug>.json" "dry run: the record it would read"
  expect_contains "$err" "gcloud logging read" "dry run: the service's own lines"
  expect_contains "$err" "the mount goes with the class the service serves" "dry run: what the flip takes"
  expect_contains "$err" "never on a job template" "dry run: the address is not read off a job"
  expect_absent "$out" "fugaro run --repo" "dry run: the plan itself is not the block"
  if [ -s "$dir/logs/gcloud.calls" ]; then fail "dry run: gcloud was called"; fi
  if [ -s "$dir/logs/fugaro.calls" ]; then fail "dry run: fugaro was called"; fi
  if [ -s "$dir/logs/curl.calls" ]; then fail "dry run: curl was called"; fi
  if [ -d "$scratch" ]; then fail "dry run: the scratch directory survived"; fi
}

# The project guard reads the `project:` LINE and not doctor's exit status:
# doctor exits 1 whenever a check of its own failed — no credentials, an expired
# session — and a guard that read the status would stop every run on a machine
# whose only trouble is a check it does not need.
test_the_project_guard_reads_the_line_not_doctors_status() {
  local dir=$work/doctorline
  prepare "$dir"
  run194 "$dir" FAKE_FUGARO_MODE=failing
  expect_status "$status" 0 "doctor's status: the guard reads the line"
  expect_contains "$out" "FACT project-region: PASS" "doctor's status: the installation is the right one"
}

test_project_guard() {
  local dir=$work/otherproject
  prepare "$dir"
  run194 "$dir" FAKE_FUGARO_MODE=other
  expect_status "$status" 1 "other installation: the verdict"
  expect_contains "$out" "FACT aborted: FAIL" "other installation: the guard stopped it"
  expect_contains "$out" "this is not the fugaro-dev installation" "other installation: the reason"
  expect_contains "$out" "never belong" "other installation: the rule"
  # A row the run never reached is INFO and never FAIL: a FAIL in this block
  # says the installation is wrong, and nothing was measured about the record.
  expect_contains "$out" "FACT record: INFO — not reached" "other installation: an unreached row is INFO"
}

test_xtrace_is_refused() {
  local dir=$work/xtrace
  prepare "$dir"
  run194 "$dir" CHECK194_TEST_XTRACE=1
  expect_status "$status" 1 "xtrace: the verdict"
  expect_contains "$out" "FACT xtrace: FAIL" "xtrace: the row"
  expect_contains "$out" "this shell is tracing" "xtrace: the reason"
  if [ -s "$dir/logs/fugaro.calls" ]; then fail "xtrace: a tool was called after the refusal"; fi
}

# A coding agent's session is refused, before anything is read: this check
# launches real runs on the sandbox repositories and is the owner's.
test_an_agent_session_is_refused() {
  local dir=$work/agent
  prepare "$dir"
  run194 "$dir" CHECK194_TEST_AGENT=CLAUDECODE
  expect_status "$status" 1 "agent session: the verdict"
  expect_contains "$out" "FACT agent-session: FAIL" "agent session: the row"
  expect_contains "$out" "CLAUDECODE is set" "agent session: the marker by name"
  expect_contains "$out" "yours to run at your own terminal" "agent session: the rule"
  if [ -s "$dir/logs/gcloud.calls" ]; then fail "agent session: gcloud was called after the refusal"; fi
  if [ -s "$dir/logs/fugaro.calls" ]; then fail "agent session: fugaro was called after the refusal"; fi
}

# The inputs guard: neither repository may be the owner's own workspace, the two
# variables must be two, and a misspelling is refused. None of them is read from
# the cloud, so either spilling this is a mistake in how the owner launched it.
test_the_inputs_guard() {
  local dir=$work/inputs
  prepare "$dir"

  run194 "$dir" CHECK194_REPO=belong/sandbox-one
  expect_contains "$out" "never belong" "the owner's workspace: the reason"

  run194 "$dir" CHECK194_OTHER_REPO=belong/sandbox-two
  expect_contains "$out" "never belong" "the owner's workspace, second repository: the reason"

  run194 "$dir" CHECK194_OTHER_REPO=edgeappinc/fugarosandbox
  expect_contains "$out" "are the same repository" "one repository twice: the reason"

  run194 "$dir" CHECK194_REPO=not-a-repository
  expect_contains "$out" "must be <workspace>/<repository>" "a repository with no workspace: the reason"

  run194 "$dir" CHECK194_ENV_TWO=DEPLOY_TOKEN
  expect_contains "$out" "are the same variable" "one variable twice: the reason"

  run194 "$dir" CHECK194_ENV_ONE=deploy-token
  expect_contains "$out" "must be an upper-case environment variable name" "a lower-case variable: the reason"
}

# A value this check cannot default is refused with the one line that says what
# to export, and it is the ONLY refusal of its kind: the Realtime Database URL
# and the installation's own project name are this machine's, and no argument
# the check could invent would be right.
test_a_config_that_does_not_name_the_installation_is_refused() {
  local dir=$work/noconfig
  prepare "$dir"
  run194 "$dir" CHECK194_CONFIG="$dir/absent.yaml"
  expect_status "$status" 1 "no config: the verdict"
  expect_contains "$out" "no budget.rtdb_url in" "no config: the value it lacks"
  expect_contains "$out" "export CHECK194_CONFIG=" "no config: the line to type"
  if [ -s "$dir/logs/curl.calls" ]; then fail "no config: a record was read anyway"; fi

  # A config that holds the URL and no name: the value the project containers a
  # record names are derived from, and one this check cannot guess — the Fugaro
  # project is `fugaro` and the GCP project is `fugaro-dev`, and a pattern
  # spelled out of the wrong one refuses every container an installation writes.
  cat >"$dir/home/.config/fugaro/projects/fugaro.yaml" <<'CONFIG_EOF'
gcp_project: fugaro-dev
budget:
  rtdb_url: https://fugaro-dev-fake.firebaseio.com
CONFIG_EOF
  run194 "$dir"
  expect_status "$status" 1 "no name: the verdict"
  expect_contains "$out" "no name in" "no name: the value it lacks"
  expect_contains "$out" "not the GCP project" "no name: the distinction"
}

test_a_development_build_is_a_failure() {
  local dir=$work/dev
  prepare "$dir"
  run194 "$dir" FAKE_FUGARO_MODE=dev
  expect_status "$status" 1 "development build: the verdict"
  expect_contains "$out" "FACT fugaro-version: FAIL" "development build: the row"
  expect_contains "$out" "a development build is not the release" "development build: the reason"
}

# A job list that could not be read at all is not the record's business: the slug
# the record is read at comes from the installation's own answer about its
# enrolment and from no job, so the two records are still read — and the rows that
# really did need the list (the mounts, and the second repository's own
# environment) say by name that they could not be, rather than reading mounts off
# a list nobody wrote.
test_a_job_list_that_could_not_be_read_leaves_the_rows_that_need_it_unmeasured() {
  local dir=$work/nojobs
  prepare "$dir"
  run194 "$dir" FAKE_GCLOUD_MODE=jobs-list-fails
  expect_status "$status" 2 "no job list: the verdict"
  expect_contains "$out" "FACT record: PASS" "no job list: the record is read by its slug and not off the list"
  expect_contains "$out" "FACT slug: PASS" "no job list: the slug row, whose cross-check was skipped"
  expect_contains "$out" "gcloud run jobs list exited non-zero" "no job list: the reason"
  expect_contains "$out" "FACT no-mounts: INFO" "no job list: the no-mounts row was not measured"
  expect_contains "$out" "FACT other: INFO" "no job list: the second repository's jobs were not read either"
  expect_absent "$out" "FAIL" "no job list: nothing FAILed — an unmeasured row is INFO"
  expect_contains "$out" "CHECK 194 RESULT END (exit 2)" "no job list: the end line"
  local curls
  curls=$(cat "$dir/logs/curl.calls")
  expect_contains "$curls" "creds/workflowsecrets/edgeappinc-fugarosandbox-0123456789abcdef.json" "no job list: the record under test, at its slug"
  expect_contains "$curls" "creds/workflowsecrets/dimipaun-fugarosandbox-0123456789abcdef.json" "no job list: the second repository's record, at its slug"
}

# A job of the repository that carries NO `fugaro_repo` label is the state of a
# repository served by the installation's shared job-shape job (docs/job-model/),
# and it is not the record's key: the label is a cross-check of the slug the
# installation derives, so its absence leaves that row — and every row read off
# the record — measured.
test_a_job_carrying_no_repo_label_leaves_every_row_measured() {
  local dir=$work/nolabel
  prepare "$dir"
  run194 "$dir" FAKE_GCLOUD_MODE=no-repo-label
  expect_status "$status" 0 "no label: the verdict"
  expect_contains "$out" "FACT record: PASS" "no label: the record was read by its slug"
  expect_contains "$out" "FACT other: PASS" "no label: the second repository's record was read too"
  expect_contains "$out" "FACT slug: PASS" "no label: the slug row passes on the derived slug alone"
  expect_contains "$out" "No job of the repository carries a 'fugaro_repo' label to cross-check it against" "no label: the row says which cross-check was not made"
  expect_absent "$out" "FAIL" "no label: nothing FAILed"
}

# The cross-check itself: a job whose `fugaro_repo` label is NOT the slug the
# installation derives is two answers about one repository, and neither may be
# preferred silently — a job carrying another repository's slug is one a run of
# that repository lands on, which is a finding about the installation.
test_a_job_label_that_is_not_the_derived_slug_is_a_failure() {
  local dir=$work/wronglabel
  prepare "$dir"
  run194 "$dir" FAKE_GCLOUD_MODE=wrong-repo-label
  expect_status "$status" 1 "wrong label: the verdict"
  expect_contains "$out" "FACT slug: FAIL" "wrong label: the row"
  expect_contains "$out" "writes 'fugaro_repo: someone-else-0123456789abcdef'" "wrong label: the label it read"
  expect_contains "$out" "task.Slug" "wrong label: the reading the slug comes from"
}

# The same cross-check where the job's FUGARO_REMOTE is not there at all: the
# `fugaro_repo` label is then the only thing that says which repository the job
# serves, so a job whose label carries this repository's readable part and not
# the slug the installation derives is still two answers about one repository —
# a mismatch the comparison reaches only by attributing the job by its label.
test_a_label_that_disagrees_where_the_remote_cannot_be_read_is_a_failure() {
  local dir=$work/wronglabelnoremote
  prepare "$dir"
  run194 "$dir" FAKE_GCLOUD_MODE=wrong-label-no-remote
  expect_status "$status" 1 "wrong label, no remote: the verdict"
  expect_contains "$out" "FACT slug: FAIL" "wrong label, no remote: the row"
  expect_contains "$out" "writes 'fugaro_repo: edgeappinc-fugarosandbox-ffffffffffffffff'" "wrong label, no remote: the label it read"
}

# A job of ANOTHER repository whose readable name merely EXTENDS this one's is
# not this repository's job, whatever its label begins with:
# `edgeappinc/fugarosandbox` and `edgeappinc/fugarosandbox-2` share a prefix, and
# reading the second's job as the first's would FAIL the first's slug row and
# read the second repository's jobs as this one's.
test_a_job_of_a_prefix_overlapping_repository_is_not_this_one() {
  local dir=$work/prefixoverlap
  prepare "$dir"
  run194 "$dir" FAKE_GCLOUD_MODE=prefix-overlap-label
  expect_status "$status" 0 "prefix overlap: the verdict"
  expect_contains "$out" "FACT slug: PASS" "prefix overlap: the row"
  expect_contains "$out" "what a job of the repository writes as its 'fugaro_repo' label" "prefix overlap: the label read is the repository's own"
  expect_absent "$out" "fugarosandbox-2-0123456789abcdef" "prefix overlap: the other repository's label is in no row"
  expect_absent "$out" "FAIL" "prefix overlap: the other repository's job was not read as this one's"
}

# The record is READ and never written, and it is read at the key `fugaro update
# --repo` wrote it under — the repository's own SLUG, which is the `fugaro_repo`
# label of its jobs — never at a path spelled out of the repository's name. (The
# happy path asserts the slugs it reads; this one asserts what it never spells.)
test_the_record_is_never_read_at_a_name_shaped_path() {
  local dir=$work/slug
  prepare "$dir"
  run194 "$dir" FAKE_REPOS=acme/sandbox-one,acme/sandbox-two \
    CHECK194_REPO=acme/sandbox-one CHECK194_OTHER_REPO=acme/sandbox-two
  local curls
  curls=$(cat "$dir/logs/curl.calls")
  expect_contains "$curls" "creds/workflowsecrets/acme-sandbox-one-0123456789abcdef.json" "the record: the repository under test, at its slug"
  expect_contains "$curls" "creds/workflowsecrets/acme-sandbox-two-0123456789abcdef.json" "the record: the second repository, at its slug"
  expect_absent "$curls" "creds/workflowsecrets/acme-sandbox-one.json" "the record: never at a name-shaped path"
  expect_absent "$curls" "-X " "the record: nothing was written to the database"
}

# The red this task exists for: a repository served by the installation's SHARED
# job and by no job of its own.
#
# Every repository runs on the shared job its profile serves (docs/job-model/),
# and such a job carries `fugaro_profile`/`fugaro_entry` and neither a
# `fugaro_repo` label nor a repository's remote. A check that read a record's
# key off that label therefore measured nothing for such a repository: it
# reported the second repository's row INFO and never read its record, when the
# record is there and the slug that keys it is exactly what the installation
# derives from the provider and the canonical name (task.Slug).
test_a_second_repository_with_no_job_of_its_own_is_read_by_its_slug() {
  local dir=$work/sharedjob
  prepare "$dir"
  run194 "$dir" FAKE_GCLOUD_MODE=shared-job
  expect_status "$status" 0 "shared job: the verdict"
  expect_contains "$out" "FACT record: PASS" "shared job: the record was read without a job of the repository's own"
  expect_contains "$out" "FACT no-mounts: PASS" "shared job: the jobs a run can land on were read"
  expect_contains "$out" "FACT other: PASS" "shared job: the second repository's record was read"
  expect_absent "$out" "FACT other: INFO" "shared job: the second repository's row is measured, not unmeasured"
  expect_absent "$out" "carries its 'fugaro_repo' label" "shared job: no row asks for a label a shared job never carries"
  expect_absent "$out" "FAIL" "shared job: no row FAILed"
  local curls
  curls=$(cat "$dir/logs/curl.calls")
  expect_contains "$curls" "creds/workflowsecrets/edgeappinc-fugarosandbox-0123456789abcdef.json" "shared job: the repository under test at its slug"
  expect_contains "$curls" "creds/workflowsecrets/dimipaun-fugarosandbox-0123456789abcdef.json" "shared job: the second repository at its slug"
}

# The slugs come from `fugaro project repos status --json`, whose exit status is
# nonzero whenever a row blocking a launch fails — which is a state of the
# ENROLMENT and not of the read: the document is printed all the same, and a
# check that took the status for the answer would report every slug unread on an
# installation with one misconfigured repository.
test_the_slugs_survive_a_status_that_exits_nonzero() {
  local dir=$work/statusnonzero
  prepare "$dir"
  run194 "$dir" FAKE_FUGARO_MODE=repos-status-nonzero
  expect_status "$status" 0 "nonzero status: the verdict"
  expect_contains "$out" "FACT record: PASS" "nonzero status: the record was still read"
  expect_contains "$out" "FACT other: PASS" "nonzero status: the second record too"
}

# A `project repos status` that does not answer at all: no slug is known, so the
# rows that name a record say so and name the command that reads one, rather than
# spelling a key out of the repository's name.
test_an_enrolment_that_could_not_be_read_leaves_the_slug_rows_unmeasured() {
  local dir=$work/norepos
  prepare "$dir"
  run194 "$dir" FAKE_FUGARO_MODE=repos-status-fails
  expect_status "$status" 2 "no enrolment: the verdict"
  expect_contains "$out" "FACT slug: INFO" "no enrolment: the slug row"
  expect_contains "$out" "FACT record: INFO" "no enrolment: the record row"
  expect_contains "$out" "fugaro project repos status --json" "no enrolment: the command that answers it"
  expect_contains "$out" "FACT other: INFO" "no enrolment: the second repository's row"
  expect_absent "$out" "FAIL" "no enrolment: nothing FAILed — an unmeasured row is INFO"
  if [ -s "$dir/logs/curl.calls" ]; then fail "no enrolment: a record was read anyway"; fi
}

test_a_record_that_is_not_there_is_unmeasured() {
  local dir=$work/norecord
  prepare "$dir"
  run194 "$dir" FAKE_CURL_MODE=record-missing
  expect_status "$status" 2 "no record: the verdict"
  expect_contains "$out" "FACT record: INFO" "no record: the row"
  expect_contains "$out" "the record is not there (HTTP 404)" "no record: the reason"
  expect_contains "$out" '"fugaro update" has not run since' "no record: the fix"
  # Nothing is launched off a record nobody read: every run costs the sandbox
  # repository a commit and a pull request.
  local calls
  calls=$(cat "$dir/logs/fugaro.calls")
  expect_absent "$calls" "fugaro run " "no record: no run was launched"
  expect_contains "$out" "FACT served: INFO" "no record: the served row was not measured"
}

test_a_record_that_could_not_be_read_names_the_status_and_the_path() {
  local dir=$work/badrecord
  prepare "$dir"
  run194 "$dir" FAKE_CURL_MODE=record-unreadable
  expect_status "$status" 2 "unreadable record: the verdict"
  expect_contains "$out" "the record could not be read (HTTP 500)" "unreadable record: the status"
  expect_contains "$out" "creds/workflowsecrets/edgeappinc-fugarosandbox-0123456789abcdef.json" "unreadable record: the path"
}

# The record's shape is CLOSED and that is the reading of G18: every member of
# it is a NAME, so a member this release does not model is one that could hold a
# workflow secret's value — a FAIL and never a shrug, at the top of the record
# and inside an entry alike.
test_a_record_with_a_key_this_release_does_not_model_is_a_failure() {
  local dir=$work/stray
  prepare "$dir"
  run194 "$dir" FAKE_CURL_MODE=stray-key
  expect_status "$status" 1 "stray key: the verdict"
  expect_contains "$out" "FACT record: FAIL" "stray key: the row"
  expect_contains "$out" "carries key(s) this release does not model: containers" "stray key: the key by name"
  expect_contains "$out" "no field of this record is a credential's value" "stray key: the rule"

  local dir2=$work/strayentry
  prepare "$dir2"
  run194 "$dir2" FAKE_CURL_MODE=stray-entry
  expect_status "$status" 1 "stray entry key: the verdict"
  expect_contains "$out" "carries key(s) this release does not model: value" "stray entry key: the key by name"
}

# D2313 read off the wire: a repository-level secret is accepted and ignored, so
# the record may only ever name the installation's PROJECT container and never
# the repository's own — a record naming the repository's own promises a value
# no run can fetch.
test_a_record_naming_a_repository_container_is_a_failure() {
  local dir=$work/repocont
  prepare "$dir"
  run194 "$dir" FAKE_CURL_MODE=repo-container
  expect_status "$status" 1 "repository container: the verdict"
  expect_contains "$out" "FACT record: FAIL" "repository container: the row"
  expect_contains "$out" "names a container that is not a project secret of this installation" "repository container: the reason"
  expect_contains "$out" "fugaro-project-" "repository container: the shape it must be"
}

test_a_record_naming_no_container_for_one_variable_is_a_failure() {
  local dir=$work/oneenv
  prepare "$dir"
  run194 "$dir" FAKE_CURL_MODE=one-env
  expect_status "$status" 1 "one variable: the verdict"
  expect_contains "$out" "FACT record: FAIL" "one variable: the row"
  expect_contains "$out" "names no container for DEPLOY_TOKEN" "one variable: the variable it lacks"
  expect_contains "$out" "it does name" "one variable: the one it does name"
  expect_contains "$out" "workflow_secrets" "one variable: the allow-list"
  expect_contains "$out" "workflow_secrets.<NAME>.allow_data_to" "one variable: the exact key the allow-list entry is written as"
  expect_contains "$out" "home/.config/fugaro/projects/fugaro.yaml" "one variable: the file the allow-list is read from"
}

# The local config is found the way the CLI finds it (localcfg.UserDir): an
# absolute $XDG_CONFIG_HOME decides the directory and $HOME/.config is only the
# fallback. A check that read $HOME/.config alone reports no budget.rtdb_url on a
# machine that keeps its config under XDG, which is the state every POSIX user
# who sets the variable is in.
test_the_config_is_found_the_way_the_cli_finds_it() {
  local dir=$work/xdg
  prepare "$dir"
  mkdir -p "$dir/xdg/fugaro/projects"
  mv "$dir/home/.config/fugaro/projects/fugaro.yaml" "$dir/xdg/fugaro/projects/fugaro.yaml"
  run194 "$dir" XDG_CONFIG_HOME="$dir/xdg"
  expect_status "$status" 0 "xdg config: the verdict"
  expect_contains "$out" "FACT record: PASS" "xdg config: the installation was read from the XDG config"
  expect_absent "$out" "no budget.rtdb_url" "xdg config: the guard found the URL"

  # The record's FAIL text names the file the allow-list is read from, and it is
  # the same file the check found its own values in.
  mkdir -p "$dir/xdg2/fugaro/projects"
  cat >"$dir/xdg2/fugaro/projects/fugaro.yaml" <<'CONFIG_EOF'
name: fugaro
gcp_project: fugaro-dev
budget:
  rtdb_url: https://fugaro-dev-fake.firebaseio.com
endpoints:
  no_auth: false
CONFIG_EOF
  run194 "$dir" XDG_CONFIG_HOME="$dir/xdg2" FAKE_CURL_MODE=one-env
  expect_status "$status" 1 "xdg config: the verdict with a record naming one variable"
  expect_contains "$out" "xdg2/fugaro/projects/fugaro.yaml" "xdg config: the file the allow-list is read from"
}

test_a_record_naming_one_container_for_both_variables_is_a_failure() {
  local dir=$work/samecont
  prepare "$dir"
  run194 "$dir" FAKE_CURL_MODE=same-container
  expect_status "$status" 1 "same container: the verdict"
  expect_contains "$out" "names the SAME container" "same container: the reason"
  expect_contains "$out" "which is not two secrets" "same container: the rule"
}

# CHECK194_KEEP_SCRATCH is the knob the steps file tells the owner to set to read
# what the check wrote before it goes. A directory kept because it was asked for
# is not one the check failed to remove, so the row reads PASS and the verdict
# stays the reading's own.
test_the_happy_path_with_the_scratch_directory_kept() {
  local dir=$work/keep
  prepare "$dir"
  run194 "$dir" CHECK194_KEEP_SCRATCH=1
  expect_status "$status" 0 "kept scratch: the verdict is the reading's own"
  expect_contains "$out" "FACT scratch-removed: PASS" "kept scratch: the row is not a FAIL"
  expect_contains "$out" "kept on request" "kept scratch: the row says the owner asked for it"
  expect_contains "$out" "CHECK 194 RESULT END (exit 0)" "kept scratch: the end line"
  [ -n "$scratch" ] && [ -d "$scratch" ] || fail "kept scratch: the directory was removed anyway"
}

# A job that still hands a run either variable has not been reached by the flip,
# and the value the run read came out of its own job: the row the whole check
# rests on.
test_a_job_that_still_hands_out_a_variable_is_a_failure() {
  local dir=$work/stillmounts
  prepare "$dir"
  run194 "$dir" FAKE_GCLOUD_MODE=still-mounts
  expect_status "$status" 1 "still mounted: the verdict"
  expect_contains "$out" "FACT no-mounts: FAIL" "still mounted: the row"
  expect_contains "$out" "still hand a run a variable the flip takes away" "still mounted: the reason"
  expect_contains "$out" "Run 'fugaro update', then this check again" "still mounted: the fix"
}

# A value a job carries as plain text is one a mount would never be seen to
# replace: the flip takes the variable out of the job, and a plain one is a job
# that still holds a workflow secret in the only other shape it could.
test_a_plain_value_on_a_job_is_a_failure() {
  local dir=$work/plain
  prepare "$dir"
  run194 "$dir" FAKE_GCLOUD_MODE=plain-value
  expect_status "$status" 1 "plain value: the verdict"
  expect_contains "$out" "FACT no-mounts: FAIL" "plain value: the row"
  expect_contains "$out" "present=DEPLOY_TOKEN|" "plain value: what the job carries"
}

test_a_run_that_did_not_finish_is_a_failure() {
  local dir=$work/failedrun
  prepare "$dir"
  run194 "$dir" FAKE_ROW_STATUS=failed
  expect_status "$status" 1 "failed run: the verdict"
  expect_contains "$out" "FACT served: FAIL" "failed run: the served row"
  expect_contains "$out" "ended 'failed' and opened no pull request" "failed run: the reason"
  expect_contains "$out" "a fetch that did not happen" "failed run: what it means"
}

test_a_launch_that_failed_leaves_the_served_row_unmeasured() {
  local dir=$work/nolaunch
  prepare "$dir"
  run194 "$dir" FAKE_FUGARO_MODE=launch-fails
  expect_status "$status" 2 "no launch: the verdict"
  expect_contains "$out" "FACT served: INFO" "no launch: the served row"
  expect_contains "$out" "exited" "no launch: the launch's own failure"
  expect_contains "$out" "FACT no-mounts: PASS" "no launch: the rows that need no run are still read"
}

# A run whose row names no execution leaves the spec that run ran on unreadable.
# That is NOT the fetch being unmeasurable: the service's own lines for the run
# are the row's evidence, and the spec is read beside them when it is there.
test_a_run_that_names_no_execution_still_reads_the_fetch() {
  local dir=$work/noexecution
  prepare "$dir"
  run194 "$dir" FAKE_ROW_NO_EXECUTION=1
  expect_status "$status" 0 "no execution in the row: the verdict"
  expect_contains "$out" "FACT served: PASS" "no execution in the row: the served row"
  expect_contains "$out" "names no execution" "no execution in the row: the reason"
}

# A read that does not answer is not an execution with no mount: the spec the
# run ran on is not in the file it writes, and the served row says so rather
# than reading an empty document as a spec with nothing in it.
test_an_execution_that_could_not_be_read_is_said_beside_the_fetch() {
  local dir=$work/noexec
  prepare "$dir"
  run194 "$dir" FAKE_GCLOUD_MODE=executions-describe-fails
  expect_status "$status" 0 "no execution: the verdict"
  expect_contains "$out" "FACT served: PASS" "no execution: the served row still reads the service's lines"
  expect_contains "$out" "executions describe" "no execution: the call that failed"
}

# The run finished, the service's lines name both containers — and the execution
# it ran on still holds them. The values it read came out of its own job, so this
# row would be reading a mount as a fetch.
test_an_execution_that_still_hands_out_a_variable_is_a_failure() {
  local dir=$work/execmounts
  prepare "$dir"
  run194 "$dir" FAKE_GCLOUD_MODE=execution-still-mounts
  expect_status "$status" 1 "the execution still mounts: the verdict"
  expect_contains "$out" "FACT served: FAIL" "the execution still mounts: the row"
  expect_contains "$out" "still carries DEPLOY_TOKEN PROJECT_TOKEN" "the execution still mounts: what it holds"
  expect_contains "$out" "reading a mount as a fetch" "the execution still mounts: the rule"
  expect_contains "$out" "FACT no-mounts: PASS" "the execution still mounts: the job templates themselves are clean"
}

# The served row is the service's OWN lines: a run with no workflow-secret line
# of its own, or one naming only one of the record's containers, is a value the
# run did not fetch from the other.
test_a_container_the_record_names_is_not_served_is_a_failure() {
  local dir=$work/oneworkflowline
  prepare "$dir"
  run194 "$dir" FAKE_GCLOUD_MODE=one-workflow-line
  expect_status "$status" 1 "one line: the verdict"
  expect_contains "$out" "FACT served: FAIL" "one line: the row"
  expect_contains "$out" "do NOT name every container" "one line: the reason"
}

# A container served that the record does NOT name is a different container read
# under the same variable (F33: the fetch reads the container the mount read),
# and the row must miss the one the record names all the same.
test_a_container_the_record_does_not_name_is_a_failure() {
  local dir=$work/othercontainer
  prepare "$dir"
  run194 "$dir" FAKE_GCLOUD_MODE=serves-other-container
  expect_status "$status" 1 "another container: the verdict"
  expect_contains "$out" "FACT served: FAIL" "another container: the row"
  expect_contains "$out" "do NOT name every container" "another container: the reason"
}

test_the_run_was_served_nothing() {
  local dir=$work/noaudit
  prepare "$dir"
  run194 "$dir" FAKE_GCLOUD_MODE=no-audit
  expect_status "$status" 1 "no lines: the verdict"
  expect_contains "$out" "FACT served: FAIL" "no lines: the row"
  expect_contains "$out" "do NOT name every container" "no lines: the reason"
}

test_the_service_only_refused() {
  local dir=$work/refused
  prepare "$dir"
  run194 "$dir" FAKE_GCLOUD_MODE=refused-only
  expect_status "$status" 1 "refused only: the verdict"
  expect_contains "$out" "FACT served: FAIL" "refused only: the row"
}

# A log read that does not answer is NOT the service having written no line: a
# row that took a failed read for silence would pass the check on nothing.
test_a_log_read_that_failed_leaves_the_served_row_unmeasured() {
  local dir=$work/logfail
  prepare "$dir"
  run194 "$dir" FAKE_GCLOUD_MODE=log-fails
  expect_status "$status" 2 "log read failed: the verdict"
  expect_contains "$out" "FACT served: INFO" "log read failed: the row"
  expect_contains "$out" "could not be read" "log read failed: the reason"
  expect_contains "$out" "NOT the service having written no line" "log read failed: the distinction"
  expect_contains "$out" "FACT no-mounts: PASS" "log read failed: the rows that need no line are still read"
}

# The plan's "another repository's job is refused them", read where it can be:
# the second repository's own record must name neither the variable the
# per-repository entry admits only to the repository under test, nor a container
# of it.
test_another_repository_whose_record_names_the_per_repository_secret_is_a_failure() {
  local dir=$work/otherrecord
  prepare "$dir"
  run194 "$dir" FAKE_CURL_MODE=other-names-one
  expect_status "$status" 1 "the second record: the verdict"
  expect_contains "$out" "FACT other: FAIL" "the second record: the row"
  expect_contains "$out" "its record names a row for DEPLOY_TOKEN" "the second record: what it names"
  expect_contains "$out" "it is not refused" "the second record: the boundary"
}

test_another_repository_whose_job_carries_the_per_repository_secret_is_a_failure() {
  local dir=$work/otherjob
  prepare "$dir"
  run194 "$dir" FAKE_GCLOUD_MODE=other-mounts
  expect_status "$status" 1 "the second job: the verdict"
  expect_contains "$out" "FACT other: FAIL" "the second job: the row"
  expect_contains "$out" "one of its jobs carries DEPLOY_TOKEN at all" "the second job: what it carries"
}

test_never_belong() {
  local dir=$work/belong
  prepare "$dir"
  run194 "$dir" CHECK194_REPO=belong/whatever
  expect_status "$status" 1 "never belong: the verdict"
  expect_contains "$out" "never belong" "never belong: the rule"
  expect_absent "$out" "curl " "never belong: nothing was read"
}

test_a_missing_tool_stops_before_anything_is_called() {
  local dir=$work/notool
  prepare "$dir"
  # Everything on this test's own PATH EXCEPT python3: the reader is what every
  # document is read with, so the check must stop before it calls any tool at
  # all. The whole PATH and not a handful of commands, because the check's own
  # inputs block runs before its main body: a PATH holding only bash and mktemp
  # would die on `date` in an assignment and never reach the requirement it is
  # being tested for.
  local bin=$dir/minbin d f b
  mkdir -p "$bin"
  for d in ${PATH//:/ }; do
    for f in "$d"/*; do
      b=${f##*/}
      case "$b" in python3 | python3.* | python) continue ;; esac
      if [ -x "$f" ] && [ ! -d "$f" ]; then ln -sf "$f" "$bin/$b" 2>/dev/null || true; fi
    done
  done
  status=0
  env PATH="$bin" HOME="$dir/home" TMPDIR="$dir/tmp" \
    FAKE_LOG_DIR="$dir/logs" FAKE_GCLOUD_STATE="$dir/state" \
    bash "$script" >"$dir/out" 2>"$dir/err" || status=$?
  out=$(cat "$dir/out")
  err=$(cat "$dir/err")
  expect_status "$status" 2 "no python3: the verdict"
  expect_contains "$err" "needs 'python3' on PATH" "no python3: the reason"
  if [ -s "$dir/logs/gcloud.calls" ]; then fail "no python3: gcloud was called"; fi
  if [ -s "$dir/logs/fugaro.calls" ]; then fail "no python3: fugaro was called"; fi
}

# ------------------------------------------------------------------- the shard
# The suite runs in shards in CI (scripts/live_checks_test.go): CHECK_TEST_SHARD
# is "i/n" and CHECK_TEST_ONLY names one case. Without either, everything runs.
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

t test_the_happy_path_with_no_arguments
t test_dry_run
t test_the_project_guard_reads_the_line_not_doctors_status
t test_project_guard
t test_xtrace_is_refused
t test_an_agent_session_is_refused
t test_the_inputs_guard
t test_a_config_that_does_not_name_the_installation_is_refused
t test_a_development_build_is_a_failure
t test_a_job_list_that_could_not_be_read_leaves_the_rows_that_need_it_unmeasured
t test_a_job_carrying_no_repo_label_leaves_every_row_measured
t test_a_job_label_that_is_not_the_derived_slug_is_a_failure
t test_a_label_that_disagrees_where_the_remote_cannot_be_read_is_a_failure
t test_a_job_of_a_prefix_overlapping_repository_is_not_this_one
t test_the_record_is_never_read_at_a_name_shaped_path
t test_a_second_repository_with_no_job_of_its_own_is_read_by_its_slug
t test_the_slugs_survive_a_status_that_exits_nonzero
t test_an_enrolment_that_could_not_be_read_leaves_the_slug_rows_unmeasured
t test_a_record_that_is_not_there_is_unmeasured
t test_a_record_that_could_not_be_read_names_the_status_and_the_path
t test_a_record_with_a_key_this_release_does_not_model_is_a_failure
t test_a_record_naming_a_repository_container_is_a_failure
t test_a_record_naming_no_container_for_one_variable_is_a_failure
t test_a_record_naming_one_container_for_both_variables_is_a_failure
t test_the_happy_path_with_the_scratch_directory_kept
t test_a_job_that_still_hands_out_a_variable_is_a_failure
t test_a_plain_value_on_a_job_is_a_failure
t test_a_run_that_did_not_finish_is_a_failure
t test_a_launch_that_failed_leaves_the_served_row_unmeasured
t test_a_run_that_names_no_execution_still_reads_the_fetch
t test_an_execution_that_could_not_be_read_is_said_beside_the_fetch
t test_an_execution_that_still_hands_out_a_variable_is_a_failure
t test_a_container_the_record_names_is_not_served_is_a_failure
t test_a_container_the_record_does_not_name_is_a_failure
t test_the_run_was_served_nothing
t test_the_service_only_refused
t test_a_log_read_that_failed_leaves_the_served_row_unmeasured
t test_another_repository_whose_record_names_the_per_repository_secret_is_a_failure
t test_another_repository_whose_job_carries_the_per_repository_secret_is_a_failure
t test_never_belong
t test_a_missing_tool_stops_before_anything_is_called

if [ "$failures" -ne 0 ]; then
  echo "check194_test.sh: $failures failure(s)" >&2
  exit 1
fi
echo "check194_test.sh: ok"
