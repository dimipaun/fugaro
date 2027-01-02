#!/usr/bin/env bash
# Tests for check-1850-bitbucket-people.sh against a fake curl: no network, no account.
set -euo pipefail
here=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
mkdir "$work/bin"
cat >"$work/bin/curl" <<'F'
#!/usr/bin/env bash
echo "$*" >>"$FAKE/calls"
[ "$1" = -q ] || exit 9
cat >/dev/null
while [ $# -gt 0 ]; do [ "$1" != -o ] || out=$2; url=$1; shift; done
case $url in
  *effective-default-reviewers*) n=reviewers ;; */members*) n=members ;; *) n=people ;;
esac
cat "$FAKE/$n.json" >"$out"
cat "$FAKE/$n.status"
F
chmod +x "$work/bin/curl"
printf 'not-a-real-value' >"$work/token"

failed=0
# run_case NAME WANT-TEXT WANT-CODE REVIEWERS-STATUS REVIEWERS-JSON [PEOPLE-STATUS]
run_case() {
  local fake=$work/$1 got code=0
  mkdir "$fake"
  printf '%s' "$4" >"$fake/reviewers.status"
  printf '%s' "$5" >"$fake/reviewers.json"
  printf 403 >"$fake/members.status"
  printf '{}' >"$fake/members.json"
  printf '%s' "${6:-200}" >"$fake/people.status"
  printf '{"values":[{"author":{"account_id":"a","display_name":"Ana Secret"},"participants":[{}],"reviewers":[]}]}' >"$fake/people.json"
  got=$(env -u CLAUDECODE FAKE="$fake" BB_TOKEN_FILE="$work/token" PATH="$work/bin:$PATH" \
    bash "$here/check-1850-bitbucket-people.sh" acme/app 2>&1) || code=$?
  if [[ $got != *"$2"* ]] || [ "$code" != "$3" ]; then
    echo "FAIL $1: exit $code: $got" >&2
    failed=1
  fi
  if [[ $got == *Secret* || $got == *not-a-real-value* ]] || grep -q not-a-real-value "$fake/calls"; then
    echo "FAIL $1: a name or the token was shown" >&2
    failed=1
  fi
}
r() { printf '{"reviewer_type":"%s","user":{"uuid":"u","display_name":"Mia Secret"}}' "$1"; }
run_case pass "Check 1850: PASS" 0 200 "{\"values\":[$(r repository),$(r project)]}"
run_case one-kind "INCOMPLETE -- only one kind" 1 200 "{\"values\":[$(r repository)]}"
run_case no-reviewer "INCOMPLETE -- the repository has no default reviewer" 1 200 '{"values":[]}'
run_case no-uuid "FAIL -- a reviewer has no uuid" 1 200 '{"values":[{"reviewer_type":"project","user":{}}]}'
run_case refused "Check 1850: FAIL" 1 403 '{}'
run_case wrong-name "INCOMPLETE -- the token cannot read this repository" 1 404 '{}' 404
run_case bad-token "INCOMPLETE -- Bitbucket answered neither" 1 401 '{}'

if CLAUDECODE=1 BB_TOKEN_FILE="$work/token" bash "$here/check-1850-bitbucket-people.sh" acme/app >/dev/null 2>&1; then
  echo "FAIL: it ran in an agent's session" >&2
  failed=1
fi
[ "$failed" = 0 ] && echo "ok: check-1850"
