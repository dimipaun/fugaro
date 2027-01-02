#!/usr/bin/env bash
# scripts/release-canary.sh — after a tag, prove the released CLI still runs:
# its `fugaro update` brings the sandbox installation to the release, and one
# run launched there has to end `ready`. It gates nothing; a red canary means a
# hotfix is due before `belong` upgrades (D3641, D3643).
#
#   scripts/release-canary.sh vX.Y.Z
#
# The release's archive and checksums.txt are downloaded with `gh release
# download`, and the archive is refused unless its sha256 is the one
# checksums.txt lists: integrity, not provenance (O5). That archive's own CLI
# then runs `fugaro update --project …` with no terminal and no --json (F33,
# F35), and the canary is red unless it exits 0 and `fugaro doctor --project …
# --json` confirms it acted on the sandbox and ran the release's own build.
#
# What this does NOT check is the installation's version stamp: doctor --json's
# release.tag is the running binary's build tag, not the project's
# config/policy/required_cli node, so it cannot tell whether the update raised
# the stamp. That read is deferred (CN1's Deferred line, reconciliation U6); the
# check below is the binary's identity, not the installation's stamp. A brief
# whose first line is
# `# Task: release canary vX.Y.Z` is launched on dimipaun/fugaro-rehearsal (no
# --total-timeout: the repository's own timeouts.total is the bound), the wait
# reads the run BY ID with `fugaro runs show` for at most CANARY_TIMEOUT_MINUTES
# (default 45) and `fugaro cancel`s it when the bound passes, and the canary is
# green only when the run's outcome is `ready`. The run's pull request is closed
# either way, and a per-tag record a later call reuses when green is written at
# $XDG_STATE_HOME/fugaro/release-canary/vX.Y.Z, and every call's output is kept
# in vX.Y.Z.logs beside it.
#
# Every call of gh and of the released CLI is bounded: ten minutes, then it is
# killed. `fugaro update` gets 90 minutes and is never killed -- the CLI answers
# a signal by killing Terraform, mid-apply or not -- so past that the canary is
# red and leaves it running.
#
# It acts on the sandbox and nothing else: FUGARO_CANARY_PROJECT (default
# sandbox) has to name a project config whose gcp_project is fugaro-sandbox (an
# allow-list, not scripts/belong.sh's names — the owner's own `fugaro-dev` would
# pass those), every call names --project, and it runs in a fresh temporary
# directory so no checkout of this repository selects a project or a branch. The
# launch alone runs in a fresh clone of the rehearsal repository: its
# fugaro.yaml is then read from the clone, with no credential, which an agent's
# session is otherwise refused.
#
# It refuses no session (the owner's ruling of 2026-11-19) and launches one real,
# billable run on the sandbox. Needs bash, git, gh (authenticated), mktemp, tar, jq,
# uname, date and sha256sum (or shasum).
# Env: FUGARO_CANARY_PROJECT the sandbox project (default sandbox),
# CANARY_TIMEOUT_MINUTES the wait's bound (default 45), and the tests' own
# CANARY_TIMEOUT_SECONDS, CANARY_POLL_SECONDS, CANARY_UPDATE_TIMEOUT_SECONDS and
# CANARY_CALL_TIMEOUT_SECONDS (the real bounds are too long).
set -eu

