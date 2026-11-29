#!/usr/bin/env bash
# RS0, the run-scope platform spike (docs/job-model/implementation-plan.md; U1,
# U2, U3 of the reconciliation), as ONE script YOU run in the sandbox project.
#
# It answers what RS3 (the storage token route) and RS5 (repository code loses
# the job's token) cannot be built without:
#
#   (a) a way every process but the runner cannot reach the metadata server
#       while the runner can, tried four ways from a stock gen2 container:
#       a per-uid iptables rule, a per-uid route, an unprivileged user+network
#       namespace, and the same with a PID namespace;
#   (b) whether another process can read the runner's environment (the ticket);
#   (c) whether the runner can set that up at run time, from a stock image, as
#       the one non-root user the real job runs as;
#   (d) a Credential Access Boundary token over one repository's runs/, locks/,
#       tokens/ and new cache prefixes that lists, reads and writes there and
#       nothing else (a sibling prefix, another repository, the bucket root).
#
# It builds throwaway resources in the sandbox project (a service account, a
# bucket, one Cloud Run job from mirror.gcr.io's debian, gen2), runs the probes
# inside the job, reads the report back and deletes everything. One execution,
# a few minutes, cents.
#
# Usage:      FUGARO_LIVE_GCP_PROJECT=<sandbox> bash scripts/spike-run-scope.sh
#             bash scripts/spike-run-scope.sh --project <sandbox> [--region R] [--keep]
#             bash scripts/spike-run-scope.sh --dry-run --project <sandbox>
# Exit:       0 when (a) one mechanism works, (c) it works at run time as a
#             non-root user, (b) another uid and a PID namespace cannot read the
#             runner's environment, and every (d) probe holds. Non-zero
#             otherwise. A single mechanism of (a) failing is an answer, not a
#             failure: the report says which ones work.
# Needs:      bash, gcloud (logged in), base64, mktemp, grep, sed.
# Where:      the sandbox project you name, never the owner's own (belong,
#             edge-devel-dimi, edgeappinc: scripts/belong.sh). Refuses a coding
#             agent's session. Everything it creates is named spike-rs0-*.
set -eu

# shellcheck source=belong.sh
. "$(dirname "$0")/belong.sh"

prog=${0##*/}
project=${FUGARO_LIVE_GCP_PROJECT:-}
region=us-east5
keep=no
dry=no

die() {
  echo "$prog: $*" >&2
  exit 2
}

while [ $# -gt 0 ]; do
  case "$1" in
  --project) project=${2:?--project needs a value}; shift 2 ;;
  --region) region=${2:?--region needs a value}; shift 2 ;;
  --keep) keep=yes; shift ;;
  --dry-run) dry=yes; shift ;;
  -h | --help) sed -n '2,/^set -eu/p' "$0" | sed '$d' | sed 's/^# \{0,1\}//'; exit 0 ;;
  *) die "unknown argument $1" ;;
  esac
done

for marker in CLAUDECODE CLAUDE_CODE_ENTRYPOINT CLAUDE_CODE_REMOTE CURSOR_AGENT AI_AGENT; do
  if [ -n "$(printenv "$marker" 2>/dev/null || true)" ]; then
    die "this runs in your own terminal, not a coding agent's session ($marker is set)"
  fi
done
[ -n "$project" ] || die "name the sandbox project: --project <id> or FUGARO_LIVE_GCP_PROJECT"
if names_the_owners_installation "$project"; then
  die "'$project' is the owner's own installation or built around one: the spike runs in the sandbox"
fi

stamp=$(date +%s)
sa_id="spike-rs0-$stamp"
sa="$sa_id@$project.iam.gserviceaccount.com"
bucket="$project-spike-rs0-$stamp"
job="spike-rs0-$stamp"
image=mirror.gcr.io/library/debian:bookworm-slim

if [ "$dry" = yes ]; then
  cat <<EOF
$prog (dry run): in project $project, region $region, it would
  create service account $sa, bucket gs://$bucket (object admin to the account),
  create and execute the Cloud Run job $job (gen2, $image, runs the probes),
  read gs://$bucket/spike/report.txt, and delete all four unless --keep.
Nothing was called.
EOF
  exit 0
fi

command -v gcloud >/dev/null || die "gcloud is not on PATH"
[ -n "$(gcloud auth list --filter=status:ACTIVE --format='value(account)' 2>/dev/null)" ] ||
  die "no active gcloud account: run gcloud auth login"

