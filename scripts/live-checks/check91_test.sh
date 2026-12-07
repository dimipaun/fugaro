#!/usr/bin/env bash
# Tests for scripts/live-checks/check91.sh, with fake `gcloud`, `fugaro` and
# `curl` on PATH: NOTHING here reaches a cloud, a project or the network, no
# agent runs a live command, and the fake tools record every argument they are
# given so the test can assert that no command ever named anything but the
# sandbox installation's project.
#
# Usage: bash scripts/live-checks/check91_test.sh   (also run by scripts/live_checks_test.go)
set -euo pipefail

here=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
script=$here/check91.sh
# The real `rm`, for the one test that puts a stand-in for it on PATH: everything that is
# not that test's scratch directory is still removed by the real one.
REAL_RM=$(command -v rm || true)
work=$(mktemp -d)
kept=()
cleanup_all() {
  local d
  for d in ${kept[@]+"${kept[@]}"}; do rm -rf "$d" 2>/dev/null || true; done
  if [ -n "${CHECK91_TEST_KEEP:-}" ]; then echo "kept: $work" >&2; else rm -rf "$work"; fi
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
  *) fail "$3: expected to contain '$2'; got: $(printf '%s' "$1" | head -c 600)" ;;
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

# --------------------------------------------------------------------- fakes
write_fake_fugaro() { # dir
  mkdir -p "$1/bin"
  cat >"$1/bin/fugaro" <<'FUGARO_EOF'
#!/usr/bin/env bash
# A stand-in for `fugaro`, for scripts/live-checks/check91.sh's test only.
set -euo pipefail
printf 'fugaro %s\n' "$*" >>"$FAKE_LOG_DIR/fugaro.calls"
case "${1:-}" in
version) echo "fugaro 0.9.6 (test)" ;;
doctor)
  # The project: line is printed by --all only (internal/cli/doctor.go, view.all).
  case " $* " in *" --all "*) ;; *) exit 0 ;; esac
  # Faithful to internal/cli/doctor.go's emitDoctor: the checks first, then the
  # project: line, then secrets: — all on stdout — and exit 1 (ExitUserError) as
  # soon as any check of its own failed, whatever the project: line said. A
  # stand-in that only ever printed the project line and exited 0 would not be
  # the command this guard depends on.
  case "${FAKE_FUGARO_MODE:-ok}" in
  ok) echo "project: fugaro (GCP fugaro-dev, us-east5)" ;;
  other) echo "project: fugaro (GCP someone-else-prod, us-east5)" ;;
  checkfail)
    echo "billing: FAIL (a check that has nothing to do with which installation this is)"
    echo "project: fugaro (GCP fugaro-dev, us-east5)"
    echo "secrets: none stored"
    exit 1
    ;;
  noisy)
    echo "project: fugaro (GCP fugaro-dev, us-east5)"
    echo "secrets: none stored"
    # Everything after the project: line, which is what a `grep -q` at the far
    # end of a pipe stops reading at: enough of it to fill a pipe buffer, so a
    # reader that stops at the match breaks the pipe rather than racing it.
    pad=$(printf 'x%.0s' $(seq 1 300))
    i=0
    while [ "$i" -lt 4000 ]; do
      printf 'check: %s\n' "$pad" || exit 141
      i=$((i + 1))
    done
    ;;
  *) exit 1 ;;
  esac
  ;;
*) exit 1 ;;
esac
FUGARO_EOF
  chmod +x "$1/bin/fugaro"
}

write_fake_gcloud() { # dir
  mkdir -p "$1/bin"
  cat >"$1/bin/gcloud" <<'GCLOUD_EOF'
#!/usr/bin/env python3
"""A stand-in for `gcloud`, for scripts/live-checks/check91.sh's test only.

It keeps a little state in $FAKE_GCLOUD_STATE -- whether the service and the
repository exist -- so the guard, the baseline, the deploy and the Restore see
a project that changes the way a real one would. It never talks to anything.
"""
import os, sys, time

STATE = os.environ["FAKE_GCLOUD_STATE"]
LOG = os.environ["FAKE_LOG_DIR"]
mode = os.environ.get("FAKE_GCLOUD_MODE", "ok")

with open(os.path.join(LOG, "gcloud.calls"), "a") as fh:
    fh.write("gcloud " + " ".join(sys.argv[1:]) + "\n")

args = sys.argv[1:]

# Like the real CLI, a flag a subcommand does not have is an error. EVERY
# subcommand the script calls is listed with the flags it may pass; a call to a
# subcommand that is not here, or with a flag that is not in its list, fails
# with exit 2. A misspelled or invented flag therefore cannot hide in any call.
ALLOWED = {
    ("run", "services", "describe"): ("--project", "--region", "--format"),
    ("run", "services", "list"): ("--project", "--region", "--filter", "--format"),
    ("run", "services", "delete"): ("--project", "--region", "--quiet"),
    ("run", "services", "update"): ("--project", "--region", "--set-env-vars", "--quiet"),
    ("run", "deploy"): ("--project", "--region", "--image", "--no-allow-unauthenticated", "--timeout",
                         "--min-instances", "--max-instances", "--set-env-vars", "--quiet"),
    ("artifacts", "repositories", "create"): ("--project", "--location", "--repository-format", "--description", "--quiet"),
    ("artifacts", "repositories", "delete"): ("--project", "--location", "--quiet"),
    ("artifacts", "repositories", "list"): ("--project", "--location", "--filter", "--format"),
    ("artifacts", "docker", "images", "delete"): ("--project", "--delete-tags", "--quiet"),
    ("artifacts", "docker", "images", "list"): ("--project", "--include-tags", "--format"),
    ("iam", "service-accounts", "list"): ("--project", "--filter", "--format"),
    ("iam", "service-accounts", "get-iam-policy"): ("--flatten", "--format", "--project"),
    ("projects", "get-iam-policy"): ("--flatten", "--format", "--project"),
    ("storage", "buckets", "get-iam-policy"): ("--flatten", "--format", "--project"),
    ("storage", "ls"): (),
    ("storage", "rm"): (),
    ("auth", "list"): ("--filter", "--format"),
    ("auth", "print-identity-token"): (),
    ("builds", "submit"): ("--project", "--config", "--service-account", "--gcs-source-staging-dir"),
}
_key = next((k for k in sorted(ALLOWED, key=len, reverse=True) if tuple(args[:len(k)]) == k), None)
if _key is None:
    sys.stderr.write("ERROR: the fake gcloud does not know this subcommand: %s\n" % " ".join(args))
    sys.exit(2)
for _a in args[len(_key):]:
    if _a.startswith("--") and _a.split("=")[0] not in ALLOWED[_key]:
        sys.stderr.write("ERROR: (gcloud.%s) unrecognized arguments: %s\n" % (".".join(_key), _a))
        sys.exit(2)


def flag(name):
    if name in args:
        return args[args.index(name) + 1]
    for a in args:
        if a.startswith(name + "="):
            return a[len(name) + 1:]
    return ""


def has(name):
    return name in args or any(a.startswith(name + "=") for a in args)


def state(name):
    return os.path.exists(os.path.join(STATE, name))


def touch(name):
    open(os.path.join(STATE, name), "w").close()


def rm(name):
    if os.environ.get("FAKE_GCLOUD_DELETE_FAILS") == "yes":
        return
    try:
        os.remove(os.path.join(STATE, name))
    except FileNotFoundError:
        pass


def describe_fails(kind):
    """Whether this run says the DESCRIBE QUERY itself fails, as a real one does when
    the session's credentials have expired, the API answers with a transient error, or
    the account lacks the permission. It is NOT the same answer as a resource that is
    not there, and the two are told apart by the MESSAGE: a describe of an absent
    resource prints NOT_FOUND (below), anything else is 'the call failed' -- which is
    not evidence of absence, and reading it as absence is how the check would adopt a
    resource it did not create or take back the record of one it did."""
    want = os.environ.get("FAKE_GCLOUD_DESCRIBE_FAILS", "")
    return want == "all" or kind in want.split(",")


def describe_failed(cmd):
    sys.stderr.write("ERROR: (gcloud.%s) UNAVAILABLE: the fake gcloud was told to fail this describe\n" % cmd)
    sys.exit(1)


def describe_absent(cmd):
    # The REAL message of the installed SDK for a service that is not there: no
    # NOT_FOUND token, exit 1. The script reads no message for absence at all;
    # this is here so that a code path that did would fail the test.
    sys.stderr.write("ERROR: (%s) Cannot find service [fugaro-chk91]\n" % cmd.replace("run.services.describe", "gcloud.run.services.describe"))
    sys.exit(1)


def listfails(kind):
    """Whether this run says the list QUERY itself fails, as a real one does when the
    session's credentials have expired or the API answers with a transient error. It is
    not the same answer as an empty list: an empty list is exit 0 and prints nothing,
    which is what a count of 0 is read from."""
    want = os.environ.get("FAKE_GCLOUD_LIST_FAILS", "")
    return want == "all" or kind in want.split(",")


LIST_FAILED = "ERROR: There was a problem refreshing your current auth tokens: the fake gcloud was told to fail this list\n"


# FAKE_GCLOUD_HANG_ON names one call that touches its state and THEN hangs, the
# way a real create/deploy does: the resource is there while the command is
# still running. It is what lets the test look at the ownership records on disk
# while a create is in flight -- the one moment that says whether a record is
# written BEFORE the thing it records.
HANG_ON = os.environ.get("FAKE_GCLOUD_HANG_ON", "")
HANG_SECONDS = 8

if mode == "hang":
    time.sleep(600)

if args[:2] == ["run", "services"] and args[2:3] == ["describe"]:
    # The two describes the step makes AFTER a successful deploy are told apart
    # from the guard's by their --format, so a test can plant a failure in
    # exactly one of them: `url` is the one that reads status.url, `config` the
    # one that reads the container's spec.
    fmt = flag("--format") if has("--format") else ""
    if "status.url" in fmt and describe_fails("url"):
        describe_failed("run.services.describe")
    if "spec.template" in fmt and describe_fails("config"):
        describe_failed("run.services.describe")
    if not state("service"):
        describe_absent("run.services.describe")
    if has("--format"):
        fmt = flag("--format")
        if "status.url" in fmt:
            print("https://fugaro-chk91-fake.a.run.app")
        else:
            print("fugaro-chk91-image-digest")
    sys.exit(0)

if args[:2] == ["run", "services"] and args[2:3] == ["list"]:
    # FAKE_GCLOUD_LIST_FAILS is the Restore's COUNT query failing: it fires once
    # the deploy was attempted, so the existence probes before it still answer.
    if listfails("services") and state("deploy-attempted"):
        sys.stderr.write(LIST_FAILED)
        sys.exit(1)
    # FAKE_GCLOUD_PROBE_FAILS: the EXISTENCE probe (the list filtered to one
    # name) fails. `services` fails every such list before anything was made;
    # `after-deploy` fails only the FIRST one after a deploy was attempted, the
    # probe that decides whether a failed deploy left a service behind (the
    # Restore's own count, which comes later, still answers).
    probe = os.environ.get("FAKE_GCLOUD_PROBE_FAILS", "").split(",")
    if "services" in probe or ("after-deploy" in probe and state("deploy-attempted") and not state("probe-failed")):
        if "services" not in probe:
            touch("probe-failed")
        sys.stderr.write(LIST_FAILED)
        sys.exit(1)
    if os.environ.get("FAKE_GCLOUD_LIST_GARBAGE") == "services":
        print("some-other-service")
        sys.exit(0)
    if state("service"):
        print("fugaro-chk91")
    sys.exit(0)

if args[:2] == ["run", "services"] and args[2:3] == ["delete"]:
    # FAKE_GCLOUD_MARK names a file this call touches as it starts, and
    # FAKE_GCLOUD_DELETE_SLEEP makes it take its time over the delete: both are
    # how the test finds the run in the middle of its CLEANUP and sends the
    # second signal there. The state is removed after the sleep, so a test that
    # interrupts the deletion sees a delete that really did happen.
    mark = os.environ.get("FAKE_GCLOUD_MARK")
    if mark:
        # A LINE, not an empty file: the test waits for this file to be
        # non-empty, so a zero-byte touch would never be seen and the wait would
        # run to its full budget instead of breaking the moment the delete
        # starts.
        with open(mark, "a") as fh:
            fh.write("delete\n")
    if os.environ.get("FAKE_GCLOUD_DELETE_SLEEP"):
        time.sleep(float(os.environ["FAKE_GCLOUD_DELETE_SLEEP"]))
    rm("service")
    sys.exit(0)

if args[:2] == ["run", "services"] and args[2:3] == ["update"]:
    touch("service")
    sys.exit(0)

if args[:2] == ["run", "deploy"]:
    # `yes` fails and makes NOTHING (a deploy refused before it started); `after`
    # makes the service and THEN fails, which is the shape the ownership record
    # exists for -- the service is there and is being billed, and a run that
    # took its record back would leave it behind for good.
    touch("deploy-attempted")
    if os.environ.get("FAKE_GCLOUD_DEPLOY_FAILS") == "yes":
        sys.stderr.write("ERROR: (gcloud.run.deploy) the fake gcloud was told to fail this deploy\n")
        sys.exit(1)
    touch("service")
    if os.environ.get("FAKE_GCLOUD_DEPLOY_FAILS") == "after":
        sys.stderr.write("ERROR: (gcloud.run.deploy) the fake gcloud was told to fail this deploy AFTER making the service\n")
        sys.exit(1)
    print("Deploying container to Cloud Run service [fugaro-chk91]... done.")
    if HANG_ON == "deploy":
        time.sleep(HANG_SECONDS)
    sys.exit(0)

if args[:2] == ["artifacts", "repositories"] and args[2:3] == ["create"]:
    # `yes` fails and makes nothing; `after` makes the repository and THEN fails,
    # the twin of the deploy's `after` above: the repository is this run's and
    # the record of it has to stay so the Restore deletes it.
    if os.environ.get("FAKE_GCLOUD_CREATE_FAILS") == "yes":
        sys.stderr.write("ERROR: (gcloud.artifacts.repositories.create) the fake gcloud was told to fail this create\n")
        sys.exit(1)
    touch("repo")
    if os.environ.get("FAKE_GCLOUD_CREATE_FAILS") == "after":
        sys.stderr.write("ERROR: (gcloud.artifacts.repositories.create) the fake gcloud was told to fail this create AFTER making the repository\n")
        sys.exit(1)
    if HANG_ON == "repo-create":
        time.sleep(HANG_SECONDS)
    sys.exit(0)

# FAKE_GCLOUD_AR_SWALLOWS is an Artifact Registry outage the way the real
# `artifacts repositories list` meets it: on an HTTP 5xx it logs a WARNING on
# stderr, prints NOTHING and exits 0 (googlecloudsdk command_lib/artifacts/util.py,
# ListLocationRepos). `probe` swallows every repository list; `restore` swallows
# those after the deploy was attempted -- the Restore's count -- and fails the
# repository delete in the same outage, so the repository is still there.
AR_SWALLOWS = os.environ.get("FAKE_GCLOUD_AR_SWALLOWS", "")


def ar_down():
    return AR_SWALLOWS == "probe" or (AR_SWALLOWS == "restore" and state("deploy-attempted"))


if args[:2] == ["artifacts", "repositories"] and args[2:3] == ["delete"]:
    if ar_down():
        sys.stderr.write("ERROR: (gcloud.artifacts.repositories.delete) HttpError 503: the fake gcloud was told Artifact Registry is down\n")
        sys.exit(1)
    rm("repo")
    sys.exit(0)

if args[:2] == ["artifacts", "repositories"] and args[2:3] == ["list"]:
    if (listfails("repositories") and state("deploy-attempted")) or "repositories" in os.environ.get("FAKE_GCLOUD_PROBE_FAILS", "").split(","):
        sys.stderr.write(LIST_FAILED)
        sys.exit(1)
    if ar_down():
        sys.stderr.write("WARNING: Failed to list repositories for project fugaro-dev, location us-east5: HttpError 503\n")
        sys.exit(0)
    if os.environ.get("FAKE_GCLOUD_LIST_GARBAGE") == "repositories":
        print("projects/fugaro-dev/locations/us-east5/repositories/some-other-repo")
        sys.exit(0)
    # The project's repositories, and the --filter applied to them the way gcloud
    # applies `name~REGEX` (a regular-expression SEARCH on the full resource name),
    # so a filter that lost its `$` anchor matches FAKE_GCLOUD_EXTRA_REPOS's
    # prefix-named neighbours (fugaro-chk91-old) and is caught.
    names = ["fugaro-chk91"] if (state("repo") or os.environ.get("FAKE_GCLOUD_REPO_EXISTS") == "yes") else []
    names += os.environ.get("FAKE_GCLOUD_EXTRA_REPOS", "").split()
    full = ["projects/fugaro-dev/locations/us-east5/repositories/" + n for n in names]
    filt = flag("--filter") if has("--filter") else ""
    if filt:
        if not filt.startswith("name~"):
            sys.stderr.write("ERROR: the fake gcloud only knows the name~REGEX repository filter, not: %s\n" % filt)
            sys.exit(2)
        import re
        full = [n for n in full if re.search(filt[len("name~"):], n)]
    # `artifacts repositories list --format='value(name)'` prints the SHORT id on
    # the installed SDK: the real run of 2026-12-06 read `fugaro-base` for a
    # repository whose full path the filter names. A fake that printed the full
    # path (as this one did) hid a script that compared the two literally. The
    # short name is the default here; FAKE_GCLOUD_REPO_LIST_FULL=yes keeps the
    # full-path shape covered.
    listed = full if os.environ.get("FAKE_GCLOUD_REPO_LIST_FULL") == "yes" else [n.rsplit("/", 1)[1] for n in full]
    for n in listed:
        print(n)
    sys.exit(0)

if args[:2] == ["artifacts", "docker"] and args[2:3] == ["images"]:
    if args[3:4] == ["delete"]:
        rm("image")
        sys.exit(0)
    if args[3:4] == ["list"]:
        if listfails("images"):
            sys.stderr.write(LIST_FAILED)
            sys.exit(1)
        # A list against a repository that is not there is NOT_FOUND for the real CLI: it
        # exits non-zero with the error on stderr and prints nothing. The Restore's image
        # count is the one query that meets this -- the repository is deleted just before
        # it -- so this is the fake's way of saying the run has to survive it.
        if not state("repo") and os.environ.get("FAKE_GCLOUD_REPO_EXISTS") != "yes":
            sys.stderr.write("ERROR: (gcloud.artifacts.docker.images.list) NOT_FOUND: Repository not found\n")
            sys.exit(1)
        if state("image"):
            print("us-east5-docker.pkg.dev/fugaro-dev/fugaro-chk91/fugaro-chk91:chk91")
    sys.exit(0)

if args[:2] == ["iam", "service-accounts"]:
    # The installation's build accounts. FAKE_GCLOUD_BUILD_SAS is a space-separated
    # list of account ids ("none" for no account at all); the default is one.
    ids = os.environ.get("FAKE_GCLOUD_BUILD_SAS", "fugaro-b-sandbox-abc123").split()
    ids = [] if ids == ["none"] else ids
    if args[2:3] == ["list"]:
        f = flag("--filter")
        if f.startswith("email="):
            want = f[len("email="):]
            if want.split("@")[0] in ids or want.startswith("fugaro-b-"):
                print(want)
            sys.exit(0)
        for i in ids:
            print(i + "@fugaro-dev.iam.gserviceaccount.com")
        sys.exit(0)

if args[:2] == ["auth", "list"]:
    print(os.environ.get("FAKE_GCLOUD_ACCOUNT", "owner@example.com"))
    sys.exit(0)

IAM_READS = (["projects", "get-iam-policy"], ["storage", "buckets", "get-iam-policy"],
             ["iam", "service-accounts", "get-iam-policy"])
iam_read = next((r for r in IAM_READS if args[:len(r)] == r), None)
if iam_read:
    # Like the real commands, a flag the subcommand does not have is an error: the
    # three policy reads are plain `get` commands and take only --flatten, --format
    # and --project. `--filter` is NOT among them for the storage one (it is not a
    # list command), and a script that passed it would stop on every real run.
    for a in args[len(iam_read) + 1:]:
        if a.startswith("--") and a.split("=")[0] not in ("--flatten", "--format", "--project"):
            sys.stderr.write("ERROR: (gcloud.%s) unrecognized arguments: %s\n" % (".".join(iam_read), a))
            sys.exit(2)
    # Each read can be made to fail on its own (FAKE_GCLOUD_POLICY_FAILS fails the
    # project and the bucket together, the way it always did).
    kind = {"projects": "PROJECT", "storage": "BUCKET", "iam": "SA"}[iam_read[0]]
    if os.environ.get("FAKE_GCLOUD_POLICY_FAILS") == "yes" and kind != "SA" or os.environ.get("FAKE_GCLOUD_%s_POLICY_FAILS" % kind) == "yes":
        sys.stderr.write("ERROR: (gcloud.get-iam-policy) PERMISSION_DENIED: the fake gcloud was told to fail this read\n")
        sys.exit(1)
    member = "serviceAccount:" + os.environ.get("FAKE_GCLOUD_POLICY_SA", "fugaro-b-sandbox-abc123@fugaro-dev.iam.gserviceaccount.com")
    if kind == "SA":
        # Who may act as the build account: FAKE_GCLOUD_ACTAS=no -> nobody.
        if os.environ.get("FAKE_GCLOUD_ACTAS", "yes") == "yes":
            print("roles/iam.serviceAccountUser,user:" + os.environ.get("FAKE_GCLOUD_ACCOUNT", "owner@example.com"))
        print("roles/iam.serviceAccountUser,user:somebody-else@example.com")
        for line in os.environ.get("FAKE_GCLOUD_SA_EXTRA", "").split(";"):
            if line:
                print(line)
        sys.exit(0)
    if kind == "PROJECT":
        roles = os.environ.get("FAKE_GCLOUD_PROJECT_ROLES", "roles/artifactregistry.writer roles/logging.logWriter")
    else:
        roles = os.environ.get("FAKE_GCLOUD_BUCKET_ROLES", "roles/storage.objectViewer")
    for r in roles.split():
        print(r + "," + member)
    # Extra "role,member[,condition]" lines, ';'-separated (the project owner's own roles).
    if kind == "PROJECT":
        for line in os.environ.get("FAKE_GCLOUD_PROJECT_EXTRA", "").split(";"):
            if line:
                print(line)
    # Another account holding everything: the script must pick out ITS account.
    for r in ("roles/owner", "roles/artifactregistry.writer", "roles/storage.objectViewer", "roles/logging.logWriter"):
        print(r + ",serviceAccount:other-account@fugaro-dev.iam.gserviceaccount.com")
    sys.exit(0)

if args[:1] == ["builds"]:
    # The source is uploaded before the build runs, so an object is in the
    # staging bucket from that moment on — that is what the Restore's
    # staged-source removal has to clean up. A build that FAILED has uploaded
    # its source too: the failure the owner hit (a build identity with no read
    # grant on the object) happens after the upload, so the fake stages the
    # source on both paths.
    touch("staged")
    # Keep the build config this build was given, for the test to read.
    cfg = flag("--config")
    if cfg and os.path.exists(cfg):
        open(os.path.join(LOG, "build.config"), "w").write(open(cfg).read())
    if os.environ.get("FAKE_GCLOUD_BUILD_FAIL") == "yes":
        # What the real gcloud prints when the build cannot read its source,
        # plus an authorization header, which is exactly the kind of run the
        # block must not carry: the excerpt is filtered before it goes in.
        print("Uploading tarball of [.) to [gs://fugaro-dev_cloudbuild/source/1.tgz]")
        sys.stderr.write("ERROR: (gcloud.builds.submit) INVALID_ARGUMENT: could not resolve source: "
                         "googleapi: Error 403: 49183284111-compute@developer.gserviceaccount.com does not "
                         "have storage.objects.get access to the Google Cloud Storage object. "
                         "Permission 'storage.objects.get' denied on resource "
                         "(or it may not exist).\n")
        # The shapes a build's error really carries, all of them fakes: a
        # Bearer header, a Basic one (base64, so it does not even look like a
        # secret), and the two OAuth fields the token endpoints answer with.
        # Every one of them must be gone from the row before it is printed.
        sys.stderr.write("authorization: Bearer FAKE-NOT-A-REAL-CREDENTIAL-9d3f\n")
        sys.stderr.write("Authorization: Basic RkFLRS1OT1QtQS1SRUFMLUJFQVJFUg==\n")
        sys.stderr.write("client_secret=FAKE-NOT-A-REAL-CLIENT-SECRET-4b21\n")
        sys.stderr.write("refresh_token: FAKE-NOT-A-REAL-REFRESH-TOKEN-7c05\n")
        sys.exit(1)
    touch("image")
    print("BUILD SUCCESS")
    sys.exit(0)

if args[:1] == ["storage"]:
    op = args[1] if len(args) > 1 else ""
    target = args[-1]
    if op == "ls" and target.rstrip("/") == "gs://fugaro-dev_cloudbuild":
        # The installation's own staging bucket, which this check never creates:
        # the probe decides whether the build can be given a prefix of its own.
        if os.environ.get("FAKE_GCLOUD_NO_STAGING_BUCKET") == "yes":
            sys.stderr.write("ERROR: One or more URLs matched no objects.\n")
            sys.exit(1)
        print("gs://fugaro-dev_cloudbuild/source/")
        sys.exit(0)
    if op == "ls":
        if state("staged"):
            print(target + "chk91-source.tar.gz")
            sys.exit(0)
        # What the real CLI does for a prefix with nothing under it: a non-zero
        # exit and this line on stderr. The script reads the MESSAGE, not the
        # status, to tell "gone" from "could not be read".
        sys.stderr.write("ERROR: One or more URLs matched no objects.\n")
        sys.exit(1)
    if op == "rm":
        rm("staged")
        sys.exit(0)
    sys.exit(1)

if args[:2] == ["auth", "print-identity-token"]:
    print("FAKE-IDENTITY-TOKEN-FOR-TESTS-NOT-A-CREDENTIAL")
    sys.exit(0)

sys.exit(1)
GCLOUD_EOF
  chmod +x "$1/bin/gcloud"
}

