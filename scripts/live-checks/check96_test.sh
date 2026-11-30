#!/usr/bin/env bash
# Tests for scripts/live-checks/check96.sh, against a fake gcloud, a fake
# fugaro and a fake curl on PATH: nothing here reaches the network, there is no
# cloud project, no GitHub installation and no Firebase project, and no live
# step of the check is run by an agent.
#
# The three fakes are the check's whole outside world. The fake gcloud answers
# the reads the check makes (the service, the job, the two secret containers
# and their policies, the service's own log, the two identities it mints) from
# files this test writes; the fake fugaro answers `doctor --json` and `budget
# show --all --json`; and the fake curl answers the exchanges and the mint from
# its own routing rules, so a case says what the service would answer by
# choosing which repository a run identity is for. Every call of every fake is
# recorded, argv and all: that log is what the "no token in argv" test reads.
#
# Usage: bash scripts/live-checks/check96_test.sh
#        CHECK_TEST_ONLY=test_name bash ...   one test
set -euo pipefail

here=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
LIVE_CHECK_LIB=${LIVE_CHECK_LIB:-$here/lib}
script=$here/check96.sh
# The PHYSICAL path, so a path this test compares and a path a child reports
# are spelled the same way.
work=$(cd "$(mktemp -d)" && pwd -P)
cleanup_all() {
  if [ -n "${CHECK96_TEST_KEEP:-}" ]; then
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
  *) fail "$3: expected to contain '$2'; got: $(printf '%s' "$1" | head -c 800)" ;;
  esac
}
expect_absent() { # haystack needle what
  case "$1" in
  *"$2"*) fail "$3: found '$2' where it must never appear" ;;
  esac
}
expect_status() { # status want what
  [ "$1" = "$2" ] || fail "$3: expected exit $2, got $1$(printf '%s\n' "${out:-}" | grep -E '^FACT (aborted|installation|service|job|job-env|app-key|mint|pairing|outsider|survivors|restore|secret-scan):' | sed 's/^/ ... last run: /')"
}

# The installation the whole suite runs against: the sandbox one, and the
# project the check is pinned to.
PROJECT=fugaro-dev
PROJECT_NAME=fugaro
REGION=europe-west1
FUGARO_PROJECT=fugaro-sbx
SERVICE=credsvc
SERVICE_URL=https://credsvc-fixture.a.run.app
SIGNER=fugaro-token-signer@fugaro-sbx.iam.gserviceaccount.com
JOB=fugaro-acme-sandbox
JOBSA=run-acme-sandbox@fugaro-dev.iam.gserviceaccount.com
# The account of a repository's SECOND workflow's job (a job of its own, which
# `--workflow` has to be able to select among several) and an account of the
# owner's own belong installation, which no run of this check ever judges.
SECOND_SA=run-acme-second@fugaro-dev.iam.gserviceaccount.com
BELONG_SA=run-belong@fugaro-dev.iam.gserviceaccount.com
SVCSA=credsvc@fugaro-dev.iam.gserviceaccount.com
APPID=424242
SANDBOX_REPO=acme/sandbox
SANDBOX_SLUG=acme_sandbox
OTHER_REPO=acme/legacy
OTHER_SLUG=acme_legacy
# The bundle's container, by the name the check has to find it by:
# gcp.CredsBundleSecretID's fugaro-project-<the Fugaro project>-creds-bundle-<the
# first 16 hex of sha256("project\0<the Fugaro project>\0creds-bundle")>. The
# check matches that stem and hex tail rather than computing the hash, so any
# other 16 hex would do — this is the real ID for $FUGARO_PROJECT, because a
# fixture named outside the shape would be testing a check that cannot find the
# container on a real installation. Its labels are not its identity: the
# orchestrator's pairing container and the voice hop's provider-key container
# wear the same pair.
BUNDLE=fugaro-project-fugaro-sbx-creds-bundle-be49e2786437f8df
APPKEY=github-app-key
# The token the fake service would mint. It is a fixture and not a credential:
# the check must never print it, and the block's own scan exists to make that
# true whatever a failure's detail says.
MINTED=ghs_fixture_check96_token
# The installation's restricted web API key, which the check reads out of the
# config and never prints. Shaped like Google's, and nobody's.
FIREKEY=AIzaSyFIXTURE-not-a-credential-000000

# Every fact key the run's block must carry, whatever it measured.
BLOCK_KEYS=(installation service job job-env app-key bundle front-end mint reach audit pairing outsider survivors xtrace restore)

# --------------------------------------------------------------------- fakes
write_fakes() { # dir
  mkdir -p "$1/bin"
  cat >"$1/bin/gcloud" <<'GCLOUD_EOF'
#!/usr/bin/env bash
. "$LIVE_CHECK_LIB/strict.sh"
strict_gcloud_verify "$LIVE_CHECK_LIB/allow/check96.gcloud" "$@" || exit $?
# A fake gcloud for check96.sh's test: every answer comes from $FAKE96_DIR and
# nothing is reached. The whole argv of every call is recorded.
set -euo pipefail
printf 'gcloud %s\n' "$*" >>"$FAKE96_DIR/calls"
case "${1:-}" in
run)
  case "${2:-}" in
  services)
    case "${3:-}" in
    list) cat "$FAKE96_DIR/services.json" ;;
    describe) cat "$FAKE96_DIR/service.json" ;;
    *) printf 'fake gcloud: unknown services verb %s\n' "${3:-}" >&2; exit 64 ;;
    esac
    ;;
  jobs)
    case "${3:-}" in
    list) cat "$FAKE96_DIR/jobs.json" ;;
    describe)
      # One answer per job, by the name asked for: a repository with several
      # workflows has several jobs, and a check that read the wrong one would
      # describe the right name and then judge the wrong account. The case whose
      # second job runs as its own account is what tells the two apart.
      if [ -n "${4:-}" ] && [ -f "$FAKE96_DIR/job-$4.json" ]; then
        cat "$FAKE96_DIR/job-$4.json"
      else
        cat "$FAKE96_DIR/job.json"
      fi
      ;;
    *) printf 'fake gcloud: unknown jobs verb %s\n' "${3:-}" >&2; exit 64 ;;
    esac
    ;;
  *) printf 'fake gcloud: unknown run verb %s\n' "${2:-}" >&2; exit 64 ;;
  esac
  ;;
secrets)
  case "${2:-}" in
  list) cat "$FAKE96_DIR/secrets.json" ;;
  get-iam-policy)
    case "${3:-}" in
    "$FAKE96_APPKEY") cat "$FAKE96_DIR/policy-app.json" ;;
    "$FAKE96_BUNDLE") cat "$FAKE96_DIR/policy-bundle.json" ;;
    *) printf 'fake gcloud: no policy for %s\n' "${3:-}" >&2; exit 1 ;;
    esac
    ;;
  *) printf 'fake gcloud: unknown secrets verb %s\n' "${2:-}" >&2; exit 64 ;;
  esac
  ;;
logging)
  # The filter is the last argument. A run's own lines come from a template with
  # the run substituted, because the run id is made at run time; the count the
  # front-end row takes before and after its call comes from a file, and a case
  # that wants the count to move writes the second one.
  filter="${!#}"
  case "$filter" in
  *'jsonPayload.run="'*)
    run=$(printf '%s' "$filter" | sed -n 's/.*jsonPayload.run="\([^"]*\)".*/\1/p')
    # Cloud Logging's own eventually-consistent read: FAKE96_LOG_EMPTY_FIRST=yes
    # answers an empty document on the first read of a run's lines and the lines
    # from the second read on, and FAKE96_LOG_EMPTY_ALWAYS=yes answers empty
    # every time (a line that never arrives). A check that read once would report
    # the service as having answered a call and left it unrecorded.
    if [ -n "${FAKE96_LOG_EMPTY_FIRST:-}" ] || [ -n "${FAKE96_LOG_EMPTY_ALWAYS:-}" ]; then
      seen="$FAKE96_DIR/log-read-$run"
      n=0
      [ -f "$seen" ] && n=$(cat "$seen")
      printf '%s\n' "$((n + 1))" >"$seen"
      if [ -n "${FAKE96_LOG_EMPTY_ALWAYS:-}" ] || [ "$n" = 0 ]; then
        printf '[]\n'
        exit 0
      fi
    fi
    case "$run" in
    *-c96a) tmpl=${FAKE96_AUDIT_OK:-$FAKE96_DIR/audit-ok.tmpl} ;;
    *) tmpl=${FAKE96_AUDIT_REFUSAL:-$FAKE96_DIR/audit-refusal.tmpl} ;;
    esac
    sed "s/@RUN@/$run/g" "$tmpl"
    ;;
  *)
    if [ -n "${FAKE96_COUNT_NOT_JSON:-}" ]; then
      # `gcloud logging read` exiting 0 with something this check cannot parse —
      # a notice on stdout, or a document that is not a list of entries. It is
      # the case a count is taken from a log that was never read.
      printf '%s\n' "$FAKE96_COUNT_NOT_JSON"
      exit 0
    fi
    n=0
    [ -f "$FAKE96_DIR/count-called" ] && n=$(cat "$FAKE96_DIR/count-called")
    n=$((n + 1))
    printf '%s\n' "$n" >"$FAKE96_DIR/count-called"
    if [ -s "$FAKE96_DIR/audit-purpose-after" ] && [ "$n" -ge 2 ]; then
      cat "$FAKE96_DIR/audit-purpose-after"
    else
      cat "$FAKE96_DIR/audit-purpose.json"
    fi
    ;;
  esac
  ;;
config)
  printf '%s\n' "${FAKE96_ACCOUNT:-owner@example.test}"
  ;;
auth)
  case "${2:-}" in
  print-identity-token)
    # The account this token is for is in the argv, so a case can tell the job's
    # own account from one that is no job account.
    sa=""
    for a in "$@"; do case "$a" in --impersonate-service-account=*) sa=${a#*=} ;; esac; done
    if [ -n "${FAKE96_REQUIRE_GRANT:-}" ] && ! grep -qx "$sa" "$FAKE96_DIR/bound" 2>/dev/null; then
      printf 'ERROR: PERMISSION_DENIED: iam.serviceAccounts.getAccessToken denied\n' >&2
      exit 1
    fi
    printf 'IDTOKEN-CALLER-%s\n' "${sa##*@}"
    ;;
  print-access-token)
    # The check takes one of these to delete the two users it created and a
    # second one to read the project's user list back. A case that wants the
    # second one to fail sets FAKE96_ACCESS_TOKEN_FAIL=second: the failure a run
    # meets is gcloud refusing, and the read-back that follows it is the shape
    # this case exists for.
    n=0
    [ -f "$FAKE96_DIR/token-called" ] && n=$(cat "$FAKE96_DIR/token-called")
    n=$((n + 1))
    printf '%s\n' "$n" >"$FAKE96_DIR/token-called"
    if [ "${FAKE96_ACCESS_TOKEN_FAIL:-}" = second ] && [ "$n" -ge 2 ]; then
      printf 'fake gcloud: print-access-token refused\n' >&2
      exit 1
    fi
    printf 'ACCESS-TOKEN-FIXTURE\n'
    ;;
  *) printf 'fake gcloud: unknown auth verb %s\n' "${2:-}" >&2; exit 64 ;;
  esac
  ;;
iam)
  case "${2:-}" in
  service-accounts)
    case "${3:-}" in
    get-iam-policy)
      if [ -n "${FAKE96_ALREADY_HELD:-}" ]; then
        printf '{"bindings":[{"role":"roles/iam.serviceAccountTokenCreator","members":["user:%s"]}]}\n' "${FAKE96_ACCOUNT:-owner@example.test}"
      else
        printf '{"etag":"x"}\n'
      fi
      exit 0
      ;;
    add-iam-policy-binding)
      if [ -n "${FAKE96_GRANT_REFUSED:-}" ]; then printf 'ERROR: PERMISSION_DENIED: setIamPolicy\n' >&2; exit 1; fi
      printf '%s\n' "$4" >>"$FAKE96_DIR/bound"
      exit 0
      ;;
    remove-iam-policy-binding)
      if [ -n "${FAKE96_REVOKE_FAIL:-}" ]; then printf 'ERROR: revoke refused\n' >&2; exit 1; fi
      grep -vx "$4" "$FAKE96_DIR/bound" >"$FAKE96_DIR/bound.new" || true
      mv "$FAKE96_DIR/bound.new" "$FAKE96_DIR/bound"
      exit 0
      ;;
    esac
    # sign-jwt --iam-account=... --project=... IN OUT. The signed token carries
    # the uid of the claims it was given, so the fake service can tell which
    # repository's run identity it is being shown.
    out="${!#}"
    in="${@: -2:1}"
    uid=$(python3 -c 'import json,sys; print(json.load(open(sys.argv[1]))["uid"])' "$in")
    printf 'FAKEJWT.%s.signature\n' "$uid" >"$out"
    ;;
  *) printf 'fake gcloud: unknown iam verb %s\n' "${2:-}" >&2; exit 64 ;;
  esac
  ;;
*)
  printf 'fake gcloud: unexpected %s\n' "${1:-}" >&2
  exit 64
  ;;
esac
GCLOUD_EOF

  cat >"$1/bin/fugaro" <<'FUGARO_EOF'
#!/usr/bin/env bash
# A fake fugaro for check96.sh's test: doctor's answer and the stored budget
# come from $FAKE96_DIR.
set -euo pipefail
. "$LIVE_CHECK_LIB/strict.sh"
strict_fugaro_verify "$@" || exit $?
printf 'fugaro %s\n' "$*" >>"$FAKE96_DIR/calls"
case "${1:-}" in
doctor)
  cat "$FAKE96_DIR/doctor.json"
  # exits 1 with its document, as the real doctor does when a check is a warning
  [ ! -f "$FAKE96_DIR/doctor.exit" ] || exit "$(cat "$FAKE96_DIR/doctor.exit")"
  ;;
budget) cat "$FAKE96_DIR/budget.json" ;;
*)
  printf 'fake fugaro: unexpected %s\n' "${1:-}" >&2
  exit 64
  ;;
esac
FUGARO_EOF

  cat >"$1/bin/curl" <<'CURL_EOF'
#!/usr/bin/env bash
# A fake curl for check96.sh's test. It reads the check's own `--config -` from
# stdin, which is where every credential the check holds travels, and routes on
# the URL. The whole argv is recorded and the CONFIG IS NOT: a check that put a
# token on its command line would show up in that log, and one that keeps it in
# the config shows up nowhere.
set -euo pipefail
printf 'curl %s\n' "$*" >>"$FAKE96_DIR/calls"
outfile=""
writefmt=""
cfg=""
while [ $# -gt 0 ]; do
  case "$1" in
  --config)
    cfg=$(cat)
    shift
    ;;
  -o)
    outfile=$2
    shift 2
    ;;
  -w)
    writefmt=$2
    shift 2
    ;;
  -X)
    shift 2
    ;;
  *) shift ;;
  esac
