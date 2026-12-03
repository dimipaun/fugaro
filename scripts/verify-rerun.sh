#!/bin/sh
# What fugaro.yaml's commands.rerun_failed runs: the failed test IDs
# `fugaro verify` hands a test retry, one argument each, in the gotestjunit ID
# shape `<import path>.<TestName>[/subtest]` (internal/verify/junit.go). The
# packages they name are run with a -run matching the names, through the same
# internal/verify/gotestjunit wrapper commands.test uses, so `fugaro verify`
# counts the retry out of reports/rerun.xml. The exit code is the tests' own.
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
w="go test"
json=
if [ -f internal/verify/gotestjunit/main.go ]; then
  w="go run ./internal/verify/gotestjunit --junitfile reports/rerun.xml go test"
  json=-json
fi
pkgs=
re=
for id in "$@"; do
  pkg=${id%.*}
  name=${id##*.}
  case " $pkgs " in
    *" $pkg "*) ;;
    *) pkgs="$pkgs $pkg" ;;
  esac
  esc=$(printf '%s' "$name" | sed 's/[][\\.^$*+?(){}|]/\\&/g')
  if [ -z "$re" ]; then re=$esc; else re="$re|$esc"; fi
done
if [ -z "$re" ]; then exit 0; fi
exec $w $json -timeout 15m -p 2 -run "^($re)$" $pkgs