write_fake_rm() { # dir
  # A stand-in for `rm` that refuses to remove a DIRECTORY, the way a real `rm -rf` fails
  # on a scratch directory it cannot remove (a read-only parent, a file its owner cannot
  # unlink). Only the scratch directory is a directory here, so every other removal the run
  # makes still happens.
  mkdir -p "$1/bin"
  cat >"$1/bin/rm" <<RM_EOF
#!/usr/bin/env bash
# A stand-in for \`rm\`, for scripts/live-checks/check91_test.sh only: it never removes a
# directory. Everything else is the real \`rm\`.
set -euo pipefail
for a in "\$@"; do
  if [ -d "\$a" ]; then
    echo "rm: cannot remove '\$a': Operation not permitted" >&2
    exit 1
  fi
done
exec "$REAL_RM" "\$@"
RM_EOF
  chmod +x "$1/bin/rm"
}

# A stand-in for `rm` that refuses to remove the credential FILE the run writes
# its minted identity token into, and removes everything else. The run's own
# `rm -f "$AUTH_CONF" || true` records nothing by itself, so this is the case
# where a live bearer token is left behind — inside the scratch directory, which
# a Restore count that is not 0 keeps on purpose.
write_fake_rm_conf() { # dir
  mkdir -p "$1/bin"
  cat >"$1/bin/rm" <<RM_EOF
#!/usr/bin/env bash
# A stand-in for \`rm\`, for scripts/live-checks/check91_test.sh only: it refuses
# the 0600 curl config holding the minted identity token. Everything else is the
# real \`rm\`.
set -euo pipefail
for a in "\$@"; do
  case "\$a" in
  */idt.conf)
    echo "rm: cannot remove '\$a': Operation not permitted" >&2
    exit 1
    ;;
  esac
done
exec "$REAL_RM" "\$@"
RM_EOF
  chmod +x "$1/bin/rm"
}

