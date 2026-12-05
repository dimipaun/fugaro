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
# package that never compiled writes -- is re-run as the whole package after
# `go clean -cache`: a -run filter matches no test there, and a stale build-cache
# entry is what would otherwise replay the failure.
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
clean=
for id in "$@"; do
  pkg=${id%.*}
  name=${id##*.}
  case "$name" in
    \[*\])
      case " $whole " in
        *" $pkg "*) ;;
        *) whole="$whole $pkg"; clean=1 ;;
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
  [ -n "$clean" ] && go clean -cache
  # 30m, not the 15m the tree invocation carries: these packages are ones
  # commands.test splits into shards against a cap, and a whole package at once
  # is the sum of its shards (internal/cli is three, ~55m here before 2026-12-02).
  # The step's own 60m `timeouts.verify` is the real bound; a -timeout below the
  # package's need would kill a retry that was going to pass.
  w --junitfile reports/rerun-tree.xml $json go test -timeout 30m -p 1 $whole || rc=$?
fi
if [ -n "$re" ]; then
  w --junitfile reports/rerun.xml $json go test -timeout 15m -p 1 -run "^($re)$" $named || rc=$?
fi
exit $rc
