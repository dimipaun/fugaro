package cli

//fugaro:labels orchestrator

import (
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/orchestrator"
)

func TestOrchestratorBreakerReset(t *testing.T) {
	f := newOrchestratorFixture(t)
	path, err := orchestrator.HealthResetPath(orchestratorTestID)
	if err != nil {
		t.Fatal(err)
	}

	out, _, err := runOrchestrator(t, "", "orchestrator", "breaker", "reset", "github", "--json")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	orchestratorDocMatchesSchema(t, out)
	out, _, err = runOrchestrator(t, "", "orchestrator", "breaker", "reset", "cloud-run")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if !strings.Contains(out, "probes cloud-run at its next cycle") {
		t.Errorf("unexpected line: %s", out)
	}

	// The second request keeps the first.
	node, _ := f.db.Value(path).(map[string]any)
	got, _ := node["requested"].(map[string]any)
	if len(got) != 2 || got["github"] == nil || got["cloud-run"] == nil {
		t.Errorf("reset node = %v", node)
	}
}

func TestOrchestratorBreakerResetRefusesAnUnknownDependency(t *testing.T) {
	f := newOrchestratorFixture(t)
	path, err := orchestrator.HealthResetPath(orchestratorTestID)
	if err != nil {
		t.Fatal(err)
	}
	_, _, err = runOrchestrator(t, "", "orchestrator", "breaker", "reset", "firestore")
	if err == nil || !strings.Contains(err.Error(), "credentials-service") {
		t.Fatalf("err = %v, want a refusal naming the dependencies", err)
	}
	if v := f.db.Value(path); v != nil {
		t.Errorf("a refused reset wrote %v", v)
	}
}
