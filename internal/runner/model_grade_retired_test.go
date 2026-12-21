package runner

import (
	"context"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/config"
)

// TestTaskWithModelGradeIsRefused: grades are retired (docs/grade-engines,
// D4577), so a task that still names one is refused at bootstrap, naming
// --engine, and a task with none bootstraps as before.
func TestTaskWithModelGradeIsRefused(t *testing.T) {
	r := craftRun(t, craftAgent(config.Crafts{}))
	r.spec.ModelGrade = "strong"
	err := r.resolvePolicy(context.Background(), r.cfg)
	if err == nil || !strings.Contains(err.Error(), "--engine") {
		t.Fatalf("resolvePolicy = %v, want a refusal naming --engine", err)
	}
	if got := r.cfg.Agent.Models.Coder; got != coderRoleModel {
		t.Errorf("the coder moved to %q on a refused grade", got)
	}
	bootstrap(t, craftRun(t, craftAgent(config.Crafts{})))
}