prog=${0##*/}
release_repo=dimipaun/fugaro
target_repo=dimipaun/fugaro-rehearsal
sandbox_gcp_project=fugaro-sandbox

die() {
  printf '%s: %s\n' "$prog" "$*" >&2
  exit 1
}

usage() {
  cat >&2 <<EOF
usage: $prog vX.Y.Z   # canary the released CLI on the sandbox, after the tag
EOF
}

project=${FUGARO_CANARY_PROJECT:-sandbox}

tag=${1:-}
[ "$#" -le 1 ] || { usage; die "it takes the tag and nothing else (it was given $# arguments)"; }
if [ -z "$tag" ]; then
  usage
  die "no tag: it is the released vX.Y.Z to canary"
fi
if ! [[ $tag =~ ^v(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$ ]]; then
  die "'$tag' is not a strict vX.Y.Z: this canaries the CLI stream's releases (a console release is console-vX.Y.Z, each with its own path)"
fi
version=${tag#v}

# The sandbox and nothing else. The project config is read directly, before any
# CLI runs, so a project this machine must never touch is refused before the
# release is even downloaded.
config=${XDG_CONFIG_HOME:-$HOME/.config}/fugaro/projects/$project.yaml
[ -f "$config" ] || die "no project config at $config: FUGARO_CANARY_PROJECT names '$project', and this canaries a project this machine has a config for. Create the sandbox installation first (docs/gcp-live-checklist.md, Check 990)"
gcp=$(sed -n "s/^gcp_project:[[:space:]]*//p" "$config" | head -n1 | tr -d "\"'" | sed 's/[[:space:]]*$//')
if [ "$gcp" != "$sandbox_gcp_project" ]; then
  die "project '$project' (config $config) names gcp_project '${gcp:-none}', not $sandbox_gcp_project: this canaries the sandbox and nothing else"
fi

state_dir=${XDG_STATE_HOME:-$HOME/.local/state}/fugaro/release-canary
record=$state_dir/$tag
logs=$record.logs

# write_record VERDICT replaces the per-tag record: written beside its own path
# and moved into place, so a reader never sees half of one.
write_record() {
  mkdir -p "$state_dir"
  printf '%s\n' "$1" >"$record.$$"
  mv "$record.$$" "$record"
}

# red writes the record red and ends the canary with one line.
red() {
  write_record red
  die "$*"
}

# A green record for this very tag is the whole of what a rerun needs, so a
# second call (a rerun of verify-release.sh) downloads and runs nothing again:
# the run is billable and it already happened for this tag.
if [ -f "$record" ] && [ "$(head -n1 "$record")" = green ]; then
  printf '%s: %s is already canaried green (%s); not running it again\n' "$prog" "$tag" "$record"
  exit 0
fi

timeout_seconds=${CANARY_TIMEOUT_SECONDS:-}
if [ -z "$timeout_seconds" ]; then
  minutes=${CANARY_TIMEOUT_MINUTES:-45}
  case $minutes in '' | *[!0-9]*) die "CANARY_TIMEOUT_MINUTES wants a whole number of minutes, at least 1; got '$minutes'" ;; esac
  [ "$minutes" -ge 1 ] || die "CANARY_TIMEOUT_MINUTES wants a whole number of minutes, at least 1; got '$minutes'"
  timeout_seconds=$((minutes * 60))
fi
poll_seconds=${CANARY_POLL_SECONDS:-15}
update_seconds=${CANARY_UPDATE_TIMEOUT_SECONDS:-5400}
call_seconds=${CANARY_CALL_TIMEOUT_SECONDS:-600}

# bounded SECONDS CMD... is CMD's status, or 124 when it is still running after
# SECONDS (macOS has no timeout). It is then killed, unless on_timeout=leave.
bounded() {
  local end=$((SECONDS + $1)) pid
  shift
  "$@" </dev/null &
  pid=$!
  while kill -0 "$pid" 2>/dev/null; do
    if [ "$SECONDS" -ge "$end" ]; then
      [ "${on_timeout:-kill}" = kill ] || return 124
      kill "$pid" 2>/dev/null || true
      sleep 2
      kill -9 "$pid" 2>/dev/null || true
      wait "$pid" 2>/dev/null || true
      return 124
    fi
    sleep 0.2
  done
  wait "$pid"
}

for tool in git gh jq tar awk sed tr head uname date mktemp; do
  command -v "$tool" >/dev/null 2>&1 || die "$tool is not on PATH, and this canary needs it"
done
if command -v sha256sum >/dev/null 2>&1; then
  sha256() { sha256sum "$1" | awk '{print $1}'; }
elif command -v shasum >/dev/null 2>&1; then
  sha256() { shasum -a 256 "$1" | awk '{print $1}'; }
else
  die "neither sha256sum nor shasum is on PATH, and the archive is checked against the release's checksums.txt"
fi

os=$(uname -s | tr '[:upper:]' '[:lower:]')
case $os in
linux | darwin) ;;
*) die "unsupported OS '$os': releases are built for linux and darwin" ;;
esac
arch=$(uname -m)
case $arch in
x86_64 | amd64) arch=amd64 ;;
arm64 | aarch64) arch=arm64 ;;
*) die "unsupported architecture '$arch': releases are built for amd64 and arm64" ;;
esac
archive=fugaro_${version}_${os}_${arch}.tar.gz

