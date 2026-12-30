#!/usr/bin/env bash
# Check 1820 (`fugaro update` renames the profiles, live) — ONE script YOU run. It
# settles U2 of docs/rename-profile: how long the credentials service refuses calls
# while the policy moves, and whether a run in flight outlives it.
#
# On 0.52.0 it adds a job shape and a template named check1820 and starts a run that
# calls its model every half minute. It then runs `brew upgrade` and `fugaro update`
# twice, reads what was renamed, and runs once on a branch whose fugaro.yaml sets
# both. It removes the job shape, the template and its branches, and reads that they went.
# Usage:      sh scripts/live-checks/check1820.sh [--checkout <a sandbox checkout>]
#               [--workflow <name>] [--base-ref main] [--dry-run]
#             --checkout defaults to ../fugarosandbox2 beside this repository.
#             --dry-run prints the plan and calls NOTHING.
# Needs:      bash, mktemp, git, python3, perl, brew, gcloud, and fugaro 0.52.0
#             installed by brew. Knobs: CHECK_WAIT_SECONDS (default 7200) and
#             CHECK_POLL_SECONDS (60).
# Where:      project `sandbox` only, from your own terminal. The upgraded CLI is this
#             machine's: every other project needs its own `fugaro update` after it.
# Costs:      two paid runs, one before the update and one after it.
# Output:     a block ending `CHECK 1820 RESULT: PASS|FAIL|INCOMPLETE (exit N)`:
#             0 every row passed, 1 a row failed, 2 stopped, 3 a row not measured.
if [ -z "${BASH_VERSION:-}" ] || shopt -oq posix; then exec bash "$0" "$@"; fi
set -Eeuo pipefail
CHECK=1820
PLAN="[read]      fugaro doctor --json, git: refuses every project but sandbox
[write]     fugaro project profile add, settings set, update: job shape and template check1820, on 0.52.0
[PAID RUN]  fugaro run on a branch check1820-<stamp>-before: a model call every half minute
[write]     brew upgrade dimipaun/tap/fugaro: every project of this machine then needs its fugaro update
[write]     fugaro update, timed: when the policy is raised, and when the credentials service has moved
[read]      gcloud storage cat, objects describe: the published names
[write]     fugaro update again: it must publish nothing
[read]      gcloud logging read: the calls of that run that were refused
[PAID RUN]  fugaro run on a branch check1820-<stamp>-after that sets template and job_shape
[cleanup]   fugaro project job-shape rm, the template out of sandbox.repos.yaml, update, git push --delete of the branches"
here=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
. "$here/lib/test-selector.sh"

SANDBOX="" STAMP="" PROBE="" LAUNCHED="" ENDED="" WATCHER=""
ADDING=""   # set before the first write: from then on there is something to restore
NAMES=old   # the names this CLI reads: old, moving (upgraded, not updated) or new
ON_SHAPE="" # a run may be going on the job of the shape

