package cli

//fugaro:labels orchestrator

import (
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/orchestrator"
	"github.com/dimipaun/fugaro/internal/task"
)

func TestResidentFenceComparesInputRepoPR(t *testing.T) {
	in := orchestrator.PublicationInput{Name: "api", Version: "1.2.0", Run: upstreamRun, Repo: "acme/lib", PR: 7}
	spec := residentFieldSpec()
	spec.PublicationInputs = []orchestrator.PublicationInput{in}
	ts := residentStoredTask(spec, "dana@example.com", "20261117-050000-abcd")
	ts.PublicationInputs = []task.PublicationInput{taskInput(in)}
	if err := residentRunIsTheItems(spec, "acme-app", ts, "", nil); err != nil {
		t.Fatal(err)
	}
	repo, pr := taskInput(in), taskInput(in)
	repo.Repo, pr.PR = "acme/other", 8
	for name, other := range map[string]task.PublicationInput{"another repo": repo, "another pr": pr} {
		ts.PublicationInputs = []task.PublicationInput{other}
		if err := residentRunIsTheItems(spec, "acme-app", ts, "", nil); err == nil || !strings.Contains(err.Error(), "publication inputs") {
			t.Errorf("%s: %v", name, err)
		}
	}
}
