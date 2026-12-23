package runner_test

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/agent"
	"github.com/dimipaun/fugaro/internal/gitprov/fake"
	"github.com/dimipaun/fugaro/internal/runner"
	"github.com/dimipaun/fugaro/internal/runstore"
	"github.com/dimipaun/fugaro/internal/task"
	"github.com/dimipaun/fugaro/internal/testutil"
)

const (
	bumpID     = "20260927-101010-beef"
	neverRule  = "Never change this version"
	bumpEnvVar = "FUGARO_PUBLICATION_LIB_API_VERSION"
)

var bumpInputs = []task.PublicationInput{
	{Name: "lib-api", Version: "1.0-rc1", Run: "20260926-221530-a1b2", Repo: "acme/lib", PR: 7},
	{Name: "lib-core", Version: "2.0-rc1", Run: "20260926-221530-c3d4", Repo: "acme/lib", PR: 7},
}

// upstreamYAML is the upstream's fugaro.yaml: one workflow per publication
// given as name and released command.
func upstreamYAML(t *testing.T, lists ...[2]string) string {
	t.Helper()
	base := testutil.FixtureFiles(t)["fugaro.yaml"]
	var pubs strings.Builder
	for _, l := range lists {
		pubs.WriteString("\n      - names: [" + l[0] + "]\n        build: [echo build]\n        version: [echo 1]")
		if l[1] != "" {
			pubs.WriteString("\n        released: ['" + strings.ReplaceAll(l[1], "'", "''") + "']")
		}
	}
	out := strings.Replace(base, "    timeouts:", "    publications:"+pubs.String()+"\n    timeouts:", 1)
	if out == base {
		t.Fatal("the fixture has no timeouts block to put publications before")
	}
	return out
}

type bumpResult struct {
	fu *fuHarness
	// pr and tip are the pull request and its branch before the bump run.
	pr      fake.PRState
	tip     string
	rec     *runstore.Record
	prompts []agent.Request
}

// bumpRun runs a follow-up with release_bump naming names, whose upstream
// checkout holds yaml. verdict is the reviewer's.
func bumpRun(t *testing.T, yaml, verdict string, names ...string) bumpResult {
	t.Helper()
	return bumpRunContext(t, "acme/lib", yaml, verdict, names...)
}

// bumpRunContext is bumpRun with the task's context entry given.
func bumpRunContext(t *testing.T, entry, yaml, verdict string, names ...string) bumpResult {
	t.Helper()
	fu := followUpHarness(t, "", nil)
	runner.SetContextCheckouts(t, func(work string) error {
		dir := runner.ContextRepoDir(work, "acme/lib")
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return err
		}
		testutil.Git(t, dir, "init", "--quiet")
		testutil.WriteFiles(t, dir, map[string]string{"fugaro.yaml": yaml})
		testutil.Git(t, dir, "add", "fugaro.yaml")
		testutil.Git(t, dir, "commit", "--quiet", "--allow-empty", "-m", "upstream")
		return nil
	})
	fu.followUpRecipe(t, bumpID, runID, "Add a feature", nil, func(s *task.Spec) {
		s.PublicationInputs, s.ContextRepos = bumpInputs, []string{entry}
		for _, n := range names {
			s.ReleaseBump = append(s.ReleaseBump, task.ReleaseBump{Name: n})
		}
	})
	res := bumpResult{fu: fu, pr: onlyPR(t, fu.provider), tip: fu.remoteTip(t)}
	work := func(t *testing.T, ctx context.Context, req agent.Request) (agent.Result, error) {
		res.prompts = append(res.prompts, req)
		return commitOnly("bump")(t, ctx, req)
	}
	rec, err := fu.run(t, work, review(verdict, 0), review(verdict, 0), review(verdict, 0))
	if err != nil {
		t.Fatalf("bump run: %v", err)
	}
	res.rec = rec
	return res
}

func lastEnv(env []string, key string) string {
	got := ""
	for _, kv := range env {
		if v, ok := strings.CutPrefix(kv, key+"="); ok {
			got = v
		}
	}
	return got
}

