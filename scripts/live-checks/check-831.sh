#!/usr/bin/env bash
# Check 831 (Cloud Batch, launched by the credentials service, live) — ONE script
# YOU run on fugaro-dev. docs/design/cloud-batch-launch.md says what it proves.
#
# Usage:  bash scripts/live-checks/check-831.sh --checkout <sandbox checkout> \
#           --second-launcher <service account> [--workflow <name>] \
#           [--base-ref main] [--opt-out-only] [--dry-run]
#         --dry-run prints the plan and calls NOTHING. --opt-out-only runs the
#         last part alone, for when a run still counted as in flight.
# Needs:  the setup in docs/gcp-live-checklist.md, "Check 831", and bash, mktemp,
#         git, python3, curl, fugaro, gcloud. Your own login is an owner's, and an
#         owner passes the refusals this measures: so every launcher step runs as
#         --second-launcher, a service account with a launcher's roles only.
# Where:  GCP project fugaro-dev only.
# Costs:  two paid runs, each capped at CHECK_MAX_USD (default 3), and their VMs.
# Leaves: fugaro-dev opted OUT of Cloud Batch. The block says how to opt back in.
# Output: a block ending `CHECK 831 RESULT: PASS|FAIL|INCOMPLETE (exit N)`:
#         0 PASS, 1 FAIL, 2 stopped before it measured, 3 a row UNVERIFIED.
if [ -z "${BASH_VERSION:-}" ] || shopt -oq posix; then exec bash "$0" "$@"; fi
set -Eeuo pipefail
umask 077 # the scratch holds a ticket and tokens
CHECK=831
PLAN="[read]      fugaro doctor --json, the project config: refuses all but fugaro-dev
[read]      as the second launcher: its Batch permissions, and those on fugaro-batch-job
[expect 403] as the second launcher: create a Batch job, take a token of fugaro-batch-job
[PAID RUN]  as the second launcher: fugaro run, a Docker task, to its pull request
[read]      the Batch job, its VM, the service's claim line; fugaro watch, fugaro runs ls
[grant 1h]  you may mint a token of fugaro-batch-job (expires by itself, removed at the end)
[expect 403] claim that run's identity from this machine with the job's ticket
[PAID RUN]  as the second launcher: a second run, and fugaro cancel --now
[write]     fugaro backends opt-out, fugaro update; two launches expected to be refused
[cleanup]   deletes the Batch jobs, the runs' branches (which closes the pull request), the grant"
LIVE_CHECK_ARGS="--second-launcher <service account> [--opt-out-only]"
. "$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)/lib/test-selector.sh"

OPT_IN="fugaro backends use cloud-run && fugaro backends use cloud-batch && fugaro update"
STEP_SECONDS=${CHECK_STEP_SECONDS:-20}
LAUNCHER="" ONLY="" JOBS="" BRANCHES="" GRANT="" OPTED_OUT=""

cleanup() {
  local x
  for x in $JOBS; do
    gcloud batch jobs describe "$x" --project="$GCP" --location="$REGION" >/dev/null 2>&1 || continue
    gcloud batch jobs delete "$x" --project="$GCP" --location="$REGION" --quiet >/dev/null 2>&1 ||
      fact cleanup FAIL "still there: gcloud batch jobs delete $x --project=$GCP --location=$REGION"
  done
  for x in $BRANCHES; do
    git -C "$CHECKOUT" ls-remote --exit-code --heads origin "$x" >/dev/null 2>&1 || continue
    git -C "$CHECKOUT" push -q origin --delete "$x" >/dev/null 2>&1 ||
      fact cleanup FAIL "still on origin: git -C $CHECKOUT push origin --delete $x"
  done
  [ -z "$GRANT" ] || grant remove || fact cleanup INFO "the grant on $BATCH_SA was not removed: it expires within the hour"
  [ -z "$OPTED_OUT" ] || fact opt-in INFO "fugaro-dev is opted out; to opt back in: $OPT_IN"
}
on_exit() {
  local status=$?
  set +e
  cleanup
  (exit "$status")
  finish
}
trap on_exit EXIT

