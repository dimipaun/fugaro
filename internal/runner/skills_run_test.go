package runner_test

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/agent"
	"github.com/dimipaun/fugaro/internal/blobx"
	"github.com/dimipaun/fugaro/internal/skillset"
	"github.com/dimipaun/fugaro/internal/task"
	"github.com/dimipaun/fugaro/internal/testutil"
)

// TestCodingStagesGetPluginDirs: a task that pins a skill set hands one
// --plugin-dir per plugin to implement, fix and the in-run review, from a
// folder outside the checkout; a task that pins none hands none.
func TestCodingStagesGetPluginDirs(t *testing.T) {
	body := "lint"
	sum := sha256.Sum256([]byte(body))
	sha := hex.EncodeToString(sum[:])
	spec := &task.Spec{Version: 1, RunID: runID, Repo: "acme/app", Ref: "main", Workflow: "app", Task: "Add a feature",
		Skills: &skillset.Pin{ManifestSHA256: strings.Repeat("a", 64), Files: []skillset.File{
			{Plugin: "project", Path: "skills/lint/SKILL.md", SHA256: sha, Size: int64(len(body)), Mode: "0644"}}}}
	h := newHarness(t, "", spec)
	h.deps.Bucket = blobx.Wrap(h.bucket)
	if err := h.bucket.WriteAll(context.Background(), skillset.ObjectKey(sha), []byte(body), nil); err != nil {
		t.Fatal(err)
	}
	fix := func(t *testing.T, ctx context.Context, req agent.Request) (agent.Result, error) {
		shell(t, req, "echo more >> feature.txt && git commit -qam 'Address review'")
		verifyTest(t, ctx, req)
		return agent.Result{}, nil
	}
	if _, err := h.run(t, implement("feature"), review("changes", 1), fix, review("ship", 0)); err != nil {
		t.Fatal(err)
	}
	want := filepath.Join(h.deps.StateDir, "skills", "project")
	for i, req := range h.agent.calls[:4] {
		if len(req.PluginDirs) != 1 || req.PluginDirs[0] != want {
			t.Errorf("call %d plugin dirs = %q, want [%s]", i+1, req.PluginDirs, want)
		}
		if strings.HasPrefix(req.PluginDirs[0], h.deps.WorkDir) {
			t.Errorf("call %d loads plugins from inside the checkout", i+1)
		}
	}
}

func TestNoSkillsNoFlag(t *testing.T) {
	h := newHarness(t, "", nil)
	if _, err := h.run(t, implement("feature"), review("ship", 0)); err != nil {
		t.Fatal(err)
	}
	for i, req := range h.agent.calls {
		if req.PluginDirs != nil {
			t.Errorf("call %d carries plugin dirs with no pin: %q", i+1, req.PluginDirs)
		}
	}
}

// TestReviewStagesGetNoPluginDirs: review mode keeps its locked-down posture
// and gets no published skills, even with a pin on its task (A4).
func TestReviewStagesGetNoPluginDirs(t *testing.T) {
	body := "lint"
	sum := sha256.Sum256([]byte(body))
	sha := hex.EncodeToString(sum[:])
	spec := reviewTaskSpec("reviewonly", reviewOnlyYAML, 7)
	spec.Skills = &skillset.Pin{ManifestSHA256: strings.Repeat("a", 64), Files: []skillset.File{
		{Plugin: "project", Path: "SKILL.md", SHA256: sha, Size: int64(len(body)), Mode: "0644"}}}
	h := newHarness(t, "", spec)
	h.deps.Bucket = blobx.Wrap(h.bucket)
	if err := h.bucket.WriteAll(context.Background(), skillset.ObjectKey(sha), []byte(body), nil); err != nil {
		t.Fatal(err)
	}
	pushReviewBranch(t, h, "feature", func(dir string) { testutil.WriteFiles(t, dir, map[string]string{"other.txt": "x\n"}) })
	addPR(h, 7, "feature", "")
	var prompt string
	if _, err := h.run(t, reviewVerdictStep("ship", &prompt)); err != nil {
		t.Fatal(err)
	}
	if len(h.agent.calls) == 0 {
		t.Fatal("no stage ran")
	}
	for i, req := range h.agent.calls {
		if req.PluginDirs != nil {
			t.Errorf("review-mode call %d carries plugin dirs: %q", i+1, req.PluginDirs)
		}
	}
}