done
url=$(printf '%s\n' "$cfg" | sed -n 's/^url *= *"\(.*\)"$/\1/p')
auth=$(printf '%s\n' "$cfg" | sed -n 's/^header *= *"Authorization: Bearer \(.*\)"$/\1/p')
rid=$(printf '%s\n' "$cfg" | sed -n 's/^header *= *"X-Fugaro-Run-Identity: \(.*\)"$/\1/p')
data=$(printf '%s\n' "$cfg" | sed -n 's/^data *= *"\(.*\)"$/\1/p')

body=""
code=200
case "$url" in
*accounts:signInWithCustomToken*)
  if [ "${FAKE96_EXCHANGE_LOST:-no}" = yes ]; then
    # The POST reaches Identity Toolkit and its answer is lost: the user is
    # created and this check hears nothing, which is the one shape in which a
    # uid recorded only after a token came back would leave an orphan the
    # `restore` line never names.
    printf 'curl: (56) connection reset by peer\n' >&2
    exit 56
  fi
  # The custom token the check signed carries the uid; the ID token answers with
  # it, so every mint call below can be told which repository's identity it is.
  uid=$(printf '%s' "$data" | sed -n 's/.*FAKEJWT\.\([^.]*\)\..*/\1/p')
  if [ -z "$uid" ]; then
    code=400
    body='{"error":{"message":"INVALID_CUSTOM_TOKEN"}}'
  else
    body=$(printf '{"idToken":"FAKEIDTOKEN.%s.signature","expiresIn":"3600"}' "$uid")
  fi
  ;;
"$FAKE96_MINT_URL"*)
  case "$auth" in
  "")
    # No identity at all: Cloud Run's own front end, before the container. The
    # body is Google's -- the platform's own HTML, so the check prints none of
    # it and parses none of it. FAKE96_NOIDENT_BODY is the case where the call
    # reached the container instead, which is a service deployed with IAM off:
    # the body is then the service's typed refusal, and that is what the
    # front-end row reads to tell the two 403s apart.
    code=403
    body="${FAKE96_NOIDENT_BODY:-}"
    ;;
  *"IDTOKEN-CALLER-${FAKE96_OUTSIDER_DOMAIN}"*)
    # A caller that is no job account of the installation: IAM let it through
    # (the case of an account somebody granted run.invoker) and the service's own
    # account table refuses it. A case that wants the finding instead sets
    # FAKE96_OUTSIDER_IS_JOB=yes, and then this caller is answered like a job.
    if [ "${FAKE96_OUTSIDER_IS_JOB:-no}" = yes ]; then
      code=200
      body=$(cat "$FAKE96_DIR/mint.json")
    else
      code=403
      body='{"error":"unverified_job_identity","message":"the caller is not a job of this installation"}'
    fi
    ;;
  *)
    case "$rid" in
    *"~$FAKE96_OTHER_SLUG~"*)
      code=403
      body='{"error":"unverified_run_identity","message":"the run identity is not a run of the calling job'"'"'s repository"}'
      ;;
    *)
      code=${FAKE96_MINT_CODE:-200}
      if [ -n "${FAKE96_MINT_BODY:-}" ]; then
        body=$FAKE96_MINT_BODY
      else
        body=$(cat "$FAKE96_DIR/mint.json")
      fi
      ;;
    esac
    ;;
  esac
  ;;
*api.github.com/installation/repositories*)
  body=$(cat "$FAKE96_DIR/repos.json")
  ;;
*api.github.com/repos/*/contents/*)
  code=200
  body='[]'
  ;;
*api.github.com/repos/*/actions/workflows/*/dispatches*)
  code=403
  body='{"message":"Resource not accessible by integration"}'
  ;;
*accounts:delete*)
  # The uid, the attempt it is on, and the answer. FAKE96_DELETE_FAIL=once
  # answers the first attempt for each uid 500 and the retry 200 (a deletion the
  # check has to read the status of and take again), and =always answers every
  # attempt 500 (the deletion the run of 2026-11-24 met and never reported). The
  # `deleted` file is the uids a deletion was ASKED for — FAKE96_SURVIVOR
  # answers the read-back with them, which is the project still holding them.
  uid=$(printf '%s' "$data" | sed -n 's/.*\\"localId\\":\\"\([^\\]*\)\\".*/\1/p')
  printf '%s\n' "$uid" >>"$FAKE96_DIR/deleted"
  printf '%s\n' "$uid" >>"$FAKE96_DIR/delete-attempts"
  ntries=0
  [ -f "$FAKE96_DIR/delete-tries-$uid" ] && ntries=$(cat "$FAKE96_DIR/delete-tries-$uid")
  ntries=$((ntries + 1))
  printf '%s\n' "$ntries" >"$FAKE96_DIR/delete-tries-$uid"
  case "${FAKE96_DELETE_FAIL:-no}" in
  always) code=500 ;;
  once) [ "$ntries" -gt 1 ] || code=500 ;;
  esac
  if [ "$code" = 200 ]; then
    body='{}'
  else
    body='{"error":{"code":500,"message":"INTERNAL"}}'
  fi
  ;;
*accounts:batchGet*)
  if [ -z "$auth" ]; then
    # No bearer at all. Identity Toolkit answers that with 401 and a JSON error
    # document that carries no `users`, so a read-back that went out with an
    # empty token counts zero survivors out of a list nobody read.
    code=401
    body='{"error":{"code":401,"message":"Request had invalid authentication credentials."}}'
  elif [ "${FAKE96_BATCHGET_PAGES:-no}" = yes ]; then
    # A paged project: the first page holds none of this run's uids and says
    # there is another page, the second one holds them. A read-back that stopped
    # at the first page would pass a project that still has both users.
    case "$url" in
    *pageToken=page2*) body=$(python3 - "$FAKE96_DIR/deleted" <<'PY'
import json, sys
try:
    uids = [l.strip() for l in open(sys.argv[1]) if l.strip()]
except FileNotFoundError:
    uids = []
print(json.dumps({"users": [{"localId": u} for u in uids]}))
PY
    ) ;;
    *) body='{"users":[],"nextPageToken":"page2"}' ;;
    esac
  elif [ -n "${FAKE96_BATCHGET_NOT_JSON:-}" ]; then
    # The user list read back as something this check cannot parse. The row's
    # whole assertion is the count out of this document, so a case wants it to
    # stop the run rather than to read back as an empty count.
    body=$FAKE96_BATCHGET_NOT_JSON
  elif [ "${FAKE96_SURVIVOR:-no}" = yes ]; then
    body=$(python3 - "$FAKE96_DIR/deleted" <<'PY'
import json, sys
try:
    uids = [l.strip() for l in open(sys.argv[1]) if l.strip()]
except FileNotFoundError:
    uids = []
print(json.dumps({"users": [{"localId": u} for u in uids]}))
PY
    )
  else
    body='{"users":[]}'
  fi
  ;;
*)
  printf 'fake curl: unexpected url %s\n' "$url" >&2
  exit 64
  ;;
esac

if [ -n "$outfile" ]; then
  printf '%s' "$body" >"$outfile"
else
  printf '%s' "$body"
fi
if [ -n "$writefmt" ]; then
  # curl's own -w formats are printf-like: this check uses %{http_code} alone
  # and once behind a \n, and both have to come out as curl writes them.
  fmt=${writefmt//\\n/$'\n'}
  printf '%s' "${fmt//\%\{http_code\}/$code}"
fi
CURL_EOF

  chmod +x "$1/bin/gcloud" "$1/bin/fugaro" "$1/bin/curl"
}

# refuse_scratch_removal dir — a fake `rm` for the one case about a scratch
# directory that cannot be removed: it refuses the scratch directory itself
# (mktemp -d's `chk96.XXXXXXXX` and nothing under it, so the check's own removals
# inside it still work) and is the real `rm` for everything else. It is written
# by the case that wants it and by no other: a `restore` row that FAILs has to
# make the run exit 1, and this is the only way to get one.
refuse_scratch_removal() { # dir
  cat >"$1/bin/rm" <<RM_EOF
#!/usr/bin/env bash
set -euo pipefail
for a in "\$@"; do
  case "\$a" in
  */chk96.????????) printf 'rm: %s: Operation not permitted\n' "\$a" >&2; exit 1 ;;
  esac
done
exec $(command -v rm) "\$@"
RM_EOF
  chmod +x "$1/bin/rm"
}

# ---------------------------------------------------------------- the fixtures
write_doctor() { # dir [GCP_PROJECT] [NAME]
  printf '{"ok": true, "checks": [], "project": {"name": "%s", "gcp_project": "%s", "region": "%s"}}\n' \
    "${3:-$PROJECT_NAME}" "${2:-$PROJECT}" "$REGION" >"$1/state/doctor.json"
}

# write_budget dir — the installation's repository state. BUDGET_REPOS=one makes
# the sandbox repository the only one with state, which is the one shape in which
# the check derives the repository itself instead of refusing to pick.
write_budget() { # dir
  if [ "${BUDGET_REPOS:-two}" = one ]; then
    printf '{"project": "%s", "gcp_project": "%s", "mode": "observe", "day": "2026-11-10", "repos": [{"slug": "%s", "repo": "%s"}], "running": []}\n' \
      "$FUGARO_PROJECT" "$PROJECT" "$SANDBOX_SLUG" "$SANDBOX_REPO" >"$1/state/budget.json"
    return 0
  fi
  cat >"$1/state/budget.json" <<JSON
{"project": "$FUGARO_PROJECT", "gcp_project": "$PROJECT", "mode": "observe", "day": "2026-11-10",
 "repos": [{"slug": "$SANDBOX_SLUG", "repo": "$SANDBOX_REPO"},
           {"slug": "$OTHER_SLUG", "repo": "$OTHER_REPO"}],
 "running": []}
JSON
}

# write_config dir [SERVICE_URL] — the installation's own config file. An empty
# argument leaves the credentials_service block out entirely, which is a
# repository whose root has not been applied with the service on; READY=no
# leaves the per-repository switch out of every entry instead.
write_config() { # dir
  local dir=$1 url=${2-$SERVICE_URL}
  {
    printf 'project: %s\n' "$PROJECT_NAME"
    if [ -n "$url" ]; then
      printf 'credentials_service:\n  url: %s\n' "$url"
    fi
    printf 'budget:\n  rtdb_url: https://%s-default-rtdb.firebaseio.com\n' "$FUGARO_PROJECT"
    printf '  firebase_project: %s\n  firebase_api_key: %s\n  token_signer: %s\n' \
      "$FUGARO_PROJECT" "$FIREKEY" "$SIGNER"
    # Four spaces, which is what fugaro itself writes: localcfg.Config.Marshal
    # is yaml.Marshal (yaml.v3's default indent), and a check that only finds a
    # repository at two spaces finds none of them in a real config.
    #
    # Both repositories carry the switch on the default fixture: the check reads
    # whichever one it is given, and a repository whose record says off while its
    # job carries the service's address is a divergence the job-env row reports
    # rather than a healthy installation.
    printf 'repos:\n'
    local repo
    for repo in "$SANDBOX_REPO" "$OTHER_REPO"; do
      printf '    %s:\n        provider: github\n        workflows:\n            - default\n' "$repo"
      if [ "${READY:-yes}" = yes ]; then
        printf '        credentials_service_ready: true\n'
      fi
    done
  } >"$dir/state/fugaro.yaml"
}

# write_job dir — the sandbox repository's own job. JOB_URL=no takes the service
# URL off it, JOB_APP_KEY=no takes the App key's environment entry and mount
# off it, JOB_PROFILE=yes makes it a shared project job, JOB_SECOND=yes gives the
# repository a second job of its own (one per workflow, which the check refuses
# to choose in unless `--workflow` names one, or unless exactly one of the two
# labels is not a named account's), JOB_WORKFLOW is the job's own workflow label
# and JOB_SECOND_WORKFLOW the second job's (a named account's is the workflow
# joined to the account, `<workflow>_<account>`), JOB_SA overrides the account it
# runs as, and JOB_SECOND_SA the second job's own — so a case can say which of
# the two a run read.
write_job() { # dir
  local dir=$1
  JOB_URL="${JOB_URL-yes}" JOB_APP_KEY="${JOB_APP_KEY-yes}" JOB_PROFILE="${JOB_PROFILE:-no}" \
    JOB_SECOND="${JOB_SECOND:-no}" JOB_SECOND_SA="${JOB_SECOND_SA:-$JOBSA}" \
    JOB_WORKFLOW="${JOB_WORKFLOW:-default}" \
    JOB_NAME="${JOB_NAME:-$JOB}" JOB_SA="${JOB_SA:-$JOBSA}" python3 - "$dir/state/job.json" "$dir/state/jobs.json" <<'PY'
import json, os, sys

env = [{"name": "FUGARO_PROJECT", "value": os.environ["FAKE96_PROJ"]},
       {"name": "FUGARO_GITHUB_APP_ID", "value": os.environ["FAKE96_APPID"]}]
container = {"env": env}
spec = {"serviceAccountName": os.environ["JOB_SA"]}
labels = {"fugaro_repo": os.environ["FAKE96_LABEL"], "fugaro_workflow": os.environ["JOB_WORKFLOW"]}
if os.environ["JOB_URL"] == "yes":
    env.append({"name": "FUGARO_CREDENTIALS_SERVICE_URL", "value": os.environ["FAKE96_URL"]})
if os.environ["JOB_APP_KEY"] == "yes":
    env.append({"name": "FUGARO_GITHUB_APP_PRIVATE_KEY",
                "valueSource": {"secretKeyRef": {"secret": os.environ["FAKE96_APPKEY"], "key": "latest"}}})
    container["volumeMounts"] = [{"name": "app-key", "mountPath": "/secrets/app-key"}]
    spec["volumes"] = [{"name": "app-key", "secret": {"secretName": os.environ["FAKE96_APPKEY"]}}]
if os.environ["JOB_PROFILE"] == "yes":
    labels = {"fugaro_profile": "shared", "fugaro_role": "project"}
spec["containers"] = [container]
job = {"metadata": {"name": os.environ["JOB_NAME"], "labels": labels},
       "spec": {"template": {"spec": {"template": {"spec": spec}}}}}
check = {"metadata": {"name": os.environ["JOB_NAME"] + "-check",
                      "labels": {"fugaro_repo": os.environ["FAKE96_LABEL"], "fugaro_role": "check"}},
         "spec": {"template": {"spec": {"template": {"spec": {"serviceAccountName": os.environ["JOB_SA"],
                                        "containers": [{"env": []}]}}}}}}
jobs = [job, check]
describes = {os.environ["JOB_NAME"]: job}
if os.environ.get("JOB_SECOND") == "yes":
    second = json.loads(json.dumps(job))
    second["metadata"]["name"] = os.environ["JOB_NAME"] + "-second"
    second["metadata"]["labels"]["fugaro_workflow"] = os.environ.get("JOB_SECOND_WORKFLOW") or "second"
    second["spec"]["template"]["spec"]["template"]["spec"]["serviceAccountName"] = os.environ["JOB_SECOND_SA"]
    jobs.insert(0, second)
    describes[second["metadata"]["name"]] = second
open(sys.argv[1], "w", encoding="utf-8").write(json.dumps(job))
open(sys.argv[2], "w", encoding="utf-8").write(json.dumps(jobs))
for name, doc in describes.items():
    with open(os.path.join(os.path.dirname(sys.argv[1]), "job-%s.json" % name), "w", encoding="utf-8") as f:
        f.write(json.dumps(doc))
PY
}