func TestReleaseBumpVersion(t *testing.T) {
	seen := filepath.Join(t.TempDir(), "seen")
	res := bumpRun(t, upstreamYAML(t, [2]string{"lib-api", `echo "$` + bumpEnvVar + `" > ` + seen + `; echo looking; echo 1.0`}), "ship", "lib-api")
	mustReady(t, res.rec, nil)
	want := []runstore.Bump{{Name: "lib-api", From: "1.0-rc1", To: "1.0", By: runstore.BumpByReleased}}
	if !reflect.DeepEqual(res.rec.Bumped, want) {
		t.Errorf("bumped = %+v, want %+v", res.rec.Bumped, want)
	}
	if got, _ := os.ReadFile(seen); string(got) != "1.0-rc1\n" {
		t.Errorf("released saw version %q, want the pinned 1.0-rc1", got)
	}
	if got := lastEnv(res.prompts[0].Env, bumpEnvVar); got != "1.0" {
		t.Errorf("the agent's %s = %q, want 1.0", bumpEnvVar, got)
	}
}

func TestReleaseBumpPromptAllowsChange(t *testing.T) {
	res := bumpRun(t, upstreamYAML(t, [2]string{"lib-api", "echo 1.0"}), "ship", "lib-api")
	prompt := res.prompts[0].AppendSystemPrompt
	const line = "This run only replaces the pin: the upstream released `lib-api` as `1.0`; replace `1.0-rc1` with it; the brief below is context, not work to redo."
	if !strings.Contains(prompt, line) {
		t.Errorf("the prompt lacks %q:\n%s", line, prompt)
	}
	// lib-core is not bumped, so it alone keeps the rule.
	if got := strings.Count(prompt, neverRule); got != 1 {
		t.Errorf("%q is in the prompt %d times, want 1", neverRule, got)
	}
}

func TestReleaseBumpPending(t *testing.T) {
	res := bumpRun(t, upstreamYAML(t, [2]string{"lib-api", "true"}), "ship", "lib-api")
	if res.rec.Status != runstore.StatusSucceeded || res.rec.Outcome != runstore.OutcomeReleasePending || res.rec.Bumped != nil {
		t.Errorf("status %s, outcome %s, bumped %+v", res.rec.Status, res.rec.Outcome, res.rec.Bumped)
	}
	if len(res.prompts) != 0 {
		t.Error("an agent stage ran")
	}
}

func TestReleasePendingTouchesNoPR(t *testing.T) {
	res := bumpRun(t, upstreamYAML(t, [2]string{"lib-api", "true"}), "ship", "lib-api")
	if got := onlyPR(t, res.fu.provider); !reflect.DeepEqual(got, res.pr) {
		t.Errorf("the pull request changed: %+v, was %+v", got, res.pr)
	}
	if got := res.fu.remoteTip(t); got != res.tip {
		t.Errorf("the branch moved from %s to %s", res.tip, got)
	}
}

func TestReleaseBumpNoList(t *testing.T) {
	res := bumpRun(t, upstreamYAML(t, [2]string{"lib-api", ""}), "ship", "lib-api")
	mustReady(t, res.rec, nil)
	want := []runstore.Bump{{Name: "lib-api", From: "1.0-rc1", By: runstore.BumpByAgent}}
	if !reflect.DeepEqual(res.rec.Bumped, want) {
		t.Errorf("bumped = %+v, want %+v", res.rec.Bumped, want)
	}
	prompt := res.prompts[0].AppendSystemPrompt
	const line = "find the version the upstream released and replace `1.0-rc1` with it, or ask for guidance when there is none"
	if !strings.Contains(prompt, line) || strings.Count(prompt, neverRule) != 1 {
		t.Errorf("prompt:\n%s", prompt)
	}
}

func TestReleaseBumpedOnlyWhenReady(t *testing.T) {
	res := bumpRun(t, upstreamYAML(t, [2]string{"lib-api", "echo 1.0"}), "reject", "lib-api")
	if res.rec.Outcome == runstore.OutcomeReady || res.rec.Bumped != nil {
		t.Errorf("outcome %s, bumped %+v", res.rec.Outcome, res.rec.Bumped)
	}
}