write_fake_curl() { # dir
  mkdir -p "$1/bin"
  cat >"$1/bin/curl" <<'CURL_EOF'
#!/usr/bin/env python3
"""A stand-in for `curl` (and for the Cloud Run front end), for
scripts/live-checks/check91.sh's test only: no socket is opened."""
import os, sys, time

args = sys.argv[1:]
mode = os.environ.get("FAKE_CURL_MODE", "ok")
STATE = os.environ["FAKE_CURL_STATE"]
LOG = os.environ["FAKE_LOG_DIR"]

with open(os.path.join(LOG, "curl.calls"), "a") as fh:
    fh.write("curl " + " ".join(args) + "\n")

if "-V" in args:
    print("curl 8.5.0 (x86_64) libcurl/8.5.0" + ("" if mode == "no-http2" else " HTTP2"))
    sys.exit(0)


def flag(name, default=""):
    if name in args:
        return args[args.index(name) + 1]
    for a in args:
        if a.startswith(name):
            return a[len(name):]
    return default


def has(name):
    return name in args


out = flag("-o")
fmt = flag("-w")
headers = [args[i + 1] for i, a in enumerate(args) if a == "-H"]
# The credential arrives in an 0600 curl config file, named with --config: a
# token on a command line is visible in `ps` to every user on the machine for
# as long as the process lives, and the hour-long stream would hold it there
# for an hour. The mode is written into the log so the test can assert the file
# really is 0600 as well as out of argv.
conf = flag("--config")
conf_text = ""
if conf:
    try:
        conf_text = open(conf).read()
        with open(os.path.join(LOG, "curl.calls"), "a") as fh:
            fh.write("curl config %s mode=%04o\n" % (conf, os.stat(conf).st_mode & 0o777))
    except OSError as exc:
        with open(os.path.join(LOG, "curl.calls"), "a") as fh:
            fh.write("curl config %s unreadable: %s\n" % (conf, exc))
authed = any(h.lower().startswith("authorization:") for h in headers) \
    or "authorization:" in conf_text.lower()
url = [a for a in args if not a.startswith("-")][-1]
method = flag("-X", "GET")
data = flag("--data-binary", "")
path = url.split("chk91-fake.a.run.app", 1)[-1] or "/"

status, version, uploaded, ttfb, total, body, header_lines = 0, "1.1", 0, 0.11, 0.22, "", []


def emit():
    if "-D" in args and flag("-D") == "-":
        sys.stdout.write("".join(l + "\r\n" for l in header_lines))
    if out and out != "/dev/null":
        with open(out, "w") as fh:
            fh.write(body)
    if fmt:
        text = (fmt.replace("%{http_code}", str(status))
                   .replace("%{size_upload}", str(uploaded))
                   .replace("%{http_version}", version)
                   .replace("%{time_starttransfer}", "%.6f" % ttfb)
                   .replace("%{time_total}", "%.6f" % total))
        sys.stdout.write(text)
    elif not fmt:
        sys.stdout.write(body)


if "-D" in args and flag("-D") == "-":
    if not authed:
        status, header_lines, body = 403, ["HTTP/1.1 403 Forbidden"], ""
        emit()
        sys.exit(0)
    header_lines = ["HTTP/1.1 200 OK", "Content-Type: text/event-stream", "X-Relay: chk91"]
    emit()
    # `timeout` mode: the headers probe is cut by its own --max-time exactly as
    # the body probe is, and the headers it printed on the way are still read.
    sys.exit(28 if mode == "timeout" and "--max-time" in args else 0)

if not authed:
    status, body = 403, ""
    emit()
    sys.exit(0)

if method == "POST" and path.startswith("/echo"):
    n = 0
    if data.startswith("@"):
        n = os.path.getsize(data[1:])
    status, uploaded, version = 200, n, ("1.1" if "--http1.1" in args else "2")
    body = "read %d bytes\n" % n
    # A front end that refuses the HTTP/2 request outright while the HTTP/1.1
    # one is accepted: the two halves of one table, so a row that answered 403
    # must not be printed as a PASS that says "nothing accepted" in it.
    if mode == "h2-refused" and "--http2" in args:
        status, body = 403, "forbidden\n"
        emit()
        sys.exit(0)
    # `timeout` mode: the size above the first one is refused the way a front
    # end refuses it -- a status with a curl that also exits non-zero, which is
    # the row this step exists to record.
    if mode == "timeout" and n >= 2097152:
        status, body = 413, "Request Entity Too Large\n"
        emit()
        sys.exit(56)
    emit()
    sys.exit(0)

if path.startswith("/sse"):
    # A front end that answers the long stream with an error page, at once, and
    # with curl EXITING 0: without --fail an HTTP status is not a failure to
    # curl, so the row this step records has to read the status to tell a
    # completed stream from an error page. The ` after ` in the -w format is the
    # long stream's own, so the headers probe and the unbuffered probe are
    # answered normally.
    if mode == "long-error-page" and fmt and " after " in fmt:
        status, version, body = 403, "1.1", "forbidden\n"
        emit()
        sys.exit(0)
    # A real SSE endpoint writes each event as it happens: the fake does too,
    # one a second, and all at once when the test asks for a burst.
    count = 3
    status, version = 200, "1.1"
    streamed = []
    for i in range(count):
        line = "data: 0.%d\n" % i
        streamed.append(line)
        if out and out != "/dev/null":
            with open(out, "a") as fh:
                fh.write(line)
        elif not out:
            # No -o at all: the body goes to stdout, which is what the
            # unbuffered probe reads. With -o /dev/null the body is DISCARDED,
            # as real curl discards it -- writing it to stdout instead would put
            # the events in front of the -w text the long stream is read from.
            sys.stdout.write(line)
        sys.stdout.flush()
        if mode != "burst":
            time.sleep(1)
    body = "".join(streamed)
    if fmt:
        emit()
    # `timeout` mode ends the way a real curl does: the probe is cut by this
    # check's own --max-time (28), the long stream is cut by the FRONT END (18)
    # however long the cap above it is. The two are told apart by the -w format
    # only the long stream carries.
    if mode == "timeout":
        sys.exit(18 if fmt else 28)
    sys.exit(0)

# GET / -- liveness, and the started= value that makes a cold start checkable.
if mode == "refuse-pre-liveness" and not fmt:
    # The liveness request BEFORE the idle wait: it carries no -w format, and it
    # is the call whose failure is a connection-level one (DNS, refused, its own
    # --max-time) -- a non-zero curl with no output at all. Under `set -e` with
    # no ERR trap that used to end the whole run with curl's exit code and no
    # `cold-start` fact at all.
    sys.stderr.write("curl: (7) Failed to connect\n")
    sys.exit(7)
if mode == "refuse-liveness" and fmt:
    # The request that fails AFTER the idle wait: only the two probes that carry
    # a -w format do, and a front end can answer one with a non-zero curl (a 504,
    # a reset connection) while / answers the earlier calls normally.
    sys.exit(7)
counter = os.path.join(STATE, "instance-calls")
n = 0
try:
    n = int(open(counter).read())
except Exception:
    pass
n += 1
open(counter, "w").write(str(n))
same = mode == "warm" or n == 1
if mode == "error-page" and n > 1:
    # The cold probe answered with an error page, and curl EXITS 0: without
    # --fail an HTTP error is not a failure to curl, so cold.out holds the error
    # page's body and no started= line at all. The first probe (n == 1) is
    # answered normally, so the run gets past its own "is this my image" check
    # and the error lands where it did in the wild: on the measurement.
    status, body = 503, "<html><head><title>503 Service Unavailable</title></head><body>the front end could not reach an instance</body></html>\n"
    emit()
    sys.exit(0)
status, body = 200, "started=2026-10-20T01:00:00Z\n" if same else "started=2026-10-20T02:00:00Z\n"
emit()
sys.exit(0)
CURL_EOF
  chmod +x "$1/bin/curl"
}

# ------------------------------------------------------------------- the runs
run91() { # dir extra-env...
  local dir=$1
  shift
  mkdir -p "$dir/state" "$dir/logs"
  : >"$dir/logs/gcloud.calls"
  : >"$dir/logs/fugaro.calls"
  : >"$dir/logs/curl.calls"
  status=0
  env \
    PATH="$dir/bin:$PATH" HOME="$dir/home" TMPDIR="$dir/tmp" \
    FAKE_LOG_DIR="$dir/logs" FAKE_GCLOUD_STATE="$dir/state" FAKE_CURL_STATE="$dir/state" \
    CHECK91_IDLE_SECONDS=0 CHECK91_PROBE_SECONDS=3 \
    CHECK91_BODY_SIZES="1048576 2097152" \
    ${1+"$@"} \
    bash "$script" >"$dir/out" 2>"$dir/err" || status=$?
  out=$(cat "$dir/out")
  err=$(cat "$dir/err")
  scratch=$(sed -n 's/^.*scratch directory: \([^ ]*\).*/\1/p' "$dir/err" | head -n 1)
}

# start91: the same run as run91, but in the BACKGROUND, for the two tests that
# have to look at a run while it is in the middle of something (the ownership
# record and the interrupt). start_pid is the script's own pid.
start91() { # dir extra-env...
  local dir=$1
  shift
  mkdir -p "$dir/state" "$dir/logs"
  : >"$dir/logs/gcloud.calls"
  : >"$dir/logs/fugaro.calls"
  : >"$dir/logs/curl.calls"
  env \
    PATH="$dir/bin:$PATH" HOME="$dir/home" TMPDIR="$dir/tmp" \
    FAKE_LOG_DIR="$dir/logs" FAKE_GCLOUD_STATE="$dir/state" FAKE_CURL_STATE="$dir/state" \
    CHECK91_IDLE_SECONDS=0 CHECK91_PROBE_SECONDS=3 \
    CHECK91_BODY_SIZES="1048576 2097152" \
    ${1+"$@"} \
    bash "$script" >"$dir/out" 2>"$dir/err" &
  start_pid=$!
}

# wait_for FILE PATTERN TRIES: up to TRIES fifths of a second for PATTERN to
# appear in FILE.
wait_for() {
  local tries=0
  while [ "$tries" -lt "$3" ]; do
    grep -q "$2" "$1" 2>/dev/null && return 0
    sleep 0.2
    tries=$((tries + 1))
  done
  return 1
}

prepare() { # dir
  mkdir -p "$1/home" "$1/tmp" "$1/state"
  write_fake_fugaro "$1"
  write_fake_gcloud "$1"
  write_fake_curl "$1"
}

# --------------------------------------------------------------- the tests
test_dry_run() {
  local dir=$work/dry
  prepare "$dir"
  run91 "$dir" CHECK91_DRY_RUN=1
  expect_status "$status" 0 "dry run"
  expect_contains "$out" "CHECK 91 RESULT" "dry run: the block"
  expect_contains "$out" "FACT fugaro-version: PASS" "dry run: the version"
  expect_contains "$out" "FACT project-region: PASS — fugaro-dev/us-east5" "dry run: the hard-coded project"
  expect_contains "$out" "FACT baseline: PASS" "dry run: the baseline"
  expect_contains "$out" "FACT relay: PASS" "dry run: the relay files"
  expect_contains "$out" "FACT dry-run: PASS" "dry run: the marker fact"
  expect_contains "$out" "FACT restore: PASS — nothing of this check's was created" "dry run: nothing to delete"
  expect_contains "$out" "CHECK 91 RESULT END (exit 0)" "dry run: the end line"

  # Nothing was created, built, deployed or deleted: only describes and the
  # version were called.
  local calls
  calls=$(cat "$dir/logs/gcloud.calls")
  expect_absent "$calls" "repositories create" "dry run: no repository created"
  expect_absent "$calls" "builds submit" "dry run: no build"
  expect_absent "$calls" "run deploy" "dry run: no deploy"
  expect_absent "$calls" "delete" "dry run: nothing deleted"
  # Cleanup.
  [ -n "$scratch" ] || fail "dry run: the script did not say where its scratch directory is"
  if [ -d "$scratch" ]; then fail "dry run: the scratch directory $scratch survived"; fi
}

test_project_guard() {
  local dir=$work/other
  prepare "$dir"
  run91 "$dir" FAKE_FUGARO_MODE=other CHECK91_DRY_RUN=1
  expect_status "$status" 1 "project guard"
  expect_contains "$err" "not the fugaro-dev installation" "project guard: the stop"
  expect_absent "$(cat "$dir/logs/gcloud.calls")" "create" "project guard: nothing created"
  if [ -d "$scratch" ]; then fail "project guard: the scratch directory survived"; fi
}

# A knob the header advertises and nothing reads is worse than no knob at all:
# a reader — or a test — sets it, gets no effect, and gets no error either. The
# SSE probe's duration is CHECK91_PROBE_SECONDS and the long stream's is the
# relay's SSE_MINUTES, and the header once named a CHECK91_SSE_SECONDS that
# neither the script nor this test ever mentions.
test_every_advertised_knob_is_read() {
  local name reads
  local knobs
  knobs=$(sed -n '1,60p' "$script" | grep -o 'CHECK91_[A-Z_]*' | sort -u)
  if [ -z "$knobs" ]; then
    fail "the header advertises no CHECK91_ knob at all, so this test reads nothing"
    return
  fi
  for name in $knobs; do
    # The READ, not a mention: every knob the header names appears in that
    # comment three or four times over, so counting plain mentions could never
    # fire for a knob nothing reads — the assertion was vacuous by
    # construction. `${NAME:-` is an expansion, and an expansion cannot be a
    # comment, so a knob with no expansion is a knob with no effect.
    reads=$(grep -cF "\${$name:-" "$script" || true)
    if [ "$reads" -lt 1 ]; then
      fail "$name is advertised in the header and read nowhere in the script (no \${$name:-...} expansion in it)"
    fi
  done
}

