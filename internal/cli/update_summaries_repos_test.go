package cli

//fugaro:labels update

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/initflow"
	"github.com/dimipaun/fugaro/internal/testutil"
)

func stageResultOf(t *testing.T, res *initflow.Result, name string) initflow.StageResult {
	t.Helper()
	for _, s := range res.Stages {
		if s.Name == name {
			return s
		}
	}
	t.Fatalf("no stage %q in %+v", name, res.Stages)
	return initflow.StageResult{}
}

func installRig(t *testing.T) {
	t.Helper()
	_, root := upgradeRig(t)
	settings := filepath.Join(root, ".claude", "settings.json")
	if err := os.MkdirAll(filepath.Dir(settings), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(settings, []byte(wiredAt("v0.5.0")), 0o644); err != nil {
		t.Fatal(err)
	}
	f := testutil.NewClaudePluginFake(t, "[]", "[]")
	f.On(t, "plugins", userInstall("0.5.1"), argsInstall...)
	useFakeClaude(t, f)
	fakeSteps(t, "", nil)
}

func TestStageSummariesRepos(t *testing.T) {
	installRig(t)
	e, out := checkoutEngine(t, &initOptions{yes: true})
	res := updateStages(t, e, initflow.Plugin, checkoutStageName)
	if res.Failed != nil {
		t.Fatalf("failed %+v\n%s", res.Failed, out)
	}
	co := stageResultOf(t, res, checkoutStageName)
	if want := "1 repository on this release's base image"; co.Summary != want {
		t.Errorf("checkout Summary = %q, want %q", co.Summary, want)
	}
	pl := stageResultOf(t, res, string(initflow.Plugin))
	if pl.Summary != "installed 0.5.1" {
		t.Errorf("plugin Summary = %q", pl.Summary)
	}
	for name, group := range map[string]string{checkoutStageName: initflow.GroupRepositories,
		initflow.Repository: initflow.GroupRepositories, initflow.Plugin: initflow.GroupMachine,
		initflow.Secrets: initflow.GroupCredentials} {
		if initflow.Group(name) != group {
			t.Errorf("group of %q = %q, want %q", name, initflow.Group(name), group)
		}
	}
}

func TestPluginStageAsksForARestart(t *testing.T) {
	installRig(t)
	e, out := checkoutEngine(t, &initOptions{yes: true})
	pl := stageResultOf(t, updateStages(t, e, initflow.Plugin), string(initflow.Plugin))
	if len(pl.Todo) != 1 || pl.Todo[0] != "Restart running Claude Code sessions" {
		t.Errorf("plugin Todo = %q\n%s", pl.Todo, out)
	}
}

// A skip carries a command the person runs, so it keeps its printed line and
// no stage Summary stands in for it.
func TestPluginStageSkipKeepsItsLine(t *testing.T) {
	installRig(t)
	claudeLookPath = func(string) (string, error) { return "", os.ErrNotExist }
	e, out := checkoutEngine(t, &initOptions{yes: true})
	pl := stageResultOf(t, updateStages(t, e, initflow.Plugin), string(initflow.Plugin))
	if pl.Summary != "" || len(pl.Todo) != 0 {
		t.Errorf("skipped plugin = %+v, want no Summary or Todo", pl)
	}
	if !strings.Contains(out.String(), "plugin: skipped") {
		t.Errorf("the skip's line is gone:\n%s", out)
	}
}

func TestCheckoutSummaryCountsSkips(t *testing.T) {
	if got, want := checkoutSummary(2, 1), "2 repositories on this release's base image, 1 skipped"; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
	if got := checkoutSummary(1, 0); strings.Contains(got, "skipped") {
		t.Errorf("got %q", got)
	}
}

// With nothing applied the Detail is the enrolment note, never a Summary.
func TestRepositoryStageSummary(t *testing.T) {
	for _, applied := range []bool{true, false} {
		r := &initRun{o: &initOptions{}}
		es := &engineStage{e: &initEngine{r: r}, name: initflow.Repository, applied: applied,
			run: func(context.Context) error { return nil }}
		es.did = func() string { return "enrolled acme/app" }
		s := &repositoryStage{engineStage: es, st: initflow.Status{State: initflow.Done}}
		r.res.Applied = applied
		out, err := s.Apply(context.Background(), initflow.Env{})
		if err != nil {
			t.Fatal(err)
		}
		if !out.Changed || (out.Summary == "") == applied {
			t.Errorf("applied=%v outcome = %+v", applied, out)
		}
	}
}

// A repository the run held is skipped, and the stage's Summary says so.
func TestStageSummariesReposCountsASkip(t *testing.T) {
	r, app := upgradeRig(t)
	web := repoCheckout(t, "https://github.com/acme/web.git", refreshYAML)
	stubEnrolledRepos(t, func(context.Context, enrolledIn) ([]repoView, []string) {
		return []repoView{viewFrom(t, app, "acme/app"), viewFrom(t, web, "acme/web")}, nil
	})
	t.Chdir(t.TempDir())
	fakeSteps(t, "", nil)

	e, out := checkoutEngine(t, &initOptions{yes: true})
	e.lc, e.path, e.old = rigConfig(t, r, "acme/app", "acme/web")
	res, err := initflow.Run(t.Context(), []initflow.Stage{&heldBefore{held: []string{"acme/app"}}, checkoutStageOf(t, e)}, e.options())
	if err != nil || res.Failed != nil {
		t.Fatalf("the loop: %v %+v\n%s", err, res.Failed, out)
	}
	co := stageResultOf(t, res, checkoutStageName)
	if want := "1 repository on this release's base image, 1 skipped"; co.Summary != want {
		t.Errorf("Summary = %q, want %q", co.Summary, want)
	}
}