write_service() { # dir
  # SVC_SHARED=yes puts the shared class's own table (FUGARO_SHARED_JOB_ACCOUNTS)
  # in the deployed revision's environment, which is a service the installation
  # module has rendered the class onto; the default is a service not re-applied
  # since that release, whose shared project job's service-side rows stop on the
  # empty set.
  local shared_env=""
  if [ "${SVC_SHARED:-no}" = yes ]; then
    shared_env=', {"name": "FUGARO_SHARED_JOB_ACCOUNTS", "value": "[{\"profile\":\"shared\",\"provider\":\"github\",\"account\":\"team-a\",\"repos\":[\"github/acme/sandbox\"]}]"}'
  fi
  cat >"$1/state/services.json" <<JSON
[{"metadata": {"name": "history", "labels": {"fugaro_role": "history"}}},
 {"metadata": {"name": "$SERVICE", "labels": {"fugaro_role": "credentials", "fugaro": "managed"}}}]
JSON
  cat >"$1/state/service.json" <<JSON
{"metadata": {"name": "$SERVICE", "labels": {"fugaro_role": "credentials"}},
 "spec": {"template": {"spec": {"serviceAccountName": "$SVCSA",
   "containers": [{"env": [{"name": "FUGARO_PROJECT", "value": "$FUGARO_PROJECT"}$shared_env]}]}}},
 "status": {"url": "$SERVICE_URL"}}
JSON
}

# write_secrets dir [APPKEY_MEMBER] — the bundle's policy is Q6's one grant; the
# App key's carries a project-wide operator and, when APPKEY_MEMBER=job, the
# job's own account, which is what makes the job hold the key.
write_secrets() { # dir
  local dir=$1 member=${2:-job}
  cat >"$dir/state/secrets.json" <<JSON
[{"name": "$APPKEY", "labels": {"fugaro": "managed", "fugaro_project": "$FUGARO_PROJECT", "fugaro_secret": "$APPKEY"}},
 {"name": "$BUNDLE", "labels": {"fugaro": "managed", "fugaro_project": "$FUGARO_PROJECT"}}]
JSON
  local appkey_members="\"serviceAccount:owner@example.com\""
  if [ "$member" = job ]; then
    appkey_members="\"serviceAccount:$JOBSA\", \"serviceAccount:owner@example.com\""
  fi
  printf '{"bindings": [{"role": "roles/secretmanager.secretVersionManager", "members": [%s]}]}\n' \
    "$appkey_members" >"$dir/state/policy-app.json"
  printf '{"bindings": [{"role": "roles/secretmanager.secretAccessor", "members": ["serviceAccount:%s"]}]}\n' \
    "$SVCSA" >"$dir/state/policy-bundle.json"
}

# write_audit dir [CHECKED_SLUG OTHER_SLUG] — the service's log. The two
# templates are per run -- the mint's line names the repository the token was
# minted for and the refusal's names the run identity's own, which is the pair
# a case that names its repository has to swap. The purpose filter is the
# front-end row's count, and `audit-purpose-after` is what a case writes to
# make that count move.
#
# The refusal's read carries the TWO lines the service really writes for a
# refused call and not one: the audit line, whose status is a string, and the
# diagnosis beside it (internal/credsvc's logRefusal, the line an operator greps
# as `credsvc: refused`), whose `status` is the HTTP status as a NUMBER. A
# fixture of one line is what let the reader's join of that status pass a test
# suite and crash the live run of 2026-11-24.
#
# Both carry all ten of the audit contract's fields, empty ones included, and
# they have to: the reader tells an audited act from any other line of the read
# by that whole shape, so a fixture written with fewer fields is read as no
# audited act at all.
write_audit() { # dir
  local dir=$1 checked=${2:-$SANDBOX_SLUG} other=${3:-$OTHER_SLUG}
  local refusal_message="the run identity is not a run of the calling job's repository"
  printf '[{"jsonPayload": {"run": "@RUN@", "repository": "%s", "job": "%s", "caller": "%s", "credential": "%s", "purpose": "mint", "tier": "", "status": "ok", "slip": "", "owner": ""}}]\n' \
    "$checked" "$JOB" "$JOBSA" "$APPKEY" >"$dir/state/audit-ok.tmpl"
  printf '[{"jsonPayload": {"run": "@RUN@", "repository": "%s", "job": "%s", "caller": "%s", "credential": "%s", "purpose": "mint", "tier": "", "status": "unverified_run_identity", "slip": "", "owner": ""}},\n {"jsonPayload": {"type": "unverified_run_identity", "status": 403, "repository": "%s", "run": "@RUN@", "message": "%s", "tried": "", "read": "", "error_class": ""}}]\n' \
    "$other" "$JOB" "$JOBSA" "$APPKEY" "$other" "$refusal_message" >"$dir/state/audit-refusal.tmpl"
  printf '[]\n' >"$dir/state/audit-purpose.json"
  : >"$dir/state/audit-purpose-after"
}

# The three answers the fake service gives: the mint's token, the two refusals
# and the installation's repository list. The repository they name is the one
# the check is about, which is $SANDBOX_REPO unless a case named another: the
# service mints for the calling repository alone, and the token's reach at
# GitHub is that repository's own. The mint's answer names it the way the real
# service does — the canonical "<provider>/<owner>/<name>"
# (internal/credsvc's MintResponse), not the bare "<owner>/<name>" the config
# and the budget document use — while GitHub's own `full_name` is the bare one.
write_answers() { # dir [CHECKED_REPO]
  local dir=$1 checked=${2:-$SANDBOX_REPO}
  printf '{"token": "%s", "expires_at": "%s", "repository": "github/%s"}\n' \
    "$MINTED" "$(date -u -d '+45 minutes' +%Y-%m-%dT%H:%M:%SZ 2>/dev/null || date -u -v+45M +%Y-%m-%dT%H:%M:%SZ)" \
    "$checked" >"$dir/state/mint.json"
  printf '{"total_count": 1, "repositories": [{"full_name": "%s"}]}\n' "$checked" >"$dir/state/repos.json"
}

# setup_case NAME — a fresh case: the fakes, a fugaro-dev installation whose
# config records the service, a repository job with the service on it and the
# App key still in its environment (the state this check is run against, its
# drop held), and a service whose answers are all the expected ones. A case
# changes what it is about.
setup_case() {
  dir=$work/$1
  mkdir -p "$dir/bin" "$dir/state" "$dir/tmp"
  write_fakes "$dir"
  : >"$dir/state/calls"
  export FAKE96_DIR="$dir/state" FAKE96_PROJ="$FUGARO_PROJECT" FAKE96_APPID="$APPID"
  export FAKE96_LABEL="$SANDBOX_SLUG" FAKE96_URL="$SERVICE_URL"
  export FAKE96_APPKEY="$APPKEY" FAKE96_BUNDLE="$BUNDLE"
  # The interval between the check's re-reads of the service's log is not what
  # any case measures, and the one case whose line never arrives would sit out the
  # whole 90-second bound at the script's own 5 seconds. Nothing here sleeps.
  export CHECK96_LOG_POLL=0 CHECK96_GRANT_POLL=0 CHECK96_GRANT_TRIES=2
  export FAKE96_OTHER_SLUG="$OTHER_SLUG"
  export FAKE96_OUTSIDER_DOMAIN="${SIGNER##*@}"
  export FAKE96_MINT_URL="$SERVICE_URL/v1/github/installation-token"
  write_doctor "$dir"
  write_budget "$dir"
  write_config "$dir"
  write_service "$dir"
  write_job "$dir"
  write_secrets "$dir"
  write_audit "$dir"
  write_answers "$dir"
  : >"$dir/state/deleted"
}

# run96 [ARGS...] — runs the check on the case at hand. The sandbox repository is
# named for the case, because that is what the check asks of the owner: the
# default fixture has two repositories with state, and the check refuses to pick
# one of several itself (RUN96_UNNAMED=yes is for the cases about what it does
# then, and for the cases that name a repository of their own). RUN96_ARGS adds
# arguments, RUN96_PATH prefixes PATH (for a fake that has to come first), and
# RUN96_ENV names environment variables (NAME=value). Sets $status, $out and
# $dir/err. The agent markers are dropped from this test's own environment: a
# preflight refuses a coding agent's session by name, and this suite may itself
# be started from one — the case that measures that refusal sets the marker
# again, and a variable given as an argument wins over `env -u`.
run96() {
  status=0
  local named=("$SANDBOX_REPO")
  [ "${RUN96_UNNAMED:-no}" = yes ] && named=()
  out=$(env -u CLAUDECODE -u CLAUDE_CODE_ENTRYPOINT -u CLAUDE_CODE_REMOTE -u CURSOR_AGENT -u AI_AGENT \
    TMPDIR="$dir/tmp" FAKE96_DIR="$dir/state" FUGARO_CONFIG="$dir/state/fugaro.yaml" \
    PATH="${RUN96_PATH:+$RUN96_PATH:}$dir/bin:$PATH" \
    LIVE_CHECK_LIB="$LIVE_CHECK_LIB" \
    ${RUN96_ENV[@]+"${RUN96_ENV[@]}"} \
    bash "$script" ${RUN96_ARGS[@]+"${RUN96_ARGS[@]}"} ${named[@]+"${named[@]}"} "$@" 2>"$dir/err") || status=$?
  printf '%s' "$out" >"$dir/out"
  RUN96_ARGS=()
  RUN96_ENV=()
  RUN96_PATH=""
  RUN96_UNNAMED=no
  BUDGET_REPOS=two
}

expect_block_keys() { # out what
  local key
  expect_contains "$1" "CHECK 96 RESULT" "$2: the block"
  for key in "${BLOCK_KEYS[@]}"; do
    expect_contains "$1" "FACT $key:" "$2: the $key row"
  done
}

scratch_of() { # dir — the scratch directory the run announced
  sed -n 's/^.*scratch directory: \([^ ]*\).*/\1/p' "$1/err" | head -n 1
}

expect_scratch_gone() { # dir what
  local scratch
  scratch=$(scratch_of "$1")
  if [ -z "$scratch" ]; then
    fail "$2: the script did not say where its scratch directory is"
    return 0
  fi
  [ -d "$scratch" ] && fail "$2: the scratch directory $scratch survived the run"
  [ -z "$(find "$1/tmp" -mindepth 1 2>/dev/null)" ] || fail "$2: files were left in TMPDIR: $(find "$1/tmp" -mindepth 1)"
  return 0
}

# expect_no_credential_anywhere dir what — no secret the run held is in what it
# printed, and none is on any command line any fake was given. The argv log is
# the point: a token passed with `-H` instead of `--config -` is visible to
# every user of the machine, and this is the assertion that says it is not.
expect_no_credential_anywhere() { # dir what
  local dir=$1 what=$2 printed
  printed=$(cat "$dir/out" "$dir/err" 2>/dev/null || true)
  local needle
  for needle in "$MINTED" "$FIREKEY" FAKEJWT FAKEIDTOKEN ACCESS-TOKEN-FIXTURE; do
    expect_absent "$printed" "$needle" "$what: '$needle' in what the run printed"
    expect_absent "$(cat "$dir/state/calls")" "$needle" "$what: '$needle' on a command line"
  done
  expect_absent "$printed" ghs_ "$what: the token prefix in what the run printed"
}

# ------------------------------------------------------------------- the tests
test_doctor_exit_1_is_an_answer() {
  setup_case doctor-exit-1
  printf '1\n' >"$dir/state/doctor.exit"
  run96
  expect_status "$status" 0 "doctor exit 1: the document it printed is the answer"
  expect_contains "$out" "FACT installation: PASS — " "doctor exit 1: the installation is read"
}

test_happy_path() {
  setup_case happy
  run96
  expect_status "$status" 0 "happy path"
  expect_block_keys "$out" "happy path"
  expect_contains "$out" "CHECK 96 RESULT END (exit 0)" "happy path: the end line"
  expect_contains "$out" "FACT installation: PASS — " "happy path: the installation"
  expect_contains "$out" "$SANDBOX_REPO" "happy path: the repository it derived"
  expect_contains "$out" "$OTHER_REPO" "happy path: the second repository the pairing case needs"
  expect_contains "$out" "FACT service: PASS — " "happy path: the service"
  expect_contains "$out" "$SERVICE_URL" "happy path: the URL it read"
  expect_contains "$out" "FACT job: PASS — " "happy path: the job"
  expect_contains "$out" "$JOB" "happy path: the job it found by its label"
  expect_contains "$out" "FACT job-env: PASS — " "happy path: the job's environment"
  expect_contains "$out" "FACT app-key: PASS — " "happy path: the first claim"
  expect_contains "$out" "C2.3's drop HELD" "happy path: the held drop is the expected answer here"
  expect_contains "$out" "FACT bundle: PASS — " "happy path: Q6's one grant"
  expect_contains "$out" "FACT front-end: PASS — " "happy path: the front end refused the anonymous call"
  expect_contains "$out" "FACT mint: PASS — " "happy path: the mint"
  expect_contains "$out" "$SANDBOX_REPO" "happy path: the repository the token is for"
  expect_contains "$out" "the request has no repository field to fill in" "happy path: the request cannot name another"
  expect_contains "$out" "FACT reach: PASS — " "happy path: the token's reach at GitHub"
  expect_contains "$out" "FACT audit: PASS — " "happy path: the service's own line"
  expect_contains "$out" "FACT pairing: PASS — " "happy path: X's run with Y's job"
  expect_contains "$out" "the run identity is not a run of the calling job's repository" "happy path: the refusal's own message"
  expect_contains "$out" "FACT outsider: PASS — " "happy path: a caller that is no job account"
  expect_contains "$out" "FACT survivors: PASS — " "happy path: nothing this check created survives"
  expect_contains "$out" "FACT xtrace: PASS — " "happy path: not tracing"
  expect_contains "$out" "FACT restore: PASS — " "happy path: the Restore"
  expect_absent "$out" "FACT secret-scan:" "happy path: nothing was dropped from the block"
  expect_no_credential_anywhere "$dir" "happy path"
  expect_scratch_gone "$dir" "happy path"
}

test_dry_run_runs_nothing_that_writes() {
  setup_case dry
  run96 --dry-run
  expect_status "$status" 0 "dry run"
  expect_contains "$out" "CHECK 96 RESULT" "dry run: the block"
  expect_contains "$out" "FACT dry-run: PASS — " "dry run: the row that says so"
  expect_contains "$out" "guards and every read only" "dry run: what it did"
  expect_contains "$(cat "$dir/err")" "NOTHING below was run" "dry run: the plan"
  expect_contains "$(cat "$dir/err")" "MINTS a real GitHub installation token" "dry run: the mint it did not make"
  expect_contains "$(cat "$dir/err")" "accounts:delete" "dry run: the deletions it did not make"
  expect_contains "$out" "INFO — not measured" "dry run: the rows it did not measure"
  # The reads happened, the calls did not.
  expect_contains "$(cat "$dir/state/calls")" "gcloud run services list" "dry run: the service read"
  expect_absent "$(cat "$dir/state/calls")" "curl " "dry run: a network call"
  expect_absent "$(cat "$dir/state/calls")" "sign-jwt" "dry run: a signed run identity"
  expect_absent "$(cat "$dir/state/calls")" "accounts:delete" "dry run: a deletion"
  expect_scratch_gone "$dir" "dry run"
}