in_sandbox() { (cd "$SANDBOX" && fugaro "$@"); }
cli() { fugaro version | head -n 1; }
# drop_template: takes the check1820 block, and a parent it leaves empty, out of the
# repo settings. No fugaro command removes a template.
drop_template() {
  [ -f "$REPOS_FILE" ] || return 0
  python3 - "$REPOS_FILE" <<'PY'
import re, sys
lines = open(sys.argv[1], encoding="utf-8", newline="").read().splitlines(keepends=True)
out, i = [], 0
while i < len(lines):
    if not re.match(r"(profiles|templates):\s*(#.*)?$", lines[i]):
        out.append(lines[i])
        i += 1
        continue
    end = i + 1
    while end < len(lines) and re.match(r"[ \t#\r\n]", lines[end]):
        end += 1
    kept, depth = [], None
    for line in lines[i + 1:end]:
        indent = len(line) - len(line.lstrip(" "))
        if depth is not None and line.strip() and indent <= depth:
            depth = None
        if depth is None and re.match(r" +check1820:", line):
            depth = indent
        if depth is None or not line.strip():
            kept.append(line)
    if kept == lines[i + 1:end] or any(line.strip() for line in kept):
        out.append(lines[i])
    out += kept
    i = end
open(sys.argv[1], "w", encoding="utf-8", newline="").write("".join(out))
PY
}
# left_behind: what still names check1820, or could not be read. Nothing: all is gone.
left_behind() {
  local f
  for f in "$CONFIG_FILE" "$REPOS_FILE"; do
    ! grep -qs '^ *check1820:' "$f" || printf '%s; ' "$f"
  done
  if ! in_sandbox project policy show --project sandbox --json >"$SCRATCH/left" 2>/dev/null; then
    printf 'the policy (unread); '
  elif grep -q check1820 "$SCRATCH/left"; then printf 'the policy; '; fi
  for f in project-config project-repos; do
    if ! gcloud storage cat "gs://fugaro-runs-$GCP/fugaro/$f.yaml" --project="$GCP" >"$SCRATCH/left" 2>/dev/null; then
      printf '%s.yaml (unread); ' "$f"
    elif grep -q '^ *check1820:' "$SCRATCH/left"; then printf '%s.yaml; ' "$f"; fi
  done
  if ! gcloud run jobs list --project="$GCP" --region="$REGION" --format='value(metadata.name)' >"$SCRATCH/left" 2>/dev/null; then
    printf 'the jobs (unread); '
  elif grep -q '^fugaro-p-check1820-' "$SCRATCH/left"; then printf 'the job; '; fi
}
restore_settings() {
  local rm="project job-shape rm check1820" left="the job shape and the template check1820"
  [ -n "$ADDING" ] || return 0
  # An upgrade that failed or was interrupted may have left the old CLI in place.
  [ "$NAMES" != moving ] || [ "$(cli)" != "$OLD_CLI" ] || NAMES=old
  [ "$NAMES" != old ] || rm=${rm/job-shape/profile}
  if [ "$NAMES" != moving ] && [ -z "$ON_SHAPE" ]; then
    say "removing the job shape and the template check1820"
    # Unquoted on purpose: no word of it holds a space.
    ! grep -qs '^ *check1820:' "$CONFIG_FILE" || in_sandbox $rm >&2
    drop_template
    in_sandbox update --project sandbox >&2
    left=$(left_behind)
    if [ -n "$left" ]; then
      # An update keeps a job whose last execution is still ending.
      sleep "$POLL_SECONDS"
      in_sandbox update --project sandbox >&2
      left=$(left_behind)
    fi
    [ -n "$left" ] || { fact restore PASS "no check1820 is left in the config, the policy, the documents or the jobs"; return 0; }
  fi
  fact restore FAIL "left behind: ${left%; }"
  [ "$NAMES" != moving ] || fact restore INFO "first: fugaro update --project sandbox"
  [ -z "$ON_SHAPE" ] || fact restore INFO "first wait for ${RUN:-the run just launched (fugaro runs ls)} to end"
  fact restore INFO "in $SANDBOX: fugaro $rm"
  fact restore INFO "delete the check1820 block under profiles or templates in $REPOS_FILE"
  fact restore INFO "then: fugaro update --project sandbox"
}
cleanup() {
  local b
  [ -z "$WATCHER" ] || kill "$WATCHER" 2>/dev/null
  [ -n "$STAMP" ] || return 0
  for b in before after; do
    git -C "$SANDBOX" worktree remove --force "$SCRATCH/$b" >/dev/null 2>&1
    git -C "$SANDBOX" branch -D "check1820-$STAMP-$b" >/dev/null 2>&1
  done
  if [ -n "$LAUNCHED" ]; then
    fact cleanup INFO "a run may still be going: when it ends, delete $PROBE and its own branch on origin"
  else
    ENDED="$ENDED $PROBE"
  fi
  for b in $ENDED; do
    git -C "$SANDBOX" ls-remote --exit-code --heads origin "$b" >/dev/null 2>&1 || continue
    git -C "$SANDBOX" push -q origin --delete "$b" >/dev/null 2>&1 ||
      fact cleanup FAIL "still on origin: git -C $SANDBOX push origin --delete $b"
  done
  restore_settings
}
on_exit() {
  local status=$?
  set +e
  cleanup
  (exit "$status")
  finish
}
trap on_exit EXIT

