package cli

//fugaro:labels update

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/initflow"
	"github.com/dimipaun/fugaro/internal/report"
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
	if want := "base 0.5.1 pinned"; co.Summary != want {
		t.Errorf("checkout Summary = %q, want %q", co.Summary, want)
	}
	pl := stageResultOf(t, res, string(initflow.Plugin))
	if pl.Summary != "plugin 0.5.1" {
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
	if len(pl.Todo) != 1 || pl.Todo[0] != "run /reload-plugins in open Claude Code sessions" {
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
	useVersion(t, "0.5.1")
	if got, want := checkoutSummary(2), "base 0.5.1 pinned, 2 repositories skipped"; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
	if got := checkoutSummary(0); strings.Contains(got, "skipped") {
		t.Errorf("got %q", got)
	}
}

// The enrolment note is the Detail, and alone it is no change, applied or not.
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
		if out.Changed || out.Summary != "" || (!applied && out.Detail != "enrolled acme/app") {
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
	if want := "base 0.5.1 pinned, 1 repository skipped"; co.Summary != want || !co.Warned {
		t.Errorf("Summary = %q, want %q", co.Summary, want)
	}
}

// The base is at its pin and only builds are planned, which step 4 does not run.
func TestRepoWithNothingPinnedIsCurrent(t *testing.T) {
	r, app := upgradeRig(t)
	stubEnrolledRepos(t, func(context.Context, enrolledIn) ([]repoView, []string) {
		return []repoView{viewFrom(t, app, "acme/app")}, nil
	})
	t.Chdir(t.TempDir())
	r.appendConfig(t, "image_source: ghcr.io/dimipaun\nbase_images: {base: "+pinnedRef("base", "0.5.1")+"}\n")
	putWorkflowRecordFrom("app", "0.4.0", managedRef("base", "0.4.0")) // step 2 sees a build to plan
	fakeSteps(t, "", nil)

	e, out := checkoutEngine(t, &initOptions{yes: true})
	e.lc, e.path, e.old = rigConfig(t, r, "acme/app")
	e.checkoutBehind = true // an upgrade run: the stage applies although --check says current
	res, err := initflow.Run(t.Context(), []initflow.Stage{checkoutStageOf(t, e)}, e.options())
	if err != nil || res.Failed != nil {
		t.Fatalf("the loop: %v %+v\n%s", err, res.Failed, out)
	}
	co := stageResultOf(t, res, checkoutStageName)
	if co.State == initflow.Changed || co.Warned || co.Summary != "" {
		t.Errorf("checkout = %+v, want unchanged and silent\n%s", co, out)
	}
}

// Skips alone leave the stage warned and unchanged, one skipped or all.
func TestCheckoutNamesOnlySkips(t *testing.T) {
	for _, tc := range []struct {
		name, want string
		held       []string
	}{
		{"one", "1 repository skipped", []string{"acme/app"}},
		{"all", "2 repositories skipped", []string{"acme/app", "acme/web"}},
	} {
		// behind is an upgrade run, whose stage applies; without it Check answers.
		for _, behind := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/behind=%v", tc.name, behind), func(t *testing.T) {
				r, app := upgradeRig(t)
				web := repoCheckout(t, "https://github.com/acme/web.git", refreshYAML)
				stubEnrolledRepos(t, func(context.Context, enrolledIn) ([]repoView, []string) {
					return []repoView{viewFrom(t, app, "acme/app"), viewFrom(t, web, "acme/web")}, nil
				})
				t.Chdir(t.TempDir())
				// web is at its pin, so only the skip is left to say.
				r.appendConfig(t, "image_source: ghcr.io/dimipaun\nbase_images: {base: "+pinnedRef("base", "0.5.1")+"}\n")
				fakeSteps(t, "", nil)

				e, out := checkoutEngine(t, &initOptions{yes: true})
				e.lc, e.path, e.old = rigConfig(t, r, "acme/app", "acme/web")
				e.checkoutBehind = behind
				res, err := initflow.Run(t.Context(), []initflow.Stage{&heldBefore{held: tc.held}, checkoutStageOf(t, e)}, e.options())
				if err != nil || res.Failed != nil {
					t.Fatalf("the loop: %v %+v\n%s", err, res.Failed, out)
				}
				co := stageResultOf(t, res, checkoutStageName)
				if co.State == initflow.Changed || !co.Warned || co.Summary != tc.want {
					t.Errorf("checkout = %+v, want unchanged, warned, %q\n%s", co, tc.want, out)
				}
				b := e.summaryBlock(res, report.Outcome{})
				if len(b.Groups) != 1 || !slices.Contains(b.Groups[0].Steps, tc.want) {
					t.Errorf("summary groups = %+v", b.Groups)
				}
			})
		}
	}
}

func TestPluginSummaryNamesThePlugin(t *testing.T) {
	installRig(t)
	e, out := checkoutEngine(t, &initOptions{yes: true})
	pl := stageResultOf(t, updateStages(t, e, initflow.Plugin), string(initflow.Plugin))
	if pl.Summary != "plugin 0.5.1" {
		t.Errorf("plugin Summary = %q\n%s", pl.Summary, out)
	}
}
