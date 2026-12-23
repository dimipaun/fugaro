package runner

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/task"
	"github.com/dimipaun/fugaro/internal/testutil"
)

func TestReleaseBumpFencedAndCapped(t *testing.T) {
	IsolationOff = false
	defer func() { IsolationOff = true }()
	r := &run{d: Deps{Env: []string{ServicesEnv + "=firebase"}}, egressList: []string{"repo.example.com"}, egressSock: "/s/egress.sock"}
	c := r.releasedCmd("/d", "true", nil, nil)
	// childFence less the services, which this image declares.
	plain := &run{egressList: r.egressList, egressSock: r.egressSock}
	if len(c.Fence) == 0 || !slices.Equal(c.Fence, plain.childFence()) || slices.Contains(c.Fence, "firebase") {
		t.Errorf("released runs under %v, want %v", c.Fence, plain.childFence())
	}
	if !slices.Contains(r.childFence(), "firebase") {
		t.Errorf("childFence %v names no services, so this test shows nothing", r.childFence())
	}
	if releaseCap != 2*time.Minute {
		t.Errorf("releaseCap = %s, want 2m", releaseCap)
	}
}

// The run's own budget ending a released command is not the cap ending it.
func TestReleaseBumpBudgetEnds(t *testing.T) {
	testutil.IsolateGit(t)
	work := t.TempDir() + "/work"
	dir := ContextRepoDir(work, "acme/lib")
	yaml := strings.Replace(testutil.FixtureFiles(t)["fugaro.yaml"], "    timeouts:",
		"    publications:\n      - {names: [lib-api], build: [echo b], version: [echo 1], released: [sleep 60]}\n    timeouts:", 1)
	testutil.WriteFiles(t, dir, map[string]string{"fugaro.yaml": yaml})
	testutil.Git(t, dir, "init", "--quiet")
	testutil.Git(t, dir, "add", "fugaro.yaml")
	testutil.Git(t, dir, "commit", "--quiet", "-m", "upstream")
	r := &run{d: Deps{WorkDir: work}, spec: &task.Spec{ContextRepos: []string{"acme/lib"}},
		budget: Budget{Start: time.Now(), Total: 500 * time.Millisecond, Now: time.Now}}
	_, _, err := r.releasedVersion(context.Background(), task.PublicationInput{Name: "lib-api", Version: "1.0-rc1", Repo: "acme/lib"})
	if err == nil || !strings.Contains(err.Error(), "time budget ended") {
		t.Errorf("err = %v", err)
	}
}