# The build runs as the installation's build account, and the grants it needs
# are READ before anything is created. A missing grant is printed as a command
# for the owner and ends the run; the script itself writes no IAM.
test_build_identity_preflight() {
  local dir=$work/buildid calls
  prepare "$dir"
  run91 "$dir" CHECK91_DRY_RUN=1
  expect_status "$status" 0 "build identity: the dry run"
  expect_contains "$err" "BUILD IDENTITY" "build identity: it is printed up front"
  expect_contains "$err" "fugaro-b-sandbox-abc123@fugaro-dev.iam.gserviceaccount.com" "build identity: the account is named"
  expect_contains "$err" "roles/artifactregistry.writer" "build identity: the AR role is listed"
  expect_contains "$err" "roles/storage.objectViewer" "build identity: the bucket role is listed"
  expect_contains "$err" "roles/logging.logWriter" "build identity: the logging role is listed"
  expect_contains "$out" "FACT build-identity: PASS" "build identity: the fact"

  # Missing AR writer and bucket read: the commands are printed, nothing created.
  prepare "$dir/miss"
  run91 "$dir/miss" FAKE_GCLOUD_PROJECT_ROLES="roles/viewer" FAKE_GCLOUD_BUCKET_ROLES=""
  expect_status "$status" 1 "missing grants: the run stops"
  expect_contains "$err" "MISSING GRANTS" "missing grants: said"
  expect_contains "$err" "[per installation fugaro (fugaro-dev), run by YOU] gcloud projects add-iam-policy-binding fugaro-dev --member=serviceAccount:fugaro-b-sandbox-abc123@fugaro-dev.iam.gserviceaccount.com --role=roles/artifactregistry.writer" "missing grants: the AR command"
  expect_contains "$err" "gcloud storage buckets add-iam-policy-binding gs://fugaro-dev_cloudbuild --member=serviceAccount:fugaro-b-sandbox-abc123@fugaro-dev.iam.gserviceaccount.com --role=roles/storage.objectViewer" "missing grants: the bucket command"
  expect_contains "$out" "FACT build-identity: FAIL" "missing grants: the fact"
  calls=$(cat "$dir/miss/logs/gcloud.calls")
  expect_absent "$calls" "repositories create" "missing grants: nothing created"
  expect_absent "$calls" "builds submit" "missing grants: nothing built"
  expect_absent "$calls" "add-iam-policy-binding" "missing grants: the script itself grants nothing"
  expect_absent "$calls" "set-iam-policy" "missing grants: the script itself grants nothing (set)"

  # A policy that cannot be read is not "holds nothing".
  prepare "$dir/unread"
  run91 "$dir/unread" FAKE_GCLOUD_POLICY_FAILS=yes
  expect_status "$status" 1 "unreadable policy: the run stops"
  expect_contains "$err" "cannot be read" "unreadable policy: said"
  expect_absent "$(cat "$dir/unread/logs/gcloud.calls")" "repositories create" "unreadable policy: nothing created"

  # Each policy read stops the run on its own, with its own text.
  prepare "$dir/unread-project"
  run91 "$dir/unread-project" FAKE_GCLOUD_PROJECT_POLICY_FAILS=yes
  expect_status "$status" 1 "unreadable project policy: the run stops"
  expect_contains "$err" "the project's IAM policy cannot be read" "unreadable project policy: said"
  expect_absent "$(cat "$dir/unread-project/logs/gcloud.calls")" "repositories create" "unreadable project policy: nothing created"
  prepare "$dir/unread-bucket"
  run91 "$dir/unread-bucket" FAKE_GCLOUD_BUCKET_POLICY_FAILS=yes
  expect_status "$status" 1 "unreadable bucket policy: the run stops"
  expect_contains "$err" "the staging bucket's IAM policy cannot be read" "unreadable bucket policy: said"
  expect_absent "$(cat "$dir/unread-bucket/logs/gcloud.calls")" "repositories create" "unreadable bucket policy: nothing created"

  # The owner's own right to act as the build account: read, and a "no" is a
  # WARNING with the grant command, not a stop (a grant through a group, folder
  # or organization is not visible in these policies).
  prepare "$dir/actas"
  run91 "$dir/actas" FAKE_GCLOUD_ACTAS=no
  expect_status "$status" 0 "no actAs: the run goes on"
  expect_contains "$err" "WARNING: no iam.serviceAccounts.actAs" "no actAs: a warning"
  expect_contains "$err" "a conditional grant is not counted" "no actAs: the conditional caveat is said"
  expect_contains "$err" "gcloud iam service-accounts add-iam-policy-binding fugaro-b-sandbox-abc123@fugaro-dev.iam.gserviceaccount.com --project=fugaro-dev --member=user:owner@example.com --role=roles/iam.serviceAccountUser" "no actAs: the exact grant is printed"
  expect_absent "$err" "MISSING GRANTS" "no actAs: not a missing-grant stop"
  expect_contains "$(cat "$dir/actas/logs/gcloud.calls")" "builds submit" "no actAs: the build is still submitted"
  expect_contains "$(cat "$dir/actas/logs/gcloud.calls")" "iam service-accounts get-iam-policy fugaro-b-sandbox-abc123@" "actAs: the build account's policy is read"

  # An owner who is a service account: the member is serviceAccount:, matched case-insensitively.
  prepare "$dir/actas-sa"
  run91 "$dir/actas-sa" FAKE_GCLOUD_ACTAS=no FAKE_GCLOUD_ACCOUNT=Runner@fugaro-dev.iam.gserviceaccount.com \
    FAKE_GCLOUD_SA_EXTRA="roles/iam.serviceAccountUser,serviceAccount:runner@fugaro-dev.iam.gserviceaccount.com"
  expect_status "$status" 0 "service-account owner: the run"
  expect_absent "$err" "WARNING: no iam.serviceAccounts.actAs" "service-account owner: found, case-insensitively, no warning"
  prepare "$dir/actas-sa-no"
  run91 "$dir/actas-sa-no" FAKE_GCLOUD_ACTAS=no FAKE_GCLOUD_ACCOUNT=runner@fugaro-dev.iam.gserviceaccount.com
  expect_contains "$err" "--member=serviceAccount:runner@fugaro-dev.iam.gserviceaccount.com --role=roles/iam.serviceAccountUser" "service-account owner: the member is serviceAccount:"

  # serviceAccountAdmin and serviceAccountTokenCreator do not carry actAs; a conditional grant is not counted.
  for role in roles/iam.serviceAccountAdmin roles/iam.serviceAccountTokenCreator; do
    prepare "$dir/actas-${role##*/}"
    run91 "$dir/actas-${role##*/}" FAKE_GCLOUD_ACTAS=no FAKE_GCLOUD_SA_EXTRA="${role},user:owner@example.com"
    expect_contains "$err" "WARNING: no iam.serviceAccounts.actAs" "${role}: does not count as actAs"
  done
  prepare "$dir/actas-cond"
  run91 "$dir/actas-cond" FAKE_GCLOUD_ACTAS=no FAKE_GCLOUD_SA_EXTRA="roles/iam.serviceAccountUser,user:owner@example.com,only-today"
  expect_contains "$err" "WARNING: no iam.serviceAccounts.actAs" "a conditional grant is not counted"

  # The project-owner fallback: roles/owner on the PROJECT satisfies the right.
  prepare "$dir/actas-owner"
  run91 "$dir/actas-owner" FAKE_GCLOUD_ACTAS=no FAKE_GCLOUD_PROJECT_EXTRA="roles/owner,user:owner@example.com"
  expect_status "$status" 0 "project owner: the run"
  expect_absent "$err" "WARNING: no iam.serviceAccounts.actAs" "project owner: roles/owner at project level satisfies the right"
  expect_contains "$(cat "$dir/actas-owner/logs/gcloud.calls")" "projects get-iam-policy fugaro-dev" "project owner: the project policy is read for it"

  # The build account's own policy cannot be read: a NOTE, and the run carries on.
  prepare "$dir/actas-unread"
  run91 "$dir/actas-unread" FAKE_GCLOUD_SA_POLICY_FAILS=yes
  expect_status "$status" 0 "unreadable build-account policy: the run goes on"
  expect_contains "$err" "NOTE: whether your account can act as" "unreadable build-account policy: a NOTE"
  expect_absent "$err" "MISSING GRANTS" "unreadable build-account policy: not a stop"

  # The cleanup note: grants first (with --condition=None), the account last.
  prepare "$dir/cleanup-order"
  run91 "$dir/cleanup-order" FAKE_GCLOUD_BUILD_SAS="fugaro-chk91-build" CHECK91_BUILD_SA=fugaro-chk91-build@fugaro-dev.iam.gserviceaccount.com \
    FAKE_GCLOUD_POLICY_SA=fugaro-chk91-build@fugaro-dev.iam.gserviceaccount.com
  expect_contains "$err" "remove-iam-policy-binding fugaro-dev --member=serviceAccount:fugaro-chk91-build@fugaro-dev.iam.gserviceaccount.com --role=roles/artifactregistry.writer --condition=None" "cleanup: the project binding is removed with --condition=None"
  expect_contains "$err" "and last: gcloud iam service-accounts delete" "cleanup: the account is deleted last"

  # A product account gets the broader-grant warning and the dedicated alternative.
  expect_contains "$(cat "$dir/miss/err")" "WARNING: fugaro-b-sandbox-abc123@" "product account: the broader-grant warning"
  expect_contains "$(cat "$dir/miss/err")" "gcloud iam service-accounts create fugaro-chk91-build --project=fugaro-dev" "product account: the dedicated account is offered"

  # The dedicated account: no warning, and the optional removal is listed at the end.
  prepare "$dir/dedicated"
  run91 "$dir/dedicated" FAKE_GCLOUD_BUILD_SAS="fugaro-b-sandbox-abc123 fugaro-chk91-build" CHECK91_BUILD_SA=fugaro-chk91-build@fugaro-dev.iam.gserviceaccount.com \
    FAKE_GCLOUD_POLICY_SA=fugaro-chk91-build@fugaro-dev.iam.gserviceaccount.com
  expect_status "$status" 0 "dedicated account: the run"
  expect_absent "$err" "WARNING:" "dedicated account: no broader-grant warning"
  expect_contains "$err" "OPTIONAL owner step" "dedicated account: the removal is listed"
  expect_contains "$err" "gcloud iam service-accounts delete fugaro-chk91-build@fugaro-dev.iam.gserviceaccount.com --project=fugaro-dev" "dedicated account: the removal command"
  expect_absent "$(cat "$dir/dedicated/logs/gcloud.calls")" "service-accounts delete" "dedicated account: the script never deletes it"
  expect_contains "$(cat "$dir/dedicated/logs/gcloud.calls")" "--service-account=projects/fugaro-dev/serviceAccounts/fugaro-chk91-build@" "dedicated account: the real build runs as it"

  # No build account: stop with the fix, never fall back to the Compute account.
  prepare "$dir/none"
  run91 "$dir/none" FAKE_GCLOUD_BUILD_SAS=none
  expect_status "$status" 1 "no build account: the run stops"
  expect_contains "$err" "has no build service account" "no build account: said"
  expect_contains "$err" "gcloud iam service-accounts create fugaro-chk91-build --project=fugaro-dev" "no build account: the per-installation fix"
  expect_contains "$err" "per REPOSITORY" "no build account: the per-repository fix is labelled"
  expect_absent "$(cat "$dir/none/logs/gcloud.calls")" "repositories create" "no build account: nothing created"
  expect_absent "$(cat "$dir/none/logs/gcloud.calls")" "builds submit" "no build account: nothing built"

  # Several: the owner picks; a foreign project's account is refused.
  prepare "$dir/many"
  run91 "$dir/many" FAKE_GCLOUD_BUILD_SAS="fugaro-b-a fugaro-b-b"
  expect_status "$status" 1 "several accounts: the run stops"
  expect_contains "$err" "CHECK91_BUILD_SA" "several accounts: the knob is named"
  prepare "$dir/foreign"
  run91 "$dir/foreign" CHECK91_BUILD_SA=x@other-project.iam.gserviceaccount.com
  expect_status "$status" 1 "foreign account: refused"
  expect_contains "$err" "is not a service account of fugaro-dev" "foreign account: said"
}

# The dry run prints what a real run would run and its cleanup, and says what
# needed the network.
test_dry_run_prints_the_plan() {
  local dir=$work/dryplan
  prepare "$dir"
  run91 "$dir" CHECK91_DRY_RUN=1
  expect_status "$status" 0 "dry plan: the run"
  expect_contains "$err" "gcloud artifacts repositories create fugaro-chk91" "dry plan: the create"
  expect_contains "$err" "gcloud builds submit --project=fugaro-dev --config=" "dry plan: the build"
  expect_contains "$err" "--service-account=projects/fugaro-dev/serviceAccounts/fugaro-b-sandbox-abc123@" "dry plan: the build account"
  expect_contains "$err" "gcloud run deploy fugaro-chk91" "dry plan: the deploy"
  expect_contains "$err" "gcloud run services delete fugaro-chk91" "dry plan: the service cleanup"
  expect_contains "$err" "gcloud artifacts repositories delete fugaro-chk91" "dry plan: the repository cleanup"
  expect_contains "$err" "gcloud storage rm -r gs://fugaro-dev_cloudbuild/chk91-source/" "dry plan: the staged source cleanup"
  expect_contains "$err" "needed the network" "dry plan: says which parts needed the network"
  expect_contains "$err" "Local only" "dry plan: says which parts are local"
  expect_absent "$(cat "$dir/logs/gcloud.calls")" "builds submit" "dry plan: nothing was built"
}

# The guard asks one question — does doctor's project: line name fugaro-dev —
# and doctor's exit status is not the answer to it. doctor exits 1 whenever any
# check of its own failed (emitDoctor returns ExitUserError, doctor.go), and
# those checks (billing, IAM, the update check) are unrelated to which
# installation this is, so the guard must read the line doctor printed rather
# than the code it exited with.
test_doctor_failing_its_own_checks_is_not_a_stop() {
  local dir=$work/docfail
  prepare "$dir"
  run91 "$dir" FAKE_FUGARO_MODE=checkfail CHECK91_DRY_RUN=1
  expect_absent "$err" "not the fugaro-dev installation" "doctor failed a check of its own: no false stop on the installation guard"
  expect_contains "$out" "FACT project-region: PASS — fugaro-dev/us-east5" "doctor failed a check of its own: the run went past the guard"
  expect_status "$status" 0 "doctor failed a check of its own: the dry run"
}

# doctor prints its secrets: line right after the project: line, so a guard that
# pipes doctor into `grep -q` closes the pipe on the match: doctor's next write
# fails, it dies on the broken pipe (141), and `set -o pipefail` makes the
# pipeline 141 — a matched line read as a failed check. doctor's output is
# captured here, so nothing closes under it.
test_doctor_output_after_the_project_line_is_not_a_stop() {
  local dir=$work/docpipe
  prepare "$dir"
  run91 "$dir" FAKE_FUGARO_MODE=noisy CHECK91_DRY_RUN=1
  expect_absent "$err" "not the fugaro-dev installation" "doctor still printing after the project line: no false stop"
  expect_contains "$out" "FACT project-region: PASS — fugaro-dev/us-east5" "doctor still printing after the project line: the run went past the guard"
  expect_status "$status" 0 "doctor still printing after the project line: the dry run"
}

test_service_taken() {
  local dir=$work/svc
  prepare "$dir"
  mkdir -p "$dir/state" && : >"$dir/state/service"
  run91 "$dir"
  expect_status "$status" 1 "service taken"
  expect_contains "$err" "already exists in fugaro-dev/us-east5, and it is not this check's" "service taken: the stop"
  expect_absent "$(cat "$dir/logs/gcloud.calls")" "run deploy" "service taken: nothing deployed"
  # Every stop() records WHY in the block, not only on stderr: the block is what
  # the owner pastes back, and a guard stop that left every row reading "FAIL —
  # not reached" with no reason in it is the one thing the block cannot say.
  expect_contains "$out" "FACT aborted: FAIL — fugaro-chk91 already exists" "service taken: the block names what stopped the run"
}

test_repo_taken() {
  local dir=$work/repo
  prepare "$dir"
  run91 "$dir" FAKE_GCLOUD_REPO_EXISTS=yes
  expect_status "$status" 1 "repository taken"
  expect_contains "$err" "never adopts, writes into or deletes a repository it did not create" "repository taken: the stop"
  expect_absent "$(cat "$dir/logs/gcloud.calls")" "repositories create" "repository taken: nothing created"
  expect_absent "$(cat "$dir/logs/gcloud.calls")" "builds submit" "repository taken: nothing pushed"
  # The other half of "never adopts, writes into or deletes": a repository that
  # was already there is not this check's, so the Restore must not name it in a
  # delete either. Asserting only that nothing was created would stay green for
  # a Restore that deletes a repository the run never made.
  expect_absent "$(cat "$dir/logs/gcloud.calls")" "delete" "repository taken: nothing deleted — the repository is not this check's to remove"
}

# The repository list prints the SHORT id on the installed SDK (the real run of
# 2026-12-06 read `fugaro-base`, not the full path its `--filter` regex names).
# A probe that compared the two literally read a repository this run had just
# made as "not there" and stopped at "no registry repository ... to build into":
# this is the Red case for that, and the fake prints the short id by default.
test_a_repository_answers_by_its_short_name() {
  local dir=$work/repo-short
  prepare "$dir"
  run91 "$dir"
  expect_status "$status" 0 "short repository name: the run"
  expect_absent "$err" "no registry repository" "short repository name: the build is not stopped"
  expect_contains "$out" "FACT restore-counts: PASS — services: 0, images: 0, repository: 0" \
    "short repository name: the repository it made is gone"
  expect_contains "$(cat "$dir/logs/gcloud.calls")" "repositories delete fugaro-chk91" \
    "short repository name: the repository it made is deleted"
}

# And the full resource path is the same repository, not an unreadable answer:
# FAKE_GCLOUD_REPO_LIST_FULL=yes keeps that shape covered.
test_a_repository_answers_by_its_full_path_just_the_same() {
  local dir=$work/repo-full
  prepare "$dir"
  run91 "$dir" FAKE_GCLOUD_REPO_LIST_FULL=yes
  expect_status "$status" 0 "full repository path: the run"
  expect_absent "$err" "no registry repository" "full repository path: the build is not stopped"
  expect_contains "$out" "FACT restore-counts: PASS — services: 0, images: 0, repository: 0" \
    "full repository path: the repository it made is gone"
}

test_happy_path() {
  local dir=$work/happy
  prepare "$dir"
  run91 "$dir"
  expect_status "$status" 0 "happy path"
  expect_contains "$out" "FACT service-config: PASS" "happy path: the service configuration"
  expect_contains "$out" "FACT unauthenticated-request: PASS" "happy path: the unauthenticated refusal"
  expect_contains "$out" "FACT cold-start: PASS" "happy path: a cold start (a different instance answered)"
  expect_contains "$out" "FACT stream-unbuffered: PASS" "happy path: the stream is unbuffered"
  expect_contains "$out" "FACT stream-longest: PASS" "happy path: the long stream"
  expect_contains "$out" "FACT body-limit-http1: PASS" "happy path: the HTTP/1.1 body row"
  expect_contains "$out" "FACT body-limit-http2-front-end: PASS" "happy path: the HTTP/2-to-front-end row"
  expect_contains "$out" "FACT http2-end-to-end: INFO — NOT SETTLED" "happy path: U5's open half is stated"
  expect_contains "$out" "FACT restore: PASS" "happy path: the Restore"
  expect_contains "$out" "FACT restore-counts: PASS — services: 0, images: 0, repository: 0" "happy path: the three counts"
  expect_contains "$out" "FACT scratch-removed: PASS" "happy path: the scratch directory went"
  # The credential file holds a minted identity token and lives inside the
  # scratch directory, so its removal is CHECKED rather than assumed from
  # `rm -f ... || true`: on the path where the directory is kept (a Restore
  # count that is not 0) a removal that failed would leave a live token behind.
  expect_contains "$out" "FACT restore-token-file: PASS — the credential file is gone" "happy path: the credential file went"
  expect_contains "$out" "CHECK 91 RESULT END (exit 0)" "happy path: the end line"
  # The deploy is the register's, flag for flag.
  local calls
  calls=$(cat "$dir/logs/gcloud.calls")
  expect_contains "$calls" "--no-allow-unauthenticated --timeout=3600 --min-instances=0 --max-instances=1" "happy path: the deploy flags"
  expect_contains "$calls" "--set-env-vars SSE_MINUTES=59" "happy path: the long stream raises SSE_MINUTES"
  expect_contains "$calls" "run services delete fugaro-chk91" "happy path: the service is deleted"
  expect_contains "$calls" "repositories delete fugaro-chk91" "happy path: the repository is deleted"
  if [ -d "$scratch" ]; then fail "happy path: the scratch directory survived"; fi
}

