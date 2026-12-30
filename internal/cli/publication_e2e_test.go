package cli

//fugaro:labels run

import (
	"context"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"gocloud.dev/blob/memblob"

	"github.com/dimipaun/fugaro/internal/agent"
	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/gitprov"
	"github.com/dimipaun/fugaro/internal/gitprov/fake"
	"github.com/dimipaun/fugaro/internal/runner"
	"github.com/dimipaun/fugaro/internal/runstore"
	"github.com/dimipaun/fugaro/internal/task"
	"github.com/dimipaun/fugaro/internal/testutil"
)

// scriptedSteps answers each agent call with the next step, the last one for
// every call after it, and counts the calls.
type scriptedSteps struct {
	steps []sharedJobE2EStep
	calls int
}

func (s *scriptedSteps) Run(ctx context.Context, req agent.Request) (agent.Result, error) {
	step := s.steps[min(s.calls, len(s.steps)-1)]
	s.calls++
	return step(nil, ctx, req)
}

// runStoredTask runs the task a launch stored as a local run over a repository
// holding cfg, and answers its record. The project layer is the fixture's
// model pins, which the launch fixture publishes none of.
func runStoredTask(t *testing.T, spec *task.Spec, cfg string) *runstore.Record {
	t.Helper()
	bucket := memblob.OpenBucket(nil)
	t.Cleanup(func() { _ = bucket.Close() })
	return runStoredTaskIn(t, runstore.Open(bucket, appSlug, spec.RunID), spec, cfg, func(agent.Request) {})
}

// runStoredTaskIn is runStoredTask with its record kept in store, and working
// called as the implement stage starts.
func runStoredTaskIn(t *testing.T, store *runstore.Store, spec *task.Spec, cfg string, working func(agent.Request)) *runstore.Record {
	t.Helper()
	files := testutil.FixtureFiles(t)
	var layer string
	files["fugaro.yaml"], layer = testutil.FixturePins(cfg, config.LiftedKeyPaths())
	remote := testutil.NewRemote(t, files)
	spec.ProjectLayer = &task.ProjectLayer{YAML: layer, SHA256: config.LayerSum([]byte(layer)), Generation: 1}
	if err := store.WriteTask(context.Background(), spec); err != nil {
		t.Fatal(err)
	}
	tmp := t.TempDir()
	managed := filepath.Join(tmp, "claude-code")
	if err := os.Mkdir(managed, 0o755); err != nil {
		t.Fatal(err)
	}
	steps := scriptedSteps{steps: []sharedJobE2EStep{
		func(_ *testing.T, ctx context.Context, req agent.Request) (agent.Result, error) {
			working(req)
			res, err := implement("feature")(t, ctx, req)
			body := "# Add feature\n\n## Verification\n\n- ok\n\n## Open risks\n\n- none\n\n## Revert plan\n\n- revert\n\n## Morning note\n\n- none\n"
			if werr := os.WriteFile(filepath.Join(envValue(req.Env, "FUGARO_STATE_DIR"), "pr.md"), []byte(body), 0o644); werr != nil {
				t.Fatal(werr)
			}
			return res, err
		},
		func(_ *testing.T, ctx context.Context, req agent.Request) (agent.Result, error) {
			return review("ship", 0)(t, ctx, req)
		},
	}}
	budget := testutil.NewBudget(t)
	rec, err := runner.Run(context.Background(), runner.Deps{
		Store: store, OpenProvider: gitprov.Static(&fake.Provider{Repo: spec.Repo, Remote: remote}), Agent: &steps,
		WorkDir: filepath.Join(tmp, "work"), StateDir: filepath.Join(tmp, "state"), Remote: remote,
		Env: append([]string{"PATH=" + os.Getenv("PATH"), "HOME=" + tmp, "ANTHROPIC_API_KEY=test-key",
			"FIXTURE_FAILS_FILE=" + filepath.Join(tmp, "fails")}, budget.Env()...),
		Log: slog.New(slog.NewTextHandler(io.Discard, nil)), Local: true,
		CancelPoll: 20 * time.Millisecond, ManagedSettingsPath: filepath.Join(managed, "managed-settings.json"),
	})
	if err != nil || rec.Outcome != runstore.OutcomeReady {
		t.Fatalf("run %s: %+v, %v", spec.RunID, rec, err)
	}
	want := 2 // one implement, one review
	if spec.Recipe != nil {
		want = 3 // the daemon launches with standard, whose first line reviews too
	}
	if steps.calls != want {
		t.Errorf("run %s called the agent %d times, want %d", spec.RunID, steps.calls, want)
	}
	return rec
}

// TestPublicationEndToEnd: A is launched with --publish and publishes; B is
// launched with --publication-from A, and its commands see A's version.
func TestPublicationEndToEnd(t *testing.T) {
	testutil.IsolateGit(t)
	f := newCloudFixture(t)
	repoConfigWithPublications(t)
	const a, b = "20261018-120000-abcd", "20261019-120000-abcd"
	cfg := testutil.FixtureFiles(t)["fugaro.yaml"]
	replace := func(old, new string) {
		if !strings.Contains(cfg, old) {
			t.Fatalf("the fixture has no %q", old)
		}
		cfg = strings.Replace(cfg, old, new, 1)
	}
	replace("\n  app:\n", "\n  web:\n")
	replace("    timeouts:", "    publications:\n      - {names: [api, client], build: [echo build], version: [echo 1.2.3]}\n    timeouts:")
	launch := func(id string, flags ...string) *task.Spec {
		args := append([]string{"run", "--repo", "acme/app", "--workflow", "web", "--run-id", id}, flags...)
		if _, _, err := execute(t, append(args, "Add a feature")...); err != nil {
			t.Fatal(err)
		}
		return readSpec(t, f, id)
	}

	rec := runStoredTask(t, launch(a, "--publish", "api"), cfg)
	if !slices.ContainsFunc(rec.Publications, func(p runstore.Publication) bool {
		return p.Name == "api" && p.Version == "1.2.3" && p.Status == runstore.PublicationPublished
	}) {
		t.Fatalf("publications = %+v", rec.Publications)
	}
	writeRecord(t, f, a, rec)

	seen := filepath.Join(t.TempDir(), "env")
	replace("      test: sh test.sh\n", "      test: 'env > "+seen+"; sh test.sh'\n")
	runStoredTask(t, launch(b, "--publication-from", a+":api"), cfg)
	got, err := os.ReadFile(seen)
	if err != nil || !strings.Contains(string(got), "FUGARO_PUBLICATION_API_VERSION=1.2.3\n") {
		t.Fatalf("B's test command did not see the version (%v):\n%s", err, got)
	}
}
