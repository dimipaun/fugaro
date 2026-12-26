package verify

import (
	"slices"
	"strings"
)

// Good is what every reader within a run asks of a record: its tests passed,
// or only tests already failing in CI did not (D5409). Across runs only Passed
// counts, so no later run inherits an excuse.
func (r Record) Good() bool { return r.Passed || r.Excused }

// Good is Record.Good for one shard.
func (s ShardResult) Good() bool { return s.Passed || s.Excused }

// Status is the record's result in one word.
func (r Record) Status() string {
	switch {
	case r.Passed:
		return "passed"
	case r.Excused:
		return "excused"
	}
	return "failed"
}

// stopsEarly is whether cmd is several command items joined to stop at the
// first failure (config.joinCommand, joinRun): the later ones may not have run.
func stopsEarly(cmd string) bool { return strings.Contains(cmd, "\n__fugaro_rc=$?;") }

// killed is whether a signal ended the command: code -1, or a shell's
// 128+signal.
func killed(code int) bool { return code < 0 || code > 128 }

// excused is D5408 for one command or shard that did not pass: it did not time
// out, it was not killed, it names a failure and only known ones, and a non-zero
// exit is backed by a failure its own reports name, not one carried from an earlier record. A
// package's whole result (a failed build, no results) is never excused.
func excused(known, failed []string, code int, timedOut bool, fresh []TestCase) bool {
	if timedOut || killed(code) || len(failed) == 0 || (code != 0 && !slices.ContainsFunc(fresh, func(c TestCase) bool { return c.Failed })) {
		return false
	}
	return !slices.ContainsFunc(failed, func(id string) bool {
		return packageResult(id) || !slices.Contains(known, id)
	})
}

// Unknown is the failures a re-run names: known tests are not re-run (D5409).
func Unknown(known, failed []string) []string {
	return slices.DeleteFunc(slices.Clone(failed), func(id string) bool {
		return !packageResult(id) && slices.Contains(known, id)
	})
}