test_curl_cutting_the_stream() {
  # curl exits 28 when its own --max-time cuts an SSE probe, 18 when the front
  # end cuts the long stream, and 56 on a refused body. All three are what this
  # check exists to MEASURE: unguarded, `set -e` would end the run at the first
  # probe and the last three of U5's numbers would be lost after the 35-minute
  # cold-start wait.
  local dir=$work/truncating
  prepare "$dir"
  run91 "$dir" FAKE_CURL_MODE=timeout
  expect_status "$status" 0 "curl cut the stream: the run completes"
  for fact in stream-unbuffered stream-longest body-limit-http1 body-limit-http2-front-end; do
    expect_absent "$out" "FACT $fact: FAIL — not reached" "curl cut the stream: $fact was reached"
  done
  expect_contains "$out" "FACT stream-unbuffered: PASS" "curl cut the stream: the arrival times are still read"
  # The headers probe is cut by its own --max-time too, and what it printed
  # before that is still what the fact reports.
  expect_contains "$out" "x-relay: chk91" "curl cut the stream: the headers the cut probe printed are read"
  expect_contains "$out" "curl exit 18" "curl cut the stream: the long stream records curl's own exit"
  expect_contains "$out" "curl exit 56" "curl cut the stream: a refused body row records curl's exit"
  expect_contains "$out" "413 2097152 over HTTP/1.1 (curl exit 56)" "curl cut the stream: the refusal is in the row"
  expect_contains "$out" "FACT stream-longest: PASS" "curl cut the stream: the long stream is recorded"
  # Only the refused size is missing from the accepted column: the smaller one
  # was accepted, so the fact still reads PASS with a limit to report.
  expect_contains "$out" "FACT body-limit-http1: PASS — largest accepted: 1048576" "curl cut the stream: the smaller size is the largest accepted"
  expect_contains "$out" "END (exit 0)" "curl cut the stream: the block ends at 0"
}

test_warm_cold_start() {
  local dir=$work/warm
  prepare "$dir"
  run91 "$dir" FAKE_CURL_MODE=warm
  expect_status "$status" 1 "warm cold start"
  expect_contains "$out" "FACT cold-start: FAIL" "warm cold start: the fact"
  expect_contains "$out" "NOT a cold start" "warm cold start: the words"
  # It is still restored: a FAILed fact must not leave the service running.
  expect_contains "$(cat "$dir/logs/gcloud.calls")" "run services delete fugaro-chk91" "warm cold start: still restored"
}

# A cold probe that produced no measurement must not be recorded as one. curl
# without --fail exits 0 on an HTTP error, so an error page from the front end
# leaves cold.out with no started= line in it; the step compared that empty
# `after` with `before`, found them different, and wrote "a DIFFERENT instance
# answered" -- a failed measurement recorded in U5 as the cold start this check
# exists to produce. It is a FAIL with the body quoted back instead.
test_error_page_is_not_a_cold_start() {
  local dir=$work/errpage
  prepare "$dir"
  run91 "$dir" FAKE_CURL_MODE=error-page
  expect_status "$status" 1 "error page: the run"
  expect_contains "$out" "FACT cold-start: FAIL — the cold request came back with no started= line" \
    "error page: the fact says nothing was measured"
  expect_contains "$out" "the front end could not reach an instance" \
    "error page: the body is quoted back rather than inferred"
  expect_absent "$out" "cold-start: PASS" "error page: a failed measurement is not a cold start"
  # The steps after the wait still run, and the service is still restored: the
  # measurement is missing, not the run.
  expect_contains "$out" "FACT stream-unbuffered: PASS" "error page: the stream still ran"
  expect_contains "$(cat "$dir/logs/gcloud.calls")" "run services delete fugaro-chk91" \
    "error page: still restored"
}

test_burst_stream() {
  local dir=$work/burst
  prepare "$dir"
  run91 "$dir" FAKE_CURL_MODE=burst
  expect_status "$status" 1 "burst stream"
  expect_contains "$out" "FACT stream-unbuffered: FAIL" "burst stream: the fact"
  expect_contains "$out" "a burst, not a stream" "burst stream: the words"
}

# A request that fails after the idle wait is a FACT, not the end of the run:
# the two cold-start probes are guarded, so the block still comes back with the
# curl exits in it -- and with the steps after the wait still to run.
test_liveness_probe_failure_is_recorded() {
  local dir=$work/refuse
  prepare "$dir"
  run91 "$dir" FAKE_CURL_MODE=refuse-liveness
  expect_status "$status" 1 "liveness refusal"
  expect_contains "$out" "FACT cold-start: FAIL — a request failed (cold curl exit 7" \
    "liveness refusal: the fact names the curl exits"
  expect_absent "$out" "cold-start: FAIL — not reached" "liveness refusal: the fact was written"
  expect_contains "$out" "END (exit 1)" "liveness refusal: the block still comes back"
}

# The HTTP/2 capability is settled FIRST, before anything is created or spent:
# the body table's second row is meaningless without it, and finding that out
# after the 35-minute cold-start wait and the hour-long stream would waste both.
test_no_http2_curl() {
  local dir=$work/nohttp2
  prepare "$dir"
  run91 "$dir" FAKE_CURL_MODE=no-http2
  expect_status "$status" 1 "no HTTP/2 curl"
  expect_contains "$err" "this curl has no HTTP/2 support" "no HTTP/2 curl: the stop"
  expect_contains "$out" "FACT curl-http2: FAIL" "no HTTP/2 curl: the fact"
  # ... and it is decided before anything was made: no repository, no build, no
  # deploy, so there is nothing for the Restore to delete and nothing spent.
  local calls
  calls=$(cat "$dir/logs/gcloud.calls")
  expect_absent "$calls" "repositories create" "no HTTP/2 curl: no repository created"
  expect_absent "$calls" "builds submit" "no HTTP/2 curl: nothing built"
  expect_absent "$calls" "run deploy" "no HTTP/2 curl: nothing deployed"
  expect_contains "$out" "FACT restore: PASS — nothing of this check's was created" \
    "no HTTP/2 curl: there was nothing to delete"
  if [ -d "$scratch" ]; then fail "no HTTP/2 curl: the scratch directory survived"; fi
}

# `bash -x scripts/live-checks/check91.sh` is a natural thing to reach for on a
# two-hour run, and it is the one way this check's own commands can leak the
# identity token: `tok=$(gcloud auth print-identity-token)` and the printf that
# writes the token into the 0600 curl config file are both traced in full, so
# the trace carries the bearer token twice into stderr -- which is exactly the
# log an owner pastes back. The check turns the trace off at its first line and
# REFUSES a shell that arrived with it on (the flag is in SHELLOPTS/BASHOPTS
# then, and every child this script starts would trace on its own), before
# anything is created or spent.
test_xtrace_is_refused() {
  local dir=$work/xtrace
  mkdir -p "$dir/state" "$dir/logs" "$dir/home" "$dir/tmp"
  write_fake_fugaro "$dir"
  write_fake_gcloud "$dir"
  write_fake_curl "$dir"
  : >"$dir/logs/gcloud.calls"
  : >"$dir/logs/fugaro.calls"
  : >"$dir/logs/curl.calls"
  local st=0
  # The fast knobs are passed even though the guard should stop this run long
  # before it reaches the wait: a test whose only defence against a REGRESSION
  # is a guard that no longer fires must not then sit in the 35-minute idle wait
  # and the hour-long stream. With the guard gone this run goes the whole way
  # and the assertions below fail it, which is what a mutation should produce.
  env PATH="$dir/bin:$PATH" HOME="$dir/home" TMPDIR="$dir/tmp" \
    FAKE_LOG_DIR="$dir/logs" FAKE_GCLOUD_STATE="$dir/state" FAKE_CURL_STATE="$dir/state" \
    CHECK91_IDLE_SECONDS=0 CHECK91_PROBE_SECONDS=3 CHECK91_LONG_SECONDS=3 \
    CHECK91_BODY_SIZES="1048576 2097152" \
    bash -x "$script" >"$dir/out" 2>"$dir/err" || st=$?
  expect_status "$st" 1 "xtrace"
  expect_contains "$(cat "$dir/err")" "+ " "xtrace: the trace really was on"
  expect_contains "$(cat "$dir/err")" "tracing" "xtrace: the message names it"
  expect_contains "$(cat "$dir/out")" "FACT xtrace: FAIL" "xtrace: the fact"
  expect_absent "$(cat "$dir/out")" "CHECK 91 RESULT END (exit 0)" "xtrace: the run did not continue"
  expect_absent "$(cat "$dir/err")" "FAKE-IDENTITY-TOKEN" "xtrace: the trace carries no token"
  # Nothing was created, built or deployed: the guard is decided before the
  # first gcloud call that spends anything.
  local calls
  calls=$(cat "$dir/logs/gcloud.calls")
  expect_absent "$calls" "repositories create" "xtrace: no repository created"
  expect_absent "$calls" "builds submit" "xtrace: nothing built"
  expect_absent "$calls" "run deploy" "xtrace: nothing deployed"
  local sc
  sc=$(sed -n 's/^.*scratch directory: \([^ ]*\).*/\1/p' "$dir/err" | head -n 1)
  if [ -n "$sc" ] && [ -d "$sc" ]; then fail "xtrace: the scratch directory survived the stop"; fi
}

# The staged source is this check's litter in the installation's bucket, and the
# Restore removes it: the build uploads the scratch directory as a tar before it
# runs, and a check that left that tar behind would be leaving something of its
# own in a bucket it does not own.
test_staged_source_is_removed() {
  local dir=$work/staged
  prepare "$dir"
  run91 "$dir"
  expect_status "$status" 0 "staged source: the run"
  local calls
  calls=$(cat "$dir/logs/gcloud.calls")
  expect_contains "$calls" "--gcs-source-staging-dir=gs://fugaro-dev_cloudbuild/chk91-source/" \
    "staged source: the build is given a per-run staging prefix"
  expect_contains "$calls" "builds submit --project=fugaro-dev --config=" "build identity: the build uses the check's own config (CLOUD_LOGGING_ONLY)"
  expect_contains "$calls" "--service-account=projects/fugaro-dev/serviceAccounts/fugaro-b-sandbox-abc123@fugaro-dev.iam.gserviceaccount.com" \
    "build identity: the build names the installation's build account, never the default Compute account"
  expect_contains "$(grep 'builds submit' "$dir/logs/gcloud.calls")" "--service-account=projects/fugaro-dev/serviceAccounts/fugaro-b-sandbox-abc123@" \
    "build identity: the real builds submit carries --service-account"
  expect_contains "$(cat "$dir/logs/build.config" 2>/dev/null)" "CLOUD_LOGGING_ONLY" "build identity: the build config selects CLOUD_LOGGING_ONLY"
  expect_absent "$calls" "compute@developer" "build identity: the default Compute account is never named"
  expect_contains "$calls" "storage rm -r gs://fugaro-dev_cloudbuild/chk91-source/" \
    "staged source: the prefix is removed by the Restore"
  expect_contains "$out" "FACT restore-staged-source: PASS" "staged source: the fact"
  if [ -f "$dir/state/staged" ]; then fail "staged source: the fake bucket still holds this run's source"; fi
}

# The installation's staging bucket may not be readable here (it is not this
# check's, and it is not created by it). Then the run STOPS before the build:
# `gcloud builds submit` would CREATE that bucket to stage the source, and a
# bucket is the installation's — Terraform-managed, with no ownership record
# this check could write and no Restore that could delete it. The fallback to
# gcloud's default staging directory is gone for the same reason it was always
# wrong: the tarball then cannot be named afterwards either.
test_unreadable_staging_bucket_stops_before_the_build() {
  local dir=$work/nobucket
  prepare "$dir"
  run91 "$dir" FAKE_GCLOUD_NO_STAGING_BUCKET=yes
  expect_status "$status" 1 "unreadable staging bucket: the run stops"
  expect_contains "$out" "FACT build-staging: FAIL" "unreadable staging bucket: the fact says the build did not start"
  expect_contains "$err" "would CREATE it to stage this run's source" "unreadable staging bucket: the stop says what gcloud would do"
  expect_contains "$err" "Nothing was created, built or deployed by this run" "unreadable staging bucket: the stop says nothing was spent"
  # The stop names the two things the OWNER can do, because neither is this
  # check's to change: the bucket and the build identity are the installation's
  # IAM. A stop that named only "create the bucket" would send the owner to
  # create a project-level resource the installation's Terraform owns.
  expect_contains "$err" "gcloud storage buckets add-iam-policy-binding gs://fugaro-dev_cloudbuild --member=user:" "unreadable staging bucket: the stop names the real grant for the owner"
  expect_contains "$err" "gcloud storage buckets create gs://fugaro-dev_cloudbuild" "unreadable staging bucket: and the create, for a bucket that is not there"
  expect_absent "$err" "fugaro update'" "unreadable staging bucket: init gives no grant, so it is not offered as the remedy"
  local calls
  calls=$(cat "$dir/logs/gcloud.calls")
  expect_absent "$calls" "builds submit" "unreadable staging bucket: nothing is built"
  expect_absent "$calls" "run deploy" "unreadable staging bucket: nothing is deployed"
  expect_absent "$calls" "storage rm" "unreadable staging bucket: nothing is deleted from a bucket this run did not write to"
  expect_absent "$calls" "storage buckets create" "unreadable staging bucket: this check never creates the installation's bucket"
  # The preflight is read-only and runs before anything is created, so the
  # stop leaves nothing behind.
  expect_absent "$calls" "repositories create" "unreadable staging bucket: nothing was created"
  expect_contains "$out" "FACT restore: PASS — nothing of this check's was created" "unreadable staging bucket: nothing to restore"
  if [ -d "$scratch" ]; then fail "unreadable staging bucket: the scratch directory survived"; fi
}

