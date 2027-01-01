#!/usr/bin/env bash
# Check 1850 -- whether a Bitbucket access token may read who reviews a
# repository, and who can be picked from it (docs/followup-trust, D5531, U2, U6).
#
# YOU run it, before task T3 is built. It makes three GET requests to
# api.bitbucket.org and changes nothing. It prints counts and field names, never
# a person's name, an ID or the token.
#
# Usage: bash scripts/live-checks/check-1850-bitbucket-people.sh WORKSPACE/REPOSITORY
# It asks for the token, hidden. BB_TOKEN_FILE=<file> reads it from a file instead.
set -euo pipefail

stop() { echo "Check 1850 stopped: $1" >&2; exit 2; }

[ -z "${CLAUDECODE:-}" ] || stop "you run this, not a coding agent"
case $- in *x*) stop "this shell is tracing and would print the token: run set +x" ;; esac
repo=${1:-}
[[ $repo =~ ^[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+$ ]] || stop "name the repository: WORKSPACE/REPOSITORY"
for tool in curl jq; do command -v "$tool" >/dev/null || stop "$tool is not installed"; done

if [ -n "${BB_TOKEN_FILE:-}" ]; then
  [ -r "$BB_TOKEN_FILE" ] || stop "BB_TOKEN_FILE cannot be read"
  token=$(cat "$BB_TOKEN_FILE")
elif [ -t 0 ]; then
  read -rsp "Bitbucket access token (hidden): " token
  echo
else
  stop "no terminal to ask for the token: set BB_TOKEN_FILE"
fi
[[ $token =~ ^[A-Za-z0-9_=.+/-]+$ ]] || stop "that is not one access token"

out=$(mktemp)
trap 'rm -f "$out"' EXIT

# get PATH: the status, with the body in $out. The token goes over stdin, never
# onto a command line, and -q keeps a verbose ~/.curlrc from printing it.
get() {
  printf 'header = "Authorization: Bearer %s"\n' "$token" |
    curl -q -sS --max-time 30 -K - -o "$out" -w '%{http_code}' "https://api.bitbucket.org/2.0/$1" || echo " (no answer)"
}
facts() { jq -c "$1" "$out" 2>/dev/null || echo "not readable"; }

reviewers=$(get "repositories/$repo/effective-default-reviewers?pagelen=100")
echo "FACT reviewers: status $reviewers"
verdict=FAIL
why="this token may not read default reviewers"
if [ "$reviewers" = 200 ]; then
  echo "FACT reviewers: $(facts '{count: (.values|length), kinds: ([.values[].reviewer_type]|unique), user_fields: ([.values[].user|keys[]]|unique), more_pages: has("next")}')"
  if ! jq -e '(.values|length) > 0' "$out" >/dev/null 2>&1; then
    verdict=INCOMPLETE why="the repository has no default reviewer: add one and run it again"
  elif ! jq -e 'all(.values[].user; has("uuid"))' "$out" >/dev/null 2>&1; then
    why="a reviewer has no uuid"
  elif ! jq -e '([.values[].reviewer_type]|unique|length) > 1' "$out" >/dev/null 2>&1; then
    verdict=INCOMPLETE why="only one kind of reviewer: it needs one on the repository and another person on its project"
  else
    verdict=PASS why="both kinds of reviewer can be read"
  fi
elif [ "$reviewers" != 403 ] && [ "$reviewers" != 404 ]; then
  verdict=INCOMPLETE why="Bitbucket answered neither yes nor no: check the token, or wait a minute, and run it again"
fi

members=$(get "workspaces/${repo%%/*}/members?pagelen=10")
echo "FACT members: status $members"
[ "$members" != 200 ] || echo "FACT members: $(facts '{people: (.values|length), user_fields: ([.values[].user|keys[]]|unique)}')"

people=$(get "repositories/$repo/pullrequests?state=OPEN&state=MERGED&state=DECLINED&pagelen=10&sort=-created_on&fields=%2Bvalues.participants,%2Bvalues.reviewers")
echo "FACT people: status $people"
[ "$people" != 200 ] || echo "FACT people: $(facts '{pull_requests: (.values|length), author_fields: ([.values[].author // {}|keys[]]|unique), participants: ([.values[].participants[]?]|length), reviewers: ([.values[].reviewers[]?]|length)}')"

# A wrong name or token fails every read alike, and is not an answer about reviewers.
if [ "$verdict" = FAIL ] && [ "$reviewers" != 200 ] && [ "$people" != 200 ]; then
  verdict=INCOMPLETE why="the token cannot read this repository at all: check the name and the token"
fi

echo "Check 1850: $verdict -- $why"
[ "$verdict" = PASS ]