# A fresh temporary directory, so no checkout of this repository is in force and
# no fugaro.yaml selects a project or a branch for a call that names none.
scratch=$(mktemp -d)
keep_scratch=""
trap '[ -n "$keep_scratch" ] || rm -rf "$scratch"' EXIT
cd "$scratch"
# Outside the scratch directory, so what a message names is still there to read.
mkdir -p "$logs"

bounded "$call_seconds" gh release download "$tag" -R "$release_repo" -p "$archive" -p checksums.txt -D "$scratch" \
  || die "gh release download $tag -R $release_repo failed: the release's $archive and checksums.txt are what this canary is made of"
[ -f "$scratch/$archive" ] || die "the release of $tag carries no $archive"
[ -f "$scratch/checksums.txt" ] || die "the release of $tag carries no checksums.txt"

# The line for this archive, its name second and possibly marked binary (*name).
want=$(awk -v f="$archive" '{n=$2; sub(/^\*/, "", n); if (n == f) {print $1; exit}}' "$scratch/checksums.txt")
[ -n "$want" ] || die "checksums.txt of $tag lists no sha256 for $archive: the archive cannot be vouched for, so it is not run"
got=$(sha256 "$scratch/$archive")
if [ "$got" != "$want" ]; then
  die "the sha256 of $archive is $got, not the $want checksums.txt lists: the archive is not the release's, so it is not run"
fi

tar -xzf "$scratch/$archive" -C "$scratch" || die "extracting $archive failed"
fugaro=$scratch/fugaro
[ -f "$fugaro" ] || die "$archive carries no fugaro binary"
chmod +x "$fugaro"

# The update runs with no terminal (stdin closed) and no --json: --json turns
# the managed gate's stand-in off for a session nobody is at (F35), and the unit
# stage refuses a binary outside the stable install path (this one is under the
# temporary directory), so a downloaded CLI's update touches none of the
# machine's own wiring (F33).
update_status=0
on_timeout=leave bounded "$update_seconds" "$fugaro" update --project "$project" >"$logs/update.out" 2>&1 || update_status=$?
if [ "$update_status" = 124 ]; then
  keep_scratch=1
  red "fugaro update --project $project still runs after ${update_seconds}s and was NOT killed (Terraform may be mid-apply): let it end before a rerun; output: $logs/update.out"
fi
if [ "$update_status" != 0 ]; then
  red "fugaro update --project $project exited $update_status (output: $logs/update.out): $tag is not canaried green"
fi

# doctor answers the two things this canary can hold the update to: that it
# acted on the sandbox project, and that the binary it ran is the release's own
# build (doctor --json's release.tag is the running binary's build tag). It is
# red on either, whatever doctor's exit status (a warning is not this canary's
# question).
#
# The project's required-CLI stamp is NOT read: doctor --json does not report
# config/policy/required_cli, so nothing here tells whether the update raised
# it. That read is deferred (CN1's Deferred line, reconciliation U6).
doctor_status=0
bounded "$call_seconds" "$fugaro" doctor --project "$project" --json >"$logs/doctor.json" 2>"$logs/doctor.err" || doctor_status=$?
if [ "$doctor_status" = 124 ]; then
  red "fugaro doctor --project $project did not end within ${call_seconds}s (output: $logs/doctor.err): $tag is not canaried green"
fi
doc_gcp=$(jq -r '.project.gcp_project // empty' "$logs/doctor.json" 2>/dev/null || true)
doc_tag=$(jq -r '.release.tag // empty' "$logs/doctor.json" 2>/dev/null || true)
if [ "$doc_gcp" != "$sandbox_gcp_project" ]; then
  red "fugaro doctor --project $project did not name the sandbox (gcp_project '${doc_gcp:-none}'): the update did not act on the installation this canary is for"
fi
if [ "$doc_tag" != "$tag" ]; then
  red "fugaro doctor --project $project reports this CLI's release as '${doc_tag:-none}', not $tag: the downloaded binary is not the release's build"
fi

