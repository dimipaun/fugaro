package cli

//fugaro:labels run

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/task"
)

func repoConfigWithPublications(t *testing.T) {
	t.Helper()
	prev := readRepoConfigAtRef
	readRepoConfigAtRef = func(_ context.Context, e *cloudEnv, repo, _ string) ([]byte, error) {
		provider := e.localRepoProvider(repo)
		if provider == "" {
			provider = "github"
		}
		yaml := strings.Replace(cloudRepoYAML, "PROVIDER", provider, 1)
		yaml = strings.Replace(yaml, "  web:\n    checkout: clone\n",
			"  web:\n    checkout: clone\n    publications:\n      - {names: [api, client], build: [echo build], version: [echo 1]}\n", 1)
		return []byte(yaml), nil
	}
	t.Cleanup(func() { readRepoConfigAtRef = prev })
}

func TestRunPublishWritesTask(t *testing.T) {
	f := newCloudFixture(t)
	repoConfigWithPublications(t)
	const id = "20261018-120000-abcd"
	launch := func(names ...string) error {
		args := []string{"run", "--repo", "acme/app", "--workflow", "web", "--run-id", id}
		for _, n := range names {
			args = append(args, "--publish", n)
		}
		_, _, err := execute(t, append(args, "Add a feature")...)
		return err
	}
	if err := launch("api", "client"); err != nil {
		t.Fatal(err)
	}
	if got := readSpec(t, f, id).Publish; !slices.Equal(got, []string{"api", "client"}) {
		t.Fatalf("task publish = %v", got)
	}
	if err := launch("api", "client"); err != nil {
		t.Fatalf("the same --publish must repeat the stored launch: %v", err)
	}
	if err := launch("api"); ExitCode(err) != ExitUserError || !strings.Contains(err.Error(), "already holds a different task") {
		t.Fatalf("a repeat with a different --publish = %v", err)
	}
}

func TestRunPublishRefusals(t *testing.T) {
	for _, tc := range []struct {
		name, want string
		args       []string
	}{
		{"undeclared name", "workflow web declares no publication nope", []string{"--repo", "acme/app", "--workflow", "web", "--publish", "nope", "x"}},
		{"twice", "listed once", []string{"--repo", "acme/app", "--workflow", "web", "--publish", "api", "--publish", "api", "x"}},
		{"review", "reviews a pull request", []string{"--repo", "acme/app", "--recipe", "review-only", "--pr", "7", "--publish", "api"}},
		{"follow-up undeclared", "declares no publication nope", []string{"--repo", "acme/app", "--pr", "7", "--publish", "nope", "x"}},
		{"retry", "--publish", []string{"--retry", "20261018-120000-abcd", "--publish", "api"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newCloudFixture(t)
			repoConfigWithPublications(t)
			seedPublishRoot(t, f)
			wantRefused(t, f, tc.want, append([]string{"run"}, tc.args...)...)
		})
	}
}

func TestRunPublishCheckModes(t *testing.T) {
	spec := &task.Spec{Workflow: "web", Publish: []string{"api"}, Mode: "artifact"}
	if err := checkPublish(&task.Spec{Publish: []string{"api"}, Mode: "evaluate"}, nil); err == nil || !strings.Contains(err.Error(), "evaluate") {
		t.Fatalf("evaluate mode = %v", err)
	}
	if err := checkPublish(spec, nil); err == nil || !strings.Contains(err.Error(), "artifact") {
		t.Fatalf("artifact mode = %v", err)
	}
	if err := checkPublish(&task.Spec{Publish: []string{"api"}, ReviewPRs: []int{7}}, nil); err == nil || !strings.Contains(err.Error(), "review run") {
		t.Fatalf("review = %v", err)
	}
	spec.Mode, spec.ChangeSet = "", &task.ChangeSet{}
	if err := checkPublish(spec, nil); err == nil || !strings.Contains(err.Error(), "change set") {
		t.Fatalf("change set = %v", err)
	}
}