scratch=$(mktemp -d "${TMPDIR:-/tmp}/spike-rs0.XXXXXX")
# shellcheck disable=SC2329  # the EXIT trap runs it
cleanup() {
  if [ "$keep" = yes ]; then
    echo "kept: job $job, bucket gs://$bucket, account $sa, scratch $scratch"
    return
  fi
  gcloud run jobs delete "$job" --project "$project" --region "$region" --quiet >/dev/null 2>&1 || true
  gcloud storage rm -r "gs://$bucket" --project "$project" --quiet >/dev/null 2>&1 || true
  gcloud iam service-accounts delete "$sa" --project "$project" --quiet >/dev/null 2>&1 || true
  rm -rf "$scratch"
}
trap cleanup EXIT

# The probes run in the job, as root first and then as plain uids, because the
# real job runs as one non-root user: what only root can do does not count for
# (c). Quoted heredoc: nothing in it is expanded here.
cat >"$scratch/probe.sh" <<'PROBE'
#!/bin/bash
set -u
BKT=${BUCKET:?}
R=/tmp/report.txt
: >"$R"
res() { printf 'RESULT %s %s %s\n' "$1" "$2" "$3" | tee -a "$R"; }
note() { printf 'NOTE %s\n' "$*" | tee -a "$R"; }

export MD=http://169.254.169.254/computeMetadata/v1/instance/service-accounts/default/token
reach() { curl -s -m 4 -o /dev/null -w '%{http_code}' -H 'Metadata-Flavor: Google' "$MD" 2>/dev/null || true; }
export -f reach
as_uid() { local u=$1; shift; setpriv --reuid="$u" --regid="$u" --clear-groups "$@"; }
is_code() { [[ $1 =~ ^[0-9]{3}$ ]]; }

if ! { apt-get update -qq && apt-get install -y -qq iproute2 iptables curl jq util-linux procps ca-certificates python3 socat >/dev/null; } 2>>"$R"; then
  res setup FAIL "apt-get could not install the tools"
fi
note "caps: $(grep -E '^CapEff' /proc/self/status) kernel: $(uname -r)"

# ---- (a) the metadata server ------------------------------------------------
runner=$(reach)
if [ "$runner" = 200 ]; then res A0.runner PASS "the runner reaches the metadata server"; else res A0.runner FAIL "got $runner"; fi
other=$(as_uid 1000 bash -c reach)
res A0.other INFO "uid 1000 today: $other (200 means any process of the job can take the job's token)"

a1=FAIL
if iptables -A OUTPUT -d 169.254.169.254 -m owner --uid-owner 1000 -j REJECT 2>>"$R"; then
  blocked=$(as_uid 1000 bash -c reach); runner=$(reach)
  iptables -D OUTPUT -d 169.254.169.254 -m owner --uid-owner 1000 -j REJECT 2>/dev/null || true
  if [ "$blocked" != 200 ] && [ "$runner" = 200 ]; then a1=PASS; fi
  res A1.iptables-uid "$a1" "uid 1000: $blocked, root: $runner (needs root at run time)"
else
  res A1.iptables-uid FAIL "no iptables owner rule (no CAP_NET_ADMIN or no netfilter)"
fi

a2=FAIL
if ip rule add uidrange 1000-1000 lookup 100 2>>"$R" && ip route add blackhole 169.254.169.254 table 100 2>>"$R"; then
  blocked=$(as_uid 1000 bash -c reach); runner=$(reach)
  ip rule del uidrange 1000-1000 lookup 100 2>/dev/null || true
  if [ "$blocked" != 200 ] && [ "$runner" = 200 ]; then a2=PASS; fi
  res A2.route-uid "$a2" "uid 1000: $blocked, root: $runner (needs root at run time)"
else
  res A2.route-uid FAIL "no uid route (no CAP_NET_ADMIN)"
fi

a3=FAIL
out=$(as_uid 1000 unshare -Urn bash -c reach 2>&1 | tail -1)
if is_code "$out"; then
  if [ "$out" != 200 ]; then a3=PASS; fi
  res A3.netns-unprivileged "$a3" "uid 1000 in its own user+network namespace: $out (no root needed)"
else
  res A3.netns-unprivileged FAIL "unshare -Urn refused: $out"
fi

