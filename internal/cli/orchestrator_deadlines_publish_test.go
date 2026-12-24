package cli

//fugaro:labels orchestrator,project

import (
	"os"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/projectpolicy"
)

// TestPublishKeepsDeadlines: `settings set` writes the deadline, and a publish
// from a machine whose config states none keeps the node's.
func TestPublishKeepsDeadlines(t *testing.T) {
	f := newProjectFixture(t, "")
	stateless, err := os.ReadFile(f.path)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := execute(t, "settings", "set", "orchestrator_deadlines.review", "45m"); err != nil && !strings.Contains(err.Error(), "is saved") {
		// The fixture has no installation to apply to.
		t.Fatal(err)
	}
	for _, restore := range []bool{false, true} {
		if restore {
			if err := os.WriteFile(f.path, stateless, 0o600); err != nil {
				t.Fatal(err)
			}
		}
		if _, _, err := execute(t, "project", "policy", "publish"); err != nil {
			t.Fatal(err)
		}
		d := publishedPolicy(t, f).OrchestratorDeadlines
		if d == nil || *d != (projectpolicy.OrchestratorDeadlines{Review: "45m"}) {
			t.Fatalf("restore=%v: deadlines = %+v", restore, d)
		}
	}
}
