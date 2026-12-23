package cli

//fugaro:labels orchestrator

import (
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/orchestrator"
	"github.com/dimipaun/fugaro/internal/task"
)

// asTaskInput is the task's form of an item's publication input.
func asTaskInput(in orchestrator.PublicationInput) task.PublicationInput {
	return task.PublicationInput{Name: in.Name, Version: in.Version, Run: in.Run}
}

func TestResidentFenceRefusesReleaseBump(t *testing.T) {
	spec := residentFieldSpec()
	spec.PublicationInputs = []orchestrator.PublicationInput{{Name: "api", Version: "1.2.0", Run: upstreamRun}}
	ts := residentStoredTask(spec, "dana@example.com", "20261117-050000-abcd")
	ts.PublicationInputs = []task.PublicationInput{asTaskInput(spec.PublicationInputs[0])}
	ts.ReleaseBump = []task.ReleaseBump{{Name: "api"}}
	if err := residentRunIsTheItems(spec, "acme-app", ts); err == nil || !strings.Contains(err.Error(), "a release bump") {
		t.Fatal(err)
	}
}