test_preflight_passes_and_writes_nothing() {
  setup_case preflight-ok
  run96 --preflight
  expect_status "$status" 0 "preflight: every precondition holds"
  expect_contains "$(cat "$dir/err")" "preflight passed" "preflight: says so"
  # A preflight prints its own lines and no RESULT block, and records no fact.
  expect_absent "$out" "CHECK 96 RESULT" "preflight: no block"
  expect_absent "$out" "FACT " "preflight: no fact"
  # The reads happened, the calls that write and launch did not.
  expect_contains "$(cat "$dir/state/calls")" "gcloud run services list" "preflight: the service read"
  expect_contains "$(cat "$dir/state/calls")" "gcloud run jobs list" "preflight: the job read"
  expect_absent "$(cat "$dir/state/calls")" "curl " "preflight: a network call"
  expect_absent "$(cat "$dir/state/calls")" "sign-jwt" "preflight: a signed run identity"
  expect_absent "$(cat "$dir/state/calls")" "add-iam-policy-binding" "preflight: a grant"
  expect_absent "$(cat "$dir/state/calls")" "accounts:delete" "preflight: a deletion"
  expect_no_credential_anywhere "$dir" "preflight"
  expect_scratch_gone "$dir" "preflight"
}

test_preflight_reports_every_blocker_at_once() {
  setup_case preflight-blocked
  # Two preconditions bent at once: no credentials service is deployed, and the
  # repository has two jobs of its own with no --workflow to tell them apart.
  # Both have to appear in one report, each with the command that clears it.
  printf '[]\n' >"$dir/state/services.json"
  JOB_SECOND=yes write_job "$dir"
  run96 --preflight
  expect_status "$status" 1 "preflight: a bent precondition blocks"
  local err
  err=$(cat "$dir/err")
  expect_contains "$err" "preflight found 2 blocker(s)" "preflight: both at once"
  expect_contains "$err" "BLOCKED service: no single credentials service is deployed in $PROJECT/$REGION" \
    "preflight: the service blocker"
  expect_contains "$err" "fix: fugaro update" "preflight: the service fix"
  expect_contains "$err" "BLOCKED job: $SANDBOX_REPO has 2 jobs of its own in $PROJECT/$REGION" \
    "preflight: the job blocker"
  expect_contains "$err" "fix: bash scripts/live-checks/check96.sh --preflight --workflow default $SANDBOX_REPO" \
    "preflight: the job fix names a real workflow and repository"
  expect_absent "$out" "CHECK 96 RESULT" "preflight: no block"
  expect_absent "$(cat "$dir/state/calls")" "curl " "preflight: a call that writes"
  expect_scratch_gone "$dir" "preflight: blocked"
}

test_preflight_is_refused_for_a_coding_agents_session() {
  setup_case preflight-agent
  RUN96_ENV=(CLAUDECODE=1)
  run96 --preflight
  expect_status "$status" 2 "preflight in a coding agent's session"
  expect_contains "$(cat "$dir/err")" "coding agent" "preflight: the refusal"
  expect_absent "$out" "CHECK 96 RESULT" "preflight: no block"
  expect_absent "$(cat "$dir/state/calls")" "gcloud run services list" "preflight: no read before the refusal"
  expect_scratch_gone "$dir" "preflight refused"
}

test_a_named_repository_is_the_one_checked_and_a_lone_one_needs_no_name() {
  setup_case named
  # The check's roles swap when the repository is named: the sandbox is the one
  # named and the pairing case's run identity has to belong to the other one, so
  # the fake is told which repository this run's pairing case is about.
  RUN96_ENV=(FAKE96_OTHER_SLUG="$SANDBOX_SLUG")
  RUN96_UNNAMED=yes
  write_audit "$dir" "$OTHER_SLUG" "$SANDBOX_SLUG"
  write_answers "$dir" "$OTHER_REPO"
  run96 "$OTHER_REPO"
  expect_status "$status" 0 "named repository"
  expect_contains "$out" "the sandbox repository is $OTHER_REPO (slug $OTHER_SLUG), the one you named" \
    "named repository: the one named"
  expect_contains "$out" "the second repository the pairing case needs is $SANDBOX_REPO" \
    "named repository: the other one is the pairing case's"
  # And with no argument where the installation's state holds exactly one
  # repository: that one is the sandbox, so the run gets past the naming. It
  # stops in that same step, with the `installation` row unmeasured, because the
  # second repository the pairing case needs is not in the state — which is why
  # the command the owner runs names the repository: a derivation this check can
  # make is a derivation on an installation that cannot pass the third claim
  # anyway. What this case reads is that the run got as far as that stop instead
  # of the refusal to pick.
  BUDGET_REPOS=one
  setup_case derived
  RUN96_UNNAMED=yes
  run96
  expect_status "$status" 2 "the derived repository"
  expect_contains "$out" "the installation has one repository with state, and the pairing case needs a second one" \
    "the derived repository: the one repository with state was read as the sandbox"
  expect_absent "$out" "cannot tell which one is the sandbox" \
    "the derived repository: no refusal to pick a repository where there is only one"
}

test_a_derivation_among_several_repositories_is_refused() {
  setup_case ambiguous
  # Two repositories with state and no name given: the check must not pick one,
  # because it mints a real GitHub installation token for whatever it names. It
  # stops instead, and the message lists what it could have been.
  RUN96_UNNAMED=yes
  run96
  expect_status "$status" 2 "the ambiguous derivation"
  expect_contains "$out" "this installation has 2 repositories with state and none was named, so this check cannot tell which one is the sandbox: name it, one of $OTHER_REPO, $SANDBOX_REPO" \
    "the ambiguous derivation: the refusal names the candidates"
  expect_contains "$out" "FACT installation: FAIL — not reached" "the ambiguous derivation: nothing was claimed"
  expect_absent "$(cat "$dir/state/calls")" "curl " "the ambiguous derivation: a call before the refusal"
  expect_absent "$(cat "$dir/state/calls")" "installation-token" "the ambiguous derivation: a mint"
}

test_a_repository_that_is_not_one_with_state_is_refused() {
  setup_case notmine
  RUN96_UNNAMED=yes
  run96 acme/not-managed
  expect_status "$status" 2 "a repository with no state"
  expect_contains "$out" "acme/not-managed is not one of this installation's repositories with state" \
    "a repository with no state: the refusal says which"
  expect_absent "$(cat "$dir/state/calls")" "curl " "a repository with no state: a call before the refusal"
}

test_belong_is_refused() {
  setup_case belong
  RUN96_UNNAMED=yes
  run96 acme/belong-sandbox
  expect_status "$status" 2 "belong"
  expect_contains "$out" "aborted: FAIL" "belong: the abort is recorded"
  expect_contains "$out" "never belong" "belong: the guard says why"
  expect_absent "$(cat "$dir/state/calls")" "gcloud" "belong: a cloud call before the guard"
  expect_absent "$(cat "$dir/state/calls")" "fugaro" "belong: a fugaro call before the guard"
}

test_a_repository_argument_that_is_not_owner_name_is_refused() {
  setup_case shape
  RUN96_UNNAMED=yes
  run96 sandbox
  expect_status "$status" 2 "argument shape"
  expect_contains "$out" "it has to be <owner>/<name>" "argument shape: the message"
  expect_absent "$(cat "$dir/state/calls")" "curl " "argument shape: a call before the guard"
}

test_a_config_that_is_not_fugaro_dev_stops() {
  setup_case otherproject
  write_doctor "$dir" other-project
  run96
  expect_status "$status" 2 "another project"
  expect_contains "$out" "runs on $PROJECT only" "another project: the guard says why"
  expect_contains "$out" "FACT installation: FAIL — not reached" "another project: no claim was measured"
  expect_absent "$(cat "$dir/state/calls")" "curl " "another project: a call before the guard"
}

test_another_installation_on_fugaro_dev_stops() {
  setup_case otherinstallation
  # The GCP project is not the installation: everything this check reads out of
  # the config in force — the Firebase project, the token signer and the
  # restricted web API key — belongs to whichever installation that config names,
  # so a second installation on fugaro-dev would be read as this one and minted
  # against. The register's row says Check 96 runs on installation fugaro.
  write_doctor "$dir" "$PROJECT" scratch-install
  run96
  expect_status "$status" 2 "another installation"
  expect_contains "$out" "describes the installation 'scratch-install'" "another installation: the name it read"
  expect_contains "$out" "runs on the 'fugaro' installation of $PROJECT only" "another installation: the guard says which"
  expect_contains "$out" "FACT installation: FAIL — not reached" "another installation: no claim was measured"
  expect_absent "$(cat "$dir/state/calls")" "curl " "another installation: a call before the guard"
  expect_absent "$(cat "$dir/state/calls")" "budget" "another installation: a read of its own state"
}

test_a_repository_with_one_job_too_few_stops() {
  setup_case nojob
  printf '[]\n' >"$dir/state/jobs.json"
  run96
  expect_status "$status" 2 "no job"
  expect_contains "$out" "has no job of its own" "no job: the message"
  expect_contains "$out" "no single shared project job" "no job: the fallback is named too"
  expect_contains "$out" "fugaro setup --repo" "no job: the command that makes one"
}

test_the_only_job_of_a_repository_is_read_whatever_its_label_says() {
  setup_case onlyjobvariant
  # The repository has ONE job of its own, and its workflow label names a named
  # account's (`web_belong`): it is still the only job a run of this repository
  # could land on, so the check reads it rather than ask which workflow a run
  # uses — there is nothing to choose between. What keeps the owner's own
  # account out of this check is the job's ACCOUNT, refused by name in
  # step_job, and not a label the reader would have to interpret.
  JOB_WORKFLOW=web_belong write_job "$dir"
  run96
  expect_status "$status" 0 "one job of the repository's own, its label a named account's"
  expect_contains "$out" "FACT job: PASS — " "one job with a named account's label: the row"
  expect_contains "$out" "$JOB, the job of the workflow web_belong" \
    "one job with a named account's label: the job it read"
  expect_absent "$out" "could not be named from the project's job list" \
    "one job with a named account's label: it is not read as a job that is not there"
  expect_absent "$out" "Re-run with --workflow" "one job with a named account's label: no question was asked"
}

test_a_repository_with_several_jobs_of_its_own_is_not_read_as_none() {
  setup_case twojobs
  # One job per workflow of the repository's fugaro.yaml. This check reads the
  # job a run lands on, and which workflow a run uses is a question the launch
  # itself refuses without --workflow (internal/cli/run.go's resolveWorkflow), so
  # with no flag the check is not told either and stops rather than read one of
  # them. Falling back to the shared project job is how two jobs used to be read
  # as none: the account, the environment and the mint were then judged against
  # the wrong job. The refusal ends with the one thing that lifts it — the flag,
  # and the labels to name with it — because a reader who cannot tell which
  # workflow a run uses has to be handed the fix rather than left to guess it.
  JOB_SECOND=yes write_job "$dir"
  run96
  expect_status "$status" 2 "two jobs of its own"
  expect_contains "$out" "has 2 jobs of its own" "two jobs of its own: the count"
  expect_contains "$out" "$JOB workflow=default" "two jobs of its own: the one it found is named with its workflow"
  expect_contains "$out" "$JOB-second workflow=second" "two jobs of its own: the other one too"
  expect_contains "$out" "Re-run with --workflow <one of: default, second>" \
    "two jobs of its own: the refusal ends with the flag and every workflow found"
  # And the refusal says what it could not do, not something false about the
  # jobs it just listed: both of these ARE the jobs of the repository's own
  # workflows, and the sentence used to say none of them was.
  expect_contains "$out" "cannot tell which one a run of it lands on" \
    "two jobs of its own: the refusal names the choice it cannot make"
  expect_absent "$out" "has NO job of its own" "two jobs of its own: it is not read as none"
  expect_absent "$out" "FACT job: PASS" "two jobs of its own: no job was read"
  expect_contains "$out" "FACT job: FAIL — not reached" "two jobs of its own: the row says it was never measured"
  expect_absent "$(cat "$dir/state/calls")" "curl " "two jobs of its own: a call before the stop"
}

test_a_repository_with_one_workflow_of_its_own_and_one_of_a_named_account() {
  setup_case namedaccount
  # Two workflows, one of them on a named OAuth account, and no flag. The named
  # account is readable in the job's label alone: a named account's job wears the
  # workflow joined to that account (gcp.WorkflowVariant, `default_belong`), and
  # a workflow of the repository's own never carries the '_' that joins them
  # (config.WorkflowNameRE is letters, digits and dashes). So exactly one of the
  # two is a workflow of the repository, the job that wears it is the job a run
  # lands on, and the check reads THAT job and says so in one line. On
  # 2026-11-24 it stopped instead, on a question with one answer, after the
  # owner had named the workflow by hand.
  JOB_SECOND=yes JOB_SECOND_SA="$SECOND_SA" JOB_SECOND_WORKFLOW=default_belong write_job "$dir"
  run96
  expect_status "$status" 0 "a repository with one named-account workflow"
  expect_block_keys "$out" "a repository with one named-account workflow"
  expect_contains "$out" "FACT job: PASS — " "a repository with one named-account workflow: the row"
  expect_contains "$out" "$JOB, the job of the workflow default" "a repository with one named-account workflow: the plain workflow's job is the one read"
  expect_contains "$out" "the only one of its workflows that is not a named account's" \
    "a repository with one named-account workflow: the row says why that job"
  expect_contains "$(cat "$dir/err")" "reading the job of the workflow default" \
    "a repository with one named-account workflow: the one line it says about the pick"
  expect_absent "$(cat "$dir/state/calls")" "run jobs describe $JOB-second" \
    "a repository with one named-account workflow: the named account's job was described"
  expect_absent "$out" "Re-run with --workflow" "a repository with one named-account workflow: the stop that asks"
}

