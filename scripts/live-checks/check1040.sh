#!/usr/bin/env bash
# Check 1040 -- what Anthropic answers for a subscription account past its
# included usage with extra usage on: the HTTP status, the unified rate-limit
# headers and the billed class. Run by YOU.
#
# It settles D3852 of docs/credsrv-on-exhausted/reconciliation.md: `continue:<token>`
# (that work's task T6) is only worth writing if an account with extra usage on
# is SERVED rather than refused with a 429, and the headers the answer carries
# are what the credentials service would read. One POST /v1/messages on the
# account's own subscription token is the whole check; that the account is past
# its included usage with extra usage on is the state you arrange, not something
# this script can set.
#
# The token is read from CLAUDE_CODE_OAUTH_TOKEN only. It is never printed,
# logged or put on a command line: it reaches curl through a --config file
# (mode 0600, removed on exit) written by a shell builtin. No header value here
# is a credential: the unified headers are figures and instants.
#
# Usage:   export CLAUDE_CODE_OAUTH_TOKEN=...   # the account's subscription token
#          bash scripts/live-checks/check1040.sh [--model <id>]
#          bash scripts/live-checks/check1040.sh --help
# Needs:   bash, curl, mktemp.
# Costs:   ONE model call, made past the included usage: it spends the account's
#          extra usage. A cheap model is the default for that reason.
# Runs:    by YOU. No agent runs any step of it: the script refuses a coding
#          agent's session. Its test (check1040_test.sh) drives it against a fake
#          curl on PATH, with no network and no real token.
# Exit:    0 the call was served (2xx) or refused with a 429, and the answer read;
#          2 the check could not run (agent session, no token, a tool missing,
#          a bad argument, or curl could not reach the endpoint), or the answer
#          was neither a serve nor a 429 -- a 401, a 403, a 400 -- or carried an
#          overage-disabled-reason (no extra usage to spend), which says
#          nothing about D3852 and settles nothing.
set -Eeuo pipefail
{ set +x; } 2>/dev/null
unset BASH_XTRACEFD 2>/dev/null || true

PROG=${0##*/}
MESSAGES_URL=${CHECK1040_URL:-https://api.anthropic.com/v1/messages}
MODEL=${CHECK1040_MODEL:-claude-haiku-4-5-20251001}

die() {
  printf '%s: %s\n' "$PROG" "$*" >&2
  exit 2
}

usage() {
  cat <<'USAGE'
Check 1040 -- the answer Anthropic gives a subscription account past its
included usage with extra usage on. It makes ONE model call and prints the HTTP
status, every anthropic-ratelimit-unified-* header and the billed class.

Usage:
  export CLAUDE_CODE_OAUTH_TOKEN=...   # the account's subscription token
  bash scripts/live-checks/check1040.sh [--model <id>]
  bash scripts/live-checks/check1040.sh --help

It prints, one per line:
  check1040: HTTP status: <code>
  check1040: unified header: <name>: <value>   (one per header)
  check1040: billed class: extra|included|unknown (<why>)
  check1040: reading: <what the status says>

--model is any Anthropic model id (default claude-haiku-4-5-20251001, the
cheapest, since the call is billed). CHECK1040_URL overrides the endpoint. The
token is read from CLAUDE_CODE_OAUTH_TOKEN only and never printed.
USAGE
}

while [ $# -gt 0 ]; do
  case "$1" in
  --model)
    [ $# -ge 2 ] || die "--model needs a model id"
    MODEL=$2
    shift 2
    ;;
  --model=*)
    MODEL=${1#--model=}
    shift
    ;;
  -h | --help)
    usage
    exit 0
    ;;
  *) die "unknown argument: $1 (usage: check1040.sh [--model <id>], or --help)" ;;
  esac
done

for name in CLAUDECODE CLAUDE_CODE_ENTRYPOINT CLAUDE_CODE_REMOTE CURSOR_AGENT AI_AGENT; do
  if [ -n "${!name:-}" ]; then
    die "${name} is set, so this is a coding agent's session: Check 1040 is yours to run at your own terminal, and no agent runs any step of it"
  fi
done

[ -n "${CLAUDE_CODE_OAUTH_TOKEN:-}" ] || die "CLAUDE_CODE_OAUTH_TOKEN is not set: export the account's subscription token in this shell, then run this again"
for tool in curl mktemp; do
  command -v "$tool" >/dev/null 2>&1 || die "$tool is not on PATH, and this reads the answer with it"
done

umask 077
scratch=$(mktemp -d "${TMPDIR:-/tmp}/check1040.XXXXXX") || die "cannot make a scratch directory"
trap 'rm -rf "$scratch"' EXIT
cfg=$scratch/curl.cfg
hdrs=$scratch/headers
body=$scratch/body
printf 'header = "Authorization: Bearer %s"\n' "$CLAUDE_CODE_OAUTH_TOKEN" >"$cfg"
chmod 600 "$cfg"

# The body and headers are Claude Code's own shape, because `continue:` (T6)
# forwards Claude Code's calls: Anthropic is known to refuse or bill differently
# an OAuth subscription token on a request that does not look like the client's,
# and a check that read that refusal would have to be run again. The system
# prompt line is the one the gateway fixture carries (internal/gateway/
# route_test.go), and the beta list and x-app are what Check 90 recorded.
payload=$(printf '{"model":"%s","max_tokens":16,"system":[{"type":"text","text":"You are Claude Code."}],"messages":[{"role":"user","content":"Reply with the single word: ok"}]}' "$MODEL")

# The Authorization header travels only in the --config file, so the token never
# reaches argv (world-readable in ps). anthropic-version is the one Check 90
# proved mandatory; claude-code-20250219 and oauth-2025-04-20 are what a
# subscription token's Claude Code call carries.
status=$(curl -sS --config "$cfg" -D "$hdrs" -o "$body" -w '%{http_code}' \
  -X POST \
  -H 'content-type: application/json' \
  -H 'anthropic-version: 2023-06-01' \
  -H 'anthropic-beta: claude-code-20250219,oauth-2025-04-20' \
  -H 'x-app: cli' \
  --data "$payload" "$MESSAGES_URL" 2>"$scratch/curl.err") || status=000
if [ "$status" = 000 ]; then
  die "the call to $MESSAGES_URL could not be made: $(tr '\n\t' '  ' <"$scratch/curl.err" | tr -s ' ' | head -c 200). No answer was read, so nothing is settled"
fi

printf 'check1040: POST %s (model %s)\n' "$MESSAGES_URL" "$MODEL"
printf 'check1040: HTTP status: %s\n' "$status"

# Every unified header the answer carried, in the order it carried them. The
# value is a figure or an instant and never a credential.
n=0
while IFS= read -r line; do
  [ -n "$line" ] || continue
  n=$((n + 1))
  printf 'check1040: unified header: %s\n' "$line"
done < <(grep -iE '^anthropic-ratelimit-unified-' "$hdrs" 2>/dev/null | sed -e 's/\r$//' || true)
[ "$n" -gt 0 ] || printf 'check1040: unified header: (none -- the answer carried no anthropic-ratelimit-unified-* header)\n'

# unified_value prints the last value the answer carried for one unified header,
# or the empty string. `|| true` because a header the answer did not carry makes
# grep exit 1, which `set -o pipefail` would otherwise turn into an exit here.
unified_value() { # unified_value <name>
  grep -iE "^anthropic-ratelimit-unified-${1}:" "$hdrs" 2>/dev/null |
    tail -n 1 | sed -e 's/^[^:]*:[[:space:]]*//' -e 's/\r$//' -e 's/[[:space:]]*$//' || true
}

rep=$(unified_value representative-claim)
unified_status=$(unified_value status)
overage_status=$(unified_value overage-status)
case "$status" in 2??) served=yes ;; *) served=no ;; esac

