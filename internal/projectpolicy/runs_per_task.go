package projectpolicy

import (
	"encoding/json"
	"fmt"
)

// RunsPerTask is how many runs one approval of a task covers, its split pieces
// included (D4977); 0 is unset.
type RunsPerTask int

const (
	DefaultRunsPerTask RunsPerTask = 5
	// MaxRunsPerTask keeps a typing mistake from reading as no limit.
	MaxRunsPerTask RunsPerTask = 50
)

func (n RunsPerTask) valid() bool { return n >= 1 && n <= MaxRunsPerTask }

// Effective is the limit n asks for: unset, and a number no person may write,
// are the default.
func (n RunsPerTask) Effective() RunsPerTask {
	if !n.valid() {
		return DefaultRunsPerTask
	}
	return n
}

// Looser reports whether n allows more runs than o.
func (n RunsPerTask) Looser(o RunsPerTask) bool { return n.Effective() > o.Effective() }

// UnmarshalYAML refuses what a person may not write. The decoder alone would
// read 2.5 as 2 and 0 as unset.
func (n *RunsPerTask) UnmarshalYAML(unmarshal func(any) error) error {
	var v any
	if err := unmarshal(&v); err != nil {
		return err
	}
	i, ok := v.(int)
	if !ok || !RunsPerTask(i).valid() {
		return fmt.Errorf("orchestrator_runs_per_task: use a whole number from 1 to %d", MaxRunsPerTask)
	}
	*n = RunsPerTask(i)
	return nil
}

// decodeRunsPerTask never refuses the node: what is no whole number is the
// default, and a number out of range is kept so a publish writes it back.
func decodeRunsPerTask(raw json.RawMessage) RunsPerTask {
	var n int
	if json.Unmarshal(raw, &n) != nil {
		return DefaultRunsPerTask
	}
	return RunsPerTask(n)
}
