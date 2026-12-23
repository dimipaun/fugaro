package runner

import (
	"os"
	"sync/atomic"
)

// exitRunEnded is replaced by tests.
var exitRunEnded = os.Exit

// outcomeWritten is set once this process writes its own outcome: the calls
// that follow are refused run_ended and must not cut the record short. It is
// process-wide because the storage token is asked on a run value of its own
// (OpenRunBucket).
var outcomeWritten atomic.Bool

// runEnded ends a local run the service says is already over: a laptop that
// woke after its run was marked crashed (D4529). Exiting here writes nothing
// further, and takes the stages with it: they are the container's processes.
func (r *run) runEnded() {
	if !dockerLocal(r.jobEnv) || outcomeWritten.Load() {
		return
	}
	r.d.Log.Error("this run has already ended (run_ended): exiting without writing anything")
	exitRunEnded(1)
}