# retry N COMMAND...: until it succeeds, STEP_SECONDS apart.
retry() {
  local n=$1
  shift
  until "$@"; do
    n=$((n - 1))
    [ "$n" -gt 0 ] || return 1
    sleep "$STEP_SECONDS"
  done
}
has() { grep -qF -- "$1" "$2" 2>/dev/null; }
short() { tr '\n|' '  ' <"$1" | head -c 400; }

grant() { # grant add|remove: the owner's right to mint fugaro-batch-job's tokens
  gcloud iam service-accounts "$1-iam-policy-binding" "$BATCH_SA" --project="$GCP" --member="user:$OWNER" \
    --role=roles/iam.serviceAccountTokenCreator --condition="$GRANT" >/dev/null 2>&1
}

# post URL JSON OUT: as the second launcher; prints the HTTP status. Tokens stay out of argv.
post() {
  curl -sS --max-time 60 -o "$3" -w '%{http_code}' -H "@$SCRATCH/launcher.header" -H 'Content-Type: application/json' -d "$2" "$1" 2>/dev/null || :
}

# config FILE: this machine's project config with launches on Cloud Batch, so that
# the machine's own (and its orchestrator's) stay where they are.
config() {
  local src=${XDG_CONFIG_HOME:-$HOME/.config}/fugaro/projects f
  mkdir -p "$1"
  for f in "$src/$NAME".yaml "$src/$NAME".{local,repos,layer}.yaml; do [ ! -e "$f" ] || cp "$f" "$1/"; done
  f=$1/$NAME.yaml
  [ -e "$f" ] || return 1
  { grep -v '^backend:' "$f"; echo 'backend: cloud-batch'; } >"$f.new" && mv "$f.new" "$f"
  echo "$f"
}

# as_launcher CONFIG ARGV...: one fugaro command with the second launcher's credentials.
as_launcher() {
  local config=$1
  shift
  [ "$1" != run ] || set -- "$@" --max-usd "${CHECK_MAX_USD:-3}"
  env FUGARO_CONFIG="$config" GOOGLE_APPLICATION_CREDENTIALS="$SCRATCH/adc.json" \
    CLOUDSDK_AUTH_IMPERSONATE_SERVICE_ACCOUNT="$LAUNCHER" fugaro "$@" </dev/null
}