test_the_workflow_flag_selects_that_workflows_job() {
  setup_case workflowflag
  # The same repository, with the workflow named: the job read is the one that
  # wears the label, and every row that reads the job — its account, its
  # environment, the mint — is a reading of THAT job. The second job runs as an
  # account of its own, so a check that described the right name but judged the
  # other job's document would show up here.
  JOB_SECOND=yes JOB_SECOND_SA="$SECOND_SA" write_job "$dir"
  RUN96_ARGS=(--workflow second)
  run96
  expect_status "$status" 0 "the flag names a workflow"
  expect_block_keys "$out" "the flag names a workflow"
  expect_contains "$out" "FACT job: PASS — " "the flag names a workflow: the row"
  expect_contains "$out" "$JOB-second" "the flag names a workflow: the job it read"
  expect_contains "$out" "the job of the workflow second (its fugaro_workflow label, the one you named)" \
    "the flag names a workflow: the row says which workflow's job it judged"
  expect_contains "$(cat "$dir/state/calls")" "run jobs describe $JOB-second" \
    "the flag names a workflow: the job it asked Cloud Run to describe"
  expect_absent "$(cat "$dir/state/calls")" "run jobs describe $JOB " \
    "the flag names a workflow: the other workflow's job was described too"
  expect_contains "$out" "it runs as $SECOND_SA" "the flag names a workflow: the job account is the selected job's own"
  expect_contains "$out" "FACT job-env: PASS — " "the flag names a workflow: the environment is read from that job"
  expect_contains "$out" "FACT mint: PASS — " "the flag names a workflow: the mint is read against that job"
  expect_contains "$(cat "$dir/err")" "the caller is $SECOND_SA" "the flag names a workflow: the caller is that job's account"
}

test_the_workflow_flag_is_what_selects_the_job() {
  setup_case workflowmutation
  # The flag is worth only as much as its being read, so this is the mutation:
  # a copy of the check that parses --workflow and then throws the value away.
  # The case above has to catch it, and the shape it is caught in is the one
  # that says why: with the flag ignored the repository has two jobs of its own
  # and the check stops, so the run that named a workflow neither passes nor
  # reads the second job.
  JOB_SECOND=yes JOB_SECOND_SA="$SECOND_SA" write_job "$dir"
  local copy=$dir/ignore96.sh
  sed 's|^      WORKFLOW_ARG=$2$|      : "$2"|' "$script" >"$copy"
  grep -q ': "\$2"' "$copy" || fail "the mutation: the copy does not ignore the flag (the sed found no place to put it)"
  status=0
  out=$(env TMPDIR="$dir/tmp" FAKE96_DIR="$dir/state" FUGARO_CONFIG="$dir/state/fugaro.yaml" \
    LIVE_CHECK_LIB="$LIVE_CHECK_LIB" PATH="$dir/bin:$PATH" bash "$copy" --workflow second "$SANDBOX_REPO" 2>"$dir/err") || status=$?
  printf '%s' "$out" >"$dir/out"
  expect_status "$status" 2 "the mutation"
  expect_absent "$out" "FACT job: PASS" \
    "the mutation: a check that ignored --workflow was NOT caught, so the case above asserts nothing about the flag"
  expect_contains "$out" "has 2 jobs of its own" "the mutation: the shape the ignoring is caught in"
  expect_absent "$(cat "$dir/state/calls")" "run jobs describe" "the mutation: a job was described after all"
  expect_absent "$(cat "$dir/state/calls")" "curl " "the mutation: a call before the stop"
}

test_an_unknown_workflow_is_refused_with_the_workflows_found() {
  setup_case unknownworkflow
  JOB_SECOND=yes write_job "$dir"
  RUN96_ARGS=(--workflow nope)
  run96
  expect_status "$status" 2 "an unknown workflow"
  expect_contains "$out" "--workflow nope does not name a workflow of $SANDBOX_REPO" \
    "an unknown workflow: the refusal"
  expect_contains "$out" "nope is not a workflow of this repository" "an unknown workflow: what it read"
  expect_contains "$out" "fugaro_workflow label(s) default, second" \
    "an unknown workflow: the workflows it did find, which is the fix"
  expect_absent "$out" "FACT job: PASS" "an unknown workflow: no job was read"
  expect_absent "$(cat "$dir/state/calls")" "run jobs describe" "an unknown workflow: no job was described"
  expect_absent "$(cat "$dir/state/calls")" "curl " "an unknown workflow: a call before the refusal"

  # And the same on a repository whose fugaro.yaml has ONE workflow: naming a
  # workflow it does not have is the same refusal there, and the one job it has
  # is not silently read as the one that was named.
  setup_case unknownworkflowone
  RUN96_ARGS=(--workflow nope)
  run96
  expect_status "$status" 2 "an unknown workflow on a one-workflow repository"
  expect_contains "$out" "fugaro_workflow label(s) default" \
    "an unknown workflow on a one-workflow repository: the label it did find"
  expect_absent "$out" "FACT job: PASS" "an unknown workflow on a one-workflow repository: no job was read"
}

test_a_workflow_of_the_belong_account_is_refused() {
  setup_case belongworkflow
  # A named OAuth account's job label is its workflow joined to the account
  # (gcp.WorkflowVariant), so `default_belong` is the workflow `default` on the
  # owner's own account: this check is a sandbox one, it mints a real GitHub
  # installation token as the job's account, and the register says never belong.
  # The refusal is by NAME and it comes before any read at all.
  RUN96_ARGS=(--workflow default_belong)
  run96
  expect_status "$status" 2 "a belong workflow"
  expect_contains "$out" "aborted: FAIL" "a belong workflow: the abort is recorded"
  expect_contains "$out" "names the owner's own 'belong' account" "a belong workflow: the guard says why"
  expect_contains "$out" "never runs a belong workflow" "a belong workflow: the rule"
  expect_absent "$(cat "$dir/state/calls")" "gcloud" "a belong workflow: a cloud call before the guard"
  expect_absent "$(cat "$dir/state/calls")" "fugaro" "a belong workflow: a fugaro call before the guard"
}

test_a_job_whose_own_account_is_belong_is_refused() {
  setup_case belongjob
  # The half of the same rule that needs the job read: the job's OWN account is
  # a belong one, whatever its workflow label says. Everything below the job row
  # impersonates that account and reads the mint as it, so the run stops there —
  # and before the first curl, not after a mint that already went out as it.
  JOB_SA="$BELONG_SA" write_job "$dir"
  run96
  expect_status "$status" 2 "a belong job account"
  expect_contains "$out" "aborted: FAIL" "a belong job account: the abort is recorded"
  expect_contains "$out" "runs as $BELONG_SA, an account of the owner's own 'belong' installation" \
    "a belong job account: the refusal names the account and why"
  expect_contains "$out" "FACT job: FAIL — not reached" "a belong job account: the job row was never measured"
  expect_absent "$out" "FACT job: PASS" "a belong job account: no PASS for the job it refused"
  expect_absent "$(cat "$dir/state/calls")" "curl " "a belong job account: a call before the refusal"
}

# A shared project job is judged by the same switch a repository's own job is
# (B5.2): credentialsServiceLaunchEnv decides its address from the repository the
# run is for, exactly as it decides its own job's, so a switched-on repository's
# shared job carrying the URL IS the wiring and its row passes. What it cannot do
# is go on: every claim below the row calls the service as the job's own account,
# and the service admits a shared caller only from its own
# FUGARO_SHARED_JOB_ACCOUNTS table — and the service this fixture deploys
# carries none, so it refuses the class whole. The run ends there, exit 2, which
# is this check's "it could not tell", and no call to the service was made.
test_the_shared_project_job_with_the_wiring_in_place_stops_the_service_side() {
  setup_case profilejob
  JOB_PROFILE=yes write_job "$dir"
  run96
  expect_status "$status" 2 "shared project job, class not deployed"
  expect_contains "$out" "FACT job-env: PASS — " "shared project job: the wiring is judged and passes"
  expect_contains "$out" "SHARED PROJECT job" "shared project job: the row says what the job is"
  expect_contains "$out" "does not carry FUGARO_SHARED_JOB_ACCOUNTS" "shared project job: the class's table is what stops it"
  expect_contains "$out" "refuses this class whole" "shared project job: why nothing below can be read"
  expect_contains "$out" "unverified_job_identity" "shared project job: the refusal the rows below would report"
  expect_contains "$out" "FACT mint: FAIL — not reached" "shared project job: the mint row was never measured"
  expect_absent "$(cat "$dir/state/calls")" "curl " "shared project job: no call to the service at all"
}

# The other half of the same rule: a shared project job of a repository whose
# root the config in force does not record as switched on is not handed the
# address either, and that is the expected state rather than a finding.
test_a_shared_project_job_of_an_unswitched_repository_is_not_told_either() {
  setup_case profilejoboff
  READY=no write_config "$dir"
  JOB_PROFILE=yes JOB_URL=no write_job "$dir"
  run96
  expect_status "$status" 2 "shared project job, repository off"
  expect_contains "$out" "FACT job-env: PASS — " "shared project job off: the row"
  expect_contains "$out" "does not carry FUGARO_CREDENTIALS_SERVICE_URL" "shared project job off: what it found"
  expect_absent "$(cat "$dir/state/calls")" "curl " "shared project job off: no call to the service"
}

# And the FAIL direction for the same job: the config records the repository's
# root as on and the shared project job carries no address, so the job and the
# record it is launched from have moved apart. The FAIL is recorded before the
# class's own stop, so the row prints the finding and the reason the run ended.
test_a_shared_project_job_without_the_url_while_the_config_records_one_is_a_fail() {
  setup_case profilejobnourl
  JOB_PROFILE=yes JOB_URL=no write_job "$dir"
  run96
  expect_status "$status" 2 "shared project job, URL missing"
  expect_contains "$out" "FACT job-env: FAIL — " "shared project job without the URL: the row"
  expect_contains "$out" "carries no FUGARO_CREDENTIALS_SERVICE_URL" "shared project job without the URL: what it found"
  expect_contains "$out" "a runner with no service to ask" "shared project job without the URL: what that state is"
}

# The day the class is deployed: the service's own container carries the class's
# table, so a shared project job is a job the check can read end to end, and the
# stop does not fire.
test_a_shared_project_job_on_a_service_that_carries_the_class_is_measured() {
  setup_case profilejobclass
  SVC_SHARED=yes write_service "$dir"
  JOB_PROFILE=yes write_job "$dir"
  run96
  expect_status "$status" 0 "shared project job, class deployed"
  expect_contains "$out" "FACT job-env: PASS — " "shared project job, class deployed: the wiring"
  expect_contains "$out" "which is the job a repository with no job of its own runs on" "shared project job, class deployed: the row says what the job is"
  expect_contains "$out" "FACT service: PASS — " "shared project job, class deployed: the class's table is read off the service"
  expect_contains "$out" "FUGARO_SHARED_JOB_ACCOUNTS reads present" "shared project job, class deployed: and it is present"
  expect_contains "$(cat "$dir/state/calls")" "curl " "shared project job, class deployed: the service-side claims were measured"
  expect_contains "$out" "FACT mint: PASS — " "shared project job, class deployed: the mint is measured"
}

test_a_job_that_has_no_service_url_while_the_config_records_one_is_a_fail() {
  setup_case urlmissing
  JOB_URL=no write_job "$dir"
  run96
  expect_status "$status" 1 "the URL is missing"
  expect_contains "$out" "FACT job-env: FAIL — " "the URL is missing: the row"
  expect_contains "$out" "carries no FUGARO_CREDENTIALS_SERVICE_URL" "the URL is missing: what it found"
  expect_contains "$out" "Run 'fugaro update' in a checkout of" "the URL is missing: the operator's next step"
  expect_contains "$out" "FACT mint: PASS — " "the URL is missing: the mint is still measured"
}

# `credentials_service_ready` is a *bool (localcfg.Repo), so what the config
# records is a boolean and not the one spelling this suite's fixture happens to
# write. `True` is as true as `true` (yaml.v3 resolves it), and a reader that
# knew only the lower-case word read it as `no` — the fail-safe direction of the
# wrong half, which passes exactly the job the row above exists to fail.
test_the_switch_written_True_is_the_switch_on() {
  setup_case switchtrue
  JOB_URL=no write_job "$dir"
  # perl and not sed: BSD sed's -i takes the next word as a backup suffix, so a
  # bare `sed -i` ends the whole suite on a Mac rather than this test.
  perl -pi -e 's/^        credentials_service_ready: true$/        credentials_service_ready: True/' "$dir/state/fugaro.yaml"
  if ! grep -q 'credentials_service_ready: True' "$dir/state/fugaro.yaml"; then
    fail "the switch written True: the fixture is not the one this case is about (the rewrite found no lower-case true to rewrite)"
  fi
  run96
  expect_status "$status" 1 "the switch written True"
  expect_contains "$out" "FACT job-env: FAIL — " "the switch written True: the row"
  expect_contains "$out" "carries no FUGARO_CREDENTIALS_SERVICE_URL" "the switch written True: what it found"
}

# A switch that is no boolean at all is neither on nor off, and reading it as
# off is what would pass a job whose root is switched on: the read stops.
test_a_switch_that_is_not_a_boolean_stops_the_read() {
  setup_case switchnotbool
  JOB_URL=no write_job "$dir"
  perl -pi -e 's/^        credentials_service_ready: true$/        credentials_service_ready: maybe/' "$dir/state/fugaro.yaml"
  run96
  expect_status "$status" 2 "a switch that is not a boolean"
  expect_contains "$out" "is not a boolean" "a switch that is not a boolean: the reader says why"
  expect_contains "$out" "FACT job-env: FAIL — not reached" "a switch that is not a boolean: the row is not reached"
  expect_absent "$out" "FACT job-env: PASS" "a switch that is not a boolean: no PASS for a switch it could not read"
}

# An entry written on one line (yaml's flow style) carries the switch inside the
# entry rather than on a line under it, so the reader finds no record at all and
# `repo_ready` reads `unset` for a repository the config does record — the same
# false PASS the four-space fix closed for the indentation. fugaro's own writer
# never emits that shape (yaml.Marshal writes one key per line), so the document
# is refused rather than read.
test_a_repos_entry_written_on_one_line_stops_the_read() {
  setup_case flowstyle
  JOB_URL=no write_job "$dir"
  perl -ni -e 'print unless $drop; $drop = 1 if /^repos:/' "$dir/state/fugaro.yaml"
  printf 'repos:\n    %s: {provider: github, workflows: [default], credentials_service_ready: true}\n    %s: {provider: github, workflows: [default]}\n' \
    "$SANDBOX_REPO" "$OTHER_REPO" >>"$dir/state/fugaro.yaml"
  if ! grep -q "{provider: github" "$dir/state/fugaro.yaml"; then
    fail "an entry on one line: the fixture is not the one this case is about (the rewrite found no repos block to replace)"
  fi
  run96
  expect_status "$status" 2 "an entry on one line"
  expect_contains "$out" "on one line" "an entry on one line: the reader says why"
  expect_contains "$out" "FACT job-env: FAIL — not reached" "an entry on one line: the row is not reached"
  expect_absent "$out" "FACT job-env: PASS" "an entry on one line: no PASS for a switch it could not read"
}

# And the other half of the switch: the variable is what opens the github
# provider keyless (internal/gitprov/providers/providers.go), so a repository job
# that carries it while the config in force records the repository as NOT
# switched on is the job and the record having moved apart. The row used to PASS
# that state while saying, in the same sentence, that the job "mints in-job
# exactly as before" — which is false of a job that carries the variable, and
# the spec says the variable is absent on every job of a repository whose root
# has not been re-applied with the switch on.
test_a_url_on_a_job_the_config_records_as_off_is_a_fail() {
  setup_case offwithurl
  READY=no write_config "$dir"
  if grep -q 'credentials_service_ready' "$dir/state/fugaro.yaml"; then
    fail "the config records the repository as off: the fixture still carries the switch"
  fi
  run96
  expect_status "$status" 1 "the config records the repository as off"
  expect_contains "$out" "FACT job-env: FAIL — " "the config records the repository as off: the row"
  expect_contains "$out" "have moved apart" "the config records the repository as off: what it found"
  expect_contains "$out" "re-apply the root ('fugaro update' in a checkout of" "the config records the repository as off: the operator's next step"
}