brief=$scratch/brief.md
{
  printf '# Task: release canary %s\n\n' "$tag"
  printf 'This is the release canary for %s: make one small, trivial change to this repository with its test, then open a pull request.\n' "$tag"
} >"$brief"

bounded "$call_seconds" gh repo clone "$target_repo" "$scratch/rehearsal" >"$logs/clone.out" 2>&1 \
  || die "gh repo clone $target_repo failed (output: $logs/clone.out): no canary run was launched"
cd "$scratch/rehearsal"

launch_status=0
bounded "$call_seconds" "$fugaro" run --project "$project" --repo "$target_repo" --task-file "$brief" --json >"$logs/run.json" 2>"$logs/run.err" || launch_status=$?
if [ "$launch_status" = 124 ]; then
  red "fugaro run did not end within ${call_seconds}s; a run may be launched, check fugaro runs ls --project $project (output: $logs/run.err)"
fi
if [ "$launch_status" != 0 ]; then
  red "fugaro run --project $project --repo $target_repo exited $launch_status (output: $logs/run.err): no canary run was launched"
fi
run_id=$(jq -r '.run_id // empty' "$logs/run.json" 2>/dev/null || true)
[ -n "$run_id" ] || red "the launch of $tag on $target_repo answered without a run id (output: $logs/run.json)"

# The wait reads the run by id (RS1), never a listing, and every read is bounded:
# a run that dies at bootstrap ends as red within the bound and never hangs.
deadline=$(($(date +%s) + timeout_seconds))
status=""
outcome=""
pr=""
timed_out=0
while :; do
  show_status=0
  bounded "$call_seconds" "$fugaro" runs show "$run_id" --project "$project" --repo "$target_repo" --json >"$logs/show.json" 2>"$logs/show.err" || show_status=$?
  if [ "$show_status" = 0 ]; then
    status=$(jq -r '.status // empty' "$logs/show.json" 2>/dev/null || true)
    outcome=$(jq -r '.outcome // empty' "$logs/show.json" 2>/dev/null || true)
    pr=$(jq -r '.pr // empty' "$logs/show.json" 2>/dev/null || true)
  fi
  if [ -n "$outcome" ]; then break; fi
  case $status in
  "" | pending | launching | unlaunched | running) ;;
  *) break ;;
  esac
  if [ "$(date +%s)" -ge "$deadline" ]; then
    timed_out=1
    break
  fi
  sleep "$poll_seconds"
done

if [ "$timed_out" = 1 ]; then
  # cancel takes no --repo: <repo-slug>/<run-id> names the run. It lets the runner open a
  # draft PR first, so the run is read again for it.
  cancel_ref=$(jq -r '.run // empty' "$logs/show.json" 2>/dev/null || true)
  bounded "$call_seconds" "$fugaro" cancel "${cancel_ref:-$run_id}" --project "$project" >"$logs/cancel.out" 2>&1 \
    || printf '%s: could not cancel %s: see %s\n' "$prog" "$run_id" "$logs/cancel.out" >&2
  bounded "$call_seconds" "$fugaro" runs show "$run_id" --project "$project" --repo "$target_repo" --json >"$logs/show.json" 2>"$logs/show.err" || true
  pr=$(jq -r '.pr // empty' "$logs/show.json" 2>/dev/null || true)
fi

# The pull request is closed either way: the canary only proves the run, and the
# rehearsal repository is left clean.
if [ -n "$pr" ] && [ "$pr" != 0 ] && [ "$pr" != null ]; then
  bounded "$call_seconds" gh pr close "$pr" -R "$target_repo" --delete-branch >"$logs/prclose.out" 2>&1 \
    || printf '%s: could not close the pull request %s of run %s: see %s\n' "$prog" "$pr" "$run_id" "$logs/prclose.out" >&2
fi

if [ "$outcome" = ready ]; then
  write_record green
  printf '%s: %s is green: its update of %s exited 0, and the canary run %s ended ready\n' "$prog" "$tag" "$project" "$run_id"
  exit 0
fi
if [ "$timed_out" = 1 ]; then
  red "the canary run $run_id did not end within ${timeout_seconds}s (status '${status:-unknown}') and was cancelled: $tag is not canaried green"
fi
red "the canary run $run_id ended '${status:-unknown}'${outcome:+ (outcome $outcome)}, not ready: $tag is not canaried green"
