#!/bin/sh
# What fugaro.yaml's commands.rerun_failed runs: the failed test IDs
# `fugaro verify` hands a test retry, one argument each, in the gotestjunit ID
# shape `<import path>.<TestName>[/subtest]` (internal/verify/junit.go). The
# packages they name are run with a -run matching the names, through the same
# internal/verify/gotestjunit wrapper commands.test uses, so `fugaro verify`
# counts the retry out of reports/rerun*.xml. The exit code is the tests' own.
#
# The retry runs at -p 1, below the -p 2 of commands.test: a load-sensitive test
# that failed under the first run's memory pressure is not re-run under the same
# pressure (owner ruling 2026-12-04: flakes are a reality). An ID that names a
# package's whole result -- "[build failed]" or "[no test results]", what a
# package that never compiled writes -- names no test to filter. That package's
# test binary is built again. A build that still fails writes its own
# "[build failed]" case; a build that succeeds writes nothing at all
# (gotestjunit drops a package that ran no test), and only a case of that
# package clears the id (verify.packageRan), so the passing case is written here.
#
# "[incomplete]" is a package whose test binary ended early. Neither a build nor
# its named tests stand for the rest of it, and the whole package does not fit
# this step (below), so nothing runs for the ID and its failed case is written
# again: only a whole test of the package clears it.
#
# The build cache is not wiped: emptying it makes the compile that died heavier,
# not lighter, because the whole dependency graph is then compiled afresh and
# the container's page cache with it. Measured in this job's 8 GiB container,
# internal/cli alone: `go clean -cache` then `go test -run '^$'` is killed
# (`compile: signal: killed`, 5m27s), while the same compile on the cache the
# first run left builds in 1m38s. Running the package's whole suite instead does
# not fit the step's wall for the largest ones: internal/cli is sharded three
# ways in commands.test, and unsharded at -p 1 it is about ten times the wall.
#
# The entries this job wrote are freed before a rebuild all the same (D3505): in
# run f51b the first verify's own cache reached 3.7 GiB of the job's
# memory-backed disk, and both re-runs of an internal/cli `[build failed]` id
# were killed again -- only dropping what that job had written, with the image's
# bake kept, let the compile through. What tells the two apart is the time each
# entry was *stored*, which its own index file carries (`v1 <action> <output>
# <size> <nanos>`, written when the action ran), and never the file's mtime: go
# rewrites an mtime to the time the entry was last read, at most hourly
# (cmd/go/internal/cache, markUsed), so the baked objects the first verify
# reused look as fresh as the ones it wrote and a deletion by mtime would take
# the whole baked graph with it -- the cold compile above, which is the failure
# this is here to avoid. The job's own start is the verify settings the runner
# writes once at bootstrap ($FUGARO_STATE_DIR/workflow.json), hours after the
# bake; with no such file to read the cache is left alone.
#
# Neither path gives `go test` a clock of its own: the step's own
# `timeouts.verify` is the cap, so a suite that hits it leaves the record the
# timeout it is rather than the tests-failing a cut invocation would read as.
#
# A run against a tree too old to carry the wrapper runs a plain `go test`, the
# way commands.test does, and reports nothing: the retry then counts only what
# its second invocation writes.
set -u
# The compile is this step's memory peak and the job has 8Gi
# (docs/test-time/measurement.md): commands.test caps the selection the same
# way, and the retry usually compiles the packages it re-runs. GOMEMLIMIT is the
# absolute ceiling GOGC leaves out -- a rebuilt package's live set grows past the
# job whatever the ratio -- and it is the same 3 GiB commands.test exports,
# because this is the path that rebuilds a `[build failed]` package.
export GOGC=50
export GOMAXPROCS=2
export GOMEMLIMIT=3GiB
# $json belongs to the `go test` the wrapper runs, never to the wrapper: it
# reads the wrapper's own arguments up to the command and refuses one it does
# not know (main.go's Usage), so a `-json` before `go test` fails the retry
# outright.
if [ -f internal/verify/gotestjunit/main.go ]; then
  w() { go run ./internal/verify/gotestjunit "$@"; }
  json=-json
else
  w() { shift 2; "$@"; }
  json=