# The agent's model calls go to the runner's loopback gateway: a network
# namespace has its own loopback, so say what still connects.
as_uid 1000 python3 -m http.server 8099 --bind 127.0.0.1 >/dev/null 2>&1 &
as_uid 1000 socat UNIX-LISTEN:/tmp/gw.sock,fork SYSTEM:'echo HTTP/1.0 200 OK; echo; echo ok' >/dev/null 2>&1 &
sleep 2
lo=$(as_uid 1000 unshare -Urn bash -c 'curl -s -m 3 -o /dev/null -w "%{http_code}" http://127.0.0.1:8099/' 2>&1 | tail -1)
res A3.gateway-loopback INFO "the runner's loopback from inside the namespace: $lo (000 means a gateway must be a unix socket)"
sock=$(as_uid 1000 unshare -Urn bash -c 'curl -s -m 3 --unix-socket /tmp/gw.sock http://x/' 2>&1 | tail -1)
if [ "$sock" = ok ]; then res A3.gateway-socket PASS "a unix socket reaches across the namespace"; else res A3.gateway-socket FAIL "got $sock"; fi

# ---- (b) the runner's environment -------------------------------------------
as_uid 1000 env SPIKE_TICKET=ticket-value sleep 300 &
sleep 1
rpid=$(pgrep -u 1000 -f 'sleep 300' | head -1)
d=$(as_uid 1001 bash -c "cat /proc/$rpid/environ 2>&1 | tr '\\0' '\\n' | grep -c SPIKE_TICKET" | tail -1)
if [ "$d" = 0 ]; then res B.other-uid PASS "uid 1001 cannot read uid 1000's environment"; else res B.other-uid FAIL "uid 1001 read it"; fi
s=$(as_uid 1000 bash -c "cat /proc/$rpid/environ 2>&1 | tr '\\0' '\\n' | grep -c SPIKE_TICKET" | tail -1)
res B.same-uid INFO "the same uid reads it: $s (1 means one user for runner and agent exposes the ticket)"
export RPID=$rpid
# shellcheck disable=SC2016  # the namespace shell expands RPID
pv=$(as_uid 1000 unshare -Urnpf --mount-proc bash -c 'ls /proc | grep -qx "$RPID" && echo seen || echo hidden' 2>&1 | tail -1)
if [ "$pv" = hidden ]; then res B.pidns PASS "the runner's process is not visible from a PID namespace"; else res B.pidns FAIL "got $pv"; fi

# ---- (c) at run time, from a stock image, as a non-root user ----------------
if [ "$a1" = PASS ] || [ "$a2" = PASS ] || [ "$a3" = PASS ]; then res C.runtime PASS "set up at run time in a stock debian image, nothing baked"; else res C.runtime FAIL "no mechanism worked"; fi
if [ "$a3" = PASS ]; then res C.unprivileged PASS "works as one non-root user, the real job's shape"; else res C.unprivileged FAIL "only root-needing mechanisms, if any"; fi

# ---- (d) the downscoped storage token ---------------------------------------
tok=$(curl -s -m 5 -H 'Metadata-Flavor: Google' "$MD" | jq -r .access_token)
enc() { printf '%s' "$1" | jq -sRr @uri; }
put() { curl -s -o /dev/null -w '%{http_code}' -m 20 -X POST -H "Authorization: Bearer $1" --data-binary seed "https://storage.googleapis.com/upload/storage/v1/b/$BKT/o?uploadType=media&name=$(enc "$2")"; }
get() { curl -s -o /dev/null -w '%{http_code}' -m 20 -H "Authorization: Bearer $1" "https://storage.googleapis.com/storage/v1/b/$BKT/o/$(enc "$2")?alt=media"; }
lst() { curl -s -o /dev/null -w '%{http_code}' -m 20 -H "Authorization: Bearer $1" "https://storage.googleapis.com/storage/v1/b/$BKT/o?prefix=$(enc "$2")"; }

for p in runs locks tokens cache2; do
  put "$tok" "$p/repoB/seed" >/dev/null
  put "$tok" "$p/repoA2/seed" >/dev/null
done

cond=""
for p in runs locks tokens cache2; do
  cond="$cond${cond:+ || }resource.name.startsWith('projects/_/buckets/$BKT/objects/$p/repoA/') || api.getAttribute('storage.googleapis.com/objectListPrefix', '').startsWith('$p/repoA/')"
done
opts=$(jq -cn --arg b "//storage.googleapis.com/projects/_/buckets/$BKT" --arg c "$cond" \
  '{accessBoundary:{accessBoundaryRules:[{availableResource:$b,availablePermissions:["inRole:roles/storage.objectAdmin"],availabilityCondition:{expression:$c}}]}}')
dt=$(curl -s -m 20 -X POST https://sts.googleapis.com/v1/token \
  --data-urlencode grant_type=urn:ietf:params:oauth:grant-type:token-exchange \
  --data-urlencode requested_token_type=urn:ietf:params:oauth:token-type:access_token \
  --data-urlencode subject_token_type=urn:ietf:params:oauth:token-type:access_token \
  --data-urlencode "subject_token=$tok" --data-urlencode "options=$opts" | jq -r '.access_token // empty')