ANY_REPO=yes
CHECKOUT=$here/../../../fugarosandbox2
begin "$@"
for t in perl brew; do command -v "$t" >/dev/null 2>&1 || stop "Check 1820 needs '$t' on PATH"; done
[ "$(jget "$SCRATCH/doctor.json" project.name)" = sandbox ] || stop "$CHECKOUT is not in project sandbox: Check $CHECK runs only there"
REGION=$(jget "$SCRATCH/doctor.json" project.region)
[ -n "$REGION" ] || stop "\`fugaro doctor --json\` named no region"
# The owner's shell may name another project: every call below is the sandbox's.
export FUGARO_PROJECT=sandbox

SANDBOX=$(cd "$CHECKOUT" && pwd) MAIN_REF=$BASE_REF
OLD_CLI=$(cli)
case "${XDG_CONFIG_HOME:-}" in /*) PROJECTS=$XDG_CONFIG_HOME ;; *) PROJECTS=$HOME/.config ;; esac
PROJECTS=$PROJECTS/fugaro/projects
CONFIG_FILE=$PROJECTS/sandbox.yaml REPOS_FILE=$PROJECTS/sandbox.repos.yaml
[ -f "$CONFIG_FILE" ] || stop "there is no $CONFIG_FILE: this check edits the config of project sandbox there"
! grep -qs '^ *check1820:' "$CONFIG_FILE" "$REPOS_FILE" ||
  stop "check1820 is already in $PROJECTS: remove what an earlier run left, then fugaro update"
in_sandbox project profile ls >/dev/null 2>&1 ||
  stop "$OLD_CLI already has the new names: this check starts from fugaro 0.52.0"
git -C "$SANDBOX" fetch -q origin "$MAIN_REF" || stop "origin/$MAIN_REF of $SANDBOX could not be fetched"
git -C "$SANDBOX" show "origin/$MAIN_REF:fugaro.yaml" >"$SCRATCH/main.yaml"
! grep -qE '^ *(job_)?profile:' "$SCRATCH/main.yaml" ||
  stop "origin/$MAIN_REF's fugaro.yaml sets profile or job_profile: use a sandbox repository that sets neither"
# A project the file names wins over FUGARO_PROJECT, and the runs launch from this branch.
named=$(sed -n 's/^project: *["'"'"']\{0,1\}\([a-z0-9-]*\).*/\1/p' "$SCRATCH/main.yaml")
[ "${named:-sandbox}" = sandbox ] || stop "origin/$MAIN_REF is in project $named: Check $CHECK runs only on sandbox"
STAMP=$(date -u +%Y%m%d-%H%M%S)