launched() { # the job and branch of the launch in $SCRATCH/launch.json
  JOB=$(jget "$SCRATCH/launch.json" execution)
  JOB=${JOB##*/}
  JOBS="$JOBS $JOB" BRANCHES="$BRANCHES $(jget "$SCRATCH/launch.json" branch)"
  case "$(jget "$SCRATCH/launch.json" execution)" in
  projects/*/jobs/*/executions/*) stop "run $RUN went to Cloud Run: cancel it with fugaro cancel $RUN --now" ;;
  projects/*/jobs/*) ;;
  *) stop "the launch of $RUN named no Batch job" ;;
  esac
}
job() { gcloud batch jobs describe "$JOB" --project="$GCP" --location="$REGION" --format=json >"$SCRATCH/job.json" 2>"$SCRATCH/job.err"; }
vm() {
  gcloud compute instances list --project="$GCP" --filter="labels.batch-job-uid=$(jget "$SCRATCH/job.json" uid)" \
    --format='value(name,serviceAccounts[0].email)' >"$SCRATCH/vm" 2>/dev/null && [ -s "$SCRATCH/vm" ]
}
logged() { # logged FILTER: a line of the credentials service since this check began
  gcloud logging read "resource.type=\"cloud_run_revision\" AND timestamp>=\"$STARTED\" AND $1" --project="$GCP" --limit=1 --format=json >"$SCRATCH/line.json" 2>/dev/null &&
    has '"jsonPayload"' "$SCRATCH/line.json"
}

launcher_rows() {
  local code held
  code=$(post "https://cloudresourcemanager.googleapis.com/v1/projects/$GCP:testIamPermissions" \
    '{"permissions":["batch.jobs.create","batch.jobs.delete","batch.jobs.get","batch.jobs.list"]}' "$SCRATCH/held.json")
  held=$(grep -o 'batch\.jobs\.[a-z]*' "$SCRATCH/held.json" | sort | tr '\n' ' ' || :)
  if [ "$code" = 200 ] && [ "$held" = "batch.jobs.delete batch.jobs.get batch.jobs.list " ]; then
    fact launcher PASS "$LAUNCHER holds get, list and delete on Batch jobs, and no create"
  else
    fact launcher FAIL "$LAUNCHER holds: ${held:-nothing} (HTTP $code). It needs a launcher's roles and no others"
  fi

  local id
  id=chk831-direct-$(date -u +%H%M%S)
  code=$(post "https://batch.googleapis.com/v1/projects/$GCP/locations/$REGION/jobs?job_id=$id" \
    '{"taskGroups":[{"taskCount":"1","taskSpec":{"maxRunDuration":"60s","runnables":[{"script":{"text":"true"}}]}}],"allocationPolicy":{"serviceAccount":{"email":"'"$BATCH_SA"'"}}}' "$SCRATCH/create.json")
  [ "$code" = 403 ] || JOBS="$JOBS $id" # created, or not known
  refused direct-create "$code" "$SCRATCH/create.json" "creates no Batch job itself"

  code=$(post "https://iam.googleapis.com/v1/projects/$GCP/serviceAccounts/$BATCH_SA:testIamPermissions" \
    '{"permissions":["iam.serviceAccounts.actAs","iam.serviceAccounts.getAccessToken","iam.serviceAccounts.getOpenIdToken"]}' "$SCRATCH/acts.json")
  held=$(grep -o 'iam\.serviceAccounts\.[A-Za-z]*' "$SCRATCH/acts.json" | tr '\n' ' ' || :)
  if [ "$code" != 200 ]; then
    fact act-as UNVERIFIED "its permissions on $BATCH_SA were not read (HTTP $code)"
  elif [ -n "$held" ]; then
    fact act-as FAIL "$LAUNCHER holds on $BATCH_SA: $held"
  else
    fact act-as PASS "$LAUNCHER holds no actAs and no token right on $BATCH_SA"
  fi
  code=$(post "https://iamcredentials.googleapis.com/v1/projects/-/serviceAccounts/$BATCH_SA:generateAccessToken" \
    '{"scope":["https://www.googleapis.com/auth/cloud-platform"]}' "$SCRATCH/mint.json")
  refused mint "$code" "$SCRATCH/mint.json" "gets no token of $BATCH_SA"
}
refused() { # refused ROW CODE FILE WHAT
  local said
  said=$(jget "$3" error.message | tr '\n|' '  ' | head -c 300)
  if [ "$2" = 403 ] && [ "$(jget "$3" error.status)" = PERMISSION_DENIED ]; then
    fact "$1" PASS "$LAUNCHER $4: PERMISSION_DENIED, $said"
  elif [ "$2" = 200 ]; then
    fact "$1" FAIL "Google let $LAUNCHER do it"
  else
    fact "$1" UNVERIFIED "HTTP $2, not PERMISSION_DENIED: $said"
  fi
}

job_rows() {
  local account image held_run
  retry 15 job || stop "Batch job $JOB of run $RUN was not read: $(short "$SCRATCH/job.err")"
  # The ticket goes to its own file and is never printed.
  python3 - "$SCRATCH" >"$SCRATCH/job.tsv" <<'PY'
import json, sys
j = json.load(open(sys.argv[1] + "/job.json"))
spec = j["taskGroups"][0]["taskSpec"]
env = dict(spec.get("environment", {}).get("variables", {}))
for r in spec["runnables"]:
    env.update(r.get("environment", {}).get("variables", {}))
open(sys.argv[1] + "/ticket", "w").write(env.get("FUGARO_IDENTITY_TICKET", ""))
image = next((r["container"]["imageUri"] for r in spec["runnables"] if "container" in r), "-")
account = j["allocationPolicy"].get("serviceAccount", {}).get("email", "-")
print(account, image, env.get("FUGARO_RUN", "-"), env.get("FUGARO_CREDENTIALS_SERVICE_URL", "-"))
PY
  read -r account image held_run SERVICE <"$SCRATCH/job.tsv"
  if [ "$held_run" = "$RUN" ]; then
    fact launch PASS "run $RUN is Batch job $JOB, started for an account that cannot create one: the service did"
  else
    fact launch FAIL "Batch job $JOB carries FUGARO_RUN=$held_run, not $RUN"
  fi
  gcloud run jobs list --project="$GCP" --region="$REGION" --format=json >"$SCRATCH/deployed.json" 2>/dev/null || :
  if has "\"$image\"" "$SCRATCH/deployed.json"; then
    fact image PASS "$image, a deployed job's"
  else
    fact image FAIL "$image is no deployed Cloud Run job's image"
  fi
  VM=""
  if retry 45 vm; then read -r VM account <"$SCRATCH/vm"; fi
  if [ "$account" != "$BATCH_SA" ]; then
    fact account FAIL "${VM:-job $JOB} runs as $account, not $BATCH_SA"
  elif [ -z "$VM" ]; then
    fact account UNVERIFIED "job $JOB names $BATCH_SA, and no VM of it was seen"
  else
    fact account PASS "VM $VM runs as $BATCH_SA"
  fi
}

listing_row() { # listing_row ROW ARGV...: the running run is in it, and Google refused nothing
  local row=$1
  shift
  (cd "$CHECKOUT" && fugaro "$@") >"$SCRATCH/list" 2>"$SCRATCH/list.err" || :
  if grep -qiE 'permission.?denied|forbidden' "$SCRATCH/list.err"; then
    fact "$row" FAIL "fugaro $*: $(short "$SCRATCH/list.err")"
  elif has "${RUN#*/}" "$SCRATCH/list"; then
    fact "$row" PASS "fugaro $* shows $RUN"
  else
    fact "$row" FAIL "fugaro $* does not show $RUN: $(short "$SCRATCH/list.err")"
  fi
}

