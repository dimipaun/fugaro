package runner

import (
	"errors"
	"strings"

	"github.com/dimipaun/fugaro/internal/failure"
	"github.com/dimipaun/fugaro/internal/pluginwire"
	"github.com/dimipaun/fugaro/internal/verify"
)

// noDockerDaemon says this job has no Docker daemon. A backend that mounts one
// names it in the job's own DOCKER_HOST, and the image's ENV can set it too;
// the checkout's files and the agent cannot.
func (r *run) noDockerDaemon() bool { return r.jobEnv("DOCKER_HOST") == "" }

// errEnvironment ends the stage or the gate a stop cut. It is no
// skippedError, so a stage the run may do without ends the run too.
var errEnvironment = errors.New("the job's environment cannot run the tests")

// stopForDocker stops the run at rec when rec failed for want of a Docker
// daemon, and reports whether it did: no later stage or verify could pass, and
// only a person can change what the tests need.
func (r *run) stopForDocker(rec verify.Record) bool {
	return rec.NoDocker != nil && r.noDockerDaemon() && r.stopForEnvironment(r.noDockerReason(rec))
}

// stopForEnvironment stops the run on reason and reports whether it did. A
// halt or a cancel recorded first keeps its own ending. A stage timeout does
// not: the unfenced agent spent the stage on the same fault.
func (r *run) stopForEnvironment(reason string) bool {
	r.mu.Lock()
	if r.halt != nil || r.cancelled {
		r.mu.Unlock()
		return false
	}
	r.environment = true
	if r.failReason == "" || r.failClass == failure.StageTimeout {
		r.failReason, r.failClass = reason, failure.Environment
	}
	stop := r.haltStage
	r.mu.Unlock()
	r.d.Log.Warn("the run stops: the job's environment cannot run the tests", "reason", reason)
	if stop != nil {
		stop(errEnvironment)
	}
	return true
}

// stoppedForEnvironment reports whether stopForEnvironment stopped the run.
func (r *run) stoppedForEnvironment() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.environment
}

// noDockerReasonRunes bounds the reason, which a person reads as one line.
const noDockerReasonRunes = 140

// noDockerReason is the one line the run ends on. The test's name is the
// repository's own text, so it is redacted, printable and clipped. A clip
// keeps its end: the front is the packages, the end is the test.
func (r *run) noDockerReason(rec verify.Record) string {
	const rest = " needs Docker, which this job does not have: make the repository's tests run without it."
	// Redacted again on one line: a line break may have split a secret.
	name := r.redact(strings.Join(strings.Fields(r.redact(*rec.NoDocker)), " "))
	// A class that never started and a package that died have no test of their own.
	name = strings.TrimSuffix(strings.TrimSuffix(name, ".initializationError"), ".[no test results]")
	name = pluginwire.PrintableN(name, len(name)) // the clip below is the bound
	switch {
	case name != "":
	case rec.Kind == verify.KindBuild:
		name = "The build"
	case rec.Kind == verify.KindLint:
		name = "The lint"
	default:
		return "The tests" + strings.Replace(rest, "needs", "need", 1)
	}
	if runes, room := []rune(name), noDockerReasonRunes-len(rest); len(runes) > room {
		name = "…" + string(runes[len(runes)-room+1:])
	}
	return name + rest
}
