#!/usr/bin/env bash
# Check 1870 (signing in without gcloud, live) — ONE script YOU run, on a computer
# that has no gcloud: a clean macOS account or Linux machine, never your own login.
#
# It signs in with an admin's link, launches one run, watches it past the 10 minutes
# a lent token lives, cancels it, and waits for an admin to remove the person: the
# refusal must come within 10 minutes of that.
# Usage:      bash scripts/live-checks/check1870.sh --checkout <a sandbox checkout> --link "<link>"
#               [--workflow <name>] [--base-ref main] [--dry-run]
#             --link is what `fugaro invite <email> --role operator` printed, on the
#             admin's own machine.
#             --dry-run prints the plan and calls NOTHING.
# Needs:      bash, mktemp, git, curl, python3, a browser, and a fugaro with `login`.
#             Linux: secret-tool. NO gcloud and no Google credentials file.
#             Knobs: CHECK_WAIT_SECONDS (default 7200), CHECK_POLL_SECONDS (60) and
#             CHECK_TOKEN_SECONDS (660: a lent token's life and a minute).
# Where:      a sandbox project only, from your own terminal.
# Costs:      one paid run, cancelled after about 15 minutes.
# Output:     a block ending `CHECK 1870 RESULT: PASS|FAIL|INCOMPLETE (exit N)`:
#             0 every row passed, 1 a row failed, 2 stopped, 3 a row not measured.
if [ -z "${BASH_VERSION:-}" ] || shopt -oq posix; then exec bash "$0" "$@"; fi
set -Eeuo pipefail
CHECK=1870
PLAN="[read]      curl: join.fugaro.dev/computer/ and the identity service's /assertion are deployed
[sign-in]   fugaro login <link>: your browser opens, and you sign in as the invited person
[read]      fugaro doctor --json: it names the project, the person and the role
[PAID RUN]  fugaro run: one shell call every half minute, for 20 minutes
[read]      fugaro watch --plain, one process, past a lent token's 10 minutes
[write]     fugaro cancel of that run
[ask]       an admin removes the person, on their own machine
[read]      fugaro runs ls until it is refused
[cleanup]   fugaro logout; stopped early, it prints the commands that undo the invitation"
here=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
. "$here/lib/test-selector.sh"

LINK="" WATCHER="" SIGNED_IN="" GOING="" EMAIL="" PROJECT="" INVITED="" ROLE=operator REMOVED=""
TOKEN_SECONDS=${CHECK_TOKEN_SECONDS:-660}
JOIN_PAGE=https://join.fugaro.dev
ASSERTION=https://fugaro-identity-nbpo4min6a-ul.a.run.app/assertion

revoke_line() { printf 'fugaro user revoke %q --role %s --scope project --project %s' "user:$INVITED" "$ROLE" "$PROJECT"; }

on_exit() {
  local status=$?
  set +e
  [ -z "$WATCHER" ] || kill "$WATCHER" 2>/dev/null
  if [ -n "$GOING" ]; then
    (cd "$CHECKOUT" && fugaro cancel "${RUN##*/}") >&2 || fact cleanup FAIL "still going: fugaro cancel ${RUN##*/}"
  fi
  if [ -n "$SIGNED_IN" ]; then
    fugaro logout --project "$PROJECT" >&2 || fact cleanup FAIL "the sign-out did not finish: fugaro logout --project $PROJECT"
  fi
  if [ -n "$INVITED" ] && [ -z "$REMOVED" ]; then
    say "the invitation and the role are still there. To undo them, run the undo lines on the ADMIN's machine"
    [ -n "$SIGNED_IN" ] || fact undo INFO "fugaro invite cancel $(printf '%q' "$INVITED") --project $PROJECT"
    fact undo INFO "$(revoke_line)"
  fi
  (exit "$status")
  finish
}
trap on_exit EXIT

USAGE="Usage: bash scripts/live-checks/check1870.sh --checkout <a sandbox checkout> --link \"<link>\" [--workflow <name>] [--base-ref <branch>] [--dry-run]"
while [ $# -gt 0 ]; do
  case "$1" in
  --checkout | --link | --workflow | --base-ref)
    [ $# -ge 2 ] || stop "$1 needs a value. $USAGE"
    case "$1" in
    --checkout) CHECKOUT=$2 ;;
    --link) LINK=$2 ;;
    --workflow) WORKFLOW=$2 ;;
    --base-ref) BASE_REF=$2 ;;
    esac
    shift 2
    ;;
  --dry-run) DRY_RUN=yes; shift ;;
  *) stop "unknown argument $1. $USAGE" ;;
  esac
