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
# package that never compiled writes -- names no test to filter, so that package
# is built again instead, after `go clean -cache`: the cache entry is what would
# otherwise replay the compile that died.
#
# A run against a tree too old to carry the wrapper runs a plain `go test`, the
# way commands.test does, and reports nothing: the retry then counts only what
# its second invocation writes.
set -u
# The compile is this step's memory peak and the job has 8Gi
# (docs/test-time/measurement.md): commands.test caps the selection the same
# way, and the retry usually compiles the packages it re-runs.
export GOGC=50
export GOMAXPROCS=2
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
  # A package's whole result fails when it never compiled, so the build is what
  # this path retries: -run '^$' builds and links the test binary without
  # running a test, and the cache entry it leaves is what stops the second phase
  # compiling that package again. Running the package's tests here would be the
  # wrong shape -- the retry runs the repository's own test command after this,
  # and a package whose tests still fail fails there -- and for the packages
  # commands.test shards it does not fit: internal/cli alone does not finish
  # inside any cap that leaves that second phase time.
  w --junitfile reports/rerun-tree.xml go test $json -timeout 30m -p 1 -run '^$' $whole || rc=$?
fi
if [ -n "$re" ]; then
  w --junitfile reports/rerun.xml go test $json -timeout 15m -p 1 -run "^($re)$" $named || rc=$?
fi
exit $rc