# probe WHICH PERL PATTERN: pushes a branch off main whose fugaro.yaml PERL edited.
probe() {
  local wt=$SCRATCH/$1 b=check1820-$STAMP-$1
  git -C "$SANDBOX" worktree add -q -b "$b" "$wt" "origin/$MAIN_REF" || stop "no worktree of $SANDBOX could be made"
  PROBE=$b
  W=$WORKFLOW perl -0777 -pi -e "$2" "$wt/fugaro.yaml"
  grep -q "$3" "$wt/fugaro.yaml" || stop "origin/$MAIN_REF's fugaro.yaml is not laid out as this check edits it ($1)"
  git -C "$wt" commit -qam "Check 1820 $1" && git -C "$wt" push -q origin "$b" || stop "the branch $b could not be pushed"
  CHECKOUT=$wt BASE_REF=$b
}
# end_probe: waits for the run on $PROBE, whose two branches can then go.
end_probe() {
  finish_run
  ENDED="$ENDED $PROBE $(jget "$SCRATCH/launch.json" branch)"
  PROBE="" LAUNCHED="" ON_SHAPE=""
  OUTCOME=$(jget "$SCRATCH/show.json" outcome)
}
ended_well() { case "$OUTCOME" in ready | draft) ;; *) return 1 ;; esac; }
service() { # the credentials service's image, its newest revision and the one that serves
  gcloud run services describe fugaro-credentials --project="$GCP" --region="$REGION" \
    --format='value(spec.template.spec.containers[0].image,status.latestCreatedRevisionName,status.latestReadyRevisionName)' </dev/null 2>/dev/null
}

say "this upgrades fugaro for every project on this machine: each other one is refused until its own fugaro update"
say "on $OLD_CLI: adding the job shape and the template check1820"
ADDING=yes
in_sandbox project profile add check1820 --cpu 2 --memory 4Gi >&2 || stop "the job shape check1820 could not be added on $OLD_CLI"
in_sandbox settings set layer.profiles.check1820.description "Check 1820" --layer project --project sandbox >&2 ||
  stop "the template check1820 could not be added on $OLD_CLI"
in_sandbox update --project sandbox >&2 || stop "fugaro update on $OLD_CLI did not finish: read what it left above"