done
dry_run
refuse_agent
case "$WAIT_SECONDS:$POLL_SECONDS:$TOKEN_SECONDS" in
*[!0-9:]* | :* | *: | *::* | 0:* | *:0 | *:0:*) stop "the CHECK_ knobs must be whole numbers of at least 1" ;;
esac
[ -n "$CHECKOUT" ] && [ -n "$LINK" ] || stop "--checkout and --link are needed. $USAGE"
[ -d "$CHECKOUT" ] || stop "--checkout names $CHECKOUT, and that is not a directory"
for t in mktemp git curl python3 fugaro; do command -v "$t" >/dev/null 2>&1 || stop "Check 1870 needs '$t' on PATH"; done
link=$(python3 - "$LINK" "$JOIN_PAGE/#" 2>/dev/null <<'PY'
import base64, json, re, sys
raw, base = sys.argv[1].strip(), sys.argv[2]
assert raw.startswith(base)
raw = raw[len(base):]
doc = json.loads(base64.urlsafe_b64decode(raw + "=" * (-len(raw) % 4)))
project, email, endpoint = doc["project_id"], doc["email"], doc["endpoint"]
assert re.fullmatch(r"[a-z0-9-]+", project) and re.fullmatch(r"[^\s|@]+@[^\s|@]+", email) and re.fullmatch(r"https://\S+", endpoint)
print(project, email, endpoint)
PY
) || stop "--link must be the whole $JOIN_PAGE link that fugaro invite printed"
read -r PROJECT INVITED endpoint <<<"$link"
# With any Google login here the check would prove nothing.
! command -v gcloud >/dev/null 2>&1 || stop "gcloud is on PATH: run this on a computer, or an account, that has none"
[ -z "${GOOGLE_APPLICATION_CREDENTIALS:-}" ] || stop "GOOGLE_APPLICATION_CREDENTIALS is set: unset it"
[ ! -e "${CLOUDSDK_CONFIG:-$HOME/.config/gcloud}/application_default_credentials.json" ] ||
  stop "gcloud's credentials file is here: run this on a computer, or an account, that has none"
SCRATCH=$(mktemp -d "${TMPDIR:-/tmp}/chk1870.XXXXXXXX")

origin=$(git -C "$CHECKOUT" remote get-url origin) || stop "$CHECKOUT has no origin remote"
git -C "$CHECKOUT" show "origin/$BASE_REF:fugaro.yaml" >"$SCRATCH/fugaro.yaml" 2>/dev/null || stop "origin/$BASE_REF of $CHECKOUT has no fugaro.yaml"
GCP=$(sed -n 's/^gcp_project: *["'"'"']\{0,1\}\([a-z0-9-]*\).*/\1/p' "$SCRATCH/fugaro.yaml")
[ -n "$GCP" ] || stop "origin/$BASE_REF's fugaro.yaml names no gcp_project"
named=$(sed -n 's/^project: *["'"'"']\{0,1\}\([a-z0-9-]*\).*/\1/p' "$SCRATCH/fugaro.yaml")
case "$(tr '[:upper:]' '[:lower:]' <<<"$named $GCP $origin $PROJECT $endpoint")" in
*belong* | *edge-devel-dimi* | *edgeappinc*) INVITED=""; stop "$PROJECT ($GCP, $origin) is not a sandbox: Check 1870 never runs there" ;;
esac
# No undo line for a project this check may not touch: the person may be a real teammate there.
[ "$named" = "$PROJECT" ] || { INVITED=""; stop "the link is for $PROJECT, and $CHECKOUT's project is ${named:-not named}: nothing was signed in"; }
fact target PASS "$PROJECT ($GCP), $origin, and no gcloud here"

curl -sS --max-time 20 -D "$SCRATCH/page" -o /dev/null "$JOIN_PAGE/computer/" || stop "$JOIN_PAGE/computer/ did not answer"
page=$(tr -d '\r' <"$SCRATCH/page")
policy=$(grep -i '^content-security-policy:' <<<"$page") || policy=""
read -r _ code _ <<<"$page"
case "${code:-}:$policy" in
200:*/assertion*) ;;
*) stop "the computer page is not deployed: docs/mobile-identity-pairing/join-page.md, \"The computer page\"" ;;
esac
curl -sS --max-time 20 -D "$SCRATCH/preflight" -o /dev/null -X OPTIONS -H "Origin: $JOIN_PAGE" \
  -H 'Access-Control-Request-Method: POST' "$ASSERTION" || stop "the identity service did not answer"
grep -qix "access-control-allow-origin: $JOIN_PAGE" <<<"$(tr -d '\r' <"$SCRATCH/preflight")" ||
  stop "the identity service does not take the computer page yet: docs/mobile-identity-pairing/join-page.md, step 6"
fact deployed PASS "the computer page and the identity service"