# The same, one step further: a config that names no credentials service at all.
test_a_url_on_a_job_while_the_config_records_no_service_is_a_fail() {
  setup_case noservice
  write_config "$dir" ""
  run96
  expect_status "$status" 1 "the config records no service"
  expect_contains "$out" "FACT job-env: FAIL — " "the config records no service: the row"
  expect_contains "$out" "credentials_service.url is absent" "the config records no service: what it found"
}

# The benign half of the same pair, so the two FAILs above cannot be satisfied
# by failing every not-switched-on repository: a job of a repository the config
# records as off, with no address on it, is the expected state.
test_a_job_of_a_repository_the_config_records_as_off_is_a_pass() {
  setup_case offnourl
  READY=no write_config "$dir"
  JOB_URL=no write_job "$dir"
  run96
  expect_status "$status" 0 "a job of an unswitched repository with no URL"
  expect_contains "$out" "FACT job-env: PASS — " "a job of an unswitched repository with no URL: the row"
  expect_contains "$out" "does not carry FUGARO_CREDENTIALS_SERVICE_URL" "a job of an unswitched repository with no URL: what it found"
  expect_contains "$out" "mints in-job exactly as before" "a job of an unswitched repository with no URL: what that state is"
}

test_the_drop_landed_is_a_pass() {
  setup_case landed
  printf 'var ServiceHeldSecretNames = []string{"github-app-key"}\n' >"$dir/state/providers.go"
  JOB_APP_KEY=no write_job "$dir"
  write_secrets "$dir" operator
  RUN96_ENV=(CHECK96_PROVIDERS="$dir/state/providers.go")
  run96
  expect_status "$status" 0 "the drop landed"
  expect_contains "$out" "FACT app-key: PASS — " "the drop landed: the row"
  expect_contains "$out" "C2.3's drop LANDED" "the drop landed: what it found"
}

test_the_drop_without_the_code_is_a_fail() {
  setup_case nocode
  # Neither side names the App key: the deployed job holds none of it and the
  # code that decides the drop does not carry it either.
  printf 'var ServiceHeldSecretNames = []string{}\n' >"$dir/state/providers.go"
  JOB_APP_KEY=no write_job "$dir"
  # The job's account is not a member of the App key's container either: with
  # neither the mount nor the accessor, nothing about the job holds it.
  write_secrets "$dir" operator
  RUN96_ENV=(CHECK96_PROVIDERS="$dir/state/providers.go")
  run96
  expect_status "$status" 1 "the drop without the code"
  expect_contains "$out" "FACT app-key: FAIL — " "the drop without the code: the row"
  expect_contains "$out" "the two have moved apart" "the drop without the code: the pair it names"
}

test_another_repositorys_app_key_container_is_not_this_ones() {
  setup_case twokeys
  printf 'var ServiceHeldSecretNames = []string{"github-app-key"}\n' >"$dir/state/providers.go"
  JOB_APP_KEY=no write_job "$dir"
  write_secrets "$dir" operator
  # Each repository has its own App key container, labelled with its slug: the
  # second repository's must not make the sandbox's one read as two.
  cat >"$dir/state/secrets.json" <<JSON
[{"name": "$APPKEY", "labels": {"fugaro": "managed", "fugaro_repo": "$SANDBOX_SLUG", "fugaro_secret": "$APPKEY"}},
 {"name": "${APPKEY}-other", "labels": {"fugaro": "managed", "fugaro_repo": "$OTHER_SLUG", "fugaro_secret": "$APPKEY"}},
 {"name": "$BUNDLE", "labels": {"fugaro": "managed", "fugaro_project": "$FUGARO_PROJECT"}}]
JSON
  RUN96_ENV=(CHECK96_PROVIDERS="$dir/state/providers.go")
  run96
  expect_absent "$out" "not the shape this check reads" "two repositories' App key containers: no stop"
  expect_contains "$out" "FACT app-key: PASS — " "two repositories' App key containers: the row reads the sandbox's own"
}

test_the_installations_other_project_labelled_containers_are_not_the_bundle() {
  setup_case projectlabels
  # The bundle's labels are two ownership marks rather than its identity: the
  # orchestrator's pairing container (orchestrator.tf) and the voice hop's
  # provider-key container (secrets.tf) wear exactly the same pair and
  # deliberately no fugaro_secret, so a reader selecting "fugaro_project and no
  # fugaro_secret" finds three containers on a live installation and stops
  # before it measures anything. The bundle is the one container of the name the
  # service derives from its own FUGARO_PROJECT (gcp.CredsBundleSecretID), and
  # neither of these two is it.
  cat >"$dir/state/secrets.json" <<JSON
[{"name": "$APPKEY", "labels": {"fugaro": "managed", "fugaro_project": "$FUGARO_PROJECT", "fugaro_secret": "$APPKEY"}},
 {"name": "$BUNDLE", "labels": {"fugaro": "managed", "fugaro_project": "$FUGARO_PROJECT"}},
 {"name": "fugaro-orch-pairing", "labels": {"fugaro": "managed", "fugaro_project": "$FUGARO_PROJECT"}},
 {"name": "fugaro-voice-provider-keys", "labels": {"fugaro": "managed", "fugaro_project": "$FUGARO_PROJECT"}}]
JSON
  run96
  expect_status "$status" 0 "the installation's other project-labelled containers"
  expect_absent "$out" "not the shape this check reads" "the installation's other project-labelled containers: no stop"
  expect_contains "$out" "FACT bundle: PASS — " "the installation's other project-labelled containers: Q6's row is measured"
  expect_contains "$out" "the bundle's container is $BUNDLE" "the installation's other project-labelled containers: the container it read"
}

test_two_containers_named_like_a_bundle_are_refused() {
  setup_case twobundles
  # Two containers of the bundle's own name shape: a re-derivation leaves the
  # one the service no longer reads behind, and prevent_destroy keeps it. The
  # check refuses rather than reading the policy of one of them, and names what
  # it found, which is the whole fix when a listing holds two.
  cat >"$dir/state/secrets.json" <<JSON
[{"name": "$APPKEY", "labels": {"fugaro": "managed", "fugaro_project": "$FUGARO_PROJECT", "fugaro_secret": "$APPKEY"}},
 {"name": "$BUNDLE", "labels": {"fugaro": "managed", "fugaro_project": "$FUGARO_PROJECT"}},
 {"name": "fugaro-project-$FUGARO_PROJECT-creds-bundle-0123456789abcdef", "labels": {"fugaro": "managed", "fugaro_project": "$FUGARO_PROJECT"}}]
JSON
  run96
  expect_status "$status" 2 "two containers named like a bundle"
  expect_contains "$out" "exactly one container of the installation's bundle name" "two containers named like a bundle: the refusal"
  expect_contains "$out" "found 2" "two containers named like a bundle: the count it read"
  expect_contains "$out" "fugaro-project-$FUGARO_PROJECT-creds-bundle-0123456789abcdef" "two containers named like a bundle: the container the service does not read"
}

test_the_switch_hook_may_only_name_the_file_it_reads() {
  setup_case hook
  RUN96_ENV=(CHECK96_PROVIDERS="$dir/state/elsewhere.go")
  run96
  expect_status "$status" 2 "the hook"
  expect_contains "$out" "may only name the file that declares the switch" "the hook: the refusal"
}

test_a_bundle_with_the_job_as_a_second_member_is_a_fail() {
  setup_case bundleleak
  printf '{"bindings": [{"role": "roles/secretmanager.secretAccessor", "members": ["serviceAccount:%s", "serviceAccount:%s"]}]}\n' \
    "$SVCSA" "$JOBSA" >"$dir/state/policy-bundle.json"
  run96
  expect_status "$status" 1 "the bundle's second member"
  expect_contains "$out" "FACT bundle: FAIL — " "the bundle's second member: the row"
  expect_contains "$out" "a job account with an accessor on the bundle" "the bundle's second member: why it is a finding"
}

test_a_mint_whose_answer_names_another_repository_is_a_fail() {
  setup_case otherrepo
  # The service mints for a repository this run is not of. Its answer names the
  # canonical spelling of the OTHER repository — "github/<owner>/<name>", which
  # is what the real service answers — so this is also the case that says the
  # row compares the two spellings of one repository rather than the strings.
  write_answers "$dir" "$OTHER_REPO"
  run96
  expect_status "$status" 1 "another repository"
  expect_contains "$out" "FACT mint: FAIL — " "another repository: the row"
  expect_contains "$out" "a token for github/$OTHER_REPO" "another repository: the repository the answer named"
  expect_contains "$out" "while the run identity is a run of $SANDBOX_REPO" "another repository: the run it was for"
}

test_a_mint_whose_answer_is_a_longer_name_ending_in_the_run_repository_is_a_fail() {
  setup_case doubled
  # The answer names a repository whose owner happens to be the run's owner
  # followed by the run's own "<owner>/<name>": "github/acme/acme/sandbox" is a
  # repository called "acme/sandbox" that belongs to an owner called "acme", and
  # it is not the run's repository. A row that matched the answer against $REPO
  # by its tail with a glob would take it; the row strips exactly one segment —
  # the provider's — and compares the rest, so it does not.
  python3 - "$dir/state/mint.json" "$SANDBOX_REPO" <<'PY'
import json, sys
p, repo = sys.argv[1], sys.argv[2]
d = json.load(open(p))
d["repository"] = "github/%s/%s" % (repo.split("/", 1)[0], repo)
json.dump(d, open(p, "w"))
PY
  run96
  expect_status "$status" 1 "an answer that only ends in the run's repository"
  expect_contains "$out" "FACT mint: FAIL — " "an answer that only ends in the run's repository: the row"
  expect_contains "$out" "a token for github/acme/acme/sandbox" "an answer that only ends in the run's repository: the repository the answer named"
}

test_a_mint_whose_expiry_is_outside_the_hour_is_a_fail() {
  setup_case badexpiry
  python3 - "$dir/state/mint.json" "$SANDBOX_REPO" <<'PY'
import datetime, json, sys
p, repo = sys.argv[1], sys.argv[2]
d = json.load(open(p))
d["repository"] = "github/" + repo
d["expires_at"] = (datetime.datetime.now(datetime.timezone.utc)
                   + datetime.timedelta(hours=3)).strftime("%Y-%m-%dT%H:%M:%SZ")
json.dump(d, open(p, "w"))
PY
  run96
  expect_status "$status" 1 "an expiry outside the hour"
  expect_contains "$out" "FACT mint: FAIL — " "an expiry outside the hour: the row"
  expect_contains "$out" "inside the hour: no" "an expiry outside the hour: what it read"
}

test_a_bundle_whose_one_member_is_not_the_service_account_is_a_fail() {
  setup_case bundlemember
  # One binding, one member, no condition, and the member is not the service's
  # own account: the count is Q6's and the account is not, which is the half a
  # row that reads only the count would report as held.
  printf '{"bindings": [{"role": "roles/secretmanager.secretAccessor", "members": ["serviceAccount:someone-else@%s.iam.gserviceaccount.com"]}]}\n' \
    "$PROJECT" >"$dir/state/policy-bundle.json"
  run96
  expect_status "$status" 1 "the bundle's one member"
  expect_contains "$out" "FACT bundle: FAIL — " "the bundle's one member: the row"
  expect_contains "$out" "the service's own account among them: no" "the bundle's one member: what it read"
}

test_a_service_reachable_without_iam_is_a_fail() {
  setup_case noiam
  # The call with no identity reached the container: the service's own header
  # parse refused it (a call with no Authorization header at all fails
  # RequestFromHTTP, which server.go answers through refuse with
  # unverified_run_identity) — a 403 with no audit line, the same status and the
  # same unmoved count the front end's own refusal leaves. The body is what tells
  # them apart, and a front-end row that read only the status would call this the
  # outer fence holding.
  RUN96_ENV=(FAKE96_NOIDENT_BODY='{"error": "unverified_run_identity", "message": "credsvc: the call carries no Authorization header"}')
  run96
  expect_status "$status" 1 "a service without IAM"
  expect_contains "$out" "FACT front-end: FAIL — " "a service without IAM: the row"
  expect_contains "$out" "BY THE SERVICE" "a service without IAM: who answered the call"
}

test_a_log_that_cannot_be_counted_is_not_a_passing_front_end_row() {
  setup_case uncountable
  # `gcloud logging read` exits 0 with something this check cannot parse. The
  # front-end row takes a count of the service's log before its call and one
  # after, and PASSes when the two are equal — and two counts that were never
  # read are both the empty string, which is equal to itself. That shape printed
  # `front-end: PASS` asserting "an unauthenticated request never reaches the
  # container" from a log the check had not read, which is the one thing this row
  # must never do: the fence it reads is the whole reason the account table is a
  # second gate rather than the only one. The read has to stop the run instead.
  RUN96_ENV=(FAKE96_COUNT_NOT_JSON='WARNING: a gcloud notice on stdout, and not a document')
  run96
  expect_status "$status" 2 "a log that cannot be counted"
  expect_absent "$out" "FACT front-end: PASS" "a log that cannot be counted: the row that would assert the fence from a log never read"
  expect_contains "$out" "FACT front-end: FAIL — not reached" "a log that cannot be counted: the row records that it was never measured"
  expect_contains "$out" "the service's own log could not be read" "a log that cannot be counted: what stopped the run"
}

test_a_scratch_directory_that_cannot_be_removed_is_a_fail() {
  setup_case restore
  # The fake `rm` refuses the scratch directory itself, so the check's own
  # cleanup cannot remove it. The row has to say so AND the run has to exit 1: a
  # block that printed `restore: FAIL` beside `END (exit 0)` would read as a
  # pass, and the exit code is what a wrapper around this check reads.
  refuse_scratch_removal "$dir"
  run96
  expect_status "$status" 1 "a scratch directory that stayed"
  expect_contains "$out" "FACT restore: FAIL — " "a scratch directory that stayed: the row"
  expect_contains "$out" "the scratch directory is STILL THERE" "a scratch directory that stayed: what it says"
  expect_contains "$out" "CHECK 96 RESULT END (exit 1)" "a scratch directory that stayed: the block's own end line says the run failed"
  scratch=$(scratch_of "$dir")
  [ -z "$scratch" ] || rm -rf "$scratch"
  return 0
}