# The sandbox gives a run 20 minutes, less than the updates may take.
probe before 's/^( +)timeouts: \{.*\}/$1timeouts: { total: 75m, stage: 60m, verify: 5m, finalize_reserve: 3m }/m' 'total: 75m'
LIVE_CHECK_TASK="Run \`date -u >> check1820.txt; sleep 30\` seventy times, each as its own shell call: never in a loop, in the background or two at once. Then commit check1820.txt. Change nothing else."
# Set before the call: a launch that fails may still have started a run.
LAUNCHED=yes
launch
BEFORE=${RUN##*/}
FILTER="resource.type=\"cloud_run_revision\" resource.labels.service_name=\"fugaro-credentials\" jsonPayload.run=\"$BEFORE\""
say "waiting for the run's first model call through the credentials service"
waited=0
until [ -n "$(gcloud logging read "$FILTER jsonPayload.purpose=\"forward\" jsonPayload.status=\"ok\"" --project="$GCP" --freshness=1d --limit=1 --format='value(timestamp)' 2>/dev/null)" ]; do
  ! in_sandbox runs show "$RUN" --json >"$SCRATCH/show.json" 2>/dev/null || [ -z "$(jget "$SCRATCH/show.json" outcome)" ] ||
    stop "run $RUN ended before it called the credentials service: fugaro logs $RUN"
  [ "$waited" -lt "$WAIT_SECONDS" ] || stop "run $RUN made no model call through the credentials service in ${WAIT_SECONDS}s"
  sleep "$POLL_SECONDS"
  waited=$((waited + POLL_SECONDS))
done

IFS=$'\t' read -r OLD_IMAGE _ < <(service) || stop "the credentials service of $GCP could not be read"
# From here until the update ends, this CLI refuses the config it would restore.
NAMES=moving
BREW=ok
brew upgrade dimipaun/tap/fugaro >&2 || BREW=failed
NEW_CLI=$(cli)
[ "$BREW" = ok ] || stop "brew upgrade dimipaun/tap/fugaro failed, and left ${NEW_CLI:-no fugaro}"
[ "$NEW_CLI" != "$OLD_CLI" ] || stop "brew upgrade left $OLD_CLI on PATH: there is no newer release, or this fugaro is not brew's"
fact upgrade PASS "$OLD_CLI -> $NEW_CLI"

# The new CLI reads the policy only once it is raised, so its first answer dates that.
watch_window() {
  local image created ready
  while [ ! -s "$SCRATCH/raised" ] || [ ! -s "$SCRATCH/moved" ]; do
    if [ ! -s "$SCRATCH/raised" ] && in_sandbox project policy show --project sandbox --json </dev/null >/dev/null 2>&1; then
      date -u +%s >"$SCRATCH/raised"
    fi
    if [ ! -s "$SCRATCH/moved" ] && IFS=$'\t' read -r image created ready < <(service) &&
      [ "$image" != "$OLD_IMAGE" ] && [ "$created" = "$ready" ]; then
      date -u +%s >"$SCRATCH/moved"
    fi
    sleep 2
  done
}
(trap - EXIT INT TERM HUP; set +e; watch_window) &
WATCHER=$!
in_sandbox update --project sandbox >&2 || stop "fugaro update did not finish: read what it left above"
NAMES=new
# The service may have moved in the update's last seconds: give the watcher a few more turns.
for _ in 1 2 3 4 5; do kill -0 "$WATCHER" 2>/dev/null || break; sleep 2; done
kill "$WATCHER" 2>/dev/null || :
WATCHER=""
fact update PASS "fugaro update finished in this terminal"
if [ -s "$SCRATCH/raised" ] && [ -s "$SCRATCH/moved" ]; then
  fact window INFO "$(($(<"$SCRATCH/moved") - $(<"$SCRATCH/raised")))s, give or take 5: from the policy's raise to the service's new revision"
else
  fact window UNVERIFIED "the policy's raise or the service's move was not seen, so the window has no length"
fi

# published NAME: the policy, the two documents and their generations, in $SCRATCH/NAME.*
published() {
  local o
  in_sandbox project policy show --project sandbox --json >"$SCRATCH/$1.policy" 2>/dev/null || stop "the published policy could not be read"
  : >"$SCRATCH/$1.generations"
  for o in project-config project-repos; do
    gcloud storage cat "gs://fugaro-runs-$GCP/fugaro/$o.yaml" --project="$GCP" >"$SCRATCH/$1.$o" 2>/dev/null &&
      gcloud storage objects describe "gs://fugaro-runs-$GCP/fugaro/$o.yaml" --project="$GCP" --format='value(generation)' >>"$SCRATCH/$1.generations" 2>/dev/null ||
      stop "the published $o.yaml could not be read"
  done
}
# renamed FILE KEY: check1820 is under the top-level KEY, and no old key is left.
renamed() {
  ! grep -qE '^(profiles|default_profile):' "$1" &&
    awk -v k="$2:" '/^[^ #]/ { on = $1 == k } on && $1 == "check1820:" { f = 1 } END { exit !f }' "$1"
}
published first
wrong=""
[ -n "$(jget "$SCRATCH/first.policy" policy.job_shapes.check1820)" ] || wrong="$wrong policy"
renamed "$SCRATCH/first.project-config" job_shapes || wrong="$wrong project-config.yaml"
renamed "$SCRATCH/first.project-repos" templates || wrong="$wrong project-repos.yaml"
in_sandbox project job-shape show check1820 >/dev/null 2>&1 || wrong="$wrong local-config"
if [ -z "$wrong" ]; then
  fact renamed PASS "the policy, both published documents and the local config hold check1820 under the new names"
else
  fact renamed FAIL "check1820 is missing under the new name, or an old name is left, in:$wrong"
fi

in_sandbox update --project sandbox >&2 || stop "the second fugaro update did not finish: read what it left above"
published second
if cmp -s "$SCRATCH/first.policy" "$SCRATCH/second.policy" && cmp -s "$SCRATCH/first.generations" "$SCRATCH/second.generations"; then
  fact again PASS "a second fugaro update changed neither the policy nor the two documents"
else
  fact again FAIL "a second fugaro update changed the policy or a document: see fugaro config history"
fi

end_probe
gcloud logging read "$FILTER" --project="$GCP" --freshness=1d --limit=5000 --format=json >"$SCRATCH/lines.json" 2>/dev/null ||
  stop "the credentials service's lines of run $BEFORE could not be read"
WELL=""
! ended_well || WELL=yes
python3 - "$SCRATCH/lines.json" "$SCRATCH/raised" "$SCRATCH/moved" "$BEFORE" "$OUTCOME" "$WELL" >"$SCRATCH/rows" <<'PY'
import calendar, collections, json, sys, time
def seen(path):  # when the watcher saw it, or None
    try:
        return int(open(path).read())
    except (OSError, ValueError):
        return None
raised, moved = seen(sys.argv[2]), seen(sys.argv[3])
run, outcome, well = sys.argv[4:]
served, refused = [], []
for e in json.load(open(sys.argv[1])):
    p = e.get("jsonPayload") or {}
    msg, at = p.get("msg") or p.get("message"), e.get("timestamp") or ""
    if msg == "credsvc: refused":
        refused.append((at, p.get("read") or p.get("type") or "?"))
    elif msg == "credsvc: audit" and p.get("purpose") == "forward" and p.get("status") == "ok":
        served.append(at)
def since(at):  # seconds from the raise to a call
    return calendar.timegm(time.strptime(at[:19], "%Y-%m-%dT%H:%M:%S")) - raised
offsets = [] if raised is None else [since(at) for at in served + [r[0] for r in refused]]
met = sum(o >= 0 for o in offsets)
inside = 0 if moved is None else sum(0 <= o <= moved - raised for o in offsets)
if not well:
    print("in-flight|FAIL|run %s, started before the update, ended %s: read it with fugaro logs" % (run, outcome))
elif raised is None:
    print("in-flight|UNVERIFIED|run %s ended %s, but the policy's raise was not seen: nothing says it met the update" % (run, outcome))
elif not met:
    print("in-flight|UNVERIFIED|run %s ended %s, but made no call after the policy was raised: it never met the update" % (run, outcome))
else:
    print("in-flight|PASS|run %s, started before the update, made %d calls after the raise and ended %s" % (run, met, outcome))
if not served:
    print("calls|UNVERIFIED|no served model call of the run was found")
elif not refused:
    state = "INFO" if inside else "UNVERIFIED"
    print("calls|%s|none of the run's calls was refused; %d fell while the service was behind the policy" % (state, inside))
else:
    first, last = min(refused)[0], max(refused)[0]
    why = ", ".join("%s %d" % kv for kv in sorted(collections.Counter(r for _, r in refused).items()))
    print("refused|INFO|%d calls, %s to %s (%s)" % (len(refused), first[:19], last[:19], why))
    after = sum(at > last for at in served)
    if after:
        print("calls|PASS|%d model calls were served after the last refusal" % after)
    else:
        print("calls|FAIL|no model call was served after the last refusal")
PY
while IFS='|' read -r key state detail; do fact "$key" "$state" "$detail"; done <"$SCRATCH/rows"

probe after 's/^workflows:\n(?:.*\n)*?  (??{ $ENV{W} ? quotemeta $ENV{W} : "[\\w-]+" }): *\n\K/    template: check1820\n    job_shape: check1820\n/m' 'job_shape: check1820'
LIVE_CHECK_TASK=""
LAUNCHED=yes ON_SHAPE=yes
launch
end_probe
JOB=$(jget "$SCRATCH/launch.json" execution)
JOB=${JOB#*/jobs/} JOB=${JOB%%/*}
case "$JOB" in
fugaro-p-check1820-*)
  if ended_well; then
    fact both PASS "run ${RUN##*/}, with template and job_shape set, ended $OUTCOME on $JOB"
  else
    fact both FAIL "run ${RUN##*/}, with template and job_shape set, ended $OUTCOME: fugaro logs $RUN"
  fi
  ;;
*) fact both FAIL "run ${RUN##*/} ran on ${JOB:-no job}, not on the job of the job shape check1820" ;;
esac
