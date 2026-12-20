package runner

import (
	"slices"
	"testing"

	"github.com/dimipaun/fugaro/internal/gitops"
	"github.com/dimipaun/fugaro/internal/task"
	"github.com/dimipaun/fugaro/internal/testutil"
)

// A review or evaluate run pushes no branch of its own, so the guard reads
// nothing for it; a coding run on the same checkout is guarded.
func TestReadonlyChangedSkipsReviewAndEvaluate(t *testing.T) {
	testutil.IsolateGit(t)
	dir := t.TempDir()
	testutil.Git(t, dir, "init", "--quiet", "-b", "main")
	testutil.WriteFiles(t, dir, map[string]string{"a.txt": "a\n"})
	testutil.Git(t, dir, "add", "-A")
	testutil.Git(t, dir, "commit", "--quiet", "-m", "start")
	start := testutil.Git(t, dir, "rev-parse", "HEAD")
	testutil.WriteFiles(t, dir, map[string]string{"graph/a.json": "agent\n"})
	testutil.Git(t, dir, "add", "-A")
	testutil.Git(t, dir, "commit", "--quiet", "-m", "graph")
	repo, err := gitops.Open(dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		name string
		edit func(*run)
		want []string
	}{
		{"coding", func(*run) {}, []string{"graph/a.json"}},
		{"review", func(r *run) { r.review = true }, nil},
		{"evaluate", func(r *run) { r.evaluate = true }, nil},
	} {
		r := svcRun(t, func(r *run) {
			r.repo = repo
			r.spec = &task.Spec{Version: 1, Ref: "main"}
			r.readonly, r.readonlyRead = []string{"graph/**"}, true
			c.edit(r)
		})
		got, err := r.readonlyChanged(t.Context(), start, "HEAD")
		if err != nil || !slices.Equal(got, c.want) {
			t.Errorf("%s: readonlyChanged = %q, %v; want %q", c.name, got, err, c.want)
		}
	}
}
