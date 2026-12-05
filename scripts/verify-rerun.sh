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
# The build cache is not wiped: emptying it makes the compile that died heavier,
# not lighter, because the whole dependency graph is then compiled afresh and
# the container's page cache with it. Measured in this job's 8 GiB container,
# internal/cli alone: `go clean -cache` then `go test -run '^$'` is killed
# (`compile: signal: killed`, 5m27s), while the same compile on the cache the
# first run left builds in 1m38s. Running the package's whole suite instead does
# not fit the step's wall for the largest ones: internal/cli is sharded three
# ways in commands.test, and unsharded at -p 1 it is about ten times the wall.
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
# passed writes a report naming each package that built again: a package that
# ran no test carries nothing, and a package-level id stands until a case of
# that package appears.
passed() {
  file=$1
  shift
  {
    printf '<?xml version="1.0" encoding="UTF-8"?>\n<testsuites>\n'
    for pkg in "$@"; do
      printf '<testsuite name="%s" tests="1"><testcase classname="%s" name="[build passed]"/></testsuite>\n' "$pkg" "$pkg"
    done
    printf '</testsuites>\n'
  } > "$file"
}
named=
re=
whole=
for id in "$@"; do
  pkg=${id%.*}
  name=${id##*.}
  case "$name" in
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
  # -run '^$' builds the test binary and runs no test: that binary is what
  # "[build failed]" says did not build (see the header).
  if w --junitfile reports/rerun-tree.xml go test $json -timeout 0 -p 1 -run '^$' $whole; then
    passed reports/rerun-tree.xml $whole
  else
    rc=$?
  fi
fi
if [ -n "$re" ]; then
  w --junitfile reports/rerun.xml go test $json -timeout 0 -p 1 -run "^($re)$" $named || rc=$?
fi
exit $rc