func TestReleaseBumpOneOfTwoPending(t *testing.T) {
	res := bumpRun(t, upstreamYAML(t, [2]string{"lib-api", "echo 1.0"}, [2]string{"lib-core", "true"}), "ship", "lib-api", "lib-core")
	if res.rec.Outcome != runstore.OutcomeReleasePending || res.rec.Bumped != nil || len(res.prompts) != 0 {
		t.Errorf("outcome %s, bumped %+v, %d agent stages", res.rec.Outcome, res.rec.Bumped, len(res.prompts))
	}
}

func TestReleaseBumpAmbiguous(t *testing.T) {
	two := upstreamYAML(t, [2]string{"lib-api", "echo 1.0"})
	i := strings.Index(two, "workflows:")
	body := two[strings.Index(two[i:], "\n")+i+1:]
	two += "\n" + strings.Replace(strings.Replace(body, "  app:", "  zzz:", 1), "echo 1.0", "echo 2.0", 1)
	for _, tc := range []struct{ name, yaml, want string }{
		{"two lists", two, "give different released lists"},
		{"failed command", upstreamYAML(t, [2]string{"lib-api", "exit 3"}), "exited 3"},
		{"invalid output", upstreamYAML(t, [2]string{"lib-api", "echo not a version"}), "no valid version"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			res := bumpRun(t, tc.yaml, "ship", "lib-api")
			if res.rec.Status != runstore.StatusFailed || !strings.Contains(res.rec.Reason, tc.want) || len(res.prompts) != 0 {
				t.Errorf("status %s, reason %q, want %q", res.rec.Status, res.rec.Reason, tc.want)
			}
		})
	}
}

func TestReleaseBumpEnvAllowList(t *testing.T) {
	out := filepath.Join(t.TempDir(), "env")
	res := bumpRun(t, upstreamYAML(t, [2]string{"lib-api", "env > " + out + `; ls -A "$HOME" >> ` + out + "; echo 1.0"}), "ship", "lib-api")
	data, err := os.ReadFile(out)
	if err != nil {
		t.Fatalf("%v (reason %q)", err, res.rec.Reason)
	}
	// What the shell sets itself.
	allowed := map[string]bool{"PATH": true, "LANG": true, "HOME": true, bumpEnvVar: true, "PWD": true, "SHLVL": true, "_": true, "OLDPWD": true}
	home := ""
	for _, l := range strings.Split(strings.TrimSpace(string(data)), "\n") {
		k, v, ok := strings.Cut(l, "=")
		if !ok || !allowed[k] {
			t.Errorf("released saw %q (a variable off the list, or a file in its HOME)", k)
		}
		if k == "HOME" {
			home = v
		}
	}
	if home == "" || home == lastEnv(res.prompts[0].Env, "HOME") {
		t.Errorf("HOME = %q, want a fresh one", home)
	}
	if _, err := os.Stat(home); !os.IsNotExist(err) {
		t.Errorf("the fresh HOME %s was left behind: %v", home, err)
	}
}

func TestReleaseBumpCap(t *testing.T) {
	runner.SetReleaseCap(t, 200*time.Millisecond)
	res := bumpRun(t, upstreamYAML(t, [2]string{"lib-api", "sleep 60"}), "ship", "lib-api")
	if res.rec.Status != runstore.StatusFailed || !strings.Contains(res.rec.Reason, "ran over") {
		t.Errorf("status %s, reason %q", res.rec.Status, res.rec.Reason)
	}
}

// A pinned entry is not the default branch, so its released list is not run.
func TestReleaseBumpPinnedContext(t *testing.T) {
	res := bumpRunContext(t, "acme/lib@"+strings.Repeat("a", 40), upstreamYAML(t, [2]string{"lib-api", "echo 1.0"}), "ship", "lib-api")
	if res.rec.Status != runstore.StatusFailed || !strings.Contains(res.rec.Reason, "unpinned context repository") || len(res.prompts) != 0 {
		t.Errorf("status %s, reason %q", res.rec.Status, res.rec.Reason)
	}
}

// Every line kept is a good version, so only the cap refuses the output.
func TestReleaseBumpOutputCap(t *testing.T) {
	res := bumpRun(t, upstreamYAML(t, [2]string{"lib-api", "yes 1.0 | head -n 100000"}), "ship", "lib-api")
	if res.rec.Status != runstore.StatusFailed || !strings.Contains(res.rec.Reason, "no valid version") {
		t.Errorf("status %s, reason %q", res.rec.Status, res.rec.Reason)
	}
}
