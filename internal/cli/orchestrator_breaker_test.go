package cli

//fugaro:labels orchestrator

import (
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/budget"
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

func TestOrchestratorBreakerResetRefusesAnotherInstallationsDatabase(t *testing.T) {
	f := newOrchestratorFixture(t)
	path, err := orchestrator.HealthResetPath(orchestratorTestID)
	if err != nil {
		t.Fatal(err)
	}
	for _, mark := range []any{birchMark(), nil} {
		f.db.Set(budget.PathMark, mark)
		_, _, err = execute(t, "orchestrator", "breaker", "reset", "github")
		refusedByTheOwnershipCheck(t, "orchestrator breaker reset", err, "nothing was written")
		if v := f.db.Value(path); v != nil {
			t.Errorf("a refused reset wrote %v", v)
		}
	}
}

func TestOrchestratorBreakerResetRetriesAConflict(t *testing.T) {
	f := newOrchestratorFixture(t)
	path, err := orchestrator.HealthResetPath(orchestratorTestID)
	if err != nil {
		t.Fatal(err)
	}
	// The command's requests to the node: the read, then the writer's GET and
	// PUT. The PUT is held while another reset moves the node under it.
	stamped, release := f.db.HoldNext(path)
	done := make(chan error, 1)
	go func() {
		_, _, err := execute(t, "orchestrator", "breaker", "reset", "github")
		done <- err
	}()
	for range 2 {
		<-stamped
		next, releaseNext := f.db.HoldNext(path)
		release()
		stamped, release = next, releaseNext
	}
	<-stamped
	f.db.Set(path, map[string]any{"requested": map[string]any{"database": "2026-01-01T00:00:00Z"}})
	release()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	node, _ := f.db.Value(path).(map[string]any)
	got, _ := node["requested"].(map[string]any)
	if got["github"] == nil || got["database"] == nil {
		t.Errorf("reset node = %v", node)
	}
}

func TestOrchestratorBreakerResetWordsARefusal(t *testing.T) {
	f := newOrchestratorFixture(t)
	path, err := orchestrator.HealthResetPath(orchestratorTestID)
	if err != nil {
		t.Fatal(err)
	}
	// Denied only once the node's own read is in flight: denied from the start,
	// it would refuse the ownership check's read of the root first.
	stamped, release := f.db.HoldNext(path)
	go func() {
		<-stamped
		f.db.DenyRead(path)
		release()
	}()
	_, _, err = execute(t, "orchestrator", "breaker", "reset", "github")
	if err == nil || !strings.Contains(err.Error(), "refused the read") {
		t.Errorf("a refused read said: %v", err)
	}
	f.db.DenyRead("")
	f.db.Deny(path)
	_, _, err = execute(t, "orchestrator", "breaker", "reset", "github")
	if err == nil || strings.Contains(err.Error(), "refused the read") {
		t.Errorf("a refused write said: %v", err)
	}
}