batch_token() { gcloud auth print-identity-token --impersonate-service-account="$BATCH_SA" --audiences="$SERVICE" --include-email >"$SCRATCH/batch.token" 2>/dev/null && [ -s "$SCRATCH/batch.token" ]; }
ticket_row() {
  local code said
  [ -s "$SCRATCH/ticket" ] || { fact ticket UNVERIFIED "job $JOB carries no ticket, so none could be replayed"; return; }
  GRANT="title=check831,expression=request.time < timestamp('$(python3 -c 'import time; print(time.strftime("%Y-%m-%dT%H:%M:%SZ", time.gmtime(time.time() + 3600)))')')"
  grant add && retry 20 batch_token || { fact ticket UNVERIFIED "no token of $BATCH_SA could be had, so the claim was not tried"; return; }
  python3 - "$SCRATCH" <<'PY'
import json, secrets, sys
d = sys.argv[1]
token = open(d + "/batch.token").read().strip()
json.dump({"ticket": open(d + "/ticket").read(), "nonce": secrets.token_hex(16), "attestation": token}, open(d + "/claim.json", "w"))
open(d + "/batch.header", "w").write("Authorization: Bearer " + token + "\n")
PY
  code=$(curl -sS --max-time 60 -o "$SCRATCH/claimed.json" -w '%{http_code}' -H "@$SCRATCH/batch.header" -H 'Content-Type: application/json' \
    --data-binary "@$SCRATCH/claim.json" "$SERVICE/v1/identity/claim" 2>/dev/null) || :
  # Only the VM's own refusal counts: an expired or unknown ticket is refused too.
  said=$(jget "$SCRATCH/claimed.json" message | tr '\n|' '  ' | head -c 300)
  case "$code:$said" in
  "403:the attestation is not this run's"*) fact ticket PASS "the right ticket and account, from outside the VM, is refused: ${said%%:*}" ;;
  200:*) fact ticket FAIL "the service gave run $RUN's identity to this machine" ;;
  *) fact ticket UNVERIFIED "refused for another reason (HTTP $code): $said" ;;
  esac
}

end_rows() {
  local pr host
  if retry 5 logged "jsonPayload.message=\"credsvc: a run claimed its identity\" AND jsonPayload.run=\"${RUN#*/}\" AND jsonPayload.account=\"$BATCH_SA\""; then
    fact claim PASS "the service recorded the claim of $RUN by $BATCH_SA"
  else
    fact claim FAIL "the service recorded no claim of $RUN by $BATCH_SA: fugaro logs $RUN"
  fi
  pr=$(jget "$SCRATCH/show.json" pr)
  if [ -n "$pr" ]; then
    fact pr PASS "run $RUN ended $(jget "$SCRATCH/show.json" outcome) with pull request #$pr"
  else
    fact pr FAIL "run $RUN ended $(jget "$SCRATCH/show.json" outcome) with no pull request: fugaro logs $RUN"
  fi
  : >"$SCRATCH/docker.txt"
  git -C "$CHECKOUT" fetch -q origin "${BRANCHES##* }" 2>/dev/null &&
    git -C "$CHECKOUT" show FETCH_HEAD:check831.txt >"$SCRATCH/docker.txt" 2>/dev/null || :
  host=$(head -n 1 "$SCRATCH/docker.txt")
  if ! grep -qx 'docker works' "$SCRATCH/docker.txt"; then
    fact docker FAIL "no container ran: $(short "$SCRATCH/docker.txt")"
  elif [ -n "$VM" ] && [ "${host%%.*}" = "$VM" ]; then
    fact docker PASS "a container ran on the VM's own daemon, $VM"
  else
    fact docker UNVERIFIED "a container ran, on daemon ${host:-?}, not seen to be VM ${VM:-?}"
  fi
}