say "your browser opens: sign in as the invited person"
# Not in the checkout: a link names its own project.
fugaro login "$LINK" >&2 || stop "fugaro login did not finish: read what it printed above"
SIGNED_IN=yes
(cd "$CHECKOUT" && fugaro doctor --json) >"$SCRATCH/doctor.json" 2>/dev/null || [ $? = 1 ] || stop "\`fugaro doctor --json\` did not answer"
[ "$(jget "$SCRATCH/doctor.json" project.gcp_project)" = "$GCP" ] || stop "the link signed in to another project than $CHECKOUT's ($GCP)"
python3 - "$SCRATCH/doctor.json" >"$SCRATCH/sign-in" <<'PY'
import json, sys
doc = json.load(open(sys.argv[1]))
checks = doc.get("checks") or []
mine = next((c for c in checks if c.get("id") == "sign-in"), {})
print("yes" if mine.get("ok") else "no")
print(mine.get("problem") or "")
print(", ".join(c["id"] for c in checks if not c.get("ok") and "gcloud" in (c.get("problem") or "") + (c.get("fix") or "") and not c.get("audience") == "admin"))
PY
{ read -r ok; read -r who; read -r asks || :; } <"$SCRATCH/sign-in"
EMAIL=$(sed -n 's/^signed in to .* as \([^ ]*\) (operator).*/\1/p' <<<"$who")
role=$(sed -n 's/^signed in to .* as [^ ]* (\([a-z]*\)).*/\1/p' <<<"$who")
ROLE=${role:-$ROLE}
if [ "$ok" = yes ] && [ -n "$EMAIL" ]; then fact sign-in PASS "$who"; else fact sign-in FAIL "doctor says: ${who:-nothing about the sign-in}"; fi
if [ -z "$asks" ]; then fact no-gcloud PASS "doctor asks for no gcloud"; else fact no-gcloud FAIL "doctor asks for gcloud in: $asks"; fi
[ -n "$EMAIL" ] || stop "the person is not signed in as an operator: invite them with --role operator"

LIVE_CHECK_TASK="Run \`date -u >> check1870.txt; sleep 30\` forty times, each as its own shell call: never in a loop, in the background or two at once. Then commit check1870.txt. Change nothing else."
launch
GOING=yes
fact launch PASS "run $RUN, as $EMAIL"

(cd "$CHECKOUT" && exec fugaro watch --plain) >"$SCRATCH/watch" 2>"$SCRATCH/watch.err" </dev/null &
WATCHER=$!
say "watching it for ${TOKEN_SECONDS}s, longer than a lent token lives"
waited=0
while [ "$waited" -lt "$TOKEN_SECONDS" ] && kill -0 "$WATCHER" 2>/dev/null; do
  sleep "$POLL_SECONDS"
  waited=$((waited + POLL_SECONDS))
done
before=$(wc -c <"$SCRATCH/watch")
more=0
while [ "$more" -lt 5 ] && [ "$(wc -c <"$SCRATCH/watch")" = "$before" ] && kill -0 "$WATCHER" 2>/dev/null; do
  sleep "$POLL_SECONDS"
  more=$((more + 1))
done
(cd "$CHECKOUT" && fugaro runs show "$RUN" --json) >"$SCRATCH/show.json" 2>/dev/null || stop "run $RUN could not be read"
if ! kill -0 "$WATCHER" 2>/dev/null; then
  fact watch FAIL "fugaro watch ended by itself: $(tail -n 1 "$SCRATCH/watch.err" | head -c 200)"
elif [ "$(wc -c <"$SCRATCH/watch")" != "$before" ]; then
  fact watch PASS "one fugaro watch still prints frames after ${waited}s"
elif [ -n "$(jget "$SCRATCH/show.json" outcome)" ]; then
  fact watch UNVERIFIED "the run ended early, so nothing was left to print"
else
  fact watch FAIL "fugaro watch printed nothing new after ${waited}s, with the run still going"
fi
kill "$WATCHER" 2>/dev/null || :
WATCHER=""

if (cd "$CHECKOUT" && fugaro cancel "${RUN##*/}") >&2; then
  GOING=""
  fact cancel PASS "fugaro cancel took it"
else
  fact cancel FAIL "fugaro cancel did not finish"
fi

say "now, on the ADMIN's machine: $(revoke_line)"
say "waiting for the refusal here, at most ${WAIT_SECONDS}s: it comes within 10 minutes of that command"
waited=0
while (cd "$CHECKOUT" && fugaro runs ls --limit 1) >/dev/null 2>"$SCRATCH/refused" || ! grep -q 'fugaro login' "$SCRATCH/refused"; do
  [ "$waited" -lt "$WAIT_SECONDS" ] || stop "$EMAIL was not refused in ${WAIT_SECONDS}s: was the admin's command run?"
  sleep "$POLL_SECONDS"
  waited=$((waited + POLL_SECONDS))
done
REMOVED=yes
fact removed PASS "refused: $(head -n 1 "$SCRATCH/refused" | head -c 200)"
fact record INFO "compare the admin's revoke time with $(date -u +%H:%M:%SZ): at most 10 minutes, and one poll"