test_the_token_creator_binding_is_made_and_removed_by_the_run() {
  setup_case grantmade
  RUN96_ENV=(FAKE96_REQUIRE_GRANT=yes)
  run96
  expect_status "$status" 0 "own grant"
  expect_contains "$(cat "$dir/state/calls")" "add-iam-policy-binding $JOBSA" "own grant: bound on the job account"
  expect_contains "$(cat "$dir/state/calls")" "add-iam-policy-binding $SIGNER" "own grant: bound on the signer"
  expect_contains "$(cat "$dir/state/calls")" "remove-iam-policy-binding $JOBSA" "own grant: removed from the job account"
  expect_contains "$(cat "$dir/state/calls")" "remove-iam-policy-binding $SIGNER" "own grant: removed from the signer"
  expect_contains "$out" "FACT restore: PASS — " "own grant: the restore row passes"
  if [ -s "$dir/state/bound" ]; then fail "own grant: a binding is still on the accounts"; fi
}

test_a_binding_the_operator_already_held_is_left_alone() {
  setup_case grantheld
  RUN96_ENV=(FAKE96_REQUIRE_GRANT=yes FAKE96_ALREADY_HELD=yes)
  run96
  expect_absent "$(cat "$dir/state/calls")" "add-iam-policy-binding" "held grant: nothing added"
  expect_absent "$(cat "$dir/state/calls")" "remove-iam-policy-binding" "held grant: nothing removed"
}

test_a_refused_grant_stops_and_removes_nothing_it_did_not_add() {
  setup_case grantrefused
  RUN96_ENV=(FAKE96_GRANT_REFUSED=yes)
  run96
  expect_status "$status" 2 "refused grant"
  expect_contains "$out" "was refused, so this check cannot speak as it" "refused grant: the reason"
  expect_absent "$(cat "$dir/state/calls")" "FAKEJWT" "refused grant: no identity was minted"
}

test_a_binding_that_cannot_be_removed_fails_the_restore_row_with_its_command() {
  setup_case revokefail
  RUN96_ENV=(FAKE96_REQUIRE_GRANT=yes FAKE96_REVOKE_FAIL=yes)
  run96
  expect_contains "$out" "FACT restore: FAIL — " "revoke failed: the restore row fails"
  expect_contains "$out" "is STILL ON " "revoke failed: and says where"
  expect_contains "$out" "remove-iam-policy-binding <account>" "revoke failed: and carries the command"
}

test_a_mint_that_answers_other_than_200_is_a_fail() {
  setup_case mintrefused
  # The bundle has no document yet, or the service cannot read it: a refusal with
  # a cause, and no token anywhere in it.
  run96_env=(FAKE96_MINT_CODE=503)
  run96_env+=(FAKE96_MINT_BODY='{"error": "credentials_unavailable", "message": "the bundle has no github-app-key"}')
  RUN96_ENV=("${run96_env[@]}")
  run96
  expect_status "$status" 1 "the mint refused"
  expect_contains "$out" "FACT mint: FAIL — " "the mint refused: the row"
  expect_contains "$out" "credentials_unavailable" "the mint refused: the service's own cause"
  expect_contains "$out" "fugaro creds set github-app-key" "the mint refused: the operator's next step"
  # The rows after it are about identities and accounts and need no token, so
  # they still ran: one cause is not five rows of "not reached".
  expect_contains "$out" "FACT pairing: PASS — " "the mint refused: the pairing is still measured"
  expect_contains "$out" "FACT reach: INFO — not measured" "the mint refused: the reach says why it could not be read"
  expect_contains "$out" "FACT survivors: PASS — " "the mint refused: the users it did create are deleted all the same"
}

test_a_mint_that_answers_200_with_no_token_stops() {
  setup_case mintnotoken
  RUN96_ENV=(FAKE96_MINT_BODY='{"repository": "acme/sandbox"}')
  run96
  expect_status "$status" 2 "200 without a token"
  expect_contains "$out" "answered 200 with no token in it" "200 without a token: why it stopped"
}

test_a_pairing_that_is_answered_is_the_finding() {
  setup_case pairinganswered
  # The service answers the pairing call with a token — the sandbox job's account
  # minted for another repository, which is the one thing this case exists to
  # catch. The fake refuses a run identity of $FAKE96_OTHER_SLUG, so pointing
  # that at a repository no run identity here belongs to is what makes the
  # fake answer like a service that does not check the pair.
  RUN96_ENV=(FAKE96_OTHER_SLUG=acme-never)
  run96
  expect_status "$status" 1 "the pairing answered"
  expect_contains "$out" "FACT pairing: FAIL — " "the pairing answered: the row"
  expect_contains "$out" "A 200 is the finding this case exists to prevent" "the pairing answered: why it is a finding"
}

test_a_refusal_with_no_audit_line_is_the_finding() {
  setup_case noauditline
  printf '[]\n' >"$dir/state/audit-refusal.tmpl"
  run96
  expect_status "$status" 1 "the unrecorded refusal"
  expect_contains "$out" "FACT pairing: FAIL — " "the unrecorded refusal: the audit row"
  expect_contains "$out" "a 0 here would be the finding" "the unrecorded refusal: why it is a finding"
}

test_a_log_whose_status_is_a_number_does_not_stop_the_reader() {
  setup_case numericstatus
  # The service's log carries a NUMBER where this check reads a status, and the
  # reader that joined it with the audit line's own status died on it: a
  # `",".join` over a string and an integer is a TypeError, not a value, and the
  # run of 2026-11-24 stopped there — in the pairing row's second half, after the
  # first half had already recorded its PASS, so the block said the pairing was
  # fine and the check reached neither the outsider nor the survivors. The row
  # still FAILs here, because a status that is not the refusal's own IS a finding;
  # what must not happen is the check dying without a verdict about the line.
  printf '[{"jsonPayload": {"run": "@RUN@", "repository": "%s", "job": "%s", "caller": "%s", "credential": "%s", "purpose": "mint", "tier": "", "status": 403, "slip": "", "owner": ""}}]\n' \
    "$OTHER_SLUG" "$JOB" "$JOBSA" "$APPKEY" >"$dir/state/audit-refusal.tmpl"
  run96
  expect_status "$status" 1 "a numeric status in the log"
  expect_absent "$out" "the service's audit lines for the second run could not be read" \
    "a numeric status in the log: the reader survived it instead of stopping the run"
  expect_contains "$out" "FACT pairing: FAIL — " "a numeric status in the log: the row that read it"
  expect_contains "$out" "status 403" "a numeric status in the log: the status is read as the text it is"
  expect_block_keys "$out" "a numeric status in the log: the block is whole"
}

test_the_diagnosis_beside_a_refusal_is_not_an_audited_act() {
  setup_case diagnosisline
  # A refused call's read carries two lines and one of them is not an audited
  # act, so the pairing row has to read the audit line and not the pair: counted
  # as two, a refusal that IS recorded reads as a service that wrote two acts.
  # With only the diagnosis line in the read — the shape a reader that took what
  # it was handed would count as one line — the row is the FAIL it exists for,
  # "a refusal this service made and left unrecorded", and never a crash.
  python3 - "$dir/state/audit-refusal.tmpl" <<'PY'
import json, sys
lines = json.load(open(sys.argv[1], encoding="utf-8"))
json.dump([lines[1]], open(sys.argv[1], "w", encoding="utf-8"))
PY
  run96
  expect_status "$status" 1 "a refusal whose audit line is missing"
  expect_absent "$out" "the service's audit lines for the second run could not be read" \
    "a refusal whose audit line is missing: the diagnosis line did not stop the reader"
  expect_contains "$out" "FACT pairing: FAIL — " "a refusal whose audit line is missing: the row"
  # The COUNT is the assertion, and it is the one thing that tells the two
  # readers apart: a reader that counted every line the run id appears on reads
  # this document as 1 — the diagnosis line, which is not an audited act — and
  # the sentence below would then be about the wrong refusal.
  expect_contains "$out" "the pairing refusal's audit line is not the route's: 0 line(s)" \
    "a refusal whose audit line is missing: the row counts the diagnosis line as no act at all"
  expect_contains "$out" "a 0 here would be the finding" "a refusal whose audit line is missing: why it is a finding"
}

test_the_warn_line_beside_a_mint_is_not_an_audited_act() {
  setup_case mintwarnline
  # internal/credsvc's github.go writes a warn line when GitHub itself refuses
  # the mint, carrying the purpose, the credential, the repository, the run and
  # -- when GitHub answered -- the status as a NUMBER, and no caller. It is not
  # an audited act, and a read told apart by any single field counts it as one:
  # the row then names a second act for a run in which one at most happened.
  python3 - "$dir/state/audit-refusal.tmpl" <<'PY2'
import json, sys
lines = json.load(open(sys.argv[1], encoding="utf-8"))
audit = lines[0]["jsonPayload"]
warn = {"jsonPayload": {"run": audit["run"], "repository": audit["repository"],
                        "purpose": "mint", "credential": "github-app-key",
                        "status": 401}}
json.dump([lines[0], warn, lines[1]], open(sys.argv[1], "w", encoding="utf-8"))
PY2
  run96
  expect_status "$status" 0 "a warn line beside the mint's audit line"
  # The block prints ONE row per key, and the two halves of the pairing claim
  # write two: the second half is in the block only when it FAILED, so what this
  # case reads is the absence of its finding. Counted, the warn line makes the
  # read two lines where the row needs one, and the row is then the FAIL that
  # names an act which never happened.
  expect_absent "$out" "is not the route's" \
    "a warn line beside the mint's audit line: the row counts the audited act and not the warn line"
  expect_absent "$out" "2 line(s)" "a warn line beside the mint's audit line: no second act is named"
}

test_a_mint_that_answered_and_left_no_line_is_a_fail() {
  setup_case noauditmint
  printf '[]\n' >"$dir/state/audit-ok.tmpl"
  run96
  expect_status "$status" 1 "the unrecorded mint"
  expect_contains "$out" "FACT audit: FAIL — " "the unrecorded mint: the row"
}

test_a_log_that_has_not_caught_up_is_read_again() {
  setup_case loglag
  # Cloud Logging is eventually consistent: a line the service wrote a moment ago
  # is often not readable at once, and a read taken too early answers an empty
  # document. The `audit` and `pairing` rows read a 0 as "the service answered
  # this call and left it unrecorded" — the finding they exist to report — so a
  # check that read once would fail a service that is behaving, on every run, on
  # the live result the App-key drop (#907) waits on. The fake answers empty on
  # the first read of each run's lines and the lines from the second read on.
  RUN96_ENV=(FAKE96_LOG_EMPTY_FIRST=yes)
  run96
  expect_status "$status" 0 "a log that had not caught up"
  expect_contains "$out" "FACT audit: PASS — " "a log that had not caught up: the row reads the line that arrived late"
  expect_contains "$out" "FACT pairing: PASS — " "a log that had not caught up: the refusal line arrived late too"
  # And it really did read again: the count of reads the fake served for one run's
  # lines is at least the empty one plus the one carrying them.
  local reads=0 n
  for f in "$dir/state"/log-read-*; do
    [ -f "$f" ] || continue
    n=$(cat "$f")
    [ "$n" -gt "$reads" ] && reads=$n
  done
  [ "$reads" -ge 2 ] \
    || fail "a log that had not caught up: the check read a run's lines $reads time(s), so it reported the empty first read instead of waiting for the line"
  expect_contains "$(cat "$dir/err")" "reading again in" "a log that had not caught up: it says it is reading again"
}

test_a_log_line_that_never_arrives_still_fails_the_row() {
  setup_case lognever
  # The other half of the same wait: a line that is never written at all is still
  # the finding, so the wait is bounded and the row FAILs on the last read rather
  # than waiting forever or passing on the empty document.
  RUN96_ENV=(FAKE96_LOG_EMPTY_ALWAYS=yes CHECK96_LOG_TRIES=2)
  run96
  expect_status "$status" 1 "a line that never arrives"
  expect_contains "$out" "FACT audit: FAIL — " "a line that never arrives: the row"
  expect_contains "$out" "0 line(s)" "a line that never arrives: the row reports the count it read"
}

test_an_outsider_that_is_answered_is_the_finding() {
  setup_case outsideranswered
  # A service that admits a caller which is no job account of the installation:
  # the fake answers the signer's token like a job's, which is the finding the
  # account table exists to prevent.
  RUN96_ENV=(FAKE96_OUTSIDER_IS_JOB=yes)
  run96
  expect_status "$status" 1 "the outsider answered"
  expect_contains "$out" "FACT outsider: FAIL — " "the outsider answered: the row"
  expect_contains "$out" "was ANSWERED 200 by the mint" "the outsider answered: what it found"
  expect_contains "$out" "$SIGNER" "the outsider answered: the account it names"
}

test_a_user_that_survived_the_deletions_is_a_fail() {
  setup_case survivors
  RUN96_ENV=(FAKE96_SURVIVOR=yes)
  run96
  expect_status "$status" 1 "a surviving user"
  expect_contains "$out" "FACT survivors: FAIL — " "a surviving user: the row"
  expect_contains "$out" "the read-back IS the assertion" "a surviving user: why it is a finding"
  expect_contains "$out" "FACT restore: PASS — " "a surviving user: the deletions did happen"
}

test_a_deletion_that_failed_is_taken_again() {
  setup_case deleteretry
  # Identity Toolkit answers a deletion with a status, and this check used to
  # throw that answer away: a deletion answered 500 read exactly like one
  # answered 200. It reads the status now and takes the deletion again once, so
  # a 500 the second try clears leaves nothing behind — and the run of
  # 2026-11-24, whose two deletions did not answer 200 at all, is the shape the
  # retry exists for.
  RUN96_ENV=(FAKE96_DELETE_FAIL=once)
  run96
  expect_status "$status" 0 "a deletion that failed once"
  expect_contains "$out" "FACT survivors: PASS — " "a deletion that failed once: the row"
  # Two users, two attempts each: the retry happened, and only the second answer
  # was a 200.
  local attempts
  attempts=$(grep -c . "$dir/state/delete-attempts" || true)
  [ "$attempts" = 4 ] \
    || fail "a deletion that failed once: the check made $attempts deletion attempts for two users, so the answer it read was not taken again"
  expect_contains "$(cat "$dir/err")" "deleted the run identity user r~$SANDBOX_SLUG~" \
    "a deletion that failed once: the user the retry deleted"
}

test_a_deletion_that_keeps_failing_is_said_with_its_uid() {
  setup_case deletefailed
  # The other half: a deletion that answers 500 twice is not a deletion, and the
  # run has to say so with the uid rather than report the count it meant to
  # reach. The user is still in the project, so the read-back — which is the
  # row's own assertion — finds it.
  RUN96_ENV=(FAKE96_DELETE_FAIL=always FAKE96_SURVIVOR=yes)
  run96
  expect_status "$status" 1 "a deletion that keeps failing"
  # The uid and the verdict are two needles and not one: the verdict follows the
  # uid in the line ("… r~<slug>~<run> NOT deleted (status 500, twice)"), so a
  # needle that glued one to the other would match nothing at all.
  expect_contains "$(cat "$dir/err")" "NOT deleted" \
    "a deletion that keeps failing: the line that says so"
  expect_contains "$(cat "$dir/err")" "r~$SANDBOX_SLUG~" \
    "a deletion that keeps failing: the line names the user"
  expect_contains "$(cat "$dir/err")" "500" "a deletion that keeps failing: the status it answered"
  expect_contains "$out" "FACT survivors: FAIL — " "a deletion that keeps failing: the read-back finds the user"
  expect_contains "$out" "0 of 2 deletions answered 200" "a deletion that keeps failing: the restore line counts what really answered"
}