recorded() { [ -n "$(gcloud storage cat "gs://fugaro-runs-$GCP/runs/$RUN/result.json" --project="$GCP" 2>/dev/null | python3 -c 'import json, sys; print(json.load(sys.stdin).get("status", ""))' 2>/dev/null)" ]; }
stopped() { job && case "$(jget "$SCRATCH/job.json" status.state)" in CANCELLED | CANCELLATION_IN_PROGRESS) ;; *) return 1 ;; esac; }
cancel_row() {
  local state
  # A run killed before its first record counts as in flight for a day, and holds up the opt-out.
  retry 45 recorded || say "run $RUN has no record yet: cancelling it all the same"
  if ! (cd "$CHECKOUT" && fugaro cancel "$RUN" --now --json) >"$SCRATCH/cancel.json" 2>"$SCRATCH/cancel.err"; then
    fact cancel FAIL "batch.jobs.delete is not enough, or cancel broke. The exact answer: $(short "$SCRATCH/cancel.err")"
  elif [ "$(jget "$SCRATCH/cancel.json" hard)" != True ]; then
    fact cancel UNVERIFIED "fugaro cancel did not reach Batch: $(short "$SCRATCH/cancel.json")"
  elif retry 15 stopped; then
    fact cancel PASS "run $RUN: Batch job $JOB is $(jget "$SCRATCH/job.json" status.state)"
  else
    state=$(jget "$SCRATCH/job.json" status.state)
    fact cancel FAIL "fugaro cancel said cancelled, and Batch job $JOB is ${state:-not readable}"
  fi
}

no_launch() { # no_launch ROW CONFIG: launches there, and holds it to a refusal; 0 when it was refused
  printf '# Task: check831 refused %s %s\n\nChange nothing.\n' "$1" "$(date -u +%H%M%S)" >"$SCRATCH/task.md"
  if (cd "$CHECKOUT" && as_launcher "$2" run --task-file "$SCRATCH/task.md" --ref "$BASE_REF" ${WORKFLOW:+--workflow "$WORKFLOW"} --json) >"$SCRATCH/launch.json" 2>"$SCRATCH/refusal"; then
    RUN=$(jget "$SCRATCH/launch.json" run)
    fact "$1" FAIL "an opted-out installation started run $RUN"
    launched
    return 1
  fi
}
opt_out_rows() {
  local stale=$CONFIG fresh
  if ! command fugaro backends opt-out --project "$NAME" </dev/null >"$SCRATCH/opt-out" 2>&1; then
    fact opt-out UNVERIFIED "$(short "$SCRATCH/opt-out"). Once it is accepted, run this check again with --opt-out-only"
    return
  fi
  OPTED_OUT=yes
  # Outside the checkout, so that it is the project's update and not the repository's.
  (cd "$SCRATCH" && command fugaro update --project "$NAME" </dev/null) >"$SCRATCH/update" 2>&1 ||
    { fact opt-out FAIL "fugaro update failed: $(tail -n 3 "$SCRATCH/update" | tr '\n|' '  ')"; return; }
  fresh=$(config "$SCRATCH/fresh")
  if no_launch opt-out "$fresh"; then
    if has withdrawn "$SCRATCH/refusal"; then
      fact opt-out PASS "the launch is refused: $(short "$SCRATCH/refusal")"
    else
      fact opt-out UNVERIFIED "refused for another reason: $(short "$SCRATCH/refusal")"
    fi
  fi
  # A machine whose config still says it is opted in: the service itself must refuse.
  if no_launch service "$stale"; then
    if retry 10 logged 'jsonPayload.reason:"not opted in to Cloud Batch"'; then
      fact service PASS "a launch from a config still opted in is refused by the service: not opted in to Cloud Batch"
    else
      fact service UNVERIFIED "refused, but not seen to be by the service: $(short "$SCRATCH/refusal")"
    fi
  fi
}

