package cli

//fugaro:labels run

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestReviewLevelsEffortRefused(t *testing.T) {
	f := newCloudFixture(t)
	writeBuildRecord(t, f, appSlug, "web", release0160)
	p := filepath.Join(t.TempDir(), "levels.yaml")
	if err := os.WriteFile(p, []byte("l2:\n  effort: high\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	before := len(f.run.Executions())
	_, _, err := execute(t, "run", "--repo", "acme/app", "--run-id", "20261007-100000-abd1", "--review-levels", p, "do the thing")
	if ExitCode(err) != ExitUserError || !strings.Contains(err.Error(), "agent.crafts.<craft>.effort") {
		t.Fatalf("err = %v, want a refusal naming agent.crafts.<craft>.effort", err)
	}
	if len(f.run.Executions()) != before {
		t.Fatal("the refused launch started an execution")
	}
}

func TestTaskStaysVersion1(t *testing.T) {
	f := newCloudFixture(t)
	if _, _, err := execute(t, "run", "--repo", "acme/app", "--run-id", "20261007-100000-abd2", "do the thing"); err != nil {
		t.Fatal(err)
	}
	if v := readSpec(t, f, "20261007-100000-abd2").Version; v != 1 {
		t.Fatalf("task version = %d, want 1", v)
	}
}