fi
# report writes one case of the name given for each package, with the failure
# element given or none: a package that ran no test carries nothing, and a
# package-level id stands until a case of that package appears.
report() {
  file=$1 case=$2 failure=$3
  shift 3
  mkdir -p reports
  {
    printf '<?xml version="1.0" encoding="UTF-8"?>\n<testsuites>\n'
    for pkg in "$@"; do
      printf '<testsuite name="%s" tests="1"><testcase classname="%s" name="%s">%s</testcase></testsuite>\n' "$pkg" "$pkg" "$case" "$failure"
    done
    printf '</testsuites>\n'
  } > "$file"
}

# free_cache deletes the cache entries this job wrote and keeps the ones the
# image baked (D3505; the header has the measurement and why the mtime cannot
# tell them apart). An entry is the job's own when the time its index file was
# stored, the last field of its `v1` line, is after the job started, and its
# output data file goes with it unless a kept entry names that same output: the
# empty output alone is named by about a thousand actions that produce nothing,
# so the two files of a pair are not always one entry's to take. A cache it
# cannot read, or a job start it cannot find, frees nothing -- the rebuild is
# heavier, never broken.
free_cache() {
  cache=$(go env GOCACHE 2>/dev/null) || return 0
  [ -d "$cache" ] || return 0
  settings=${FUGARO_STATE_DIR:-}/workflow.json
  if [ ! -f "$settings" ]; then
    echo "verify-rerun: no $settings, so the cache the first verify wrote is kept" >&2
    return 0
  fi
  started=$(stat -c %Y "$settings" 2>/dev/null || stat -f %m "$settings" 2>/dev/null) || return 0
  [ -n "$started" ] || return 0
  started=$((started * 1000000000))
  kept=$(mktemp) || return 0
  list=$(mktemp) || { rm -f "$kept"; return 0; }
  find "$cache" -type f -name '*-a' -print0 |
    xargs -0 awk -v t="$started" '$1 == "v1" && $NF + 0 <= t { print $3 }' |
    sort -u > "$kept"
  find "$cache" -type f -name '*-a' -print0 |
    xargs -0 awk -v t="$started" -v kept="$kept" -v dir="$cache" '
      BEGIN { while ((getline line < kept) > 0) keep[line] = 1 }
      $1 == "v1" && $NF + 0 > t {
        print FILENAME
        if (!($3 in keep)) print dir "/" substr($3, 1, 2) "/" $3 "-d"
      }' > "$list"
  if [ -s "$list" ]; then
    tr '\n' '\0' < "$list" | xargs -0 rm -rf --
  fi
  rm -f "$kept" "$list"
}
# The review brief's own call (.fugaro/review.md): a reviewer's compile needs the
# same room, and has no failed ID to hand over.
if [ "${1:-}" = --free-cache ]; then
  free_cache
  exit 0
fi
named=
re=
whole=
incomplete=
for id in "$@"; do
  pkg=${id%.*}
  name=${id##*.}
  case "$name" in
    \[incomplete\])
      case " $incomplete " in
        *" $pkg "*) ;;
        *) incomplete="$incomplete $pkg" ;;
      esac
      ;;
    \[*\])
      case " $whole " in
        *" $pkg "*) ;;
        *) whole="$whole $pkg" ;;
      esac
      ;;
    *)
      case " $named " in
        *" $pkg "*) ;;
        *) named="$named $pkg" ;;
      esac
      esc=$(printf '%s' "$name" | sed 's/[][\\.^$*+?(){}|]/\\&/g')
      if [ -z "$re" ]; then re=$esc; else re="$re|$esc"; fi
      ;;
  esac
done
rc=0
if [ -n "$whole" ]; then
  # The rebuild needs the room this job's own cache took (see free_cache).
  free_cache
  # -run '^$' builds the test binary and runs no test: that binary is what
  # "[build failed]" says did not build (see the header).
  if w --junitfile reports/rerun-tree.xml go test $json -timeout 0 -p 1 -run '^$' $whole; then
    report reports/rerun-tree.xml '[build passed]' '' $whole
  else
    rc=$?
  fi
fi
if [ -n "$re" ]; then
  w --junitfile reports/rerun.xml go test $json -timeout 0 -p 1 -run "^($re)$" $named || rc=$?
fi
if [ -n "$incomplete" ]; then
  report reports/rerun-incomplete.xml '[incomplete]' '<failure>the test binary ended early</failure>' $incomplete
  for pkg in $incomplete; do
    echo "verify-rerun: $pkg ended early; run \`fugaro verify test\` again on this commit" >&2
  done
  rc=1
fi
exit $rc