# The build failed. Where the block is the only thing the owner keeps, a bare
# "the build failed" cannot be told from a broken Dockerfile: gcloud's own
# error is the one place the reason is, and on the run that prompted this (a
# build identity with no read grant on the staged source) it was the whole
# story. The row carries those words and the causes, and it carries no value
# that must not be pasted.
test_a_failed_build_records_what_it_said() {
  local dir=$work/buildfail
  prepare "$dir"
  run91 "$dir" FAKE_GCLOUD_BUILD_FAIL=yes
  expect_status "$status" 1 "failed build: the run stops"
  expect_contains "$out" "FACT build-error: FAIL — gcloud builds submit (as fugaro-b-sandbox-abc123@fugaro-dev.iam.gserviceaccount.com) exited 1" "failed build: the row says which command failed"
  expect_contains "$out" "INVALID_ARGUMENT" "failed build: gcloud's own error is in the block"
  expect_contains "$out" "does not have storage.objects.get access" "failed build: the reason the source could not be read is in the block"
  expect_contains "$out" "the identity the build ran as cannot read the source this run staged at gs://fugaro-dev_cloudbuild/chk91-source/" "failed build: the first likely cause names the staged source"
  expect_contains "$out" "artifactregistry.repositories.uploadArtifacts" "failed build: the Artifact Registry write permission is named"
  expect_contains "$out" "gcloud builds submit (as fugaro-b-sandbox-abc123@fugaro-dev.iam.gserviceaccount.com)" "failed build: the row names the account"
  expect_absent "$out" "the build did not run" "failed build: a build that ran and failed is not described as one that did not run"
  expect_contains "$out" "the Cloud Build API is not enabled" "failed build: the second cause is named"
  expect_contains "$out" "a step of the Dockerfile failed" "failed build: the third cause is named"
  # The excerpt is FILTERED, not trusted: an authorization header can appear in
  # a build's error, and the block is pasted into a PR.
  expect_contains "$out" "<redacted>" "failed build: what was filtered is marked"
  expect_absent "$out" "FAKE-NOT-A-REAL-CREDENTIAL-9d3f" "failed build: a Bearer header's value never reaches the block"
  # The other shapes a build's error carries. A Basic header is base64 and
  # looks like nothing in particular, and the two OAuth fields are named, not
  # bearer-shaped: all three went into the block unredacted before this, in the
  # row the register promises is safe to paste into a PR.
  expect_absent "$out" "RkFLRS1OT1QtQS1SRUFMLUJFQVJFUg==" "failed build: a Basic header's value never reaches the block"
  expect_absent "$out" "FAKE-NOT-A-REAL-CLIENT-SECRET-4b21" "failed build: a client_secret never reaches the block"
  expect_absent "$out" "FAKE-NOT-A-REAL-REFRESH-TOKEN-7c05" "failed build: a refresh_token never reaches the block"
  local calls
  calls=$(cat "$dir/logs/gcloud.calls")
  expect_absent "$calls" "run deploy" "failed build: nothing is deployed"
  # A failed build is not a reason to leave things behind: the source it staged
  # and the repository it made are still deleted.
  expect_contains "$out" "FACT restore: PASS" "failed build: the Restore ran"
  expect_contains "$out" "FACT restore-staged-source: PASS" "failed build: the staged source went with it"
  expect_contains "$calls" "repositories delete fugaro-chk91" "failed build: the repository this run made is deleted"
}

# Every request carries a cap of its own. A curl with none is waited on for as
# long as the front end keeps the socket open, so a request can outlive the run
# it belongs to and a Ctrl-C has nothing to end. The fake curl logs the argv it
# was handed, so this reads the whole run's requests.
test_every_curl_carries_a_cap() {
  local dir=$work/curlcaps
  prepare "$dir"
  run91 "$dir"
  expect_status "$status" 0 "curl caps: the run"
  local line n=0
  while IFS= read -r line; do
    case "$line" in
    "curl config "*) continue ;;
    "curl -V"*) continue ;; # the capability probe: no request, nothing to cap
    curl\ *) ;;
    *) continue ;;
    esac
    n=$((n + 1))
    expect_contains "$line" "--max-time " "curl caps: this request has no cap of its own"
  done <"$dir/logs/curl.calls"
  [ "$n" -ge 6 ] || fail "curl caps: only $n request(s) were logged, the run changed shape"
}

# A second Ctrl-C DURING the cleanup must not kill the shell that is running it.
# The first one is already accounted for; what cleanup is doing is deleting the
# service, the image and the repository this run created in fugaro-dev, and a
# shell killed halfway through that leaves a billed service (or an image, or a
# repository) behind with the RESULT block that would have named it never
# printed. The fake gcloud says when the delete starts and takes its time over
# it, so the signal lands inside the cleanup rather than before it.
test_second_interrupt_during_cleanup_does_not_kill_it() {
  local dir=$work/secondint
  prepare "$dir"
  # The fake curl logs its argv into $dir/logs and the fake gcloud keeps its
  # state in $dir/state: without them the fakes fail on their first call and the
  # run stops long before its cleanup (run91 makes these; this test does not
  # go through run91).
  mkdir -p "$dir/logs" "$dir/state"
  rm -f "$dir/delete.mark"
  local st=0
  set -m # a background job of a non-interactive shell starts with SIGINT ignored
  env PATH="$dir/bin:$PATH" HOME="$dir/home" TMPDIR="$dir/tmp" \
    FAKE_LOG_DIR="$dir/logs" FAKE_GCLOUD_STATE="$dir/state" FAKE_CURL_STATE="$dir/state" \
    FAKE_GCLOUD_MARK="$dir/delete.mark" FAKE_GCLOUD_DELETE_SLEEP=4 \
    CHECK91_IDLE_SECONDS=0 CHECK91_PROBE_SECONDS=3 \
    CHECK91_BODY_SIZES="1048576 2097152" \
    bash "$script" >"$dir/out" 2>"$dir/err" &
  local pid=$!
  # A run takes a while to reach its cleanup (the probes and the body sizes
  # above), so this waits past that; it stops early if the run is already gone,
  # which is a failure below rather than something to wait for.
  local i=0
  while [ "$i" -lt 900 ] && kill -0 "$pid" 2>/dev/null; do
    [ -s "$dir/delete.mark" ] && break
    sleep 0.2
    i=$((i + 1))
  done
  if [ ! -s "$dir/delete.mark" ]; then
    kill -KILL "$pid" 2>/dev/null || true
    set +m
    wait "$pid" 2>/dev/null || true
    fail "second interrupt: the run never reached its cleanup (no delete started), so this test proved nothing: $(tail -n 2 "$dir/err" | tr '\n' ' ')"
    return 0
  fi
  kill -INT "$pid" 2>/dev/null || true
  local j=0
  while kill -0 "$pid" 2>/dev/null && [ "$j" -lt 600 ]; do
    sleep 0.2
    j=$((j + 1))
  done
  if kill -0 "$pid" 2>/dev/null; then
    kill -KILL "$pid" 2>/dev/null || true
    set +m
    fail "second interrupt: the run did not end after the second signal"
    wait "$pid" 2>/dev/null || true
    return 0
  fi
  wait "$pid" || st=$?
  set +m
  # The verdict is the run's own: the happy path measured what it measured, and
  # the signal during the cleanup may not change that or the block.
  expect_status "$st" 0 "second interrupt: the run's own verdict survives the second signal"
  expect_contains "$(cat "$dir/out")" "CHECK 91 RESULT END (exit 0)" \
    "second interrupt: the block was still printed after the cleanup"
  expect_contains "$(cat "$dir/err")" "cleanup is running, do not press Ctrl-C again" \
    "second interrupt: the run says what the second Ctrl-C did"
  local calls
  calls=$(cat "$dir/logs/gcloud.calls")
  expect_contains "$calls" "run services delete fugaro-chk91" "second interrupt: the service delete still ran"
  expect_contains "$calls" "repositories delete fugaro-chk91" "second interrupt: the cleanup went on past the service"
  expect_contains "$(cat "$dir/out")" "FACT restore-counts: PASS" "second interrupt: the counts were still read"
  local sc
  sc=$(sed -n 's/^.*scratch directory: \([^ ]*\).*/\1/p' "$dir/err" | head -n 1)
  [ -n "$sc" ] || fail "second interrupt: the scratch directory was never announced"
  if [ -d "$sc" ]; then fail "second interrupt: the cleanup was cut short — $sc survived"; fi
}

# A token on a command line is a token in `ps`: every user on the machine sees
# a process's argv for as long as it lives, and the hour-long stream would hold
# one there for an hour. The requests carry it in an 0600 curl config file
# instead, and this is the assertion that keeps it that way -- the fake gcloud
# and the fake curl both log the argv they were handed.
test_identity_token_is_never_on_a_command_line() {
  local dir=$work/token
  prepare "$dir"
  run91 "$dir"
  expect_status "$status" 0 "identity token: the run"
  local calls
  calls=$(cat "$dir/logs/gcloud.calls" "$dir/logs/curl.calls" "$dir/logs/fugaro.calls")
  expect_absent "$calls" "FAKE-IDENTITY-TOKEN" "identity token: it appears in no command line at all"
  expect_absent "$(cat "$dir/out" "$dir/err")" "FAKE-IDENTITY-TOKEN" "identity token: it is printed nowhere"
  expect_contains "$(cat "$dir/logs/curl.calls")" "--config " "identity token: the request names a config file"
  expect_contains "$(cat "$dir/logs/curl.calls")" "mode=0600" "identity token: the file it is in is 0600"
  expect_absent "$(cat "$dir/logs/curl.calls")" "Bearer" "identity token: no -H header carries it"
}

# The ownership records are written BEFORE the create they record, so a run that
# dies in between -- Ctrl-C, a kill, a dropped connection -- still leaves the
# Restore something that says the resource is this check's. The fake gcloud
# touches its state and THEN hangs, so the test can look at the scratch
# directory while the create is still in flight: with the record written after
# the create, a run killed at this moment would leave a repository or a service
# behind with nothing claiming it.
test_ownership_record_precedes_the_create() {
  local spec dir hang logpat record
  for spec in "repo-create:repositories create:repo-mine" "deploy:run deploy:service-mine"; do
    hang=${spec%%:*}
    logpat=${spec#*:}
    record=${logpat#*:}
    logpat=${logpat%%:*}
    dir=$work/order-$hang
    prepare "$dir"
    start91 "$dir" FAKE_GCLOUD_HANG_ON="$hang"
    local pid=$start_pid
    if ! wait_for "$dir/logs/gcloud.calls" "$logpat" 150; then
      fail "record order ($hang): the run never reached '$logpat'"
      wait "$pid" || true
      continue
    fi
    local sc
    sc=$(sed -n 's/^.*scratch directory: \([^ ]*\).*/\1/p' "$dir/err" | head -n 1)
    if [ -z "$sc" ]; then
      fail "record order ($hang): the run never announced its scratch directory"
    elif [ -f "$sc/$record" ]; then
      : # the record is on disk while the command that creates the thing is still running
    else
      fail "record order ($hang): $record is not on disk while '$logpat' is still running, so a run killed at this moment would leave the resource to be billed with nothing saying it is this check's"
    fi
    wait "$pid" || true
    case "$sc" in "" | /) ;; *) rm -rf "$sc" 2>/dev/null || true ;; esac
  done
}

# The other half of the same rule: a create that FAILED and really made nothing
# takes its record back, so the Restore does not name -- and certainly does not
# delete -- a resource that is not there.
test_failed_create_takes_its_record_back() {
  local dir=$work/createfail
  prepare "$dir"
  run91 "$dir" FAKE_GCLOUD_CREATE_FAILS=yes
  expect_status "$status" 1 "failed create: the verdict"
  expect_contains "$err" "the repository create failed and fugaro-chk91 is not there" "failed create: the stop"
  expect_absent "$(cat "$dir/logs/gcloud.calls")" "repositories delete" \
    "failed create: the Restore does not delete a repository this run never made"
  expect_contains "$out" "FACT restore: PASS — nothing of this check's was created" \
    "failed create: there was nothing to restore"
  if [ -d "$scratch" ]; then fail "failed create: the scratch directory survived"; fi
}

# The other half of the same rule for the REPOSITORY: a create that reported
# failure but left the repository there. The record must STAY -- the repository
# is this run's, it holds the image, and a run that took the record back would
# leave it in the project with nothing naming it. (The `yes` shape above is the
# one that takes the record back; this is the one that must not.)
test_failed_create_that_made_the_repository_keeps_its_record() {
  local dir=$work/createfail-after
  prepare "$dir"
  run91 "$dir" FAKE_GCLOUD_CREATE_FAILS=after
  expect_status "$status" 1 "failed create that made it: the verdict"
  expect_contains "$err" "the repository create reported failure, but fugaro-chk91 IS there now" \
    "failed create that made it: the stop"
  local calls
  calls=$(cat "$dir/logs/gcloud.calls")
  expect_contains "$calls" "artifacts repositories delete fugaro-chk91" \
    "failed create that made it: the repository this run made IS deleted by the Restore"
  expect_contains "$out" "FACT restore: PASS" "failed create that made it: the Restore ran"
  if [ -d "$scratch" ]; then fail "failed create that made it: the scratch directory survived"; fi
}

# A deploy that reported failure and really made no service takes its record
# back: the Restore must not name -- and certainly must not delete -- a service
# that is not there.
test_failed_deploy_that_made_nothing_takes_its_record_back() {
  local dir=$work/deployfail
  prepare "$dir"
  run91 "$dir" FAKE_GCLOUD_DEPLOY_FAILS=yes
  expect_status "$status" 1 "failed deploy: the verdict"
  expect_contains "$err" "the deploy failed and fugaro-chk91 is not there" "failed deploy: the stop"
  expect_absent "$(cat "$dir/logs/gcloud.calls")" "run services delete" \
    "failed deploy: a service that is not there is never named"
  # The BUILD succeeded, so the image is in the repository — and it is deleted
  # here even though there is no service: the failed deploy's own stop takes the
  # service record back, and with the image delete gated on that record the
  # image was left in the repository, the repository delete failing on a
  # repository that still holds it, and the stop's message promising the image
  # went with the service. The build is what puts an image there, and its record
  # (BUILD_ATTEMPTED) is what the delete is gated on.
  local calls
  calls=$(cat "$dir/logs/gcloud.calls")
  expect_contains "$calls" "artifacts docker images delete" \
    "failed deploy: the image the successful build made is deleted"
  expect_contains "$calls" "artifacts repositories delete fugaro-chk91" \
    "failed deploy: the repository this run made is still deleted"
  expect_contains "$out" "FACT restore: PASS" "failed deploy: the Restore ran"
}

# The dangerous half of the deploy, and the branch this test's name used to
# claim while exercising the safe one: the deploy reported failure but the
# service IS there. It is this check's — the record was written before the
# deploy started — it is being billed, and the Restore has to delete it.
test_failed_deploy_keeps_the_record_it_made() {
  local dir=$work/deployfail-after
  prepare "$dir"
  run91 "$dir" FAKE_GCLOUD_DEPLOY_FAILS=after
  expect_status "$status" 1 "failed deploy that made it: the verdict"
  expect_contains "$err" "the deploy reported failure, but fugaro-chk91 IS there now" \
    "failed deploy that made it: the stop"
  local calls
  calls=$(cat "$dir/logs/gcloud.calls")
  expect_contains "$calls" "run services delete fugaro-chk91" \
    "failed deploy that made it: the service this run made IS deleted by the Restore"
  expect_contains "$out" "FACT restore: PASS" "failed deploy that made it: the Restore ran"
  if [ -d "$scratch" ]; then fail "failed deploy that made it: the scratch directory survived"; fi
}

# A describe that failed for a reason OTHER than NOT_FOUND is not the answer
# "it is not there". Read as one, it lets a pre-existing service pass the guard,
# be adopted by the create-or-update deploy and then be DELETED by the Restore;
# the guard stops instead, and the block says so rather than claiming a verdict
# on the swap of a service it never looked at.
test_an_unreadable_describe_is_not_an_absent_resource() {
  local dir=$work/describe-unreadable
  prepare "$dir"
  run91 "$dir" FAKE_GCLOUD_PROBE_FAILS=services
  expect_status "$status" 1 "unreadable describe: the verdict"
  expect_contains "$err" "whether fugaro-chk91 is already in fugaro-dev/us-east5 cannot be read" \
    "unreadable describe: the guard stops"
  expect_contains "$err" "the list failed" "unreadable describe: the reason is named"
  local calls
  calls=$(cat "$dir/logs/gcloud.calls")
  expect_absent "$calls" "repositories create" "unreadable describe: nothing was created"
  expect_absent "$calls" "builds submit" "unreadable describe: nothing was built"
  expect_absent "$calls" "run deploy" "unreadable describe: nothing was deployed"
  expect_absent "$calls" "delete" "unreadable describe: nothing was deleted"
  if [ -d "$scratch" ]; then fail "unreadable describe: the scratch directory survived"; fi
}