if [ -z "$dt" ]; then
  res D.mint FAIL "the security token service issued no downscoped token"
else
  res D.mint PASS "a Credential Access Boundary token was issued"
  want() { # want NAME GOT WANT
    if [ "$2" = "$3" ]; then res "D.$1" PASS "$2"; else res "D.$1" FAIL "got $2, want $3"; fi
  }
  for p in runs locks tokens cache2; do
    want "write-own-$p" "$(put "$dt" "$p/repoA/x")" 200
    want "read-own-$p" "$(get "$dt" "$p/repoA/x")" 200
    want "list-own-$p" "$(lst "$dt" "$p/repoA/")" 200
    want "list-other-$p" "$(lst "$dt" "$p/repoB/")" 403
    want "read-other-$p" "$(get "$dt" "$p/repoB/seed")" 403
    want "write-other-$p" "$(put "$dt" "$p/repoB/x")" 403
    want "sibling-prefix-$p" "$(get "$dt" "$p/repoA2/seed")" 403
  done
  want list-bucket-root "$(lst "$dt" "")" 403
  want list-runs-root "$(lst "$dt" "runs/")" 403
fi

curl -s -o /dev/null -m 20 -X POST -H "Authorization: Bearer $tok" --data-binary @"$R" "https://storage.googleapis.com/upload/storage/v1/b/$BKT/o?uploadType=media&name=spike/report.txt"
exit 0
PROBE

echo "creating the account, the bucket and the job in $project ($region)"
gcloud iam service-accounts create "$sa_id" --project "$project" --display-name "RS0 spike (throwaway)" >/dev/null
gcloud storage buckets create "gs://$bucket" --project "$project" --location "$region" --uniform-bucket-level-access >/dev/null
gcloud storage buckets add-iam-policy-binding "gs://$bucket" --project "$project" \
  --member "serviceAccount:$sa" --role roles/storage.objectAdmin >/dev/null

b64=$(base64 <"$scratch/probe.sh" | tr -d '\n')
printf 'PROBE_B64: "%s"\nBUCKET: "%s"\n' "$b64" "$bucket" >"$scratch/env.yaml"

# A fresh service account takes a moment to be usable as a job identity.
n=0
# shellcheck disable=SC2016  # the container expands the args, not this shell
until gcloud run jobs create "$job" --project "$project" --region "$region" \
  --image "$image" --service-account "$sa" --execution-environment gen2 \
  --max-retries 0 --task-timeout 900 --cpu 1 --memory 1Gi \
  --env-vars-file "$scratch/env.yaml" --command bash \
  --args='-c,echo "$PROBE_B64" | base64 -d >/tmp/probe.sh; bash /tmp/probe.sh' >/dev/null 2>"$scratch/create.err"; do
  n=$((n + 1))
  [ "$n" -lt 6 ] || { cat "$scratch/create.err" >&2; die "could not create the job"; }
  sleep 10
done

echo "running the probes (a few minutes)"
gcloud run jobs execute "$job" --project "$project" --region "$region" --wait >/dev/null 2>"$scratch/exec.err" ||
  { cat "$scratch/exec.err" >&2; echo "$prog: the execution ended badly; reading what it wrote anyway" >&2; }

if ! gcloud storage cat "gs://$bucket/spike/report.txt" --project "$project" >"$scratch/report.txt" 2>/dev/null; then
  die "the job wrote no report: see the execution's logs in the Cloud Run console for $job (rerun with --keep)"
fi

cat "$scratch/report.txt"
echo
pass() { grep -q "^RESULT $1 PASS" "$scratch/report.txt"; }
fails=$(grep -c '^RESULT D\..* FAIL' "$scratch/report.txt" || true)
status=0
{
  echo "## RS0 findings ($(date -u +%Y-%m-%d), project $project, gen2)"
  echo
  for id in A1.iptables-uid A2.route-uid A3.netns-unprivileged B.other-uid B.pidns C.runtime C.unprivileged D.mint; do
    if pass "$id"; then echo "- $id: works"; else echo "- $id: does not"; fi
  done
  echo "- downscoped-token probes failed: $fails"
} | tee "$scratch/summary.md"
{ pass A1.iptables-uid || pass A2.route-uid || pass A3.netns-unprivileged; } || status=1
pass C.runtime || status=1
pass B.other-uid || status=1
pass B.pidns || status=1
pass D.mint || status=1
[ "$fails" = 0 ] || status=1
cp "$scratch/report.txt" "./spike-rs0-report.txt"
echo "full report: ./spike-rs0-report.txt (paste it and the findings above into the PR)"
exit "$status"