ANY_REPO=yes
args=()
while [ $# -gt 0 ]; do
  case "$1" in
  --second-launcher)
    [ $# -ge 2 ] || stop "--second-launcher needs a value"
    LAUNCHER=$2
    shift 2
    ;;
  --opt-out-only)
    ONLY=yes
    shift
    ;;
  *)
    args+=("$1")
    shift
    ;;
  esac
done
begin ${args[@]+"${args[@]}"}
[ "$GCP" = fugaro-dev ] || stop "$CHECKOUT is in GCP project $GCP: Check $CHECK runs only in fugaro-dev"
command -v curl >/dev/null 2>&1 || stop "Check $CHECK needs 'curl' on PATH"
case "$LAUNCHER" in
*@*.iam.gserviceaccount.com) ;;
*) stop "--second-launcher must be a service account with a launcher's roles; 'Check 831' in docs/gcp-live-checklist.md makes one" ;;
esac
NAME=$(jget "$SCRATCH/doctor.json" project.name)
REGION=$(jget "$SCRATCH/doctor.json" project.region)
[ -n "$REGION" ] || stop "fugaro doctor --json names no region"
BATCH_SA=fugaro-batch-job@$GCP.iam.gserviceaccount.com
OWNER=$(gcloud config get-value account 2>/dev/null)
[ -n "$OWNER" ] || stop "gcloud has no account: gcloud auth login"
STARTED=$(date -u +%Y-%m-%dT%H:%M:%SZ)
CONFIG=$(config "$SCRATCH/config") || stop "this machine has no project config of $NAME: fugaro config list"
grep -qE '^ +opt_in: in$' "$CONFIG" || stop "project $NAME is not opted in to Cloud Batch: $OPT_IN"

ADC=${CLOUDSDK_CONFIG:-$HOME/.config/gcloud}/application_default_credentials.json
python3 - "$ADC" "$LAUNCHER" >"$SCRATCH/adc.json" 2>/dev/null <<'PY' || stop "no credentials of yours in $ADC: gcloud auth application-default login"
import json, sys
print(json.dumps({
    "type": "impersonated_service_account",
    "service_account_impersonation_url": "https://iamcredentials.googleapis.com/v1/projects/-/serviceAccounts/%s:generateAccessToken" % sys.argv[2],
    "source_credentials": json.load(open(sys.argv[1])),
}))
PY
gcloud auth print-access-token --impersonate-service-account="$LAUNCHER" >"$SCRATCH/launcher.token" 2>/dev/null && [ -s "$SCRATCH/launcher.token" ] ||
  stop "you cannot act as $LAUNCHER: grant yourself roles/iam.serviceAccountTokenCreator on it"
printf 'Authorization: Bearer %s\n' "$(cat "$SCRATCH/launcher.token")" >"$SCRATCH/launcher.header"

# From here `fugaro`, the shared helpers' included, is the second launcher's; `command fugaro` is yours.
fugaro() { as_launcher "$CONFIG" "$@"; }
if [ -z "$ONLY" ]; then
  launcher_rows
  LIVE_CHECK_TASK="Run exactly this, once: \`docker info --format '{{.Name}}' >check831.txt && docker run --rm mirror.gcr.io/library/busybox echo 'docker works' >>check831.txt\`. Commit check831.txt exactly as written: it is this task's whole deliverable. If a command fails, commit its error in that file instead. Change nothing else."
  launch
  launched
  job_rows
  ticket_row
  listing_row watch watch --once --json --everyone
  listing_row runs-ls runs ls --json
  finish_run
  end_rows

  LIVE_CHECK_TASK="Run \`sleep 1200\` once, then add check831b.txt holding the word done and commit it. Change nothing else."
  launch
  launched
  retry 15 job || stop "Batch job $JOB of run $RUN was not read: $(short "$SCRATCH/job.err")"
  cancel_row
fi
opt_out_rows