# No code path may depend on the TEXT of an absent answer. The fake prints the
# REAL `Cannot find service [..]` for a describe of an absent service (exit 1,
# no NOT_FOUND token): the run must go through the guard without ever reading
# it, and the existence of the service must never be asked with a describe.
test_absence_is_an_empty_list_not_an_error_string() {
  local dir=$work/absent-real-message
  prepare "$dir"
  run91 "$dir"
  expect_status "$status" 0 "absent: the run starts and passes on the real gcloud's answers"
  local before
  before=$(sed -n '1,/run deploy/p' "$dir/logs/gcloud.calls")
  expect_absent "$before" "run services describe" "absent: no describe asks whether the service is there"
  expect_absent "$before" "repositories describe" "absent: no describe asks whether the repository is there"
  expect_contains "$before" "run services list" "absent: the service is asked with a list"
  expect_contains "$before" "artifacts repositories list" "absent: the repository is asked with a list"
  # A list answering something that is not the one name asked for is not a
  # reading either: the run stops.
  dir=$work/absent-garbage
  prepare "$dir"
  run91 "$dir" FAKE_GCLOUD_LIST_GARBAGE=services
  expect_status "$status" 1 "unparsable list: the verdict"
  expect_contains "$err" "cannot be read" "unparsable list: the guard stops"
  expect_absent "$(cat "$dir/logs/gcloud.calls")" "run deploy" "unparsable list: nothing deployed"
  dir=$work/absent-garbage-repo
  prepare "$dir"
  run91 "$dir" FAKE_GCLOUD_LIST_GARBAGE=repositories
  expect_status "$status" 1 "unparsable repository list: the verdict"
  expect_absent "$(cat "$dir/logs/gcloud.calls")" "repositories create" "unparsable repository list: nothing created"
}

# The same rule one step later: the repository guard's describe fails
# transiently, so whether a repository of this name is already there cannot be
# read. The run stops BEFORE the create — a repository it did not make would be
# written into and then deleted by the Restore — rather than treating the failed
# call as an empty project.
test_an_unreadable_repository_describe_stops_before_the_create() {
  local dir=$work/repo-describe-unreadable
  prepare "$dir"
  run91 "$dir" FAKE_GCLOUD_PROBE_FAILS=repositories
  expect_status "$status" 1 "unreadable repository describe: the verdict"
  expect_contains "$err" "whether a repository named fugaro-chk91 is already in fugaro-dev/us-east5 cannot be read" \
    "unreadable repository describe: the guard stops"
  local calls
  calls=$(cat "$dir/logs/gcloud.calls")
  expect_absent "$calls" "repositories create" "unreadable repository describe: nothing was created"
  expect_absent "$calls" "delete" "unreadable repository describe: nothing was deleted"
  if [ -d "$scratch" ]; then fail "unreadable repository describe: the scratch directory survived"; fi
}

# And the record-keeping half of the same rule: the deploy reported failure and
# the describe that would say whether the service is there cannot be read. The
# record is KEPT, because a deploy that reported failure may still be serving
# and being billed, and the record is the only thing that makes the Restore
# delete it.
test_an_unreadable_describe_after_a_failed_deploy_keeps_the_record() {
  local dir=$work/deployfail-unreadable
  prepare "$dir"
  run91 "$dir" FAKE_GCLOUD_DEPLOY_FAILS=yes FAKE_GCLOUD_PROBE_FAILS=after-deploy
  expect_status "$status" 1 "unreadable describe after a failed deploy: the verdict"
  expect_contains "$err" "whether fugaro-chk91 is there now cannot be read" \
    "unreadable describe after a failed deploy: the record is kept"
  local calls
  calls=$(cat "$dir/logs/gcloud.calls")
  expect_contains "$calls" "run services delete fugaro-chk91" \
    "unreadable describe after a failed deploy: the record's service IS named by the Restore"
  if [ -d "$scratch" ]; then fail "unreadable describe after a failed deploy: the scratch directory survived"; fi
}

# The two describes the step makes AFTER a successful deploy are guarded too.
# Unguarded, under `set -Eeuo pipefail` a transient failure ends the run with
# gcloud's own exit status, NO `aborted` fact, and `service-config` /
# `unauthenticated-request` reading FAIL -- not reached: a block that ends
# "exit 1" -- a failed fact, per the register -- with nothing naming the cause.
# The service IS deployed and IS this check's at that point, so the stop says
# so and the Restore deletes it.
test_a_url_describe_that_fails_after_the_deploy_does_not_end_the_run_bare() {
  local dir=$work/url-unreadable
  prepare "$dir"
  run91 "$dir" FAKE_GCLOUD_DESCRIBE_FAILS=url
  expect_status "$status" 1 "unreadable url describe: the verdict"
  expect_contains "$err" "the deployed service's URL cannot be read" \
    "unreadable url describe: the cause is named"
  expect_contains "$err" "IS deployed and IS this check's" \
    "unreadable url describe: the stop says the Restore still deletes it"
  # The block comes back WITH the reason in it. Unguarded, this run would end
  # with gcloud's own exit status and no `aborted` fact at all -- a block whose
  # rows read FAIL -- not reached with nothing saying why.
  expect_contains "$out" "CHECK 91 RESULT" "unreadable url describe: the block still comes back"
  expect_contains "$out" "FACT aborted: FAIL" "unreadable url describe: the block says what stopped it"
  expect_contains "$(cat "$dir/logs/gcloud.calls")" "run services delete fugaro-chk91" \
    "unreadable url describe: the service this run made IS deleted by the Restore"
  if [ -d "$scratch" ]; then fail "unreadable url describe: the scratch directory survived"; fi
}

test_a_config_describe_that_fails_after_the_deploy_does_not_end_the_run_bare() {
  local dir=$work/cfg-unreadable
  prepare "$dir"
  run91 "$dir" FAKE_GCLOUD_DESCRIBE_FAILS=config
  expect_status "$status" 1 "unreadable config describe: the verdict"
  expect_contains "$err" "the deployed service's own configuration cannot be read" \
    "unreadable config describe: the cause is named"
  expect_contains "$out" "CHECK 91 RESULT" "unreadable config describe: the block still comes back"
  expect_contains "$out" "FACT aborted: FAIL" "unreadable config describe: the block says what stopped it"
  expect_contains "$(cat "$dir/logs/gcloud.calls")" "run services delete fugaro-chk91" \
    "unreadable config describe: the service this run made IS deleted by the Restore"
  if [ -d "$scratch" ]; then fail "unreadable config describe: the scratch directory survived"; fi
}

# A signal during the cold-start wait has to end the run AT ONCE, and take the
# wait with it: bash runs a signal's trap only when the foreground command is
# done, so a foreground `sleep 2100` would hold the Restore behind half an hour
# of waiting. The run waits 45s here and must be gone well before that.
test_interrupt_during_the_idle_wait_is_prompt() {
  local dir=$work/interrupt
  prepare "$dir"
  local started ended
  started=$(date +%s)
  start91 "$dir" CHECK91_IDLE_SECONDS=45
  local pid=$start_pid
  if ! wait_for "$dir/err" "waiting 45s" 150; then
    fail "interrupt: the run never reached the 45s idle wait"
  fi
  kill -TERM "$pid" 2>/dev/null || true
  local status=0
  wait "$pid" || status=$?
  ended=$(date +%s)
  expect_status "$status" 130 "interrupt during the idle wait"
  local elapsed=$((ended - started))
  if [ "$elapsed" -ge 40 ]; then
    fail "interrupt: the run took ${elapsed}s to end after SIGTERM while it was waiting 45s — the trap did not end the wait, so the Restore was held behind it"
  fi
  expect_contains "$(cat "$dir/err")" "interrupted" "interrupt: the message"
  expect_contains "$(cat "$dir/out")" "CHECK 91 RESULT" "interrupt: the block still comes back"
  local sc
  sc=$(sed -n 's/^.*scratch directory: \([^ ]*\).*/\1/p' "$dir/err" | head -n 1)
  if [ -n "$sc" ] && [ -d "$sc" ]; then fail "interrupt: the scratch directory $sc survived"; fi
}

# The long stream is the one request that could outlive the run it belongs to: a
# curl with no cap of its own runs for as long as the relay keeps the socket
# open, so a Ctrl-C has nothing to end and the Restore waits behind it.
test_long_stream_request_carries_its_own_cap() {
  local dir=$work/longcap
  prepare "$dir"
  run91 "$dir" CHECK91_LONG_SECONDS=7
  local line
  line=$(grep -m1 -- '--max-time 7' "$dir/logs/curl.calls" || true)
  if [ -z "$line" ]; then
    fail "the long-stream curl carries no cap of this check's own (CHECK91_LONG_SECONDS=7 was set and no curl call carried --max-time 7), so that request outlives the run"
  fi
  expect_contains "$out" "FACT stream-longest: PASS" "long stream cap: the step still records where the stream ended"
  expect_status "$status" 0 "long stream cap: the run"
}

# Every request mints its OWN identity token, and the body table is where that
# matters most: it runs after the long stream, whose own mint is up to 59
# minutes old by the time the first row is sent, and an identity token lives
# about an hour. A row sent with that stale token answers 401 — and a 401 is not
# matched by the `case ... in 200*` that decides "largest accepted", so
# body-limit-http1 would read PASS with a too-small number: U5's request-body
# figure silently wrong, in exactly the shape of the size limit the table is
# measuring. The fake gcloud never ages a token, so expiry itself cannot be
# staged here; what can be checked is the thing that prevents it — the mint
# count has to grow with the number of rows.
test_every_body_row_mints_its_own_token() {
  local dir1=$work/mint1 dir3=$work/mint3 n1 n3
  prepare "$dir1"
  run91 "$dir1" CHECK91_BODY_SIZES="1048576"
  expect_status "$status" 0 "mints: the one-row run"
  prepare "$dir3"
  run91 "$dir3" CHECK91_BODY_SIZES="1048576 2097152 4194304"
  expect_status "$status" 0 "mints: the three-row run"
  n1=$(grep -c 'auth print-identity-token' "$dir1/logs/gcloud.calls" || true)
  n3=$(grep -c 'auth print-identity-token' "$dir3/logs/gcloud.calls" || true)
  # A floor, so a count of 0 reads as "this test is looking at the wrong calls"
  # rather than as "the step mints nothing": the probes before the table mint
  # too (the unauthenticated one, the two cold-start ones, the two streams).
  [ "${n1:-0}" -ge 5 ] || {
    fail "mints: the one-row run minted ${n1:-0} token(s), which is fewer than the steps before the table alone, so this test is not counting the right calls"
    return 0
  }
  [ "$((n3 - n1))" = 2 ] || fail "mints: the three-row run minted $n3 tokens against the one-row run's $n1, so the body table does not mint one per row — the rows after the first go out with a token that can be an hour old, and the 401 that answers them reads as the size limit"
  return 0
}

test_restore_leftover() {
  local dir=$work/leftover
  prepare "$dir"
  run91 "$dir" FAKE_GCLOUD_DELETE_FAILS=yes
  expect_status "$status" 1 "leftover restore"
  expect_contains "$out" "FACT restore: FAIL" "leftover restore: the fact"
  expect_contains "$out" "services: 1, images: 1, repository: 1" "leftover restore: the counts"
  # The scratch directory is KEPT, on purpose: it holds the records that say
  # what is this check's, which is what the owner deletes the survivors by hand
  # from. The test removes it itself.
  if [ ! -d "$scratch" ]; then
    fail "leftover restore: the scratch directory was removed and its records are gone"
  else
    kept+=("$scratch")
  fi
  expect_contains "$err" "the scratch directory is kept" "leftover restore: the message"
  # ... and the block must not send the owner to run the check again: a fresh
  # run mints a scratch directory of its own and stops in the guards while the
  # service or the repository is still in the project, so a count that is not 0
  # is finished by hand or not at all.
  expect_contains "$out" "does NOT take it over" "leftover restore: the block says a fresh run cannot finish this"
  expect_contains "$out" "remove it yourself" "leftover restore: the block says what to do with the kept directory"
  expect_absent "$out" "re-run this check" "leftover restore: the block promises no impossible re-run"
}

# A count QUERY that fails is not a count of 0. The deletes above are guarded the same way,
# so a run whose session has expired late in its two hours can have every gcloud call fail at
# once, and `... | wc -l` prints 0 for a query that printed nothing -- the same 0 an empty
# list prints. Read as a count, that is `restore: PASS`, exit 0, and the ownership records
# deleted: exactly the false PASS the scratch-removed row beside it exists to prevent.
test_restore_count_query_failure_is_not_zero() {
  local dir=$work/countfail
  prepare "$dir"
  run91 "$dir" FAKE_GCLOUD_DELETE_FAILS=yes FAKE_GCLOUD_LIST_FAILS=all
  expect_status "$status" 1 "failing count queries: the verdict"
  expect_contains "$out" "FACT restore-counts: FAIL" "failing count queries: the counts are not read as 0"
  expect_contains "$out" "a list query failed" "failing count queries: the fact says why there is no count"
  expect_absent "$out" "FACT restore-counts: PASS" "failing count queries: no count is claimed"
  expect_absent "$out" "FACT restore: PASS" "failing count queries: the Restore does not claim a clean project"
  expect_contains "$out" "FACT restore: FAIL" "failing count queries: the Restore says it cannot tell"
  expect_contains "$out" "END (exit 1)" "failing count queries: the block still comes back"
  # The records are what the owner deletes the survivors by hand from, so they are KEPT --
  # a failed query is not a reason to throw away the only statement of what is this check's.
  if [ ! -d "$scratch" ]; then
    fail "failing count queries: the scratch directory was removed on a Restore that could not read its counts"
  else
    kept+=("$scratch")
  fi
  expect_contains "$err" "the scratch directory is kept" "failing count queries: the message"
}

# One failed query is enough: the other two counts reading 0 must not paper over the one that
# could not be read. Here the service list is the one that fails, and the still-existing
# repository means the run cannot say the service is gone.
test_restore_count_query_failure_is_not_papered_over() {
  local dir=$work/onefail
  prepare "$dir"
  run91 "$dir" FAKE_GCLOUD_DELETE_FAILS=yes FAKE_GCLOUD_LIST_FAILS=services
  expect_status "$status" 1 "one failing count query: the verdict"
  expect_contains "$out" "FACT restore-counts: FAIL" "one failing count query: the fact"
  expect_absent "$out" "restore-counts: PASS — services: 0" "one failing count query: the failed service list is not reported as 0"
  expect_contains "$out" "FACT restore: FAIL" "one failing count query: the Restore says it cannot tell"
  if [ ! -d "$scratch" ]; then
    fail "one failing count query: the scratch directory was removed"
  else
    kept+=("$scratch")
  fi
}

