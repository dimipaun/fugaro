package cli

//fugaro:labels orchestrator,project

import (
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/localcfg"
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

// TestOrchestratorDeadlinesDrift: a deadline only the file states is a
// difference `fugaro update` publishes.
func TestOrchestratorDeadlinesDrift(t *testing.T) {
	f := newProjectFixture(t, "")
	if _, _, err := execute(t, "project", "policy", "publish"); err != nil {
		t.Fatal(err)
	}
	lc, err := localcfg.Load(f.path)
	if err != nil {
		t.Fatal(err)
	}
	node := publishedPolicy(t, f)
	drifts := func() bool {
		return slices.ContainsFunc(policyConfigDrift(lc, node, nil), func(d policyDrift) bool { return d.Member == "orchestrator_deadlines" })
	}
	if drifts() {
		t.Error("drift with no deadline stated")
	}
	lc.OrchestratorDeadlines = &projectpolicy.OrchestratorDeadlines{Ready: "1d"}
	if !drifts() {
		t.Error("no drift for a deadline the node does not carry")
	}
}
