package cli

//fugaro:labels orchestrator

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/orchestrator"
)

func TestOrchestratorHealthJSON(t *testing.T) {
	beat := func(age time.Duration) map[string]any {
		return map[string]any{"holder": "o", "at": orchestratorTestNow.Add(-age).Format(time.RFC3339)}
	}
	cycle := orchestratorTestNow.Format(time.RFC3339)
	item := map[string]any{"id": "7", "reason": "CI failed", "action": "look at it"}
	for _, c := range []struct {
		name          string
		lease, health map[string]any
		open          bool
		want          string
	}{
		{name: "absent", want: "absent"},
		{name: "healthy", lease: beat(0), health: map[string]any{"last_cycle": cycle, "needs_person": []any{item}}, want: "healthy"},
		{name: "degraded", lease: beat(0), health: map[string]any{"last_cycle": cycle, "last_error": "502 from API",
			"breakers": map[string]any{"github": map[string]any{"state": "open", "last_error": "502 from API"}}}, want: "degraded"},
		{name: "stale beat", lease: beat(time.Hour), want: "down"},
		{name: "stopped cleanly holding work", open: true, want: "down"},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newOrchestratorFixture(t)
			set := func(path string, err error, v any) {
				if err != nil {
					t.Fatal(err)
				}
				f.db.Set(path, v)
			}
			if c.lease != nil {
				p, err := orchestrator.PathLease(orchestratorTestID)
				set(p, err, c.lease)
			}
			if c.health != nil {
				p, err := orchestrator.HealthPath(orchestratorTestID)
				set(p, err, c.health)
			}
			if c.open {
				seedOrchestratorState(t, f, workItemUpsert("7", "seven"))
			}
			out, _, err := runOrchestrator(t, "", "orchestrator", "health", "--json")
			if err != nil {
				t.Fatalf("%v\n%s", err, out)
			}
			orchestratorDocMatchesSchema(t, out)
			var doc orchestratorHealthDoc
			if err := json.Unmarshal([]byte(out), &doc); err != nil {
				t.Fatal(err)
			}
			if doc.State != c.want {
				t.Fatalf("state = %q, want %q: %s", doc.State, c.want, out)
			}
			switch c.name {
			case "healthy":
				if len(doc.Items) != 1 || doc.Items[0].Kind != "needs_person" {
					t.Errorf("items = %+v", doc.Items)
				}
			case "degraded":
				if len(doc.Breakers) != 1 || doc.LastError != "502 from API" {
					t.Errorf("breakers and last error: %s", out)
				}
			}
			out, _, err = runOrchestrator(t, "", "orchestrator", "health")
			if err != nil || !strings.Contains(out, c.want) {
				t.Errorf("text: %v: %s", err, out)
			}
		})
	}
}

func TestOrchestratorHealthJSONFailsWhenItCannotRead(t *testing.T) {
	f := newOrchestratorFixture(t)
	path, err := orchestrator.PathLease(orchestratorTestID)
	if err != nil {
		t.Fatal(err)
	}
	stamped, release := f.db.HoldNext(path)
	go func() {
		<-stamped
		f.db.DenyRead(path)
		release()
	}()
	out, _, err := execute(t, "orchestrator", "health", "--json")
	if err == nil || !strings.Contains(err.Error(), "refused the read") {
		t.Errorf("err = %v, out = %s", err, out)
	}
}