func seedPublishRoot(t *testing.T, f *cloudFixture) *task.Spec {
	t.Helper()
	root := firstRunSpec(rootID)
	root.Publish = []string{"api"}
	root.PublicationInputs = []task.PublicationInput{{Name: "lib", Version: "1.2.3", Run: wallRunIDAt(3, "120000", "abcd")}}
	seedSpec(t, f, root, false)
	rec := prRecord(rootID, "", 7, 1)
	rec.StartedAt = time.Now().Add(-72 * time.Hour)
	writeRecord(t, f, rootID, rec)
	return root
}

func TestFollowUpInheritsPublish(t *testing.T) {
	f := newCloudFixture(t)
	repoConfigWithPublications(t)
	root := seedPublishRoot(t, f)
	if _, _, err := execute(t, "run", "--repo", "acme/app", "--pr", "7", "--run-id", fuID, "also rename x"); err != nil {
		t.Fatal(err)
	}
	if got := readSpec(t, f, fuID).Publish; !slices.Equal(got, root.Publish) {
		t.Fatalf("follow-up publish = %v", got)
	}
}

func TestFollowUpInheritsPublicationInputs(t *testing.T) {
	f := newCloudFixture(t)
	repoConfigWithPublications(t)
	root := seedPublishRoot(t, f)
	if _, _, err := execute(t, "run", "--repo", "acme/app", "--pr", "7", "--run-id", fuID, "also rename x"); err != nil {
		t.Fatal(err)
	}
	if got := readSpec(t, f, fuID).PublicationInputs; !slices.Equal(got, root.PublicationInputs) {
		t.Fatalf("follow-up publication_inputs = %v", got)
	}
}

func TestRunPublishExecNeedsTaskFile(t *testing.T) {
	_, _, err := execute(t, "exec", "--bucket", "file://"+t.TempDir(), "--run", "a/b", "--publish", "api")
	if err == nil || !strings.Contains(err.Error(), "needs --task-file") {
		t.Fatalf("exec --publish without --task-file = %v", err)
	}
}

func TestRunPublishExecWritesTask(t *testing.T) {
	t.Setenv("FUGARO_RUN", "")
	dir := t.TempDir()
	spec := `{"version": 1, "run_id": "20260926-221530-abcd", "repo": "acme/app", "ref": "main", "task": "x", "workflow": "app"}`
	// The run itself fails past the write: there is no remote to clone.
	_, _, _ = executeStdin(t, spec, "exec", "--bucket", "file://"+dir, "--task-file", "-", "--provider", "fake",
		"--provider-state", filepath.Join(t.TempDir(), "p.json"), "--workdir", t.TempDir(), "--state-dir", t.TempDir(), "--publish", "api")
	found, _ := filepath.Glob(filepath.Join(dir, "runs", "*", "20260926-221530-abcd", "task.json"))
	if len(found) != 1 {
		t.Fatalf("task.json: %v", found)
	}
	if data, err := os.ReadFile(found[0]); err != nil || !strings.Contains(string(data), `"publish"`) {
		t.Fatalf("task.json = %s, %v", data, err)
	}
}

// The workflow no longer declares what the chain was launched with.
func TestFollowUpInheritsPublishNoLongerDeclared(t *testing.T) {
	f := newCloudFixture(t)
	root := seedPublishRoot(t, f)
	if _, _, err := execute(t, "run", "--repo", "acme/app", "--pr", "7", "--run-id", fuID, "also rename x"); err != nil {
		t.Fatal(err)
	}
	if got := readSpec(t, f, fuID).Publish; !slices.Equal(got, root.Publish) {
		t.Fatalf("follow-up publish = %v", got)
	}
}

func TestRunPublishExecRefusesMode(t *testing.T) {
	t.Setenv("FUGARO_RUN", "")
	dir := t.TempDir()
	spec := `{"version": 1, "run_id": "20260926-221530-abcd", "repo": "acme/app", "ref": "main", "task": "x", "mode": "evaluate"}`
	_, _, err := executeStdin(t, spec, "exec", "--bucket", "file://"+dir, "--task-file", "-", "--provider", "fake", "--publish", "api")
	if ExitCode(err) != ExitUserError || !strings.Contains(err.Error(), "publishes nothing") {
		t.Fatalf("err = %v", err)
	}
	if entries, rerr := os.ReadDir(dir); rerr != nil || len(entries) > 0 {
		t.Fatalf("the refused exec wrote to the bucket: %v, %v", entries, rerr)
	}
}