# An overage-disabled-reason means the account had no extra usage to spend (off,
# or its spend cap reached), so the state the check needs was not arranged.
overage_off=$(unified_value overage-disabled-reason)
[ -z "$overage_off" ] || die "extra usage is not available ($overage_off): turn it on or raise its spend cap, then run again"

# The billed class is read from the status and the two status headers, and the
# overage evidence comes first: a served answer past the included usage still
# names the window it is past (five_hour or seven_day) as its representative
# claim, so that claim alone must never read as included. An overage status of
# allowed or allowed_warning is what says extra usage is being spent; a
# representative claim of overage is the fallback; and the headers disagreeing
# -- a served answer whose unified status is rejected with no overage active, or
# an overage claim whose own status is rejected -- is unknown and never a class.
if [ "$overage_status" = allowed ] || [ "$overage_status" = allowed_warning ]; then
  cls=extra
  why="the answer's overage status is ${overage_status}, so extra usage is being spent"
elif [ "$rep" = "overage" ]; then
  if [ "$overage_status" = rejected ]; then
    cls=unknown
    why="the answer's representative claim is overage and its overage status is rejected: the headers disagree, so read them above"
  else
    cls=extra
    why="the answer's representative claim is overage"
  fi
elif [ "$rep" = "five_hour" ] || [ "$rep" = "seven_day" ]; then
  if [ "$served" = yes ] && [ "$unified_status" = rejected ]; then
    cls=unknown
    why="the answer was served with unified status rejected and no overage active: the headers disagree, so read them above"
  else
    cls=included
    why="the answer's representative claim is ${rep}"
  fi
else
  cls=unknown
  why="the answer names no representative claim and no overage status this reads: read the headers above"
fi
printf 'check1040: billed class: %s (%s)\n' "$cls" "$why"

case "$status" in
2??) reading="the call was served; whether the account was really past its included usage is the state you arranged" ;;
429) reading="the call was refused with 429 even with extra usage on: the unified headers above are what a usage limit carries" ;;
*)
  # A status that is neither a serve nor a 429 says nothing about D3852: a 401
  # or 403 is the token refused (or not authorized for this call's shape) and a
  # 400 is usually a bad --model id. Recording it as PASSED would unblock T6 on
  # a non-result, so the check stops here.
  die "the call answered $status, neither a serve nor a 429: nothing is settled. A 401 or 403 is the token refused; a 400 is a bad --model id"
  ;;
esac
printf 'check1040: reading: %s\n' "$reading"