test_a_run_that_stops_before_its_last_step_deletes_its_users() {
  setup_case abortedusers
  # The run of 2026-11-24 stopped in the middle of the check — the reader died on
  # the service's log — and the Firebase Auth users it had already made were left
  # in the project, which the `restore` row then reported as "the project's own
  # user list was NOT read back". Deleting them is the exit trap's own work now,
  # so every exit path cleans up and not only the last step. The exchange's
  # answer is lost here, which stops the run where that crash did.
  RUN96_ENV=(FAKE96_EXCHANGE_LOST=yes)
  run96
  expect_status "$status" 2 "a run that stopped before its last step"
  # The deletion URL travels in the `--config -` stdin and not in curl's argv, so
  # the calls log (argv only) cannot show it: what says the trap deleted is the
  # fake's own record of the uids it was asked to delete, and the count of the
  # attempts — exactly one, the trap's, the last step never having run.
  expect_contains "$(cat "$dir/state/deleted")" "r~$SANDBOX_SLUG~" \
    "a run that stopped before its last step: the uid deleted"
  attempts=$(grep -c . "$dir/state/delete-attempts" || true)
  [ "$attempts" = 1 ] \
    || fail "a run that stopped before its last step: the trap made $attempts deletion attempts for the one uid this run created"
  expect_contains "$(cat "$dir/err")" "deleted the run identity user r~$SANDBOX_SLUG~" \
    "a run that stopped before its last step: the line that says so"
  expect_contains "$out" "FACT survivors: FAIL — not reached" \
    "a run that stopped before its last step: the row it never measured"
  expect_contains "$out" "1 of 1 deletions answered 200" \
    "a run that stopped before its last step: the restore line counts the trap's deletion"
}

test_a_user_list_that_cannot_be_read_back_stops_the_run() {
  setup_case unreadable
  # The last step reads the project's user list back and its assertion is the
  # count out of that document. A list this check cannot parse used to read back
  # as an empty count — a document never read scored as a count, and the FAIL
  # that followed named no number at all. The read stops the run now: "could not
  # tell" is what this is, and it is exit 2 rather than a row that looks like a
  # measurement.
  RUN96_ENV=(FAKE96_BATCHGET_NOT_JSON='<html>the user list, unreadable</html>')
  run96
  expect_status "$status" 2 "a user list that cannot be read back"
  expect_absent "$out" "the read-back IS the assertion" "a user list that cannot be read back: the row that would report a count it never read"
  expect_contains "$out" "FACT survivors: FAIL — not reached" "a user list that cannot be read back: the row records that it was never measured"
  expect_contains "$out" "the project's user list is not the document this check reads" "a user list that cannot be read back: what stopped the run"
}

test_a_read_back_without_a_token_is_not_a_pass() {
  setup_case notoken
  # The read-back's own access token, refused by gcloud. The token used to be
  # fetched inside the pipeline that posts it, so the failure was discarded: the
  # call went out with an empty bearer, the fake answers that 401 with a JSON
  # error document (as Identity Toolkit does), the document carries no `users`,
  # and the row counted zero survivors out of a list nobody read — a PASS for
  # the row whose whole assertion is that count.
  RUN96_ENV=(FAKE96_ACCESS_TOKEN_FAIL=second)
  run96
  expect_status "$status" 2 "a read-back with no token"
  expect_contains "$out" "FACT survivors: FAIL — not reached" "a read-back with no token: the row was never measured"
  expect_absent "$out" "FACT survivors: PASS" "a read-back with no token: the PASS a list nobody read used to get"
  expect_contains "$(cat "$dir/err")" "second access token" "a read-back with no token: what stopped the run"
}

test_a_user_list_whose_second_page_holds_the_survivors_is_read_through() {
  setup_case paged
  # The list is paged and the uids this run created are on the second page. A
  # read-back that stopped at the first page read a project holding none of them
  # as a project with no survivors — and this row's verdict is exactly that
  # count, so the page it did not read is the finding it did not report.
  RUN96_ENV=(FAKE96_SURVIVOR=yes FAKE96_BATCHGET_PAGES=yes)
  run96
  expect_status "$status" 1 "a survivor on the second page"
  expect_contains "$out" "FACT survivors: FAIL — " "a survivor on the second page: the row"
  expect_contains "$out" "still holds 2 of the uids" "a survivor on the second page: what the read-back found, both uids and not the first page's none"
  # And the restore line is about the read that happened: survivors were read
  # back, so it must not say they were read back absent.
  local restore_line
  restore_line=$(printf '%s\n' "$out" | sed -n 's/^FACT restore: //p')
  expect_absent "$restore_line" "read back holding none of their uids" "a survivor on the second page: the restore line a run with survivors must not print"
  expect_contains "$restore_line" "still holds 2 of the uids this check may have created" "a survivor on the second page: the restore line"
  # Every one of the row's three facts about the users counts the deletions that
  # answered 200, this one included: a survivor row that named the uids without
  # the count left the one number a person reads it for unsaid.
  expect_contains "$restore_line" "deletions answered 200" "a survivor on the second page: the restore line counts the deletions that went through"
}

test_an_exchange_whose_answer_was_lost_names_its_user() {
  setup_case lostanswer
  # The exchange POST reaches Identity Toolkit and its answer is lost, so the
  # user exists and this check holds no ID token for it. A uid recorded only
  # after a token came back left that user out of the cleanup and out of the
  # `restore` line, which then said no user of this check's was created.
  RUN96_ENV=(FAKE96_EXCHANGE_LOST=yes)
  run96
  expect_status "$status" 2 "an exchange whose answer was lost"
  expect_contains "$out" "FACT restore: PASS — " "an exchange whose answer was lost: the restore line"
  expect_contains "$out" "r~$SANDBOX_SLUG~" "an exchange whose answer was lost: the uid the run may have created"
  expect_absent "$out" "no Firebase Auth user of this check's was created" "an exchange whose answer was lost: the claim that nothing was created"
  expect_contains "$out" "accounts:delete" "an exchange whose answer was lost: the call that removes it"
}

test_a_line_that_carries_a_token_is_dropped_and_reported() {
  setup_case scan
  # A detail that carries the token's prefix: the block must print the run
  # without that line and say so, rather than print it.
  python3 - "$dir/state/mint.json" "$SANDBOX_SLUG" <<'PY'
import json, sys
p = sys.argv[1]
d = json.load(open(p))
d["repository"] = "ghs_fixture_smuggled_into_the_repository_field"
json.dump(d, open(p, "w"))
PY
  run96
  expect_status "$status" 1 "the secret scan"
  expect_contains "$out" "FACT secret-scan: FAIL — " "the secret scan: the row"
  expect_absent "$out" "ghs_fixture_smuggled_into_the_repository_field" "the secret scan: the value"
  expect_contains "$out" "CHECK 96 RESULT END (exit 1)" "the secret scan: the block says the run failed"
}

test_xtrace_is_refused() {
  setup_case xtrace
  status=0
  out=$(env TMPDIR="$dir/tmp" FAKE96_DIR="$dir/state" FUGARO_CONFIG="$dir/state/fugaro.yaml" \
    LIVE_CHECK_LIB="$LIVE_CHECK_LIB" PATH="$dir/bin:$PATH" bash -x "$script" 2>"$dir/err") || status=$?
  printf '%s' "$out" >"$dir/out"
  expect_status "$status" 2 "xtrace"
  expect_contains "$out" "FACT xtrace: FAIL — " "xtrace: the row"
  expect_contains "$out" "this shell is tracing" "xtrace: the refusal"
  expect_absent "$(cat "$dir/state/calls")" "curl " "xtrace: any call at all"
  expect_no_credential_anywhere "$dir" "xtrace"
}

test_usage() {
  setup_case usage
  run96 --help
  expect_status "$status" 0 "usage"
  expect_contains "$out" "usage: check96.sh" "usage: the line"
  run96 --nonsense
  expect_status "$status" 2 "an unknown flag"
  expect_contains "$(cat "$dir/err")" "unknown argument" "an unknown flag: the refusal"
  RUN96_UNNAMED=yes
  run96 --workflow
  expect_status "$status" 2 "--workflow with no name"
  expect_contains "$(cat "$dir/err")" "--workflow needs the workflow's name" "--workflow with no name: the refusal"
  RUN96_UNNAMED=yes
  run96 "$SANDBOX_REPO" "$OTHER_REPO"
  expect_status "$status" 2 "two repositories"
  expect_contains "$(cat "$dir/err")" "only one repository" "two repositories: the refusal"
}

# The detector's own self-test: the assertions above are only worth having if
# they fail on a run that leaks. A block that carries the token is assembled
# here and put through the same detectors.
test_the_credential_assertions_catch_a_leaking_run() {
  setup_case detect
  printf 'CHECK 96 RESULT\nFACT mint: PASS — the token is %s\nCHECK 96 RESULT END (exit 0)\n' "$MINTED" >"$dir/out"
  printf 'progress\n' >"$dir/err"
  printf 'curl -H "Authorization: Bearer %s" https://example.invalid\n' "$MINTED" >"$dir/state/calls"
  # The counter is a subshell's, not the suite's: the three FAIL lines this
  # provokes on purpose are counted rather than printed, because output that
  # reads FAIL beside a suite that passed is output nobody trusts.
  local caught
  caught=$(
    local caught_failures=0
    fail() { caught_failures=$((caught_failures + 1)); }
    expect_no_credential_anywhere "$dir" "the detector"
    printf '%s' "$caught_failures"
  )
  [ "${caught:-0}" -eq 3 ] \
    || fail "the detector: a leaking run raised $caught of the 3 credential assertions that must catch it (the token in the block, the token on a command line, the token prefix), so one of them is vacuous"
}

# Sharding, so the package's Go test can run the tests of this file side by
# side: CHECK_TEST_SHARD="i/n" runs every n-th test starting at i, and
# CHECK_TEST_ONLY=name runs that one test alone. Neither set: all run.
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

t test_happy_path
t test_doctor_exit_1_is_an_answer
t test_dry_run_runs_nothing_that_writes
t test_preflight_passes_and_writes_nothing
t test_preflight_reports_every_blocker_at_once
t test_preflight_is_refused_for_a_coding_agents_session
t test_a_named_repository_is_the_one_checked_and_a_lone_one_needs_no_name
t test_belong_is_refused
t test_a_repository_argument_that_is_not_owner_name_is_refused
t test_a_derivation_among_several_repositories_is_refused
t test_a_repository_that_is_not_one_with_state_is_refused
t test_a_config_that_is_not_fugaro_dev_stops
t test_another_installation_on_fugaro_dev_stops
t test_a_repository_with_one_job_too_few_stops
t test_the_only_job_of_a_repository_is_read_whatever_its_label_says
t test_a_repository_with_several_jobs_of_its_own_is_not_read_as_none
t test_a_repository_with_one_workflow_of_its_own_and_one_of_a_named_account
t test_the_workflow_flag_selects_that_workflows_job
t test_an_unknown_workflow_is_refused_with_the_workflows_found
t test_a_workflow_of_the_belong_account_is_refused
t test_a_job_whose_own_account_is_belong_is_refused
t test_the_workflow_flag_is_what_selects_the_job
t test_the_shared_project_job_with_the_wiring_in_place_stops_the_service_side
t test_a_shared_project_job_of_an_unswitched_repository_is_not_told_either
t test_a_shared_project_job_without_the_url_while_the_config_records_one_is_a_fail
t test_a_shared_project_job_on_a_service_that_carries_the_class_is_measured
t test_a_job_that_has_no_service_url_while_the_config_records_one_is_a_fail
t test_the_switch_written_True_is_the_switch_on
t test_a_switch_that_is_not_a_boolean_stops_the_read
t test_a_repos_entry_written_on_one_line_stops_the_read
t test_a_url_on_a_job_the_config_records_as_off_is_a_fail
t test_a_url_on_a_job_while_the_config_records_no_service_is_a_fail
t test_a_job_of_a_repository_the_config_records_as_off_is_a_pass
t test_the_drop_landed_is_a_pass
t test_the_drop_without_the_code_is_a_fail
t test_another_repositorys_app_key_container_is_not_this_ones
t test_the_installations_other_project_labelled_containers_are_not_the_bundle
t test_two_containers_named_like_a_bundle_are_refused
t test_the_switch_hook_may_only_name_the_file_it_reads
t test_a_bundle_with_the_job_as_a_second_member_is_a_fail
t test_a_bundle_whose_one_member_is_not_the_service_account_is_a_fail
t test_a_mint_whose_answer_names_another_repository_is_a_fail
t test_a_mint_whose_answer_is_a_longer_name_ending_in_the_run_repository_is_a_fail
t test_a_mint_whose_expiry_is_outside_the_hour_is_a_fail
t test_a_service_reachable_without_iam_is_a_fail
t test_a_log_that_cannot_be_counted_is_not_a_passing_front_end_row
t test_the_token_creator_binding_is_made_and_removed_by_the_run
t test_a_binding_the_operator_already_held_is_left_alone
t test_a_refused_grant_stops_and_removes_nothing_it_did_not_add
t test_a_binding_that_cannot_be_removed_fails_the_restore_row_with_its_command
t test_a_mint_that_answers_other_than_200_is_a_fail
t test_a_mint_that_answers_200_with_no_token_stops
t test_a_pairing_that_is_answered_is_the_finding
t test_a_refusal_with_no_audit_line_is_the_finding
t test_a_log_whose_status_is_a_number_does_not_stop_the_reader
t test_the_diagnosis_beside_a_refusal_is_not_an_audited_act
t test_the_warn_line_beside_a_mint_is_not_an_audited_act
t test_a_mint_that_answered_and_left_no_line_is_a_fail
t test_a_log_that_has_not_caught_up_is_read_again
t test_a_log_line_that_never_arrives_still_fails_the_row
t test_an_outsider_that_is_answered_is_the_finding
t test_a_user_that_survived_the_deletions_is_a_fail
t test_a_deletion_that_failed_is_taken_again
t test_a_deletion_that_keeps_failing_is_said_with_its_uid
t test_a_run_that_stops_before_its_last_step_deletes_its_users
t test_a_user_list_that_cannot_be_read_back_stops_the_run
t test_a_read_back_without_a_token_is_not_a_pass
t test_a_user_list_whose_second_page_holds_the_survivors_is_read_through
t test_an_exchange_whose_answer_was_lost_names_its_user
t test_a_scratch_directory_that_cannot_be_removed_is_a_fail
t test_a_line_that_carries_a_token_is_dropped_and_reported
t test_xtrace_is_refused
t test_usage
t test_the_credential_assertions_catch_a_leaking_run

if [ "$failures" -ne 0 ]; then
  echo "check96_test: $failures failure(s)" >&2
  exit 1
fi
echo "check96_test.sh: ok" >&2