# `gcloud artifacts repositories list` SWALLOWS a server error: on an HTTP 5xx it logs
# `WARNING: Failed to list repositories ...` on stderr, prints nothing and exits 0 -- the
# shape of "not there". In the guard that would adopt a foreign repository; in the Restore
# it reads as a repository count of 0 (and skips the image count) while the delete failed
# in the same outage: `restore: PASS` with the repository left behind. Both fail closed.
test_a_swallowed_repository_list_error_is_not_absence() {
  local dir=$work/ar-swallow-probe
  prepare "$dir"
  run91 "$dir" FAKE_GCLOUD_AR_SWALLOWS=probe
  expect_status "$status" 1 "swallowed repository list (guard): the verdict"
  expect_contains "$err" "whether a repository named fugaro-chk91 is already in fugaro-dev/us-east5 cannot be read" \
    "swallowed repository list (guard): the guard stops"
  local calls
  calls=$(cat "$dir/logs/gcloud.calls")
  expect_absent "$calls" "repositories create" "swallowed repository list (guard): nothing was created"
  expect_absent "$calls" "run deploy" "swallowed repository list (guard): nothing was deployed"
  expect_absent "$calls" "delete" "swallowed repository list (guard): nothing was deleted"
  if [ -d "$scratch" ]; then fail "swallowed repository list (guard): the scratch directory survived"; fi

  dir=$work/ar-swallow-restore
  prepare "$dir"
  run91 "$dir" FAKE_GCLOUD_AR_SWALLOWS=restore
  expect_status "$status" 1 "swallowed repository list (Restore): the verdict"
  expect_contains "$err" "Failed to list repositories" "swallowed repository list (Restore): gcloud's warning is shown"
  expect_contains "$out" "FACT restore-counts: FAIL" "swallowed repository list (Restore): the count is not read as 0"
  expect_contains "$out" "repository unread (exit 1)" "swallowed repository list (Restore): the repository count is the unread one"
  expect_absent "$out" "FACT restore-counts: PASS" "swallowed repository list (Restore): no count is claimed"
  expect_absent "$out" "FACT restore: PASS" "swallowed repository list (Restore): no clean project is claimed"
  expect_contains "$out" "FACT restore: FAIL" "swallowed repository list (Restore): the Restore says it cannot tell"
  if [ ! -d "$scratch" ]; then
    fail "swallowed repository list (Restore): the scratch directory was removed"
  else
    kept+=("$scratch")
  fi
}

# The repository filters are anchored (`name~/repositories/fugaro-chk91$`): a repository
# whose name merely STARTS with the check's (fugaro-chk91-old) is not this check's and must
# not be seen by the guard (it would stop as "cannot be read") or by the Restore's count (it
# would read 1 and FAIL). The fake applies the filter as gcloud does, so an unanchored filter
# fails this test.
test_a_prefix_named_repository_is_not_the_checks() {
  local dir=$work/ar-prefix
  prepare "$dir"
  run91 "$dir" FAKE_GCLOUD_EXTRA_REPOS="fugaro-chk91-old xfugaro-chk91"
  expect_status "$status" 0 "prefix-named repository: the run passes"
  expect_contains "$out" "FACT restore-counts: PASS — services: 0, images: 0, repository: 0" \
    "prefix-named repository: the Restore's count does not see it"
  expect_absent "$(cat "$dir/logs/gcloud.calls")" "repositories delete fugaro-chk91-old" \
    "prefix-named repository: it is never deleted"
}

# A scratch directory the run cannot remove is a FAIL, and a FAIL in the block is a
# non-zero exit: the row is added to the facts BEFORE the verdict is read out of them, so a
# block that reads `scratch-removed: FAIL` cannot end at `exit 0` and be taken for a pass.
test_scratch_removal_failure_is_a_failure() {
  local dir=$work/unremovable
  prepare "$dir"
  write_fake_rm "$dir"
  run91 "$dir"
  expect_status "$status" 1 "unremovable scratch: the verdict"
  expect_contains "$out" "FACT scratch-removed: FAIL — the scratch directory is still there, at " \
    "unremovable scratch: the fact says the directory stayed"
  expect_contains "$out" "CHECK 91 RESULT END (exit 1)" "unremovable scratch: the block's own end line"
  # Everything else still ran and still passed: this is the one row that failed.
  expect_contains "$out" "FACT restore: PASS" "unremovable scratch: the Restore still ran"
  expect_contains "$out" "FACT restore-counts: PASS — services: 0, images: 0, repository: 0" \
    "unremovable scratch: the counts are still read"
  expect_absent "$out" "FACT scratch-removed: PASS" "unremovable scratch: the row does not claim the directory went"
  if [ -d "$scratch" ]; then
    kept+=("$scratch")
  else
    fail "unremovable scratch: the directory went after all, so this case asserted nothing"
  fi
}

test_sigint() {
  local dir=$work/sigint
  prepare "$dir"
  mkdir -p "$dir/tmp" "$dir/logs"
  : >"$dir/logs/gcloud.calls"
  : >"$dir/logs/fugaro.calls"
  : >"$dir/logs/curl.calls"
  set -m # background jobs of a non-interactive shell start with SIGINT ignored
  env PATH="$dir/bin:$PATH" HOME="$dir/home" TMPDIR="$dir/tmp" \
    FAKE_LOG_DIR="$dir/logs" FAKE_GCLOUD_STATE="$dir/state" FAKE_CURL_STATE="$dir/state" \
    FAKE_GCLOUD_MODE=hang \
    CHECK91_IDLE_SECONDS=0 CHECK91_PROBE_SECONDS=3 CHECK91_BODY_SIZES=1048576 \
    bash "$script" >"$dir/out" 2>"$dir/err" &
  local pid=$!
  local waited=0
  while [ "$waited" -lt 100 ]; do
    grep -q 'scratch directory:' "$dir/err" 2>/dev/null && break
    sleep 0.2
    waited=$((waited + 1))
  done
  # A terminal's Ctrl-C signals the whole foreground process group, so the
  # in-flight `gcloud` dies with the script and the script's trap runs at once.
  # Signalling the script alone would leave the child sleeping and bash would
  # defer the trap until it finished.
  kill -INT -- -"$pid" 2>/dev/null || true
  local status=0
  wait "$pid" || status=$?
  set +m
  expect_status "$status" 130 "sigint"
  expect_contains "$(cat "$dir/err")" "interrupted" "sigint: the message"
  expect_contains "$(cat "$dir/out")" "CHECK 91 RESULT" "sigint: the block"
  local sc
  sc=$(sed -n 's/^.*scratch directory: \([^ ]*\).*/\1/p' "$dir/err" | head -n 1)
  [ -n "$sc" ] || fail "sigint: the scratch directory was never announced"
  if [ -d "$sc" ]; then fail "sigint: the scratch directory $sc survived"; fi
}

# The pre-wait liveness request is the one call in this script with no `-w`
# format and no `|| rc=$?` guard around it, and check91 installs no ERR trap: a
# connection-level curl failure (DNS, refused, its own --max-time) ended the run
# with curl's own exit code and NO `cold-start` fact — against the header's own
# 0/1 contract. The two probes fourteen lines later are guarded; this is the same
# guard, and the fact it records says which request failed so a pre-wait failure
# is not read as a failed cold probe.
test_pre_wait_liveness_failure_is_a_fact() {
  local dir=$work/preliveness
  prepare "$dir"
  run91 "$dir" FAKE_CURL_MODE=refuse-pre-liveness
  expect_status "$status" 1 "pre-wait liveness: the verdict is this check's own"
  expect_contains "$out" "FACT cold-start: FAIL — the pre-wait liveness request failed (curl exit 7)" \
    "pre-wait liveness: the failure is a fact with curl's own status"
  expect_absent "$out" "FACT cold-start: PASS" "pre-wait liveness: nothing is claimed as measured"
  expect_contains "$out" "CHECK 91 RESULT END (exit 1)" "pre-wait liveness: the block still comes back"
  # Nothing was probed: the two probes carry the -w format and the failed call
  # does not, so their absence is what says the idle wait was not sat through.
  if grep -q 'time_starttransfer' "$dir/logs/curl.calls"; then
    fail "pre-wait liveness: the cold/warm probes were made although the pre-wait request failed"
  fi
}

# curl exits 0 for any HTTP status (there is no --fail in this script), so a
# front end answering the long stream with a 403 in a fraction of a second left
# `out` reading "403 after 0.2s" with rc=0 — and the row was an unconditional
# PASS. The status is read now, exactly as it is for cold-start.
test_long_stream_error_page_is_not_a_pass() {
  local dir=$work/longerr
  prepare "$dir"
  run91 "$dir" FAKE_CURL_MODE=long-error-page
  expect_status "$status" 1 "long stream error page: the verdict"
  expect_contains "$out" "FACT stream-longest: FAIL — the long stream never started" \
    "long stream error page: the row is a failure"
  expect_contains "$out" "403" "long stream error page: the status is named"
  expect_absent "$out" "FACT stream-longest: PASS" "long stream error page: no PASS for a stream that never started"
  expect_contains "$out" "CHECK 91 RESULT END (exit 1)" "long stream error page: the block still comes back"
}

# One table, two rows, one meaning for PASS: the HTTP/1.1 row only PASSes when a
# 200* row exists, and the HTTP/2-to-front-end row used to be an unconditional
# PASS that printed "nothing accepted" inside it — a row that answered 403 read
# as a measurement of the front end's limit.
test_h2_row_refused_is_not_a_pass() {
  local dir=$work/h2refused
  prepare "$dir"
  run91 "$dir" FAKE_CURL_MODE=h2-refused
  expect_status "$status" 1 "h2 row refused: the verdict"
  expect_contains "$out" "FACT body-limit-http2-front-end: FAIL — no size was accepted over TLS to the front end" \
    "h2 row refused: the row is a failure"
  expect_absent "$out" "FACT body-limit-http2-front-end: PASS" "h2 row refused: no PASS for a table with nothing accepted"
  # The HTTP/1.1 half of the same table is untouched: it answered 200, so this is
  # the one row that failed.
  expect_contains "$out" "FACT body-limit-http1: PASS — largest accepted" "h2 row refused: the sibling row still measures"
  expect_contains "$out" "403" "h2 row refused: the status is in the table"
}

# The credential file holds a minted identity token and lives inside the scratch
# directory, which is KEPT when a Restore count is not 0. `rm -f "$AUTH_CONF" ||
# true` recorded nothing, so a removal that failed left a live bearer token
# inside a surviving directory with no fact saying so. Check 90 reports its own
# token file this way (TOKEN_REMOVED); this is the same row for this script.
test_a_token_file_that_survives_is_a_failure() {
  local dir=$work/tokenleft
  prepare "$dir"
  write_fake_rm_conf "$dir"
  run91 "$dir" FAKE_GCLOUD_DELETE_FAILS=yes
  expect_status "$status" 1 "token file left: the verdict"
  expect_contains "$out" "FACT restore-token-file: FAIL — the credential file IS STILL THERE at " \
    "token file left: the row says it survived"
  expect_contains "$out" "holding a minted identity token" "token file left: what the file holds is named"
  expect_contains "$out" "remove it yourself" "token file left: the owner is told what to do"
  expect_absent "$out" "FACT restore-token-file: PASS" "token file left: the row does not claim it went"
  expect_contains "$out" "CHECK 91 RESULT END (exit 1)" "token file left: the block still comes back"
  # The file really is there, or this case asserted nothing: the scratch
  # directory is kept on this path and the credential file is inside it.
  if [ ! -f "$scratch/idt.conf" ]; then
    fail "token file left: the credential file went after all, so this case asserted nothing"
  fi
  if [ -d "$scratch" ]; then kept+=("$scratch"); fi
}

test_never_belong() {
  # This check is the sandbox installation's and nobody else's: the project is
  # hard-coded, the doctor stop names it, and no executed command may ever name
  # another installation's project. `belong` appears in the script only in the
  # two places that say it is never used.
  local text calls
  # It reads the happy path's logs: when that test ran in another shard, run it here.
  [ -f "$work/happy/logs/gcloud.calls" ] || test_happy_path
  text=$(cat "$script")
  expect_contains "$text" "P=fugaro-dev" "never belong: the project is hard-coded"
  # The phrase "gcloud config get-value project" occurs in this script's comments
  # only — and wrapped across two lines there — so asserting its absence proved
  # nothing about the CALL. What must not exist is an executed `gcloud config`:
  # the project is the literal above and is never read from a config.
  local cfg
  cfg=$(printf '%s\n' "$text" | grep -v '^[[:space:]]*#' | grep -n 'gcloud config' || true)
  if [ -n "$cfg" ]; then
    fail "never belong: the script runs a gcloud config command: $cfg"
  fi
  local outside
  outside=$(printf '%s\n' "$text" | grep -iv -e "never \`belong\`" -e "never belong" | grep -c "belong" || true)
  [ "$outside" = 0 ] || fail "never belong: 'belong' appears outside the two lines that refuse it ($outside)"
  calls=$(cat "$work"/happy/logs/gcloud.calls "$work"/happy/logs/curl.calls "$work"/happy/logs/fugaro.calls 2>/dev/null)
  expect_absent "$calls" "belong" "never belong: no command named it"
  # Every project argument gcloud was given names the sandbox project. This was
  # `expect_absent "$calls" "another-project"`, which can never fail: nothing in
  # the script or the fakes ever writes that string, so the assertion held
  # whatever the run passed. (Only gcloud's own log is read: `fugaro doctor
  # --project fugaro` names the INSTALLATION, which is a different thing.)
  local projects p
  projects=$(grep -o -- '--project=[^ ]*' "$work/happy/logs/gcloud.calls" | sort -u || true)
  [ -n "$projects" ] || fail "never belong: no gcloud --project argument was recorded, so this test checks nothing"
  for p in $projects; do
    [ "$p" = "--project=fugaro-dev" ] || fail "never belong: a gcloud command named $p"
  done
}

# Sharding, so the package's Go test can run the tests of this file side by
# side: CHECK_TEST_SHARD="i/n" runs every n-th test starting at i (each test
# works in its own directory under $work), CHECK_TEST_ONLY=name runs that one
# test alone (for a solo rerun of a flaky-looking one). Neither set: all run.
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

t test_curl_cutting_the_stream
t test_dry_run
t test_build_identity_preflight
t test_dry_run_prints_the_plan
t test_project_guard
t test_every_advertised_knob_is_read
t test_doctor_failing_its_own_checks_is_not_a_stop
t test_doctor_output_after_the_project_line_is_not_a_stop
t test_service_taken
t test_repo_taken
t test_a_repository_answers_by_its_short_name
t test_a_repository_answers_by_its_full_path_just_the_same
t test_happy_path
t test_warm_cold_start
t test_error_page_is_not_a_cold_start
t test_burst_stream
t test_liveness_probe_failure_is_recorded
t test_no_http2_curl
t test_xtrace_is_refused
t test_staged_source_is_removed
t test_unreadable_staging_bucket_stops_before_the_build
t test_a_failed_build_records_what_it_said
t test_every_curl_carries_a_cap
t test_second_interrupt_during_cleanup_does_not_kill_it
t test_identity_token_is_never_on_a_command_line
t test_ownership_record_precedes_the_create
t test_failed_create_takes_its_record_back
t test_failed_create_that_made_the_repository_keeps_its_record
t test_failed_deploy_that_made_nothing_takes_its_record_back
t test_failed_deploy_keeps_the_record_it_made
t test_an_unreadable_describe_is_not_an_absent_resource
t test_absence_is_an_empty_list_not_an_error_string
t test_an_unreadable_repository_describe_stops_before_the_create
t test_a_swallowed_repository_list_error_is_not_absence
t test_a_prefix_named_repository_is_not_the_checks
t test_an_unreadable_describe_after_a_failed_deploy_keeps_the_record
t test_a_url_describe_that_fails_after_the_deploy_does_not_end_the_run_bare
t test_a_config_describe_that_fails_after_the_deploy_does_not_end_the_run_bare
t test_interrupt_during_the_idle_wait_is_prompt
t test_long_stream_request_carries_its_own_cap
t test_every_body_row_mints_its_own_token
t test_restore_leftover
t test_restore_count_query_failure_is_not_zero
t test_restore_count_query_failure_is_not_papered_over
t test_scratch_removal_failure_is_a_failure
t test_a_token_file_that_survives_is_a_failure
t test_pre_wait_liveness_failure_is_a_fact
t test_long_stream_error_page_is_not_a_pass
t test_h2_row_refused_is_not_a_pass
t test_sigint
t test_never_belong

if [ "$failures" -ne 0 ]; then
  echo "check91_test.sh: $failures failure(s)" >&2
  exit 1
fi
echo "check91_test.sh: ok"
